package zsh

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amimof/rx/internal/shell/proto"
)

func TestScript(t *testing.T) {
	s := Script(Options{Bin: "/opt/it's/rx", Key: "^[e", Log: "/tmp/rx.log"})
	if want := "typeset -g _rx_bin='/opt/it'\\''s/rx'\ntypeset -g _rx_key='^[e'\ntypeset -g _rx_log='/tmp/rx.log'\n"; !strings.HasPrefix(s, want) {
		t.Fatalf("header = %q", strings.Join(strings.SplitN(s, "\n", 4)[:3], "\n"))
	}
	if s := Script(Options{Bin: "rx"}); strings.Contains(s, "typeset -g _rx_key=") {
		t.Error("no key should leave the widget's default")
	}
	if s := Script(Options{Bin: "rx", SearchKey: "^R"}); !strings.Contains(s, "typeset -g _rx_search_key='^R'\n") {
		t.Error("search key not baked in")
	}
	for _, want := range []string{"zle -N rx-edit", "zle -N rx-search", "zle -C _rx_capture", "mkfifo", "--shell zsh"} {
		if !strings.Contains(s, want) {
			t.Errorf("script missing %q", want)
		}
	}
	if strings.Contains(s, "coproc") {
		t.Error("script uses coproc, which would replace the user's coprocess")
	}
}

// zshrc sets up fixture commands and completion functions. %[1]s is the
// test directory, %[2]s the rx binary and %[3]s the widget script.
const zshrc = `
# The driver waits for this pid to exit before the test removes the dir.
print $$ > %[1]s/pid
stty rows 30 cols 120
PS1='> '
HISTFILE=%[1]s/hist
autoload -Uz compinit; compinit -u -d %[1]s/zcompdump

ran() { print -r -- "${(j: :)@}" >> %[1]s/ran }

_fixture() { local -a h=('alpha:first host' 'beta:second'); _describe host h }
fixture() { ran fixture "$@" }
compdef _fixture fixture
alias fx=fixture

# Completes to the whole buffer, to check escaping in both directions.
_echofix() { compadd -U -Q -- "$BUFFER" }
echofix() { ran echofix "$@" }
compdef _echofix echofix

_msgfix() { _message 'remote host name' }
compdef _msgfix msgfix

_bigfix() { compadd -- v{1..1500} }
compdef _bigfix bigfix

_cobrafix() { local out=$(cobrafix __complete "${words[@]:1}") }
compdef _cobrafix cobrafix

_clapfix() { local _CLAP_COMPLETE_INDEX=$(( CURRENT - 1 )); local out=$(COMPLETE=zsh clapfix -- "${words[@]}") }
compdef _clapfix clapfix

export RX_OUT=%[1]s RX_SCRIPT=%[1]s/script RX_LOG=%[1]s/log
# The fifo directory is created here, so tests can check it is cleaned up.
export XDG_RUNTIME_DIR=%[1]s/run
mkdir -p $XDG_RUNTIME_DIR
typeset -g _rx_bin=%[2]s
source %[3]s
`

type shell struct {
	t   *testing.T
	dir string
	zsh string
}

// newShell prepares a ZDOTDIR running the widget with bin as rx. Tests are
// skipped without zsh.
func newShell(t *testing.T, bin string) *shell {
	t.Helper()
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh not installed")
	}
	dir := t.TempDir()
	script, _ := filepath.Abs("rx.zsh")
	if err := os.WriteFile(filepath.Join(dir, ".zshrc"), fmt.Appendf(nil, zshrc, dir, bin, script), 0o600); err != nil {
		t.Fatal(err)
	}
	return &shell{t: t, dir: dir, zsh: zsh}
}

// fake returns a shell whose rx sends the given requests.
func fake(t *testing.T, requests ...string) *shell {
	t.Helper()
	bin, _ := filepath.Abs("../testdata/fake-rx")
	s := newShell(t, bin)
	s.write("script", strings.Join(requests, "\n")+"\n")
	return s
}

func (s *shell) write(name, data string) {
	if err := os.WriteFile(filepath.Join(s.dir, name), []byte(data), 0o600); err != nil {
		s.t.Fatal(err)
	}
}

