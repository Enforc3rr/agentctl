package agentrun

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
)

func has(args []string, want ...string) bool {
	for i := range args {
		if i+len(want) <= len(args) && strings.Join(args[i:i+len(want)], "\x00") == strings.Join(want, "\x00") {
			return true
		}
	}
	return false
}

func TestClaudeArgs(t *testing.T) {
	read := claudeArgs(model.ManagedSpec{Access: model.AccessRead, Model: "opus"}, "")
	if !has(read, "--allowedTools=Read,Grep,Glob") || has(read, "--dangerously-skip-permissions") || has(read, "--permission-mode", "acceptEdits") || !has(read, "--model", "opus") {
		t.Fatalf("read: %v", read)
	}
	if read[0] != "-p" || !has(read, "--output-format", "json") || has(read, "--resume") {
		t.Fatalf("read: %v", read)
	}
	edit := claudeArgs(model.ManagedSpec{Access: model.AccessEdit}, "s1")
	if !has(edit, "--permission-mode", "acceptEdits") || !has(edit, "--resume", "s1") || has(edit, "--model") {
		t.Fatalf("edit: %v", edit)
	}
	full := claudeArgs(model.ManagedSpec{Access: model.AccessFull, ExtraArgs: []string{"--verbose", "--max-turns", "3"}}, "")
	if !has(full, "--dangerously-skip-permissions") || !has(full, "--verbose", "--max-turns", "3") {
		t.Fatalf("full: %v", full)
	}
	if full[len(full)-1] != "3" {
		t.Fatalf("extra args not last: %v", full)
	}
}

func TestCodexArgs(t *testing.T) {
	read := codexArgs(model.ManagedSpec{Access: model.AccessRead}, "", "/o")
	if read[0] != "exec" || !has(read, "--sandbox", "read-only") || !has(read, "--skip-git-repo-check") || !has(read, "--output-last-message", "/o") || read[len(read)-1] != "-" || has(read, "resume") {
		t.Fatalf("read: %v", read)
	}
	edit := codexArgs(model.ManagedSpec{Access: model.AccessEdit, Model: "m", ExtraArgs: []string{"--x"}}, "last", "/o")
	if !has(edit, "--full-auto") || !has(edit, "resume", "--last") || !has(edit, "--model", "m") || !has(edit, "--x") {
		t.Fatalf("edit: %v", edit)
	}
	full := codexArgs(model.ManagedSpec{Access: model.AccessFull}, "thr_1", "/o")
	if !has(full, "--dangerously-bypass-approvals-and-sandbox") || !has(full, "resume", "thr_1", "-") {
		t.Fatalf("full: %v", full)
	}
}

func TestTruncateAndFormat(t *testing.T) {
	if got := Truncate("short", 100); got != "short" {
		t.Fatal(got)
	}
	long := strings.Repeat("é", 10000) // 2 bytes each
	got := Truncate(long, Limit)
	if !strings.Contains(got, "[... cut:") || len(got) > Limit+100 {
		t.Fatalf("len %d", len(got))
	}
	body := got[:strings.Index(got, "\n[... cut")]
	if len(body) > Limit || strings.ToValidUTF8(body, "") != body {
		t.Fatalf("cut in the middle of a character: %d bytes", len(body))
	}
	if FormatReply("  \x00 ") != "(no output)" {
		t.Fatal("empty reply")
	}
	if n := len(FormatReply(strings.Repeat("x", 50000))); n > control.MaxText {
		t.Fatalf("formatted reply is %d bytes, over the chat limit", n)
	}
}

func TestChildEnvStripsAgentctl(t *testing.T) {
	got := ChildEnv([]string{"PATH=/bin", "AGENTCTL_AGENT_TOKEN=x", "AGENTCTL_LLM_API_KEY=k", "ANTHROPIC_API_KEY=a"})
	if strings.Join(got, " ") != "PATH=/bin ANTHROPIC_API_KEY=a" {
		t.Fatalf("%v", got)
	}
}

