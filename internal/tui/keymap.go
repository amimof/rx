package tui

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// Editor actions that keys can be bound to.
const (
	ActAccept   = "accept"
	ActRun      = "run"
	ActCancel   = "cancel"
	ActBack     = "back"
	ActUp       = "up"
	ActDown     = "down"
	ActNextSlot = "next-slot"
	ActPrevSlot = "prev-slot"
	ActSource   = "source"
	ActDrop     = "drop"
	ActClear    = "clear"
	// ActUndo reverts the last edit, along with what rules did after it.
	ActUndo = "undo"
	// ActLink links the focused slot to the other slots with the same
	// value, so typing changes them all.
	ActLink = "link"
	// ActZoom splits the focused value into parts, e.g. the host and port
	// of a URL, to edit one at a time. Pressed again, it applies them.
	ActZoom = "zoom"
	// ActQuote cycles how the focused value is quoted: single quotes,
	// double quotes, then only if needed.
	ActQuote = "quote"
	// ActInsert loads the focused value, or the zoomed part, into the
	// search with a cursor to edit it in place. Pressed again, it applies
	// the edit.
	ActInsert = "insert"
	// ActEdit opens the slot editor on the line picked in history search.
	ActEdit = "edit"
	// ActDelete deletes from the shell's history: in history search the
	// picked line, in the editor every line that gave the focused slot the
	// selected value.
	ActDelete = "delete"
)

// Keymap maps editor actions to the keys that trigger them. Keys are named
// as bubbletea's KeyMsg.String() names them: "enter", "ctrl+e", "shift+tab",
// "alt+y".
type Keymap map[string][]string

// DefaultKeys returns the default keymap.
func DefaultKeys() Keymap {
	return Keymap{
		ActAccept:   {"enter"},
		ActRun:      {"ctrl+e"},
		ActCancel:   {"ctrl+c"},
		ActBack:     {"esc"},
		ActUp:       {"up", "ctrl+p"},
		ActDown:     {"down", "ctrl+n"},
		ActNextSlot: {"tab"},
		ActPrevSlot: {"shift+tab"},
		ActSource:   {"ctrl+s"},
		ActDrop:     {"ctrl+d"},
		ActClear:    {"ctrl+u", "ctrl+w"},
		ActUndo:     {"ctrl+z"},
		ActLink:     {"ctrl+q"},
		ActZoom:     {"ctrl+f"},
		ActQuote:    {"ctrl+y"},
		ActInsert:   {"alt+i"},
		ActDelete:   {"alt+x"},
	}
}

// DefaultSearchKeys returns the default keymap of history search.
func DefaultSearchKeys() Keymap {
	return Keymap{
		ActAccept: {"enter"},
		ActRun:    {"ctrl+e"},
		ActCancel: {"ctrl+c"},
		ActBack:   {"esc"},
		ActUp:     {"up", "ctrl+p"},
		ActDown:   {"down", "ctrl+n"},
		ActClear:  {"ctrl+u", "ctrl+w"},
		ActEdit:   {"tab"},
		ActDelete: {"alt+x"},
	}
}

// Validate reports unknown actions, keys that are empty or reserved for
// typing a search, and keys bound to more than one action.
func (k Keymap) Validate() error {
	return k.validate(DefaultKeys(), "keys")
}

// ValidateSearch is Validate for the history search keymap, whose settings
// are under search.keys.
func (k Keymap) ValidateSearch() error {
	return k.validate(DefaultSearchKeys(), "search.keys")
}

func (k Keymap) validate(known Keymap, section string) error {
	actions := make([]string, 0, len(k))
	for a := range k {
		actions = append(actions, a)
	}
	sort.Strings(actions)
	bound := map[string]string{}
	for _, a := range actions {
		if _, ok := known[a]; !ok {
			return fmt.Errorf("%s: unknown action %q", section, a)
		}
		for _, key := range k[a] {
			switch {
			case key == "":
				return fmt.Errorf("%s.%s: empty key", section, a)
			case key == " " || key == "space" || utf8.RuneCountInString(key) == 1:
				return fmt.Errorf("%s.%s: %q is used for typing", section, a, key)
			}
			if b, ok := bound[key]; ok && b != a {
				return fmt.Errorf("%s: %q is bound to both %s and %s", section, key, b, a)
			}
			bound[key] = a
		}
	}
	return nil
}

