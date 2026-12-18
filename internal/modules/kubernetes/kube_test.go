package kubernetes

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/Enforc3rr/agentctl/internal/fakes"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

const (
	saColl = "/api/v1/namespaces/team/serviceaccounts"
	roles  = "/apis/rbac.authorization.k8s.io/v1/namespaces/team/roles"
	rbs    = "/apis/rbac.authorization.k8s.io/v1/namespaces/team/rolebindings"
)

func setup(t *testing.T) (*fakes.Kube, *module.Env) {
	t.Helper()
	f := fakes.NewKube("admin")
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	kc := filepath.Join(t.TempDir(), "kubeconfig")
	if err := f.WriteKubeconfig(kc, srv.URL); err != nil {
		t.Fatal(err)
	}
	return f, &module.Env{Ctx: context.Background(), Config: map[string]any{"kubeconfig": kc}}
}

func tgt(agent, role string, spec map[string]any) module.Target {
	return module.Target{Agent: &model.Agent{ID: "ag_" + agent, Name: agent}, Role: &model.Role{Name: role, Module: "kubernetes", Spec: spec}}
}

func rulesSpec() map[string]any {
	var s map[string]any
	_ = yaml.Unmarshal([]byte(`{namespace: team, rules: [{apiGroups: [""], resources: [pods, pods/log], verbs: [get, list]}]}`), &s)
	return s
}

