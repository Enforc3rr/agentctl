// Package alerts holds the parts of alerting that need no workspace: when a
// message is due (Decide), how many may go out (Throttle), how untrusted text
// is made safe for each kind of webhook (Compose), and the delivery itself
// (Sender). Everything in it is plain data in, plain data out, so each rule is
// tested on its own.
package alerts

import (
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// Action is what a finished run calls for.
type Action string

const (
	ActNone    Action = ""        // nothing to say
	ActChange  Action = "change"  // the level changed to a warning or alert
	ActRemind  Action = "remind"  // the level persists and the reminder gap has passed
	ActRecover Action = "recover" // back to ok after a warning or alert
)

// Track is what is remembered between runs: the class (ok, warning, alert) of
// the last run seen, and when the last message about it went out.
type Track struct {
	Class string    `json:"class,omitempty"`
	Sent  time.Time `json:"sent,omitzero"`
	Since time.Time `json:"since,omitzero"` // when the class began
}

// Decide is the repeat rule, as a pure function. A message goes out when the
// class changes (to warning or alert), then at most once per remind while it
// persists (remind 0: never), and once when it falls back to ok after a
// warning or alert. A first run that is ok says nothing. The returned Track is
// what to remember; Sent moves only when a message is due.
//
// The class is model.AlertClass of the run's level, so failed and alert are one
// state, and unknown and warning are one.
func Decide(t Track, class string, now time.Time, remind time.Duration) (Action, Track) {
	next := Track{Class: class, Sent: t.Sent, Since: t.Since}
	switch {
	case class == t.Class:
		if class == model.LevelOK || remind <= 0 {
			return ActNone, next
		}
		since := now.Sub(t.Sent)
		if t.Sent.IsZero() || since >= remind || since < 0 { // never sent, due, or a clock set back
			next.Sent = now
			return ActRemind, next
		}
		return ActNone, next
	case class == model.LevelOK:
		next.Since = now
		if t.Class == "" {
			return ActNone, next
		}
		next.Sent = now
		return ActRecover, next
	default: // a warning or alert that is new, or a step between the two
		next.Sent, next.Since = now, now
		return ActChange, next
	}
}

// Throttle limits how many events one agent may send: Max per Per. When the
// limit is hit the events are dropped and one "muted" notice is due.
type Throttle struct {
	Window []time.Time `json:"window,omitempty"` // when the last events went out
	Muted  time.Time   `json:"muted,omitzero"`   // when the muted notice went out
}

// Limits of one agent's alerts.
const (
	MaxPerHour = 10
	Per        = time.Hour
)

// Verdict is the result of Throttle.Allow.
type Verdict int

const (
	Send   Verdict = iota // send it
	Drop                  // over the limit: send nothing
	Notice                // over the limit and no notice yet this window: send the muted notice instead
)

// Allow decides about one event at now and returns the updated throttle.
func (t Throttle) Allow(now time.Time) (Verdict, Throttle) {
	var keep []time.Time
	for _, w := range t.Window {
		if age := now.Sub(w); age >= 0 && age < Per { // an entry from the future is a clock set back: forget it
			keep = append(keep, w)
		}
	}
	t.Window = keep
	if len(t.Window) < MaxPerHour {
		t.Window = append(t.Window, now)
		return Send, t
	}
	if t.Muted.IsZero() || now.Sub(t.Muted) >= Per || now.Before(t.Muted) {
		t.Muted = now
		return Notice, t
	}
	return Drop, t
}
