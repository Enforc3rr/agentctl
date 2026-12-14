package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// shortDir returns a short temp dir: macOS limits socket paths to ~104 bytes.
func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func TestTokens(t *testing.T) {
	dir := shortDir(t)
	ts := &Tokens{Path: filepath.Join(dir, "t.json")}
	a, _ := NewToken()
	b, _ := NewToken()
	if len(a) != 64 || a == b {
		t.Fatalf("tokens %q %q", a, b)
	}
	if err := ts.Set("ag_a", a); err != nil {
		t.Fatal(err)
	}
	if err := ts.Set("ag_b", b); err != nil {
		t.Fatal(err)
	}
	if id, ok := ts.Verify(a); !ok || id != "ag_a" {
		t.Fatalf("verify a = %q %v", id, ok)
	}
	if id, ok := ts.Verify(b); !ok || id != "ag_b" {
		t.Fatalf("verify b = %q %v", id, ok)
	}
	for _, bad := range []string{"", "nope", a + "x", strings.ToUpper(a)} {
		if _, ok := ts.Verify(bad); ok {
			t.Fatalf("accepted %q", bad)
		}
	}
	raw, _ := os.ReadFile(ts.Path)
	if strings.Contains(string(raw), a) || !strings.Contains(string(raw), HashToken(a)) {
		t.Fatal("token stored in the clear, or hash missing")
	}
	// rotation invalidates the old token
	c, _ := NewToken()
	_ = ts.Set("ag_a", c)
	if _, ok := ts.Verify(a); ok {
		t.Fatal("old token still valid after rotation")
	}
	_ = ts.Remove("ag_a")
	if _, ok := ts.Verify(c); ok {
		t.Fatal("revoked token still valid")
	}
}

