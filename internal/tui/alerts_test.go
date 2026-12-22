package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

func alertPreview(t *testing.T, w, h int) (*Model, *model.State) {
	t.Helper()
	a := setup(t)
	now := time.Now()
	st, last, _, _, _ := SampleSchedule(now)
	marks, hooks, stat, next := SampleAlerts(now, st)
	m := NewPreview(a, st, w, h)
	m.PreviewLastRuns(last)
	m.PreviewAlerts(marks, hooks, stat, next)
	m.ai().pct = 50 // these tests are about the list, not the panel width
	return m, st
}

func TestAgentsListShowsTheAlertMarkAtEveryWidth(t *testing.T) {
	for _, w := range []int{80, 120, 160} {
		m, _ := alertPreview(t, w, 30)
		v := m.View()
		if !strings.Contains(v, "● 1") || !strings.Contains(v, "1 alert") {
			t.Errorf("width %d: no mark or no count in the title:\n%s", w, v)
		}
		for _, l := range strings.Split(v, "\n") {
			if len([]rune(l)) > 0 && len([]rune(stripANSI(l))) > w+2 {
				t.Errorf("width %d: line too wide: %q", w, l)
			}
		}
	}
	// selected agent: the strip names where the alert went and the next run
	m, _ := alertPreview(t, 120, 30)
	v := m.View()
	if !strings.Contains(v, "Sent to chat and webhook slack-ops") || !strings.Contains(v, "Next run in 3 min") {
		t.Fatalf("no strip:\n%s", v)
	}
}

// the mark is in the narrow list beside the AI panel too
func TestAlertMarkInTheNarrowListBesideTheAIPanel(t *testing.T) {
	m, _ := alertPreview(t, 70, 30)
	v := m.View()
	if !strings.Contains(v, "● 1") {
		t.Fatalf("narrow list lost the mark:\n%s", v)
	}
}

func TestListShowsNeedsSignInFromTheCachedMarks(t *testing.T) {
	m, st := alertPreview(t, 160, 30)
	m.PreviewAlerts(map[string]app.AlertMark{st.Agents[1].ID: {Renewal: "needs sign-in"}}, nil, nil, nil)
	m.PreviewSetCursor(1)
	v := m.View()
	if !strings.Contains(v, "cloud access needs sign-in") || !strings.Contains(v, "running !") {
		t.Fatalf("no renewal state:\n%s", v)
	}
	// narrow (the list beside the AI panel): a mark in the row and the words under the list
	n, st2 := alertPreview(t, 120, 30)
	n.PreviewAlerts(map[string]app.AlertMark{st2.Agents[1].ID: {Renewal: "needs sign-in"}}, nil, nil, nil)
	n.PreviewSetCursor(1)
	if v := n.View(); !strings.Contains(v, "cloud access needs sign-in") {
		t.Fatalf("narrow list does not say it:\n%s", v)
	}
	// drawing never reads files: the marks come from the refresh
	m.PreviewAlerts(nil, nil, nil, nil)
	if v := m.View(); strings.Contains(v, "needs sign-in") {
		t.Fatal("stale renewal text")
	}
}

func TestClearingTheMarkWithMAndByOpeningRuns(t *testing.T) {
	a := setup(t)
	if _, err := a.CreateAgent(app.CreateAgentOpts{Name: "mon", Kind: model.KindCodex, Managed: &model.ManagedSpec{Task: "check", Schedule: &model.Schedule{Every: "5m"}}}); err != nil {
		t.Fatal(err)
	}
	f := writeRuns(t, a, "mon", "alert", "warning")
	_ = f
	m := New(a)
	m.width, m.height = 120, 30
	drain(t, m, loadCmd(a))
	if mk := m.marks[m.visibleAgents()[0].ID]; mk.Count != 2 || mk.Class != "alert" {
		t.Fatalf("marks after load: %+v", m.marks)
	}
	if v := m.View(); !strings.Contains(v, "● 2") {
		t.Fatalf("no mark:\n%s", v)
	}
	_, cmd := m.Update(key("m"))
	drain(t, m, cmd)
	drain(t, m, loadCmd(a))
	if mk := m.marks[m.visibleAgents()[0].ID]; mk.Count != 0 {
		t.Fatalf("m did not clear the mark: %+v", mk)
	}
	// a new run brings it back; opening the runs clears it
	writeRuns(t, a, "mon", "alert")
	drain(t, m, loadCmd(a))
	if mk := m.marks[m.visibleAgents()[0].ID]; mk.Count != 1 {
		t.Fatalf("new run: %+v", mk)
	}
	_, cmd = m.Update(key("t"))
	drain(t, m, cmd)
	drain(t, m, loadCmd(a))
	if mk := m.marks[m.visibleAgents()[0].ID]; mk.Count != 0 {
		t.Fatalf("opening the runs did not clear the mark: %+v", mk)
	}
}

