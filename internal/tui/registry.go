package tui

import (
	"sort"

	tea "github.com/charmbracelet/bubbletea"
)

// Screens are registered, not wired into tui.go. A screen lives in its own
// file: it implements Screen (or fills in ScreenFuncs) and calls register()
// from init(). tui.go only dispatches to the registry, so adding a screen
// never edits it. See "Add a TUI screen" in docs/for-agents.md.

// screen is the id of a screen. New screens declare their own constant in
// their own file, e.g. `const scrSettings screen = "settings"`.
type screen string

// The built-in screens. scrAgents is home: q and esc lead back to it.
const (
	scrAgents  screen = "agents"
	scrDetail  screen = "detail"
	scrRoles   screen = "roles"
	scrCatalog screen = "catalog"
	scrAudit   screen = "audit"
	scrWho     screen = "who"
)

// OpenKey opens a screen from another one with a key. The key works only on
// the From screen (empty means the agents screen) and only when no text
// input has focus and no modal or form is open.
type OpenKey struct {
	Key  string
	From screen
}

// HelpRow is one row of the `?` view: a key and what it does. Rows with the
// same Section are grouped; the built-in sections come first, in the order
// Agents, Roles, Catalogue, Agent, then new sections by name, then Everywhere.
type HelpRow struct{ Section, Key, Text string }

// Screen is one screen of the TUI. Its state lives on the Model (for the
// built-in screens) or in Model.screenState (see stateOf).
type Screen interface {
	// ID is the unique id, also the key of its state.
	ID() screen
	// Title is the crumb in the header.
	Title(m *Model) string
	// Init runs each time the screen is opened with Model.open or an
	// OpenKey: reset its state, start loading.
	Init(m *Model) tea.Cmd
	// Update handles a key (never called while a modal, form or the help
	// view is open).
	Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd)
	// View returns the body and the footer hints.
	View(m *Model) (body, foot string)
	// Keys are the keys that open this screen from another one.
	Keys() []OpenKey
	// Help adds rows to the `?` view.
	Help() []HelpRow
}

// Typer is implemented by screens that can have a text input focused: while
// it returns true, letter keys (q, ?) are text, not commands.
type Typer interface{ Typing(m *Model) bool }

// MsgHandler is implemented by screens that own message types (results of
// their own commands). It runs for every message that update does not handle
// itself; return handled=true to stop the search.
type MsgHandler interface {
	Msg(m *Model, msg tea.Msg) (cmd tea.Cmd, handled bool)
}

// Fallback receives messages nobody handled (cursor blink, ...) while the
// screen is current, typically to forward them to a text input.
type Fallback interface {
	Other(m *Model, msg tea.Msg) tea.Cmd
}

// Rooted is implemented by screens that have no "back": q quits from them,
// as it does from the agents screen.
type Rooted interface{ Root() bool }

var screens = map[screen]Screen{}

// register adds a screen; call it from init(). A duplicate id is a bug.
func register(s Screen) {
	if _, dup := screens[s.ID()]; dup {
		panic("tui: screen registered twice: " + string(s.ID()))
	}
	screens[s.ID()] = s
}

// sortedScreens returns the registered screens by id (stable order).
func sortedScreens() []Screen {
	out := make([]Screen, 0, len(screens))
	for _, s := range screens {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID() < out[j].ID() })
	return out
}

// keyTarget finds the screen that key opens from the from screen.
func keyTarget(from screen, key string) Screen {
	for _, s := range sortedScreens() {
		for _, k := range s.Keys() {
			f := k.From
			if f == "" {
				f = scrAgents
			}
			if k.Key == key && f == from {
				return s
			}
		}
	}
	return nil
}

// cur is the current screen (home if the id is unknown).
func (m *Model) cur() Screen {
	if s, ok := screens[m.screen]; ok {
		return s
	}
	return screens[scrAgents]
}

// open switches to a screen and runs its Init.
func (m *Model) open(id screen) tea.Cmd {
	s, ok := screens[id]
	if !ok {
		return nil
	}
	m.screen = id
	return s.Init(m)
}

