package tui

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// pickFake is a module with an account picker and an advanced number.
type pickFake struct{ editFake }

var (
	pickErrV  atomic.Pointer[error] // error to return from FieldOptions
	pickCalls atomic.Int32
)

func init() { module.Register(pickFake{}) }

func (pickFake) Info() module.Info {
	return module.Info{Name: "zzzpick", RoleSpec: []module.Field{
		{Name: "account", Type: "string", Required: true, Description: "account to use", Example: "prod"},
		{Name: "actions", Type: "[]string", Description: "what to allow", Example: "[s3:GetObject]"},
		{Name: "session_seconds", Type: "int", Description: "lifetime"},
	}}
}
func (pickFake) OptionFields() []string { return []string{"account"} }
func (pickFake) FieldOptions(*module.Env, string) ([]module.FieldOption, error) {
	pickCalls.Add(1)
	if e := pickErrV.Load(); e != nil && *e != nil {
		return nil, *e
	}
	return []module.FieldOption{
		{Value: "prod", Label: "prod (111111111111)", Hint: "configured"},
		{Value: "222222222222", Label: "dev (222222222222)", Hint: "configured"},
		sandboxOpt,
		{Value: "broken", Label: "profile broken · account unknown, looked up when picked", Unresolved: true,
			Confirm: "Look up the account for profile broken? This runs its credential_process / SSO login."},
	}, nil
}

var sandboxOpt = module.FieldOption{Value: "sandbox", Label: "sandbox 444444444444", Hint: "profile sandbox",
	Needs: &module.ConfigEntry{Key: "accounts", Entry: map[string]any{"name": "sandbox", "id": "444444444444", "profile": "sandbox"},
		Question: "Add account sandbox (444444444444) to AWS settings, managed with profile sandbox?"}}

var resolves atomic.Int32

func (pickFake) ResolveOption(_ *module.Env, _ string, o module.FieldOption, _ bool) (module.FieldOption, error) {
	resolves.Add(1)
	if e := pickErrV.Load(); e != nil && *e != nil {
		return o, *e
	}
	r := sandboxOpt
	r.Value = o.Value
	return r, nil
}
func (pickFake) RolePermissions(s map[string]any) []string { return nil }

func setPickErr(e error) { pickErrV.Store(&e) }

func noAI(t *testing.T) {
	t.Helper()
	old := designBackendFn
	designBackendFn = func(*model.State) (app.AssistBackend, error) { return nil, errors.New("no backend") }
	t.Cleanup(func() { designBackendFn = old })
}

func openPick(t *testing.T, m *Model) {
	t.Helper()
	m.screen = scrRoles
	press(t, m, "n")
	pickModule(t, m, "zzzpick")
}

func TestRoleBuilderGuidedFieldsAndPicker(t *testing.T) {
	noAI(t)
	setPickErr(nil)
	for _, size := range [][2]int{{120, 36}, {80, 24}} {
		m := start(t, setup(t))
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		openPick(t, m)
		v := m.View()
		wantIn(t, v, "New zzzpick role", "Name", "Account", "Actions", "Advanced")
		wantNotIn(t, v, "YAML", "session_seconds", "Session length")
		typeText(t, m, "p1")
		press(t, m, "tab", "tab") // description, account
		wantIn(t, m.View(), "choose from a list")
		press(t, m, " ")
		wantIn(t, m.View(), "prod (111111111111)", "dev (222222222222)", "Other…")
		typeText(t, m, "dev")
		wantNotIn(t, m.View(), "prod (111111111111)")
		press(t, m, "enter")
		if got := m.form.value(2); got != "222222222222" {
			t.Fatalf("account = %q", got)
		}
		typeText(t, m, "s3:GetObject, s3:ListBucket\ns3:Put")
		press(t, m, "tab", "enter") // opens Advanced
		wantIn(t, m.View(), "Session length")
		press(t, m, "ctrl+s")
		st := mustLoad(t, m.app)
		r, err := st.Role("p1")
		if err != nil || r.Spec["account"] != "222222222222" {
			t.Fatalf("role = %+v, %v", r, err)
		}
		if got := module.StrList(r.Spec, "actions"); len(got) != 0 && strings.Join(got, ",") == "" {
			t.Fatalf("actions %v", got)
		}
	}
}

