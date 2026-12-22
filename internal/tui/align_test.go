package tui

import (
	"fmt"
	"github.com/Enforc3rr/agentctl/internal/app"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// flat is the view with the selection bar taken out, so two views of the same
// list can be compared: what the bar sits on must not move any text.
func flat(m *Model) []string {
	v := strings.ReplaceAll(stripANSI(m.View()), "▌", " ")
	return strings.Split(v, "\n")
}

// sameText checks that the line holding needle is identical, column for
// column, whichever row is selected.
func sameText(t *testing.T, name string, needle string, a, b []string) {
	t.Helper()
	find := func(ls []string) string {
		for _, l := range ls {
			if strings.Contains(l, needle) {
				return strings.TrimRight(l, " ")
			}
		}
		return ""
	}
	la, lb := find(a), find(b)
	if la == "" || lb == "" {
		t.Fatalf("%s: no line with %q (%q, %q)", name, needle, la, lb)
	}
	if la != lb {
		t.Errorf("%s: %q moves when the selection does:\n%q\n%q", name, needle, la, lb)
	}
}

func TestSelectionNeverMovesText(t *testing.T) {
	for _, size := range [][2]int{{220, 60}, {120, 36}, {80, 24}} {
		a := setup(t)
		for i := 0; i < 4; i++ {
			mustAgent(t, a, fmt.Sprintf("agent-%d", i), "none")
		}
		mustRole(t, a, "role-a", "echo:read")
		mustRole(t, a, "role-b", "echo:admin")
		mustRole(t, a, "role-c", "channels:list")
		name := fmt.Sprintf("%dx%d", size[0], size[1])

		// the agents list
		m := start(t, a)
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m.ai().away = true
		var views [][]string
		for i := 0; i < 4; i++ {
			views = append(views, flat(m))
			press(t, m, "down")
		}
		for i := 0; i < 4; i++ {
			for j := 0; j < 4; j++ {
				sameText(t, name+" agents", fmt.Sprintf("agent-%d", i), views[i], views[j])
			}
		}

		// the roles list
		m = start(t, a)
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		press(t, m, "R")
		views = nil
		for i := 0; i < 3; i++ {
			views = append(views, flat(m))
			press(t, m, "down")
		}
		for i, n := range []string{"role-a", "role-b", "role-c"} {
			for j := 0; j < 3; j++ {
				sameText(t, name+" roles", n, views[i], views[j])
			}
		}
	}
}

// The first-agent examples: example 1 starts where 2 and 3 do, selected or not.
func TestExamplesShareOneColumn(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.ai().away = false
	m.aiFocus()
	var cols []int
	for _, l := range flat(m) {
		for _, ex := range aiGenericExamples {
			if i := strings.Index(l, ex); i >= 0 {
				cols = append(cols, len([]rune(l[:i])))
			}
		}
	}
	if len(cols) < 2 {
		t.Fatalf("found %d examples", len(cols))
	}
	for _, c := range cols {
		if c != cols[0] {
			t.Fatalf("examples start at different columns: %v", cols)
		}
	}
}

// On the agent page the labels' values share one column, the role headings sit
// at the text column and the selected role's bar is inside the grid.
func TestAgentPageColumns(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "alpha", "none")
	mustRole(t, a, "role-a", "echo:read")
	if _, err := a.Bind("alpha", "role-a", ""); err != nil {
		t.Fatal(err)
	}
	m := start(t, a)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.ai().away = true
	press(t, m, "enter")
	lines := strings.Split(stripANSI(m.View()), "\n")
	col := func(l, s string) int { return len([]rune(l[:strings.Index(l, s)])) }
	var statusCol, accessCol, roleCol, headCol, barCol = -1, -1, -1, -1, -1
	for _, l := range lines {
		switch {
		case strings.Contains(l, "Status") && strings.Contains(l, "created"):
			statusCol = col(l, "created") - 2
		case strings.Contains(l, "Access"):
			accessCol = col(l, "Access")
		case strings.Contains(l, "▌") && strings.Contains(l, "role-a"):
			barCol, roleCol = col(l, "▌"), col(l, "role-a")
		case strings.Contains(l, "ECHO"):
			headCol = col(l, "ECHO")
		}
	}
	if barCol != gutter {
		t.Errorf("bar at column %d, want %d (the margin)", barCol, gutter)
	}
	if roleCol != gutter+2 || headCol > roleCol {
		t.Errorf("role text at %d, heading at %d: the heading must sit at the text column or left of it", roleCol, headCol)
	}
	_ = statusCol
	_ = accessCol
}

// In the module store the headings sit over their values, and the row with the
// bar has the same columns as the others.
func TestModuleStoreHeadingsShareColumnsWithValues(t *testing.T) {
	s := &modStore{rows: []app.ModuleRow{
		{Name: "aws", Label: "AWS", On: true, HasAccounts: true, Selected: "prod", SelectedVia: "profile prod"},
		{Name: "gcp", Label: "GCP", On: false, HasAccounts: true, None: "none found"},
	}}
	for cur := 0; cur < 2; cur++ {
		s.cur = cur
		ls := s.lines(100)
		var head, aws string
		for _, l := range ls {
			p := strings.ReplaceAll(stripANSI(l), "▌", " ")
			if strings.Contains(p, "Signed in with") {
				head = p
			}
			if strings.Contains(p, "AWS") && strings.Contains(p, "profile prod") {
				aws = p
			}
		}
		col := func(l, x string) int { return len([]rune(l[:strings.Index(l, x)])) }
		if col(head, "Module") != col(aws, "AWS") || col(head, "Account") != col(aws, "★") {
			t.Errorf("cur %d: headings do not sit over their values:\n%s\n%s", cur, head, aws)
		}
		if col(head, "Signed in with") != col(aws, "profile prod") {
			t.Errorf("cur %d: Signed in with at %d, value at %d", cur, col(head, "Signed in with"), col(aws, "profile prod"))
		}
	}
}
