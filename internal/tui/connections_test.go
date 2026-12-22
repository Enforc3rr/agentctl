package tui

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// connFake is a module with connections: accounts in its config, one profile
// to find that needs consent and one that does not.
type connFake struct{ editFake }

func init() { module.Register(connFake{}) }

func (connFake) Info() module.Info {
	in := editFake{}.Info()
	in.Name, in.Description = "zzzconn", "module with connections"
	in.Config = []module.Field{{Name: "region", Type: "string", Description: "region"}, {Name: "accounts", Type: "list", Description: "accounts"}}
	in.RoleSpec = append(in.RoleSpec, module.Field{Name: "account", Type: "string"})
	return in
}
func (connFake) ConnectionField() string { return "account" }
func (connFake) Connections(env *module.Env) ([]module.Connection, error) {
	var out []module.Connection
	for _, m := range module.Maps(env.Config, "accounts") {
		out = append(out, module.Connection{Name: module.Str(m, "name"), Label: module.Str(m, "name") + "  " + module.Str(m, "id"), Detail: "profile " + module.Str(m, "profile")})
	}
	return out, nil
}
func (connFake) Discover(env *module.Env) (*module.ConnectStep, error) {
	return &module.ConnectStep{Title: "Connect a test account", Hint: "found here", Headers: []string{"Profile", "Account", "Signs in"},
		Note: "Each pick is checked first.", ManualLabel: "+ by hand", Manual: []module.Field{{Name: "name", Required: true}, {Name: "id", Required: true}},
		Candidates: []module.ConnectCandidate{
			{ID: "plain", Name: "plain", Columns: []string{"plain", "333333333333", "keys"}},
			{ID: "proc", Name: "proc", Columns: []string{"proc", "?", "credential_process"}, Consent: true, Warning: "runs a program", Hint: "/usr/bin/false\x1b[31m"},
			{ID: "evil", Name: "evil", Columns: []string{"evil\x1b[31m", "1", "x\x07"}},
		}}, nil
}
func (connFake) Connect(env *module.Env, picks map[string]string, manual map[string]any, consent []string) (*module.ConfigPatch, error) {
	p := &module.ConfigPatch{Key: "accounts"}
	for id, name := range picks {
		if id == "proc" && len(consent) == 0 {
			return nil, &module.ConsentError{ID: id, Reason: "proc runs a program"}
		}
		p.Add = append(p.Add, map[string]any{"name": name, "id": "333333333333", "profile": id})
		p.Checked = append(p.Checked, name+": STS says account 333333333333")
	}
	if len(picks) == 0 {
		if module.Str(manual, "id") == "friendly" {
			return nil, &module.FriendlyError{Short: "SSO session expired or never started: run aws sso login --profile x", Err: errors.New("open /home/u/.aws/sso/cache/sso.json: no such file")}
		}
		if module.Str(manual, "id") == "bad" {
			return nil, errors.New("account mismatch")
		}
		p.Add = append(p.Add, map[string]any{"name": module.Str(manual, "name"), "id": module.Str(manual, "id")})
		p.Checked = append(p.Checked, module.Str(manual, "name")+": ok")
	}
	return p, nil
}
func (connFake) Disconnect(_ *module.Env, name string) (*module.ConfigPatch, error) {
	return &module.ConfigPatch{Key: "accounts", Remove: []string{name}}, nil
}

