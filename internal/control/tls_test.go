package control

import (
	"context"
	"crypto/tls"
	"crypto/x509"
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

func TestCertStoreCreateRenewSANs(t *testing.T) {
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	cs := &CertStore{Dir: filepath.Join(shortDir(t), "tls"), Now: func() time.Time { return now }}
	pair, err := cs.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(pair.Certificate[0])
	if len(pair.Certificate) != 2 {
		t.Fatalf("chain has %d certs, want leaf + CA", len(pair.Certificate))
	}
	for _, n := range []string{"localhost", "host.docker.internal"} {
		if !contains(leaf.DNSNames, n) {
			t.Errorf("missing DNS SAN %s in %v", n, leaf.DNSNames)
		}
	}
	var ips []string
	for _, ip := range leaf.IPAddresses {
		ips = append(ips, ip.String())
	}
	if !contains(ips, "127.0.0.1") || !contains(ips, "::1") {
		t.Errorf("IP SANs = %v", ips)
	}
	if got := leaf.NotAfter.Sub(now); got < 89*24*time.Hour || got > 91*24*time.Hour {
		t.Errorf("server cert lifetime = %v", got)
	}
	if runtime.GOOS != "windows" {
		for name, want := range map[string]os.FileMode{"ca-key.pem": 0o600, "server-key.pem": 0o600, ".": 0o700} {
			st, err := os.Stat(filepath.Join(cs.Dir, name))
			if err != nil || st.Mode().Perm() != want {
				t.Errorf("%s mode = %v (%v), want %v", name, st.Mode().Perm(), err, want)
			}
		}
	}
	// Same inputs: the files are reused, not regenerated.
	before, _ := os.ReadFile(filepath.Join(cs.Dir, "server.pem"))
	cs2 := &CertStore{Dir: cs.Dir, Now: cs.Now}
	if _, err := cs2.Certificate(); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(filepath.Join(cs.Dir, "server.pem")); string(after) != string(before) {
		t.Fatal("certificate was regenerated without a reason")
	}
	caBefore, _ := os.ReadFile(cs.CAPath())

	// A new SAN regenerates the server cert, never the CA.
	cs3 := &CertStore{Dir: cs.Dir, Now: cs.Now, Hosts: []string{"build.example.com", "10.1.2.3"}}
	pair, err = cs3.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ = x509.ParseCertificate(pair.Certificate[0])
	if !contains(leaf.DNSNames, "build.example.com") || len(leaf.IPAddresses) != 3 {
		t.Fatalf("SANs not updated: %v %v", leaf.DNSNames, leaf.IPAddresses)
	}
	if ca, _ := os.ReadFile(cs.CAPath()); string(ca) != string(caBefore) {
		t.Fatal("CA changed when only the SANs changed")
	}

	// Renewal: unchanged at 59 days, regenerated with under 30 days left.
	before, _ = os.ReadFile(filepath.Join(cs.Dir, "server.pem"))
	later := now.Add(59 * 24 * time.Hour)
	if _, err := (&CertStore{Dir: cs.Dir, Hosts: cs3.Hosts, Now: func() time.Time { return later }}).Certificate(); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(filepath.Join(cs.Dir, "server.pem")); string(after) != string(before) {
		t.Fatal("renewed too early")
	}
	later = now.Add(61 * 24 * time.Hour)
	if _, err := (&CertStore{Dir: cs.Dir, Hosts: cs3.Hosts, Now: func() time.Time { return later }}).Certificate(); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(cs.Dir, "server.pem"))
	if string(after) == string(before) {
		t.Fatal("not renewed with under 30 days left")
	}
	if ca, _ := os.ReadFile(cs.CAPath()); string(ca) != string(caBefore) {
		t.Fatal("CA changed on renewal")
	}
	// The same store renews on a later handshake without a restart.
	live := &CertStore{Dir: cs.Dir, Hosts: cs3.Hosts, Now: func() time.Time { return later }}
	p1, _ := live.Certificate()
	later = later.Add(70 * 24 * time.Hour)
	p2, err := live.Certificate()
	if err != nil || string(p1.Certificate[0]) == string(p2.Certificate[0]) {
		t.Fatalf("running store did not renew: %v", err)
	}
	if info, err := live.Info(); err != nil || info.NeedsRenewal || info.SANsOutOfDate {
		t.Fatalf("info = %+v %v", info, err)
	}
}

