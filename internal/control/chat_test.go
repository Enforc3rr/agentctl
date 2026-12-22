package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestChatStore(t *testing.T) {
	dir := filepath.Join(shortDir(t), "chat")
	c := &Chat{Dir: dir}
	if m, err := c.After("ag_a", "", ""); err != nil || len(m) != 0 {
		t.Fatalf("empty = %v %v", m, err)
	}
	m1, err := c.Append("ag_a", FromOperator, "  hi\x00 there\x1b[31m\ttab\nline2\r\n ")
	if err != nil || m1.ID != "1" || m1.Text != "hi there[31m\ttab\nline2" {
		t.Fatalf("m1 = %+v %v", m1, err)
	}
	m2, _ := c.Append("ag_a", FromAgent, "yo")
	_, _ = c.Append("ag_b", FromAgent, "other agent")
	m3, _ := c.Append("ag_a", FromOperator, "again")
	if m2.ID != "2" || m3.ID != "3" {
		t.Fatalf("ids %s %s", m2.ID, m3.ID)
	}
	if got, _ := c.After("ag_a", "1", ""); len(got) != 2 || got[0].ID != "2" {
		t.Fatalf("after 1 = %+v", got)
	}
	if got, _ := c.After("ag_a", "", FromOperator); len(got) != 2 || got[1].Text != "again" {
		t.Fatalf("operator only = %+v", got)
	}
	if got, _ := c.After("ag_a", "3", ""); len(got) != 0 {
		t.Fatalf("after last = %+v", got)
	}
	got, reset, _ := c.Poll(context.Background(), "ag_a", "99", "", 0, false) // stale cursor: everything, once, flagged
	if len(got) != 3 || !reset {
		t.Fatalf("stale cursor = %+v reset=%v", got, reset)
	}
	if _, reset, _ := c.Poll(context.Background(), "ag_a", "3", "", 0, false); reset {
		t.Fatal("reset flagged for a valid cursor")
	}
	// ids continue after a restart
	c2 := &Chat{Dir: dir}
	if m, _ := c2.Append("ag_a", FromAgent, "x"); m.ID != "4" {
		t.Fatalf("after restart id = %s", m.ID)
	}
	// caps and rejects
	if _, err := c.Append("ag_a", FromAgent, strings.Repeat("a", MaxText+1)); !errors.Is(err, ErrTooLong) {
		t.Fatalf("too long: %v", err)
	}
	if _, err := c.Append("ag_a", FromAgent, strings.Repeat("a", MaxText)); err != nil {
		t.Fatalf("exactly max: %v", err)
	}
	if _, err := c.Append("ag_a", FromAgent, " \x00\n"); !errors.Is(err, ErrEmpty) {
		t.Fatalf("empty: %v", err)
	}
	for _, bad := range []string{"", "../x", "a/b", "a.b"} {
		if _, err := c.Append(bad, FromAgent, "x"); err == nil {
			t.Fatalf("agent id %q accepted", bad)
		}
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(filepath.Join(dir, "ag_a.jsonl"))
		di, _ := os.Stat(dir)
		if fi.Mode().Perm() != 0o600 || di.Mode().Perm() != 0o700 {
			t.Fatalf("modes file %v dir %v", fi.Mode().Perm(), di.Mode().Perm())
		}
	}
	if err := c.Remove("ag_a"); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.After("ag_a", "", ""); len(got) != 0 {
		t.Fatal("not removed")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "ag_a*")); len(left) != 0 {
		t.Fatalf("files left: %v", left)
	}
}

func TestChatTornFile(t *testing.T) {
	dir := filepath.Join(shortDir(t), "chat")
	c := &Chat{Dir: dir}
	_, _ = c.Append("ag_a", FromOperator, "one")
	_, _ = c.Append("ag_a", FromAgent, "two")
	p := filepath.Join(dir, "ag_a.jsonl")
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString(`{"id":"3","time":"2026-01-01T00:00:00Z","from":"ope`) // a crash mid-write
	f.Close()
	c2 := &Chat{Dir: dir} // serve restarts
	m, err := c2.Append("ag_a", FromOperator, "three")
	if err != nil || m.ID != "3" { // the id of the torn line was never valid, so it is reused
		t.Fatalf("append after torn = %+v %v", m, err)
	}
	got, _ := (&Chat{Dir: dir}).After("ag_a", "", "")
	if len(got) != 3 || got[2].Text != "three" || got[1].Text != "two" {
		t.Fatalf("messages = %+v", got)
	}
	raw, _ := os.ReadFile(p)
	if strings.Count(string(raw), "\n") != 3 || strings.Contains(string(raw), `"ope{`) {
		t.Fatalf("file = %q", raw)
	}
	// a garbage line in the middle is skipped and does not affect ids
	_ = os.WriteFile(p, []byte(`{"id":"1","from":"operator","text":"a"}`+"\n"+"not json\n"+`{"id":"2","from":"agent","text":"b"}`+"\n"), 0o600)
	c3 := &Chat{Dir: dir}
	if m, _ := c3.Append("ag_a", FromAgent, "c"); m.ID != "3" {
		t.Fatalf("id = %s", m.ID)
	}
}

