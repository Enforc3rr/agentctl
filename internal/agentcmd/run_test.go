package agentcmd

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeGcloud writes a fake gcloud that records its argv and environment in
// out and prints what the script body says. Never the real gcloud.
func fakeGcloud(t *testing.T, body string) (binDir, out string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake programs are shell scripts")
	}
	root := t.TempDir()
	binDir, out = filepath.Join(root, "bin"), filepath.Join(root, "out")
	for _, d := range []string{binDir, out} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > " + out + "/argv\nenv > " + out + "/env\npwd > " + out + "/pwd\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(binDir, "gcloud"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return binDir, out
}

type runEnv struct {
	r      *Runner
	out    string
	cred   string
	bin    string
	forbid string
}

func newRunEnv(t *testing.T, body string) *runEnv {
	t.Helper()
	bin, out := fakeGcloud(t, body)
	cred := t.TempDir()
	if err := os.WriteFile(filepath.Join(cred, "tok"), []byte("secret-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	rules := gcpRules(t)
	rules.CredDir = cred
	rules.Modules["gcp"] = ModuleEnv{
		Env: map[string]string{
			"CLOUDSDK_AUTH_ACCESS_TOKEN_FILE": "${AGENTCTL_CREDENTIALS_DIR}/tok",
			"CLOUDSDK_CONFIG":                 "${AGENTCTL_SCRATCH_DIR}/gcloud",
			"CLOUDSDK_CORE_PROJECT":           "p",
		},
		Files: []string{"tok"}, Vars: map[string]string{"project": "p"}, Hint: "HINT: roles are not granted by command sets",
	}
	forbid := t.TempDir()
	rules.Forbidden = []string{forbid}
	return &runEnv{
		r: &Runner{Rules: rules, Timeout: 5 * time.Second, Environ: []string{
			"PATH=" + bin + ":/usr/bin:/bin",
			"HOME=/home/operator", "LANG=C.UTF-8",
			// the operator's own logins and agentctl's secrets: none may reach the program
			"GOOGLE_APPLICATION_CREDENTIALS=/home/operator/adc.json",
			"CLOUDSDK_CORE_ACCOUNT=operator@example.com", "CLOUDSDK_CONFIG=/home/operator/.config/gcloud",
			"CLOUDSDK_AUTH_ACCESS_TOKEN=operator-token", "CLOUDSDK_PYTHON=/tmp/evil",
			"AGENTCTL_AGENT_TOKEN=control-token", "ANTHROPIC_API_KEY=sk-ant-x", "AGENTCTL_LLM_API_KEY=k",
			"BASH_ENV=/tmp/evil", "LD_PRELOAD=/tmp/evil.so",
		}},
		out: out, cred: cred, bin: bin, forbid: forbid,
	}
}

func (e *runEnv) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.out, name))
	if err != nil {
		t.Fatalf("the program did not run (%s missing): %v", name, err)
	}
	return string(b)
}

func (e *runEnv) ran() bool { _, err := os.Stat(filepath.Join(e.out, "argv")); return err == nil }

func TestRunnerRunsWithACleanEnvironment(t *testing.T) {
	e := newRunEnv(t, "echo 'NAME ZONE'")
	res := e.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "describe", "--zone", "z-1", "web-1"})
	if res.IsError || !strings.Contains(res.Text, "NAME ZONE") {
		t.Fatalf("%+v", res)
	}
	if got := e.read(t, "argv"); got != "compute\ninstances\ndescribe\n--zone=z-1\nweb-1\n" {
		t.Fatalf("argv %q", got)
	}
	env := e.read(t, "env")
	for _, bad := range []string{"operator", "adc.json", "control-token", "sk-ant", "AGENTCTL_", "evil", "BASH_ENV", "LD_PRELOAD", "CLOUDSDK_PYTHON", "CLOUDSDK_CORE_ACCOUNT", "GOOGLE_APPLICATION"} {
		if strings.Contains(env, bad) {
			t.Errorf("the program's environment has %q:\n%s", bad, env)
		}
	}
	for _, want := range []string{"CLOUDSDK_AUTH_ACCESS_TOKEN_FILE=" + e.cred + "/tok", "CLOUDSDK_CORE_PROJECT=p", "LANG=C.UTF-8"} {
		if !strings.Contains(env, want) {
			t.Errorf("missing %q in:\n%s", want, env)
		}
	}
	pwd := strings.TrimSpace(e.read(t, "pwd"))
	if !strings.Contains(env, "CLOUDSDK_CONFIG="+pwd+"/gcloud") || !strings.Contains(env, "HOME="+pwd) {
		t.Errorf("not a private scratch folder (%s):\n%s", pwd, env)
	}
	if _, err := os.Stat(pwd); err == nil {
		t.Errorf("the scratch folder %s was not removed", pwd)
	}
}

