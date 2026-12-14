package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// cfgModule has config keys and a credential check, to test settings and checks.
type cfgModule struct{ plainModule }

func init() { module.Register(cfgModule{}) }

func (cfgModule) Info() module.Info {
	return module.Info{Name: "cfgmod", Description: "test", Config: []module.Field{
		{Name: "token_env", Type: "string", Description: "env var", Example: "TOKEN"},
		{Name: "accounts", Type: "[]map", Description: "accounts"},
	}}
}
func (cfgModule) Check(env *module.Env) (string, error) {
	if env.Config["token_env"] == nil {
		return "", errors.New("no token_env configured")
	}
	return "token ok", nil
}

func TestConfigSetKeys(t *testing.T) {
	a := newApp(t)
	if machine, err := a.ConfigSet("runtime.docker_image", "node:22"); err != nil || machine || a.WS.Config.Runtime.DockerImage != "node:22" {
		t.Fatalf("docker_image: %v %v %q", machine, err, a.WS.Config.Runtime.DockerImage)
	}
	if machine, err := a.ConfigSet("control.listen", "127.0.0.1:17999"); err != nil || !machine || a.WS.LiveControl().Listen != "127.0.0.1:17999" {
		t.Fatalf("listen: %v %v", machine, err)
	}
	if _, err := a.ConfigSet("control.tls_hosts", "[build.example.com, 10.0.0.5]"); err != nil || len(a.WS.LiveControl().TLSHosts) != 2 {
		t.Fatalf("hosts: %v %v", err, a.WS.LiveControl().TLSHosts)
	}
	for _, bad := range [][2]string{{"tui.serve", "sometimes"}, {"clock_in.interval", "soon"}, {"runtime.default", "nope"}, {"control.listen", "not an address"}, {"control.nope", "x"}, {"bogus", "1"}} {
		if _, err := a.ConfigSet(bad[0], bad[1]); err == nil {
			t.Errorf("%s=%s accepted", bad[0], bad[1])
		}
	}
	if err := a.ConfigUnset("runtime.default"); err == nil {
		t.Error("unset of a non-module key worked")
	}
}

func TestModuleSettingsRoundTrip(t *testing.T) {
	a := newApp(t)
	set, err := a.ModuleSettings("cfgmod")
	if err != nil || len(set) == 0 {
		t.Fatalf("settings: %v %v", set, err)
	}
	key := "token_env"
	if set[0].Current != "" {
		t.Fatalf("fresh workspace has a value: %+v", set[0])
	}
	if err := a.SetModuleSetting("cfgmod", key, "value-1"); err != nil {
		t.Fatal(err)
	}
	set, _ = a.ModuleSettings("cfgmod")
	if set[0].Current != "value-1" {
		t.Fatalf("current = %q", set[0].Current)
	}
	// a list value reads back as flow text that parses to the same thing
	if err := a.SetModuleSetting("cfgmod", "accounts", `[{name: prod, id: "012345678901"}]`); err != nil {
		t.Fatal(err)
	}
	aws, _ := a.ModuleSettings("cfgmod")
	var cur string
	for _, s := range aws {
		if s.Name == "accounts" {
			cur = s.Current
		}
	}
	if !strings.Contains(cur, `"012345678901"`) {
		t.Fatalf("accounts = %q", cur)
	}
	if err := a.SetModuleSetting("cfgmod", key, "  "); err != nil { // empty removes
		t.Fatal(err)
	}
	if _, ok := a.WS.ModuleConfig("cfgmod")[key]; ok {
		t.Fatal("empty value did not remove the key")
	}
	if err := a.SetModuleSetting("cfgmod", key, ""); err != nil { // removing twice is fine
		t.Fatal(err)
	}
	if _, err := a.ModuleSettings("nope"); err == nil {
		t.Fatal("unknown module accepted")
	}
}

func TestCheckModuleReportsFailure(t *testing.T) {
	a := newApp(t)
	m, err := a.Module("cfgmod")
	if err != nil {
		t.Fatal(err)
	}
	r := a.CheckModule(context.Background(), nil, "cfgmod", m) // not configured: fails with a hint
	if r.Status != CheckFail || r.Message == "" || !strings.Contains(r.Hint, "modules.cfgmod") {
		t.Fatalf("check = %+v", r)
	}
	if err := a.SetModuleSetting("cfgmod", "token_env", "X"); err != nil {
		t.Fatal(err)
	}
	if r := a.CheckModule(context.Background(), nil, "cfgmod", m); r.Status != CheckOK || r.Message != "token ok" {
		t.Fatalf("after config: %+v", r)
	}
}

