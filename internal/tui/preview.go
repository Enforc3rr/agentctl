package tui

import (
	"context"
	"errors"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// Preview support for tools/tuishots: it renders screens from in-memory sample
// data and drives the virtual animation clock by hand, so frames can be
// written to files without a terminal, a real workspace's data or any tick.

// NewPreview builds a model for a (a throwaway workspace) showing st, at the
// given size, with the serve badge on.
func NewPreview(a *app.App, st *model.State, w, h int) *Model {
	m := New(a)
	m.SetAnimations(true)
	m.width, m.height = w, h
	m.st = st
	m.serveSt, m.serveKnow = app.ServeStatus{Mode: "built-in"}, true
	m.clampAll()
	m.PreviewSettle()
	return m
}

// NewSetupPreview is the first-run wizard's model, settled.
func NewSetupPreview(info app.SetupInfo, w, h int) *Model {
	m := NewSetup(info)
	m.SetAnimations(true)
	m.width, m.height = w, h
	m.PreviewSettle()
	return m
}

func (m *Model) clampAll() {
	if m.st != nil {
		m.clamp()
	}
}

// PreviewKey sends a key by name: "down", "enter", "esc", "tab", or a single
// character such as "n" or "?".
func (m *Model) PreviewKey(name string) {
	var k tea.KeyMsg
	switch name {
	case "up":
		k = tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		k = tea.KeyMsg{Type: tea.KeyDown}
	case "left":
		k = tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		k = tea.KeyMsg{Type: tea.KeyRight}
	case "enter":
		k = tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		k = tea.KeyMsg{Type: tea.KeyEsc}
	case "tab":
		k = tea.KeyMsg{Type: tea.KeyTab}
	case "ctrl+s":
		k = tea.KeyMsg{Type: tea.KeyCtrlS}
	case "ctrl+left":
		k = tea.KeyMsg{Type: tea.KeyCtrlLeft}
	case "ctrl+right":
		k = tea.KeyMsg{Type: tea.KeyCtrlRight}
	case "ctrl+o":
		k = tea.KeyMsg{Type: tea.KeyCtrlO}
	case " ":
		k = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	default:
		k = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(name)}
	}
	m.Update(k)
}

// PreviewAdvance moves the virtual clock forward by d.
func (m *Model) PreviewAdvance(d time.Duration) {
	m.anim.clock += d
	m.track()
}

// PreviewSettle runs the clock until every fade and slide has finished (the
// running dot keeps breathing, which is not "moving").
func (m *Model) PreviewSettle() {
	for i := 0; i < 400 && m.moving(); i++ {
		m.PreviewAdvance(frameTick)
	}
	m.PreviewAdvance(frameTick)
	m.View() // registers the table cursors, so a later move fades
}

// PreviewMoving reports whether something other than the idle breathing moves.
func (m *Model) PreviewMoving() bool { return m.moving() }

// PreviewFlash shows a status line message.
func (m *Model) PreviewFlash(ok bool, text string) {
	m.setFlash(ok, "%s", text)
	m.track()
}

// PreviewDeleteConfirm opens the delete confirmation of an agent that holds no
// roles (as the d key does once the plan is in).
func (m *Model) PreviewDeleteConfirm(name string) { m.onDeletePlan(deletePlanMsg{agent: name}) }

// PreviewDetail opens the agent detail screen with the given permissions
// already loaded.
func (m *Model) PreviewDetail(id string, perms []app.ModulePerms) {
	m.openDetail(id)
	m.detail.loading = false
	m.detail.perms = perms
	m.track()
}

// PreviewScreen opens a screen by id.
func (m *Model) PreviewScreen(id string) { m.open(screen(id)); m.track() }

// PreviewSetCursor moves the agents cursor without an animation.
func (m *Model) PreviewSetCursor(i int) { m.cursor = i }