func TestURLRoundTrip(t *testing.T) {
	sock := filepath.Join(shortDir(t), "control.sock")
	got, err := SocketFromURL(URL(sock))
	if err != nil || got != sock {
		t.Fatalf("round trip = %q, %v", got, err)
	}
	for _, bad := range []string{"", "http://x/y", "tcp://h:1", "unix://host/p"} {
		if _, err := SocketFromURL(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if err := CheckSocketPath("/" + strings.Repeat("a", 200)); err == nil {
		t.Error("long socket path accepted")
	}
}

func TestStoreAndSilent(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	s := &Store{Path: filepath.Join(shortDir(t), "hb.json"), Now: func() time.Time { return now }}
	if m, err := s.All(); err != nil || len(m) != 0 {
		t.Fatalf("empty = %v %v", m, err)
	}
	first, err := s.Record("ag_a", "working", "t1")
	if err != nil || !first {
		t.Fatalf("first = %v %v", first, err)
	}
	now = now.Add(time.Minute)
	if first, _ = s.Record("ag_a", "idle", ""); !first {
		t.Fatal("audit still pending but not reported")
	}
	_ = s.MarkAudited("ag_a")
	now = now.Add(0)
	if first, _ = s.Record("ag_a", "idle", ""); first {
		t.Fatal("audited agent reported as first again")
	}
	m, _ := s.All()
	h := m["ag_a"]
	if h.State != "idle" || !h.FirstSeen.Equal(now.Add(-time.Minute)) || !h.Time.Equal(now) {
		t.Fatalf("heartbeat = %+v", h)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(s.Path), ".tmp-*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
	iv := 30 * time.Second
	for _, c := range []struct {
		age    time.Duration
		silent bool
		want   string
	}{
		{20 * time.Second, false, "idle 20s ago"},
		{2 * time.Minute, true, "silent 2m"}, // > 3 x 30s
		{90 * time.Second, false, "idle 1m ago"},
		{15 * time.Minute, true, "silent 15m"},
	} {
		a := Describe(h, h.Time.Add(c.age), iv)
		if a.Silent != c.silent || a.Short(h.Time.Add(c.age)) != c.want {
			t.Errorf("age %v: silent=%v short=%q", c.age, a.Silent, a.Short(h.Time.Add(c.age)))
		}
	}
	if got := CleanTask("a\x1b[31mb\nc" + strings.Repeat("x", 300)); strings.ContainsAny(got, "\x1b\n") || len([]rune(got)) != 200 {
		t.Fatalf("CleanTask = %q", got)
	}
}

type fixture struct {
	url, sock string
	tok       string
	store     *Store
	first     chan string
	auditErr  error
}

func startServer(t *testing.T) *fixture { return startServerT(t, 0, nil) }

func startServerT(t *testing.T, timeout time.Duration, auditErr error) *fixture {
	t.Helper()
	dir := shortDir(t)
	f := &fixture{sock: filepath.Join(dir, "c.sock"), first: make(chan string, 16), auditErr: auditErr}
	tokens := &Tokens{Path: filepath.Join(dir, "t.json")}
	f.store = &Store{Path: filepath.Join(dir, "hb.json")}
	f.tok, _ = NewToken()
	if err := tokens.Set("ag_a", f.tok); err != nil {
		t.Fatal(err)
	}
	other, _ := NewToken()
	_ = tokens.Set("ag_b", other)
	srv := NewServer(f.sock, tokens, f.store, func(id string) error { f.first <- id; return f.auditErr })
	srv.Timeout = timeout
	ln, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = srv.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() {
		cancel()
		<-done
		if _, err := os.Stat(f.sock); err == nil {
			t.Error("socket not removed on shutdown")
		}
	})
	f.url = URL(f.sock)
	return f
}

func TestServerRoundTrip(t *testing.T) {
	f := startServer(t)
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(f.sock); err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("socket mode = %v, %v", st.Mode(), err)
		}
	}
	if err := Send(f.url, f.tok, Request{Type: "heartbeat", State: "working", Task: "demo"}, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-f.first:
		if id != "ag_a" {
			t.Fatalf("first clock-in for %q", id)
		}
	case <-time.After(time.Second):
		t.Fatal("no first clock-in callback")
	}
	waitAudited(t, f.store, "ag_a")
	_ = Send(f.url, f.tok, Request{Type: "heartbeat", State: "idle"}, 2*time.Second)
	select {
	case id := <-f.first:
		t.Fatalf("second heartbeat fired first-callback for %q", id)
	case <-time.After(100 * time.Millisecond):
	}
	m, _ := f.store.All()
	if len(m) != 1 || m["ag_a"].State != "idle" {
		t.Fatalf("store = %+v", m)
	}
	// bad state, bad token, unknown type
	for _, c := range []struct {
		tok string
		req Request
	}{
		{f.tok, Request{Type: "heartbeat", State: "sleeping"}},
		{f.tok, Request{Type: "heartbeat"}},
		{"wrong", Request{Type: "heartbeat", State: "idle"}},
		{f.tok, Request{Type: "chat", State: "idle"}},
	} {
		if err := Send(f.url, c.tok, c.req, 2*time.Second); !errors.Is(err, ErrRejected) {
			t.Errorf("%+v: err = %v", c.req, err)
		}
	}
	if m, _ := f.store.All(); m["ag_a"].State != "idle" {
		t.Fatal("rejected request changed the store")
	}
}

func TestServerSurvivesBadInput(t *testing.T) {
	f := startServer(t)
	talk := func(payload string) string {
		c, err := net.Dial("unix", f.sock)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		go func() { _, _ = c.Write([]byte(payload)) }()
		line, _ := bufio.NewReader(c).ReadString('\n')
		return line
	}
	if got := talk("not json\n"); !strings.Contains(got, "invalid JSON") {
		t.Errorf("garbage -> %q", got)
	}
	if got := talk(strings.Repeat("x", MaxLine*2) + "\n"); !strings.Contains(got, "too large") {
		t.Errorf("oversized -> %q", got)
	}
	if got := talk("\x00\x01\x02\n"); !strings.Contains(got, "invalid JSON") {
		t.Errorf("binary -> %q", got)
	}
	// a client that connects and sends nothing must not block others
	idle, _ := net.Dial("unix", f.sock)
	defer idle.Close()
	if err := Send(f.url, f.tok, Request{Type: "heartbeat", State: "idle"}, 2*time.Second); err != nil {
		t.Fatalf("server stopped serving: %v", err)
	}
}

