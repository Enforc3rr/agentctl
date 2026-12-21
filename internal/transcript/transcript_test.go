package transcript

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func newRec(t *testing.T, secrets ...string) (*Recorder, string, *time.Time) {
	t.Helper()
	dir := t.TempDir()
	clock := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)
	r := NewRecorder(dir, func() []string { return secrets }, t.Logf)
	r.SetClock(func() time.Time { clock = clock.Add(time.Second); return clock })
	return r, dir, &clock
}

func TestRecordAndRead(t *testing.T) {
	r, dir, _ := newRec(t, "hunter2hunter2")
	u := r.Begin(KindSchedule, "timer")
	u.Prompt("check the VMs")
	u.Tool("t1", "Bash", "gcloud compute instances list")
	u.Result("t1", "web-1 RUNNING token hunter2hunter2", false)
	u.Denied("t2", "Bash", "not an allowed command")
	u.SetSession("sess-7f3c")
	u.AddTokens(100)
	u.AddTokens(50)
	// Before the end the partial run is readable.
	m, evs, err := Read(dir, u.ID())
	if err != nil || m.Status != StatusRunning || len(evs) != 4 {
		t.Fatalf("partial: %+v %d %v", m, len(evs), err)
	}
	u.Reply("web-1 is up\nLEVEL: ok")
	u.End(StatusCompleted, LevelOK, "web-1 is up")
	m, evs, err = Read(dir, u.ID())
	if err != nil || m.Status != StatusCompleted || m.Level != "ok" || m.Tokens != 150 || m.Session != "sess-7f3c" || m.Took() <= 0 || len(evs) != 5 {
		t.Fatalf("done: %+v %d %v", m, len(evs), err)
	}
	if strings.Contains(evs[2].Text, "hunter2") || !strings.Contains(evs[2].Text, Mask) {
		t.Errorf("not redacted: %q", evs[2].Text)
	}
	// Windows has no permission bits: there the folder's ACL protects the files.
	if fi, _ := os.Stat(filepath.Join(Dir(dir), u.ID()+".jsonl")); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	if fi, _ := os.Stat(Dir(dir)); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", fi.Mode())
	}
	// Events after the end are ignored.
	u.Text("late")
	if _, evs, _ := Read(dir, u.ID()); len(evs) != 5 {
		t.Errorf("late event kept")
	}
}

func TestResultCapAndNilRun(t *testing.T) {
	r, dir, _ := newRec(t)
	u := r.Begin(KindChat, "")
	u.Result("a", strings.Repeat("x", MaxResult+500), false)
	u.End(StatusCompleted, "", "")
	_, evs, _ := Read(dir, u.ID())
	if len(evs) != 1 || !evs[0].Cut || len(evs[0].Text) > MaxResult+64 || !strings.Contains(evs[0].Text, "cut") {
		t.Fatalf("cap: %d cut=%v len=%d", len(evs), evs[0].Cut, len(evs[0].Text))
	}
	var nu *Run
	nu.Prompt("x")
	nu.End(StatusFailed, "", "")
	if nu.ID() != "" || FromContext(context.Background()) != nil {
		t.Fatal("nil run")
	}
	if FromContext(WithRun(context.Background(), u)) != u {
		t.Fatal("context")
	}
}

func TestSweepAndStale(t *testing.T) {
	r, dir, _ := newRec(t)
	u := r.Begin(KindChat, "")
	u.Prompt("hi")
	// A crash: no End. A new supervisor sweeps.
	r.SweepInterrupted()
	m, _, err := Read(dir, u.ID())
	if err != nil || m.Status != StatusInterrupted || m.End.IsZero() {
		t.Fatalf("%+v %v", m, err)
	}
	// A reader marks a very old running run as interrupted by itself.
	v := r.Begin(KindChat, "")
	old := time.Now().Add(-3 * time.Hour)
	for _, ext := range []string{".jsonl", ".meta.json"} {
		_ = os.Chtimes(filepath.Join(Dir(dir), v.ID()+ext), old, old)
	}
	if m, _, _ := Read(dir, v.ID()); m.Status != StatusInterrupted {
		t.Fatalf("stale: %+v", m)
	}
}

