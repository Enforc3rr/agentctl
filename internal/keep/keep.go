// Package keep is the pure part of "keep running": the memory of one agent's
// restarts, the backoff, the daily cap, and the reading of failures that a
// retry cannot fix. It does no I/O and reads no clock of its own, so tests
// drive it with a fake clock. The app package keeps the file and starts agents.
package keep

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// HealthyAfter is how long a restarted agent must stay up before the count
	// of failed tries starts again from zero.
	HealthyAfter = 10 * time.Minute
	// DownAfter is the number of failed tries in a row after which the agent is
	// marked down and one alert is sent. Tries go on, slowly.
	DownAfter = 3
	// DownEvery is the pause between tries once the agent is down.
	DownEvery = 15 * time.Minute
	// MaxPerDay caps automatic restarts in 24 hours. A program that dies every
	// few minutes must not keep spending AI usage for ever.
	MaxPerDay = 12
	// MaxHistory is how many restarts are remembered for the agent page.
	MaxHistory = 20
	// MaxUsageWait bounds a wait for a usage limit's reset (a log line is not
	// to be believed about hours).
	MaxUsageWait = 6 * time.Hour
	// UsageWaitDefault is the wait when the limit names no time.
	UsageWaitDefault = time.Hour
)

// Wait is the pause before the next try after n failed tries in a row:
// 10 s, 1 min, 5 min, then slow.
func Wait(n int) time.Duration {
	switch {
	case n <= 0:
		return 10 * time.Second
	case n == 1:
		return time.Minute
	case n == 2:
		return 5 * time.Minute
	}
	return DownEvery
}

// Reasons a restart happens.
const (
	ReasonCrash  = "crash"
	ReasonReboot = "server reboot"
)

// Kinds of failure.
const (
	KindOther     = "other"      // a retry may help
	KindSignIn    = "signin"     // the provider refused the sign-in
	KindKey       = "key"        // a provider key or token is not stored
	KindUsage     = "usage"      // a usage limit; waits for the reset
	KindWorkspace = "workspace"  // the workspace key is not available
	KindCrashLoop = "crash-loop" // too many restarts in a day
	KindDone      = "done"       // the agent ended by itself, on purpose
)

// Failure is a failure in plain words.
type Failure struct {
	Kind string `json:"kind"`
	// Text is what the user reads. It is written here, never copied from a
	// log, so a program that writes its own log cannot put words in it.
	Text string `json:"text"`
	Fix  string `json:"fix,omitempty"`
	// NoRetry: retrying cannot fix it, so none is made until the user acts.
	NoRetry bool `json:"no_retry,omitempty"`
	// Wait overrides the backoff (a usage limit's reset).
	Wait time.Duration `json:"wait,omitempty"`
}

var (
	usageRe   = regexp.MustCompile(`usage limit|limit reached|hit your (?:usage )?limit|insufficient_quota|exceeded your current quota|credit balance is too low|out of credits|5-hour limit|weekly limit`)
	signinRe  = regexp.MustCompile(`not logged in|please run /login|/login|invalid api key|invalid x-api-key|authentication_error|authentication failed|oauth token (?:has )?expired|token has expired|status 401|401 unauthorized|http 401|unauthorized|sign-in refused|not signed in|login required`)
	keyRe     = regexp.MustCompile(`no claude token|no [a-z]+ api key is stored|key is missing|missing api key|no api key|no provider key|not stored yet|no token is stored|none is stored|choose which one agents use|needs? a (?:claude )?sign-in`)
	wsKeyRe   = regexp.MustCompile(`no identity at|age-secret-key|workspace key|cannot decrypt|no identity matched|failed to decrypt`)
	resetAtRe = regexp.MustCompile(`reset[s]?(?: at| around)?\s+(\d{1,2})(?::(\d{2}))?\s*(am|pm)?`)
	resetInRe = regexp.MustCompile(`reset[s]? in\s+(?:about\s+)?(\d+)\s*(hour|hr|minute|min)`)
)

