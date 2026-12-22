package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

type chatRig struct {
	a      *app.App
	chat   *control.Chat
	id     string
	url    string
	agTok  string
	stop   func()
	credit string
}

// chatSetup makes a workspace in a short path (socket paths are limited),
// one agent "alpha", and a running control server with chat enabled.
func chatSetup(t *testing.T) *chatRig {
	t.Helper()
	dir, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(dir, "id.txt"))
	t.Setenv("AGENTCTL_CACHE_DIR", filepath.Join(dir, "cache"))
	ws := filepath.Join(dir, "w")
	if _, err := workspace.Init(ws, "test", "tester"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTCTL_WORKSPACE", ws)
	if _, _, err := run(t, "agent", "create", "alpha", "--runtime", "none"); err != nil {
		t.Fatal(err)
	}
	a, err := app.Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.Load()
	r := &chatRig{a: a, id: st.Agents[0].ID, url: control.URL(a.ControlSocket())}
	r.agTok, _ = control.NewToken()
	if err := a.ControlTokens().Set(r.id, r.agTok); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(a.WS.LocalPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	srv := control.NewServer(a.ControlSocket(), a.ControlTokens(), a.HeartbeatStore(), nil)
	ln, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	op, err := control.NewOperatorToken(a.OperatorTokenPath())
	if err != nil {
		t.Fatal(err)
	}
	r.chat = a.ChatStore()
	srv.EnableChat(r.chat, control.HashToken(op), a.ResolveAgentID)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = srv.Serve(ctx, ln); close(done) }()
	var once bool
	r.stop = func() {
		if !once {
			once = true
			cancel()
			<-done
		}
	}
	t.Cleanup(r.stop)
	r.credit = filepath.Join(dir, "cred")
	_ = os.MkdirAll(r.credit, 0o700)
	return r
}

func TestChatMessageWait(t *testing.T) {
	r := chatSetup(t)
	// A tiny echo agent.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		after := ""
		for ctx.Err() == nil {
			resp, err := control.Do(ctx, r.url, control.Request{Type: "recv", Token: r.agTok, After: after, Wait: "5s"}, 10*time.Second)
			if err != nil || resp.Messages == nil {
				continue
			}
			for _, m := range *resp.Messages {
				after = m.ID
				_ = control.Send(r.url, r.agTok, control.Request{Type: "send", Text: "echo: " + m.Text}, 5*time.Second)
			}
		}
	}()
	out, _, err := run(t, "chat", "alpha", "-m", "hello", "--wait", "10s")
	if err != nil || out != "echo: hello\n" {
		t.Fatalf("out = %q err = %v", out, err)
	}
	// by id too, and -m without --wait prints nothing
	if out, _, err := run(t, "chat", r.id, "-m", "again"); err != nil || out != "" {
		t.Fatalf("no wait: %q %v", out, err)
	}
	// no one answers: a clear error
	cancel()
	time.Sleep(50 * time.Millisecond)
	if _, _, err := run(t, "chat", "alpha", "-m", "anyone?", "--wait", "300ms"); err == nil || !strings.Contains(err.Error(), "no reply") {
		t.Fatalf("timeout: %v", err)
	}
	if _, _, err := run(t, "chat", "ghost", "-m", "x"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unknown agent: %v", err)
	}
	if _, _, err := run(t, "chat", "alpha", "-m", ""); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("-m \"\": %v", err)
	}
	if _, _, err := run(t, "chat", "alpha", "-m", strings.Repeat("x", control.MaxText+1)); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("too long: %v", err)
	}
	// serve not running
	r.stop()
	_ = os.Remove(r.a.OperatorTokenPath())
	if _, _, err := run(t, "chat", "alpha", "-m", "x"); err == nil || !strings.Contains(err.Error(), "agentctl serve") {
		t.Fatalf("serve down: %v", err)
	}
}