// rc appends lines to .zshrc, after the widget script has been sourced.
func (s *shell) rc(lines string) {
	f, err := os.OpenFile(filepath.Join(s.dir, ".zshrc"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		s.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(lines + "\n"); err != nil {
		s.t.Fatal(err)
	}
}

func (s *shell) read(name string) string {
	b, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		s.t.Fatalf("%s: %v\ntranscript:\n%q", name, err, s.transcript())
	}
	return string(b)
}

// checkCleanedUp fails if the widget left its fifo directory behind.
func (s *shell) checkCleanedUp() {
	s.t.Helper()
	left, err := os.ReadDir(filepath.Join(s.dir, "run"))
	if err != nil {
		s.t.Fatal(err)
	}
	for _, e := range left {
		s.t.Errorf("left behind in XDG_RUNTIME_DIR: %s", e.Name())
	}
}

func (s *shell) transcript() string {
	b, _ := os.ReadFile(filepath.Join(s.dir, "transcript"))
	return string(b)
}

// run plays steps (see testdata/driver.zsh) after the first prompt.
func (s *shell) run(steps ...string) {
	s.t.Helper()
	args := append([]string{"-f", "../testdata/driver.zsh", s.dir, s.zsh, "expect:> "}, steps...)
	out, err := exec.Command(s.zsh, args...).CombinedOutput()
	if err != nil {
		log, _ := os.ReadFile(filepath.Join(s.dir, "log"))
		s.t.Fatalf("driver: %v %s\ntranscript:\n%q\nrx log:\n%s", err, out, s.transcript(), log)
	}
}

// typeAndEdit types line, then presses Ctrl-X Ctrl-X.
func typeAndEdit(line string) []string {
	return []string{"key:" + line, "key:\x18\x18"}
}

// accept presses Enter and waits for the command to be recorded.
func (s *shell) accept() []string {
	return []string{"key:\n", "file:" + filepath.Join(s.dir, "ran")}
}

func req(fields ...string) string {
	for i := range fields {
		fields[i] = proto.Escape(fields[i])
	}
	return strings.Join(fields, "\t")
}

func TestWidgetProtocol(t *testing.T) {
	s := fake(t,
		req("INFO", "fx", "__complete", "_CLAP_COMPLETE_INDEX"),
		req("INFO", "cobrafix", "__complete", "_CLAP_COMPLETE_INDEX"),
		req("INFO", "clapfix", "__complete", "_CLAP_COMPLETE_INDEX"),
		req("COMPLETE", "fixture "),
		req("COMPLETE", "fx al"),
		req("DONE", "13", "fixture alpha"),
	)
	s.run(append(typeAndEdit("fixture b"), s.accept()...)...)

	if got := s.read("args"); got != "edit --shell zsh --cursor 9 -- fixture b\n" {
		t.Errorf("rx args = %q", got)
	}
	if got := s.read("resp.1"); got != "I\tfixture\t_fixture\t\nEND\n" {
		t.Errorf("INFO fx = %q", got)
	}
	if got := s.read("resp.2"); got != "I\t\t_cobrafix\t__complete\nEND\n" {
		t.Errorf("INFO cobrafix = %q", got)
	}
	if got := s.read("resp.3"); got != "I\t\t_clapfix\t_CLAP_COMPLETE_INDEX\nEND\n" {
		t.Errorf("INFO clapfix = %q", got)
	}
	comp := s.read("resp.4")
	for _, want := range []string{"C\talpha\talpha  -- first host\t", "C\tbeta\t", "\nEND\n"} {
		if !strings.Contains(comp, want) {
			t.Errorf("COMPLETE missing %q:\n%s", want, comp)
		}
	}
	// Completion through the alias filters by the typed prefix.
	if comp := s.read("resp.5"); !strings.Contains(comp, "C\talpha\t") || strings.Contains(comp, "beta") {
		t.Errorf("COMPLETE via alias = %q", comp)
	}
	if got := s.read("ran"); got != "fixture alpha\n" {
		t.Errorf("ran %q", got)
	}
	if tr := s.transcript(); strings.Contains(tr, "done") {
		t.Errorf("job notification leaked to the terminal:\n%q", tr)
	}
	s.checkCleanedUp()
}

// DONE with the run field runs the command without Enter being pressed;
// without it the command only goes back into the prompt.
func TestWidgetRun(t *testing.T) {
	s := fake(t, req("DONE", "13", "fixture alpha", "run"))
	s.run(append(typeAndEdit("fixture b"), "file:"+filepath.Join(s.dir, "ran"))...)
	if got := s.read("ran"); got != "fixture alpha\n" {
		t.Errorf("ran %q", got)
	}
	s.checkCleanedUp()

	s = fake(t, req("DONE", "13", "fixture alpha"))
	s.run(append(typeAndEdit("fixture b"), "sleep:0.5")...)
	if _, err := os.Stat(filepath.Join(s.dir, "ran")); err == nil {
		t.Errorf("plain DONE ran the command: %q", s.read("ran"))
	}
}

// zsh has a single coprocess; the widget must not replace the user's.
func TestWidgetKeepsUserCoproc(t *testing.T) {
	s := fake(t, req("CANCEL"))
	s.rc("coproc cat\nusecoproc() { print -p hello; local x; read -p x; ran $x }")
	s.run(append(typeAndEdit("usecoproc"), "sleep:0.3", "key:\n", "file:"+filepath.Join(s.dir, "ran"))...)
	if got := s.read("ran"); got != "hello\n" {
		t.Errorf("ran %q", got)
	}
}

func TestWidgetEscaping(t *testing.T) {
	// Each value goes rx → zsh (unescaped into BUFFER) and back (escaped
	// candidate), so it must survive both directions intact.
	vals := []string{`echofix a\cb`, "echofix tab\there", `echofix back\\slash\n`, `echofix \x41\e`}
	var reqs []string
	for _, v := range vals {
		reqs = append(reqs, req("COMPLETE", v))
	}
	s := fake(t, append(reqs, req("CANCEL"))...)
	s.run(append(typeAndEdit("echofix"), "file:"+filepath.Join(s.dir, fmt.Sprintf("resp.%d", len(vals))), "sleep:0.2")...)
	for i, v := range vals {
		want := fmt.Sprintf("C\t%s\t", proto.Escape(v))
		if got := s.read(fmt.Sprintf("resp.%d", i+1)); !strings.HasPrefix(got, want) {
			t.Errorf("value %q: response %q, want prefix %q", v, got, want)
		}
	}
}

func TestWidgetMessageAndLargeLists(t *testing.T) {
	s := fake(t, req("COMPLETE", "msgfix "), req("COMPLETE", "bigfix "), req("CANCEL"))
	s.run(append(typeAndEdit("msgfix"), "file:"+filepath.Join(s.dir, "resp.2"), "sleep:0.3")...)
	if got := s.read("resp.1"); !strings.Contains(got, "M\tremote host name\n") {
		t.Errorf("message response = %q", got)
	}
	if n := strings.Count(s.read("resp.2"), "\nC\t") + 1; n != 1500 {
		t.Errorf("got %d of 1500 candidates", n)
	}
	tr := s.transcript()
	for _, bad := range []string{"remote host name", "do you wish", "v1499"} {
		if strings.Contains(tr, bad) {
			t.Errorf("%q leaked to the terminal:\n%q", bad, tr)
		}
	}
}

// After cancel or an rx crash, the buffer and cursor must be unchanged and
// nothing may be printed over the prompt.
func TestWidgetRestoresBuffer(t *testing.T) {
	for name, script := range map[string][]string{
		"cancel":             {req("CANCEL")},
		"crash":              {"DIE"},
		"crash mid-request":  {"DIEAFTER " + req("COMPLETE", "bigfix ")},
		"crash after result": {req("COMPLETE", "fixture "), "DIE"},
	} {
		t.Run(name, func(t *testing.T) {
			s := fake(t, script...)
			// Cursor goes back two characters before Ctrl-X Ctrl-X; "XY" typed
			// afterwards must land there.
			steps := append([]string{"key:fixture beta", "key:\x02\x02"}, typeAndEdit("")...)
			steps = append(steps, "sleep:0.3", "key:XY")
			s.run(append(steps, s.accept()...)...)
			if got := s.read("ran"); got != "fixture beXYta\n" {
				t.Errorf("ran %q", got)
			}
			if tr := s.transcript(); strings.Contains(tr, "broken pipe") || strings.Contains(tr, "done") {
				t.Errorf("noise on terminal:\n%q", tr)
			}
			s.checkCleanedUp()
		})
	}
}

// The widget is bound in every keymap, so vi mode enabled after loading rx
// (the usual .zshrc order problem) still works, and rx-bind rebinds.
func TestWidgetKeymaps(t *testing.T) {
	for name, extra := range map[string]string{
		"vi insert":   "bindkey -v",
		"vi command":  "bindkey -v",
		"rx-bind key": "bindkey -e; rx-bind '^Xr'",
		// rx init bakes the config's key into _rx_key; RX_KEY overrides it.
		"config key":  "bindkey -e; _rx_key='^Xr'; rx-bind",
		"RX_KEY wins": "bindkey -e; _rx_key='^Xe'; RX_KEY='^Xr'; rx-bind",
	} {
		t.Run(name, func(t *testing.T) {
			s := fake(t, req("DONE", "13", "fixture alpha"))
			s.rc(extra + "\nKEYTIMEOUT=20")
			steps := []string{"key:fixture b"}
			switch name {
			case "vi command":
				steps = append(steps, "key:\x1b", "sleep:0.4", "key:\x18\x18")
			case "rx-bind key", "config key", "RX_KEY wins":
				steps = append(steps, "key:\x18r")
			default:
				steps = append(steps, "key:\x18\x18")
			}
			s.run(append(steps, "sleep:0.3", "key:\r", "file:"+filepath.Join(s.dir, "ran"))...)
			if got := s.read("ran"); got != "fixture alpha\n" {
				t.Errorf("ran %q", got)
			}
		})
	}
}

// Running the widget must not change keymaps: prompt themes such as
// starship hook zle-keymap-select and break when it fires unexpectedly.
func TestWidgetKeepsKeymap(t *testing.T) {
	s := fake(t, req("CANCEL"))
	s.rc(`zle-keymap-select() { print -r -- $KEYMAP >> ` + s.dir + `/keymaps }; zle -N zle-keymap-select`)
	s.run(append(typeAndEdit("fixture b"), "sleep:0.3", "key:\n", "file:"+filepath.Join(s.dir, "ran"))...)
	if b, err := os.ReadFile(filepath.Join(s.dir, "keymaps")); err == nil {
		t.Errorf("zle-keymap-select fired: %q", b)
	}
}

// Failures are shown below the prompt instead of silently doing nothing.
func TestWidgetErrorMessages(t *testing.T) {
	tests := []struct {
		name   string
		script []string
		line   string
		rc     string
		want   string
	}{
		{"rx error", []string{req("ERROR", "boom: no such thing")}, "fixture b", "", "rx: boom: no such thing"},
		{"rx crash", []string{"DIE"}, "fixture b", "", "rx: exited unexpectedly"},
		{"empty prompt", nil, "", "", "rx: nothing to edit"},
		{"missing binary", nil, "fixture b", "_rx_bin=/nonexistent/rx", "rx: binary not found: /nonexistent/rx"},
		{"no temp dir", nil, "fixture b", "XDG_RUNTIME_DIR=/nonexistent", "rx: cannot create a temporary directory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := fake(t, tt.script...)
			if tt.rc != "" {
				s.rc(tt.rc)
			}
			s.run(append(typeAndEdit(tt.line), "expect:"+tt.want, "key:\n")...)
		})
	}
}

