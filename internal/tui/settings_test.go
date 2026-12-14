package tui

import (
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// zzfail has a config key and a check that fails until the key is set.
type failCheckFake struct{ editFake }

func init() { module.Register(failCheckFake{}) }

func (failCheckFake) Info() module.Info {
	return module.Info{Name: "zzfail", Description: "check fails until configured", Config: []module.Field{
		{Name: "token", Type: "string", Required: true, Description: "api token", Example: "abc"},
	}}
}
func (failCheckFake) Check(env *module.Env) (string, error) {
	if env.Config["token"] == nil {
		return "", errors.New("no token configured")
	}
	return "token ok", nil
}

func TestSettingsMenuOpensSections(t *testing.T) {
	m := start(t, setup(t))
	press(t, m, "S")
	if m.screen != scrSettings {
		t.Fatalf("S opened %v", m.screen)
	}
	wantIn(t, m.View(), "Settings", "Modules", "Provider API keys", "Network listener", "General", "0 of 3 set")
	for i, want := range []screen{scrSetModules, scrSetProviders, scrSetNetwork, scrSetGeneral} {
		press(t, m, "enter")
		if m.screen != want {
			t.Fatalf("section %d opened %v", i, m.screen)
		}
		press(t, m, "esc")
		if m.screen != scrSettings {
			t.Fatalf("esc went to %v", m.screen)
		}
		press(t, m, "down")
	}
	press(t, m, "esc")
	if m.screen != scrAgents {
		t.Fatalf("esc went to %v", m.screen)
	}
	// S and L only work from the agents screen.
	m.screen = scrAudit
	press(t, m, "S")
	if m.screen != scrAudit {
		t.Fatal("S opened settings from the audit screen")
	}
}

func TestSettingsProviderKeysMasked(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	const key = "sk-secret-ABCDEF123456"
	press(t, m, "S", "down", "enter")
	wantIn(t, m.View(), "anthropic", "openai", "openrouter", "not set")
	press(t, m, "down", "s") // openai
	wantIn(t, m.View(), "API key for openai")
	typeText(t, m, key)
	v := m.View()
	if strings.Contains(v, key) || strings.Contains(v, "ABCDEF") || !strings.Contains(v, "••••") {
		t.Fatalf("key echoed or not masked:\n%s", v)
	}
	press(t, m, "ctrl+s")
	if m.form != nil {
		t.Fatalf("form still open: %s", m.form.err)
	}
	v = m.View()
	wantIn(t, v, "Stored the openai key")
	if strings.Contains(v, key) || strings.Contains(v, "ABCDEF") {
		t.Fatalf("saved key shown:\n%s", v)
	}
	st, _ := a.Load()
	if st.Secrets["provider/openai"] != key {
		t.Fatal("key not stored")
	}
	if !strings.Contains(m.View(), "set") || strings.Contains(strings.Split(m.View(), "openai")[1], "not set") {
		t.Fatalf("list does not show openai as set:\n%s", m.View())
	}
	// Remove asks first; esc keeps it.
	press(t, m, "x")
	wantIn(t, m.View(), "Remove the openai key?")
	press(t, m, "esc")
	if st, _ := a.Load(); st.Secrets["provider/openai"] == "" {
		t.Fatal("esc removed the key")
	}
	press(t, m, "x", "y")
	if st, _ := a.Load(); st.Secrets["provider/openai"] != "" {
		t.Fatal("key not removed")
	}
	// Removing a key that is not set says so; a bad key shows the error and keeps the form.
	press(t, m, "x")
	wantIn(t, m.View(), "no openai key is stored")
	press(t, m, "s")
	typeText(t, m, "two words")
	press(t, m, "ctrl+s")
	if m.form == nil || !strings.Contains(m.form.view(100, 30), "one word") {
		t.Fatal("a bad key was accepted or the error not shown")
	}
	if strings.Contains(m.View(), "two words") {
		t.Fatal("bad key shown")
	}
}

func TestSettingsModuleFormAndCheck(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, "S", "enter")
	v := m.View()
	wantIn(t, v, "Modules", "tuiedit", "zzfail", "echo", "plugin", "not configured")
	// Move to echo and configure it from its own config keys.
	for !strings.Contains(strings.Split(m.View(), "▸")[1][:20], "echo") {
		press(t, m, "down")
	}
	press(t, m, "enter")
	wantIn(t, m.View(), "Configure echo", "endpoint", "Echo service URL")
	typeText(t, m, "https://echo.test")
	press(t, m, "ctrl+s")
	if m.form != nil {
		t.Fatalf("form: %s", m.form.err)
	}
	if got := a.WS.ModuleConfig("echo")["endpoint"]; got != "https://echo.test" {
		t.Fatalf("endpoint = %v", got)
	}
	wantIn(t, m.View(), "ok", "echo endpoint https://echo.test", "configured")
	// Unchanged form: says so instead of saving.
	press(t, m, "e", "ctrl+s")
	wantIn(t, m.form.view(100, 30), "nothing changed")
	press(t, m, "esc")
	// A failing check shows the fix hint in red.
	press(t, m, "down", "down") // zzfail
	press(t, m, "c")
	wantIn(t, m.View(), "fail zzfail", "no token configured", "fix: check modules.zzfail")
	// Configuring it makes the check pass: the form comes from its own keys.
	press(t, m, "e")
	wantIn(t, m.View(), "Configure zzfail", "token")
	typeText(t, m, "abc")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "ok   zzfail", "token ok")
}

