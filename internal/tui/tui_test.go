package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// setup makes a workspace with the example echo plugin installed in ./modules.
func setup(t *testing.T) *app.App {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("the example echo plugin is a python script, which Windows cannot exec")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 needed for the example echo plugin")
	}
	dir := t.TempDir()
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(t.TempDir(), "id.txt"))
	t.Setenv("AGENTCTL_IDENTITY", "")
	t.Setenv("AGENTCTL_CACHE_DIR", t.TempDir())
	ws, err := workspace.Init(dir, "testfleet", "tester")
	if err != nil {
		t.Fatal(err)
	}
	src, _ := filepath.Abs("../../examples/modules/agentctl-module-echo")
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "modules", "agentctl-module-echo"), data, 0o755); err != nil {
		t.Fatal(err)
	}
	a := &app.App{WS: ws, Ctx: context.Background()}
	if _, err := a.TrustModule("echo"); err != nil {
		t.Fatal(err)
	}
	return a
}

func mustAgent(t *testing.T, a *app.App, name, rt string) {
	t.Helper()
	cmd := []string{"sleep", "30"}
	if _, err := a.CreateAgent(app.CreateAgentOpts{Name: name, Kind: model.KindClaudeCode, Runtime: model.Runtime{Type: rt, Command: cmd}}); err != nil {
		t.Fatal(err)
	}
}

func mustRole(t *testing.T, a *app.App, name string, scopes ...string) {
	t.Helper()
	var s []any
	for _, x := range scopes {
		s = append(s, x)
	}
	if _, err := a.CreateRole(name, "echo", "test role", map[string]any{"scopes": s}); err != nil {
		t.Fatal(err)
	}
}

// drain runs commands and feeds their messages back, skipping timers (the
// spinner, the refresh tick, animation ticks, cursor blinks). Commands run
// concurrently. While the model is busy (m.busy, or a form saving) it waits
// up to 30s for real work, such as creating a workspace on a slow disk; an
// idle model waits 1.5s for the stragglers, which are timers.
func drain(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	results := make(chan tea.Msg, 256)
	pending := 0
	launch := func(c tea.Cmd) {
		if c == nil {
			return
		}
		pending++
		go func() { results <- c() }()
	}
	launch(cmd)
	for steps := 0; pending > 0 && steps < 500; steps++ {
		wait := 1500 * time.Millisecond
		if m.busy != "" || (m.form != nil && m.form.busy) {
			wait = 30 * time.Second
		}
		var msg tea.Msg
		select {
		case msg = <-results:
			pending--
		case <-time.After(wait):
			return // what is left are timers
		}
		switch mm := msg.(type) {
		case nil, tickMsg, animMsg, spinner.TickMsg, tea.QuitMsg:
			continue
		case tea.BatchMsg:
			for _, c := range mm {
				launch(c)
			}
			continue
		}
		if strings.HasPrefix(fmt.Sprintf("%T", msg), "cursor.") {
			continue
		}
		_, next := m.Update(msg)
		launch(next)
	}
}

func key(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	case "ctrl+s":
		return tea.KeyMsg{Type: tea.KeyCtrlS}
	case "ctrl+p":
		return tea.KeyMsg{Type: tea.KeyCtrlP}
	case "shift+tab":
		return tea.KeyMsg{Type: tea.KeyShiftTab}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "pgdown":
		return tea.KeyMsg{Type: tea.KeyPgDown}
	case "end":
		return tea.KeyMsg{Type: tea.KeyEnd}
	case "ctrl+left":
		return tea.KeyMsg{Type: tea.KeyCtrlLeft}
	case "ctrl+right":
		return tea.KeyMsg{Type: tea.KeyCtrlRight}
	case "ctrl+o":
		return tea.KeyMsg{Type: tea.KeyCtrlO}
	case "ctrl+l":
		return tea.KeyMsg{Type: tea.KeyCtrlL}
	case "ctrl+t":
		return tea.KeyMsg{Type: tea.KeyCtrlT}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func press(t *testing.T, m *Model, keys ...string) {
	t.Helper()
	for _, k := range keys {
		_, cmd := m.Update(key(k))
		drain(t, m, cmd)
	}
}

func typeText(t *testing.T, m *Model, s string) {
	t.Helper()
	for _, r := range s {
		press(t, m, string(r))
	}
}

func start(t *testing.T, a *app.App) *Model {
	t.Helper()
	m := New(a)
	_ = m.filter.Cursor.SetMode(cursor.CursorStatic) // no blink timers in tests
	_ = m.cat.input.Cursor.SetMode(cursor.CursorStatic)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.ai().pct = 50    // most tests are not about the panel width (the default is 70)
	m.ai().away = true // most tests are not about the first-agent screen, whose input has the focus
	drain(t, m, loadCmd(a))
	a.RefreshStore() // what the background look does at startup
	return m
}

func wantIn(t *testing.T, view string, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if !strings.Contains(view, s) {
			t.Fatalf("view lacks %q:\n%s", s, view)
		}
	}
}

