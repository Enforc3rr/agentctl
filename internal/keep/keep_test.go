package keep

import (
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
	s.NoteDead(t0.Add(40*time.Second), ReasonCrash, nil) // died 30 s after the restart
	if s.Tries != 1 {
		t.Fatalf("tries %d", s.Tries)
	}
	s.NoteStarted(t0.Add(2*time.Minute), ReasonCrash)
	s.NoteRunning(t0.Add(2*time.Minute + HealthyAfter))
	if s.Tries != 0 || s.Down {
		t.Fatalf("not reset: %+v", s)
	}
	// a death long after a healthy start is a fresh crash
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

func TestDailyCap(t *testing.T) {
	var s State
	for i := 0; i < MaxPerDay; i++ {
		s.NoteStarted(t0.Add(time.Duration(i)*time.Minute), ReasonCrash)
	}
	if !s.Capped(t0.Add(time.Hour)) {
		t.Fatal("not capped")
	}
	if s.Capped(t0.Add(25 * time.Hour)) {
		t.Fatal("cap should expire")
	}
}

func TestNoRetryIsNeverDue(t *testing.T) {
	var s State
	f := Classify("Invalid API key", t0)
	if f.Kind != KindSignIn || !f.NoRetry {
		t.Fatalf("%+v", f)
	}
	s.NoteStartFailed(t0, ReasonCrash, f)
	if s.Due(t0.Add(100 * time.Hour)) {
		t.Fatal("a sign-in failure was retried")
	}
	if !s.Down {
		t.Fatal("should be down at once")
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
		{"Claude AI usage limit reached|1766412000", KindUsage},
		{"You've hit your limit · resets 3pm", KindUsage},
		{"no Claude token is stored yet: run `agentctl claude token set`", KindKey},
		{"Not logged in · Please run /login", KindSignIn},
		{"API Error: 401 Unauthorized", KindSignIn},
		{"no identity at /x/identity.txt: run agentctl init", KindWorkspace},
		{"Claude Code agents in Docker are set to sign in with your Claude subscription, but no token is stored: run `agentctl claude token set`, or switch to your API key with `agentctl claude token use apikey`", KindKey},
		{"both a Claude subscription token and an Anthropic API key are stored: choose which one agents use with `agentctl claude token use subscription`", KindKey},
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
	// 10:00 now; "resets 3pm" is 5 h and a minute away
	if w := Classify("usage limit reached, resets 3pm", t0).Wait; w != 5*time.Hour+time.Minute {
		t.Fatalf("%v", w)
	}
	// "resets 9am" is tomorrow
	if w := Classify("usage limit reached, resets 9am", t0).Wait; w != 6*time.Hour {
		t.Fatalf("clamped to 6h, got %v", w)
	}
	if w := Classify("usage limit reached, resets in 30 minutes", t0).Wait; w != 31*time.Minute {
		t.Fatalf("%v", w)
	}
	if w := Classify("usage limit reached, resets in 9000 hours", t0).Wait; w != MaxUsageWait {
		t.Fatalf("a log line must not block restarts for years: %v", w)
	}
	if w := Classify("usage limit reached", t0).Wait; w != UsageWaitDefault {
		t.Fatalf("%v", w)
	}
}

func TestUsageLimitWaitsForReset(t *testing.T) {
	var s State
	f := Classify("usage limit reached, resets in 2 hours", t0)
	s.NoteDead(t0, ReasonCrash, &f)
	if s.Due(t0.Add(time.Hour)) || !s.Due(t0.Add(2*time.Hour+time.Minute)) {
		t.Fatalf("next %v", s.Next)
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
