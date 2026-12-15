package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"
)

func goodCreds(exp time.Time) *Creds {
	return &Creds{
		Env:     map[string]string{"AWS_SHARED_CREDENTIALS_FILE": "${AGENTCTL_CREDENTIALS_DIR}/aws-credentials", "AWS_PROFILE": "p"},
		Files:   map[string]string{"aws-credentials": "[p]\naws_access_key_id = A\n"},
		Expires: &exp,
	}
}

func TestValidateCredsRefusesHostilePayloads(t *testing.T) {
	bad := []*Creds{
		{Files: map[string]string{"../x": "a"}},
		{Files: map[string]string{"a/b": "a"}},
		{Files: map[string]string{`a\b`: "a"}},
		{Files: map[string]string{"..": "a"}},
		{Files: map[string]string{".agentctl-creds.json": "a"}},
		{Files: map[string]string{"credentials.env": "a"}},
		{Files: map[string]string{"control-token": "a"}},
		{Env: map[string]string{"LD_PRELOAD": "/x.so"}},
		{Env: map[string]string{"ld_library_path": "/x"}},
		{Env: map[string]string{"DYLD_INSERT_LIBRARIES": "/x"}},
		{Env: map[string]string{"PATH": "/x"}},
		{Env: map[string]string{"BASH_ENV": "/x"}},
		{Env: map[string]string{"NODE_OPTIONS": "--require /x"}},
		{Env: map[string]string{"AGENTCTL_AGENT_TOKEN_FILE": "/x"}},
		{Env: map[string]string{"A B": "x"}},
		{Env: map[string]string{"A=B": "x"}},
		{Files: map[string]string{"big": strings.Repeat("x", maxCredsBytes+1)}},
	}
	for i, c := range bad {
		if err := ValidateCreds(c); err == nil {
			t.Errorf("payload %d accepted: %+v", i, c)
		}
	}
	if err := ValidateCreds(nil); err == nil {
		t.Error("nil accepted")
	}
	if err := ValidateCreds(goodCreds(time.Now())); err != nil {
		t.Fatal(err)
	}
}

func TestWriteCredsModesLayoutAndRemoval(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("modes are not enforced on Windows")
	}
	parent := t.TempDir()
	dir := filepath.Join(parent, "credentials")
	other := filepath.Join(dir, "mine.txt")
	exp := time.Now().Add(time.Hour)
	if _, err := WriteCreds(dir, goodCreds(exp), false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("not ours"), 0o600); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", fi.Mode())
	}
	for _, n := range []string{"aws-credentials", EnvFile, ManifestFile} {
		if fi, err := os.Stat(filepath.Join(dir, n)); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", n, fi, err)
		}
	}
	env, _ := os.ReadFile(filepath.Join(dir, EnvFile))
	if !strings.Contains(string(env), "AWS_SHARED_CREDENTIALS_FILE="+dir+"/aws-credentials") || strings.Contains(string(env), "${") {
		t.Fatalf("credentials.env = %s", env)
	}
	if m, _ := os.ReadFile(filepath.Join(dir, ManifestFile)); strings.Contains(string(m), "aws_access_key_id") {
		t.Fatal("manifest holds a value")
	}
	// a role was unbound: its file goes, ours stays; a partial answer keeps files
	c2 := goodCreds(exp)
	c2.Files = map[string]string{"kubeconfig": "k"}
	if _, err := WriteCreds(dir, c2, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "aws-credentials")); err != nil {
		t.Fatal("partial write removed a file")
	}
	if _, err := WriteCreds(dir, c2, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "aws-credentials")); err == nil {
		t.Fatal("unbound role's file kept")
	}
	if err := RemoveCreds(dir); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"kubeconfig", EnvFile, ManifestFile} {
		if _, err := os.Stat(filepath.Join(dir, n)); err == nil {
			t.Fatalf("%s survived removal", n)
		}
	}
	if b, err := os.ReadFile(other); err != nil || string(b) != "not ours" {
		t.Fatal("removal touched a file it did not write")
	}
}

func TestRefreshAfterIsBeforeExpiryWithAFloor(t *testing.T) {
	for _, tc := range []struct{ ttl, want time.Duration }{
		{time.Hour, 40 * time.Minute},
		{15 * time.Minute, 10 * time.Minute},
		{2 * time.Minute, time.Minute},
		{30 * time.Second, MinRefreshWait},
		{-time.Hour, MinRefreshWait}, // a skewed clock never makes a hot loop
		{12 * time.Hour, 8 * time.Hour},
	} {
		if got := RefreshAfter(tc.ttl); got != tc.want {
			t.Errorf("ttl %v: refresh after %v, want %v", tc.ttl, got, tc.want)
		}
	}
}

