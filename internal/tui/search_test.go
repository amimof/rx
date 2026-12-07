package tui

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/cellbuf"
	"github.com/muesli/termenv"

	"github.com/amimof/rx/internal/highlight"
	"github.com/amimof/rx/internal/history"
)

var searchNow = time.Unix(1700100000, 0)

// searchLines are history lines, most recent first, as Index.Commands
// returns them.
func searchLines() []history.Line {
	return []history.Line{
		{Cmd: "git status", Count: 9, Last: searchNow.Add(-2 * time.Minute).Unix(), Score: 4},
		{Cmd: "kubectl get pods -n production", Count: 3, Last: searchNow.Add(-3 * time.Hour).Unix(), Score: 2},
		{Cmd: "for f in a b; do\necho $f\ndone", Count: 1, Last: searchNow.Add(-50 * time.Hour).Unix(), Score: 1},
		{Cmd: "kubectl logs my-pod -n production", Count: 1, Last: searchNow.Add(-30 * 24 * time.Hour).Unix(), Score: 0.7},
		{Cmd: "make test", Count: 1, Score: 0.7},
	}
}

func newTestSearch(query string) *Search {
	return newSearch(SearchOptions{Lines: searchLines(), Query: query, Now: searchNow},
		newStyles(lipgloss.NewRenderer(os.Stderr), nil))
}

func (s *Search) press(ks ...tea.KeyMsg) {
	for _, k := range ks {
		s.Update(k)
	}
}

func (s *Search) rowCmds() []string {
	var out []string
	for _, r := range s.rows {
		out = append(out, r.line.Cmd)
	}
	return out
}

func TestSearchFilter(t *testing.T) {
	s := newTestSearch("")
	if got := s.rowCmds(); len(got) != 5 || got[0] != "git status" || got[4] != "make test" {
		t.Fatalf("no query: rows %q", got)
	}
	s.press(typ("kgp"))
	if got := s.rowCmds(); len(got) != 2 || got[0] != "kubectl get pods -n production" {
		t.Fatalf("kgp: rows %q", got)
	}
	if s.picked() != "kubectl get pods -n production" {
		t.Fatalf("kgp: picked %q", s.picked())
	}
	s.press(key(tea.KeyBackspace), key(tea.KeyBackspace), key(tea.KeyBackspace))
	if s.query != "" || len(s.rows) != 5 {
		t.Fatalf("after backspaces: query %q, %d rows", s.query, len(s.rows))
	}
	// The buffer the picker opens with is the query.
	if got := newTestSearch("echo").rowCmds(); len(got) != 1 || !strings.HasPrefix(got[0], "for f") {
		t.Fatalf("initial query: rows %q", got)
	}
}

func TestSearchRanking(t *testing.T) {
	// Equal matches rank by frecency, then keep the recency order.
	s := newSearch(SearchOptions{Lines: []history.Line{
		{Cmd: "ls /tmp", Score: 1},
		{Cmd: "ls /var", Score: 3},
		{Cmd: "ls /etc", Score: 1},
	}}, newStyles(lipgloss.NewRenderer(os.Stderr), nil))
	s.press(typ("ls"))
	if got := strings.Join(s.rowCmds(), ","); got != "ls /var,ls /tmp,ls /etc" {
		t.Fatalf("rows %s", got)
	}
}

