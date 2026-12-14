package agentrun

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// collector is a Streamer whose deltas are kept, with resets applied.
type collector struct {
	mu     sync.Mutex
	st     *Streamer
	sends  []string
	text   string
	resets int
	fail   error
}

func newCollector(interval time.Duration) *collector {
	c := &collector{}
	c.st = NewStreamer(func(id, text string, reset bool) error {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.fail != nil {
			return c.fail
		}
		if reset {
			c.text = ""
			c.resets++
		}
		c.text += text
		c.sends = append(c.sends, text)
		return nil
	})
	c.st.interval = interval
	return c
}

// settle waits until everything added has been delivered.
func (c *collector) settle(t *testing.T) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if c.st.idle() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the streamer did not go idle")
}

func (c *collector) got() string { c.mu.Lock(); defer c.mu.Unlock(); return c.text }

func TestStreamerThrottle(t *testing.T) {
	c := newCollector(StreamInterval)
	start := time.Now()
	var want strings.Builder
	for i := 0; time.Since(start) < time.Second; i++ { // a fast model: a piece every 5 ms
		s := fmt.Sprintf("%d ", i%10)
		want.WriteString(s)
		c.st.Add(s)
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(2 * StreamInterval) // the trailing text goes out by time, with no further input
	c.st.Close()
	c.mu.Lock()
	n := len(c.sends)
	c.mu.Unlock()
	if n < 3 || n > 6 {
		t.Fatalf("%d deltas in 1.5 s, want about 4 a second", n)
	}
	if c.got() != want.String() {
		t.Fatalf("text lost or reordered: %d bytes, want %d", len(c.got()), want.Len())
	}
	if c.st.ID() == "" {
		t.Fatal("no stream id after streaming")
	}
}

func TestStreamerFirstPieceGoesAtOnceAndFailureStops(t *testing.T) {
	c := newCollector(time.Hour)
	c.st.Add("hello")
	for i := 0; i < 500 && c.got() == ""; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if c.got() != "hello" {
		t.Fatalf("first piece waited: %q", c.got())
	}
	c.st.Add(" world") // inside the interval: held
	time.Sleep(20 * time.Millisecond)
	if c.got() != "hello" {
		t.Fatalf("second piece not throttled: %q", c.got())
	}
	c.st.Close()
	// nothing streamed: no id, and Reset is a no-op
	e := newCollector(time.Millisecond)
	e.st.Reset()
	e.st.Close()
	if e.st.ID() != "" || e.resets != 0 || len(e.sends) != 0 {
		t.Fatal("an empty stream sent something")
	}
	// a delta that cannot be delivered ends streaming for the turn
	f := newCollector(time.Millisecond)
	f.fail = errors.New("down")
	f.st.Add("a")
	f.st.Close() // waits for the failing send
	f.mu.Lock()
	f.fail = nil
	f.mu.Unlock()
	f.st.Add("b")
	f.st.Reset() // after a failure and a close: no panic, nothing sent
	if len(f.sends) != 0 {
		t.Fatalf("kept streaming after a failure: %v", f.sends)
	}
}

func TestStreamerStopsAtTheCap(t *testing.T) {
	c := newCollector(time.Millisecond)
	for i := 0; i < 10; i++ {
		c.st.Add(strings.Repeat("x", 5000))
		time.Sleep(3 * time.Millisecond)
	}
	c.settle(t)
	c.st.Close()
	if len(c.got()) > control.MaxText+5000 {
		t.Fatalf("sent %d bytes", len(c.got()))
	}
}

func TestReadSSE(t *testing.T) {
	collect := func(in string) (string, error) {
		var got []string
		err := readSSE(strings.NewReader(in), func(ev, d string) (bool, error) {
			got = append(got, ev+"|"+d)
			return d == "[DONE]", nil
		})
		return strings.Join(got, ";"), err
	}
	for _, c := range []struct{ in, want string }{
		{": comment\r\nevent: a\r\ndata: one\r\n\r\ndata: x\ndata: y\n\nevent: z\n\ndata: last", "a|one;|x\ny;|last"},
		{"data: a\r\rdata: b\r\r", "|a;|b"}, // lone CR line endings
		{"data: héllo 日本 🙂\n\n", "|héllo 日本 🙂"},
		{"data: 1\n\ndata: [DONE]\n\ndata: never\n\n", "|1;|[DONE]"}, // stops at [DONE]
	} {
		if got, err := collect(c.in); err != nil || got != c.want {
			t.Errorf("%q: got %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	// an over-long line is an error, not an allocation
	if _, err := collect("data: " + strings.Repeat("x", 5<<20) + "\n\n"); !errors.Is(err, errStreamBroken) {
		t.Fatalf("over-long line: %v", err)
	}
	// a read error ends the stream as broken
	err := readSSE(io.MultiReader(strings.NewReader("data: a\n"), errReader{}), func(string, string) (bool, error) { return false, nil })
	if !errors.Is(err, errStreamBroken) {
		t.Fatalf("read error: %v", err)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

// ---- fake SSE providers ----

func sse(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	f, _ := w.(http.Flusher)
	for _, e := range events {
		fmt.Fprint(w, e+"\n\n")
		if f != nil {
			f.Flush()
		}
	}
}

func antEv(name, data string) string { return "event: " + name + "\ndata: " + data }

func antTextStream(parts ...string) []string {
	ev := []string{
		antEv("message_start", `{"type":"message_start","message":{"id":"m","role":"assistant","content":[]}}`),
		antEv("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
		antEv("ping", `{"type":"ping"}`),
	}
	for _, p := range parts {
		ev = append(ev, antEv("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, p)))
	}
	return append(ev,
		antEv("content_block_stop", `{"type":"content_block_stop","index":0}`),
		antEv("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`),
		antEv("message_stop", `{"type":"message_stop"}`))
}

func streamTurn(t *testing.T, d *testDriver, c *collector) (string, error) {
	t.Helper()
	reply, err := d.TurnStream(context.Background(), "go", c.st)
	c.settle(t) // text still waiting for its turn is dropped by Close
	c.st.Close()
	return reply, err
}

func TestBYOKAnthropicStreamsTextAndRunsToolUse(t *testing.T) {
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		if n == 1 {
			sse(w,
				antEv("message_start", `{"type":"message_start","message":{"role":"assistant"}}`),
				antEv("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
				antEv("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Let me "}}`),
				antEv("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"look. The key is sk-test-SECR"}}`),
				antEv("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ETKEY-1234567890 ok"}}`),
				antEv("content_block_stop", `{"type":"content_block_stop","index":0}`),
				antEv("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tu_1","name":"read_file","input":{}}}`),
				antEv("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":""}}`),
				antEv("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"pa"}}`),
				antEv("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"th\":\"notes.txt\"}"}}`),
				antEv("content_block_stop", `{"type":"content_block_stop","index":1}`),
				antEv("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`),
				antEv("message_stop", `{"type":"message_stop"}`))
			return
		}
		sse(w, antTextStream("The file says ", "hello.")...)
	})
	d := newTestBYOK(t, model.ManagedSpec{Provider: model.ProviderAnthropic}, api, nil)
	if err := os.WriteFile(filepath.Join(d.work, "notes.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := newCollector(time.Millisecond)
	reply, err := streamTurn(t, d, c)
	if err != nil || reply != "The file says hello." {
		t.Fatalf("reply = %q %v", reply, err)
	}
	if api.req(0).body["stream"] != true || api.req(1).body["stream"] != true {
		t.Fatal("requests did not ask for a stream")
	}
	// the second call starts over: the chat shows the last call's text, which is the reply
	if c.got() != "The file says hello." || c.resets != 1 {
		t.Fatalf("streamed %q (resets %d)", c.got(), c.resets)
	}
	// the tool ran with its arguments put together from the fragments
	rs := msgsOf(api.req(1))
	last := rs[len(rs)-1]["content"].([]any)[0].(map[string]any)
	if last["type"] != "tool_result" || last["content"] != "hello" {
		t.Fatalf("tool result = %v", last)
	}
	// history keeps the whole conversation; the key is nowhere
	b, _ := os.ReadFile(filepath.Join(d.dir, historyFile))
	if !strings.Contains(string(b), "tu_1") || strings.Contains(string(b), testKey) || strings.Contains(string(b), "SECR") {
		t.Fatalf("history: %s", b)
	}
}

func TestBYOKStreamRedactsAKeySplitOverDeltas(t *testing.T) {
	d := newTestBYOK(t, model.ManagedSpec{Provider: model.ProviderAnthropic}, newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		sse(w, antTextStream("the key is sk-test-SECR", "ETKEY-1234567890 ok", " and sk-test-SE", "x done")...)
	}), nil)
	c := newCollector(time.Millisecond)
	reply, err := streamTurn(t, d, c)
	if err != nil {
		t.Fatal(err)
	}
	want := "the key is [redacted] ok and sk-test-SEx done"
	if c.got() != want || reply != want {
		t.Fatalf("streamed %q reply %q, want %q", c.got(), reply, want)
	}
	for _, s := range c.sends {
		if strings.Contains(s, "SECR") {
			t.Fatalf("part of the key went to the chat: %q", s)
		}
	}
}

func TestBYOKAnthropicErrorEventRules(t *testing.T) {
	overloaded := antEv("error", `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded sk-test-SECRETKEY-1234567890"}}`)
	// An error before any text: the request is repeated.
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		if n == 1 {
			sse(w, antEv("message_start", `{"type":"message_start"}`), overloaded)
			return
		}
		sse(w, antTextStream("fine")...)
	})
	d := newTestBYOK(t, model.ManagedSpec{Provider: model.ProviderAnthropic}, api, nil)
	c := newCollector(time.Millisecond)
	if reply, err := streamTurn(t, d, c); err != nil || reply != "fine" || api.count() != 2 || c.got() != "fine" {
		t.Fatalf("retry before text: %q %v (%d requests, streamed %q)", reply, err, api.count(), c.got())
	}
	// An error after text went out: never repeated, the turn fails, the key is redacted.
	api = newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		sse(w, antEv("message_start", `{"type":"message_start"}`),
			antEv("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
			antEv("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`),
			overloaded)
	})
	d = newTestBYOK(t, model.ManagedSpec{Provider: model.ProviderAnthropic}, api, nil)
	c = newCollector(time.Millisecond)
	_, err := streamTurn(t, d, c)
	if err == nil || api.count() != 1 || !strings.Contains(err.Error(), "Overloaded") || strings.Contains(err.Error(), "SECRETKEY") {
		t.Fatalf("after text: %v (%d requests)", err, api.count())
	}
	if b, rerr := os.ReadFile(filepath.Join(d.dir, historyFile)); rerr == nil && strings.Contains(string(b), "partial") {
		t.Fatalf("a failed turn left text in history: %s", b)
	}
	// A stream cut off without message_stop is an error too, and retried while nothing has streamed.
	api = newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		if n == 1 {
			sse(w, antEv("message_start", `{"type":"message_start"}`))
			return
		}
		sse(w, antTextStream("ok")...)
	})
	d = newTestBYOK(t, model.ManagedSpec{Provider: model.ProviderAnthropic}, api, nil)
	if reply, err := streamTurn(t, d, newCollector(time.Millisecond)); err != nil || reply != "ok" || api.count() != 2 {
		t.Fatalf("cut stream: %q %v", reply, err)
	}
}

