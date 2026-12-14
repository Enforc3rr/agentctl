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
	wantIn(t, m.View(), "serve: built-in")
	// The status line follows reality.
	a.StopBuiltinServe()
	drain(t, m, serveStatusCmd(a, true))
	wantIn(t, m.View(), "serve: off")
}

func TestServeOffPolicy(t *testing.T) {
	a := serveApp(t)
	a.WS.Config.TUI.Serve = workspace.ServeOff
	m := serveModel(t, a)
	if a.HasBuiltinServe() {
		t.Fatal("started although tui.serve is off")
	}
	wantIn(t, m.View(), "serve: off")
}

func TestServeRunningElsewhereIsNotStartedTwice(t *testing.T) {
	a := serveApp(t)
	unlock, err := a.ServeLock() // another serve process holds the lock
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	other := &app.App{WS: a.WS, Ctx: context.Background()}
	m := serveModel(t, other)
	if other.HasBuiltinServe() {
		t.Fatal("started a second serve")
	}
	wantIn(t, m.View(), "serve: running (pid ")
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
	wantIn(t, m.View(), "serve: off", "not a socket")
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

func TestQuitCtrlCTwiceStops(t *testing.T) {
	a := serveApp(t)
	m := serveModel(t, a)
	m.st.Agents[0].Status = model.StatusRunning
	if _, cmd := m.Update(key("ctrl+c")); quits(cmd) || m.modal == nil {
		t.Fatal("first ctrl+c should ask")
	}
	if _, cmd := m.Update(key("ctrl+c")); !quits(cmd) || m.handover {
		t.Fatal("second ctrl+c should quit and stop")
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
	old := os.Stderr
	restore := quietStderr(path)
	os.Stderr.WriteString("stray warning\n")
	restore()
	if os.Stderr != old {
		t.Fatal("stderr not restored")
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "stray warning") {
		t.Fatalf("log = %q", b)
	}
}

func TestWarningsShowAsFlash(t *testing.T) {
	a := serveApp(t)
	m := start(t, a)
	m.Update(warnMsg("WARNING: the recipient list changed"))
	wantIn(t, m.View(), "recipient list changed")
}
