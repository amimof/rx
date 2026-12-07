package config

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/amimof/rx/internal/spec"
	"github.com/amimof/rx/internal/tui"
)

// home points the config directory at a fresh directory and clears RX_*
// variables that would override the file.
func home(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	for _, e := range os.Environ() {
		if k, _, _ := strings.Cut(e, "="); strings.HasPrefix(k, "RX_") {
			t.Setenv(k, "")
			os.Unsetenv(k)
		}
	}
	return dir
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDefaults(t *testing.T) {
	home(t)
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if c.Key != DefaultKey || c.Log != "" || c.File != "" || c.Prompt != tui.DefaultPrompt {
		t.Fatalf("config = %+v", c)
	}
	if !slices.Equal(c.Keys[tui.ActAccept], []string{"enter"}) || !slices.Equal(c.Keys[tui.ActRun], []string{"ctrl+e"}) {
		t.Fatalf("accept = %v, run = %v", c.Keys[tui.ActAccept], c.Keys[tui.ActRun])
	}
}

func TestFileAndEnv(t *testing.T) {
	dir := home(t)
	write(t, filepath.Join(dir, "rx", "config.yaml"), `
key: "^[e"
log: ~/rx.log
keys:
  accept: [ctrl+j]
  drop: []
`)
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if c.Key != "^[e" || c.Log != filepath.Join(dir, "rx.log") {
		t.Fatalf("key %q, log %q", c.Key, c.Log)
	}
	if !slices.Equal(c.Keys[tui.ActAccept], []string{"ctrl+j"}) || len(c.Keys[tui.ActDrop]) != 0 {
		t.Fatalf("keys = %v", c.Keys)
	}
	// Actions the file doesn't mention keep their defaults.
	if !slices.Equal(c.Keys[tui.ActCancel], []string{"ctrl+c"}) {
		t.Fatalf("cancel = %v", c.Keys[tui.ActCancel])
	}

	t.Setenv("RX_KEY", "^Xr")
	t.Setenv("RX_KEYS_NEXT_SLOT", "tab,ctrl+b")
	t.Setenv("RX_KEYS_RUN", "ctrl+r")
	t.Setenv("RX_KEYS_QUOTE", "alt+'")
	if c, err = Load(""); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.Keys[tui.ActQuote], []string{"alt+'"}) {
		t.Fatalf("env: quote %v", c.Keys[tui.ActQuote])
	}
	if c.Key != "^Xr" || !slices.Equal(c.Keys[tui.ActNextSlot], []string{"tab", "ctrl+b"}) {
		t.Fatalf("env: key %q, next-slot %v", c.Key, c.Keys[tui.ActNextSlot])
	}
	if !slices.Equal(c.Keys[tui.ActRun], []string{"ctrl+r"}) {
		t.Fatalf("env: run %v", c.Keys[tui.ActRun])
	}
}

func TestSearch(t *testing.T) {
	dir := home(t)
	c, err := Load("")
	if err != nil || c.SearchKey != "" || !slices.Equal(c.SearchKeys[tui.ActEdit], []string{"tab"}) {
		t.Fatalf("defaults: search key %q, keys %v, err %v", c.SearchKey, c.SearchKeys, err)
	}
	write(t, filepath.Join(dir, "rx", "config.yaml"), `
search:
  key: "^R"
  keys:
    edit: [ctrl+x]
    run: []
`)
	if c, err = Load(""); err != nil {
		t.Fatal(err)
	}
	if c.SearchKey != "^R" || !slices.Equal(c.SearchKeys[tui.ActEdit], []string{"ctrl+x"}) || len(c.SearchKeys[tui.ActRun]) != 0 {
		t.Fatalf("file: search key %q, keys %v", c.SearchKey, c.SearchKeys)
	}
	// The editor's keys are separate: tab still moves between slots.
	if !slices.Equal(c.Keys[tui.ActNextSlot], []string{"tab"}) || !slices.Equal(c.SearchKeys[tui.ActAccept], []string{"enter"}) {
		t.Fatalf("next-slot %v, search accept %v", c.Keys[tui.ActNextSlot], c.SearchKeys[tui.ActAccept])
	}
	t.Setenv("RX_SEARCH_KEY", "^[r")
	t.Setenv("RX_SEARCH_KEYS_EDIT", "ctrl+o,alt+e")
	if c, err = Load(""); err != nil {
		t.Fatal(err)
	}
	if c.SearchKey != "^[r" || !slices.Equal(c.SearchKeys[tui.ActEdit], []string{"ctrl+o", "alt+e"}) {
		t.Fatalf("env: search key %q, edit %v", c.SearchKey, c.SearchKeys[tui.ActEdit])
	}
}

