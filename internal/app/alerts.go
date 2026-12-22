package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Enforc3rr/agentctl/internal/alerts"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

// Alerts for scheduled agents: the settings an operator edits (this file), and
// the host process that watches run records and sends (alerthost.go).
//
// Where things live:
//
//   - State.Alerts (encrypted state, format 6): the defaults and the webhooks'
//     names and kinds. ManagedSpec.Alerts: one agent's overrides. The webhook
//     URL is the secret "webhook/NAME" in the same state, nowhere else: not
//     agentctl.yaml, not a log, not an error, not the audit log, and never in
//     an agent's environment or folder.
//   - .agentctl/alerts/ID.json: what the host process remembers per agent
//     (levels seen, last run handled, rate limit, webhook failures). It holds
//     no URL.
//   - .agentctl/alerts/ID.ack: the run id the operator has seen (the mark).

// AlertSender is how webhooks are delivered. Tests replace it to trust a test
// server's certificate; nothing else does.
var AlertSender = func() *alerts.Sender { return &alerts.Sender{} }

func (a *App) alertsDir() string { return a.WS.LocalPath("alerts") }

// webhookNameErr is ValidName without the name in the message: a user who
// pastes the URL where the name goes must not see it echoed.
func webhookNameErr(name string) error {
	if len(name) == 0 || len(name) > 40 || model.ValidName(name) != nil {
		return errors.New("a webhook name is 1 to 40 characters: lowercase letters, digits and dashes, starting with a letter (for example slack-ops)")
	}
	return nil
}

// ---------- webhooks ----------

// WebhookInfo is a webhook as shown: no URL, ever.
type WebhookInfo struct {
	Name         string         `json:"name"`
	Kind         string         `json:"kind"`
	AllowPrivate bool           `json:"allow_private,omitempty"`
	UsedBy       []string       `json:"used_by,omitempty"`  // agents whose own rules name it
	Defaults     bool           `json:"defaults,omitempty"` // the workspace defaults name it
	Status       *WebhookStatus `json:"status,omitempty"`   // the latest delivery or test
	URLSet       bool           `json:"url_set"`            // false: the secret is missing (a state edited by hand)
}

// WebhookStatus is the latest delivery result of a webhook, in words that never
// contain the URL.
type WebhookStatus struct {
	OK    bool      `json:"ok"`
	Time  time.Time `json:"time"`
	Error string    `json:"error,omitempty"`
	Agent string    `json:"agent,omitempty"` // which agent's delivery, or empty for a test
}

// AddWebhook stores a webhook and its URL (replacing a webhook of that name,
// which keeps the agents' rules). It returns whether one existed.
func (a *App) AddWebhook(name, kind, rawURL string, allowPrivate bool) (replaced bool, err error) {
	if err := webhookNameErr(name); err != nil {
		return false, err
	}
	if !model.ValidWebhookKind(kind) {
		return false, fmt.Errorf("webhook kind %q: use %s", kind, strings.Join(model.WebhookKinds, ", "))
	}
	rawURL = strings.TrimSpace(rawURL)
	if err := alerts.ValidateURL(rawURL, allowPrivate); err != nil {
		return false, err
	}
	err = a.WS.Update(func(st *model.State) error {
		if st.Alerts == nil {
			st.Alerts = &model.AlertSettings{}
		}
		w := model.Webhook{Name: name, Kind: kind, AllowPrivate: allowPrivate}
		if old := st.Alerts.Webhook(name); old != nil {
			*old, replaced = w, true
		} else {
			if len(st.Alerts.Webhooks) >= model.MaxWebhooks {
				return fmt.Errorf("at most %d webhooks", model.MaxWebhooks)
			}
			st.Alerts.Webhooks = append(st.Alerts.Webhooks, w)
		}
		st.Secrets[model.WebhookSecret(name)] = rawURL
		detail := kind
		if allowPrivate {
			detail += ", private addresses allowed"
		}
		action := "alert.webhook.add"
		if replaced {
			action = "alert.webhook.replace"
		}
		st.Log(a.Actor(), action, name, detail)
		return nil
	})
	return replaced, err
}

