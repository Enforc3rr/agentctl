package agentcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// serve sends in to a server, waits for one answer per request (a request is
// a line that is not a notification), then closes its input and returns the
// answers.
func serve(t *testing.T, e *runEnv, in string) []map[string]any {
	t.Helper()
	want := 0
	for _, l := range strings.Split(in, "\n") {
		if strings.TrimSpace(l) != "" && !strings.Contains(l, `"method":"notifications/`) {
			want++
		}
	}
	pr, pw := io.Pipe()
	out := &lockedBuf{}
	done := make(chan error, 1)
	go func() { done <- (&Server{Runner: e.r}).Serve(context.Background(), pr, out) }()
	go func() {
		_, _ = pw.Write([]byte(in))
		if !strings.HasSuffix(in, "\n") {
			_ = pw.Close() // an unfinished last line is only read at the end of input
		}
	}()
	deadline := time.Now().Add(20 * time.Second)
	for out.lines() < want && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	_ = pw.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return parseLines(t, out.String())
}

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }
func (l *lockedBuf) lines() int     { return strings.Count(l.String(), "\n") }

func parseLines(t *testing.T, s string) []map[string]any {
	t.Helper()
	var res []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("not JSON: %q", l)
		}
		res = append(res, m)
	}
	return res
}

func errCode(m map[string]any) int {
	e, ok := m["error"].(map[string]any)
	if !ok {
		return 0
	}
	return int(e["code"].(float64))
}

func TestMCPHandshakeListAndCall(t *testing.T) {
	e := newRunEnv(t, "echo VMS")
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"ping"}
{"jsonrpc":"2.0","id":3,"method":"tools/list"}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"run_command","arguments":{"argv":["gcloud","compute","instances","list"]}}}
`
	res := serve(t, e, in)
	// one command at a time: the next call goes in after the answer to the last
	res = append(res, serve(t, e, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"run_command","arguments":{"argv":["gcloud","compute","instances","delete","x"]}}}`+"\n")...)
	if len(res) != 5 { // the notification gets no answer
		t.Fatalf("%d answers: %v", len(res), res)
	}
	if res[0]["result"].(map[string]any)["protocolVersion"] != "2025-03-26" {
		t.Fatalf("%v", res[0])
	}
	tools := res[2]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "run_command" || !strings.Contains(tools[0].(map[string]any)["description"].(string), "gcloud compute instances list") {
		t.Fatalf("%v", tools)
	}
	call := res[3]["result"].(map[string]any)
	if call["isError"] != false || !strings.Contains(call["content"].([]any)[0].(map[string]any)["text"].(string), "VMS") {
		t.Fatalf("%v", call)
	}
	ref := res[4]["result"].(map[string]any)
	if ref["isError"] != true || !strings.Contains(ref["content"].([]any)[0].(map[string]any)["text"].(string), "not an allowed command") {
		t.Fatalf("%v", ref)
	}
}

