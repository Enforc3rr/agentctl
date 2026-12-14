// Package tui is the interactive terminal UI for agentctl, built on Bubble Tea.
// Entry points: Run and New (Model); one file per screen (agents.go, roles.go,
// chat.go, ...). It calls package app for every change. It must not import cli
// or change state itself.
package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
)

type screen int

const (
	scrAgents screen = iota
	scrDetail
	scrRoles
	scrCatalog
	scrAudit
	scrWho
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

	detail detailState
	chat   chatState
	roles  rolesState
	cat    catalogState
	audit  auditState
	who    whoState
}

// Run starts the TUI on the terminal.
func Run(a *app.App) error {
	_, err := tea.NewProgram(New(a), tea.WithAltScreen()).Run()
	return err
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
	return &Model{app: a, filter: f, spin: sp, cat: catalogState{input: q}, width: 100, height: 30, anim: animState{off: reducedMotion(), screenAt: -crumbDur}}
}

// Init loads the state and starts the refresh timer.
func (m *Model) Init() tea.Cmd { return tea.Batch(loadCmd(m.app), tickCmd()) }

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
	return (m.screen == scrDetail && m.chat.open) || (m.screen == scrAgents && m.filtering) || (m.screen == scrCatalog && m.cat.stage == 1 && m.cat.input.Focused())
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
		return m, tea.Batch(loadCmd(m.app), tickCmd())
	case stateMsg:
		m.loadErr = msg.err
		if msg.err == nil {
			m.st = msg.st
			m.act = msg.act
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
	case modulesMsg:
		m.cat.modules = msg.infos
		m.cat.modulesLoaded = true
		return m, nil
	case catalogMsg:
		if msg.module == m.cat.module {
			m.cat.loading = false
			m.cat.all, m.cat.err = msg.perms, msg.err
			m.cat.refilter()
		}
		return m, nil
	case bindPlanMsg:
		return m.onBindPlan(msg)
	case unbindPlanMsg:
		return m.onUnbindPlan(msg)
	case deletePlanMsg:
		return m.onDeletePlan(msg)
	case roleModulesMsg:
		return m.onRoleModules(msg)
	case agentCreatedMsg:
		return m.onAgentCreated(msg)
	case roleCheckMsg:
		return m.onRoleCheck(msg)
	case roleCreatedMsg:
		return m.onRoleCreated(msg)
	case whoMsg:
		return m.onWho(msg)
	case chatPollMsg:
		return m.onChatPoll(msg)
	case chatSentMsg:
		return m.onChatSent(msg)
	case chatRetryMsg:
		return m.onChatRetry(msg)
	case tea.KeyMsg:
		return m.onKey(msg)
	}
	// Anything else (cursor blink, ...) goes to the focused text input.
	var cmd tea.Cmd
	switch {
	case m.filtering:
		m.filter, cmd = m.filter.Update(msg)
	case m.screen == scrCatalog && m.cat.stage == 1:
		m.cat.input, cmd = m.cat.input.Update(msg)
	}
	return m, cmd
}

func (m *Model) onKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if k.String() == "ctrl+c" {
		return m, tea.Quit
	}
	if m.modal != nil {
		closed, cmd := m.modal.update(k)
		if closed {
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
		case "q":
			if m.screen == scrAgents {
				return m, tea.Quit
			}
			m.screen = scrAgents
			return m, nil
		}
	}
	switch m.screen {
	case scrDetail:
		return m.detailKey(k)
	case scrRoles:
		return m.rolesKey(k)
	case scrCatalog:
		return m.catalogKey(k)
	case scrAudit:
		return m.auditKey(k)
	case scrWho:
		return m.whoKey(k)
	}
	return m.agentsKey(k)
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
	crumb := map[screen]string{scrAgents: "agents", scrDetail: "agent", scrRoles: "roles", scrCatalog: "catalogue", scrAudit: "audit log", scrWho: "who has"}[m.screen]
	b.WriteString(trunc(titleStyle.Render("agentctl")+dimStyle.Render("  "+name+" · ")+m.crumbStyle().Render(crumb)+dimStyle.Render(" · "+actor), m.width) + "\n")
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
	switch {
	case m.help:
		body, foot = helpView(), hints("any key", "close")
	case m.screen == scrDetail:
		body, foot = m.detailView()
	case m.screen == scrRoles:
		body, foot = m.rolesView()
	case m.screen == scrCatalog:
		body, foot = m.catalogView()
	case m.screen == scrAudit:
		body, foot = m.auditView()
	case m.screen == scrWho:
		body, foot = m.whoView()
	default:
		body, foot = m.agentsView()
	}
	if m.form != nil {
		body, foot = revealLines(m.form.view(m.width, m.bodyHeight()+1), m.progress(m.anim.formAt, revealDur)), formHints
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
	rows := [][2]string{
		{"Agents", ""},
		{"↑/↓ j/k", "move"}, {"enter", "open agent"}, {"s / x", "start / stop agent"}, {"n", "new agent (form: tab next, ctrl+s save, esc cancel)"},
		{"d", "delete agent (asks what to do with its cloud resources)"},
		{"/", "filter"}, {"r", "refresh"}, {"R", "roles"}, {"c", "permission catalogue"}, {"a", "audit log"},
		{"Roles", ""},
		{"n", "new role: pick a module, fill the form (permissions are checked against the catalogue)"}, {"enter", "show the spec and bound agents"}, {"w", "who has a permission: roles and agents that hold it"},
		{"Catalogue", ""},
		{"enter", "add the permission to a role of that module"},
		{"Agent", ""},
		{"tab ←/→", "switch module tab"}, {"c", "chat with the agent (needs agentctl serve)"}, {"b", "bind a role (shows the plan first)"}, {"u", "unbind the selected role"}, {"esc", "back"},
		{"Everywhere", ""},
		{"?", "this help"}, {"q", "back / quit"}, {"ctrl+c", "quit"},
	}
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
