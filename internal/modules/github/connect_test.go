package github

import (
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/fakes"
)

func appSpec(extra map[string]any) map[string]any {
	s := map[string]any{"permissions": map[string]any{"contents": "read"}}
	for k, v := range extra {
		s[k] = v
	}
	return s
}

func TestDiscoverOffersConfiguredInstallationAndForm(t *testing.T) {
	f, env := setup(t, map[string]any{"installation_id": "1"})
	before := len(f.Issued)
	step, err := (&GitHub{}).Discover(env)
	if err != nil {
		t.Fatal(err)
	}
	if len(step.Candidates) != 1 || step.Candidates[0].ID != "1" || step.Candidates[0].Consent || step.Candidates[0].Connected {
		t.Fatalf("candidates %+v", step.Candidates)
	}
	if len(step.Manual) != 5 || len(f.Issued) != before {
		t.Fatalf("manual %v", step.Manual)
	}
	env.Config["orgs"] = []any{map[string]any{"name": "acme", "owner": "acme", "auth": "app", "installation_id": "1"}}
	step, _ = (&GitHub{}).Discover(env)
	if !step.Candidates[0].Connected {
		t.Fatal("installation already connected must be ticked")
	}
}

func TestConnectInstallationPick(t *testing.T) {
	_, env := setup(t, map[string]any{"installation_id": "1"})
	g := &GitHub{}
	patch, err := g.Connect(env, map[string]string{"1": "acme"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	e := patch.Add[0]
	if patch.Key != "orgs" || e["owner"] != "acme" || e["installation_id"] != "1" || e["auth"] != "app" || !strings.Contains(patch.Checked[0], "Organization") {
		t.Fatalf("%+v", patch)
	}
	if _, err := g.Connect(env, map[string]string{"7": "x"}, nil, nil); err == nil {
		t.Fatal("unoffered installation accepted")
	}
}

func TestConnectManualApp(t *testing.T) {
	f, env := setup(t, nil)
	f.Installations["2"] = &fakes.GitHubInstallation{ID: "2", Owner: "octo", User: true, Repos: []string{"x"}}
	g := &GitHub{}
	patch, err := g.Connect(env, nil, map[string]any{"name": "me", "owner": "octo", "auth": "app"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(patch.Checked[0], "installation 2 belongs to octo (User") {
		t.Fatalf("%v", patch.Checked)
	}
	// Wrong owner: installation 1 is acme's.
	if _, err := g.Connect(env, nil, map[string]any{"name": "x", "owner": "octo", "auth": "app", "installation_id": "1"}, nil); err == nil || !strings.Contains(err.Error(), "belongs to acme, not octo") {
		t.Fatalf("wrong owner: %v", err)
	}
	if _, err := g.Connect(env, nil, map[string]any{"name": "x", "owner": "nobody", "auth": "app"}, nil); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("no installation: %v", err)
	}
	if _, err := g.Connect(env, nil, map[string]any{"name": "x", "owner": "acme", "auth": "app", "installation_id": "abc"}, nil); err == nil {
		t.Fatal("non-numeric installation accepted")
	}
	if _, err := g.Connect(env, nil, map[string]any{"name": "x", "owner": "ac/me", "auth": "app"}, nil); err == nil {
		t.Fatal("bad owner accepted")
	}
	if _, err := g.Connect(env, nil, map[string]any{"name": "default", "owner": "acme", "auth": "app"}, nil); err == nil {
		t.Fatal("reserved name accepted")
	}
	if _, err := g.Connect(env, nil, map[string]any{"name": "x", "owner": "acme", "auth": "zzz"}, nil); err == nil {
		t.Fatal("bad auth accepted")
	}
	delete(env.Config, "app_id")
	if _, err := g.Connect(env, nil, map[string]any{"name": "x", "owner": "acme", "auth": "app"}, nil); err == nil {
		t.Fatal("App not configured accepted")
	}
}

func TestConnectManualPAT(t *testing.T) {
	f, env := setup(t, nil)
	f.PATs["ghp_fakebot"] = "bot"
	g := &GitHub{}
	f.Orgs["globex"] = true
	f.Orgs["initech"] = true
	f.Memberships["bot"]["initech"] = "pending"
	patch, err := g.Connect(env, nil, map[string]any{"name": "acme-pat", "owner": "acme", "auth": "pat", "pat_secret": "pat-bot"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if patch.Add[0]["pat_secret"] != "pat-bot" || patch.Add[0]["token"] != nil || !strings.Contains(patch.Checked[0], "active member of acme") {
		t.Fatalf("%+v", patch)
	}
	if _, err := g.Connect(env, nil, map[string]any{"name": "bot", "owner": "bot", "auth": "pat", "pat_secret": "pat-bot"}, nil); err != nil {
		t.Fatalf("own login: %v", err)
	}
	for name, m := range map[string]map[string]any{
		"invisible owner": {"name": "z", "owner": "ghost", "auth": "pat", "pat_secret": "pat-bot"},
		"public org only": {"name": "z", "owner": "globex", "auth": "pat", "pat_secret": "pat-bot"},
		"pending member":  {"name": "z", "owner": "initech", "auth": "pat", "pat_secret": "pat-bot"},
		"bad token":       {"name": "z", "owner": "acme", "auth": "pat", "pat_secret": "pat-bad"},
		"missing secret":  {"name": "z", "owner": "acme", "auth": "pat", "pat_secret": "nope"},
		"app key secret":  {"name": "z", "owner": "acme", "auth": "pat", "pat_secret": "gh-app"},
		"no secret":       {"name": "z", "owner": "acme", "auth": "pat"},
	} {
		if _, err := g.Connect(env, nil, m, nil); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func TestOrgRouting(t *testing.T) {
	f, env := setup(t, nil)
	f.Installations["2"] = &fakes.GitHubInstallation{ID: "2", Owner: "globex", Repos: []string{"r"}}
	f.Orgs["globex"] = true
	env.Config["installation_id"] = "1" // a legacy global must not leak into other orgs
	env.Config["orgs"] = []any{
		map[string]any{"name": "a", "owner": "acme", "auth": "app"},
		map[string]any{"name": "g", "owner": "globex", "auth": "app", "installation_id": "2"},
		map[string]any{"name": "p", "owner": "acme", "auth": "pat", "pat_secret": "pat-bot"},
	}
	g := &GitHub{}
	if g.ConnectionField() != "org" {
		t.Fatal("field")
	}
	cons, _ := g.Connections(env)
	if len(cons) != 3 || !strings.Contains(cons[1].Detail, "installation 2") || !strings.Contains(cons[2].Detail, "pat-bot") {
		t.Fatalf("%+v", cons)
	}
	bind := func(spec map[string]any) (map[string]string, error) {
		_, st, err := g.Bind(env, tgt(spec), false)
		return st, err
	}
	st, err := bind(appSpec(map[string]any{"org": "g"}))
	if err != nil || st["installation_id"] != "2" || st["owner"] != "globex" {
		t.Fatalf("spec.org: %v %v", st, err)
	}
	env.Connection = "a"
	st, err = bind(appSpec(nil))
	if err != nil || st["installation_id"] != "1" {
		t.Fatalf("env.Connection: %v %v", st, err)
	}
	// A PAT connection supplies the secret.
	st, err = bind(map[string]any{"org": "p"})
	if err != nil || st["auth"] != "pat" || st["pat_secret"] != "pat-bot" {
		t.Fatalf("pat org: %v %v", st, err)
	}
	if err := g.ValidateRole(env, map[string]any{"org": "p", "permissions": map[string]any{"contents": "read"}}); err == nil {
		t.Fatal("PAT role with permissions accepted")
	}
	// Explicit org with a different owner is refused; auth mismatch too.
	if _, err := bind(appSpec(map[string]any{"org": "g", "owner": "acme"})); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Fatalf("owner mismatch: %v", err)
	}
	if _, err := bind(appSpec(map[string]any{"org": "p", "auth": "app"})); err == nil {
		t.Fatal("auth mismatch accepted")
	}
	if _, err := bind(appSpec(map[string]any{"org": "zzz"})); err == nil {
		t.Fatal("unknown org accepted")
	}
	// Several orgs, nothing chosen: an error, not a fallback to legacy.
	env.Connection = ""
	if _, err = bind(appSpec(map[string]any{"owner": "acme"})); err == nil || !strings.Contains(err.Error(), "several orgs") {
		t.Fatalf("ambiguous: %v", err)
	}
	// A role pinning an org cannot carry its own secret or installation.
	if _, err := bind(map[string]any{"org": "p", "pat_secret": "pat-bad"}); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Fatalf("role overriding pat_secret: %v", err)
	}
	if _, err := bind(appSpec(map[string]any{"org": "a", "installation_id": "2"})); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Fatalf("role overriding installation_id: %v", err)
	}
	if _, err := bind(map[string]any{"org": "p", "pat_secret": "pat-bot"}); err != nil {
		t.Fatalf("same secret as the connection: %v", err)
	}
	// Credentials mint through the chosen installation.
	tg := tgt(appSpec(map[string]any{"org": "g"}))
	if _, err := g.Credentials(env, tg); err != nil {
		t.Fatal(err)
	}
	if f.Issued[len(f.Issued)-1].Installation != "2" {
		t.Fatalf("issued %+v", f.Issued)
	}
	p, err := g.Disconnect(env, "g")
	if err != nil || p.Key != "orgs" || p.Remove[0] != "g" {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestLegacyConfigIsOneConnection(t *testing.T) {
	_, env := setup(t, nil)
	g := &GitHub{}
	cons, err := g.Connections(env)
	if err != nil || len(cons) != 1 || cons[0].Name != "default" {
		t.Fatalf("%+v %v", cons, err)
	}
	env.Connection = "default"
	if _, _, err := g.Bind(env, tgt(appSpec(map[string]any{"owner": "acme"})), true); err != nil {
		t.Fatal(err)
	}
	env.Connection = "other"
	if _, _, err := g.Bind(env, tgt(appSpec(map[string]any{"owner": "acme"})), true); err == nil {
		t.Fatal("unknown connection on a legacy config accepted")
	}
	if _, err := g.Disconnect(env, "default"); err == nil {
		t.Fatal("legacy disconnect should explain")
	}
	// A single org is used when nothing is chosen.
	env.Connection = ""
	env.Config["orgs"] = []any{map[string]any{"name": "a", "owner": "acme", "auth": "app"}}
	if _, st, err := g.Bind(env, tgt(appSpec(nil)), false); err != nil || st["owner"] != "acme" {
		t.Fatalf("only connection: %v %v", st, err)
	}
}
