package tui

import (
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/cellbuf"
	"github.com/muesli/termenv"

	"github.com/amimof/rx/internal/highlight"
	"github.com/amimof/rx/internal/history"
	"github.com/amimof/rx/internal/spec"
	"github.com/amimof/rx/plugins"
)

// colorEditor gives h 256-color styles and a 60 column terminal.
func colorEditor(h *harness) {
	r := lipgloss.NewRenderer(io.Discard)
	r.SetColorProfile(termenv.ANSI256)
	h.m.st = newStyles(r, nil)
	h.m.width = 60
}

// activeText returns the characters on the active slot's background in the
// command lines above the input line, in order.
func activeText(t *testing.T, h *harness) string {
	t.Helper()
	view := h.m.View()
	bg := styleOf(h.m.st.active).Bg
	if bg == nil {
		t.Fatal("no active background; use colorEditor")
	}
	buf := cells(view, h.m.width)
	var b strings.Builder
	for y, l := range strings.Split(ansi.Strip(view), "\n") {
		if strings.Contains(l, "▏") {
			break
		}
		for x := range h.m.width {
			if c := buf.Cell(x, y); c != nil && sameColor(c.Style.Bg, bg) {
				b.WriteRune(c.Rune)
			}
		}
	}
	return b.String()
}

// rowLine returns the y of the view's list row containing text, and the
// line without styles.
func rowLine(t *testing.T, view, text string) (int, string) {
	t.Helper()
	lines := strings.Split(ansi.Strip(view), "\n")
	seen := false
	for y, l := range lines {
		if !seen {
			// Rows come after the search line, which ends with "▏".
			seen = strings.Contains(l, "▏")
			continue
		}
		if strings.Contains(l, text) {
			return y, l
		}
	}
	t.Fatalf("no row with %q:\n%s", text, ansi.Strip(view))
	return 0, ""
}

// The editor's list is drawn like history search's: the selected row has
// a background to the border and keeps its colors, matched characters are
// marked, the description follows the value and the sources are at the far
// right.
func TestEditorRows(t *testing.T) {
	h := newHarness(t, "curl -H x", nil)
	colorEditor(h)
	h.m.cands = map[string]*row{}
	h.m.merge("production", "", "history", 2, 0)
	h.m.merge("production", "", "shell", 0, 2)
	h.m.merge("alpha", "first host", "shell", 0, 0)
	h.m.merge("beta", "second", "shell", 0, 1)
	h.m.merge("longdesc", strings.Repeat("very long description ", 10), "spec", 0, 3)
	h.m.filter()
	h.m.sel = h.m.rowIndex("alpha")

	view := h.m.View()
	buf := cells(view, 60)
	selBg := styleOf(h.m.st.selLine).Bg
	selFg := styleOf(h.m.st.sel).Fg
	if selBg == nil || selFg == nil {
		t.Fatalf("reference colors: sel-line bg %v, sel fg %v", selBg, selFg)
	}

	// The selected row: marker in sel, value in its own color, background
	// from the marker to the border.
	y, l := rowLine(t, view, "> alpha")
	x := ansi.StringWidth(l[:strings.Index(l, "> alpha")])
	if c := buf.Cell(x, y).Style; !sameColor(c.Fg, selFg) {
		t.Errorf("marker fg = %v, want %v", c.Fg, selFg)
	}
	if c := buf.Cell(x+2, y).Style; c.Fg != nil {
		t.Errorf("selected value fg = %v, want the default", c.Fg)
	}
	for col := x; col < 58; col++ {
		if !sameColor(buf.Cell(col, y).Style.Bg, selBg) {
			t.Errorf("selected row: no background at column %d", col)
			break
		}
	}
	if !strings.Contains(l, "> alpha  first host") {
		t.Errorf("description doesn't follow the value: %q", l)
	}

	// Sources end in the last column before the border, on every row.
	for _, tt := range []struct{ row, right string }{
		{"alpha", "[shell]"}, {"beta", "[shell]"}, {"production", "[history,shell]"}, {"longdesc", "[spec]"},
	} {
		y, l := rowLine(t, view, tt.row)
		if !strings.HasSuffix(strings.TrimSuffix(l, "│"), tt.right+" ") {
			t.Errorf("%s: sources not at the right edge: %q", tt.row, l)
		}
		if tt.row != "alpha" && buf.Cell(4, y).Style.Bg != nil {
			t.Errorf("%s: unselected row has a background", tt.row)
		}
	}
	// A long description is cut short, the sources stay.
	if _, l := rowLine(t, view, "longdesc"); !strings.Contains(l, "…") || !strings.Contains(l, "[spec]") {
		t.Errorf("long description: %q", l)
	}

	// Matched characters are marked.
	h.keys(typ("alp"))
	view = h.m.View()
	buf = cells(view, 60)
	y, l = rowLine(t, view, "alpha")
	x = ansi.StringWidth(l[:strings.Index(l, "alpha")])
	for i, want := range []bool{true, true, true, false, false} {
		if got := buf.Cell(x+i, y).Style.UlStyle != cellbuf.NoUnderline; got != want {
			t.Errorf("%q underlined %v, want %v", "alpha"[i], got, want)
		}
	}
}