// stateOf returns the state value of a screen, creating it with mk on first
// use. New screens keep their state here instead of adding Model fields.
func stateOf[T any](m *Model, id screen, mk func() *T) *T {
	if v, ok := m.screenState[id].(*T); ok {
		return v
	}
	v := mk()
	if m.screenState == nil {
		m.screenState = map[screen]any{}
	}
	m.screenState[id] = v
	return v
}

// ScreenFuncs builds a Screen from functions; nil fields do nothing. The
// built-in screens use it because their code already lives in Model methods.
type ScreenFuncs struct {
	Id      screen
	Name    string
	InitFn  func(m *Model) tea.Cmd
	KeyFn   func(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd)
	ViewFn  func(m *Model) (string, string)
	Opens   []OpenKey
	Rows    []HelpRow
	TypeFn  func(m *Model) bool
	MsgFn   func(m *Model, msg tea.Msg) (tea.Cmd, bool)
	OtherFn func(m *Model, msg tea.Msg) tea.Cmd
	// SummaryFn is the muted text after the title row; NoTitle says the
	// screen draws its own header (no title row).
	SummaryFn func(m *Model) string
	NoTitle   bool
	// LeadHead says the first line of View is the screen's header: the grid
	// puts it on the header row and draws the rule under it.
	LeadHeadOn bool
}

// Summary implements Summarizer.
func (f ScreenFuncs) Summary(m *Model) string {
	if f.SummaryFn == nil {
		return ""
	}
	return f.SummaryFn(m)
}

// LeadHeaded is implemented by screens whose first line is their header.
type LeadHeaded interface{ LeadHead() bool }

// LeadHead implements LeadHeaded.
func (f ScreenFuncs) LeadHead() bool { return f.LeadHeadOn }

// Headed implements Headed.
func (f ScreenFuncs) Headed() bool { return f.NoTitle }

func (f ScreenFuncs) ID() screen          { return f.Id }
func (f ScreenFuncs) Title(*Model) string { return f.Name }
func (f ScreenFuncs) Keys() []OpenKey     { return f.Opens }
func (f ScreenFuncs) Help() []HelpRow     { return f.Rows }
func (f ScreenFuncs) Init(m *Model) tea.Cmd {
	if f.InitFn == nil {
		return nil
	}
	return f.InitFn(m)
}
func (f ScreenFuncs) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if f.KeyFn == nil {
		return m, nil
	}
	return f.KeyFn(m, k)
}
func (f ScreenFuncs) View(m *Model) (string, string) {
	if f.ViewFn == nil {
		return "", ""
	}
	return f.ViewFn(m)
}
func (f ScreenFuncs) Typing(m *Model) bool { return f.TypeFn != nil && f.TypeFn(m) }
func (f ScreenFuncs) Msg(m *Model, msg tea.Msg) (tea.Cmd, bool) {
	if f.MsgFn == nil {
		return nil, false
	}
	return f.MsgFn(m, msg)
}
func (f ScreenFuncs) Other(m *Model, msg tea.Msg) tea.Cmd {
	if f.OtherFn == nil {
		return nil
	}
	return f.OtherFn(m, msg)
}

// helpSections orders the help view: the built-in sections first.
var helpSections = []string{"Agents", "Roles", "Catalogue", "Agent"}

// helpRows gathers the rows of every screen, grouped by section.
func helpRows() [][2]string {
	by := map[string][]HelpRow{}
	for _, s := range sortedScreens() {
		for _, r := range s.Help() {
			by[r.Section] = append(by[r.Section], r)
		}
	}
	order := append([]string{}, helpSections...)
	var extra []string
	for sec := range by {
		known := false
		for _, o := range helpSections {
			known = known || o == sec
		}
		if !known {
			extra = append(extra, sec)
		}
	}
	sort.Strings(extra)
	order = append(order, extra...)
	var rows [][2]string
	for _, sec := range order {
		if len(by[sec]) == 0 {
			continue
		}
		rows = append(rows, [2]string{sec, ""})
		for _, r := range by[sec] {
			rows = append(rows, [2]string{r.Key, r.Text})
		}
	}
	return rows
}
