package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// Alerts in the TUI, two screens on one editor:
//
//	settings-alerts  Settings › Alerts: the workspace defaults, then the webhooks (add, test, remove)
//	agent-alerts     one agent's own rules, opened from its page with a
//
// Changes are saved at once through app.SetAlertDefaults and app.SetAgentAlerts.
// A webhook URL is typed into a masked field and never shown again.
const (
	scrSetAlerts   screen = "settings-alerts"
	scrAgentAlerts screen = "agent-alerts"
)

var alertLevels = []string{model.LevelOK, model.LevelWarning, model.LevelAlert}

// remindChoices are the gaps the left and right keys step through.
var remindChoices = []time.Duration{0, time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour, 24 * time.Hour}

type alertEditState struct {
	cursor  int
	agentID string // agent-alerts: whose rules
	offset  int
}

func (s *alertEditState) reset() { s.cursor, s.offset = 0, 0 }

func alertState(m *Model, id screen) *alertEditState {
	return stateOf(m, id, func() *alertEditState { return &alertEditState{} })
}

const remindRow = 3 // after the three levels

// alertTarget is what an editor edits: the defaults (agent == nil) or an agent.
type alertTarget struct {
	st    *model.State
	agent *model.Agent
}

func (t alertTarget) own() *model.AlertRules {
	if t.agent != nil {
		if t.agent.Managed == nil {
			return nil
		}
		return t.agent.Managed.Alerts
	}
	if t.st.Alerts == nil {
		return nil
	}
	return &t.st.Alerts.Defaults
}

// route is what a level does now, and where that comes from.
func (t alertTarget) route(level string) (model.AlertRoute, string) {
	if t.agent != nil {
		rt := model.EffectiveRoute(t.agent.Managed.Alerts, t.st.Alerts, level)
		switch {
		case t.agent.Managed.Alerts.Route(level) != nil:
			return rt, "agent"
		case t.st.Alerts != nil && t.st.Alerts.Defaults.Route(level) != nil:
			return rt, "defaults"
		}
		return rt, "built-in"
	}
	rt := model.EffectiveRoute(nil, t.st.Alerts, level)
	if t.st.Alerts != nil && t.st.Alerts.Defaults.Route(level) != nil {
		return rt, "set"
	}
	return rt, "built-in"
}

func (t alertTarget) remind() time.Duration {
	if t.agent != nil {
		return model.RemindEvery(t.agent.Managed.Alerts, t.st.Alerts)
	}
	return model.RemindEvery(nil, t.st.Alerts)
}

func (t alertTarget) webhookNames() []string {
	var out []string
	if t.st.Alerts != nil {
		for _, w := range t.st.Alerts.Webhooks {
			out = append(out, w.Name)
		}
	}
	sort.Strings(out)
	return out
}

// apply saves a change for the target in the background.
func (m *Model) applyAlertChange(t alertTarget, c app.RuleChange, text string) tea.Cmd {
	a := m.app
	name := ""
	if t.agent != nil {
		name = t.agent.Name
	}
	return m.startBusy("saving…", opCmd(text, func() error {
		if a == nil {
			return nil
		}
		if name != "" {
			return a.SetAgentAlerts(name, c)
		}
		return a.SetAlertDefaults(c)
	}))
}

// toggleChat flips chat and the mark for a level.
func (m *Model) toggleChat(t alertTarget, level string) tea.Cmd {
	rt, _ := t.route(level)
	rt.Chat = !rt.Chat
	return m.applyAlertChange(t, app.RuleChange{Routes: map[string]*model.AlertRoute{level: &rt}}, "Saved: "+level+" → "+app.RouteText(rt)+".")
}

// cycleWebhook steps a level's webhook through none and every webhook (one
// webhook per level here; the CLI takes several).
func (m *Model) cycleWebhook(t alertTarget, level string, d int) tea.Cmd {
	names := append([]string{""}, t.webhookNames()...)
	if len(names) == 1 {
		m.setFlash(false, "No webhook yet: press a to add one")
		return nil
	}
	rt, _ := t.route(level)
	cur := ""
	if len(rt.Webhooks) > 0 {
		cur = rt.Webhooks[0]
	}
	i := 0
	for j, n := range names {
		if n == cur {
			i = j
		}
	}
	i = (i + d + len(names)) % len(names)
	rt.Webhooks = nil
	if names[i] != "" {
		rt.Webhooks = []string{names[i]}
	}
	return m.applyAlertChange(t, app.RuleChange{Routes: map[string]*model.AlertRoute{level: &rt}}, "Saved: "+level+" → "+app.RouteText(rt)+".")
}