// rx-search runs `rx search` on the buffer, which may be empty, through the
// same loop as rx-edit. It is bound only when a search key is configured.
func TestWidgetSearch(t *testing.T) {
	for _, tt := range []struct {
		name, rc string
		script   []string
		want     string
	}{
		{"accept", "_rx_search_key='^R'; rx-bind", []string{req("DONE", "13", "fixture alpha")}, "fixture alpha\n"},
		{"RX_SEARCH_KEY", "RX_SEARCH_KEY='^Xs'; rx-bind", []string{req("DONE", "13", "fixture alpha")}, "fixture alpha\n"},
		{"run", "_rx_search_key='^R'; rx-bind", []string{req("DONE", "13", "fixture alpha", "run")}, "fixture alpha\n"},
		{"cancel", "_rx_search_key='^R'; rx-bind", []string{req("CANCEL")}, "fixture b\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := fake(t, tt.script...)
			s.rc(tt.rc)
			k := "\x12"
			if tt.name == "RX_SEARCH_KEY" {
				k = "\x18s"
			}
			steps := []string{"key:fixture b", "key:" + k}
			if tt.name == "run" {
				steps = append(steps, "file:"+filepath.Join(s.dir, "ran"))
			} else {
				steps = append(steps, "sleep:0.3", "key:\r", "file:"+filepath.Join(s.dir, "ran"))
			}
			s.run(steps...)
			if got := s.read("args"); got != "search --shell zsh --cursor 9 -- fixture b\n" {
				t.Errorf("rx args = %q", got)
			}
			if got := s.read("ran"); got != tt.want {
				t.Errorf("ran %q, want %q", got, tt.want)
			}
			s.checkCleanedUp()
		})
	}

	// An empty prompt is searched too.
	s := fake(t, req("DONE", "13", "fixture alpha"))
	s.rc("_rx_search_key='^R'; rx-bind")
	s.run(append([]string{"key:\x12", "sleep:0.3"}, s.accept()...)...)
	if got := s.read("args"); got != "search --shell zsh --cursor 0 -- \n" {
		t.Errorf("empty prompt: rx args = %q", got)
	}

	// Without a search key, Ctrl-R stays zsh's own search.
	s = fake(t, req("DONE", "13", "fixture alpha"))
	s.rc("bindkey -e")
	s.run("key:\x12", "expect:bck-i-search", "key:\x07", "sleep:0.2")
	if _, err := os.Stat(filepath.Join(s.dir, "args")); err == nil {
		t.Error("rx ran without a search key")
	}
}

