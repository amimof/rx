// Package tui implements the inline slot editor.
package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/cellbuf"
	"github.com/sahilm/fuzzy"

	"github.com/amimof/rx/internal/engine"
	"github.com/amimof/rx/internal/highlight"
	"github.com/amimof/rx/internal/history"
	"github.com/amimof/rx/internal/model"
	"github.com/amimof/rx/internal/parse"
	"github.com/amimof/rx/internal/rule"
	"github.com/amimof/rx/internal/spec"
	"github.com/amimof/rx/internal/transform"
)

const listHeight = 8

// Options configures the editor.
type Options struct {
	Cmd     *model.Command
	Spec    *spec.Spec
	History *history.Index
	Engine  *engine.Engine
	Infer   spec.Inferrer
	TTY     *os.File
	// Keys binds the editor's actions; nil uses DefaultKeys.
	Keys Keymap
	// Prompt is shown before the command; empty shows none.
	Prompt string
	// InputPrompt is shown before what the user types; empty shows none.
	InputPrompt string
	// Theme styles the editor; roles it doesn't mention, or all of them
	// if nil, use DefaultTheme.
	Theme Theme
	// Rules is when plugin rules run: RulesLive (or ""), RulesCommit or
	// RulesOff.
	Rules string
	// Focus is the focus list for commands whose plugin sets none.
	Focus spec.FocusList
	// LastFocus is the key of the slot the user last edited in this
	// command, which a spec.FocusLast entry refers to.
	LastFocus string
	// HideLegend leaves out the key legend below the editor.
	HideLegend bool
	// Height is the most lines the editor takes; the zero value fits it
	// to the terminal with a list of at most 8 rows.
	Height Height
	// Version is shown on the bottom border, e.g. "rx v0.4.0"; empty
	// shows none.
	Version string
	// Latest is a newer release than Version, shown after it on the
	// border; empty shows none.
	Latest string
	// Updates, if not nil, sends a newer release found while the editor
	// is open, which then replaces Latest.
	Updates <-chan string
	// Shell is the shell whose syntax the command is highlighted in: zsh,
	// bash or fish.
	Shell string
	// Forget, if not nil, deletes from the shell's history every line
	// that gave the command's slot key the value, and returns how many it
	// deleted (ActDelete). It runs outside the event loop; the editor
	// drops the value from History itself.
	Forget func(key, value string) (int, error)
}

// When plugin rules run.
const (
	// RulesLive previews the rules on the value being typed or selected,
	// and applies them when it is committed.
	RulesLive = "live"
	// RulesCommit runs the rules when a value is committed.
	RulesCommit = "commit"
	// RulesOff never runs them.
	RulesOff = "off"
)

// RulesModes lists the values of Options.Rules.
var RulesModes = []string{RulesLive, RulesCommit, RulesOff}

// Height is the editor's maximum height: a number of lines, or with
// Percent a percentage of the terminal height. The zero value is unset.
type Height struct {
	N       int
	Percent bool
}

// ParseHeight parses a height such as "20" or "40%".
func ParseHeight(s string) (Height, error) {
	t := strings.TrimSpace(s)
	num, pct := strings.CutSuffix(t, "%")
	n, err := strconv.Atoi(num)
	if err != nil || n < 1 || pct && n > 100 {
		return Height{}, fmt.Errorf("want a number of lines or a percentage up to 100%%, got %q", s)
	}
	return Height{N: n, Percent: pct}, nil
}

// String returns the height as ParseHeight reads it, or "" if unset.
func (h Height) String() string {
	switch {
	case h.N <= 0:
		return ""
	case h.Percent:
		return strconv.Itoa(h.N) + "%"
	}
	return strconv.Itoa(h.N)
}

// Outcome is the result of an editing session.
type Outcome struct {
	Cancelled bool
	// Run is set when the user asked the shell to run the command.
	Run bool
	Cmd *model.Command
	// Focus is the key of the slot the user last edited, else of the slot
	// focused at the end, for spec.FocusLast next time. Empty on "+ flag".
	Focus string
}

// Run runs the editor on the terminal until the user accepts or cancels.
func Run(o Options) (Outcome, error) {
	return run(o, o.TTY, o.TTY)
}

func run(o Options, in io.Reader, out io.Writer) (Outcome, error) {
	r := lipgloss.NewRenderer(out)
	m := newModel(o, newStyles(r, o.Theme))
	p := tea.NewProgram(m, tea.WithInput(in), tea.WithOutput(out))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.ctx = ctx
	m.send = func(u engine.Update) { p.Send(updateMsg(u)) }
	final, err := p.Run()
	if err != nil {
		return Outcome{Cancelled: true}, err
	}
	fm := final.(*Model)
	return Outcome{Cancelled: fm.cancelled, Run: fm.run, Cmd: fm.cmd, Focus: fm.lastFocus()}, nil
}

type styles struct {
	focus, dim, sel, err, spinner lipgloss.Style
	// Slot parts in the preview: the command word, flag names, flag values
	// and positional arguments.
	head, flag, value, arg lipgloss.Style
	border, prompt         lipgloss.Style
	// inputPrompt is the symbol before what the user types in the editor.
	inputPrompt lipgloss.Style
	// link marks the slots linked to the focused one.
	link lipgloss.Style
	// update marks a newer release after the version on the border.
	update lipgloss.Style
	// cursor marks the cursor in the search line in insert mode.
	cursor lipgloss.Style
	// History search: the highlighting of each kind of text, the matched
	// characters and the selected row.
	hl                    map[highlight.Kind]lipgloss.Style
	plain, match, selLine lipgloss.Style
	// active marks the slot being edited in the editor's command line with
	// the selected row's style (sel-line).
	active lipgloss.Style
}

// onActive puts s on the active slot's highlight.
func (st styles) onActive(s lipgloss.Style) lipgloss.Style { return s.Inherit(st.active) }

// cursorIn returns the style of the insert-mode cursor in text drawn with
// s, the active slot's style: reversed, or plain where a theme made s
// reversed.
func cursorIn(s lipgloss.Style) lipgloss.Style {
	if s.GetReverse() {
		return s.Reverse(false)
	}
	return s.UnsetBackground().Reverse(true)
}

// newStyles draws t with r. Roles t doesn't mention use DefaultTheme.
func newStyles(r *lipgloss.Renderer, t Theme) styles {
	th := DefaultTheme()
	for role, s := range t {
		th[role] = s
	}
	hl := make(map[highlight.Kind]lipgloss.Style, len(hlRoles))
	for k, role := range hlRoles {
		hl[k] = th[role].style(r)
	}
	return styles{
		active:  th[RoleSelLine].style(r),
		hl:      hl,
		plain:   r.NewStyle(),
		match:   th[RoleMatch].style(r),
		selLine: th[RoleSelLine].style(r),
		focus:   th[RoleFocus].style(r),
		dim:     th[RoleDim].style(r),
		sel:     th[RoleSel].style(r),
		spinner: th[RoleSpinner].style(r),
		err:     th[RoleErr].style(r),
		head:    th[RoleHead].style(r),
		flag:    th[RoleFlag].style(r),
		value:   th[RoleValue].style(r),
		arg:     th[RoleArg].style(r),
		border:  th[RoleBorder].style(r),
		prompt:  th[RolePrompt].style(r),
		link:    th[RoleLink].style(r),
		update:  th[RoleUpdate].style(r),
		cursor:  r.NewStyle().Reverse(true),

		inputPrompt: th[RoleInputPrompt].style(r),
	}
}

// DefaultPrompt is the symbol shown before the command in the editor and
// before the search in history search.
const DefaultPrompt = "❯"

