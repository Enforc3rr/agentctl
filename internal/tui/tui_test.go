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

// drain runs commands and feeds their messages back, skipping timers.
func drain(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for steps := 0; len(queue) > 0 && steps < 200; steps++ {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		ch := make(chan tea.Msg, 1)
		go func() { ch <- c() }()
		var msg tea.Msg
		select {
		case msg = <-ch:
		case <-time.After(1500 * time.Millisecond):
			continue // a timer (tick, blink): drop it
		}
		switch mm := msg.(type) {
		case nil, tickMsg, spinner.TickMsg, tea.QuitMsg:
			continue
		case tea.BatchMsg:
			queue = append(queue, mm...)
			continue
		}
		if strings.HasPrefix(fmt.Sprintf("%T", msg), "cursor.") {
			continue
		}
		_, next := m.Update(msg)
		queue = append(queue, next)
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
	drain(t, m, loadCmd(a))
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
	wantIn(t, m.View(), "agentctl", "testfleet", "No agents yet")
}

func TestAgentsListAndFilter(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "alpha-agent", "local")
	mustAgent(t, a, "beta-agent", "none")
	m := start(t, a)
	wantIn(t, m.View(), "NAME", "STATUS", "alpha-agent", "beta-agent", "claude-code", "created", "2 agents")

	press(t, m, "/")
	typeText(t, m, "beta")
	v := m.View()
	wantIn(t, v, "beta-agent", "1 agent")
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
	wantIn(t, m.View(), "bind a role")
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
	wantIn(t, v, "alpha-agent", "All", "No roles bound")

	press(t, m, "b")
	wantIn(t, m.View(), "Bind a role to alpha-agent", "echo-admin", "echo-read")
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
	wantIn(t, v, "Bound alpha-agent to echo-read", "ECHO", "role echo-read", "echo:read (token tok-", "channels:list")

	// Switch to the ECHO tab.
	press(t, m, "tab")
	wantIn(t, m.View(), "role echo-read")

	// Unbind, keeping the resources as an orphan.
	press(t, m, "u")
	wantIn(t, m.View(), "Unbind echo-read from alpha-agent", "delete", "keep as orphan")
	press(t, m, "k")
	st, _ = a.Load()
	if len(st.Bindings) != 0 || len(st.Orphans) != 1 {
		t.Fatalf("bindings=%d orphans=%d", len(st.Bindings), len(st.Orphans))
	}
	wantIn(t, m.View(), "Unbound echo-read from alpha-agent (resources: keep)", "No roles bound")

	press(t, m, "esc")
	wantIn(t, m.View(), "NAME", "alpha-agent")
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
	wantIn(t, v, "Delete agent alpha-agent?", "role echo-read", "delete them", "keep as orphans", "cancel")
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
	wantIn(t, m.View(), "No agents yet")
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
	wantIn(t, m.View(), "No agents yet")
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
	wantIn(t, m.View(), "MODULE", "echo-read", "alpha-agent")
	press(t, m, "enter")
	wantIn(t, m.View(), "spec of echo-read", "scopes:", "echo:read")
	press(t, m, "esc", "esc", "a")
	wantIn(t, m.View(), "audit log", "agent.create", "role.create", "bind", "tester")
	press(t, m, "q")
	wantIn(t, m.View(), "alpha-agent", "NAME")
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