// rx-search writes the session's commands to $HISTFILE first, so rx sees
// them, unless zsh already writes them as they run.
func TestWidgetSearchFlushesHistory(t *testing.T) {
	for _, tt := range []struct {
		opts string
		want bool
	}{{"", true}, {"setopt incappendhistory", true}} {
		s := fake(t, req("CANCEL"))
		fakeRx, _ := filepath.Abs("../testdata/fake-rx")
		s.write("rx", "#!/bin/sh\ncat \"$RX_HISTFILE\" >\"$RX_OUT/hist-at-start\" 2>/dev/null\nexec "+fakeRx+" \"$@\"\n")
		if err := os.Chmod(filepath.Join(s.dir, "rx"), 0o755); err != nil {
			t.Fatal(err)
		}
		s.rc("HISTSIZE=100 SAVEHIST=100\n" + tt.opts + "\n_rx_bin=" + s.dir + "/rx; _rx_search_key='^R'; rx-bind")
		// Wait for the next prompt: a key sent while the command still runs
		// reaches the tty in canonical mode, where ^R is reprint and never
		// gets to zle.
		s.run(append(append([]string{"key:fixture one"}, s.accept()...), "expect:> ", "key:\x12", "file:"+filepath.Join(s.dir, "args"), "sleep:0.2")...)
		if got := s.read("hist-at-start"); strings.Contains(got, "fixture one") != tt.want {
			t.Errorf("%q: history when rx started = %q", tt.opts, got)
		}
		if got := s.read("hist-at-start"); strings.Count(got, "fixture one") > 1 {
			t.Errorf("%q: written twice: %q", tt.opts, got)
		}
	}
}

