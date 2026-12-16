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

func (m *Model) visibleAgents() []*model.Agent {
	if m.st == nil {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(m.filter.Value()))
	var out []*model.Agent
	for _, a := range m.st.Agents {
		if q != "" {
			hay := strings.ToLower(strings.Join([]string{a.Name, a.Kind, a.Status, a.Runtime.Type, strings.Join(m.st.ModulesForAgent(a.ID), " ")}, " "))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, a)
	}
	return out
}

func (m *Model) selectedAgent() *model.Agent {
	v := m.visibleAgents()
	if m.cursor >= 0 && m.cursor < len(v) {
		return v[m.cursor]
	}
	return nil
}

func (m *Model) agentsKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.filtering {
		switch k.String() {
		case "esc":
			m.filtering = false
			m.filter.Blur()
			m.filter.SetValue("")
			m.cursor = 0
			return m, nil
		case "enter", "down", "up":
			m.filtering = false
			m.filter.Blur()
			return m, nil
		}
		var cmd tea.Cmd
		m.filter, cmd = m.filter.Update(k)
		m.cursor = 0
		return m, cmd
	}
	n := len(m.visibleAgents())
	switch k.String() {
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		if m.cursor < n-1 {
			m.cursor++
		}
	case "home", "g":
		m.cursor = 0
	case "end", "G":
		m.cursor = n - 1
	case "/":
		m.filtering = true
		return m, m.filter.Focus()
	case "esc":
		m.filter.SetValue("")
	case "r":
		m.flash = ""
		return m, loadCmd(m.app)
	case "enter":
		if a := m.selectedAgent(); a != nil {
			return m, m.openDetail(a.ID)
		}
	case "n":
		m.launchForm()
	case "s":
		if a := m.selectedAgent(); a != nil {
			name := a.Name
			return m, m.startBusy("starting "+name+"…", opCmd("Started "+name+".", func() error {
				_, err := m.app.StartAgent(name)
				return err
			}))
		}
	case "x":
		if a := m.selectedAgent(); a != nil {
			name := a.Name
			return m, m.startBusy("stopping "+name+"…", opCmd("Stopped "+name+".", func() error { return m.app.StopAgent(name) }))
		}
	case "e":
		if a := m.selectedAgent(); a != nil {
			m.enrollModal(a.Name)
		}
	case "d":
		if a := m.selectedAgent(); a != nil {
			return m, m.startBusy("planning delete of "+a.Name+"…", deletePlanCmd(m.app, a.Name))
		}
	}
	return m, nil
}

func (m *Model) onDeletePlan(msg deletePlanMsg) (tea.Model, tea.Cmd) {
	m.busy = ""
	if msg.err != nil {
		m.setFlash(false, "%v", msg.err)
		return m, nil
	}
	name := msg.agent
	del := func(mode app.DeleteMode) func() tea.Cmd {
		return func() tea.Cmd {
			return m.startBusy("deleting "+name+"…", opCmd(fmt.Sprintf("Deleted agent %s (cloud resources: %s).", name, mode), func() error {
				return m.app.DeleteAgent(name, mode)
			}))
		}
	}
	md := &modal{title: "Delete agent " + name + "?"}
	if len(msg.plans) == 0 {
		md.body = []string{"It has no roles, so nothing in the cloud changes."}
		md.opts = []option{{"y", "delete", del(app.ModeDelete)}, {"n", "cancel", nil}}
		md.cursor = 1
	} else {
		var roles []string
		for r := range msg.plans {
			roles = append(roles, r)
		}
		sort.Strings(roles)
		md.body = append(md.body, "Roles survive and can be bound to other agents.", "Deleting the cloud resources made for this agent would:", "")
		for _, r := range roles {
			md.body = append(md.body, headStyle.Render("role "+r))
			md.body = append(md.body, planLines(msg.plans[r])...)
		}
		md.body = append(md.body, "", "What should happen to these cloud resources?")
		md.opts = []option{
			{"d", "delete them", del(app.ModeDelete)},
			{"k", "keep as orphans", del(app.ModeKeep)},
			{"c", "cancel", nil},
		}
		md.cursor = 2
	}
	m.modal = md
	return m, nil
}