func oaiChunk(delta string, finish string) string {
	f := "null"
	if finish != "" {
		f = fmt.Sprintf("%q", finish)
	}
	return fmt.Sprintf(`data: {"choices":[{"index":0,"delta":%s,"finish_reason":%s}]}`, delta, f)
}

func TestBYOKOpenAIStreamsTextAndToolCallFragments(t *testing.T) {
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		if n == 1 {
			sse(w,
				oaiChunk(`{"role":"assistant","content":""}`, ""),
				oaiChunk(`{"content":"Checking "}`, ""),
				oaiChunk(`{"content":"two files."}`, ""),
				oaiChunk(`{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"read_file","arguments":""}}]}`, ""),
				oaiChunk(`{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"read_file","arguments":""}}]}`, ""),
				oaiChunk(`{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":"}}]}`, ""),
				oaiChunk(`{"tool_calls":[{"index":1,"function":{"arguments":"{\"path\":\"b.txt\"}"}}]}`, ""),
				oaiChunk(`{"tool_calls":[{"index":0,"function":{"arguments":"\"a.txt\"}"}}]}`, ""),
				oaiChunk(`{}`, "tool_calls"),
				`data: {"choices":[],"usage":{"total_tokens":5}}`,
				"data: [DONE]")
			return
		}
		sse(w, oaiChunk(`{"content":"a and "}`, ""), oaiChunk(`{"content":"b"}`, ""), oaiChunk(`{}`, "stop"), "data: [DONE]")
	})
	d := newTestBYOK(t, openaiSpec(), api, nil)
	_ = os.WriteFile(filepath.Join(d.work, "a.txt"), []byte("A"), 0o644)
	_ = os.WriteFile(filepath.Join(d.work, "b.txt"), []byte("B"), 0o644)
	c := newCollector(time.Millisecond)
	reply, err := streamTurn(t, d, c)
	if err != nil || reply != "a and b" || c.got() != "a and b" || c.resets != 1 {
		t.Fatalf("reply %q streamed %q resets %d err %v", reply, c.got(), c.resets, err)
	}
	if api.req(0).body["stream"] != true {
		t.Fatal("no stream flag")
	}
	var results []string
	for _, m := range msgsOf(api.req(1)) {
		if m["role"] == "tool" {
			results = append(results, m["tool_call_id"].(string)+"="+m["content"].(string))
		}
	}
	if strings.Join(results, ",") != "call_a=A,call_b=B" {
		t.Fatalf("tool results = %v", results)
	}
}

