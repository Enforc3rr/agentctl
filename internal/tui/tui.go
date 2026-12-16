// Package tui is the interactive terminal UI for agentctl, built on Bubble Tea.
// Entry points: Run and New (Model); one file per screen (agents.go, roles.go,
// chat.go, ...). It calls package app for every change. It must not import cli
// or change state itself.
package tui

import (
	"errors"
	"fmt"
	"strings"

	"filippo.io/age"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// Model is the TUI state. It is exported so tests can drive it.
type Model struct {
	app           *app.App
	width, height int
	screen        screen

	st      *model.State
	act     map[string]control.Activity // clock-in activity of running agents
	loadErr error
	flash   string
	flashOK bool
	busy    string
	spin    spinner.Model
	help    bool
	modal   *modal
	form    *form
	// selectAgent / selectRole name an item to put the cursor on once the
	// reloaded state contains it (after creating one).
	selectAgent, selectRole string

	// agents screen
	cursor    int
	offset    int
	filter    textinput.Model
	filtering bool

	anim animState

	// screenState holds the state of registered screens that keep it out of
	// this struct (see stateOf).
	screenState map[screen]any

	setup bool // the first-run wizard: no workspace yet (app is nil)

	// built-in serve (serve.go)
	serveAuto bool // start it when the program starts (Run sets it)
	serveSt   app.ServeStatus
	serveKnow bool
	serveErr  string
	handover  bool // on exit, keep serve running in the background
	// logRestore undoes the stderr redirects, newest last.
	logRestore []func()

	detail detailState
	chat   chatState
	roles  rolesState
	cat    catalogState
	audit  auditState
	who    whoState
}

// New builds the model.
func New(a *app.App) *Model {
	f := textinput.New()
	f.Prompt = "/ "
	f.Placeholder = "filter agents"
	sp := spinner.New()
	sp.Spinner = spinner.MiniDot
	sp.Style = dimStyle
	q := textinput.New()
	q.Prompt = "search: "
	q.Placeholder = "type to filter permissions"
	return &Model{app: a, filter: f, spin: sp, cat: catalogState{input: q}, width: 100, height: 30, anim: animState{off: reducedMotion(), screenAt: -crumbDur, seenScr: scrAgents}, screen: scrAgents}
}

// Init loads the state and starts the refresh timer.
func (m *Model) Init() tea.Cmd {
	if m.setup {
		return nil
	}
	cmds := []tea.Cmd{loadCmd(m.app), tickCmd()}
	if m.serveAuto && m.app != nil {
		cmds = append(cmds, serveStartCmd(m.app))
	}
	return tea.Batch(cmds...)
}

func (m *Model) setFlash(ok bool, format string, args ...any) {
	m.flash = fmt.Sprintf(format, args...)
	m.flashOK = ok
	m.anim.flashAt = m.anim.clock
}

func (m *Model) startBusy(text string, cmd tea.Cmd) tea.Cmd {
	m.busy = text
	m.flash = ""
	return tea.Batch(cmd, m.spin.Tick)
}

// typing reports whether a text input has focus (then letter keys are text).
func (m *Model) typing() bool {
	t, ok := m.cur().(Typer)
	return ok && t.Typing(m)
}

// Update handles messages, then starts the animation clock if needed.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if am, ok := msg.(animMsg); ok {
		return m, m.onAnim(am)
	}
	_, cmd := m.update(msg)
	return m, tea.Batch(cmd, m.track())
}

func (m *Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case spinner.TickMsg:
		if m.busy == "" && !m.detail.loading && !m.cat.loading {
			return m, nil
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case tickMsg:
		if m.app == nil {
			return m, tickCmd()
		}
		return m, tea.Batch(loadCmd(m.app), tickCmd(), serveStatusCmd(m.app, m.serveAuto, m.screen != scrNotMember))
	case warnMsg:
		m.setFlash(false, "%s", string(msg))
		return m, nil
	case serveMsg:
		m.serveSt, m.serveKnow = msg.st, true
		if msg.err != nil {
			m.serveErr = m.shortPaths(msg.err.Error())
		} else if msg.st.Mode != "off" {
			m.serveErr = ""
		}
		return m, nil
	case stateMsg:
		m.loadErr = msg.err
		var nim *age.NoIdentityMatchError
		if errors.As(msg.err, &nim) {
			// Not a member of this workspace: say how to get added.
			m.loadErr = nil
			if m.screen != scrNotMember {
				m.screen = scrNotMember
			}
		} else if msg.err == nil {
			m.st = msg.st
			m.act = msg.act
			if m.screen == scrNotMember {
				m.screen = scrAgents
			}
			m.clamp()
			m.selectCreated()
		}
		return m, nil
	case opMsg:
		m.busy = ""
		if msg.err != nil {
			m.setFlash(false, "%v", msg.err)
		} else {
			m.setFlash(true, "%s", msg.text)
		}
		cmds := []tea.Cmd{loadCmd(m.app)}
		if m.screen == scrDetail {
			m.detail.loading = true
			cmds = append(cmds, effCmd(m.app, m.detail.agentID), m.spin.Tick)
		}
		return m, tea.Batch(cmds...)
	case effMsg:
		if msg.agentID == m.detail.agentID {
			m.detail.loading = false
			m.detail.perms, m.detail.err = msg.perms, msg.err
		}
		return m, nil
	case bindPlanMsg:
		return m.onBindPlan(msg)
	case unbindPlanMsg:
		return m.onUnbindPlan(msg)
	case deletePlanMsg:
		return m.onDeletePlan(msg)
	case agentCreatedMsg:
		return m.onAgentCreated(msg)
	case tea.KeyMsg:
		return m.onKey(msg)
	}
	// Screens that own a message type handle it.
	for _, sc := range sortedScreens() {
		if h, ok := sc.(MsgHandler); ok {
			if cmd, done := h.Msg(m, msg); done {
				return m, cmd
			}
		}
	}
	// Anything else (cursor blink, ...) goes to the current screen's input.
	if f, ok := m.cur().(Fallback); ok {
		return m, f.Other(m, msg)
	}
	return m, nil
}