func TestSettingsNetwork(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, "S", "down", "down", "enter")
	wantIn(t, m.View(), "Network listener", "off", "Press e")
	press(t, m, "e")
	typeText(t, m, "not an address")
	press(t, m, "ctrl+s")
	if m.form == nil || m.form.err == "" {
		t.Fatal("a bad address was accepted")
	}
	// fix it: select all by clearing the field
	for range "not an address" {
		press(t, m, "backspace")
	}
	typeText(t, m, "127.0.0.1:17557")
	press(t, m, "tab")
	typeText(t, m, "build.test, 10.0.0.5")
	press(t, m, "ctrl+s")
	if m.form != nil {
		t.Fatalf("form: %s", m.form.err)
	}
	c := a.WS.LiveControl()
	if c.Listen != "127.0.0.1:17557" || len(c.TLSHosts) != 2 {
		t.Fatalf("control = %+v", c)
	}
	wantIn(t, m.View(), "127.0.0.1:17557", "build.test, 10.0.0.5", "fingerprint appears once serve")
	if _, err := a.CertStore().EnsureCA(); err != nil {
		t.Fatal(err)
	}
	press(t, m, "esc", "enter") // reopen: reads the fingerprint
	wantIn(t, m.View(), "CA fingerprint", "sha256:")
}

func TestSettingsNetworkOffersServeRestart(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	if _, err := a.StartBuiltinServe(nil); err != nil {
		t.Skipf("cannot start serve here: %v", err)
	}
	defer a.StopBuiltinServe()
	press(t, m, "S", "down", "down", "enter", "e")
	typeText(t, m, "127.0.0.1:17558")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "Restart the built-in serve?")
	press(t, m, "y")
	wantIn(t, m.View(), "Serve restarted")
	if !a.HasBuiltinServe() {
		t.Fatal("serve not running after the restart")
	}
}

