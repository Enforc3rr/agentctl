package tui

import (
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// The command palette lists every action by name, with the key that does the
// same, and filters as you type. `:` or ctrl+p opens it from any screen
// (when no text input, modal or form has focus). Screen files add their
// actions with registerAction from init().

const scrPalette screen = "palette"

// Action is one entry of the palette. Run starts in the context of the screen
// the palette was opened from (selected agent, current agent, ...). Key is
// what to press instead; empty means the palette is the only way.
type Action struct {
	Name  string
	Group string
	Key   string
	Run   func(m *Model) tea.Cmd
}

var paletteActions []Action

// registerAction adds an action to the palette; call it from init().
func registerAction(a Action) {
	for _, o := range paletteActions {
		if o.Name == a.Name {
			panic("tui: action registered twice: " + a.Name)
		}
	}
	paletteActions = append(paletteActions, a)
}

// fuzzyScore returns how well query matches name: every query rune must occur
// in order (case-insensitive). Higher is better; ok is false for no match.
// Earlier, consecutive and word-start matches score more.
func fuzzyScore(name, query string) (score int, ok bool) {
	if query == "" {
		return 0, true
	}
	n, q := []rune(strings.ToLower(name)), []rune(strings.ToLower(query))
	qi, prev := 0, -2
	for i, r := range n {
		if qi < len(q) && r == q[qi] {
			score += 10
			if i == prev+1 {
				score += 15
			}
			if i == 0 || n[i-1] == ' ' || n[i-1] == '/' {
				score += 8
			}
			score -= i / 8
			prev = i
			qi++
		}
	}
	if qi < len(q) {
		return 0, false
	}
	if strings.Contains(strings.ToLower(name), strings.ToLower(query)) {
		score += 30
	}
	return score, true
}

// matchActions filters and ranks the actions for a query (all, by group and
// name, when it is empty).
func matchActions(query string) []Action {
	type hit struct {
		a Action
		s int
	}
	var hits []hit
	for _, a := range paletteActions {
		if s, ok := fuzzyScore(a.Name, strings.TrimSpace(query)); ok {
			hits = append(hits, hit{a, s})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].s != hits[j].s {
			return hits[i].s > hits[j].s
		}
		if hits[i].a.Group != hits[j].a.Group {
			return hits[i].a.Group < hits[j].a.Group
		}
		return hits[i].a.Name < hits[j].a.Name
	})
	out := make([]Action, len(hits))
	for i, h := range hits {
		out[i] = h.a
	}
	return out
}

type paletteState struct {
	in     textinput.Model
	prev   screen
	cursor int
	offset int
}

func paletteOf(m *Model) *paletteState {
	return stateOf(m, scrPalette, func() *paletteState {
		in := textinput.New()
		in.Prompt = ": "
		in.Placeholder = "type to filter actions"
		on := lipgloss.NewStyle().Background(surface)
		in.PromptStyle, in.TextStyle, in.PlaceholderStyle = on.Foreground(accent), on.Foreground(ink), on.Foreground(faint)
		in.Cursor.TextStyle = on.Foreground(ink)
		return &paletteState{in: in}
	})
}

// openPalette shows the palette over the current screen. It does nothing
// where actions cannot run (the wizard, a workspace you cannot read).
func (m *Model) openPalette() tea.Cmd {
	if m.app == nil || m.setup || m.screen == scrNotMember || m.screen == scrPalette {
		return nil
	}
	ps := paletteOf(m)
	ps.prev = m.screen
	ps.in.SetValue("")
	ps.cursor, ps.offset = 0, 0
	m.screen = scrPalette
	return ps.in.Focus()
}

type paletteScreen struct{}

func (paletteScreen) ID() screen            { return scrPalette }
func (paletteScreen) Title(*Model) string   { return "actions" }
func (paletteScreen) Init(m *Model) tea.Cmd { return nil }
func (paletteScreen) Keys() []OpenKey       { return nil }
func (paletteScreen) Typing(m *Model) bool  { return true }
func (paletteScreen) Help() []HelpRow {
	return []HelpRow{{"More", ": or ctrl+p", "command palette: every action by name, with its key"}}
}
func (paletteScreen) Other(m *Model, msg tea.Msg) tea.Cmd {
	ps := paletteOf(m)
	var cmd tea.Cmd
	ps.in, cmd = ps.in.Update(msg)
	return cmd
}

func (paletteScreen) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	ps := paletteOf(m)
	list := matchActions(ps.in.Value())
	switch k.String() {
	case "esc", "ctrl+p":
		m.screen = ps.prev
		return m, nil
	case "up", "ctrl+k":
		if ps.cursor > 0 {
			ps.cursor--
		}
		return m, nil
	case "down", "ctrl+j":
		if ps.cursor < len(list)-1 {
			ps.cursor++
		}
		return m, nil
	case "enter":
		if ps.cursor >= len(list) {
			return m, nil
		}
		a := list[ps.cursor]
		m.screen = ps.prev // the action runs where the palette was opened
		return m, a.Run(m)
	}
	var cmd tea.Cmd
	before := ps.in.Value()
	ps.in, cmd = ps.in.Update(k)
	if ps.in.Value() != before {
		ps.cursor, ps.offset = 0, 0
	}
	return m, cmd
}

// Under is the screen behind the palette card.
func (paletteScreen) Under(m *Model) Screen {
	if s, ok := screens[paletteOf(m).prev]; ok {
		return s
	}
	return screens[scrAgents]
}

// View draws the palette as a card over the screen it was opened on.
func (paletteScreen) View(m *Model) (string, string) {
	ps := paletteOf(m)
	list := matchActions(ps.in.Value())
	inner := max(40, min(cardMaxOuter, m.width-2)-6)
	var b strings.Builder
	b.WriteString(lipgloss.NewStyle().Background(surface).Padding(0, 1).Width(inner).Render(ps.in.View()) + "\n\n")
	visible := max(3, m.bodyTotal()-7)
	if ps.cursor >= ps.offset+visible {
		ps.offset = ps.cursor - visible + 1
	}
	if ps.cursor < ps.offset {
		ps.offset = ps.cursor
	}
	if len(list) == 0 {
		b.WriteString(dimStyle.Render("No action matches.") + "\n")
	}
	nw, gw := 0, 0
	for _, a := range list {
		nw, gw = max(nw, len([]rune(a.Name))), max(gw, len(a.Group))
	}
	nw = min(nw, max(14, inner-gw-16))
	for i := ps.offset; i < len(list) && i < ps.offset+visible; i++ {
		a := list[i]
		key := a.Key
		if key == "" {
			key = "palette"
		}
		b.WriteString(m.selRow("palette", i, ps.cursor, inner, func(base lipgloss.Style) string {
			return base.Render(pad(a.Name, nw)) + base.Render("  ") + base.Foreground(faint).Render(pad(a.Group, gw)) + base.Render("  ") + base.Foreground(muted).Render(key)
		}) + "\n")
	}
	return renderCard(m.width, "", false, nil, strings.TrimRight(b.String(), "\n")), hints("enter", "run", "↑/↓", "move", "esc", "close")
}

func init() { register(paletteScreen{}) }