func TestSettingsAlertsScreen(t *testing.T) {
	for _, w := range []int{80, 120, 160} {
		m, _ := alertPreview(t, w, 36)
		m.PreviewScreen(string(scrSetAlerts))
		v := m.View()
		for _, want := range []string{"Defaults for scheduled agents", "Chat + TUI mark", "slack-ops", "Slack", "+ add a webhook", "stored encrypted, never shown again", `"agentctl test alert"`} {
			if !strings.Contains(v, want) {
				t.Errorf("width %d: missing %q:\n%s", w, want, v)
			}
		}
		if !strings.Contains(v, "[x]") || !strings.Contains(v, "[ ]") {
			t.Errorf("width %d: no check boxes", w)
		}
	}
}

func TestSettingsAlertsEditsAndWebhookFlow(t *testing.T) {
	a := setup(t)
	m := New(a)
	m.width, m.height = 120, 36
	drain(t, m, loadCmd(a))
	drain(t, m, m.open(scrSetAlerts))
	if m.screen != scrSetAlerts {
		t.Fatalf("screen %s", m.screen)
	}
	// built-in: ok off, warning on. Move to warning and toggle chat off.
	_, cmd := m.Update(key("down"))
	drain(t, m, cmd)
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	drain(t, m, cmd)
	drain(t, m, loadCmd(a))
	st, _ := a.Load()
	if st.Alerts == nil || st.Alerts.Defaults.Warning == nil || st.Alerts.Defaults.Warning.Chat {
		t.Fatalf("warning was not switched off: %+v", st.Alerts)
	}
	// no webhook yet: the arrow says so instead of doing nothing
	_, cmd = m.Update(key("right"))
	drain(t, m, cmd)
	if !strings.Contains(m.flash, "No webhook yet") {
		t.Fatalf("flash %q", m.flash)
	}
	// add a webhook through the form; the URL is masked
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if m.form == nil {
		t.Fatal("no form")
	}
	typeText(t, m, "slack-ops")
	m.Update(key("tab"))
	m.Update(key("tab"))
	typeText(t, m, "https://hooks.example.com/services/FORMSECRET")
	if v := m.View(); strings.Contains(v, "FORMSECRET") {
		t.Fatalf("the URL is echoed in the form:\n%s", v)
	}
	_, cmd = m.Update(key("ctrl+s"))
	drain(t, m, cmd)
	drain(t, m, loadCmd(a))
	if m.form != nil {
		t.Fatalf("form still open: %s", m.form.err)
	}
	if len(m.hooks) != 1 || m.hooks[0].Name != "slack-ops" {
		t.Fatalf("hooks %+v", m.hooks)
	}
	if v := m.View(); strings.Contains(v, "FORMSECRET") || strings.Contains(v, "hooks.example.com") {
		t.Fatalf("the URL is on screen after entry:\n%s", v)
	}
	// choose it for alert with the right arrow
	m.Update(key("down"))
	_, cmd = m.Update(key("right"))
	drain(t, m, cmd)
	st, _ = a.Load()
	if st.Alerts.Defaults.Alert == nil || len(st.Alerts.Defaults.Alert.Webhooks) != 1 {
		t.Fatalf("webhook not chosen: %+v", st.Alerts.Defaults)
	}
	// test: asks first; a webhook that cannot be reached shows an error that has no URL
	m.alertCursor(scrSetAlerts, 4)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("t")})
	if m.modal == nil || !strings.Contains(m.modal.title, "Send a test message to slack-ops") {
		t.Fatal("test did not ask first")
	}
	m.Update(key("esc"))
	// remove: names who uses it
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	if m.modal == nil || !strings.Contains(strings.Join(m.modal.body, " "), "defaults in Settings") {
		t.Fatalf("remove did not name the defaults: %+v", m.modal)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	_ = m
}