func TestSettingsGeneral(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, "S", "down", "down", "down", "enter")
	wantIn(t, m.View(), "General", "runtime", "30s", "10m0s", "auto")
	press(t, m, "e", "right") // runtime: docker
	press(t, m, "tab")
	for range "alpine:3" {
		press(t, m, "backspace")
	}
	typeText(t, m, "node:22")
	press(t, m, "tab", "tab")
	press(t, m, "backspace", "backspace", "backspace") // 30s -> ""
	typeText(t, m, "soon")
	press(t, m, "ctrl+s")
	if m.form == nil || !strings.Contains(m.form.err, "duration") {
		t.Fatalf("a bad interval was accepted: %+v", m.form)
	}
	if a.WS.Config.Runtime.DockerImage == "node:22" && a.WS.Config.Runtime.Default == "docker" {
		// the first changes may be written before the failing one: fine, but nothing after it
		if a.WS.Config.ClockIn.Interval != "" {
			t.Fatal("bad interval stored")
		}
	}
	for range "soon" {
		press(t, m, "backspace")
	}
	typeText(t, m, "1m")
	press(t, m, "ctrl+s")
	if m.form != nil {
		t.Fatalf("form: %s", m.form.err)
	}
	c := a.WS.Config
	if c.Runtime.Default != "docker" || c.Runtime.DockerImage != "node:22" || c.ClockIn.Interval != "1m" {
		t.Fatalf("config = %+v %+v", c.Runtime, c.ClockIn)
	}
	wantIn(t, m.View(), "docker", "node:22", "1m0s")
}

// ---- launch ----

func fakeManaged(t *testing.T) {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "agentctl")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := app.Executable
	app.Executable = func() (string, error) { return exe, nil }
	t.Cleanup(func() { app.Executable = old })
	bin := t.TempDir()
	_ = os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestLaunchHappyPathWithRole(t *testing.T) {
	a := setup(t)
	fakeManaged(t)
	mustRole(t, a, "reader", "echo:read")
	m := start(t, a)
	wd := t.TempDir()
	press(t, m, "L")
	wantIn(t, m.View(), "Launch an agent", "kind", "claude-code", "access", "runtime", "workdir", "roles", "[ ] reader")
	press(t, m, "tab")
	typeText(t, m, "scout")
	press(t, m, "tab", "right") // access: read
	wantIn(t, m.View(), "look at files but not change")
	press(t, m, "tab", "tab")
	typeText(t, m, wd)
	press(t, m, "tab", "tab", "tab", "tab") // provider, model, task, roles
	typeText(t, m, "")
	press(t, m, " ")
	wantIn(t, m.View(), "[x] reader")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "Bind scout to reader", "Plan:")
	press(t, m, "y")
	defer a.StopAgent("scout")
	if m.screen != scrDetail || m.form != nil {
		t.Fatalf("screen %v form %v (err %v)", m.screen, m.form, m.flash)
	}
	st, _ := a.Load()
	ag, err := st.Agent("scout")
	if err != nil || ag.Managed == nil || ag.Managed.Access != model.AccessRead || ag.Runtime.Workdir != wd {
		t.Fatalf("agent %+v %v", ag, err)
	}
	if len(st.BindingsForAgent(ag.ID)) != 1 {
		t.Fatal("role not bound")
	}
	wantIn(t, m.View(), "scout")
}

func TestLaunchDeclinedBindStopsWithNextStep(t *testing.T) {
	a := setup(t)
	fakeManaged(t)
	mustRole(t, a, "reader", "echo:read")
	m := start(t, a)
	press(t, m, "L", "tab")
	typeText(t, m, "scout2")
	press(t, m, "tab", "tab", "tab", "tab", "tab", "tab", "tab", " ")
	press(t, m, "ctrl+s", "esc") // esc on the plan declines it
	if m.form == nil || !strings.Contains(m.form.err, "agentctl bind scout2 reader") {
		t.Fatalf("form %+v", m.form)
	}
	st, _ := a.Load()
	if _, err := st.Agent("scout2"); err != nil {
		t.Fatal("the agent should have been kept")
	}
}

