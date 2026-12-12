package github

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/fakes"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

func setup(t *testing.T, cfg map[string]any) (*fakes.GitHub, *module.Env) {
	t.Helper()
	f, err := fakes.NewGitHub()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	secrets := map[string]string{"gh-app": string(f.KeyPEM()), "pat-bot": "ghp_fakebot", "pat-bad": "ghp_nope"}
	conf := map[string]any{"api_url": srv.URL, "app_id": f.AppID, "app_key_secret": "gh-app"}
	for k, v := range cfg {
		conf[k] = v
	}
	env := &module.Env{Ctx: context.Background(), Config: conf, Secret: func(n string) (string, error) {
		v, ok := secrets[n]
		if !ok {
			return "", errMissing(n)
		}
		return v, nil
	}}
	return f, env
}

type errMissing string

func (e errMissing) Error() string { return "secret " + string(e) + " not set" }

func tgt(spec map[string]any) module.Target {
	return module.Target{Agent: &model.Agent{ID: "ag_1", Name: "reviewer"}, Role: &model.Role{Name: "repo-ci", Module: "github", Spec: spec}}
}

func TestAppFlowWithOwnerLookup(t *testing.T) {
	f, env := setup(t, nil)
	g := &GitHub{}
	spec := map[string]any{"owner": "acme", "repositories": []any{"api", "web"}, "permissions": map[string]any{"contents": "read", "pull_requests": "write"}}
	if err := g.ValidateRole(env, spec); err != nil {
		t.Fatal(err)
	}
	tg := tgt(spec)
	ch, state, err := g.Bind(env, tg, true)
	if err != nil {
		t.Fatal(err)
	}
	if state["installation_id"] != "1" || ch[0].Op != "noop" {
		t.Fatalf("bind %+v %v", ch, state)
	}
	tg.State = state
	cr, err := g.Credentials(env, tg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cr.Env["GITHUB_TOKEN"], "ghs_fake") || cr.Expires == nil || cr.Files["github-token"] == "" {
		t.Fatalf("creds %+v", cr)
	}
	is := f.Issued[len(f.Issued)-1]
	if strings.Join(is.Repositories, ",") != "api,web" || is.Permissions["pull_requests"] != "write" {
		t.Fatalf("issued %+v", is)
	}
	eff, _ := g.Effective(env, tg)
	if strings.Join(eff, "|") != "repo: acme/api|repo: acme/web|permission: contents=read|permission: pull_requests=write" {
		t.Fatalf("effective %v", eff)
	}
}

func TestAppUnknownRepoFails(t *testing.T) {
	_, env := setup(t, map[string]any{"installation_id": "1"})
	g := &GitHub{}
	tg := tgt(map[string]any{"owner": "acme", "repositories": []any{"secret-repo"}, "permissions": map[string]any{"contents": "read"}})
	if _, err := g.Credentials(env, tg); err == nil || !strings.Contains(err.Error(), "422") {
		t.Fatalf("want 422, got %v", err)
	}
}

func TestWrongKeyRejected(t *testing.T) {
	_, env := setup(t, map[string]any{"installation_id": "1"})
	other, _ := fakes.NewGitHub()
	env.Secret = func(string) (string, error) { return string(other.KeyPEM()), nil }
	g := &GitHub{}
	if _, _, err := g.Bind(env, tgt(map[string]any{"owner": "acme", "permissions": map[string]any{"contents": "read"}}), false); err == nil {
		t.Fatal("bind with wrong key should fail")
	}
}

func TestPAT(t *testing.T) {
	_, env := setup(t, nil)
	g := &GitHub{}
	tg := tgt(map[string]any{"auth": "pat", "pat_secret": "pat-bot"})
	_, state, err := g.Bind(env, tg, false)
	if err != nil || state["login"] != "bot" {
		t.Fatalf("%v %v", state, err)
	}
	cr, err := g.Credentials(env, tg)
	if err != nil || cr.Env["GH_TOKEN"] != "ghp_fakebot" {
		t.Fatalf("%+v %v", cr, err)
	}
	eff, err := g.Effective(env, tg)
	if err != nil || !strings.Contains(eff[0], "scopes: repo") {
		t.Fatalf("%v %v", eff, err)
	}
	if _, _, err := g.Bind(env, tgt(map[string]any{"auth": "pat", "pat_secret": "pat-bad"}), false); err == nil {
		t.Fatal("bad PAT accepted")
	}
}

func TestValidateAndCatalog(t *testing.T) {
	g := &GitHub{}
	env := &module.Env{Config: map[string]any{}}
	bad := []map[string]any{
		{"owner": "acme"}, // no permissions
		{"owner": "acme", "permissions": map[string]any{"contents": "admin"}},
		{"owner": "acme", "permissions": map[string]any{"nope": "read"}},
		{"owner": "acme", "repositories": []any{"acme/api"}, "permissions": map[string]any{"contents": "read"}},
		{"auth": "pat"},
		{"auth": "ssh"},
		// A PAT's own permissions apply: these would be silently ignored.
		{"auth": "pat", "pat_secret": "p", "permissions": map[string]any{"contents": "read"}},
		{"auth": "pat", "pat_secret": "p", "installation_id": "12"},
	}
	for _, s := range bad {
		if err := g.ValidateRole(env, s); err == nil {
			t.Errorf("%v: want error", s)
		}
	}
	all, _ := g.Catalog(env, "")
	if len(all) < 100 {
		t.Fatalf("catalog too small: %d", len(all))
	}
	c, _ := g.Catalog(env, "pull_requests write")
	if len(c) != 1 || c[0].ID != "pull_requests:write" {
		t.Fatalf("query: %+v", c)
	}
}

