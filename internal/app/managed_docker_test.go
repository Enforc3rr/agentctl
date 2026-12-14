package app

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/runtime"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

const testKey = "sk-test-SECRET-KEY-123"

// fakeELF writes the smallest ELF header debug/elf accepts, for goarch.
func fakeELF(t *testing.T, goarch string) string {
	t.Helper()
	h := make([]byte, 64)
	copy(h, "\x7fELF")
	h[4], h[5], h[6] = 2, 1, 1 // 64-bit, little endian, version
	h[16] = 2                  // ET_EXEC
	m := map[string]byte{"amd64": 0x3e, "arm64": 0xb7}[goarch]
	h[18] = m
	h[20] = 1
	h[52], h[54] = 64, 56 // ehsize, phentsize
	h[58] = 64            // shentsize
	p := filepath.Join(t.TempDir(), "agentctl-"+goarch)
	if err := os.WriteFile(p, h, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func dockerManagedApp(t *testing.T) (a *App, argsFile, envFile string) {
	t.Helper()
	argsFile, envFile = fakeDocker(t)
	a = shortApp(t)
	a.Version = "dev"
	a.AgentctlBinary = fakeELF(t, goruntime.GOARCH)
	if err := a.WS.UpdateControl(func(c *workspace.ControlConfig) error { c.Listen = ":7443"; return nil }); err != nil {
		t.Fatal(err)
	}
	return a, argsFile, envFile
}

func setKey(t *testing.T, a *App, provider string) {
	t.Helper()
	if err := a.WS.Update(func(st *model.State) error { st.Secrets[model.ProviderSecret(provider)] = testKey; return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestManagedDockerByokArgsAndKey(t *testing.T) {
	a, argsFile, envFile := dockerManagedApp(t)
	setKey(t, a, "openai")
	work := t.TempDir()
	ag, err := a.CreateAgent(CreateAgentOpts{Name: "bk", Kind: model.KindBYOK, Runtime: model.Runtime{Type: "docker", Workdir: work},
		Managed: &model.ManagedSpec{Provider: "openai", Model: "m"}})
	if err != nil {
		t.Fatal(err)
	}
	if ag.Runtime.Image != "alpine:3" {
		t.Fatalf("byok default image = %q", ag.Runtime.Image)
	}
	started, err := a.StartAgent("bk")
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := a.WS.AgentDir(ag.ID)
	cred := filepath.Join(dir, "credentials")
	argsB, _ := os.ReadFile(argsFile)
	envB, _ := os.ReadFile(envFile)
	args := "\n" + string(argsB)
	cdir := "/agentctl/agents/" + ag.ID
	for _, w := range []string{
		"\n" + dir + ":" + cdir + ":rw\n",
		"\n" + cred + ":" + cdir + "/credentials:ro\n",
		"\n" + cred + ":/run/agentctl:ro\n",
		"\n" + a.AgentctlBinary + ":" + runtime.ContainerBinary + ":ro\n",
		"\n" + work + ":/work:rw\n",
		"\n-w\n/work\n",
		"\nno-new-privileges\n",
		"\nalpine:3\n" + runtime.ContainerBinary + "\nagent-run\n" + ag.ID + "\n",
	} {
		if !strings.Contains(args, w) {
			t.Errorf("args lack %q:\n%s", w, args)
		}
	}
	if goruntime.GOOS == "linux" && !strings.Contains(args, "\n--user\n"+itoa(os.Getuid())+":"+itoa(os.Getgid())+"\n") {
		t.Errorf("no --user on linux:\n%s", args)
	}
	// nothing else from the host: every -v source is one of the expected paths
	for _, l := range strings.Split(string(argsB), "\n") {
		if strings.Contains(l, ":/") && !strings.HasPrefix(l, "--") {
			src, _, _ := strings.Cut(l, ":")
			if src != dir && src != cred && src != a.AgentctlBinary && src != work && src != "host.docker.internal" {
				t.Errorf("unexpected mount %q", l)
			}
		}
	}
	// the key is nowhere in the args or env, only in the 0600 file
	if strings.Contains(args, testKey) || strings.Contains(string(envB), testKey) {
		t.Fatal("provider key leaked into docker args or env")
	}
	for _, w := range []string{"AGENTCTL_LLM_KEY_FILE=/run/agentctl/llm-key\n", "AGENTCTL_AGENT_DIR=" + cdir + "\n", "HOME=" + cdir + "/home\n"} {
		if !strings.Contains(string(envB), w) {
			t.Errorf("env lacks %q:\n%s", w, envB)
		}
	}
	if strings.Contains(string(envB), "AGENTCTL_LLM_API_KEY") || strings.Contains(string(envB), "AGENTCTL_AGENT_TOKEN=") {
		t.Errorf("env has a secret variable:\n%s", envB)
	}
	keyPath := filepath.Join(cred, agentrun.KeyFile)
	if b, err := os.ReadFile(keyPath); err != nil || strings.TrimSpace(string(b)) != testKey {
		t.Fatalf("key file: %q %v", b, err)
	}
	if goruntime.GOOS != "windows" {
		if st, _ := os.Stat(keyPath); st.Mode().Perm() != 0o600 {
			t.Errorf("key file mode %v", st.Mode().Perm())
		}
	}
	if started.Runtime.Handle == "" {
		t.Error("no container handle")
	}
	// A refresh keeps the key file; stop removes it with the credentials.
	if _, _, err := a.RefreshRunning(false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keyPath); err != nil {
		t.Fatalf("refresh removed the key file: %v", err)
	}
	if err := a.StopAgent("bk"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keyPath); err == nil {
		t.Fatal("key file left after stop")
	}
	if _, err := os.Stat(filepath.Join(cred, control.TokenFile)); err == nil {
		t.Fatal("token file left after stop")
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestManagedDockerDefaultWorkdirNeedsNoMount(t *testing.T) {
	a, argsFile, _ := dockerManagedApp(t)
	setKey(t, a, "anthropic")
	ag, err := a.CreateAgent(CreateAgentOpts{Name: "cc", Kind: model.KindClaudeCode, Runtime: model.Runtime{Type: "docker", Image: "my-claude:1"}, Managed: &model.ManagedSpec{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.StartAgent("cc"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.StopAgent("cc") })
	args, _ := os.ReadFile(argsFile)
	if strings.Contains(string(args), ":/work:") || !strings.Contains(string(args), "\n-w\n/agentctl/agents/"+ag.ID+"/work\n") {
		t.Fatalf("default workdir:\n%s", args)
	}
	if strings.Contains(string(args), testKey) {
		t.Fatal("key in args")
	}
}

func TestManagedDockerValidation(t *testing.T) {
	a, _, _ := dockerManagedApp(t)
	mk := func(name, kind string, rt model.Runtime, m *model.ManagedSpec) {
		t.Helper()
		rt.Type = "docker"
		if _, err := a.CreateAgent(CreateAgentOpts{Name: name, Kind: kind, Runtime: rt, Managed: m}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	mk("bk", model.KindBYOK, model.Runtime{}, &model.ManagedSpec{Provider: "openai", Model: "m"})
	mk("cc", model.KindClaudeCode, model.Runtime{Image: "i"}, &model.ManagedSpec{})
	mk("cx", model.KindCodex, model.Runtime{Image: "i"}, &model.ManagedSpec{})

	// claude-code and codex have no default image
	for _, k := range []string{model.KindClaudeCode, model.KindCodex} {
		_, err := a.CreateAgent(CreateAgentOpts{Name: "noimg" + k, Kind: k, Runtime: model.Runtime{Type: "docker"}, Managed: &model.ManagedSpec{}})
		if err == nil || !strings.Contains(err.Error(), "--image") || !strings.Contains(err.Error(), "examples/docker/") {
			t.Errorf("%s without image: %v", k, err)
		}
	}
	// no key stored
	for name, want := range map[string]string{"bk": "provider set openai", "cc": "docker need a stored anthropic key", "cx": "docker need a stored openai key"} {
		_, err := a.StartAgent(name)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s without key: %v (want %q)", name, err, want)
		}
	}
	if _, err := a.StartAgent("cc"); err == nil || !strings.Contains(err.Error(), "~/.claude") {
		t.Errorf("claude error should say the host login is not available: %v", err)
	}
	// no listener
	setKey(t, a, "openai")
	if err := a.WS.UpdateControl(func(c *workspace.ControlConfig) error { c.Listen = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	_, err := a.StartAgent("bk")
	if err == nil || !strings.Contains(err.Error(), "control.listen") {
		t.Fatalf("no listener: %v", err)
	}
	// a failed start leaves no token or key
	ag, _ := a.Load()
	cur, _ := ag.Agent("bk")
	dir, _ := a.WS.AgentDir(cur.ID)
	for _, f := range []string{control.TokenFile, agentrun.KeyFile} {
		if _, err := os.Stat(filepath.Join(dir, "credentials", f)); err == nil {
			t.Errorf("%s left after a refused start", f)
		}
	}
	// local agents must not be given an image
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "l", Kind: model.KindBYOK, Runtime: model.Runtime{Image: "x"}, Managed: &model.ManagedSpec{Provider: "openai", Model: "m"}}); err == nil {
		t.Error("local managed agent accepted an image")
	}
}

func TestManagedDockerBinaryErrors(t *testing.T) {
	a, _, _ := dockerManagedApp(t)
	setKey(t, a, "openai")
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "bk", Kind: model.KindBYOK, Runtime: model.Runtime{Type: "docker"}, Managed: &model.ManagedSpec{Provider: "openai", Model: "m"}}); err != nil {
		t.Fatal(err)
	}
	other := "amd64"
	if goruntime.GOARCH == "amd64" {
		other = "arm64"
	}
	a.AgentctlBinary = fakeELF(t, other)
	if _, err := a.StartAgent("bk"); err == nil || !strings.Contains(err.Error(), "linux/"+goruntime.GOARCH) {
		t.Fatalf("wrong-arch override: %v", err)
	}
	a.AgentctlBinary = ""
	a.WS.Config.Runtime.AgentctlBinary = filepath.Join(t.TempDir(), "missing")
	if _, err := a.StartAgent("bk"); err == nil || !strings.Contains(err.Error(), "runtime.agentctl_binary") {
		t.Fatalf("missing configured binary: %v", err)
	}
}
