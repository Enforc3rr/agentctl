package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/runtime"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// fakeModule records cloud resources in memory.
type fakeModule struct {
	mu        sync.Mutex
	resources map[string]bool // resource name -> exists
	failApply bool            // create the resource, then fail
	failEarly bool            // fail before creating anything
	onUnbind  func()          // called on a real (non-dry) unbind
	credCalls int             // Credentials calls
	failCreds bool            // Credentials fails
	credErr   string          // Credentials fails with this text
	ttl       time.Duration   // credentials expire this long after now()
	now       func() time.Time
	credHook  func() // called inside Credentials, before it answers
	failRole  string // Credentials fails for this role only
	hangRole  string // Credentials of this role waits for hang to be closed
	hang      chan struct{}
	roleCalls map[string]int
}

var fake = &fakeModule{resources: map[string]bool{}}

func init() { module.Register(fake) }

func (f *fakeModule) Info() module.Info { return module.Info{Name: "fake", Description: "test module"} }
func (f *fakeModule) ValidateRole(_ *module.Env, spec map[string]any) error {
	if len(module.StrList(spec, "perms")) == 0 {
		return fmt.Errorf("perms required")
	}
	return nil
}
func (f *fakeModule) Catalog(_ *module.Env, q string) ([]module.Permission, error) {
	return module.Filter([]module.Permission{{ID: "read", Kind: "scope"}, {ID: "write", Kind: "scope"}}, q), nil
}
func (f *fakeModule) RolePermissions(spec map[string]any) []string {
	return module.StrList(spec, "perms")
}
func (f *fakeModule) name(t module.Target) string {
	if n := t.State["resource"]; n != "" {
		return n
	}
	return "res-" + t.Agent.Name + "-" + t.Role.Name
}
func (f *fakeModule) Bind(_ *module.Env, t module.Target, dry bool) ([]module.Change, map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.name(t)
	op := "create"
	if f.resources[n] {
		op = "noop"
	}
	if !dry {
		if f.failEarly {
			return nil, nil, fmt.Errorf("early failure")
		}
		f.resources[n] = true
		if f.failApply {
			return nil, nil, fmt.Errorf("injected failure")
		}
	}
	return []module.Change{{Op: op, Resource: n}}, map[string]string{"resource": n}, nil
}
func (f *fakeModule) Unbind(_ *module.Env, t module.Target, dry bool) ([]module.Change, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.name(t)
	if !dry {
		delete(f.resources, n)
		if f.onUnbind != nil {
			f.onUnbind()
		}
	}
	return []module.Change{{Op: "delete", Resource: n}}, nil
}
func (f *fakeModule) Credentials(_ *module.Env, t module.Target) (*module.Credentials, error) {
	f.mu.Lock()
	f.credCalls++
	if f.roleCalls == nil {
		f.roleCalls = map[string]int{}
	}
	f.roleCalls[t.Role.Name]++
	fail, cerr, ttl, now, hook := f.failCreds, f.credErr, f.ttl, f.now, f.credHook
	if f.failRole == t.Role.Name && cerr == "" {
		cerr = "the SSO session has expired: run aws sso login"
	}
	var hang chan struct{}
	if strings.Contains(","+f.hangRole+",", ","+t.Role.Name+",") {
		hang = f.hang
	}
	f.mu.Unlock()
	if hang != nil {
		<-hang
	}
	if hook != nil {
		hook()
	}
	if cerr != "" {
		return nil, fmt.Errorf("%s", cerr)
	}
	if fail {
		return nil, fmt.Errorf("credentials unavailable")
	}
	c := &module.Credentials{
		Env:   map[string]string{"FAKE_TOKEN": "tok-" + f.name(t), "FAKE_FILE": "${AGENTCTL_CREDENTIALS_DIR}/fake"},
		Files: map[string]string{"fake": "secret", "fake-" + t.Role.Name: "secret-" + t.Role.Name},
	}
	if ttl > 0 {
		if now == nil {
			now = time.Now
		}
		e := now().Add(ttl)
		c.Expires = &e
	}
	return c, nil
}
func (f *fakeModule) Effective(_ *module.Env, t module.Target) ([]string, error) {
	return module.StrList(t.Role.Spec, "perms"), nil
}
func (f *fakeModule) exists(n string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resources[n]
}

func newApp(t *testing.T) *App {
	t.Helper()
	// A short path: t.TempDir() is long on macOS (/var/folders/...), and the
	// control socket path inside the workspace is limited to about 104 bytes
	// (past it, no control token is issued).
	dir, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(dir, "id.txt"))
	t.Setenv("AGENTCTL_CACHE_DIR", filepath.Join(dir, "cache"))
	t.Setenv("AGENTCTL_WORKSPACE", "")
	ws, err := workspace.Init(filepath.Join(dir, "ws"), "test", "tester")
	if err != nil {
		t.Fatal(err)
	}
	return &App{WS: ws, Ctx: context.Background()}
}

