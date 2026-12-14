package app

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// fakeDocker installs a docker CLI stand-in that records `run` arguments and
// the env-file, and reports the container as running afterwards.
func fakeDocker(t *testing.T) (argsFile, envCopy string) {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("needs a shell script as the docker CLI")
	}
	dir, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	argsFile, envCopy = filepath.Join(dir, "args"), filepath.Join(dir, "env")
	script := `#!/bin/sh
case "$1" in
version) echo 1 ;;
image) echo ` + goruntime.GOARCH + ` ;;
rm) rm -f "$0.up" ;;
inspect) if [ -f "$0.up" ]; then echo running; else echo "Error: No such object" >&2; exit 1; fi ;;
run)
  shift
  printf '%s\n' "$@" > '` + argsFile + `'
  while [ $# -gt 0 ]; do [ "$1" = "--env-file" ] && cp "$2" '` + envCopy + `'; shift; done
  touch "$0.up"; echo abcdef0123456789 ;;
*) ;;
esac
`
	bin := filepath.Join(dir, "docker")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTCTL_DOCKER", bin)
	return argsFile, envCopy
}

func dockerBot(t *testing.T, a *App) {
	t.Helper()
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "dbot", Kind: "custom", Runtime: model.Runtime{Type: "docker", Image: "alpine:3", Command: []string{"sleep", "60"}}}); err != nil {
		t.Fatal(err)
	}
}

func TestDockerAgentWithoutListenerUnchanged(t *testing.T) {
	argsFile, envFile := fakeDocker(t)
	a := shortApp(t)
	var notes []string
	a.Notice = func(m string) { notes = append(notes, m) }
	dockerBot(t, a)
	ag, err := a.StartAgent("dbot")
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "control.listen") {
		t.Fatalf("want exactly one hint about control.listen, got %q", notes)
	}
	args, _ := os.ReadFile(argsFile)
	env, _ := os.ReadFile(envFile)
	if strings.Contains(string(args), "--add-host") || strings.Contains(string(env), "AGENTCTL_CONTROL") || strings.Contains(string(env), "AGENTCTL_AGENT_TOKEN") {
		t.Fatalf("docker agent changed without a listener:\nargs %s\nenv %s", args, env)
	}
	if _, err := os.Stat(filepath.Join(a.WS.LocalPath("agents", ag.ID, "credentials"), control.TokenFile)); err == nil {
		t.Fatal("token file written without a listener")
	}
}

func TestDockerAgentOverTLS(t *testing.T) {
	argsFile, envFile := fakeDocker(t)
	a := shortApp(t)
	var notes []string
	a.Notice = func(m string) { notes = append(notes, m) }
	if err := a.WS.UpdateControl(func(c *workspace.ControlConfig) error { c.Listen = ":7443"; return nil }); err != nil {
		t.Fatal(err)
	}
	dockerBot(t, a)
	ag, err := a.StartAgent("dbot")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.StopAgent("dbot") })
	if len(notes) != 0 {
		t.Fatalf("unexpected notices %q", notes)
	}
	cred := a.WS.LocalPath("agents", ag.ID, "credentials")
	tok := tokenOf(t, a, ag)
	if id, ok := a.ControlTokens().Verify(tok); !ok || id != ag.ID {
		t.Fatalf("token not registered: %v %v", id, ok)
	}
	caPEM, err := os.ReadFile(filepath.Join(cred, control.CAFile))
	if err != nil {
		t.Fatal(err)
	}
	want, _ := a.CertStore().ReadCAPEM()
	if string(caPEM) != string(want) || strings.Contains(string(caPEM), "PRIVATE") {
		t.Fatal("credentials folder does not hold exactly the CA certificate")
	}
	if goruntime.GOOS != "windows" {
		if st, _ := os.Stat(filepath.Join(cred, control.TokenFile)); st.Mode().Perm() != 0o644 {
			t.Errorf("docker token file mode = %v", st.Mode().Perm())
		}
	}
	envBody, _ := os.ReadFile(envFile)
	for _, w := range []string{
		"AGENTCTL_CONTROL_URL=tls://host.docker.internal:7443\n",
		"AGENTCTL_CONTROL_CA=/run/agentctl/control-ca.pem\n",
		"AGENTCTL_AGENT_TOKEN_FILE=/run/agentctl/control-token\n",
	} {
		if !strings.Contains(string(envBody), w) {
			t.Errorf("env file lacks %q:\n%s", w, envBody)
		}
	}
	if strings.Contains(string(envBody), tok) {
		t.Error("the token itself is in the container env")
	}
	args, _ := os.ReadFile(argsFile)
	if goruntime.GOOS == "linux" && !strings.Contains(string(args), "--add-host\nhost.docker.internal:host-gateway") {
		t.Errorf("no --add-host on linux:\n%s", args)
	}
	// A refresh keeps the CA and token files (credential cleanup must not drop them).
	if _, _, err := a.RefreshRunning(false); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{control.CAFile, control.TokenFile} {
		if _, err := os.Stat(filepath.Join(cred, f)); err != nil {
			t.Errorf("refresh removed %s", f)
		}
	}
	// Rotation covers docker agents.
	ok, err := a.RotateToken(ag, time.Minute)
	if err != nil || !ok {
		t.Fatalf("rotate = %v %v", ok, err)
	}
	if tok2 := tokenOf(t, a, ag); tok2 == tok {
		t.Fatal("token not rotated")
	} else if _, ok := a.ControlTokens().Verify(tok2); !ok {
		t.Fatal("new token not valid")
	}
	if _, ok := a.ControlTokens().Verify(tok); !ok {
		t.Fatal("old token should work during grace")
	}
	// Stop revokes.
	cur := tokenOf(t, a, ag)
	if err := a.StopAgent("dbot"); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.ControlTokens().Verify(cur); ok {
		t.Fatal("token valid after stop")
	}
	if _, ok := a.ControlTokens().Verify(tok); ok {
		t.Fatal("grace token valid after stop")
	}
}

func TestDockerAgentGetsBYOCA(t *testing.T) {
	fakeDocker(t)
	a := shortApp(t)
	// "Your" certificate and CA come from a separate store.
	mine := &control.CertStore{Dir: filepath.Join(filepath.Dir(a.WS.Dir), "mine")}
	if _, err := mine.Certificate(); err != nil {
		t.Fatal(err)
	}
	set := func(ca string) {
		if err := a.WS.UpdateControl(func(c *workspace.ControlConfig) error {
			c.Listen, c.TLSCert, c.TLSKey, c.TLSCA = ":7443", filepath.Join(mine.Dir, "server.pem"), filepath.Join(mine.Dir, "server-key.pem"), ca
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	set("")
	dockerBot(t, a)
	if _, err := a.StartAgent("dbot"); err == nil || !strings.Contains(err.Error(), "tls_ca") {
		t.Fatalf("BYO cert without its CA must refuse, got %v", err)
	}
	set(mine.CAPath())
	ag, err := a.StartAgent("dbot")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.StopAgent("dbot") })
	got, _ := os.ReadFile(filepath.Join(a.WS.LocalPath("agents", ag.ID, "credentials"), control.CAFile))
	want, _ := mine.ReadCAPEM()
	if string(got) != string(want) {
		t.Fatal("docker agent did not get the CA of the bring-your-own certificate")
	}
}