func wantNotIn(t *testing.T, view string, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if strings.Contains(view, s) {
			t.Fatalf("view should not contain %q:\n%s", s, view)
		}
	}
}

func TestEmptyWorkspace(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	wantIn(t, m.View(), "agentctl", "testfleet", "What should your first agent do?")
}

func TestAgentsListAndFilter(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "alpha-agent", "local")
	mustAgent(t, a, "beta-agent", "none")
	m := start(t, a)
	wantIn(t, m.View(), "Name", "Status", "alpha-agent", "beta-agent", "Agents", "2")

	press(t, m, "f")
	typeText(t, m, "beta")
	v := m.View()
	wantIn(t, v, "beta-agent")
	wantNotIn(t, v, "alpha-agent")
	// q while typing is text, not quit.
	press(t, m, "esc")
	wantIn(t, m.View(), "alpha-agent", "beta-agent")

	// Cursor moves and the help overlay opens and closes.
	press(t, m, "j")
	if m.selectedAgent().Name != "beta-agent" {
		t.Fatalf("cursor on %s", m.selectedAgent().Name)
	}
	press(t, m, "?")
	wantIn(t, m.View(), "permission catalogue")
	press(t, m, "x") // any key closes help
	wantIn(t, m.View(), "alpha-agent")

	_, cmd := m.Update(key("q"))
	if cmd == nil || cmd() != tea.Quit() {
		t.Fatal("q on the agents screen should quit")
	}
}

func TestDetailBindAndUnbind(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "alpha-agent", "none")
	mustRole(t, a, "echo-read", "echo:read", "channels:list")
	mustRole(t, a, "echo-admin", "echo:admin")
	m := start(t, a)

	press(t, m, "enter")
	v := m.View()
	wantIn(t, v, "alpha-agent", "No access yet")

	press(t, m, "b")
	wantIn(t, m.View(), "Give a role to alpha-agent", "echo-admin", "echo-read")
	press(t, m, "down", "enter") // echo-read
	v = m.View()
	wantIn(t, v, "Bind alpha-agent to echo-read", "create", "echo token", "apply")
	press(t, m, "y")

	st, _ := a.Load()
	ag, _ := st.Agent("alpha-agent")
	if len(st.BindingsForAgent(ag.ID)) != 1 {
		t.Fatalf("binding not created")
	}
	v = m.View()
	wantIn(t, v, "Gave role echo-read to alpha-agent", "echo", "echo-read", "echo:read;", "channels:list")

	// Switch to the echo tab.
	press(t, m, "tab")
	wantIn(t, m.View(), "echo-read")

	// Unbind, keeping the resources as an orphan.
	press(t, m, "u")
	wantIn(t, m.View(), "Remove role echo-read from alpha-agent", "delete its resources", "keep resources as orphans")
	press(t, m, "k")
	st, _ = a.Load()
	if len(st.Bindings) != 0 || len(st.Orphans) != 1 {
		t.Fatalf("bindings=%d orphans=%d", len(st.Bindings), len(st.Orphans))
	}
	wantIn(t, m.View(), "Removed role echo-read from alpha-agent (resources: keep)", "No access yet")

	press(t, m, "esc")
	wantIn(t, m.View(), "Name", "alpha-agent")
}

