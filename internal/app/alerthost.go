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
	"time"

	"github.com/Enforc3rr/agentctl/internal/alerts"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

// The host side of alerts: a pass, run by the agent's renewal process (the one
// host process that exists while the agent runs, with the TUI and serve closed),
// that reads the agent's run records, decides, and sends. It runs on the
// operator's side, never in the supervisor (in Docker the supervisor must not
// get a webhook URL) and never as the agent.
//
// The run records are hostile input, written by a program that can write its
// own folder. What follows from that:
//
//   - They only ever say a level and a one-line summary. Where the message goes
//     comes from the operator's rules; the text is cleaned and escaped per
//     webhook kind and cut to 500 characters (alerts.Event).
//   - Ids that lie in the future are ignored, and only the ids in range are read,
//     so a forged record cannot silence the real ones or push the cursor ahead.
//   - One agent sends at most 10 messages an hour, then one "muted" notice.
//   - An agent can still lie about its own level. That is inherent: the level is
//     its own judgement.
//
// The run cursor and the levels are saved before anything is sent, so a restart
// never sends the same run twice (a send that was cut short is lost, not
// repeated).

const (
	alertEvery    = 10 * time.Second // how often the process looks at the run records
	alertBatch    = 25               // runs looked at in one pass
	alertBaseline = 10 * time.Minute // a process with no memory ignores runs older than this
	maxChatQueue  = 20
	futureSlack   = 5 * time.Minute
)

// alertFile is what the host process remembers about one agent. It holds no URL.
type alertFile struct {
	Run      alerts.Track             `json:"run"`
	Renewal  alerts.Track             `json:"renewal"`
	LastRun  string                   `json:"last_run,omitempty"`
	Started  time.Time                `json:"started,omitzero"`
	Throttle alerts.Throttle          `json:"throttle"`
	Webhooks map[string]WebhookStatus `json:"webhooks,omitempty"`
	Chat     []string                 `json:"chat_pending,omitempty"` // posted when serve or the chat file can take them
	Last     *SentNote                `json:"last,omitempty"`
}

// SentNote says what the last message was and where it went.
type SentNote struct {
	Time  time.Time `json:"time"`
	Level string    `json:"level"`
	Act   string    `json:"act"`
	To    string    `json:"to"` // "chat and webhook slack-ops"
}

func (a *App) alertFilePath(id string) string { return filepath.Join(a.alertsDir(), id+".json") }

func (a *App) readAlertFile(id string) *alertFile {
	b, err := os.ReadFile(a.alertFilePath(id))
	if err != nil || len(b) > 256<<10 {
		return nil
	}
	var f alertFile
	if json.Unmarshal(b, &f) != nil {
		return nil
	}
	return &f
}

func (a *App) writeAlertFile(id string, f *alertFile) {
	if err := os.MkdirAll(a.alertsDir(), 0o700); err != nil {
		return
	}
	b, _ := json.Marshal(f)
	_ = control.WriteFileAtomic(a.alertFilePath(id), b, 0o600)
}

// AlertStatus is what `agent show` and the agent page say about alerts.
type AlertStatus struct {
	Last     *SentNote                `json:"last,omitempty"`
	Webhooks map[string]WebhookStatus `json:"webhooks,omitempty"` // failing ones only
	Muted    bool                     `json:"muted,omitempty"`
	Pending  int                      `json:"chat_pending,omitempty"`
}

// AlertStatusOf reads what the host process remembers (nil when it never ran).
func (a *App) AlertStatusOf(ag *model.Agent) *AlertStatus {
	f := a.readAlertFile(ag.ID)
	if f == nil {
		return nil
	}
	s := &AlertStatus{Last: f.Last, Pending: len(f.Chat)}
	for n, w := range f.Webhooks {
		if !w.OK {
			if s.Webhooks == nil {
				s.Webhooks = map[string]WebhookStatus{}
			}
			s.Webhooks[n] = w
		}
	}
	if !f.Throttle.Muted.IsZero() && a.now().Sub(f.Throttle.Muted) < alerts.Per {
		s.Muted = true
	}
	return s
}

// alertInput is what one pass needs to know, copied from the state so the pass
// can run in its own goroutine.
type alertInput struct {
	ID, Name, Dir string
	Rules         *model.AlertRules
	Settings      *model.AlertSettings
	URLs          map[string]string // webhook name -> URL: host memory only
	RenewFailing  bool
	RenewMessage  string
}