func TestChatInteractive(t *testing.T) {
	r := chatSetup(t)
	_, _ = r.chat.Append(r.id, control.FromOperator, "earlier question")
	_, _ = r.chat.Append(r.id, control.FromAgent, "earlier answer")
	pr, pw, _ := os.Pipe()
	var out bytes.Buffer
	root := NewRoot()
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	root.SetIn(pr)
	root.SetArgs([]string{"chat", "alpha"})
	done := make(chan error, 1)
	go func() { done <- root.Execute() }()
	_, _ = pw.WriteString("hi there\n")
	// the operator line reaches the store; the agent answers
	for i := 0; i < 500; i++ {
		if m, _ := r.chat.After(r.id, "2", control.FromOperator); len(m) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, _ = r.chat.Append(r.id, control.FromAgent, "live reply")
	time.Sleep(300 * time.Millisecond)
	pw.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"you: earlier question", "alpha: earlier answer", "alpha: live reply"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in %q", want, s)
		}
	}
	if strings.Contains(s, "you: hi there") {
		t.Errorf("own line echoed back: %q", s)
	}
}

func TestInboxAndReply(t *testing.T) {
	r := chatSetup(t)
	t.Setenv("AGENTCTL_CONTROL_URL", r.url)
	t.Setenv("AGENTCTL_AGENT_TOKEN", r.agTok)
	t.Setenv("AGENTCTL_CREDENTIALS_DIR", r.credit)
	cs := r.chat
	if out, _, err := run(t, "inbox"); err != nil || out != "" {
		t.Fatalf("empty inbox: %q %v", out, err)
	}
	_, _ = cs.Append(r.id, control.FromOperator, "one")
	_, _ = cs.Append(r.id, control.FromAgent, "my own")
	_, _ = cs.Append(r.id, control.FromOperator, "two\nlines")
	out, _, err := run(t, "inbox")
	if err != nil || out != "one\n\ntwo\nlines\n" {
		t.Fatalf("inbox = %q %v", out, err)
	}
	if out, _, _ := run(t, "inbox"); out != "" {
		t.Fatalf("messages repeated: %q", out)
	}
	// A refresh, stop or unbind wipes the credentials folder: nothing old
	// may come back, because no cursor lives there.
	_ = os.RemoveAll(r.credit)
	_ = os.MkdirAll(r.credit, 0o700)
	if out, _, _ := run(t, "inbox"); out != "" {
		t.Fatalf("replayed after the credentials folder was wiped: %q", out)
	}
	if left, _ := filepath.Glob(filepath.Join(r.credit, "*")); len(left) != 0 {
		t.Fatalf("inbox wrote into the credentials folder: %v", left)
	}
	// --wait wakes on a new message; --json prints objects
	go func() {
		time.Sleep(100 * time.Millisecond)
		_, _ = cs.Append(r.id, control.FromOperator, "three")
	}()
	out, _, err = run(t, "--json", "inbox", "--wait", "10s")
	if err != nil || !strings.Contains(out, `"id":"4"`) || !strings.Contains(out, `"text":"three"`) {
		t.Fatalf("json inbox = %q %v", out, err)
	}
	if _, _, err := run(t, "inbox", "--wait", "31s"); err == nil {
		t.Fatal("wait over 30s accepted")
	}
	// reply: argument and stdin
	if _, _, err := run(t, "reply", "done"); err != nil {
		t.Fatal(err)
	}
	var o bytes.Buffer
	root := NewRoot()
	root.SetOut(&o)
	root.SetErr(&o)
	root.SetIn(strings.NewReader("from stdin\nline 2\n"))
	root.SetArgs([]string{"reply", "-"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	// too long on stdin: a clear error, nothing sent
	root = NewRoot()
	root.SetOut(&o)
	root.SetErr(&o)
	root.SetIn(strings.NewReader(strings.Repeat("y", control.MaxText+10)))
	root.SetArgs([]string{"reply", "-"})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("long stdin: %v", err)
	}
	msgs, _ := cs.After(r.id, "4", control.FromAgent)
	if len(msgs) != 2 || msgs[0].Text != "done" || msgs[1].Text != "from stdin\nline 2" {
		t.Fatalf("replies = %+v", msgs)
	}
	// outside an agent
	t.Setenv("AGENTCTL_CONTROL_URL", "")
	if _, _, err := run(t, "reply", "x"); err == nil || !strings.Contains(err.Error(), "AGENTCTL_CONTROL_URL") {
		t.Fatalf("no env: %v", err)
	}
	t.Setenv("AGENTCTL_CONTROL_URL", r.url)
	t.Setenv("AGENTCTL_AGENT_TOKEN", "wrong")
	if _, _, err := run(t, "inbox"); err == nil || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("wrong token: %v", err)
	}
}