// WebhookInUse is returned by RemoveWebhook when agents or the defaults use the
// webhook and force is not set.
type WebhookInUse struct {
	Name     string
	Agents   []string
	Defaults bool
}

func (e *WebhookInUse) Error() string {
	var who []string
	if e.Defaults {
		who = append(who, "the defaults in Settings")
	}
	who = append(who, e.Agents...)
	return fmt.Sprintf("webhook %s is used by %s: removing it stops those alerts reaching it", e.Name, strings.Join(who, ", "))
}

// RemoveWebhook deletes a webhook and its URL. If agents or the defaults use
// it, it returns *WebhookInUse and changes nothing unless force is set, which
// also takes the webhook out of their rules.
func (a *App) RemoveWebhook(name string, force bool) error {
	return a.WS.Update(func(st *model.State) error {
		if st.Alerts.Webhook(name) == nil {
			return fmt.Errorf("no webhook named %s (see `agentctl alert webhook list`)", name)
		}
		agents, defaults := st.AlertUsers(name)
		if (len(agents) > 0 || defaults) && !force {
			return &WebhookInUse{Name: name, Agents: agents, Defaults: defaults}
		}
		strip := func(r *model.AlertRules) {
			if r == nil {
				return
			}
			for _, c := range []string{model.LevelOK, model.LevelWarning, model.LevelAlert} {
				if rt := r.Route(c); rt != nil {
					var keep []string
					for _, w := range rt.Webhooks {
						if w != name {
							keep = append(keep, w)
						}
					}
					rt.Webhooks = keep
				}
			}
		}
		strip(&st.Alerts.Defaults)
		for _, ag := range st.Agents {
			if ag.Managed != nil {
				strip(ag.Managed.Alerts)
			}
		}
		var keep []model.Webhook
		for _, w := range st.Alerts.Webhooks {
			if w.Name != name {
				keep = append(keep, w)
			}
		}
		st.Alerts.Webhooks = keep
		delete(st.Secrets, model.WebhookSecret(name))
		if st.Alerts.Empty() {
			st.Alerts = nil
		}
		detail := ""
		if len(agents) > 0 || defaults {
			detail = "removed from rules"
		}
		st.Log(a.Actor(), "alert.webhook.remove", name, detail)
		return nil
	})
}

// Webhooks lists the webhooks with who uses them and how the last delivery went.
func (a *App) Webhooks() ([]WebhookInfo, error) {
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	return a.WebhooksIn(st), nil
}