func TestRoleBuilderPickerOtherAndError(t *testing.T) {
	noAI(t)
	setPickErr(nil)
	m := start(t, setup(t))
	openPick(t, m)
	typeText(t, m, "p2")
	press(t, m, "tab", "tab")
	press(t, m, "enter") // empty account: enter opens the list
	wantIn(t, m.View(), "Other…")
	press(t, m, "down", "down", "down", "down", "down", "down", "enter") // Other…: back to typing
	if m.form.value(2) != "" {
		t.Fatal("Other… set a value")
	}
	typeText(t, m, "999999999999")
	if m.form.value(2) != "999999999999" {
		t.Fatalf("typed value lost: %q", m.form.value(2))
	}
	// A failing cloud: the picker closes, the hint says why, typing still works.
	m.form.fields[2].in.SetValue("")
	m.app.FieldOptionFields("zzzpick")
	setPickErr(errors.New("sts: AccessDenied"))
	defer setPickErr(nil)
	m2 := start(t, setup(t))
	openPick(t, m2)
	typeText(t, m2, "p3")
	press(t, m2, "tab", "tab", " ")
	if m2.form.hook.(*roleBuilder).pick != nil {
		t.Fatal("picker stayed open on error")
	}
	wantIn(t, m2.View(), "Could not list the choices", "AccessDenied", "type the value")
	typeText(t, m2, "mine")
	if m2.form.value(2) != "mine" {
		t.Fatal("free text after error")
	}
}

const rbAnswer = `{"roles":[{"module":"zzzpick","name":"logs-ro","description":"read logs","spec":{"account":"prod","actions":["s3:GetObject","s3:ListBucket"],"session_seconds":1800},"permissions":[{"id":"s3:GetObject","why":"read"},{"id":"s3:ListBucket","why":"list"}]}],"notes":"Scoped to prod."}`

func aiSetup(t *testing.T, b *tuiScripted) *Model {
	t.Helper()
	old := designBackendFn
	designBackendFn = func(*model.State) (app.AssistBackend, error) { return b, nil }
	t.Cleanup(func() { designBackendFn = old })
	setPickErr(nil)
	m := start(t, setup(t))
	openPick(t, m)
	return m
}

func TestRoleBuilderChatFillsFields(t *testing.T) {
	for _, size := range [][2]int{{120, 36}, {80, 24}} {
		b := &tuiScripted{answers: []string{rbAnswer, rbAnswer}}
		m := aiSetup(t, b)
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		wantIn(t, m.View(), "AI help")
		wantNotIn(t, m.View(), "Set up an AI")
		press(t, m, "ctrl+a")
		typeText(t, m, "read only logs in prod")
		press(t, m, "enter")
		if m.form.hook.(*roleBuilder).ready == nil {
			t.Fatal("no preview before sending")
		}
		if len(b.sent) != 0 {
			t.Fatal("sent before the user said so")
		}
		press(t, m, "tab") // show exactly what is sent
		if h := m.form.hook.(*roleBuilder).hist; !strings.Contains(h[len(h)-1].text, "Exactly what is sent") {
			t.Fatalf("hist %v", h)
		}
		press(t, m, "enter")
		if len(b.sent) != 1 || !strings.Contains(b.sent[0], "read only logs in prod") {
			t.Fatalf("sent %v", b.sent)
		}
		if h := m.form.hook.(*roleBuilder).hist; !strings.Contains(h[len(h)-1].text, "Filled in:") {
			t.Fatalf("hist %v", h)
		}
		if m.form.value(0) != "logs-ro" || m.form.value(2) != "prod" || m.form.value(3) != "s3:GetObject, s3:ListBucket" {
			t.Fatalf("values %q %q %q", m.form.value(0), m.form.value(2), m.form.value(3))
		}
		if !m.form.hook.(*roleBuilder).adv || m.form.value(5) != "1800" {
			t.Fatal("the advanced field was not filled and shown")
		}
		// a follow-up goes straight out and carries the current values
		typeText(t, m, "same but shorter")
		press(t, m, "enter")
		if len(b.sent) != 2 || !strings.Contains(b.sent[1], "- name: logs-ro") {
			t.Fatalf("follow-up: %v", b.sent)
		}
		// save: "s3:GetObject" is not a known permission of the fake module -> the designer reviews it
		press(t, m, "ctrl+a", "ctrl+s")
		wantIn(t, m.View(), "ctrl+s again to save anyway")
		press(t, m, "ctrl+s")
		if _, err := mustLoad(t, m.app).Role("logs-ro"); err != nil {
			t.Fatalf("role not created: %v\n%s", err, m.View())
		}
		_ = size
	}
}