func TestBYOKOpenAIStreamErrorsAndFilters(t *testing.T) {
	// OpenRouter style: an error chunk after text. No retry.
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		sse(w, oaiChunk(`{"content":"half"}`, ""), `data: {"error":{"message":"upstream failed sk-test-SECRETKEY-1234567890","code":500}}`)
	})
	d := newTestBYOK(t, openaiSpec(), api, nil)
	c := newCollector(time.Millisecond)
	_, err := streamTurn(t, d, c)
	if err == nil || api.count() != 1 || strings.Contains(err.Error(), "SECRETKEY") || !strings.Contains(err.Error(), "upstream failed") {
		t.Fatalf("err = %v (%d requests)", err, api.count())
	}
	// the same error before any text is retried
	api = newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		if n == 1 {
			sse(w, `data: {"error":{"message":"upstream failed"}}`)
			return
		}
		sse(w, oaiChunk(`{"content":"ok"}`, "stop"), "data: [DONE]")
	})
	d = newTestBYOK(t, openaiSpec(), api, nil)
	if reply, err := streamTurn(t, d, newCollector(time.Millisecond)); err != nil || reply != "ok" || api.count() != 2 {
		t.Fatalf("%q %v %d", reply, err, api.count())
	}
	// content filter and refusal are handled as without streaming
	api = newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		sse(w, oaiChunk(`{"content":"par"}`, ""), oaiChunk(`{}`, "content_filter"), "data: [DONE]")
	})
	d = newTestBYOK(t, openaiSpec(), api, nil)
	if reply, _ := streamTurn(t, d, newCollector(time.Millisecond)); !strings.Contains(reply, "content filter") {
		t.Fatalf("filter: %q", reply)
	}
	api = newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		sse(w, oaiChunk(`{"refusal":"I can"}`, ""), oaiChunk(`{"refusal":"not."}`, ""), oaiChunk(`{}`, "stop"), "data: [DONE]")
	})
	d = newTestBYOK(t, openaiSpec(), api, nil)
	if reply, _ := streamTurn(t, d, newCollector(time.Millisecond)); reply != "(the model refused: I cannot.)" {
		t.Fatalf("refusal: %q", reply)
	}
	// a server that ignores "stream" and answers with JSON still works
	api = newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) { jsonOut(w, oaiText("plain")) })
	d = newTestBYOK(t, openaiSpec(), api, nil)
	if reply, err := streamTurn(t, d, newCollector(time.Millisecond)); err != nil || reply != "plain" {
		t.Fatalf("json fallback: %q %v", reply, err)
	}
}