func (m *Model) alertCursor(id screen, i int) { alertState(m, id).cursor = i }

func TestAgentAlertsScreen(t *testing.T) {
	for _, w := range []int{80, 120, 160} {
		m, st := alertPreview(t, w, 36)
		m.PreviewScreen(string(scrDetail))
		m.detail.agentID = st.Agents[0].ID
		m.screen = scrDetail
		v := m.View()
		if !strings.Contains(v, "Alerts: alert chat + webhook slack-ops") {
			t.Errorf("width %d: the agent page does not show the rules:\n%s", w, v)
		}
		_, cmd := m.Update(key("a"))
		_ = cmd
		if m.screen != scrAgentAlerts {
			t.Fatalf("a did not open the agent's rules: %s", m.screen)
		}
		v = m.View()
		for _, want := range []string{"Alerts for vm-monitor", "defaults", "built-in", "Last message", "never the transcript"} {
			if !strings.Contains(v, want) {
				t.Errorf("width %d: missing %q:\n%s", w, want, v)
			}
		}
	}
}

func TestAgentAlertsEditSavesTheAgentsOwnRule(t *testing.T) {
	a := setup(t)
	if _, err := a.CreateAgent(app.CreateAgentOpts{Name: "mon", Kind: model.KindCodex, Managed: &model.ManagedSpec{Task: "check", Schedule: &model.Schedule{Every: "5m"}}}); err != nil {
		t.Fatal(err)
	}
	m := New(a)
	m.width, m.height = 120, 36
	drain(t, m, loadCmd(a))
	_, cmd := m.Update(key("enter")) // open the agent
	drain(t, m, cmd)
	_, cmd = m.Update(key("a"))
	drain(t, m, cmd)
	if m.screen != scrAgentAlerts {
		t.Fatalf("screen %s", m.screen)
	}
	m.Update(key("down")) // warning
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	drain(t, m, cmd)
	drain(t, m, loadCmd(a))
	st, _ := a.Load()
	ag, _ := st.Agent("mon")
	if ag.Managed.Alerts == nil || ag.Managed.Alerts.Warning == nil || ag.Managed.Alerts.Warning.Chat {
		t.Fatalf("rule not saved: %+v", ag.Managed.Alerts)
	}
	if st.Alerts != nil {
		t.Fatalf("an agent's change reached the workspace defaults: %+v", st.Alerts)
	}
	// i: follow the defaults again
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
	drain(t, m, cmd)
	drain(t, m, loadCmd(a))
	st, _ = a.Load()
	if ag, _ = st.Agent("mon"); ag.Managed.Alerts != nil {
		t.Fatalf("not back to the defaults: %+v", ag.Managed.Alerts)
	}
	m.Update(key("esc"))
	if m.screen != scrDetail {
		t.Fatalf("esc went to %s", m.screen)
	}
}

var runClock = time.Now().Add(-2 * time.Hour)

// writeRuns records finished scheduled runs of an agent, one per level, in order.
func writeRuns(t *testing.T, a *app.App, name string, levels ...string) []string {
	t.Helper()
	st, err := a.Load()
	if err != nil {
		t.Fatal(err)
	}
	ag, err := st.Agent(name)
	if err != nil {
		t.Fatal(err)
	}
	rec := transcript.NewRecorder(a.WS.LocalPath("agents", ag.ID), nil, t.Logf)
	var ids []string
	for _, lv := range levels {
		runClock = runClock.Add(5 * time.Minute)
		at := runClock
		rec.SetClock(func() time.Time { return at })
		u := rec.Begin(transcript.KindSchedule, "timer")
		u.End(transcript.StatusCompleted, lv, "run "+lv)
		ids = append(ids, u.ID())
	}
	return ids
}