func TestRoleBuilderChatErrorAndCancel(t *testing.T) {
	b := &tuiScripted{err: errors.New("backend down")}
	m := aiSetup(t, b)
	press(t, m, "ctrl+a")
	typeText(t, m, "anything")
	press(t, m, "enter", "enter")
	wantIn(t, m.View(), "backend down")
	if _, err := mustLoad(t, m.app).Role("logs-ro"); err == nil {
		t.Fatal("created")
	}
	// esc at the preview cancels without sending
	typeText(t, m, "again")
	rb := m.form.hook.(*roleBuilder)
	rb.approved = false
	press(t, m, "enter", "esc")
	wantIn(t, m.View(), "Cancelled: nothing was sent.")
	if len(b.sent) != 1 || m.form == nil {
		t.Fatalf("sent %d, form open %v", len(b.sent), m.form != nil)
	}
}

func TestRoleBuilderNoAIOpensKeySetup(t *testing.T) {
	noAI(t)
	m := start(t, setup(t))
	openPick(t, m)
	wantIn(t, m.View(), "Set up an AI to help write this role", "ctrl+a")
	typeText(t, m, "keepme")
	press(t, m, "ctrl+a")
	wantIn(t, m.View(), "API key for anthropic")
	typeText(t, m, "sk-secret-value")
	wantNotIn(t, m.View(), "sk-secret-value")
	press(t, m, "esc")
	wantIn(t, m.View(), "New zzzpick role")
	if m.form.value(0) != "keepme" {
		t.Fatalf("values lost: %q", m.form.value(0))
	}
	// saving the key brings the form back with the chat available
	press(t, m, "ctrl+a")
	typeText(t, m, "sk-ant-test-key-123456")
	designBackendFn = func(*model.State) (app.AssistBackend, error) { return &tuiScripted{}, nil }
	press(t, m, "enter")
	wantIn(t, m.View(), "New zzzpick role", "AI help")
	if m.form.value(0) != "keepme" {
		t.Fatalf("values lost after saving: %q", m.form.value(0))
	}
}

func TestOpenNewRoleCallback(t *testing.T) {
	noAI(t)
	m := start(t, setup(t))
	var got string
	m.openNewRole("tuiedit", func(role string) tea.Cmd { got = role; return nil })
	typeText(t, m, "cb-role")
	press(t, m, "tab", "tab")
	typeText(t, m, "read")
	press(t, m, "ctrl+s")
	if got != "cb-role" {
		t.Fatalf("callback got %q", got)
	}
	m2 := start(t, setup(t))
	called := false
	m2.openNewRole("tuiedit", func(string) tea.Cmd { called = true; return nil })
	press(t, m2, "esc")
	if called || m2.form != nil {
		t.Fatal("callback ran on cancel")
	}
}

func TestRoleBuilderPickProfileAddsAccount(t *testing.T) {
	noAI(t)
	setPickErr(nil)
	m := start(t, setup(t))
	openPick(t, m)
	typeText(t, m, "p4")
	press(t, m, "tab", "tab", " ")
	typeText(t, m, "sandbox")
	press(t, m, "enter")
	if m.modal == nil {
		t.Fatalf("no confirmation:\n%s", m.View())
	}
	wantIn(t, m.View(), "Add account sandbox (444444444444) to AWS settings,", "profile sandbox?")
	press(t, m, "n")
	if m.form.value(2) != "" || len(m.app.WS.ModuleConfig("zzzpick")) != 0 {
		t.Fatal("declining changed something")
	}
	press(t, m, " ")
	typeText(t, m, "sandbox")
	press(t, m, "enter", "y")
	if m.form.value(2) != "sandbox" {
		t.Fatalf("account = %q\n%s", m.form.value(2), m.View())
	}
	l, _ := m.app.WS.ModuleConfig("zzzpick")["accounts"].([]any)
	if e, _ := l[0].(map[string]any); len(l) != 1 || e["profile"] != "sandbox" || e["id"] != "444444444444" {
		t.Fatalf("settings: %#v", l)
	}
}

