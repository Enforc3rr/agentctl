package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// shortDir is a temp dir with a short path (control sockets live under it).
func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

// freshEnv points the identity and cache at an empty temp dir.
func freshEnv(t *testing.T) string {
	t.Helper()
	d := shortDir(t)
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(d, "id.txt"))
	t.Setenv("AGENTCTL_IDENTITY", "")
	t.Setenv("AGENTCTL_CACHE_DIR", filepath.Join(d, "cache"))
	t.Setenv("AGENTCTL_WORKSPACE", "")
	t.Setenv("AGENTCTL_NO_ANIMATION", "1")
	return d
}

func setupModel(t *testing.T, info app.SetupInfo) *Model {
	t.Helper()
	m := NewSetup(info)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 36})
	return m
}

func TestWizardCreatesWorkspaceAndShowsChecklist(t *testing.T) {
	env := freshEnv(t)
	cwd := filepath.Join(env, "proj")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	m := setupModel(t, app.SetupInfo{Dir: cwd})
	if cmd := m.Init(); cmd != nil {
		t.Fatal("setup Init must not load anything")
	}
	wantIn(t, m.View(), "Welcome to agentctl", "manages your AI agents", "create a workspace here", "Welcome")
	if _, err := os.Stat(filepath.Join(env, "id.txt")); err == nil {
		t.Fatal("identity created before the user agreed to anything")
	}

	press(t, m, "enter") // open the form
	if m.form == nil {
		t.Fatal("no form")
	}
	wantIn(t, m.View(), "New workspace", cwd)
	typeText(t, m, "fleet")
	press(t, m, "ctrl+s")
	if m.form != nil {
		t.Fatalf("form still open: %s", m.form.err)
	}
	v := m.View()
	wantIn(t, v, "Workspace created", "fleet", "Back this file up", "I also created your identity", filepath.Join(env, "id.txt"))
	if _, err := os.Stat(filepath.Join(cwd, "agentctl.yaml")); err != nil {
		t.Fatalf("workspace not created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cwd, "state.age")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(env, "id.txt")); err != nil {
		t.Fatal("identity not created")
	}

	press(t, m, "enter") // continue to the checklist
	if m.screen != scrChecklist || m.app == nil {
		t.Fatalf("screen = %v, app = %v", m.screen, m.app)
	}
	v = m.View()
	wantIn(t, v, "Next", "connect a module", "add an API key", "launch an agent", "Go to the agents screen")
	wantNotIn(t, v, "coming soon")
	// The items open the settings and launch screens.
	press(t, m, "enter")
	if m.screen != scrSettings {
		t.Fatalf("first item opened %v", m.screen)
	}
	press(t, m, "esc")
	m.screen = scrChecklist
	press(t, m, "down", "down", "enter")
	if m.form == nil || !strings.Contains(m.View(), "New agent") {
		t.Fatalf("launch item did not open the launch form (screen %v)", m.screen)
	}
	press(t, m, "esc")
	m.screen = scrChecklist
	wizState(m).cursor = 3
	press(t, m, "enter")
	if m.screen != scrAgents {
		t.Fatalf("screen = %v", m.screen)
	}
	wantIn(t, m.View(), "fleet", "What should your first agent do?")
}

func TestWizardRuntimeChoiceIsSaved(t *testing.T) {
	env := freshEnv(t)
	dir := filepath.Join(env, "dockerws")
	m := setupModel(t, app.SetupInfo{Dir: env})
	press(t, m, "p") // other folder: the folder field comes first
	for range env {  // clear the prefilled folder
		press(t, m, "backspace")
	}
	typeText(t, m, dir)
	press(t, m, "tab", "tab", "tab", "right") // name, your name, runtime -> docker
	if m.form.value(3) != "docker" {
		t.Fatalf("runtime = %q", m.form.value(3))
	}
	press(t, m, "ctrl+s")
	if m.form != nil {
		t.Fatalf("form: %s", m.form.err)
	}
	a, err := app.OpenAt(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if a.WS.Config.Runtime.Default != "docker" || a.WS.Config.Runtime.DockerImage != "alpine:3" {
		t.Fatalf("runtime = %+v", a.WS.Config.Runtime)
	}
}

func TestWizardFormErrorKeepsForm(t *testing.T) {
	env := freshEnv(t)
	dir := filepath.Join(env, "ws")
	if _, err := workspace.Init(dir, "x", "me"); err != nil {
		t.Fatal(err)
	}
	m := setupModel(t, app.SetupInfo{Dir: dir})
	press(t, m, "enter", "ctrl+s")
	if m.form == nil || !strings.Contains(m.form.err, "already exists") {
		t.Fatalf("form = %v", m.form)
	}
	press(t, m, "esc")
	if m.screen != scrWelcome {
		t.Fatalf("screen = %v", m.screen)
	}
}

func TestWizardDoesNotQuitUntilAsked(t *testing.T) {
	freshEnv(t)
	m := setupModel(t, app.SetupInfo{Dir: shortDir(t)})
	for _, k := range []string{"x", "esc", "?", "any", "down", "up", "enter", "esc"} {
		_, cmd := m.Update(key(k))
		if cmd != nil && cmd() == (tea.QuitMsg{}) {
			t.Fatalf("%q quit the wizard", k)
		}
	}
	m = setupModel(t, app.SetupInfo{Dir: shortDir(t)})
	if _, cmd := m.Update(key("q")); cmd == nil || cmd() != (tea.QuitMsg{}) {
		t.Fatal("q must quit the welcome screen")
	}
}

func TestWizardExistingWorkspaceWithoutIdentity(t *testing.T) {
	env := freshEnv(t)
	// A teammate's workspace: made with another identity.
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(env, "teammate.txt"))
	dir := filepath.Join(env, "shared")
	if _, err := workspace.Init(dir, "shared", "teammate"); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(env, "me", "id.txt")
	t.Setenv("AGENTCTL_IDENTITY_FILE", mine)

	_, err := app.OpenAt(context.Background(), dir)
	info, ok := app.DetectSetup(err, dir)
	if !ok || info.WorkspaceDir != dir {
		t.Fatalf("DetectSetup = %+v %v (open error %v)", info, ok, err)
	}
	m := setupModel(t, info)
	wantIn(t, m.View(), "no identity", dir, "create my identity")
	press(t, m, "enter")
	if m.screen != scrNotMember {
		t.Fatalf("screen = %v", m.screen)
	}
	id, err := workspace.LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	key := id.Recipient().String()
	wantIn(t, m.View(), "not a member", key, "agentctl team add", "Back it up", mine)
	// r checks again: still not a member.
	press(t, m, "r")
	wantIn(t, m.View(), "Still not a member")
	if m.screen != scrNotMember {
		t.Fatalf("screen = %v", m.screen)
	}
	// The teammate adds us; pulling the change and pressing r gets us in.
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(env, "teammate.txt"))
	tm, err := workspace.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := tm.UpdateConfigState(func(c *workspace.Config, _ *model.State) error {
		c.Recipients = append(c.Recipients, workspace.Recipient{Name: "me", Key: key})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTCTL_IDENTITY_FILE", mine)
	press(t, m, "r")
	if m.screen != scrAgents || m.app == nil {
		t.Fatalf("screen = %v after being added:\n%s", m.screen, m.View())
	}
}

func TestNotMemberOfOpenedWorkspace(t *testing.T) {
	env := freshEnv(t)
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(env, "teammate.txt"))
	dir := filepath.Join(env, "shared")
	if _, err := workspace.Init(dir, "shared", "teammate"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(env, "me.txt"))
	if _, _, err := workspace.EnsureIdentity(); err != nil {
		t.Fatal(err)
	}
	a, err := app.OpenAt(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	m := New(a)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 36})
	drain(t, m, loadCmd(a))
	if m.screen != scrNotMember {
		t.Fatalf("screen = %v", m.screen)
	}
	v := m.View()
	wantIn(t, v, "not a member", a.WS.PublicKey(), "team add", "shared")
	wantNotIn(t, v, "error:")
	if _, cmd := m.Update(key("q")); cmd == nil || cmd() != (tea.QuitMsg{}) {
		t.Fatal("q must quit")
	}
}

func TestChecklistIsDataDriven(t *testing.T) {
	freshEnv(t)
	const id screen = "settings-test"
	registerChecklist(ChecklistItem{ID: "t", Label: "tune the thing", Hint: "h", Screen: id, Order: 5})
	t.Cleanup(func() { delete(checklist, "t"); delete(screens, id) })
	m := setupModel(t, app.SetupInfo{Dir: shortDir(t)})
	m.screen = scrChecklist
	v := m.View()
	wantIn(t, v, "tune the thing")
	if strings.Contains(strings.Split(strings.Split(v, "tune the thing")[1], "\n")[0], "coming soon") == false {
		t.Fatal("item without a screen must read coming soon")
	}
	register(ScreenFuncs{Id: id, Name: "settings test", ViewFn: func(*Model) (string, string) { return "the settings", "" }})
	v = m.View()
	if strings.Contains(strings.Split(strings.Split(v, "tune the thing")[1], "\n")[0], "coming soon") {
		t.Fatal("registered screen did not enable the item")
	}
	press(t, m, "enter") // first item by order is "tune the thing"
	if m.screen != id {
		t.Fatalf("screen = %v", m.screen)
	}
}
