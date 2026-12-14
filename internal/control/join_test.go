package control

import (
	"context"
	"crypto/x509"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"
)

func newTokens(t *testing.T) (*Tokens, *fakeClock) {
	t.Helper()
	clk := &fakeClock{t: time.Now()}
	return &Tokens{Path: filepath.Join(shortDir(t), "t.json"), Now: clk.now}, clk
}

func okCheck(string) (string, error) { return "bot", nil }

func TestJoinTokenLifecycle(t *testing.T) {
	tk, clk := newTokens(t)
	enrol := func(id string, ttl time.Duration) string {
		jt, _ := NewToken()
		if err := tk.Do(func(x *Tx) error { x.SetJoin(id, jt, clk.now().Add(ttl)); return nil }); err != nil {
			t.Fatal(err)
		}
		return jt
	}
	t.Run("single use", func(t *testing.T) {
		jt := enrol("ag1", time.Minute)
		id, name, tok, replaced, err := tk.Join(jt, okCheck)
		if err != nil || id != "ag1" || name != "bot" || tok == "" || replaced {
			t.Fatalf("join = %q %q %q %v %v", id, name, tok, replaced, err)
		}
		if got, ok := tk.Verify(tok); !ok || got != "ag1" {
			t.Fatal("new token does not verify")
		}
		if _, _, _, _, err := tk.Join(jt, okCheck); !errors.Is(err, ErrBadJoin) {
			t.Fatalf("second use: %v", err)
		}
	})
	t.Run("expiry", func(t *testing.T) {
		jt := enrol("ag2", time.Minute)
		clk.add(time.Minute + time.Second)
		if _, _, _, _, err := tk.Join(jt, okCheck); !errors.Is(err, ErrBadJoin) {
			t.Fatalf("expired: %v", err)
		}
	})
	t.Run("re-enrol invalidates the earlier token", func(t *testing.T) {
		first := enrol("ag3", time.Hour)
		second := enrol("ag3", time.Hour)
		if _, _, _, _, err := tk.Join(first, okCheck); !errors.Is(err, ErrBadJoin) {
			t.Fatalf("first token still works: %v", err)
		}
		if _, _, _, _, err := tk.Join(second, okCheck); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("one constant error, and the token is bound to its agent", func(t *testing.T) {
		jt := enrol("ag4", time.Hour)
		msgs := map[string]bool{}
		for name, tok := range map[string]string{"empty": "", "unknown": "deadbeef", "used": jt} {
			if name == "used" {
				if _, _, _, _, err := tk.Join(jt, okCheck); err != nil {
					t.Fatal(err)
				}
			}
			_, _, _, _, err := tk.Join(tok, okCheck)
			if err == nil {
				t.Fatalf("%s accepted", name)
			}
			msgs[err.Error()] = true
		}
		jt2 := enrol("ag5", time.Hour)
		_, _, _, _, err := tk.Join(jt2, func(string) (string, error) { return "", errors.New("agent is gone") })
		if err == nil {
			t.Fatal("check failure accepted")
		}
		msgs[err.Error()] = true
		clk.add(2 * time.Hour)
		_, _, _, _, err = tk.Join(jt2, okCheck)
		msgs[err.Error()] = true
		if len(msgs) != 1 || !msgs[ErrBadJoin.Error()] {
			t.Fatalf("errors differ: %v", msgs)
		}
		if _, ok := tk.Verify(""); ok {
			t.Fatal("no token for ag5 expected")
		}
	})
	t.Run("join replaces an existing token and reports it", func(t *testing.T) {
		old, _ := NewToken()
		_ = tk.Set("ag6", old)
		jt := enrol("ag6", time.Hour)
		_, _, tok, replaced, err := tk.Join(jt, okCheck)
		if err != nil || !replaced {
			t.Fatalf("replaced=%v err=%v", replaced, err)
		}
		if _, ok := tk.Verify(old); ok {
			t.Fatal("replaced token still valid")
		}
		if _, ok := tk.Verify(tok); !ok {
			t.Fatal("new token invalid")
		}
	})
	t.Run("only the hash is stored, and Remove drops the join token", func(t *testing.T) {
		jt := enrol("ag7", time.Hour)
		b, _ := os.ReadFile(tk.Path)
		if strings.Contains(string(b), jt) || !strings.Contains(string(b), HashToken(jt)) {
			t.Fatal("join token stored in the clear, or hash missing")
		}
		if err := tk.Remove("ag7"); err != nil {
			t.Fatal(err)
		}
		if _, _, _, _, err := tk.Join(jt, okCheck); !errors.Is(err, ErrBadJoin) {
			t.Fatalf("revoked join token works: %v", err)
		}
	})
	t.Run("expired join tokens are pruned and a v2 file loads", func(t *testing.T) {
		enrol("ag8", time.Second)
		clk.add(time.Minute)
		if err := tk.Prune(); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(tk.Path)
		if strings.Contains(string(b), "ag8") {
			t.Fatal("expired join token kept")
		}
		h := HashToken("x")
		_ = os.WriteFile(tk.Path, []byte(`{"version":2,"agents":{"ag":{"hash":"`+h+`"}}}`), 0o600)
		if id, ok := tk.Verify("x"); !ok || id != "ag" {
			t.Fatal("version 2 file not read")
		}
	})
}

func joinFixture(t *testing.T) (*tlsFixture, string) {
	t.Helper()
	f := startTLSWith(t, func(s *Server) {
		s.JoinCheck = okCheck
	})
	jt, _ := NewToken()
	if err := f.srv.Tokens.Do(func(x *Tx) error { x.SetJoin("ag_a", jt, time.Now().Add(time.Hour)); return nil }); err != nil {
		t.Fatal(err)
	}
	return f, jt
}

func pinPEM(t *testing.T, f *tlsFixture) func() (Pin, error) {
	t.Helper()
	b, _ := os.ReadFile(f.caPEM)
	cas, err := ParseCerts(b)
	if err != nil {
		t.Fatal(err)
	}
	return func() (Pin, error) { return Pin{CAs: cas}, nil }
}

func TestJoinOverTLS(t *testing.T) {
	join := func(f *tlsFixture, tok string, pin func() (Pin, error)) (Response, error) {
		return DoPinned(context.Background(), f.url, Request{Type: "join", Join: tok}, 2*time.Second, pin)
	}
	t.Run("PEM pin", func(t *testing.T) {
		f, jt := joinFixture(t)
		resp, err := join(f, jt, pinPEM(t, f))
		if err != nil || resp.Token == "" || resp.Agent != "bot" {
			t.Fatalf("resp = %+v err = %v", resp, err)
		}
		if err := Send(f.url, resp.Token, Request{Type: "heartbeat", State: "idle"}, 2*time.Second); err == nil {
			t.Fatal("expected the pin from env to be missing") // Send uses the env pin
		}
		t.Setenv(CAEnv, f.caPEM)
		if err := Send(f.url, resp.Token, Request{Type: "heartbeat", State: "idle"}, 2*time.Second); err != nil {
			t.Fatalf("heartbeat with the joined token: %v", err)
		}
		if _, err := join(f, jt, pinPEM(t, f)); !errors.Is(err, ErrRejected) {
			t.Fatalf("replayed join token: %v", err)
		}
	})
	t.Run("fingerprint pin", func(t *testing.T) {
		f, jt := joinFixture(t)
		pin := func() (Pin, error) { return Pin{Fingerprint: normFingerprint(f.fp)}, nil }
		if resp, err := join(f, jt, pin); err != nil || resp.Token == "" {
			t.Fatalf("resp = %+v err = %v", resp, err)
		}
	})
	t.Run("wrong CA is rejected and the token is not spent", func(t *testing.T) {
		f, jt := joinFixture(t)
		other := &CertStore{Dir: filepath.Join(shortDir(t), "tls")}
		ca, err := other.EnsureCA()
		if err != nil {
			t.Fatal(err)
		}
		for name, pin := range map[string]Pin{
			"pem":         {CAs: []*x509.Certificate{ca}},
			"fingerprint": {Fingerprint: normFingerprint(Fingerprint(ca))},
		} {
			p := pin
			if _, err := join(f, jt, func() (Pin, error) { return p, nil }); err == nil || !strings.Contains(err.Error(), "pinned CA") {
				t.Fatalf("%s: err = %v", name, err)
			}
		}
		if resp, err := join(f, jt, pinPEM(t, f)); err != nil || resp.Token == "" {
			t.Fatalf("token spent by a refused handshake: %v", err)
		}
	})
	t.Run("not on the Unix socket", func(t *testing.T) {
		f, jt := joinFixture(t)
		_, err := Do(context.Background(), URL(f.srv.Socket), Request{Type: "join", Join: jt}, 2*time.Second)
		if err == nil || !strings.Contains(err.Error(), "only served on the network listener") {
			t.Fatalf("err = %v", err)
		}
		if resp, err := join(f, jt, pinPEM(t, f)); err != nil || resp.Token == "" {
			t.Fatalf("join token spent by the socket attempt: %v", err)
		}
	})
	t.Run("failed joins count in the throttle, with one constant error", func(t *testing.T) {
		f, jt := joinFixture(t)
		var first string
		for i := 0; i < maxFails; i++ {
			_, err := join(f, "bad"+strings.Repeat("0", i), pinPEM(t, f))
			if err == nil {
				t.Fatal("bad token accepted")
			}
			if first == "" {
				first = err.Error()
			} else if err.Error() != first {
				t.Fatalf("errors differ: %q vs %q", first, err)
			}
		}
		if !strings.Contains(first, ErrBadJoin.Error()) {
			t.Fatalf("error = %q", first)
		}
		select {
		case <-f.logs:
		case <-time.After(2 * time.Second):
			t.Fatal("source not blocked after repeated failed joins")
		}
		if !f.srv.throttle.blockedNow("127.0.0.1") {
			t.Fatal("not blocked")
		}
		// a valid join still works from a blocked source, like a valid token
		if resp, err := join(f, jt, pinPEM(t, f)); err != nil || resp.Token == "" {
			t.Fatalf("valid join refused from a blocked source: %v", err)
		}
	})
	t.Run("audit failure undoes the join", func(t *testing.T) {
		f, jt := joinFixture(t)
		f.srv.JoinAudit = func(string, string, string, bool) error { return errors.New("disk full") }
		_, err := join(f, jt, pinPEM(t, f))
		if err == nil {
			t.Fatal("join succeeded without an audit entry")
		}
		if _, ok := f.srv.Tokens.Verify(f.tok); ok {
			t.Fatal("a token was left behind")
		}
	})
	t.Run("audit gets the remote address", func(t *testing.T) {
		f, jt := joinFixture(t)
		got := make(chan string, 1)
		f.srv.JoinAudit = func(id, name, from string, replaced bool) error {
			got <- id + "|" + name + "|" + from + "|" + map[bool]string{true: "replaced", false: "new"}[replaced]
			return nil
		}
		if _, err := join(f, jt, pinPEM(t, f)); err != nil {
			t.Fatal(err)
		}
		if s := <-got; !strings.HasPrefix(s, "ag_a|bot|127.0.0.1:") || !strings.HasSuffix(s, "|replaced") {
			t.Fatalf("audit = %q", s)
		}
	})
}

// ---------- rotation delivery ----------

type rotFixture struct {
	*tlsFixture
	file string
}

func rotationFixture(t *testing.T) *rotFixture {
	t.Helper()
	f := startTLS(t)
	f.srv.Tokens.Now = f.clock.now
	dir := shortDir(t)
	file := filepath.Join(dir, "control-token")
	if err := os.WriteFile(file, []byte(f.tok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(CAEnv, f.caPEM)
	t.Setenv(TokenFileEnv, file)
	return &rotFixture{f, file}
}

func (r *rotFixture) fileTok(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(r.file)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func (r *rotFixture) beat(t *testing.T) {
	t.Helper()
	tok, _ := AgentToken()
	if err := Send(r.url, tok, Request{Type: "heartbeat", State: "idle"}, 2*time.Second); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
}

func (r *rotFixture) markRotate(t *testing.T) {
	t.Helper()
	if err := r.srv.Tokens.Do(func(x *Tx) error { return x.MarkRotate("ag_a") }); err != nil {
		t.Fatal(err)
	}
}

func TestRotationDeliveredOnNextRequest(t *testing.T) {
	r := rotationFixture(t)
	old := r.tok
	r.markRotate(t)
	if r.fileTok(t) != old {
		t.Fatal("file changed before any request")
	}
	r.beat(t) // the request carries the old token and receives the new one
	cur := r.fileTok(t)
	if cur == old || cur == "" {
		t.Fatal("rotated token not written to the token file")
	}
	if fi, _ := os.Stat(r.file); goruntime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode())
	}
	r.beat(t) // now uses the new token (confirms)
	if _, ok := r.srv.Tokens.Verify(cur); !ok {
		t.Fatal("new token rejected")
	}
	// no further rotation happens by itself
	r.beat(t)
	if r.fileTok(t) != cur {
		t.Fatal("token rotated again without a request to")
	}
	// the rotation reaches inbox and reply requests too
	r.markRotate(t)
	tok, _ := AgentToken()
	if _, err := Do(context.Background(), r.url, Request{Type: "recv", Token: tok, Wait: "0s"}, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if r.fileTok(t) == cur {
		t.Fatal("recv did not deliver the rotation")
	}
	r.markRotate(t)
	tok, _ = AgentToken()
	if err := Send(r.url, tok, Request{Type: "send", Text: "hi"}, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if r.fileTok(t) == tok {
		t.Fatal("send did not deliver the rotation")
	}
}

func TestRotationOldTokenHonouredDuringGrace(t *testing.T) {
	r := rotationFixture(t)
	old := r.tok
	r.markRotate(t)
	r.beat(t)
	r.clock.add(DefaultGrace - time.Minute)
	if _, ok := r.srv.Tokens.Verify(old); !ok {
		t.Fatal("old token dead inside the grace period")
	}
	r.beat(t)
	r.clock.add(2 * time.Minute)
	if _, ok := r.srv.Tokens.Verify(old); ok {
		t.Fatal("old token alive after the grace period")
	}
	if tok, _ := AgentToken(); tok == old {
		t.Fatal("agent still on the old token")
	}
	r.beat(t)
}

func TestRotationCrashBeforeFileWriteRecovers(t *testing.T) {
	r := rotationFixture(t)
	old := r.tok
	r.markRotate(t)
	// The response is lost (the process died before storing it): speak the
	// protocol by hand and drop the answer.
	lost, err := DoPinned(context.Background(), r.url, Request{Type: "heartbeat", Token: old, State: "idle", CanRotate: true}, 2*time.Second, PinFromEnv)
	_ = lost
	if err != nil {
		t.Fatal(err)
	}
	if r.fileTok(t) != old {
		// DoPinned itself stores; the test wants the "lost" case, so undo it
		if err := os.WriteFile(r.file, []byte(old+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The agent restarts with the old token: still accepted, and the
	// rotation is handed out again because the last one was never used.
	r.beat(t)
	cur := r.fileTok(t)
	if cur == old {
		t.Fatal("rotation not re-delivered after the lost response")
	}
	if _, ok := r.srv.Tokens.Verify(old); !ok {
		t.Fatal("old token must keep working through the grace period")
	}
	r.beat(t)
	// and a failed write (read-only folder) leaves the old token usable
	r.markRotate(t)
	dir := filepath.Dir(r.file)
	if os.Getuid() > 0 && goruntime.GOOS != "windows" {
		_ = os.Chmod(dir, 0o500)
		r.beat(t)
		_ = os.Chmod(dir, 0o700)
		if r.fileTok(t) != cur {
			t.Fatal("file changed despite the failed write")
		}
		r.beat(t)
	}
}

func TestRotationNotHandedToClientsThatCannotStoreIt(t *testing.T) {
	f := startTLS(t)
	t.Setenv(CAEnv, f.caPEM)
	t.Setenv(TokenFileEnv, "")
	if err := f.srv.Tokens.Do(func(x *Tx) error { return x.MarkRotate("ag_a") }); err != nil {
		t.Fatal(err)
	}
	resp, err := Do(context.Background(), f.url, Request{Type: "heartbeat", Token: f.tok, State: "idle"}, 2*time.Second)
	if err != nil || resp.Rotate != "" {
		t.Fatalf("resp = %+v err = %v", resp, err)
	}
	if _, ok := f.srv.Tokens.Verify(f.tok); !ok {
		t.Fatal("token lost")
	}
}

func TestMarkRotateNeedsAnEntry(t *testing.T) {
	tk, _ := newTokens(t)
	if err := tk.Do(func(x *Tx) error { return x.MarkRotate("nobody") }); !errors.Is(err, ErrNoToken) {
		t.Fatalf("err = %v", err)
	}
}
