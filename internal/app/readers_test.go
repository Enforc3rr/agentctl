package app

import (
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/runtime"
)

const (
	tid1 = "20261201T100000Z-aaaaaa"
	tid2 = "20261201T110000Z-bbbbbb"
)

// readersFix has an old and a new managed agent and a few transcripts of old.
func readersFix(t *testing.T) (a *App, old, nw *model.Agent) {
	t.Helper()
	a = shortApp(t)
	var err error
	old, err = a.CreateAgent(CreateAgentOpts{Name: "old", Kind: model.KindClaudeCode, Managed: &model.ManagedSpec{Task: "t"}})
	if err != nil {
		t.Fatal(err)
	}
	nw, err = a.CreateAgent(CreateAgentOpts{Name: "nw", Kind: model.KindCodex, Managed: &model.ManagedSpec{Task: "t"}})
	if err != nil {
		t.Fatal(err)
	}
	td := a.WS.LocalPath("agents", old.ID, "transcripts")
	if err := os.MkdirAll(td, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{tid1, tid2} {
		os.WriteFile(filepath.Join(td, id+".jsonl"), []byte(`{"type":"reply","text":"hi "`+id+`}`+"\n"), 0o600)
		os.WriteFile(filepath.Join(td, id+".meta.json"), []byte(`{"id":"`+id+`"}`), 0o600)
	}
	return
}

func TestGrantRevokeAuditAndRules(t *testing.T) {
	a, _, _ := readersFix(t)
	if _, err := a.GrantTranscripts("nw", "nw"); err == nil {
		t.Fatal("an agent cannot be granted itself")
	}
	if _, err := a.GrantTranscripts("nw", "old"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.GrantTranscripts("nw", "old"); err != nil {
		t.Fatal("grant twice is a no-op")
	}
	st, _ := a.Load()
	if len(st.Readers) != 1 || st.FormatVersion() != 9 {
		t.Fatalf("one grant, format 9: %d %d", len(st.Readers), st.FormatVersion())
	}
	reads, by, _ := a.TranscriptGrants("nw")
	_, by2, _ := a.TranscriptGrants("old")
	if len(reads) != 1 || len(by) != 0 || len(by2) != 1 || by2[0].Reader != "nw" {
		t.Fatalf("lists: %v %v %v", reads, by, by2)
	}
	if _, err := a.RevokeTranscripts("nw", "old"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RevokeTranscripts("nw", "old"); err == nil {
		t.Fatal("second revoke must fail")
	}
	st, _ = a.Load()
	var acts []string
	for _, e := range st.Audit {
		acts = append(acts, e.Action)
	}
	if !strings.Contains(strings.Join(acts, " "), "transcripts.grant") || !strings.Contains(strings.Join(acts, " "), "transcripts.revoke") {
		t.Fatalf("audit: %v", acts)
	}
	if st.FormatVersion() == 9 {
		t.Fatal("no grants left, format falls back")
	}
	c, _ := a.CreateAgent(CreateAgentOpts{Name: "plain", Kind: "custom", Runtime: model.Runtime{Type: "none"}})
	_ = c
	if _, err := a.GrantTranscripts("plain", "old"); err == nil {
		t.Fatal("unmanaged agents cannot read")
	}
}

func TestLocalCopyIsPlainReadOnlyAndRevocable(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("links and fifos")
	}
	a, old, nw := readersFix(t)
	td := a.WS.LocalPath("agents", old.ID, "transcripts")
	secret := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(secret, []byte("TOPSECRET"), 0o600)
	// hostile entries
	os.Symlink(secret, filepath.Join(td, "20261201T120000Z-cccccc.jsonl"))
	os.WriteFile(filepath.Join(td, "notes.txt"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(td, "..evil"), []byte("x"), 0o600)
	os.MkdirAll(filepath.Join(td, "20261201T130000Z-dddddd.jsonl"), 0o700)
	if _, err := a.GrantTranscripts("nw", "old"); err != nil {
		t.Fatal(err)
	}
	agentDir, _ := a.WS.AgentDir(nw.ID)
	st, _ := a.Load()
	if _, err := a.prepareReadable(st, nw, agentDir, nil); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(a.WS.LocalPath("readable", nw.ID), "old")
	ents, _ := os.ReadDir(dst)
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
		fi, _ := e.Info()
		if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o400 {
			t.Fatalf("%s must be a plain 0400 file: %v", e.Name(), fi.Mode())
		}
	}
	if len(names) != 4 {
		t.Fatalf("only the 4 valid transcript files: %v", names)
	}
	l := agentrun.ReadReadable(agentDir)
	if len(l) != 1 || l[0].Path != dst || l[0].Partial == "" {
		t.Fatalf("readable.json: %+v", l)
	}
	if strings.Contains(l[0].Path, old.ID) {
		t.Fatal("no path of the old agent may reach the reader")
	}
	// revoked: gone at the next start
	a.RevokeTranscripts("nw", "old")
	st, _ = a.Load()
	a.prepareReadable(st, nw, agentDir, nil)
	if _, err := os.Stat(dst); !os.IsNotExist(err) || len(agentrun.ReadReadable(agentDir)) != 0 {
		t.Fatal("a revoked grant must leave no copy and no entry")
	}
}

func TestLinkedTranscriptsFolderIsNotRead(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("links")
	}
	a, old, nw := readersFix(t)
	oldDir := a.WS.LocalPath("agents", old.ID)
	creds := filepath.Join(oldDir, "credentials")
	os.MkdirAll(creds, 0o700)
	os.WriteFile(filepath.Join(creds, "control-token"), []byte("tok"), 0o600)
	os.RemoveAll(filepath.Join(oldDir, "transcripts"))
	os.Symlink(creds, filepath.Join(oldDir, "transcripts"))
	a.GrantTranscripts("nw", "old")
	agentDir, _ := a.WS.AgentDir(nw.ID)
	st, _ := a.Load()
	m := &runtime.ManagedMounts{}
	notes, _ := a.prepareReadable(st, nw, agentDir, m)
	if len(m.Readable) != 0 || len(notes) == 0 {
		t.Fatalf("a linked folder must not be mounted: %+v %v", m.Readable, notes)
	}
	st, _ = a.Load()
	a.prepareReadable(st, nw, agentDir, nil)
	if _, err := os.Stat(filepath.Join(a.WS.LocalPath("readable", nw.ID), "old")); err == nil {
		t.Fatal("a linked folder must not be copied")
	}
}

func TestDockerMountsACopyOfTheTranscripts(t *testing.T) {
	a, old, nw := readersFix(t)
	a.GrantTranscripts("nw", "old")
	agentDir, _ := a.WS.AgentDir(nw.ID)
	st, _ := a.Load()
	m := &runtime.ManagedMounts{Binary: "/bin/x"}
	if _, err := a.prepareReadable(st, nw, agentDir, m); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(a.WS.LocalPath("readable", nw.ID), "old")
	if strings.Contains(want, old.ID) {
		t.Fatal("the mounted folder is a copy outside the source's folder")
	}
	if len(m.Readable) != 1 || m.Readable[0].Host != want || m.Readable[0].Name != "old" {
		t.Fatalf("%+v", m.Readable)
	}
	l := agentrun.ReadReadable(agentDir)
	if len(l) != 1 || l[0].Path != runtime.ContainerReadable+"/old" {
		t.Fatalf("%+v", l)
	}
}

func TestDeleteAsksWhenOthersReadAndCanKeep(t *testing.T) {
	a, old, _ := readersFix(t)
	a.GrantTranscripts("nw", "old")
	_, err := a.DeleteAgentWarn("old", ModeDelete)
	var re *ReadersError
	if !errors.As(err, &re) || re.Readers[0] != "nw" {
		t.Fatalf("must ask: %v", err)
	}
	if _, err := a.DeleteAgentKeeping("old", ModeDelete, true, false); err != nil {
		t.Fatal(err)
	}
	st, _ := a.Load()
	g := st.Grant(st.AgentByIDName("nw"), old.ID)
	if g == nil || !g.Archived || g.SourceName != "old" {
		t.Fatalf("grant must follow the archive: %+v", g)
	}
	if _, err := os.Stat(filepath.Join(a.WS.LocalPath("archive", old.ID), "transcripts", tid1+".jsonl")); err != nil {
		t.Fatal(err)
	}
	nw, _ := st.Agent("nw")
	agentDir, _ := a.WS.AgentDir(nw.ID)
	if _, err := a.prepareReadable(st, nw, agentDir, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(a.WS.LocalPath("readable", nw.ID), "old", tid1+".jsonl")); err != nil {
		t.Fatal("an archived source is still readable")
	}
}

func TestDeleteForceDropsGrants(t *testing.T) {
	a, _, _ := readersFix(t)
	a.GrantTranscripts("nw", "old")
	if _, err := a.DeleteAgentKeeping("old", ModeDelete, false, true); err != nil {
		t.Fatal(err)
	}
	st, _ := a.Load()
	if len(st.Readers) != 0 {
		t.Fatal("grants go with the transcripts")
	}
}
