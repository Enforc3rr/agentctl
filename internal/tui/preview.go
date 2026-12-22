package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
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

// PreviewRuns opens the Runs screen of agent id with the given runs, and
// (when view is not nil) the transcript of its first run.
func (m *Model) PreviewRuns(id string, runs []transcript.Meta, info *app.ScheduleInfo, view *app.RunView) {
	ag := m.st.AgentByID(id)
	m.openRuns(ag)
	s := m.runsSt()
	s.runs, s.info, s.count, s.loaded = runs, info, len(runs), true
	if view != nil {
		m.openTranscript(id, ag.Name, "last")
		t := m.trSt()
		t.view = view
	}
	m.track()
}

// PreviewLastRuns sets the newest run of each agent, for the agents list.
func (m *Model) PreviewLastRuns(last map[string]transcript.Meta) { m.lastRuns = last }

// PreviewAlerts sets the alert marks, webhooks, host status and next runs, for the screenshot tool.
func (m *Model) PreviewAlerts(marks map[string]app.AlertMark, hooks []app.WebhookInfo, stat map[string]*app.AlertStatus, next map[string]time.Time) {
	m.marks, m.hooks, m.alertStat, m.nextRun = marks, hooks, stat, next
}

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
	rv.states = nil
	for i := 0; i <= done && i < len(rv.plan.Steps); i++ {
		st := app.StepDone
		if i == done {
			st = app.StepRunning
		}
		rv.report(app.PlanProgress{Index: i, Step: rv.plan.Steps[i], State: st})
	}
	m.busy = "creating…"
}