// TestDeleteKeys checks the delete action in both keymaps: alt+x by
// default, set separately in each.
func TestDeleteKeys(t *testing.T) {
	dir := home(t)
	c, err := Load("")
	if err != nil || !slices.Equal(c.Keys[tui.ActDelete], []string{"alt+x"}) || !slices.Equal(c.SearchKeys[tui.ActDelete], []string{"alt+x"}) {
		t.Fatalf("defaults: delete %v, search delete %v, err %v", c.Keys[tui.ActDelete], c.SearchKeys[tui.ActDelete], err)
	}
	write(t, filepath.Join(dir, "rx", "config.yaml"), "keys: { delete: [ctrl+k] }\nsearch: { keys: { delete: [] } }\n")
	if c, err = Load(""); err != nil || !slices.Equal(c.Keys[tui.ActDelete], []string{"ctrl+k"}) || len(c.SearchKeys[tui.ActDelete]) != 0 {
		t.Fatalf("file: delete %v, search delete %v, err %v", c.Keys[tui.ActDelete], c.SearchKeys[tui.ActDelete], err)
	}
	t.Setenv("RX_SEARCH_KEYS_DELETE", "alt+d")
	if c, err = Load(""); err != nil || !slices.Equal(c.SearchKeys[tui.ActDelete], []string{"alt+d"}) {
		t.Fatalf("env: search delete %v, err %v", c.SearchKeys[tui.ActDelete], err)
	}
}

func TestPrompt(t *testing.T) {
	dir := home(t)
	write(t, filepath.Join(dir, "rx", "config.yaml"), "prompt: '$'\n")
	c, err := Load("")
	if err != nil || c.Prompt != "$" {
		t.Fatalf("prompt %q, err %v", c.Prompt, err)
	}
	// An empty prompt turns the symbol off rather than restoring the default.
	write(t, filepath.Join(dir, "rx", "config.yaml"), "prompt: ''\n")
	if c, err = Load(""); err != nil || c.Prompt != "" {
		t.Fatalf("empty prompt %q, err %v", c.Prompt, err)
	}
	t.Setenv("RX_PROMPT", ">")
	if c, err = Load(""); err != nil || c.Prompt != ">" {
		t.Fatalf("env prompt %q, err %v", c.Prompt, err)
	}
}

func TestColorscheme(t *testing.T) {
	dir := home(t)
	c, err := Load("")
	if err != nil || c.Colorscheme != tui.DefaultScheme || !reflect.DeepEqual(c.Theme, tui.DefaultTheme()) {
		t.Fatalf("default colorscheme %q, err %v", c.Colorscheme, err)
	}
	nord, _ := tui.Scheme("nord")
	// The theme's roles override the scheme's.
	write(t, filepath.Join(dir, "rx", "config.yaml"), "colorscheme: nord\ntheme:\n  border: { fg: 8 }\n")
	if c, err = Load(""); err != nil {
		t.Fatal(err)
	}
	if c.Theme[tui.RoleFlag] != nord[tui.RoleFlag] || c.Theme[tui.RoleBorder] != (tui.Style{Fg: "8"}) {
		t.Fatalf("flag %+v, border %+v", c.Theme[tui.RoleFlag], c.Theme[tui.RoleBorder])
	}
	t.Setenv("RX_COLORSCHEME", "gruvbox")
	gruvbox, _ := tui.Scheme("gruvbox")
	if c, err = Load(""); err != nil || c.Colorscheme != "gruvbox" || c.Theme[tui.RoleFlag] != gruvbox[tui.RoleFlag] {
		t.Fatalf("env colorscheme %q, err %v", c.Colorscheme, err)
	}
	t.Setenv("RX_COLORSCHEME", "solarized")
	if _, err = Load(""); err == nil || !strings.Contains(err.Error(), "catppuccin") {
		t.Fatalf("unknown colorscheme: err %v", err)
	}
}