// DefaultInputPrompt is the symbol shown before what the user types in the
// editor.
const DefaultInputPrompt = ":"

type updateMsg engine.Update

// latestMsg is a newer release found while the editor or search is open.
type latestMsg string

// waitLatest returns a command that waits for a newer release on ch, or
// nil if ch is nil. A closed channel ends it without a message.
func waitLatest(ch <-chan string) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		if v, ok := <-ch; ok {
			return latestMsg(v)
		}
		return nil
	}
}

// row is a candidate shown in the list.
type row struct {
	value   string
	desc    string
	sources []string
	hist    float64 // frecency score, 0 if not in history
	order   int     // position in completion output
	matched []int
}

// Model is the bubbletea model.
type Model struct {
	o   Options
	st  styles
	cmd *model.Command
	sp  *spec.Spec

	focus int // index into cmd.Slots; len(cmd.Slots) is the "+ flag" slot
	query string
	rows  []row
	sel   int // -1 keeps the current value
	// pin is a value the selection follows as candidates arrive, until the
	// user moves it. Set after a cycle so the active value is selected.
	pin string

	// Candidates for the focused slot, merged from all sources.
	cands   map[string]*row
	reqID   uint64
	loading bool
	spin    spinner.Model // shown below the candidates while loading
	message string
	errText string

	// source is the source chosen with Ctrl-S ("" for all), kept across
	// slots. active is the one in use for the focused slot: source if the
	// slot has it, else "".
	source, active string

	// cycle is a cycle transform waiting for candidates to fill its values.
	cycle *pendingCycle

	// rules tracks the plugin's rules between edits.
	rules *rule.State
	// notice says what rules did after the last edit, until the next key.
	notice string
	// undo holds the states before each edit.
	undo []snapshot
	// linked holds the IDs of the slots linked to the focused one with
	// ActLink. They take the focused slot's value when it is committed.
	linked []int
	// edited is the ID of the slot the user last edited, 0 for none.
	edited int
	// zoom is set while editing the focused value one part at a time
	// (ActZoom).
	zoom *zoomState
	// insert is set while the query is edited at a cursor (ActInsert).
	insert *insertState
	// hlLine and hlKinds are the last command line highlighted.
	hlLine  string
	hlKinds []highlight.Kind

	keys Keymap
	act  map[string]string // key -> action

	ctx       context.Context
	send      func(engine.Update)
	width     int
	height    int // 0 if the terminal didn't report one
	cancelled bool
	run       bool
	quitting  bool
}

type pendingCycle struct {
	id    uint64 // request whose completion fills the values
	key   string
	added bool // the slot was added to fetch values for it
}

type snapshot struct {
	cmd   *model.Command
	rules *rule.State
	focus int
}

func newModel(o Options, st styles) *Model {
	m := &Model{o: o, st: st, cmd: o.Cmd, sp: o.Spec, width: 80, keys: o.Keys}
	s := spinner.MiniDot
	s.FPS = 100 * time.Millisecond // fzf's speed
	m.spin = spinner.New(spinner.WithSpinner(s), spinner.WithStyle(st.spinner))
	if m.keys == nil {
		m.keys = DefaultKeys()
	}
	m.act = m.keys.actions()
	m.addPlaceholders()
	m.cmd.AssignIDs()
	m.rules = rule.Init(m.cmd, m.sp)
	return m
}

// addPlaceholders adds empty slots for spec positionals the command doesn't
// have yet, so they can be tabbed to. Empty slots render as nothing, and the
// command keeps rendering as its original source until something changes.
func (m *Model) addPlaceholders() {
	if m.sp == nil {
		return
	}
	changed := m.cmd.Changed
	for _, p := range m.sp.Positionals {
		if m.cmd.Find(p.Name) < 0 {
			m.cmd.Add(model.Slot{Kind: model.Positional, Key: p.Name, Label: p.Name, Index: p.Index})
		}
	}
	for i := range m.cmd.Slots {
		if m.cmd.Slots[i].Value == "" && m.cmd.Slots[i].Kind == model.Positional {
			m.cmd.Slots[i].Dirty = false
		}
	}
	m.cmd.Changed = changed
}

func (m *Model) Init() tea.Cmd {
	m.focus = m.initialFocus()
	m.refocus()
	cmd := waitLatest(m.o.Updates)
	if m.loading {
		return tea.Batch(m.spin.Tick, cmd)
	}
	return cmd
}

// initialFocus returns the slot to start on: the first of the plugin's
// focus entries (or the configured ones) present in the command, else the
// first value-bearing flag, else the first slot. Starting on the slot under
// the cursor would be nicer.
func (m *Model) initialFocus() int {
	list := m.o.Focus
	if m.sp != nil && len(m.sp.Focus) > 0 {
		list = m.sp.Focus
	}
	for _, e := range list {
		key := m.sp.FocusKey(e)
		if e == spec.FocusLast {
			key = m.o.LastFocus
		}
		if i := m.cmd.Find(key); key != "" && i >= 0 {
			return i
		}
	}
	for i, s := range m.cmd.Slots {
		if s.Kind == model.Flag {
			return i
		}
	}
	return 0
}

func (m *Model) onAddSlot() bool { return m.focus >= len(m.cmd.Slots) }

// markEdited records the slot with key as the one the user last edited, if
// the command has it.
func (m *Model) markEdited(key string) {
	if i := m.cmd.Find(key); i >= 0 {
		m.edited = m.cmd.Slots[i].ID
	}
}

// lastFocus returns the key of the slot the user last edited, else of the
// focused slot, else "" on "+ flag".
func (m *Model) lastFocus() string {
	if i := m.cmd.FindID(m.edited); m.edited != 0 && i >= 0 {
		return m.cmd.Slots[i].Key
	}
	if m.onAddSlot() {
		return ""
	}
	return m.cmd.Slots[m.focus].Key
}

// refocus resets the query, leaves zoom and insert mode and reloads
// candidates for the focused slot.
func (m *Model) refocus() {
	if m.focus > len(m.cmd.Slots) {
		m.focus = len(m.cmd.Slots)
	}
	if m.focus < 0 {
		m.focus = 0
	}
	m.query, m.sel, m.pin = "", -1, ""
	m.linked = nil
	m.zoom = nil
	m.insert = nil
	m.load()
}

// load reloads candidates for the focused slot from the active source,
// or for the zoomed part, keeping the query.
func (m *Model) load() {
	if m.zoom != nil {
		m.loadZoom()
		return
	}
	m.cands = map[string]*row{}
	m.message, m.errText = "", ""
	m.reqID++

	hist, vals := m.enabledCands()
	m.active = ""
	if slices.Contains(m.sources(hist, vals), m.source) {
		m.active = m.source
	}
	if m.active == "" || m.active == "history" {
		for _, c := range hist {
			m.merge(c.Value, "", "history", c.Score, 0)
		}
	}
	if m.active == "" || m.active == "spec" {
		for i, v := range vals {
			m.merge(v, "", "spec", 0, i)
		}
	}
	switch m.active {
	case "history", "spec":
		m.loading = false
	default:
		m.loading = true
		m.o.Engine.StartFrom(m.ctx, m.reqID, m.cmd, m.sp, m.engineFocus(), m.active, m.send)
	}
	m.filter()
}

// engineFocus is the focused slot as passed to the engine: -1 for flag
// names on the "+ flag" slot.
func (m *Model) engineFocus() int {
	if m.onAddSlot() {
		return -1
	}
	return m.focus
}