// A separator with the count of listed out of all candidates divides the
// search line from the list.
func TestEditorSeparator(t *testing.T) {
	sep := func(h *harness) (string, []string) {
		t.Helper()
		lines := strings.Split(ansi.Strip(h.m.View()), "\n")
		for i, l := range lines {
			if strings.Contains(l, "▏") {
				if ansi.StringWidth(lines[i+1]) != ansi.StringWidth(lines[0]) {
					t.Errorf("separator %q is not as wide as the box", lines[i+1])
				}
				return lines[i+1], lines
			}
		}
		t.Fatalf("no search line:\n%s", strings.Join(lines, "\n"))
		return "", nil
	}
	h := newHarness(t, "curl -H x", nil)
	h.m.width = 60
	h.m.cands = map[string]*row{}
	for _, v := range []string{"alpha", "beta", "gamma", "delta"} {
		h.m.merge(v, "", "spec", 0, 0)
	}
	h.m.filter()
	if s, lines := sep(h); !strings.HasPrefix(s, "├") || !strings.HasSuffix(s, "─ 4/4 ─┤") {
		t.Errorf("separator %q:\n%s", s, strings.Join(lines, "\n"))
	}
	h.keys(typ("gam"))
	if s, _ := sep(h); !strings.HasSuffix(s, "─ 1/4 ─┤") {
		t.Errorf("after typing: separator %q", s)
	}
	h.m.cands = map[string]*row{}
	h.m.query = ""
	h.m.filter()
	s, lines := sep(h)
	at := slices.Index(lines, s)
	if !strings.HasSuffix(s, "─ 0/0 ─┤") || !strings.Contains(lines[at+1], "no candidates") {
		t.Errorf("no candidates: separator %q:\n%s", s, strings.Join(lines, "\n"))
	}
}

// The slot being edited is on the selected row's background in the command
// line, the other slots aren't, and the separator names the slot.
func TestEditorActiveSlot(t *testing.T) {
	h := newHarness(t, "kubectl get pods -n production -o wide", nil)
	colorEditor(h)
	h.focusKey("namespace")
	if got := activeText(t, h); got != "-n production" {
		t.Errorf("highlighted = %q, want the -n slot", got)
	}
	lines := strings.Split(ansi.Strip(h.m.View()), "\n")
	if !strings.HasPrefix(lines[1], "│ kubectl get pods -n production -o wide") {
		t.Errorf("command line:\n%s", strings.Join(lines, "\n"))
	}
	if !strings.HasPrefix(lines[3], "├─ --namespace ") {
		t.Errorf("separator doesn't name the slot:\n%s", strings.Join(lines, "\n"))
	}

	// A picked value shows in the slot, highlighted.
	h.keys(key(tea.KeyDown))
	v := h.m.value()
	if v == "" || v == "production" {
		t.Fatalf("picked %q; want a candidate other than the current value (rows %d)", v, len(h.m.rows))
	}
	if got := activeText(t, h); got != "-n "+v {
		t.Errorf("after picking %q: highlighted = %q", v, got)
	}

	// The "+ flag" slot is highlighted as a placeholder.
	h.m.focus = len(h.m.cmd.Slots)
	h.m.refocus()
	if got := activeText(t, h); got != "+flag" {
		t.Errorf("+ flag: highlighted = %q", got)
	}

	// A narrow terminal keeps the count and cuts the slot's name.
	h.focusKey("namespace")
	h.m.width = 20
	lines = strings.Split(ansi.Strip(h.m.View()), "\n")
	i := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "├─ ") })
	if i < 0 || !strings.Contains(lines[i], "…") || !strings.HasSuffix(lines[i], "/"+strconv.Itoa(len(h.m.cands))+" ─┤") {
		t.Errorf("narrow separator:\n%s", strings.Join(lines, "\n"))
	}
}

// editorCell returns the cell style of the first character of text in the
// editor's command line.
func editorCell(t *testing.T, h *harness, text string) cellbuf.Style {
	t.Helper()
	view := h.m.View()
	l := strings.Split(ansi.Strip(view), "\n")[1]
	i := strings.Index(l, text)
	if i < 0 {
		t.Fatalf("no %q in command line %q", text, l)
	}
	return cells(view, h.m.width).Cell(ansi.StringWidth(l[:i]), 1).Style
}

