package tui

import (
	"context"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// serveApp is a workspace in a short path with one agent.
func serveApp(t *testing.T) *app.App {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("unix sockets and flock")
	}
	env := freshEnv(t)
	ws, err := workspace.Init(filepath.Join(env, "ws"), "fleet", "tester")
	if err != nil {
		t.Fatal(err)
	}
	a := &app.App{WS: ws, Ctx: context.Background()}
	if _, err := a.CreateAgent(app.CreateAgentOpts{Name: "bot", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.StopBuiltinServe)
	return a
}

func serveModel(t *testing.T, a *app.App) *Model {
	t.Helper()
	m := start(t, a)
	m.serveAuto = true
	drain(t, m, serveStartCmd(a))
	return m
}

func TestBuiltinServeStartsWithTheTUI(t *testing.T) {
	a := serveApp(t)
	m := serveModel(t, a)
	if !a.HasBuiltinServe() {
		t.Fatal("serve not started")
	}
	wantIn(t, m.View(), "● serve on")
	// The status line follows reality.
	a.StopBuiltinServe()
	drain(t, m, serveStatusCmd(a, true, false)) // nothing may start here
	wantIn(t, m.View(), "○ serve off")
	if a.HasBuiltinServe() {
		t.Fatal("status check started serve although starting was not allowed")
	}
}

// A second TUI shows "running" while the first has serve; when the first
// quits, the next status check starts the built-in one.
func TestSecondTUITakesOverServe(t *testing.T) {
	a := serveApp(t)
	first := serveModel(t, a)
	_ = first
	b := &app.App{WS: a.WS, Ctx: context.Background()}
	t.Cleanup(b.StopBuiltinServe)
	m := serveModel(t, b)
	wantIn(t, m.View(), "● serve on")
	if m.serveSt.Mode != "running" || m.serveSt.PID == 0 {
		t.Fatalf("serve state = %+v", m.serveSt)
	}
	a.StopBuiltinServe() // the first TUI quits
	drain(t, m, serveStatusCmd(b, true, true))
	if !b.HasBuiltinServe() {
		t.Fatal("the second TUI did not take over serve")
	}
	wantIn(t, m.View(), "● serve on")
}

func TestNoServeInNotMemberWorkspace(t *testing.T) {
	env := freshEnv(t)
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(env, "mate.txt"))
	ws, err := workspace.Init(filepath.Join(env, "ws"), "shared", "mate")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(env, "me.txt"))
	if _, _, err := workspace.EnsureIdentity(); err != nil {
		t.Fatal(err)
	}
	a, err := app.OpenAt(context.Background(), ws.Dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.StopBuiltinServe)
	m := start(t, a)
	m.serveAuto = true
	drain(t, m, serveStartCmd(a))
	if a.HasBuiltinServe() {
		t.Fatal("serve started in a workspace this identity cannot read")
	}
	if m.serveErr != "" {
		t.Fatalf("serveErr = %q", m.serveErr)
	}
	drain(t, m, serveStatusCmd(a, true, m.screen != scrNotMember))
	if a.HasBuiltinServe() {
		t.Fatal("status check started serve in a not-a-member workspace")
	}
}

func TestServeStatusStaysOnNarrowTerminal(t *testing.T) {
	a := serveApp(t)
	m := serveModel(t, a)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 20})
	first := strings.Split(m.View(), "\n")[0]
	if !strings.Contains(first, "serve on") {
		t.Fatalf("header = %q", first)
	}
}

func TestServeOffPolicy(t *testing.T) {
	a := serveApp(t)
	a.WS.Config.TUI.Serve = workspace.ServeOff
	m := serveModel(t, a)
	if a.HasBuiltinServe() {
		t.Fatal("started although tui.serve is off")
	}
	wantIn(t, m.View(), "○ serve off")
}

func TestServeRunningElsewhereIsNotStartedTwice(t *testing.T) {
	a := serveApp(t)
	if _, err := a.StartBuiltinServe(nil); err != nil { // stands for another serve process
		t.Fatal(err)
	}
	other := &app.App{WS: a.WS, Ctx: context.Background()}
	t.Cleanup(other.StopBuiltinServe)
	m := serveModel(t, other)
	if other.HasBuiltinServe() {
		t.Fatal("started a second serve")
	}
	wantIn(t, m.View(), "● serve on")
	if m.serveSt.Mode != "running" {
		t.Fatalf("serve state = %+v", m.serveSt)
	}
}

