package control

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStreamMemoryOnlyAndWakes(t *testing.T) {
	e := newChatEnv(t)
	got := make(chan Response, 1)
	go func() {
		r, _ := e.operator(Request{Type: "chat.history", Agent: "alpha", Live: true, Wait: "10s"})
		got <- r
	}()
	for i := 0; i < 500 && !e.chat.hasWaiter("ag_a"); i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := e.agent(e.tokA, Request{Type: "chat.delta", Stream: "s1", Text: "Hel"}); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-got:
		if r.Stream == nil || r.Stream.Text != "Hel" || r.Stream.ID != "s1" || len(*r.Messages) != 0 {
			t.Fatalf("live poll = %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("live poll not woken by a delta")
	}
	// a poll that is not live ignores deltas and sees no stream
	r, err := e.operator(Request{Type: "chat.history", Agent: "alpha", Wait: "100ms"})
	if err != nil || r.Stream != nil {
		t.Fatalf("plain poll = %+v %v", r, err)
	}
	_, _ = e.agent(e.tokA, Request{Type: "chat.delta", Stream: "s1", Text: "lo"})
	// a live poll that has seen seq 1 returns at once with the new state
	r, _ = e.operator(Request{Type: "chat.history", Agent: "alpha", Live: true, Stream: "s1", Seq: 1, Wait: "5s"})
	if r.Stream == nil || r.Stream.Text != "Hello" || r.Stream.Seq != 2 {
		t.Fatalf("second = %+v", r.Stream)
	}
	// nothing is on disk
	if ents, _ := os.ReadDir(e.chat.Dir); len(ents) != 0 {
		t.Fatalf("stream touched the disk: %v", ents)
	}
	// the final message ends the stream and is stored as usual
	if _, err := e.agent(e.tokA, Request{Type: "send", Stream: "s1", Text: "Hello there"}); err != nil {
		t.Fatal(err)
	}
	r, _ = e.operator(Request{Type: "chat.history", Agent: "alpha", Live: true, Stream: "s1", Seq: 2, Wait: "5s"})
	if r.Stream != nil || len(*r.Messages) != 1 || (*r.Messages)[0].Text != "Hello there" {
		t.Fatalf("after final = %+v", r)
	}
	b, _ := os.ReadFile(filepath.Join(e.chat.Dir, "ag_a.jsonl"))
	if strings.Count(string(b), "\n") != 1 || strings.Contains(string(b), "Hel\"") {
		t.Fatalf("jsonl = %q", b)
	}
	// a late delta of the finished stream is ignored; a new id starts a new one
	_, _ = e.agent(e.tokA, Request{Type: "chat.delta", Stream: "s1", Text: "late"})
	if e.chat.Stream("ag_a") != nil {
		t.Fatal("late delta revived a finished stream")
	}
	_, _ = e.agent(e.tokA, Request{Type: "chat.delta", Stream: "s2", Text: "next"})
	if s := e.chat.Stream("ag_a"); s == nil || s.Text != "next" {
		t.Fatalf("s2 = %+v", s)
	}
	// operator tokens cannot send deltas, bad ids are refused
	if _, err := e.operator(Request{Type: "chat.delta", Stream: "x", Text: "a"}); err == nil {
		t.Fatal("operator sent a delta")
	}
	if _, err := e.agent(e.tokA, Request{Type: "chat.delta", Stream: "bad id!", Text: "a"}); err == nil {
		t.Fatal("bad stream id accepted")
	}
}

func TestStreamBoundsAndExpiry(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	c := &Chat{Dir: filepath.Join(shortDir(t), "chat"), Now: func() time.Time { return now }}
	chunk := strings.Repeat("a", 5000)
	for i := 0; i < 10; i++ {
		if err := c.Delta("ag_a", "s", chunk, false); err != nil {
			t.Fatal(err)
		}
	}
	if s := c.Stream("ag_a"); len(s.Text) != MaxText {
		t.Fatalf("stream grew to %d, want the cap %d", len(s.Text), MaxText)
	}
	// reset starts over; a multi-byte rune is never cut in half
	_ = c.Delta("ag_a", "s", strings.Repeat("é", MaxText), true)
	if s := c.Stream("ag_a"); len(s.Text) > MaxText || !strings.HasSuffix(s.Text, "é") {
		t.Fatalf("rune cut: %d bytes", len(s.Text))
	}
	// control characters go, spaces at the edges stay
	_ = c.Delta("ag_a", "s", " \x1b[0m x ", true)
	if s := c.Stream("ag_a"); s.Text != " [0m x " {
		t.Fatalf("text = %q", s.Text)
	}
	// expiry: 2 minutes without an update drops it, an update keeps it
	now = now.Add(StreamTTL - time.Second)
	if c.Stream("ag_a") == nil {
		t.Fatal("dropped too early")
	}
	_ = c.Delta("ag_a", "s", "!", false)
	now = now.Add(StreamTTL - time.Second)
	if c.Stream("ag_a") == nil {
		t.Fatal("an update did not extend the stream")
	}
	now = now.Add(2 * time.Second)
	if c.Stream("ag_a") != nil {
		t.Fatal("not dropped after the TTL")
	}
	// expired streams of idle agents are swept by other agents' deltas
	_ = c.Delta("ag_b", "s", "x", false)
	now = now.Add(StreamTTL + time.Second)
	_ = c.Delta("ag_c", "s", "y", false)
	c.mu.Lock()
	n := len(c.streams)
	c.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d streams held, want 1", n)
	}
	// deleting the agent drops its stream
	_ = c.Remove("ag_c")
	if c.Stream("ag_c") != nil {
		t.Fatal("stream survived Remove")
	}
}

func TestStreamLivePollTimeoutKeepsStream(t *testing.T) {
	e := newChatEnv(t)
	_ = e.chat.Delta("ag_a", "s", "abc", false)
	s := e.chat.Stream("ag_a")
	r, err := e.operator(Request{Type: "chat.history", Agent: "alpha", Live: true, Stream: s.ID, Seq: s.Seq, Wait: "100ms"})
	if err != nil || r.Stream == nil || r.Stream.Text != "abc" {
		t.Fatalf("timeout poll lost the stream: %+v %v", r, err)
	}
}

// Deltas are short requests: they take no poll slot, so streaming cannot use
// up the agents' 12 slots or the operator's 4.
func TestStreamDoesNotUsePollSlots(t *testing.T) {
	e := newChatEnv(t)
	for i := 0; i < 30; i++ {
		if _, err := e.agent(e.tokA, Request{Type: "chat.delta", Stream: "s", Text: "x", Wait: "30s"}); err != nil {
			t.Fatal(err)
		}
	}
	if r, err := e.operator(Request{Type: "chat.history", Agent: "alpha", Live: true, Wait: "50ms", Stream: "", Seq: 0}); err != nil || r.Stream == nil || len(r.Stream.Text) != 30 {
		t.Fatalf("%+v %v", r, err)
	}
}
