package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

func TestScheduleCommands(t *testing.T) {
	setup(t)
	if _, _, err := run(t, "agent", "create", "mon", "--kind", "codex", "--task", "check the VMs", "--every", "5m"); err != nil {
		t.Fatal(err)
	}
	m := mustState(t).Agents[0].Managed
	if m.Schedule == nil || m.Schedule.Every != "5m" || m.Schedule.Session != "fresh" {
		t.Fatalf("%+v", m.Schedule)
	}
	for _, args := range [][]string{
		{"agent", "create", "b1", "--kind", "codex", "--every", "5m"},                                 // no task
		{"agent", "create", "b2", "--kind", "codex", "--task", "x", "--every", "5m", "--at", "08:00"}, // both
		{"agent", "create", "b3", "--kind", "codex", "--task", "x", "--days", "mon"},                  // days only
		{"agent", "create", "b4", "--kind", "codex", "--task", "x", "--every", "5m", "--session", "x"},
		{"agent", "create", "b5", "--kind", "codex", "--task", "x", "--at", "08:00", "--days", "funday"},
	} {
		if _, _, err := run(t, args...); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
	out, _, err := run(t, "agent", "schedule", "mon")
	if err != nil || !strings.Contains(out, "every 5 min") || !strings.Contains(out, "not running") {
		t.Fatalf("%q %v", out, err)
	}
	out, _, err = run(t, "agent", "schedule", "mon", "--at", "08:30", "--days", "mon,fri", "--session", "same")
	if err != nil || !strings.Contains(out, "mon,fri at 08:30") {
		t.Fatalf("%q %v", out, err)
	}
	if _, _, err := run(t, "agent", "schedule", "mon", "--pause", "--resume"); err == nil {
		t.Fatal("pause+resume")
	}
	if _, _, err := run(t, "agent", "schedule", "mon", "--off", "--every", "5m"); err == nil {
		t.Fatal("off+every")
	}
	if out, _, _ = run(t, "agent", "schedule", "mon", "--pause"); !strings.Contains(out, "(paused)") {
		t.Fatalf("%q", out)
	}
	if _, _, err := run(t, "agent", "run-now", "mon"); err == nil {
		t.Fatal("run-now on a stopped agent")
	}
	// Runs and transcripts.
	st := mustState(t)
	a, _ := app.Open(t.Context())
	dir := a.WS.LocalPath("agents", st.Agents[0].ID)
	rec := transcript.NewRecorder(dir, nil, t.Logf)
	u := rec.Begin(transcript.KindSchedule, "timer")
	u.Prompt("check")
	u.Tool("1", "Bash", "gcloud compute instances list")
	u.Result("1", "web-1 \x1b[31mRUNNING", false)
	u.Reply("web-2 down\nLEVEL: alert")
	u.AddTokens(18200)
	u.End(transcript.StatusCompleted, "alert", "web-2 down")
	out, _, err = run(t, "agent", "runs", "mon")
	if err != nil || !strings.Contains(out, "alert") || !strings.Contains(out, "18.2k") || !strings.Contains(out, "web-2 down") {
		t.Fatalf("%q %v", out, err)
	}
	var runs []transcript.Meta
	jo, _, _ := run(t, "--json", "agent", "runs", "mon")
	if json.Unmarshal([]byte(jo), &runs) != nil || len(runs) != 1 {
		t.Fatalf("%s", jo)
	}
	out, _, err = run(t, "agent", "transcript", "mon")
	if err != nil || strings.Contains(out, "\x1b") || !strings.Contains(out, `\x1b[31mRUNNING`) || !strings.Contains(out, "tool Bash") || !strings.Contains(out, "LEVEL: alert") {
		t.Fatalf("%q %v", out, err)
	}
	if _, _, err := run(t, "agent", "transcript", "mon", "../../state.age"); err == nil {
		t.Fatal("path traversal accepted")
	}
	if out, _, err = run(t, "agent", "runs", "mon", "--delete", u.ID()); err != nil || !strings.Contains(out, "Deleted 1") {
		t.Fatalf("%q %v", out, err)
	}
	if out, _, _ = run(t, "agent", "runs", "mon"); !strings.Contains(out, "No runs") {
		t.Fatalf("%q", out)
	}
	if out, _, err = run(t, "agent", "schedule", "mon", "--off"); err != nil || !strings.Contains(out, "off") {
		t.Fatalf("%q %v", out, err)
	}
}

func TestDeleteAgentStatesTranscripts(t *testing.T) {
	setup(t)
	if _, _, err := run(t, "agent", "create", "mon", "--kind", "codex", "--task", "x"); err != nil {
		t.Fatal(err)
	}
	a, _ := app.Open(t.Context())
	rec := transcript.NewRecorder(a.WS.LocalPath("agents", mustState(t).Agents[0].ID), nil, t.Logf)
	rec.Begin(transcript.KindChat, "").End(transcript.StatusCompleted, "", "")
	rec.Begin(transcript.KindChat, "").End(transcript.StatusCompleted, "", "")
	_, errs, err := run(t, "agent", "delete", "mon")
	if err != nil || !strings.Contains(errs, "2 recorded run(s)") {
		t.Fatalf("%q %v", errs, err)
	}
}
