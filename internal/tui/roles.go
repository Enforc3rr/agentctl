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
	foot := hints("↑/↓", "move", "enter", "spec", "w", "who has…", "n", "new role", "e", "edit perms", "d", "delete", "b", "bind", "esc", "back")
	if m.st == nil {
		return "loading…", foot
	}
	if len(m.st.Roles) == 0 {
		return "No roles yet.\n\n" + dimStyle.Render("Press n to create one, or run: agentctl role create <name> -m aws|gcp|github|kubernetes ..."), foot
	}
	header := []string{"NAME", "MODULE", "AGENTS", "DESCRIPTION"}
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
	w := colWidths(header, rows, []int{30, 12, 30, 50}, m.width)
	var b strings.Builder
	line := "  "
	for i, h := range header {
		line += pad(h, w[i]) + "  "
	}
	b.WriteString(headStyle.Render(strings.TrimRight(line, " ")) + "\n")
	visible := m.bodyHeight() - 1
	var spec []string
	if m.roles.showSpec && m.roles.cursor < len(m.st.Roles) {
		r := m.st.Roles[m.roles.cursor]
		out, _ := yaml.Marshal(r.Spec)
		spec = append(spec, "", headStyle.Render(fmt.Sprintf("spec of %s (%s)", r.Name, r.Module)))
		for _, l := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
			spec = append(spec, "  "+l)
		}
		spec = append(spec, "", headStyle.Render(fmt.Sprintf("bound agents of %s", r.Name)))
		bound := m.st.BindingsForRole(r.ID)
		for _, b := range bound {
			if a := m.st.AgentByID(b.AgentID); a != nil {
				l := "  " + a.Name
				var notes []string
				if exp := b.ExpiryText(time.Now()); exp != "" {
					notes = append(notes, exp)
				}
				if b.Incomplete {
					notes = append(notes, "incomplete: run `agentctl bind "+a.Name+" "+r.Name+"` again")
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
	if m.roles.cursor < m.roles.offset {
		m.roles.offset = m.roles.cursor
	}
	if m.roles.cursor >= m.roles.offset+visible {
		m.roles.offset = m.roles.cursor - visible + 1
	}
	for i := m.roles.offset; i < len(rows) && i < m.roles.offset+visible; i++ {
		var cells []string
		for c, v := range rows[i] {
			cells = append(cells, pad(v, w[c]))
		}
		row := strings.Join(cells, "  ")
		if i == m.roles.cursor {
			b.WriteString(selStyle.Render("> "+row) + "\n")
		} else {
			b.WriteString("  " + row + "\n")
		}
	}
	b.WriteString(strings.Join(spec, "\n"))
	return b.String(), foot
}

func init() {
	register(ScreenFuncs{
		Id: scrRoles, Name: "roles",
		InitFn: func(m *Model) tea.Cmd { m.roles.showSpec = false; return nil },
		KeyFn:  func(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) { return m.rolesKey(k) },
		ViewFn: func(m *Model) (string, string) { return m.rolesView() },
		Opens:  []OpenKey{{Key: "R"}},
		Rows: []HelpRow{
			{"Roles", "n", "new role: pick a module, fill the form (permissions are checked against the catalogue)"},
			{"Roles", "enter", "show the spec and bound agents"},
			{"Roles", "w", "who has a permission: roles and agents that hold it"},
			{"Roles", "e / d / b", "edit permissions (add, remove) / delete (confirm) / bind to an agent"},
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
