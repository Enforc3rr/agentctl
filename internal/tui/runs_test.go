package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

func TestRunsAndTranscriptScreens(t *testing.T) {
	a := setup(t)
	if _, err := a.CreateAgent(app.CreateAgentOpts{Name: "mon", Kind: model.KindCodex, Managed: &model.ManagedSpec{Task: "check", Schedule: &model.Schedule{Every: "5m"}}}); err != nil {
		t.Fatal(err)
	}
	mustAgent(t, a, "plain", "local")
	st, _ := a.Load()
	var id string
	for _, ag := range st.Agents {
		if ag.Name == "mon" {
			id = ag.ID
		}
	}
	rec := transcript.NewRecorder(a.WS.LocalPath("agents", id), func() []string { return nil }, t.Logf)
	var ids []string
	for _, word := range []string{"one", "two"} {
		u := rec.Begin(transcript.KindSchedule, "timer")
		u.Prompt("check " + word)
		u.Tool("1", "Bash", "ls")
		u.Result("1", "out \x1b[2J "+word, false)
		u.Reply("all " + word + "\nLEVEL: ok")
		u.End(transcript.StatusCompleted, "ok", "all "+word)
		ids = append(ids, u.ID())
	}
	m := New(a)
	m.width, m.height = 100, 30
	drain(t, m, loadCmd(a))
	// A plain agent has no runs: t only says so.
	m.cursor = 0
	for i, ag := range m.visibleAgents() {
		if ag.Name == "plain" {
			m.cursor = i
		}
	}
	_, cmd := m.Update(key("t"))
	drain(t, m, cmd)
	if m.screen != scrAgents || !strings.Contains(m.flash, "not a managed agent") {
		t.Fatalf("screen %s flash %q", m.screen, m.flash)
	}
	for i, ag := range m.visibleAgents() {
		if ag.Name == "mon" {
			m.cursor = i
		}
	}
	_, cmd = m.Update(key("t"))
	drain(t, m, cmd)
	v := m.View()
	if m.screen != scrRuns || !strings.Contains(v, "all two") || !strings.Contains(v, "every 5 min") || !strings.Contains(v, "kept until deleted") {
		t.Fatalf("runs screen %s:\n%s", m.screen, v)
	}
	_, cmd = m.Update(key("enter"))
	drain(t, m, cmd)
	v = m.View()
	if m.screen != scrTranscript || !strings.Contains(v, "check two") || !strings.Contains(v, "LEVEL: ok") || !strings.Contains(v, "removed from transcripts") {
		t.Fatalf("transcript %s:\n%s", m.screen, v)
	}
	if strings.Contains(v, "\x1b[2J") {
		t.Fatal("a control sequence from a tool result reached the screen")
	}
	// Previous run with [.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("[")})
	drain(t, m, cmd)
	if v = m.View(); !strings.Contains(v, "check one") {
		t.Fatalf("prev run:\n%s", v)
	}
	// Search.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	for _, r := range "LEVEL" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m.Update(key("enter"))
	if v = m.View(); !strings.Contains(v, "match 1 of") {
		t.Fatalf("search:\n%s", v)
	}
	m.Update(key("esc")) // clears the search
	m.Update(key("esc")) // back to runs
	_, cmd = m.Update(key("esc"))
	_ = cmd
	if m.screen != scrAgents {
		t.Fatalf("screen %s", m.screen)
	}
	// Delete all runs from the runs screen.
	m.cursor = 0
	for i, ag := range m.visibleAgents() {
		if ag.Name == "mon" {
			m.cursor = i
		}
	}
	_, cmd = m.Update(key("t"))
	drain(t, m, cmd)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	if m.modal == nil || !strings.Contains(m.modal.title, "Delete runs") {
		t.Fatal("no confirmation")
	}
	if a.CountRuns("mon") != 2 {
		t.Fatal("deleted before the answer")
	}
}

// A narrow agents list (the default 120 columns with the assistant open) shows
// the name and the status; a list with room adds the schedule and the last run.
// Modules, roles, kind and activity are on the agent's page.
func TestNarrowListShowsNameAndStatus(t *testing.T) {
	a := setup(t)
	st, last, _, _, _ := SampleSchedule(time.Now())
	for _, size := range [][2]int{{120, 36}, {100, 30}, {80, 24}} {
		m := NewPreview(a, st, size[0], size[1])
		m.PreviewLastRuns(last)
		v := m.View()
		for _, want := range []string{"Name", "Status", "vm-monitor"} {
			if !strings.Contains(v, want) {
				t.Fatalf("%v lacks %q:\n%s", size, want, v)
			}
		}
		for _, bad := range []string{"Modules", "Kind", "Activity", "Runtime"} {
			if strings.Contains(v, bad) {
				t.Fatalf("%v still shows %q:\n%s", size, bad, v)
			}
		}
	}
	m := NewPreview(a, st, 220, 60)
	m.PreviewLastRuns(last)
	wantIn(t, m.View(), "Schedule", "Last run", "2m ago · alert")
}
