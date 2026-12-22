package app

import (
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

func TestCreateManagedValidation(t *testing.T) {
	a := newApp(t)
	ok, err := a.CreateAgent(CreateAgentOpts{Name: "m1", Kind: model.KindClaudeCode, Managed: &model.ManagedSpec{}})
	if err != nil {
		t.Fatal(err)
	}
	if ok.Runtime.Type != "local" || ok.Managed.Access != model.AccessEdit {
		t.Fatalf("defaults: runtime %q access %q", ok.Runtime.Type, ok.Managed.Access)
	}
	if len(ok.Runtime.Command) != 0 {
		t.Fatal("the supervisor command must not be stored")
	}
	bad := map[string]CreateAgentOpts{
		"docker":       {Name: "b1", Kind: model.KindCodex, Runtime: model.Runtime{Type: "docker"}, Managed: &model.ManagedSpec{}},
		"none":         {Name: "b2", Kind: model.KindCodex, Runtime: model.Runtime{Type: "none"}, Managed: &model.ManagedSpec{}},
		"cmd":          {Name: "b3", Kind: model.KindClaudeCode, Runtime: model.Runtime{Command: []string{"x"}}, Managed: &model.ManagedSpec{}},
		"access":       {Name: "b4", Kind: model.KindClaudeCode, Managed: &model.ManagedSpec{Access: "root"}},
		"kind":         {Name: "b5", Kind: "custom", Managed: &model.ManagedSpec{}},
		"byok noprov":  {Name: "b6", Kind: model.KindBYOK, Managed: &model.ManagedSpec{Model: "m"}},
		"byok nomodel": {Name: "b7", Kind: model.KindBYOK, Managed: &model.ManagedSpec{Provider: "openai"}},
		"byok badprov": {Name: "b8", Kind: model.KindBYOK, Managed: &model.ManagedSpec{Provider: "acme", Model: "m"}},
		"byok args":    {Name: "b9", Kind: model.KindBYOK, Managed: &model.ManagedSpec{Provider: "openai", Model: "m", ExtraArgs: []string{"-x"}}},
		"cli provider": {Name: "c1", Kind: model.KindClaudeCode, Managed: &model.ManagedSpec{Provider: "openai"}},
		"model flag":   {Name: "c2", Kind: model.KindClaudeCode, Managed: &model.ManagedSpec{Model: "--evil"}},
		"image":        {Name: "c3", Kind: model.KindClaudeCode, Runtime: model.Runtime{Image: "x"}, Managed: &model.ManagedSpec{}},
	}
	for name, o := range bad {
		if _, err := a.CreateAgent(o); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "b10", Kind: model.KindBYOK, Managed: &model.ManagedSpec{Provider: "openrouter", Model: "x/y"}}); err != nil {
		t.Fatalf("valid byok: %v", err)
	}
	// codex in docker defaults to the local image, but needs the listener first
	_, err = a.CreateAgent(CreateAgentOpts{Name: "b11", Kind: model.KindCodex, Runtime: model.Runtime{Type: "docker"}, Managed: &model.ManagedSpec{}})
	if err == nil || !strings.Contains(err.Error(), "network listener") {
		t.Fatalf("docker error: %v", err)
	}
}

func TestManagedSurvivesSaveAndOldBuildsRefuse(t *testing.T) {
	a := newApp(t)
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "m", Kind: model.KindCodex, Managed: &model.ManagedSpec{Access: model.AccessRead, Task: "t", ExtraArgs: []string{"--a"}}}); err != nil {
		t.Fatal(err)
	}
	st, err := a.Load()
	if err != nil {
		t.Fatal(err)
	}
	m := st.Agents[0].Managed
	if m == nil || m.Access != "read" || m.Task != "t" || len(m.ExtraArgs) != 1 || st.Version < 3 {
		t.Fatalf("managed = %+v version %d", m, st.Version)
	}
}