func TestLifecycle(t *testing.T) {
	a := newApp(t)
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "agent-a", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "agent-a"}); err == nil {
		t.Fatal("duplicate agent accepted")
	}
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "Bad Name"}); err == nil {
		t.Fatal("bad name accepted")
	}
	if _, err := a.CreateRole("reader", "fake", "", map[string]any{}); err == nil {
		t.Fatal("invalid spec accepted")
	}
	if _, err := a.CreateRole("reader", "fake", "reads", map[string]any{"perms": []any{"read"}}); err != nil {
		t.Fatal(err)
	}

	plan, err := a.PlanBind("agent-a", "reader", "")
	if err != nil || len(plan) != 1 || plan[0].Op != "create" {
		t.Fatalf("plan = %v, %v", plan, err)
	}
	if fake.exists("res-agent-a-reader") {
		t.Fatal("dry run created a resource")
	}
	if _, err := a.Bind("agent-a", "reader", ""); err != nil {
		t.Fatal(err)
	}
	if !fake.exists("res-agent-a-reader") {
		t.Fatal("bind did not create resource")
	}
	// Re-bind is a sync with no changes.
	ch, err := a.Bind("agent-a", "reader", "")
	if err != nil || ch[0].Op != "noop" {
		t.Fatalf("resync = %v, %v", ch, err)
	}

	perms, err := a.Effective("agent-a", "")
	if err != nil || len(perms) != 1 || perms[0].Items[0] != "read" {
		t.Fatalf("effective = %+v, %v", perms, err)
	}

	ag, is, err := a.IssueCredentials("agent-a", "")
	if err != nil || is.Env["FAKE_TOKEN"] != "tok-res-agent-a-reader" {
		t.Fatalf("creds = %+v, %v", is, err)
	}
	dir, err := a.WriteCredentials(ag, is)
	if err != nil {
		t.Fatal(err)
	}
	env, _ := os.ReadFile(filepath.Join(dir, "credentials.env"))
	if !strings.Contains(string(env), runtime.DotenvLine("FAKE_FILE", dir+"/fake")) {
		t.Fatalf("credentials.env not expanded:\n%s", env)
	}
	if err := a.DeleteRole("reader"); err == nil {
		t.Fatal("deleted a bound role")
	}

	// Delete keeping resources: becomes an orphan.
	if err := a.DeleteAgent("agent-a", ModeKeep); err != nil {
		t.Fatal(err)
	}
	st, _ := a.Load()
	if len(st.Agents) != 0 || len(st.Orphans) != 1 || len(st.Roles) != 1 {
		t.Fatalf("after keep-delete: agents=%d orphans=%d roles=%d", len(st.Agents), len(st.Orphans), len(st.Roles))
	}
	if !fake.exists("res-agent-a-reader") {
		t.Fatal("keep mode deleted the resource")
	}
	orphan := st.Orphans[0].ID

	// New agent adopts the orphan.
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "agent-b", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Bind("agent-b", "reader", orphan); err != nil {
		t.Fatal(err)
	}
	st, _ = a.Load()
	b, _ := st.Agent("agent-b")
	r, _ := st.Role("reader")
	if len(st.Orphans) != 0 || st.Binding(b.ID, r.ID).State["resource"] != "res-agent-a-reader" {
		t.Fatalf("adopt failed: %+v", st.Bindings)
	}

	// Unbind deleting resources.
	if err := a.Unbind("agent-b", "reader", ModeDelete); err != nil {
		t.Fatal(err)
	}
	if fake.exists("res-agent-a-reader") {
		t.Fatal("delete mode kept the resource")
	}

	// Keep → orphan → purge.
	if _, err := a.Bind("agent-b", "reader", ""); err != nil {
		t.Fatal(err)
	}
	if err := a.Unbind("agent-b", "reader", ModeKeep); err != nil {
		t.Fatal(err)
	}
	st, _ = a.Load()
	if err := a.PurgeOrphan(st.Orphans[0].ID); err != nil {
		t.Fatal(err)
	}
	if fake.exists("res-agent-b-reader") {
		t.Fatal("purge kept the resource")
	}
	if err := a.DeleteAgent("agent-b", ModeDelete); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteRole("reader"); err != nil {
		t.Fatal(err)
	}
	st, _ = a.Load()
	var actions []string
	for _, e := range st.Audit {
		actions = append(actions, e.Action)
		if e.Actor != "tester" {
			t.Fatalf("actor = %q", e.Actor)
		}
	}
	want := "agent.create role.create bind bind.sync unbind agent.delete agent.create bind unbind bind unbind orphan.purge agent.delete role.delete"
	if got := strings.Join(actions, " "); got != want {
		t.Fatalf("audit:\n got  %s\n want %s", got, want)
	}
}

