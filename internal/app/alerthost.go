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
//   - "New" means "a record that exists and is not in the set of handled ids",
//     whatever its id or time says. There is no cursor, so a forged id or a clock
//     set back cannot hide the real runs, and every run is looked at, oldest
//     first, in bounded batches.
//   - One agent sends at most 10 messages an hour (a few more for a step into
//     alert), then one "muted" notice. What the limit holds back is not lost:
//     it stays pending and the current state goes out when the window has room.
//   - An agent can still lie about its own level. That is inherent: the level is
//     its own judgement.
//
// The handled ids and the levels are saved before anything is sent, so a restart
// does not send the same run twice. A webhook that fails is retried from a
// queue (the newest state only, for 24 hours); the queue holds the message and
// never the URL.

const (
	alertEvery    = 10 * time.Second // how often the process looks at the run records
	alertBatch    = 25               // runs handled in one pass; the rest wait for the next
	maxChatQueue  = 20
	maxHandled    = 2000 // ids remembered; older ones fall under Floor
	maxHookWait   = 24 * time.Hour
	wakeGap       = 3 * time.Minute // a pass this long after the last one: the machine slept
	watchdogFloor = 30 * time.Minute
	atGrace       = time.Hour
)

// alertSrc is one source of alerts (the runs, cloud access renewal, the
// watchdog): what was last observed, and what was last delivered. The decision
// is made from what was delivered, so a message held back by the limit is still
// due on the next pass.
type alertSrc struct {
	Seen  alerts.Track `json:"seen"`            // the observed class and when it began
	Level string       `json:"level,omitempty"` // the observed level
	Body  string       `json:"body,omitempty"`  // its summary, cleaned
	Sent  alerts.Track `json:"sent"`            // the last class delivered
	Due   time.Time    `json:"due,omitzero"`    // since when a message has been held back
}

// hookJob is a message waiting for a webhook: the newest state only.
type hookJob struct {
	Event alerts.Event `json:"event"`
	First time.Time    `json:"first"`
	Next  time.Time    `json:"next,omitzero"`
	Tries int          `json:"tries,omitempty"`
}