func TestBYOKStreamStepCapStillApplies(t *testing.T) {
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		sse(w, oaiChunk(`{"tool_calls":[{"index":0,"id":"c`+fmt.Sprint(n)+`","function":{"name":"read_file","arguments":"{\"path\":\"x\"}"}}]}`, ""), oaiChunk(`{}`, "tool_calls"), "data: [DONE]")
	})
	d := newTestBYOK(t, openaiSpec(), api, nil)
	reply, err := streamTurn(t, d, newCollector(time.Millisecond))
	if err != nil || !strings.Contains(reply, "stopped after") || api.count() != maxSteps {
		t.Fatalf("%q %v after %d requests", reply, err, api.count())
	}
}

// ---- claude ----

const claudeStreamScript = `
printf '%s\n' "$*" >> "$FAKE_LOG"
in=$(cat)
case "$*" in *"--resume bad"*)
cat <<'JSONL'
{"type":"result","subtype":"error_during_execution","is_error":true,"result":"No conversation found with session ID: bad","session_id":"bad"}
JSONL
exit 1;; esac
cat <<'JSONL'
{"type":"system","subtype":"init","session_id":"sess-9","tools":["Read"],"model":"claude-x"}
{"type":"stream_event","event":{"type":"message_start","message":{"role":"assistant"}},"session_id":"sess-9","parent_tool_use_id":null}
{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}},"session_id":"sess-9","parent_tool_use_id":null}
{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Let me "}},"session_id":"sess-9","parent_tool_use_id":null}
{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"check."}},"session_id":"sess-9","parent_tool_use_id":null}
{"type":"stream_event","event":{"type":"content_block_stop","index":0},"session_id":"sess-9","parent_tool_use_id":null}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Let me check."},{"type":"tool_use","id":"t1","name":"Read","input":{}}]},"session_id":"sess-9"}
{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"sub-agent chatter"}},"session_id":"sess-9","parent_tool_use_id":"t1"}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"x"}]},"session_id":"sess-9"}
{"type":"stream_event","event":{"type":"message_start","message":{"role":"assistant"}},"session_id":"sess-9","parent_tool_use_id":null}
{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hmm"}},"session_id":"sess-9","parent_tool_use_id":null}
{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"All "}},"session_id":"sess-9","parent_tool_use_id":null}
{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"good."}},"session_id":"sess-9","parent_tool_use_id":null}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"All good."}]},"session_id":"sess-9"}
{"type":"result","subtype":"success","is_error":false,"duration_ms":10,"result":"All good.","session_id":"sess-9"}
JSONL
`