func TestRunnerNeverFallsBackToTheOperator(t *testing.T) {
	e := newRunEnv(t, "echo hi")
	// no token file
	if err := os.Remove(filepath.Join(e.cred, "tok")); err != nil {
		t.Fatal(err)
	}
	res := e.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "list"})
	if !res.IsError || !strings.Contains(res.Text, "no usable credentials") || !strings.Contains(res.Text, "never falls back") || e.ran() {
		t.Fatalf("ran=%v %+v", e.ran(), res)
	}
	// an empty token file
	if err := os.WriteFile(filepath.Join(e.cred, "tok"), []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if res = e.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "list"}); !res.IsError || e.ran() {
		t.Fatalf("empty token: ran=%v %+v", e.ran(), res)
	}
	// a token file that is a link
	if err := os.Remove(filepath.Join(e.cred, "tok")); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other")
	_ = os.WriteFile(other, []byte("x"), 0o600)
	if err := os.Symlink(other, filepath.Join(e.cred, "tok")); err != nil {
		t.Skip("no symlinks")
	}
	if res = e.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "list"}); !res.IsError || e.ran() {
		t.Fatalf("link: ran=%v %+v", e.ran(), res)
	}
	// a module with no credentials at all
	e2 := newRunEnv(t, "echo hi")
	e2.r.Rules.Modules["gcp"] = ModuleEnv{Vars: map[string]string{"project": "p"}}
	if res = e2.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "list"}); !res.IsError || e2.ran() {
		t.Fatalf("no credentials: ran=%v %+v", e2.ran(), res)
	}
}

func TestRunnerRefusesWithoutRunning(t *testing.T) {
	e := newRunEnv(t, "echo hi")
	res := e.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "delete", "web-1"})
	if !res.IsError || !strings.HasPrefix(res.Text, "not an allowed command") || e.ran() {
		t.Fatalf("ran=%v %+v", e.ran(), res)
	}
}

func TestRunnerRefusesAProgramInAForbiddenFolder(t *testing.T) {
	e := newRunEnv(t, "echo hi")
	// the program lives in the agent's folder: refused, wherever PATH points
	if err := os.Rename(filepath.Join(e.bin, "gcloud"), filepath.Join(e.forbid, "gcloud")); err != nil {
		t.Fatal(err)
	}
	e.r.Environ = []string{"PATH=" + e.forbid} // not /usr/bin: CI machines have a real gcloud there
	res := e.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "list"})
	if !res.IsError || e.ran() {
		t.Fatalf("ran=%v %+v", e.ran(), res)
	}
	// also when the host resolved it (Programs) and a link points inside
	e2 := newRunEnv(t, "echo hi")
	link := filepath.Join(t.TempDir(), "gcloud")
	if err := os.Symlink(filepath.Join(e2.bin, "gcloud"), link); err != nil {
		t.Skip("no symlinks")
	}
	e2.r.Rules.Forbidden = []string{e2.bin}
	e2.r.Rules.Programs = map[string]string{"gcloud": link}
	if res = e2.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "list"}); !res.IsError || e2.ran() {
		t.Fatalf("link into a forbidden folder: ran=%v %+v", e2.ran(), res)
	}
	// relative PATH entries are never used
	e3 := newRunEnv(t, "echo hi")
	e3.r.Environ = []string{"PATH=bin:.:"}
	if res = e3.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "list"}); !res.IsError || e3.ran() {
		t.Fatalf("relative PATH: ran=%v %+v", e3.ran(), res)
	}
}

func TestRunnerUsesTheHostResolvedPath(t *testing.T) {
	e := newRunEnv(t, "echo resolved")
	p, err := e.r.Rules.Resolve("gcloud", e.r.Environ, runtime.GOOS)
	if err != nil || p != filepath.Join(e.bin, "gcloud") {
		t.Fatalf("%q %v", p, err)
	}
	e.r.Rules.Programs = map[string]string{"gcloud": p}
	e.r.Environ = []string{"PATH=/nonexistent"} // a different PATH at run time changes nothing
	if res := e.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "list"}); res.IsError || !strings.Contains(res.Text, "resolved") {
		t.Fatalf("%+v", res)
	}
}

func TestRunnerCapsOutputAndKillsOnTimeout(t *testing.T) {
	e := newRunEnv(t, "head -c 200000 /dev/zero | tr '\\0' 'a'")
	res := e.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "list"})
	if res.IsError || len(res.Text) > MaxOutput+200 || !strings.Contains(res.Text, "output cut") {
		t.Fatalf("len %d, error %v, tail %q", len(res.Text), res.IsError, res.Text[max(0, len(res.Text)-100):])
	}
	e2 := newRunEnv(t, "sleep 30")
	e2.r.Timeout = 300 * time.Millisecond
	start := time.Now()
	res = e2.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "list"})
	if !res.IsError || !strings.Contains(res.Text, "timed out") || time.Since(start) > 10*time.Second {
		t.Fatalf("%v %+v", time.Since(start), res)
	}
}

