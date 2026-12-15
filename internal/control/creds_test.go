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

func TestRefreshAtIsBeforeExpiry(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ left, want time.Duration }{
		{time.Hour, 40 * time.Minute},
		{15 * time.Minute, 10 * time.Minute},
		{2 * time.Minute, time.Minute},
		{30 * time.Second, 0},
		{-time.Minute, 0},
		{12 * time.Hour, 8 * time.Hour},
	} {
		if got := RefreshAt(now, now.Add(tc.left)).Sub(now); got != tc.want {
			t.Errorf("left %v: refresh after %v, want %v", tc.left, got, tc.want)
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
		Dir: h.dir,
		Now: func() time.Time { return h.now },
		Fetch: func(context.Context, string) (*Creds, error) {
			h.calls++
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
