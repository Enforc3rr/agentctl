package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// The setup side of the review card (plan 0048): what happens when a setup
// step stops for something the user can do: Docker (mockup 30), a yes for an
// open port, a failed image build.

type (
	// dockerFixedMsg arrives when the fix command the user ran has ended.
	dockerFixedMsg struct {
		rv  *aiReview
		err error
	}
	// dockerWaitMsg arrives when the wait for the Docker daemon ends.
	dockerWaitMsg struct {
		rv *aiReview
		st app.DockerStatus
	}
)

func (rv *aiReview) dockerIssue() *app.DockerIssue {
	if rv.res != nil && rv.res.Issue != nil {
		return rv.res.Issue.Docker
	}
	return nil
}

func (rv *aiReview) dockerTitle() string {
	d := rv.dockerIssue()
	if d == nil {
		return "Docker"
	}
	switch d.State {
	case app.DockerNoBinary:
		return "Docker is not installed on this machine"
	case app.DockerStopped:
		return "Docker is not running"
	}
	return "Docker is not allowed for your user"
}

func (rv *aiReview) dockerLines(w int) []string {
	d := rv.dockerIssue()
	if d == nil {
		return nil
	}
	name := rv.plan.Agent.Name
	var out []string
	add := func(st func(string) string, text string) {
		for _, l := range wrapLines(printable(text), w-2) {
			out = append(out, "  "+st(l))
		}
	}
	plain := func(s string) string { return inkStyle.Render(s) }
	dim := func(s string) string { return dimStyle.Render(s) }
	add(plain, name+" was set to run in Docker, which keeps it apart from your files and logins.")
	out = append(out, "")
	out = append(out, "  "+keyStyle.Bold(true).Render(d.Fix.Title))
	if d.Fix.Display() != "" {
		out = append(out, "    "+capStyle.Render(d.Fix.Display()))
		out = append(out, "    "+keycap("enter")+" "+dimStyle.Render("run it here, then carry on"))
	}
	out = append(out, "    "+keycap("r")+" "+dimStyle.Render("check again, if you did it yourself"))
	for _, l := range wrapLines(printable(d.Fix.Note), w-6) {
		out = append(out, "    "+faintStyle.Render(l))
	}
	if d.Fix.Docs != "" && d.Fix.Display() == "" {
		out = append(out, "    "+dimStyle.Render(d.Fix.Docs))
	}
	out = append(out, "", "  "+keyStyle.Bold(true).Render("Or run without Docker"))
	out = append(out, "    "+keycap("w")+" "+dimStyle.Render("run "+name+" directly on this machine"))
	out = append(out, "    "+warnStyle.Render("it can then read what you can read"))
	if rv.notice != "" {
		out = append(out, "")
		add(func(s string) string { return warnStyle.Render(s) }, rv.notice)
	}
	if rv.waiting != "" {
		out = append(out, "")
		add(func(s string) string { return warnStyle.Render(s) }, rv.waiting)
	}
	out = append(out, "")
	if rv.res != nil {
		add(dim, rv.res.Left())
	}
	return out
}

func (rv *aiReview) confirmLines(w int) []string {
	var out []string
	if rv.res == nil || rv.res.Issue == nil {
		return nil
	}
	for _, l := range wrapLines(printable(rv.res.Issue.Confirm), w-2) {
		out = append(out, "  "+inkStyle.Render(l))
	}
	out = append(out, "", "  "+keycap("enter")+" "+dimStyle.Render("yes, open the port"),
		"  "+keycap("esc")+" "+dimStyle.Render("no, back to the review"), "",
		"  "+faintStyle.Render(rv.res.Left()))
	return out
}

// failedLines is the card after a setup step failed with nothing the user can
// fix in a screen of its own (a build that failed, a cancelled build).
func (rv *aiReview) failedSetupLines(w int) []string {
	r := rv.res
	var out []string
	for _, s := range r.Created {
		out = append(out, wrapMark(okStyle.Render("✓"), inkStyle, s, w)...)
	}
	out = append(out, wrapMark(errStyle.Render("✕"), titleStyle, r.Failed, w)...)
	if r.Err != nil {
		out = append(out, "")
		why := r.Err.Error()
		if r.Issue != nil && r.Issue.Plain != "" {
			why = r.Issue.Plain // the raw output is behind l
		}
		for _, l := range wrapLines(why, w-4) {
			out = append(out, "    "+errStyle.Render(l))
		}
	}
	out = append(out, "")
	for _, l := range wrapLines(r.Left(), w-2) {
		out = append(out, "  "+dimStyle.Render(l))
	}
	return out
}

