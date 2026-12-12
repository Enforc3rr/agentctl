package gcp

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

func setup(t *testing.T) (*fakes.GCP, *module.Env) {
	t.Helper()
	f := fakes.NewGCP()
	f.Token = "admin-tok"
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	t.Setenv("AGENTCTL_FAKE_GCP_TOKEN", "admin-tok")
	env := &module.Env{Ctx: context.Background(), CacheDir: t.TempDir(), Config: map[string]any{
		"project": "proj-1", "access_token_env": "AGENTCTL_FAKE_GCP_TOKEN",
		"iam_endpoint": srv.URL, "crm_endpoint": srv.URL, "iamcredentials_endpoint": srv.URL,
	}}
	return f, env
}

func tgtRoles(roles ...string) module.Target {
	rs := []any{}
	for _, r := range roles {
		rs = append(rs, r)
	}
	return module.Target{
		Agent: &model.Agent{ID: "ag_1", Name: "agent-a"},
		Role:  &model.Role{ID: "ro_1", Name: "bq-writer", Module: "gcp", Spec: map[string]any{"roles": rs}},
	}
}

func TestBindLifecycle(t *testing.T) {
	f, env := setup(t)
	g := &GCP{}
	tg := tgtRoles("roles/bigquery.dataEditor", "roles/storage.objectViewer")

	plan, _, err := g.Bind(env, tg, true)
	if err != nil {
		t.Fatal(err)
	}
	if plan[0].Op != "create" || len(plan) != 3 {
		t.Fatalf("plan = %+v", plan)
	}
	if f.SetCalls != 0 || len(f.SAs["proj-1"]) != 0 {
		t.Fatal("dry run changed the fake")
	}
	_, state, err := g.Bind(env, tg, false)
	if err != nil {
		t.Fatal(err)
	}
	email := state["sa_email"]
	if !strings.HasPrefix(email, "ag-agent-a--bq-writer@proj-1.") || !f.HasSA("proj-1", email) {
		t.Fatalf("sa %q not created", email)
	}
	if got := f.Members("proj-1", "serviceAccount:"+email); strings.Join(got, ",") != "roles/bigquery.dataEditor,roles/storage.objectViewer" {
		t.Fatalf("roles = %v", got)
	}
	// Idempotent: second bind changes nothing.
	tg.State = state
	calls := f.SetCalls
	plan, _, err = g.Bind(env, tg, false)
	if err != nil || f.SetCalls != calls {
		t.Fatalf("rebind changed policy: %v %+v", err, plan)
	}
	// Spec change: drop storage, add pubsub.
	tg.Role.Spec["roles"] = []any{"roles/bigquery.dataEditor", "roles/pubsub.publisher"}
	plan, _, err = g.Bind(env, tg, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Members("proj-1", "serviceAccount:"+email); strings.Join(got, ",") != "roles/bigquery.dataEditor,roles/pubsub.publisher" {
		t.Fatalf("after sync roles = %v (plan %+v)", got, plan)
	}
	eff, err := g.Effective(env, tg)
	if err != nil || len(eff) != 3 {
		t.Fatalf("effective = %v %v", eff, err)
	}
	cr, err := g.Credentials(env, tg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cr.Env["CLOUDSDK_AUTH_ACCESS_TOKEN"], "ya29.fake-") || cr.Expires == nil || cr.Env["GOOGLE_CLOUD_PROJECT"] != "proj-1" {
		t.Fatalf("creds = %+v", cr)
	}
	ch, err := g.Unbind(env, tg, true)
	if err != nil || len(ch) != 3 || !f.HasSA("proj-1", email) {
		t.Fatalf("unbind plan %+v %v", ch, err)
	}
	if _, err := g.Unbind(env, tg, false); err != nil {
		t.Fatal(err)
	}
	if f.HasSA("proj-1", email) || len(f.Members("proj-1", "serviceAccount:"+email)) != 0 {
		t.Fatal("unbind left resources")
	}
	// The admin binding must survive.
	if got := f.Members("proj-1", "user:admin@example.com"); len(got) != 1 {
		t.Fatalf("admin binding lost: %v", got)
	}
}

func TestAdoptReusesServiceAccount(t *testing.T) {
	f, env := setup(t)
	g := &GCP{}
	tg := tgtRoles("roles/viewer")
	_, state, err := g.Bind(env, tg, false)
	if err != nil {
		t.Fatal(err)
	}
	newer := tgtRoles("roles/viewer")
	newer.Agent = &model.Agent{ID: "ag_2", Name: "agent-b"}
	newer.State = state
	_, st2, err := g.Bind(env, newer, false)
	if err != nil {
		t.Fatal(err)
	}
	if st2["sa_email"] != state["sa_email"] || len(f.SAs["proj-1"]) != 1 {
		t.Fatalf("adopt created a new SA: %v", f.SAs)
	}
}

func TestCatalogPagingAndCache(t *testing.T) {
	f, env := setup(t)
	g := &GCP{}
	all, err := g.Catalog(env, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != len(f.Roles)+1 { // + project custom role
		t.Fatalf("got %d roles, want %d", len(all), len(f.Roles)+1)
	}
	n := len(f.Requests)
	bq, err := g.Catalog(env, "bigquery data")
	if err != nil || len(bq) != 2 {
		t.Fatalf("query = %v %v", bq, err)
	}
	for _, r := range f.Requests[n:] {
		if strings.HasSuffix(r, "/v1/roles") {
			t.Fatal("predefined roles not served from cache")
		}
	}
}

func TestValidate(t *testing.T) {
	g := &GCP{}
	env := &module.Env{Config: map[string]any{}}
	for _, s := range []map[string]any{
		{"roles": []any{"roles/viewer"}},           // no project
		{"project": "p", "roles": []any{}},         // no roles
		{"project": "p", "roles": []any{"viewer"}}, // bad role
		{"project": "p", "roles": []any{"roles/viewer"}, "token_lifetime_seconds": 5},
	} {
		if err := g.ValidateRole(env, s); err == nil {
			t.Errorf("spec %v: want error", s)
		}
	}
	if err := g.ValidateRole(env, map[string]any{"project": "p", "roles": []any{"roles/viewer", "projects/p/roles/custom"}}); err != nil {
		t.Fatal(err)
	}
}

func TestAccountID(t *testing.T) {
	for _, c := range [][2]string{{"a", "b"}, {"very-long-agent-name-here", "very-long-role-name"}} {
		id := accountID(c[0], c[1])
		if !saIDRe.MatchString(id) || len(id) < 6 || len(id) > 30 {
			t.Errorf("accountID(%q,%q) = %q", c[0], c[1], id)
		}
	}
}

func TestNameCollisionAndOwnership(t *testing.T) {
	f, env := setup(t)
	g := &GCP{}
	// agent "a-b"+role "c" and agent "a"+role "b-c" no longer share a name.
	if accountID("a-b", "c") == accountID("a", "b-c") {
		t.Fatal("names collide")
	}
	// A pre-existing account without our marker is refused (dry run too).
	tg := tgtRoles("roles/viewer")
	email := saEmail(accountID(tg.Agent.Name, tg.Role.Name), "proj-1")
	f.AddSA("proj-1", email, "someone else's account")
	for _, dry := range []bool{true, false} {
		if _, _, err := g.Bind(env, tg, dry); err == nil || !strings.Contains(err.Error(), "not managed by this binding") {
			t.Fatalf("dry=%v err = %v", dry, err)
		}
	}
	if len(f.Members("proj-1", "serviceAccount:"+email)) != 0 {
		t.Fatal("foreign account was granted roles")
	}
	// Owned by another agent id: refused.
	f.AddSA("proj-1", email, "Managed by agentctl; agentctl agent-id=ag_other")
	if _, _, err := g.Bind(env, tg, true); err == nil || !strings.Contains(err.Error(), "ag_other") {
		t.Fatalf("err = %v", err)
	}
	// Unbind of an unrecorded, foreign account is refused.
	if _, err := g.Unbind(env, tg, false); err == nil {
		t.Fatal("unbind deleted a foreign account")
	}
	// Adopt: state records the account, so another agent id may take it over.
	tg.State = map[string]string{"project": "proj-1", "sa_email": email}
	if _, _, err := g.Bind(env, tg, false); err != nil {
		t.Fatalf("adopt refused: %v", err)
	}
	// Our own marker is accepted without state.
	f.AddSA("proj-1", email, "Managed by agentctl; agentctl agent-id=ag_1")
	tg.State = nil
	if _, _, err := g.Bind(env, tg, true); err != nil {
		t.Fatal(err)
	}
}

func TestPerRoleTokenFile(t *testing.T) {
	_, env := setup(t)
	g := &GCP{}
	tg := tgtRoles("roles/viewer")
	if _, st, err := g.Bind(env, tg, false); err != nil {
		t.Fatal(err)
	} else {
		tg.State = st
	}
	cr, err := g.Credentials(env, tg)
	if err != nil || cr.Files["gcp-access-token-bq-writer"] == "" || cr.Files["gcp-access-token"] != cr.Files["gcp-access-token-bq-writer"] {
		t.Fatalf("files = %v %v", cr.Files, err)
	}
}

func TestEndpointAndEnvGuards(t *testing.T) {
	_, env := setup(t)
	g := &GCP{}
	env.Config["iam_endpoint"] = "http://iam.example.com"
	if _, _, err := g.Bind(env, tgtRoles("roles/viewer"), true); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("plain http accepted: %v", err)
	}
	env.Config["iam_endpoint"] = "https://iam.example.com"
	env.Config["access_token_env"] = "AWS_SECRET_ACCESS_KEY"
	if _, _, err := g.Bind(env, tgtRoles("roles/viewer"), true); err == nil || !strings.Contains(err.Error(), "AGENTCTL_") {
		t.Fatalf("arbitrary env accepted: %v", err)
	}
}

func TestCheck(t *testing.T) {
	_, env := setup(t)
	detail, err := (&GCP{}).Check(env)
	if err != nil || detail != "project proj-1" {
		t.Fatalf("Check = %q, %v", detail, err)
	}
	t.Setenv("AGENTCTL_FAKE_GCP_TOKEN", "wrong")
	if _, err := (&GCP{}).Check(env); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("bad token: %v", err)
	}
	delete(env.Config, "project")
	t.Setenv("AGENTCTL_FAKE_GCP_TOKEN", "admin-tok")
	if _, err := (&GCP{}).Check(env); err == nil || !strings.Contains(err.Error(), "project") {
		t.Fatalf("no project: %v", err)
	}
}