// activityCell is the ACTIVITY column: "working 2m ago", "silent 15m" or "-".
func (m *Model) activityCell(id string) string {
	if x, ok := m.act[id]; ok {
		return x.Short(time.Now())
	}
	return "-"
}

func (m *Model) agentsView() (string, string) {
	foot := hints("enter", "open", "n", "new", "s/x", "start/stop", "e", "enroll", "d", "delete", "/", "filter", "R", "roles", "c", "catalogue", "a", "audit", "?", "help", "q", "quit")
	var b strings.Builder
	if m.filtering || m.filter.Value() != "" {
		b.WriteString(m.filter.View() + "\n")
	}
	if m.st == nil {
		if m.loadErr == nil {
			b.WriteString(m.spin.View() + " loading…\n")
		}
		return b.String(), foot
	}
	agents := m.visibleAgents()
	if len(m.st.Agents) == 0 {
		b.WriteString("\nNo agents yet.\n\n" + dimStyle.Render("Press n to create one, or run: agentctl agent create <name>") + "\n")
		return b.String(), foot
	}
	if len(agents) == 0 {
		b.WriteString(dimStyle.Render("No agents match the filter.") + "\n")
		return b.String(), foot
	}
	header := []string{"NAME", "KIND", "STATUS", "ACTIVITY", "RUNTIME", "MODULES", "ROLES"}
	var rows [][]string
	for _, a := range agents {
		mods := strings.Join(m.st.ModulesForAgent(a.ID), ",")
		if mods == "" {
			mods = "-"
		}
		rows = append(rows, []string{a.Name, a.Kind, a.Status, m.activityCell(a.ID), a.Runtime.Type, mods, fmt.Sprint(len(m.st.BindingsForAgent(a.ID)))})
	}
	w := colWidths(header, rows, []int{30, 14, 9, 20, 8, 30, 5}, m.width)
	line := "  "
	for i, h := range header {
		line += pad(h, w[i]) + "  "
	}
	b.WriteString(headStyle.Render(strings.TrimRight(line, " ")) + "\n")
	visible := m.bodyHeight() - 2
	if m.filtering || m.filter.Value() != "" {
		visible--
	}
	if visible < 1 {
		visible = 1
	}
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+visible {
		m.offset = m.cursor - visible + 1
	}
	for i := m.offset; i < len(rows) && i < m.offset+visible; i++ {
		r := rows[i]
		var cells []string
		for c, v := range r {
			cell := pad(v, w[c])
			if c == 2 && i != m.cursor {
				cell = m.statusStyle(v).Render(cell)
			}
			cells = append(cells, cell)
		}
		row := strings.Join(cells, "  ")
		if i == m.cursor {
			b.WriteString(selStyle.Render("> "+row) + "\n")
		} else {
			b.WriteString("  " + row + "\n")
		}
	}
	b.WriteString(dimStyle.Render(fmt.Sprintf("\n%s · %s", plural(len(agents), "agent", "agents"), plural(len(m.st.Roles), "role", "roles"))) + "\n")
	return b.String(), foot
}

func init() {
	register(ScreenFuncs{
		Id: scrAgents, Name: "agents",
		KeyFn:  func(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) { return m.agentsKey(k) },
		ViewFn: func(m *Model) (string, string) { return m.agentsView() },
		TypeFn: func(m *Model) bool { return m.filtering },
		Rows: []HelpRow{
			{"Agents", "↑/↓ j/k", "move"}, {"Agents", "enter", "open agent"}, {"Agents", "s / x", "start / stop agent"}, {"Agents", "e", "enrol a remote agent (one-time join command)"},
			{"Agents", "n", "new agent: pick Claude Code, Claude API, Codex, OpenAI or OpenRouter, where it runs and permissions (tab next, ctrl+s start, esc cancel; Custom program opens the full form)"},
			{"Agents", "d", "delete agent (asks what to do with its cloud resources)"},
			{"Agents", "/", "filter"}, {"Agents", "r", "refresh"}, {"Agents", "R", "roles"}, {"Agents", "c", "permission catalogue"}, {"Agents", "a", "audit log"},
		},
		OtherFn: func(m *Model, msg tea.Msg) tea.Cmd {
			if !m.filtering {
				return nil
			}
			var cmd tea.Cmd
			m.filter, cmd = m.filter.Update(msg)
			return cmd
		},
	})
}
