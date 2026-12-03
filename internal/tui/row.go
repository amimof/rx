package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/amimof/rx/internal/highlight"
)

// Rows of the editor's candidate list and of history search are drawn
// alike: a "> " marker on the selected row, which has a background across
// the whole width, matched characters marked, and a dimmed note (the
// candidate's sources, the line's age) right-aligned at the far edge.

// onRow returns a function that puts a style on the selected row, if sel,
// by adding the row's background.
func (st styles) onRow(sel bool) func(lipgloss.Style) lipgloss.Style {
	return func(s lipgloss.Style) lipgloss.Style {
		if sel {
			return s.Inherit(st.selLine)
		}
		return s
	}
}

// listRow draws a list row w columns wide: the marker, left, and right
// dimmed at the far edge. left is cut short with … to leave right room.
func (st styles) listRow(w int, sel bool, left, right string) string {
	bg := st.onRow(sel)
	cursor := bg(st.plain).Render("  ")
	if sel {
		cursor = bg(st.sel).Render("> ")
	}
	out := cursor + left
	gap := 0
	if right != "" {
		out = ansi.Truncate(out, max(w-ansi.StringWidth(right)-2, 1), bg(st.plain).Render("…"))
		gap = 2
	} else if !sel {
		return out
	}
	pad := max(w-ansi.StringWidth(out)-ansi.StringWidth(right), gap)
	return out + bg(st.plain).Render(strings.Repeat(" ", pad)) + bg(st.dim).Render(right)
}

// matchSet returns the byte offsets of matched characters as a set.
func matchSet(offsets []int) map[int]bool {
	m := make(map[int]bool, len(offsets))
	for _, b := range offsets {
		m[b] = true
	}
	return m
}

// kindStyle returns the highlighting style of kind k.
func (st styles) kindStyle(k highlight.Kind) lipgloss.Style {
	if s, ok := st.hl[k]; ok {
		return s
	}
	return st.plain
}

// paintText renders text with the highlighting kinds, one per byte, or
// plain if kinds is nil. Matched bytes get the match style on top, and on
// the selected row every character gets its background. With oneLine,
// newlines are shown as ↵.
func (st styles) paintText(text string, kinds []highlight.Kind, matched map[int]bool, sel, oneLine bool) string {
	group := func(b int) int {
		if matched[b] {
			return 1
		}
		return 0
	}
	style := func(k highlight.Kind, g int) lipgloss.Style {
		s := st.kindStyle(k)
		if g == 1 {
			s = st.match.Inherit(s)
		}
		return st.onRow(sel)(s)
	}
	return st.paintRuns(text, kinds, group, style, oneLine)
}

// paintRuns renders text with the highlighting kinds, one per byte, or
// plain if kinds is nil. group sorts bytes into groups, such as matched or
// not, and style draws a kind in a group. Runs of characters with the same
// kind and group are rendered together; a character's kind and group are
// those of its first byte. Newlines end a run, since lipgloss pads
// multi-line text into a block. With oneLine, they are shown as ↵.
func (st styles) paintRuns(text string, kinds []highlight.Kind, group func(b int) int, style func(highlight.Kind, int) lipgloss.Style, oneLine bool) string {
	kindAt := func(b int) highlight.Kind {
		if b >= len(kinds) {
			return highlight.None
		}
		return kinds[b]
	}
	var sb, run strings.Builder
	var runKind highlight.Kind
	runGroup := 0
	flush := func() {
		if run.Len() > 0 {
			sb.WriteString(style(runKind, runGroup).Render(run.String()))
			run.Reset()
		}
	}
	for b, c := range text {
		if c == '\n' {
			flush()
			if oneLine {
				sb.WriteString(style(highlight.None, group(b)).Render("↵ "))
			} else {
				sb.WriteByte('\n')
			}
			continue
		}
		k, g := kindAt(b), group(b)
		if run.Len() > 0 && (k != runKind || g != runGroup) {
			flush()
		}
		runKind, runGroup = k, g
		run.WriteRune(c)
	}
	flush()
	return sb.String()
}