// syncHarness drives SyncCreds with a fake clock that advances by what it is
// asked to wait.
type syncHarness struct {
	now    time.Time
	dir    string
	waits  []time.Duration
	fetch  func(n int) (*Creds, error)
	fetchM func(module string, n int) (*Creds, error) // wins over fetch when set
	mods   []string
	times  []time.Time
	calls  int
	onWait func(n int) // called when the loop sleeps for the nth time
	cancel context.CancelFunc
}

func (h *syncHarness) run(t *testing.T) error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	defer cancel()
	return SyncCreds(ctx, SyncOpts{
		Dir:    h.dir,
		Now:    func() time.Time { return h.now },
		Jitter: func() float64 { return 0.5 }, // factor 1.0
		Fetch: func(_ context.Context, m string) (*Creds, error) {
			h.calls++
			h.mods = append(h.mods, m)
			h.times = append(h.times, h.now)
			if h.fetchM != nil {
				return h.fetchM(m, h.calls)
			}
			return h.fetch(h.calls)
		},
		After: func(d time.Duration) <-chan time.Time {
			h.waits = append(h.waits, d)
			h.now = h.now.Add(d)
			if h.onWait != nil {
				h.onWait(len(h.waits))
			}
			ch := make(chan time.Time, 1)
			if ctx.Err() == nil { // a cancelled loop must end by its context, not race the timer
				ch <- h.now
			}
			return ch
		},
	})
}

func exists(dir, n string) bool { _, err := os.Stat(filepath.Join(dir, n)); return err == nil }

func TestSyncRefreshesBeforeExpiryAndCleansUpOnStop(t *testing.T) {
	h := &syncHarness{now: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC), dir: filepath.Join(t.TempDir(), "credentials")}
	h.fetch = func(n int) (*Creds, error) { return goodCreds(h.now.Add(time.Hour)), nil }
	h.onWait = func(n int) {
		// at every wakeup the files from the previous round are still valid
		if !exists(h.dir, "aws-credentials") {
			t.Errorf("round %d: files missing during the run", n)
		}
		last := h.waits[n-1]
		if last != 40*time.Minute { // 1h credential: refresh at 40 minutes, 20 minutes before expiry
			t.Errorf("waited %v, want 40m", last)
		}
		if n == 3 {
			h.cancel()
		}
	}
	if err := h.run(t); err != nil {
		t.Fatal(err)
	}
	if h.calls != 3 {
		t.Fatalf("%d fetches", h.calls)
	}
	if exists(h.dir, "aws-credentials") || exists(h.dir, EnvFile) {
		t.Fatal("files left after stop")
	}
}

func TestSyncRevokedRemovesAtOnce(t *testing.T) {
	h := &syncHarness{now: time.Now(), dir: filepath.Join(t.TempDir(), "credentials")}
	h.fetch = func(n int) (*Creds, error) {
		if n == 1 {
			return goodCreds(h.now.Add(time.Hour)), nil
		}
		return nil, errors.Join(ErrRejected, ErrUnauthorized)
	}
	h.onWait = func(n int) {
		if !exists(h.dir, "aws-credentials") {
			t.Error("files vanished before the revoke")
		}
	}
	if err := h.run(t); !errors.Is(err, ErrRevoked) {
		t.Fatalf("err = %v", err)
	}
	if exists(h.dir, "aws-credentials") || exists(h.dir, EnvFile) || exists(h.dir, ManifestFile) {
		t.Fatal("files kept after revoke")
	}
	if len(h.waits) != 1 {
		t.Fatalf("waits %v", h.waits)
	}
}

func TestSyncRetriesAndDropsExpiredFiles(t *testing.T) {
	h := &syncHarness{now: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC), dir: filepath.Join(t.TempDir(), "credentials")}
	h.fetch = func(n int) (*Creds, error) {
		if n == 1 {
			return goodCreds(h.now.Add(2 * time.Minute)), nil
		}
		return nil, errors.New("network down")
	}
	var stillThere []bool
	h.onWait = func(n int) {
		stillThere = append(stillThere, exists(h.dir, "aws-credentials"))
		if n == 6 {
			h.cancel()
		}
	}
	if err := h.run(t); err != nil {
		t.Fatal(err)
	}
	// refresh a minute before a 2 minute credential expires, then the retry backoff 30s doubling to 5m
	want := []time.Duration{time.Minute, 30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 5 * time.Minute}
	for i, w := range want {
		if h.waits[i] != w {
			t.Errorf("wait %d = %v, want %v (all: %v)", i, h.waits[i], w, h.waits)
		}
	}
	if !stillThere[0] || !stillThere[1] || !stillThere[2] {
		t.Fatalf("files were dropped while still valid: %v", stillThere)
	}
	last := stillThere[len(stillThere)-1]
	if last {
		t.Fatalf("expired files kept while the server is unreachable: %v", stillThere)
	}
}

