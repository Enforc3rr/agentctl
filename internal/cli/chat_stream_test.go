package cli

import (
	"bytes"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func fakeTTY(t *testing.T, tty bool) {
	t.Helper()
	old := writerIsTTY
	writerIsTTY = func(io.Writer) bool { return tty }
	t.Cleanup(func() { writerIsTTY = old })
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestLivePrinter(t *testing.T) {
	var b bytes.Buffer
	p := &livePrinter{out: &b, indent: "  ", head: func() string { return "alpha: " }}
	p.update("  Hel")
	p.update("Hello wor") // grows
	p.update("Hello wor") // same: nothing
	p.update("Hello world  \n")
	if b.String() != "alpha: Hello world" { // trailing space is held back
		t.Fatalf("live = %q", b.String())
	}
	if !p.finish("Hello world, done.\nBye") {
		t.Fatal("final not accepted")
	}
	if b.String() != "alpha: Hello world, done.\n  Bye\n" {
		t.Fatalf("after final = %q", b.String())
	}
	// text that starts over ends the line and begins a new one
	b.Reset()
	p.update("first try")
	p.update("second")
	if b.String() != "alpha: first try\nalpha: second" {
		t.Fatalf("restart = %q", b.String())
	}
	// a final that is not what was shown ends the line; the caller prints it
	b.Reset()
	if p.finish("something else") || b.String() != "\n" {
		t.Fatalf("mismatch: %q", b.String())
	}
	// nothing shown: not handled, nothing printed
	b.Reset()
	if p.finish("x") || b.String() != "" {
		t.Fatalf("nothing shown: %q", b.String())
	}
	// another message printed mid-reply: the line is broken and the reply goes on below it
	b.Reset()
	p.update("part one")
	p.breakLine()
	p.update("part one and two")
	if b.String() != "alpha: part one\n   and two" && b.String() != "alpha: part one\n   "+" and two" {
		t.Fatalf("broken line = %q", b.String())
	}
	if !p.finish("part one and two!") || !strings.HasSuffix(b.String(), "!\n") {
		t.Fatalf("after break = %q", b.String())
	}
	// an aborted reply (expired) ends its line
	b.Reset()
	p.update("lost")
	p.abort()
	if !strings.HasSuffix(b.String(), "lost\n") {
		t.Fatalf("abort: %q", b.String())
	}
}

// agentStreams answers the next operator message: first piece, a wait until
// the operator's screen shows it (proving the text came before the end), the
// rest, then the final message.
func agentStreams(t *testing.T, r *chatRig, seen func() bool, pieces ...string) {
	t.Helper()
	go func() {
		for i := 0; i < 500; i++ {
			if m, _ := r.chat.After(r.id, "", control.FromOperator); len(m) > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		send := func(req control.Request) { _ = control.Send(r.url, r.agTok, req, 5*time.Second) }
		var all strings.Builder
		for i, p := range pieces {
			all.WriteString(p)
			send(control.Request{Type: "chat.delta", Stream: "st1", Text: p})
			if i == 0 && seen != nil {
				for j := 0; j < 300 && !seen(); j++ {
					time.Sleep(10 * time.Millisecond)
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		send(control.Request{Type: "send", Stream: "st1", Text: all.String()})
	}()
}

func TestChatWaitPrintsLiveOnATerminalOnly(t *testing.T) {
	// On a terminal: the text is on screen before the final message, once.
	r := chatSetup(t)
	fakeTTY(t, true)
	out := &syncBuf{}
	agentStreams(t, r, func() bool { return strings.Contains(out.String(), "Hello") }, "Hello wor", "ld, ", "done.")
	root := NewRoot()
	root.SetOut(out)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"--yes", "chat", "alpha", "-m", "hi", "--wait", "10s"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if out.String() != "Hello world, done.\n" {
		t.Fatalf("tty output = %q", out.String())
	}
	if m, _ := r.chat.After(r.id, "", control.FromAgent); len(m) != 1 {
		t.Fatalf("stored = %+v", m)
	}
}

func TestChatWaitNonTTYAndJSONPrintOnlyFinalMessages(t *testing.T) {
	for _, args := range [][]string{{"chat", "alpha", "-m", "hi", "--wait", "10s"}, {"--json", "chat", "alpha", "-m", "hi", "--wait", "10s"}} {
		r := chatSetup(t)
		fakeTTY(t, args[0] == "--json") // --json wins even on a terminal
		out := &syncBuf{}
		var midway string
		var once sync.Once
		agentStreams(t, r, func() bool {
			once.Do(func() { time.Sleep(300 * time.Millisecond); midway = out.String() })
			return true
		}, "Hello wor", "ld")
		root := NewRoot()
		root.SetOut(out)
		root.SetErr(&bytes.Buffer{})
		root.SetArgs(append([]string{"--yes"}, args...))
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		want := "Hello world\n"
		if args[0] == "--json" {
			want = "{\n  \"replies\": [\n    \"Hello world\"\n  ]\n}\n"
		}
		if midway != "" || out.String() != want {
			t.Fatalf("%v: midway %q, output %q", args, midway, out.String())
		}
	}
}

func TestChatInteractiveShowsTheReplyGrowing(t *testing.T) {
	r := chatSetup(t)
	fakeTTY(t, true)
	pr, pw := io.Pipe()
	out := &syncBuf{}
	root := NewRoot()
	root.SetOut(out)
	root.SetErr(&bytes.Buffer{})
	root.SetIn(pr)
	root.SetArgs([]string{"chat", "alpha"})
	done := make(chan error, 1)
	go func() { done <- root.Execute() }()
	agentStreams(t, r, func() bool { return strings.Contains(out.String(), "alpha: Working") }, "Working on", " it.\nLine two")
	_, _ = pw.Write([]byte("status?\n"))
	waitFor(t, "the final message", func() bool {
		m, _ := r.chat.After(r.id, "", control.FromAgent)
		return len(m) == 1
	})
	waitFor(t, "the line to be finished", func() bool { return strings.Contains(out.String(), "Line two\n") })
	pw.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if strings.Count(s, "Working on it.") != 1 || !strings.Contains(s, "alpha: Working on it.\n    Line two\n") {
		t.Fatalf("output:\n%s", s)
	}
}

func TestReplyStream(t *testing.T) {
	r := chatSetup(t)
	t.Setenv("AGENTCTL_CONTROL_URL", r.url)
	t.Setenv("AGENTCTL_AGENT_TOKEN", r.agTok)
	t.Setenv("AGENTCTL_CREDENTIALS_DIR", r.credit)
	pr, pw := io.Pipe()
	root := NewRoot()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetIn(pr)
	root.SetArgs([]string{"reply", "--stream"})
	done := make(chan error, 1)
	go func() { done <- root.Execute() }()
	// "é" is two bytes; the write cuts it in half
	e := []byte("é")
	_, _ = pw.Write(append([]byte("caf"), e[0]))
	waitFor(t, "the first delta", func() bool { return r.chat.Stream(r.id) != nil })
	_, _ = pw.Write(append(e[1:], []byte(" and more\n")...))
	waitFor(t, "the rest of the text", func() bool { s := r.chat.Stream(r.id); return s != nil && s.Text == "café and more\n" })
	if m, _ := r.chat.After(r.id, "", control.FromAgent); len(m) != 0 {
		t.Fatal("stored before the end of input")
	}
	pw.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	m, _ := r.chat.After(r.id, "", control.FromAgent)
	if len(m) != 1 || m[0].Text != "café and more" || r.chat.Stream(r.id) != nil {
		t.Fatalf("final = %+v stream = %+v", m, r.chat.Stream(r.id))
	}
	// arguments: text with --stream is refused; without --stream it is needed
	if _, _, err := run(t, "reply", "--stream", "text"); err == nil {
		t.Fatal("TEXT accepted with --stream")
	}
	if _, _, err := run(t, "reply"); err == nil {
		t.Fatal("reply without text accepted")
	}
	// empty input: the same error as without --stream, nothing stored
	root = NewRoot()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetIn(strings.NewReader("  \n"))
	root.SetArgs([]string{"reply", "--stream"})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty: %v", err)
	}
}

type failingReader struct{ first string }

func (f *failingReader) Read(p []byte) (int, error) {
	if f.first != "" {
		n := copy(p, f.first)
		f.first = f.first[n:]
		return n, nil
	}
	return 0, io.ErrUnexpectedEOF
}

// Whatever happens to the input, a reply that was shown ends with a final message.
func TestReplyStreamAlwaysEndsWithAFinalMessage(t *testing.T) {
	r := chatSetup(t)
	t.Setenv("AGENTCTL_CONTROL_URL", r.url)
	t.Setenv("AGENTCTL_AGENT_TOKEN", r.agTok)
	t.Setenv("AGENTCTL_CREDENTIALS_DIR", r.credit)
	root := NewRoot()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetIn(&failingReader{first: "half an answer"})
	root.SetArgs([]string{"reply", "--stream"})
	if err := root.Execute(); err == nil {
		t.Fatal("a read error was not reported")
	}
	m, _ := r.chat.After(r.id, "", control.FromAgent)
	if len(m) != 1 || !strings.HasPrefix(m[0].Text, "half an answer") || !strings.Contains(m[0].Text, "interrupted") || r.chat.Stream(r.id) != nil {
		t.Fatalf("after a read error: %+v", m)
	}
	// over-long text: the shown text, cut, is the final message, and the error is reported
	root = NewRoot()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetIn(strings.NewReader(strings.Repeat("y", control.MaxText+10)))
	root.SetArgs([]string{"reply", "--stream"})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("long input: %v", err)
	}
	m, _ = r.chat.After(r.id, "", control.FromAgent)
	if len(m) != 2 || len(m[1].Text) > control.MaxText || r.chat.Stream(r.id) != nil {
		t.Fatalf("after over-long input: %d messages", len(m))
	}
}
