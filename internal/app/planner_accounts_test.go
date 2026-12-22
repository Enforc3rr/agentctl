package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// acctCloud is a module with connections that finds accounts on the machine.
// What it finds is set per test (acctFound).
type acctCloud struct{ plainModule }

var (
	acctMu        sync.Mutex
	acctFound     []module.ConnectCandidate
	acctExpired   bool
	acctFreshSeen bool
	// acctEmptyCatalog makes the catalogue, once the account is connected, lack the role's permission.
	acctEmptyCatalog bool
)

func setAcct(found []module.ConnectCandidate, expired bool) {
	acctMu.Lock()
	acctFound, acctExpired = found, expired
	acctMu.Unlock()
}

func init() { module.Register(acctCloud{}) }

func (acctCloud) Info() module.Info {
	return module.Info{Name: "acctcloud", Description: "test cloud with accounts",
		Config:   []module.Field{{Name: "accounts", Type: "list"}},
		RoleSpec: []module.Field{{Name: "connection", Type: "string"}, {Name: "project", Type: "string"}, {Name: "perms", Type: "[]string", Required: true}}}
}
func (acctCloud) ValidateRole(_ *module.Env, s map[string]any) error { return nil }

// Catalog needs an account, like a cloud: without one there are no credentials.
func (acctCloud) Catalog(env *module.Env, q string) ([]module.Permission, error) {
	if len(module.Maps(env.Config, "accounts")) == 0 {
		return nil, errors.New("acctcloud: no credentials: run acct login")
	}
	acctMu.Lock()
	empty := acctEmptyCatalog
	acctMu.Unlock()
	if empty {
		return []module.Permission{{ID: "other", Kind: "scope"}}, nil
	}
	return module.Filter([]module.Permission{{ID: "read", Kind: "scope"}}, q), nil
}
func (acctCloud) RolePermissions(s map[string]any) []string { return module.StrList(s, "perms") }
func (acctCloud) ConnectionField() string                   { return "connection" }
func (acctCloud) Connections(env *module.Env) ([]module.Connection, error) {
	var out []module.Connection
	for _, m := range module.Maps(env.Config, "accounts") {
		c := module.Connection{Name: entryName(m), Label: entryName(m) + "  " + module.Str(m, "project"), Detail: "via " + module.Str(m, "via"), Unconfirmed: module.Str(m, "via") == "nothing"}
		if !module.HasFingerprint(env.CacheDir, c.Name) {
			c.Detail += module.NotConnectedHere
		}
		out = append(out, c)
	}
	return out, nil
}
func (acctCloud) Discover(env *module.Env) (*module.ConnectStep, error) {
	acctMu.Lock()
	defer acctMu.Unlock()
	if env.Fresh {
		acctFreshSeen = true
	}
	have := map[string]bool{}
	for _, m := range module.Maps(env.Config, "accounts") {
		have[module.Str(m, "via")] = true
	}
	st := &module.ConnectStep{Title: "Connect"}
	for _, c := range acctFound {
		c.Connected = have[c.ID]
		st.Candidates = append(st.Candidates, c)
	}
	return st, nil
}
func (acctCloud) Connect(env *module.Env, picks map[string]string, manual map[string]any, consent []string) (*module.ConfigPatch, error) {
	acctMu.Lock()
	exp := acctExpired
	acctMu.Unlock()
	if exp {
		return nil, &module.FixError{Problem: "Your sign-in has expired.", Command: []string{"acct", "login"}}
	}
	p := &module.ConfigPatch{Key: "accounts"}
	add := func(name, project, via string) {
		p.Add = append(p.Add, map[string]any{"name": name, "project": project, "via": via})
		_ = module.RecordFingerprint(env.CacheDir, name, module.Fingerprint{"project": project})
		p.Checked = append(p.Checked, name+": ok")
	}
	for id, name := range picks {
		if !contains(consent, id) {
			return nil, &module.ConsentError{ID: id, Reason: "needs consent"}
		}
		add(name, "proj-"+name, id)
	}
	if len(picks) == 0 {
		add(module.Str(manual, "name"), module.Str(manual, "project"), module.Str(manual, "via"))
	}
	return p, nil
}
func (acctCloud) Disconnect(_ *module.Env, name string) (*module.ConfigPatch, error) {
	return &module.ConfigPatch{Key: "accounts", Remove: []string{name}}, nil
}
func (acctCloud) Flow(*module.Env) (module.Flow, error) {
	return module.Flow{Questions: []module.FlowQuestion{
		{ID: "project", Prompt: "Which project?", Kind: "text", FromAccount: true},
		{ID: "level", Prompt: "How much?", Kind: "choice", Required: true, Options: []module.FlowOption{{Value: "view", Label: "View"}}},
	}}, nil
}
func (acctCloud) MatchRoles(*module.Env, map[string]string, []*model.Role) ([]module.RoleMatch, error) {
	return nil, nil
}
func (acctCloud) BuildRole(_ *module.Env, a map[string]string) (*module.RoleDraft, error) {
	return &module.RoleDraft{Name: module.RoleName("acct", a["project"], "view"), Description: "view " + a["project"],
		Spec: map[string]any{"project": a["project"], "perms": []any{"read"}}, Summary: a["project"] + " · view"}, nil
}