// rx-edit flushes the session's commands to $HISTFILE too, so rx's
// history candidates include them and FORGET can reload the file.
func TestWidgetEditFlushesHistory(t *testing.T) {
	s := fake(t, req("CANCEL"))
	fakeRx, _ := filepath.Abs("../testdata/fake-rx")
	s.write("rx", "#!/bin/sh\ncat \"$RX_HISTFILE\" >\"$RX_OUT/hist-at-start\" 2>/dev/null\nexec "+fakeRx+" \"$@\"\n")
	if err := os.Chmod(filepath.Join(s.dir, "rx"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.rc("HISTSIZE=100 SAVEHIST=100\n_rx_bin=" + s.dir + "/rx")
	s.run(append(append([]string{"key:fixture one"}, s.accept()...), append([]string{"expect:> "}, append(typeAndEdit("fixture b"), "file:"+filepath.Join(s.dir, "args"), "sleep:0.2")...)...)...)
	if got := s.read("hist-at-start"); strings.Count(got, "fixture one") != 1 {
		t.Errorf("history when rx started = %q", got)
	}
}

// FORGET drops lines rx deleted from $HISTFILE from zsh's history list
// too, so Up doesn't bring them back, without losing the session's other
// commands, whichever way zsh writes its history.
func TestWidgetForget(t *testing.T) {
	for _, opts := range []string{"", "setopt incappendhistory", "setopt sharehistory", "setopt extendedhistory"} {
		t.Run(opts, func(t *testing.T) {
			s := fake(t, req("FORGET", "fixture gone", "fixture gone2"), req("CANCEL"))
			fakeRx, _ := filepath.Abs("../testdata/fake-rx")
			// rx deletes the lines from the file before it sends FORGET.
			s.write("rx", "#!/bin/sh\ngrep -v 'fixture gone' \"$RX_HISTFILE\" >\"$RX_HISTFILE.new\"; mv \"$RX_HISTFILE.new\" \"$RX_HISTFILE\"\nexec "+fakeRx+" \"$@\"\n")
			if err := os.Chmod(filepath.Join(s.dir, "rx"), 0o755); err != nil {
				t.Fatal(err)
			}
			s.write("hist", "fixture old\nfixture gone2\n")
			s.rc("HISTSIZE=100 SAVEHIST=100\n" + opts + "\nfc -R\n_rx_bin=" + s.dir + "/rx; _rx_search_key='^R'; rx-bind")
			var steps []string
			for _, c := range []string{"fixture one", "fixture two", "fixture gone"} {
				steps = append(steps, "key:"+c, "key:\n", "expect:> ")
			}
			steps = append(steps, "key:\x12", "file:"+filepath.Join(s.dir, "resp.1"), "sleep:0.3",
				// Up recalls the last command left: "fixture gone" is gone.
				"key:\x1b[A", "key:\n", "expect:> ",
				"key:fc -ln 1 >| "+s.dir+"/mem", "key:\n", "file:"+filepath.Join(s.dir, "mem"), "sleep:0.2",
				// A second FORGET, and a command after it, which zsh must
				// still save when it exits.
				"key:fixture after", "key:\n", "expect:> ", "key:\x12", "sleep:0.5",
				"key:exit\n", "sleep:0.5")
			s.run(steps...)
			if got := s.read("resp.1"); got != "END\n" {
				t.Errorf("FORGET response = %q", got)
			}
			ran := strings.Split(strings.TrimSpace(s.read("ran")), "\n")
			if len(ran) < 4 || ran[3] != "fixture two" {
				t.Errorf("Up recalled the wrong command: ran %q", ran)
			}
			mem := s.read("mem")
			for _, want := range []string{"fixture old", "fixture one", "fixture two"} {
				if !strings.Contains(mem, want) {
					t.Errorf("history list lost %q:\n%s", want, mem)
				}
			}
			if strings.Contains(mem, "fixture gone") {
				t.Errorf("history list still has the deleted lines:\n%s", mem)
			}
			hist := s.read("hist")
			// fixture two ran twice, the second time recalled with Up.
			for want, n := range map[string]int{"fixture old": 1, "fixture one": 1, "fixture two": 2, "fixture after": 1} {
				if got := strings.Count(hist, want+"\n"); got != n {
					t.Errorf("history file after exit has %q %d times, want %d:\n%s", want, got, n, hist)
				}
			}
			if strings.Contains(hist, "fixture gone") {
				t.Errorf("deleted lines written back on exit:\n%s", hist)
			}
		})
	}
}

// TestWidgetEndToEnd drives the real rx binary: open the editor on
// "fixture b", filter the shell's completion to alpha and pick it with
// Ctrl-N, accept and run.
func TestWidgetEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("zsh"); err != nil {
		t.Skip("zsh not installed")
	}
	bin := filepath.Join(t.TempDir(), "rx")
	build := exec.Command("go", "build", "-o", bin, "../../../cmd/rx")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	s := newShell(t, bin)
	s.write(".zshenv", "export XDG_CACHE_HOME="+s.dir+"/cache XDG_CONFIG_HOME="+s.dir+"/config\n")
	steps := append(typeAndEdit("fixture b"),
		"expect:first host", // the shell's completion reached the editor
		"key:alp",
		"key:\x0e", // typing selects only an exact match; Ctrl-N picks alpha
		"expect:alpha",
		"key:\r",
	)
	s.run(append(steps, s.accept()...)...)
	if got := s.read("ran"); got != "fixture alpha\n" {
		t.Errorf("ran %q", got)
	}

	// Tabbing through every slot, including value-less flags, must keep the
	// editor responsive (it used to deadlock on the first such flag).
	s = newShell(t, bin)
	s.write(".zshenv", "export XDG_CACHE_HOME="+s.dir+"/cache XDG_CONFIG_HOME="+s.dir+"/config\n")
	steps = append(typeAndEdit(`fixture tag -a "0.0.0" -m "0.0.0"`), "expect:tab/s-tab")
	for range 12 {
		steps = append(steps, "key:\t", "sleep:0.1")
	}
	steps = append(steps, "key:\r")
	s.run(append(steps, s.accept()...)...)
	if got := s.read("ran"); got != "fixture tag -a 0.0.0 -m 0.0.0\n" {
		t.Errorf("after tabbing ran %q", got)
	}

	// Esc Esc cancels and keeps the buffer.
	s = newShell(t, bin)
	s.write(".zshenv", "export XDG_CACHE_HOME="+s.dir+"/cache XDG_CONFIG_HOME="+s.dir+"/config\n")
	steps = append(typeAndEdit("fixture b"), "expect:first host", "key:x", "key:\x1b", "sleep:0.2", "key:\x1b", "sleep:0.3")
	s.run(append(steps, s.accept()...)...)
	if got := s.read("ran"); got != "fixture b\n" {
		t.Errorf("after cancel ran %q", got)
	}

	// History search: pick a line, or open it in the editor, which still
	// gets the shell's completion.
	search := func() *shell {
		s := newShell(t, bin)
		s.write(".zshenv", "export XDG_CACHE_HOME="+s.dir+"/cache XDG_CONFIG_HOME="+s.dir+"/config\n")
		s.write("hist", ": 1700000000:0;fixture beta\n: 1700000100:0;ls -la\n")
		s.rc("_rx_search_key='^R'; rx-bind")
		return s
	}
	s = search()
	steps = []string{"key:\x12", "expect:2/2", "key:bet", "expect:1/2", "key:\r", "sleep:0.3"}
	s.run(append(steps, s.accept()...)...)
	if got := s.read("ran"); got != "fixture beta\n" {
		t.Errorf("search ran %q", got)
	}
	s = search()
	steps = []string{"key:\x12", "expect:2/2", "key:bet", "expect:1/2", "key:\t", "expect:first host", "key:alp", "key:\x0e", "expect:alpha", "key:\r", "sleep:0.3"}
	s.run(append(steps, s.accept()...)...)
	if got := s.read("ran"); got != "fixture alpha\n" {
		t.Errorf("search then edit ran %q", got)
	}

	// Alt-X deletes from history, the file and zsh's history list: in
	// search the picked line, every copy of it; in the editor the lines
	// behind the picked value.
	forget := func(hist string, steps ...string) (file, mem string) {
		t.Helper()
		s := search()
		s.write("hist", hist)
		s.rc("HISTSIZE=100 SAVEHIST=100; setopt extendedhistory; fc -R")
		// Cancelling the editor puts its buffer back; Ctrl-U clears it.
		steps = append(steps, "key:\x1b", "sleep:0.2", "key:\x1b", "sleep:0.3",
			"key:\x15fc -ln 1 >| "+s.dir+"/mem\n", "file:"+filepath.Join(s.dir, "mem"), "sleep:0.2")
		s.run(steps...)
		return s.read("hist"), s.read("mem")
	}
	file, mem := forget(": 1700000000:0;fixture beta\n: 1700000100:0;ls -la\n: 1700000200:0;fixture beta\n",
		"key:\x12", "expect:2/2", "key:bet", "expect:1/2", "key:\x1bx", "expect:0/1")
	if strings.Contains(file, "fixture beta") || !strings.Contains(file, "ls -la") {
		t.Errorf("search delete: history file\n%s", file)
	}
	if strings.Contains(mem, "fixture beta") || !strings.Contains(mem, "ls -la") {
		t.Errorf("search delete: history list\n%s", mem)
	}
	file, mem = forget(": 1700000000:0;fixture beta\n: 1700000100:0;fixture gamma\n: 1700000200:0;fixture gamma | cat\n",
		append(typeAndEdit("fixture b"), "expect:first host", "key:gam", "key:\x0e", "key:\x1bx", "expect:deleted 2 history lines")...)
	if strings.Contains(file, "gamma") || !strings.Contains(file, "fixture beta") {
		t.Errorf("editor delete: history file\n%s", file)
	}
	if strings.Contains(mem, "gamma") || !strings.Contains(mem, "fixture beta") {
		t.Errorf("editor delete: history list\n%s", mem)
	}
}