func TestInputPrompt(t *testing.T) {
	dir := home(t)
	c, err := Load("")
	if err != nil || c.InputPrompt != tui.DefaultInputPrompt {
		t.Fatalf("default input prompt %q, err %v", c.InputPrompt, err)
	}
	write(t, filepath.Join(dir, "rx", "config.yaml"), "input_prompt: '>'\n")
	if c, err = Load(""); err != nil || c.InputPrompt != ">" || c.Prompt != tui.DefaultPrompt {
		t.Fatalf("input prompt %q, prompt %q, err %v", c.InputPrompt, c.Prompt, err)
	}
	write(t, filepath.Join(dir, "rx", "config.yaml"), "input_prompt: ''\n")
	if c, err = Load(""); err != nil || c.InputPrompt != "" {
		t.Fatalf("empty input prompt %q, err %v", c.InputPrompt, err)
	}
	t.Setenv("RX_INPUT_PROMPT", "$")
	if c, err = Load(""); err != nil || c.InputPrompt != "$" {
		t.Fatalf("env input prompt %q, err %v", c.InputPrompt, err)
	}
}

func TestRules(t *testing.T) {
	dir := home(t)
	c, err := Load("")
	if err != nil || c.Rules != tui.RulesLive {
		t.Fatalf("default rules %q, err %v", c.Rules, err)
	}
	for _, mode := range tui.RulesModes {
		write(t, filepath.Join(dir, "rx", "config.yaml"), "rules: "+mode+"\n")
		if c, err = Load(""); err != nil || c.Rules != mode {
			t.Fatalf("%s: rules %q, err %v", mode, c.Rules, err)
		}
	}
	t.Setenv("RX_RULES", "commit")
	if c, err = Load(""); err != nil || c.Rules != tui.RulesCommit {
		t.Fatalf("env rules %q, err %v", c.Rules, err)
	}
}

func TestFocus(t *testing.T) {
	dir := home(t)
	c, err := Load("")
	if err != nil || c.Focus != "" {
		t.Fatalf("default focus %q, err %v", c.Focus, err)
	}
	write(t, filepath.Join(dir, "rx", "config.yaml"), "focus: last\n")
	if c, err = Load(""); err != nil || c.Focus != spec.FocusLast {
		t.Fatalf("focus %q, err %v", c.Focus, err)
	}
	write(t, filepath.Join(dir, "rx", "config.yaml"), "")
	t.Setenv("RX_FOCUS", "last")
	if c, err = Load(""); err != nil || c.Focus != spec.FocusLast {
		t.Fatalf("env focus %q, err %v", c.Focus, err)
	}
}

func TestFocusLast(t *testing.T) {
	dir := home(t)
	c, err := Load("")
	if err != nil || !c.FocusLast {
		t.Fatalf("default focus_last %v, err %v", c.FocusLast, err)
	}
	write(t, filepath.Join(dir, "rx", "config.yaml"), "focus_last: false\n")
	if c, err = Load(""); err != nil || c.FocusLast {
		t.Fatalf("focus_last %v, err %v", c.FocusLast, err)
	}
	// The environment overrides the file.
	t.Setenv("RX_FOCUS_LAST", "true")
	if c, err = Load(""); err != nil || !c.FocusLast {
		t.Fatalf("env focus_last %v, err %v", c.FocusLast, err)
	}
	t.Setenv("RX_FOCUS_LAST", "maybe")
	if _, err = Load(""); err == nil || !strings.Contains(err.Error(), "focus_last: want true or false") {
		t.Fatalf("invalid focus_last: err %v", err)
	}
}