func TestDeleteAsksEveryTime(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "alpha-agent", "none")
	mustAgent(t, a, "beta-agent", "none")
	mustRole(t, a, "echo-read", "echo:read")
	if _, err := a.Bind("alpha-agent", "echo-read", ""); err != nil {
		t.Fatal(err)
	}
	m := start(t, a)

	press(t, m, "d")
	v := m.View()
	wantIn(t, v, "Delete agent alpha-agent?", "role echo-read", "delete agent and its cloud resources", "keep resources as orphans", "cancel")
	press(t, m, "c")
	if _, err := mustLoad(t, a).Agent("alpha-agent"); err != nil {
		t.Fatal("cancel deleted the agent")
	}
	wantNotIn(t, m.View(), "Delete agent")

	press(t, m, "d", "d")
	st := mustLoad(t, a)
	if _, err := st.Agent("alpha-agent"); err == nil {
		t.Fatal("agent not deleted")
	}
	if len(st.Orphans) != 0 {
		t.Fatal("delete mode should not leave orphans")
	}
	wantIn(t, m.View(), "Deleted agent alpha-agent (cloud resources: delete)", "beta-agent")

	// An agent without roles gets a plain yes/no.
	press(t, m, "d")
	wantIn(t, m.View(), "Delete agent beta-agent?", "nothing in the cloud changes")
	press(t, m, "y")
	wantIn(t, m.View(), "What should your first agent do?")
}

func mustLoad(t *testing.T, a *app.App) *model.State {
	t.Helper()
	st, err := a.Load()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestCatalogSearch(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, "c")
	wantIn(t, m.View(), "Permission catalogue", "echo (plugin)")
	press(t, m, "enter")
	wantIn(t, m.View(), "Catalogue: echo", "5 of 5 permissions", "echo:admin")
	typeText(t, m, "chan")
	v := m.View()
	wantIn(t, v, "2 of 5 permissions", "channels:join", "channels:list")
	wantNotIn(t, v, "echo:admin")
	typeText(t, m, " join")
	wantIn(t, m.View(), "1 of 5 permissions")
	press(t, m, "esc") // clears the query
	wantIn(t, m.View(), "5 of 5")
	press(t, m, "esc", "esc")
	wantIn(t, m.View(), "What should your first agent do?")
}

func TestRolesAndAudit(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "alpha-agent", "none")
	mustRole(t, a, "echo-read", "echo:read")
	if _, err := a.Bind("alpha-agent", "echo-read", ""); err != nil {
		t.Fatal(err)
	}
	m := start(t, a)
	press(t, m, "R")
	wantIn(t, m.View(), "Module", "echo-read", "alpha-agent")
	press(t, m, "enter")
	wantIn(t, m.View(), "What echo-read allows", "scopes:", "echo:read")
	press(t, m, "esc", "esc", "a")
	wantIn(t, m.View(), "Audit log", "agent.create", "role.create", "bind", "tester")
	press(t, m, "q")
	wantIn(t, m.View(), "alpha-agent", "Name")
}

func TestStartStopLocal(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "runner", "local")
	m := start(t, a)
	press(t, m, "s")
	wantIn(t, m.View(), "Started runner.", "running")
	press(t, m, "x")
	wantIn(t, m.View(), "Stopped runner.", "stopped")
}

func TestSmallWindowAndErrors(t *testing.T) {
	a := setup(t)
	for i := 0; i < 30; i++ {
		mustAgent(t, a, fmt.Sprintf("agent-%02d", i), "none")
	}
	m := start(t, a)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	v := m.View()
	if n := strings.Count(v, "\n"); n > 10 {
		t.Fatalf("view has %d lines for a 10-line window", n)
	}
	press(t, m, "G")
	wantIn(t, m.View(), "agent-29")
	// Starting a none-runtime agent fails and shows the error inline.
	press(t, m, "s")
	wantIn(t, m.View(), "error:")
}

// editFake is a built-in module that supports role add/remove.
type editFake struct{}

func init() { module.Register(editFake{}) }

func (editFake) Info() module.Info {
	return module.Info{Name: "tuiedit", Description: "editable test module", RoleSpec: []module.Field{
		{Name: "perms", Type: "[]string", Required: true, Description: "what to grant", Example: "[read, write]"},
		{Name: "ttl", Type: "int", Description: "minutes", Example: "60"},
	}}
}