// rows without a mark must line up under the Alerts header, at every width,
// also when the same model drew the rows before the data changed (the rows are
// remembered, and must not be reused for older column widths).
func TestAlertsColumnAlignsAfterTheDataChanges(t *testing.T) {
	for _, w := range []int{80, 120, 160, 200} {
		a := setup(t)
		now := time.Now()
		st, last, _, _, _ := SampleSchedule(now)
		m := NewPreview(a, st, w, 36)
		m.ai().pct = 50 // the column needs room; the 30% list has its own test
		_ = m.View()    // drawn once with no runs and no marks
		m.PreviewLastRuns(last)
		marks, hooks, stat, next := SampleAlerts(now, st)
		m.PreviewAlerts(marks, hooks, stat, next)
		var head, dash string
		for _, l := range strings.Split(stripANSI(m.View()), "\n") {
			if strings.Contains(l, "Ale") && strings.Contains(l, "Name") {
				head = l
			}
			if strings.Contains(l, "—") && (strings.Contains(l, "reviewer") || strings.Contains(l, "triage-bot")) && dash == "" {
				dash = l
			}
		}
		hi, di := strings.Index(head, "Ale"), strings.LastIndex(dash, "—")
		if hi < 0 || di < 0 {
			t.Fatalf("width %d: no Alerts header or no dash:\n%s", w, stripANSI(m.View()))
		}
		hx := len([]rune(head[:hi]))
		dx := len([]rune(dash[:di]))
		if hx != dx {
			t.Errorf("width %d: Alerts header at %d, the dash at %d:\n%s\n%s", w, hx, dx, head, dash)
		}
	}
}

// In a short list the strip under the table must not push the agents out of sight.
func TestStripGivesWayInAShortList(t *testing.T) {
	m, st := alertPreview(t, 80, 16)
	v := m.View()
	shown := 0
	for _, ag := range st.Agents {
		if strings.Contains(v, ag.Name) {
			shown++
		}
	}
	if shown < 3 {
		t.Fatalf("only %d of %d agents are visible at 80x24:\n%s", shown, len(st.Agents), v)
	}
	if strings.Contains(v, "Sent to") {
		t.Fatalf("the strip shows although it hides agents:\n%s", v)
	}
	// with room, it shows
	m2, _ := alertPreview(t, 120, 36)
	if !strings.Contains(m2.View(), "Sent to") {
		t.Fatal("the strip is missing where there is room")
	}
}

func TestAgentAlertsTitleAndTab(t *testing.T) {
	m, st := alertPreview(t, 120, 36)
	m.PreviewScreen(string(scrDetail))
	m.detail.agentID = st.Agents[0].ID
	m.screen = scrDetail
	m.Update(key("a"))
	v := stripANSI(m.View())
	if !strings.Contains(v, "Agents › vm-monitor › Alerts") {
		t.Fatalf("title:\n%s", v)
	}
	if m.tabIndex() != 0 {
		t.Fatalf("the agents tab should stay active, got %d", m.tabIndex())
	}
	if !strings.Contains(v, "vm-monitor › Alerts") || strings.Contains(strings.Split(v, "\n")[0], "›") {
		t.Fatalf("the header row says it once, the top bar not at all: %s", strings.Split(v, "\n")[0])
	}
}

func TestFailingWebhookShowsInTheAgentsList(t *testing.T) {
	m, st := alertPreview(t, 120, 36)
	m.PreviewAlerts(map[string]app.AlertMark{st.Agents[1].ID: {Hooks: 1}}, nil, nil, nil)
	v := stripANSI(m.View())
	ok := false
	for _, l := range strings.Split(v, "\n") {
		if strings.Contains(l, "reviewer") && strings.Contains(l, "!") {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("no sign of the failing webhook:\n%s", v)
	}
	if got := alertCell(app.AlertMark{Hooks: 1}, false); got != "! webhook" {
		t.Fatalf("%q", got)
	}
}

func TestAlertMessagesLookDifferentFromTheAgentsOwnInChat(t *testing.T) {
	a := setup(t)
	m := New(a)
	m.width, m.height = 100, 30
	m.chat.name = "mon"
	m.chat.msgs = []control.Message{
		{ID: "1", From: control.FromAgent, Text: "(the agent's own words) [alert] hi", Time: time.Now()},
		{ID: "2", From: control.FromAgent, Kind: control.KindAlert, Text: "[alert] agentctl: mon reports alert", Time: time.Now()},
	}
	v, _ := m.chatView()
	v = stripANSI(v)
	if strings.Count(v, "agentctl alert") != 1 || !strings.Contains(v, "mon  ") {
		t.Fatalf("alert and agent messages look alike:\n%s", v)
	}
}
