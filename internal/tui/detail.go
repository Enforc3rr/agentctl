package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

type detailState struct {
	agentID string
	tab     int
	perms   []app.ModulePerms
	err     error
	loading bool
	cursor  int // selected role within the tab
	offset  int
	picker  *picker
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
			return m, m.startBusy("planning "+ag.Name+" → "+r.Name+"…", bindPlanCmd(m.app, ag.Name, r.Name))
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
			return m, m.startBusy("planning unbind of "+r.Name+"…", unbindPlanCmd(m.app, ag.Name, r.Name))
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
			return m.startBusy("binding…", opCmd(fmt.Sprintf("Bound %s to %s.", agent, role), func() error {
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
			return m.startBusy("unbinding…", opCmd(fmt.Sprintf("Unbound %s from %s (resources: %s).", role, agent, mode), func() error {
				return m.app.Unbind(agent, role, mode)
			}))
		}
	}
	md := &modal{title: fmt.Sprintf("Unbind %s from %s", role, agent)}
	md.body = append([]string{"Deleting the cloud resources made for this binding would:"}, planLines(msg.changes)...)
	md.body = append(md.body, "", "What should happen to these cloud resources?")
	md.opts = []option{
		{"d", "delete them", run(app.ModeDelete)},
		{"k", "keep as orphan", run(app.ModeKeep)},
		{"c", "cancel", nil},
	}
	md.cursor = 2
	m.modal = md
	return m, nil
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
		b.WriteString(titleStyle.Render("Bind a role to "+ag.Name) + "\n\n")
		if len(p.roles) == 0 {
			b.WriteString(dimStyle.Render("No unbound roles. Create one with: agentctl role create <name> -m <module> ...") + "\n")
		}
		// Keep the cursor visible when there are more roles than lines.
		first, last := 0, len(p.roles)
		if room := m.bodyHeight() - 1; last > room {
			first = max(0, p.cursor-room+2)
			last = min(len(p.roles), first+room-1)
			if first > 0 {
				b.WriteString(dimStyle.Render(fmt.Sprintf("  ↑ %d more", first)) + "\n")
			}
		}
		for i := first; i < last; i++ {
			r := p.roles[i]
			line := pad(r.Name, 28) + "  " + pad(r.Module, 12) + "  " + dimStyle.Render(r.Description)
			if i == p.cursor {
				b.WriteString(selStyle.Render("> "+pad(r.Name, 28)+"  "+pad(r.Module, 12)) + "  " + dimStyle.Render(r.Description) + "\n")
			} else {
				b.WriteString("  " + line + "\n")
			}
		}
		if last < len(p.roles) {
			b.WriteString(dimStyle.Render(fmt.Sprintf("  ↓ %d more", len(p.roles)-last)) + "\n")
		}
		return b.String(), hints("enter", "plan", "esc", "cancel")
	}
	var b strings.Builder
	b.WriteString(titleStyle.Render(ag.Name) + "  " + statusStyle(ag.Status).Render(ag.Status) + dimStyle.Render("  "+ag.ID) + "\n")
	rt := ag.Runtime.Type
	if ag.Runtime.Image != "" {
		rt += " " + ag.Runtime.Image
	}
	if len(ag.Runtime.Command) > 0 {
		rt += " · " + strings.Join(ag.Runtime.Command, " ")
	}
	info := fmt.Sprintf("kind %s · runtime %s · created %s by %s", ag.Kind, rt, ag.CreatedAt.Format("2006-01-02"), ag.CreatedBy)
	if mg := ag.Managed; mg != nil {
		info = fmt.Sprintf("kind %s (managed, access %s", ag.Kind, mg.Access)
		if mg.Provider != "" {
			info += ", " + mg.Provider
		}
		if mg.Model != "" {
			info += ", " + mg.Model
		}
		info += fmt.Sprintf(") · runtime %s · created %s by %s", rt, ag.CreatedAt.Format("2006-01-02"), ag.CreatedBy)
	}
	b.WriteString(dimStyle.Render(trunc(info, m.width)) + "\n")
	if ag.Description != "" {
		b.WriteString(dimStyle.Render(trunc(ag.Description, m.width)) + "\n")
	}
	if x, ok := m.act[ag.ID]; ok {
		line := "activity " + x.Short(time.Now())
		if x.Task != "" {
			line += " · " + x.Task
		}
		b.WriteString(dimStyle.Render(trunc(line, m.width)) + "\n")
	}
	b.WriteString("\n")
	var tabs []string
	for i, t := range m.tabs() {
		label := t
		if t != "All" {
			label = strings.ToUpper(t)
		}
		if i == m.detail.tab {
			tabs = append(tabs, tabActive.Render(label))
		} else {
			tabs = append(tabs, tabStyle.Render(label))
		}
	}
	b.WriteString(strings.Join(tabs, " ") + "\n\n")

	roles := m.tabRoles()
	if len(roles) == 0 {
		b.WriteString(dimStyle.Render("No roles bound. Press b to bind one.") + "\n")
	}
	if m.detail.err != nil {
		b.WriteString(errStyle.Render("error: "+m.detail.err.Error()) + "\n")
	}
	// Build lines, remembering where each role starts for scrolling.
	var lines []string
	starts := make([]int, len(roles))
	for i, br := range roles {
		starts[i] = len(lines)
		info := fmt.Sprintf("[%s] bound %s by %s", br.role.Module, br.b.CreatedAt.Format("2006-01-02"), br.b.CreatedBy)
		if exp := br.b.ExpiryText(time.Now()); exp != "" {
			info += ", " + exp
		}
		if i == m.detail.cursor {
			lines = append(lines, selStyle.Render("> role "+br.role.Name)+"  "+dimStyle.Render(info))
		} else {
			lines = append(lines, "  role "+br.role.Name+"  "+dimStyle.Render(info))
		}
		items, errText, ok := m.permsFor(br.role)
		switch {
		case !ok && m.detail.loading:
			lines = append(lines, "    "+m.spin.View()+dimStyle.Render(" loading permissions"))
		case errText != "":
			lines = append(lines, "    "+errStyle.Render(trunc("! "+errText, m.width-6)))
		case ok && len(items) == 0:
			lines = append(lines, "    "+dimStyle.Render("(no permissions reported)"))
		}
		for _, it := range items {
			lines = append(lines, "    - "+trunc(it, m.width-8))
		}
		lines = append(lines, "")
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
	return b.String(), hints("tab", "module", "↑/↓", "role", "b", "bind", "u", "unbind", "c", "chat", "s/x", "start/stop", "e", "enroll", "r", "refresh", "esc", "back")
}

func init() {
	register(ScreenFuncs{
		Id: scrDetail, Name: "agent",
		KeyFn:  func(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) { return m.detailKey(k) },
		ViewFn: func(m *Model) (string, string) { return m.detailView() },
		Rows: []HelpRow{
			{"Agent", "tab ←/→", "switch module tab"},
			{"Agent", "c", "chat with the agent (needs agentctl serve)"},
			{"Agent", "b", "bind a role (shows the plan first)"},
			{"Agent", "u", "unbind the selected role"},
			{"Agent", "esc", "back"},
		},
		// The chat pane lives inside this screen (chat.go).
		TypeFn: func(m *Model) bool { return m.chat.open },
		MsgFn:  func(m *Model, msg tea.Msg) (tea.Cmd, bool) { return m.chatMsg(msg) },
	})
}