// execFor runs Execute with a context esc can cancel and reports every step.
func (m *Model) aiExecuteSetup() tea.Cmd {
	rv, p := m.aiCard, m.ai()
	rv.phase, rv.err, rv.notice, rv.waiting = rvRunning, "", "", ""
	rv.hidden = false
	rv.started = time.Now()
	ctx, cancel := context.WithCancel(context.Background())
	rv.cancel = cancel
	p.seq++
	seq, pl := p.seq, p.planner
	return m.startBusy("creating…", func() tea.Msg {
		res, err := pl.Execute(ctx, rv.report)
		return aiExecMsg{seq, res, err}
	})
}

// aiOnSetupFailed picks the screen for a result that stopped at a setup step.
// It returns false when the result is not one.
func (m *Model) aiOnSetupFailed(rv *aiReview) bool {
	r := rv.res
	if r == nil || r.Failed == "" || !rv.isSetup(r.Failed) {
		return false
	}
	switch {
	case r.Issue != nil && r.Issue.Docker != nil:
		rv.phase = rvDocker
	case r.Issue != nil && r.Issue.Confirm != "":
		rv.phase = rvConfirm
	case r.Issue != nil && r.Issue.Fix != nil:
		rv.phase = rvFix
	default:
		rv.phase = rvDone
	}
	rv.hidden = false
	return true
}

// aiDockerKey handles the keys of the Docker screen.
func (m *Model) aiDockerKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	rv, p := m.aiCard, m.ai()
	d := rv.dockerIssue()
	if rv.waiting != "" {
		if k.String() == "esc" && rv.cancel != nil {
			rv.cancel()
		}
		return m, nil
	}
	switch k.String() {
	case "enter":
		if d == nil || len(d.Fix.Argv) == 0 {
			return m, nil
		}
		argv := d.Fix.Argv
		// fixed argv, no shell: the user sees the command and its password prompt
		c := exec.Command(argv[0], argv[1:]...)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		return m, tea.ExecProcess(c, func(err error) tea.Msg { return dockerFixedMsg{rv, err} })
	case "r":
		return m, m.aiWaitDocker(0)
	case "w":
		plan, err := p.planner.Edit("no_docker", "true")
		if err != nil {
			rv.notice = clean(err.Error())
			return m, nil
		}
		if plan != nil {
			rv.plan = cleanPlan(plan)
		}
		rv.phase, rv.res, rv.accepted, rv.err = rvReview, nil, false, ""
		m.aiLog("note", "Back to the review: it now runs on this machine, and says what that means.")
	case "esc":
		rv.phase, rv.res = rvReview, nil
		m.aiLog("note", "Back in the review. The plan is kept.")
	}
	return m, nil
}

// aiWaitDocker checks the daemon, for up to wait (0: once), then carries on.
func (m *Model) aiWaitDocker(wait time.Duration) tea.Cmd {
	rv := m.aiCard
	ctx, cancel := context.WithCancel(context.Background())
	rv.cancel = cancel
	if wait > 0 {
		rv.waiting = "Waiting for Docker to be ready (up to 2 minutes). esc stops waiting."
	}
	return m.startBusy("checking Docker…", func() tea.Msg {
		if wait == 0 {
			return dockerWaitMsg{rv, app.CheckDocker(ctx)}
		}
		return dockerWaitMsg{rv, app.WaitForDocker(ctx, wait, 2*time.Second)}
	})
}

func (m *Model) aiOnDockerFixed(msg dockerFixedMsg) tea.Cmd {
	rv := m.aiCard
	if rv == nil || msg.rv != rv {
		return nil
	}
	if msg.err != nil {
		rv.notice = "That did not finish: " + clean(msg.err.Error())
		return nil
	}
	d := rv.dockerIssue()
	if d != nil && !d.Fix.Wait {
		rv.notice = "Done. Log out and in again so it takes effect, start agentctl again, and press r."
		return nil
	}
	return m.aiWaitDocker(2 * time.Minute)
}

func (m *Model) aiOnDockerWait(msg dockerWaitMsg) tea.Cmd {
	rv := m.aiCard
	if rv == nil || msg.rv != rv {
		return nil
	}
	m.clearBusy("checking Docker…")
	rv.waiting, rv.cancel = "", nil
	if msg.st.State == app.DockerReady {
		return m.aiExecuteSetup() // carries on from the step that stopped
	}
	rv.notice = "Docker is still not answering."
	if msg.st.Detail != "" {
		rv.notice += " " + clean(msg.st.Detail)
	}
	return nil
}