func (a *App) alertInputFor(st *model.State, ag *model.Agent) alertInput {
	in := alertInput{ID: ag.ID, Name: ag.Name, Dir: a.agentDir(ag.ID), URLs: map[string]string{}}
	if ag.Managed != nil && ag.Managed.Alerts != nil {
		cp := *ag.Managed.Alerts
		in.Rules = &cp
	}
	if st.Alerts != nil {
		cp := *st.Alerts
		cp.Webhooks = append([]model.Webhook(nil), st.Alerts.Webhooks...)
		in.Settings = &cp
		for _, w := range cp.Webhooks {
			if u := st.Secrets[model.WebhookSecret(w.Name)]; u != "" {
				in.URLs[w.Name] = u
			}
		}
	}
	return in
}

// alertCycle is one pass: send what is waiting for the chat, look at new runs,
// and look at the renewal state. Callers run it at most every alertEvery and
// never twice at once for an agent.
func (a *App) alertCycle(ctx context.Context, in alertInput, now time.Time) {
	f := a.readAlertFile(in.ID)
	fresh := f == nil
	if fresh {
		f = &alertFile{Started: now}
	}
	h := &alertPass{a: a, in: in, f: f, now: now, ctx: ctx}
	h.red = transcript.NewRedactor(h.urls()...)
	h.flushChat()
	h.runs(fresh)
	h.renewal()
	if fresh && !h.dirty {
		a.writeAlertFile(in.ID, f) // remember that this process started: runs before it are history
	}
}

type alertPass struct {
	a     *App
	in    alertInput
	f     *alertFile
	now   time.Time
	ctx   context.Context
	red   *transcript.Redactor
	dirty bool
}

func (h *alertPass) urls() []string {
	var u []string
	for _, v := range h.in.URLs {
		u = append(u, v)
	}
	return u
}

func (h *alertPass) save() { h.a.writeAlertFile(h.in.ID, h.f); h.dirty = true }

func (h *alertPass) remind() time.Duration { return model.RemindEvery(h.in.Rules, h.in.Settings) }