func (m *Model) cycleRemind(t alertTarget, d int) tea.Cmd {
	cur := t.remind()
	i := 3
	for j, c := range remindChoices {
		if c == cur {
			i = j
		}
	}
	i = (i + d + len(remindChoices)) % len(remindChoices)
	v := "0"
	if remindChoices[i] > 0 {
		v = app.FormatRemind(remindChoices[i])
	}
	return m.applyAlertChange(t, app.RuleChange{Remind: &v}, "Saved: remind "+app.FormatRemind(remindChoices[i])+".")
}

func (m *Model) inheritLevel(t alertTarget, level string) tea.Cmd {
	if t.agent == nil || t.agent.Managed.Alerts.Route(level) == nil {
		return nil
	}
	return m.applyAlertChange(t, app.RuleChange{Routes: map[string]*model.AlertRoute{level: nil}}, "Saved: "+level+" follows the defaults.")
}

func webhookKindLabel(k string) string {
	switch k {
	case model.WebhookSlack:
		return "Slack"
	case model.WebhookDiscord:
		return "Discord"
	}
	return "Generic"
}

func checkbox(on bool) string {
	if on {
		return "[x]"
	}
	return "[ ]"
}

// levelTable draws the three levels and the remind row.
func (m *Model) levelTable(t alertTarget, sel int, agentView bool) string {
	var rows [][]string
	head := []string{"Level", "Chat + TUI mark", "Webhook"}
	for _, l := range alertLevels {
		rt, src := t.route(l)
		hook := "—"
		if len(rt.Webhooks) > 0 {
			hook = strings.Join(rt.Webhooks, ", ")
			if t.st.Alerts.Webhook(rt.Webhooks[0]) == nil {
				hook += " (missing)"
			}
		}
		row := []string{l, checkbox(rt.Chat), hook}
		if agentView {
			row = append(row, src)
		}
		rows = append(rows, row)
	}
	rem := "off"
	if d := t.remind(); d > 0 {
		rem = "every " + app.FormatRemind(d)
	}
	r4 := []string{"remind", rem, "while a warning or alert lasts"}
	if agentView {
		src := "defaults"
		if t.agent.Managed.Alerts != nil && t.agent.Managed.Alerts.Remind != "" {
			src = "agent"
		}
		r4 = append(r4, src)
	}
	rows = append(rows, r4)
	if agentView {
		head = append(head, "From")
	}
	caps := []int{10, 18, 40, 10}
	off := 0
	return m.table(tableSpec{
		id: "alert-levels", head: head, rows: rows, max: caps[:len(head)], sel: sel, offset: &off, visible: len(rows),
		cell: func(r, c int, txt string, base lipgloss.Style) string {
			switch {
			case c == 0:
				if r < 3 {
					return base.Foreground(levelStyle(alertLevels[r]).GetForeground()).Render(txt)
				}
				return base.Foreground(muted).Render(txt)
			case c == 1 && r < 3:
				if strings.HasPrefix(txt, "[x]") {
					return base.Foreground(okColor).Render(txt)
				}
				return base.Foreground(muted).Render(txt)
			case c == 3:
				return base.Foreground(faint).Render(txt)
			case c == 2 && strings.HasPrefix(txt, "—"):
				return base.Foreground(faint).Render(txt)
			}
			return base.Foreground(muted).Render(txt)
		},
	})
}

// ---------- Settings › Alerts ----------

type settingsAlerts struct{}

func (settingsAlerts) ID() screen          { return scrSetAlerts }
func (settingsAlerts) Title(*Model) string { return "settings › alerts" }
func (settingsAlerts) Init(m *Model) tea.Cmd {
	alertState(m, scrSetAlerts).reset()
	return loadCmd(m.app)
}
func (settingsAlerts) Keys() []OpenKey { return nil }
func (settingsAlerts) Help() []HelpRow {
	return []HelpRow{
		{"Alerts", "space", "turn chat and the mark on or off for the level under the cursor"},
		{"Alerts", "←/→", "choose the webhook of a level, or how often a lasting alert is repeated"},
		{"Alerts", "a", "add a webhook (the URL is typed hidden and never shown again)"},
		{"Alerts", "t", "send a test message to the selected webhook (asks first)"},
		{"Alerts", "d", "remove the selected webhook (names the agents that use it)"},
	}
}

