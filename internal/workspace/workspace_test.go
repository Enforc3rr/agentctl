package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"filippo.io/age"
	"filippo.io/age/armor"

	"github.com/Enforc3rr/agentctl/internal/model"
)

func newWS(t *testing.T) (*Workspace, *[]string) {
	t.Helper()
	t.Setenv("AGENTCTL_IDENTITY", "")
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(t.TempDir(), "id"))
	ws, err := Init(t.TempDir(), "t", "me")
	if err != nil {
		t.Fatal(err)
	}
	var warns []string
	ws.OnWarn = func(m string) { warns = append(warns, m) }
	return ws, &warns
}

func TestInitRefusesExistingState(t *testing.T) {
	ws, _ := newWS(t)
	os.Remove(filepath.Join(ws.Dir, ConfigFile))
	if _, err := Init(ws.Dir, "t", "me"); err == nil || !strings.Contains(err.Error(), "state.age exists") {
		t.Fatalf("want refusal, got %v", err)
	}
}

func TestRevisionRollbackWarning(t *testing.T) {
	ws, warns := newWS(t)
	st, err := ws.Load()
	if err != nil {
		t.Fatal(err)
	}
	old, _ := os.ReadFile(filepath.Join(ws.Dir, StateFile))
	for i := 0; i < 2; i++ {
		if err := ws.Save(st); err != nil {
			t.Fatal(err)
		}
	}
	if len(*warns) != 0 {
		t.Fatalf("unexpected warnings %v", *warns)
	}
	os.WriteFile(filepath.Join(ws.Dir, StateFile), old, 0o600) // roll back
	if _, err := ws.Load(); err != nil {
		t.Fatal(err)
	}
	if len(*warns) != 1 || !strings.Contains((*warns)[0], "rolled back") {
		t.Fatalf("want rollback warning, got %v", *warns)
	}
}

func TestRecipientChangeWarning(t *testing.T) {
	ws, warns := newWS(t)
	if _, err := ws.Load(); err != nil {
		t.Fatal(err)
	}
	ws.Config.Recipients = append(ws.Config.Recipients, Recipient{Name: "x", Key: "age1xxx"})
	if _, err := ws.Load(); err != nil {
		t.Fatal(err)
	}
	if len(*warns) != 1 || !strings.Contains((*warns)[0], "recipient list") {
		t.Fatalf("want recipient warning, got %v", *warns)
	}
}

