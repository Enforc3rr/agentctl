// Package keep is the pure part of "keep running": the memory of one agent's
// restarts, the backoff, the sliding daily limit, and the words for the causes
// a retry may not fix. It does no I/O and reads no clock of its own, so tests
// drive it with a fake clock. The app package keeps the file and starts agents.
//
// One rule runs through it: no cause ends the retries. A cause that a retry
// cannot fix only makes the wait longer (an hour, or the reset time of a usage
// limit, at most six hours) and changes the words the owner reads. Anything
// that changes what a start uses (a credential, the sign-in choice, the agent's
// settings) or the owner pressing start tries again at once.
package keep

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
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
	// SlowEvery is the pause for causes a retry is unlikely to fix.
	SlowEvery = time.Hour
	// MaxPerDay is the number of automatic restarts allowed in any 24 hours. A
	// program that dies every few minutes must not keep spending AI usage. The
	// window slides: the pause lifts by itself.
	MaxPerDay = 12
	// MaxHistory is how many restarts are remembered for the agent page.
	MaxHistory = 20
	// MaxUsageWait bounds a wait for a usage limit's reset.
	MaxUsageWait = 6 * time.Hour
	// UsageWaitDefault is the wait when the limit names no usable time.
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

// Kinds of failure. Only the words and the wait differ between them.
const (
	KindOther     = "other"      // a plain crash or a start that failed
	KindSignIn    = "signin"     // the provider refused the sign-in
	KindKey       = "key"        // a provider key or token is not stored, or the choice is not made
	KindCredit    = "credit"     // the account has no credit left
	KindUsage     = "usage"      // a usage limit; waits for the reset
	KindWorkspace = "workspace"  // the workspace key is not available
	KindCrashLoop = "crash-loop" // too many restarts in 24 hours
	KindRuntime   = "runtime"    // the runtime (the Docker daemon) cannot be asked
)

// Failure is a failure in plain words.
type Failure struct {
	Kind string `json:"kind"`
	// Text is what the owner reads. It is written here from a fixed table,
	// never copied from a log or a report, so a program that writes its own
	// files cannot put words in it.
	Text string `json:"text"`
	Fix  string `json:"fix,omitempty"`
	// Wait replaces the backoff for the next try.
	Wait time.Duration `json:"wait,omitempty"`
}

// Max is the longest the next try may ever be away for this kind of failure.
func (f *Failure) Max(down bool) time.Duration {
	if f == nil {
		return DownEvery
	}
	switch f.Kind {
	case KindUsage:
		return MaxUsageWait
	case KindSignIn, KindKey, KindCredit, KindCrashLoop:
		return SlowEvery
	}
	return DownEvery
}

// Classes a supervisor can report.
const (
	ClassUsage  = "usage"
	ClassCredit = "credit"
	ClassSignIn = "signin"
	ClassKey    = "key"
)

var (
	// The phrases are the ones the Claude Code CLI prints (checked against its
	// 2.1.35x binary) and agentctl's own start errors. Nothing looser: a word
	// like "unauthorized" appears in ordinary output.
	creditRe = regexp.MustCompile(`credit balance is too low`)
	// The CLI's own texts (from the claude binary, 2.1.35x), whole phrases.
	usageRe  = regexp.MustCompile(`you['\x{2019}]ve hit your (?:session |usage |monthly spend )?limit|usage limit reached|out of usage credits`)
	signinRe = regexp.MustCompile(`please run /login|failed to authenticate: oauth session expired and could not be refreshed|invalid api key`)
	// agentctl's own start errors (driver.go).
	keyRe     = regexp.MustCompile(`but no token is stored|but none is stored|choose which one agents use|no [a-z]+ key stored|need a stored [a-z]+ key|key is not available \(it is readable once`)
	wsKeyRe   = regexp.MustCompile(`no identity at|holds no age-secret-key|no identity matched`)
	resetAtRe = regexp.MustCompile(`\breset[s]?(?: at| around)?\s+(\d{1,2})(?::(\d{2}))?\s*(am|pm)?\b`)
	resetInRe = regexp.MustCompile(`\breset[s]? in\s+(?:about\s+)?\b(\d{1,3})\s*(hour|hr|minute|min)`)
)

// ClassOf names the class a text belongs to ("" for none) and, for a usage
// limit, how long to wait (0: the default). It is used on texts the supervisor
// or the host itself produced: a start error, the CLI's structured error.
func ClassOf(text string, now time.Time) (class string, wait time.Duration) {
	t := strings.ToLower(text)
	switch {
	case creditRe.MatchString(t):
		return ClassCredit, 0
	case usageRe.MatchString(t):
		return ClassUsage, usageWait(t, now)
	case keyRe.MatchString(t):
		return ClassKey, 0
	case signinRe.MatchString(t):
		return ClassSignIn, 0
	}
	return "", 0
}