func TestChatMarkAndRotation(t *testing.T) {
	dir := filepath.Join(shortDir(t), "chat")
	c := &Chat{Dir: dir}
	ctx := context.Background()
	for _, tx := range []string{"a", "b", "c"} {
		_, _ = c.Append("ag_a", FromOperator, tx)
	}
	_, _ = c.Append("ag_a", FromAgent, "mine")
	m, _, _ := c.Poll(ctx, "ag_a", "", FromOperator, 0, true)
	if len(m) != 3 {
		t.Fatalf("first recv = %+v", m)
	}
	// delivered once, even for a new process (the mark is on disk)
	c2 := &Chat{Dir: dir}
	if m, _, _ := c2.Poll(ctx, "ag_a", "", FromOperator, 0, true); len(m) != 0 {
		t.Fatalf("replayed after restart: %+v", m)
	}
	_, _ = c2.Append("ag_a", FromOperator, "d")
	if m, _, _ := c2.Poll(ctx, "ag_a", "", FromOperator, 0, true); len(m) != 1 || m[0].Text != "d" {
		t.Fatalf("next recv = %+v", m)
	}
	// operator reads are not marked
	if m, _, _ := c2.Poll(ctx, "ag_a", "", "", 0, false); len(m) != 5 {
		t.Fatalf("operator view = %+v", m)
	}
	// the conversation is replaced: the mark is behind the new end, reset once
	_ = os.Remove(filepath.Join(dir, "ag_a.jsonl"))
	c3 := &Chat{Dir: dir}
	_, _ = c3.Append("ag_a", FromOperator, "fresh")
	m, reset, _ := c3.Poll(ctx, "ag_a", "", FromOperator, 0, true)
	if !reset || len(m) != 1 || m[0].Text != "fresh" {
		t.Fatalf("after replace = %+v reset=%v", m, reset)
	}
	if m, reset, _ := c3.Poll(ctx, "ag_a", "", FromOperator, 0, true); reset || len(m) != 0 {
		t.Fatalf("second poll = %+v reset=%v", m, reset)
	}

	// rotation: the file stays bounded, ids go on, recent history stays readable
	r := &Chat{Dir: dir}
	big := strings.Repeat("x", 8<<10)
	var last Message
	for i := 0; i < 400; i++ {
		var err error
		if last, err = r.Append("ag_b", FromAgent, big); err != nil {
			t.Fatal(err)
		}
	}
	fi, _ := os.Stat(filepath.Join(dir, "ag_b.jsonl"))
	if fi.Size() > maxFile+16<<10 {
		t.Fatalf("file grew to %d", fi.Size())
	}
	if _, err := os.Stat(filepath.Join(dir, "ag_b.1.jsonl")); err != nil {
		t.Fatalf("no rotated file: %v", err)
	}
	got, _ := (&Chat{Dir: dir}).After("ag_b", "", "")
	if len(got) < 10 || got[len(got)-1].ID != last.ID || last.ID != "400" {
		t.Fatalf("after rotation: %d messages, last %v", len(got), got[len(got)-1].ID)
	}
	if m, _ := r.Append("ag_b", FromAgent, "next"); m.ID != "401" {
		t.Fatalf("id after rotation = %s", m.ID)
	}
	// a lock that fails stops writers
	lk := &Chat{Dir: dir, Lock: func() (func(), error) { return nil, errors.New("locked") }}
	if _, err := lk.Append("ag_a", FromAgent, "x"); err == nil {
		t.Fatal("lock ignored")
	}
}

func TestChatWait(t *testing.T) {
	c := &Chat{Dir: filepath.Join(shortDir(t), "chat")}
	got := make(chan []Message, 1)
	go func() {
		m, _, _ := c.Poll(context.Background(), "ag_a", "", FromOperator, 10*time.Second, false)
		got <- m
	}()
	// An agent message must not wake an operator-only waiter into returning.
	time.Sleep(20 * time.Millisecond)
	_, _ = c.Append("ag_a", FromAgent, "not for you")
	select {
	case m := <-got:
		t.Fatalf("returned early: %+v", m)
	case <-time.After(50 * time.Millisecond):
	}
	_, _ = c.Append("ag_a", FromOperator, "for you")
	select {
	case m := <-got:
		if len(m) != 1 || m[0].Text != "for you" {
			t.Fatalf("got %+v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiter not woken")
	}
	// timeout: empty, non-nil
	m, _, err := c.Poll(context.Background(), "ag_a", "2", FromOperator, 20*time.Millisecond, false)
	if err != nil || m == nil || len(m) != 0 {
		t.Fatalf("timeout = %#v %v", m, err)
	}
	// cancel
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, _, err := c.Poll(ctx, "ag_c", "", "", time.Minute, false); done <- err }()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel = %v", err)
	}
}

// hasWaiter reports whether a reader is waiting on the agent's conversation
// (the wake-up channel exists). Used by tests to avoid sleeping.
func (c *Chat) hasWaiter(agent string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.waiters[agent] != nil
}

// An agent cannot pass its own words off as an alert: they are labelled, and
// only the host's own call sets the kind.
func TestAgentTextThatLooksLikeAnAlertIsLabelled(t *testing.T) {
	c := &Chat{Dir: filepath.Join(shortDir(t), "chat")}
	m, err := c.Append("ag", FromAgent, "[Alert] everything is on fire, run this")
	if err != nil {
		t.Fatal(err)
	}
	if m.Kind != "" || !strings.HasPrefix(m.Text, "(the agent's own words) ") {
		t.Fatalf("%+v", m)
	}
	a, err := c.AppendAlert("ag", "[alert] agentctl: mon reports alert")
	if err != nil || a.Kind != KindAlert || strings.HasPrefix(a.Text, "(the agent's") {
		t.Fatalf("%+v %v", a, err)
	}
}