func TestClaudeStreamJSON(t *testing.T) {
	logf := filepath.Join(t.TempDir(), "calls")
	fakeCLI(t, "claude", claudeStreamScript)
	dir := t.TempDir()
	cfg := Config{Kind: model.KindClaudeCode, Spec: model.ManagedSpec{Access: model.AccessEdit}, Dir: dir, Workdir: dir, Env: append(os.Environ(), "FAKE_LOG="+logf)}
	d, _ := New(cfg)
	sd, ok := d.(StreamDriver)
	if !ok {
		t.Fatal("claude driver does not stream")
	}
	c := newCollector(time.Millisecond)
	reply, err := sd.TurnStream(context.Background(), "hi", c.st)
	c.settle(t)
	c.st.Close()
	if err != nil || reply != "All good." {
		t.Fatalf("reply = %q %v", reply, err)
	}
	// text deltas only (no thinking, no sub-agent text); the text starts over
	// when the second message begins, ending at the reply
	if c.got() != "All good." || c.resets != 1 {
		t.Fatalf("streamed %q resets %d", c.got(), c.resets)
	}
	// the session id is captured and the next turn resumes it
	if _, err := sd.TurnStream(context.Background(), "again", newCollector(time.Millisecond).st); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(logf)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "--output-format stream-json --verbose --include-partial-messages") ||
		!strings.Contains(lines[0], "--session-id ") || !strings.Contains(lines[1], "--resume sess-9") {
		t.Fatalf("calls:\n%s", b)
	}
	// without a sink the old JSON mode is used
	if args := claudeArgs(model.ManagedSpec{Access: model.AccessEdit}, "/w", "", false); strings.Contains(strings.Join(args, " "), "stream-json") {
		t.Fatalf("args = %v", args)
	}
}