// PreviewAISetupRunning shows the running card with the first done steps
// finished and sub the step in progress (an image build with N of M).
func (m *Model) PreviewAISetupRunning(done int, sub app.PlanProgress) {
	m.PreviewAIExecuting(0)
	if rv := m.aiCard; rv != nil {
		rv.states = nil
		for i := 0; i < done && i < len(rv.plan.Steps); i++ {
			rv.report(app.PlanProgress{Index: i, Step: rv.plan.Steps[i], State: app.StepDone})
		}
		rv.report(sub)
	}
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

// SampleSchedule is the demo data for the schedule screens of tools/tuishots:
// the sample state plus a scheduled agent "vm-monitor", its runs, schedule
// and the transcript of its newest run.
func SampleSchedule(now time.Time) (*model.State, map[string]transcript.Meta, []transcript.Meta, *app.ScheduleInfo, *app.RunView) {
	st := SampleState(now)
	sched := &model.Schedule{Every: "5m", Session: model.SessionFresh}
	st.Agents = append([]*model.Agent{{ID: "ag_4d8n1w", Name: "vm-monitor", Kind: "claude-code", Status: model.StatusRunning, Runtime: model.Runtime{Type: "local"}, CreatedAt: now.AddDate(0, 0, -1), CreatedBy: "prateek",
		Managed: &model.ManagedSpec{Access: model.AccessRead, Task: "Check every VM in prateek-devbox: state, status checks, recent failed operations.", Schedule: sched}}}, st.Agents...)
	t0 := time.Date(now.Year(), now.Month(), now.Day(), 14, 10, 0, 0, time.UTC)
	mk := func(i int, level string, took time.Duration, tok int, sum string) transcript.Meta {
		s := t0.Add(-time.Duration(i) * 5 * time.Minute)
		return transcript.Meta{ID: fmt.Sprintf("20261216T%s-00000%d", s.Format("150405Z"), i), Kind: transcript.KindSchedule, Trigger: "timer", Start: s, End: s.Add(took),
			Status: transcript.StatusCompleted, Level: level, Tokens: tok, Summary: sum, Session: "7f3c9a1e"}
	}
	runs := []transcript.Meta{
		mk(0, "alert", 41*time.Second, 18200, "web-2 TERMINATED since 14:02"),
		mk(1, "alert", 38*time.Second, 17900, "web-2 TERMINATED since 14:02"),
		mk(2, "ok", 29*time.Second, 12100, "3 VMs running, checks passing"),
		mk(3, "ok", 31*time.Second, 12400, "3 VMs running, checks passing"),
		{ID: "20261216T135000Z-000004", Kind: transcript.KindSchedule, Start: t0.Add(-4 * 5 * time.Minute), End: t0.Add(-4 * 5 * time.Minute), Status: transcript.StatusSkipped, Summary: "previous run still going"},
		mk(5, "warning", 52*time.Second, 21000, "db-1 status check failing (1 of 2)"),
	}
	ev := func(typ, name, text string, bad bool) transcript.Event {
		return transcript.Event{T: t0, Type: typ, Name: name, Text: text, Error: bad}
	}
	view := &app.RunView{Meta: runs[0], Events: []transcript.Event{
		ev("prompt", "", "Check every VM in prateek-devbox: state, status checks, recent failed operations.\nEnd your reply with one line, exactly one of: LEVEL: ok, LEVEL: warning, LEVEL: alert.", false),
		ev("tool", "Bash", "gcloud compute instances list --project prateek-devbox --format=json", false),
		ev("result", "", "NAME   ZONE            STATUS\nweb-1  europe-west1-b  RUNNING\nweb-2  europe-west1-b  TERMINATED\ndb-1   europe-west1-c  RUNNING", false),
		ev("tool", "Bash", "gcloud compute operations list --filter=\"targetLink~web-2\" --limit 5", false),
		ev("result", "", "compute.instances.stop  web-2  DONE  14:02  by ops@acme.iam", false),
		ev("denied", "Bash", "not an allowed command: gcloud compute instances delete web-2", false),
		ev("reply", "", "web-2 is TERMINATED since 14:02 UTC (stopped by ops@acme.iam). web-1 and db-1 are RUNNING\nand their checks pass.\nLEVEL: alert", false),
	}}
	info := &app.ScheduleInfo{Schedule: sched, Task: st.Agents[0].Managed.Task, Running: true, Next: time.Date(now.Year(), now.Month(), now.Day(), 14, 15, 0, 0, time.Local), Dir: ".agentctl/agents/ag_4d8n1w"}
	last := map[string]transcript.Meta{"ag_4d8n1w": runs[0]}
	last["ag_4d8n1w"] = func() transcript.Meta { r := runs[0]; r.End = time.Now().Add(-2 * time.Minute); return r }()
	return st, last, runs, info, view
}

// SampleAlerts is the demo data for the alert screens: vm-monitor has one new
// alert that went to chat and the webhook slack-ops, and slack-ops is set up.
func SampleAlerts(now time.Time, st *model.State) (marks map[string]app.AlertMark, hooks []app.WebhookInfo, stat map[string]*app.AlertStatus, next map[string]time.Time) {
	st.Alerts = &model.AlertSettings{
		Webhooks: []model.Webhook{{Name: "slack-ops", Kind: model.WebhookSlack}},
		Defaults: model.AlertRules{Alert: &model.AlertRoute{Chat: true, Webhooks: []string{"slack-ops"}}},
	}
	marks = map[string]app.AlertMark{"ag_4d8n1w": {Count: 1, Class: model.LevelAlert}}
	hooks = []app.WebhookInfo{{Name: "slack-ops", Kind: model.WebhookSlack, URLSet: true, Defaults: true, Status: &app.WebhookStatus{OK: true, Time: now.Add(-2 * time.Minute)}}}
	stat = map[string]*app.AlertStatus{"ag_4d8n1w": {Last: &app.SentNote{Time: now.Add(-2 * time.Minute), Level: "alert", Act: "change", To: "chat and webhook slack-ops"}}}
	next = map[string]time.Time{"ag_4d8n1w": now.Add(3 * time.Minute)}
	return
}

// PreviewTakeOver shows a review of something other than a new agent: an
// agent is down, and the review is of the agent that takes over. It proves the
// review draws any list of sections, a red headline and steps.
func (m *Model) PreviewTakeOver(pl app.Planner, backend string) {
	m.PreviewAI(pl, backend)
	m.aiFocus()
	rv := newAIReview(&app.Plan{Agent: app.PlanAgent{Name: "vm-monitor-2"}})
	rv.label, rv.side = "Review", "a new agent that takes over from vm-monitor"
	rv.headline = &rvHeadline{
		title: "vm-monitor is down", reason: "restarted 3 times since 14:02, last error:",
		detail: []string{"Claude refused the sign-in: usage limit reached until 18:00"},
		keys:   [][2]string{{"s", "try again now"}, {"n", "new agent that takes over"}},
	}
	rv.custom = []rvSection{
		{rows: []rvRow{
			plain("name", "vm-monitor-2"),
			plain("AI", "Codex (was Claude Code)"),
			plain("instructions", "same as vm-monitor"),
			plain("role", "gcp-vm-read on prateek-devbox · same role, its own login"),
			plain("schedule", "every 5 min · same"),
			plain("starts with", "a handover note from the last 20 runs"),
			plain("can read", "all 412 transcripts of vm-monitor, read-only. They can include command output and names."),
			plain("old agent", "stopped and kept; its cloud access is removed"),
		}},
		{title: "When you press ctrl+s", steps: []rvStep{{text: "Create vm-monitor-2 and give it the role"}, {text: "Write the handover note, share the transcripts"},
			{text: "Stop vm-monitor and remove its access"}, {text: "Start vm-monitor-2"}}},
	}
	m.aiCard = rv
}

// PreviewKeep sets the keep-running status the agent page shows (it is read
// from disk otherwise, at most every two seconds).
func (m *Model) PreviewKeep(k *app.KeepStatus) {
	m.detail.keep, m.detail.keepAt, m.detail.keepBoot = k, time.Now().Add(time.Hour), true
}

// PreviewTakeOverPlan shows the review of a real take-over plan, with the
// down headline when the agent is down.
func (m *Model) PreviewTakeOverPlan(pl app.Planner, backend string, p *app.TakeOverPlan, down string) {
	m.PreviewAI(pl, backend)
	m.aiFocus()
	rv := takeOverReview(p, app.TakeOverOpts{})
	if down != "" {
		rv.headline = &rvHeadline{title: p.Old + " is down", reason: "restarted 3 times since 14:02, last error:", detail: []string{down}}
	}
	m.aiCard = rv
}