func TestPreflight(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	spec := model.ManagedSpec{Access: model.AccessEdit}
	if _, err := Preflight(model.KindClaudeCode, spec, nil); err == nil || !strings.Contains(err.Error(), "claude is not installed") {
		t.Fatalf("missing binary: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, binName("claude")), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, binName("codex")), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env, err := Preflight(model.KindClaudeCode, spec, map[string]string{"provider/anthropic": "sk-a", "provider/openai": "sk-o"})
	if err != nil || env["ANTHROPIC_API_KEY"] != "sk-a" || len(env) != 1 {
		t.Fatalf("claude env %v %v", env, err)
	}
	if env, _ = Preflight(model.KindClaudeCode, spec, nil); len(env) != 0 {
		t.Fatalf("no stored key must mean no env: %v", env)
	}
	if env, _ = Preflight(model.KindCodex, spec, map[string]string{"provider/openai": "sk-o"}); env["OPENAI_API_KEY"] != "sk-o" || len(env) != 1 {
		t.Fatalf("codex env %v", env)
	}
	byok := model.ManagedSpec{Access: model.AccessEdit, Provider: "openai", Model: "m"}
	if _, err := Preflight(model.KindBYOK, byok, nil); err == nil || !strings.Contains(err.Error(), "agentctl provider set openai") {
		t.Fatalf("byok without key: %v", err)
	}
	if _, err := Preflight(model.KindBYOK, byok, map[string]string{"provider/openai": "sk"}); !errors.Is(err, ErrNotBuilt) {
		t.Fatalf("byok with key: %v", err)
	}
}

func binName(n string) string {
	if runtime.GOOS == "windows" {
		return n + ".exe"
	}
	return n
}

// fakeCLI writes an executable shell script called name on a new PATH.
func fakeCLI(t *testing.T, name, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake CLIs are shell scripts")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestClaudeDriverSessionResume(t *testing.T) {
	logf := filepath.Join(t.TempDir(), "calls")
	fakeCLI(t, "claude", `
printf '%s\n' "$*" >> "$FAKE_LOG"
in=$(cat)
printf '{"type":"result","is_error":false,"result":"re: %s","session_id":"sess-42"}' "$in"
`)
	dir := t.TempDir()
	cfg := Config{Kind: model.KindClaudeCode, Spec: model.ManagedSpec{Access: model.AccessEdit}, Dir: dir, Workdir: dir, Env: append(os.Environ(), "FAKE_LOG="+logf)}
	d, _ := New(cfg)
	got, err := d.Turn(context.Background(), "-hello")
	if err != nil || got != "re: -hello" {
		t.Fatalf("turn 1 = %q %v", got, err)
	}
	if _, err := d.Turn(context.Background(), "again"); err != nil {
		t.Fatal(err)
	}
	// A new driver (the supervisor restarted) resumes the same session.
	d2, _ := New(cfg)
	if _, err := d2.Turn(context.Background(), "third"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(logf)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 3 || strings.Contains(lines[0], "--resume") || !strings.Contains(lines[1], "--resume sess-42") || !strings.Contains(lines[2], "--resume sess-42") {
		t.Fatalf("calls:\n%s", b)
	}
	if strings.Contains(string(b), "hello") {
		t.Fatal("the prompt must go on stdin, not into argv")
	}
}

func TestClaudeDriverFailures(t *testing.T) {
	fakeCLI(t, "claude", `
case "$(cat)" in
  err) echo '{"type":"result","is_error":true,"subtype":"error_max_turns","result":"ran out","session_id":"s"}';;
  junk) echo not json;;
  exit) echo boom >&2; exit 3;;
esac
`)
	dir := t.TempDir()
	d, _ := New(Config{Kind: model.KindClaudeCode, Spec: model.ManagedSpec{Access: model.AccessRead}, Dir: dir, Workdir: dir, Env: os.Environ()})
	for _, in := range []string{"err", "junk", "exit"} {
		if _, err := d.Turn(context.Background(), in); err == nil {
			t.Fatalf("%s: no error", in)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "session-id")); err == nil {
		t.Fatal("a failed turn must not save a session")
	}
}

func TestCodexDriver(t *testing.T) {
	logf := filepath.Join(t.TempDir(), "calls")
	fakeCLI(t, "codex", `
printf '%s\n' "$*" >> "$FAKE_LOG"
cat > /dev/null
# find the --output-last-message file
while [ $# -gt 0 ]; do [ "$1" = "--output-last-message" ] && out=$2; shift; done
printf 'codex says hi' > "$out"
echo '{"type":"thread.started","thread_id":"thr_7"}'
`)
	dir := t.TempDir()
	cfg := Config{Kind: model.KindCodex, Spec: model.ManagedSpec{Access: model.AccessRead}, Dir: dir, Workdir: dir, Env: append(os.Environ(), "FAKE_LOG="+logf)}
	d, _ := New(cfg)
	for i := 0; i < 2; i++ {
		got, err := d.Turn(context.Background(), "do it")
		if err != nil || got != "codex says hi" {
			t.Fatalf("turn %d = %q %v", i, got, err)
		}
	}
	b, _ := os.ReadFile(logf)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 || strings.Contains(lines[0], "resume") || !strings.Contains(lines[1], "resume thr_7 -") || !strings.Contains(lines[1], "--sandbox read-only") {
		t.Fatalf("calls:\n%s", b)
	}
}

func TestDriverKilledOnCancel(t *testing.T) {
	pidf := filepath.Join(t.TempDir(), "pid")
	fakeCLI(t, "claude", `echo $$ > "$FAKE_PID"; exec sleep 60`)
	dir := t.TempDir()
	d, _ := New(Config{Kind: model.KindClaudeCode, Spec: model.ManagedSpec{Access: model.AccessEdit}, Dir: dir, Workdir: dir, Env: append(os.Environ(), "FAKE_PID="+pidf)})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := d.Turn(ctx, "x"); done <- err }()
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(pidf); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled turn reported success")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the child outlived the cancelled context")
	}
}

