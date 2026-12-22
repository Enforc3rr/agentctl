package tui

import (
	"github.com/Enforc3rr/agentctl/internal/model"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/app"
)

func takeOverPlanFor() *app.TakeOverPlan {
	return &app.TakeOverPlan{Old: "vm-monitor", New: "vm-monitor-2", NewKind: "codex",
		Lines: []app.ReviewLine{{Label: "name", Value: "vm-monitor-2"}, {Label: "AI", Value: "Codex"}, {Label: "instructions", Value: "same"}, {Label: "access", Value: "read"},
			{Label: "roles", Value: "gcp-vm-read"}, {Label: "schedule", Value: "every 5 min"}},
		Steps:    []string{"Check", "Create", "Stop vm-monitor", "Write the note", "Remove the access", "Start"},
		Warnings: []string{"Transcripts can include command output and names from your cloud."}}
}

func TestTakeOverReviewScrollsToItsWarningBeforeCreating(t *testing.T) {
	m := aiSetupWith(t, planFP(), 80, 24)
	m.aiCard = takeOverReview(takeOverPlanFor(), app.TakeOverOpts{})
	v := stripANSI(m.View())
	if !strings.Contains(v, "↓ more · pgdn") {
		t.Fatalf("the cut-off review names its key:\n%s", v)
	}
	press(t, m, "ctrl+s")
	if m.aiCard == nil || !strings.Contains(stripANSI(m.View()), "Transcripts can include") {
		t.Fatalf("ctrl+s must first scroll to the warning:\n%s", stripANSI(m.View()))
	}
	// a typed letter changes nothing
	press(t, m, "a")
	if m.aiCard == nil || m.aiCard.take == nil {
		t.Fatal("a letter must not act on the review")
	}
}

func TestTakeOverWordRoute(t *testing.T) {
	fp := planFP()
	m := aiSetupWith(t, fp, 120, 40)
	for _, n := range []string{"vm-monitor", "backups"} {
		if _, err := m.app.CreateAgent(app.CreateAgentOpts{Name: n, Kind: "claude-code", Runtime: model.Runtime{Type: "local"}, Managed: &model.ManagedSpec{Task: "check things"}}); err != nil {
			t.Fatal(err)
		}
	}
	drain(t, m, loadCmd(m.app))
	say := func(s string) {
		typeText(t, m, s)
		press(t, m, "enter")
	}
	say("start a new agent that takes over from vm-monitor")
	if m.aiCard == nil || m.aiCard.take == nil || m.aiCard.take.plan.Old != "vm-monitor" {
		t.Fatalf("the word route opens the take-over review:\n%s", stripANSI(m.View()))
	}
	press(t, m, "esc")
	// no agent named: it asks, and opens nothing
	say("start a new agent that takes over from the old one")
	if m.aiCard != nil || !strings.Contains(stripANSI(m.View()), "Which agent should the new one take over from?") {
		t.Fatalf("it must ask which one:\n%s", stripANSI(m.View()))
	}
	// a sentence that only mentions a restart or a replacement goes to the AI
	asked := len(fp.asked)
	say("monitor the VM and restart it if it crashed")
	if m.aiCard != nil && m.aiCard.take != nil {
		t.Fatal("a monitoring request is not a take-over")
	}
	if len(fp.asked) == asked && m.ai().pending == nil {
		t.Fatal("it must have gone on to the AI")
	}
}