func TestServerReadDeadline(t *testing.T) {
	f := startServerT(t, 300*time.Millisecond, nil)
	c, _ := net.Dial("unix", f.sock)
	defer c.Close()
	// a partial line then silence: the server must hang up after its read timeout
	_, _ = c.Write([]byte(`{"type":"heart`))
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	start := time.Now()
	buf := make([]byte, 1)
	if _, err := c.Read(buf); err == nil {
		t.Fatal("expected the connection to close")
	}
	if d := time.Since(start); d < 200*time.Millisecond || d > 3*time.Second {
		t.Fatalf("closed after %v", d)
	}
}

func TestSecondServerRefusedAndStaleSocketReplaced(t *testing.T) {
	f := startServer(t)
	other := NewServer(f.sock, &Tokens{Path: f.sock + ".t"}, f.store, nil)
	other.Lock = func() (func(), error) { return func() {}, nil }
	if _, err := other.Listen(); err == nil || !strings.Contains(err.Error(), "already") {
		t.Fatalf("second server: %v", err)
	}
	// stale: a socket file nobody listens on
	dir := shortDir(t)
	sock := filepath.Join(dir, "s.sock")
	ln, _ := net.Listen("unix", sock)
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close()
	if _, err := os.Stat(sock); err != nil {
		t.Skip("platform unlinks the socket on close")
	}
	srv := NewServer(sock, &Tokens{Path: sock + ".t"}, f.store, nil)
	l2, err := srv.Listen()
	if err != nil {
		t.Fatalf("stale socket not replaced: %v", err)
	}
	l2.Close()
}

func TestHandlersMapAndConcurrency(t *testing.T) {
	f := startServer(t)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := Send(f.url, f.tok, Request{Type: "heartbeat", State: "working"}, 3*time.Second); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	var raw map[string]Heartbeat
	data, _ := os.ReadFile(f.store.Path)
	if err := json.Unmarshal(data, &raw); err != nil || len(raw) != 1 {
		t.Fatalf("store file = %q, %v", data, err)
	}
}

func TestClientErrors(t *testing.T) {
	err := Send(URL(filepath.Join(shortDir(t), "none.sock")), "x", Request{Type: "heartbeat", State: "idle"}, time.Second)
	if err == nil || !strings.Contains(err.Error(), "agentctl serve") || errors.Is(err, ErrRejected) {
		t.Fatalf("err = %v", err)
	}
}

func waitAudited(t *testing.T, s *Store, id string) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if m, _ := s.All(); m[id].Audited {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("first clock-in never marked audited")
}

func TestNullAndGarbageFiles(t *testing.T) {
	dir := shortDir(t)
	for _, content := range []string{"null", "", "{", "[1,2]", "\x00\x01"} {
		tp, sp := filepath.Join(dir, "t.json"), filepath.Join(dir, "s.json")
		_ = os.WriteFile(tp, []byte(content), 0o600)
		_ = os.WriteFile(sp, []byte(content), 0o600)
		ts, st := &Tokens{Path: tp}, &Store{Path: sp}
		if _, ok := ts.Verify("x"); ok {
			t.Fatalf("%q: verified against garbage", content)
		}
		if err := ts.Set("ag_a", "tok"); err != nil {
			t.Fatalf("%q: set: %v", content, err)
		}
		if _, ok := ts.Verify("tok"); !ok {
			t.Fatalf("%q: token lost", content)
		}
		_ = os.WriteFile(tp, []byte(content), 0o600)
		if err := ts.Remove("ag_a"); err != nil {
			t.Fatalf("%q: remove: %v", content, err)
		}
		if _, err := st.Record("ag_a", "idle", ""); err != nil {
			t.Fatalf("%q: record: %v", content, err)
		}
		_ = os.WriteFile(sp, []byte(content), 0o600)
		if err := st.Remove("ag_a"); err != nil {
			t.Fatalf("%q: store remove: %v", content, err)
		}
		if m, err := st.All(); err != nil && content == "null" || len(m) > 1 {
			t.Fatalf("%q: all = %v %v", content, m, err)
		}
	}
}

