package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/amimof/rx/internal/complete"
	"github.com/amimof/rx/internal/config"
	"github.com/amimof/rx/internal/engine"
	"github.com/amimof/rx/internal/focus"
	"github.com/amimof/rx/internal/history"
	"github.com/amimof/rx/internal/parse"
	"github.com/amimof/rx/internal/shell"
	"github.com/amimof/rx/internal/shell/proto"
	"github.com/amimof/rx/internal/spec"
	"github.com/amimof/rx/internal/tui"
)

func newEditCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "edit [--shell SHELL] [--cursor N] -- BUFFER",
		Short: "Open the slot editor",
		Long: `Open the slot editor on BUFFER and print the result. --shell is set by the
widget and makes rx talk to it on stdin/stdout.`,
	}
	shellName := addShellFlag(cmd)
	cursor := cmd.Flags().Int("cursor", -1, "cursor position in the shell's unit; -1 for the end")
	cmd.RunE = func(_ *cobra.Command, args []string) error {
		return runEdit(*shellName, *cursor, strings.Join(args, " "))
	}
	return cmd
}

// session is what a widget-started command needs: the protocol client, if
// started by a widget, the shell and the config.
type session struct {
	client *proto.Client
	sh     *shell.Shell
	cfg    *config.Config
	// checked is set once an update check has been started.
	checked bool
}

// newSession starts a session. With shellName set, rx was started by the
// widget and talks to it on stdin and stdout. An error has been reported
// to the widget already.
func newSession(shellName string) (*session, error) {
	s := &session{}
	if shellName != "" {
		widget = true
		s.client = proto.NewClient(shellName, os.Stdin, os.Stdout)
	}
	sh, err := shell.Resolve(shellName)
	if err != nil {
		return nil, s.fail(err)
	}
	cfg, err := config.Load(cfgFile)
	if err != nil {
		return nil, s.fail(err)
	}
	s.sh, s.cfg = sh, cfg
	return s, nil
}

func (s *session) cancel() error {
	if s.client != nil {
		_ = s.client.Cancel()
	}
	return errCancelled
}

// fail reports err to the widget, which shows it below the prompt. It is
// also returned so it lands in the log.
func (s *session) fail(err error) error {
	if s.client != nil {
		_ = s.client.Error(err.Error())
	}
	return err
}

// done hands the result line and cursor back to the widget, which runs it
// if run is set. Standalone, the line is printed either way: running it
// here would bypass the shell's aliases and functions.
func (s *session) done(line string, cursor int, run bool) error {
	if s.client != nil {
		if run {
			return s.client.Run(line, cursor)
		}
		return s.client.Done(line, cursor)
	}
	fmt.Println(line)
	return nil
}

// forgetTimeout limits how long the widget may take to drop lines from
// the shell's history. A widget from before FORGET never answers.
const forgetTimeout = 2 * time.Second

// forget deletes the entries match accepts from the shell's history file
// and, under the widget, from the shell's in-memory history. It returns
// how many entries it deleted. e's index still counts them; the cache is
// dropped so the next start rebuilds it.
func (s *session) forget(e *env, match func(string) bool) (int, error) {
	hf := histFile(s.sh)
	removed, n, err := history.Rewrite(hf, s.sh.DeleteHistory, match)
	if err != nil || n == 0 {
		return n, err
	}
	history.DropCache(hf, cacheDir(), e.salt())
	if s.client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), forgetTimeout)
		defer cancel()
		if err := s.client.Forget(ctx, removed...); err != nil {
			return n, fmt.Errorf("deleted from %s, but the shell still has it; open a new shell if rx was upgraded (%w)", hf, err)
		}
	}
	return n, nil
}

func runEdit(shellName string, cursor int, buf string) error {
	s, err := newSession(shellName)
	if err != nil {
		return err
	}
	pos := len(buf)
	if cursor >= 0 {
		pos = s.sh.ToByte(buf, cursor)
	}
	return s.edit(nil, buf, pos)
}

// edit runs the slot editor on the command at byte pos of buf and hands the
// result to the widget. e is loaded if nil.
func (s *session) edit(e *env, buf string, pos int) error {
	cfg := s.cfg
	line := parse.Parse(buf)
	seg := line.SegmentAt(pos)
	if seg < 0 {
		return s.fail(errors.New("nothing to edit"))
	}
	if e == nil {
		var err error
		if e, err = loadEnv(s.sh, true); err != nil {
			return s.fail(err)
		}
	}
	cmd := e.cls.Classify(line, seg)
	sp := e.reg.Lookup(cmd.Name)

	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return s.fail(err)
	}
	defer tty.Close()

	// Only a non-nil client may become the engine's Shell: a nil
	// *proto.Client in the interface would not compare equal to nil.
	var live engine.Shell
	if s.client != nil {
		live = s.client
	}
	eng := engine.New(live, &complete.Cache{Dir: filepath.Join(cacheDir(), "complete")})
	eng.Complete = cfg.Complete
	// The plugin's focus list wins; the configured one covers the rest.
	var focusList spec.FocusList
	if cfg.Focus != "" {
		focusList = spec.FocusList{cfg.Focus}
	}
	if sp != nil && len(sp.Focus) > 0 {
		focusList = sp.Focus
	}
	var store *focus.Store
	// With focus_last off, "last" entries resolve to nothing and are
	// skipped, and nothing is remembered.
	if cfg.FocusLast && focusList.Remembers() {
		store = focus.Load(filepath.Join(cacheDir(), "focus.json"))
	}
	opts := tui.Options{
		Cmd: cmd, Spec: sp, History: e.hist, Engine: eng, Infer: e.hist, TTY: tty,
		Keys: cfg.Keys, Prompt: cfg.Prompt, InputPrompt: cfg.InputPrompt, Theme: cfg.Theme, Rules: cfg.Rules,
		Focus: focusList, HideLegend: !cfg.Legend, Height: cfg.Height, Version: version, Shell: s.sh.Name,
	}
	if store != nil {
		opts.LastFocus = store.Get(cmd.Name)
	}
	opts.Latest, opts.Updates = s.updates()
	// The index was built with this classifier, so SlotValue finds exactly
	// the lines behind a history candidate.
	cls, name := *e.cls, cmd.Name
	opts.Forget = func(key, value string) (int, error) {
		return s.forget(e, history.SlotValue(cls, name, key, value))
	}
	out, err := tui.Run(opts)
	if err != nil {
		return s.fail(fmt.Errorf("editor: %w", err))
	}
	if out.Cancelled {
		return s.cancel()
	}
	if store != nil && out.Focus != "" && out.Focus != opts.LastFocus {
		store.Set(cmd.Name, out.Focus)
		if err := store.Save(); err != nil {
			fmt.Fprintln(os.Stderr, "rx: focus:", err)
		}
	}
	rendered := out.Cmd.Render()
	result := line.Splice(seg, rendered)
	end := s.sh.FromByte(result, line.Segments[seg].Start+len(rendered))
	return s.done(result, end, out.Run)
}