// RolePermissions makes the module take part in the new-role permission check.
func (editFake) RolePermissions(spec map[string]any) []string   { return module.StrList(spec, "perms") }
func (editFake) ValidateRole(*module.Env, map[string]any) error { return nil }
func (editFake) Catalog(_ *module.Env, q string) ([]module.Permission, error) {
	return module.Filter([]module.Permission{{ID: "read", Kind: "scope"}, {ID: "write", Kind: "scope"}}, q), nil
}
func (editFake) Bind(*module.Env, module.Target, bool) ([]module.Change, map[string]string, error) {
	return []module.Change{{Op: "create", Resource: "res"}}, map[string]string{"r": "1"}, nil
}
func (editFake) Unbind(*module.Env, module.Target, bool) ([]module.Change, error) { return nil, nil }
func (editFake) Credentials(*module.Env, module.Target) (*module.Credentials, error) {
	return &module.Credentials{}, nil
}
func (editFake) Effective(*module.Env, module.Target) ([]string, error) { return nil, nil }
func (editFake) AddPermissions(spec map[string]any, ids []string) (map[string]any, error) {
	out := module.CopySpec(spec)
	module.SetList(out, "perms", module.AddToList(module.StrList(spec, "perms"), ids))
	return out, nil
}
func (editFake) RemovePermissions(spec map[string]any, ids []string) (map[string]any, error) {
	return spec, nil
}

func TestCatalogAddToRole(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "alpha-agent", "none")
	if _, err := a.CreateRole("te-role", "tuiedit", "", map[string]any{"perms": []any{"read"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Bind("alpha-agent", "te-role", ""); err != nil {
		t.Fatal(err)
	}
	m := start(t, a)
	press(t, m, "c", "down", "enter") // module tuiedit
	wantIn(t, m.View(), "Catalogue: tuiedit", "enter", "add to role")
	press(t, m, "down", "enter") // permission "write"
	wantIn(t, m.View(), "Add write to which role?", "te-role")
	press(t, m, "esc") // cancel
	wantNotIn(t, m.View(), "Add write to which role?")
	if got := module.StrList(mustLoad(t, a).Roles[0].Spec, "perms"); len(got) != 1 {
		t.Fatalf("esc changed the role: %v", got)
	}
	press(t, m, "enter", "enter")
	wantIn(t, m.View(), "Added write to te-role: run sync to apply to 1 bound agent(s)")
	if got := module.StrList(mustLoad(t, a).Roles[0].Spec, "perms"); strings.Join(got, ",") != "read,write" {
		t.Fatalf("perms = %v", got)
	}
}

func TestCatalogAddWithoutRoles(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, "c", "enter", "enter")
	wantIn(t, m.View(), "no echo roles yet: create one with agentctl role create")
}

func TestSplitCommand(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []string
		bad  bool
	}{
		{"", nil, false},
		{"  sleep   30 ", []string{"sleep", "30"}, false},
		{`python3 -c "print('a b')"`, []string{"python3", "-c", "print('a b')"}, false},
		{`echo 'it is' "say \"hi\"" a\b`, []string{"echo", "it is", `say "hi"`, `a\b`}, false},
		{`x "" ''`, []string{"x", "", ""}, false},
		{`a"b c"d`, []string{"ab cd"}, false},
		{`echo "open`, nil, true},
		{`echo 'open`, nil, true},
	} {
		got, err := splitCommand(c.in)
		if (err != nil) != c.bad {
			t.Fatalf("%q: err = %v", c.in, err)
		}
		if strings.Join(got, "|") != strings.Join(c.want, "|") || len(got) != len(c.want) {
			t.Fatalf("%q: got %q, want %q", c.in, got, c.want)
		}
	}
}

