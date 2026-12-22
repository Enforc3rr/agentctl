package agentrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
)

func eq(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv\n got: %q\nwant: %q", got, want)
	}
}

func TestClaudeArgs(t *testing.T) {
	eq(t, claudeArgs(model.ManagedSpec{Access: model.AccessRead, Model: "opus"}, "/w", "", false), []string{
		"-p", "--output-format", "json", "--setting-sources", "user",
		"--restricted", "--tools=Read,Grep,Glob", "--permission-mode", "dontAsk",
		"--allowedTools=Read(//w/**),Grep,Glob", "--model", "opus"})
	eq(t, claudeArgs(model.ManagedSpec{Access: model.AccessEdit}, "/w", "u1", true), []string{
		"-p", "--output-format", "json", "--setting-sources", "user",
		"--restricted", "--permission-mode", "acceptEdits", "--session-id", "u1"})
	eq(t, claudeArgs(model.ManagedSpec{Access: model.AccessEdit}, "/w", "s1", false), []string{
		"-p", "--output-format", "json", "--setting-sources", "user",
		"--restricted", "--permission-mode", "acceptEdits", "--resume", "s1"})
	eq(t, claudeArgs(model.ManagedSpec{Access: model.AccessFull, ExtraArgs: []string{"--verbose", "--max-turns", "3"}}, "/w", "", false), []string{
		"-p", "--output-format", "json", "--setting-sources", "user",
		"--dangerously-skip-permissions", "--verbose", "--max-turns", "3"})
}