// fakeSupervisor stands in for the agentctl binary: it records how it was
// started and then sleeps.
// The process lives far longer than any test: when it ends, keep running starts
// it again, which slow machines saw as extra credential rounds.
func fakeSupervisor(t *testing.T, out string) {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "agentctl")
	// written to a temp name and moved, so a reader never sees half of `env`
	script := "#!/bin/sh\nenv > '" + out + ".env.tmp' && mv '" + out + ".env.tmp' '" + out + ".env'\necho \"$@\" > '" + out + ".args.tmp' && mv '" + out + ".args.tmp' '" + out + ".args'\nexec sleep 600\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	old := Executable
	Executable = func() (string, error) { return exe, nil }
	t.Cleanup(func() { Executable = old })
	// fake claude and codex on PATH
	bin := t.TempDir()
	for _, n := range []string{"claude", "codex"} {
		_ = os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\n"), 0o755)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func waitFile(t *testing.T, p string) []byte {
	t.Helper()
	for i := 0; i < 200; i++ {
		if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
			return b
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("%s never appeared", p)
	return nil
}

func TestStartManagedClaudeKeyHandling(t *testing.T) {
	a := newApp(t)
	out := filepath.Join(t.TempDir(), "sup")
	fakeSupervisor(t, out)
	t.Setenv("ANTHROPIC_API_KEY", "operator-env-key") // must not leak through AgentBaseEnv
	const key = "sk-ant-test-0123456789abcdef"
	ag, err := a.CreateAgent(CreateAgentOpts{Name: "cc", Kind: model.KindClaudeCode, Managed: &model.ManagedSpec{Task: "t", Model: "opus"}})
	if err != nil {
		t.Fatal(err)
	}
	// Without a stored key the CLI uses the operator's login: no key in the env, HOME kept.
	if _, err := a.StartAgent("cc"); err != nil {
		t.Fatal(err)
	}
	env := string(waitFile(t, out+".env"))
	if strings.Contains(env, "ANTHROPIC_API_KEY") || !strings.Contains(env, "\nHOME=") {
		t.Fatalf("env without a stored key:\n%s", env)
	}
	if err := a.StopAgent("cc"); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(out + ".env")
	_ = os.Remove(out + ".args")

	if err := a.WS.Update(func(st *model.State) error { st.Secrets["provider/anthropic"] = key; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StartAgent("cc"); err != nil {
		t.Fatal(err)
	}
	defer a.StopAgent("cc")
	env = string(waitFile(t, out+".env"))
	args := strings.TrimSpace(string(waitFile(t, out+".args")))
	if !strings.Contains(env, "ANTHROPIC_API_KEY="+key+"\n") || strings.Contains(env, "operator-env-key") {
		t.Fatalf("env:\n%s", env)
	}
	if args != "agent-run "+ag.ID {
		t.Fatalf("argv = %q", args)
	}
	for _, want := range []string{"AGENTCTL_AGENT_DIR=", "AGENTCTL_AGENT_TOKEN=", "AGENTCTL_CONTROL_URL=", "AGENTCTL_HEARTBEAT_INTERVAL="} {
		if !strings.Contains(env, want) {
			t.Errorf("env lacks %s", want)
		}
	}
	// The key is in no file under the workspace (state is encrypted) and the stored command is empty.
	filepath.Walk(a.WS.Dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), key) {
				t.Errorf("key found in %s", p)
			}
		}
		return nil
	})
	st, _ := a.Load()
	if len(st.Agents[0].Runtime.Command) != 0 {
		t.Fatalf("stored command %v", st.Agents[0].Runtime.Command)
	}
	dir, _ := a.WS.AgentDir(ag.ID)
	if b, err := os.ReadFile(filepath.Join(dir, "managed.json")); err != nil || !strings.Contains(string(b), `"model": "opus"`) {
		t.Fatalf("managed.json: %s %v", b, err)
	}
}

func TestStartManagedChecksBeforeLaunch(t *testing.T) {
	a := newApp(t)
	out := filepath.Join(t.TempDir(), "sup")
	fakeSupervisor(t, out)
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "bk", Kind: model.KindBYOK, Managed: &model.ManagedSpec{Provider: "openai", Model: "gpt"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StartAgent("bk"); err == nil || !strings.Contains(err.Error(), "agentctl provider set openai") {
		t.Fatalf("no key: %v", err)
	}
	_ = a.WS.Update(func(st *model.State) error { st.Secrets["provider/openai"] = "sk-x"; return nil })
	if _, err := a.StartAgent("bk"); err != nil {
		t.Fatalf("byok start: %v", err)
	}
	env := string(waitFile(t, out+".env"))
	if !strings.Contains(env, "AGENTCTL_LLM_API_KEY=sk-x\n") || strings.Contains(string(waitFile(t, out+".args")), "sk-x") {
		t.Fatalf("byok env/args:\n%s", env)
	}
	if err := a.StopAgent("bk"); err != nil {
		t.Fatal(err)
	}
	// missing binary: a PATH without codex
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "cx", Kind: model.KindCodex, Managed: &model.ManagedSpec{}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := a.StartAgent("cx"); err == nil || !strings.Contains(err.Error(), "codex is not installed") {
		t.Fatalf("missing binary: %v", err)
	}
	if st, _ := a.Load(); st.Agents[1].Status == model.StatusRunning {
		t.Fatal("agent marked running")
	}
}

func TestModulesCannotReadProviderKeys(t *testing.T) {
	a := newApp(t)
	_ = a.WS.Update(func(st *model.State) error { st.Secrets["provider/openai"] = "sk-x"; return nil })
	if _, err := a.Env("fake", nil).Secret("provider/openai"); err == nil {
		t.Fatal("a module read a provider key")
	}
}

func TestManagedWorkdirKeepsCredentialsOut(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("uses unix paths")
	}
	local := "/ws/.agentctl"
	def := local + "/agents/ag_1/work"
	if _, err := checkManagedWorkdir(def, def, local); err != nil {
		t.Fatalf("default: %v", err)
	}
	for _, bad := range []string{"/ws", "/", local, local + "/agents/ag_1", local + "/agents/ag_2/work", "/a,b"} {
		if _, err := checkManagedWorkdir(bad, def, local); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	for _, ok := range []string{"/home/me/code", "/ws2", "/ws-other/x"} {
		if _, err := checkManagedWorkdir(ok, def, local); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
}

func TestCreateBYOKBaseURL(t *testing.T) {
	a := newApp(t)
	mk := func(name, url string) error {
		_, err := a.CreateAgent(CreateAgentOpts{Name: name, Kind: model.KindBYOK, Managed: &model.ManagedSpec{Provider: "openai", Model: "m", BaseURL: url}})
		return err
	}
	if err := mk("u1", "https://llm.example.com/v1"); err != nil {
		t.Fatal(err)
	}
	if err := mk("u2", "http://127.0.0.1:9999/v1"); err != nil {
		t.Fatal(err)
	}
	for i, bad := range []string{"http://llm.example.com/v1", "ftp://x/y", "not a url"} {
		if err := mk(fmt.Sprintf("bad%d", i), bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "cc", Kind: model.KindClaudeCode, Managed: &model.ManagedSpec{BaseURL: "https://x.example.com"}}); err == nil {
		t.Fatal("--base-url accepted for claude-code")
	}
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "an", Kind: model.KindBYOK, Managed: &model.ManagedSpec{Provider: "anthropic"}}); err != nil {
		t.Fatalf("anthropic needs no model: %v", err)
	}
}