func TestNewAgentForm(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "aaa", "none")
	m := start(t, a)
	openCustom(t, m)
	wantIn(t, m.View(), "New agent", "name", "runtime", "command", "image", "workdir", "kind", "description", "‹ default ›", "ctrl+s")
	typeText(t, m, "bot")
	press(t, m, "tab", "right", "tab")
	wantIn(t, m.View(), "‹ local ›")
	typeText(t, m, `python3 -c "print('a b')"`)
	press(t, m, "ctrl+s")
	wantNotIn(t, m.View(), "New agent")
	wantIn(t, m.View(), "Created agent bot. Press enter, then b to bind a role.")
	ag, err := mustLoad(t, a).Agent("bot")
	if err != nil {
		t.Fatal(err)
	}
	if ag.Runtime.Type != "local" || strings.Join(ag.Runtime.Command, "|") != "python3|-c|print('a b')" || ag.Kind != model.KindCustom {
		t.Fatalf("agent = %+v", ag)
	}
	if sel := m.selectedAgent(); sel == nil || sel.Name != "bot" {
		t.Fatalf("selected %v, want bot", sel)
	}
}

func TestNewManagedAgentForm(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	openCustom(t, m)
	wantIn(t, m.View(), "managed", "access", "provider", "model", "task")
	typeText(t, m, "helper")
	press(t, m, "tab", "tab", "tab", "tab", "tab", "tab", "tab") // to "managed"
	press(t, m, "right", "tab", "right")                         // claude-code, access read
	press(t, m, "tab", "tab", "tab")                             // task
	typeText(t, m, "list the TODOs")
	press(t, m, "ctrl+s")
	wantNotIn(t, m.View(), "New agent")
	ag, err := mustLoad(t, a).Agent("helper")
	if err != nil {
		t.Fatal(err)
	}
	if ag.Kind != model.KindClaudeCode || ag.Managed == nil || ag.Managed.Access != "read" || ag.Managed.Task != "list the TODOs" || ag.Runtime.Type != "local" {
		t.Fatalf("agent = %+v managed %+v", ag, ag.Managed)
	}
	press(t, m, "enter")
	wantIn(t, m.View(), "read access")
}

func TestFormSwallowsGlobalKeys(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	openCustom(t, m)
	typeText(t, m, "q?R")
	if m.form == nil || m.help || m.screen != scrAgents {
		t.Fatalf("form closed or global key fired: form=%v help=%v", m.form, m.help)
	}
	if got := m.form.fields[0].in.Value(); got != "q?R" {
		t.Fatalf("typed %q", got)
	}
}

func TestFormValidationAndCancel(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	openCustom(t, m)
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "New agent", "name is required")
	// Entered values survive a failed submit.
	press(t, m, "tab", "tab")
	typeText(t, m, "sleep 5")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "name is required", "sleep 5")
	press(t, m, "esc")
	wantNotIn(t, m.View(), "New agent")
	if n := len(mustLoad(t, a).Agents); n != 0 {
		t.Fatalf("%d agents created", n)
	}
}

func TestFormDuplicateAgent(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "dup", "none")
	m := start(t, a)
	openCustom(t, m)
	typeText(t, m, "dup")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "New agent", `agent "dup" already exists`)
	if m.form == nil || m.form.fields[0].in.Value() != "dup" {
		t.Fatal("form closed or lost its values")
	}
	// Enter on the last field submits too; an unterminated quote is reported.
	press(t, m, "tab", "tab")
	typeText(t, m, `"oops`)
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "unterminated")
}

// pickModule opens the new-role picker on the roles screen and chooses a module.
func pickModule(t *testing.T, m *Model, name string) {
	t.Helper()
	press(t, m, "R", "n")
	if m.modal == nil {
		t.Fatalf("no module picker:\n%s", m.View())
	}
	for _, o := range m.modal.opts {
		if strings.Contains(o.label, name+" ") || strings.HasSuffix(o.label, name) {
			press(t, m, o.key)
			return
		}
	}
	t.Fatalf("no module %q in picker", name)
}

