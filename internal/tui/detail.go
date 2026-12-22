package tui

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// tokenRe cuts the raw provider ids (" (token tok-1f...)") out of a grant line.
var tokenRe = regexp.MustCompile(` \(token [^)]*\)`)

type detailState struct {
	agentID string
	tab     int
	perms   []app.ModulePerms
	err     error
	loading bool
	cursor  int // selected role within the tab
	offset  int
	picker  *picker
	// cmdKey and cmdLines cache the command sets block (a plugin is asked
	// once, not on every redraw).
	cmdKey   string
	cmdLines []string
}

// picker chooses a role to bind.
type picker struct {
	roles  []*model.Role
	cursor int
}

type boundRole struct {
	role *model.Role
	b    *model.Binding
}

func (m *Model) openDetail(agentID string) tea.Cmd {
	m.screen = scrDetail
	m.detail = detailState{agentID: agentID, loading: true}
	return tea.Batch(effCmd(m.app, agentID), m.spin.Tick)
}

func (m *Model) detailAgent() *model.Agent {
	if m.st == nil {
		return nil
	}
	return m.st.AgentByID(m.detail.agentID)
}

func (m *Model) tabs() []string {
	t := []string{"All"}
	if m.st != nil {
		t = append(t, m.st.ModulesForAgent(m.detail.agentID)...)
	}
	return t
}

func (m *Model) tabRoles() []boundRole {
	if m.st == nil {
		return nil
	}
	tabs := m.tabs()
	if m.detail.tab >= len(tabs) {
		m.detail.tab = len(tabs) - 1
	}
	tab := tabs[m.detail.tab]
	var out []boundRole
	for _, b := range m.st.BindingsForAgent(m.detail.agentID) {
		r := m.st.RoleByID(b.RoleID)
		if r == nil || (tab != "All" && r.Module != tab) {
			continue
		}
		out = append(out, boundRole{r, b})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].role.Module != out[j].role.Module {
			return out[i].role.Module < out[j].role.Module
		}
		return out[i].role.Name < out[j].role.Name
	})
	return out
}

func (m *Model) detailKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	ag := m.detailAgent()
	if ag == nil {
		m.screen = scrAgents
		return m, nil
	}
	if m.chat.open {
		return m.chatKey(k)
	}
	if p := m.detail.picker; p != nil {
		switch k.String() {
		case "esc", "q":
			m.detail.picker = nil
		case "up", "k":
			if p.cursor > 0 {
				p.cursor--
			}
		case "down", "j":
			if p.cursor < len(p.roles)-1 {
				p.cursor++
			}
		case "enter":
			if len(p.roles) == 0 {
				m.detail.picker = nil
				return m, nil
			}
			r := p.roles[p.cursor]
			m.detail.picker = nil
			return m, m.startBusy("checking what giving "+r.Name+" to "+ag.Name+" changes…", bindPlanCmd(m.app, ag.Name, r.Name))
		}
		return m, nil
	}
	tabs := m.tabs()
	roles := m.tabRoles()
	switch k.String() {
	case "esc", "backspace":
		m.screen = scrAgents
	case "tab", "right", "l":
		m.detail.tab = (m.detail.tab + 1) % len(tabs)
		m.detail.cursor, m.detail.offset = 0, 0
	case "shift+tab", "left", "h":
		m.detail.tab = (m.detail.tab - 1 + len(tabs)) % len(tabs)
		m.detail.cursor, m.detail.offset = 0, 0
	case "up", "k":
		if m.detail.cursor > 0 {
			m.detail.cursor--
		}
	case "down", "j":
		if m.detail.cursor < len(roles)-1 {
			m.detail.cursor++
		}
	case "c":
		return m, m.openChat(ag.Name, ag.ID)
	case "t":
		return m, m.openRuns(ag)
	case "a":
		return m, m.openAgentAlerts(ag)
	case "r":
		m.detail.loading = true
		return m, tea.Batch(loadCmd(m.app), effCmd(m.app, ag.ID), m.spin.Tick)
	case "s":
		name := ag.Name
		return m, m.startBusy("starting "+name+"…", opCmd("Started "+name+".", func() error {
			_, err := m.app.StartAgent(name)
			return err
		}))
	case "e":
		m.enrollModal(ag.Name)
	case "x":
		name := ag.Name
		return m, m.startBusy("stopping "+name+"…", opCmd("Stopped "+name+".", func() error { return m.app.StopAgent(name) }))
	case "b":
		bound := map[string]bool{}
		for _, b := range m.st.BindingsForAgent(ag.ID) {
			bound[b.RoleID] = true
		}
		p := &picker{}
		for _, r := range m.st.Roles {
			if !bound[r.ID] {
				p.roles = append(p.roles, r)
			}
		}
		sort.Slice(p.roles, func(i, j int) bool { return p.roles[i].Name < p.roles[j].Name })
		m.detail.picker = p
	case "u":
		if m.detail.cursor < len(roles) {
			r := roles[m.detail.cursor].role
			return m, m.startBusy("checking what removing "+r.Name+" from "+ag.Name+" changes…", unbindPlanCmd(m.app, ag.Name, r.Name))
		}
	}
	return m, nil
}