func TestRoleBuilderPickUnresolvedProfile(t *testing.T) {
	noAI(t)
	setPickErr(nil)
	m := start(t, setup(t))
	openPick(t, m)
	typeText(t, m, "p5")
	press(t, m, "tab", "tab", " ")
	typeText(t, m, "broken")
	// picking asks first: looking up runs the profile's credentials command
	pickCalls.Store(0)
	resolves.Store(0)
	press(t, m, "enter")
	wantIn(t, m.View(), "Look up the account for profile broken?", "credential_process / SSO login")
	if resolves.Load() != 0 {
		t.Fatal("resolved before the user said yes")
	}
	press(t, m, "n")
	if resolves.Load() != 0 || m.form.value(2) != "" {
		t.Fatal("declining looked it up")
	}
	// yes, but the lookup fails: the hint says so and nothing is used
	setPickErr(errors.New("sts get-caller-identity failed"))
	press(t, m, " ")
	typeText(t, m, "broken")
	press(t, m, "enter", "y")
	wantIn(t, m.View(), "Could not find the account of broken", "type the account id instead")
	if m.modal != nil || m.form.value(2) != "" {
		t.Fatal("an unresolved profile was used")
	}
	// yes, and it works: on to the add-account confirmation
	setPickErr(nil)
	press(t, m, " ")
	typeText(t, m, "broken")
	press(t, m, "enter", "y")
	wantIn(t, m.View(), "Add account sandbox (444444444444)")
	if resolves.Load() != 2 {
		t.Fatalf("resolves = %d", resolves.Load())
	}
}

func TestSurfaceCellIsOneBlock(t *testing.T) {
	for _, marker := range []string{"", "▾"} {
		got := surfaceCell("ab\x1b[0m  \x1b[0mcd", 20, marker)
		if w := lipgloss.Width(got); w != 20 {
			t.Fatalf("width %d, want 20", w)
		}
		if open := surfaceOpen(); open != "" && strings.Count(got, "\x1b[0m"+open) != strings.Count(got, "\x1b[0m")-1 {
			t.Fatalf("the surface colour is not re-applied after every reset: %q", got)
		}
	}
}

func TestRoleBuilderAIMarkReviewAndPlaceholders(t *testing.T) {
	b := &tuiScripted{answers: []string{rbAnswer}}
	m := aiSetup(t, b)
	wantIn(t, m.View(), "e.g. zzzpick-reader", "e.g. prod")
	wantNotIn(t, m.View(), "✓ AI", "✓ Review")
	press(t, m, "ctrl+a")
	typeText(t, m, "logs")
	press(t, m, "enter", "enter")
	v := m.View()
	wantIn(t, v, "✓ AI", "! resources not set") // the designer's warning, in place of the all-clear line
	if rv := m.form.hook.(*roleBuilder).rev; rv == nil || !strings.HasPrefix(rv.ok, "✓ Review: can write") {
		t.Fatalf("review: %+v", rv)
	}
	wantNotIn(t, v, "You bind")
	// editing a field clears its mark and the stale review
	press(t, m, "ctrl+a")
	typeText(t, m, "x")
	rb := m.form.hook.(*roleBuilder)
	if len(rb.reviewLines(60)) != 0 {
		t.Fatal("a stale review is still shown")
	}
	if rb.aiMark("name") != "" || rb.aiMark("account") == "" {
		t.Fatalf("marks: name %q account %q", rb.aiMark("name"), rb.aiMark("account"))
	}
}

// Wizard step 2 -> "+ New role…" -> the guided form, typed with keys -> create
// -> back in step 2 with the new role ticked.
func TestWizardNewRoleThroughGuidedForm(t *testing.T) {
	noAI(t)
	a := setup(t)
	withModules(t, "aws", "gcp", "github", "kubernetes")
	configure(a, "echo")
	m := start(t, a)
	press(t, m, "n")
	tickModule(t, m, "echo")
	press(t, m, "ctrl+s")
	toggleOpt(t, m, "New role…")
	wantIn(t, m.View(), "New echo role", "Scopes")
	wantNotIn(t, m.View(), "YAML")
	typeText(t, m, "guided")
	press(t, m, "tab", "tab")
	typeText(t, m, "echo:read, echo:write")
	press(t, m, "ctrl+s")
	if m.form == nil || m.form.title != "Permissions for claude-code-1" {
		t.Fatalf("not back on step 2: %+v (flash %q)\n%s", m.form, m.flash, m.View())
	}
	wantIn(t, stripANSI(m.View()), "[x] guided")
	if !strings.Contains(m.flash, "It is ticked for the new agent.") {
		t.Fatalf("flash = %q", m.flash)
	}
	r, err := mustLoad(t, a).Role("guided")
	if err != nil || strings.Join(module.StrList(r.Spec, "scopes"), ",") != "echo:read,echo:write" {
		t.Fatalf("role %+v, %v", r, err)
	}
}