func connSetup(t *testing.T) (*app.App, *Model) {
	t.Helper()
	a := setup(t)
	t.Setenv("AGENTCTL_CONFIG_DIR", t.TempDir())
	if err := a.WS.UpdateConfig(func(c *workspace.Config) error {
		c.Modules["zzzconn"] = map[string]any{"region": "x", "accounts": []any{
			map[string]any{"name": "prod", "id": "111111111111", "profile": "p1"},
			map[string]any{"name": "dev", "id": "222222222222", "profile": "p2"},
		}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.SetDefaultConnection("zzzconn", "prod"); err != nil {
		t.Fatal(err)
	}
	return a, start(t, a)
}

func TestModulesListShowsTheModuleStore(t *testing.T) {
	_, m := connSetup(t)
	press(t, m, "S", "enter")
	v := m.View()
	wantIn(t, v, "Module", "Account", "Signed in with", "[x]", "★ prod", "zzzconn",
		"A module that is off is never offered to the AI and gets no new roles.")
	for _, l := range strings.Split(v, "\n") {
		if strings.Contains(l, "zzzconn") && !strings.Contains(l, "[x]") {
			t.Fatalf("a configured module starts on: %q", l)
		}
	}
	// space turns a module off, and the choice is kept
	cursorTo(t, m, "zzzconn")
	press(t, m, " ")
	for _, l := range strings.Split(m.View(), "\n") {
		if strings.Contains(l, "zzzconn") && strings.Contains(l, "]") && !strings.Contains(l, "[ ]") {
			t.Fatalf("not turned off: %q", l)
		}
	}
}

// cursorTo moves the modules list to the module.
func cursorTo(t *testing.T, m *Model, name string) {
	t.Helper()
	s := modState(m)
	for i, r := range s.store.rows {
		if r.Name == name {
			s.store.cur = i
			s.store.reload()
			return
		}
	}
	t.Fatalf("no row %s", name)
}

func openConnPage(t *testing.T, m *Model) {
	t.Helper()
	press(t, m, "S", "enter")
	cursorTo(t, m, "zzzconn")
	press(t, m, "enter")
	if m.screen != scrSetModule {
		t.Fatalf("screen %v", m.screen)
	}
}

func TestModulePageListsConnectionsAndMakesDefault(t *testing.T) {
	a, m := connSetup(t)
	openConnPage(t, m)
	wantIn(t, m.View(), "Connections", "★ prod", "111111111111", "profile p1", "dev", "+ Connect an account…",
		"default on this machine: prod", "used by the AI, the TUI and the CLI when a role names no account", "Settings", "region")
	press(t, m, "down", "enter")
	if d, _ := a.DefaultConnection("zzzconn"); d != "dev" {
		t.Fatalf("default %q", d)
	}
	wantIn(t, m.View(), "default on this machine: dev")
	// a module without connections still opens its form from enter
	press(t, m, "esc")
	cursorTo(t, m, "zzfail")
	press(t, m, "enter")
	if m.form == nil {
		t.Fatalf("no form for a module without connections; screen %v", m.screen)
	}
}

func TestModulePageRecheckShowsATick(t *testing.T) {
	_, m := connSetup(t)
	openConnPage(t, m)
	wantIn(t, m.View(), "not checked")
	press(t, m, "r")
	wantIn(t, m.View(), "✓ just now")
}

func TestConnectFlowWithConsentAndNames(t *testing.T) {
	a, m := connSetup(t)
	openConnPage(t, m)
	press(t, m, "c")
	if m.screen != scrSetConnect {
		t.Fatalf("screen %v", m.screen)
	}
	v := m.View()
	wantIn(t, v, "Connect a test account", "step 1 of 2", "Profile", "plain", "credential_process", "! runs a program", "Each pick is checked first.", "Or: + by hand")
	if strings.Contains(v, "\x1b") || strings.Contains(v, "\x07") {
		t.Fatalf("control characters from the module reached the screen: %q", v)
	}
	// tick plain and proc, decline the program: nothing is added
	press(t, m, " ", "down", " ", "enter")
	if m.modal == nil || !strings.Contains(strings.Join(m.modal.body, " "), "Checking proc runs: /usr/bin/false") || strings.Contains(strings.Join(m.modal.body, " "), "\x1b") {
		t.Fatalf("no consent prompt with the command: %+v", m.modal)
	}
	// decline: proc is unticked and the rest carry on to the names form
	press(t, m, "n")
	if m.form == nil || m.form.value(0) != "plain" || len(m.form.fields) != 1 {
		t.Fatalf("a refusal must go on with the other ticks: %+v", m.form)
	}
	if c, _ := a.Connections("zzzconn"); len(c) != 2 {
		t.Fatalf("added without consent: %+v", c)
	}
	press(t, m, "esc")
	// tick proc again and agree: the names form opens with the suggestions
	press(t, m, " ", "enter", "y")
	if m.form == nil || !strings.Contains(m.form.title, "Name the connections") {
		t.Fatalf("no names form: %+v", m.form)
	}
	if m.form.value(0) != "plain" || m.form.value(1) != "proc" {
		t.Fatalf("names %q %q", m.form.value(0), m.form.value(1))
	}
	press(t, m, "ctrl+s")
	if m.form != nil {
		t.Fatalf("form still open: %s", m.form.err)
	}
	if m.screen != scrSetModule {
		t.Fatalf("screen %v", m.screen)
	}
	c, _ := a.Connections("zzzconn")
	if len(c) != 4 {
		t.Fatalf("connections %+v", c)
	}
	wantIn(t, m.View(), "plain", "proc")
	st, _ := a.Load()
	found := false
	for _, e := range st.Audit {
		found = found || (e.Action == "module.connect" && strings.Contains(e.Detail, "STS says account 333333333333"))
	}
	if !found {
		t.Fatal("no module.connect audit entry")
	}
}

func TestConnectManualFormShowsTheModulesError(t *testing.T) {
	a, m := connSetup(t)
	openConnPage(t, m)
	press(t, m, "c", "down", "down", "down", "enter") // the manual row
	if m.form == nil {
		t.Fatalf("no manual form: screen %v", m.screen)
	}
	typeText(t, m, "x")
	press(t, m, "tab")
	typeText(t, m, "bad")
	press(t, m, "ctrl+s")
	if m.form == nil || !strings.Contains(m.form.err, "account mismatch") {
		t.Fatalf("error not shown: %+v", m.form)
	}
	if c, _ := a.Connections("zzzconn"); len(c) != 2 {
		t.Fatal("added after a failed check")
	}
}

func TestConnectNeedsATick(t *testing.T) {
	_, m := connSetup(t)
	openConnPage(t, m)
	press(t, m, "c", "enter")
	if !strings.Contains(m.flash, "tick at least one") || m.form != nil {
		t.Fatalf("flash %q", m.flash)
	}
	press(t, m, "esc")
	if m.screen != scrSetModule {
		t.Fatalf("esc went to %v", m.screen)
	}
}

func TestDisconnectConfirmAndPinnedRefusal(t *testing.T) {
	a, m := connSetup(t)
	if _, err := a.CreateRole("pinned", "zzzconn", "", map[string]any{"perms": []any{"read"}}); err != nil {
		t.Fatal(err)
	}
	openConnPage(t, m)
	press(t, m, "d") // prod is pinned by the role
	if m.modal != nil || !strings.Contains(m.flash, "pinned") {
		t.Fatalf("pinned connection offered for disconnect: modal %v flash %q", m.modal, m.flash)
	}
	press(t, m, "down", "d")
	if m.modal == nil || !m.modal.danger || !strings.Contains(m.modal.title, "dev") {
		t.Fatalf("no confirmation: %+v", m.modal)
	}
	press(t, m, "c") // cancel
	if c, _ := a.Connections("zzzconn"); len(c) != 2 {
		t.Fatal("cancel disconnected")
	}
	press(t, m, "d", "d")
	if c, _ := a.Connections("zzzconn"); len(c) != 1 {
		t.Fatalf("not disconnected: %+v", c)
	}
	wantNotIn(t, m.View(), "222222222222")
}

func TestAIPanelHeaderShowsDefaults(t *testing.T) {
	a, m := connSetup(t)
	wantIn(t, m.View(), "● zzzconn prod", "ctrl+g", "modules")
	// no default: the module is still there, without an account
	if err := a.ClearDefaultConnection("zzzconn"); err != nil {
		t.Fatal(err)
	}
	m2 := start(t, a)
	wantIn(t, m2.View(), "● zzzconn", "ctrl+g")
	wantNotIn(t, m2.View(), "zzzconn prod")
}

func TestSkipTheOnlyTickStaysOnStepOne(t *testing.T) {
	_, m := connSetup(t)
	openConnPage(t, m)
	press(t, m, "c", "down", " ", "enter", "n")
	if m.form != nil || m.screen != scrSetConnect || m.modal != nil {
		t.Fatalf("should stay on step 1: form %v screen %v", m.form, m.screen)
	}
	wantIn(t, m.View(), "skipped proc", "[ ]")
	press(t, m, "enter")
	if m.form != nil {
		t.Fatal("proc stayed ticked after skip")
	}
}

func TestConnectErrorLogsFullDetailShowsShort(t *testing.T) {
	a, m := connSetup(t)
	openConnPage(t, m)
	press(t, m, "c", "down", "down", "down", "enter")
	typeText(t, m, "x")
	press(t, m, "tab")
	typeText(t, m, "friendly")
	press(t, m, "ctrl+s")
	if m.form == nil || !strings.Contains(m.form.err, "SSO session expired") || strings.Contains(m.form.err, "/sso/cache/") {
		t.Fatalf("short line expected: %+v", m.form)
	}
	b, err := os.ReadFile(a.WS.LocalPath("tui.log"))
	if err != nil || !strings.Contains(string(b), "/sso/cache/sso.json") {
		t.Fatalf("full error not in tui.log: %v %q", err, b)
	}
}