// enabledCands returns the focused slot's history and spec candidates,
// leaving out the sources the command doesn't enable.
func (m *Model) enabledCands() ([]history.Candidate, []string) {
	en := m.o.Engine.Enabled(m.sp)
	var hist []history.Candidate
	var vals []string
	if en[spec.SourceHistory] {
		hist = m.historyCands()
	}
	if en[spec.SourceSpec] {
		vals = m.specCands()
	}
	return hist, vals
}

// historyCands returns the focused slot's values from history, or the flags
// not yet in the command on the "+ flag" slot.
func (m *Model) historyCands() []history.Candidate {
	now := time.Now()
	if !m.onAddSlot() {
		return m.o.History.Candidates(m.cmd.Name, m.cmd.Slots[m.focus].Key, now)
	}
	var out []history.Candidate
	for _, c := range m.o.History.Candidates(m.cmd.Name, history.FlagsKey, now) {
		if m.cmd.Find(m.flagKey(c.Value)) < 0 {
			out = append(out, c)
		}
	}
	return out
}

// specCands returns the focused slot's values from the spec, or the spec's
// flags not yet in the command on the "+ flag" slot.
func (m *Model) specCands() []string {
	if !m.onAddSlot() {
		return m.specValues(m.cmd.Slots[m.focus])
	}
	var out []string
	if m.sp != nil {
		for _, f := range m.sp.Flags {
			if m.cmd.Find(f.Name) < 0 {
				out = append(out, "--"+f.Name)
			}
		}
	}
	return out
}

// sources returns the sources Ctrl-S cycles through for the focused slot,
// starting with "" for all of them merged.
func (m *Model) sources(hist []history.Candidate, vals []string) []string {
	out := []string{""}
	if len(hist) > 0 {
		out = append(out, "history")
	}
	if len(vals) > 0 {
		out = append(out, "spec")
	}
	return append(out, m.o.Engine.Sources(m.cmd, m.sp, m.engineFocus())...)
}

// nextSource switches to the source after the active one and reloads.
func (m *Model) nextSource() {
	srcs := m.sources(m.enabledCands())
	i := slices.Index(srcs, m.active)
	m.source = srcs[(i+1)%len(srcs)]
	m.sel = -1
	m.load()
}

func (m *Model) specValues(s model.Slot) []string {
	if s.Kind == model.Positional {
		if p := m.sp.PositionalByName(s.Key); p != nil {
			return p.Values
		}
		return nil
	}
	if f := m.sp.Flag("--" + s.Key); f != nil {
		return f.Values
	}
	return nil
}

func (m *Model) flagKey(name string) string {
	if f := m.sp.Flag(name); f != nil {
		return f.Name
	}
	return strings.TrimLeft(name, "-")
}

func (m *Model) merge(value, desc, source string, hist float64, order int) {
	if value == "" {
		return
	}
	r, ok := m.cands[value]
	if !ok {
		r = &row{value: value, order: 1 << 30}
		m.cands[value] = r
	}
	if desc != "" && r.desc == "" {
		r.desc = desc
	}
	if hist > r.hist {
		r.hist = hist
	}
	if source != "history" && order < r.order {
		r.order = order
	}
	for _, s := range r.sources {
		if s == source {
			return
		}
	}
	r.sources = append(r.sources, source)
}

// filter recomputes the visible rows from the candidates and query.
// Without a query, rows are ordered by history frecency, then completion
// order. With a query, by fuzzy score boosted by frecency, and only an exact
// match is selected (see typedSel).
func (m *Model) filter() {
	all := m.ranked()
	if m.query == "" {
		m.rows = all
		if m.sel >= len(m.rows) {
			m.sel = len(m.rows) - 1
		}
		return
	}
	src := make([]string, len(all))
	for i, r := range all {
		src[i] = r.value
	}
	matches := fuzzy.Find(m.query, src)
	type scored struct {
		r     row
		score float64
	}
	ss := make([]scored, 0, len(matches))
	for _, mt := range matches {
		r := all[mt.Index]
		r.matched = mt.MatchedIndexes
		ss = append(ss, scored{r, float64(mt.Score) + 10*r.hist})
	}
	sort.SliceStable(ss, func(i, j int) bool { return ss[i].score > ss[j].score })
	m.rows = m.rows[:0]
	for _, s := range ss {
		m.rows = append(m.rows, s.r)
	}
	m.sel = m.typedSel()
}

// typedSel is the row to select for the query: the exact match, else none,
// so the typed text is the value until the user picks a row. On the
// "+ flag" slot, where flag names are rarely typed in full, it's the best
// match.
func (m *Model) typedSel() int {
	if i := m.rowIndex(m.query); i >= 0 {
		return i
	}
	if m.onAddSlot() && len(m.rows) > 0 {
		return 0
	}
	return -1
}

// rowIndex returns the index of the row with value v, or -1.
func (m *Model) rowIndex(v string) int {
	return slices.IndexFunc(m.rows, func(r row) bool { return r.value == v })
}

// selected returns the value of the selected row, or "" if none is.
func (m *Model) selected() string {
	if m.sel < 0 || m.sel >= len(m.rows) {
		return ""
	}
	return m.rows[m.sel].value
}

// value returns what the focused slot is set to on commit: the selected
// row, else the typed query, else "" to keep the current value. While
// zoomed in, it is the value rebuilt from its parts.
func (m *Model) value() string {
	if m.zoom != nil {
		return m.zoomValue()
	}
	if v := m.selected(); v != "" {
		return v
	}
	return m.query
}

// ranked returns the candidates ordered by history frecency, then
// completion order.
func (m *Model) ranked() []row {
	all := make([]row, 0, len(m.cands))
	for _, r := range m.cands {
		all = append(all, *r)
	}
	sort.SliceStable(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if (a.hist > 0) != (b.hist > 0) {
			return a.hist > 0
		}
		if a.hist != b.hist {
			return a.hist > b.hist
		}
		if a.order != b.order {
			return a.order < b.order
		}
		return a.value < b.value
	})
	return all
}

// Update handles input and completion results, and starts the spinner when
// a load begins.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	wasLoading := m.loading
	tm, cmd := m.update(msg)
	if m.loading && !wasLoading {
		cmd = tea.Batch(cmd, m.spin.Tick)
	}
	return tm, cmd
}