func (settingsAlerts) rows(m *Model) int {
	n := len(m.hooks)
	return 4 + n + 1 // levels, remind, webhooks, "+ add"
}

func (s settingsAlerts) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.st == nil {
		if k.String() == "esc" {
			return m, m.open(scrSettings)
		}
		return m, nil
	}
	st := alertState(m, scrSetAlerts)
	t := alertTarget{st: m.st}
	n := s.rows(m)
	switch k.String() {
	case "esc":
		return m, m.open(scrSettings)
	case "up", "k":
		if st.cursor > 0 {
			st.cursor--
		}
	case "down", "j":
		if st.cursor < n-1 {
			st.cursor++
		}
	case "a":
		m.webhookForm()
	case " ", "enter", "space":
		switch {
		case st.cursor < 3:
			return m, m.toggleChat(t, alertLevels[st.cursor])
		case st.cursor == n-1:
			m.webhookForm()
		}
	case "left", "h", "right", "l":
		d := 1
		if k.String() == "left" || k.String() == "h" {
			d = -1
		}
		switch {
		case st.cursor < 3:
			return m, m.cycleWebhook(t, alertLevels[st.cursor], d)
		case st.cursor == remindRow:
			return m, m.cycleRemind(t, d)
		}
	case "t":
		if w := s.hookAt(m, st.cursor); w != nil {
			m.testWebhookModal(w.Name)
		}
	case "d", "x", "delete":
		if w := s.hookAt(m, st.cursor); w != nil {
			m.removeWebhookModal(*w)
		}
	}
	return m, nil
}

// hookAt is the webhook under the cursor, nil on any other row.
func (settingsAlerts) hookAt(m *Model, cursor int) *app.WebhookInfo {
	i := cursor - 4
	if i >= 0 && i < len(m.hooks) {
		return &m.hooks[i]
	}
	return nil
}

func (m *Model) webhookForm() {
	f := newForm("Add a webhook")
	f.intro = []string{"The URL is a credential: stored encrypted, never shown again. https only."}
	nf := f.add("name", "slack-ops", "how you refer to it: lowercase letters, digits and dashes", true)
	_ = nf
	kf := f.addChoice("kind", "Slack and Discord incoming webhooks, or any URL that takes a JSON POST", model.WebhookKinds...)
	_ = kf
	f.addSecret("URL", "paste the webhook URL; it is hidden and cannot be shown again", true)
	f.addChoice("private addresses", "no: a webhook that resolves to a private, loopback or link-local address is refused", "no", "yes")
	f.submit = func() tea.Cmd {
		name, kind, url, priv := f.value(0), f.value(1), f.fields[2].in.Value(), f.value(3) == "yes"
		return m.saveCmd(f, "storing the webhook…", "Added webhook "+name+". Press t to send a test message.", func() error {
			_, err := m.app.AddWebhook(name, kind, url, priv)
			return err
		}, nil)
	}
	m.form = f
}

func (m *Model) testWebhookModal(name string) {
	m.modal = &modal{
		title: "Send a test message to " + name + "?",
		body:  []string{`It posts "agentctl test alert" to the webhook, from this computer. Nothing from any agent is sent.`},
		opts: []option{
			{"y", "send the test", func() tea.Cmd {
				a := m.app
				return m.startBusy("sending a test message to "+name+"…", opCmd("Test message sent to "+name+".", func() error {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
					defer cancel()
					return a.TestWebhook(ctx, name)
				}))
			}},
			{"n", "cancel", nil},
		},
		cursor: 0,
	}
}

func (m *Model) removeWebhookModal(w app.WebhookInfo) {
	var body []string
	var who []string
	if w.Defaults {
		who = append(who, "the defaults in Settings")
	}
	who = append(who, w.UsedBy...)
	if len(who) > 0 {
		body = append(body, "It is used by: "+strings.Join(who, ", ")+".", "Removing it takes it out of their rules; they keep their other channels.")
	} else {
		body = append(body, "No agent uses it. Its URL is deleted from the encrypted state.")
	}
	name, a := w.Name, m.app
	m.confirmModal("Remove webhook "+name+"?", body, "remove webhook "+name, func() tea.Cmd {
		return m.startBusy("removing "+name+"…", opCmd("Removed webhook "+name+".", func() error { return a.RemoveWebhook(name, true) }))
	})
}

