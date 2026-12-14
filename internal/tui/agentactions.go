package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// Agent actions that live in the palette: they apply to the selected agent
// (agents list), the open agent (detail screen) or one you pick.

// withAgent runs fn with the agent the screen is about, or asks which one.
func (m *Model) withAgent(title string, fn func(name string) tea.Cmd) tea.Cmd {
	switch m.screen {
	case scrDetail:
		if a := m.detailAgent(); a != nil {
			return fn(a.Name)
		}
	case scrAgents:
		if a := m.selectedAgent(); a != nil {
			return fn(a.Name)
		}
	}
	if m.st == nil || len(m.st.Agents) == 0 {
		m.setFlash(false, "no agents yet: press n on the agents screen to create one")
		return nil
	}
	var names []string
	for _, a := range m.st.Agents {
		names = append(names, a.Name)
	}
	sort.Strings(names)
	m.pickModal(title, nil, names, fn)
	return nil
}

func agentAction(name, group, key string, fn func(m *Model, agent string) tea.Cmd) {
	registerAction(Action{Name: name, Group: group, Key: key, Run: func(m *Model) tea.Cmd {
		return m.withAgent(name+": which agent?", func(agent string) tea.Cmd { return fn(m, agent) })
	}})
}

func (m *Model) rotateToken(agent string) tea.Cmd {
	return m.startBusy("rotating the token of "+agent+"…", func() tea.Msg {
		grace := m.app.WS.LiveClockIn().GraceDuration()
		ok, err := m.app.RotateAgentToken(agent, grace)
		if err == nil && !ok {
			err = fmt.Errorf("%s has no control token to rotate (it is not running as a local or docker agent, or a remote agent that has not joined yet)", agent)
		}
		return opMsg{fmt.Sprintf("Rotated the control token of %s; the old one works for %s.", agent, grace), err}
	})
}

func init() {
	agentAction("Agent: rotate control token", "Agents", "", func(m *Model, agent string) tea.Cmd { return m.rotateToken(agent) })
	agentAction("Agent: revoke access to serve", "Agents", "", func(m *Model, agent string) tea.Cmd {
		m.confirmModal("Revoke "+agent+"?", []string{
			"Its control token and any unused join token are removed; its next request is refused.",
			"A running local agent is not stopped. Cloud credentials already issued stay valid until they expire.",
		}, "revoke", func() tea.Cmd {
			return m.startBusy("revoking "+agent+"…", opCmd("Revoked the control token and any join token of "+agent+".", func() error { return m.app.RevokeAgent(agent) }))
		})
		return nil
	})
	agentAction("Agent: show logs", "Agents", "", func(m *Model, agent string) tea.Cmd {
		return m.openViewer(scrLogs, agent, true, func() ([]string, error) {
			s, err := m.app.AgentLogs(agent, 256<<10)
			if err != nil {
				return nil, err
			}
			if s == "" {
				return []string{dimStyle.Render("(no output yet, or this runtime keeps no log)")}, nil
			}
			return strings.Split(strings.TrimRight(s, "\n"), "\n"), nil
		})
	})
	agentAction("Agent: write credential files", "Agents", "", func(m *Model, agent string) tea.Cmd {
		return m.startBusy("issuing credentials for "+agent+"…", func() tea.Msg {
			dir, n, errs, err := m.app.WriteAgentCredentials(agent)
			if err == nil && len(errs) > 0 {
				err = fmt.Errorf("wrote credentials for %d of %d binding(s) to %s; failed: %s", n-len(errs), n, m.shortPaths(dir), strings.Join(errs, "; "))
			}
			return opMsg{"Wrote credentials to " + m.shortPaths(dir) + " (values are not shown here).", err}
		})
	})
	agentAction("Agent: unused permissions", "Agents", "", func(m *Model, agent string) tea.Cmd {
		return m.openViewer(scrUnused, agent, false, func() ([]string, error) {
			reps, err := m.app.UnusedPermissions(agent, 30*24*time.Hour)
			if err != nil {
				return nil, err
			}
			return usageLines(reps), nil
		})
	})
	registerAction(Action{Name: "Agents: refresh credentials of all running agents", Group: "Agents", Run: func(m *Model) tea.Cmd {
		m.confirmModal("Refresh all running agents?", []string{
			"Re-issues the credential files of every running agent and rotates the control token",
			"of each local one (the old token works for the grace period).",
		}, "refresh", func() tea.Cmd { return m.refreshAll() })
		return nil
	}})
}