// Classify reads the text of an error (a start error, the tail of an agent's
// log) and says what kind of failure it is. now and loc give a clock reading
// like "resets 3pm" a day. Unknown text is KindOther: a retry may help.
func Classify(text string, now time.Time) Failure {
	t := strings.ToLower(text)
	switch {
	case usageRe.MatchString(t):
		w := usageWait(t, now)
		return Failure{Kind: KindUsage, NoRetry: false, Wait: w,
			Text: "the AI provider's usage limit is reached; restarting waits until it resets (about " + roundWait(w) + ")",
			Fix:  "nothing to do: it starts again after the reset. To start it sooner run `agentctl agent start NAME`"}
	case wsKeyRe.MatchString(t):
		return WorkspaceKeyFailure("")
	case strings.Contains(t, "claude token use"):
		return Failure{Kind: KindKey, NoRetry: true,
			Text: "the sign-in this agent should use is not decided or its credential is not stored (agents in Docker never switch between the subscription and the API key by themselves: they are paid by different people)",
			Fix:  "choose or store it: `agentctl claude token use subscription|apikey`, `agentctl claude token set` or `agentctl provider set anthropic`, then run `agentctl agent start NAME`"}
	case keyRe.MatchString(t):
		return Failure{Kind: KindKey, NoRetry: true,
			Text: "a provider key or token this agent needs is not stored on this machine",
			Fix:  "store it (`agentctl claude token set` or `agentctl provider set PROVIDER`), then run `agentctl agent start NAME`"}
	case signinRe.MatchString(t):
		return Failure{Kind: KindSignIn, NoRetry: true,
			Text: "the AI provider refused the sign-in (the token or key is wrong or has expired); a retry cannot fix it",
			Fix:  "store a new token or key (`agentctl claude token set` or `agentctl provider set PROVIDER`), then run `agentctl agent start NAME`"}
	}
	return Failure{Kind: KindOther, Text: "the agent stopped or could not be started"}
}

// WorkspaceKeyFailure is the failure when the workspace key cannot be read.
func WorkspaceKeyFailure(detail string) Failure {
	t := "the workspace key is not available on this machine, so the agent cannot be started again"
	if detail != "" {
		t += " (" + detail + ")"
	}
	return Failure{Kind: KindWorkspace, NoRetry: false, Wait: 5 * time.Minute, Text: t,
		Fix: "make the key available (mount the drive or sign in to the place that holds it), or run `agentctl agent start NAME` yourself; restarts are tried again every few minutes"}
}

func usageWait(t string, now time.Time) time.Duration {
	if m := resetInRe.FindStringSubmatch(t); m != nil {
		n, _ := strconv.Atoi(m[1])
		d := time.Duration(n) * time.Hour
		if strings.HasPrefix(m[2], "min") {
			d = time.Duration(n) * time.Minute
		}
		return clampWait(d + time.Minute)
	}
	if m := resetAtRe.FindStringSubmatch(t); m != nil {
		h, _ := strconv.Atoi(m[1])
		min := 0
		if m[2] != "" {
			min, _ = strconv.Atoi(m[2])
		}
		switch m[3] {
		case "pm":
			if h < 12 {
				h += 12
			}
		case "am":
			if h == 12 {
				h = 0
			}
		}
		if h < 24 && min < 60 {
			at := time.Date(now.Year(), now.Month(), now.Day(), h, min, 0, 0, now.Location())
			if !at.After(now) {
				at = at.AddDate(0, 0, 1)
			}
			return clampWait(at.Sub(now) + time.Minute)
		}
	}
	return UsageWaitDefault
}

func clampWait(d time.Duration) time.Duration {
	if d < time.Minute {
		return time.Minute
	}
	if d > MaxUsageWait {
		return MaxUsageWait
	}
	return d
}

func roundWait(d time.Duration) string {
	if d >= time.Hour {
		return strconv.Itoa(int((d+30*time.Minute)/time.Hour)) + " h"
	}
	return strconv.Itoa(int((d+30*time.Second)/time.Minute)) + " min"
}