// runs handles the scheduled runs that finished since the cursor.
func (h *alertPass) runs(fresh bool) {
	up := transcript.IDCeiling(h.now.Add(futureSlack))
	list := transcript.ListRange(h.in.Dir, h.f.LastRun, up, alertBatch) // newest first
	if len(list) == 0 {
		return
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	for _, m := range list {
		if h.ctx.Err() != nil {
			return
		}
		lv := runLevel(m)
		if lv == "" {
			if t, ok := transcript.IDTime(m.ID); m.Status == transcript.StatusRunning && ok && h.now.Sub(t) < transcript.StaleAfter {
				return // still running: wait for it (later ones wait too, to keep their order)
			}
			h.f.LastRun = m.ID // finished without an outcome (skipped, interrupted, chat): nothing to say
			continue
		}
		if t, ok := transcript.IDTime(m.ID); fresh && ok && t.Before(h.f.Started.Add(-alertBaseline)) {
			h.f.LastRun = m.ID // history from before this process had any memory
			continue
		}
		class := model.AlertClass(lv)
		prev := h.f.Run
		act, next := alerts.Decide(prev, class, h.now, h.remind())
		h.f.Run, h.f.LastRun = next, m.ID
		if act == alerts.ActNone {
			h.save()
			continue
		}
		routeClass := class
		if act == alerts.ActRecover {
			routeClass = prev.Class // tell those who were told
		}
		route := model.EffectiveRoute(h.in.Rules, h.in.Settings, routeClass)
		ev := alerts.Event{Agent: h.in.Name, Level: lv, Act: act, Time: h.now, Body: h.red.Redact(m.Summary), Since: prev.Since}
		h.deliver(ev, route)
	}
}

// renewal turns the renewal process's own failure state into an alert, once,
// and once on recovery (no reminders).
func (h *alertPass) renewal() {
	class := model.LevelOK
	if h.in.RenewFailing {
		class = model.LevelAlert
	}
	prev := h.f.Renewal
	act, next := alerts.Decide(prev, class, h.now, 0)
	h.f.Renewal = next
	if act == alerts.ActNone {
		if next != prev {
			h.save()
		}
		return
	}
	lv := model.LevelAlert
	if act == alerts.ActRecover {
		lv = model.LevelOK
	}
	route := model.EffectiveRoute(h.in.Rules, h.in.Settings, model.LevelAlert)
	ev := alerts.Event{Agent: h.in.Name, Level: lv, Act: act, Time: h.now, Subject: "cloud access renewal", Body: h.red.Redact(h.in.RenewMessage)}
	h.deliver(ev, route)
}

// deliver sends ev along route, within the agent's rate limit. The state is
// saved before the first send.
func (h *alertPass) deliver(ev alerts.Event, route model.AlertRoute) {
	verdict, th := h.f.Throttle.Allow(h.now)
	h.f.Throttle = th
	switch verdict {
	case alerts.Drop:
		h.save()
		return
	case alerts.Notice:
		ev = alerts.Event{Time: h.now, Level: ev.Level, Notice: fmt.Sprintf("agentctl: %s sent more than %d alerts in the last hour; further alerts are held back until the hour has passed (the runs and the mark still show everything: agentctl agent runs %s)", alerts.Clean(h.in.Name, 60), alerts.MaxPerHour, alerts.Clean(h.in.Name, 60))}
	}
	if route.None() {
		h.save()
		return
	}
	var to []string
	if route.Chat {
		to = append(to, "chat")
	}
	seen := map[string]bool{}
	var hooks []string
	for _, n := range route.Webhooks {
		if !seen[n] {
			seen[n] = true
			hooks = append(hooks, n)
			to = append(to, "webhook "+n)
		}
	}
	h.f.Last = &SentNote{Time: h.now, Level: ev.Level, Act: string(ev.Act), To: strings.Join(to, " and ")}
	if ev.Notice != "" {
		h.f.Last.Act = "muted"
	}
	if route.Chat {
		if len(h.f.Chat) < maxChatQueue {
			h.f.Chat = append(h.f.Chat, ev.ChatText())
		}
	}
	h.save()
	h.flushChat()
	for _, n := range hooks {
		h.sendHook(n, ev)
	}
}

// sendHook delivers to one webhook and records the result (never the URL).
func (h *alertPass) sendHook(name string, ev alerts.Event) {
	w := h.in.Settings.Webhook(name)
	u := h.in.URLs[name]
	res := WebhookStatus{Time: h.now.UTC()}
	switch {
	case w == nil || u == "":
		res.Error = "the webhook no longer exists or has no URL"
	default:
		body, err := ev.Payload(w.Kind)
		if err == nil {
			err = AlertSender().Send(h.ctx, alerts.Target{URL: u, AllowPrivate: w.AllowPrivate}, body)
		}
		if err == nil {
			res.OK = true
		} else {
			res.Error = scrubURL(err.Error(), u)
		}
	}
	if h.f.Webhooks == nil {
		h.f.Webhooks = map[string]WebhookStatus{}
	}
	h.f.Webhooks[name] = res
	h.save()
}

// flushChat posts what is waiting for the chat, oldest first. A message is
// taken off the list before it is posted (a crash loses it rather than posting
// twice) and put back if serve could not take it.
func (h *alertPass) flushChat() {
	for len(h.f.Chat) > 0 && h.ctx.Err() == nil {
		text := h.f.Chat[0]
		h.f.Chat = h.f.Chat[1:]
		h.save()
		if err := h.a.postAlertChat(h.ctx, h.in.ID, text); err != nil {
			h.f.Chat = append([]string{text}, h.f.Chat...)
			h.save()
			return
		}
	}
}

// postAlertChat puts an alert in the agent's conversation, marked as an alert.
// With serve running it asks serve (which owns the conversation); with serve
// down it appends to the file under the same lock, so no one else is holding
// an older copy. If serve is up but does not answer, it fails and the caller
// keeps the message for the next pass.
func (a *App) postAlertChat(ctx context.Context, agentID, text string) error {
	_, err := a.ChatCall(ctx, control.Request{Type: "chat.alert", Agent: agentID, Text: text}, 0)
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrServeDown) {
		_, aerr := a.ChatStore().AppendAlert(agentID, text)
		return aerr
	}
	return err
}

// ---------- the pass inside the renewal process ----------

// maybeAlert starts a pass when one is due. It never blocks.
func (r *renewer) maybeAlert(ctx context.Context, now time.Time) {
	if r.agent == nil || now.Before(r.alertNext) {
		return
	}
	if !r.alertBusy.CompareAndSwap(false, true) {
		return
	}
	r.alertNext = now.Add(alertEvery)
	in := r.alertIn
	in.RenewFailing, in.RenewMessage = len(r.failingSet()) > 0 || r.writeErr != "", r.renewMessage()
	r.alertWG.Add(1)
	go func() {
		defer r.alertWG.Done()
		defer r.alertBusy.Store(false)
		r.a.alertCycle(ctx, in, now)
	}()
}

// renewMessage is the safe category text of what is failing now.
func (r *renewer) renewMessage() string {
	var msgs []string
	for _, key := range r.failingSet() {
		mod, name, _ := strings.Cut(key, "/")
		msgs = append(msgs, fmt.Sprintf("%s role %s: %s", mod, name, r.roles[key].category()))
	}
	if r.writeErr != "" {
		msgs = append(msgs, "the credentials could not be written")
	}
	return strings.Join(msgs, "; ")
}

// WebhooksFailing is the failing webhooks of a status (nil-safe).
func (s *AlertStatus) WebhooksFailing() map[string]WebhookStatus {
	if s == nil {
		return nil
	}
	return s.Webhooks
}