// ---- supervisor against a real control server ----

type env struct {
	url, tok, op string
	chat         *control.Chat
	dir          string
	start        func()
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := newLazyEnv(t)
	e.start()
	return e
}

// newLazyEnv is an env whose server is not running until start is called.
func newLazyEnv(t *testing.T) *env {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("unix sockets")
	}
	dir, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "c.sock")
	e := &env{url: control.URL(sock), chat: &control.Chat{Dir: filepath.Join(dir, "chat")}, dir: dir}
	e.tok, _ = control.NewToken()
	tokens := &control.Tokens{Path: filepath.Join(dir, "t.json")}
	_ = tokens.Set("ag_a", e.tok)
	e.op, _ = control.NewOperatorToken(filepath.Join(dir, control.OperatorTokenFile))
	store := &control.Store{Path: filepath.Join(dir, "hb.json")}
	srv := control.NewServer(sock, tokens, store, nil)
	srv.EnableChat(e.chat, control.HashToken(e.op), func(ref string) (string, error) { return "ag_a", nil })
	var once sync.Once
	e.start = func() {
		once.Do(func() {
			ln, err := srv.Listen()
			if err != nil {
				t.Error(err)
				return
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { _ = srv.Serve(ctx, ln); close(done) }()
			t.Cleanup(func() { cancel(); <-done })
		})
	}
	return e
}

func (e *env) say(t *testing.T, text string) {
	t.Helper()
	if _, err := e.chat.Append("ag_a", control.FromOperator, text); err != nil {
		t.Fatal(err)
	}
}

// agentSays waits for the n-th agent message.
func (e *env) agentSays(t *testing.T, n int) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var got []control.Message
		msgs, _ := e.chat.After("ag_a", "", control.FromAgent)
		got = append(got, msgs...)
		if len(got) >= n {
			return got[n-1].Text
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no agent message #%d", n)
	return ""
}

type fakeDriver struct {
	mu      sync.Mutex
	prompts []string
	fn      func(prompt string) (string, error)
}

func (f *fakeDriver) Turn(ctx context.Context, p string) (string, error) {
	f.mu.Lock()
	f.prompts = append(f.prompts, p)
	f.mu.Unlock()
	return f.fn(p)
}

func (f *fakeDriver) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.prompts...)
}

type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logBuf) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func startSup(t *testing.T, o Options) (stop func() error, lg *logBuf, res <-chan error) {
	t.Helper()
	lg = &logBuf{}
	o.Log = log.New(lg, "", 0)
	if o.Wait == 0 {
		o.Wait = 300 * time.Millisecond
	}
	if o.Heartbeat == 0 {
		o.Heartbeat = 50 * time.Millisecond
	}
	if o.MaxBackoff == 0 {
		o.MaxBackoff = 100 * time.Millisecond
	}
	ctx, cancel := context.WithCancel(context.Background())
	rc, rc2 := make(chan error, 1), make(chan error, 1)
	go func() { err := NewSupervisor(o).Run(ctx); rc <- err; rc2 <- err }()
	res = rc2
	var once sync.Once
	var err error
	stop = func() error {
		once.Do(func() {
			cancel()
			select {
			case err = <-rc:
			case <-time.After(10 * time.Second):
				t.Error("supervisor did not stop")
			}
		})
		return err
	}
	t.Cleanup(func() { _ = stop() })
	return stop, lg, res
}

