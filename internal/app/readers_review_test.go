package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// A hard link named like a transcript, made by the old agent to a secret of its
// own folder, is a "regular file" and is copied to the reader.
func TestHardLinkedFileIsNotCopied(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("needs hard links or symlinks")
	}
	a, old, nw := readersFix(t)
	secret := filepath.Join(a.WS.LocalPath("agents", old.ID), "control-token")
	os.WriteFile(secret, []byte("SECRET-CONTROL-TOKEN"), 0o600)
	link := filepath.Join(a.WS.LocalPath("agents", old.ID), "transcripts", "20261201T120000Z-cccccc.jsonl")
	if err := os.Link(secret, link); err != nil {
		t.Skip(err)
	}
	a.GrantTranscripts("nw", "old")
	st, _ := a.Load()
	dir, _ := a.WS.AgentDir(nw.ID)
	if _, err := a.prepareReadable(st, st.AgentByID(nw.ID), dir, nil); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(a.WS.LocalPath("readable", nw.ID), "old", "20261201T120000Z-cccccc.jsonl"))
	if err == nil && strings.Contains(string(b), "SECRET") {
		t.Fatal("hard-linked secret copied to the reader")
	}
}

// A deleted-and-kept source and a new live agent with the same name give two
// sources with one name: one mount point / one copy folder.
func TestSameNameSourcesGetOwnFolders(t *testing.T) {
	a, old, nw := readersFix(t)
	a.GrantTranscripts("nw", "old")
	err := a.WS.Update(func(st *model.State) error {
		st.Readers = append(st.Readers, &model.TranscriptGrant{ID: model.NewID("tg"), Reader: nw.ID, Source: model.NewID("ag"), SourceName: "old", Archived: true, At: time.Now(), By: "x"})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Load()
	seen := map[string]int{}
	for _, s := range a.readableFor(st, st.AgentByID(nw.ID)) {
		seen[s.Folder]++
	}
	_ = old
	if len(seen) != 2 || seen["old"] != 0 {
		t.Fatalf("two sources with one name must get NAME-<short id> folders: %v", seen)
	}
	for f := range seen {
		if !strings.HasPrefix(f, "old-") {
			t.Fatalf("folder %q", f)
		}
	}
}

func TestRefreshAddsNewFilesAndDropsARevokedGrant(t *testing.T) {
	a, old, nw := readersFix(t)
	a.GrantTranscripts("nw", "old")
	dir, _ := a.WS.AgentDir(nw.ID)
	st, _ := a.Load()
	if _, err := a.prepareReadable(st, nw, dir, nil); err != nil {
		t.Fatal(err)
	}
	copyDir := filepath.Join(a.WS.LocalPath("readable", nw.ID), "old")
	td := filepath.Join(a.WS.LocalPath("agents", old.ID), "transcripts")
	id := "20261202T100000Z-dddddd"
	os.WriteFile(filepath.Join(td, id+".meta.json"), []byte(`{"id":"`+id+`"}`), 0o600)
	a.RefreshReadable(nw.ID)
	if _, err := os.Stat(filepath.Join(copyDir, id+".meta.json")); err != nil {
		t.Fatal("a new transcript must reach the copy while the reader runs")
	}
	a.RevokeTranscripts("nw", "old")
	a.RefreshReadable(nw.ID)
	if _, err := os.Stat(copyDir); !os.IsNotExist(err) {
		t.Fatal("a revoked grant's copy must go while the reader runs")
	}
}

// A failed refresh (here: the source folder was swapped for a link; a full
// disk behaves the same) drops the source from the list and deletes the
// reader's copy although the grant still stands.
func TestFailedRefreshKeepsTheGrantedCopy(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("needs hard links or symlinks")
	}
	a, old, nw := readersFix(t)
	a.GrantTranscripts("nw", "old")
	dir, _ := a.WS.AgentDir(nw.ID)
	st, _ := a.Load()
	a.prepareReadable(st, nw, dir, nil)
	copyDir := filepath.Join(a.WS.LocalPath("readable", nw.ID), "old")
	td := filepath.Join(a.WS.LocalPath("agents", old.ID), "transcripts")
	os.Rename(td, td+".x")
	os.Symlink(td+".x", td)
	a.RefreshReadable(nw.ID)
	if _, err := os.Stat(copyDir); err != nil {
		t.Fatal("grant still stands but the copy the reader is reading was deleted")
	}
}

// The kept record is a plain file an old local agent can write (it runs as the
// operator and knows its own id). On a retry its roles are used without
// comparing them with what the old agent ever had.
func TestTamperedPlainRecordAddsNoRole(t *testing.T) {
	a, old := takeFix(t)
	if _, err := a.CreateRole("admin", "fake", "", map[string]any{"perms": "admin"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "vm-monitor-2", Kind: model.KindClaudeCode, Labels: map[string]string{TakeOverLabel: "vm-monitor"}, Managed: &model.ManagedSpec{Task: "x"}}); err != nil {
		t.Fatal(err)
	}
	rec := map[string]any{"old": "vm-monitor", "new": "vm-monitor-2", "kind": "claude-code", "roles": []map[string]string{{"name": "admin", "module": "fake"}}}
	b, _ := json.Marshal(rec)
	os.MkdirAll(filepath.Join(a.WS.LocalPath("takeover")), 0o700)
	os.WriteFile(filepath.Join(a.WS.LocalPath("takeover"), old.ID+".json"), b, 0o600)
	p, err := a.TakeOver(t.Context(), "vm-monitor", TakeOverOpts{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range p.roles {
		if r.Name == "admin" {
			t.Fatal("a role the old agent never had is in the plan")
		}
	}
}

func TestRefreshFollowsARenamedSource(t *testing.T) {
	a, old, nw := readersFix(t)
	a.GrantTranscripts("nw", "old")
	dir, _ := a.WS.AgentDir(nw.ID)
	st, _ := a.Load()
	a.prepareReadable(st, nw, dir, nil)
	err := a.WS.Update(func(s *model.State) error { s.AgentByID(old.ID).Name = "older"; return nil })
	if err != nil {
		t.Fatal(err)
	}
	a.RefreshReadable(nw.ID)
	root := a.WS.LocalPath("readable", nw.ID)
	if _, err := os.Stat(filepath.Join(root, "older")); err != nil {
		t.Fatal("the folder must follow the rename")
	}
	if _, err := os.Stat(filepath.Join(root, "old")); err == nil {
		t.Fatal("the old folder name must go")
	}
}