// actions returns the action for each key.
func (k Keymap) actions() map[string]string {
	out := map[string]string{}
	for a, keys := range k {
		for _, key := range keys {
			out[key] = a
		}
	}
	return out
}

// label returns the first key bound to action as shown in the help line,
// or "" if it is unbound.
func (k Keymap) label(action string) string {
	keys := k[action]
	if len(keys) == 0 {
		return ""
	}
	return keyLabel(keys[0])
}

// keyLabel returns key as shown in the help line, e.g. "^e" for "ctrl+e".
func keyLabel(key string) string {
	switch key {
	case "up":
		return "↑"
	case "down":
		return "↓"
	case "shift+tab":
		return "s-tab"
	}
	for _, p := range [][2]string{{"ctrl+", "^"}, {"alt+", "M-"}, {"shift+", "S-"}} {
		if rest, ok := strings.CutPrefix(key, p[0]); ok {
			return p[1] + rest
		}
	}
	return key
}

// item returns a help line entry for actions, e.g. "^e run", or "" if
// none of them is bound.
func (k Keymap) item(desc string, actions ...string) string {
	var ls []string
	for _, a := range actions {
		if l := k.label(a); l != "" {
			ls = append(ls, l)
		}
	}
	if len(ls) == 0 {
		return ""
	}
	sep := "/"
	if slices.Equal(ls, []string{"↑", "↓"}) {
		sep = ""
	}
	return strings.Join(ls, sep) + " " + desc
}

// helpItems returns the help line's entries for the editor's own keys,
// e.g. "^e run". undo is shown only if there is something to undo or the
// plugin has transforms or rules, and forget only on a row from history.
func (k Keymap) helpItems(undo, forget bool) []string {
	var parts []string
	add := func(desc string, actions ...string) {
		if it := k.item(desc, actions...); it != "" {
			parts = append(parts, it)
		}
	}
	add("slot", ActNextSlot, ActPrevSlot)
	add("pick", ActUp, ActDown)
	add("accept", ActAccept)
	add("run", ActRun)
	add("source", ActSource)
	add("drop", ActDrop)
	add("link", ActLink)
	add("zoom", ActZoom)
	add("insert", ActInsert)
	add("quote", ActQuote)
	if forget {
		add("forget", ActDelete)
	}
	if undo {
		add("undo", ActUndo)
	}
	add("cancel", ActBack)
	return parts
}

// zoomHelpItems returns the help line's entries while zoomed in on a
// value, where the slot keys move between parts.
func (k Keymap) zoomHelpItems() []string {
	var parts []string
	add := func(desc string, actions ...string) {
		if it := k.item(desc, actions...); it != "" {
			parts = append(parts, it)
		}
	}
	add("part", ActNextSlot, ActPrevSlot)
	add("pick", ActUp, ActDown)
	add("insert", ActInsert)
	add("zoom out", ActZoom)
	add("apply", ActAccept)
	add("undo", ActUndo)
	add("discard", ActBack)
	return parts
}

// searchHelpItems returns the help line's entries in history search.
func (k Keymap) searchHelpItems() []string {
	var parts []string
	add := func(desc string, actions ...string) {
		if it := k.item(desc, actions...); it != "" {
			parts = append(parts, it)
		}
	}
	add("pick", ActUp, ActDown)
	add("accept", ActAccept)
	add("run", ActRun)
	add("edit", ActEdit)
	add("delete", ActDelete)
	add("cancel", ActBack)
	return parts
}

// insertHelpItems returns the help line's entries in insert mode, where
// readline keys edit the search at the cursor.
func (k Keymap) insertHelpItems() []string {
	parts := []string{"←/→ move", "^a/^e ends", "M-b/M-f word", "^w/^u/^k kill"}
	if it := k.item("pick", ActUp, ActDown); it != "" {
		parts = append(parts, it)
	}
	apply := "enter apply"
	if l := k.label(ActInsert); l != "" {
		apply = l + "/" + apply
	}
	return append(parts, apply, "esc discard")
}
