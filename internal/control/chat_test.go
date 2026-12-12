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
	if got, _ := c.After("ag_a", "99", ""); len(got) != 3 { // stale cursor: replay
		t.Fatalf("stale cursor = %+v", got)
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
	// a torn last line is skipped
	f, _ := os.OpenFile(filepath.Join(dir, "ag_a.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString(`{"id":"99","te`)
	f.Close()
	if got, _ := c.After("ag_a", "", ""); got[len(got)-1].ID == "99" {
		t.Fatal("torn line returned")
	}
	if err := c.Remove("ag_a"); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.After("ag_a", "", ""); len(got) != 0 {
		t.Fatal("not removed")
	}
}

func TestChatWait(t *testing.T) {
	c := &Chat{Dir: filepath.Join(shortDir(t), "chat")}
	got := make(chan []Message, 1)
	go func() {
		m, _ := c.Wait(context.Background(), "ag_a", "", FromOperator, 10*time.Second)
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
	m, err := c.Wait(context.Background(), "ag_a", "2", FromOperator, 20*time.Millisecond)
	if err != nil || m == nil || len(m) != 0 {
		t.Fatalf("timeout = %#v %v", m, err)
	}
	// cancel
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := c.Wait(ctx, "ag_c", "", "", time.Minute); done <- err }()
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
