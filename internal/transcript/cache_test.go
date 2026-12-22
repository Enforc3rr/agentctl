package transcript

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeRuns puts n finished scheduled runs in an agent folder, as files.
func writeRuns(t testing.TB, n int) string {
	t.Helper()
	dir := t.TempDir()
	td := filepath.Join(dir, DirName)
	if err := os.MkdirAll(td, 0o700); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		s := t0.Add(time.Duration(i) * time.Minute)
		id := fmt.Sprintf("%s-%06x", s.Format("20060102T150405Z"), i)
		b, _ := json.Marshal(Meta{ID: id, Kind: KindSchedule, Start: s, End: s.Add(time.Second), Status: StatusCompleted, Level: "ok"})
		if err := os.WriteFile(filepath.Join(td, id+".meta.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(td, id+".jsonl"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// the folder has been quiet for a while
	old := time.Now().Add(-time.Minute)
	_ = os.Chtimes(td, old, old)
	return dir
}

// The list that the TUI refreshes every 3 seconds must not read the folder of an
// agent with thousands of runs each time: the second look at an unchanged
// folder lists nothing and reads no file.
func TestRecentReadsNothingWhenTheFolderDidNotChange(t *testing.T) {
	dir := writeRuns(t, 5000)
	first := Recent(dir, 200)
	if len(first) != 200 {
		t.Fatalf("%d runs", len(first))
	}
	l0, r0 := cacheList.Load(), cacheRead.Load()
	start := time.Now()
	for i := 0; i < 20; i++ {
		if got := Recent(dir, 200); len(got) != 200 || got[0].ID != first[0].ID {
			t.Fatal("the cached list differs")
		}
		_ = IDs(dir)
	}
	if l, r := cacheList.Load()-l0, cacheRead.Load()-r0; l != 0 || r != 0 {
		t.Fatalf("an unchanged folder was listed %d times and %d meta files were read", l, r)
	}
	if per := time.Since(start) / 20; per > 5*time.Millisecond {
		t.Fatalf("%v per look at an unchanged folder", per)
	}
	// a new run shows, and only it is read
	td := filepath.Join(dir, DirName)
	id := "20990101T000000Z-000001"
	b, _ := json.Marshal(Meta{ID: id, Kind: KindSchedule, Status: StatusCompleted, Level: "alert"})
	if err := os.WriteFile(filepath.Join(td, id+".meta.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	l1, r1 := cacheList.Load(), cacheRead.Load()
	if got := Recent(dir, 200); got[0].ID != id {
		t.Fatalf("the new run is not first: %s", got[0].ID)
	}
	if cacheList.Load()-l1 != 1 || cacheRead.Load()-r1 != 1 {
		t.Fatalf("a new run cost %d listings and %d reads", cacheList.Load()-l1, cacheRead.Load()-r1)
	}
}

func BenchmarkRecentUnchanged5000(b *testing.B) {
	dir := writeRuns(b, 5000)
	Recent(dir, 200)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Recent(dir, 200)
	}
}

func addRun(t *testing.T, dir, id, status string) {
	t.Helper()
	b, _ := json.Marshal(Meta{ID: id, Kind: KindSchedule, Status: status, Level: "alert"})
	if err := os.WriteFile(filepath.Join(dir, DirName, id+".meta.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A process can set a folder's time back (touch -d) after a run was written, so
// the time alone must never keep a record out of sight for good.
func TestCacheIsNotBlindedByAFolderTimeSetBack(t *testing.T) {
	dir := writeRuns(t, 3)
	td := filepath.Join(dir, DirName)
	fi, _ := os.Stat(td)
	old := fi.ModTime()
	if got := IDs(dir); len(got) != 3 {
		t.Fatalf("%d", len(got))
	}
	addRun(t, dir, "20990101T000000Z-000001", StatusFailed)
	_ = os.Chtimes(td, old, old) // the agent puts the folder time back
	if got := IDs(dir); len(got) != 3 {
		t.Fatalf("expected the stale list within the age limit, got %d", len(got))
	}
	real := cacheNow
	t.Cleanup(func() { cacheNow = real })
	cacheNow = func() time.Time { return real().Add(cacheMaxAge + time.Second) }
	if got := IDs(dir); len(got) != 4 {
		t.Fatalf("the record is still hidden after %v: %d ids", cacheMaxAge, len(got))
	}
	if got := IDsFresh(dir); len(got) != 4 {
		t.Fatalf("IDsFresh %d", len(got))
	}
}

// A listing taken within 2 seconds of the folder's last change is not trusted
// (a coarse clock would hide a second change in the same tick).
func TestCacheDoesNotTrustAListingTakenRightAfterAChange(t *testing.T) {
	dir := writeRuns(t, 2)
	td := filepath.Join(dir, DirName)
	now := time.Now()
	_ = os.Chtimes(td, now, now) // changed just now
	_ = IDs(dir)
	addRun(t, dir, "20990101T000000Z-000002", StatusFailed)
	_ = os.Chtimes(td, now, now) // the same mtime again: a coarse clock
	if got := IDs(dir); len(got) != 3 {
		t.Fatalf("a change in the same tick was hidden: %d ids", len(got))
	}
}

// A run that looked interrupted (no sign of life for 75 minutes) and then
// finished or showed life must not stay "interrupted" in the cache.
func TestCachedInterruptedStatusIsRefreshed(t *testing.T) {
	dir := writeRuns(t, 1)
	td := filepath.Join(dir, DirName)
	id := "20990101T000000Z-000003"
	addRun(t, dir, id, StatusRunning)
	stale := time.Now().Add(-3 * time.Hour)
	_ = os.Chtimes(filepath.Join(td, id+".meta.json"), stale, stale)
	old := time.Now().Add(-time.Minute)
	_ = os.Chtimes(td, old, old)
	if m := Recent(dir, 1)[0]; m.Status != StatusInterrupted {
		t.Fatalf("status %s", m.Status)
	}
	now := time.Now()
	_ = os.Chtimes(filepath.Join(td, id+".meta.json"), now, now) // it shows life; the folder time does not change
	_ = os.Chtimes(td, old, old)
	if m := Recent(dir, 1)[0]; m.Status != StatusRunning {
		t.Fatalf("a cached 'interrupted' was not refreshed: %s", m.Status)
	}
}