func TestProviderKeyFunctions(t *testing.T) {
	a := newApp(t)
	const key = "sk-test-ABCDEFGH1234"
	if rot, err := a.SetProviderKey("openai", key); err != nil || rot {
		t.Fatalf("set: %v %v", rot, err)
	}
	if rot, err := a.SetProviderKey("openai", key+"2"); err != nil || !rot {
		t.Fatalf("rotate: %v %v", rot, err)
	}
	rows, _ := a.ProviderKeys()
	if len(rows) != 3 || rows[0].Set || !rows[1].Set || rows[1].SetAt == nil {
		t.Fatalf("rows = %+v", rows)
	}
	st, _ := a.Load()
	for _, e := range st.Audit {
		if strings.Contains(e.Detail+e.Target+e.Action, "sk-") {
			t.Fatalf("audit has key text: %+v", e)
		}
	}
	for _, bad := range []string{"", "two words", "tab\tx"} {
		if _, err := a.SetProviderKey("openai", bad); err == nil {
			t.Errorf("key %q accepted", bad)
		}
	}
	if _, err := a.SetProviderKey("acme", key); err == nil {
		t.Error("unknown provider accepted")
	}
	if err := a.RemoveProviderKey("openai"); err != nil {
		t.Fatal(err)
	}
	if err := a.RemoveProviderKey("openai"); err == nil {
		t.Fatal("second removal succeeded")
	}
}

func TestExpandWorkdir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.Mkdir(filepath.Join(home, "code"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := ExpandWorkdir("~/code"); err != nil || got != filepath.Join(home, "code") {
		t.Fatalf("~/code = %q %v", got, err)
	}
	if got, err := ExpandWorkdir(""); err != nil || got != "" {
		t.Fatalf("empty = %q %v", got, err)
	}
	if _, err := ExpandWorkdir("~/missing"); err == nil || !strings.Contains(err.Error(), "not a folder") {
		t.Fatalf("missing: %v", err)
	}
	f := filepath.Join(home, "file")
	_ = os.WriteFile(f, nil, 0o644)
	if _, err := ExpandWorkdir(f); err == nil {
		t.Fatal("a file was accepted as a workdir")
	}
}

func TestNetworkInfo(t *testing.T) {
	a := newApp(t)
	if n := a.Network(); n.Listen != "" || n.Fingerprint != "" {
		t.Fatalf("fresh: %+v", n)
	}
	if _, err := a.ConfigSet("control.listen", "127.0.0.1:17998"); err != nil {
		t.Fatal(err)
	}
	if n := a.Network(); n.Listen != "127.0.0.1:17998" || n.Fingerprint != "" {
		t.Fatalf("before the CA exists: %+v", n)
	}
	if _, err := a.CertStore().EnsureCA(); err != nil {
		t.Fatal(err)
	}
	if n := a.Network(); !strings.HasPrefix(n.Fingerprint, "sha256:") || len(n.Fingerprint) < 20 {
		t.Fatalf("after: %+v", n)
	}
	if ok, err := a.RestartBuiltinServe(nil); ok || err != nil {
		t.Fatalf("restart without a built-in serve: %v %v", ok, err)
	}
}

func fakeLaunchBinaries(t *testing.T) {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "agentctl")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := Executable
	Executable = func() (string, error) { return exe, nil }
	t.Cleanup(func() { Executable = old })
	bin := t.TempDir()
	_ = os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestLaunch(t *testing.T) {
	a := newApp(t)
	fakeLaunchBinaries(t)
	wd := t.TempDir()
	var said []string
	ag, err := a.Launch(LaunchOpts{Name: "scout", Kind: model.KindClaudeCode, Runtime: "local", Workdir: wd,
		Spec: model.ManagedSpec{Access: model.AccessRead}, Progress: func(s string) { said = append(said, s) }})
	if err != nil {
		t.Fatal(err)
	}
	defer a.StopAgent("scout")
	if ag.Status != "running" && ag.Runtime.Handle == "" || len(said) != 1 || !strings.Contains(said[0], "Created agent scout") {
		t.Fatalf("agent %+v said %v", ag, said)
	}
	// nothing is created when a check fails
	for name, o := range map[string]LaunchOpts{
		"bad kind":           {Name: "x1", Kind: "custom", Runtime: "local"},
		"bad runtime":        {Name: "x2", Kind: model.KindClaudeCode, Runtime: "none"},
		"bad workdir":        {Name: "x3", Kind: model.KindClaudeCode, Runtime: "local", Workdir: filepath.Join(wd, "nope")},
		"unknown role":       {Name: "x4", Kind: model.KindClaudeCode, Runtime: "local", Roles: []string{"ghost"}},
		"duplicate":          {Name: "scout", Kind: model.KindClaudeCode, Runtime: "local"},
		"byok no key":        {Name: "x5", Kind: model.KindBYOK, Runtime: "local", Spec: model.ManagedSpec{Provider: "openai", Model: "gpt-4.1"}},
		"docker no listener": {Name: "x6", Kind: model.KindBYOK, Runtime: "docker", Spec: model.ManagedSpec{Provider: "openai", Model: "gpt-4.1"}},
	} {
		if _, err := a.Launch(o); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	st, _ := a.Load()
	if len(st.Agents) != 1 {
		t.Fatalf("a failed launch created agents: %d", len(st.Agents))
	}
}