// FailureFor is the failure for a class, with its fixed words. wait is only
// used for a usage limit and is bounded.
func FailureFor(class string, wait time.Duration) Failure {
	switch class {
	case ClassUsage:
		w := clampWait(wait)
		if wait <= 0 {
			w = UsageWaitDefault
		}
		return Failure{Kind: KindUsage, Wait: w,
			Text: "the AI provider's usage limit is reached; the next try waits for the reset (about " + roundWait(w) + ")",
			Fix:  "nothing to do: it is tried again after the reset. To try now run `agentctl agent start NAME`"}
	case ClassCredit:
		return Failure{Kind: KindCredit, Wait: SlowEvery,
			Text: "the AI provider says the account has no credit left",
			Fix:  "add credit at the provider; it is tried again every hour and at once on `agentctl agent start NAME`"}
	case ClassSignIn:
		return Failure{Kind: KindSignIn, Wait: SlowEvery,
			Text: "the AI provider refused the sign-in (the token or key is wrong or has expired)",
			Fix:  "store a new token or key (`agentctl claude token set` or `agentctl provider set PROVIDER`); it is tried again at once when one changes, every hour otherwise"}
	case ClassKey:
		return Failure{Kind: KindKey, Wait: SlowEvery,
			Text: "a provider key or token this agent needs is not stored, or the sign-in choice is not made",
			Fix:  "store it or choose: `agentctl claude token set`, `agentctl claude token use subscription|apikey`, `agentctl provider set PROVIDER`; it is tried again at once when one changes, every hour otherwise"}
	}
	return Failure{Kind: KindOther, Text: "the agent stopped or could not be started"}
}

// Classify is FailureFor(ClassOf(text)); text a retry may fix is KindOther.
func Classify(text string, now time.Time) Failure {
	if text != "" {
		if c, w := ClassOf(text, now); c != "" {
			return FailureFor(c, w)
		}
		if wsKeyRe.MatchString(strings.ToLower(text)) {
			return WorkspaceKeyFailure("")
		}
	}
	return FailureFor("", 0)
}

// WorkspaceKeyFailure is the failure when the workspace key cannot be read.
func WorkspaceKeyFailure(detail string) Failure {
	t := "the workspace key is not available on this machine, so the agent cannot be started again"
	if detail != "" {
		t += " (" + detail + ")"
	}
	return Failure{Kind: KindWorkspace, Wait: 5 * time.Minute, Text: t,
		Fix: "make the key available (mount the drive, or put it in a file the service can read), or run `agentctl agent start NAME` yourself; it is tried again every few minutes"}
}

// RuntimeFailure is the failure when the runtime cannot be asked.
func RuntimeFailure() Failure {
	return Failure{Kind: KindRuntime, Wait: DownEvery,
		Text: "the Docker daemon cannot be reached (it is down, or docker is not on the service's PATH), so the agent cannot be looked after",
		Fix:  "start Docker; it is looked at again every few minutes"}
}