func TestSyncRateLimitedWaitsAWhile(t *testing.T) {
	h := &syncHarness{now: time.Now(), dir: filepath.Join(t.TempDir(), "credentials")}
	h.fetch = func(n int) (*Creds, error) { return nil, ErrRateLimited }
	h.onWait = func(n int) {
		if h.waits[n-1] != time.Minute {
			t.Errorf("waited %v after a rate limit", h.waits[n-1])
		}
		h.cancel()
	}
	if err := h.run(t); err != nil {
		t.Fatal(err)
	}
}

func TestAWSCredentialProcess(t *testing.T) {
	exp := time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)
	c := &Creds{Files: map[string]string{"aws-credentials": "[a]\naws_access_key_id = AK1\naws_secret_access_key = SK1\naws_session_token = TK1\nregion = r\n\n[b]\naws_access_key_id = AK2\naws_secret_access_key = SK2\naws_session_token = TK2\n"}, Roles: []CredRole{{Module: "aws", Role: "a", Expires: &exp}, {Module: "aws", Role: "b"}}}
	out, err := AWSCredentialProcess(c, "a")
	if err != nil || !strings.Contains(string(out), `"AccessKeyId":"AK1"`) || !strings.Contains(string(out), `"Version":1`) || !strings.Contains(string(out), `"Expiration":"2026-12-15T11:00:00Z"`) || strings.Contains(string(out), "AK2") {
		t.Fatalf("%s %v", out, err)
	}
	if _, err := AWSCredentialProcess(c, ""); err == nil || !strings.Contains(err.Error(), "--profile") {
		t.Fatalf("two profiles without --profile: %v", err)
	}
	if _, err := AWSCredentialProcess(c, "zzz"); err == nil {
		t.Fatal("unknown profile accepted")
	}
	one := &Creds{Files: map[string]string{"aws-credentials": "[a]\naws_access_key_id = AK1\naws_secret_access_key = SK1\naws_session_token = TK1\n"}}
	if _, err := AWSCredentialProcess(one, ""); err != nil {
		t.Fatalf("single profile: %v", err)
	}
}

func TestSyncSkewedClientClockNeverLoopsHot(t *testing.T) {
	// The client clock is a day ahead: the credential's Expires is long past
	// by the client's reckoning. The server-given TTL decides, and the floor
	// holds for a server that sends no TTL.
	for _, withTTL := range []bool{true, false} {
		h := &syncHarness{now: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC), dir: filepath.Join(t.TempDir(), "credentials")}
		h.fetch = func(n int) (*Creds, error) {
			c := goodCreds(time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)) // "yesterday" for this client
			if withTTL {
				c.TTLSeconds = 3600
			}
			return c, nil
		}
		h.onWait = func(n int) {
			w := h.waits[n-1]
			if withTTL && w != 40*time.Minute {
				t.Errorf("with a server TTL waited %v, want 40m", w)
			}
			if w < MinRefreshWait {
				t.Errorf("waited %v, under the floor", w)
			}
			if n == 5 {
				h.cancel()
			}
		}
		if err := h.run(t); err != nil {
			t.Fatal(err)
		}
		if h.calls > 5 {
			t.Fatalf("%d fetches for 5 waits", h.calls)
		}
	}
}

