package app

import (
	"github.com/Enforc3rr/agentctl/internal/images"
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
	if os.Getuid() == 0 {
		os.Chown(work, 4242, 4242) // a root-owned custom folder would be refused, never chowned
	}
	// The workdir is mounted by its resolved path (on macOS /var is a link
	// to /private/var), so compare against that.
	workMount, err := filepath.EvalSymlinks(work)
	if err != nil {
		t.Fatal(err)
	}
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
		"\n" + a.WS.LocalPath("secrets", ag.ID) + ":/run/agentctl-secret:rw\n",
		"\n--restart\nno\n", "\n--cap-drop\nALL\n", "\n--pids-limit\n512\n", "\n--read-only\n--tmpfs\n/tmp\n",
		"\n" + cred + ":/run/agentctl:ro\n",
		"\n" + a.AgentctlBinary + ":" + runtime.ContainerBinary + ":ro\n",
		"\n" + workMount + ":/work:rw\n",
		"\n-w\n/work\n",
		"\nno-new-privileges\n",
		"\nalpine:3\n" + runtime.ContainerBinary + "\nagent-run\n" + ag.ID + "\n",
	} {
		if !strings.Contains(args, w) {
			t.Errorf("args lack %q:\n%s", w, args)
		}
	}
	if goruntime.GOOS == "linux" {
		want := itoa(os.Getuid()) + ":" + itoa(os.Getgid())
		if os.Getuid() == 0 {
			want = "4242:4242" // a root operator never gets a root container: the folder's owner
		}
		if !strings.Contains(args, "\n--user\n"+want+"\n") {
			t.Errorf("want --user %s on linux:\n%s", want, args)
		}
	}
	// nothing else from the host: every -v source is one of the expected paths
	for _, l := range strings.Split(string(argsB), "\n") {
		if strings.Contains(l, ":/") && !strings.HasPrefix(l, "--") {
			src, _, _ := strings.Cut(l, ":")
			if src != dir && src != cred && src != a.AgentctlBinary && src != workMount && src != a.WS.LocalPath("secrets", ag.ID) && src != "host.docker.internal" {
				t.Errorf("unexpected mount %q", l)
			}
		}
	}
	// the key is nowhere in the args or env, only in the 0600 file
	if strings.Contains(args, testKey) || strings.Contains(string(envB), testKey) {
		t.Fatal("provider key leaked into docker args or env")
	}
	for _, w := range []string{"AGENTCTL_LLM_KEY_FILE=/run/agentctl-secret/llm-key\n", "AGENTCTL_AGENT_DIR=" + cdir + "\n", "HOME=" + cdir + "/home\n"} {
		if !strings.Contains(string(envB), w) {
			t.Errorf("env lacks %q:\n%s", w, envB)
		}
	}
	if strings.Contains(string(envB), "AGENTCTL_LLM_API_KEY") || strings.Contains(string(envB), "AGENTCTL_AGENT_TOKEN=") {
		t.Errorf("env has a secret variable:\n%s", envB)
	}
	if _, err := os.Stat(filepath.Join(cred, agentrun.KeyFile)); err == nil {
		t.Fatal("the key must not be in the credentials folder")
	}
	keyPath := filepath.Join(a.WS.LocalPath("secrets", ag.ID), agentrun.KeyFile)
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
	// The secret folder holds nothing but the key.
	if ents, _ := os.ReadDir(filepath.Dir(keyPath)); len(ents) != 1 {
		t.Errorf("secret folder has %d entries", len(ents))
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
	if _, err := os.Stat(filepath.Dir(keyPath)); err == nil {
		t.Fatal("secret folder left after stop")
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

	// claude-code and codex default to the image agentctl generates (tag: kind and a content hash)
	for _, k := range []string{model.KindClaudeCode, model.KindCodex} {
		ag, err := a.CreateAgent(CreateAgentOpts{Name: "noimg" + k, Kind: k, Runtime: model.Runtime{Type: "docker"}, Managed: &model.ManagedSpec{}})
		if err != nil || !images.IsManagedTag(k, ag.Runtime.Image) || ag.Runtime.Image == "agentctl/"+k+":local" {
			t.Errorf("%s without image: %v %+v", k, err, ag)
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
	if _, err := os.Stat(filepath.Join(dir, "credentials", control.TokenFile)); err == nil {
		t.Error("token left after a refused start")
	}
	if _, err := os.Stat(a.secretDir(cur.ID)); err == nil {
		t.Error("secret folder left after a refused start")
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

func TestManagedWorkdirSymlinks(t *testing.T) {
	a, _, _ := dockerManagedApp(t)
	local := a.WS.LocalPath()
	os.MkdirAll(filepath.Join(local, "agents", "ag_other"), 0o700)
	tmp := t.TempDir()
	link := func(name, target string) string {
		p := filepath.Join(tmp, name)
		if err := os.Symlink(target, p); err != nil {
			t.Skip("no symlinks")
		}
		return p
	}
	def := filepath.Join(local, "agents", "ag_me", "work")
	for name, wd := range map[string]string{
		"link to .agentctl":      link("l1", local),
		"link to another agent":  link("l2", filepath.Join(local, "agents", "ag_other")),
		"inside a linked parent": filepath.Join(link("l3", local), "agents"),
		"link to the home":       link("l4", os.Getenv("HOME")),
		"link to the identity":   link("l5", filepath.Dir(os.Getenv("AGENTCTL_IDENTITY_FILE"))),
		"missing under a link":   filepath.Join(link("l6", local), "new", "deeper"),
	} {
		if _, err := checkManagedWorkdir(wd, def, local); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// a folder inside the home folder is fine, and the resolved path is returned
	real := filepath.Join(tmp, "real")
	os.MkdirAll(real, 0o700)
	got, err := checkManagedWorkdir(link("ok", real), def, local)
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := filepath.EvalSymlinks(real); got != want {
		t.Fatalf("resolved = %s, want %s", got, want)
	}
	// the default folder replaced by a link out of the agent folder
	os.MkdirAll(filepath.Dir(def), 0o700)
	if err := os.Symlink(tmp, def); err == nil {
		if _, err := checkManagedWorkdir(def, def, local); err == nil {
			t.Error("a default folder linked outside the agent folder was accepted")
		}
	}
}

func TestManagedDockerMountsResolvedWorkdir(t *testing.T) {
	a, argsFile, _ := dockerManagedApp(t)
	setKey(t, a, "openai")
	real := t.TempDir()
	if os.Getuid() == 0 {
		os.Chown(real, 4242, 4242)
	}
	lnk := filepath.Join(t.TempDir(), "lnk")
	if err := os.Symlink(real, lnk); err != nil {
		t.Skip("no symlinks")
	}
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "bk", Kind: model.KindBYOK, Runtime: model.Runtime{Type: "docker", Workdir: lnk}, Managed: &model.ManagedSpec{Provider: "openai", Model: "m"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StartAgent("bk"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.StopAgent("bk") })
	args, _ := os.ReadFile(argsFile)
	r, _ := filepath.EvalSymlinks(real)
	if !strings.Contains(string(args), "\n"+r+":/work:rw\n") || strings.Contains(string(args), lnk) {
		t.Fatalf("the resolved path must be mounted:\n%s", args)
	}
}

func TestStopCleansUpWhenDockerStopFails(t *testing.T) {
	a, _, _ := dockerManagedApp(t)
	setKey(t, a, "openai")
	ag, err := a.CreateAgent(CreateAgentOpts{Name: "bk", Kind: model.KindBYOK, Runtime: model.Runtime{Type: "docker"}, Managed: &model.ManagedSpec{Provider: "openai", Model: "m"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.StartAgent("bk"); err != nil {
		t.Fatal(err)
	}
	// a docker whose stop and rm fail
	bin := filepath.Join(t.TempDir(), "docker")
	os.WriteFile(bin, []byte("#!/bin/sh\necho boom >&2\nexit 1\n"), 0o755)
	t.Setenv("AGENTCTL_DOCKER", bin)
	dir, _ := a.WS.AgentDir(ag.ID)
	if err := a.StopAgent("bk"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("stop error = %v", err)
	}
	if _, err := os.Stat(a.secretDir(ag.ID)); err == nil {
		t.Error("secret folder left after a failed stop")
	}
	if _, err := os.Stat(filepath.Join(dir, "credentials")); err == nil {
		t.Error("credentials left after a failed stop")
	}
	st, _ := a.Load()
	if cur, _ := st.Agent("bk"); cur.Status != model.StatusRunning {
		t.Errorf("a failed stop must not mark the agent stopped: %s", cur.Status)
	}
}

func TestStaleSecretRemovedOnStartAndReported(t *testing.T) {
	a, _, _ := dockerManagedApp(t)
	setKey(t, a, "openai")
	ag, _ := a.CreateAgent(CreateAgentOpts{Name: "bk", Kind: model.KindBYOK, Runtime: model.Runtime{Type: "docker"}, Managed: &model.ManagedSpec{Provider: "openai", Model: "m"}})
	stale := a.secretDir(ag.ID)
	os.MkdirAll(stale, 0o700)
	os.WriteFile(filepath.Join(stale, "old"), []byte("old"), 0o600)
	st, _ := a.Load()
	if got := a.StaleSecrets(st); len(got) != 1 || got[0] != ag.ID {
		t.Fatalf("stale = %v", got)
	}
	if _, err := a.StartAgent("bk"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.StopAgent("bk") })
	if _, err := os.Stat(filepath.Join(stale, "old")); err == nil {
		t.Error("the leftover survived a start")
	}
	st, _ = a.Load()
	if got := a.StaleSecrets(st); len(got) != 0 {
		t.Fatalf("a running agent's folder reported stale: %v", got)
	}
}

func TestAgentDirSymlinksAreNotFollowedOnStopAndDelete(t *testing.T) {
	a, _, _ := dockerManagedApp(t)
	setKey(t, a, "openai")
	ag, _ := a.CreateAgent(CreateAgentOpts{Name: "bk", Kind: model.KindBYOK, Runtime: model.Runtime{Type: "docker"}, Managed: &model.ManagedSpec{Provider: "openai", Model: "m"}})
	if _, err := a.StartAgent("bk"); err != nil {
		t.Fatal(err)
	}
	// What a container could plant in its own folder.
	victim := t.TempDir()
	os.WriteFile(filepath.Join(victim, "precious"), []byte("x"), 0o600)
	dir, _ := a.WS.AgentDir(ag.ID)
	for _, n := range []string{"credentials", "history", "managed.json.bak"} {
		_ = n
	}
	if err := os.Symlink(victim, filepath.Join(dir, "planted")); err != nil {
		t.Skip("no symlinks")
	}
	if err := os.Symlink(victim, filepath.Join(dir, "work", "planted")); err != nil {
		t.Fatal(err)
	}
	if err := a.StopAgent("bk"); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteAgent("bk", ModeKeep); err != nil {
		t.Logf("delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(victim, "precious")); err != nil {
		t.Fatal("stop or delete followed a planted symlink")
	}
}

func TestCustomWorkdirOwnerNeverChanges(t *testing.T) {
	if goruntime.GOOS != "linux" || os.Getuid() != 0 {
		t.Skip("needs a root operator on Linux")
	}
	a, _, _ := dockerManagedApp(t)
	setKey(t, a, "openai")
	wd := t.TempDir() // owned by root
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "bk", Kind: model.KindBYOK, Runtime: model.Runtime{Type: "docker", Workdir: wd}, Managed: &model.ManagedSpec{Provider: "openai", Model: "m"}}); err != nil {
		t.Fatal(err)
	}
	for _, cu := range []string{"", "4242:4242"} {
		a.ContainerUser = cu
		_, err := a.StartAgent("bk")
		if err == nil || !strings.Contains(err.Error(), "chown") || !strings.Contains(err.Error(), "--container-user") {
			t.Fatalf("container user %q: want the refusal message, got %v", cu, err)
		}
		if u, _, _ := fileOwner(wd); u != 0 {
			t.Fatalf("the custom working folder was chowned to %d", u)
		}
	}
	// a workdir already owned by the container user is fine and untouched
	os.Chown(wd, 4242, 4242)
	a.ContainerUser = "4242"
	if _, err := a.StartAgent("bk"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.StopAgent("bk") })
	if u, _, _ := fileOwner(wd); u != 4242 {
		t.Fatalf("owner = %d", u)
	}
}

func TestMovingOffTheLocalImageIsSaidOnceAndAudited(t *testing.T) {
	a, _, _ := dockerManagedApp(t)
	var notes []string
	a.Notice = func(m string) { notes = append(notes, m) }
	setKey(t, a, "anthropic")
	ag, err := a.CreateAgent(CreateAgentOpts{Name: "old", Kind: model.KindClaudeCode, Runtime: model.Runtime{Type: "docker", Image: "mine/own:1"}, Managed: &model.ManagedSpec{}})
	if err != nil {
		t.Fatal(err)
	}
	// a custom image is never touched and nothing is said
	_, _ = a.StartAgent("old")
	for _, n := range notes {
		if strings.Contains(n, "no longer in it") {
			t.Fatalf("a custom image was reported as moved: %s", n)
		}
	}
	if err := a.setAgentImage(ag.ID, "agentctl/claude-code:local"); err != nil {
		t.Fatal(err)
	}
	_, _ = a.StartAgent("old") // may fail later (no image built); the move is what counts
	_, _ = a.StartAgent("old")
	var said int
	for _, n := range notes {
		if strings.Contains(n, "node and npm are no longer in it") && strings.Contains(n, "--image") {
			said++
		}
	}
	if said != 1 {
		t.Fatalf("said %d times: %q", said, notes)
	}
	st, _ := a.Load()
	var logged int
	for _, e := range st.Audit {
		if e.Action == "agent.image-moved" && e.Target == "old" {
			logged++
		}
	}
	if logged != 1 {
		t.Fatalf("audit entries: %d", logged)
	}
}