func (s settingsAlerts) View(m *Model) (string, string) {
	if m.st == nil {
		return m.spin.View() + " " + dimStyle.Render("loading…") + "\n", hints("esc", "back")
	}
	st := alertState(m, scrSetAlerts)
	t := alertTarget{st: m.st}
	var b strings.Builder
	b.WriteString(inkStyle.Render("Defaults for scheduled agents") + "   " + dimStyle.Render("each agent can change its own") + "\n\n")
	lsel := -1
	if st.cursor <= remindRow {
		lsel = st.cursor
	}
	b.WriteString(m.levelTable(t, lsel, false))
	b.WriteString("\n" + inkStyle.Render("Webhooks") + "   " + dimStyle.Render("the URL is a credential: stored encrypted, never shown again") + "\n\n")
	var rows [][]string
	for _, w := range m.hooks {
		last := "not used yet"
		switch {
		case !w.URLSet:
			last = "! no URL stored: add it again"
		case w.Status != nil && !w.Status.OK:
			last = "! failed " + ago(w.Status.Time) + ": " + w.Status.Error
		case w.Status != nil:
			last = "ok " + ago(w.Status.Time)
		}
		sends := "agent, level, first 500 characters of the result"
		if m.width < 100 { // no room for it: the delivery result matters more
			sends = ""
		}
		rows = append(rows, []string{w.Name, webhookKindLabel(w.Kind), sends, last})
	}
	rows = append(rows, []string{"+ add a webhook", "", "", ""})
	wsel := -1
	if st.cursor >= 4 {
		wsel = st.cursor - 4
	}
	off := 0
	b.WriteString(m.table(tableSpec{
		id: "alert-webhooks", head: []string{"Name", "Kind", sendsHead(m.width), "Last delivery"}, rows: rows, max: []int{24, 10, sendsCap(m.width), 60}, sel: wsel, offset: &off, visible: max(2, min(len(rows), m.bodyHeight()-12)),
		cell: func(r, c int, txt string, base lipgloss.Style) string {
			switch {
			case r == len(rows)-1:
				return base.Foreground(muted).Render(txt)
			case c == 0:
				return base.Render(txt)
			case c == 3 && strings.HasPrefix(txt, "!"):
				return base.Foreground(badCol).Render(txt)
			case c == 3 && strings.HasPrefix(txt, "ok"):
				return base.Foreground(okColor).Render(txt)
			}
			return base.Foreground(muted).Render(txt)
		},
	}))
	b.WriteString("\n" + dimStyle.Render(`Test: t sends "agentctl test alert" to the selected webhook.`) + "\n")
	b.WriteString(dimStyle.Render(trunc("A message a webhook does not take is retried for 24 hours (the newest state only); at most 10 an hour per agent.", m.width-gutter)) + "\n")
	foot := hints("space", "toggle", "←/→", "webhook", "a", "add", "t", "test", "esc", "back")
	if st.cursor >= 4 && st.cursor < 4+len(m.hooks) {
		foot = hints("t", "test", "d", "remove", "a", "add", "↑/↓", "move", "esc", "back")
	}
	return b.String(), foot
}

// ---------- one agent's rules ----------

type agentAlerts struct{}

func (agentAlerts) ID() screen            { return scrAgentAlerts }
func (agentAlerts) Title(m *Model) string { return "agents › alerts" }
func (agentAlerts) RawTitle(m *Model) string {
	if ag := m.agentOfAlerts(); ag != nil {
		return "Agents › " + ag.Name + " › Alerts"
	}
	return "Agents › Alerts"
}
func (agentAlerts) Init(m *Model) tea.Cmd { alertState(m, scrAgentAlerts).reset(); return nil }
func (agentAlerts) Keys() []OpenKey       { return nil }
func (agentAlerts) Help() []HelpRow {
	return []HelpRow{
		{"Alerts", "i", "on an agent's rules: make the level follow the defaults again"},
	}
}

