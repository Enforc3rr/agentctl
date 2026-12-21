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
	if fi, _ := os.Stat(victim); fi.Mode().Perm() != 0o600 {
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
