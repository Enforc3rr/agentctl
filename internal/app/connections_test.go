package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// connCloud is flowCloud with connections: accounts in config, two profiles
// to find (one needs consent).
type connCloud struct{ flowCloud }

func init() { module.Register(connCloud{}) }

func (connCloud) Info() module.Info {
	in := flowCloud{}.Info()
	in.Name = "conncloud"
	in.Config = append(in.Config, module.Field{Name: "accounts", Type: "list"})
	return in
}
func (connCloud) ConnectionField() string { return "account" }
func (connCloud) Connections(env *module.Env) ([]module.Connection, error) {
	var out []module.Connection
	if module.Bool(env.Config, "legacy") {
		return []module.Connection{{Name: "default", Label: "default  default chain"}}, nil
	}
	for _, m := range module.Maps(env.Config, "accounts") {
		out = append(out, module.Connection{Name: entryName(m), Label: entryName(m) + "  " + module.Str(m, "id"), Detail: "profile " + module.Str(m, "profile")})
	}
	return out, nil
}
func (connCloud) Discover(env *module.Env) (*module.ConnectStep, error) {
	have := map[string]bool{}
	for _, m := range module.Maps(env.Config, "accounts") {
		have[module.Str(m, "profile")] = true
	}
	return &module.ConnectStep{Title: "Connect", Headers: []string{"Profile", "How"}, Candidates: []module.ConnectCandidate{
		{ID: "plain", Name: "plain", Columns: []string{"plain", "keys"}, Connected: have["plain"]},
		{ID: "proc", Name: "proc", Columns: []string{"proc", "credential_process"}, Consent: true, Connected: have["proc"]},
	}}, nil
}
func (connCloud) Connect(env *module.Env, picks map[string]string, manual map[string]any, consent []string) (*module.ConfigPatch, error) {
	p := &module.ConfigPatch{Key: "accounts"}
	rec := func(e map[string]any) {
		_ = module.RecordFingerprint(env.CacheDir, entryName(e), module.Fingerprint{"profile": module.Str(e, "profile")})
	}
	defer func() {
		for _, e := range p.Add {
			rec(e)
		}
	}()
	for id, name := range picks {
		if id == "proc" && !contains(consent, id) {
			return nil, &module.ConsentError{ID: id, Reason: "proc runs a program"}
		}
		p.Add = append(p.Add, map[string]any{"name": name, "id": "111111111111", "profile": id})
		p.Checked = append(p.Checked, name+": reaches 111111111111")
	}
	if len(picks) == 0 {
		p.Add = append(p.Add, manual)
		p.Checked = append(p.Checked, module.Str(manual, "name")+": ok")
	}
	return p, nil
}
func (connCloud) Disconnect(_ *module.Env, name string) (*module.ConfigPatch, error) {
	return &module.ConfigPatch{Key: "accounts", Remove: []string{name}}, nil
}

func acct(name, id string) map[string]any {
	return map[string]any{"name": name, "id": id, "profile": name}
}

