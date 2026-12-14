package tui

import (
	"fmt"
	"log"
	"os"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// Built-in serve. Chat and heartbeats need `agentctl serve`; the TUI starts
// the control server in its own process when none runs, shows its state in the
// header, and on quit either stops it or hands it to a detached
// `agentctl serve`. The policy is tui.serve in agentctl.yaml (auto, off,
// background).

type serveMsg struct {
	st  app.ServeStatus
	err error
}

type warnMsg string

// tuiLogf receives log lines of background work (never the screen). Run points
// it at .agentctl/tui.log.
var tuiLogf = func(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) }

// serveStartCmd starts the built-in serve unless the policy is off or one
// already runs.
func serveStartCmd(a *app.App) tea.Cmd {
	return func() tea.Msg {
		if a.WS.Config.TUI.ServePolicy() == workspace.ServeOff {
			return serveMsg{st: a.ServeState()}
		}
		if st := a.ServeState(); st.Mode != "off" {
			return serveMsg{st: st}
		}
		_, err := a.StartBuiltinServe(tuiLogf)
		return serveMsg{st: a.ServeState(), err: err}
	}
}

// serveStatusCmd refreshes the status line; it does nothing unless the
// program manages serve (Run sets serveAuto).
func serveStatusCmd(a *app.App, auto bool) tea.Cmd {
	if !auto {
		return nil
	}
	return func() tea.Msg { return serveMsg{st: a.ServeState()} }
}

// serveLine is the status text: serve: built-in, serve: running (pid N), serve: off.
func (m *Model) serveLine() string {
	var s string
	switch m.serveSt.Mode {
	case "built-in":
		s = okStyle.Render("serve: built-in")
	case "running":
		if m.serveSt.PID > 0 {
			s = okStyle.Render(fmt.Sprintf("serve: running (pid %d)", m.serveSt.PID))
		} else {
			s = okStyle.Render("serve: running")
		}
	default:
		s = warnStyle.Render("serve: off")
		if m.serveErr != "" {
			s += dimStyle.Render(" (" + m.serveErr + ")")
		}
	}
	return s
}

func (m *Model) runningAgents() int {
	n := 0
	if m.st != nil {
		for _, a := range m.st.Agents {
			if a.Status == model.StatusRunning {
				n++
			}
		}
	}
	return n
}

const quitTitle = "Agents are still running"

// quit leaves the TUI. With a built-in serve and running agents it asks
// whether to stop serve or keep it running in the background (the policy
// background keeps it without asking). Ctrl+c while that question is open
// quits and stops it.
func (m *Model) quit(force bool) (tea.Model, tea.Cmd) {
	if m.app == nil || !m.app.HasBuiltinServe() {
		return m, tea.Quit
	}
	if m.modal != nil && m.modal.title == quitTitle {
		return m, tea.Quit
	}
	n := m.runningAgents()
	if n == 0 {
		return m, tea.Quit
	}
	if m.app.WS.Config.TUI.ServePolicy() == workspace.ServeBackground {
		m.handover = true
		return m, tea.Quit
	}
	m.form, m.help = nil, false
	m.modal = &modal{
		title: quitTitle,
		body: []string{
			plural(n, "agent is", "agents are") + " running. Chat and heartbeats need serve,",
			"which is running inside this TUI.",
		},
		opts: []option{
			{key: "s", label: "stop serve", run: func() tea.Cmd { m.handover = false; return tea.Quit }},
			{key: "k", label: "keep serve running in the background", run: func() tea.Cmd { m.handover = true; return tea.Quit }},
			{key: "c", label: "cancel"},
		},
	}
	m.anim.modalAt = m.anim.clock
	return m, nil
}

// finishServe runs after the program has exited: stop the built-in serve or
// hand it over, and say what happened.
func finishServe(m *Model) {
	if m == nil || m.app == nil || !m.app.HasBuiltinServe() {
		return
	}
	if !m.handover {
		m.app.StopBuiltinServe()
		return
	}
	exe, err := os.Executable()
	if err == nil {
		err = m.app.HandOver(exe)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "agentctl: could not keep serve running in the background: %v\nagentctl: stopping serve.\n", err)
		m.app.StopBuiltinServe()
		return
	}
	st := m.app.ServeState()
	fmt.Fprintf(os.Stderr, "agentctl: serve keeps running in the background (pid %d, log %s). Stop it with: kill %d\n", st.PID, m.app.WS.LocalPath("serve.log"), st.PID)
}

// ---- running the program ----

// Run starts the TUI on the terminal.
func Run(a *app.App) error { return runModel(New(a)) }

// RunSetup starts the TUI in first-run mode: there is no workspace to open
// (or no identity for it), so it shows the welcome wizard.
func RunSetup(info app.SetupInfo) error { return runModel(NewSetup(info)) }

func runModel(m *Model) error {
	m.serveAuto = true
	path := os.DevNull
	if m.app != nil {
		if err := os.MkdirAll(m.app.WS.LocalPath(), 0o700); err == nil {
			path = m.app.WS.LocalPath("tui.log")
		}
	}
	restore := quietStderr(path)
	p := tea.NewProgram(m, tea.WithAltScreen())
	sink = func(s string) { p.Send(warnMsg(s)) }
	hookWarnings(m.app)
	final, err := p.Run()
	sink = nil
	restore()
	if fm, ok := final.(*Model); ok {
		finishServe(fm)
	}
	return err
}

// sink delivers warnings from app and workspace code to the screen.
var sink func(string)

func hookWarnings(a *app.App) {
	if a == nil || sink == nil {
		return
	}
	s := sink
	a.WS.OnWarn = s
	a.Notice = s
}

// quietStderr sends os.Stderr and the log package to a file while the TUI
// owns the terminal: a stray write would corrupt the screen. It returns the
// function that undoes it.
func quietStderr(path string) func() {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		f, err = os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			return func() {}
		}
	}
	old := os.Stderr
	os.Stderr = f
	log.SetOutput(f)
	return func() {
		os.Stderr = old
		log.SetOutput(old)
		f.Close()
	}
}