func TestStoreRemoveAndPrune(t *testing.T) {
	keep := map[string]bool{"ag_a": true, "ag_b": true}
	s := &Store{Path: filepath.Join(shortDir(t), "hb.json"), Keep: func() map[string]bool { return keep }}
	if err := s.Remove("ag_a"); err != nil { // no file yet: nothing to do
		t.Fatal(err)
	}
	if _, err := os.Stat(s.Path); err == nil {
		t.Fatal("Remove created the file")
	}
	_, _ = s.Record("ag_gone", "idle", "")
	_, _ = s.Record("ag_a", "idle", "") // first sighting of ag_a prunes ag_gone
	_, _ = s.Record("ag_b", "idle", "")
	if m, _ := s.All(); len(m) != 2 || m["ag_gone"].State != "" {
		t.Fatalf("after prune: %v", m)
	}
	_ = s.Remove("ag_a")
	if m, _ := s.All(); len(m) != 1 {
		t.Fatalf("after remove: %v", m)
	}
}

func TestAuditRetriedUntilItSucceeds(t *testing.T) {
	f := startServerT(t, 0, errors.New("state locked"))
	for i := 0; i < 2; i++ {
		if err := Send(f.url, f.tok, Request{Type: "heartbeat", State: "idle"}, 2*time.Second); err != nil {
			t.Fatal(err)
		}
		select {
		case <-f.first:
		case <-time.After(time.Second):
			t.Fatalf("heartbeat %d did not retry the audit", i+1)
		}
		time.Sleep(50 * time.Millisecond) // let the failed attempt finish
	}
	if m, _ := f.store.All(); m["ag_a"].Audited {
		t.Fatal("marked audited although the audit failed")
	}
}

func TestListenSafety(t *testing.T) {
	dir := shortDir(t)
	tokens := &Tokens{Path: filepath.Join(dir, "t.json")}
	store := &Store{Path: filepath.Join(dir, "hb.json")}
	// a regular file at the socket path is never removed
	sock := filepath.Join(dir, "c.sock")
	_ = os.WriteFile(sock, []byte("precious"), 0o600)
	if _, err := NewServer(sock, tokens, store, nil).Listen(); err == nil || !strings.Contains(err.Error(), "not a socket") {
		t.Fatalf("regular file: %v", err)
	}
	if b, _ := os.ReadFile(sock); string(b) != "precious" {
		t.Fatal("file removed")
	}
	_ = os.Remove(sock)
	// the lock keeps a second server out, and is released on shutdown
	var held bool
	lock := func() (func(), error) {
		if held {
			return nil, errors.New("another serve running")
		}
		held = true
		return func() { held = false }, nil
	}
	s1 := NewServer(sock, tokens, store, nil)
	s1.Lock = lock
	ln, err := s1.Listen()
	if err != nil {
		t.Fatal(err)
	}
	s2 := NewServer(sock, tokens, store, nil)
	s2.Lock = lock
	if _, err := s2.Listen(); err == nil {
		t.Fatal("second server started")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = s1.Serve(ctx, ln); close(done) }()
	cancel()
	<-done
	if held {
		t.Fatal("lock not released")
	}
	// shutdown must not delete a socket that is no longer ours
	s3 := NewServer(sock, tokens, store, nil)
	ln3, err := s3.Listen()
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(sock)
	other, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	other.(*net.UnixListener).SetUnlinkOnClose(false)
	defer other.Close()
	ctx3, cancel3 := context.WithCancel(context.Background())
	done3 := make(chan struct{})
	go func() { _ = s3.Serve(ctx3, ln3); close(done3) }()
	cancel3()
	<-done3
	if _, err := os.Lstat(sock); err != nil {
		t.Fatal("shutdown removed another server's socket")
	}
}