func TestLegend(t *testing.T) {
	dir := home(t)
	c, err := Load("")
	if err != nil || !c.Legend {
		t.Fatalf("default legend %v, err %v", c.Legend, err)
	}
	write(t, filepath.Join(dir, "rx", "config.yaml"), "legend: false\n")
	if c, err = Load(""); err != nil || c.Legend {
		t.Fatalf("legend %v, err %v", c.Legend, err)
	}
	// The environment overrides the file.
	t.Setenv("RX_LEGEND", "true")
	if c, err = Load(""); err != nil || !c.Legend {
		t.Fatalf("env legend %v, err %v", c.Legend, err)
	}
	write(t, filepath.Join(dir, "rx", "config.yaml"), "legend: maybe\n")
	t.Setenv("RX_LEGEND", "")
	os.Unsetenv("RX_LEGEND")
	if _, err = Load(""); err == nil || !strings.Contains(err.Error(), "legend: want true or false") {
		t.Fatalf("invalid legend: err %v", err)
	}
}

func TestUpdateCheck(t *testing.T) {
	dir := home(t)
	c, err := Load("")
	if err != nil || !c.UpdateCheck {
		t.Fatalf("default update_check %v, err %v", c.UpdateCheck, err)
	}
	write(t, filepath.Join(dir, "rx", "config.yaml"), "update_check: false\n")
	if c, err = Load(""); err != nil || c.UpdateCheck {
		t.Fatalf("update_check %v, err %v", c.UpdateCheck, err)
	}
	// The environment overrides the file.
	t.Setenv("RX_UPDATE_CHECK", "true")
	if c, err = Load(""); err != nil || !c.UpdateCheck {
		t.Fatalf("env update_check %v, err %v", c.UpdateCheck, err)
	}
}

func TestHeight(t *testing.T) {
	dir := home(t)
	c, err := Load("")
	if err != nil || c.Height != (tui.Height{}) {
		t.Fatalf("default height %v, err %v", c.Height, err)
	}
	write(t, filepath.Join(dir, "rx", "config.yaml"), "height: 20\n")
	if c, err = Load(""); err != nil || c.Height != (tui.Height{N: 20}) {
		t.Fatalf("height %v, err %v", c.Height, err)
	}
	write(t, filepath.Join(dir, "rx", "config.yaml"), "height: 40%\n")
	if c, err = Load(""); err != nil || c.Height != (tui.Height{N: 40, Percent: true}) {
		t.Fatalf("percent height %v, err %v", c.Height, err)
	}
	// The environment overrides the file.
	t.Setenv("RX_HEIGHT", "12")
	if c, err = Load(""); err != nil || c.Height != (tui.Height{N: 12}) {
		t.Fatalf("env height %v, err %v", c.Height, err)
	}
}

func TestComplete(t *testing.T) {
	dir := home(t)
	c, err := Load("")
	if err != nil || c.Complete != nil {
		t.Fatalf("default complete %q, err %v", c.Complete, err)
	}
	for _, tt := range []struct {
		yaml string
		want spec.Sources
	}{
		{"complete: shell\n", spec.Sources{"shell"}},
		{"complete: [history, cli]\n", spec.Sources{"history", "cli"}},
		{"complete: none\n", spec.Sources{"none"}},
	} {
		write(t, filepath.Join(dir, "rx", "config.yaml"), tt.yaml)
		if c, err = Load(""); err != nil || !slices.Equal(c.Complete, tt.want) {
			t.Fatalf("%q: complete %q, err %v", tt.yaml, c.Complete, err)
		}
	}
	t.Setenv("RX_COMPLETE", "history, spec")
	if c, err = Load(""); err != nil || !slices.Equal(c.Complete, spec.Sources{"history", "spec"}) {
		t.Fatalf("env complete %q, err %v", c.Complete, err)
	}
}