// SampleState is the demo data of the screenshot tool: three agents (one
// running), four roles and an audit log.
func SampleState(now time.Time) *model.State {
	day := func(d int) time.Time { return now.AddDate(0, 0, -d) }
	agents := []*model.Agent{
		{ID: "ag_7f3k2q", Name: "reviewer", Kind: "claude-code", Status: model.StatusRunning, Runtime: model.Runtime{Type: "docker", Image: "node:22"}, CreatedAt: day(2), CreatedBy: "prateek", Description: "Reviews pull requests and leaves comments."},
		{ID: "ag_9m1x8d", Name: "triage-bot", Kind: "codex", Status: model.StatusStopped, Runtime: model.Runtime{Type: "local"}, CreatedAt: day(6), CreatedBy: "prateek"},
		{ID: "ag_2c5v0a", Name: "nightly-etl", Kind: "custom", Status: model.StatusExited, Runtime: model.Runtime{Type: "docker", Image: "python:3.12"}, CreatedAt: day(11), CreatedBy: "maya"},
	}
	roles := []*model.Role{
		{ID: "ro_s3", Name: "s3-read", Module: "aws", Description: "Read objects in the data lake bucket", Spec: map[string]any{"permissions": []string{"s3:GetObject", "s3:ListBucket"}}, CreatedAt: day(9), CreatedBy: "prateek"},
		{ID: "ro_bq", Name: "bq-viewer", Module: "gcp", Description: "View BigQuery datasets", Spec: map[string]any{"roles": []string{"roles/bigquery.dataViewer"}}, CreatedAt: day(8), CreatedBy: "prateek"},
		{ID: "ro_gh", Name: "repo-write", Module: "github", Description: "Push branches and open pull requests", Spec: map[string]any{"repos": []string{"acme/api"}, "permissions": map[string]string{"contents": "write"}}, CreatedAt: day(7), CreatedBy: "maya"},
		{ID: "ro_k8", Name: "pods-read", Module: "kubernetes", Description: "List and read pods in staging", Spec: map[string]any{"namespace": "staging"}, CreatedAt: day(3), CreatedBy: "prateek"},
	}
	binds := []*model.Binding{
		{ID: "b1", AgentID: "ag_7f3k2q", RoleID: "ro_gh", CreatedAt: day(2), CreatedBy: "prateek"},
		{ID: "b2", AgentID: "ag_7f3k2q", RoleID: "ro_s3", CreatedAt: day(1), CreatedBy: "prateek"},
		{ID: "b3", AgentID: "ag_2c5v0a", RoleID: "ro_bq", CreatedAt: day(4), CreatedBy: "maya"},
	}
	at := func(h int, actor, action, target, detail string) model.AuditEntry {
		return model.AuditEntry{Time: now.Add(-time.Duration(h) * time.Hour), Actor: actor, Action: action, Target: target, Detail: detail}
	}
	audit := []model.AuditEntry{
		at(70, "prateek", "agent.create", "reviewer", "claude-code, docker"),
		at(60, "prateek", "role.create", "repo-write", "github"),
		at(50, "prateek", "bind", "reviewer", "repo-write"),
		at(30, "maya", "agent.create", "nightly-etl", "custom, docker"),
		at(26, "maya", "bind", "nightly-etl", "bq-viewer"),
		at(5, "prateek", "bind", "reviewer", "s3-read"),
		at(2, "prateek", "agent.start", "reviewer", ""),
		at(1, "maya", "agent.stop", "triage-bot", ""),
	}
	return &model.State{Version: model.StateVersion, Agents: agents, Roles: roles, Bindings: binds, Audit: audit, Secrets: map[string]string{}}
}

// SamplePerms is a plausible permission listing for the sample agent.
func SamplePerms() []app.ModulePerms {
	return []app.ModulePerms{
		{Module: "github", Role: "repo-write", Items: []string{"acme/api: contents write", "acme/api: pull requests write"}},
		{Module: "aws", Role: "s3-read", Items: []string{"s3:GetObject on data-lake/*", "s3:ListBucket on data-lake"}},
	}
}

// PreviewText is View with the escape sequences removed (for tests and tools).
func (m *Model) PreviewText() string { return stripANSI(m.View()) }

func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && !(s[j] >= 0x40 && s[j] <= 0x7e) {
				j++
			}
			i = j
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// PreviewStartup restarts the startup fade-in (screen rows and top bar) from
// the current clock.
func (m *Model) PreviewStartup() {
	m.anim.enterAt, m.anim.enterTB = m.anim.clock, true
	m.track()
}

// PreviewSettleKeepToast settles fades and slides without letting a success
// toast run out.
func (m *Model) PreviewSettleKeepToast() {
	for i := 0; i < 400 && m.moving(); i++ {
		if m.flash != "" && m.flashOK && m.anim.clock-m.anim.flashAt > toastIn {
			return
		}
		m.PreviewAdvance(frameTick)
	}
}