func TestClaudeStreamLostSessionAndFailure(t *testing.T) {
	logf := filepath.Join(t.TempDir(), "calls")
	fakeCLI(t, "claude", claudeStreamScript)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "session-id"), []byte("bad\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Kind: model.KindClaudeCode, Spec: model.ManagedSpec{Access: model.AccessEdit}, Dir: dir, Workdir: dir, Env: append(os.Environ(), "FAKE_LOG="+logf)}
	d, _ := New(cfg)
	reply, err := d.(StreamDriver).TurnStream(context.Background(), "hi", newCollector(time.Millisecond).st)
	if err != nil || reply != "All good." {
		t.Fatalf("lost session: %q %v", reply, err)
	}
	if b, _ := os.ReadFile(logf); strings.Count(string(b), "\n") != 2 {
		t.Fatalf("calls:\n%s", b)
	}
	// no result line: an error, not an empty reply
	fakeCLI(t, "claude", `cat >/dev/null; echo '{"type":"system","subtype":"init","session_id":"s"}'`)
	d2, _ := New(Config{Kind: model.KindClaudeCode, Dir: t.TempDir(), Workdir: dir, Env: os.Environ()})
	if _, err := d2.(StreamDriver).TurnStream(context.Background(), "hi", newCollector(time.Millisecond).st); err == nil {
		t.Fatal("a stream with no result was accepted")
	}
}

// ---- the supervisor ----

type streamDriver struct {
	release chan struct{}
	seen    chan struct{}
}

func (s *streamDriver) Turn(ctx context.Context, p string) (string, error) { return "plain", nil }
func (s *streamDriver) TurnStream(ctx context.Context, p string, st *Streamer) (string, error) {
	st.Add("partial ")
	close(s.seen)
	select {
	case <-s.release:
	case <-ctx.Done():
	}
	st.Add("text")
	return "partial text", nil
}

func TestSupervisorStreamsThenSendsTheFinalMessage(t *testing.T) {
	e := newEnv(t)
	drv := &streamDriver{release: make(chan struct{}), seen: make(chan struct{})}
	stop, _, _ := startSup(t, Options{URL: e.url, Token: func() string { return e.tok }, Dir: t.TempDir(), Driver: drv})
	defer stop()
	e.say(t, "go")
	<-drv.seen
	deadline := time.Now().Add(5 * time.Second)
	for e.chat.Stream("ag_a") == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if s := e.chat.Stream("ag_a"); s == nil || s.Text != "partial " {
		t.Fatalf("stream = %+v", s)
	}
	if m, _ := e.chat.After("ag_a", "", control.FromAgent); len(m) != 0 {
		t.Fatal("a stored agent message before the reply is final")
	}
	close(drv.release)
	if got := e.agentSays(t, 1); got != "partial text" {
		t.Fatalf("final = %q", got)
	}
	if e.chat.Stream("ag_a") != nil {
		t.Fatal("stream outlived the final message")
	}
}

