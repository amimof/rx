package main

import (
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"

	"github.com/amimof/rx/internal/history"
	"github.com/amimof/rx/internal/tui"
)

func newSearchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "search [--shell SHELL] -- [QUERY]",
		Short: "Search shell history",
		Long: `Search shell history for a command and print it. QUERY, the widget's buffer,
is the initial search. The picked command can also be opened in the slot
editor. --shell is set by the widget and makes rx talk to it on
stdin/stdout.`,
	}
	shellName := addShellFlag(cmd)
	// The widgets pass --cursor to every command; search starts at the end.
	cmd.Flags().Int("cursor", -1, "ignored; the search starts with the whole buffer")
	_ = cmd.Flags().MarkHidden("cursor")
	cmd.RunE = func(_ *cobra.Command, args []string) error {
		return runSearch(*shellName, strings.Join(args, " "))
	}
	return cmd
}

func runSearch(shellName, query string) error {
	s, err := newSession(shellName)
	if err != nil {
		return err
	}
	e, err := loadEnv(s.sh, true)
	if err != nil {
		return s.fail(err)
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return s.fail(err)
	}
	latest, updates := s.updates()
	// deleted is set from the search's commands, outside the event loop.
	var deleted atomic.Bool
	out, err := tui.RunSearch(tui.SearchOptions{
		Lines: e.hist.Commands(time.Now()), Query: strings.TrimSpace(query), TTY: tty,
		Keys: s.cfg.SearchKeys, Prompt: s.cfg.Prompt, Theme: s.cfg.Theme,
		HideLegend: !s.cfg.Legend, Height: s.cfg.Height, Version: version, Shell: s.sh.Name,
		Latest: latest, Updates: updates,
		Delete: func(line string) error {
			n, err := s.forget(e, history.ExactLine(line))
			if n > 0 {
				deleted.Store(true)
			}
			return err
		},
	})
	tty.Close()
	if err != nil {
		return s.fail(fmt.Errorf("search: %w", err))
	}
	switch {
	case out.Cancelled:
		return s.cancel()
	case out.Edit:
		// The index still has the deleted lines; reindex without them.
		if deleted.Load() {
			e = nil
		}
		// The editor starts on the command at the end of the line, as it
		// would with the line in the prompt and the cursor at its end.
		return s.edit(e, out.Line, len(out.Line))
	}
	return s.done(out.Line, s.sh.FromByte(out.Line, len(out.Line)), out.Run)
}
