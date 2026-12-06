package tui

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/amimof/rx/internal/highlight"
)

// Parts of the editor that a theme styles.
const (
	// RoleHead is the command word in the preview.
	RoleHead = "head"
	// RoleFlag is a flag name in the preview and the "+ flag" slot.
	RoleFlag = "flag"
	// RoleValue is a flag's value in the preview.
	RoleValue = "value"
	// RoleArg is a positional argument in the preview.
	RoleArg = "arg"
	// RoleSel is the selected candidate in the list.
	RoleSel = "sel"
	// RoleSpinner is the spinner shown while candidates load.
	RoleSpinner = "spinner"
	// RoleDim is secondary text: descriptions, status and the help line.
	RoleDim = "dim"
	// RoleErr is an error message.
	RoleErr = "err"
	// RoleBorder is the box around the editor.
	RoleBorder = "border"
	// RolePrompt is the symbol before the command in the editor and
	// before the search in history search.
	RolePrompt = "prompt"
	// RoleInputPrompt is the symbol before what the user types in the
	// editor.
	RoleInputPrompt = "input-prompt"
	// RoleFocus is the separator between the focused flag and its value,
	// drawn on the active slot's highlight.
	RoleFocus = "focus"
	// RoleLink is a slot linked to the focused one in the preview.
	RoleLink = "link"
	// RoleMatch marks the characters a history search matched, on top of
	// their highlighting.
	RoleMatch = "match"
	// RoleSelLine is the background of the selected row of a list, and of
	// the slot being edited in the editor's command line.
	RoleSelLine = "sel-line"
	// RoleUpdate is a newer release, shown after the version on the
	// bottom border.
	RoleUpdate = "update"
)

// Roles of the syntax highlighting of commands in history search, one per
// highlight.Kind.
const (
	RoleHlCommand    = "hl-command"
	RoleHlPrecommand = "hl-precommand"
	RoleHlKeyword    = "hl-keyword"
	RoleHlOption     = "hl-option"
	RoleHlString     = "hl-string"
	RoleHlVariable   = "hl-variable"
	RoleHlSubst      = "hl-subst"
	RoleHlOperator   = "hl-operator"
	RoleHlRedirect   = "hl-redirect"
	RoleHlAssign     = "hl-assign"
	RoleHlGlob       = "hl-glob"
	RoleHlComment    = "hl-comment"
)

// hlRoles maps each highlight kind to its role.
var hlRoles = map[highlight.Kind]string{
	highlight.Command:    RoleHlCommand,
	highlight.Precommand: RoleHlPrecommand,
	highlight.Keyword:    RoleHlKeyword,
	highlight.Option:     RoleHlOption,
	highlight.String:     RoleHlString,
	highlight.Variable:   RoleHlVariable,
	highlight.Subst:      RoleHlSubst,
	highlight.Operator:   RoleHlOperator,
	highlight.Redirect:   RoleHlRedirect,
	highlight.Assign:     RoleHlAssign,
	highlight.Glob:       RoleHlGlob,
	highlight.Comment:    RoleHlComment,
}

// Style is how a part of the editor is drawn. Colors are an ANSI color
// number, "0" to "255", or a hex color, "#rgb" or "#rrggbb"; empty leaves
// the terminal's color.
type Style struct {
	Fg, Bg                                  string
	Bold, Italic, Faint, Underline, Reverse bool
}

// Theme maps roles to styles.
type Theme map[string]Style

// DefaultTheme returns the default theme.
func DefaultTheme() Theme {
	return Theme{
		RoleHead:    {Bold: true},
		RoleFlag:    {Fg: "4"},
		RoleValue:   {Fg: "2"},
		RoleArg:     {Fg: "3"},
		RoleSel:     {Fg: "6", Bold: true},
		RoleSpinner: {Fg: "2"},
		RoleDim:     {Faint: true},
		RoleErr:     {Fg: "1"},
		RoleBorder:  {Fg: "240", Faint: true},
		RolePrompt:  {Fg: "2", Bold: true},
		RoleFocus:   {},

		RoleInputPrompt: {Bold: true},
		RoleLink:        {Underline: true},
		RoleMatch:       {Bold: true, Underline: true},
		RoleSelLine:     {Bg: "236"},
		RoleUpdate:      {Fg: "2"},
		// After zsh-syntax-highlighting's defaults.
		RoleHlCommand:    {Fg: "2"},
		RoleHlPrecommand: {Fg: "2", Underline: true},
		RoleHlKeyword:    {Fg: "3", Bold: true},
		RoleHlOption:     {Fg: "4"},
		RoleHlString:     {Fg: "3"},
		RoleHlVariable:   {Fg: "6"},
		RoleHlSubst:      {Fg: "5"},
		RoleHlOperator:   {Bold: true},
		RoleHlRedirect:   {Fg: "5"},
		RoleHlAssign:     {Fg: "6"},
		RoleHlGlob:       {Fg: "4", Bold: true},
		RoleHlComment:    {Fg: "8"},
	}
}

// Validate reports unknown roles and invalid colors.
func (t Theme) Validate() error {
	known := DefaultTheme()
	roles := make([]string, 0, len(t))
	for r := range t {
		roles = append(roles, r)
	}
	sort.Strings(roles)
	for _, r := range roles {
		if _, ok := known[r]; !ok {
			return fmt.Errorf("theme: unknown role %q", r)
		}
		s := t[r]
		for _, c := range []struct{ attr, v string }{{"fg", s.Fg}, {"bg", s.Bg}} {
			if c.v != "" && !validColor(c.v) {
				return fmt.Errorf("theme.%s.%s: invalid color %q (want 0-255 or #rrggbb)", r, c.attr, c.v)
			}
		}
	}
	return nil
}

// validColor reports whether c is an ANSI color number or a hex color.
func validColor(c string) bool {
	if hex, ok := strings.CutPrefix(c, "#"); ok {
		if len(hex) != 3 && len(hex) != 6 {
			return false
		}
		_, err := strconv.ParseUint(hex, 16, 32)
		return err == nil
	}
	n, err := strconv.Atoi(c)
	return err == nil && n >= 0 && n <= 255
}

// style returns s as a lipgloss style drawn by r.
func (s Style) style(r *lipgloss.Renderer) lipgloss.Style {
	st := r.NewStyle().
		Bold(s.Bold).Italic(s.Italic).Faint(s.Faint).
		Underline(s.Underline).Reverse(s.Reverse)
	if s.Fg != "" {
		st = st.Foreground(lipgloss.Color(s.Fg))
	}
	if s.Bg != "" {
		st = st.Background(lipgloss.Color(s.Bg))
	}
	return st
}