func TestJWTRoundTrip(t *testing.T) {
	f, _ := fakes.NewGitHub()
	key, err := ParsePrivateKey(string(f.KeyPEM()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AppJWT("12345", key, timeNow()); err != nil {
		t.Fatal(err)
	}
}

func timeNow() time.Time { return time.Now() }

func TestInstallationChangeUpdatesState(t *testing.T) {
	_, env := setup(t, nil)
	g := &GitHub{}
	tg := tgt(map[string]any{"owner": "acme", "permissions": map[string]any{"contents": "read"}})
	tg.State = map[string]string{"installation_id": "7", "owner": "other"}
	ch, state, err := g.Bind(env, tg, true)
	if err != nil {
		t.Fatal(err)
	}
	if state["installation_id"] != "1" || ch[0].Op != "update" {
		t.Fatalf("owner change: %+v %v", ch, state)
	}
	tg = tgt(map[string]any{"owner": "acme", "installation_id": "1", "permissions": map[string]any{"contents": "read"}})
	tg.State = map[string]string{"installation_id": "7", "owner": "acme"}
	ch, state, err = g.Bind(env, tg, false)
	if err != nil || state["installation_id"] != "1" || ch[0].Op != "update" {
		t.Fatalf("id change: %+v %v %v", ch, state, err)
	}
	tg.State = state
	if ch, _, _ = g.Bind(env, tg, true); ch[0].Op != "noop" {
		t.Fatalf("unchanged should be noop: %+v", ch)
	}
}

func TestPATCannotNameModuleSecrets(t *testing.T) {
	_, env := setup(t, map[string]any{"token_secret": "pat-bot"})
	g := &GitHub{}
	for _, name := range []string{"gh-app", "pat-bot"} {
		spec := map[string]any{"auth": "pat", "pat_secret": name}
		if err := g.ValidateRole(env, spec); err == nil {
			t.Fatalf("pat_secret %s accepted", name)
		}
		if _, _, err := g.Bind(env, tgt(spec), true); err == nil {
			t.Fatalf("bind accepted pat_secret %s", name)
		}
		if _, err := g.Credentials(env, tgt(spec)); err == nil {
			t.Fatalf("credentials accepted pat_secret %s", name)
		}
	}
	if err := g.ValidateRole(env, map[string]any{"auth": "pat", "pat_secret": "pat-bad"}); err != nil {
		t.Fatal(err)
	}
}

func TestPlainHTTPEndpointRefused(t *testing.T) {
	_, env := setup(t, map[string]any{"api_url": "http://api.example.com"})
	g := &GitHub{}
	spec := map[string]any{"auth": "pat", "pat_secret": "pat-bot"}
	if _, _, err := g.Bind(env, tgt(spec), true); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("err = %v", err)
	}
}

func TestCheck(t *testing.T) {
	_, env := setup(t, nil)
	detail, err := (&GitHub{}).Check(env)
	if err != nil || detail != "App agentctl-fake" {
		t.Fatalf("Check = %q, %v", detail, err)
	}
	env.Config["app_id"] = "999"
	if _, err := (&GitHub{}).Check(env); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("wrong app id: %v", err)
	}
	delete(env.Config, "app_id")
	if detail, err := (&GitHub{}).Check(env); err != nil || !strings.Contains(detail, "no App") {
		t.Fatalf("no app: %q, %v", detail, err)
	}
}

func TestPATRoleRefusesAddPermissions(t *testing.T) {
	g := &GitHub{}
	_, err := g.AddPermissions(map[string]any{"auth": "pat", "pat_secret": "p"}, []string{"contents:read"})
	if err == nil || !strings.Contains(err.Error(), "PAT role") {
		t.Fatalf("err = %v", err)
	}
	if err := g.ValidateRole(&module.Env{Config: map[string]any{}}, map[string]any{"auth": "pat", "pat_secret": "p", "owner": "acme"}); err != nil {
		t.Fatalf("plain PAT role: %v", err)
	}
}

func TestPATErrorNamesAllKeysAndIgnoresEmpty(t *testing.T) {
	g := &GitHub{}
	env := &module.Env{Config: map[string]any{}}
	err := g.ValidateRole(env, map[string]any{"auth": "pat", "pat_secret": "p", "permissions": map[string]any{"contents": "read"}, "installation_id": "12"})
	if err == nil || !strings.Contains(err.Error(), "--unset permissions --unset installation_id") {
		t.Fatalf("err = %v", err)
	}
	// What `role remove` leaves behind on a legacy role: an empty map.
	if err := g.ValidateRole(env, map[string]any{"auth": "pat", "pat_secret": "p", "permissions": map[string]any{}}); err != nil {
		t.Fatalf("empty permissions: %v", err)
	}
}