func TestSearchKeys(t *testing.T) {
	for _, tt := range []struct {
		name string
		keys []tea.KeyMsg
		want SearchOutcome
	}{
		{"accept", []tea.KeyMsg{key(tea.KeyEnter)}, SearchOutcome{Line: "git status"}},
		{"down accept", []tea.KeyMsg{key(tea.KeyDown), key(tea.KeyEnter)}, SearchOutcome{Line: "kubectl get pods -n production"}},
		{"up stops at the top", []tea.KeyMsg{key(tea.KeyDown), key(tea.KeyUp), key(tea.KeyUp), key(tea.KeyEnter)}, SearchOutcome{Line: "git status"}},
		{"down stops at the bottom", []tea.KeyMsg{typ("make"), key(tea.KeyDown), key(tea.KeyCtrlN), key(tea.KeyEnter)}, SearchOutcome{Line: "make test"}},
		{"run", []tea.KeyMsg{typ("make"), key(tea.KeyCtrlE)}, SearchOutcome{Line: "make test", Run: true}},
		{"edit", []tea.KeyMsg{typ("logs"), key(tea.KeyTab)}, SearchOutcome{Line: "kubectl logs my-pod -n production", Edit: true}},
		{"no match keeps the query", []tea.KeyMsg{typ("zzz"), key(tea.KeyEnter)}, SearchOutcome{Line: "zzz"}},
		{"cancel", []tea.KeyMsg{typ("git"), key(tea.KeyCtrlC)}, SearchOutcome{Cancelled: true}},
		{"esc clears, then cancels", []tea.KeyMsg{typ("git"), key(tea.KeyEsc), key(tea.KeyEsc)}, SearchOutcome{Cancelled: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestSearch("")
			s.press(tt.keys...)
			if !s.quitting || s.outcome != tt.want {
				t.Fatalf("quitting %v, outcome %+v, want %+v", s.quitting, s.outcome, tt.want)
			}
			if s.View() != "" {
				t.Fatal("view after quitting should be empty")
			}
		})
	}
	s := newTestSearch("")
	s.press(typ("git"), key(tea.KeyEsc))
	if s.quitting || s.query != "" {
		t.Fatalf("first esc: quitting %v, query %q", s.quitting, s.query)
	}
	s.press(typ("git"), key(tea.KeyCtrlU))
	if s.quitting || s.query != "" || len(s.rows) != 5 {
		t.Fatalf("ctrl+u: quitting %v, query %q", s.quitting, s.query)
	}
	// Enter with nothing to pick does nothing.
	empty := newSearch(SearchOptions{}, newStyles(lipgloss.NewRenderer(os.Stderr), nil))
	empty.press(key(tea.KeyEnter))
	if empty.quitting {
		t.Fatal("accepted an empty line")
	}
}

func TestSearchCustomKeys(t *testing.T) {
	keys := DefaultSearchKeys()
	keys[ActEdit] = []string{"ctrl+x"}
	s := newSearch(SearchOptions{Lines: searchLines(), Keys: keys}, newStyles(lipgloss.NewRenderer(os.Stderr), nil))
	s.press(key(tea.KeyTab))
	if s.quitting {
		t.Fatal("tab is unbound")
	}
	s.press(key(tea.KeyCtrlX))
	if !s.outcome.Edit {
		t.Fatalf("outcome %+v", s.outcome)
	}
}

// TestSearchDelete checks that alt+x deletes the selected line through
// Delete, and drops it from the list, keeping the selection in place.
func TestSearchDelete(t *testing.T) {
	var deleted []string
	var fail error
	s := newTestSearch("")
	s.o.Delete = func(line string) error {
		if fail != nil {
			return fail
		}
		deleted = append(deleted, line)
		return nil
	}
	del := func() {
		t.Helper()
		_, cmd := s.Update(alt("x"))
		if cmd == nil {
			t.Fatal("alt+x returned no command")
		}
		s.Update(cmd())
	}
	s.press(key(tea.KeyDown))
	del()
	if got := s.rowCmds(); len(got) != 4 || got[1] != "for f in a b; do\necho $f\ndone" || s.sel != 1 {
		t.Fatalf("after deleting row 1: rows %q, sel %d", got, s.sel)
	}
	if len(s.o.Lines) != 4 || len(s.cmds) != 4 {
		t.Fatalf("%d lines, %d cmds left", len(s.o.Lines), len(s.cmds))
	}
	// With a query, and on the last row.
	s.press(typ("make"))
	del()
	if len(s.rows) != 0 || s.sel != 0 {
		t.Fatalf("after deleting the only match: rows %q, sel %d", s.rowCmds(), s.sel)
	}
	if want := []string{"kubectl get pods -n production", "make test"}; strings.Join(deleted, ",") != strings.Join(want, ",") {
		t.Fatalf("deleted %q, want %q", deleted, want)
	}
	// Nothing to delete: no command.
	if _, cmd := s.Update(alt("x")); cmd != nil {
		t.Fatal("alt+x with no rows returned a command")
	}
	// A failure keeps the line and shows the error until the next key.
	s.press(key(tea.KeyCtrlU))
	fail = io.ErrUnexpectedEOF
	del()
	if len(s.rows) != 3 || !strings.Contains(ansi.Strip(s.View()), "delete from history: unexpected EOF") {
		t.Fatalf("after a failure: rows %q\n%s", s.rowCmds(), ansi.Strip(s.View()))
	}
	s.press(key(tea.KeyDown))
	if strings.Contains(ansi.Strip(s.View()), "unexpected EOF") {
		t.Fatal("error still shown after a key")
	}
	if !strings.Contains(ansi.Strip(s.View()), "M-x delete") {
		t.Fatalf("legend lacks M-x delete:\n%s", ansi.Strip(s.View()))
	}
}