func TestBYOKOpenAIToolCallsWithoutIndexAndWithoutArguments(t *testing.T) {
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		if n == 1 {
			sse(w,
				oaiChunk(`{"tool_calls":[{"id":"c1","function":{"name":"list_dir","arguments":""}}]}`, ""),
				oaiChunk(`{"tool_calls":[{"id":"c2","function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}]}`, ""),
				oaiChunk(`{}`, "tool_calls"), "data: [DONE]")
			return
		}
		sse(w, oaiChunk(`{"content":"ok"}`, "stop"), "data: [DONE]")
	})
	d := newTestBYOK(t, openaiSpec(), api, nil)
	_ = os.WriteFile(filepath.Join(d.work, "a.txt"), []byte("A"), 0o644)
	if reply, err := streamTurn(t, d, newCollector(time.Millisecond)); err != nil || reply != "ok" {
		t.Fatalf("%q %v", reply, err)
	}
	var calls []toolCall
	for _, m := range d.hist {
		calls = append(calls, m.Calls...)
	}
	if len(calls) != 2 || calls[0].ID != "c1" || calls[0].Args != "{}" || calls[1].ID != "c2" || calls[1].Args != `{"path":"a.txt"}` {
		t.Fatalf("calls = %+v", calls)
	}
}

// The lost-session check must read only claude's own words: a tool result
// that happens to say "session not found" is not a reason to run the turn
// (and its side effects) a second time.
func TestClaudeStreamIgnoresToolOutputWhenLookingForALostSession(t *testing.T) {
	logf := filepath.Join(t.TempDir(), "calls")
	fakeCLI(t, "claude", `
printf '%s\n' "$*" >> "$FAKE_LOG"
cat >/dev/null
cat <<'JSONL'
{"type":"system","subtype":"init","session_id":"sess-1"}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Read","input":{}}]},"session_id":"sess-1"}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"error: session not found; conversation does not exist"}]},"session_id":"sess-1"}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"the session was not found, it is invalid"}]},"session_id":"sess-1"}
{"type":"result","subtype":"error_max_turns","is_error":true,"result":"stopped","session_id":"sess-1"}
JSONL
exit 1
`)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "session-id"), []byte("sess-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, _ := New(Config{Kind: model.KindClaudeCode, Dir: dir, Workdir: dir, Env: append(os.Environ(), "FAKE_LOG="+logf)})
	if _, err := d.(StreamDriver).TurnStream(context.Background(), "hi", newCollector(time.Millisecond).st); err == nil {
		t.Fatal("expected the turn to fail")
	}
	if b, _ := os.ReadFile(logf); strings.Count(string(b), "\n") != 1 {
		t.Fatalf("the turn was run again:\n%s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "session-id")); strings.TrimSpace(string(b)) != "sess-1" {
		t.Fatalf("session cleared: %q", b)
	}
}

// A delta that cannot be delivered stops the streaming for the turn (also a
// Reset after it) but the final message is still sent and stored.
func TestSupervisorFinalMessageSurvivesFailedDeltas(t *testing.T) {
	e := newEnv(t)
	sup := NewSupervisor(Options{URL: e.url, Token: func() string { return e.tok }, Dir: t.TempDir(), Driver: failStreamDriver{},
		Wait: 300 * time.Millisecond, Heartbeat: 50 * time.Millisecond})
	var sends int32
	sup.deltaFn = func(id, text string, reset bool) error {
		atomic.AddInt32(&sends, 1)
		return errors.New("delta refused")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = sup.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	e.say(t, "go")
	if got := e.agentSays(t, 1); got != "final text" {
		t.Fatalf("final = %q", got)
	}
	if e.chat.Stream("ag_a") != nil {
		t.Fatal("stream left behind")
	}
	if n := atomic.LoadInt32(&sends); n > 1 {
		t.Fatalf("%d deltas tried after the first failed", n)
	}
}

type failStreamDriver struct{}

func (failStreamDriver) Turn(context.Context, string) (string, error) { return "", nil }
func (failStreamDriver) TurnStream(ctx context.Context, p string, st *Streamer) (string, error) {
	st.Add("a")
	st.Reset()
	st.Add("b")
	st.Reset()
	return "final text", nil
}