// WebhooksIn is Webhooks for a state already loaded.
func (a *App) WebhooksIn(st *model.State) []WebhookInfo {
	var out []WebhookInfo
	if st.Alerts == nil {
		return nil
	}
	stat := a.webhookStatuses(st)
	for _, w := range st.Alerts.Webhooks {
		ag, def := st.AlertUsers(w.Name)
		wi := WebhookInfo{Name: w.Name, Kind: w.Kind, AllowPrivate: w.AllowPrivate, UsedBy: ag, Defaults: def, URLSet: st.Secrets[model.WebhookSecret(w.Name)] != ""}
		if s, ok := stat[w.Name]; ok {
			wi.Status = &s
		}
		out = append(out, wi)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// webhookStatuses merges the test results and every agent's delivery results,
// newest first wins.
func (a *App) webhookStatuses(st *model.State) map[string]WebhookStatus {
	out := map[string]WebhookStatus{}
	merge := func(m map[string]WebhookStatus, agent string) {
		for n, s := range m {
			s.Agent = agent
			if old, ok := out[n]; !ok || s.Time.After(old.Time) {
				out[n] = s
			}
		}
	}
	merge(a.readTestResults(), "")
	for _, ag := range st.Agents {
		if ag.Managed == nil {
			continue
		}
		if f := a.readAlertFile(ag.ID); f != nil {
			merge(f.Webhooks, ag.Name)
		}
	}
	return out
}

// ---------- test messages ----------

func (a *App) testResultsPath() string { return filepath.Join(a.alertsDir(), "webhook-tests.json") }

func (a *App) readTestResults() map[string]WebhookStatus {
	m := map[string]WebhookStatus{}
	if b, err := os.ReadFile(a.testResultsPath()); err == nil && len(b) < 256<<10 {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// TestWebhook sends "agentctl test alert" to a webhook from this process (the
// operator asked for it) and records how it went. The error never carries the
// URL.
func (a *App) TestWebhook(ctx context.Context, name string) error {
	st, err := a.Load()
	if err != nil {
		return err
	}
	w := st.Alerts.Webhook(name)
	if w == nil {
		return fmt.Errorf("no webhook named %s (see `agentctl alert webhook list`)", name)
	}
	u := st.Secrets[model.WebhookSecret(name)]
	if u == "" {
		return fmt.Errorf("webhook %s has no URL stored: add it again with `agentctl alert webhook add %s --kind %s`", name, name, w.Kind)
	}
	ev := alerts.Event{Notice: "agentctl test alert: if you can read this, the webhook works", Time: a.now()}
	body, err := ev.Payload(w.Kind)
	if err != nil {
		return err
	}
	serr := AlertSender().Send(ctx, alerts.Target{URL: u, AllowPrivate: w.AllowPrivate}, body)
	res := WebhookStatus{OK: serr == nil, Time: a.now().UTC()}
	if serr != nil {
		res.Error = scrubURL(serr.Error(), u)
	}
	a.recordTestResult(name, res)
	_ = a.WS.Update(func(st *model.State) error {
		d := "sent"
		if serr != nil {
			d = "failed: " + res.Error
		}
		st.Log(a.Actor(), "alert.webhook.test", name, d)
		return nil
	})
	if serr != nil {
		return errors.New(res.Error)
	}
	return nil
}

func (a *App) recordTestResult(name string, res WebhookStatus) {
	_ = os.MkdirAll(a.alertsDir(), 0o700)
	unlock, err := a.WS.LocalLock("alerts.lock")
	if err != nil {
		return
	}
	defer unlock()
	m := a.readTestResults()
	m[name] = res
	b, _ := json.Marshal(m)
	_ = control.WriteFileAtomic(a.testResultsPath(), b, 0o600)
}

// scrubURL removes the URL (and its host) from a message, as a last guard.
func scrubURL(msg, raw string) string {
	if raw == "" {
		return msg
	}
	msg = strings.ReplaceAll(msg, raw, "[webhook]")
	if i := strings.Index(raw, "://"); i >= 0 {
		rest := raw[i+3:]
		host, _, _ := strings.Cut(rest, "/")
		if host != "" {
			msg = strings.ReplaceAll(msg, host, "[host]")
		}
	}
	return msg
}

// ---------- defaults and per-agent rules ----------

// RuleChange edits alert rules. Routes maps a class (ok, warning, alert) to its
// new route; a nil route removes the setting (the agent falls back to the
// defaults, the defaults to the built-in rule). Remind is "6h", "0" or "" to
// clear. Reset removes every rule first.
type RuleChange struct {
	Routes map[string]*model.AlertRoute
	Remind *string
	Reset  bool
}

func (c RuleChange) apply(r *model.AlertRules) error {
	if c.Reset {
		*r = model.AlertRules{}
	}
	for class, rt := range c.Routes {
		if rt != nil {
			cp := *rt
			cp.Webhooks = append([]string(nil), rt.Webhooks...)
			rt = &cp
		}
		if err := r.SetRoute(class, rt); err != nil {
			return err
		}
	}
	if c.Remind != nil {
		r.Remind = strings.TrimSpace(*c.Remind)
	}
	return nil
}

func describeRules(r *model.AlertRules) string {
	var parts []string
	for _, c := range []string{model.LevelOK, model.LevelWarning, model.LevelAlert} {
		if rt := r.Route(c); rt != nil {
			parts = append(parts, c+"="+RouteText(*rt))
		}
	}
	if r.Remind != "" {
		parts = append(parts, "remind="+r.Remind)
	}
	if len(parts) == 0 {
		return "defaults"
	}
	return strings.Join(parts, " ")
}

// RouteText describes a route in words: "chat + webhook slack-ops" or "transcript only".
func RouteText(r model.AlertRoute) string {
	var p []string
	if r.Chat {
		p = append(p, "chat")
	}
	for _, w := range r.Webhooks {
		p = append(p, "webhook "+w)
	}
	if len(p) == 0 {
		return "transcript only"
	}
	return strings.Join(p, " + ")
}

// SetAlertDefaults changes the workspace's alert defaults.
func (a *App) SetAlertDefaults(c RuleChange) error {
	return a.WS.Update(func(st *model.State) error {
		if st.Alerts == nil {
			st.Alerts = &model.AlertSettings{}
		}
		if err := c.apply(&st.Alerts.Defaults); err != nil {
			return err
		}
		if err := st.Alerts.Validate(); err != nil {
			return err
		}
		if st.Alerts.Empty() {
			st.Alerts = nil
		}
		st.Log(a.Actor(), "alert.defaults", "workspace", describeRules(defaultsOrEmpty(st)))
		return nil
	})
}

func defaultsOrEmpty(st *model.State) *model.AlertRules {
	if st.Alerts == nil {
		return &model.AlertRules{}
	}
	return &st.Alerts.Defaults
}

// SetAgentAlerts changes one managed agent's own alert rules.
func (a *App) SetAgentAlerts(ref string, c RuleChange) error {
	return a.WS.Update(func(st *model.State) error {
		ag, _, err := a.managedAgent(st, ref)
		if err != nil {
			return err
		}
		r := ag.Managed.Alerts
		if r == nil {
			r = &model.AlertRules{}
		}
		cp := *r
		if err := c.apply(&cp); err != nil {
			return err
		}
		if err := cp.Validate(st.Alerts); err != nil {
			return err
		}
		if cp.Empty() {
			ag.Managed.Alerts = nil
		} else {
			ag.Managed.Alerts = &cp
		}
		st.Log(a.Actor(), "agent.alerts", ag.Name, describeRules(&cp))
		return nil
	})
}

// AlertRulesView is the rules in force for an agent, level by level, for display.
type AlertRulesView struct {
	Levels  []AlertLevelView `json:"levels"`
	Remind  string           `json:"remind"`            // "6h", or "off"
	Own     bool             `json:"own"`               // the agent has rules of its own
	Missing []string         `json:"missing,omitempty"` // webhooks the rules name that no longer exist
}

// AlertLevelView is one level's route and where it comes from.
type AlertLevelView struct {
	Level  string   `json:"level"`
	Chat   bool     `json:"chat"`
	Hooks  []string `json:"webhooks,omitempty"`
	Source string   `json:"source"` // agent, defaults or built-in
	Text   string   `json:"text"`
}

// RulesFor works out the rules in force for a managed agent.
func RulesFor(st *model.State, ag *model.Agent) AlertRulesView {
	var own *model.AlertRules
	if ag != nil && ag.Managed != nil {
		own = ag.Managed.Alerts
	}
	v := AlertRulesView{Own: !own.Empty()}
	for _, c := range []string{model.LevelOK, model.LevelWarning, model.LevelAlert} {
		rt := model.EffectiveRoute(own, st.Alerts, c)
		src := "built-in"
		switch {
		case own.Route(c) != nil:
			src = "agent"
		case st.Alerts != nil && st.Alerts.Defaults.Route(c) != nil:
			src = "defaults"
		}
		v.Levels = append(v.Levels, AlertLevelView{Level: c, Chat: rt.Chat, Hooks: rt.Webhooks, Source: src, Text: RouteText(rt)})
		for _, w := range rt.Webhooks {
			if st.Alerts.Webhook(w) == nil {
				v.Missing = append(v.Missing, w)
			}
		}
	}
	v.Remind = FormatRemind(model.RemindEvery(own, st.Alerts))
	return v
}

// ---------- marks, for the agents list ----------

// AlertMark is what the agents list shows beside an agent: how many warning,
// alert, failed or unknown runs the operator has not looked at (whatever the
// route: a route only decides who is messaged, never what the list shows),
// whether a webhook is failing, and whether cloud access renewal needs
// attention.
type AlertMark struct {
	Count   int    `json:"count"`
	Class   string `json:"class,omitempty"`   // the worst class among them: warning or alert
	Hooks   int    `json:"hooks,omitempty"`   // webhooks that are failing or have messages waiting
	Renewal string `json:"renewal,omitempty"` // "needs sign-in", "renewal failing", "renewal stopped"
}

// None reports whether there is nothing to show.
func (m AlertMark) None() bool { return m.Count == 0 && m.Hooks == 0 && m.Renewal == "" }

func (a *App) ackPath(id string) string { return filepath.Join(a.alertsDir(), id+".ack") }

// ack is what the operator has seen: the totals of the host's counters (the
// mark is the difference to them, so a long absence cannot push an alert out of
// a window) and a set of run ids (for an agent whose host process never ran).
type ack struct {
	Warns, Alerts int
	IDs           map[string]bool
}

func (a *App) readAck(id string) ack {
	out := ack{IDs: map[string]bool{}}
	b, err := os.ReadFile(a.ackPath(id))
	if err != nil || len(b) > 64<<10 {
		return out
	}
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if rest, ok := strings.CutPrefix(l, "totals "); ok {
			fmt.Sscanf(rest, "%d %d", &out.Warns, &out.Alerts)
		} else if transcript.ValidID(l) {
			out.IDs[l] = true
		}
	}
	return out
}

// AckAlerts marks every run of the agent so far as seen: the mark in the agents
// list clears. Runs that finish later show again.
func (a *App) AckAlerts(ref string) error {
	st, err := a.Load()
	if err != nil {
		return err
	}
	ag, dir, err := a.managedAgent(st, ref)
	if err != nil {
		return err
	}
	var b strings.Builder
	if f := a.readAlertFile(ag.ID); f != nil {
		fmt.Fprintf(&b, "totals %d %d\n", f.Warns, f.Alerts)
	}
	for _, m := range transcript.Recent(dir, markWindow) {
		b.WriteString(m.ID + "\n")
	}
	if b.Len() == 0 {
		return nil
	}
	if err := os.MkdirAll(a.alertsDir(), 0o700); err != nil {
		return err
	}
	return control.WriteFileAtomic(a.ackPath(ag.ID), []byte(b.String()), 0o600)
}

// markWindow is how many of the newest runs the mark looks at.
const markWindow = 200

// runLevel is the level of a finished scheduled run, "" for one that is not an
// outcome (still running, skipped, not scheduled). A run that was interrupted
// counts as failed: it did not finish, which is never good news.
func runLevel(m transcript.Meta) string {
	if m.Kind != transcript.KindSchedule {
		return ""
	}
	switch m.Status {
	case transcript.StatusFailed, transcript.StatusInterrupted:
		return model.LevelFailed
	case transcript.StatusCompleted:
		switch m.Level {
		case model.LevelOK, model.LevelWarning, model.LevelAlert:
			return m.Level
		}
		return model.LevelUnknown
	}
	return ""
}

var (
	marksMu   sync.Mutex
	renewSeen = map[string]renewSeenEntry{}
)

type renewSeenEntry struct {
	at  time.Time
	txt string
}

// renewalShort is Renewal(...).Short() for the list, from a cache that is at
// most renewalCacheTTL old: a redraw never takes a file lock per agent.
const renewalCacheTTL = 15 * time.Second

func (a *App) renewalShortCached(st *model.State, ag *model.Agent) string {
	key := a.WS.Dir + "|" + ag.ID
	marksMu.Lock()
	e, ok := renewSeen[key]
	marksMu.Unlock()
	if ok && time.Since(e.at) < renewalCacheTTL {
		return e.txt
	}
	txt := ""
	if r := a.Renewal(st, ag); r != nil {
		txt = r.Short()
	}
	marksMu.Lock()
	renewSeen[key] = renewSeenEntry{time.Now(), txt}
	marksMu.Unlock()
	return txt
}

// AlertMarks computes the mark of every managed agent. It reads the cached run
// list (a folder that did not change costs one stat), the agent's small host
// file and a cached renewal status, so it is cheap enough for the list's
// refresh every few seconds; call it from there, not from a draw.
func (a *App) AlertMarks(st *model.State) map[string]AlertMark {
	out := map[string]AlertMark{}
	for _, ag := range st.Agents {
		if ag.Managed == nil {
			continue
		}
		var m AlertMark
		seen := a.readAck(ag.ID)
		f := a.readAlertFile(ag.ID)
		if f != nil && f.Seeded {
			// the host's counters: no window, so an alert does not drop out of
			// the list after a weekend away
			dw, da := f.Warns-seen.Warns, f.Alerts-seen.Alerts
			if seen.Warns > f.Warns || seen.Alerts > f.Alerts { // the host file was started over
				dw, da = f.Warns, f.Alerts
			}
			m.Count = max(dw, 0) + max(da, 0)
			switch {
			case da > 0:
				m.Class = model.LevelAlert
			case dw > 0:
				m.Class = model.LevelWarning
			}
		} else {
			for _, r := range transcript.Recent(a.agentDir(ag.ID), markWindow) {
				if seen.IDs[r.ID] {
					continue
				}
				lv := runLevel(r)
				if lv == "" {
					continue
				}
				class := model.AlertClass(lv)
				if class == model.LevelOK {
					continue
				}
				m.Count++
				if class == model.LevelAlert {
					m.Class = model.LevelAlert
				} else if m.Class == "" {
					m.Class = model.LevelWarning
				}
			}
		}
		if f != nil {
			for n, w := range f.Webhooks {
				if !w.OK && st.Alerts.Webhook(n) != nil { // a removed webhook is not shown as failing
					m.Hooks++
				}
			}
		}
		m.Renewal = a.renewalShortCached(st, ag)
		if !m.None() {
			out[ag.ID] = m
		}
	}
	return out
}

// FormatRemind writes a reminder gap the way it is typed: "6h", "90m", or "off".
func FormatRemind(d time.Duration) string {
	switch {
	case d <= 0:
		return "off"
	case d%(24*time.Hour) == 0:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return d.String()
}

// ParseRoute reads a route as typed: "chat", "chat,slack-ops", "slack-ops",
// "none" (the transcript only). "inherit" (or "default") returns clear true:
// the setting is removed so the level falls back to the defaults.
func ParseRoute(s string) (rt *model.AlertRoute, clear bool, err error) {
	s = strings.TrimSpace(s)
	switch strings.ToLower(s) {
	case "inherit", "default", "defaults":
		return nil, true, nil
	case "none", "-", "off", "transcript":
		return &model.AlertRoute{}, false, nil
	case "":
		return nil, false, errors.New("give a route: chat, a webhook name, both separated by a comma, none, or inherit")
	}
	rt = &model.AlertRoute{}
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		switch {
		case p == "chat":
			rt.Chat = true
		case p == "":
		case webhookNameErr(p) != nil:
			return nil, false, fmt.Errorf("route %q: use chat, webhook names, none or inherit", s)
		default:
			rt.Webhooks = append(rt.Webhooks, p)
		}
	}
	return rt, false, nil
}