func TestBindRetriesWhenServiceAccountNotYetVisible(t *testing.T) {
	f, env := setup(t)
	f.SetLag = 2
	var slept []time.Duration
	old := sleep
	sleep = func(d time.Duration) { slept = append(slept, d) }
	t.Cleanup(func() { sleep = old })
	g := &GCP{}
	_, state, err := g.Bind(env, tgtRoles("roles/viewer"), false)
	if err != nil {
		t.Fatalf("bind should survive propagation lag: %v", err)
	}
	if len(slept) != 2 || f.SetLag != 0 || state["sa_email"] == "" {
		t.Fatalf("slept=%v lag=%d state=%v", slept, f.SetLag, state)
	}
}

func TestBindGivesUpWhenServiceAccountNeverAppears(t *testing.T) {
	f, env := setup(t)
	f.SetLag = 100
	var n int
	old := sleep
	sleep = func(time.Duration) { n++ }
	t.Cleanup(func() { sleep = old })
	if _, _, err := (&GCP{}).Bind(env, tgtRoles("roles/viewer"), false); err == nil {
		t.Fatal("want error")
	}
	if n != saLagRetries {
		t.Fatalf("retried %d times, want %d", n, saLagRetries)
	}
}

func TestPolicyLagRetryOnlyAfterCreate(t *testing.T) {
	f, env := setup(t)
	g := &GCP{}
	_, state, err := g.Bind(env, tgtRoles("roles/viewer"), false)
	if err != nil {
		t.Fatal(err)
	}
	c, err := g.client(env)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	old := sleep
	sleep = func(time.Duration) { n++ }
	t.Cleanup(func() { sleep = old })
	f.SetLag = 1
	add := func(p *policy) bool {
		p.Bindings = append(p.Bindings, binding{Role: "roles/editor", Members: []string{"serviceAccount:" + state["sa_email"]}})
		return true
	}
	if err := c.updatePolicy("proj-1", false, add); err == nil || n != 0 {
		t.Fatalf("removal path must not wait: err=%v sleeps=%d", err, n)
	}
}