func (m *Model) agentOfAlerts() *model.Agent {
	if m.st == nil {
		return nil
	}
	return m.st.AgentByID(alertState(m, scrAgentAlerts).agentID)
}

// openAgentAlerts opens the rules of a managed agent.
func (m *Model) openAgentAlerts(ag *model.Agent) tea.Cmd {
	if ag.Managed == nil {
		m.setFlash(false, "%s is not a managed agent: alerts belong to scheduled, launched agents", ag.Name)
		return nil
	}
	st := alertState(m, scrAgentAlerts)
	cmd := m.open(scrAgentAlerts)
	st.agentID = ag.ID
	return cmd
}

func (agentAlerts) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	ag := m.agentOfAlerts()
	if ag == nil || ag.Managed == nil {
		m.screen = scrAgents
		return m, nil
	}
	st := alertState(m, scrAgentAlerts)
	t := alertTarget{st: m.st, agent: ag}
	switch k.String() {
	case "esc", "backspace":
		m.screen = scrDetail
	case "up", "k":
		if st.cursor > 0 {
			st.cursor--
		}
	case "down", "j":
		if st.cursor < remindRow {
			st.cursor++
		}
	case " ", "enter", "space":
		if st.cursor < 3 {
			return m, m.toggleChat(t, alertLevels[st.cursor])
		}
	case "left", "h", "right", "l":
		d := 1
		if k.String() == "left" || k.String() == "h" {
			d = -1
		}
		if st.cursor < 3 {
			return m, m.cycleWebhook(t, alertLevels[st.cursor], d)
		}
		return m, m.cycleRemind(t, d)
	case "i":
		if st.cursor < 3 {
			return m, m.inheritLevel(t, alertLevels[st.cursor])
		}
		if ag.Managed.Alerts != nil && ag.Managed.Alerts.Remind != "" {
			e := ""
			return m, m.applyAlertChange(t, app.RuleChange{Remind: &e}, "Saved: remind follows the defaults.")
		}
	case "t":
		return m, m.openRuns(ag)
	}
	return m, nil
}

func (agentAlerts) View(m *Model) (string, string) {
	ag := m.agentOfAlerts()
	if ag == nil || ag.Managed == nil {
		return "agent not found", hints("esc", "back")
	}
	st := alertState(m, scrAgentAlerts)
	t := alertTarget{st: m.st, agent: ag}
	var b strings.Builder
	b.WriteString(inkStyle.Render("Alerts for "+ag.Name) + "   " + dimStyle.Render("a level you do not set follows the defaults in Settings › Alerts") + "\n\n")
	b.WriteString(m.levelTable(t, st.cursor, true))
	b.WriteString("\n")
	if as := m.alertStat[ag.ID]; as != nil {
		if as.Last != nil {
			b.WriteString(dimStyle.Render(fmt.Sprintf("Last message: %s (%s) to %s, %s", as.Last.Act, as.Last.Level, as.Last.To, ago(as.Last.Time))) + "\n")
		}
		var names []string
		for n := range as.Webhooks {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			b.WriteString(errStyle.Render(fmt.Sprintf("! webhook %s is failing: %s", n, as.Webhooks[n].Error)) + "\n")
		}
		if as.Muted {
			b.WriteString(warnStyle.Render("! muted: this agent sent more than 10 alerts in an hour; the rest are held back (the runs still show them)") + "\n")
		}
	}
	for _, l := range wrapText("The agent judges its own level. Webhooks get the agent's name, the level, the time and the first 500 characters of its summary, never the transcript.", max(30, m.width-gutter-2)) {
		b.WriteString(faintStyle.Render(l) + "\n")
	}
	return b.String(), hints("space", "toggle", "←/→", "webhook", "i", "use default", "t", "runs", "esc", "back")
}

func init() {
	register(settingsAlerts{})
	register(agentAlerts{})
}

// wrapText breaks s at spaces into lines of at most w characters.
func wrapText(s string, w int) []string {
	var out []string
	line := ""
	for _, word := range strings.Fields(s) {
		if line != "" && len([]rune(line))+1+len([]rune(word)) > w {
			out = append(out, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	if line != "" {
		out = append(out, line)
	}
	return out
}

func sendsHead(w int) string {
	if w < 100 {
		return ""
	}
	return "Sends"
}

func sendsCap(w int) int {
	if w < 100 {
		return 0
	}
	return 50
}