func TestCodexArgs(t *testing.T) {
	head := []string{"exec", "--skip-git-repo-check", "--json", "--output-last-message", "/o"}
	eq(t, codexArgs(model.ManagedSpec{Access: model.AccessRead}, "", "/o"), append(append([]string{}, head...), "--sandbox", "read-only", "-"))
	eq(t, codexArgs(model.ManagedSpec{Access: model.AccessEdit, Model: "m", ExtraArgs: []string{"--x"}}, "thr", "/o"),
		append(append([]string{}, head...), "--sandbox", "workspace-write", "--ask-for-approval", "never", "--model", "m", "--x", "resume", "thr", "-"))
	eq(t, codexArgs(model.ManagedSpec{Access: model.AccessFull}, "", "/o"), append(append([]string{}, head...), "--dangerously-bypass-approvals-and-sandbox", "-"))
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
	if env, _ = Preflight(model.KindCodex, spec, map[string]string{"provider/openai": "sk-o"}); env["OPENAI_API_KEY"] != "sk-o" || env["CODEX_API_KEY"] != "sk-o" || len(env) != 2 {
		t.Fatalf("codex env %v", env)
	}
	byok := model.ManagedSpec{Access: model.AccessEdit, Provider: "openai", Model: "m"}
	if _, err := Preflight(model.KindBYOK, byok, nil); err == nil || !strings.Contains(err.Error(), "agentctl provider set openai") {
		t.Fatalf("byok without key: %v", err)
	}
	if env, err := Preflight(model.KindBYOK, byok, map[string]string{"provider/openai": "sk"}); err != nil || env["AGENTCTL_LLM_API_KEY"] != "sk" || len(env) != 1 {
		t.Fatalf("byok with key: %v %v", env, err)
	}
	if _, err := Preflight(model.KindBYOK, model.ManagedSpec{Provider: "openai"}, map[string]string{"provider/openai": "sk"}); err == nil || !strings.Contains(err.Error(), "--model") {
		t.Fatalf("openai without a model: %v", err)
	}
	if _, err := Preflight(model.KindBYOK, model.ManagedSpec{Provider: "anthropic"}, map[string]string{"provider/anthropic": "sk"}); err != nil {
		t.Fatalf("anthropic has a default model: %v", err)
	}
	if _, err := Preflight(model.KindBYOK, model.ManagedSpec{Provider: "anthropic", BaseURL: "http://evil.example/v1"}, map[string]string{"provider/anthropic": "sk"}); err == nil {
		t.Fatal("plain http to a remote host accepted")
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
	if len(lines) != 3 || strings.Contains(lines[0], "--resume") || !strings.Contains(lines[0], "--session-id ") || !strings.Contains(lines[1], "--resume sess-42") || !strings.Contains(lines[2], "--resume sess-42") {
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
}

func TestCodexDriver(t *testing.T) {
	logf := filepath.Join(t.TempDir(), "calls")
	fakeCLI(t, "codex", `
printf '%s\n' "$*" >> "$FAKE_LOG"
cat > /dev/null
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

func TestCodexNeverResumesLast(t *testing.T) {
	logf := filepath.Join(t.TempDir(), "calls")
	fakeCLI(t, "codex", `
printf '%s\n' "$*" >> "$FAKE_LOG"
cat > /dev/null
echo '{"type":"item.completed","item":{"type":"agent_message","text":"no thread id here"}}'
`)
	dir := t.TempDir()
	d, _ := New(Config{Kind: model.KindCodex, Spec: model.ManagedSpec{Access: model.AccessEdit}, Dir: dir, Workdir: dir, Env: append(os.Environ(), "FAKE_LOG="+logf)})
	for i := 0; i < 2; i++ {
		if got, err := d.Turn(context.Background(), "x"); err != nil || got != "no thread id here" {
			t.Fatalf("%q %v", got, err)
		}
	}
	if b, _ := os.ReadFile(logf); strings.Contains(string(b), "resume") || strings.Contains(string(b), "--last") {
		t.Fatalf("resumed without an id:\n%s", b)
	}
}

func TestLostSessionRetriedOnce(t *testing.T) {
	logf := filepath.Join(t.TempDir(), "calls")
	fakeCLI(t, "claude", `
printf '%s\n' "$*" >> "$FAKE_LOG"
cat > /dev/null
case "$*" in
  *--resume\ old-id*) echo "No conversation found with session ID: old-id" >&2; exit 1;;
esac
echo '{"type":"result","is_error":false,"result":"fresh ok","session_id":"new-id"}'
`)
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "session-id"), []byte("old-id\n"), 0o600)
	var notes []string
	d, _ := New(Config{Kind: model.KindClaudeCode, Spec: model.ManagedSpec{Access: model.AccessEdit}, Dir: dir, Workdir: dir,
		Env: append(os.Environ(), "FAKE_LOG="+logf), Log: func(f string, a ...any) { notes = append(notes, fmt.Sprintf(f, a...)) }})
	got, err := d.Turn(context.Background(), "hi")
	if err != nil || got != "fresh ok" {
		t.Fatalf("%q %v", got, err)
	}
	b, _ := os.ReadFile(logf)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "--resume old-id") || !strings.Contains(lines[1], "--session-id ") || strings.Contains(lines[1], "old-id") {
		t.Fatalf("calls:\n%s", b)
	}
	if id, _ := os.ReadFile(filepath.Join(dir, "session-id")); strings.TrimSpace(string(id)) != "new-id" {
		t.Fatalf("session id now %q", id)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "old-id") {
		t.Fatalf("log notes: %v", notes)
	}
}

func readPID(t *testing.T, p string) int {
	t.Helper()
	for i := 0; i < 200; i++ {
		if b, err := os.ReadFile(p); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				return n
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("no pid in %s", p)
	return 0
}

func TestDriverKillsChildAndGrandchildOnCancel(t *testing.T) {
	d0 := t.TempDir()
	pidf, gpidf := filepath.Join(d0, "pid"), filepath.Join(d0, "gpid")
	fakeCLI(t, "claude", `echo $$ > "$FAKE_PID"; sleep 300 & echo $! > "$FAKE_GPID"; wait`)
	dir := t.TempDir()
	d, _ := New(Config{Kind: model.KindClaudeCode, Spec: model.ManagedSpec{Access: model.AccessEdit}, Dir: dir, Workdir: dir,
		Env: append(os.Environ(), "FAKE_PID="+pidf, "FAKE_GPID="+gpidf)})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := d.Turn(ctx, "x"); done <- err }()
	pid, gpid := readPID(t, pidf), readPID(t, gpidf)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled turn reported success")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Turn did not return after cancel")
	}
	// Decide once per process (see TestRunCommandTimeoutKillsGrandchild).
	cg, gg := false, false
	for i := 0; i < 100 && !(cg && gg); i++ {
		if !cg {
			cg = gone(pid)
		}
		if !gg {
			gg = gone(gpid)
		}
		if !(cg && gg) {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if !cg || !gg {
		t.Fatalf("child %d gone=%v, grandchild %d gone=%v", pid, cg, gpid, gg)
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
	sup *Supervisor // the one startSup made
	mu  sync.Mutex
	b   bytes.Buffer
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
	lg.sup = NewSupervisor(o)
	go func() { err := lg.sup.Run(ctx); rc <- err; rc2 <- err }()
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

func TestSupervisorSpoolsRepliesWhileServeIsDown(t *testing.T) {
	e := newEnv(t)
	// A URL that works for recv but not for send is not possible, so start
	// with the server up, then swap the URL to a dead socket for the reply.
	var mu sync.Mutex
	url := e.url
	dead := control.URL(filepath.Join(e.dir, "dead.sock"))
	drv := &fakeDriver{fn: func(p string) (string, error) {
		mu.Lock()
		url = dead // serve "goes down" while the turn runs
		mu.Unlock()
		return "answer to " + p, nil
	}}
	lg := &logBuf{}
	o := Options{Token: func() string { return e.tok }, Dir: e.dir, Driver: drv, Log: log.New(lg, "", 0),
		Wait: 200 * time.Millisecond, Heartbeat: time.Hour, MaxBackoff: 50 * time.Millisecond}
	o.URL = e.url
	// The supervisor reads Options.URL once, so drive it through a proxy type.
	s := NewSupervisor(o)
	s.urlFn = func() string { mu.Lock(); defer mu.Unlock(); return url }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	defer func() { cancel(); <-done }()
	e.say(t, "one")
	deadline := time.Now().Add(5 * time.Second)
	for s.spoolLen() == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("reply not spooled:\n%s", lg.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if fi, err := os.Stat(s.spoolPath()); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
		t.Fatalf("spool file: %v %v", fi, err)
	}
	mu.Lock()
	url = e.url // serve is back
	mu.Unlock()
	if got := e.agentSays(t, 1); got != "answer to one" {
		t.Fatalf("spooled reply = %q", got)
	}
	// The reply is visible before the supervisor rewrites the spool file.
	for deadline := time.Now().Add(5 * time.Second); s.spoolLen() != 0; {
		if time.Now().After(deadline) {
			t.Fatal("spool not emptied")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDockerKey(t *testing.T) {
	sec := map[string]string{"provider/openai": "k1"}
	if k, err := DockerKey(model.KindBYOK, model.ManagedSpec{Provider: "openai", Model: "m"}, sec, ""); err != nil || k != "k1" {
		t.Fatalf("byok: %q %v", k, err)
	}
	if k, err := DockerKey(model.KindCodex, model.ManagedSpec{}, sec, ""); err != nil || k != "k1" {
		t.Fatalf("codex: %q %v", k, err)
	}
	if _, err := DockerKey(model.KindClaudeCode, model.ManagedSpec{}, sec, ""); err == nil || !strings.Contains(err.Error(), "anthropic") || !strings.Contains(err.Error(), "~/.claude") {
		t.Fatalf("claude without key: %v", err)
	}
	if _, err := DockerKey(model.KindBYOK, model.ManagedSpec{Provider: "anthropic"}, sec, ""); err == nil {
		t.Fatal("byok anthropic without key accepted")
	}
	if got := KeyEnv(model.KindCodex, "k", ""); len(got) != 2 || got[0] != "OPENAI_API_KEY=k" || got[1] != "CODEX_API_KEY=k" {
		t.Fatalf("codex env %v", got)
	}
	if got := KeyEnv(model.KindBYOK, "k", ""); got != nil {
		t.Fatalf("byok env %v", got)
	}
	p := filepath.Join(t.TempDir(), "k")
	os.WriteFile(p, []byte(" secret \n"), 0o600)
	if k, err := ReadKeyFile(p); err != nil || k != "secret" {
		t.Fatalf("read: %q %v", k, err)
	}
	if _, err := os.Stat(p); err == nil {
		t.Fatal("the key file must be deleted once read")
	}
	if _, err := ReadKeyFile(p); err == nil || !strings.Contains(err.Error(), "agentctl agent start") {
		t.Fatalf("a second read must fail and say how to restart: %v", err)
	}
	os.WriteFile(p, []byte("\n"), 0o600)
	if _, err := ReadKeyFile(p); err == nil {
		t.Fatal("empty key file accepted")
	}
}

func TestHardenProcessClearsDumpable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("prctl is Linux only")
	}
	if Dumpable() != 1 {
		t.Skip("the test process is not dumpable to begin with")
	}
	t.Cleanup(func() { syscallSetDumpable(1) })
	if err := HardenProcess(); err != nil {
		t.Fatal(err)
	}
	if got := Dumpable(); got != 0 {
		t.Fatalf("PR_GET_DUMPABLE = %d after HardenProcess, want 0", got)
	}
}

func TestClaudeTokenInContainer(t *testing.T) {
	sec := map[string]string{model.ClaudeTokenSecret: "tok1", model.ProviderSecret(model.ProviderAnthropic): "key1"}
	// both stored and no choice: neither silently wins
	if k, err := DockerKey(model.KindClaudeCode, model.ManagedSpec{}, sec, ""); err == nil || k != "" || !strings.Contains(err.Error(), "claude token use") {
		t.Fatalf("both stored, no choice: %q %v", k, err)
	}
	k, err := DockerKey(model.KindClaudeCode, model.ManagedSpec{}, sec, SignInSubscription)
	if err != nil || k != "tok1" || DockerKeyKind(model.KindClaudeCode, sec, SignInSubscription) != KeyKindOAuth {
		t.Fatalf("chosen subscription: %q %v", k, err)
	}
	if k, err := DockerKey(model.KindClaudeCode, model.ManagedSpec{}, sec, SignInAPIKey); err != nil || k != "key1" || DockerKeyKind(model.KindClaudeCode, sec, SignInAPIKey) != "" {
		t.Fatalf("chosen api key: %q %v", k, err)
	}
	// the recorded choice is never swapped for the other credential: a missing
	// one is an error that says what to do
	if k, err := DockerKey(model.KindClaudeCode, model.ManagedSpec{}, map[string]string{model.ProviderSecret(model.ProviderAnthropic): "key1"}, SignInSubscription); err == nil || k != "" || !strings.Contains(err.Error(), "claude token set") || !strings.Contains(err.Error(), "claude token use apikey") {
		t.Fatalf("chosen subscription, only a key stored: %q %v", k, err)
	}
	if k, err := DockerKey(model.KindClaudeCode, model.ManagedSpec{}, map[string]string{model.ClaudeTokenSecret: "tok1"}, SignInAPIKey); err == nil || k != "" || !strings.Contains(err.Error(), "provider set anthropic") {
		t.Fatalf("chosen api key, only a token stored: %q %v", k, err)
	}
	// only a token stored: it is used, no choice needed
	only := map[string]string{model.ClaudeTokenSecret: "tok1"}
	if k, err := DockerKey(model.KindClaudeCode, model.ManagedSpec{}, only, ""); err != nil || k != "tok1" {
		t.Fatalf("token only: %q %v", k, err)
	}
	// codex and byok never use it
	if k, _ := DockerKey(model.KindBYOK, model.ManagedSpec{Provider: "anthropic", Model: "m"}, sec, ""); k != "key1" {
		t.Fatalf("byok: %q", k)
	}
	if DockerKeyKind(model.KindCodex, sec, "") != "" || DockerKeyKind(model.KindClaudeCode, map[string]string{"provider/anthropic": "k"}, "") != "" {
		t.Fatal("kind")
	}
	// exactly one variable, never both
	env := KeyEnv(model.KindClaudeCode, "tok1", KeyKindOAuth)
	if len(env) != 1 || env[0] != "CLAUDE_CODE_OAUTH_TOKEN=tok1" {
		t.Fatalf("%v", env)
	}
	if env := KeyEnv(model.KindClaudeCode, "key1", ""); len(env) != 1 || env[0] != "ANTHROPIC_API_KEY=key1" {
		t.Fatalf("%v", env)
	}
	if _, err := DockerKey(model.KindClaudeCode, model.ManagedSpec{}, nil, ""); err == nil || !strings.Contains(err.Error(), "agentctl claude token set") {
		t.Fatalf("hint: %v", err)
	}
}

// claude --bare reads only ANTHROPIC_API_KEY and never the OAuth token, so
// the driver must not pass it (checked against `claude --help` 2.1.354).
func TestClaudeArgsDoNotDisableTokenAuth(t *testing.T) {
	for _, access := range []string{model.AccessRead, model.AccessEdit, model.AccessFull} {
		for _, stream := range []bool{false, true} {
			for _, a := range claudeArgsTool(model.ManagedSpec{Access: access}, "/w", "sid", true, stream, "/x/agentctl", "/d", "h") {
				if a == "--bare" || strings.HasPrefix(a, "--bare=") {
					t.Fatalf("--bare disables the subscription token: %v", a)
				}
			}
		}
	}
}

// Only the CLI's error is classified: a reply that quotes a phrase is not.
func TestSupervisorReportsOnlyErrorsNotReplies(t *testing.T) {
	e := newEnv(t)
	drv := &fakeDriver{fn: func(p string) (string, error) {
		if p == "quote" {
			return "the docs say: Please run /login, and You've hit your limit", nil
		}
		return "", errors.New("claude: error result \"error\": You've hit your session limit")
	}}
	o := Options{URL: e.url, Token: func() string { return e.tok }, Dir: e.dir, Driver: drv, FailureKey: "k"}
	stop, _, _ := startSup(t, o)
	defer stop()
	e.say(t, "quote")
	e.agentSays(t, 1)
	if r := ReadFailure(e.dir); !r.At.IsZero() {
		t.Fatalf("a normal reply was classified: %+v", r)
	}
	e.say(t, "fail")
	e.agentSays(t, 2)
	r := ReadFailure(e.dir)
	if f, ok := r.Failure("k"); !ok || f.Kind != "usage" {
		t.Fatalf("a CLI error must be reported: %+v", r)
	}
	if _, ok := r.Failure("other key"); ok {
		t.Fatal("verified with the wrong key")
	}
}