func TestSupervisorTurns(t *testing.T) {
	e := newEnv(t)
	drv := &fakeDriver{fn: func(p string) (string, error) {
		switch {
		case strings.Contains(p, "explode"):
			return "", errors.New("secret detail sk-12345")
		case strings.Contains(p, "huge"):
			return strings.Repeat("y", 40000), nil
		}
		return "echo: " + p, nil
	}}
	stop, lg, _ := startSup(t, Options{URL: e.url, Token: func() string { return e.tok }, Dir: e.dir, Driver: drv})
	e.say(t, "one")
	if got := e.agentSays(t, 1); got != "echo: one" {
		t.Fatalf("reply = %q", got)
	}
	e.say(t, "explode")
	if got := e.agentSays(t, 2); got != "(turn failed; see agent.log)" {
		t.Fatalf("failure reply = %q", got)
	}
	e.say(t, "huge")
	if got := e.agentSays(t, 3); len(got) > control.MaxText || !strings.Contains(got, "[... cut:") {
		t.Fatalf("huge reply: %d bytes", len(got))
	}
	if calls := drv.got(); len(calls) != 3 {
		t.Fatalf("a failed turn must not be retried: %v", calls)
	}
	if out := lg.String(); !strings.Contains(out, "secret detail") {
		t.Fatalf("details belong in the log: %q", out)
	}
	msgs, _ := e.chat.After("ag_a", "", control.FromAgent)
	for _, m := range msgs {
		if strings.Contains(m.Text, "secret detail") {
			t.Fatal("failure details leaked into the chat")
		}
	}
	if err := stop(); err != nil {
		t.Fatalf("clean stop = %v", err)
	}
}

func TestSupervisorJoinsMessagesAndHeartbeats(t *testing.T) {
	e := newEnv(t)
	release := make(chan struct{})
	first := true
	drv := &fakeDriver{}
	drv.fn = func(p string) (string, error) {
		if first {
			first = false
			<-release // hold the first turn so the next two arrive together
		}
		return "done " + p, nil
	}
	_, _, _ = startSup(t, Options{URL: e.url, Token: func() string { return e.tok }, Dir: e.dir, Driver: drv})
	e.say(t, "a")
	for len(drv.got()) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	// While the turn runs the agent clocks in as working.
	st := &control.Store{Path: filepath.Join(e.dir, "hb.json")}
	deadline := time.Now().Add(5 * time.Second)
	for {
		hbs, _ := st.All()
		if hbs["ag_a"].State == control.StateWorking {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("never working: %+v", hbs)
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.say(t, "b")
	e.say(t, "c")
	close(release)
	e.agentSays(t, 1)
	if got := e.agentSays(t, 2); got != "done b\n\nc" {
		t.Fatalf("joined reply = %q", got)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		hbs, _ := st.All()
		if hbs["ag_a"].State == control.StateIdle {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never idle again")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestSupervisorFirstTaskOnce(t *testing.T) {
	e := newEnv(t)
	drv := &fakeDriver{fn: func(p string) (string, error) { return "did " + p, nil }}
	o := Options{URL: e.url, Token: func() string { return e.tok }, Dir: e.dir, Driver: drv, Task: "the task"}
	stop, _, _ := startSup(t, o)
	if got := e.agentSays(t, 1); got != "did the task" {
		t.Fatalf("task reply = %q", got)
	}
	_ = stop()
	time.Sleep(300 * time.Millisecond) // let serve notice the old long poll is gone, or it takes the next message
	// A restart does not run it again.
	stop2, _, _ := startSup(t, o)
	e.say(t, "next")
	if got := e.agentSays(t, 2); got != "did next" {
		t.Fatalf("after restart = %q", got)
	}
	_ = stop2()
	if calls := drv.got(); len(calls) != 2 {
		t.Fatalf("calls = %v", calls)
	}
}

func TestSupervisorWaitsForServer(t *testing.T) {
	e := newLazyEnv(t) // serve is not running yet
	drv := &fakeDriver{fn: func(p string) (string, error) { return "ok " + p, nil }}
	_, lg, _ := startSup(t, Options{URL: e.url, Token: func() string { return e.tok }, Dir: e.dir, Driver: drv, Wait: 100 * time.Millisecond})
	time.Sleep(800 * time.Millisecond)
	if n := strings.Count(lg.String(), "not reachable"); n != 1 {
		t.Fatalf("unreachable server logged %d times:\n%s", n, lg.String())
	}
	e.start()
	e.say(t, "late")
	if got := e.agentSays(t, 1); got != "ok late" {
		t.Fatalf("reply = %q", got)
	}
	if !strings.Contains(lg.String(), "reachable again") {
		t.Fatalf("no recovery note:\n%s", lg.String())
	}
}

func TestSupervisorExitsOnRejectedToken(t *testing.T) {
	e := newEnv(t)
	drv := &fakeDriver{fn: func(p string) (string, error) { return "x", nil }}
	_, _, res := startSup(t, Options{URL: e.url, Token: func() string { return "wrong-token" }, Dir: e.dir, Driver: drv})
	select {
	case err := <-res:
		if !errors.Is(err, control.ErrUnauthorized) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still running with a rejected token")
	}
}
