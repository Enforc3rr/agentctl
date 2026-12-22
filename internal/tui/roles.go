package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"gopkg.in/yaml.v3"
)

type rolesState struct {
	cursor   int
	offset   int
	showSpec bool
}

func (m *Model) rolesKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	n := 0
	if m.st != nil {
		n = len(m.st.Roles)
	}
	switch k.String() {
	case "esc":
		if m.roles.showSpec {
			m.roles.showSpec = false
		} else {
			m.screen = scrAgents
		}
	case "up", "k":
		if m.roles.cursor > 0 {
			m.roles.cursor--
		}
	case "down", "j":
		if m.roles.cursor < n-1 {
			m.roles.cursor++
		}
	case "enter":
		m.roles.showSpec = !m.roles.showSpec
	case "n":
		if m.busy != "" {
			return m, nil
		}
		return m, m.startBusy("loading modules…", roleModulesCmd(m.app))
	case "w":
		if m.busy != "" {
			return m, nil
		}
		m.newWhoForm()
	case "r":
		return m, loadCmd(m.app)
	default:
		m.rolesExtraKey(k.String())
	}
	return m, nil
}

func (m *Model) rolesView() (string, string) {
	foot := hints("enter", "open", "n", "new", "w", "who has", "b", "give to agent", "e", "edit", "d", "delete", "esc", "back")
	if m.st == nil {
		return "loading…", foot
	}
	if len(m.st.Roles) == 0 {
		return m.emptyState("No roles yet", "A role is a set of permissions in one module (AWS, GCP, GitHub, Kubernetes). Agents can only do what their roles allow. Press n to create one, or g to describe it to the AI.", "n", "new role"), foot
	}
	header := []string{"Name", "Module", "Agents", "Description"}
	var rows [][]string
	for _, r := range m.st.Roles {
		var agents []string
		for _, b := range m.st.BindingsForRole(r.ID) {
			if a := m.st.AgentByID(b.AgentID); a != nil {
				agents = append(agents, a.Name)
			}
		}
		an := strings.Join(agents, ",")
		if an == "" {
			an = "-"
		}
		rows = append(rows, []string{r.Name, r.Module, an, r.Description})
	}
	var b strings.Builder
	visible := m.bodyHeight() - 1
	var spec []string
	if m.roles.showSpec && m.roles.cursor < len(m.st.Roles) {
		r := m.st.Roles[m.roles.cursor]
		out, _ := yaml.Marshal(r.Spec)
		spec = append(spec, "", headStyle.Render(fmt.Sprintf("What %s allows (%s)", r.Name, r.Module)))
		for _, l := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
			spec = append(spec, "  "+l)
		}
		spec = append(spec, "", headStyle.Render(fmt.Sprintf("Agents that have %s", r.Name)))
		bound := m.st.BindingsForRole(r.ID)
		for _, b := range bound {
			if a := m.st.AgentByID(b.AgentID); a != nil {
				l := "  " + a.Name
				var notes []string
				if exp := b.ExpiryText(time.Now()); exp != "" {
					notes = append(notes, exp)
				}
				if b.Incomplete {
					notes = append(notes, "setup unfinished: run `agentctl bind "+a.Name+" "+r.Name+"` again")
				}
				if len(notes) > 0 {
					l += dimStyle.Render("  (" + strings.Join(notes, "; ") + ")")
				}
				spec = append(spec, l)
			}
		}
		if len(bound) == 0 {
			spec = append(spec, "  "+dimStyle.Render("none"))
		}
		visible -= len(spec)
		if visible < 3 {
			visible = 3
		}
	}
	b.WriteString(m.table(tableSpec{id: "roles", head: header, rows: rows, max: []int{30, 12, 30, 50}, sel: m.roles.cursor, offset: &m.roles.offset, visible: max(1, visible)}))
	b.WriteString(strings.Join(spec, "\n"))
	return b.String(), foot
}

func init() {
	register(ScreenFuncs{
		Id: scrRoles, Name: "roles", SummaryFn: func(m *Model) string {
			if m.st == nil {
				return ""
			}
			return plural(len(m.st.Roles), "role", "roles")
		},
		InitFn: func(m *Model) tea.Cmd { m.roles.showSpec = false; return nil },
		KeyFn:  func(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) { return m.rolesKey(k) },
		ViewFn: func(m *Model) (string, string) { return m.rolesView() },
		Opens:  []OpenKey{{Key: "R"}},
		Rows: []HelpRow{
			{"Roles", "n", "new role: pick a module, fill the form (permissions are checked against the catalogue)"},
			{"Roles", "enter", "open: what the role allows and which agents have it"},
			{"Roles", "w", "who has a permission: roles and agents that hold it"},
			{"Roles", "e / d / b", "edit permissions / delete (asks first) / give the role to an agent"},
		},
		MsgFn: func(m *Model, msg tea.Msg) (tea.Cmd, bool) {
			var cmd tea.Cmd
			switch msg := msg.(type) {
			case roleModulesMsg:
				_, cmd = m.onRoleModules(msg)
			case roleCheckMsg:
				_, cmd = m.onRoleCheck(msg)
			case roleEditMsg:
				cmd = m.onRoleEdit(msg)
			case formDoneMsg:
				if msg.id != scrRoles {
					return nil, false
				}
				cmd = m.onFormDone(msg)
			case roleCreatedMsg:
				_, cmd = m.onRoleCreated(msg)
			default:
				return nil, false
			}
			return cmd, true
		},
	})
}