func TestPreAuthDeadlineAndBusy(t *testing.T) {
	f := startServer(t)
	// no request at all: dropped after the short pre-auth deadline (2s), not 10s
	c, _ := net.Dial("unix", f.sock)
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(6 * time.Second))
	start := time.Now()
	if _, err := c.Read(make([]byte, 1)); err == nil || time.Since(start) > 4*time.Second {
		t.Fatalf("pre-auth connection kept for %v (%v)", time.Since(start), err)
	}
	// fill every slot with silent connections: the next one is refused at once
	var hold []net.Conn
	defer func() {
		for _, h := range hold {
			h.Close()
		}
	}()
	for i := 0; i < maxConns; i++ {
		h, err := net.Dial("unix", f.sock)
		if err != nil {
			t.Fatal(err)
		}
		hold = append(hold, h)
	}
	time.Sleep(200 * time.Millisecond)
	start = time.Now()
	err := Send(f.url, f.tok, Request{Type: "heartbeat", State: "idle"}, 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), "busy") || time.Since(start) > time.Second {
		t.Fatalf("at the cap: %v after %v", err, time.Since(start))
	}
}

func TestUnauthorizedHangsUp(t *testing.T) {
	f := startServer(t)
	err := Send(f.url, "nope", Request{Type: "heartbeat", State: "idle"}, 2*time.Second)
	if !errors.Is(err, ErrUnauthorized) || !errors.Is(err, ErrRejected) {
		t.Fatalf("err = %v", err)
	}
	if err := Send(f.url, f.tok, Request{Type: "heartbeat", State: "bogus"}, 2*time.Second); errors.Is(err, ErrUnauthorized) {
		t.Fatal("bad state reported as unauthorized")
	}
}

// chatServer starts a server with chat enabled and two agents.
type chatEnv struct {
	url, tokA, tokB, op string
	chat                *Chat
	cancel              context.CancelFunc
	done                chan struct{}
}

func newChatEnv(t *testing.T) *chatEnv {
	t.Helper()
	dir := shortDir(t)
	sock := filepath.Join(dir, "c.sock")
	tokens := &Tokens{Path: filepath.Join(dir, "t.json")}
	e := &chatEnv{url: URL(sock), chat: &Chat{Dir: filepath.Join(dir, "chat")}}
	e.tokA, _ = NewToken()
	e.tokB, _ = NewToken()
	_ = tokens.Set("ag_a", e.tokA)
	_ = tokens.Set("ag_b", e.tokB)
	var err error
	if e.op, err = NewOperatorToken(filepath.Join(dir, OperatorTokenFile)); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(sock, tokens, &Store{Path: filepath.Join(dir, "hb.json")}, nil)
	srv.EnableChat(e.chat, HashToken(e.op), func(ref string) (string, error) {
		switch ref {
		case "alpha", "ag_a":
			return "ag_a", nil
		case "beta", "ag_b":
			return "ag_b", nil
		}
		return "", errors.New("agent not found")
	})
	ln, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel, e.done = cancel, make(chan struct{})
	go func() { _ = srv.Serve(ctx, ln); close(e.done) }()
	t.Cleanup(func() { cancel(); <-e.done })
	return e
}

func (e *chatEnv) agent(tok string, r Request) (Response, error) {
	r.Token = tok
	return Do(context.Background(), e.url, r, 10*time.Second)
}

func (e *chatEnv) operator(r Request) (Response, error) {
	r.Operator = e.op
	return Do(context.Background(), e.url, r, 10*time.Second)
}