func usageWait(t string, now time.Time) time.Duration {
	if m := resetInRe.FindStringSubmatch(t); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			return 0
		}
		d := time.Duration(n) * time.Hour
		if strings.HasPrefix(m[2], "min") {
			d = time.Duration(n) * time.Minute
		}
		return clampWait(d + time.Minute)
	}
	if m := resetAtRe.FindStringSubmatch(t); m != nil {
		h, err := strconv.Atoi(m[1])
		if err != nil {
			return 0
		}
		min := 0
		if m[2] != "" {
			if min, err = strconv.Atoi(m[2]); err != nil {
				return 0
			}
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
	return 0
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

// Report is what a supervisor writes about why a turn failed: a class from a
// fixed list and a bounded wait, signed with a key the host keeps. It is a
// hint that changes the wait and the words and nothing else, because the agent
// folder it travels in can be written by the agent's own tools.
type Report struct {
	Class string    `json:"class"`
	WaitS int       `json:"wait_s,omitempty"`
	At    time.Time `json:"at"`
	MAC   string    `json:"mac"`
}

func mac(key string, r Report) string {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte(r.Class + "|" + strconv.Itoa(r.WaitS) + "|" + r.At.UTC().Format(time.RFC3339Nano)))
	return hex.EncodeToString(h.Sum(nil))
}

// NewReport signs a report.
func NewReport(key, class string, wait time.Duration, at time.Time) Report {
	w := int(clampWait(wait) / time.Second)
	if wait <= 0 {
		w = 0
	}
	r := Report{Class: class, WaitS: w, At: at.UTC()}
	r.MAC = mac(key, r)
	return r
}

// Failure checks the report against key and returns its failure. ok is false
// for a missing key, a wrong signature or an unknown class.
func (r Report) Failure(key string) (Failure, bool) {
	if key == "" || !hmac.Equal([]byte(r.MAC), []byte(mac(key, r))) {
		return Failure{}, false
	}
	switch r.Class {
	case ClassUsage, ClassCredit, ClassSignIn, ClassKey:
		return FailureFor(r.Class, time.Duration(r.WaitS)*time.Second), true
	}
	return Failure{}, false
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
	Starts    []time.Time `json:"starts,omitempty"` // restarts of the last 24 hours, for the limit (History is shorter)
}

// clamp keeps Next, and the times a wrong clock may have written, within what
// the wall clock allows now: no try is ever further away than the longest wait
// of its kind, however the clock moved since it was armed.
func (s *State) clamp(now time.Time) {
	if lim := now.Add(s.Failure.Max(s.Down)); s.Next.After(lim) {
		s.Next = lim
	}
	if s.StartedAt.After(now) {
		s.StartedAt = now
	}
	if s.DeadAt.After(now) {
		s.DeadAt = now
	}
}

// Due says whether a try may be made now.
func (s *State) Due(now time.Time) bool {
	s.clamp(now)
	return !now.Before(s.Next)
}

// NextAt is when the next try is, never further away than its maximum.
func (s *State) NextAt(now time.Time) time.Time {
	s.clamp(now)
	return s.Next
}

func (s *State) add(r Record) {
	s.History = append(s.History, r)
	if n := len(s.History) - MaxHistory; n > 0 {
		s.History = s.History[n:]
	}
}

func (s *State) recent(now time.Time) []time.Time {
	var out []time.Time
	for _, t := range s.Starts {
		if now.Sub(t) < 24*time.Hour && !t.After(now.Add(time.Hour)) {
			out = append(out, t)
		}
	}
	return out
}

// Capped reports whether the agent has been restarted MaxPerDay times in the
// last 24 hours.
func (s *State) Capped(now time.Time) bool { return len(s.recent(now)) >= MaxPerDay }

// CheckCap applies the sliding limit: while it is reached the agent is held
// (a failure of kind crash-loop, tried again at the next hour); when the window
// has slid far enough the hold lifts by itself. It reports whether the agent
// is held and whether it has just become down.
func (s *State) CheckCap(now time.Time, reason string) (held, becameDown bool) {
	crash := s.Failure != nil && s.Failure.Kind == KindCrashLoop
	if !s.Capped(now) {
		if crash {
			s.Failure, s.Down, s.Tries, s.DownSince, s.Next = nil, false, 0, time.Time{}, now
		}
		return false, false
	}
	if crash {
		return true, false
	}
	f := Failure{Kind: KindCrashLoop, Wait: SlowEvery,
		Text: "it was restarted " + strconv.Itoa(MaxPerDay) + " times in 24 hours and keeps stopping; restarting is held so it cannot keep using AI usage",
		Fix:  "look at `agentctl agent logs NAME` and fix the cause; the hold lifts by itself as the window slides, and `agentctl agent start NAME` starts it now"}
	return true, s.arm(now, &f)
}

// NoteRunning records that the agent was seen running at now. After
// HealthyAfter of that the failures are forgotten. It returns true when that
// ends a down state (so the caller can say it recovered).
func (s *State) NoteRunning(now time.Time) (recovered bool) {
	s.clamp(now)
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
// a plain crash). It reports whether the agent has just become down.
func (s *State) NoteDead(now time.Time, reason string, f *Failure) (becameDown bool) {
	if s.Dead {
		return false
	}
	s.clamp(now)
	s.Dead, s.DeadAt = true, now
	if s.Restarted && !s.StartedAt.IsZero() && now.Sub(s.StartedAt) < HealthyAfter {
		s.Tries++
		s.add(Record{At: now, Reason: reason, OK: false, Error: "it stopped again " + now.Sub(s.StartedAt).Round(time.Second).String() + " after the restart"})
	} else {
		s.Tries = 0
	}
	if f == nil {
		d := FailureFor("", 0)
		f = &d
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
	if m := f.Max(true); w > m {
		w = m
	}
	s.Next = now.Add(w)
	was := s.Down
	if s.Tries >= DownAfter || f.Kind != KindOther {
		s.Down = true
		if !was {
			s.DownSince = now
		}
	}
	return s.Down && !was
}

// Retrigger makes the next try due at once: what a start uses has changed (a
// credential, the sign-in choice, the agent's settings). The limit is cleared
// too, since the owner has acted.
func (s *State) Retrigger(now time.Time) {
	s.Next = now
	s.Starts = nil
	if s.Failure != nil && s.Failure.Kind == KindCrashLoop {
		s.Failure, s.Down, s.Tries, s.DownSince = nil, false, 0, time.Time{}
	}
}

// NoteStarted records a start by the restarter that went through.
func (s *State) NoteStarted(now time.Time, reason string) {
	after := ""
	if s.Dead && !s.DeadAt.IsZero() && !s.DeadAt.After(now) {
		after = now.Sub(s.DeadAt).Round(time.Second).String()
	}
	s.add(Record{At: now, Reason: reason, OK: true, After: after})
	s.Starts = append(s.recent(now), now)
	s.Dead, s.StartedAt, s.Restarted, s.Next = false, now, true, time.Time{}
}

// NoteManualStart is a start by the owner: every failure is forgotten.
func (s *State) NoteManualStart(now time.Time) {
	*s = State{History: s.History, StartedAt: now}
}