func TestRulesLifecycle(t *testing.T) {
	f, env := setup(t)
	k := &Kube{}
	tg := tgt("agent-a", "pod-reader", rulesSpec())
	if err := k.ValidateRole(env, tg.Role.Spec); err != nil {
		t.Fatal(err)
	}
	plan, _, err := k.Bind(env, tg, true)
	if err != nil || len(plan) != 3 || len(f.Names(saColl)) != 0 {
		t.Fatalf("plan %+v %v", plan, err)
	}
	_, st, err := k.Bind(env, tg, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.Names(saColl), ",") != "agentctl-agent-a" || len(f.Names(roles)) != 1 || len(f.Names(rbs)) != 1 {
		t.Fatalf("objects: %v %v %v", f.Names(saColl), f.Names(roles), f.Names(rbs))
	}
	tg.State = st
	plan, _, err = k.Bind(env, tg, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range plan {
		if c.Op != "noop" {
			t.Fatalf("rebind not idempotent: %+v", plan)
		}
	}
	// Update the rules: Role is updated in place.
	tg.Role.Spec["rules"] = []any{map[string]any{"apiGroups": []any{""}, "resources": []any{"pods"}, "verbs": []any{"get", "list", "watch"}}}
	if _, _, err = k.Bind(env, tg, false); err != nil {
		t.Fatal(err)
	}
	eff, err := k.Effective(env, tg)
	if err != nil || !strings.Contains(strings.Join(eff, "|"), "get,list,watch on pods (core) in ns team") {
		t.Fatalf("effective %v %v", eff, err)
	}
	cr, err := k.Credentials(env, tg)
	if err != nil {
		t.Fatal(err)
	}
	if cr.Env["KUBECONFIG"] != "${AGENTCTL_CREDENTIALS_DIR}/kubeconfig" || !strings.Contains(cr.Files["kubeconfig"], "fake-sa-token-team-agentctl-agent-a") || !strings.Contains(cr.Files["kubeconfig"], "namespace: team") {
		t.Fatalf("creds %+v", cr)
	}
	// Switch to a ClusterRole: binding is recreated, old Role deleted.
	tg.Role.Spec = map[string]any{"namespace": "team", "cluster_role": "view"}
	if _, st, err = k.Bind(env, tg, false); err != nil {
		t.Fatal(err)
	}
	tg.State = st
	rb := f.Get(rbs, "agentctl-agent-a--pod-reader")
	if rb["roleRef"].(map[string]any)["kind"] != "ClusterRole" || len(f.Names(roles)) != 0 {
		t.Fatalf("switch failed: %v roles=%v", rb["roleRef"], f.Names(roles))
	}
	if _, err := k.Unbind(env, tg, false); err != nil {
		t.Fatal(err)
	}
	if len(f.Names(saColl))+len(f.Names(rbs)) != 0 {
		t.Fatalf("leftovers %v %v", f.Names(saColl), f.Names(rbs))
	}
}

func TestSharedServiceAccountKept(t *testing.T) {
	f, env := setup(t)
	k := &Kube{}
	a := tgt("agent-a", "viewer", map[string]any{"namespace": "team", "cluster_role": "view"})
	b := tgt("agent-a", "pod-reader", rulesSpec())
	_, sa, err := k.Bind(env, a, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := k.Bind(env, b, false); err != nil {
		t.Fatal(err)
	}
	a.State = sa
	plan, err := k.Unbind(env, a, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Names(saColl)) != 1 || plan[len(plan)-1].Op != "keep" {
		t.Fatalf("SA should be kept: %+v %v", plan, f.Names(saColl))
	}
}

func TestCatalog(t *testing.T) {
	_, env := setup(t)
	k := &Kube{}
	all, err := k.Catalog(env, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) < 50 {
		t.Fatalf("catalog small: %d", len(all))
	}
	exec, _ := k.Catalog(env, "pods/exec create")
	if len(exec) != 1 || exec[0].ID != "pods/exec: create" {
		t.Fatalf("%+v", exec)
	}
	dep, _ := k.Catalog(env, "deployments.apps: patch")
	if len(dep) != 1 {
		t.Fatalf("%+v", dep)
	}
	view, _ := k.Catalog(env, "view")
	found := false
	for _, p := range view {
		if p.Kind == "role" && p.ID == "view" {
			found = true
		}
	}
	if !found {
		t.Fatal("ClusterRole view missing")
	}
}

func TestValidate(t *testing.T) {
	k := &Kube{}
	for _, s := range []map[string]any{
		{"cluster_role": "view"},
		{"namespace": "x"},
		{"namespace": "x", "cluster_role": "view", "rules": []any{map[string]any{"resources": []any{"pods"}, "verbs": []any{"get"}}}},
		{"namespace": "x", "rules": []any{map[string]any{"resources": []any{"pods"}}}},
		{"namespace": "x", "cluster_role": "view", "token_seconds": 60},
	} {
		if err := k.ValidateRole(nil, s); err == nil {
			t.Errorf("%v: want error", s)
		}
	}
}

func TestDirectServerConfig(t *testing.T) {
	f := fakes.NewKube("admin")
	srv := httptest.NewServer(f)
	defer srv.Close()
	t.Setenv("AGENTCTL_KTOK", "admin")
	env := &module.Env{Ctx: context.Background(), Config: map[string]any{"server": srv.URL, "token_env": "AGENTCTL_KTOK"}}
	if _, err := (&Kube{}).Catalog(env, "nodes"); err != nil {
		t.Fatal(err)
	}
}

func TestNameCollisionAndOwnership(t *testing.T) {
	f, env := setup(t)
	k := &Kube{}
	a := tgt("a-b", "c", rulesSpec())
	b := tgt("a", "b-c", rulesSpec())
	if resolve(a, mustSpec(t, a)).binding == resolve(b, mustSpec(t, b)).binding {
		t.Fatal("binding names collide")
	}
	// Pre-existing objects without our label are refused, in dry runs too.
	tg := tgt("agent-a", "pod-reader", rulesSpec())
	f.Put(rbs, "agentctl-agent-a--pod-reader", map[string]any{"metadata": map[string]any{"labels": map[string]any{"foo": "bar"}}})
	for _, dry := range []bool{true, false} {
		if _, _, err := k.Bind(env, tg, dry); err == nil || !strings.Contains(err.Error(), "not managed by this binding") {
			t.Fatalf("dry=%v err = %v", dry, err)
		}
	}
	// A ServiceAccount of another agent id is refused.
	f.Put(rbs, "agentctl-agent-a--pod-reader", map[string]any{"metadata": map[string]any{"labels": map[string]any{agentIDLabel: "ag_agent-a"}}})
	f.Put(saColl, "agentctl-agent-a", map[string]any{"metadata": map[string]any{"labels": map[string]any{agentIDLabel: "ag_other"}}})
	if _, _, err := k.Bind(env, tg, true); err == nil || !strings.Contains(err.Error(), "ag_other") {
		t.Fatalf("err = %v", err)
	}
	// Adopt: state records the names, so the former owner's label is fine.
	tg.State = map[string]string{"namespace": "team", "service_account": "agentctl-agent-a", "role_binding": "agentctl-agent-a--pod-reader", "role": "agentctl-agent-a--pod-reader"}
	if _, _, err := k.Bind(env, tg, false); err != nil {
		t.Fatalf("adopt refused: %v", err)
	}
}

func TestLegacyServiceAccountAccepted(t *testing.T) {
	f, env := setup(t)
	k := &Kube{}
	// A ServiceAccount made before agent-id labels existed, for this agent name.
	f.Put(saColl, "agentctl-agent-a", map[string]any{"metadata": map[string]any{"labels": map[string]any{managedLabel: "agentctl", agentLabel: "agent-a"}}})
	tg := tgt("agent-a", "pod-reader", rulesSpec())
	if _, _, err := k.Bind(env, tg, true); err != nil {
		t.Fatalf("legacy SA refused: %v", err)
	}
	// Same legacy labels but another agent name: refused.
	f.Put(saColl, "agentctl-agent-a", map[string]any{"metadata": map[string]any{"labels": map[string]any{managedLabel: "agentctl", agentLabel: "someone-else"}}})
	if _, _, err := k.Bind(env, tg, true); err == nil {
		t.Fatal("foreign legacy SA accepted")
	}
}

func mustSpec(t *testing.T, tg module.Target) *spec {
	t.Helper()
	sp, err := parseSpec(tg.Role.Spec)
	if err != nil {
		t.Fatal(err)
	}
	return sp
}

func TestPerRoleKubeconfigAndGuards(t *testing.T) {
	_, env := setup(t)
	k := &Kube{}
	tg := tgt("agent-a", "pod-reader", rulesSpec())
	_, st, err := k.Bind(env, tg, false)
	if err != nil {
		t.Fatal(err)
	}
	tg.State = st
	cr, err := k.Credentials(env, tg)
	if err != nil || cr.Files["kubeconfig-pod-reader"] == "" || cr.Files["kubeconfig"] != cr.Files["kubeconfig-pod-reader"] {
		t.Fatalf("files %v %v", cr.Files, err)
	}
	if err := module.CheckEndpoint("server", "http://10.0.0.1:6443"); err == nil {
		t.Fatal("plain http accepted")
	}
	if _, err := connect(&module.Env{Config: map[string]any{"server": "https://k.example.com", "token_env": "HOME"}}, ""); err == nil || !strings.Contains(err.Error(), "AGENTCTL_") {
		t.Fatalf("arbitrary token_env accepted: %v", err)
	}
}

func TestCheck(t *testing.T) {
	_, env := setup(t)
	detail, err := (&Kube{}).Check(env)
	if err != nil || !strings.Contains(detail, "v1.30") || !strings.Contains(detail, "credentials ok") {
		t.Fatalf("Check = %q, %v", detail, err)
	}
	f := fakes.NewKube("other")
	srv := httptest.NewServer(f)
	defer srv.Close()
	t.Setenv("AGENTCTL_KTOK", "wrong")
	bad := &module.Env{Ctx: context.Background(), Config: map[string]any{"server": srv.URL, "token_env": "AGENTCTL_KTOK"}}
	// /version answers without credentials; the access review must catch the bad token.
	if _, err := (&Kube{}).Check(bad); err == nil || !strings.Contains(err.Error(), "credentials rejected") || !strings.Contains(err.Error(), "401") {
		t.Fatalf("bad token: %v", err)
	}
}

func TestCredentialsRejectsEmptyToken(t *testing.T) {
	f, env := setup(t)
	k := &Kube{}
	tg := tgt("agent-a", "pod-reader", rulesSpec())
	_, st, err := k.Bind(env, tg, false)
	if err != nil {
		t.Fatal(err)
	}
	tg.State = st
	f.EmptyToken = true
	if cr, err := k.Credentials(env, tg); err == nil {
		t.Fatalf("want error, got kubeconfig %v", cr.Files)
	}
}