func TestChatPipedWaitsForReply(t *testing.T) {
	r := chatSetup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { // answers after a moment
		resp, err := control.Do(ctx, r.url, control.Request{Type: "recv", Token: r.agTok, Wait: "5s"}, 10*time.Second)
		if err == nil && resp.Messages != nil && len(*resp.Messages) > 0 {
			time.Sleep(300 * time.Millisecond)
			_ = control.Send(r.url, r.agTok, control.Request{Type: "send", Text: "pong"}, 5*time.Second)
		}
	}()
	var out bytes.Buffer
	root := NewRoot()
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	root.SetIn(strings.NewReader("ping\n")) // EOF right after the line
	root.SetArgs([]string{"chat", "alpha", "--wait", "10s"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "alpha: pong") {
		t.Fatalf("reply lost: %q", out.String())
	}
	// no answer: leaves after --wait
	start := time.Now()
	root = NewRoot()
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	root.SetIn(strings.NewReader("anyone\n"))
	root.SetArgs([]string{"chat", "alpha", "--wait", "400ms"})
	if err := root.Execute(); err != nil || time.Since(start) < 350*time.Millisecond || time.Since(start) > 5*time.Second {
		t.Fatalf("bounded wait: %v after %v", err, time.Since(start))
	}
}

// An alert from agentctl that arrives while a script waits for a reply is not
// the reply: it goes to stderr, and the reply is still the next agent message.
func TestChatWaitSkipsAlertMessages(t *testing.T) {
	r := chatSetup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		resp, err := control.Do(ctx, r.url, control.Request{Type: "recv", Token: r.agTok, Wait: "5s"}, 10*time.Second)
		if err == nil && resp.Messages != nil && len(*resp.Messages) > 0 {
			_, _ = r.a.ChatCall(ctx, control.Request{Type: "chat.alert", Agent: r.id, Text: "[alert] agentctl: alpha reports alert"}, 0)
			time.Sleep(200 * time.Millisecond)
			_ = control.Send(r.url, r.agTok, control.Request{Type: "send", Text: "pong"}, 5*time.Second)
		}
	}()
	out, errOut, err := run(t, "chat", "alpha", "-m", "ping", "--wait", "10s")
	if err != nil || out != "pong\n" {
		t.Fatalf("out = %q err = %v: the alert was taken for the reply", out, err)
	}
	if !strings.Contains(errOut, "agentctl alert for alpha") {
		t.Fatalf("the alert was not shown on stderr: %q", errOut)
	}
}

func TestFormatMessageShowsAlertsDistinctly(t *testing.T) {
	m := control.Message{From: control.FromAgent, Kind: control.KindAlert, Text: "[alert] x", Time: time.Now()}
	if got := formatMessage("alpha", m); !strings.Contains(got, "agentctl alert for alpha") {
		t.Fatalf("%q", got)
	}
	m.Kind = ""
	if got := formatMessage("alpha", m); strings.Contains(got, "agentctl alert") {
		t.Fatalf("an agent's own message looks like an alert: %q", got)
	}
}