func TestServeStartFailureIsShownNotFatal(t *testing.T) {
	a := serveApp(t)
	// A file where the socket should go makes the start fail.
	if err := os.MkdirAll(a.WS.LocalPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.ControlSocket(), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := serveModel(t, a)
	wantIn(t, m.View(), "○ serve off", "not a socket")
}

func quits(cmd tea.Cmd) bool { return cmd != nil && cmd() == (tea.QuitMsg{}) }

func TestQuitAsksWhenAgentsRun(t *testing.T) {
	a := serveApp(t)
	m := serveModel(t, a)
	// No agent running: q quits at once, serve stops in finishServe.
	if _, cmd := m.Update(key("q")); !quits(cmd) {
		t.Fatal("q with no running agents must quit")
	}
	m.st.Agents[0].Status = model.StatusRunning
	_, cmd := m.Update(key("q"))
	if quits(cmd) || m.modal == nil || m.modal.title != quitTitle {
		t.Fatalf("no question asked: modal %v", m.modal)
	}
	wantIn(t, m.View(), "1 agent is running", "stop serve", "keep serve running in the background")
	// Cancel stays.
	press(t, m, "c")
	if m.modal != nil {
		t.Fatal("cancel left the modal open")
	}
	// Stop.
	m.Update(key("q"))
	_, cmd = m.Update(key("s"))
	if !quits(cmd) || m.handover {
		t.Fatalf("stop: handover=%v", m.handover)
	}
	finishServe(m)
	if a.HasBuiltinServe() {
		t.Fatal("finishServe left serve running")
	}
	if st := a.ServeState(); st.Mode != "off" {
		t.Fatalf("state after stop: %+v", st)
	}
}

func TestQuitKeepRunningChoice(t *testing.T) {
	a := serveApp(t)
	m := serveModel(t, a)
	m.st.Agents[0].Status = model.StatusRunning
	m.Update(key("q"))
	_, cmd := m.Update(key("k"))
	if !quits(cmd) || !m.handover {
		t.Fatalf("keep: handover=%v", m.handover)
	}
}

func TestCtrlCQuitsWithoutAsking(t *testing.T) {
	a := serveApp(t)
	m := serveModel(t, a)
	m.st.Agents[0].Status = model.StatusRunning
	if _, cmd := m.Update(key("ctrl+c")); !quits(cmd) || m.modal != nil || m.handover {
		t.Fatal("ctrl+c should quit and stop serve without a question")
	}
	// ... and closes the question when it is open.
	m.Update(key("q"))
	if m.modal == nil {
		t.Fatal("q should ask")
	}
	if _, cmd := m.Update(key("ctrl+c")); !quits(cmd) || m.handover {
		t.Fatal("ctrl+c in the question should quit and stop")
	}
}

func TestBackgroundPolicyKeepsWithoutAsking(t *testing.T) {
	a := serveApp(t)
	a.WS.Config.TUI.Serve = workspace.ServeBackground
	m := serveModel(t, a)
	m.st.Agents[0].Status = model.StatusRunning
	if _, cmd := m.Update(key("q")); !quits(cmd) || !m.handover || m.modal != nil {
		t.Fatalf("handover=%v modal=%v", m.handover, m.modal)
	}
}

func TestQuitWithoutBuiltinServeJustQuits(t *testing.T) {
	a := serveApp(t)
	a.WS.Config.TUI.Serve = workspace.ServeOff
	m := serveModel(t, a)
	m.st.Agents[0].Status = model.StatusRunning
	if _, cmd := m.Update(key("q")); !quits(cmd) {
		t.Fatal("must quit without asking when the TUI runs no serve")
	}
}

func TestQuietStderr(t *testing.T) {
	path := filepath.Join(shortDir(t), "tui.log")
	restore := quietStderr(path)
	os.Stderr.WriteString("stray warning\n")
	// A write straight to descriptor 2 (a child, a runtime panic) is caught too.
	syscallWrite2(t, "fd2 write\n")
	restore()
	os.Stderr.WriteString("after restore\n")
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "stray warning") || !strings.Contains(string(b), "fd2 write") || strings.Contains(string(b), "after restore") {
		t.Fatalf("log = %q", b)
	}
}

func TestWarningsShowAsFlash(t *testing.T) {
	a := serveApp(t)
	m := start(t, a)
	m.Update(warnMsg("WARNING: the recipient list changed"))
	wantIn(t, m.View(), "recipient list changed")
}