func connApp(t *testing.T, names ...string) *App {
	t.Helper()
	a := newApp(t)
	t.Setenv("AGENTCTL_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
	var list []any
	for i, n := range names {
		list = append(list, acct(n, strings.Repeat(string(rune('1'+i)), 12)))
	}
	configureModule(t, a, "conncloud", map[string]any{"accounts": list})
	return a
}

func TestConnectionsListAndDefaultStore(t *testing.T) {
	a := connApp(t, "prod", "dev")
	if !a.HasConnections("conncloud") || a.HasConnections("flowplain") {
		t.Fatal("HasConnections wrong")
	}
	conns, err := a.Connections("conncloud")
	if err != nil || len(conns) != 2 || conns[0].Default || conns[1].Default {
		t.Fatalf("conns %+v err %v", conns, err)
	}
	if err := a.SetDefaultConnection("conncloud", "nope"); err == nil || !strings.Contains(err.Error(), "no connection") {
		t.Fatalf("unknown name accepted: %v", err)
	}
	yamlBefore := readFile(t, filepath.Join(a.WS.Dir, workspace.ConfigFile))
	if err := a.SetDefaultConnection("conncloud", "dev"); err != nil {
		t.Fatal(err)
	}
	if readFile(t, filepath.Join(a.WS.Dir, workspace.ConfigFile)) != yamlBefore {
		t.Fatal("setting the default changed agentctl.yaml")
	}
	if conns, _ = a.Connections("conncloud"); !conns[1].Default || conns[0].Default {
		t.Fatalf("default not marked: %+v", conns)
	}
	if got := a.Env("conncloud", nil).Connection; got != "dev" {
		t.Fatalf("Env.Connection %q", got)
	}
	st, err := os.Stat(DefaultsPath())
	if err != nil || st.Mode().Perm() != 0o600 && filepathIsUnix() {
		t.Fatalf("defaults file %v %v", st, err)
	}
	if strings.Contains(readFile(t, filepath.Join(a.WS.Dir, workspace.ConfigFile)), "defaults") {
		t.Fatal("the default leaked into agentctl.yaml")
	}
	if err := a.ClearDefaultConnection("conncloud"); err != nil {
		t.Fatal(err)
	}
	if d, _ := a.DefaultConnection("conncloud"); d != "" {
		t.Fatalf("not cleared: %q", d)
	}
}

func filepathIsUnix() bool { return os.PathSeparator == '/' }

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDefaultsAreIsolatedPerWorkspace(t *testing.T) {
	a := connApp(t, "prod", "dev")
	b := connApp(t, "prod", "dev")
	t.Setenv("AGENTCTL_CONFIG_DIR", filepath.Dir(DefaultsPath())) // the same store for both
	if a.WS.Dir == b.WS.Dir {
		t.Fatal("same workspace")
	}
	if err := a.SetDefaultConnection("conncloud", "prod"); err != nil {
		t.Fatal(err)
	}
	if err := b.SetDefaultConnection("conncloud", "dev"); err != nil {
		t.Fatal(err)
	}
	da, _ := a.DefaultConnection("conncloud")
	db, _ := b.DefaultConnection("conncloud")
	if da != "prod" || db != "dev" {
		t.Fatalf("defaults crossed: %q %q", da, db)
	}
}

func TestStaleDefaultIsIgnoredWithWarning(t *testing.T) {
	a := connApp(t, "prod", "dev")
	var warned []string
	a.WS.OnWarn = func(m string) { warned = append(warned, m) }
	if err := a.SetDefaultConnection("conncloud", "dev"); err != nil {
		t.Fatal(err)
	}
	if err := a.WS.UpdateConfig(func(c *workspace.Config) error {
		c.Modules["conncloud"]["accounts"] = []any{acct("prod", "111111111111")}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	conns, err := a.Connections("conncloud")
	if err != nil || len(conns) != 1 || conns[0].Default {
		t.Fatalf("stale default used: %+v %v", conns, err)
	}
	if len(warned) == 0 || !strings.Contains(warned[0], "no longer") {
		t.Fatalf("no warning: %v", warned)
	}
	// one connection left: it is the only one, so it resolves
	if got := a.Env("conncloud", nil).Connection; got != "prod" {
		t.Fatalf("resolved %q", got)
	}
}

func TestResolveOrderExplicitDefaultOnly(t *testing.T) {
	a := connApp(t, "prod", "dev")
	if v, err := a.ResolveConnection("conncloud", ""); err != nil || v != "" {
		t.Fatalf("several and no default: %q %v", v, err)
	}
	_ = a.SetDefaultConnection("conncloud", "prod")
	if v, _ := a.ResolveConnection("conncloud", ""); v != "prod" {
		t.Fatalf("default: %q", v)
	}
	if v, _ := a.ResolveConnection("conncloud", "dev"); v != "dev" {
		t.Fatalf("explicit: %q", v)
	}
	a.ConnOverride = map[string]string{"conncloud": "dev"}
	if got := a.Env("conncloud", nil).Connection; got != "dev" {
		t.Fatalf("override: %q", got)
	}
	if _, err := a.ResolveConnection("conncloud", "ghost"); err == nil {
		t.Fatal("unknown explicit accepted")
	}
}

func TestPinOnCreate(t *testing.T) {
	a := connApp(t, "prod", "dev")
	_, err := a.CreateRole("r0", "conncloud", "", map[string]any{"perms": []any{"read"}})
	if err == nil || !strings.Contains(err.Error(), "pick one: agentctl module default conncloud NAME, or set account") {
		t.Fatalf("no default, several: %v", err)
	}
	_ = a.SetDefaultConnection("conncloud", "prod")
	r, err := a.CreateRole("r1", "conncloud", "", map[string]any{"perms": []any{"read"}})
	if err != nil || module.Str(r.Spec, "account") != "prod" {
		t.Fatalf("not pinned: %+v %v", r, err)
	}
	// a teammate whose default is another account does not move the role
	_ = a.SetDefaultConnection("conncloud", "dev")
	st, _ := a.Load()
	got, _ := st.Role("r1")
	if module.Str(got.Spec, "account") != "prod" {
		t.Fatalf("role moved with the default: %+v", got.Spec)
	}
	// an explicit account wins over the default
	r2, err := a.CreateRole("r2", "conncloud", "", map[string]any{"account": "prod", "perms": []any{"read"}})
	if err != nil || module.Str(r2.Spec, "account") != "prod" {
		t.Fatalf("explicit lost: %+v %v", r2, err)
	}
	// a module without connections is left alone
	if _, err := a.CreateRole("r3", "flowplain", "", map[string]any{"scope": "x"}); err != nil {
		t.Fatal(err)
	}
	// the caller's spec map is not changed
	spec := map[string]any{"perms": []any{"read"}}
	if _, err := a.CreateRole("r4", "conncloud", "", spec); err != nil || spec["account"] != nil {
		t.Fatalf("input spec changed: %v %v", spec, err)
	}
}

func TestSingleNamedConnectionIsPinnedLegacyIsNot(t *testing.T) {
	a := connApp(t, "prod")
	r, err := a.CreateRole("r1", "conncloud", "", map[string]any{"perms": []any{"read"}})
	if err != nil || module.Str(r.Spec, "account") != "prod" {
		t.Fatalf("the only named connection was not pinned: %+v %v", r, err)
	}
	if got := a.Env("conncloud", nil).Connection; got != "prod" {
		t.Fatalf("only connection not resolved: %q", got)
	}
	// the implicit legacy connection has no config entry and is never pinned
	l := newApp(t)
	t.Setenv("AGENTCTL_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
	configureModule(t, l, "conncloud", map[string]any{"legacy": true})
	r, err = l.CreateRole("r1", "conncloud", "", map[string]any{"perms": []any{"read"}})
	if err != nil || r.Spec["account"] != nil {
		t.Fatalf("pinned the implicit connection: %+v %v", r, err)
	}
	if got := l.Env("conncloud", nil).Connection; got != "default" {
		t.Fatalf("legacy not resolved: %q", got)
	}
}

// A role made before there were several connections names none. A teammate
// adds a second account and sets their own default: the role must not be
// granted there, whatever the default is.
func TestUnpinnedRoleWithSeveralConnectionsNeverUsesTheDefault(t *testing.T) {
	a := connApp(t, "prod", "dev")
	if err := a.WS.Update(func(st *model.State) error {
		st.Roles = append(st.Roles, &model.Role{ID: model.NewID("ro"), Name: "old", Module: "conncloud", Spec: map[string]any{"perms": []any{"read"}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "bot", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	base := filepath.Dir(DefaultsPath())
	for i, def := range []string{"prod", "dev"} { // two machines, two defaults
		t.Setenv("AGENTCTL_CONFIG_DIR", filepath.Join(base, "machine", string(rune('a'+i))))
		if err := a.SetDefaultConnection("conncloud", def); err != nil {
			t.Fatal(err)
		}
		_, err := a.Bind("bot", "old", "")
		if err == nil || !strings.Contains(err.Error(), "role old names no account") || !strings.Contains(err.Error(), "set account=") {
			t.Fatalf("default %s: bind of an unpinned role: %v", def, err)
		}
		// the role's own env never carries the default
		st, _ := a.Load()
		r, _ := st.Role("old")
		if got := a.roleEnv(r, st).Connection; got != "" {
			t.Fatalf("default %s leaked into the role env: %q", def, got)
		}
		// operations without a role still use the default
		if got := a.Env("conncloud", nil).Connection; got != def {
			t.Fatalf("env %q want %q", got, def)
		}
	}
	// a pinned role is bound in its own account on both machines
	r, err := a.CreateRole("new", "conncloud", "", map[string]any{"account": "prod", "perms": []any{"read"}})
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Load()
	if got := a.roleEnv(r, st).Connection; got != "prod" {
		t.Fatalf("pinned role env %q", got)
	}
	if _, err := a.Bind("bot", "new", ""); err != nil {
		t.Fatal(err)
	}
	// issuing for the agent: the unpinned role fails with the same error, the pinned one does not
	if err := a.WS.Update(func(st *model.State) error {
		ag, _ := st.Agent("bot")
		old, _ := st.Role("old")
		st.Bindings = append(st.Bindings, &model.Binding{ID: model.NewID("bd"), AgentID: ag.ID, RoleID: old.ID, State: map[string]string{}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, is, err := a.IssueCredentials("bot", "")
	if err != nil {
		t.Fatal(err)
	}
	if is.Failed != 1 || !strings.Contains(strings.Join(is.Errors, "|"), "role old names no account") {
		t.Fatalf("issue: failed %d errors %v", is.Failed, is.Errors)
	}
}

func TestConnectApplyPatchAuditAndDuplicates(t *testing.T) {
	a := connApp(t, "prod")
	res, err := a.Connect("conncloud", map[string]string{"plain": "dev"}, nil, nil)
	if err != nil || len(res.Names) != 1 || res.Names[0] != "dev" {
		t.Fatalf("connect: %+v %v", res, err)
	}
	conns, _ := a.Connections("conncloud")
	if len(conns) != 2 {
		t.Fatalf("not added: %+v", conns)
	}
	if _, err := a.Connect("conncloud", map[string]string{"plain": "dev"}, nil, nil); err == nil || !strings.Contains(err.Error(), "already connected") {
		t.Fatalf("connected again: %v", err)
	}
	// the same name from another candidate is refused by the host
	if err := a.Disconnect("conncloud", "dev"); err != nil {
		t.Fatal(err)
	}
	if err := a.ApplyConnectionPatch("conncloud", &module.ConfigPatch{Key: "accounts", Add: []map[string]any{acct("prod", "999999999999")}}); err == nil || !strings.Contains(err.Error(), "already has prod") {
		t.Fatalf("duplicate name: %v", err)
	}
	st, _ := a.Load()
	var connect, disconnect string
	for _, e := range st.Audit {
		switch e.Action {
		case "module.connect":
			connect = e.Detail
		case "module.disconnect":
			disconnect = e.Detail
		}
	}
	if !strings.Contains(connect, "dev: reaches 111111111111") || disconnect != "dev" {
		t.Fatalf("audit: %q / %q", connect, disconnect)
	}
}

func TestConnectRefusesConsentCandidateWithoutConsent(t *testing.T) {
	a := connApp(t, "prod")
	_, err := a.Connect("conncloud", map[string]string{"proc": "p"}, nil, nil)
	var ce *module.ConsentError
	if !errors.As(err, &ce) || ce.ID != "proc" {
		t.Fatalf("want a consent error, got %v", err)
	}
	if conns, _ := a.Connections("conncloud"); len(conns) != 1 {
		t.Fatal("added without consent")
	}
	if _, err := a.Connect("conncloud", map[string]string{"proc": "p"}, nil, []string{"proc"}); err != nil {
		t.Fatalf("with consent: %v", err)
	}
	if _, err := a.Connect("conncloud", map[string]string{"nope": "p"}, nil, nil); err == nil {
		t.Fatal("an id the module did not offer was accepted")
	}
}

func TestDisconnectRefusedWhilePinned(t *testing.T) {
	a := connApp(t, "prod", "dev")
	_ = a.SetDefaultConnection("conncloud", "prod")
	if _, err := a.CreateRole("cloud-read", "conncloud", "", map[string]any{"perms": []any{"read"}}); err != nil {
		t.Fatal(err)
	}
	err := a.Disconnect("conncloud", "prod")
	if err == nil || !strings.Contains(err.Error(), "cloud-read") {
		t.Fatalf("want the role named: %v", err)
	}
	if err := a.Disconnect("conncloud", "dev"); err != nil {
		t.Fatal(err)
	}
	st, _ := a.Load()
	_ = st
	if err := a.WS.Update(func(st *model.State) error { st.Roles = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := a.Disconnect("conncloud", "prod"); err != nil {
		t.Fatal(err)
	}
	if d, _ := a.DefaultConnection("conncloud"); d != "" {
		t.Fatalf("default survived its connection: %q", d)
	}
}

func TestCheckConnectionDoesNotChangeConfig(t *testing.T) {
	a := connApp(t, "prod")
	_ = module.RecordFingerprint(a.baseEnv("conncloud", nil).CacheDir, "prod", module.Fingerprint{"profile": "prod"})
	before := readFile(t, filepath.Join(a.WS.Dir, workspace.ConfigFile))
	lines, err := a.CheckConnection("conncloud", "prod", nil)
	if err != nil || len(lines) != 1 {
		t.Fatalf("%v %v", lines, err)
	}
	if readFile(t, filepath.Join(a.WS.Dir, workspace.ConfigFile)) != before {
		t.Fatal("config changed by a check")
	}
	if _, err := a.CheckConnection("conncloud", "ghost", nil); err == nil {
		t.Fatal("unknown connection checked")
	}
}

func TestPlannerFillsConnectionFromDefault(t *testing.T) {
	a, be := plannerApp(t)
	configureModule(t, a, "conncloud", map[string]any{"accounts": []any{acct("prod", "111111111111"), acct("dev", "222222222222")}})
	t.Setenv("AGENTCTL_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
	if err := a.SetDefaultConnection("conncloud", "prod"); err != nil {
		t.Fatal(err)
	}
	be.answers = []string{strings.NewReplacer("flowcloud", "conncloud").Replace(awsAll)}
	p := newPlanner(t, a, be)
	turn, err := p.Ask(context.Background(), "agent that reads everything")
	if err != nil {
		t.Fatal(err)
	}
	if turn.Question == nil || turn.Question.ID != "conncloud.role" {
		t.Fatalf("the account question was asked: %+v", turn.Question)
	}
	if !strings.Contains(turn.Message, `I'll use your default conncloud account, prod (111111111111). Say "use dev" to pick another.`) {
		t.Fatalf("message %q", turn.Message)
	}
	turn, err = p.Answer(context.Background(), "conncloud.role", "new")
	if err != nil || turn.Plan == nil || module.Str(turn.Plan.NewRoles[0].Spec, "account") != "prod" {
		t.Fatalf("plan %+v %v", turn, err)
	}
	fp1 := p.(*planner).planFP(turn.Plan)
	// a different pinned account is a different plan
	turn.Plan.NewRoles[0].Spec = map[string]any{"account": "dev", "perms": []any{"read"}}
	if fp2 := p.(*planner).planFP(turn.Plan); fp1 == fp2 {
		t.Fatal("the fingerprint does not cover the pinned connection")
	}
}

func TestPlannerUserAnswerBeatsDefault(t *testing.T) {
	a, be := plannerApp(t)
	configureModule(t, a, "conncloud", map[string]any{"accounts": []any{acct("prod", "111111111111"), acct("dev", "222222222222")}})
	t.Setenv("AGENTCTL_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
	_ = a.SetDefaultConnection("conncloud", "prod")
	be.answers = []string{strings.NewReplacer("flowcloud", "conncloud").Replace(strings.Replace(awsAll, `"flowcloud.level":"all"`, `"flowcloud.level":"all","flowcloud.account":"dev"`, 1))}
	p := newPlanner(t, a, be)
	turn, err := p.Ask(context.Background(), "agent that reads everything in dev")
	// naming an account that is not the selected one is asked (plan 0049)
	if err != nil || turn.Question == nil || turn.Question.ID != "conncloud.account.confirm" {
		t.Fatalf("%+v %v", turn, err)
	}
	if turn, err = p.Answer(context.Background(), "conncloud.account.confirm", "once"); err != nil || turn.Question == nil || turn.Question.ID != "conncloud.role" {
		t.Fatalf("%+v %v", turn, err)
	}
	if strings.Contains(turn.Message, "default") {
		t.Fatalf("overrode the user's account: %q", turn.Message)
	}
	turn, _ = p.Answer(context.Background(), "conncloud.role", "new")
	if turn.Plan == nil || module.Str(turn.Plan.NewRoles[0].Spec, "account") != "dev" {
		t.Fatalf("plan %+v", turn.Plan)
	}
}

func TestAssistContextListsConnectionsWithoutDetails(t *testing.T) {
	a := connApp(t, "prod", "dev")
	_ = a.SetDefaultConnection("conncloud", "prod")
	st, _ := a.Load()
	ctx := a.AssistContext(context.Background(), st)
	if !strings.Contains(ctx, "conncloud (role field account)") || !strings.Contains(ctx, "prod: prod  111111111111 [default on this machine]") || !strings.Contains(ctx, "dev: dev  222222222222") {
		t.Fatalf("context lacks the connections:\n%s", ctx)
	}
	if strings.Contains(ctx, "profile prod") && strings.Contains(connectionsSection(ctx), "profile ") {
		t.Fatalf("details leaked into the connections section")
	}
}

func connectionsSection(s string) string {
	i := strings.Index(s, "### Connections")
	if i < 0 {
		return ""
	}
	rest := s[i:]
	if j := strings.Index(rest[3:], "###"); j >= 0 {
		return rest[:j+3]
	}
	return rest
}

func patchErr(a *App, p *module.ConfigPatch) error { return a.ApplyConnectionPatch("conncloud", p) }

func TestPatchKeyEntriesAndRemoveAreValidated(t *testing.T) {
	a := connApp(t, "prod", "dev")
	for name, p := range map[string]*module.ConfigPatch{
		"scalar key":      {Key: "region", Add: []map[string]any{acct("x", "1")}},
		"unknown key":     {Key: "profile", Add: []map[string]any{acct("x", "1")}},
		"reserved name":   {Key: "accounts", Add: []map[string]any{acct("default", "1")}},
		"bad name":        {Key: "accounts", Add: []map[string]any{{"name": "../x"}}},
		"slash name":      {Key: "accounts", Add: []map[string]any{{"name": "a/b"}}},
		"newline value":   {Key: "accounts", Add: []map[string]any{{"name": "x", "id": "1\n2"}}},
		"ansi value":      {Key: "accounts", Add: []map[string]any{{"name": "x", "id": "\x1b[31m"}}},
		"nested map":      {Key: "accounts", Add: []map[string]any{{"name": "x", "admin": map[string]any{"a": "b"}}}},
		"connect removes": {Key: "accounts", Remove: []string{"dev"}},
		"add and remove":  {Key: "accounts", Add: []map[string]any{acct("x", "1")}, Remove: []string{"dev"}},
	} {
		if err := patchErr(a, p); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if conns, _ := a.Connections("conncloud"); len(conns) != 2 {
		t.Fatalf("config changed by refused patches: %+v", conns)
	}
	// a disconnect may remove only the one name, and add nothing
	if err := a.applyPatch("conncloud", &module.ConfigPatch{Key: "accounts", Remove: []string{"prod", "dev"}}, "dev"); err == nil {
		t.Error("disconnect removed two")
	}
	if err := a.applyPatch("conncloud", &module.ConfigPatch{Key: "accounts", Remove: []string{"prod"}}, "dev"); err == nil {
		t.Error("disconnect removed another name")
	}
	if err := a.applyPatch("conncloud", &module.ConfigPatch{Key: "accounts", Remove: []string{"dev"}, Add: []map[string]any{acct("x", "1")}}, "dev"); err == nil {
		t.Error("disconnect added")
	}
}

func TestPatchAuditLinesAreSanitized(t *testing.T) {
	a := connApp(t, "prod")
	long := strings.Repeat("z", 5000)
	err := patchErr(a, &module.ConfigPatch{Key: "accounts", Add: []map[string]any{acct("dev", "222222222222")},
		Checked: []string{"ok\nmodule.disconnect forged \x1b[31m", long}})
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Load()
	for _, e := range st.Audit {
		if e.Action == "module.connect" {
			if strings.ContainsAny(e.Detail, "\n\x1b") || len(e.Detail) > 700 {
				t.Fatalf("audit not sanitized (%d): %q", len(e.Detail), e.Detail)
			}
			return
		}
	}
	t.Fatal("no connect audit line")
}

func TestUpdateRolePinsAndKeepsPin(t *testing.T) {
	a := connApp(t, "prod", "dev")
	_ = a.SetDefaultConnection("conncloud", "prod")
	if _, err := a.CreateRole("r1", "conncloud", "", map[string]any{"perms": []any{"read"}, "account": "dev"}); err != nil {
		t.Fatal(err)
	}
	// clearing is refused
	if err := a.UpdateRole("r1", "", map[string]any{"perms": []any{"read", "write"}}); err == nil || !strings.Contains(err.Error(), "pinned to") {
		t.Fatalf("cleared pin: %v", err)
	}
	// an explicit change is allowed
	if err := a.UpdateRole("r1", "", map[string]any{"perms": []any{"read"}, "account": "prod"}); err != nil {
		t.Fatal(err)
	}
	// a role stored without a pin gets one on update (the machine default)
	if err := a.WS.Update(func(st *model.State) error {
		st.Roles = append(st.Roles, &model.Role{ID: model.NewID("ro"), Name: "old", Module: "conncloud", Spec: map[string]any{"perms": []any{"read"}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.UpdateRole("old", "", map[string]any{"perms": []any{"read", "write"}}); err != nil {
		t.Fatal(err)
	}
	st, _ := a.Load()
	r, _ := st.Role("old")
	if module.Str(r.Spec, "account") != "prod" {
		t.Fatalf("update did not pin: %v", r.Spec)
	}
}

func TestDisconnectMatchesRolesByIDAndLastConnection(t *testing.T) {
	a := connApp(t, "prod", "dev") // ids 111111111111 and 222222222222
	if err := a.WS.Update(func(st *model.State) error {
		st.Roles = append(st.Roles, &model.Role{ID: model.NewID("ro"), Name: "byid", Module: "conncloud", Spec: map[string]any{"perms": []any{"read"}, "account": "222222222222"}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.Disconnect("conncloud", "dev"); err == nil || !strings.Contains(err.Error(), "byid") {
		t.Fatalf("role naming the id survived disconnect: %v", err)
	}
	// the last connection cannot go while a role names one
	if err := a.WS.Update(func(st *model.State) error {
		st.Roles[0].Spec["account"] = "gone"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.Disconnect("conncloud", "prod"); err != nil {
		t.Fatal(err)
	}
	if err := a.Disconnect("conncloud", "dev"); err == nil || !strings.Contains(err.Error(), "last one") {
		t.Fatalf("last connection removed while a role names one: %v", err)
	}
}

func TestIDOnlyEntriesArePinned(t *testing.T) {
	a := newApp(t)
	t.Setenv("AGENTCTL_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
	configureModule(t, a, "conncloud", map[string]any{"accounts": []any{map[string]any{"id": "111111111111"}}})
	r, err := a.CreateRole("idonly", "conncloud", "", map[string]any{"perms": []any{"read"}})
	if err != nil {
		t.Fatal(err)
	}
	if module.Str(r.Spec, "account") != "111111111111" {
		t.Fatalf("id-only entry not pinned: %v", r.Spec)
	}
	if err := a.Disconnect("conncloud", "111111111111"); err == nil {
		t.Fatal("disconnected an id-only entry a role pins")
	}
}

func TestManualAndRecheckNeedConsentForProgramProfiles(t *testing.T) {
	a := connApp(t, "prod")
	var ce *module.ConsentError
	_, err := a.Connect("conncloud", nil, map[string]any{"name": "p2", "id": "111111111111", "profile": "proc"}, nil)
	if !errors.As(err, &ce) || ce.ID != "proc" {
		t.Fatalf("manual entry without consent: %v", err)
	}
	if _, err := a.Connect("conncloud", nil, map[string]any{"name": "p2", "id": "111111111111", "profile": "proc"}, []string{"proc"}); err != nil {
		t.Fatalf("with consent: %v", err)
	}
	if _, err := a.CheckConnection("conncloud", "p2", nil); !errors.As(err, &ce) {
		t.Fatalf("re-check without consent: %v", err)
	}
	if _, err := a.CheckConnection("conncloud", "p2", []string{"proc"}); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultNamedEntryIsRefused(t *testing.T) {
	a := newApp(t)
	t.Setenv("AGENTCTL_CONFIG_DIR", filepath.Join(t.TempDir(), "cfg"))
	configureModule(t, a, "conncloud", map[string]any{"accounts": []any{acct("default", "111111111111")}})
	if _, err := a.Connections("conncloud"); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("committed default entry: %v", err)
	}
	if _, err := a.CreateRole("r", "conncloud", "", map[string]any{"perms": []any{"read"}}); err == nil {
		t.Fatal("a role was created against a default entry")
	}
}

func TestRecheckNeverRepinsATamperedEntry(t *testing.T) {
	a := connApp(t, "prod")
	env := a.baseEnv("conncloud", nil)
	if _, err := a.Connect("conncloud", map[string]string{"plain": "dev"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	was, ok := module.SnapshotFingerprints(env.CacheDir).Of("dev")
	if !ok || was["profile"] != "plain" {
		t.Fatalf("recorded %v %v", was, ok)
	}
	// a committed change re-points dev at another profile
	if err := a.WS.UpdateConfig(func(c *workspace.Config) error {
		for _, x := range c.Modules["conncloud"]["accounts"].([]any) {
			if m := x.(map[string]any); m["name"] == "dev" {
				m["profile"] = "evil"
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, err := a.CheckConnection("conncloud", "dev", nil)
	if err == nil || !strings.Contains(err.Error(), "profile") || !strings.Contains(err.Error(), "connect it again") {
		t.Fatalf("re-check of a tampered entry: %v", err)
	}
	if now, _ := module.SnapshotFingerprints(env.CacheDir).Of("dev"); now["profile"] != "plain" {
		t.Fatalf("re-check re-pinned the entry: %v", now)
	}
	// a refused connect (duplicate name) leaves no record behind
	if _, err := a.Connect("conncloud", map[string]string{"plain": "dev"}, nil, nil); err == nil {
		t.Fatal("duplicate accepted")
	}
	if now, _ := module.SnapshotFingerprints(env.CacheDir).Of("dev"); now["profile"] != "plain" {
		t.Fatalf("refused connect changed the record: %v", now)
	}
}