func (m *Model) onBindPlan(msg bindPlanMsg) (tea.Model, tea.Cmd) {
	m.busy = ""
	if msg.err != nil {
		m.setFlash(false, "%v", msg.err)
		return m, nil
	}
	agent, role := msg.agent, msg.role
	md := &modal{title: fmt.Sprintf("Bind %s to %s", agent, role)}
	md.body = append([]string{"Plan:"}, planLines(msg.changes)...)
	md.body = append(md.body, "", "Apply these changes?")
	md.opts = []option{
		{"y", "apply", func() tea.Cmd {
			return m.startBusy("giving role…", opCmd(fmt.Sprintf("Gave role %s to %s.", role, agent), func() error {
				_, err := m.app.Bind(agent, role, "")
				return err
			}))
		}},
		{"n", "cancel", nil},
	}
	md.cursor = 1
	m.modal = md
	return m, nil
}

func (m *Model) onUnbindPlan(msg unbindPlanMsg) (tea.Model, tea.Cmd) {
	m.busy = ""
	if msg.err != nil {
		m.setFlash(false, "%v", msg.err)
		return m, nil
	}
	agent, role := msg.agent, msg.role
	run := func(mode app.DeleteMode) func() tea.Cmd {
		return func() tea.Cmd {
			return m.startBusy("removing role…", opCmd(fmt.Sprintf("Removed role %s from %s (resources: %s).", role, agent, mode), func() error {
				return m.app.Unbind(agent, role, mode)
			}))
		}
	}
	md := &modal{title: fmt.Sprintf("Remove role %s from %s", role, agent), danger: true}
	md.body = append([]string{"The agent loses this access. Deleting the cloud resources made for it would:"}, planLines(msg.changes)...)
	md.body = append(md.body, "", "What should happen to these cloud resources?")
	md.opts = []option{
		{"d", "remove role, delete its resources", run(app.ModeDelete)},
		{"k", "remove role, keep resources as orphans", run(app.ModeKeep)},
		{"c", "cancel, keep the role", nil},
	}
	md.cursor = 2
	md.list = true
	m.modal = md
	return m, nil
}

// allBoundRoles is every role given to the agent, whatever the module tab.
func (m *Model) allBoundRoles() []boundRole {
	var out []boundRole
	for _, b := range m.st.BindingsForAgent(m.detail.agentID) {
		if r := m.st.RoleByID(b.RoleID); r != nil {
			out = append(out, boundRole{r, b})
		}
	}
	return out
}