func TestTeamRecipients(t *testing.T) {
	a := newApp(t)
	other, _ := age.GenerateX25519Identity()
	a.WS.Config.Recipients = append(a.WS.Config.Recipients, workspace.Recipient{Name: "bob", Key: other.Recipient().String()})
	if err := a.WS.SaveConfig(); err != nil {
		t.Fatal(err)
	}
	if err := a.WS.Save(model.New()); err != nil {
		t.Fatal(err)
	}
	// Bob can decrypt.
	t.Setenv("AGENTCTL_IDENTITY", other.String())
	ws, err := workspace.Open(a.WS.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ws.Load(); err != nil {
		t.Fatalf("bob cannot decrypt: %v", err)
	}
	if ws.Actor() != "bob" {
		t.Fatalf("actor = %s", ws.Actor())
	}
	// A stranger cannot.
	stranger, _ := age.GenerateX25519Identity()
	t.Setenv("AGENTCTL_IDENTITY", stranger.String())
	ws2, err := workspace.Open(a.WS.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ws2.Load(); err == nil {
		t.Fatal("stranger decrypted the state")
	}
}

func TestConcurrentUpdates(t *testing.T) {
	a := newApp(t)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := a.CreateAgent(CreateAgentOpts{Name: fmt.Sprintf("agent-%d", i), Runtime: model.Runtime{Type: "none"}}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	st, _ := a.Load()
	if len(st.Agents) != 10 {
		t.Fatalf("lost updates: %d agents", len(st.Agents))
	}
}

func TestShortName(t *testing.T) {
	n := module.ShortName(30, "ag", strings.Repeat("x", 40))
	if len(n) > 30 {
		t.Fatalf("too long: %s", n)
	}
	if module.ShortName(30, "ag", "a") != "ag-a" {
		t.Fatal("short name changed")
	}
}

func TestPartialBindIsRecorded(t *testing.T) {
	a := newApp(t)
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "pa", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateRole("pr", "fake", "", map[string]any{"perms": "read"}); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.failApply = true
	fake.mu.Unlock()
	_, err := a.Bind("pa", "pr", "")
	fake.mu.Lock()
	fake.failApply = false
	fake.mu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("err = %v", err)
	}
	st, _ := a.Load()
	if len(st.Bindings) != 1 || !st.Bindings[0].Incomplete {
		t.Fatalf("binding not recorded as incomplete: %+v", st.Bindings)
	}
	// Deleting the agent cleans up the partially created resource.
	if err := a.DeleteAgent("pa", ModeDelete); err != nil {
		t.Fatal(err)
	}
	if fake.exists("res-pa-pr") {
		t.Fatal("partial resource leaked")
	}
}

func TestFailedBindNothingCreatedNotRecorded(t *testing.T) {
	a := newApp(t)
	a.CreateAgent(CreateAgentOpts{Name: "ea", Runtime: model.Runtime{Type: "none"}})
	a.CreateRole("er", "fake", "", map[string]any{"perms": "read"})
	fake.mu.Lock()
	fake.failEarly = true
	fake.mu.Unlock()
	_, err := a.Bind("ea", "er", "")
	fake.mu.Lock()
	fake.failEarly = false
	fake.mu.Unlock()
	if err == nil || strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("err = %v", err)
	}
	if st, _ := a.Load(); len(st.Bindings) != 0 {
		t.Fatalf("binding recorded though nothing was created: %+v", st.Bindings)
	}
}

func TestWriteCredentialsPrunesStaleFiles(t *testing.T) {
	a := newApp(t)
	ag, err := a.CreateAgent(CreateAgentOpts{Name: "pr1", Runtime: model.Runtime{Type: "none"}})
	if err != nil {
		t.Fatal(err)
	}
	dir, err := a.WriteCredentials(ag, &Issued{Env: map[string]string{}, Files: map[string]string{"old-pat": "x", "keep": "y"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.WriteCredentials(ag, &Issued{Env: map[string]string{}, Files: map[string]string{"keep": "y"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "old-pat")); err == nil {
		t.Fatal("stale credential file kept")
	}
	for _, f := range []string{"keep", "credentials.env"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatalf("%s removed: %v", f, err)
		}
	}
	// Partial issuance must not prune.
	if _, err := a.WriteCredentials(ag, &Issued{Env: map[string]string{}, Files: map[string]string{"other": "z"}, Partial: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "keep")); err != nil {
		t.Fatal("partial write pruned files")
	}
}

func TestCredentialFileCollisionWarns(t *testing.T) {
	a := newApp(t)
	a.CreateAgent(CreateAgentOpts{Name: "ca", Runtime: model.Runtime{Type: "none"}})
	for _, r := range []string{"c1", "c2"} {
		a.CreateRole(r, "fake", "", map[string]any{"perms": "read"})
		if _, err := a.Bind("ca", r, ""); err != nil {
			t.Fatal(err)
		}
	}
	_, is, err := a.IssueCredentials("ca", "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range is.Warnings {
		found = found || strings.Contains(w, "file fake is written by roles")
	}
	if !found {
		t.Fatalf("no collision warning: %v", is.Warnings)
	}
}

func TestUnbindRemovesRoleCredentialFiles(t *testing.T) {
	a := newApp(t)
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "ub", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateRole("ubr", "fake", "", map[string]any{"perms": []any{"read"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Bind("ub", "ubr", ""); err != nil {
		t.Fatal(err)
	}
	ag, is, err := a.IssueCredentials("ub", "")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := a.WriteCredentials(ag, is)
	if err != nil {
		t.Fatal(err)
	}
	tok := filepath.Join(dir, "control-token")
	if err := os.WriteFile(tok, []byte("t"), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := fake.credCalls
	if err := a.Unbind("ub", "ubr", ModeDelete); err != nil {
		t.Fatal(err)
	}
	if fake.credCalls != calls {
		t.Fatal("a stopped agent's cleanup made credential calls")
	}
	if _, err := os.Stat(filepath.Join(dir, "credentials.env")); !os.IsNotExist(err) {
		t.Fatalf("credentials.env still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "fake")); !os.IsNotExist(err) {
		t.Fatalf("role credential file still on disk: %v", err)
	}
	env, _ := os.ReadFile(filepath.Join(dir, "credentials.env"))
	if strings.Contains(string(env), "FAKE_TOKEN") {
		t.Fatalf("credentials.env still has the role's env:\n%s", env)
	}
	if _, err := os.Stat(tok); err != nil {
		t.Fatalf("control-token was removed: %v", err)
	}
}

func TestDeleteAgentKeepsCredentialsWhenSaveFails(t *testing.T) {
	a := newApp(t)
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "da", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateRole("dar", "fake", "", map[string]any{"perms": []any{"read"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Bind("da", "dar", ""); err != nil {
		t.Fatal(err)
	}
	ag, is, _ := a.IssueCredentials("da", "")
	dir, err := a.WriteCredentials(ag, is)
	if err != nil {
		t.Fatal(err)
	}
	good := a.WS.Config.Recipients
	// Make the state save fail after the agent was removed in memory.
	fake.onUnbind = func() { a.WS.Config.Recipients = []workspace.Recipient{{Name: "bad", Key: "nope"}} }
	t.Cleanup(func() { fake.onUnbind = nil })
	if _, err := a.DeleteAgentWarn("da", ModeDelete); err == nil {
		t.Fatal("want save error")
	}
	a.WS.Config.Recipients = good
	if _, err := os.Stat(filepath.Join(dir, "fake")); err != nil {
		t.Fatalf("credentials removed although the agent still exists: %v", err)
	}
	st, _ := a.Load()
	if _, err := st.Agent("da"); err != nil {
		t.Fatalf("agent gone from state: %v", err)
	}
}

func TestUnbindRunningAgentWarnsWhenReissueFails(t *testing.T) {
	a := newApp(t)
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "rn", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{"rn1", "rn2"} {
		if _, err := a.CreateRole(r, "fake", "", map[string]any{"perms": []any{"read"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Bind("rn", r, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.WS.Update(func(st *model.State) error {
		ag, _ := st.Agent("rn")
		ag.Status = model.StatusRunning
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ag, is, _ := a.IssueCredentials("rn", "")
	dir, err := a.WriteCredentials(ag, is)
	if err != nil {
		t.Fatal(err)
	}
	var buf strings.Builder
	oldW := warnOut
	warnOut = &buf
	fake.failCreds = true
	t.Cleanup(func() { warnOut = oldW; fake.failCreds = false })
	if err := a.Unbind("rn", "rn1", ModeDelete); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "rn") || !strings.Contains(buf.String(), "agentctl creds rn --write") {
		t.Fatalf("warning = %q", buf.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "fake")); err != nil {
		t.Fatalf("files should stay when re-issue fails: %v", err)
	}
}