// writeRawState encrypts a hand-written state for the workspace's own key.
func writeRawState(t *testing.T, ws *Workspace, yamlText string) {
	t.Helper()
	rc, err := age.ParseX25519Recipient(ws.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(ws.Dir, StateFile))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	aw := armor.NewWriter(f)
	w, err := age.Encrypt(aw, rc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(yamlText)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := aw.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestStateVersion(t *testing.T) {
	ws, _ := newWS(t)
	// A format-1 state (before binding expiry) loads and is upgraded on save.
	writeRawState(t, ws, "version: 1\nagents: []\nroles: []\nbindings: []\norphans: []\naudit: []\n")
	st, err := ws.Load()
	if err != nil {
		t.Fatalf("old state: %v", err)
	}
	if err := ws.Save(st); err != nil {
		t.Fatal(err)
	}
	// No managed agent: still format 2, so builds that know only 2 can open it.
	if st, err = ws.Load(); err != nil || st.Version != 2 {
		t.Fatalf("after save: version %v, %v", st, err)
	}
	// A managed agent needs format 3 (older builds would drop its spec); it loads.
	st.Agents = append(st.Agents, &model.Agent{ID: "ag_0000aaaa", Name: "m", Kind: model.KindCodex,
		Runtime: model.Runtime{Type: "local"}, Managed: &model.ManagedSpec{Access: model.AccessEdit}})
	if err := ws.Save(st); err != nil {
		t.Fatal(err)
	}
	if st, err = ws.Load(); err != nil || st.Version != 3 || st.Agents[0].Managed == nil {
		t.Fatalf("with managed agent: %+v, %v", st, err)
	}
	// A schedule needs format 4.
	st.Agents[0].Managed.Task = "check"
	st.Agents[0].Managed.Schedule = &model.Schedule{Every: "5m", Session: model.SessionFresh}
	if err := ws.Save(st); err != nil {
		t.Fatal(err)
	}
	if st, err = ws.Load(); err != nil || st.Version != 4 || st.Agents[0].Managed.Schedule == nil || st.Agents[0].Managed.Schedule.Every != "5m" {
		t.Fatalf("with schedule: %+v, %v", st, err)
	}
	// Command sets need format 5 and survive a round trip; removing them
	// (and the schedule) goes back down.
	st.Agents[0].Managed.Commands = []model.CommandRef{{Module: "gcp", Set: "read-vms"}}
	if err := ws.Save(st); err != nil {
		t.Fatal(err)
	}
	if st, err = ws.Load(); err != nil || st.Version != 5 || len(st.Agents[0].Managed.Commands) != 1 || st.Agents[0].Managed.Commands[0].String() != "gcp:read-vms" {
		t.Fatalf("with commands: %+v, %v", st, err)
	}
	st.Agents[0].Managed.Commands = nil
	if st.FormatVersion() != 4 {
		t.Fatalf("without commands: %d", st.FormatVersion())
	}
	st.Agents[0].Managed.Schedule = nil
	if st.FormatVersion() != 3 {
		t.Fatalf("plain managed: %d", st.FormatVersion())
	}
	// A newer format is refused, so this build can't drop fields it doesn't know.
	writeRawState(t, ws, "version: 99\n")
	if _, err := ws.Load(); err == nil || !strings.Contains(err.Error(), "newer agentctl") {
		t.Fatalf("newer state: %v", err)
	}
}

// Initialising inside a repo that already has a .gitignore must still ignore
// .agentctl/ (it holds issued credentials); init used to skip existing files.
func TestInitAppendsToExistingGitignore(t *testing.T) {
	t.Setenv("AGENTCTL_IDENTITY", "")
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(t.TempDir(), "id"))
	for name, tc := range map[string]struct{ before, want string }{
		"no trailing newline": {"node_modules", "node_modules\n.agentctl/\n"},
		"trailing newline":    {"node_modules\n", "node_modules\n.agentctl/\n"},
		"already ignored":     {"/.agentctl\n", "/.agentctl\n"},
		"none":                {"", ".agentctl/\n"},
	} {
		dir := t.TempDir()
		if tc.before != "" {
			if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(tc.before), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := Init(dir, "t", "me"); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(filepath.Join(dir, ".gitignore"))
		if string(got) != tc.want {
			t.Errorf("%s: .gitignore = %q, want %q", name, got, tc.want)
		}
	}
}

func TestLocalDirIgnoredLastMatchWins(t *testing.T) {
	for in, want := range map[string]bool{
		"":                                      false,
		".agentctl/\n":                          true,
		"# .agentctl/\n":                        false,
		".agentctl/\n!.agentctl/\n":             false,
		".agentctl/\n!.agentctl/\n.agentctl/\n": true,
		"!.agentctl/\n.agentctl/\n":             true,
		".agentctl/\r\n":                        true,
	} {
		if got := localDirIgnored(in); got != want {
			t.Errorf("localDirIgnored(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestInitGitignoreNegationCRLFAndErrors(t *testing.T) {
	t.Setenv("AGENTCTL_IDENTITY", "")
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(t.TempDir(), "id"))
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("a\r\n.agentctl/\r\n!.agentctl/\r\n"), 0o644)
	ws, err := Init(dir, "t", "me")
	if err != nil || ws.GitignoreErr != nil {
		t.Fatalf("%v %v", err, ws.GitignoreErr)
	}
	got, _ := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if want := "a\r\n.agentctl/\r\n!.agentctl/\r\n.agentctl/\r\n"; string(got) != want {
		t.Errorf(".gitignore = %q, want %q", got, want)
	}
	// A .gitignore that cannot be read: the workspace is still created, the error is reported.
	dir2 := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir2, ".gitignore"), 0o755); err != nil {
		t.Fatal(err)
	}
	ws, err = Init(dir2, "t", "me")
	if err != nil || ws.GitignoreErr == nil {
		t.Fatalf("want workspace plus GitignoreErr, got %v / %v", err, ws.GitignoreErr)
	}
}

func TestEnsureIdentityLosingRaceKeepsWinnersKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "id")
	t.Setenv("AGENTCTL_IDENTITY", "")
	t.Setenv("AGENTCTL_IDENTITY_FILE", path)
	var winner *age.X25519Identity
	beforeIdentityWrite = func() { // a concurrent first run wins the race
		beforeIdentityWrite = nil
		winner, _ = age.GenerateX25519Identity()
		content := "# x\n" + winner.String() + "\n"
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { beforeIdentityWrite = nil })
	id, created, err := EnsureIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(filepath.Dir(path)); len(ents) != 1 {
		t.Fatalf("temp file left behind: %v", ents)
	}
	if created || id.String() != winner.String() {
		t.Fatalf("created=%v: got a different key than the one on disk", created)
	}
	final, _ := LoadIdentity()
	if final.String() != winner.String() {
		t.Fatal("winner's key was overwritten")
	}
}