func TestLaunchValidationErrors(t *testing.T) {
	a := setup(t)
	fakeManaged(t)
	m := start(t, a)
	press(t, m, "L", "ctrl+s")
	wantIn(t, m.form.view(100, 30), "name is required")
	m.form.setFocus(lfKind)
	press(t, m, "right", "right") // kind byok
	press(t, m, "tab")
	typeText(t, m, "helper")
	wantIn(t, m.View(), "< anthropic >", "claude-opus-5-5") // byok defaults to anthropic
	m.form.setFocus(lfProvider)
	press(t, m, "right") // openai: the model placeholder follows
	wantIn(t, m.View(), "required for openai")
	press(t, m, "ctrl+s")
	wantIn(t, m.form.view(100, 30), "model is required for openai")
	m.form.setFocus(lfModel)
	typeText(t, m, "gpt-4.1")
	m.form.setFocus(lfWorkdir)
	typeText(t, m, "/no/such/folder")
	press(t, m, "ctrl+s")
	wantIn(t, m.form.view(100, 30), "not a folder")
	st, _ := a.Load()
	if len(st.Agents) != 0 {
		t.Fatal("a failed launch created an agent")
	}
}

func TestLaunchMissingKeyAsksInline(t *testing.T) {
	a := setup(t)
	fakeManaged(t)
	m := start(t, a)
	const key = "sk-launch-KEY-987654"
	press(t, m, "L", "right", "right", "tab") // byok
	typeText(t, m, "helper")
	press(t, m, "ctrl+s") // provider defaults to anthropic, model to its default
	v := m.View()
	wantIn(t, v, "API key for anthropic", "not set yet")
	typeText(t, m, key)
	if strings.Contains(m.View(), key) {
		t.Fatal("key echoed")
	}
	press(t, m, "ctrl+s")
	defer a.StopAgent("helper")
	if m.screen != scrDetail {
		t.Fatalf("screen %v flash %q", m.screen, m.flash)
	}
	if st, _ := a.Load(); st.Secrets["provider/anthropic"] != key {
		t.Fatal("key not stored")
	}
	if strings.Contains(m.View(), key) {
		t.Fatal("key shown after saving")
	}
}

func TestLaunchDockerNeedsListenerAndFullAccessWarns(t *testing.T) {
	a := setup(t)
	fakeManaged(t)
	m := start(t, a)
	press(t, m, "L", "tab")
	typeText(t, m, "boxed")
	press(t, m, "tab", "right", "right") // access full
	wantIn(t, m.View(), "WARNING full")
	press(t, m, "tab", "right") // docker
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "Docker agents need the network listener")
	press(t, m, "o")
	if m.screen != scrSetNetwork || m.form != nil {
		t.Fatalf("screen %v", m.screen)
	}
	// Full access asks before launching; "go back" keeps the form.
	press(t, m, "esc", "esc", "L", "tab")
	typeText(t, m, "yolo")
	press(t, m, "tab", "right", "right", "ctrl+s")
	wantIn(t, m.View(), "Full access", "no tool restrictions")
	press(t, m, "n")
	if m.form == nil {
		t.Fatal("form closed")
	}
	press(t, m, "ctrl+s", "y")
	defer a.StopAgent("yolo")
	if m.screen != scrDetail {
		t.Fatalf("screen %v flash %q form %+v", m.screen, m.flash, m.form)
	}
}

func TestLaunchByokDefaultsToAnthropicWithStoredKey(t *testing.T) {
	a := setup(t)
	fakeManaged(t)
	if _, err := a.SetProviderKey("anthropic", "sk-have-it-1234"); err != nil {
		t.Fatal(err)
	}
	m := start(t, a)
	press(t, m, "L", "right", "right", "tab") // kind byok, name
	typeText(t, m, "plain")
	press(t, m, "ctrl+s")
	defer a.StopAgent("plain")
	if m.screen != scrDetail {
		t.Fatalf("screen %v flash %q form %+v", m.screen, m.flash, m.form)
	}
	st, _ := a.Load()
	ag, err := st.Agent("plain")
	if err != nil || ag.Managed == nil || ag.Managed.Provider != "anthropic" || ag.Kind != model.KindBYOK {
		t.Fatalf("agent %+v %v", ag, err)
	}
}