func (m *Model) permsFor(r *model.Role) (items []string, errText string, ok bool) {
	for _, p := range m.detail.perms {
		if p.Module == r.Module && p.Role == r.Name {
			return p.Items, p.Error, true
		}
	}
	return nil, "", false
}

func (m *Model) detailView() (string, string) {
	ag := m.detailAgent()
	if ag == nil {
		return "agent not found", hints("esc", "back")
	}
	if m.chat.open {
		return m.chatView()
	}
	if p := m.detail.picker; p != nil {
		var b strings.Builder
		b.WriteString(titleStyle.Render("Give a role to "+ag.Name) + "\n")
		b.WriteString(dimStyle.Render("Pick a role. You see what changes before anything is applied.") + "\n\n")
		if len(p.roles) == 0 {
			b.WriteString(dimStyle.Render("Every role is already given to this agent, or no roles exist yet.") + "\n")
			b.WriteString(dimStyle.Render("Press esc, then R to open Roles and n to create one.") + "\n")
			return b.String(), hints("esc", "back")
		}
		var rows [][]string
		for _, r := range p.roles {
			rows = append(rows, []string{r.Name, r.Module, r.Description})
		}
		off := 0
		b.WriteString(m.table(tableSpec{id: "picker", head: []string{"Role", "Module", "Description"}, rows: rows, max: []int{30, 12, 60}, sel: p.cursor, offset: &off, visible: max(1, m.bodyHeight()-4)}))
		return b.String(), hints("enter", "give role", "↑/↓", "move", "esc", "back")
	}
	var b strings.Builder
	b.WriteString(titleStyle.Render(ag.Name) + "   " + m.dotStyle(ag.Status).Render(statusGlyph(ag.Status)) + statusStyle(ag.Status).Render(" "+ag.Status) + faintStyle.Render("   "+ag.ID) + "\n")
	rt := ag.Runtime.Type
	if ag.Runtime.Image != "" {
		rt += " " + ag.Runtime.Image
	}
	if len(ag.Runtime.Command) > 0 {
		rt += " · " + strings.Join(ag.Runtime.Command, " ")
	}
	info := fmt.Sprintf("%s · %s · created %s by %s", ag.Kind, rt, ag.CreatedAt.Format("2006-01-02"), ag.CreatedBy)
	if mg := ag.Managed; mg != nil {
		kind := fmt.Sprintf("%s (managed, access %s", ag.Kind, mg.Access)
		if mg.Provider != "" {
			kind += ", " + mg.Provider
		}
		if mg.Model != "" {
			kind += ", " + mg.Model
		}
		info = fmt.Sprintf("%s) · %s · created %s by %s", kind, rt, ag.CreatedAt.Format("2006-01-02"), ag.CreatedBy)
	}
	b.WriteString(dimStyle.Render(trunc(info, m.width-gutter)) + "\n")
	if ag.Description != "" {
		b.WriteString(dimStyle.Render(trunc(ag.Description, m.width-gutter)) + "\n")
	}
	if x, ok := m.act[ag.ID]; ok {
		line := "activity " + x.Short(time.Now())
		if x.Task != "" {
			line += " · " + x.Task
		}
		b.WriteString(dimStyle.Render(trunc(line, m.width-gutter)) + "\n")
	}
	// The important line first: what the agent can do right now.
	all := m.allBoundRoles()
	switch {
	case len(all) == 0:
		b.WriteString(warnStyle.Render("No access yet") + dimStyle.Render(": it can not touch any cloud. Press ") + keycap("b") + dimStyle.Render(" to give it a role.") + "\n")
	default:
		mods := m.st.ModulesForAgent(ag.ID)
		b.WriteString(dimStyle.Render("Access: ") + lipgloss.NewStyle().Render(plural(len(all), "role", "roles")) + dimStyle.Render(" in "+strings.Join(mods, ", ")) + "\n")
	}
	b.WriteString(m.alertsBlock(ag))
	b.WriteString(m.commandsBlock(ag))
	b.WriteString("\n")
	var tabs []string
	for i, t := range m.tabs() {
		if i == m.detail.tab {
			tabs = append(tabs, pillStyle.Render(t))
		} else {
			tabs = append(tabs, lipgloss.NewStyle().Foreground(muted).Padding(0, 1).Render(t))
		}
	}
	if len(tabs) > 2 {
		b.WriteString(strings.Join(tabs, " ") + "\n\n")
	}

	roles := m.tabRoles()
	if len(roles) == 0 && len(all) > 0 {
		b.WriteString(dimStyle.Render("No roles in this module. Press tab to switch.") + "\n")
	}
	if m.detail.err != nil {
		b.WriteString(errStyle.Render("error: "+m.detail.err.Error()+". Press r to try again.") + "\n")
	}
	// Build lines, remembering where each role starts for scrolling. Roles
	// are grouped by module; each role is one line: name, then what it grants.
	var lines []string
	starts := make([]int, len(roles))
	prev := ""
	for i, br := range roles {
		if br.role.Module != prev {
			if prev != "" {
				lines = append(lines, "")
			}
			lines = append(lines, "  "+headStyle.Render(strings.ToUpper(br.role.Module)))
			prev = br.role.Module
		}
		starts[i] = len(lines)
		grants := ""
		items, errText, ok := m.permsFor(br.role)
		switch {
		case !ok && m.detail.loading:
			grants = "loading what it grants…"
		case errText != "":
			grants = "! " + errText
		case ok && len(items) == 0:
			grants = "(nothing reported)"
		default:
			grants = tokenRe.ReplaceAllString(strings.Join(items, "; "), "")
		}
		if grants == "" {
			grants = br.role.Description
		}
		exp := br.b.ExpiryText(time.Now())
		lines = append(lines, bleed+m.selRow("detail", i, m.detail.cursor, m.width, func(base lipgloss.Style) string {
			l := base.Bold(true).Render(br.role.Name) + base.Foreground(muted).Render("  "+trunc(grants, max(10, m.width-gutter-lipgloss.Width(br.role.Name)-4-len(exp))))
			if exp != "" {
				l += base.Foreground(warnCol).Render("  " + exp)
			}
			return l
		}))
		if i == m.detail.cursor {
			lines = append(lines, "    "+faintStyle.Render(fmt.Sprintf("given %s by %s", br.b.CreatedAt.Format("2006-01-02"), br.b.CreatedBy)))
		}
	}
	avail := m.bodyHeight() - strings.Count(b.String(), "\n")
	if avail < 3 {
		avail = 3
	}
	if len(roles) > 0 {
		s := starts[m.detail.cursor]
		if s < m.detail.offset {
			m.detail.offset = s
		}
		if s >= m.detail.offset+avail-1 {
			m.detail.offset = s - avail + 2
		}
	}
	if m.detail.offset > len(lines) {
		m.detail.offset = 0
	}
	end := m.detail.offset + avail
	if end > len(lines) {
		end = len(lines)
	}
	for _, l := range lines[m.detail.offset:end] {
		b.WriteString(l + "\n")
	}
	return b.String(), hints("b", "give role", "u", "remove role", "s", "start", "x", "stop", "c", "chat", "t", "runs", "a", "alerts", "esc", "back")
}