func TestUpdateConfigKeepsConcurrentEdit(t *testing.T) {
	ws, _ := newWS(t)
	stale, err := Open(ws.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.UpdateConfig(func(c *Config) error { c.Name = "other"; return nil }); err != nil {
		t.Fatal(err)
	}
	// stale was opened before the edit; its update must build on the file, not its copy.
	if err := stale.UpdateConfig(func(c *Config) error {
		if c.Name != "other" {
			t.Errorf("stale update saw name %q", c.Name)
		}
		c.Runtime.DockerImage = "x:1"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got, _ := Open(ws.Dir)
	if got.Config.Name != "other" || got.Config.Runtime.DockerImage != "x:1" {
		t.Fatalf("lost an edit: %+v", got.Config)
	}
}

func TestUpdateConfigStateRollsBackConfigOnSaveFailure(t *testing.T) {
	ws, _ := newWS(t)
	before, _ := os.ReadFile(filepath.Join(ws.Dir, ConfigFile))
	err := ws.UpdateConfigState(func(c *Config, _ *model.State) error {
		c.Recipients = append(c.Recipients, Recipient{Name: "bad", Key: "not-a-key"})
		return nil
	})
	if err == nil {
		t.Fatal("want save error")
	}
	after, _ := os.ReadFile(filepath.Join(ws.Dir, ConfigFile))
	if string(before) != string(after) {
		t.Fatalf("config not rolled back:\n%s", after)
	}
	if len(ws.Config.Recipients) != 1 {
		t.Fatalf("in-memory config not restored: %+v", ws.Config.Recipients)
	}
}

func TestEnsureIdentityReplacesEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "id")
	t.Setenv("AGENTCTL_IDENTITY", "")
	t.Setenv("AGENTCTL_IDENTITY_FILE", path)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var warned []string
	old := identityWarn
	identityWarn = func(m string) { warned = append(warned, m) }
	t.Cleanup(func() { identityWarn = old })
	id, created, err := EnsureIdentity()
	if err != nil || !created {
		t.Fatalf("created=%v err=%v", created, err)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "empty") {
		t.Fatalf("warnings = %v", warned)
	}
	again, err := LoadIdentity()
	if err != nil || again.String() != id.String() {
		t.Fatalf("file does not hold the new key: %v", err)
	}
	if fi, _ := os.Stat(path); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
}

func TestEnsureIdentityKeepsBrokenNonEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "id")
	t.Setenv("AGENTCTL_IDENTITY", "")
	t.Setenv("AGENTCTL_IDENTITY_FILE", path)
	os.WriteFile(path, []byte("garbage\n"), 0o600)
	if _, _, err := EnsureIdentity(); err == nil {
		t.Fatal("want error")
	}
	if b, _ := os.ReadFile(path); string(b) != "garbage\n" {
		t.Fatal("broken file was overwritten")
	}
}