// The command line is highlighted by syntax like history search, with the
// slot states on top.
func TestEditorHighlight(t *testing.T) {
	h := newHarness(t, `kubectl get pods -n "$NS" -l app=web -o wide`, nil)
	colorEditor(h)
	h.m.width = 90
	h.focusKey("namespace")
	fg := func(k highlight.Kind) ansi.Color { return styleOf(h.m.st.hl[k]).Fg }
	bg := styleOf(h.m.st.active).Bg
	for _, tt := range []struct {
		text   string
		fg, bg ansi.Color
	}{
		{"kubectl", fg(highlight.Command), nil},
		{"get", nil, nil},
		{"-n", fg(highlight.Option), bg},
		{`"`, fg(highlight.String), bg},
		{"$NS", fg(highlight.Variable), bg},
		{"-l", fg(highlight.Option), nil},
	} {
		c := editorCell(t, h, tt.text)
		if !sameColor(c.Fg, tt.fg) || !sameColor(c.Bg, tt.bg) {
			t.Errorf("%q: fg %v bg %v, want fg %v bg %v", tt.text, c.Fg, c.Bg, tt.fg, tt.bg)
		}
	}
	if got := ansi.Strip(h.m.preview()); got != `kubectl get pods -n "$NS" -l app=web -o wide` {
		t.Errorf("preview text = %q", got)
	}

	// The theme's highlighting roles apply.
	option := fg(highlight.Option)
	r := lipgloss.NewRenderer(io.Discard)
	r.SetColorProfile(termenv.ANSI256)
	h.m.st = newStyles(r, Theme{RoleHlOption: {Fg: "9"}})
	if c := editorCell(t, h, "-l"); !sameColor(c.Fg, styleOf(h.m.st.hl[highlight.Option]).Fg) || sameColor(c.Fg, option) {
		t.Errorf("themed option fg = %v", c.Fg)
	}

	// A linked slot keeps its colors and is underlined.
	h = gitHarness(t, "git tag -a v0.1.0 -m v0.1.0", "tagname")
	colorEditor(h)
	h.keys(key(tea.KeyCtrlQ))
	if len(h.m.linked) != 1 {
		t.Fatalf("linked %v", h.m.linked)
	}
	view := h.m.View()
	l := strings.Split(ansi.Strip(view), "\n")[1]
	c := cells(view, h.m.width).Cell(ansi.StringWidth(l[:strings.LastIndex(l, "v0.1.0")]), 1).Style
	if c.UlStyle == cellbuf.NoUnderline || c.Bg != nil {
		t.Errorf("linked slot: underline %v bg %v", c.UlStyle, c.Bg)
	}

	// An unfinished quote doesn't break the line.
	h = newHarness(t, "echo x", nil)
	colorEditor(h)
	h.keys(typ(`'abc`))
	if got := ansi.Strip(h.m.preview()); !strings.Contains(got, `'abc`) {
		t.Errorf("preview with an open quote = %q", got)
	}
}

func TestEdge(t *testing.T) {
	f := frame{st: newStyles(lipgloss.NewRenderer(io.Discard), nil)}
	for _, tt := range []struct {
		n                 int
		lead, label, want string
	}{
		{10, "", "3/12", "├─── 3/12 ─┤"},
		{8, "", "3/12", "├─ 3/12 ─┤"},
		{7, "", "3/12", "├───────┤"}, // too narrow for the label
		{5, "", "", "├─────┤"},
		{20, "url", "3/12", "├─ url ─────── 3/12 ─┤"},
		{12, "url", "", "├─ url ──────┤"},
		// The label wins: the lead is cut, then left out.
		{14, "namespace", "3/12", "├─ na… ─ 3/12 ─┤"},
		{12, "namespace", "3/12", "├───── 3/12 ─┤"},
	} {
		got := ansi.Strip(f.edge("├", "┤", tt.n, tt.lead, tt.label))
		if got != tt.want || ansi.StringWidth(got) != tt.n+2 {
			t.Errorf("edge(%d, %q, %q) = %q, want %q", tt.n, tt.lead, tt.label, got, tt.want)
		}
	}
}

// A zoomed list is drawn the same way.
func TestEditorZoomRows(t *testing.T) {
	es, _ := history.ReadZsh(strings.NewReader(": 1:0;curl https://example.com:9090/a\n: 2:0;curl https://other.org:8443/b\n"))
	reg := spec.NewRegistry()
	if err := reg.LoadFS(plugins.FS, ""); err != nil {
		t.Fatal(err)
	}
	h := zoomHarness(t, history.Build(es, spec.Classifier{Specs: reg}))
	colorEditor(h)
	h.keys(key(tea.KeyTab), key(tea.KeyTab), key(tea.KeyDown))
	view := h.m.View()
	y, l := rowLine(t, view, "> ")
	if !strings.HasSuffix(strings.TrimSuffix(l, "│"), "] ") {
		t.Errorf("zoomed row has no sources at the right: %q", l)
	}
	if bg := cells(view, 60).Cell(10, y).Style.Bg; !sameColor(bg, styleOf(h.m.st.selLine).Bg) {
		t.Errorf("zoomed selected row: bg %v", bg)
	}
}