func TestNewRoleForm(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, "R")
	wantIn(t, m.View(), "No roles yet", "new role")
	pickModule(t, m, "tuiedit")
	wantIn(t, m.View(), "New tuiedit role", "Name", "Description", "Perms", "Advanced", "read, write")
	wantNotIn(t, m.View(), "YAML as", "read as YAML")
	typeText(t, m, "reader")
	press(t, m, "tab")
	typeText(t, m, "reads things")
	press(t, m, "tab")
	wantIn(t, m.View(), "What to grant.", "Separate items with commas")
	typeText(t, m, "read, write")
	press(t, m, "tab", "enter") // the Advanced row opens
	press(t, m, "tab")
	wantIn(t, m.View(), "Ttl")
	typeText(t, m, "60")
	press(t, m, "enter") // enter on the last field submits
	wantIn(t, m.View(), "Created tuiedit role reader. Give it to an agent from the agent's page (b).")
	r, err := mustLoad(t, a).Role("reader")
	if err != nil {
		t.Fatal(err)
	}
	if r.Module != "tuiedit" || r.Description != "reads things" {
		t.Fatalf("role = %+v", r)
	}
	if got := module.StrList(r.Spec, "perms"); strings.Join(got, ",") != "read,write" {
		t.Fatalf("perms = %#v", r.Spec["perms"])
	}
	if ttl, ok := r.Spec["ttl"].(int); !ok || ttl != 60 {
		t.Fatalf("ttl = %#v", r.Spec["ttl"])
	}
	if m.st.Roles[m.roles.cursor].Name != "reader" {
		t.Fatal("new role not selected")
	}
	// Required spec fields are enforced by the form.
	pickModule(t, m, "tuiedit")
	typeText(t, m, "other")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "Perms is required")
}

func TestNewRoleUnknownPermission(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	// tuiedit has no ids that its catalogue lacks except typos.
	pickModule(t, m, "tuiedit")
	typeText(t, m, "typo")
	press(t, m, "tab", "tab")
	typeText(t, m, "raed")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), `unknown permission "raed" (did you mean read?)`, "ctrl+s again to save anyway", "New tuiedit role")
	if n := len(mustLoad(t, a).Roles); n != 0 {
		t.Fatalf("%d roles saved", n)
	}
	// Unchanged values save on the second ctrl+s.
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "Created tuiedit role typo.")
	r, err := mustLoad(t, a).Role("typo")
	if err != nil || module.StrList(r.Spec, "perms")[0] != "raed" {
		t.Fatalf("role = %+v, %v", r, err)
	}
}

func TestListModalScrolls(t *testing.T) {
	md := &modal{title: "Pick", list: true}
	for i := 1; i <= 30; i++ {
		key := ""
		if i <= 9 {
			key = fmt.Sprint(i)
		}
		md.opts = append(md.opts, option{key, fmt.Sprintf("choice-%02d", i), nil})
	}
	v := md.view(80, 12)
	wantIn(t, v, "choice-01", "↓ ")
	wantNotIn(t, v, "choice-30", "↑ ")
	if n := strings.Count(v, "\n") + 1; n > 12 {
		t.Fatalf("modal has %d lines for 12", n)
	}
	for i := 0; i < 14; i++ {
		md.update(key("down"))
	}
	v = md.view(80, 12)
	wantIn(t, v, "choice-15", "↑ ", "↓ ", "more")
	if n := strings.Count(v, "\n") + 1; n > 12 {
		t.Fatalf("modal has %d lines for 12", n)
	}
	md.update(tea.KeyMsg{Type: tea.KeyEnd})
	wantIn(t, md.view(80, 12), "choice-30", "↑ ")
	md.update(tea.KeyMsg{Type: tea.KeyPgUp})
	if md.cursor >= 29 {
		t.Fatalf("pgup did not move: %d", md.cursor)
	}
	md.update(tea.KeyMsg{Type: tea.KeyHome})
	wantIn(t, md.view(80, 12), "choice-01")
	// Digit shortcuts still pick.
	md.opts[2].run = func() tea.Cmd { return tea.Quit }
	if closed, cmd := md.update(key("3")); !closed || cmd == nil {
		t.Fatal("digit shortcut did not pick")
	}
}

func TestListModalTruncatesLongOptions(t *testing.T) {
	md := &modal{title: "pick", list: true}
	for i := 0; i < 3; i++ {
		md.opts = append(md.opts, option{fmt.Sprint(i + 1), strings.Repeat("long description ", 20), nil})
	}
	out := md.view(60, 40)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	// border, title, blank, 3 options, border
	if len(lines) != 7 {
		t.Fatalf("got %d lines, options wrapped:\n%s", len(lines), out)
	}
	if !strings.Contains(out, "…") {
		t.Fatalf("no ellipsis:\n%s", out)
	}
}

