package tui

import (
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