func (m *Model) onKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if k.String() == "ctrl+c" {
		return m.quit(true)
	}
	if m.modal != nil {
		cur := m.modal
		closed, cmd := cur.update(k)
		if closed && m.modal == cur { // an option may have opened another modal
			m.modal = nil
		}
		return m, cmd
	}
	if m.form != nil {
		closed, cmd := m.form.update(k)
		if closed {
			m.form = nil
		}
		return m, cmd
	}
	if m.help {
		m.help = false
		return m, nil
	}
	if !m.typing() {
		switch k.String() {
		case "?":
			m.help = true
			return m, nil
		case ":", "ctrl+p":
			if cmd := m.openPalette(); cmd != nil {
				return m, cmd
			}
		case "q":
			if r, ok := m.cur().(Rooted); m.screen == scrAgents || (ok && r.Root()) {
				return m.quit(false)
			}
			m.screen = scrAgents
			return m, nil
		}
		if t := keyTarget(m.screen, k.String()); t != nil {
			return m, m.open(t.ID())
		}
	}
	return m.cur().Update(m, k)
}

// bodyHeight is the number of lines available between header and footer.
func (m *Model) bodyHeight() int {
	h := m.height - 5
	if h < 3 {
		h = 3
	}
	return h
}

// View renders the screen.
func (m *Model) View() string {
	var b strings.Builder
	name, actor := "", ""
	if m.app != nil && m.app.WS != nil {
		name, actor = m.app.WS.Config.Name, m.app.Actor()
	}
	crumb := m.cur().Title(m)
	head := titleStyle.Render("agentctl") + dimStyle.Render("  "+name+" · ") + m.crumbStyle().Render(crumb) + dimStyle.Render(" · "+actor)
	if m.setup {
		head = titleStyle.Render("agentctl") + dimStyle.Render("  · ") + m.crumbStyle().Render(crumb)
	}
	if m.serveKnow && m.app != nil {
		// The serve status stays visible on narrow terminals: the rest is cut first.
		right := dimStyle.Render(" · ") + m.serveLine()
		room := m.width - lipgloss.Width(right)
		if room < 10 {
			room = 10
		}
		head = trunc(head, room) + right
	}
	b.WriteString(trunc(head, m.width) + "\n")
	switch {
	case m.busy != "":
		b.WriteString(m.spin.View() + " " + m.busy + "\n")
	case m.flash != "" && m.flashOK:
		b.WriteString(m.flashView() + "\n")
	case m.flash != "":
		b.WriteString(m.flashView() + "\n")
	case m.loadErr != nil:
		b.WriteString(errStyle.Render(trunc("error: "+m.loadErr.Error(), m.width)) + "\n")
	default:
		b.WriteString("\n")
	}
	var body, foot string
	if m.help {
		body, foot = helpView(), hints("any key", "close")
	} else {
		body, foot = m.cur().View(m)
	}
	if m.form != nil {
		body, foot = revealLines(m.form.view(m.width, m.bodyHeight()+1), m.progress(m.anim.formAt, revealDur)), m.form.footer()
	}
	if m.modal != nil {
		body = revealLines(m.modal.view(m.width, m.bodyHeight()+1), m.progress(m.anim.modalAt, revealDur))
	}
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	h := m.bodyHeight() + 1
	if len(lines) > h {
		lines = lines[:h]
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	for i, l := range lines {
		lines[i] = trunc(l, m.width)
	}
	b.WriteString(strings.Join(lines, "\n") + "\n")
	b.WriteString(trunc(foot, m.width))
	return b.String()
}

func helpView() string {
	rows := helpRows()
	rows = append(rows, [][2]string{
		{"Everywhere", ""},
		{"?", "this help"}, {"q", "back / quit"}, {"ctrl+c", "quit"},
	}...)
	var b strings.Builder
	for _, r := range rows {
		if r[1] == "" {
			b.WriteString("\n" + headStyle.Render(r[0]) + "\n")
			continue
		}
		b.WriteString("  " + keyStyle.Render(pad(r[0], 10)) + " " + r[1] + "\n")
	}
	return b.String()
}

// clamp keeps cursors inside lists after the state changes.
func (m *Model) clamp() {
	n := len(m.visibleAgents())
	if m.cursor >= n {
		m.cursor = n - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.screen == scrDetail && m.st != nil && m.st.AgentByID(m.detail.agentID) == nil {
		m.screen = scrAgents
		m.closeChat()
	}
	if m.roles.cursor >= len(m.st.Roles) {
		m.roles.cursor = len(m.st.Roles) - 1
	}
	if m.roles.cursor < 0 {
		m.roles.cursor = 0
	}
}