func TestListResolveDelete(t *testing.T) {
	r, dir, _ := newRec(t)
	var ids []string
	for i := 0; i < 3; i++ {
		u := r.Begin(KindSchedule, "timer")
		u.Reply("done\nLEVEL: warning")
		u.End(StatusCompleted, LevelWarning, "done")
		ids = append(ids, u.ID())
	}
	r.Skipped("timer", "previous run still going")
	l := List(dir, 0)
	if len(l) != 4 || l[0].Status != StatusSkipped || l[1].ID != ids[2] || Count(dir) != 4 {
		t.Fatalf("list %+v", l)
	}
	if got := List(dir, 2); len(got) != 2 {
		t.Fatalf("limit: %d", len(got))
	}
	if id, err := Resolve(dir, "last"); err != nil || id != l[0].ID {
		t.Fatalf("last %v %v", id, err)
	}
	if Neighbour(dir, ids[1], -1) != ids[0] || Neighbour(dir, ids[1], 1) != ids[2] || Neighbour(dir, ids[0], -1) != "" {
		t.Fatal("neighbour")
	}
	if txt, m := LastReply(dir); !strings.Contains(txt, "done") || m.ID != ids[2] {
		t.Fatalf("last reply %q %+v", txt, m)
	}
	// Skipped run: readable, no events.
	if m, evs, err := Read(dir, l[0].ID); err != nil || m.Status != StatusSkipped || len(evs) != 0 {
		t.Fatalf("skipped %v", err)
	}
	if err := Delete(dir, ids[0]); err != nil || Count(dir) != 3 {
		t.Fatalf("delete %v", err)
	}
	if err := Delete(dir, ids[0]); err == nil {
		t.Fatal("second delete")
	}
	if n, err := DeleteAll(dir); err != nil || n != 3 || Count(dir) != 0 {
		t.Fatalf("delete all %d %v", n, err)
	}
	if _, err := Resolve(dir, "last"); err == nil {
		t.Fatal("no runs")
	}
}

func TestIDValidationAndSymlinks(t *testing.T) {
	r, dir, _ := newRec(t)
	for _, bad := range []string{"../x", "..", "a/b", "20261221T140000Z-zzzzzz", "last/../../etc/passwd", "", "20261221T140000Z-abcdef.jsonl"} {
		if ValidID(bad) {
			t.Errorf("%q valid", bad)
		}
		if _, _, err := Read(dir, bad); err == nil {
			t.Errorf("read %q", bad)
		}
		if err := Delete(dir, bad); err == nil {
			t.Errorf("delete %q", bad)
		}
	}
	// A transcript that is a symlink to another file is not followed.
	secret := filepath.Join(t.TempDir(), "secret")
	_ = os.WriteFile(secret, []byte(`{"type":"text","text":"TOP SECRET"}`+"\n"), 0o600)
	u := r.Begin(KindChat, "")
	u.End(StatusCompleted, "", "")
	p := filepath.Join(Dir(dir), u.ID()+".jsonl")
	_ = os.Remove(p)
	if err := os.Symlink(secret, p); err != nil {
		t.Skip("no symlinks")
	}
	if _, evs, _ := Read(dir, u.ID()); len(evs) != 0 {
		t.Fatalf("followed a symlink: %+v", evs)
	}
	// A meta that is a symlink is not listed.
	mp := filepath.Join(Dir(dir), u.ID()+".meta.json")
	_ = os.Remove(mp)
	_ = os.Symlink(secret, mp)
	if len(List(dir, 0)) != 0 {
		t.Fatal("listed a symlinked meta")
	}
}