func TestCertStoreRefusesBrokenCA(t *testing.T) {
	cs := &CertStore{Dir: filepath.Join(shortDir(t), "tls")}
	if _, err := cs.Certificate(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(cs.Dir, "ca-key.pem")); err != nil {
		t.Fatal(err)
	}
	ca, _ := os.ReadFile(cs.CAPath())
	if _, err := (&CertStore{Dir: cs.Dir}).Certificate(); err == nil {
		t.Fatal("a CA without its key must not be silently replaced")
	}
	if now, _ := os.ReadFile(cs.CAPath()); string(now) != string(ca) {
		t.Fatal("CA was overwritten")
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// ---------- the listener ----------

type tlsFixture struct {
	url, caPEM, fp string
	tok, opTok     string
	cs             *CertStore
	srv            *Server
	logs           chan string
	clock          *fakeClock
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func startTLS(t *testing.T) *tlsFixture { return startTLSWith(t, nil) }

func startTLSWith(t *testing.T, tune func(*Server)) *tlsFixture {
	t.Helper()
	dir := shortDir(t)
	f := &tlsFixture{logs: make(chan string, 16), clock: &fakeClock{t: time.Now()}}
	f.cs = &CertStore{Dir: filepath.Join(dir, "tls")}
	tokens := &Tokens{Path: filepath.Join(dir, "t.json")}
	f.tok, _ = NewToken()
	if err := tokens.Set("ag_a", f.tok); err != nil {
		t.Fatal(err)
	}
	store := &Store{Path: filepath.Join(dir, "hb.json")}
	srv := NewServer(filepath.Join(dir, "c.sock"), tokens, store, nil)
	f.opTok, _ = NewToken()
	srv.EnableChat(&Chat{Dir: filepath.Join(dir, "chat")}, HashToken(f.opTok), nil)
	srv.Now = f.clock.now
	if tune != nil {
		tune(srv)
	}
	srv.Logf = func(format string, args ...any) {
		select {
		case f.logs <- format:
		default:
		}
	}
	ln, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	tl, err := tls.Listen("tcp", "127.0.0.1:0", ServerConfig(f.cs.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	srv.Remote = tl
	f.srv = srv
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = srv.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	f.url = "tls://" + tl.Addr().String()
	caFile := filepath.Join(dir, "ca.pem")
	ca, _ := f.cs.EnsureCA()
	b, _ := f.cs.ReadCAPEM()
	f.caPEM = caFile
	if err := os.WriteFile(caFile, b, 0o600); err != nil {
		t.Fatal(err)
	}
	f.fp = Fingerprint(ca)
	t.Setenv(CAEnv, "")
	t.Setenv(CAPinEnv, "")
	return f
}

func (f *tlsFixture) hb() error {
	return Send(f.url, f.tok, Request{Type: "heartbeat", State: "working", Task: "x"}, 2*time.Second)
}

func TestTLSHandshakeWithPin(t *testing.T) {
	f := startTLS(t)
	t.Run("pem", func(t *testing.T) {
		t.Setenv(CAEnv, f.caPEM)
		if err := f.hb(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("fingerprint", func(t *testing.T) {
		for _, fp := range []string{f.fp, strings.ReplaceAll(f.fp, ":", ""), "sha256:" + strings.ToUpper(f.fp)} {
			t.Setenv(CAPinEnv, fp)
			if err := f.hb(); err != nil {
				t.Fatalf("pin %q: %v", fp, err)
			}
		}
	})
	t.Run("both", func(t *testing.T) {
		t.Setenv(CAEnv, f.caPEM)
		t.Setenv(CAPinEnv, f.fp)
		if err := f.hb(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("chat reply and recv", func(t *testing.T) {
		t.Setenv(CAEnv, f.caPEM)
		if err := Send(f.url, f.tok, Request{Type: "send", Text: "hello over tls"}, 2*time.Second); err != nil {
			t.Fatal(err)
		}
		resp, err := Do(context.Background(), f.url, Request{Type: "recv", Token: f.tok, Wait: "0s"}, 2*time.Second)
		if err != nil || resp.Messages == nil {
			t.Fatalf("recv = %+v %v", resp, err)
		}
	})
	t.Run("rejects wrong token as unauthorized", func(t *testing.T) {
		t.Setenv(CAEnv, f.caPEM)
		err := Send(f.url, "nope", Request{Type: "heartbeat", State: "idle"}, 2*time.Second)
		if !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestTLSRejectsWrongCAAndNoPin(t *testing.T) {
	f := startTLS(t)
	other := &CertStore{Dir: filepath.Join(shortDir(t), "tls")}
	oca, _ := other.EnsureCA()
	otherPEM := filepath.Join(filepath.Dir(other.Dir), "ca.pem")
	b, _ := other.ReadCAPEM()
	_ = os.WriteFile(otherPEM, b, 0o600)

	t.Setenv(CAEnv, otherPEM)
	if err := f.hb(); err == nil || !strings.Contains(err.Error(), "pinned CA") {
		t.Fatalf("wrong CA PEM accepted or wrong error: %v", err)
	}
	t.Setenv(CAEnv, "")
	t.Setenv(CAPinEnv, Fingerprint(oca))
	if err := f.hb(); err == nil || !strings.Contains(err.Error(), "pinned CA") {
		t.Fatalf("wrong fingerprint accepted or wrong error: %v", err)
	}
	t.Setenv(CAPinEnv, "")
	if err := f.hb(); !errors.Is(err, ErrNoPin) {
		t.Fatalf("no pin: err = %v", err)
	}
	t.Setenv(CAPinEnv, "not-a-fingerprint")
	if err := f.hb(); err == nil {
		t.Fatal("malformed fingerprint accepted")
	}
	// The right CA but the wrong host name: verification is by name.
	t.Setenv(CAPinEnv, "")
	t.Setenv(CAEnv, f.caPEM)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(f.url, "tls://"))
	err := Send("tls://not-in-cert.example:"+port, f.tok, Request{Type: "heartbeat", State: "idle"}, time.Second)
	if err == nil {
		t.Fatal("cert accepted for a name it does not hold")
	}
}

func TestTLS12Refused(t *testing.T) {
	f := startTLS(t)
	addr := strings.TrimPrefix(f.url, "tls://")
	c, err := tls.Dial("tcp", addr, &tls.Config{MaxVersion: tls.VersionTLS12, InsecureSkipVerify: true})
	if err == nil {
		c.Close()
		t.Fatal("TLS 1.2 handshake succeeded")
	}
	c, err = tls.Dial("tcp", addr, &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	if c.ConnectionState().Version != tls.VersionTLS13 {
		t.Fatal("not TLS 1.3")
	}
	c.Close()
}

func TestOperatorRefusedOverTCP(t *testing.T) {
	f := startTLS(t)
	t.Setenv(CAEnv, f.caPEM)
	for _, typ := range []string{"chat.send", "chat.history"} {
		_, err := Do(context.Background(), f.url, Request{Type: typ, Operator: f.opTok, Agent: "ag_a", Text: "hi"}, 2*time.Second)
		if !errors.Is(err, ErrRejected) || !strings.Contains(err.Error(), "network listener") {
			t.Errorf("%s over tls: %v", typ, err)
		}
	}
	// The same request on the local socket still works.
	if _, err := Do(context.Background(), URL(f.srv.Socket), Request{Type: "chat.send", Operator: f.opTok, Agent: "ag_a", Text: "hi"}, 2*time.Second); err != nil {
		t.Fatalf("operator on the socket: %v", err)
	}
	// The agent token is not an operator token either.
	if _, err := Do(context.Background(), URL(f.srv.Socket), Request{Type: "chat.send", Operator: f.tok, Agent: "ag_a", Text: "hi"}, 2*time.Second); err == nil {
		t.Fatal("agent token accepted as operator")
	}
}

func TestAuthThrottleClock(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	th := newThrottle(clk.now)
	for i := 0; i < maxFails-1; i++ {
		if th.fail("1.2.3.4") {
			t.Fatalf("blocked after %d failures", i+1)
		}
		clk.add(time.Second)
	}
	if th.blockedNow("1.2.3.4") {
		t.Fatal("blocked early")
	}
	if !th.fail("1.2.3.4") {
		t.Fatal("10th failure did not block")
	}
	if !th.blockedNow("1.2.3.4") || th.blockedNow("5.6.7.8") {
		t.Fatal("block applies to the wrong set of IPs")
	}
	clk.add(blockFor - time.Second)
	if !th.blockedNow("1.2.3.4") {
		t.Fatal("block ended early")
	}
	clk.add(2 * time.Second)
	if th.blockedNow("1.2.3.4") {
		t.Fatal("block did not end")
	}
	// Failures spread over more than the window never block.
	for i := 0; i < 30; i++ {
		if th.fail("9.9.9.9") {
			t.Fatalf("slow failures blocked at %d", i)
		}
		clk.add(failWindow/5 + time.Second)
	}
}

func TestThrottleOverTLS(t *testing.T) {
	f := startTLS(t)
	t.Setenv(CAEnv, f.caPEM)
	for i := 0; i < maxFails; i++ {
		err := Send(f.url, "bad", Request{Type: "heartbeat", State: "idle"}, 2*time.Second)
		if !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	select {
	case <-f.logs:
	case <-time.After(2 * time.Second):
		t.Fatal("no summary line logged")
	}
	// Blocked, but a client that authenticates still works from this IP
	// (Docker Desktop and NAT put every container behind one address).
	if err := f.hb(); err != nil {
		t.Fatalf("valid token refused from a blocked IP: %v", err)
	}
	if err := Send(f.url, "bad", Request{Type: "heartbeat", State: "idle"}, 2*time.Second); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("bad token from a blocked IP: %v", err)
	}
	if len(f.logs) != 0 {
		t.Fatal("more than one summary line")
	}
	// The local socket is not throttled.
	if err := Send(URL(f.srv.Socket), f.tok, Request{Type: "heartbeat", State: "idle"}, 2*time.Second); err != nil {
		t.Fatalf("socket affected by the throttle: %v", err)
	}
	f.clock.add(blockFor + time.Second)
	if f.srv.throttle.blockedNow("127.0.0.1") {
		t.Fatal("still blocked after the block time")
	}
}

func TestThrottleKeys(t *testing.T) {
	for in, want := range map[string]string{
		"1.2.3.4":              "1.2.3.4",
		"::ffff:1.2.3.4":       "1.2.3.4",
		"2001:db8:1:2:aaaa::1": "2001:db8:1:2::/64",
		"2001:db8:1:2:bbbb::9": "2001:db8:1:2::/64",
		"fe80::1%eth0":         "fe80::/64",
		"not-an-ip":            "not-an-ip",
	} {
		if got := throttleKey(in); got != want {
			t.Errorf("throttleKey(%q) = %q, want %q", in, got, want)
		}
	}
	// Failures from different addresses of one /64 add up.
	th := newThrottle(nil)
	blocked := false
	for i := 0; i < maxFails; i++ {
		blocked = th.fail(throttleKey(fmt.Sprintf("2001:db8::%x", i+1)))
	}
	if !blocked || !th.blockedNow(throttleKey("2001:db8::ffff")) {
		t.Fatal("a /64 was not throttled as one source")
	}
	// IPv4-mapped and plain forms are the same source.
	th = newThrottle(nil)
	for i := 0; i < maxFails; i++ {
		ip := "9.9.9.9"
		if i%2 == 1 {
			ip = "::ffff:9.9.9.9"
		}
		th.fail(throttleKey(ip))
	}
	if !th.blockedNow("9.9.9.9") {
		t.Fatal("mapped address evaded the throttle")
	}
}

func TestThrottleEvictionAndPrune(t *testing.T) {
	clk := &fakeClock{t: time.Now()}
	th := newThrottle(clk.now)
	th.maxTracked = 8
	// A source that is already blocked stays blocked while a flood of new
	// sources churns through the full table.
	for i := 0; i < maxFails; i++ {
		th.fail("66.66.66.66")
	}
	for i := 0; i < 100; i++ {
		clk.add(time.Millisecond)
		th.fail("10.0.0." + string(rune('0'+i%10)) + string(rune('0'+i/10)))
	}
	if !th.blockedNow("66.66.66.66") {
		t.Fatal("a blocked source was evicted by new ones")
	}
	// A new source is still tracked and can be blocked when the table is full.
	for i := 0; i < maxFails; i++ {
		th.fail("77.77.77.77")
	}
	if !th.blockedNow("77.77.77.77") {
		t.Fatal("new source evaded the throttle on a full table")
	}
	th.mu.Lock()
	n := len(th.m)
	th.mu.Unlock()
	if n > 8 {
		t.Fatalf("table has %d entries, cap 8", n)
	}
	clk.add(blockFor + failWindow + time.Second)
	th.prune()
	th.mu.Lock()
	n = len(th.m)
	th.mu.Unlock()
	if n != 0 {
		t.Fatalf("prune left %d entries", n)
	}
}

func TestPreAuthLimits(t *testing.T) {
	th := newThrottle(nil)
	for i := 0; i < maxPreAuthPerIP; i++ {
		if ok, _ := th.begin("1.1.1.1"); !ok {
			t.Fatalf("connection %d refused", i)
		}
	}
	if ok, _ := th.begin("1.1.1.1"); ok {
		t.Fatal("per-IP pre-auth cap not enforced")
	}
	if ok, _ := th.begin("2.2.2.2"); !ok {
		t.Fatal("another source was refused")
	}
	th.release("1.1.1.1")
	if ok, _ := th.begin("1.1.1.1"); !ok {
		t.Fatal("slot not freed on release")
	}
}

// rawConns opens n plain TCP connections to the listener and returns them.
func rawConns(t *testing.T, f *tlsFixture, n int) []net.Conn {
	t.Helper()
	var out []net.Conn
	for i := 0; i < n; i++ {
		c, err := net.Dial("tcp", strings.TrimPrefix(f.url, "tls://"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		out = append(out, c)
	}
	return out
}

// closedByServer reports whether the server hangs up on c soon.
func closedByServer(c net.Conn) bool {
	_ = c.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
	_, err := c.Read(make([]byte, 1))
	var ne net.Error
	return err != nil && !(errors.As(err, &ne) && ne.Timeout())
}

func TestPerIPPreAuthConnectionLimit(t *testing.T) {
	f := startTLSWith(t, func(s *Server) { s.MaxPreAuthPerIP = 2 })
	cs := rawConns(t, f, 3)
	if !closedByServer(cs[2]) {
		t.Fatal("third unauthenticated connection from one IP was kept")
	}
	if closedByServer(cs[0]) {
		t.Fatal("first connection was dropped")
	}
	t.Setenv(CAEnv, f.caPEM)
	cs[0].Close()
	cs[1].Close()
	time.Sleep(100 * time.Millisecond)
	if err := f.hb(); err != nil {
		t.Fatalf("after the idle connections closed: %v", err)
	}
}

func TestRemoteCapDoesNotStarveSocket(t *testing.T) {
	f := startTLSWith(t, func(s *Server) { s.MaxRemoteConns = 2; s.MaxPreAuthPerIP = 50 })
	cs := rawConns(t, f, 4) // two held, two refused
	if !closedByServer(cs[3]) {
		t.Fatal("remote cap not enforced")
	}
	for i := 0; i < 5; i++ { // the socket still has all its slots
		if err := Send(URL(f.srv.Socket), f.tok, Request{Type: "heartbeat", State: "idle"}, 2*time.Second); err != nil {
			t.Fatalf("socket starved by network connections: %v", err)
		}
	}
}

func TestPreAuthFailuresAreThrottled(t *testing.T) {
	f := startTLSWith(t, func(s *Server) { s.PreAuth = 100 * time.Millisecond; s.MaxPreAuthPerIP = 50 })
	// EOF before the handshake, a handshake failure (TLS 1.2) and a silent
	// connection that times out each count.
	for i := 0; i < 4; i++ {
		c, _ := net.Dial("tcp", strings.TrimPrefix(f.url, "tls://"))
		c.Close()
	}
	for i := 0; i < 3; i++ {
		if c, err := tls.Dial("tcp", strings.TrimPrefix(f.url, "tls://"), &tls.Config{MaxVersion: tls.VersionTLS12, InsecureSkipVerify: true}); err == nil {
			c.Close()
		}
	}
	for _, c := range rawConns(t, f, 3) {
		if !closedByServer(c) {
			t.Fatal("silent connection not timed out")
		}
	}
	select {
	case <-f.logs:
	case <-time.After(2 * time.Second):
		t.Fatalf("10 pre-auth failures did not block the IP")
	}
}

func TestParseURL(t *testing.T) {
	for _, c := range []struct {
		in      string
		want    Endpoint
		wantErr bool
	}{
		{in: "unix:///tmp/ac/c.sock", want: Endpoint{Network: "unix", Addr: filepath.FromSlash("/tmp/ac/c.sock")}},
		{in: "tls://example.com:7443", want: Endpoint{Network: "tcp", Addr: "example.com:7443", Host: "example.com", TLS: true}},
		{in: "tls://host.docker.internal:9", want: Endpoint{Network: "tcp", Addr: "host.docker.internal:9", Host: "host.docker.internal", TLS: true}},
		{in: "tls://[::1]:7443", want: Endpoint{Network: "tcp", Addr: "[::1]:7443", Host: "::1", TLS: true}},
		{in: "tls://example.com", want: Endpoint{Network: "tcp", Addr: "example.com:7443", Host: "example.com", TLS: true}},
		{in: "tls://", wantErr: true},
		{in: "tls://h:99999", wantErr: true},
		{in: "tls://h:abc", wantErr: true},
		{in: "tls://h:1/path", wantErr: true},
		{in: "tls://u:p@h:1", wantErr: true},
		{in: "http://h:1", wantErr: true},
		{in: "tcp://h:1", wantErr: true},
		{in: "", wantErr: true},
		{in: "unix://host/x", wantErr: true},
	} {
		got, err := ParseURL(c.in)
		if (err != nil) != c.wantErr || (!c.wantErr && got != c.want) {
			t.Errorf("ParseURL(%q) = %+v, %v", c.in, got, err)
		}
	}
}
