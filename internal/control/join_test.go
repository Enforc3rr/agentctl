package control

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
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
		if _, ok := f.srv.Tokens.Verify(f.tok); !ok {
			t.Fatal("the agent's previous token was not restored")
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

func TestJoinConcurrentSameTokenOneWinner(t *testing.T) {
	tk, clk := newTokens(t)
	jt, _ := NewToken()
	_ = tk.Do(func(x *Tx) error { x.SetJoin("ag1", jt, clk.now().Add(time.Hour)); return nil })
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, _, _, err := tk.Join(jt, okCheck); err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			} else if !errors.Is(err, ErrBadJoin) {
				t.Errorf("err = %v", err)
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d joins succeeded with one token", wins)
	}
}

func TestMalformedJoinTokenTouchesNoDisk(t *testing.T) {
	tk, _ := newTokens(t)
	for _, bad := range []string{"", "x", strings.Repeat("g", 64), strings.Repeat("A", 64), strings.Repeat("a", 63)} {
		if _, _, _, _, err := tk.Join(bad, okCheck); !errors.Is(err, ErrBadJoin) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	if _, err := os.Stat(tk.Path); err == nil {
		t.Fatal("a malformed join token caused a write")
	}
}

func TestTokensFileNeverWipedOnUnreadableVersion(t *testing.T) {
	for name, body := range map[string]string{
		"v4 other shape":    `{"version":4,"agents":["not","a","map"],"joins":7}`,
		"version a string":  `{"version":"4","agents":{}}`,
		"version a float":   `{"version":3.5,"agents":{}}`,
		"version an object": `{"version":{"n":4}}`,
	} {
		path := filepath.Join(t.TempDir(), "t.json")
		_ = os.WriteFile(path, []byte(body), 0o600)
		tk := &Tokens{Path: path}
		if err := tk.Set("a", "b"); !errors.Is(err, ErrNewerTokens) {
			t.Errorf("%s: err = %v", name, err)
		}
		if b, _ := os.ReadFile(path); string(b) != body {
			t.Errorf("%s: file was rewritten", name)
		}
	}
}

func TestValidTokenFormat(t *testing.T) {
	good, _ := NewToken()
	if !validTokenFormat(good) || validTokenFormat(good+"0") || validTokenFormat(strings.ToUpper(strings.Repeat("ab", 32))) {
		t.Fatal("format check wrong")
	}
}

// ---------- rotation ----------

type rotFixture struct {
	*tlsFixture
	file string
}

func rotationFixture(t *testing.T) *rotFixture {
	t.Helper()
	f := startTLS(t)
	f.srv.Tokens.Now = f.clock.now
	f.srv.Tokens.PendingDir = filepath.Join(shortDir(t), "rotations")
	// The fixture's token is not 64 hex; use a real one.
	tok, _ := NewToken()
	if err := f.srv.Tokens.Set("ag_a", tok); err != nil {
		t.Fatal(err)
	}
	f.tok = tok
	file := filepath.Join(shortDir(t), "control-token")
	if err := os.WriteFile(file, []byte(tok+"\n"), 0o600); err != nil {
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
	if err := r.srv.Tokens.Do(func(x *Tx) error { return x.MarkRotate("ag_a", DefaultGrace) }); err != nil {
		t.Fatal(err)
	}
}

// ask sends a heartbeat that claims it can store a rotation but does not
// (no token file in play), and returns what came back.
func (r *rotFixture) ask(t *testing.T, tok string) (Response, error) {
	t.Helper()
	t.Setenv(TokenFileEnv, "")
	return Do(context.Background(), r.url, Request{Type: "heartbeat", Token: tok, State: "idle", CanRotate: true}, 2*time.Second)
}

func (r *rotFixture) tokenFileJSON(t *testing.T) string {
	t.Helper()
	b, _ := os.ReadFile(r.srv.Tokens.Path)
	return string(b)
}

func TestRotationDeliveredOnNextRequest(t *testing.T) {
	r := rotationFixture(t)
	t1 := r.tok
	r.markRotate(t)
	if r.fileTok(t) != t1 {
		t.Fatal("file changed before any request")
	}
	r.beat(t) // the request carries T1 and receives T2
	t2 := r.fileTok(t)
	if t2 == t1 || !validTokenFormat(t2) {
		t.Fatal("rotated token not written to the token file")
	}
	if fi, _ := os.Stat(r.file); goruntime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode())
	}
	if _, ok := r.srv.Tokens.Verify(t1); !ok {
		t.Fatal("T1 must work until T2 is used")
	}
	r.beat(t) // first use of T2
	if _, ok := r.srv.Tokens.Verify(t1); ok {
		t.Fatal("T1 still works after T2 was used: no further grace")
	}
	if _, err := os.Stat(r.srv.Tokens.pendingPath("ag_a")); err == nil {
		t.Fatal("pending file left after first use")
	}
	r.beat(t)
	if r.fileTok(t) != t2 {
		t.Fatal("token rotated again without a request to")
	}
	// inbox and reply carry the rotation as well
	r.markRotate(t)
	tok, _ := AgentToken()
	if _, err := Do(context.Background(), r.url, Request{Type: "recv", Token: tok, Wait: "0s"}, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if r.fileTok(t) == t2 {
		t.Fatal("recv did not deliver the rotation")
	}
	t3 := r.fileTok(t)
	r.beat(t) // first use of T3
	r.markRotate(t)
	if err := Send(r.url, t3, Request{Type: "send", Text: "hi"}, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if r.fileTok(t) == t3 {
		t.Fatal("send did not deliver the rotation")
	}
}

// The reviewer's scenario: T1 leaked, the operator rotates, the thief replays
// T1 (and sets can_rotate). Nothing new is minted; once the agent uses T2, T1
// is dead and stays dead.
func TestRotationStolenOldTokenMintsNothing(t *testing.T) {
	r := rotationFixture(t)
	t1 := r.tok
	r.markRotate(t)
	hashAfterMark := r.srv.Tokens.pendingHashForTest(t)
	got := map[string]bool{}
	for i := 0; i < 5; i++ { // the thief asks over and over
		resp, err := r.ask(t, t1)
		if err != nil {
			t.Fatal(err)
		}
		got[resp.Rotate] = true
	}
	if len(got) != 1 || got[""] {
		t.Fatalf("redelivery returned %d different values (want one non-empty): %v", len(got), got)
	}
	if r.srv.Tokens.pendingHashForTest(t) != hashAfterMark {
		t.Fatal("a request minted a new token")
	}
	t.Setenv(TokenFileEnv, r.file)
	r.beat(t) // the legitimate agent: T1 -> receives the same T2, stores it
	t2 := r.fileTok(t)
	if !got[t2] {
		t.Fatal("the legitimate agent got a different token than the thief")
	}
	r.beat(t) // uses T2
	if _, err := r.ask(t, t1); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("T1 after T2 was used: %v", err)
	}
	if _, ok := r.srv.Tokens.Verify(t1); ok {
		t.Fatal("T1 verifies")
	}
	var f tokensFile
	if err := json.Unmarshal([]byte(r.tokenFileJSON(t)), &f); err != nil {
		t.Fatal(err)
	}
	rec := f.Agents["ag_a"]
	if rec.Hash != HashToken(t2) || len(rec.Old) != 0 || rec.Next != nil {
		t.Fatalf("record = %+v: want exactly T2, no old hashes, no open rotation", rec)
	}
	if _, err := os.Stat(r.srv.Tokens.pendingPath("ag_a")); err == nil {
		t.Fatal("pending file left")
	}
}

func TestRotationLostAnswerRedeliversTheSameToken(t *testing.T) {
	r := rotationFixture(t)
	t1 := r.tok
	r.markRotate(t)
	first, err := r.ask(t, t1) // the answer is "lost": nothing is stored
	if err != nil || first.Rotate == "" {
		t.Fatalf("first = %+v %v", first, err)
	}
	second, err := r.ask(t, t1)
	if err != nil || second.Rotate != first.Rotate {
		t.Fatalf("redelivery = %q, want %q", second.Rotate, first.Rotate)
	}
	if _, ok := r.srv.Tokens.Verify(t1); !ok {
		t.Fatal("T1 must keep working while T2 is unused")
	}
	if _, ok := r.srv.Tokens.Verify(first.Rotate); !ok {
		t.Fatal("T2 not valid")
	}
}

func TestRotationSurvivesServeRestart(t *testing.T) {
	r := rotationFixture(t)
	t1 := r.tok
	r.markRotate(t)
	first, err := r.ask(t, t1)
	if err != nil {
		t.Fatal(err)
	}
	// A new process sees only the files.
	fresh := &Tokens{Path: r.srv.Tokens.Path, PendingDir: r.srv.Tokens.PendingDir, Now: r.clock.now}
	if got := fresh.PendingFor("ag_a", t1); got != first.Rotate || got == "" {
		t.Fatalf("after a restart PendingFor = %q, want %q", got, first.Rotate)
	}
	if err := fresh.Promote("ag_a", first.Rotate); err != nil {
		t.Fatal(err)
	}
	if _, ok := fresh.Verify(t1); ok {
		t.Fatal("T1 works after T2 was used")
	}
}

func TestRotationEndsWithGraceAndRevoke(t *testing.T) {
	r := rotationFixture(t)
	t1 := r.tok
	r.markRotate(t)
	if resp, err := r.ask(t, t1); err != nil || resp.Rotate == "" {
		t.Fatal(resp, err)
	}
	r.clock.add(DefaultGrace + time.Second)
	if err := r.srv.Tokens.Prune(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.srv.Tokens.pendingPath("ag_a")); err == nil {
		t.Fatal("pending file kept after the grace period")
	}
	resp, err := r.ask(t, t1)
	if err != nil || resp.Rotate != "" {
		t.Fatalf("a rotation was offered after the grace period: %+v %v", resp, err)
	}
	// the abandoned rotation never minted another token, and T1 still works
	r.markRotate(t)
	if err := r.srv.Tokens.Remove("ag_a"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.srv.Tokens.pendingPath("ag_a")); err == nil {
		t.Fatal("pending file kept after revoke")
	}
	if _, ok := r.srv.Tokens.Verify(t1); ok {
		t.Fatal("T1 works after revoke")
	}
}

func TestRotationConcurrentRequestsGetOneToken(t *testing.T) {
	r := rotationFixture(t)
	t1 := r.tok
	r.markRotate(t)
	t.Setenv(TokenFileEnv, "")
	var wg sync.WaitGroup
	var mu sync.Mutex
	got := map[string]int{}
	for i := 0; i < 6; i++ { // under the per-source pre-auth limit
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := Do(context.Background(), r.url, Request{Type: "heartbeat", Token: t1, State: "idle", CanRotate: true}, 5*time.Second)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			got[resp.Rotate]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if len(got) != 1 || got[""] != 0 {
		t.Fatalf("concurrent requests saw different tokens: %v", got)
	}
}

func TestRotationNeverMintsWithoutAMark(t *testing.T) {
	r := rotationFixture(t)
	before := r.tokenFileJSON(t)
	resp, err := r.ask(t, r.tok)
	if err != nil || resp.Rotate != "" {
		t.Fatalf("%+v %v", resp, err)
	}
	if r.tokenFileJSON(t) != before {
		t.Fatal("a request changed the token file")
	}
}

func TestMarkRotateNeedsAnEntry(t *testing.T) {
	tk, _ := newTokens(t)
	tk.PendingDir = filepath.Join(shortDir(t), "r")
	if err := tk.Do(func(x *Tx) error { return x.MarkRotate("nobody", time.Minute) }); !errors.Is(err, ErrNoToken) {
		t.Fatalf("err = %v", err)
	}
}

// pendingHashForTest is the hash of the token in the pending file.
func (t *Tokens) pendingHashForTest(tb testing.TB) string {
	tb.Helper()
	b, err := os.ReadFile(t.pendingPath("ag_a"))
	if err != nil {
		tb.Fatal(err)
	}
	return HashToken(strings.TrimSpace(string(b)))
}
