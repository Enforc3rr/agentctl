package gcp

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/fakes"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// gcloudFixture writes two gcloud configurations (prod -> proj-prod,
// dev -> proj-dev) and a fake gcloud first on PATH that prints
// "tok-<configuration>" and logs its arguments.
func gcloudFixture(t *testing.T) (*fakes.GCP, *module.Env, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell fake gcloud")
	}
	root := t.TempDir()
	cdir := filepath.Join(root, "gcloud")
	if err := os.MkdirAll(filepath.Join(cdir, "configurations"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(cdir, "configurations", "config_"+name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("prod", "[core]\nproject = proj-prod\naccount = me@acme.test\n[compute]\nzone = x\n")
	write("dev", "# comment\n[core]\naccount = dev@acme.test\nproject = proj-dev\n")
	write("empty", "[core]\naccount = x@acme.test\n")
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	logf := filepath.Join(root, "gcloud.log")
	script := "#!/bin/sh\necho \"$@|SECRET=$AGENTCTL_SECRET_X\" >> " + logf + "\n" +
		"[ \"$1 $2\" = \"auth print-access-token\" ] && [ \"$3\" = \"--configuration\" ] || exit 2\necho \"tok-$4\"\n"
	if err := os.WriteFile(filepath.Join(bin, "gcloud"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CLOUDSDK_CONFIG", cdir)
	t.Setenv("AGENTCTL_SECRET_X", "leak")

	f := fakes.NewGCP()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	env := &module.Env{Ctx: context.Background(), CacheDir: t.TempDir(), Config: map[string]any{
		"iam_endpoint": srv.URL, "crm_endpoint": srv.URL, "iamcredentials_endpoint": srv.URL,
	}}
	return f, env, logf
}

func TestDiscoverGcloudConfigurations(t *testing.T) {
	_, env, logf := gcloudFixture(t)
	env.Config["projects"] = []any{map[string]any{"name": "d", "project": "proj-dev", "configuration": "dev"}}
	step, err := (&GCP{}).Discover(env)
	if err != nil {
		t.Fatal(err)
	}
	if len(step.Candidates) != 3 || len(step.Manual) != 3 {
		t.Fatalf("step %+v", step)
	}
	for _, c := range step.Candidates {
		if !c.Consent {
			t.Fatalf("%s must be Consent", c.ID)
		}
		switch c.ID {
		case "prod":
			if c.Columns[1] != "proj-prod" || c.Columns[2] != "me@acme.test" || c.Connected {
				t.Fatalf("prod %+v", c)
			}
		case "dev":
			if !c.Connected {
				t.Fatal("dev should be connected")
			}
		case "empty":
			if c.Warning == "" {
				t.Fatal("empty configuration needs a warning")
			}
		}
	}
	if _, err := os.Stat(logf); err == nil {
		t.Fatal("Discover ran gcloud")
	}
}

func TestConnectConfigurationsAndRouting(t *testing.T) {
	f, env, logf := gcloudFixture(t)
	g := &GCP{}
	patch, err := g.Connect(env, map[string]string{"prod": "prod", "dev": "dev"}, nil, []string{"prod", "dev"})
	if err != nil {
		t.Fatal(err)
	}
	if patch.Key != "projects" || len(patch.Add) != 2 || len(patch.Checked) != 2 {
		t.Fatalf("patch %+v", patch)
	}
	if len(f.Tested) != 2 || !strings.Contains(f.Tested[0], "iam.serviceAccounts.create,resourcemanager.projects.setIamPolicy") {
		t.Fatalf("tested %v", f.Tested)
	}
	log, _ := os.ReadFile(logf)
	if !strings.Contains(string(log), "auth print-access-token --configuration prod|SECRET=\n") {
		t.Fatalf("gcloud log (must not see agentctl variables): %q", log)
	}
	var list []any
	for _, e := range patch.Add {
		list = append(list, e)
	}
	env.Config["projects"] = list

	tg := tgtRoles("roles/viewer")
	tg.Role.Spec["connection"] = "dev"
	if _, _, err := g.Bind(env, tg, false); err != nil {
		t.Fatal(err)
	}
	if len(f.SAs["proj-dev"]) != 1 || len(f.SAs["proj-prod"]) != 0 {
		t.Fatalf("spec.connection routing: %v", f.SAs)
	}
	// env.Connection, and the spec project still overrides the connection's.
	env.Connection = "prod"
	tg2 := tgtRoles("roles/viewer")
	if _, _, err := g.Bind(env, tg2, false); err != nil {
		t.Fatal(err)
	}
	if len(f.SAs["proj-prod"]) != 1 {
		t.Fatalf("env.Connection routing: %v", f.SAs)
	}
	tg3 := tgtRoles("roles/viewer")
	tg3.Role.Spec["project"] = "proj-other"
	if _, _, err := g.Bind(env, tg3, false); err != nil {
		t.Fatal(err)
	}
	if len(f.SAs["proj-other"]) != 1 {
		t.Fatalf("spec project override: %v", f.SAs)
	}
	env.Connection = ""
	if _, _, err := g.Bind(env, tgtRoles("roles/viewer"), true); err == nil || !strings.Contains(err.Error(), "several") {
		t.Fatalf("ambiguous: %v", err)
	}
	tg.Role.Spec["connection"] = "zzz"
	if _, _, err := g.Bind(env, tg, true); err == nil {
		t.Fatal("unknown connection accepted")
	}
}

func TestConnectRefusals(t *testing.T) {
	f, env, logf := gcloudFixture(t)
	g := &GCP{}
	if _, err := g.Connect(env, map[string]string{"prod": "prod"}, nil, nil); err == nil || !strings.Contains(err.Error(), "consent") {
		t.Fatalf("no consent: %v", err)
	}
	if _, err := os.Stat(logf); err == nil {
		t.Fatal("gcloud ran without consent")
	}
	f.DeniedPerms = map[string]bool{"resourcemanager.projects.setIamPolicy": true}
	if _, err := g.Connect(env, map[string]string{"prod": "prod"}, nil, []string{"prod"}); err == nil || !strings.Contains(err.Error(), "setIamPolicy") {
		t.Fatalf("missing permission: %v", err)
	}
	f.DeniedPerms = nil
	if _, err := g.Connect(env, map[string]string{"empty": "empty"}, nil, []string{"empty"}); err == nil || !strings.Contains(err.Error(), "no project") {
		t.Fatalf("no project: %v", err)
	}
	if _, err := g.Connect(env, map[string]string{"../x": "x"}, nil, []string{"../x"}); err == nil {
		t.Fatal("bad configuration id accepted")
	}
	if _, err := g.Connect(env, map[string]string{"prod": "default"}, nil, []string{"prod"}); err == nil {
		t.Fatal("reserved name accepted")
	}
}

func TestConnectManualToken(t *testing.T) {
	f, env := setup(t)
	delete(env.Config, "project")
	delete(env.Config, "access_token_env")
	g := &GCP{}
	patch, err := g.Connect(env, nil, map[string]any{"name": "ci", "project": "proj-ci", "access_token_env": "AGENTCTL_FAKE_GCP_TOKEN"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if patch.Add[0]["access_token_env"] != "AGENTCTL_FAKE_GCP_TOKEN" || len(f.Tested) != 1 {
		t.Fatalf("%+v %v", patch, f.Tested)
	}
	env.Config["projects"] = []any{patch.Add[0]}
	if _, _, err := g.Bind(env, tgtRoles("roles/viewer"), false); err != nil {
		t.Fatal(err)
	}
	if len(f.SAs["proj-ci"]) != 1 {
		t.Fatalf("%v", f.SAs)
	}
	f.Token = "rotated"
	if _, err := g.Connect(env, nil, map[string]any{"name": "ci2", "project": "p", "access_token_env": "AGENTCTL_FAKE_GCP_TOKEN"}, nil); err == nil {
		t.Fatal("rejected token accepted")
	}
	if _, err := g.Connect(env, nil, map[string]any{"name": "ci3", "project": "p"}, nil); err == nil {
		t.Fatal("missing env accepted")
	}
}

func TestLegacyConfigIsOneConnection(t *testing.T) {
	f, env := setup(t)
	g := &GCP{}
	cons, err := g.Connections(env)
	if err != nil || len(cons) != 1 || cons[0].Name != "default" || g.ConnectionField() != "connection" {
		t.Fatalf("%+v %v", cons, err)
	}
	env.Connection = "default"
	if _, _, err := g.Bind(env, tgtRoles("roles/viewer"), false); err != nil {
		t.Fatal(err)
	}
	if len(f.SAs["proj-1"]) != 1 {
		t.Fatal("legacy bind failed")
	}
	env.Connection = "other"
	if _, _, err := g.Bind(env, tgtRoles("roles/viewer"), true); err == nil {
		t.Fatal("unknown connection on legacy config accepted")
	}
	if _, err := g.Disconnect(env, "default"); err == nil {
		t.Fatal("legacy disconnect should explain")
	}
	env.Config["projects"] = []any{map[string]any{"name": "a", "project": "p"}}
	p, err := g.Disconnect(env, "a")
	if err != nil || p.Key != "projects" || p.Remove[0] != "a" {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestGcloudConfigurationNameIsValidated(t *testing.T) {
	if _, err := gcloudToken(context.Background(), "gcloud", "--account=x"); err == nil {
		t.Fatal("flag-like configuration accepted")
	}
}

func TestConsentIsPerMachineAndConfigNameValidated(t *testing.T) {
	_, env, _ := gcloudFixture(t)
	g := &GCP{}
	patch, err := g.Connect(env, map[string]string{"prod": "prod"}, nil, []string{"prod"})
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(env.CacheDir, "connection-fingerprints.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("consent file %v %v", fi, err)
	}
	env.Config["projects"] = []any{patch.Add[0]}
	if _, err := g.Check(env); err != nil {
		t.Fatalf("consented machine: %v", err)
	}
	// Machine B: a different CacheDir has no consent, and gcloud must not run.
	b := *env
	b.CacheDir = t.TempDir()
	if _, err := g.Check(&b); err == nil || !strings.Contains(err.Error(), "was not connected on this machine") {
		t.Fatalf("consent carried over: %v", err)
	}
	// A committed configuration name that looks like a flag is refused.
	env.Config["projects"] = []any{map[string]any{"name": "x", "project": "p", "configuration": "-account=evil"}}
	if _, err := g.Check(env); err == nil || !strings.Contains(err.Error(), "invalid gcloud configuration") {
		t.Fatalf("flag-like name: %v", err)
	}
	if _, err := g.Connect(env, map[string]string{"-x": "x"}, nil, []string{"-x"}); err == nil {
		t.Fatal("flag-like pick accepted")
	}
}

func connectProd(t *testing.T, env *module.Env) map[string]any {
	t.Helper()
	patch, err := (&GCP{}).Connect(env, map[string]string{"prod": "prod"}, nil, []string{"prod"})
	if err != nil {
		t.Fatal(err)
	}
	env.Config["projects"] = []any{patch.Add[0]}
	return patch.Add[0]
}

func TestCommittedRedirectsAreRefused(t *testing.T) {
	_, env, logf := gcloudFixture(t)
	g := &GCP{}
	entry := connectProd(t, env)
	if _, err := g.Check(env); err != nil {
		t.Fatalf("connected: %v", err)
	}
	// A changed project in the committed entry.
	e2 := map[string]any{"name": "prod", "project": "other-proj", "configuration": "prod"}
	env.Config["projects"] = []any{e2}
	if _, err := g.Check(env); err == nil || !strings.Contains(err.Error(), "changed since you connected it") || !strings.Contains(err.Error(), "project") {
		t.Fatalf("project change: %v", err)
	}
	env.Config["projects"] = []any{entry}
	// A changed endpoint: the gcloud token must not follow it.
	os.Remove(logf)
	env.Config["crm_endpoint"] = "https://crm.googleapis.com"
	if _, err := g.Check(env); err == nil || !strings.Contains(err.Error(), "crm_endpoint") {
		t.Fatalf("endpoint change: %v", err)
	}
	if _, err := os.Stat(logf); err == nil {
		t.Fatal("gcloud ran before the fingerprint check")
	}
	env.Config["crm_endpoint"] = "https://evil.example.com"
	// Even connecting cannot send the token to a non-Google https endpoint.
	if _, err := g.Connect(env, map[string]string{"dev": "dev"}, nil, []string{"dev"}); err == nil || !strings.Contains(err.Error(), "googleapis.com") {
		t.Fatalf("token to evil endpoint: %v", err)
	}
	if _, err := os.Stat(logf); err == nil {
		t.Fatal("gcloud ran for a refused destination")
	}
}

func TestNotConnectedHereAndDisconnect(t *testing.T) {
	_, env, _ := gcloudFixture(t)
	g := &GCP{}
	env.Config["projects"] = []any{map[string]any{"name": "team", "project": "p", "configuration": "prod"}}
	cons, _ := g.Connections(env)
	if !strings.HasSuffix(cons[0].Detail, module.NotConnectedHere) {
		t.Fatalf("detail %q", cons[0].Detail)
	}
	if _, err := g.Check(env); err == nil || !strings.Contains(err.Error(), "not connected on this machine") {
		t.Fatalf("teammate's entry: %v", err)
	}
	connectProd(t, env)
	if module.HasFingerprint(env.CacheDir, "team") {
		t.Fatal("unexpected record")
	}
	if !module.HasFingerprint(env.CacheDir, "prod") {
		t.Fatal("no record after connect")
	}
	if _, err := g.Disconnect(env, "prod"); err != nil {
		t.Fatal(err)
	}
	if module.HasFingerprint(env.CacheDir, "prod") {
		t.Fatal("record survived Disconnect")
	}
}

func TestGcloudStderrIsNotShownAndWorkspaceGcloudRefused(t *testing.T) {
	_, env, _ := gcloudFixture(t)
	// A gcloud that fails and prints a secret on stderr.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gcloud"), []byte("#!/bin/sh\necho 'leak-me-ya29.token' >&2\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := (&GCP{}).Connect(env, map[string]string{"prod": "prod"}, nil, []string{"prod"})
	var fx *module.FixError
	if err == nil || strings.Contains(err.Error(), "leak-me") || !errors.As(err, &fx) || fx.Problem != "gcloud could not sign in with configuration prod." ||
		strings.Contains(fx.Problem, "exit code") {
		t.Fatalf("stderr handling: %v", err)
	}
	// prod is not the active configuration here, so the login names it
	if got := strings.Join(fx.Command, " "); got != "gcloud auth login --configuration prod" && got != "gcloud auth login" {
		t.Fatalf("command %q", got)
	}
	// A gcloud inside the workspace is refused.
	t.Setenv("AGENTCTL_WORKSPACE", bin)
	if _, err := (&GCP{}).Connect(env, map[string]string{"prod": "prod"}, nil, []string{"prod"}); err == nil || !strings.Contains(err.Error(), "inside the workspace") {
		t.Fatalf("workspace gcloud: %v", err)
	}
}

func TestProjectMustExistForTheToken(t *testing.T) {
	f, env, _ := gcloudFixture(t)
	f.Projects = map[string]bool{"proj-prod": true}
	g := &GCP{}
	if _, err := g.Connect(env, map[string]string{"dev": "dev"}, nil, []string{"dev"}); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("unknown project: %v", err)
	}
	if _, err := g.Connect(env, map[string]string{"prod": "prod"}, nil, []string{"prod"}); err != nil {
		t.Fatal(err)
	}
	if len(f.Tested) != 1 || !strings.HasPrefix(f.Tested[0], "proj-prod:") {
		t.Fatalf("tested %v", f.Tested)
	}
}

func TestAnyTokenStaysOnGoogleOrLoopback(t *testing.T) {
	_, env := setup(t) // legacy config with access_token_env, endpoints on loopback
	if _, err := (&GCP{}).Check(env); err != nil {
		t.Fatal(err)
	}
	env.Config["crm_endpoint"] = "https://evil.example.com"
	if _, err := (&GCP{}).Check(env); err == nil || !strings.Contains(err.Error(), "googleapis.com") {
		t.Fatalf("legacy token to a committed endpoint: %v", err)
	}
	env.Config["crm_endpoint"] = "https://cloudresourcemanager.googleapis.com"
	env.Config["iam_endpoint"] = "http://iam.googleapis.com" // not https
	if _, err := (&GCP{}).Check(env); err == nil {
		t.Fatal("plain http to Google accepted")
	}
}

func TestGcloudThatExitsSilentlyGivesAFixNotTheRawError(t *testing.T) {
	_, env, _ := gcloudFixture(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "gcloud"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err := (&GCP{}).Connect(env, map[string]string{"dev": "dev"}, nil, []string{"dev"})
	var fx *module.FixError
	if !errors.As(err, &fx) || !strings.Contains(strings.Join(fx.Command, " "), "gcloud auth login") || strings.Contains(err.Error(), "failed (exit code") {
		t.Fatalf("%v", err)
	}
	if loginCommand("zzz-not-active")[len(loginCommand("zzz-not-active"))-1] != "zzz-not-active" {
		t.Fatal("a configuration that is not the active one must be named")
	}
	if got := loginCommand(activeConfiguration()); len(got) != 3 {
		t.Fatalf("active one is not named: %v", got)
	}
}

func TestMissingGcloudHasItsOwnSentence(t *testing.T) {
	_, env, _ := gcloudFixture(t)
	t.Setenv("PATH", t.TempDir())
	_, err := (&GCP{}).Connect(env, map[string]string{"dev": "dev"}, nil, []string{"dev"})
	var fx *module.FixError
	if !errors.As(err, &fx) || !strings.Contains(fx.Problem, "gcloud is not installed") || len(fx.Command) != 0 {
		t.Fatalf("%v", err)
	}
}