func TestPartialLine(t *testing.T) {
	r, dir, _ := newRec(t)
	u := r.Begin(KindChat, "")
	u.Prompt("a")
	f, _ := os.OpenFile(filepath.Join(Dir(dir), u.ID()+".jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString(`{"type":"text","te`)
	f.Close()
	if _, evs, _ := Read(dir, u.ID()); len(evs) != 1 {
		t.Fatalf("%d", len(evs))
	}
}

func TestRecordingFailureIsQuiet(t *testing.T) {
	dir := t.TempDir()
	// The transcripts "folder" is a file: nothing can be recorded, nothing panics.
	_ = os.WriteFile(Dir(dir), []byte("x"), 0o600)
	r := NewRecorder(dir, nil, func(string, ...any) {})
	u := r.Begin(KindChat, "")
	u.Prompt("x")
	u.End(StatusCompleted, "", "")
	r.Skipped("timer", "x")
}

func TestLevelAndSummary(t *testing.T) {
	for in, want := range map[string]string{
		"all good\nLEVEL: ok":                "ok",
		"x\nLEVEL: warning\n":                "warning",
		"x\n**LEVEL: alert**":                "alert",
		"LEVEL: ok\nlater\nLEVEL: alert":     "alert",
		"no level here":                      "unknown",
		"I will end with LEVEL: ok or alert": "unknown",
		"LEVEL: fine":                        "unknown",
		"":                                   "unknown",
		"summary\n`LEVEL: Warning`":          "warning",
	} {
		if got := ParseLevel(in); got != want {
			t.Errorf("%q: got %s want %s", in, got, want)
		}
	}
	if got := Summarize("\n  web-2 is down\nmore\nLEVEL: alert"); got != "web-2 is down" {
		t.Errorf("summary %q", got)
	}
	if got := Summarize("LEVEL: ok"); got != "" {
		t.Errorf("summary %q", got)
	}
}

func TestSafeText(t *testing.T) {
	got := SafeText("ok\x1b[31mred\x1b]0;title\x07\r\n\tx‮")
	if strings.ContainsAny(got, "\x1b\x07\r‮") || !strings.Contains(got, `\x1b[31m`) || !strings.Contains(got, "\n\tx") {
		t.Errorf("%q", got)
	}
}

// Review finding 1: a transcripts folder that is a symlink is refused by every
// reader and by delete; nothing outside the agent folder is listed or removed.
func TestLinkedTranscriptsFolderIsRefused(t *testing.T) {
	r, _, _ := newRec(t)
	// Real runs live in "other" (another agent's or any folder).
	other := t.TempDir()
	r2 := NewRecorder(other, nil, t.Logf)
	u := r2.Begin(KindChat, "")
	u.Reply("x")
	u.End(StatusCompleted, "", "x")
	agent := t.TempDir()
	if err := os.Symlink(Dir(other), Dir(agent)); err != nil {
		t.Skip("no symlinks")
	}
	if len(List(agent, 0)) != 0 || Count(agent) != 0 {
		t.Fatal("listed through a linked folder")
	}
	if _, _, err := Read(agent, u.ID()); err == nil {
		t.Fatal("read through a linked folder")
	}
	if err := Delete(agent, u.ID()); err == nil {
		t.Fatal("deleted through a linked folder")
	}
	if n, _ := DeleteAll(agent); n != 0 {
		t.Fatal("DeleteAll through a linked folder")
	}
	if Count(other) != 1 {
		t.Fatal("a file outside the agent folder was deleted")
	}
	// The recorder does not write through it either.
	rr := NewRecorder(agent, nil, t.Logf)
	rr.Begin(KindChat, "").End(StatusCompleted, "", "")
	if Count(other) != 1 {
		t.Fatal("recorded through a linked folder")
	}
	_ = r
}

// Review finding 2: a huge file, or a FIFO swapped in for a transcript, cannot
// freeze or exhaust the reader.
func TestHostileTranscriptFiles(t *testing.T) {
	r, dir, _ := newRec(t)
	u := r.Begin(KindChat, "")
	u.Prompt("hi")
	u.End(StatusCompleted, "", "")
	p := filepath.Join(Dir(dir), u.ID()+".jsonl")
	// A sparse file far over the cap: read is bounded and says it was cut.
	f, err := os.OpenFile(p, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"text","text":"before"}` + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxReadSize * 2); err != nil {
		t.Fatal(err)
	}
	f.Close()
	_, evs, err := Read(dir, u.ID())
	if err != nil || len(evs) == 0 || !evs[len(evs)-1].Cut {
		t.Fatalf("%v %d", err, len(evs))
	}
	// A FIFO in place of the transcript does not block.
	_ = os.Remove(p)
	if err := mkfifo(p); err != nil {
		t.Skip("no fifo")
	}
	done := make(chan struct{})
	go func() { _, _, _ = Read(dir, u.ID()); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Read blocked on a FIFO")
	}
	// A FIFO or an oversized meta is just not listed.
	mp := filepath.Join(Dir(dir), u.ID()+".meta.json")
	_ = os.Remove(mp)
	_ = mkfifo(mp)
	done = make(chan struct{})
	go func() { _ = List(dir, 0); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("List blocked on a FIFO")
	}
}

// Review finding 7: a skipped manual run is recorded as manual.
func TestSkippedKeepsTrigger(t *testing.T) {
	r, dir, _ := newRec(t)
	r.Skipped("manual", "run now ignored")
	if l := List(dir, 1); len(l) != 1 || l[0].Trigger != "manual" {
		t.Fatalf("%+v", l)
	}
}