func init() {
	register(ScreenFuncs{
		Id: scrDetail, Name: "agent", NoTitle: true,
		KeyFn:  func(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) { return m.detailKey(k) },
		ViewFn: func(m *Model) (string, string) { return m.detailView() },
		Rows: []HelpRow{
			{"Agent", "tab ←/→", "switch module tab"},
			{"Agent", "c", "chat with the agent (needs agentctl serve)"},
			{"Agent", "t", "runs and transcripts of a managed agent"},
			{"Alerts", "a", "on the agent page: its alert rules, which level goes to chat and webhooks"},
			{"Agent", "b", "give the agent a role (shows what changes first)"},
			{"Agent", "u", "remove the selected role from the agent"},
			{"Agent", "s / x / e", "start / stop / enroll the agent"},
			{"Agent", "r", "refresh"},
			{"Agent", "esc", "back"},
		},
		// The chat pane lives inside this screen (chat.go).
		TypeFn: func(m *Model) bool { return m.chat.open },
		MsgFn:  func(m *Model, msg tea.Msg) (tea.Cmd, bool) { return m.chatMsg(msg) },
	})
}

// commandsBlock lists the module command sets a managed agent may run, with
// the exact commands (none for an agent without sets).
func (m *Model) commandsBlock(ag *model.Agent) string {
	if ag.Managed == nil || len(ag.Managed.Commands) == 0 {
		return ""
	}
	key := ag.ID + "|" + ag.Managed.Access
	for _, c := range ag.Managed.Commands {
		key += "|" + c.String()
	}
	if m.detail.cmdKey != key {
		var lines []string
		if info, err := m.app.AgentCommands(ag.ID); err != nil {
			lines = append(lines, "error: "+err.Error())
		} else {
			if info.Note != "" {
				lines = append(lines, info.Note)
			}
			for _, s := range info.Sets {
				head := s.Module + ":" + s.ID + "  " + s.Title
				if s.Warning != "" {
					head += "   ! " + s.Warning
				}
				lines = append(lines, head)
				if s.Problem != "" {
					lines = append(lines, "    problem: "+s.Problem)
				}
				for _, c := range s.Commands {
					lines = append(lines, "    "+c)
				}
			}
		}
		m.detail.cmdKey, m.detail.cmdLines = key, lines
	}
	var b strings.Builder
	b.WriteString("\n" + dimStyle.Render("Commands it may run (run_command, no shell; changes apply at the next start):") + "\n")
	for _, l := range m.detail.cmdLines {
		b.WriteString(dimStyle.Render(trunc(l, m.width-gutter)) + "\n")
	}
	return b.String()
}

