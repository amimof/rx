package tui

import (
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/sahilm/fuzzy"

	"github.com/amimof/rx/internal/highlight"
	"github.com/amimof/rx/internal/history"
)

// SearchOptions configures history search.
type SearchOptions struct {
	// Lines are the history lines to search, most recently used first.
	Lines []history.Line
	// Query is the search the picker opens with, e.g. the shell's buffer.
	Query string
	TTY   *os.File
	// Keys binds the search's actions; nil uses DefaultSearchKeys.
	Keys       Keymap
	Prompt     string
	Theme      Theme
	HideLegend bool
	Height     Height
	Version    string
	// Latest and Updates are as in Options.
	Latest  string
	Updates <-chan string
	// Delete, if not nil, deletes every entry of line from the shell's
	// history (ActDelete). It runs outside the event loop.
	Delete func(line string) error
	// Now is the time ages are shown relative to; zero uses time.Now.
	Now time.Time
	// Shell is the shell whose syntax commands are highlighted in: zsh,
	// bash or fish.
	Shell string
}

// SearchOutcome is the result of a history search.
type SearchOutcome struct {
	Cancelled bool
	// Run is set when the user asked the shell to run the line.
	Run bool
	// Edit is set when the user asked to open the slot editor on the line.
	Edit bool
	// Line is the picked history line, or the query if nothing matched.
	Line string
}

// RunSearch runs history search on the terminal until the user picks a
// line or cancels.
func RunSearch(o SearchOptions) (SearchOutcome, error) {
	return runSearch(o, o.TTY, o.TTY)
}

func runSearch(o SearchOptions, in io.Reader, out io.Writer) (SearchOutcome, error) {
	r := lipgloss.NewRenderer(out)
	m := newSearch(o, newStyles(r, o.Theme))
	p := tea.NewProgram(m, tea.WithInput(in), tea.WithOutput(out))
	final, err := p.Run()
	if err != nil {
		return SearchOutcome{Cancelled: true}, err
	}
	return final.(*Search).outcome, nil
}

// searchRow is a history line shown in the list.
type searchRow struct {
	line    history.Line
	matched []int // byte offsets in line.Cmd of the matched characters
}

// Search is the bubbletea model of history search.
type Search struct {
	o     SearchOptions
	st    styles
	keys  Keymap
	act   map[string]string
	now   time.Time
	cmds  []string // the lines' commands, for fuzzy matching
	query string
	rows  []searchRow
	sel   int
	// kinds caches the highlighting of the lines that have been shown.
	kinds map[string][]highlight.Kind

	width, height int
	outcome       SearchOutcome
	quitting      bool
	// errText is the last failed delete, until the next key.
	errText string
}

// deletedMsg reports that SearchOptions.Delete deleted line from history.
type deletedMsg struct {
	line string
	err  error
}

func newSearch(o SearchOptions, st styles) *Search {
	s := &Search{o: o, st: st, keys: o.Keys, query: o.Query, width: 80, now: o.Now, kinds: map[string][]highlight.Kind{}}
	if s.keys == nil {
		s.keys = DefaultSearchKeys()
	}
	if s.now.IsZero() {
		s.now = time.Now()
	}
	s.act = s.keys.actions()
	s.cmds = make([]string, len(o.Lines))
	for i, l := range o.Lines {
		s.cmds[i] = l.Cmd
	}
	s.filter()
	return s
}

func (s *Search) Init() tea.Cmd { return waitLatest(s.o.Updates) }

// filter recomputes the rows for the query. Without a query they are the
// lines most recent first; with one, the fuzzy matches ranked by score
// boosted by frecency, then by recency.
func (s *Search) filter() {
	s.sel = 0
	s.rows = s.rows[:0]
	if s.query == "" {
		for _, l := range s.o.Lines {
			s.rows = append(s.rows, searchRow{line: l})
		}
		return
	}
	matches := fuzzy.FindNoSort(s.query, s.cmds)
	type scored struct {
		r     searchRow
		score float64
	}
	ss := make([]scored, 0, len(matches))
	for _, mt := range matches {
		l := s.o.Lines[mt.Index]
		ss = append(ss, scored{searchRow{l, mt.MatchedIndexes}, float64(mt.Score) + 10*l.Score})
	}
	// Stable, so equal scores keep the lines' recency order.
	sort.SliceStable(ss, func(i, j int) bool { return ss[i].score > ss[j].score })
	for _, x := range ss {
		s.rows = append(s.rows, x.r)
	}
}

// picked returns the selected line, else the query.
func (s *Search) picked() string {
	if s.sel >= 0 && s.sel < len(s.rows) {
		return s.rows[s.sel].line.Cmd
	}
	return s.query
}

func (s *Search) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Width > 0 {
			s.width = msg.Width
		}
		s.height = msg.Height
	case latestMsg:
		s.o.Latest = string(msg)
	case deletedMsg:
		s.deleted(msg)
	case tea.KeyMsg:
		return s.key(msg)
	}
	return s, nil
}

// delete deletes the selected line from history (ActDelete).
func (s *Search) delete() tea.Cmd {
	if s.o.Delete == nil || s.sel < 0 || s.sel >= len(s.rows) {
		return nil
	}
	line, del := s.rows[s.sel].line.Cmd, s.o.Delete
	return func() tea.Msg { return deletedMsg{line: line, err: del(line)} }
}