// Record is one restart, as the agent page lists it.
type Record struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`          // ReasonCrash or ReasonReboot
	OK     bool      `json:"ok"`              // the start went through
	After  string    `json:"after,omitempty"` // how long the agent was down, "40s"
	Error  string    `json:"error,omitempty"` // plain words, never a log line
}

// State is what one agent's restarts remember.
type State struct {
	Tries     int         `json:"tries,omitempty"` // failed tries in a row
	Dead      bool        `json:"dead,omitempty"`  // the agent was found not running and has not been seen running since
	DeadAt    time.Time   `json:"dead_at,omitzero"`
	Next      time.Time   `json:"next,omitzero"` // not before
	StartedAt time.Time   `json:"started_at,omitzero"`
	Restarted bool        `json:"restarted,omitempty"` // the last start was one of ours
	Down      bool        `json:"down,omitempty"`
	DownSince time.Time   `json:"down_since,omitzero"`
	Failure   *Failure    `json:"failure,omitempty"` // why, while it is down or waiting
	History   []Record    `json:"history,omitempty"`
	Starts    []time.Time `json:"starts,omitempty"` // restarts of the last 24 hours, for the cap (History is shorter)
}

// Due says whether a try may be made now. A failure that a retry cannot fix
// is never due.
func (s *State) Due(now time.Time) bool {
	if s.Failure != nil && s.Failure.NoRetry {
		return false
	}
	return !now.Before(s.Next)
}

func (s *State) add(r Record) {
	s.History = append(s.History, r)
	if n := len(s.History) - MaxHistory; n > 0 {
		s.History = s.History[n:]
	}
}

// Capped reports whether the agent has been restarted MaxPerDay times in the
// last 24 hours.
func (s *State) Capped(now time.Time) bool {
	n := 0
	for _, t := range s.Starts {
		if now.Sub(t) < 24*time.Hour && !t.After(now.Add(time.Hour)) {
			n++
		}
	}
	return n >= MaxPerDay
}

// NoteRunning records that the agent was seen running at now. After
// HealthyAfter of that the failures are forgotten. It returns true when that
// ends a down state (so the caller can say it recovered).
func (s *State) NoteRunning(now time.Time) (recovered bool) {
	s.Dead = false
	if s.StartedAt.IsZero() || now.Sub(s.StartedAt) < HealthyAfter {
		return false
	}
	recovered = s.Down
	s.Tries, s.Down, s.Failure, s.Next, s.DownSince = 0, false, nil, time.Time{}, time.Time{}
	return recovered
}

// NoteDead records that the agent was found not running. It is idempotent
// until the agent is seen running again. A restart that did not outlive
// HealthyAfter counts as a failed try. f is the reading of why it died (nil:
// unknown). It reports whether the agent has just become down.
func (s *State) NoteDead(now time.Time, reason string, f *Failure) (becameDown bool) {
	if s.Dead {
		return false
	}
	s.Dead, s.DeadAt = true, now
	if s.Restarted && !s.StartedAt.IsZero() && now.Sub(s.StartedAt) < HealthyAfter {
		s.Tries++
		s.add(Record{At: now, Reason: reason, OK: false, Error: "it stopped again " + now.Sub(s.StartedAt).Round(time.Second).String() + " after the restart"})
	} else {
		s.Tries = 0
	}
	if f == nil {
		f = &Failure{Kind: KindOther, Text: "the agent stopped"}
	}
	return s.arm(now, f)
}

// NoteStartFailed records a try that could not start the agent.
func (s *State) NoteStartFailed(now time.Time, reason string, f Failure) (becameDown bool) {
	s.Tries++
	s.add(Record{At: now, Reason: reason, OK: false, Error: f.Text})
	return s.arm(now, &f)
}

func (s *State) arm(now time.Time, f *Failure) bool {
	cp := *f
	s.Failure = &cp
	w := Wait(s.Tries)
	if f.Wait > 0 {
		w = f.Wait
	}
	s.Next = now.Add(w)
	was := s.Down
	if s.Tries >= DownAfter || f.NoRetry || f.Kind == KindUsage || f.Kind == KindCrashLoop {
		s.Down = true
		if !was {
			s.DownSince = now
		}
	}
	return s.Down && !was
}

// NoteDone records an agent that ended by itself on purpose: it is not
// restarted and it is not down.
func (s *State) NoteDone(now time.Time) {
	s.Dead = true
	s.Failure = &Failure{Kind: KindDone, NoRetry: true, Text: "the agent ended by itself (it was not stopped), so it is not restarted", Fix: "run `agentctl agent start NAME` to start it again"}
}

// NoteStarted records a start by the restarter that went through.
func (s *State) NoteStarted(now time.Time, reason string) {
	after := ""
	if s.Dead && !s.DeadAt.IsZero() {
		after = now.Sub(s.DeadAt).Round(time.Second).String()
	}
	s.add(Record{At: now, Reason: reason, OK: true, After: after})
	keepers := s.Starts[:0:0]
	for _, t := range s.Starts {
		if now.Sub(t) < 24*time.Hour {
			keepers = append(keepers, t)
		}
	}
	s.Starts = append(keepers, now)
	s.Dead, s.StartedAt, s.Restarted, s.Next = false, now, true, time.Time{}
}

// NoteManualStart is a start by the user: every failure is forgotten.
func (s *State) NoteManualStart(now time.Time) {
	*s = State{History: s.History, StartedAt: now}
}