func TestRunnerFailureAddsTheHintOnlyForPermissionErrors(t *testing.T) {
	e := newRunEnv(t, "echo 'ERROR: (gcloud) PERMISSION_DENIED: 403' >&2; exit 1")
	res := e.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "list"})
	if !res.IsError || !strings.Contains(res.Text, "exit status 1") || !strings.Contains(res.Text, "HINT") {
		t.Fatalf("%+v", res)
	}
	e2 := newRunEnv(t, "echo 'boom' >&2; exit 2")
	res = e2.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "list"})
	if !res.IsError || strings.Contains(res.Text, "HINT") || !strings.Contains(res.Text, "exit status 2") {
		t.Fatalf("%+v", res)
	}
}

func TestRunnerStdinIsEmpty(t *testing.T) {
	e := newRunEnv(t, "cat > "+"/dev/null; echo done")
	if res := e.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "list"}); res.IsError {
		t.Fatalf("%+v", res)
	}
}

func TestResolveOnWindowsRefusesCmdScripts(t *testing.T) {
	r := &Rules{Version: RulesVersion, CredDir: "/c"}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gcloud.cmd"), []byte("@echo off"), 0o755); err != nil {
		t.Fatal(err)
	}
	// On any OS: a windows lookup never accepts .cmd or .bat, and explains why.
	_, err := r.Resolve("gcloud", []string{"PATH=" + dir}, "windows")
	if err == nil || !strings.Contains(err.Error(), "cmd.exe") {
		t.Fatalf("%v", err)
	}
	if _, err := r.checkProgramFor(filepath.Join(dir, "gcloud.cmd")); err == nil || !strings.Contains(err.Error(), "argument injection") {
		t.Fatalf("%v", err)
	}
}

// checkProgramFor is checkProgram as on Windows (used by tests on any OS).
func (r *Rules) checkProgramFor(p string) (string, error) {
	return (&Runner{Rules: r}).checkProgram(p, "gcloud", "windows")
}

func TestRunnerAuthFailureNamesTheAgentAndRefresh(t *testing.T) {
	for _, msg := range []string{
		"ERROR: (gcloud.compute.instances.list) HTTP 401 Unauthorized",
		"ERROR: invalid_grant: Token has been expired or revoked.",
		"UNAUTHENTICATED: Request had invalid authentication credentials.",
		"ERROR: Reauthentication failed.",
	} {
		e := newRunEnv(t, "echo '"+msg+"' >&2; exit 1")
		e.r.Rules.Agent = "vm-monitor"
		res := e.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "list"})
		if !res.IsError || !strings.Contains(res.Text, `"vm-monitor"`) || !strings.Contains(res.Text, "agentctl refresh") || !strings.Contains(res.Text, "renewed automatically") {
			t.Errorf("%q: %+v", msg, res)
		}
	}
	// a permission error is not an authentication error
	e := newRunEnv(t, "echo 'PERMISSION_DENIED: 403' >&2; exit 1")
	e.r.Rules.Agent = "vm-monitor"
	if res := e.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "list"}); strings.Contains(res.Text, "agentctl refresh") {
		t.Fatalf("%+v", res)
	}
}

func TestRunnerErrorsShownToTheAgentHaveNoHostPaths(t *testing.T) {
	e := newRunEnv(t, "echo ok")
	_ = os.Remove(filepath.Join(e.cred, "tok"))
	res := e.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "list"})
	if !res.IsError || strings.Contains(res.Text, e.cred) || strings.Contains(res.Text, string(filepath.Separator)+"tmp") {
		t.Fatalf("%+v", res)
	}
	e.r.Rules.CredDir = filepath.Join(e.cred, "nope")
	res = e.r.Run(context.Background(), []string{"gcloud", "compute", "instances", "list"})
	if !res.IsError || strings.Contains(res.Text, e.cred) {
		t.Fatalf("%+v", res)
	}
}

// The real gcloud exits 0 with "Listed 0 items" when its token is rejected or
// lacks a permission. That must be an error, not an empty list. The same words
// in the data (stdout) are not.
func TestRunnerExitZeroWithRefusedRequestsIsAnError(t *testing.T) {
	list := []string{"gcloud", "compute", "instances", "list"}
	warn := func(m string) string {
		return "echo 'WARNING: Some requests did not succeed.' >&2; echo ' - " + m + "' >&2; echo; echo 'Listed 0 items.' >&2"
	}
	e := newRunEnv(t, warn("Request had invalid authentication credentials. Expected OAuth 2 access token"))
	if res := e.r.Run(context.Background(), list); !res.IsError || !strings.Contains(res.Text, "not complete") || !strings.Contains(res.Text, "agentctl refresh") {
		t.Fatalf("rejected token: %+v", res)
	}
	e = newRunEnv(t, warn("Required compute.instances.list permission for projects/p"))
	if res := e.r.Run(context.Background(), list); !res.IsError || !strings.Contains(res.Text, "not complete") || !strings.Contains(res.Text, "HINT") {
		t.Fatalf("denied: %+v", res)
	}
	e = newRunEnv(t, "echo 'app log: 401 token expired, permission denied'")
	if res := e.r.Run(context.Background(), list); res.IsError {
		t.Fatalf("data that mentions an error: %+v", res)
	}
}
