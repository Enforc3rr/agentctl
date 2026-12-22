package keep

import (
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

func TestBackoffThenDownThenSlow(t *testing.T) {
	var s State
	now := t0
	f := Failure{Kind: KindOther, Text: "x"}
	want := []time.Duration{time.Minute, 5 * time.Minute, DownEvery, DownEvery}
	downs := 0
	s.NoteDead(now, ReasonCrash, nil)
	if got := s.Next.Sub(now); got != 10*time.Second {
		t.Fatalf("first wait %v", got)
	}
	for i, w := range want {
		now = s.Next
		if !s.Due(now) {
			t.Fatal("not due")
		}
		if s.NoteStartFailed(now, ReasonCrash, f) {
			downs++
		}
		if got := s.Next.Sub(now); got != w {
			t.Fatalf("try %d: wait %v, want %v", i+1, got, w)
		}
	}
	if downs != 1 || !s.Down {
		t.Fatalf("down once at the third failure: downs=%d down=%v", downs, s.Down)
	}
}

func TestQuickDeathCountsAndHealthyResets(t *testing.T) {
	var s State
	s.NoteDead(t0, ReasonCrash, nil)
	s.NoteStarted(t0.Add(10*time.Second), ReasonCrash)
	s.NoteDead(t0.Add(40*time.Second), ReasonCrash, nil)
	if s.Tries != 1 {
		t.Fatalf("tries %d", s.Tries)
	}
	s.NoteStarted(t0.Add(2*time.Minute), ReasonCrash)
	s.NoteRunning(t0.Add(2*time.Minute + HealthyAfter))
	if s.Tries != 0 || s.Down {
		t.Fatalf("not reset: %+v", s)
	}
	s.NoteDead(t0.Add(time.Hour), ReasonCrash, nil)
	if s.Tries != 0 || s.Next.Sub(t0.Add(time.Hour)) != 10*time.Second {
		t.Fatalf("%+v", s)
	}
}

func TestNoteDeadIsIdempotent(t *testing.T) {
	var s State
	s.NoteDead(t0, ReasonCrash, nil)
	n := s.Next
	s.NoteDead(t0.Add(time.Hour), ReasonCrash, nil)
	if !s.Next.Equal(n) {
		t.Fatal("moved")
	}
}

func TestRecoveryReported(t *testing.T) {
	var s State
	for i := 0; i < 3; i++ {
		s.NoteStartFailed(t0, ReasonCrash, Failure{Kind: KindOther})
	}
	if !s.Down {
		t.Fatal("down")
	}
	s.NoteStarted(t0.Add(time.Hour), ReasonCrash)
	if s.NoteRunning(t0.Add(time.Hour + time.Minute)) {
		t.Fatal("too early")
	}
	if !s.NoteRunning(t0.Add(time.Hour + HealthyAfter)) {
		t.Fatal("recovered not reported")
	}
}

// the limit is a sliding window and lifts by itself
func TestDailyLimitSlides(t *testing.T) {
	var s State
	for i := 0; i < MaxPerDay; i++ {
		s.NoteStarted(t0.Add(time.Duration(i)*time.Minute), ReasonCrash)
	}
	now := t0.Add(time.Hour)
	held, down := s.CheckCap(now, ReasonCrash)
	if !held || !down || s.Failure.Kind != KindCrashLoop {
		t.Fatalf("held=%v down=%v %+v", held, down, s.Failure)
	}
	if s.Next.Sub(now) > SlowEvery {
		t.Fatalf("an hourly look at most: %v", s.Next.Sub(now))
	}
	if held, down := s.CheckCap(now.Add(time.Minute), ReasonCrash); !held || down {
		t.Fatal("still held, and not down a second time")
	}
	later := t0.Add(25 * time.Hour)
	if held, _ := s.CheckCap(later, ReasonCrash); held || s.Down || s.Failure != nil || !s.Due(later) {
		t.Fatalf("the hold must lift by itself: %+v", s)
	}
}

func TestNoClassEndsRetries(t *testing.T) {
	for _, text := range []string{
		"Please run /login", "You've hit your limit, resets in 2 hours", "Credit balance is too low",
		"Claude Code agents in Docker are set to sign in with your Claude subscription, but no token is stored: run `agentctl claude token set`",
	} {
		var s State
		f := Classify(text, t0)
		if f.Kind == KindOther {
			t.Fatalf("%q not recognised", text)
		}
		s.NoteStartFailed(t0, ReasonCrash, f)
		if !s.Down {
			t.Fatalf("%q: should be down", text)
		}
		if lim := t0.Add(f.Max(true)); !s.Due(lim) {
			t.Fatalf("%q: not due after its class maximum %v", text, f.Max(true))
		}
		if !s.Due(t0.Add(7 * time.Hour)) {
			t.Fatalf("%q: not due after 7 h", text)
		}
	}
}

func TestRetriggerAndManualStart(t *testing.T) {
	var s State
	s.NoteStartFailed(t0, ReasonCrash, Classify("Invalid API key", t0))
	if s.Due(t0.Add(time.Minute)) {
		t.Fatal("hourly")
	}
	s.Retrigger(t0.Add(time.Minute))
	if !s.Due(t0.Add(time.Minute)) {
		t.Fatal("a changed credential must try at once")
	}
	s.NoteManualStart(t0)
	if s.Failure != nil || s.Down || !s.Due(t0) {
		t.Fatal("manual start must forget")
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		in   string
		kind string
	}{
				{"You've hit your limit · resets 3pm", KindUsage},
		{"You've hit your monthly spend limit", KindUsage},
		{"Credit balance is too low", KindCredit},
		{"You've hit your session limit", KindUsage},
		{"YOU\u2019VE HIT YOUR USAGE LIMIT", KindUsage},
		{"Usage limit reached", KindUsage},
		{"You're out of usage credits", KindUsage},
		{"Please run /login", KindSignIn},
		{"Credit balance is too low to access the Anthropic API", KindCredit},
		{"no anthropic key stored: run `agentctl provider set anthropic`", KindKey},
		// phrases written from memory are not the CLI's: not matched
		{"Claude AI usage limit exceeded", KindOther},
		{"You've hit your weekly limit", KindOther},
		{"insufficient_quota", KindOther},
		{"invalid x-api-key", KindOther},
		{"Failed to authenticate", KindOther},
		{"OAuth session expired", KindOther},
		{"Not logged in · Please run /login", KindSignIn},
		{"Failed to authenticate: OAuth session expired and could not be refreshed", KindSignIn},
		{"Invalid API key", KindSignIn},
		{"Claude Code agents in Docker are set to sign in with your Claude subscription, but no token is stored: run `agentctl claude token set`, or switch to your API key with `agentctl claude token use apikey`", KindKey},
		{"both a Claude subscription token and an Anthropic API key are stored: choose which one agents use with `agentctl claude token use subscription`", KindKey},
		{"no identity at /x/identity.txt: run agentctl init", KindWorkspace},
		// ordinary words must never classify
		{"handled an unauthorized response from the wiki, retrying", KindOther},
		{"GET /login 401 in 3ms", KindOther},
		{"exit status 1", KindOther},
		{"docker: Cannot connect to the Docker daemon", KindOther},
	}
	for _, c := range cases {
		if got := Classify(c.in, t0); got.Kind != c.kind {
			t.Errorf("%q: %s, want %s", c.in, got.Kind, c.kind)
		}
	}
}

func TestUsageWait(t *testing.T) {
	w := func(s string) time.Duration { return Classify(s, t0).Wait }
	if got := w("usage limit reached, resets 3pm"); got != 5*time.Hour+time.Minute {
		t.Fatalf("%v", got)
	}
	if got := w("usage limit reached, resets 9am"); got != MaxUsageWait {
		t.Fatalf("clamped to 6h, got %v", got)
	}
	if got := w("usage limit reached, resets in 30 minutes"); got != 31*time.Minute {
		t.Fatalf("%v", got)
	}
	for _, s := range []string{"usage limit reached, resets in 99999999999999999999 hours", "usage limit reached resets in 9223372036854775807 hours", "usage limit reached resets in 999 hours"} {
		if got := w(s); got < 5*time.Minute || got > MaxUsageWait {
			t.Fatalf("%q: %v", s, got)
		}
	}
	if got := w("usage limit reached"); got != UsageWaitDefault {
		t.Fatalf("%v", got)
	}
}

func TestClockWrongWhenArmed(t *testing.T) {
	var s State
	far := t0.Add(5 * 365 * 24 * time.Hour)
	s.NoteDead(far, ReasonCrash, nil) // the clock was five years ahead
	if s.Due(t0) {
		t.Fatal("due at once?")
	}
	if !s.Due(t0.Add(DownEvery)) {
		t.Fatalf("a try must never be further away than its maximum: next %v", s.Next)
	}
	var u State
	u.NoteStartFailed(far, ReasonCrash, Classify("usage limit reached", far))
	if got := u.NextAt(t0).Sub(t0); got > MaxUsageWait {
		t.Fatalf("%v", got)
	}
}

func TestReportIsSigned(t *testing.T) {
	r := NewReport("k1", ClassUsage, 2*time.Hour, t0)
	if f, ok := r.Failure("k1"); !ok || f.Kind != KindUsage || f.Wait != 2*time.Hour {
		t.Fatalf("%+v %v", f, ok)
	}
	if _, ok := r.Failure("other"); ok {
		t.Fatal("accepted with another key")
	}
	if _, ok := r.Failure(""); ok {
		t.Fatal("accepted without a key")
	}
	forged := r
	forged.Class, forged.WaitS = ClassCredit, 99999
	if _, ok := forged.Failure("k1"); ok {
		t.Fatal("accepted a changed report")
	}
	huge := NewReport("k1", ClassUsage, 9999*time.Hour, t0)
	if f, _ := huge.Failure("k1"); f.Wait != MaxUsageWait {
		t.Fatalf("%v", f.Wait)
	}
	words := FailureFor(ClassSignIn, 0).Text
	if strings.Contains(words, "k1") {
		t.Fatal(words)
	}
}

func TestHistoryIsBounded(t *testing.T) {
	var s State
	for i := 0; i < 50; i++ {
		s.NoteStarted(t0.Add(time.Duration(i)*time.Hour), ReasonCrash)
	}
	if len(s.Starts) > 25 {
		t.Fatal(len(s.Starts))
	}
	if len(s.History) != MaxHistory {
		t.Fatal(len(s.History))
	}
}
