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

// paintText renders text with the highlighting kinds, one per byte, or
// plain if kinds is nil. Matched bytes get the match style on top, and on
// the selected row every character gets its background. With oneLine,
// newlines are shown as ↵.
func (st styles) paintText(text string, kinds []highlight.Kind, matched map[int]bool, sel, oneLine bool) string {
	style := func(k highlight.Kind, hit bool) lipgloss.Style {
		s, ok := st.hl[k]
		if !ok {
			s = st.plain
		}
		if hit {
			s = st.match.Inherit(s)
		}
		return st.onRow(sel)(s)
	}
	kindAt := func(b int) highlight.Kind {
		if kinds == nil {
			return highlight.None
		}
		return kinds[b]
	}
	// Runs of characters with the same kind and match are rendered
	// together. A character's kind and match are those of its first byte.
	// Newlines end a run, since lipgloss pads multi-line text into a block.
	var sb, run strings.Builder
	var runKind highlight.Kind
	runHit := false
	flush := func() {
		if run.Len() > 0 {
			sb.WriteString(style(runKind, runHit).Render(run.String()))
			run.Reset()
		}
	}
	for b, c := range text {
		if c == '\n' {
			flush()
			if oneLine {
				sb.WriteString(style(highlight.None, false).Render("↵ "))
			} else {
				sb.WriteByte('\n')
			}
			continue
		}
		if run.Len() > 0 && (kindAt(b) != runKind || matched[b] != runHit) {
			flush()
		}
		runKind, runHit = kindAt(b), matched[b]
		run.WriteRune(c)
	}
	flush()
	return sb.String()
}
