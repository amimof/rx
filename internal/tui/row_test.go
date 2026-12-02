package tui

import (
	"io"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/cellbuf"
	"github.com/muesli/termenv"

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

func TestEdge(t *testing.T) {
	f := frame{st: newStyles(lipgloss.NewRenderer(io.Discard), nil)}
	for _, tt := range []struct {
		n           int
		label, want string
	}{
		{10, "3/12", "├─── 3/12 ─┤"},
		{8, "3/12", "├─ 3/12 ─┤"},
		{7, "3/12", "├───────┤"}, // too narrow for the label
		{5, "", "├─────┤"},
	} {
		if got := ansi.Strip(f.edge("├", "┤", tt.n, tt.label)); got != tt.want {
			t.Errorf("edge(%d, %q) = %q, want %q", tt.n, tt.label, got, tt.want)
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