func TestChatProtocol(t *testing.T) {
	e := newChatEnv(t)
	// recv blocks until the operator sends
	type res struct {
		r   Response
		err error
	}
	got := make(chan res, 1)
	go func() {
		r, err := e.agent(e.tokA, Request{Type: "recv", Wait: "10s"})
		got <- res{r, err}
	}()
	// wait until the server holds the request, then send
	for i := 0; i < 500 && !e.chat.hasWaiter("ag_a"); i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if r, err := e.operator(Request{Type: "chat.send", Agent: "alpha", Text: "hello"}); err != nil || r.ID != "1" {
		t.Fatalf("send = %+v %v", r, err)
	}
	select {
	case x := <-got:
		if x.err != nil || x.r.Messages == nil || len(*x.r.Messages) != 1 || (*x.r.Messages)[0].Text != "hello" || (*x.r.Messages)[0].From != FromOperator {
			t.Fatalf("recv = %+v %v", x.r, x.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("recv not woken by the operator's message")
	}
	// timeout returns an empty list
	r, err := e.agent(e.tokA, Request{Type: "recv", After: "1", Wait: "50ms"})
	if err != nil || r.Messages == nil || len(*r.Messages) != 0 {
		t.Fatalf("timeout = %+v %v", r, err)
	}
	// agent send; operator history sees both, live
	if r, err := e.agent(e.tokA, Request{Type: "send", Text: "world"}); err != nil || r.ID != "2" {
		t.Fatalf("agent send = %+v %v", r, err)
	}
	r, err = e.operator(Request{Type: "chat.history", Agent: "ag_a"})
	if err != nil || len(*r.Messages) != 2 || (*r.Messages)[1].From != FromAgent {
		t.Fatalf("history = %+v %v", r, err)
	}
	// isolation: beta sees nothing of alpha's conversation
	r, err = e.agent(e.tokB, Request{Type: "recv"})
	if err != nil || len(*r.Messages) != 0 {
		t.Fatalf("other agent recv = %+v %v", r, err)
	}
	_, _ = e.agent(e.tokB, Request{Type: "send", Text: "b only"})
	if h, _ := e.operator(Request{Type: "chat.history", Agent: "beta"}); len(*h.Messages) != 1 {
		t.Fatalf("beta history = %+v", h)
	}
	// a request cannot name another agent: the id comes from the token
	_, _ = e.agent(e.tokB, Request{Type: "send", Agent: "alpha", Text: "spoof"})
	if h, _ := e.operator(Request{Type: "chat.history", Agent: "alpha"}); len(*h.Messages) != 2 {
		t.Fatalf("spoofed message landed in alpha: %+v", h)
	}
	// unknown agent, bad wait, too long
	if _, err := e.operator(Request{Type: "chat.send", Agent: "nope", Text: "x"}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unknown agent: %v", err)
	}
	if _, err := e.agent(e.tokA, Request{Type: "recv", Wait: "soon"}); err == nil {
		t.Fatal("bad wait accepted")
	}
	if _, err := e.agent(e.tokA, Request{Type: "send", Text: strings.Repeat("x", MaxText+1)}); err == nil {
		t.Fatal("too long accepted")
	}
}

func TestChatAuthSeparation(t *testing.T) {
	e := newChatEnv(t)
	cases := map[string]func() error{
		"agent token on chat.send": func() error {
			_, err := e.agent(e.tokA, Request{Type: "chat.send", Agent: "alpha", Text: "x"})
			return err
		},
		"agent token as operator": func() error {
			_, err := Do(context.Background(), e.url, Request{Type: "chat.history", Operator: e.tokA, Agent: "alpha"}, time.Second)
			return err
		},
		"operator token on recv": func() error {
			_, err := e.agent(e.op, Request{Type: "recv"})
			return err
		},
		"operator token on send": func() error {
			_, err := e.agent(e.op, Request{Type: "send", Text: "x"})
			return err
		},
		"bad operator token": func() error {
			_, err := Do(context.Background(), e.url, Request{Type: "chat.history", Operator: "nope", Agent: "alpha"}, time.Second)
			return err
		},
		"no operator token": func() error {
			_, err := Do(context.Background(), e.url, Request{Type: "chat.history", Agent: "alpha"}, time.Second)
			return err
		},
	}
	for name, f := range cases {
		if err := f(); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if m, _ := e.chat.After("ag_a", "", ""); len(m) != 0 {
		t.Fatalf("a rejected request stored something: %+v", m)
	}
}

func TestChatRecvResumesAndReset(t *testing.T) {
	e := newChatEnv(t)
	_, _ = e.operator(Request{Type: "chat.send", Agent: "alpha", Text: "one"})
	_, _ = e.operator(Request{Type: "chat.send", Agent: "alpha", Text: "two"})
	r, err := e.agent(e.tokA, Request{Type: "recv"})
	if err != nil || len(*r.Messages) != 2 {
		t.Fatalf("recv = %+v %v", r, err)
	}
	// a new process of the same agent (no cursor) gets nothing old
	if r, _ = e.agent(e.tokA, Request{Type: "recv"}); len(*r.Messages) != 0 || r.Reset {
		t.Fatalf("replay: %+v", r)
	}
	// a stale cursor: everything once with reset, then quiet (no busy loop)
	r, _ = e.operator(Request{Type: "chat.history", Agent: "alpha", After: "50"})
	if !r.Reset || len(*r.Messages) != 2 {
		t.Fatalf("stale history = %+v", r)
	}
	start := time.Now()
	r, _ = e.operator(Request{Type: "chat.history", Agent: "alpha", After: "2", Wait: "300ms"})
	if r.Reset || len(*r.Messages) != 0 || time.Since(start) < 250*time.Millisecond {
		t.Fatalf("after reset it must wait, got %+v in %v", r, time.Since(start))
	}
}

func TestChatPollSlots(t *testing.T) {
	e := newChatEnv(t)
	// Only recv and chat.history may wait: others with "wait" answer at once
	// and do not take a slot.
	start := time.Now()
	if _, err := e.agent(e.tokA, Request{Type: "send", Text: "x", Wait: "30s"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.operator(Request{Type: "chat.send", Agent: "alpha", Text: "y", Wait: "30s"}); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("a send waited")
	}
	// A new recv replaces the agent's older one (a restarted agent).
	type res struct {
		r   Response
		err error
	}
	first := make(chan res, 1)
	go func() {
		r, err := e.agent(e.tokA, Request{Type: "recv", After: "2", Wait: "30s"})
		first <- res{r, err}
	}()
	for i := 0; i < 500 && !e.chat.hasWaiter("ag_a"); i++ {
		time.Sleep(5 * time.Millisecond)
	}
	second := make(chan res, 1)
	go func() {
		r, err := e.agent(e.tokA, Request{Type: "recv", After: "2", Wait: "30s"})
		second <- res{r, err}
	}()
	select {
	case x := <-first:
		if x.err == nil || !strings.Contains(x.err.Error(), "cancelled") {
			t.Fatalf("first poll = %+v %v", x.r, x.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("old poll not replaced")
	}
	// Agents together are capped, and the operator keeps working regardless.
	tokens := &Tokens{Path: filepath.Join(filepath.Dir(e.chat.Dir), "t.json")}
	var cancels []context.CancelFunc
	for i := 0; i < maxAgentPolls+1; i++ {
		id := "ag_x" + string(rune('a'+i))
		tok, _ := NewToken()
		_ = tokens.Set(id, tok)
		ctx, cancel := context.WithCancel(context.Background())
		cancels = append(cancels, cancel)
		go func() {
			_, _ = Do(ctx, e.url, Request{Type: "recv", Token: tok, After: "0", Wait: "30s"}, time.Minute)
		}()
	}
	var refused bool
	tok, _ := NewToken()
	_ = tokens.Set("ag_over", tok)
	for i := 0; i < 300 && !refused; i++ {
		time.Sleep(10 * time.Millisecond)
		_, err := e.agent(tok, Request{Type: "recv", After: "0", Wait: "30s"})
		refused = err != nil && strings.Contains(err.Error(), "too many waiting")
	}
	if !refused {
		t.Fatal("agent poll cap not enforced")
	}
	r, err := e.operator(Request{Type: "chat.history", Agent: "alpha", Wait: "10ms"})
	if err != nil || r.Messages == nil {
		t.Fatalf("operator locked out: %+v %v", r, err)
	}
	// The operator's oldest poll gives way to a newer one beyond its slots.
	for i := 0; i < maxOpPolls+2; i++ {
		go func() { _, _ = e.operator(Request{Type: "chat.history", Agent: "beta", After: "0", Wait: "30s"}) }()
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := e.operator(Request{Type: "chat.history", Agent: "alpha", Wait: "10ms"}); err != nil {
		t.Fatalf("operator after many polls: %v", err)
	}
	for _, c := range cancels {
		c()
	}
	// Shutdown ends everything held.
	e.cancel()
	select {
	case <-e.done:
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return with waiting requests")
	}
}

func TestChatHalfClose(t *testing.T) {
	e := newChatEnv(t)
	_, _ = e.operator(Request{Type: "chat.send", Agent: "alpha", Text: "hi"})
	sock, _ := SocketFromURL(e.url)
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// A client that sends its request and shuts down writing (nc -U style)
	// must still get its answer, also for a request that has to wait.
	req, _ := json.Marshal(Request{Type: "recv", Token: e.tokA, After: "1", Wait: "200ms"})
	_, _ = c.Write(append(req, '\n'))
	_ = c.(*net.UnixConn).CloseWrite()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(c).ReadBytes('\n')
	if err != nil || !strings.Contains(string(line), `"ok":true`) {
		t.Fatalf("half-closed client got %q %v", line, err)
	}
}

func TestTokensRotateRules(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	tk := &Tokens{Path: filepath.Join(dir, "t.json"), Now: func() time.Time { return now }}
	if err := tk.Do(func(x *Tx) error { return x.Rotate("ag", "tok", time.Minute) }); !errors.Is(err, ErrNoToken) {
		t.Fatalf("rotate without an entry: %v", err)
	}
	if _, ok := tk.Verify("tok"); ok {
		t.Fatal("a refused rotation created an entry")
	}
	_ = tk.Set("ag", "t0")
	for i := 1; i <= 8; i++ {
		if err := tk.Do(func(x *Tx) error { return x.Rotate("ag", fmt.Sprint("t", i), time.Hour) }); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := tk.Verify("t0"); ok {
		t.Fatal("oldest hash should have been dropped by the cap")
	}
	if _, ok := tk.Verify("t3"); !ok {
		t.Fatal("recent old hash should work")
	}
}

func TestTokensFileVersions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "t.json")
	// the version 1 format (bare map) still loads
	_ = os.WriteFile(path, []byte(`{"ag":"`+HashToken("legacy")+`"}`), 0o600)
	tk := &Tokens{Path: path}
	if id, ok := tk.Verify("legacy"); !ok || id != "ag" {
		t.Fatal("version 1 file not read")
	}
	_ = tk.Set("other", "x") // rewrites as the current version
	if _, ok := tk.Verify("legacy"); !ok {
		t.Fatal("upgrade lost a token")
	}
	// a newer version is refused, not wiped
	newer := `{"version":99,"agents":{"ag":{"hash":"h"}}}`
	_ = os.WriteFile(path, []byte(newer), 0o600)
	if err := tk.Set("z", "z"); !errors.Is(err, ErrNewerTokens) {
		t.Fatalf("newer version: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != newer {
		t.Fatal("a newer file was overwritten")
	}
}
