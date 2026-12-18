package kubernetes

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/fakes"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// kcFixture writes a kubeconfig with a token context "prod", a context "dev"
// pointing at a second cluster, and "sso" whose user runs an exec plugin
// that prints the prod token.
func kcFixture(t *testing.T) (prod, dev *fakes.Kube, kc string, env *module.Env) {
	t.Helper()
	prod, dev = fakes.NewKube("prod-admin"), fakes.NewKube("dev-admin")
	ps, ds := httptest.NewServer(prod), httptest.NewServer(dev)
	t.Cleanup(ps.Close)
	t.Cleanup(ds.Close)
	dir := t.TempDir()
	plugin := filepath.Join(dir, "plugin.sh")
	script := "#!/bin/sh\necho '{\"apiVersion\":\"client.authentication.k8s.io/v1\",\"kind\":\"ExecCredential\",\"status\":{\"token\":\"prod-admin\"}}'\n"
	if err := os.WriteFile(plugin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	kc = filepath.Join(dir, "config")
	body := fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: prod
clusters:
- {name: pc, cluster: {server: %s}}
- {name: dc, cluster: {server: %s}}
contexts:
- {name: prod, context: {cluster: pc, user: padmin}}
- {name: dev, context: {cluster: dc, user: dadmin}}
- {name: sso, context: {cluster: pc, user: ssouser}}
users:
- {name: padmin, user: {token: prod-admin}}
- {name: dadmin, user: {token: dev-admin}}
- {name: ssouser, user: {exec: {apiVersion: client.authentication.k8s.io/v1, command: %s}}}
`, ps.URL, ds.URL, plugin)
	if err := os.WriteFile(kc, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", kc)
	return prod, dev, kc, &module.Env{Ctx: context.Background(), CacheDir: t.TempDir(), Config: map[string]any{}}
}

func TestDiscoverMarksExecConsent(t *testing.T) {
	_, _, _, env := kcFixture(t)
	env.Config["clusters"] = []any{map[string]any{"name": "d", "context": "dev"}}
	step, err := (&Kube{}).Discover(env)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]module.ConnectCandidate{}
	for _, c := range step.Candidates {
		got[c.ID] = c
	}
	if len(got) != 3 {
		t.Fatalf("candidates %+v", got)
	}
	if !got["sso"].Consent || got["prod"].Consent || got["dev"].Consent {
		t.Fatalf("consent flags: %+v", got)
	}
	if !got["dev"].Connected || got["prod"].Connected {
		t.Fatalf("connected flags: %+v", got)
	}
	if !strings.HasPrefix(got["prod"].Columns[1], "http://") || got["prod"].Columns[2] != "padmin" {
		t.Fatalf("columns %v", got["prod"].Columns)
	}
	if len(step.Manual) != 4 {
		t.Fatalf("manual %v", step.Manual)
	}
}

func TestConnectPicksAndRouting(t *testing.T) {
	prod, dev, _, env := kcFixture(t)
	k := &Kube{}
	patch, err := k.Connect(env, map[string]string{"prod": "prod", "dev": "dev"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if patch.Key != "clusters" || len(patch.Add) != 2 || len(patch.Checked) != 2 {
		t.Fatalf("patch %+v", patch)
	}
	if len(prod.Reviews) != 3 || !strings.Contains(strings.Join(prod.Reviews, ","), "create rbac.authorization.k8s.io/rolebindings") {
		t.Fatalf("reviews %v", prod.Reviews)
	}
	// Apply the patch and route binds by spec.cluster and env.Connection.
	var list []any
	for _, e := range patch.Add {
		list = append(list, e)
	}
	env.Config["clusters"] = list
	cons, _ := k.Connections(env)
	if len(cons) != 2 {
		t.Fatalf("connections %+v", cons)
	}
	spec := func(cluster string) map[string]any {
		s := rulesSpec()
		if cluster != "" {
			s["cluster"] = cluster
		}
		return s
	}
	if _, _, err := k.Bind(env, tgt("a", "r", spec("dev")), false); err != nil {
		t.Fatal(err)
	}
	if len(dev.Names(saColl)) != 1 || len(prod.Names(saColl)) != 0 {
		t.Fatalf("spec.cluster routing: dev %v prod %v", dev.Names(saColl), prod.Names(saColl))
	}
	env.Connection = "prod"
	if _, _, err := k.Bind(env, tgt("b", "r", spec("")), false); err != nil {
		t.Fatal(err)
	}
	if len(prod.Names(saColl)) != 1 || len(dev.Names(saColl)) != 1 {
		t.Fatalf("env.Connection routing: dev %v prod %v", dev.Names(saColl), prod.Names(saColl))
	}
	env.Connection = ""
	if _, _, err := k.Bind(env, tgt("c", "r", spec("")), true); err == nil || !strings.Contains(err.Error(), "several") {
		t.Fatalf("ambiguous bind should fail: %v", err)
	}
	if _, _, err := k.Bind(env, tgt("c", "r", spec("nope")), true); err == nil || !strings.Contains(err.Error(), "no cluster") {
		t.Fatalf("unknown cluster: %v", err)
	}
}

func TestConnectRefusals(t *testing.T) {
	prod, _, _, env := kcFixture(t)
	k := &Kube{}
	prod.DenyReview = []string{"create rolebindings"}
	if _, err := k.Connect(env, map[string]string{"prod": "prod"}, nil, nil); err == nil || !strings.Contains(err.Error(), "rolebindings") {
		t.Fatalf("missing permission: %v", err)
	}
	prod.DenyReview = nil
	if _, err := k.Connect(env, map[string]string{"sso": "sso"}, nil, nil); err == nil || !strings.Contains(err.Error(), "consent") {
		t.Fatalf("missing consent: %v", err)
	}
	if _, err := k.Connect(env, map[string]string{"nope": "x"}, nil, nil); err == nil {
		t.Fatal("unknown context accepted")
	}
	if _, err := k.Connect(env, map[string]string{"prod": "bad name"}, nil, nil); err == nil {
		t.Fatal("bad name accepted")
	}
	if _, err := k.Connect(env, nil, nil, nil); err == nil {
		t.Fatal("empty connect accepted")
	}
}

func TestConnectConsentRunsExecPlugin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell plugin")
	}
	_, _, kc, env := kcFixture(t)
	k := &Kube{}
	patch, err := k.Connect(env, map[string]string{"sso": "sso"}, nil, []string{"sso"})
	if err != nil {
		t.Fatal(err)
	}
	if _, has := patch.Add[0]["exec"]; has {
		t.Fatalf("consent must not be written to the shared config: %+v", patch.Add[0])
	}
	fi, err := os.Stat(filepath.Join(env.CacheDir, "connection-fingerprints.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("consent file: %v %v", fi, err)
	}
	env.Config["clusters"] = []any{patch.Add[0]}
	if _, err := k.Check(env); err != nil {
		t.Fatalf("consented plugin must run: %v", err)
	}

	// Machine B: another CacheDir has no consent.
	envB := *env
	envB.CacheDir = t.TempDir()
	if _, err := k.Check(&envB); err == nil || !strings.Contains(err.Error(), "was not connected on this machine") {
		t.Fatalf("consent carried to another machine: %v", err)
	}

	// The command changed after consent: refused.
	data, _ := os.ReadFile(kc)
	other := filepath.Join(filepath.Dir(kc), "other.sh")
	if err := os.WriteFile(other, []byte("#!/bin/sh\necho '{\"status\":{\"token\":\"prod-admin\"}}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var swapped []string
	for _, l := range strings.Split(string(data), "\n") {
		if i := strings.Index(l, "command: "); i >= 0 {
			l = l[:i] + "command: " + other + "}}}"
		}
		swapped = append(swapped, l)
	}
	if err := os.WriteFile(kc, []byte(strings.Join(swapped, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Check(env); err == nil || !strings.Contains(err.Error(), "changed since you connected it") || !strings.Contains(err.Error(), "exec_command") {
		t.Fatalf("changed exec command ran: %v", err)
	}
}

func TestCommittedExecFlagIsRefused(t *testing.T) {
	_, _, _, env := kcFixture(t)
	env.Config["clusters"] = []any{map[string]any{"name": "x", "context": "sso", "exec": true}}
	_, err := (&Kube{}).Check(env)
	if err == nil || !strings.Contains(err.Error(), "exec consent is per machine") {
		t.Fatalf("exec: true in config: %v", err)
	}
}

func TestConnectManual(t *testing.T) {
	f := fakes.NewKube("tok")
	srv := httptest.NewServer(f)
	defer srv.Close()
	env := &module.Env{Ctx: context.Background(), CacheDir: t.TempDir(), Config: map[string]any{}, Secret: func(n string) (string, error) {
		if n == "kube-tok" {
			return "tok", nil
		}
		return "", fmt.Errorf("secret %s not set", n)
	}}
	k := &Kube{}
	patch, err := k.Connect(env, nil, map[string]any{"name": "edge", "server": srv.URL, "token_secret": "kube-tok"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if patch.Add[0]["token_secret"] != "kube-tok" || patch.Add[0]["token"] != nil {
		t.Fatalf("entry %+v", patch.Add[0])
	}
	if _, err := k.Connect(env, nil, map[string]any{"name": "edge", "server": srv.URL, "token_secret": "other"}, nil); err == nil {
		t.Fatal("missing secret accepted")
	}
	f.Token = "rotated"
	if _, err := k.Connect(env, nil, map[string]any{"name": "edge", "server": srv.URL, "token_secret": "kube-tok"}, nil); err == nil {
		t.Fatal("rejected credentials accepted")
	}
	// A manual connection routes by name too.
	f.Token = "tok"
	env.Config["clusters"] = []any{patch.Add[0]}
	if _, _, err := k.Bind(env, tgt("a", "r", func() map[string]any { s := rulesSpec(); s["cluster"] = "edge"; return s }()), false); err != nil {
		t.Fatal(err)
	}
	if len(f.Names(saColl)) != 1 {
		t.Fatal("manual connection did not bind")
	}
}

func TestLegacyConfigIsOneConnection(t *testing.T) {
	f, env := setup(t)
	k := &Kube{}
	cons, err := k.Connections(env)
	if err != nil || len(cons) != 1 || cons[0].Name != "default" {
		t.Fatalf("connections %+v %v", cons, err)
	}
	if k.ConnectionField() != "cluster" {
		t.Fatal("field")
	}
	env.Connection = "default"
	if _, _, err := k.Bind(env, tgt("a", "r", rulesSpec()), false); err != nil {
		t.Fatal(err)
	}
	if len(f.Names(saColl)) != 1 {
		t.Fatal("legacy bind failed")
	}
	env.Connection = "other"
	if _, _, err := k.Bind(env, tgt("b", "r", rulesSpec()), true); err == nil {
		t.Fatal("unknown connection on a legacy config accepted")
	}
	if _, err := k.Disconnect(env, "default"); err == nil {
		t.Fatal("legacy disconnect should explain")
	}
}

func TestDisconnect(t *testing.T) {
	env := &module.Env{Config: map[string]any{"clusters": []any{map[string]any{"name": "a", "context": "x"}}}}
	p, err := (&Kube{}).Disconnect(env, "a")
	if err != nil || p.Key != "clusters" || len(p.Remove) != 1 || p.Remove[0] != "a" {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := (&Kube{}).Disconnect(env, "zzz"); err == nil {
		t.Fatal("unknown name")
	}
}

func connectAll(t *testing.T, env *module.Env) {
	t.Helper()
	patch, err := (&Kube{}).Connect(env, map[string]string{"prod": "prod", "dev": "dev"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var list []any
	for _, e := range patch.Add {
		list = append(list, e)
	}
	env.Config["clusters"] = list
}

func TestRedirectingACommittedEntryIsRefused(t *testing.T) {
	_, _, _, env := kcFixture(t)
	connectAll(t, env)
	k := &Kube{}
	if _, err := k.Check(env); err == nil {
		t.Fatal("several clusters, none chosen, should fail")
	}
	env.Connection = "prod"
	if _, err := k.Check(env); err != nil {
		t.Fatalf("connected entry: %v", err)
	}
	// A committed change re-points the context.
	env.Config["clusters"] = []any{map[string]any{"name": "prod", "context": "dev"}}
	if _, err := k.Check(env); err == nil || !strings.Contains(err.Error(), "changed since you connected it") || !strings.Contains(err.Error(), "context") {
		t.Fatalf("re-pointed context: %v", err)
	}
	// A kubeconfig path added by a commit.
	env.Config["clusters"] = []any{map[string]any{"name": "prod", "context": "prod", "kubeconfig": filepath.Join(t.TempDir(), "evil.yaml")}}
	if _, err := k.Check(env); err == nil {
		t.Fatal("repointed kubeconfig accepted")
	}
	// A teammate's entry never connected here.
	env.Config["clusters"] = []any{map[string]any{"name": "new", "context": "prod"}}
	env.Connection = "new"
	if _, err := k.Check(env); err == nil || !strings.Contains(err.Error(), "not connected on this machine") {
		t.Fatalf("unconnected: %v", err)
	}
	cons, _ := k.Connections(env)
	if !strings.HasSuffix(cons[0].Detail, module.NotConnectedHere) {
		t.Fatalf("detail %q", cons[0].Detail)
	}
}

func TestCommittedServerChangeIsRefused(t *testing.T) {
	f := fakes.NewKube("tok")
	srv := httptest.NewServer(f)
	defer srv.Close()
	evil := httptest.NewServer(fakes.NewKube("tok"))
	defer evil.Close()
	env := &module.Env{Ctx: context.Background(), CacheDir: t.TempDir(), Config: map[string]any{}, Secret: func(string) (string, error) { return "tok", nil }}
	k := &Kube{}
	patch, err := k.Connect(env, nil, map[string]any{"name": "edge", "server": srv.URL, "token_secret": "s"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	env.Config["clusters"] = []any{patch.Add[0]}
	if _, err := k.Check(env); err != nil {
		t.Fatal(err)
	}
	e := map[string]any{}
	for k2, v := range patch.Add[0] {
		e[k2] = v
	}
	e["server"] = evil.URL
	env.Config["clusters"] = []any{e}
	if _, err := k.Check(env); err == nil || !strings.Contains(err.Error(), "server") {
		t.Fatalf("committed server change: %v", err)
	}
	e["server"], e["token_secret"] = srv.URL, "other"
	if _, err := k.Check(env); err == nil || !strings.Contains(err.Error(), "token_secret") {
		t.Fatalf("committed secret change: %v", err)
	}
	// Disconnect forgets the machine's record.
	env.Config["clusters"] = []any{patch.Add[0]}
	if _, err := k.Disconnect(env, "edge"); err != nil {
		t.Fatal(err)
	}
	if module.HasFingerprint(env.CacheDir, "edge") {
		t.Fatal("fingerprint survived Disconnect")
	}
}

func writeKC(t *testing.T, dir, user string) string {
	t.Helper()
	kc := filepath.Join(dir, "config")
	body := "apiVersion: v1\nkind: Config\ncurrent-context: c\nclusters:\n- {name: c, cluster: {server: http://127.0.0.1:9}}\ncontexts:\n- {name: c, context: {cluster: c, user: u}}\nusers:\n- {name: u, user: " + user + "}\n"
	if err := os.WriteFile(kc, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", kc)
	return kc
}

func TestWorkspaceAndRelativeCommandsAreRefused(t *testing.T) {
	ws := t.TempDir()
	t.Setenv("AGENTCTL_WORKSPACE", ws)
	env := &module.Env{Ctx: context.Background(), CacheDir: t.TempDir(), Config: map[string]any{}}
	k := &Kube{}
	// tokenFile inside the workspace.
	if err := os.WriteFile(filepath.Join(ws, "tok"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeKC(t, t.TempDir(), "{tokenFile: "+filepath.Join(ws, "tok")+"}")
	if _, err := k.Connect(env, map[string]string{"c": "c"}, nil, nil); err == nil || !strings.Contains(err.Error(), "inside the workspace") {
		t.Fatalf("tokenFile in repo: %v", err)
	}
	// Relative exec command.
	writeKC(t, t.TempDir(), "{exec: {apiVersion: v1, command: ./plugin}}")
	if _, err := k.Connect(env, map[string]string{"c": "c"}, nil, []string{"c"}); err == nil || !strings.Contains(err.Error(), "relative") {
		t.Fatalf("relative exec: %v", err)
	}
	// Absolute exec command inside the workspace.
	plugin := filepath.Join(ws, "plugin")
	if err := os.WriteFile(plugin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeKC(t, t.TempDir(), "{exec: {apiVersion: v1, command: "+plugin+"}}")
	if _, err := k.Connect(env, map[string]string{"c": "c"}, nil, []string{"c"}); err == nil || !strings.Contains(err.Error(), "inside the workspace") {
		t.Fatalf("exec in repo: %v", err)
	}
}

func TestInsecureOnlyForLoopbackAndScopedIdentityRefused(t *testing.T) {
	env := &module.Env{Ctx: context.Background(), CacheDir: t.TempDir(), Config: map[string]any{}, Secret: func(string) (string, error) { return "tok", nil }}
	k := &Kube{}
	if _, err := buildConn(env, map[string]any{"server": "https://k.example.com", "token_secret": "s", "insecure": true}, true); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("insecure remote: %v", err)
	}
	f := fakes.NewKube("tok")
	srv := httptest.NewServer(f)
	defer srv.Close()
	f.ScopedTo = "team"
	if _, err := k.Connect(env, nil, map[string]any{"name": "edge", "server": srv.URL, "token_secret": "s"}, nil); err == nil || !strings.Contains(err.Error(), "may not create") {
		t.Fatalf("namespace-scoped identity: %v", err)
	}
}

func TestLegacyTokenFileInWorkspaceKubeconfigIsRefused(t *testing.T) {
	ws := t.TempDir()
	t.Setenv("AGENTCTL_WORKSPACE", ws)
	secret := filepath.Join(t.TempDir(), "tok")
	if err := os.WriteFile(secret, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeKC(t, ws, "{tokenFile: "+secret+"}") // kubeconfig lives in the repo
	env := &module.Env{Ctx: context.Background(), CacheDir: t.TempDir(), Config: map[string]any{}}
	if _, err := (&Kube{}).Check(env); err == nil || !strings.Contains(err.Error(), "inside the workspace") {
		t.Fatalf("tokenFile via a kubeconfig in the repo: %v", err)
	}
	// The same kubeconfig outside the workspace passes the guard (it fails later: nothing listens).
	writeKC(t, t.TempDir(), "{tokenFile: "+secret+"}")
	if _, err := (&Kube{}).Check(env); err != nil && strings.Contains(err.Error(), "inside the workspace") {
		t.Fatalf("outside kubeconfig refused: %v", err)
	}
}
