package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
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
	if m.aiResizeKey(k.String()) {
		return m, nil
	}
	if m.aiFocused() {
		return m.aiKey(k)
	}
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
	case "f":
		m.filtering = true
		return m, m.filter.Focus()
	case "/", "tab", "A":
		return m, m.aiFocus()
	case "esc":
		m.filter.SetValue("")
	case "r":
		m.flash = ""
		return m, loadCmd(m.app)
	case "enter":
		if a := m.selectedAgent(); a != nil {
			return m, m.openDetail(a.ID)
		}
	case "t":
		if a := m.selectedAgent(); a != nil {
			return m, m.openRuns(a)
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
	md := &modal{title: "Delete agent " + name + "?", danger: true}
	if len(msg.plans) == 0 {
		md.body = []string{"It has no roles, so nothing in the cloud changes."}
		md.opts = []option{{"y", "delete agent " + name, del(app.ModeDelete)}, {"n", "cancel, keep it", nil}}
		md.cursor = 1
	} else {
		var roles []string
		for r := range msg.plans {
			roles = append(roles, r)
		}
		sort.Strings(roles)
		md.body = append(md.body, "Roles survive and can be given to other agents.", "Deleting the cloud resources made for this agent would:", "")
		for _, r := range roles {
			md.body = append(md.body, headStyle.Render("role "+r))
			md.body = append(md.body, planLines(msg.plans[r])...)
		}
		md.body = append(md.body, "", "What should happen to these cloud resources?")
		md.opts = []option{
			{"d", "delete agent and its cloud resources", del(app.ModeDelete)},
			{"k", "delete agent, keep resources as orphans", del(app.ModeKeep)},
			{"c", "cancel, keep the agent", nil},
		}
		md.cursor = 2
		md.list = true // long labels: one per line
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

// statusCell draws "● running" on base: the dot breathes for a running agent,
// the word has the status colour.
func (m *Model) statusCell(status, txt string, base lipgloss.Style) string {
	glyph := statusGlyph(status)
	bg := base.GetBackground()
	dot := m.dotStyle(status).Background(bg).Render(glyph)
	word := base.Foreground(statusColor(status)).Render(strings.TrimPrefix(txt, glyph))
	return dot + word
}

// agentsSummary is the muted line after the title: "3 · 1 running".
func agentsSummary(m *Model) string {
	if m.st == nil {
		return ""
	}
	n, run := len(m.st.Agents), 0
	for _, a := range m.st.Agents {
		if a.Status == model.StatusRunning {
			run++
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("%d · %d running", n, run)
}

func (m *Model) agentsView() (string, string) {
	lay := m.aiLayout()
	if lay.mode == aiOff {
		return m.agentsList()
	}
	if m.aiViewing() {
		var out []string
		for _, l := range m.aiViewLines(m.width-2*gutter, m.bodyTotal()-2) {
			out = append(out, bleed+strings.Repeat(" ", gutter)+l)
		}
		return strings.Join(out, "\n") + "\n", m.aiFooter()
	}
	if lay.mode == aiFull {
		return m.aiCompose("", lay), m.aiFooter()
	}
	saveW, saveCut := m.width, m.aiCut
	if lay.mode == aiSide {
		m.width = lay.listW
	} else {
		m.aiCut = lay.panelH
	}
	list, foot := m.agentsList()
	m.width, m.aiCut = saveW, saveCut
	if m.aiFocused() {
		foot = m.aiFooter()
	} else if lay.mode == aiSide {
		foot += hintSep + hints("ctrl+←/→", "resize AI", "ctrl+o", "AI full width")
	}
	return m.aiCompose(list, lay), foot
}

// anySchedule reports whether some agent repeats its task.
func (m *Model) anySchedule() bool {
	if m.st == nil {
		return false
	}
	for _, a := range m.st.Agents {
		if a.Managed != nil && a.Managed.Schedule != nil {
			return true
		}
	}
	return false
}

// lastRunText is "2 min ago · alert" for the Last run column.
func lastRunText(r transcript.Meta) string {
	w := levelWord(r)
	t := r.Start
	if !r.End.IsZero() {
		t = r.End
	}
	return ago(t) + " · " + w
}

// lastRunCompact is "2m ago · alert" for a narrow list.
func lastRunCompact(r transcript.Meta) string {
	t := r.Start
	if !r.End.IsZero() {
		t = r.End
	}
	d := time.Since(t)
	var a string
	switch {
	case d < time.Minute:
		a = "now"
	case d < time.Hour:
		a = fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		a = fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		a = fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
	return a + " · " + levelWord(r)
}

func (m *Model) agentsList() (string, string) {
	foot := hints("enter", "open", "n", "new", "s", "start", "x", "stop", "t", "runs", "d", "delete", "tab", "ask AI", "f", "filter")
	var b strings.Builder
	if m.filtering || m.filter.Value() != "" {
		b.WriteString(m.filter.View() + "\n\n")
	}
	if m.st == nil {
		if m.loadErr == nil {
			b.WriteString(m.spin.View() + " " + dimStyle.Render("loading…") + "\n")
		}
		return b.String(), foot
	}
	agents := m.visibleAgents()
	if len(m.st.Agents) == 0 {
		foot = hints("n", "new", "R", "roles")
		return m.emptyState("No agents yet", "A sandboxed AI tool that can only do what its roles allow.", "n", "new agent"), foot
	}
	if len(agents) == 0 {
		b.WriteString(dimStyle.Render("No agent matches the filter. Press esc to clear it.") + "\n")
		return b.String(), foot
	}
	header := []string{"Name", "Kind", "Status", "Activity", "Runtime", "Modules", "Roles", "Schedule", "Last run", "Last run"}
	caps := []int{30, 14, 11, 20, 8, 30, 5, 22, 26, 22}
	// a narrow list (next to the AI panel) drops Activity first, then Runtime
	keep := []int{0, 1, 2, 3, 4, 5, 6}
	if m.width < 90 {
		keep = []int{0, 1, 2, 4, 5, 6}
	}
	if m.width < 78 {
		keep = []int{0, 1, 2, 5, 6}
	}
	// Schedule and Last run appear when some agent has a schedule and there is room.
	if m.anySchedule() {
		if m.width >= 120 {
			keep = []int{0, 1, 2, 7, 8, 4, 5, 6}
		} else {
			// A narrow list (the default 120 columns with the AI panel open):
			// Modules and Roles give way to one compact Last run column.
			keep = []int{0, 1, 2, 9}
		}
	}
	var rows [][]string
	for _, a := range agents {
		mods := strings.Join(m.st.ModulesForAgent(a.ID), ",")
		if mods == "" {
			mods = "-"
		}
		full := []string{a.Name, a.Kind, statusText(a.Status), m.activityCell(a.ID), a.Runtime.Type, mods, fmt.Sprint(len(m.st.BindingsForAgent(a.ID))), "–", "–", "—"}
		if a.Managed != nil && a.Managed.Schedule != nil {
			full[7] = a.Managed.Schedule.Describe()
		}
		if lr, ok := m.lastRuns[a.ID]; ok {
			full[8] = lastRunText(lr)
			full[9] = lastRunCompact(lr)
		}
		if a.Managed != nil && a.Managed.Schedule != nil && a.Managed.Schedule.Paused {
			full[9] = "paused"
		}
		var r []string
		for _, k := range keep {
			r = append(r, full[k])
		}
		rows = append(rows, r)
	}
	var kh []string
	var kc []int
	for _, k := range keep {
		kh, kc = append(kh, header[k]), append(kc, caps[k])
	}
	visible := m.bodyHeight() - 1
	if m.filtering || m.filter.Value() != "" {
		visible -= 2
	}
	b.WriteString(m.table(tableSpec{
		id: "agents", head: kh, rows: rows, max: kc,
		sel: m.cursor, offset: &m.offset, visible: max(1, visible),
		cell: func(r, c int, txt string, base lipgloss.Style) string {
			switch keep[c] {
			case 0:
				return base.Render(txt)
			case 2:
				return m.statusCell(agents[r].Status, txt, base)
			case 8, 9:
				if ag := agents[r]; keep[c] == 9 && ag.Managed != nil && ag.Managed.Schedule != nil && ag.Managed.Schedule.Paused {
					return base.Foreground(warnCol).Render(txt)
				}
				if lr, ok := m.lastRuns[agents[r].ID]; ok {
					return base.Foreground(levelStyle(levelWord(lr)).GetForeground()).Render(txt)
				}
			}
			return base.Foreground(muted).Render(txt)
		},
	}))
	return b.String(), foot
}

func init() {
	register(ScreenFuncs{
		Id: scrAgents, Name: "agents", SummaryFn: agentsSummary,
		KeyFn:  func(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) { return m.agentsKey(k) },
		ViewFn: func(m *Model) (string, string) { return m.agentsView() },
		TypeFn: func(m *Model) bool { return m.filtering || m.aiFocused() },
		MsgFn:  func(m *Model, msg tea.Msg) (tea.Cmd, bool) { return m.aiMsg(msg) },
		Rows: []HelpRow{
			{"Agents", "↑/↓ j/k", "move"}, {"Agents", "enter", "open agent"}, {"Agents", "s / x", "start / stop agent"}, {"Agents", "e", "enrol a remote agent (one-time join command)"},
			{"Agents", "n", "new agent: pick Claude Code, Claude API, Codex, OpenAI or OpenRouter, where it runs and permissions (tab next, ctrl+s start, esc cancel; Custom program opens the full form)"},
			{"Agents", "d", "delete agent (asks what to do with its cloud resources)"},
			{"Agents", "f", "filter"}, {"Agents", "tab or /", "focus the AI panel: type a request, answer its questions, review, ctrl+s creates (A too)"}, {"Agents", "ctrl+←/→", "resize the AI panel in 10% steps (30% to 80%, from 110 columns; remembered)"}, {"Agents", "ctrl+o", "AI panel full width and back (from 110 columns)"}, {"Agents", "v", "at an assistant step prompt in the AI panel (never while typing): view the newest command output in full"}, {"Agents", "esc / tab", "in the AI panel: back to the list (esc while waiting cancels)"}, {"Agents", "r", "refresh"}, {"Agents", "R", "roles"}, {"Agents", "c", "permission catalogue"}, {"Agents", "a", "audit log"},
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
