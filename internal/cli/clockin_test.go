package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
)

func TestHeartbeatCommand(t *testing.T) {
	dir, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "c.sock")
	tokens := &control.Tokens{Path: filepath.Join(dir, "t.json")}
	store := &control.Store{Path: filepath.Join(dir, "hb.json")}
	tok, _ := control.NewToken()
	_ = tokens.Set("ag_x", tok)
	srv := control.NewServer(sock, tokens, store, nil)
	ln, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = srv.Serve(ctx, ln); close(done) }()
	defer func() { cancel(); <-done }()

	t.Setenv("AGENTCTL_CREDENTIALS_DIR", "")
	if _, _, err := run(t, "heartbeat"); err == nil || !strings.Contains(err.Error(), "AGENTCTL_CONTROL_URL") {
		t.Fatalf("unset url: %v", err)
	}
	t.Setenv("AGENTCTL_CONTROL_URL", control.URL(sock))
	t.Setenv("AGENTCTL_AGENT_TOKEN", "")
	if _, _, err := run(t, "heartbeat"); err == nil || !strings.Contains(err.Error(), "no control token") {
		t.Fatalf("unset token: %v", err)
	}
	t.Setenv("AGENTCTL_AGENT_TOKEN", "wrong")
	if _, _, err := run(t, "heartbeat"); err == nil || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("wrong token: %v", err)
	}
	if _, _, err := run(t, "heartbeat", "--state", "napping"); err == nil {
		t.Fatal("bad state accepted")
	}
	t.Setenv("AGENTCTL_AGENT_TOKEN", tok)
	if _, _, err := run(t, "heartbeat", "--state", "blocked", "--task", "waiting on review"); err != nil {
		t.Fatal(err)
	}
	m, _ := store.All()
	if h := m["ag_x"]; h.State != "blocked" || h.Task != "waiting on review" {
		t.Fatalf("store = %+v", m)
	}
	// the token file wins over a stale env copy
	cred := t.TempDir()
	t.Setenv("AGENTCTL_AGENT_TOKEN", "stale")
	t.Setenv("AGENTCTL_CREDENTIALS_DIR", cred)
	_ = os.WriteFile(filepath.Join(cred, control.TokenFile), []byte(tok+"\n"), 0o600)
	if _, _, err := run(t, "heartbeat", "--state", "idle"); err != nil {
		t.Fatal(err)
	}
	// server not running
	cancel()
	<-done
	if _, _, err := run(t, "heartbeat"); err == nil || !strings.Contains(err.Error(), "agentctl serve") {
		t.Fatalf("serve down: %v", err)
	}
}