func (m *Model) refreshAll() tea.Cmd {
	{
		return m.startBusy("refreshing running agents…", func() tea.Msg {
			res, rotated, err := m.app.RefreshRunning(true)
			if err != nil {
				return opMsg{"", err}
			}
			var failed []string
			for n, e := range res {
				if e != nil {
					failed = append(failed, n+": "+e.Error())
				}
			}
			sort.Strings(failed)
			if len(failed) > 0 {
				return opMsg{"", fmt.Errorf("%d agent(s) failed: %s", len(failed), strings.Join(failed, "; "))}
			}
			return opMsg{fmt.Sprintf("Refreshed %d running agent(s); rotated %d token(s).", len(res), len(rotated)), nil}
		})
	}
}

func init() {
	registerAction(Action{Name: "Agent: new", Group: "Agents", Key: "n", Run: func(m *Model) tea.Cmd { m.screen = scrAgents; m.newAgentForm(); return nil }})
	agentAction("Agent: start", "Agents", "s", func(m *Model, name string) tea.Cmd {
		return m.startBusy("starting "+name+"…", opCmd("Started "+name+".", func() error { _, err := m.app.StartAgent(name); return err }))
	})
	agentAction("Agent: stop", "Agents", "x", func(m *Model, name string) tea.Cmd {
		return m.startBusy("stopping "+name+"…", opCmd("Stopped "+name+".", func() error { return m.app.StopAgent(name) }))
	})
	agentAction("Agent: delete", "Agents", "d", func(m *Model, name string) tea.Cmd {
		return m.startBusy("planning delete of "+name+"…", deletePlanCmd(m.app, name))
	})
	agentAction("Agent: enrol a remote agent", "Agents", "e", func(m *Model, name string) tea.Cmd { m.enrollModal(name); return nil })
	agentAction("Agent: chat", "Agents", "enter, c", func(m *Model, name string) tea.Cmd {
		if m.st == nil {
			return nil
		}
		for _, a := range m.st.Agents {
			if a.Name == name {
				cmd := m.openDetail(a.ID)
				return tea.Batch(cmd, m.openChat(a.Name, a.ID))
			}
		}
		return nil
	})
	agentAction("Agent: details and permissions", "Agents", "enter", func(m *Model, name string) tea.Cmd {
		if m.st != nil {
			for _, a := range m.st.Agents {
				if a.Name == name {
					return m.openDetail(a.ID)
				}
			}
		}
		return nil
	})
	agentAction("Agent: bind a role", "Agents", "enter, b", func(m *Model, name string) tea.Cmd {
		if m.st == nil {
			return nil
		}
		var roles []string
		for _, r := range m.st.Roles {
			roles = append(roles, r.Name)
		}
		sort.Strings(roles)
		m.pickModal("Bind "+name+" to which role?", nil, roles, func(role string) tea.Cmd {
			return m.startBusy("planning "+name+" → "+role+"…", bindPlanCmd(m.app, name, role))
		})
		return nil
	})
	for _, n := range []struct {
		name, key string
		id        screen
	}{
		{"Go to: roles", "R", scrRoles}, {"Go to: permission catalogue", "c", scrCatalog},
		{"Go to: audit log", "a", scrAudit}, {"Go to: agents", "esc", scrAgents},
	} {
		id := n.id
		registerAction(Action{Name: n.name, Group: "Go to", Key: n.key, Run: func(m *Model) tea.Cmd { return m.open(id) }})
	}
}

// usageLines renders an unused-permissions report like `agentctl unused`.
func usageLines(reps []app.UsageReport) []string {
	if len(reps) == 0 {
		return []string{dimStyle.Render("This agent holds no roles.")}
	}
	var out []string
	for _, r := range reps {
		out = append(out, headStyle.Render(r.Module+" / "+r.Role))
		switch {
		case r.Error != "":
			out = append(out, "  "+errStyle.Render("error: "+r.Error))
		case r.Message != "":
			out = append(out, "  "+dimStyle.Render(r.Message))
		}
		for _, row := range r.Rows {
			state := "never used"
			if row.LastUsed != nil {
				state = "used " + row.LastUsed.Local().Format("2006-01-02")
			}
			line := "  " + pad(row.Permission, 44) + " " + state
			if row.Unused {
				line = warnStyle.Render(line)
			}
			out = append(out, line)
		}
		for _, s := range r.Suggest {
			out = append(out, "  "+keyStyle.Render("could remove: ")+s)
		}
		if r.Note != "" {
			out = append(out, "  "+dimStyle.Render(r.Note))
		}
		out = append(out, "")
	}
	return out
}