// alertFile is what the host process remembers about one agent. It holds no URL.
type alertFile struct {
	Run      alertSrc                 `json:"run"`
	Renewal  alertSrc                 `json:"renewal"`
	Dog      alertSrc                 `json:"watchdog"`
	Handled  []string                 `json:"handled,omitempty"` // ids of the runs already looked at (sorted)
	Floor    string                   `json:"floor,omitempty"`   // ids up to this one are handled and no longer listed
	Seeded   bool                     `json:"seeded,omitempty"`
	Started  time.Time                `json:"started,omitzero"`
	Pass     time.Time                `json:"pass,omitzero"` // the last pass, to notice a sleep
	Wake     time.Time                `json:"wake,omitzero"` // when the machine last woke
	Throttle alerts.Throttle          `json:"throttle"`
	Webhooks map[string]WebhookStatus `json:"webhooks,omitempty"`
	Queue    map[string]*hookJob      `json:"queue,omitempty"`        // webhook name -> what it still has to get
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
	if err != nil || len(b) > 1<<20 {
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
	Queued   int                      `json:"webhook_queued,omitempty"` // messages still waiting for a webhook
	Resume   time.Time                `json:"resume,omitzero"`          // when held-back messages can go out
}

// AlertStatusOf reads what the host process remembers (nil when it never ran).
func (a *App) AlertStatusOf(ag *model.Agent) *AlertStatus {
	f := a.readAlertFile(ag.ID)
	if f == nil {
		return nil
	}
	s := &AlertStatus{Last: f.Last, Pending: len(f.Chat), Queued: len(f.Queue)}
	for n, w := range f.Webhooks {
		if !w.OK {
			if s.Webhooks == nil {
				s.Webhooks = map[string]WebhookStatus{}
			}
			s.Webhooks[n] = w
		}
	}
	now := a.now()
	if !f.Throttle.Muted.IsZero() && now.Sub(f.Throttle.Muted) < alerts.Per {
		s.Muted = true
		s.Resume = f.Throttle.Resume(now)
	}
	return s
}

// alertInput is what one pass needs to know, copied from the state so the pass
// can run in its own goroutine.
type alertInput struct {
	ID, Name, Dir string
	Rules         *model.AlertRules
	Settings      *model.AlertSettings
	Schedule      *model.Schedule   // for the watchdog (nil: none)
	Since         time.Time         // when the agent was started (the watchdog counts from here)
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
	if ag.Managed != nil && ag.Managed.Schedule != nil {
		cp := *ag.Managed.Schedule
		in.Schedule = &cp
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

// alertCycle is one pass: send what is waiting, look at the runs that are new,
// check that the schedule is alive, and look at the renewal state. Callers run
// it at most every alertEvery and never twice at once for an agent.
func (a *App) alertCycle(ctx context.Context, in alertInput, now time.Time) {
	f := a.readAlertFile(in.ID)
	if f == nil {
		f = &alertFile{Started: now}
	}
	h := &alertPass{a: a, in: in, f: f, now: now, ctx: ctx}
	h.red = transcript.NewRedactor(h.urls()...)
	if !f.Pass.IsZero() && now.Sub(f.Pass) > wakeGap {
		f.Wake, h.dirty = now, true // the machine slept: nothing was due while it did
	}
	h.flushChat()
	h.flushHooks()
	h.scan()
	h.watchdog()
	h.advance(&f.Run, "", h.remind())
	h.advance(&f.Dog, "scheduled runs", h.remind())
	h.advance(&f.Renewal, "cloud access renewal", 0)
	h.renewal() // after advance: it only observes; the next pass decides
	if h.dirty || now.Sub(f.Pass) >= time.Minute {
		f.Pass = now
		a.writeAlertFile(in.ID, f)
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

func (h *alertPass) save() { h.f.Pass = h.now; h.a.writeAlertFile(h.in.ID, h.f); h.dirty = true }

func (h *alertPass) remind() time.Duration { return model.RemindEvery(h.in.Rules, h.in.Settings) }

func (f *alertFile) isHandled(set map[string]bool, id string) bool {
	return set[id] || (f.Floor != "" && id <= f.Floor)
}

// scan looks at the runs that are not in the handled set, oldest first, at most
// alertBatch of them; the rest wait for the next pass. A run is new because its
// record exists and its id is not in the set, whatever its id or time says.
func (h *alertPass) scan() {
	all := transcript.IDs(h.in.Dir)
	set := make(map[string]bool, len(h.f.Handled))
	for _, id := range h.f.Handled {
		set[id] = true
	}
	changed := false
	if !h.f.Seeded {
		// First use (or an upgrade): what is already there is history, except
		// the latest finished run, which says how the agent is doing now.
		keep := ""
		for i := len(all) - 1; i >= 0 && i >= len(all)-50 && keep == ""; i-- {
			if m, ok := transcript.ReadMeta(h.in.Dir, all[i]); ok && runLevel(m) != "" {
				keep = all[i]
			}
		}
		for _, id := range all {
			if id != keep {
				set[id] = true
			}
		}
		h.f.Seeded, changed = true, true
	}
	exists := make(map[string]bool, len(all))
	for _, id := range all {
		exists[id] = true
	}
	for _, id := range h.f.Handled {
		if !exists[id] {
			changed = true // a run was deleted: forget its id
			break
		}
	}
	// commit writes the handled set (without the ids whose records are gone,
	// and bounded) into the file's memory, so the save before a send has it.
	commit := func() {
		var keep []string
		for id := range set {
			if exists[id] {
				keep = append(keep, id)
			}
		}
		sort.Strings(keep)
		if len(keep) > maxHandled {
			h.f.Floor = max(h.f.Floor, keep[len(keep)-maxHandled-1])
			keep = keep[len(keep)-maxHandled:]
		}
		h.f.Handled = keep
	}
	handled := 0
	for _, id := range all {
		if h.f.isHandled(set, id) {
			continue
		}
		if h.ctx.Err() != nil || handled >= alertBatch {
			break
		}
		m, ok := transcript.ReadMeta(h.in.Dir, id)
		if !ok {
			set[id], changed = true, true // not a readable record: nothing to say about it
			continue
		}
		if m.Status == transcript.StatusRunning {
			continue // still running: look again later (a stale one reads as interrupted)
		}
		set[id], changed = true, true
		handled++
		lv := runLevel(m)
		if lv == "" {
			continue // skipped, or not a scheduled run: no outcome
		}
		class := model.AlertClass(lv)
		if class != h.f.Run.Seen.Class {
			h.f.Run.Seen.Since = h.now
		}
		h.f.Run.Seen.Class, h.f.Run.Level = class, lv
		h.f.Run.Body = alerts.Clean(h.red.Redact(m.Summary), alerts.MaxBody)
		// every run is decided in its order, so a failure followed by many ok
		// runs is still announced, and its recovery too
		commit()
		h.advance(&h.f.Run, "", h.remind())
	}
	if changed {
		commit()
		h.save()
	}
}

// watchdog turns "the schedule has stopped producing runs" into an alert: no
// completed run for longer than max(3 intervals, 30 minutes), or a time of day
// missed by more than an hour. It counts from the agent's start and from the
// last time the machine woke, never from before.
func (h *alertPass) watchdog() {
	src := &h.f.Dog
	set := func(class, body string) {
		if class != src.Seen.Class {
			src.Seen.Since = h.now
		}
		src.Seen.Class, src.Level, src.Body = class, class, body
	}
	sc := h.in.Schedule
	if sc == nil || sc.Paused || sc.Validate() != nil {
		set(model.LevelOK, "")
		return
	}
	var last time.Time
	for _, m := range transcript.Recent(h.in.Dir, 30) {
		if m.Kind == transcript.KindSchedule && (m.Status == transcript.StatusCompleted || m.Status == transcript.StatusFailed) {
			last = m.End
			if last.IsZero() {
				last = m.Start
			}
			break
		}
	}
	ref := latest(h.in.Since, h.f.Wake, h.f.Started)
	var overdue bool
	if sc.Every != "" {
		every, _ := model.ParseEvery(sc.Every)
		limit := max(3*every, watchdogFloor)
		ref = latest(ref, last)
		overdue = h.now.Sub(ref) > limit
	} else if due := sc.LastDue(h.now); !due.IsZero() {
		overdue = last.Before(due) && h.now.Sub(latest(ref, due)) > atGrace
		ref = latest(last, due)
	}
	if !overdue {
		set(model.LevelOK, "")
		return
	}
	since := "the agent started"
	if !last.IsZero() {
		since = last.UTC().Format("15:04 UTC 2006-01-02")
	}
	set(model.LevelAlert, "no completed run since "+since+": the schedule may be stuck or the agent may not be running")
}

func latest(ts ...time.Time) time.Time {
	var m time.Time
	for _, t := range ts {
		if t.After(m) {
			m = t
		}
	}
	return m
}

// renewal observes the renewal process's own failure state: an alert once, and
// once on recovery (no reminders).
func (h *alertPass) renewal() {
	src := &h.f.Renewal
	class := model.LevelOK
	if h.in.RenewFailing {
		class = model.LevelAlert
	}
	if class != src.Seen.Class {
		src.Seen.Since = h.now
		h.dirty = true
	}
	src.Seen.Class, src.Level, src.Body = class, class, alerts.Clean(h.red.Redact(h.in.RenewMessage), alerts.MaxBody)
}

// advance decides about one source from what was delivered and sends. When the
// limit holds a message back it stays due: the next pass decides again, from
// the state then, so the newest state is what goes out.
func (h *alertPass) advance(src *alertSrc, subject string, remind time.Duration) {
	class := src.Seen.Class
	if class == "" {
		return
	}
	act, next := alerts.Decide(src.Sent, class, h.now, remind)
	if act == alerts.ActNone {
		if !src.Due.IsZero() {
			src.Due = time.Time{}
			h.save()
		}
		return
	}
	routeClass := class
	if act == alerts.ActRecover {
		routeClass = src.Sent.Class // tell those who were told
	}
	route := model.EffectiveRoute(h.in.Rules, h.in.Settings, routeClass)
	if route.None() {
		src.Sent, src.Due = next, time.Time{} // nobody to tell: the decision still counts
		h.save()
		return
	}
	priority := act == alerts.ActChange && class == model.LevelAlert && src.Sent.Class != model.LevelAlert
	verdict, th := h.f.Throttle.Allow(h.now, priority)
	h.f.Throttle = th
	if verdict != alerts.Send && src.Due.IsZero() && act != alerts.ActRemind {
		src.Due = h.now
	}
	level := src.Level
	if act == alerts.ActRecover {
		level = model.LevelOK
	}
	switch verdict {
	case alerts.Drop:
		h.save()
		return
	case alerts.Notice:
		who := alerts.Clean(h.in.Name, 60)
		resume := h.f.Throttle.Resume(h.now).UTC().Format("15:04 UTC")
		note := alerts.Event{Time: h.now, Level: level, Notice: fmt.Sprintf("agentctl: %s sent %d alerts in the last hour and has now reached the limit. Its current state (%s%s) is held back and will be sent from %s, as one message with the state at that time. Every run is in: agentctl agent runs %s", who, alerts.MaxPerHour, levelWordFor(subject, level), sinceText(src.Seen.Since), resume, who)}
		h.deliver(note, route)
		return
	}
	ev := alerts.Event{Agent: h.in.Name, Level: level, Act: act, Time: h.now, Subject: subject, Body: src.Body, Since: src.Seen.Since}
	if !src.Due.IsZero() {
		ev.Late = h.now.Sub(src.Due)
	}
	src.Sent, src.Due = next, time.Time{}
	h.deliver(ev, route)
}

func levelWordFor(subject, level string) string {
	if subject != "" {
		return subject + " " + level
	}
	return level
}

func sinceText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return ", since " + t.UTC().Format("15:04 UTC")
}

// deliver puts ev in the chat queue and in the queue of each webhook of route,
// then tries them. The state is saved before the first send.
func (h *alertPass) deliver(ev alerts.Event, route model.AlertRoute) {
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
	if route.Chat && len(h.f.Chat) < maxChatQueue {
		h.f.Chat = append(h.f.Chat, ev.ChatText())
	}
	if h.f.Queue == nil {
		h.f.Queue = map[string]*hookJob{}
	}
	for _, n := range hooks {
		h.f.Queue[n] = &hookJob{Event: ev, First: h.now} // the newest state replaces an older one that was not delivered
	}
	h.save()
	h.flushChat()
	h.flushHooks()
}

// flushHooks tries every queued webhook message that is due. A failure is kept
// and retried with a growing wait for up to 24 hours; the status says what went
// wrong, never with the URL.
func (h *alertPass) flushHooks() {
	names := make([]string, 0, len(h.f.Queue))
	for n := range h.f.Queue {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		job := h.f.Queue[n]
		if h.ctx.Err() != nil {
			return
		}
		if h.now.Before(job.Next) {
			continue
		}
		ev := job.Event
		if job.Tries > 0 {
			ev.Late = h.now.Sub(job.First)
		}
		err := h.sendHook(n, ev)
		res := WebhookStatus{Time: h.now.UTC(), OK: err == nil}
		if err != nil {
			res.Error = scrubURL(err.Error(), h.in.URLs[n])
		}
		if h.f.Webhooks == nil {
			h.f.Webhooks = map[string]WebhookStatus{}
		}
		h.f.Webhooks[n] = res
		switch {
		case err == nil:
			delete(h.f.Queue, n)
		case h.now.Sub(job.First) > maxHookWait || errors.Is(err, errNoHook):
			delete(h.f.Queue, n)
			res.Error += " (given up: the message was not delivered)"
			h.f.Webhooks[n] = res
		default:
			job.Tries++
			job.Next = h.now.Add(min(time.Minute<<min(job.Tries-1, 6), time.Hour))
		}
		h.save()
	}
	if len(h.f.Queue) == 0 {
		h.f.Queue = nil
	}
}

var errNoHook = errors.New("the webhook no longer exists or has no URL")

// sendHook delivers to one webhook.
func (h *alertPass) sendHook(name string, ev alerts.Event) error {
	w := h.in.Settings.Webhook(name)
	u := h.in.URLs[name]
	if w == nil || u == "" {
		return errNoHook
	}
	body, err := ev.Payload(w.Kind)
	if err != nil {
		return err
	}
	return AlertSender().Send(h.ctx, alerts.Target{URL: u, AllowPrivate: w.AllowPrivate}, body)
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
	in.Since = r.began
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