func TestAgentListActivity(t *testing.T) {
	setup(t)
	for _, n := range []string{"busy", "quiet", "never", "off"} {
		if _, _, err := run(t, "agent", "create", n, "--runtime", "none"); err != nil {
			t.Fatal(err)
		}
	}
	a, err := app.Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ids = map[string]string{}
	if err := a.WS.Update(func(st *model.State) error {
		for _, ag := range st.Agents {
			ids[ag.Name] = ag.ID
			if ag.Name != "off" {
				ag.Status = model.StatusRunning
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	record := func(name, state, task string, ago time.Duration) {
		s := a.HeartbeatStore()
		s.Now = func() time.Time { return time.Now().Add(-ago) }
		if _, err := s.Record(ids[name], state, task); err != nil {
			t.Fatal(err)
		}
	}
	record("busy", "working", "demo", 2*time.Minute-time.Second)
	record("quiet", "idle", "", 15*time.Minute)
	record("off", "working", "", time.Second)
	// with the default 30s interval 2m would be silent; 1m makes busy live (limit 3m)
	if _, _, err := run(t, "config", "set", "clock_in.interval", "1m"); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, "agent", "list")
	if err != nil {
		t.Fatal(err)
	}
	row := func(name string) string {
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, name+" ") {
				return l
			}
		}
		t.Fatalf("no row %s in %q", name, out)
		return ""
	}
	if !strings.Contains(out, "ACTIVITY") || !strings.Contains(row("busy"), "working 1m ago") || !strings.Contains(row("quiet"), "silent 15m") {
		t.Fatalf("list = %q", out)
	}
	if f := strings.Fields(row("never")); f[3] != "-" {
		t.Fatalf("never = %q", row("never"))
	}
	if f := strings.Fields(row("off")); f[3] != "-" {
		t.Fatalf("stopped agent should show -: %q", row("off"))
	}
	out, _, _ = run(t, "agent", "show", "busy")
	if !strings.Contains(out, "Activity   working 1m ago, task: demo") {
		t.Fatalf("show = %q", out)
	}
	out, _, _ = run(t, "agent", "show", "never")
	if !strings.Contains(out, "never clocked in") {
		t.Fatalf("show never = %q", out)
	}
	out, _, _ = run(t, "--json", "agent", "list")
	var rows []struct {
		Name     string
		Activity *struct {
			State  string
			Task   string
			Silent bool
		}
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		switch r.Name {
		case "busy":
			if r.Activity == nil || r.Activity.State != "working" || r.Activity.Task != "demo" || r.Activity.Silent {
				t.Errorf("busy = %+v", r.Activity)
			}
		case "quiet":
			if r.Activity == nil || !r.Activity.Silent {
				t.Errorf("quiet = %+v", r.Activity)
			}
		default:
			if r.Activity != nil {
				t.Errorf("%s has activity", r.Name)
			}
		}
	}
}

func TestHeartbeatEveryKeepsGoingUnlessUnauthorized(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("uses SIGINT")
	}
	dir, _ := os.MkdirTemp("", "ac")
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "c.sock")
	t.Setenv("AGENTCTL_CREDENTIALS_DIR", "")
	t.Setenv("AGENTCTL_CONTROL_URL", control.URL(sock))
	t.Setenv("AGENTCTL_AGENT_TOKEN", "sometoken")

	// serve is not running: the loop logs and keeps going until interrupted
	type result struct {
		err    error
		stderr string
	}
	resc := make(chan result, 1)
	go func() {
		_, e, err := run(t, "heartbeat", "--every", "50ms")
		resc <- result{err, e}
	}()
	select {
	case r := <-resc:
		t.Fatalf("exited with serve down: %v %q", r.err, r.stderr)
	case <-time.After(400 * time.Millisecond):
	}
	p, _ := os.FindProcess(os.Getpid())
	_ = p.Signal(os.Interrupt)
	r := <-resc
	if r.err != nil || !strings.Contains(r.stderr, "heartbeat failed") {
		t.Fatalf("after interrupt: %v %q", r.err, r.stderr)
	}

	// a wrong token ends the loop
	tokens := &control.Tokens{Path: filepath.Join(dir, "t.json")}
	srv := control.NewServer(sock, tokens, &control.Store{Path: filepath.Join(dir, "hb.json")}, nil)
	ln, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = srv.Serve(ctx, ln); close(done) }()
	defer func() { cancel(); <-done }()
	if _, _, err := run(t, "heartbeat", "--every", "50ms"); err == nil || !strings.Contains(err.Error(), "unauthorized") {
		t.Fatalf("wrong token with --every: %v", err)
	}
}

func TestAgentTokenFollowsRotation(t *testing.T) {
	cred := t.TempDir()
	file := filepath.Join(cred, control.TokenFile)
	t.Setenv("AGENTCTL_AGENT_TOKEN", "env-token")
	t.Setenv(control.TokenFileEnv, file)
	t.Setenv("AGENTCTL_CREDENTIALS_DIR", "")
	if got, err := agentToken(); err != nil || got != "env-token" {
		t.Fatalf("no file: %q %v", got, err)
	}
	_ = os.WriteFile(file, []byte("one\n"), 0o600)
	if got, _ := agentToken(); got != "one" {
		t.Fatalf("file: %q", got)
	}
	_ = os.WriteFile(file, []byte("two\n"), 0o600) // a rotation
	if got, _ := agentToken(); got != "two" {
		t.Fatalf("after rotation: %q", got)
	}
	// the credentials-dir fallback, and the file winning over a stale env
	t.Setenv(control.TokenFileEnv, "")
	t.Setenv("AGENTCTL_CREDENTIALS_DIR", cred)
	if got, _ := agentToken(); got != "two" {
		t.Fatalf("credentials dir: %q", got)
	}
	// an empty file is an error, not a fallback to the stale env copy
	_ = os.WriteFile(file, nil, 0o600)
	if got, err := agentToken(); err == nil || got != "" {
		t.Fatalf("empty file: %q %v", got, err)
	}
	// so is an unreadable one
	_ = os.Remove(file)
	if err := os.Mkdir(file, 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := agentToken(); err == nil || got != "" {
		t.Fatalf("unreadable file: %q %v", got, err)
	}
}
