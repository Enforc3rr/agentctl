package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// A hard link named like a transcript, made by the old agent to a secret of its
// own folder, is a "regular file" and is copied to the reader.
func TestHardLinkedFileIsNotCopied(t *testing.T) {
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