// deleted drops a deleted line from the list, keeping the selection on the
// row that took its place.
func (s *Search) deleted(msg deletedMsg) {
	if msg.err != nil {
		s.errText = "delete from history: " + msg.err.Error()
		return
	}
	i := slices.IndexFunc(s.o.Lines, func(l history.Line) bool { return l.Cmd == msg.line })
	if i < 0 {
		return
	}
	s.o.Lines = slices.Delete(slices.Clone(s.o.Lines), i, i+1)
	s.cmds = slices.Delete(s.cmds, i, i+1)
	delete(s.kinds, msg.line)
	keep := s.sel
	s.filter()
	s.sel = max(min(keep, len(s.rows)-1), 0)
}

func (s *Search) quit(o SearchOutcome) (tea.Model, tea.Cmd) {
	s.outcome, s.quitting = o, true
	return s, tea.Quit
}

func (s *Search) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s.errText = ""
	switch s.act[k.String()] {
	case ActDelete:
		return s, s.delete()
	case ActCancel:
		return s.quit(SearchOutcome{Cancelled: true})
	case ActBack:
		if s.query != "" {
			s.query = ""
			s.filter()
			return s, nil
		}
		return s.quit(SearchOutcome{Cancelled: true})
	case ActAccept, ActRun, ActEdit:
		line := s.picked()
		if line == "" {
			return s, nil
		}
		a := s.act[k.String()]
		return s.quit(SearchOutcome{Line: line, Run: a == ActRun, Edit: a == ActEdit})
	case ActUp:
		s.sel = max(s.sel-1, 0)
	case ActDown:
		s.sel = min(s.sel+1, max(len(s.rows)-1, 0))
	case ActClear:
		s.query = ""
		s.filter()
	default:
		s.typeKey(k)
	}
	return s, nil
}

// typeKey edits the query with keys that aren't bound to an action.
func (s *Search) typeKey(k tea.KeyMsg) {
	switch k.Type {
	case tea.KeyBackspace:
		if s.query == "" {
			return
		}
		r := []rune(s.query)
		s.query = string(r[:len(r)-1])
	case tea.KeySpace:
		s.query += " "
	case tea.KeyRunes:
		if k.Alt {
			return
		}
		s.query += string(k.Runes)
	default:
		return
	}
	s.filter()
}

func (s *Search) frame() frame {
	return frame{st: s.st, width: s.width, height: s.height, max: s.o.Height, version: s.o.Version, latest: s.o.Latest}
}

// View renders the input line and the matches in a box, as fzf does, with
// the key legend below.
func (s *Search) View() string {
	if s.quitting {
		return ""
	}
	f := s.frame()
	w := f.innerWidth()
	search := promptLine(s.st.prompt, s.o.Prompt, s.query+"▏")

	var status []string
	if len(s.rows) == 0 {
		msg := "  (no history)"
		if s.query != "" {
			msg = "  (no matches)"
		}
		status = append(status, s.st.dim.Render(msg))
	}
	if s.errText != "" {
		status = append(status, s.st.err.Render("  "+firstLine(s.errText)))
	}
	var legend []string
	if !s.o.HideLegend {
		legend = s.legend(w)
	}
	rows := len(s.rows)
	if s.o.Height.N <= 0 || f.limit() <= 0 {
		rows = min(rows, listHeight)
	}
	// The borders, the search line and the separator are always shown.
	_, nr, nl := f.fit(0, rows, len(legend), 4+len(status))

	head := []string{search}
	var list []string
	start := 0
	if s.sel >= nr {
		start = s.sel - nr + 1
	}
	for i := start; i < len(s.rows) && i < start+nr; i++ {
		list = append(list, s.renderRow(i, w))
	}
	list = append(list, status...)
	return f.box(head, list, legend[:nl], s.st.head.Bold(true).Render("history"), fmt.Sprintf("%d/%d", len(s.rows), len(s.o.Lines)))
}

// renderRow draws a match on one line, highlighted, with newlines shown as
// ↵ and the matched characters marked, and the time since the line was
// last run at the right.
func (s *Search) renderRow(i, w int) string {
	r := s.rows[i]
	sel := i == s.sel
	left := s.st.paintText(r.line.Cmd, s.highlight(r.line.Cmd), matchSet(r.matched), sel, true)
	return s.st.listRow(w, sel, left, ageLabel(r.line.Last, s.now))
}

// highlight returns the kind of each byte of cmd, cached.
func (s *Search) highlight(cmd string) []highlight.Kind {
	k, ok := s.kinds[cmd]
	if !ok {
		k = highlight.Line(cmd, s.o.Shell)
		s.kinds[cmd] = k
	}
	return k
}

// paint renders cmd with its syntax highlighting; see styles.paintText.
func (s *Search) paint(cmd string, matched map[int]bool, sel, oneLine bool) string {
	return s.st.paintText(cmd, s.highlight(cmd), matched, sel, oneLine)
}

func (s *Search) legend(w int) []string {
	var out []string
	cur := ""
	for _, it := range s.keys.searchHelpItems() {
		switch {
		case cur == "":
			cur = it
		case lipgloss.Width(cur+" · "+it) <= w:
			cur += " · " + it
		default:
			out = append(out, s.st.dim.Render(cur))
			cur = it
		}
	}
	if cur != "" {
		out = append(out, s.st.dim.Render(cur))
	}
	return out
}

// ageLabel returns how long before now the time t was, e.g. "5m", "3h",
// "2d", "4w" or "1y", or "" for no time.
func ageLabel(t int64, now time.Time) string {
	if t <= 0 {
		return ""
	}
	d := max(now.Sub(time.Unix(t, 0)), 0)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 14*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dw", int(d.Hours()/24/7))
	}
	return fmt.Sprintf("%dy", int(d.Hours()/24/365))
}