func TestTheme(t *testing.T) {
	dir := home(t)
	c, err := Load("")
	if err != nil || !reflect.DeepEqual(c.Theme, tui.DefaultTheme()) {
		t.Fatalf("default theme %v, err %v", c.Theme, err)
	}
	write(t, filepath.Join(dir, "rx", "config.yaml"), `
theme:
  flag: "#5f87ff"
  arg: 13
  sel: { fg: "#fa0", bg: 236, bold: false, underline: true }
  border: {}
  hl-command: { fg: 10, bold: true }
  sel-line: { bg: "#303030" }
`)
	if c, err = Load(""); err != nil {
		t.Fatal(err)
	}
	want := tui.DefaultTheme()
	want[tui.RoleHlCommand] = tui.Style{Fg: "10", Bold: true}
	want[tui.RoleSelLine] = tui.Style{Bg: "#303030"}
	want[tui.RoleFlag] = tui.Style{Fg: "#5f87ff"}
	want[tui.RoleArg] = tui.Style{Fg: "13"}
	want[tui.RoleSel] = tui.Style{Fg: "#fa0", Bg: "236", Underline: true}
	want[tui.RoleBorder] = tui.Style{}
	if !reflect.DeepEqual(c.Theme, want) {
		t.Fatalf("theme = %v\nwant    %v", c.Theme, want)
	}
}

func TestExplicitFile(t *testing.T) {
	dir := home(t)
	f := filepath.Join(dir, "other.yaml")
	write(t, f, "key: '^Xo'\n")
	c, err := Load(f)
	if err != nil || c.Key != "^Xo" || c.File != f {
		t.Fatalf("config %+v, err %v", c, err)
	}
	if _, err := Load(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Fatal("a missing explicit file should be an error")
	}
}

func TestInvalid(t *testing.T) {
	for _, tt := range []struct{ yaml, want string }{
		{"nope: 1\n", `unknown setting "nope"`},
		{"keys: { jump: [ctrl+j] }\n", `unknown action "jump"`},
		{"keys: { accept: [x] }\n", "used for typing"},
		{"keys: { drop: [ctrl+e] }\n", "bound to both"},
		{"keys: { yank: [ctrl+y] }\n", `unknown action "yank"`},
		{"key: [\n", "config"},
		{"theme: { nope: '1' }\n", `theme: unknown role "nope"`},
		{"theme: { hl-nope: '1' }\n", `theme: unknown role "hl-nope"`},
		{"theme: { flag: { colour: '1' } }\n", `theme.flag: unknown attribute "colour"`},
		{"theme: { flag: { bold: yes-please } }\n", "theme.flag: bold: want true or false"},
		{"theme: { flag: red }\n", `theme.flag.fg: invalid color "red"`},
		{"theme: { arg: { bg: 256 } }\n", `theme.arg.bg: invalid color "256"`},
		{"theme: { arg: [1] }\n", "theme.arg: want a color or a map"},
		{"theme: dark\n", "theme: want a map of roles"},
		{"complete: zsh\n", `complete: unknown source "zsh" (use "shell")`},
		{"complete: [auto, shell]\n", `complete: "auto" can't be combined`},
		{"complete: []\n", "complete: empty list of sources"},
		{"complete: { cobra: true }\n", "complete: want a source or a list"},
		{"focus: first\n", `focus: want last or nothing, got "first"`},
		{"rules: always\n", `rules: want one of live, commit, off, got "always"`},
		{"height: 0\n", `height: want a number of lines or a percentage up to 100%, got "0"`},
		{"height: -3\n", `height: want a number`},
		{"height: tall\n", `height: want a number`},
		{"height: 150%\n", `height: want a number`},
		{"height: 0%\n", `height: want a number`},
		{"search: { nope: 1 }\n", `unknown setting "search.nope"`},
		{"search: { keys: { link: [ctrl+q] } }\n", `search.keys: unknown action "link"`},
		{"search: { keys: { edit: [enter] } }\n", `search.keys: "enter" is bound to both accept and edit`},
		{"search: { keys: { edit: [e] } }\n", `search.keys.edit: "e" is used for typing`},
	} {
		dir := home(t)
		write(t, filepath.Join(dir, "rx", "config.yaml"), tt.yaml)
		if _, err := Load(""); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%q: err = %v, want %q", tt.yaml, err, tt.want)
		}
	}
}
