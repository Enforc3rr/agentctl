package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// Agent detail leads with what the agent can access, groups roles by module
// and uses the words "give role" and "remove role".
func TestIntuitiveDetailAccessAndGrouping(t *testing.T) {
	for _, sz := range [][2]int{{120, 36}, {80, 24}} {
		a := setup(t)
		mustAgent(t, a, "alpha-agent", "none")
		mustRole(t, a, "echo-read", "echo:read", "channels:list")
		m := start(t, a)
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		press(t, m, "enter")
		wantIn(t, m.View(), "No access yet", "give role", "remove role")
		wantNotIn(t, m.View(), "unbind")
		// error path: give a role, cancel at the plan, nothing changes.
		press(t, m, "b")
		wantIn(t, m.View(), "Give a role to alpha-agent", "echo-read")
		press(t, m, "esc")
		press(t, m, "b", "enter")
		press(t, m, "n")
		if len(mustLoad(t, a).BindingsForAgent(mustLoad(t, a).AgentByID(m.detail.agentID).ID)) != 0 {
			t.Fatal("cancel bound a role")
		}
		press(t, m, "b", "enter", "y")
		v := m.View()
		wantIn(t, v, "Access:", "1 role", "ECHO", "echo-read", "echo:read")
		for _, l := range strings.Split(stripANSI(v), "\n") {
			if strings.Contains(l, "▌ echo-read") && !strings.Contains(l, "channels:list") {
				t.Fatalf("a role should be one line with what it grants:\n%s", v)
			}
		}
		wantNotIn(t, v, "tok-")
	}
}

func TestIntuitiveEmptyStatesSayWhatToDo(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, "R")
	flat := strings.Join(strings.Fields(stripANSI(m.View())), " ")
	wantIn(t, flat, "Press n to create one, or g to describe it to the AI")
	press(t, m, "esc", "a")
	wantIn(t, m.View(), "filter")
	press(t, m, "/")
	wantIn(t, m.View(), "Filter the audit log")
}
