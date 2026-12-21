package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

func sp(s string) *string { return &s }

func TestScheduleLifecycle(t *testing.T) {
	a := newApp(t)
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "mon", Kind: model.KindCodex, Managed: &model.ManagedSpec{Task: "check"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "notask", Kind: model.KindCodex, Managed: &model.ManagedSpec{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "plain", Kind: "custom", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	// Needs a task, a managed agent, a valid value.
	if _, err := a.SetSchedule("notask", ScheduleChange{Every: sp("5m")}); err == nil || !strings.Contains(err.Error(), "needs a task") {
		t.Fatalf("no task: %v", err)
	}
	if _, err := a.SetSchedule("plain", ScheduleChange{Every: sp("5m")}); err == nil {
		t.Fatal("unmanaged agent accepted")
	}
	if _, err := a.SetSchedule("mon", ScheduleChange{Every: sp("5s")}); err == nil {
		t.Fatal("5s accepted")
	}
	if _, err := a.SetSchedule("mon", ScheduleChange{Pause: true}); err == nil {
		t.Fatal("pause without a schedule")
	}
	s, err := a.SetSchedule("mon", ScheduleChange{Every: sp("5m")})
	if err != nil || s.Every != "5m" || s.Session != "fresh" {
		t.Fatalf("%+v %v", s, err)
	}
	// Switch to a time of day: Every is cleared.
	s, err = a.SetSchedule("mon", ScheduleChange{At: sp("08:30"), Days: sp("weekdays"), Session: sp("same")})
	if err != nil || s.Every != "" || s.At != "08:30" || len(s.Days) != 5 || s.Session != "same" {
		t.Fatalf("%+v %v", s, err)
	}
	if _, err = a.SetSchedule("mon", ScheduleChange{Every: sp("1h")}); err != nil {
		t.Fatal(err)
	}
	if s, _ = a.SetSchedule("mon", ScheduleChange{Pause: true}); !s.Paused {
		t.Fatal("not paused")
	}
	if s, _ = a.SetSchedule("mon", ScheduleChange{Resume: true}); s.Paused || s.Every != "1h" {
		t.Fatalf("%+v", s)
	}
	info, err := a.ScheduleInfo("mon")
	if err != nil || info.Schedule == nil || info.Running {
		t.Fatalf("%+v %v", info, err)
	}
	st, _ := a.Load()
	if st.FormatVersion() != model.StateVersion {
		t.Fatalf("version %d", st.FormatVersion())
	}
	var audited bool
	for _, e := range st.Audit {
		audited = audited || (e.Action == "agent.schedule" && e.Target == "mon")
	}
	if !audited {
		t.Fatal("schedule changes are not audited")
	}
	if s, err = a.SetSchedule("mon", ScheduleChange{Off: true}); err != nil || s != nil {
		t.Fatalf("%+v %v", s, err)
	}
	if st, _ = a.Load(); st.FormatVersion() != model.StateVersion-1 {
		t.Fatalf("version after off: %d", st.FormatVersion())
	}
}

func TestRunsAndControlFiles(t *testing.T) {
	a := newApp(t)
	ag, err := a.CreateAgent(CreateAgentOpts{Name: "mon", Kind: model.KindCodex, Managed: &model.ManagedSpec{Task: "check", Schedule: &model.Schedule{Every: "5m"}}})
	if err != nil {
		t.Fatal(err)
	}
	dir := a.agentDir(ag.ID)
	_ = os.MkdirAll(dir, 0o700)
	// Not running: no run now.
	if err := a.RunNow("mon"); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("%v", err)
	}
	if err := a.WS.Update(func(st *model.State) error { st.Agents[0].Status = model.StatusRunning; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := a.RunNow("mon"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "run-now")); err != nil {
		t.Fatal("run-now file missing")
	}
	// A schedule change reaches the folder of a running agent.
	if _, err := a.SetSchedule("mon", ScheduleChange{Pause: true}); err != nil {
		t.Fatal(err)
	}
	if s, present, err := agentrun.ReadScheduleFile(dir); err != nil || !present || s == nil || !s.Paused {
		t.Fatalf("%+v %v %v", s, present, err)
	}
	if info, _ := a.ScheduleInfo("mon"); !info.Next.IsZero() {
		t.Fatal("paused agent has a next run")
	}
	// Runs: list, read, delete, with validation.
	rec := transcript.NewRecorder(dir, nil, t.Logf)
	var ids []string
	for i := 0; i < 2; i++ {
		u := rec.Begin(transcript.KindSchedule, "timer")
		u.Prompt("p")
		u.Reply("r\nLEVEL: ok")
		u.End(transcript.StatusCompleted, "ok", "r")
		ids = append(ids, u.ID())
	}
	if n := a.CountRuns("mon"); n != 2 {
		t.Fatalf("%d", n)
	}
	runs, _ := a.ListRuns("mon", 0)
	if len(runs) != 2 || runs[0].ID != ids[1] {
		t.Fatalf("%+v", runs)
	}
	v, err := a.ReadRun("mon", "last")
	if err != nil || v.Meta.ID != ids[1] || v.Prev != ids[0] || len(v.Events) != 2 {
		t.Fatalf("%+v %v", v, err)
	}
	for _, bad := range []string{"../../state", "/etc/passwd", "20260101T000000Z-zzzzzz"} {
		if _, err := a.ReadRun("mon", bad); err == nil {
			t.Errorf("read %q", bad)
		}
		if _, err := a.DeleteRuns("mon", bad); err == nil {
			t.Errorf("delete %q", bad)
		}
	}
	if n, err := a.DeleteRuns("mon", ids[0]); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if n, err := a.DeleteRuns("mon", "all"); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if _, err := a.ReadRun("mon", "last"); err == nil || !strings.Contains(err.Error(), "no runs") {
		t.Fatalf("%v", err)
	}
	st, _ := a.Load()
	var del bool
	for _, e := range st.Audit {
		del = del || e.Action == "agent.runs.delete"
	}
	if !del {
		t.Fatal("run deletion is not audited")
	}
	_ = time.Now
}