func cand(id, name, identity string) module.ConnectCandidate {
	return module.ConnectCandidate{ID: id, Name: name, Target: name, Identity: identity, Source: "your tool, configuration " + id, Consent: true}
}

const acctReply = `{"intent":"deploy","message":"ok","modules":["acctcloud"],
 "agent":{"kind":"claude-code","runtime":"local","instructions":"Watch the machines and report."},
 "answers":{"acctcloud.level":"view"%s}}`

func acctWorld(t *testing.T) (*App, *scripted) {
	t.Helper()
	a, be := plannerApp(t)
	t.Setenv("AGENTCTL_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
	t.Cleanup(func() { setAcct(nil, false) })
	return a, be
}

func TestOneFoundAccountIsConnectedFirst(t *testing.T) {
	a, be := acctWorld(t)
	setAcct([]module.ConnectCandidate{cand("default", "devbox", "me@example.com")}, false)
	be.answers = []string{strings.Replace(acctReply, "%s", "", 1)}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	turn, err := p.Ask(ctx, "watch my machines every 5 minutes")
	if err != nil {
		t.Fatal(err)
	}
	if turn.Question != nil && turn.Question.ID != "acctcloud.role" {
		t.Fatalf("one account must not be asked: %+v", turn.Question)
	}
	turn, err = p.Answer(ctx, "acctcloud.role", "new")
	if err != nil || turn.Plan == nil {
		t.Fatalf("%+v %v", turn, err)
	}
	pl := turn.Plan
	if len(pl.Errors) != 0 {
		t.Fatalf("a found account must not be an error: %v", pl.Errors)
	}
	if len(pl.Accounts) != 1 || !pl.Accounts[0].Connect || pl.Accounts[0].Name != "devbox" || pl.Accounts[0].Identity != "me@example.com" {
		t.Fatalf("accounts %+v", pl.Accounts)
	}
	if !strings.HasPrefix(pl.Steps[0], "Connect acctcloud devbox with your tool") || pl.NewRoles[0].Spec["project"] != "devbox" {
		t.Fatalf("steps %v role %+v", pl.Steps, pl.NewRoles)
	}
	if conns, _ := a.Connections("acctcloud"); len(conns) != 0 {
		t.Fatal("connected before ctrl+s")
	}
	accept(t, p)
	res, err := p.Execute(ctx, nil)
	if err != nil || res.Failed != "" {
		t.Fatalf("%+v %v", res, err)
	}
	if !strings.HasPrefix(res.Created[0], "Connect ") {
		t.Fatalf("the connect step must be first: %v", res.Created)
	}
	st, _ := a.Load()
	r, err := st.Role("acct-devbox-view")
	if err != nil || module.Str(r.Spec, "connection") != "devbox" {
		t.Fatalf("role %+v %v", r, err)
	}
	if d, _ := a.DefaultConnection("acctcloud"); d != "devbox" {
		t.Fatalf("with none selected the connected account is selected: %q", d)
	}
}

func TestRoleCheckThatNeedsTheCloudWaitsForTheAccount(t *testing.T) {
	a, be := acctWorld(t)
	setAcct([]module.ConnectCandidate{cand("default", "devbox", "me@example.com")}, false)
	be.answers = []string{strings.Replace(acctReply, "%s", "", 1)}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	p.Ask(ctx, "watch my machines")
	turn, _ := p.Answer(ctx, "acctcloud.role", "new")
	pl := turn.Plan
	if len(pl.Errors) != 0 || !pl.NewRoles[0].Deferred || len(pl.NewRoles[0].Errors) != 0 {
		t.Fatalf("the cloud check must wait, not fail: %+v", pl)
	}
	if len(pl.Notes) != 1 || !strings.Contains(pl.Notes[0], "right after the account is connected") {
		t.Fatalf("notes %v", pl.Notes)
	}
	accept(t, p)
	res, err := p.Execute(ctx, nil)
	if err != nil || res.Failed != "" || res.Review != nil {
		t.Fatalf("%+v %v", res, err)
	}
	if st, _ := a.Load(); len(st.Roles) != 1 {
		t.Fatal("the role was not created after the check passed")
	}
}

func TestDeferredCheckErrorStopsAfterConnectingOnly(t *testing.T) {
	a, be := acctWorld(t)
	setAcct([]module.ConnectCandidate{cand("default", "devbox", "me@example.com")}, false)
	acctMu.Lock()
	acctEmptyCatalog = true
	acctMu.Unlock()
	t.Cleanup(func() { acctMu.Lock(); acctEmptyCatalog = false; acctMu.Unlock() })
	be.answers = []string{strings.Replace(acctReply, "%s", "", 1)}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	p.Ask(ctx, "watch my machines")
	turn, _ := p.Answer(ctx, "acctcloud.role", "new")
	if len(turn.Plan.Errors) != 0 {
		t.Fatalf("%v", turn.Plan.Errors)
	}
	accept(t, p)
	res, err := p.Execute(ctx, nil)
	if err != nil || res.Review == nil || !strings.Contains(res.Notice, "only") && !strings.Contains(res.Notice, "nothing else was created") {
		t.Fatalf("%+v %v", res, err)
	}
	if len(res.Review.Errors) == 0 {
		t.Fatalf("the plan shown again must carry the error: %+v", res.Review)
	}
	if conns, _ := a.Connections("acctcloud"); len(conns) != 1 {
		t.Fatal("the account should be connected")
	}
	if st, _ := a.Load(); len(st.Roles) != 0 || len(st.Agents) != 0 {
		t.Fatal("something was created")
	}
	if len(res.Review.Accounts) == 0 || res.Review.Accounts[0].Connect {
		t.Fatalf("the account is connected now: %+v", res.Review.Accounts)
	}
}

func TestDeferredCheckFindingANewWarningShowsTheReviewAgain(t *testing.T) {
	a, be := acctWorld(t)
	setAcct([]module.ConnectCandidate{cand("default", "devbox", "me@example.com")}, false)
	be.answers = []string{strings.Replace(acctReply, "%s", "", 1)}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	p.Ask(ctx, "watch my machines")
	turn, _ := p.Answer(ctx, "acctcloud.role", "new")
	pp := p.(*planner)
	if _, _, err := a.ConnectAccount(pp.acct["acctcloud"].acc, ""); err != nil {
		t.Fatal(err)
	}
	pp.acct["acctcloud"].conn = "devbox"
	shown := *turn.Plan
	shown.Warnings = nil // as if the user had never been shown it
	rv, msg := pp.recheckDeferred(ctx, &shown)
	if len(turn.Plan.Warnings) == 0 {
		t.Skip("this role raises no warning here")
	}
	if rv == nil || !strings.Contains(msg, "Review the plan again") {
		t.Fatalf("%v %q", rv, msg)
	}
}

func TestWhichAccountAsksAndTypedUnknownListsWhatExists(t *testing.T) {
	a, be := acctWorld(t)
	setAcct([]module.ConnectCandidate{cand("c1", "alpha-proj", "a@x.com"), cand("c2", "beta-proj", "b@x.com")}, false)
	be.answers = []string{strings.Replace(acctReply, "%s", "", 1)}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	turn, _ := p.Ask(ctx, "watch my machines")
	q := turn.Question
	if q == nil || q.ID != "acctcloud.account" || len(q.Options) != 2 || !q.AllowOther || !strings.Contains(q.Options[0].Hint, "found on this machine") {
		t.Fatalf("question %+v", q)
	}
	turn, err := p.Answer(ctx, "acctcloud.account", "gamma-proj")
	if err != nil || turn.Question == nil || turn.Question.ID != "acctcloud.account" || !strings.Contains(turn.Message, "no acctcloud account or project called gamma-proj") && !strings.Contains(turn.Message, "There is no") || !strings.Contains(turn.Message, "alpha-proj, beta-proj") {
		t.Fatalf("unknown name: %+v %v", turn, err)
	}
	turn, err = p.Answer(ctx, "acctcloud.account", "found:c2")
	if err != nil || turn.Question == nil || turn.Question.ID != "acctcloud.role" {
		t.Fatalf("%+v %v", turn, err)
	}
	turn, _ = p.Answer(ctx, "acctcloud.role", "new")
	if turn.Plan == nil || turn.Plan.Accounts[0].Name != "beta-proj" {
		t.Fatalf("%+v", turn.Plan)
	}
}

func TestNamedAccountThatIsNotSelectedIsAsked(t *testing.T) {
	for _, tc := range []struct{ pick, wantDefault string }{{"once", "prod"}, {"select", "staging"}, {"keep", "prod"}} {
		a, be := acctWorld(t)
		configureModule(t, a, "acctcloud", map[string]any{"accounts": []any{
			map[string]any{"name": "prod", "project": "prod", "via": "x"}, map[string]any{"name": "staging", "project": "staging", "via": "y"}}})
		cacheDir := a.Env("acctcloud", nil).CacheDir
		for _, n := range []string{"prod", "staging"} {
			_ = module.RecordFingerprint(cacheDir, n, module.Fingerprint{"p": n})
		}
		if err := a.SetDefaultConnection("acctcloud", "prod"); err != nil {
			t.Fatal(err)
		}
		be.answers = []string{strings.Replace(acctReply, "%s", "", 1)}
		p := newPlanner(t, a, be)
		ctx := context.Background()
		turn, _ := p.Ask(ctx, "watch the machines in staging")
		q := turn.Question
		if q == nil || q.ID != "acctcloud.account.confirm" || len(q.Options) != 3 || q.Options[0].Value != "once" || q.Options[0].Label != "staging" || q.Options[2].Label != "prod" {
			t.Fatalf("question %+v", turn)
		}
		turn, err := p.Answer(ctx, q.ID, tc.pick)
		if err != nil || turn.Question == nil || turn.Question.ID != "acctcloud.role" {
			t.Fatalf("%+v %v", turn, err)
		}
		turn, _ = p.Answer(ctx, "acctcloud.role", "new")
		if turn.Plan == nil {
			t.Fatal("no plan")
		}
		accept(t, p)
		res, err := p.Execute(ctx, nil)
		if err != nil || res.Failed != "" {
			t.Fatalf("%s: %+v %v", tc.pick, res, err)
		}
		if d, _ := a.DefaultConnection("acctcloud"); d != tc.wantDefault {
			t.Fatalf("%s: default %q want %q", tc.pick, d, tc.wantDefault)
		}
		st, _ := a.Load()
		want := "staging"
		if tc.pick == "keep" {
			want = "prod"
		}
		for _, r := range st.Roles {
			if r.Module == "acctcloud" && module.Str(r.Spec, "connection") != want {
				t.Fatalf("%s: role pinned to %q want %q", tc.pick, module.Str(r.Spec, "connection"), want)
			}
		}
	}
}

func TestModelHintOnlyOrdersNeverSelects(t *testing.T) {
	a, be := acctWorld(t)
	setAcct([]module.ConnectCandidate{cand("c1", "alpha-proj", "a@x.com"), cand("c2", "beta-proj", "b@x.com")}, false)
	be.answers = []string{strings.Replace(acctReply, "%s", `,"acctcloud.use_account":"beta-proj"`, 1)}
	p := newPlanner(t, a, be)
	turn, _ := p.Ask(context.Background(), "watch my machines")
	q := turn.Question
	if q == nil || q.ID != "acctcloud.account" || len(q.Options) != 2 || !strings.Contains(q.Options[0].Label, "beta-proj") {
		t.Fatalf("the hint must only put beta-proj first: %+v", turn)
	}
	if st := p.(*planner); st.acct["acctcloud"] != nil {
		t.Fatal("the hint selected an account")
	}
}

func TestRequestNamingNothingKnownSaysSoAndUsesTheOnlyOne(t *testing.T) {
	a, be := acctWorld(t)
	setAcct([]module.ConnectCandidate{cand("c1", "acme-prod", "a@x.com")}, false)
	be.answers = []string{strings.Replace(acctReply, "%s", `,"acctcloud.use_account":"prateek-devbox"`, 1)}
	p := newPlanner(t, a, be)
	turn, _ := p.Ask(context.Background(), "monitor VMs in prateek-devbox")
	if !strings.Contains(turn.Message, "no acctcloud account or project called prateek-devbox here. Using acme-prod, the only one found.") && !strings.Contains(turn.Message, "called prateek-devbox here. Using acme-prod, the only one found.") {
		t.Fatalf("%+v", turn)
	}
}

func TestRequestNamingNothingKnownAsksWhenSeveralExist(t *testing.T) {
	a, be := acctWorld(t)
	setAcct([]module.ConnectCandidate{cand("c1", "acme-prod", "a@x.com"), cand("c2", "acme-dev", "b@x.com")}, false)
	be.answers = []string{strings.Replace(acctReply, "%s", `,"acctcloud.use_account":"prateek-devbox"`, 1)}
	p := newPlanner(t, a, be)
	turn, _ := p.Ask(context.Background(), "monitor VMs in prateek-devbox")
	if turn.Question == nil || turn.Question.ID != "acctcloud.account" || !strings.Contains(turn.Message, "called prateek-devbox here") || !strings.Contains(turn.Message, "acme-prod, acme-dev") {
		t.Fatalf("%+v", turn)
	}
}

func TestNegatedAccountIsNeverAutoPicked(t *testing.T) {
	for _, req := range []string{"watch things, not staging", "everything except staging", "anything but staging", "do not use staging"} {
		a, be := acctWorld(t)
		setAcct([]module.ConnectCandidate{cand("c1", "staging", "a@x.com")}, false)
		be.answers = []string{strings.Replace(acctReply, "%s", "", 1)}
		p := newPlanner(t, a, be)
		turn, _ := p.Ask(context.Background(), req)
		if turn.Question == nil || turn.Question.ID != "acctcloud.account" {
			t.Fatalf("%q: %+v", req, turn)
		}
		if got := MatchAccount(req, []Account{{Name: "staging"}}); len(got) != 0 {
			t.Fatalf("%q matched a negated name", req)
		}
	}
}

func TestExpiredSignInStopsWithAFixAndNothingIsCreated(t *testing.T) {
	a, be := acctWorld(t)
	setAcct([]module.ConnectCandidate{cand("c1", "alpha-proj", "a@x.com")}, true)
	be.answers = []string{strings.Replace(acctReply, "%s", "", 1)}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	if _, err := p.Ask(ctx, "watch"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Answer(ctx, "acctcloud.role", "new"); err != nil {
		t.Fatal(err)
	}
	accept(t, p)
	res, err := p.Execute(ctx, nil)
	if err != nil || res.Failed == "" || res.Issue == nil || res.Issue.Fix == nil || strings.Join(res.Issue.Fix.Command, " ") != "acct login" || len(res.Created) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if st, _ := a.Load(); len(st.Roles) != 0 || len(st.Agents) != 0 {
		t.Fatal("something was created")
	}
	setAcct([]module.ConnectCandidate{cand("c1", "alpha-proj", "a@x.com")}, false) // the user signed in
	res, err = p.Execute(ctx, nil)
	if err != nil || res.Failed != "" {
		t.Fatalf("retry: %+v %v", res, err)
	}
}

func TestModuleSwitchesPerMachine(t *testing.T) {
	a, be := acctWorld(t)
	if a.ModuleEnabled("acctcloud") {
		t.Fatal("nothing configured and nothing found: off")
	}
	setAcct([]module.ConnectCandidate{cand("c1", "alpha-proj", "a@x.com")}, false)
	if !a.ModuleEnabled("acctcloud") {
		t.Fatal("an account found on the machine starts the module on")
	}
	if err := a.SetModuleEnabled("acctcloud", false); err != nil {
		t.Fatal(err)
	}
	if a.ModuleEnabled("acctcloud") {
		t.Fatal("off is stored")
	}
	be.answers = []string{strings.Replace(acctReply, "%s", "", 1)}
	p := newPlanner(t, a, be)
	turn, _ := p.Ask(context.Background(), "watch")
	if turn.Question != nil && turn.Question.ID == "acctcloud.role" || !strings.Contains(turn.Message, "turned off") {
		t.Fatalf("an off module must not be offered: %+v", turn)
	}
	for _, r := range a.ModuleStore() {
		if r.Name == "acctcloud" && (r.On || r.Found != 1) {
			t.Fatalf("row %+v", r)
		}
	}
	if err := a.SetModuleEnabled("nosuch", true); err == nil {
		t.Fatal("unknown module")
	}
}

func TestMatchAccountIsWholeWordsInCode(t *testing.T) {
	accts := []Account{{Name: "acme-prod", Target: "acme-prod"}, {Name: "prod", Target: "p1"}, {Name: "ab"}}
	if m := MatchAccount("watch the VMs in Acme-Prod.", accts); len(m) != 1 || m[0].Name != "acme-prod" {
		t.Fatalf("%+v", m)
	}
	if m := MatchAccount("a production system, ab", accts); len(m) != 0 {
		t.Fatalf("partial words and short names never match: %+v", m)
	}
}

func TestFixCommandRefusesMissingProgram(t *testing.T) {
	a := newApp(t)
	if _, err := a.FixCommand(nil); err == nil {
		t.Fatal("empty")
	}
	if _, err := a.FixCommand([]string{"definitely-not-installed-xyz"}); err == nil || errors.Is(err, nil) {
		t.Fatal("a program that is not there")
	}
}

func TestTurningTheModuleOffAfterTheReviewStopsExecute(t *testing.T) {
	a, be := acctWorld(t)
	setAcct([]module.ConnectCandidate{cand("default", "devbox", "me@example.com")}, false)
	be.answers = []string{strings.Replace(acctReply, "%s", "", 1)}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	p.Ask(ctx, "watch my machines")
	p.Answer(ctx, "acctcloud.role", "new")
	accept(t, p)
	if err := a.SetModuleEnabled("acctcloud", false); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Execute(ctx, nil); err == nil || !strings.Contains(err.Error(), "turned off") {
		t.Fatalf("%v", err)
	}
	if st, _ := a.Load(); len(st.Roles) != 0 || len(st.Agents) != 0 {
		t.Fatal("something was created")
	}
}

func TestCreateRoleRefusesAModuleThatIsOffButKeepsExistingOnes(t *testing.T) {
	a, _ := acctWorld(t)
	if _, err := a.CreateRole("keep", "acctcloud", "", map[string]any{"perms": []any{"read"}}); err != nil {
		t.Fatal(err)
	}
	if err := a.SetModuleEnabled("acctcloud", false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateRole("newer", "acctcloud", "", nil); err == nil || !strings.Contains(err.Error(), "turned off") || !strings.Contains(err.Error(), "module store") {
		t.Fatalf("%v", err)
	}
	if st, _ := a.Load(); len(st.Roles) != 1 {
		t.Fatalf("the existing role must stay: %d", len(st.Roles))
	}
}

func TestDamagedModulesFileDoesNotTurnEverythingOn(t *testing.T) {
	a, _ := acctWorld(t)
	configureModule(t, a, "acctcloud", map[string]any{"accounts": []any{map[string]any{"name": "prod", "project": "prod", "via": "x"}}})
	if err := a.SetModuleEnabled("acctcloud", false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ModulesPath(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if a.ModuleEnabled("acctcloud") {
		t.Fatal("the last good copy says off")
	}
	if !strings.Contains(a.ModulesWarning(), "damaged") {
		t.Fatal("no warning")
	}
	_ = os.Remove(ModulesPath() + ".good")
	if !a.ModuleEnabled("acctcloud") { // configured: on
		t.Fatal("configured modules stay on")
	}
	if a.ModuleEnabled("flowplain") {
		t.Fatal("an unconfigured module must be off while the file is damaged")
	}
}

func TestAccountThatChangedAfterTheReviewIsNotConnected(t *testing.T) {
	for _, change := range []string{"target", "identity", "source", "gone"} {
		a, be := acctWorld(t)
		setAcct([]module.ConnectCandidate{cand("default", "dev-1", "me@example.com")}, false)
		be.answers = []string{strings.Replace(acctReply, "%s", "", 1)}
		p := newPlanner(t, a, be)
		ctx := context.Background()
		p.Ask(ctx, "watch my machines")
		turn, _ := p.Answer(ctx, "acctcloud.role", "new")
		if turn.Plan == nil || turn.Plan.Accounts[0].Target != "dev-1" {
			t.Fatalf("%+v", turn)
		}
		accept(t, p)
		c := cand("default", "dev-1", "me@example.com")
		switch change {
		case "target":
			c.Target = "prod-1"
		case "identity":
			c.Identity = "other@example.com"
		case "source":
			c.Source = "somewhere else"
		}
		if change == "gone" {
			setAcct(nil, false)
		} else {
			setAcct([]module.ConnectCandidate{c}, false)
		}
		res, err := p.Execute(ctx, nil)
		if err != nil || res.Review == nil || !strings.Contains(res.Notice, "Nothing was connected") || res.Failed != "" {
			t.Fatalf("%s: %+v %v", change, res, err)
		}
		if conns, _ := a.Connections("acctcloud"); len(conns) != 0 {
			t.Fatalf("%s: something was connected", change)
		}
		if st, _ := a.Load(); len(st.Roles) != 0 {
			t.Fatalf("%s: role created", change)
		}
	}
}

func TestAccountWithACautionIsNotOfferedFirstAndBlocksNewRoles(t *testing.T) {
	a, be := acctWorld(t)
	w := cand("vm", "vmproj", "vm@x.iam")
	w.Warning = "default access scopes: cannot create roles"
	setAcct([]module.ConnectCandidate{w, cand("c2", "other-proj", "b@x.com")}, false)
	be.answers = []string{strings.Replace(acctReply, "%s", "", 1)}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	turn, _ := p.Ask(ctx, "watch my machines")
	q := turn.Question
	if q == nil || q.ID != "acctcloud.account" || q.Options[0].Label != "other-proj" || q.Options[1].Warning == "" {
		t.Fatalf("%+v", q)
	}
	// alone, it is used, but the review says before ctrl+s that it cannot make the role
	a2, be2 := acctWorld(t)
	setAcct([]module.ConnectCandidate{w}, false)
	be2.answers = []string{strings.Replace(acctReply, "%s", "", 1)}
	p2 := newPlanner(t, a2, be2)
	p2.Ask(ctx, "watch my machines")
	turn, _ = p2.Answer(ctx, "acctcloud.role", "new")
	if turn.Plan == nil || len(turn.Plan.Errors) == 0 || !strings.Contains(turn.Plan.Errors[0], "cannot create the new role") || !strings.Contains(turn.Plan.Errors[0], "gcloud auth login") && !strings.Contains(turn.Plan.Errors[0], "cannot create roles") {
		t.Fatalf("%+v", turn.Plan)
	}
}

func TestDefaultWithNoCredentialsInSightIsNotListedAsAnAccount(t *testing.T) {
	a, _ := acctWorld(t)
	configureModule(t, a, "acctcloud", map[string]any{"accounts": []any{map[string]any{"name": "dflt", "project": "x", "via": "nothing"}}})
	as, err := a.Accounts("acctcloud")
	if err != nil || len(as) != 0 {
		t.Fatalf("%+v %v", as, err)
	}
	conns, _ := a.Connections("acctcloud")
	if len(conns) != 1 {
		t.Fatal("the connection must still resolve")
	}
}

func TestSameProjectFromTwoPlacesIsToldApart(t *testing.T) {
	a, be := acctWorld(t)
	c1, c2 := cand("c1", "acme-prod", "me@example.com"), cand("vm", "acme-prod", "vm@acme.iam")
	setAcct([]module.ConnectCandidate{c1, c2}, false)
	be.answers = []string{strings.Replace(acctReply, "%s", "", 1)}
	p := newPlanner(t, a, be)
	turn, _ := p.Ask(context.Background(), "watch my machines")
	q := turn.Question
	if q == nil || len(q.Options) != 2 || q.Options[0].Label == q.Options[1].Label || !strings.Contains(q.Options[1].Label, "vm@acme.iam") {
		t.Fatalf("%+v", q)
	}
}

func TestNoSuchAccountOnlyWhenTheHintIsNextToAWordForTheThing(t *testing.T) {
	for _, tc := range []struct {
		req, hint string
		says      bool
	}{
		{"use claude-code to check the e2e-tests VMs every 5 mins", "claude-code", false},
		{"use claude-code to check the e2e-tests VMs every 5 mins", "e2e-tests", false},
		{"watch my vm1 and gpt-4 hosts", "gpt-4", false},
		{"watch my vm1 and gpt-4 hosts", "vm1", false},
		{"monitor my VMs in us-central1-a", "us-central1-a", false},
		{"monitor VMs in prateek-devbox", "prateek-devbox", true},
		{"check the VMs in project acme-qa", "acme-qa", true},
		{"check the VMs in project acme-qa", "", false},
	} {
		a, be := acctWorld(t)
		setAcct([]module.ConnectCandidate{cand("c1", "acme-prod", "a@x.com")}, false)
		extra := ""
		if tc.hint != "" {
			extra = `,"acctcloud.use_account":"` + tc.hint + `"`
		}
		be.answers = []string{strings.Replace(acctReply, "%s", extra, 1)}
		p := newPlanner(t, a, be)
		turn, _ := p.Ask(context.Background(), tc.req)
		got := strings.Contains(turn.Message, "There is no") || strings.Contains(turn.Message, "no acctcloud")
		if got != tc.says {
			t.Fatalf("%q hint %q: says=%v want %v: %q", tc.req, tc.hint, got, tc.says, turn.Message)
		}
	}
}

func TestAccountIsLookedUpFreshAtCtrlS(t *testing.T) {
	a, be := acctWorld(t)
	setAcct([]module.ConnectCandidate{cand("default", "dev-1", "me@example.com")}, false)
	be.answers = []string{strings.Replace(acctReply, "%s", "", 1)}
	p := newPlanner(t, a, be)
	ctx := context.Background()
	p.Ask(ctx, "watch my machines")
	p.Answer(ctx, "acctcloud.role", "new")
	accept(t, p)
	acctMu.Lock()
	acctFreshSeen = false
	acctMu.Unlock()
	if _, err := p.Execute(ctx, nil); err != nil {
		t.Fatal(err)
	}
	acctMu.Lock()
	defer acctMu.Unlock()
	if !acctFreshSeen {
		t.Fatal("the account was compared with what the module remembered, not with a fresh look")
	}
}

func TestRefreshAskedWhileOneRunsIsQueued(t *testing.T) {
	a, _ := acctWorld(t)
	a.snap.mu.Lock()
	a.snap.busy = true
	a.snap.mu.Unlock()
	a.RefreshStore() // returns at once, but is remembered
	a.snap.mu.Lock()
	again := a.snap.again
	a.snap.mu.Unlock()
	if !again {
		t.Fatal("the second refresh was dropped")
	}
}
