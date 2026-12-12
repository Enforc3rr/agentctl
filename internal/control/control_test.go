package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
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
	first, _ = s.Record("ag_a", "idle", "")
	if first {
		t.Fatal("second heartbeat reported as first")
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
}

func startServer(t *testing.T) *fixture { return startServerT(t, 0) }

func startServerT(t *testing.T, timeout time.Duration) *fixture {
	t.Helper()
	dir := shortDir(t)
	f := &fixture{sock: filepath.Join(dir, "c.sock"), first: make(chan string, 4)}
	tokens := &Tokens{Path: filepath.Join(dir, "t.json")}
	f.store = &Store{Path: filepath.Join(dir, "hb.json")}
	f.tok, _ = NewToken()
	if err := tokens.Set("ag_a", f.tok); err != nil {
		t.Fatal(err)
	}
	other, _ := NewToken()
	_ = tokens.Set("ag_b", other)
	srv := NewServer(f.sock, tokens, f.store, func(id string) { f.first <- id })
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
	f := startServerT(t, 300*time.Millisecond)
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