func (m *Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case spinner.TickMsg:
		// Dropping ticks once loaded stops the spinner.
		if !m.loading {
			return m, nil
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case tea.WindowSizeMsg:
		// Terminals that don't report a size send 0; keep the default.
		if msg.Width > 0 {
			m.width = msg.Width
		}
		m.height = msg.Height
	case latestMsg:
		m.o.Latest = string(msg)
	case forgotMsg:
		m.forgot(msg)
	case updateMsg:
		if msg.ID != m.reqID {
			return m, nil
		}
		if msg.Done {
			m.loading = false
		}
		if msg.Err != nil {
			m.errText = msg.Err.Error()
		}
		if msg.Result.Message != "" {
			m.message = msg.Result.Message
		}
		for i, c := range msg.Result.Candidates {
			v := c.Value
			if m.onAddSlot() && !strings.HasPrefix(v, "-") {
				continue
			}
			m.merge(v, c.Desc, msg.Source, 0, i)
		}
		keepSel, keepVal := m.sel, m.selected()
		m.filter()
		if m.query == "" {
			m.sel = min(keepSel, len(m.rows)-1)
		} else if i := m.rowIndex(keepVal); keepVal != "" && i >= 0 {
			// Keep a row the user browsed to as more candidates arrive.
			m.sel = i
		}
		m.selectPin()
		if msg.Done && m.cycle != nil && m.cycle.id == msg.ID {
			m.finishCycle()
		}
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m *Model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.notice = ""
	if m.insert != nil && m.insertKey(k) {
		return m, nil
	}
	if m.zoom != nil && m.zoomKey(k) {
		return m, nil
	}
	if m.sp != nil {
		for _, t := range m.sp.Transforms {
			if t.Binding() == k.String() {
				// Keep a value picked on the focused slot, as Tab does, but
				// leave the linked slots alone.
				m.linked = nil
				m.commit()
				if t.Op == "focus" {
					m.focusSlot(t.Target())
					return m, nil
				}
				m.pushUndo()
				err := transform.Apply(m.cmd, m.sp, t)
				if errors.Is(err, transform.ErrNoValues) {
					m.autoCycle(t.Target())
					return m, nil
				}
				if err != nil {
					m.undo = m.undo[:len(m.undo)-1]
					m.errText = err.Error()
					return m, nil
				}
				m.markEdited(t.Target())
				switch {
				case m.settle():
					m.refocus()
				case t.Op == "cycle":
					m.afterCycle(t.Target())
				default:
					m.refocus()
				}
				return m, nil
			}
		}
	}
	// Any other key is the user taking over the selection.
	m.pin = ""
	act := m.act[k.String()]
	switch act {
	case ActUp, ActDown, ActClear, ActSource, ActLink, ActInsert, "":
		// Picking and typing keep the link.
	case ActAccept, ActRun, ActNextSlot, ActPrevSlot:
		// commit writes the value to the linked slots and ends the link.
	default:
		m.linked = nil
	}
	switch act {
	case ActLink:
		m.toggleLink()
	case ActCancel:
		m.cancelled, m.quitting = true, true
		return m, tea.Quit
	case ActBack:
		if m.query != "" || m.sel >= 0 {
			m.query, m.sel = "", -1
			m.filter()
			return m, nil
		}
		m.cancelled, m.quitting = true, true
		return m, tea.Quit
	case ActAccept:
		m.commit()
		m.quitting = true
		return m, tea.Quit
	case ActRun:
		m.commit()
		m.run, m.quitting = true, true
		return m, tea.Quit
	case ActNextSlot:
		if m.commit() {
			// Added a flag that takes a value, or a rule added a slot to
			// fill: stay on it.
			m.refocus()
			return m, nil
		}
		m.focus = (m.focus + 1) % (len(m.cmd.Slots) + 1)
		m.refocus()
	case ActPrevSlot:
		m.commit()
		m.focus = (m.focus + len(m.cmd.Slots)) % (len(m.cmd.Slots) + 1)
		m.refocus()
	case ActUp:
		if m.sel > -1 {
			m.sel--
		}
	case ActDown:
		if m.sel < len(m.rows)-1 {
			m.sel++
		}
	case ActSource:
		m.nextSource()
	case ActDrop:
		// Delete the focused slot.
		if !m.onAddSlot() {
			m.pushUndo()
			m.cmd.Remove(m.focus)
			m.settle()
			m.refocus()
		}
	case ActClear:
		m.query, m.sel = "", -1
		m.filter()
	case ActUndo:
		m.undoLast()
	case ActZoom:
		m.zoomIn()
	case ActInsert:
		m.insertIn()
	case ActQuote:
		m.cycleQuote()
	case ActDelete:
		return m, m.forget()
	default:
		m.typeKey(k)
	}
	return m, nil
}

// forgotMsg reports that Options.Forget deleted the history lines that
// gave the slot with ID id the value.
type forgotMsg struct {
	id         int
	key, value string
	n          int
	err        error
}

// forget deletes the selected value of the focused slot from history
// (ActDelete): every history line that gave the slot that value. Only a
// value listed from history can be, and not while zoomed in, where rows
// are parts of values.
func (m *Model) forget() tea.Cmd {
	switch {
	case m.o.Forget == nil:
		return nil
	case m.zoom != nil:
		m.notice = "zoom out to delete a value from history"
		return nil
	case m.onAddSlot() || m.cmd.Slots[m.focus].Kind == model.Bool:
		m.notice = "only values can be deleted from history"
		return nil
	}
	v := m.selected()
	if v == "" || !slices.Contains(m.rows[m.sel].sources, "history") {
		m.notice = "pick a value from history to delete it"
		return nil
	}
	s, forget := m.cmd.Slots[m.focus], m.o.Forget
	return func() tea.Msg {
		n, err := forget(s.Key, v)
		return forgotMsg{id: s.ID, key: s.Key, value: v, n: n, err: err}
	}
}

// forgot drops the deleted value from History, and from the list if the
// slot is still focused: the row loses its history source, and goes if no
// other source lists it.
func (m *Model) forgot(msg forgotMsg) {
	if msg.err != nil {
		m.errText = "delete from history: " + msg.err.Error()
		return
	}
	m.o.History.Forget(m.cmd.Name, msg.key, msg.value)
	m.notice = fmt.Sprintf("deleted %d history lines", msg.n)
	if msg.n == 1 {
		m.notice = "deleted 1 history line"
	}
	r := m.cands[msg.value]
	if m.zoom != nil || m.onAddSlot() || m.cmd.Slots[m.focus].ID != msg.id || r == nil {
		return
	}
	r.sources = slices.DeleteFunc(slices.Clone(r.sources), func(s string) bool { return s == "history" })
	r.hist = 0
	if len(r.sources) == 0 {
		delete(m.cands, msg.value)
	}
	keep := m.sel
	m.filter()
	m.sel = min(keep, len(m.rows)-1)
}

// quoteCycle is the order ActQuote moves through: single quotes, double
// quotes, then quoting only if needed.
var quoteCycle = []byte{'\'', '"', 0}

// cycleQuote commits a picked value, as transforms do, then quotes the
// focused value with the next style in quoteCycle that changes how it is
// written. "a b" is quoted either way, so 0 is skipped for it, and double
// quotes are skipped for a value with "!".
func (m *Model) cycleQuote() {
	if m.commit() {
		// Focused a new slot to fill, which has nothing to quote yet.
		m.refocus()
		return
	}
	if m.onAddSlot() || m.cmd.Slots[m.focus].Kind == model.Bool || m.cmd.Slots[m.focus].Value == "" {
		m.refocus()
		return
	}
	s := m.cmd.Slots[m.focus]
	cur := quotedValue(s)
	at := slices.Index(quoteCycle, s.Quote)
	for i := 1; i < len(quoteCycle); i++ {
		q := quoteCycle[(at+i)%len(quoteCycle)]
		if parse.QuoteAs(s.Value, q) == cur {
			continue
		}
		m.pushUndo()
		m.cmd.SetQuote(m.focus, q)
		m.edited = s.ID
		m.settle()
		m.refocus()
		return
	}
	m.refocus()
	m.notice = "no other quoting for this value"
}

// quotedValue returns the value as the slot writes it, quotes included.
func quotedValue(s model.Slot) string {
	if !s.Dirty && s.Raw != "" {
		if _, _, v := slotParts(s); v != "" {
			return v
		}
	}
	return parse.QuoteAs(s.Value, s.Quote)
}

// settle runs the plugin's rules after an edit, keeps the focus on the same
// slot, and says what the rules did. It reports whether a rule added a slot
// to fill, which it focuses.
func (m *Model) settle() bool {
	if !m.hasRules() {
		return false
	}
	id := 0
	if !m.onAddSlot() {
		id = m.cmd.Slots[m.focus].ID
	}
	res := rule.Settle(m.cmd, m.sp, m.rules)
	if len(res.Log) > 0 {
		if m.notice != "" {
			m.notice += "; "
		}
		m.notice += strings.Join(res.Log, "; ")
	}
	if i := m.cmd.FindID(res.Focus); res.Focus != 0 && i >= 0 {
		m.focus = i
		return true
	}
	switch i := m.cmd.FindID(id); {
	case id == 0:
		m.focus = len(m.cmd.Slots)
	case i >= 0:
		m.focus = i
	default:
		m.focus = min(m.focus, len(m.cmd.Slots))
	}
	return false
}

// hasRules reports whether the plugin has rules and they are turned on.
func (m *Model) hasRules() bool {
	return m.o.Rules != RulesOff && m.sp != nil && len(m.sp.Rules) > 0
}

// pendingEdit is the command as it will be once the focused slot's pending
// value is committed and the rules have run on it.
type pendingEdit struct {
	cmd *model.Command
	// focus is the focused slot's index in cmd, -1 if a rule removed it.
	focus int
	// flag is set when the pending value is a flag added on "+ flag".
	flag   bool
	notice string
}

// pending returns the pending edit in live mode, or nil if the focused
// slot has nothing new to commit or rules don't run live. On "+ flag",
// only a value that names one of the plugin's flags is pending, so a
// partly typed name doesn't fire rules. The command and rule state are
// copies; committing produces the same result.
func (m *Model) pending() *pendingEdit {
	if m.o.Rules != "" && m.o.Rules != RulesLive || !m.hasRules() {
		return nil
	}
	v := m.value()
	if v == "" {
		return nil
	}
	cmd, st := m.cmd.Clone(), m.rules.Clone()
	p := &pendingEdit{cmd: cmd}
	if m.onAddSlot() {
		// The best match is selected as the user types, so the typed text
		// must name the flag itself, e.g. "--json" or "-d".
		f := m.sp.Flag(v)
		if !strings.HasPrefix(v, "-") || f == nil || m.query != "" && m.sp.Flag(m.query) != f {
			return nil
		}
		p.focus, p.flag = transform.AddFlag(cmd, m.sp, v, m.flagTakesValue(v)), true
	} else {
		if cmd.Slots[m.focus].Value == v && m.linkedSame(v) {
			return nil
		}
		id := cmd.Slots[m.focus].ID
		transform.SetAt(cmd, m.sp, m.focus, v)
		if p.focus = m.setLinked(cmd, id, v); p.focus < 0 {
			return nil
		}
	}
	id := cmd.Slots[p.focus].ID
	res := rule.Settle(cmd, m.sp, st)
	p.focus = cmd.FindID(id)
	p.notice = strings.Join(res.Log, "; ")
	return p
}

// ruleNotice is what the rules did: for the pending edit in live mode,
// else after the last edit.
func (m *Model) ruleNotice() string {
	if p := m.pending(); p != nil && p.notice != "" {
		return p.notice
	}
	return m.notice
}

func (m *Model) pushUndo() {
	m.undo = append(m.undo, snapshot{cmd: m.cmd.Clone(), rules: m.rules.Clone(), focus: m.focus})
}

// undoLast restores the state before the last edit, along with what the
// rules did after it.
func (m *Model) undoLast() {
	if len(m.undo) == 0 {
		m.errText = "nothing to undo"
		return
	}
	s := m.undo[len(m.undo)-1]
	m.undo = m.undo[:len(m.undo)-1]
	m.cmd, m.rules, m.focus = s.cmd, s.rules, s.focus
	m.refocus()
}

// typeKey edits the search with keys that aren't bound to an action.
func (m *Model) typeKey(k tea.KeyMsg) {
	switch k.Type {
	case tea.KeyBackspace:
		if m.query != "" {
			r := []rune(m.query)
			m.query = string(r[:len(r)-1])
			m.filter()
			if m.query == "" {
				m.sel = -1
			}
		}
	case tea.KeySpace:
		m.query += " "
		m.filter()
	case tea.KeyRunes:
		if !k.Alt {
			m.query += string(k.Runes)
			m.filter()
		}
	}
}

// toggleLink ends the link if there is one, else links the focused slot to
// the other slots with the same value. Without such slots nothing happens.
func (m *Model) toggleLink() {
	if m.linked != nil {
		m.linked = nil
		return
	}
	if m.onAddSlot() {
		return
	}
	f := m.cmd.Slots[m.focus]
	if f.Value == "" {
		return
	}
	for _, s := range m.cmd.Slots {
		if s.ID != f.ID && s.Value == f.Value {
			m.linked = append(m.linked, s.ID)
		}
	}
}

// isLinked reports whether the slot with id is linked to the focused one.
func (m *Model) isLinked(id int) bool {
	return slices.Contains(m.linked, id)
}

// setLinked sets the linked slots still in cmd to v. It returns the index
// of the slot with id afterwards, since removing mutually exclusive slots
// may shift it.
func (m *Model) setLinked(cmd *model.Command, id int, v string) int {
	for _, l := range m.linked {
		if i := cmd.FindID(l); i >= 0 {
			transform.SetAt(cmd, m.sp, i, v)
		}
	}
	return cmd.FindID(id)
}

// linkedSame reports whether the linked slots already have value v.
func (m *Model) linkedSame(v string) bool {
	for _, l := range m.linked {
		if i := m.cmd.FindID(l); i >= 0 && m.cmd.Slots[i].Value != v {
			return false
		}
	}
	return true
}

// focusSlot moves to the slot with key, adding it empty if the command
// doesn't have it, and loads its candidates.
func (m *Model) focusSlot(key string) {
	i := m.cmd.Find(key)
	if i < 0 {
		s, err := transform.NewSlot(m.cmd, m.sp, key)
		if err != nil {
			m.errText = err.Error()
			return
		}
		i = m.cmd.Add(s)
	}
	m.focus = i
	m.refocus()
}

// autoCycle cycles the slot with key through the candidates the editor would
// list for it, for cycle transforms without values. The slot is focused so
// its candidates load; the cycle completes once they have.
func (m *Model) autoCycle(key string) {
	i := m.cmd.Find(key)
	added := false
	if i < 0 {
		s, err := transform.NewSlot(m.cmd, m.sp, key)
		if err != nil {
			m.errText = err.Error()
			return
		}
		i, added = m.cmd.Add(s), true
	}
	// An added slot may land on the focused index (the "+ flag" slot), whose
	// candidates are flag names, so it always needs a fresh load.
	if i != m.focus || added {
		m.focus = i
		m.refocus()
	}
	m.cycle = &pendingCycle{id: m.reqID, key: key, added: added}
	// History and spec sources load synchronously.
	if !m.loading {
		m.finishCycle()
	}
}

// finishCycle applies the pending cycle using the focused slot's
// candidates.
func (m *Model) finishCycle() {
	c := m.cycle
	m.cycle = nil
	var values []string
	for _, r := range m.ranked() {
		values = append(values, r.value)
	}
	if len(values) == 0 {
		if i := m.cmd.Find(c.key); c.added && i >= 0 && m.cmd.Slots[i].Value == "" {
			m.cmd.Remove(i)
			m.focus = min(m.focus, len(m.cmd.Slots))
		}
		m.errText = fmt.Sprintf("%v for %q", transform.ErrNoValues, c.key)
		return
	}
	if err := transform.Cycle(m.cmd, m.sp, c.key, values); err != nil {
		m.errText = err.Error()
		return
	}
	m.markEdited(c.key)
	if m.settle() {
		m.refocus()
		return
	}
	m.afterCycle(c.key)
}

// afterCycle focuses the cycled slot and selects its new value in the list.
// A flag cycled to absent has no slot, so focus stays where it was.
func (m *Model) afterCycle(key string) {
	if i := m.cmd.Find(key); i >= 0 {
		m.focus = i
	}
	m.refocus()
	if i := m.cmd.Find(key); i >= 0 && i == m.focus {
		m.pin = m.cmd.Slots[i].Value
		m.selectPin()
	}
}

// selectPin selects the row for the pinned value, if it has arrived.
func (m *Model) selectPin() {
	if m.pin == "" || m.query != "" {
		return
	}
	for i, r := range m.rows {
		if r.value == m.pin {
			m.sel = i
			return
		}
	}
}

// commit applies the selected row, or else the typed query, to the focused
// slot and the slots linked to it, then runs the rules. It ends the link.
// It reports whether the slot to fill next was focused: a flag that takes
// a value was added, or a rule added a slot.
func (m *Model) commit() bool {
	defer func() { m.linked = nil }()
	v := m.value()
	if v == "" {
		return false
	}
	if m.onAddSlot() {
		m.pushUndo()
		takes := m.flagTakesValue(v)
		m.focus = transform.AddFlag(m.cmd, m.sp, v, takes)
		m.edited = m.cmd.Slots[m.focus].ID
		return m.settle() || takes
	}
	same := m.cmd.Slots[m.focus].Value == v && m.linkedSame(v)
	id := m.cmd.Slots[m.focus].ID
	if !same {
		m.pushUndo()
		m.edited = id
	}
	m.focus = transform.SetAt(m.cmd, m.sp, m.focus, v)
	if i := m.setLinked(m.cmd, id, v); i >= 0 {
		m.focus = i
	} else {
		m.focus = min(m.focus, len(m.cmd.Slots))
	}
	return !same && m.settle()
}

func (m *Model) flagTakesValue(name string) bool {
	if f := m.sp.Flag(name); f != nil {
		switch f.Takes {
		case "value":
			return true
		case "none":
			return false
		}
		if len(f.Values) > 0 || f.Provider != "" {
			return true
		}
	}
	if m.o.Infer != nil {
		if t, ok := m.o.Infer.TakesValue(m.cmd.Name, name); ok {
			return t
		}
	}
	// Unknown: assume a value; an empty value renders as nothing and the
	// user can Ctrl-D the slot.
	return true
}

// View renders the editor in a box, with the key legend below a separator.
// If the terminal is too short for all of it, the list shrinks, then the
// legend goes, then the preview is clipped around the focused slot.
func (m *Model) View() string {
	if m.quitting {
		return ""
	}
	w := m.innerWidth()
	// cellbuf.Wrap, unlike ansi.Wrap, ends each line's styles and restarts
	// them on the next, so a wrapped slot stays colored and its color
	// doesn't run into the border.
	line, focusEnd := m.previewFocus()
	pre, indent := m.commandPrompt()
	pw := lipgloss.Width(indent)
	preview := strings.Split(cellbuf.Wrap(line, w-pw, ""), "\n")
	focusLine := strings.Count(cellbuf.Wrap(line[:focusEnd], w-pw, ""), "\n")
	// The prompt leads the command, and wrapped lines are indented under it.
	for i := range preview {
		if i == 0 {
			preview[i] = pre + preview[i]
		} else {
			preview[i] = indent + preview[i]
		}
	}

	// The slot being edited is named on the separator below the input
	// line, which holds only what the user types, as in fzf.
	label := "+ flag"
	ls := m.st.flag
	if !m.onAddSlot() {
		s := m.cmd.Slots[m.focus]
		label, ls = s.Label, m.kindStyle(s.Kind)
		if m.zoom != nil {
			label += " › " + m.partName()
		}
	}
	if m.active != "" {
		label += " [" + m.active + "]"
	}
	if n := len(m.linked); n > 0 {
		label += fmt.Sprintf(" (+%d linked)", n)
	}
	query := m.query + "▏"
	if m.insert != nil {
		label += " [insert]"
		query = withCursor(m.query, len(string([]rune(m.query)[:m.insert.cur])), lipgloss.NewStyle(), m.st.cursor)
	}
	search := m.promptLine(query)

	var status []string
	switch {
	case m.loading:
		// Also shown over cached candidates while they are refreshed.
		status = append(status, "  "+m.spin.View())
	case len(m.rows) == 0:
		status = append(status, m.st.dim.Render("  (no candidates, type a value)"))
	}
	if m.message != "" {
		status = append(status, m.st.dim.Render("  "+firstLine(m.message)))
	}
	if n := m.ruleNotice(); n != "" {
		status = append(status, m.st.dim.Render("  rule "+n))
	}
	if m.errText != "" {
		status = append(status, m.st.err.Render("  "+firstLine(m.errText)))
	}

	var legend []string
	if !m.o.HideLegend {
		legend = m.legend(w)
	}
	// The borders, the search line, the separator and the status are
	// always shown. With a configured height the list may fill it.
	rows := len(m.rows)
	if m.o.Height.N <= 0 || m.limit() <= 0 {
		rows = min(rows, listHeight)
	}
	np, nr, nl := m.fit(len(preview), rows, len(legend), 4+len(status))

	head := append(window(preview, np, focusLine, w), search)
	var list []string
	start := 0
	if m.sel >= nr {
		start = m.sel - nr + 1
	}
	for i := start; i < len(m.rows) && i < start+nr; i++ {
		list = append(list, m.renderRow(i))
	}
	list = append(list, status...)
	return m.box(head, list, legend[:nl], ls.Bold(true).Render(label), fmt.Sprintf("%d/%d", len(m.rows), len(m.cands)))
}

// promptLine returns the input line: the input prompt symbol, if any, then
// query.
func (m *Model) promptLine(query string) string {
	return promptLine(m.st.inputPrompt, m.o.InputPrompt, query)
}

func promptLine(st lipgloss.Style, prompt, query string) string {
	if prompt == "" {
		return query
	}
	return st.Render(prompt) + " " + query
}

// commandPrompt returns what goes before the command's first line: the
// prompt symbol and a space, or "" for no prompt. indent is as wide, for
// the lines the command wraps onto.
func (m *Model) commandPrompt() (pre, indent string) {
	if m.o.Prompt == "" {
		return "", ""
	}
	return m.st.prompt.Render(m.o.Prompt) + " ", strings.Repeat(" ", lipgloss.Width(m.o.Prompt)+1)
}

// frame is the box the editor and history search draw in: its styles, the
// terminal size, the configured height and the version on its border.
type frame struct {
	st      styles
	width   int
	height  int // 0 if the terminal didn't report one
	max     Height
	version string
	latest  string // a newer release, or ""
}

func (m *Model) frame() frame {
	return frame{st: m.st, width: m.width, height: m.height, max: m.o.Height, version: m.o.Version, latest: m.o.Latest}
}

func (m *Model) limit() int { return m.frame().limit() }

func (m *Model) fit(preview, rows, legend, fixed int) (int, int, int) {
	return m.frame().fit(preview, rows, legend, fixed)
}

func (m *Model) innerWidth() int { return m.frame().innerWidth() }

func (m *Model) box(head, list, legend []string, lead, count string) string {
	return m.frame().box(head, list, legend, lead, count)
}

func (m *Model) bottom(n int) string { return m.frame().bottom(n) }

// limit returns the most lines the view may take: the terminal height,
// lowered to Options.Height, or 0 for no limit. A percentage of an unknown
// terminal height sets none.
func (f frame) limit() int {
	h := f.max
	switch {
	case h.N <= 0:
		return f.height
	case h.Percent:
		if f.height <= 0 {
			return 0
		}
		return max(f.height*h.N/100, 1)
	case f.height <= 0:
		return h.N
	}
	return min(h.N, f.height)
}

// fit returns how many preview lines, list rows and legend lines fit in
// limit, given that fixed lines are always shown. It shrinks the list to 3
// rows, then drops the legend, then shrinks the list to 1 row, then clips
// the preview, keeping at least a line of it.
func (f frame) fit(preview, rows, legend, fixed int) (int, int, int) {
	limit := f.limit()
	if limit <= 0 {
		return preview, rows, legend
	}
	over := func() int {
		n := fixed + preview + rows
		if legend > 0 {
			n += 1 + legend // and the separator
		}
		return n - limit
	}
	shrink := func(floor int) {
		if o := over(); o > 0 && rows > floor {
			rows = max(rows-o, floor)
		}
	}
	shrink(min(rows, 3))
	if over() > 0 {
		legend = 0
	}
	shrink(min(rows, 1))
	if o := over(); o > 0 {
		preview = max(preview-o, 1)
	}
	return preview, rows, legend
}

// window returns n of the preview lines, ending at the focused one if they
// don't all fit. An ellipsis marks the lines left out above and below.
func window(lines []string, n, focus, w int) []string {
	if n >= len(lines) {
		return lines
	}
	start := min(max(focus-n+1, 0), len(lines)-n)
	out := slices.Clone(lines[start : start+n])
	if start > 0 {
		out[0] = ansi.TruncateLeft(out[0], 1, "…")
	}
	if last := len(out) - 1; start+n < len(lines) {
		out[last] = ansi.Truncate(out[last], w-1, "") + "…"
	}
	return out
}

// innerWidth is the width of the text inside the box.
func (f frame) innerWidth() int {
	return max(f.width-4, 10)
}

// box draws a rounded border around head (the editor's command and the
// input line), list (the suggestions and status lines) and legend. A
// separator joined to the border, with lead near its left end and count
// near its right end, divides head from list; another divides list from
// legend. Lines are padded or truncated to fit.
func (f frame) box(head, list, legend []string, lead, count string) string {
	w := f.innerWidth()
	bar := strings.Repeat("─", w+2)
	side := f.st.border.Render("│")
	line := func(s string) string {
		s = ansi.Truncate(s, w, "…")
		return side + " " + s + strings.Repeat(" ", max(w-ansi.StringWidth(s), 0)) + " " + side
	}
	out := []string{f.st.border.Render("╭" + bar + "╮")}
	for _, s := range head {
		out = append(out, line(s))
	}
	out = append(out, f.edge("├", "┤", w+2, lead, count))
	for _, s := range list {
		out = append(out, line(s))
	}
	if len(legend) > 0 {
		out = append(out, f.st.border.Render("├"+bar+"┤"))
		for _, s := range legend {
			out = append(out, line(s))
		}
	}
	out = append(out, f.bottom(w+2))
	return strings.Join(out, "\n")
}

// bottom returns the bottom border, n columns between the corners, with
// the version label near its right end if it fits. A newer release follows
// the version ("rx v0.4.0 → v0.5.0") if there is room for both.
func (f frame) bottom(n int) string {
	label := versionLabel(f.version)
	if label != "" && f.latest != "" {
		up := "→ " + vPrefix(f.latest)
		if w := ansi.StringWidth(label) + 1 + ansi.StringWidth(up); w+4 <= n {
			return f.styledEdge("╰", "╯", n, "", f.st.dim.Render(label)+" "+f.st.update.Render(up), w)
		}
	}
	return f.edge("╰", "╯", n, "", label)
}

// edge returns a horizontal border line between the corners left and
// right, n columns between them. lead, already styled, goes near its left
// end and label, dimmed, near its right end. label wins when space is
// short: lead is cut with … or left out, then label.
func (f frame) edge(left, right string, n int, lead, label string) string {
	return f.styledEdge(left, right, n, lead, f.st.dim.Render(label), ansi.StringWidth(label))
}

// styledEdge is edge with label already styled; lw is its width.
func (f frame) styledEdge(left, right string, n int, lead, label string, lw int) string {
	bar := func(k int) string { return f.st.border.Render(strings.Repeat("─", k)) }
	if lw == 0 || lw+4 > n {
		label, lw = "", 0
	}
	// The right end: " label ─┤", or "─┤" alone.
	end := f.st.border.Render(right)
	endW := 0
	if label != "" {
		end = " " + label + " " + bar(1) + end
		endW = lw + 3
	}
	// The left end: "├─ lead ", with at least one ─ before the right end.
	start := f.st.border.Render(left)
	startW := 0
	if lead != "" {
		if room := n - endW - 4; room >= 3 {
			lead = ansi.Truncate(lead, room, "…")
			start += bar(1) + " " + lead + " "
			startW = 3 + ansi.StringWidth(lead)
		}
	}
	return start + bar(n-startW-endW) + end
}

// versionLabel returns the label for version v: "rx v0.4.0" for "0.4.0"
// or "v0.4.0", "rx dev" for "dev", and "" for "".
func versionLabel(v string) string {
	if v == "" {
		return ""
	}
	return "rx " + vPrefix(v)
}

// vPrefix returns version v with a leading "v" if it starts with a digit.
func vPrefix(v string) string {
	if v != "" && v[0] >= '0' && v[0] <= '9' {
		return "v" + v
	}
	return v
}

// renderRow draws a candidate as history search draws a line: the value
// with its matched characters marked, its description dimmed after it, and
// its sources at the far right. The selected row has a background across
// the whole width.
func (m *Model) renderRow(i int) string {
	r := m.rows[i]
	sel := i == m.sel
	w := m.innerWidth()
	right := ""
	if len(r.sources) > 0 {
		right = "[" + strings.Join(r.sources, ",") + "]"
	}
	left := m.st.paintText(r.value, nil, matchSet(r.matched), sel, true)
	if r.desc != "" {
		// What is left after the marker, the value and the sources, each
		// with a gap before it. The description is cut short to fit.
		room := w - 2 - ansi.StringWidth(left) - 2
		if right != "" {
			room -= ansi.StringWidth(right) + 2
		}
		if room >= 4 {
			bg := m.st.onRow(sel)
			left += bg(m.st.plain).Render("  ") + bg(m.st.dim).Render(ansi.Truncate(firstLine(r.desc), room, "…"))
		}
	}
	return m.st.listRow(w, sel, left, right)
}

// kindStyle is the color of a slot of kind k in the preview.
func (m *Model) kindStyle(k model.Kind) lipgloss.Style {
	if k == model.Positional {
		return m.st.arg
	}
	return m.st.flag
}

// preview renders the command with the selected candidate applied,
// highlighted by syntax and with the focused slot marked.
func (m *Model) preview() string {
	line, _ := m.previewFocus()
	return line
}

// previewPart is a part of the preview: the command word, a slot or a
// placeholder. text is its share of the command, which is highlighted as
// a whole; placeholders have none.
type previewPart struct {
	text  string
	paint func(kinds []highlight.Kind) string
}

// previewFocus returns the preview and the byte offset in it where the
// focused slot ends. In live mode it shows the pending edit with the rules
// applied. The command is highlighted by syntax, as in history search, and
// the slot states (focused, linked, zoomed, the insert cursor) are drawn on
// top. Placeholders such as <name> and +flag keep their slot's kind color.
func (m *Model) previewFocus() (string, int) {
	cmd, focus := m.cmd, m.focus
	p := m.pending()
	if p != nil {
		cmd, focus = p.cmd, p.focus
	}
	placeholder := func(st lipgloss.Style, s string) previewPart {
		return previewPart{paint: func([]highlight.Kind) string { return st.Render(s) }}
	}
	head := cmd.Head.Raw
	parts := []previewPart{{text: head, paint: func(k []highlight.Kind) string {
		return m.st.paintRuns(head, k, func(int) int { return 0 }, func(k highlight.Kind, _ int) lipgloss.Style { return m.st.kindStyle(k) }, false)
	}}}
	focusPart := 0
	for i, s := range cmd.Slots {
		focused := i == focus
		linked := !focused && m.isLinked(s.ID)
		if v := m.value(); (focused || linked) && v != "" && p == nil {
			s.Value, s.Dirty = v, true
		}
		if focused && p != nil && p.flag {
			// The flag being added, as typed.
			parts = append(parts, m.slotPart("", "", m.value(), true, false, -1, -1, -1))
			focusPart = len(parts) - 1
			continue
		}
		name, sep, val := slotParts(s)
		if name+sep+val == "" {
			if focused {
				parts = append(parts, placeholder(m.st.onActive(m.kindStyle(s.Kind)), "<"+s.Label+">"))
				focusPart = len(parts) - 1
			}
			continue
		}
		cur, lo, hi := -1, -1, -1
		if focused {
			cur = m.insertOffset(val)
			if m.zoom != nil {
				lo, hi = m.zoomRange(val)
			}
		}
		parts = append(parts, m.slotPart(name, sep, val, focused, linked, cur, lo, hi))
		if focused {
			focusPart = len(parts) - 1
		}
	}
	if m.onAddSlot() && (p == nil || !p.flag) {
		if mv := m.value(); mv != "" {
			parts = append(parts, m.slotPart("", "", mv, true, false, -1, -1, -1))
		} else {
			parts = append(parts, placeholder(m.st.onActive(m.st.flag), "+flag"))
		}
		focusPart = len(parts) - 1
	}

	// Highlight the command text of all parts at once, so each part is
	// colored in context, e.g. a value after a pipe as a command.
	var texts []string
	for _, pt := range parts {
		if pt.text != "" {
			texts = append(texts, pt.text)
		}
	}
	kinds := m.highlight(strings.Join(texts, " "))
	at := 0
	rendered := make([]string, len(parts))
	for i, pt := range parts {
		if pt.text == "" {
			rendered[i] = pt.paint(nil)
			continue
		}
		rendered[i] = pt.paint(kinds[at : at+len(pt.text)])
		at += len(pt.text) + 1
	}
	line := strings.Join(rendered, " ")
	end := len(strings.Join(rendered[:focusPart+1], " "))
	return line, end
}

// highlight returns the kind of each byte of the command line, keeping the
// last result, since most keys don't change the command.
func (m *Model) highlight(line string) []highlight.Kind {
	if m.hlLine != line || m.hlKinds == nil {
		m.hlLine, m.hlKinds = line, highlight.Line(line, m.o.Shell)
	}
	return m.hlKinds
}

// slotPart returns the preview part of a slot: its flag name, separator and
// value in their syntax colors, on the active highlight if focused and in
// the link style if linked to the focused slot. cur is the insert-mode
// cursor's byte in val, -1 for none. While zoomed in, bytes lo to hi of val
// are the zoomed part, on the active highlight, and the rest of the slot is
// underlined; lo is -1 when not zoomed.
func (m *Model) slotPart(name, sep, val string, focused, linked bool, cur, lo, hi int) previewPart {
	text := name + sep + val
	vstart := len(name) + len(sep)
	zoomed := lo >= 0
	// A cursor after the zoomed part shows only at the end of val, so it
	// doesn't look like a space in the value.
	if zoomed && (cur < lo || cur > hi || cur == hi && hi != len(val)) {
		cur = -1
	}
	const (
		inSep = 1 << iota
		inVal
		inPart
		atCursor
	)
	group := func(b int) int {
		g := 0
		switch {
		case b >= vstart:
			g |= inVal
			if zoomed && b-vstart >= lo && b-vstart < hi {
				g |= inPart
			}
		case b >= len(name):
			g |= inSep
		}
		if cur >= 0 && b == vstart+cur {
			g |= atCursor
		}
		return g
	}
	style := func(k highlight.Kind, g int) lipgloss.Style {
		s := m.st.kindStyle(k)
		switch {
		case zoomed && g&inPart != 0:
			s = m.st.onActive(s)
		case zoomed && g&inSep == 0:
			s = s.Underline(true)
		case zoomed:
		case focused:
			if g&inSep != 0 {
				s = m.st.focus.Inherit(s)
			}
			s = m.st.onActive(s)
		case linked:
			s = m.st.link.Inherit(s)
		}
		if g&atCursor != 0 {
			s = cursorIn(s)
		}
		return s
	}
	return previewPart{text: text, paint: func(kinds []highlight.Kind) string {
		out := m.st.paintRuns(text, kinds, group, style, false)
		if cur == len(val) {
			g := inVal
			if zoomed {
				g |= inPart
			}
			out += cursorIn(style(highlight.None, g)).Render(" ")
		}
		return out
	}}
}

// slotParts splits a slot's rendered text into the flag name, the
// separator ("=", spaces or nothing) and the value. Positionals have only a
// value and bool flags only a name. Text that doesn't start with the flag's
// name is returned whole as the name.
func slotParts(s model.Slot) (name, sep, value string) {
	r := s.Render()
	switch {
	case r == "":
		return "", "", ""
	case s.Kind == model.Positional:
		return "", "", r
	case s.Kind == model.Bool, s.Name == "", !strings.HasPrefix(r, s.Name):
		return r, "", ""
	}
	rest := r[len(s.Name):]
	if strings.HasPrefix(rest, "=") {
		sep = "="
	} else {
		sep = rest[:len(rest)-len(strings.TrimLeft(rest, " \t"))]
	}
	return s.Name, sep, rest[len(sep):]
}

// helpGroups returns the legend items: the editor's keys, then the
// plugin's shortcuts. Insert mode shows only its own keys, since the
// shortcuts don't work in it.
func (m *Model) helpGroups() [][]string {
	if m.insert != nil {
		return [][]string{m.keys.insertHelpItems()}
	}
	undo := len(m.undo) > 0 || (m.sp != nil && len(m.sp.Transforms)+len(m.sp.Rules) > 0)
	forget := m.o.Forget != nil && m.zoom == nil && !m.onAddSlot() && m.cmd.Slots[m.focus].Kind != model.Bool &&
		m.sel >= 0 && m.sel < len(m.rows) && slices.Contains(m.rows[m.sel].sources, "history")
	groups := [][]string{m.keys.helpItems(undo, forget)}
	if m.zoom != nil {
		groups[0] = m.keys.zoomHelpItems()
	}
	if m.sp != nil {
		var ts []string
		for _, t := range m.sp.Transforms {
			d := t.Desc
			if d == "" {
				d = t.Op + " " + t.Target()
			}
			ts = append(ts, keyLabel(t.Binding())+" "+d)
		}
		if len(ts) > 0 {
			groups = append(groups, ts)
		}
	}
	return groups
}

func (m *Model) help() string {
	var lines []string
	for _, g := range m.helpGroups() {
		lines = append(lines, strings.Join(g, " · "))
	}
	return m.st.dim.Render(strings.Join(lines, "\n"))
}

// legend returns the help items packed into lines of at most w columns,
// breaking only between items. Each group starts a new line.
func (m *Model) legend(w int) []string {
	var out []string
	for _, g := range m.helpGroups() {
		cur := ""
		for _, it := range g {
			switch {
			case cur == "":
				cur = it
			case ansi.StringWidth(cur+" · "+it) <= w:
				cur += " · " + it
			default:
				out = append(out, m.st.dim.Render(cur))
				cur = it
			}
		}
		if cur != "" {
			out = append(out, m.st.dim.Render(cur))
		}
	}
	return out
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s
}