func TestMCPProtocolErrors(t *testing.T) {
	e := newRunEnv(t, "echo VMS")
	huge := `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"run_command","arguments":{"argv":["gcloud","` + strings.Repeat("a", MaxRequest) + `"]}}}`
	cases := []struct {
		name, in string
		code     int // protocol error, or 0 for a tool error result
	}{
		{"not json", `{nope`, -32700},
		{"a batch", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, -32600},
		{"no version", `{"id":1,"method":"ping"}`, -32600},
		{"no method", `{"jsonrpc":"2.0","id":1}`, -32600},
		{"unknown method", `{"jsonrpc":"2.0","id":1,"method":"resources/list"}`, -32601},
		{"unknown tool", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"bash","arguments":{"command":"id"}}}`, -32602},
		{"params not an object", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":[1]}`, -32602},
		{"too large", huge, -32600},
	}
	for _, c := range cases {
		res := serve(t, e, c.in+"\n")
		if len(res) != 1 || errCode(res[0]) != c.code {
			t.Errorf("%s: %v", c.name, res)
		}
	}
	// tool-level argument mistakes are results the model can read, and run nothing
	for name, args := range map[string]string{
		"no arguments":  `null`,
		"not an object": `"x"`,
		"extra key":     `{"argv":["gcloud"],"shell":true}`,
		"argv not list": `{"argv":"gcloud compute instances list"}`,
		"argv numbers":  `{"argv":[1,2]}`,
		"command key":   `{"command":"gcloud compute instances list"}`,
	} {
		res := serve(t, e, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"run_command","arguments":`+args+`}}`+"\n")
		if len(res) != 1 || res[0]["result"] == nil || res[0]["result"].(map[string]any)["isError"] != true {
			t.Errorf("%s: %v", name, res)
		}
	}
	if e.ran() {
		t.Fatal("a malformed call ran the program")
	}
	// the server keeps going after an oversized line
	res := serve(t, e, huge+"\n"+`{"jsonrpc":"2.0","id":2,"method":"ping"}`+"\n")
	if len(res) != 2 || errCode(res[0]) != -32600 || res[1]["result"] == nil {
		t.Fatalf("%v", res)
	}
	// a request that ends without a newline is still read
	if res := serve(t, e, `{"jsonrpc":"2.0","id":2,"method":"ping"}`); len(res) != 1 {
		t.Fatalf("%v", res)
	}
}

const slowCall = `{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"run_command","arguments":{"argv":["gcloud","compute","instances","list"]}}}` + "\n"

func slowEnv(t *testing.T) *runEnv {
	e := newRunEnv(t, "echo $$ > "+"OUT/pid; sleep 300")
	// the script body cannot know out: patch it in
	p := filepath.Join(e.bin, "gcloud")
	b, _ := os.ReadFile(p)
	_ = os.WriteFile(p, []byte(strings.ReplaceAll(string(b), "OUT", e.out)), 0o755)
	e.r.Timeout = 60 * time.Second
	return e
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 5000; i++ {
		if f() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func pidOf(t *testing.T, e *runEnv) int {
	t.Helper()
	var pid int
	waitFor(t, "the command to start", func() bool {
		b, err := os.ReadFile(filepath.Join(e.out, "pid"))
		if err != nil || !strings.HasSuffix(string(b), "\n") {
			return false
		}
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return pid > 0
	})
	return pid
}

func TestMCPAnswersPingAndListWhileACommandRuns(t *testing.T) {
	e := slowEnv(t)
	pr, pw := io.Pipe()
	out := &lockedBuf{}
	done := make(chan error, 1)
	go func() { done <- (&Server{Runner: e.r}).Serve(context.Background(), pr, out) }()
	_, _ = pw.Write([]byte(strings.Replace(slowCall, "%d", "7", 1)))
	pid := pidOf(t, e)
	_, _ = pw.Write([]byte(`{"jsonrpc":"2.0","id":8,"method":"ping"}` + "\n"))
	waitFor(t, "the ping answer", func() bool { return out.lines() >= 1 })
	if r := parseLines(t, out.String()); len(r) != 1 || r[0]["id"].(float64) != 8 || r[0]["result"] == nil {
		t.Fatalf("%v", r)
	}
	// a second command is refused at once, and does not start
	_, _ = pw.Write([]byte(strings.Replace(slowCall, "%d", "9", 1)))
	waitFor(t, "the busy answer", func() bool { return out.lines() >= 2 })
	r := parseLines(t, out.String())
	if r[1]["id"].(float64) != 9 || r[1]["result"].(map[string]any)["isError"] != true ||
		!strings.Contains(r[1]["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string), "one command at a time") {
		t.Fatalf("%v", r[1])
	}
	// cancelling kills the command's process group and gets no answer
	_, _ = pw.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7,"reason":"user"}}` + "\n"))
	waitFor(t, "the command to be killed", func() bool { return dead(pid) })
	// the slot is free again
	_, _ = pw.Write([]byte(`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"run_command","arguments":{"argv":["gcloud","bad"]}}}` + "\n"))
	waitFor(t, "an answer to the next call", func() bool { return out.lines() >= 3 })
	r = parseLines(t, out.String())
	if len(r) != 3 || r[2]["id"].(float64) != 10 {
		t.Fatalf("%v", r)
	}
	_ = pw.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestMCPKillsTheRunningCommandWhenInputCloses(t *testing.T) {
	e := slowEnv(t)
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- (&Server{Runner: e.r}).Serve(context.Background(), pr, &lockedBuf{}) }()
	_, _ = pw.Write([]byte(strings.Replace(slowCall, "%d", "1", 1)))
	pid := pidOf(t, e)
	_ = pw.Close() // the client went away
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// Serve returned only after the command was killed
	waitFor(t, "the command to be gone", func() bool { return dead(pid) })
}

func TestMCPKillsTheRunningCommandOnASignal(t *testing.T) {
	e := slowEnv(t)
	pr, pw := io.Pipe()
	defer pw.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- (&Server{Runner: e.r}).Serve(ctx, pr, &lockedBuf{}) }()
	_, _ = pw.Write([]byte(strings.Replace(slowCall, "%d", "1", 1)))
	pid := pidOf(t, e)
	cancel() // SIGTERM or SIGINT
	if err := <-done; err == nil {
		t.Fatal("no error from a cancelled server")
	}
	waitFor(t, "the command to be gone", func() bool { return dead(pid) })
}