func TestSearchView(t *testing.T) {
	s := newTestSearch("")
	s.Update(tea.WindowSizeMsg{Width: 60, Height: 40})
	s.press(key(tea.KeyDown), key(tea.KeyDown))
	view := ansi.Strip(s.View())
	for _, want := range []string{
		"> for f in a b; do↵ echo $f↵ done",
		"git status", "2m", "3h", "2d", "4w",
		"↑↓ pick", "tab edit",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
	// As in fzf: the input line first, then the separator with the count,
	// then the list. The picked command isn't shown above.
	lines := strings.Split(view, "\n")
	if strings.TrimRight(lines[1], " │") != "│ ▏" || !strings.HasPrefix(lines[2], "├─ history ─") || !strings.HasSuffix(lines[2], "─ 5/5 ─┤") {
		t.Errorf("input line and separator:\n%s", view)
	}
	if !strings.Contains(lines[3], "git status") {
		t.Errorf("list doesn't follow the separator:\n%s", view)
	}
	s.o.Prompt = DefaultPrompt
	s.press(typ("git"))
	if l := strings.Split(ansi.Strip(s.View()), "\n")[1]; strings.TrimRight(l, " │") != "│ "+DefaultPrompt+" git▏" {
		t.Errorf("prompt line = %q", l)
	}
	s.press(key(tea.KeyCtrlU))
	for _, l := range lines {
		if ansi.StringWidth(l) != 60 {
			t.Errorf("line %q is %d wide", l, ansi.StringWidth(l))
		}
	}

	s.press(typ("zzz"))
	if view := ansi.Strip(s.View()); !strings.Contains(view, "(no matches)") || !strings.Contains(view, "─ 0/5 ─┤") {
		t.Errorf("no matches:\n%s", view)
	}

	// A short terminal drops list rows and the legend first.
	s = newTestSearch("")
	s.Update(tea.WindowSizeMsg{Width: 60, Height: 6})
	if n := strings.Count(s.View(), "\n") + 1; n != 6 {
		t.Errorf("height 6: view has %d lines:\n%s", n, ansi.Strip(s.View()))
	}
}

func TestSearchPaint(t *testing.T) {
	s := newTestSearch("")
	for _, line := range []string{
		"kubectl get pods -n production | grep web && echo $(date +%s)",
		"for f in a b; do\necho $f\ndone",
		"echo 'unterminated",
		"echo 'héllo wörld' # ü",
	} {
		if got := ansi.Strip(s.paint(line, nil, false, false)); got != line {
			t.Errorf("paint(%q) = %q", line, got)
		}
		want := strings.ReplaceAll(line, "\n", "↵ ")
		if got := ansi.Strip(s.paint(line, map[int]bool{1: true, 7: true}, true, true)); got != want {
			t.Errorf("paint(%q) on one line = %q", line, got)
		}
	}
}

// colorSearch returns a search drawn with 256 colors.
func colorSearch(query string, theme Theme) *Search {
	r := lipgloss.NewRenderer(io.Discard)
	r.SetColorProfile(termenv.ANSI256)
	s := newSearch(SearchOptions{Lines: searchLines(), Query: query, Now: searchNow, Shell: "zsh", Theme: theme}, newStyles(r, theme))
	s.Update(tea.WindowSizeMsg{Width: 60, Height: 40})
	return s
}

// styleOf returns the cell style lipgloss style st draws text with.
func styleOf(st lipgloss.Style) cellbuf.Style {
	return cells(st.Render("x"), 1).Cell(0, 0).Style
}

// cellAt returns the cell style of the first character of text on the
// first line of the view that contains text after skipping lines up to and
// including the line containing after ("" for none).
func cellAt(t *testing.T, view, after, text string) cellbuf.Style {
	t.Helper()
	lines := strings.Split(ansi.Strip(view), "\n")
	buf := cells(view, 60)
	seen := after == ""
	for y, l := range lines {
		if !seen {
			seen = strings.Contains(l, after)
			continue
		}
		if i := strings.Index(l, text); i >= 0 {
			return buf.Cell(ansi.StringWidth(l[:i]), y).Style
		}
	}
	t.Fatalf("no %q after %q in view:\n%s", text, after, ansi.Strip(view))
	return cellbuf.Style{}
}

func sameColor(a, b ansi.Color) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ar, ag, ab, aa := a.RGBA()
	br, bg, bb, ba := b.RGBA()
	return ar == br && ag == bg && ab == bb && aa == ba
}