func TestFormShortTerminalKeepsErrorVisible(t *testing.T) {
	f := newForm("New role")
	for i := 0; i < 12; i++ {
		f.add(fmt.Sprintf("field%02d", i), "", "hint text", false)
	}
	f.err = "unknown permission \"x\" (did you mean y?)"
	f.focus = 11
	v := f.view(80, 10)
	wantIn(t, v, "did you mean y?", "field11", "↑ ")
	if n := strings.Count(v, "\n") + 1; n > 10 {
		t.Fatalf("form is %d lines on a 10-line body:\n%s", n, v)
	}
}

func TestModalTinyHeightAndNoOptions(t *testing.T) {
	md := &modal{title: "pick", list: true}
	_ = md.view(80, 3) // no options: must not panic
	for i := 0; i < 20; i++ {
		md.opts = append(md.opts, option{"", fmt.Sprintf("choice-%02d", i), nil})
	}
	md.cursor = 12
	v := md.view(80, 4)
	wantIn(t, v, "choice-12")
	if strings.Contains(v, "more") {
		t.Fatalf("markers on a tiny terminal:\n%s", v)
	}
}

func TestLateCreateResultDoesNotSwitchScreen(t *testing.T) {
	m := start(t, setup(t))
	m.screen = scrRoles
	m.Update(agentCreatedMsg{f: newForm("closed"), name: "late-agent"})
	if m.screen != scrRoles {
		t.Fatalf("screen switched to %v", m.screen)
	}
	m.screen = scrAgents
	m.Update(roleModulesMsg{infos: []module.Info{{Name: "aws"}}})
	if m.modal != nil {
		t.Fatal("stale module list opened a picker on the agents screen")
	}
}

func TestWhoHas(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "bot-1", "none")
	mustAgent(t, a, "bot-2", "none")
	for _, r := range []struct{ name, perm string }{{"reader", "read"}, {"admin", "*"}} {
		if _, err := a.CreateRole(r.name, "tuiedit", "", map[string]any{"perms": []any{r.perm}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.Bind("bot-1", "reader", ""); err != nil {
		t.Fatal(err)
	}
	soon := time.Now().Add(3 * time.Hour)
	if _, err := a.BindExpiring("bot-2", "reader", "", &soon); err != nil {
		t.Fatal(err)
	}
	m := start(t, a)
	press(t, m, "R")
	wantIn(t, m.View(), "who has")
	// Enter on a role lists its bound agents with expiry above the spec.
	for i, r := range m.st.Roles {
		if r.Name == "reader" {
			m.roles.cursor = i
		}
	}
	press(t, m, "enter")
	wantIn(t, m.View(), "What reader allows", "Agents that have reader", "bot-1", "bot-2  (expires in ")
	press(t, m, "enter")

	press(t, m, "w")
	wantIn(t, m.View(), "Who has a permission?", "permission")
	press(t, m, "ctrl+s")
	wantIn(t, m.View(), "permission is required")
	typeText(t, m, "READ")
	press(t, m, "enter")
	v := m.View()
	wantIn(t, v, "Who has READ", "[TUIEDIT] role admin", "grants *", "no agents bound", "[TUIEDIT] role reader", "grants read", "agent bot-1", "agent bot-2")
	press(t, m, "esc")
	wantIn(t, m.View(), "Name", "Module")

	press(t, m, "w")
	typeText(t, m, "nothing")
	press(t, m, "enter")
	wantIn(t, m.View(), "[TUIEDIT] role admin") // "*" in a role matches anything
	press(t, m, "esc")

	// A result that arrives after the form was closed is ignored.
	press(t, m, "w")
	f := m.form
	press(t, m, "esc")
	m.Update(whoMsg{f: f, query: "x"})
	if m.screen != scrRoles || m.form != nil {
		t.Fatalf("stale result changed the screen: %v", m.screen)
	}

	// An older search's result must not clear a newer search's spinner.
	m.who.seq, m.busy = 5, "searching…"
	m.Update(whoMsg{f: f, seq: 4, query: "x"})
	if m.busy == "" {
		t.Fatal("stale result cleared the spinner")
	}
	// w does nothing while something else is busy.
	m.busy = "loading modules…"
	press(t, m, "w")
	if m.form != nil {
		t.Fatal("w opened a form while busy")
	}
}