// aiConfirmKey handles the yes for opening a port.
func (m *Model) aiConfirmKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	rv, p := m.aiCard, m.ai()
	switch k.String() {
	case "enter":
		if _, err := p.planner.Edit("accept_listener", "true"); err != nil {
			rv.err = clean(err.Error())
			rv.phase = rvReview
			return m, nil
		}
		return m, m.aiExecuteSetup()
	case "esc":
		rv.phase, rv.res = rvReview, nil
		m.aiLog("note", "Back in the review. The plan is kept.")
	}
	return m, nil
}

// aiShowBuildLog opens the tail of the last image build's output.
func (m *Model) aiShowBuildLog() {
	path := app.BuildLogPath()
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		m.setFlash(false, "There is no setup log yet.")
		return
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > 24 {
		lines = lines[len(lines)-24:]
	}
	var body []string
	for _, l := range lines {
		body = append(body, faintStyle.Render(clip(printable(l), 100)))
	}
	body = append(body, "", dimStyle.Render("Whole log: "+path))
	m.modal = &modal{title: "Setup log (last lines)", body: body, opts: []option{{"c", "close", nil}}}
}

var _ = fmt.Sprint

// aiCardShown is whether the review card is on screen: it is put aside (tab)
// while it runs so the rest of the panel stays usable.
func (m *Model) aiCardShown() bool { return m.aiCard != nil && !m.aiCard.hidden }

type fixDoneMsg struct {
	rv  *aiReview
	err error
}

func (rv *aiReview) fixIssue() *app.FixIssue {
	if rv.res != nil && rv.res.Issue != nil {
		return rv.res.Issue.Fix
	}
	return nil
}

// fixLines is the screen for a step the module says one command fixes
// (mockup 29): the module's words, the command, what enter and r do.
func (rv *aiReview) fixLines(w int) []string {
	f := rv.fixIssue()
	if f == nil {
		return nil
	}
	var out []string
	out = append(out, wrapMark(errStyle.Render("✕"), titleStyle, rv.res.Failed, w)...)
	out = append(out, "")
	for _, l := range wrapLines(printable(f.Problem), w-6) {
		out = append(out, "    "+inkStyle.Render(l))
	}
	if len(f.Command) > 0 {
		out = append(out, "", "    "+keyStyle.Bold(true).Render("Fix"))
		out = append(out, "    "+capStyle.Render(strings.Join(f.Command, " ")))
		out = append(out, "    "+keycap("enter")+" "+dimStyle.Render("run it here, then carry on"))
	}
	out = append(out, "    "+keycap("r")+" "+dimStyle.Render("try again, if you ran it yourself"))
	if f.Skip != "" {
		for i, l := range wrapLines(printable(f.Skip), w-12) {
			if i == 0 {
				out = append(out, "    "+keycap("c")+" "+dimStyle.Render(l))
			} else {
				out = append(out, "        "+dimStyle.Render(l))
			}
		}
	}
	if rv.notice != "" {
		out = append(out, "")
		for _, l := range wrapLines(printable(rv.notice), w-6) {
			out = append(out, "    "+warnStyle.Render(l))
		}
	}
	// the steps still to come
	for _, s := range rv.plan.Steps[min(len(rv.res.Created)+1, len(rv.plan.Steps)):] {
		out = append(out, wrapMark(faintStyle.Render("○"), dimStyle, s, w)...)
	}
	out = append(out, "", "  "+dimStyle.Render(rv.res.Left()))
	return out
}

func (m *Model) aiFixKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	rv := m.aiCard
	f := rv.fixIssue()
	switch k.String() {
	case "enter":
		if f == nil || len(f.Command) == 0 {
			return m, nil
		}
		c, err := m.app.FixCommand(f.Command)
		if err != nil {
			rv.notice = clean(err.Error())
			return m, nil
		}
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		return m, tea.ExecProcess(c, func(err error) tea.Msg { return fixDoneMsg{rv, err} })
	case "r":
		return m, m.aiExecuteSetup()
	case "c":
		if f == nil || f.Skip == "" {
			return m, nil
		}
		if _, err := m.ai().planner.Edit("no_chat", "true"); err != nil {
			rv.notice = clean(err.Error())
			return m, nil
		}
		return m, m.aiExecuteSetup()
	case "esc":
		rv.phase, rv.res, rv.notice = rvReview, nil, ""
		m.aiLog("note", "Back in the review. The plan is kept.")
	}
	return m, nil
}

func (m *Model) aiOnFixDone(msg fixDoneMsg) tea.Cmd {
	rv := m.aiCard
	if rv == nil || msg.rv != rv {
		return nil
	}
	if msg.err != nil {
		rv.notice = "That did not finish: " + clean(msg.err.Error())
		return nil
	}
	return m.aiExecuteSetup()
}