func TestSyncErrorsBackOffWithJitter(t *testing.T) {
	h := &syncHarness{now: time.Now(), dir: filepath.Join(t.TempDir(), "credentials")}
	h.fetch = func(n int) (*Creds, error) { return nil, errors.New("down") }
	h.onWait = func(n int) {
		if n == 4 {
			h.cancel()
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	seq := []float64{0, 0.5, 1, 0.5}
	i := 0
	err := SyncCreds(ctx, SyncOpts{Dir: h.dir, Now: func() time.Time { return h.now },
		Jitter: func() float64 { v := seq[i%len(seq)]; i++; return v },
		Fetch:  func(context.Context, string) (*Creds, error) { return nil, errors.New("down") },
		After: func(d time.Duration) <-chan time.Time {
			h.waits = append(h.waits, d)
			h.now = h.now.Add(d)
			h.onWait(len(h.waits))
			ch := make(chan time.Time, 1)
			if ctx.Err() == nil {
				ch <- h.now
			}
			return ch
		}})
	if err != nil {
		t.Fatal(err)
	}
	want := []time.Duration{22500 * time.Millisecond, 60 * time.Second, 150 * time.Second, 240 * time.Second}
	for i, w := range want {
		if h.waits[i] != w {
			t.Errorf("wait %d = %v, want %v (all %v)", i, h.waits[i], w, h.waits)
		}
	}
}

func TestSyncFailingBindingDoesNotRemintTheWorkingOnes(t *testing.T) {
	start := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	h := &syncHarness{now: start, dir: filepath.Join(t.TempDir(), "credentials")}
	h.fetchM = func(m string, n int) (*Creds, error) {
		if m == "github" { // keeps failing: the retry asks for this module only
			return &Creds{Failed: []string{"github/gh"}}, nil
		}
		c := goodCreds(h.now.Add(time.Hour))
		c.TTLSeconds = 3600
		c.Failed = []string{"github/gh"}
		return c, nil
	}
	h.onWait = func(n int) {
		if !exists(h.dir, "aws-credentials") {
			t.Errorf("round %d: the working credentials were dropped", n)
		}
		if h.now.Sub(start) > 4*time.Hour {
			h.cancel()
		}
	}
	if err := h.run(t); err != nil {
		t.Fatal(err)
	}
	full := 0
	for i, m := range h.mods {
		if m == "" {
			full++
		}
		// no more than 4 requests in any 10 minute window: well under CredsLimit (10) of the server
		n := 0
		for j := range h.times {
			if d := h.times[i].Sub(h.times[j]); d >= 0 && d < 10*time.Minute {
				n++
			}
		}
		if n > 4 {
			t.Fatalf("%d requests inside 10 minutes at %v", n, h.times[i].Sub(start))
		}
	}
	if full != 7 { // t=0 and every 40 minutes up to 4 hours
		t.Fatalf("%d full fetches in 4 hours, want 7 (mods %v)", full, h.mods)
	}
}

func TestSyncRotatedTokenRetriesSoon(t *testing.T) {
	h := &syncHarness{now: time.Now(), dir: filepath.Join(t.TempDir(), "credentials")}
	h.fetch = func(n int) (*Creds, error) {
		if n == 1 {
			return nil, errors.Join(ErrRejected, errors.New("unauthorized: token rotated, use the new token"))
		}
		return goodCreds(h.now.Add(time.Hour)), nil
	}
	h.onWait = func(n int) {
		if n == 1 && h.waits[0] != 2*time.Second {
			t.Errorf("waited %v after a rotated-token refusal", h.waits[0])
		}
		if n == 2 {
			h.cancel()
		}
	}
	if err := h.run(t); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareDirRefusals(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("modes and links")
	}
	root := t.TempDir()
	real := filepath.Join(root, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteCreds(link, goodCreds(time.Now()), false); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("symlinked dir: %v", err)
	}
	if entries, _ := os.ReadDir(real); len(entries) != 0 {
		t.Fatal("wrote through a symlink")
	}
	loose := filepath.Join(root, "loose")
	if err := os.Mkdir(loose, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(loose, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteCreds(loose, goodCreds(time.Now()), false); err == nil || !strings.Contains(err.Error(), "looser than 0700") {
		t.Fatalf("loose dir: %v", err)
	}
	if fi, _ := os.Stat(loose); fi.Mode().Perm() != 0o755 {
		t.Fatalf("a folder we did not create was chmod'ed to %v", fi.Mode().Perm())
	}
	file := filepath.Join(root, "file")
	_ = os.WriteFile(file, nil, 0o600)
	if _, err := WriteCreds(file, goodCreds(time.Now()), false); err == nil {
		t.Fatal("a file accepted as the folder")
	}
	// missing levels are created 0700, one at a time
	deep := filepath.Join(root, "a", "b", "credentials")
	if _, err := WriteCreds(deep, goodCreds(time.Now()), false); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"a", "a/b", "a/b/credentials"} {
		if fi, err := os.Stat(filepath.Join(root, d)); err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("%s: %v %v", d, fi, err)
		}
	}
	// a pre-existing private dir of ours is fine and keeps its other files
	if _, err := WriteCreds(real, goodCreds(time.Now()), false); err != nil {
		t.Fatalf("existing 0700 dir: %v", err)
	}
}

func TestFileNameAllowList(t *testing.T) {
	for _, ok := range []string{"aws-credentials", "gcp-access-token", "gcp-access-token-bq-writer", "kubeconfig", "kubeconfig-kube-r", "github-token", "github-token-repo-ci"} {
		if !SafeFileName(ok) {
			t.Errorf("%s refused", ok)
		}
	}
	for _, bad := range []string{"agent.env", "control-token", "control-ca.pem", "credentials.env", ".agentctl-creds.json", "id_rsa", "aws-credentials.bak", "kubeconfig-", "github-token-a/b", "gcp-access-token-A", "authorized_keys", ".bashrc", "aws-config", "agentctl.yaml", "control-token.new"} {
		if SafeFileName(bad) {
			t.Errorf("%s accepted", bad)
		}
		if err := ValidateCreds(&Creds{Files: map[string]string{bad: "x"}}); err == nil {
			t.Errorf("payload with %s accepted", bad)
		}
	}
}