// PreviewToastShown reports whether the status line message is still up.
func (m *Model) PreviewToastShown() bool { return m.flash != "" }

// PreviewEmpty drops every agent from the sample state.
func (m *Model) PreviewEmpty() {
	m.st.Agents, m.st.Bindings = nil, nil
	m.clamp()
	m.PreviewSettle()
}

// ---- AI panel previews ----

type previewBE struct{ name string }

func (b previewBE) Name() string { return b.name }
func (previewBE) Ask(context.Context, string, string) (string, error) {
	return "", errors.New("preview backend")
}

// PreviewAI installs a planner (a fake, in the screenshot tool) and focuses
// the AI panel. The first-send preview is skipped: the planner is in use.
func (m *Model) PreviewAI(pl app.Planner, backend string) {
	p := m.ai()
	p.be, p.probed, p.planner, p.setup = previewBE{backend}, true, pl, nil
	m.aiFocus()
	m.track()
}

// PreviewKeyRun is PreviewKey, then it runs the commands the key started
// (a planner call) and feeds their results back, skipping timers.
func (m *Model) PreviewKeyRun(name string) {
	m.PreviewKey(name)
	m.previewPump()
}

func (m *Model) previewPump() {
	// the commands of the last key are not returned by PreviewKey: the AI
	// panel's commands are rebuilt from its state instead
	p := m.ai()
	if p.phase == aiWaiting && p.pendingCmd != nil {
		cmd := p.pendingCmd
		p.pendingCmd = nil
		msg := cmd()
		m.Update(msg)
	}
}

// PreviewAIExecuting shows the review card while Execute runs, done steps in.
func (m *Model) PreviewAIExecuting(done int) {
	if m.aiCard == nil {
		return
	}
	rv := m.aiCard
	rv.phase = rvRunning
	rv.prog = nil
	for i := 0; i <= done && i < len(rv.plan.Steps); i++ {
		rv.prog = append(rv.prog, rv.plan.Steps[i])
	}
	m.busy = "creating…"
}

// PreviewAIResult finishes the running review card with res.
func (m *Model) PreviewAIResult(res *app.PlanResult) {
	m.busy = ""
	m.aiCard.phase = rvRunning
	m.Update(aiExecMsg{seq: m.ai().seq, res: res})
}

// PreviewAIOutput shows an assistant step that ran and printed text, with
// the next step open for approval.
func (m *Model) PreviewAIOutput(line, text string) {
	p := m.ai()
	p.setOut(line, text)
	m.aiLog("you", "Give an agent read-only access to my GCP project")
	m.aiLog("raw", okStyle.Render("ran ")+line)
	m.aiLog("out", p.outText)
	next := app.AssistStep{Argv: []string{"catalog", "gcp", "viewer", "--limit", "50"}}
	p.phase = aiDelegate
	p.dg = &assistState{phase: apSteps, idx: 0, turn: &app.AssistTurn{Proposals: []app.AssistProposal{{Step: next, Why: "find the read-only viewer roles the module can grant"}}}}
	m.track()
}

// PreviewAIView opens the output view (the v key).
func (m *Model) PreviewAIView() { m.PreviewKey("v") }

// previewRun runs a command at once and feeds its message back (the loaders
// of the settings screens), skipping timers.
func (m *Model) previewRun(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			m.previewRun(c)
		}
	case nil:
	default:
		m.Update(msg)
	}
}

// PreviewModules opens Settings › Modules with its rows loaded.
func (m *Model) PreviewModules() {
	m.previewRun(m.open(scrSetModules))
	m.track()
}

// PreviewModulePage opens the page of a module with its connections loaded.
func (m *Model) PreviewModulePage(mod string) {
	m.previewRun(m.openModulePage(mod))
	m.track()
}

// PreviewConnect opens the connect screen of a module with its step loaded.
func (m *Model) PreviewConnect(mod string) {
	s := connState(m)
	s.mod, s.step, s.err, s.loading, s.cursor, s.ticked = mod, nil, "", true, 0, map[int]bool{}
	m.open(scrSetConnect)
	st, err := m.app.ConnectStep(mod)
	m.Update(connectStepMsg{mod, st, err})
	m.track()
}
