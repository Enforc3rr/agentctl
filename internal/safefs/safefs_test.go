package safefs

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRefusesLinkedFolders(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	_ = os.MkdirAll(outside, 0o700)
	_ = os.WriteFile(filepath.Join(outside, "x"), []byte("secret"), 0o600)
	agent := filepath.Join(base, "agent")
	_ = os.MkdirAll(agent, 0o700)
	if err := os.Symlink(outside, filepath.Join(agent, "transcripts")); err != nil {
		t.Skip("no symlinks")
	}
	for _, f := range []func() (*Dir, error){
		func() (*Dir, error) { return Open(agent, "transcripts") },
		func() (*Dir, error) { return OpenCreate(agent, "transcripts") },
	} {
		if d, err := f(); err == nil {
			d.Close()
			t.Fatal("followed a linked folder")
		}
	}
	link := filepath.Join(base, "agentlink")
	_ = os.Symlink(agent, link)
	if _, err := Open(link); err == nil {
		t.Fatal("followed a linked agent folder")
	}
}

func TestReadFileIsBoundedAndPlain(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	_ = os.WriteFile(filepath.Join(dir, "big"), []byte(strings.Repeat("a", 1000)), 0o600)
	b, cut, err := d.ReadFile("big", 100)
	if err != nil || !cut || len(b) != 100 {
		t.Fatalf("%d %v %v", len(b), cut, err)
	}
	if _, cut, _ := d.ReadFile("big", 5000); cut {
		t.Fatal("cut")
	}
	// A symlink (even inside the folder) is not followed.
	if os.Symlink(filepath.Join(dir, "big"), filepath.Join(dir, "ln")) == nil {
		if _, _, err := d.ReadFile("ln", 100); err == nil {
			t.Fatal("followed a link")
		}
	}
	// A FIFO does not block the reader.
	if runtime.GOOS != "windows" {
		if err := mkfifo(filepath.Join(dir, "fifo")); err == nil {
			done := make(chan error, 1)
			go func() { _, _, err := d.ReadFile("fifo", 100); done <- err }()
			select {
			case err := <-done:
				if err == nil || !errors.Is(err, ErrNotRegular) {
					t.Fatalf("fifo: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("blocked on a FIFO")
			}
		}
	}
}

func TestWriteFileModeBeforeRename(t *testing.T) {
	dir := t.TempDir()
	d, _ := Open(dir)
	defer d.Close()
	victim := filepath.Join(t.TempDir(), "victim")
	_ = os.WriteFile(victim, []byte("v"), 0o600)
	// The destination is a link to a file outside: it is replaced, never chmodded.
	if os.Symlink(victim, filepath.Join(dir, "schedule.json")) != nil {
		t.Skip("no symlinks")
	}
	if err := d.WriteFile("schedule.json", []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(victim); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 { // no mode bits on Windows
		t.Fatalf("victim mode %v", fi.Mode())
	}
	if fi, _ := os.Lstat(filepath.Join(dir, "schedule.json")); !fi.Mode().IsRegular() || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o644) {
		t.Fatalf("%v", fi.Mode())
	}
}

func TestNamesBounded(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 30; i++ {
		_ = os.WriteFile(filepath.Join(dir, strings.Repeat("x", i+1)), nil, 0o600)
	}
	d, _ := Open(dir)
	defer d.Close()
	n, more, err := d.Names(10)
	if err != nil || !more || len(n) < 10 || len(n) > 1000 {
		t.Fatalf("%d %v %v", len(n), more, err)
	}
}

// Re-review N5: a folder swapped for a link between the Lstat and the open is
// refused (the opened folder must be the one Lstat described).
func TestOpenedFolderMustMatchLstat(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	_ = os.MkdirAll(real, 0o700)
	d, err := Open(base, "real")
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	// sameAs rejects a different directory than the one that was described.
	other := filepath.Join(base, "other")
	_ = os.MkdirAll(other, 0o700)
	fiReal, _ := os.Lstat(real)
	r, _ := os.OpenRoot(other)
	defer r.Close()
	if err := sameAs(r, fiReal, "x"); err == nil {
		t.Fatal("a different folder was accepted")
	}
	r2, _ := os.OpenRoot(real)
	defer r2.Close()
	if err := sameAs(r2, fiReal, "x"); err != nil {
		t.Fatal(err)
	}
}

// Re-review N6: stale temp files of our own pattern are removed, others are not.
func TestRemoveStaleTemps(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-time.Hour)
	for _, n := range []string{".tmp-123-4", ".tmp-9-10", ".tmp-abc", "keep.json", ".tmp-1-2-3", ".tmp-5-6.json"} {
		_ = os.WriteFile(filepath.Join(dir, n), nil, 0o600)
		_ = os.Chtimes(filepath.Join(dir, n), old, old)
	}
	_ = os.WriteFile(filepath.Join(dir, ".tmp-7-8"), nil, 0o600) // fresh: a write in flight
	d, _ := Open(dir)
	defer d.Close()
	d.RemoveStaleTemps(time.Minute)
	for n, want := range map[string]bool{".tmp-123-4": false, ".tmp-9-10": false, ".tmp-abc": true, "keep.json": true, ".tmp-1-2-3": true, ".tmp-5-6.json": true, ".tmp-7-8": true} {
		_, err := os.Stat(filepath.Join(dir, n))
		if (err == nil) != want {
			t.Errorf("%s exists=%v want %v", n, err == nil, want)
		}
	}
}

func TestOpenAppendChmodAndRemoveAll(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	f, err := d.OpenAppend("agent.log", 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("a\n")
	f.Close()
	f, _ = d.OpenAppend("agent.log", 0o600)
	_, _ = f.WriteString("b\n")
	f.Close()
	if b, _ := os.ReadFile(filepath.Join(dir, "agent.log")); string(b) != "a\nb\n" {
		t.Fatalf("%q", b)
	}
	if runtime.GOOS != "windows" {
		if err := d.Chmod(".", 0o700); err != nil {
			t.Fatal(err)
		}
		if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
			t.Fatalf("%v", fi.Mode())
		}
		// a link in place of the log is refused and its target untouched
		target := filepath.Join(t.TempDir(), "victim")
		_ = os.WriteFile(target, []byte("keep"), 0o600)
		_ = os.Remove(filepath.Join(dir, "agent.log"))
		if err := os.Symlink(target, filepath.Join(dir, "agent.log")); err != nil {
			t.Skip("no symlinks")
		}
		if f, err := d.OpenAppend("agent.log", 0o600); err == nil {
			f.Close()
			t.Fatal("followed a link")
		}
		if b, _ := os.ReadFile(target); string(b) != "keep" {
			t.Fatalf("%q", b)
		}
		// a link to a folder is removed, not followed
		_ = os.MkdirAll(filepath.Join(dir, "sub", "deep"), 0o700)
		outside := t.TempDir()
		_ = os.WriteFile(filepath.Join(outside, "x"), []byte("x"), 0o600)
		_ = os.Symlink(outside, filepath.Join(dir, "sub", "link"))
		if err := d.RemoveAll("sub"); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(outside, "x")); err != nil {
			t.Fatal("RemoveAll followed a link out of the folder")
		}
	}
}

func TestHardLinkedFileIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the link count is not available on Windows")
	}
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(outside, []byte("SECRET"), 0o600)
	os.MkdirAll(filepath.Join(dir, "t"), 0o700)
	if err := os.Link(outside, filepath.Join(dir, "t", "x.jsonl")); err != nil {
		t.Skip(err)
	}
	d, err := Open(dir, "t")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, _, err := d.ReadFile("x.jsonl", 100); !errors.Is(err, ErrLinked) {
		t.Fatalf("a file with two links must be refused: %v", err)
	}
	if _, _, err := d.ReadOwned("x.jsonl", 100); !errors.Is(err, ErrLinked) {
		t.Fatalf("ReadOwned too: %v", err)
	}
	os.WriteFile(filepath.Join(dir, "t", "ok.jsonl"), []byte("{}"), 0o600)
	if b, _, err := d.ReadOwned("ok.jsonl", 100); err != nil || string(b) != "{}" {
		t.Fatalf("a plain file reads: %v", err)
	}
}