func TestSearchHighlight(t *testing.T) {
	s := colorSearch("", nil)
	s.press(key(tea.KeyDown)) // select "kubectl get pods -n production"
	view := s.View()
	command, option := styleOf(s.st.hl[highlight.Command]), styleOf(s.st.hl[highlight.Option])
	selBg := styleOf(s.st.selLine).Bg
	if command.Fg == nil || option.Fg == nil || selBg == nil || sameColor(command.Fg, option.Fg) {
		t.Fatalf("reference colors: command %v, option %v, sel-line bg %v", command.Fg, option.Fg, selBg)
	}

	// Rows are highlighted; the selected one has the background, others
	// don't.
	for _, tt := range []struct {
		text string
		fg   ansi.Color
		bg   ansi.Color
	}{
		{"git", command.Fg, nil},
		{"kubectl get", command.Fg, selBg},
		{"-n production", option.Fg, selBg},
		{"production  ", nil, selBg},
		{"3h", styleOf(s.st.dim).Fg, selBg},
		{"echo $f", command.Fg, nil},
		{"$f", styleOf(s.st.hl[highlight.Variable]).Fg, nil},
	} {
		c := cellAt(t, view, "─ history ─", tt.text)
		if !sameColor(c.Fg, tt.fg) || !sameColor(c.Bg, tt.bg) {
			t.Errorf("%q: fg %v bg %v, want fg %v bg %v", tt.text, c.Fg, c.Bg, tt.fg, tt.bg)
		}
	}
	// The background runs to the border.
	lines := strings.Split(ansi.Strip(view), "\n")
	buf := cells(view, 60)
	for y, l := range lines {
		if strings.Contains(l, "> kubectl get") {
			for x := 2; x < 58; x++ {
				if !sameColor(buf.Cell(x, y).Style.Bg, selBg) {
					t.Errorf("selected row: no background at column %d", x)
					break
				}
			}
		}
	}

	// Matched characters are marked on top of their color.
	s = colorSearch("kgp", nil)
	c := cellAt(t, s.View(), "─ history ─", "kubectl")
	if c.UlStyle == cellbuf.NoUnderline || !sameColor(c.Fg, command.Fg) {
		t.Errorf("matched k: underline %v fg %v, want underlined in %v", c.UlStyle, c.Fg, command.Fg)
	}
	if c := cellAt(t, s.View(), "─ history ─", "ubectl"); c.UlStyle != cellbuf.NoUnderline {
		t.Errorf("unmatched u is underlined")
	}

	// The theme sets the colors.
	s = colorSearch("", Theme{RoleHlOption: {Fg: "9"}})
	want := styleOf(s.st.hl[highlight.Option]).Fg
	if c := cellAt(t, s.View(), "─ history ─", "-n"); !sameColor(c.Fg, want) || sameColor(want, option.Fg) {
		t.Errorf("themed option fg = %v, want %v", c.Fg, want)
	}
}

func TestAgeLabel(t *testing.T) {
	for _, tt := range []struct {
		ago  time.Duration
		want string
	}{
		{10 * time.Second, "now"},
		{5 * time.Minute, "5m"},
		{3 * time.Hour, "3h"},
		{2 * 24 * time.Hour, "2d"},
		{30 * 24 * time.Hour, "4w"},
		{400 * 24 * time.Hour, "1y"},
	} {
		if got := ageLabel(searchNow.Add(-tt.ago).Unix(), searchNow); got != tt.want {
			t.Errorf("ageLabel(%v ago) = %q, want %q", tt.ago, got, tt.want)
		}
	}
	if got := ageLabel(0, searchNow); got != "" {
		t.Errorf("no time = %q", got)
	}
}