// alertsBlock shows where a scheduled agent's alerts go, and what is wrong with
// delivery. It reads only what the refresh cached.
func (m *Model) alertsBlock(ag *model.Agent) string {
	if ag.Managed == nil || ag.Managed.Schedule == nil {
		return ""
	}
	v := app.RulesFor(m.st, ag)
	var parts []string
	for i := len(v.Levels) - 1; i >= 0; i-- {
		parts = append(parts, v.Levels[i].Level+" "+v.Levels[i].Text)
	}
	line := "Alerts: " + strings.Join(parts, " · ") + " · remind " + v.Remind
	var b strings.Builder
	b.WriteString(dimStyle.Render(trunc(line, m.width-gutter)) + "\n")
	if as := m.alertStat[ag.ID]; as != nil {
		var names []string
		for n := range as.Webhooks {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			b.WriteString(errStyle.Render(trunc("! webhook "+n+" is failing: "+as.Webhooks[n].Error, m.width-gutter)) + "\n")
		}
		if as.Muted {
			t := "! alerts for this agent hit the limit of 10 an hour: the current state is held back"
			if !as.Resume.IsZero() {
				t += " and is sent from " + as.Resume.UTC().Format("15:04 UTC")
			}
			b.WriteString(warnStyle.Render(trunc(t, m.width-gutter)) + "\n")
		}
		if as.Queued > 0 && len(as.Webhooks) > 0 {
			b.WriteString(dimStyle.Render(fmt.Sprintf("  %s waiting for a webhook; the newest state is retried for 24 hours", plural(as.Queued, "message", "messages"))) + "\n")
		}
	}
	if mk := m.marks[ag.ID]; mk.Renewal != "" {
		b.WriteString(warnStyle.Render("! cloud access: "+mk.Renewal) + dimStyle.Render(" (agentctl agent show "+ag.Name+")") + "\n")
	}
	return b.String()
}
