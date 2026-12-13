package agentrun

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

const testKey = "sk-test-SECRETKEY-1234567890"

type recorded struct {
	path string
	hdr  http.Header
	body map[string]any
	raw  string
}

// fakeAPI is a scripted provider: handler gets the 1-based request number.
type fakeAPI struct {
	srv     *httptest.Server
	mu      sync.Mutex
	reqs    []recorded
	handler func(n int, r recorded, w http.ResponseWriter)
}

func newFakeAPI(t *testing.T, h func(n int, r recorded, w http.ResponseWriter)) *fakeAPI {
	f := &fakeAPI{handler: h}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 0, 1<<16)
		buf := make([]byte, 4096)
		for {
			n, err := r.Body.Read(buf)
			b = append(b, buf[:n]...)
			if err != nil {
				break
			}
		}
		rec := recorded{path: r.URL.Path, hdr: r.Header.Clone(), raw: string(b)}
		_ = json.Unmarshal(b, &rec.body)
		f.mu.Lock()
		f.reqs = append(f.reqs, rec)
		n := len(f.reqs)
		f.mu.Unlock()
		f.handler(n, rec, w)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.reqs) }

func (f *fakeAPI) req(i int) recorded { f.mu.Lock(); defer f.mu.Unlock(); return f.reqs[i] }

func jsonOut(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func oaiText(text string) map[string]any {
	return map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": text}}}}
}

func oaiCall(id, name, args string) map[string]any {
	return map[string]any{"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": map[string]any{"role": "assistant", "content": nil,
		"tool_calls": []any{map[string]any{"id": id, "type": "function", "function": map[string]any{"name": name, "arguments": args}}}}}}}
}

func antText(text string) map[string]any {
	return map[string]any{"stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": text}}}
}

func antCall(id, name string, input any) map[string]any {
	return map[string]any{"stop_reason": "tool_use", "content": []any{
		map[string]any{"type": "text", "text": "looking"},
		map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}}}
}

type testDriver struct {
	*byokDriver
	dir, work string
	slept     *[]time.Duration
	logs      *logBuf
}

func newTestBYOK(t *testing.T, spec model.ManagedSpec, api *fakeAPI, env []string) *testDriver {
	t.Helper()
	dir, work := t.TempDir(), t.TempDir()
	if spec.Access == "" {
		spec.Access = model.AccessEdit
	}
	spec.BaseURL = api.srv.URL
	lb := &logBuf{}
	d, err := newBYOK(Config{Kind: model.KindBYOK, Name: "tester", Spec: spec, Dir: dir, Workdir: work, APIKey: testKey, Env: env,
		Log: func(f string, a ...any) { lb.Write([]byte(fmt.Sprintf(f, a...) + "\n")) }})
	if err != nil {
		t.Fatal(err)
	}
	bd := d.(*byokDriver)
	var slept []time.Duration
	h := bd.prov.(interface{ http() *httpAPI }).http()
	h.sleep = func(ctx context.Context, d time.Duration) error { slept = append(slept, d); return nil }
	return &testDriver{bd, dir, work, &slept, lb}
}

func (a *anthropicAPI) http() *httpAPI { return a.h }
func (o *openaiAPI) http() *httpAPI    { return o.h }

func openaiSpec() model.ManagedSpec {
	return model.ManagedSpec{Provider: model.ProviderOpenAI, Model: "gpt-test"}
}

func msgsOf(r recorded) []map[string]any {
	var out []map[string]any
	for _, m := range r.body["messages"].([]any) {
		out = append(out, m.(map[string]any))
	}
	return out
}

func TestBYOKOpenAIMultiStep(t *testing.T) {
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		if n == 1 {
			jsonOut(w, oaiCall("call_1", "read_file", `{"path":"notes.txt"}`))
			return
		}
		jsonOut(w, oaiText("The file says hello."))
	})
	d := newTestBYOK(t, openaiSpec(), api, nil)
	_ = os.WriteFile(filepath.Join(d.work, "notes.txt"), []byte("hello from the file"), 0o644)
	got, err := d.Turn(context.Background(), "what is in notes.txt?")
	if err != nil || got != "The file says hello." {
		t.Fatalf("turn = %q %v", got, err)
	}
	r1, r2 := api.req(0), api.req(1)
	if r1.path != "/chat/completions" || r1.hdr.Get("Authorization") != "Bearer "+testKey || r1.hdr.Get("X-Title") != "" {
		t.Fatalf("request 1: %s %v", r1.path, r1.hdr)
	}
	if _, has := r1.body["max_tokens"]; has || r1.body["model"] != "gpt-test" {
		t.Fatalf("body: %v", r1.body)
	}
	tools := r1.body["tools"].([]any)
	t0 := tools[0].(map[string]any)
	if t0["type"] != "function" || t0["function"].(map[string]any)["parameters"] == nil || t0["function"].(map[string]any)["name"] == "" {
		t.Fatalf("tool shape: %v", t0)
	}
	m1 := msgsOf(r1)
	if m1[0]["role"] != "system" || !strings.Contains(m1[0]["content"].(string), "tester") || m1[1]["role"] != "user" {
		t.Fatalf("messages 1: %v", m1)
	}
	m2 := msgsOf(r2)
	if len(m2) != 4 {
		t.Fatalf("messages 2: %v", m2)
	}
	asst := m2[2]["tool_calls"].([]any)[0].(map[string]any)
	if asst["id"] != "call_1" || asst["type"] != "function" || asst["function"].(map[string]any)["arguments"] != `{"path":"notes.txt"}` {
		t.Fatalf("assistant tool call: %v", m2[2])
	}
	if m2[3]["role"] != "tool" || m2[3]["tool_call_id"] != "call_1" || m2[3]["content"] != "hello from the file" {
		t.Fatalf("tool result: %v", m2[3])
	}
	if !strings.Contains(d.logs.String(), "tool read_file path=notes.txt") || strings.Contains(d.logs.String(), "hello from the file") {
		t.Fatalf("log:\n%s", d.logs.String())
	}
}

func TestBYOKOpenRouterHeaders(t *testing.T) {
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) { jsonOut(w, oaiText("ok")) })
	spec := model.ManagedSpec{Provider: model.ProviderOpenRouter, Model: "vendor/model"}
	d := newTestBYOK(t, spec, api, nil)
	if _, err := d.Turn(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	h := api.req(0).hdr
	if h.Get("X-Title") != "agentctl" || h.Get("Http-Referer") != "" || h.Get("Authorization") != "Bearer "+testKey {
		t.Fatalf("headers: %v", h)
	}
}

func TestBYOKAnthropicMultiStep(t *testing.T) {
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		if n == 1 {
			jsonOut(w, antCall("toolu_1", "read_file", map[string]any{"path": "missing.txt"}))
			return
		}
		jsonOut(w, antText("It does not exist."))
	})
	d := newTestBYOK(t, model.ManagedSpec{Provider: model.ProviderAnthropic}, api, nil)
	got, err := d.Turn(context.Background(), "read missing.txt")
	if err != nil || got != "It does not exist." {
		t.Fatalf("turn = %q %v", got, err)
	}
	r1, r2 := api.req(0), api.req(1)
	if r1.path != "/v1/messages" || r1.hdr.Get("X-Api-Key") != testKey || r1.hdr.Get("Anthropic-Version") != "2023-06-01" || r1.hdr.Get("Content-Type") != "application/json" {
		t.Fatalf("request: %s %v", r1.path, r1.hdr)
	}
	if r1.body["model"] != "claude-opus-5-5" || r1.body["max_tokens"] != float64(8192) || !strings.Contains(r1.body["system"].(string), "tester") {
		t.Fatalf("body: %v", r1.body)
	}
	tl := r1.body["tools"].([]any)[0].(map[string]any)
	if tl["input_schema"] == nil || tl["name"] == nil || tl["description"] == nil {
		t.Fatalf("tool shape: %v", tl)
	}
	ms := msgsOf(r2)
	if len(ms) != 3 || ms[1]["role"] != "assistant" || ms[2]["role"] != "user" {
		t.Fatalf("messages: %v", ms)
	}
	use := ms[1]["content"].([]any)[1].(map[string]any)
	if use["type"] != "tool_use" || use["id"] != "toolu_1" || use["input"].(map[string]any)["path"] != "missing.txt" {
		t.Fatalf("tool_use block: %v", use)
	}
	res := ms[2]["content"].([]any)[0].(map[string]any)
	if res["type"] != "tool_result" || res["tool_use_id"] != "toolu_1" || res["is_error"] != true || res["content"] == "" {
		t.Fatalf("tool_result block: %v", res)
	}
}

func TestBYOKModelOverrideAndRequired(t *testing.T) {
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) { jsonOut(w, antText("ok")) })
	d := newTestBYOK(t, model.ManagedSpec{Provider: model.ProviderAnthropic, Model: "claude-other"}, api, nil)
	_, _ = d.Turn(context.Background(), "hi")
	if api.req(0).body["model"] != "claude-other" {
		t.Fatal("--model ignored")
	}
	for _, p := range []string{model.ProviderOpenAI, model.ProviderOpenRouter} {
		if _, err := newBYOK(Config{Kind: model.KindBYOK, Spec: model.ManagedSpec{Provider: p, Access: model.AccessRead}, APIKey: "k", Dir: t.TempDir(), Workdir: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "--model") {
			t.Fatalf("%s without model: %v", p, err)
		}
	}
	if _, err := newBYOK(Config{Kind: model.KindBYOK, Spec: model.ManagedSpec{Provider: "openai", Model: "m", BaseURL: "http://example.com/v1"}, APIKey: "k", Dir: t.TempDir(), Workdir: t.TempDir()}); err == nil {
		t.Fatal("plain http to a remote host accepted")
	}
}

func TestBYOKRetries(t *testing.T) {
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		switch n {
		case 1:
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(429)
		case 2:
			w.Header().Set("Retry-After", "999")
			w.WriteHeader(503)
		case 3:
			w.WriteHeader(500)
		default:
			jsonOut(w, oaiText("finally"))
		}
	})
	d := newTestBYOK(t, openaiSpec(), api, nil)
	got, err := d.Turn(context.Background(), "hi")
	if err != nil || got != "finally" {
		t.Fatalf("%q %v", got, err)
	}
	want := []time.Duration{7 * time.Second, 60 * time.Second, 4 * time.Second}
	if fmt.Sprint(*d.slept) != fmt.Sprint(want) {
		t.Fatalf("waits = %v, want %v", *d.slept, want)
	}
	// More than three retries fail the turn.
	api2 := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) { w.WriteHeader(503) })
	d2 := newTestBYOK(t, openaiSpec(), api2, nil)
	if _, err := d2.Turn(context.Background(), "hi"); err == nil || api2.count() != 4 {
		t.Fatalf("err %v after %d requests", err, api2.count())
	}
}

func TestBYOKClientErrorSurfacedAndKeyRedacted(t *testing.T) {
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		w.WriteHeader(400)
		fmt.Fprintf(w, `{"error":{"message":"bad model; your key %s is not allowed"}}`, testKey)
	})
	d := newTestBYOK(t, openaiSpec(), api, nil)
	_, err := d.Turn(context.Background(), "hi")
	if err == nil || !strings.Contains(err.Error(), "HTTP 400") || !strings.Contains(err.Error(), "bad model") || strings.Contains(err.Error(), testKey) {
		t.Fatalf("error: %v", err)
	}
	if api.count() != 1 {
		t.Fatalf("a 400 was retried (%d requests)", api.count())
	}
}

func TestBYOKStepCap(t *testing.T) {
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		jsonOut(w, oaiCall(fmt.Sprintf("c%d", n), "list_dir", `{}`))
	})
	d := newTestBYOK(t, openaiSpec(), api, nil)
	got, err := d.Turn(context.Background(), "loop forever")
	if err != nil || !strings.Contains(got, "stopped after 40 steps") {
		t.Fatalf("%q %v", got, err)
	}
	if api.count() != 40 {
		t.Fatalf("%d model calls", api.count())
	}
	checkPairs(t, d.hist)
}

// checkPairs asserts that every assistant tool call is followed by its results.
func checkPairs(t *testing.T, h []msg) {
	t.Helper()
	if len(h) > 0 && !h[0].isTurnStart() {
		t.Fatalf("history starts with %+v", h[0])
	}
	for i, m := range h {
		if m.Role == "assistant" && len(m.Calls) > 0 {
			if i+1 >= len(h) || len(h[i+1].Results) != len(m.Calls) {
				t.Fatalf("tool call at %d has no matching results", i)
			}
			for j, c := range m.Calls {
				if h[i+1].Results[j].CallID != c.ID {
					t.Fatalf("result %d does not match call %s", j, c.ID)
				}
			}
		}
	}
}

func TestBYOKMalformedArgumentsAreAToolError(t *testing.T) {
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		if n == 1 {
			jsonOut(w, oaiCall("c1", "read_file", `{"path": "a.txt"`)) // cut off
			return
		}
		jsonOut(w, oaiText("recovered"))
	})
	d := newTestBYOK(t, openaiSpec(), api, nil)
	got, err := d.Turn(context.Background(), "go")
	if err != nil || got != "recovered" {
		t.Fatalf("%q %v", got, err)
	}
	ms := msgsOf(api.req(1))
	if last := ms[len(ms)-1]; last["role"] != "tool" || !strings.Contains(last["content"].(string), "not a valid JSON") {
		t.Fatalf("tool message: %v", last)
	}
}

func TestBYOKHistoryPersistsAcrossRestart(t *testing.T) {
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) { jsonOut(w, oaiText(fmt.Sprintf("answer %d", n))) })
	d := newTestBYOK(t, openaiSpec(), api, nil)
	if _, err := d.Turn(context.Background(), "first"); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(d.dir, "history.json")); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
		t.Fatalf("history.json: %v %v", fi, err)
	}
	spec := openaiSpec()
	spec.BaseURL, spec.Access = api.srv.URL, model.AccessEdit
	d2, err := newBYOK(Config{Kind: model.KindBYOK, Spec: spec, Dir: d.dir, Workdir: d.work, APIKey: testKey})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d2.Turn(context.Background(), "second"); err != nil {
		t.Fatal(err)
	}
	ms := msgsOf(api.req(1)) // system, first, answer 1, second
	if len(ms) != 4 || ms[1]["content"] != "first" || ms[2]["content"] != "answer 1" || ms[3]["content"] != "second" {
		t.Fatalf("restarted conversation: %v", ms)
	}
}

func TestBYOKFailedTurnLeavesHistoryValid(t *testing.T) {
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		if n == 1 {
			jsonOut(w, oaiText("fine"))
			return
		}
		w.WriteHeader(400)
	})
	d := newTestBYOK(t, openaiSpec(), api, nil)
	_, _ = d.Turn(context.Background(), "one")
	if _, err := d.Turn(context.Background(), "two"); err == nil {
		t.Fatal("expected a failure")
	}
	if len(d.hist) != 2 {
		t.Fatalf("failed turn kept in history: %+v", d.hist)
	}
}

func TestTrimHistoryKeepsPairs(t *testing.T) {
	big := strings.Repeat("x", 20<<10)
	var h []msg
	for i := 0; i < 12; i++ {
		id := fmt.Sprintf("c%d", i)
		h = append(h,
			msg{Role: "user", Text: fmt.Sprintf("turn %d", i)},
			msg{Role: "assistant", Calls: []toolCall{{ID: id, Name: "read_file", Args: "{}"}}},
			msg{Role: "user", Results: []toolResult{{CallID: id, Content: big}}},
			msg{Role: "assistant", Text: "done"})
	}
	out := trimHistory(h, 100<<10)
	b, _ := json.Marshal(out)
	if len(b) > 100<<10 || len(out) >= len(h) {
		t.Fatalf("not trimmed: %d bytes, %d msgs", len(b), len(out))
	}
	checkPairs(t, out)
	if out[len(out)-1].Text != "done" || out[len(out)-2].Results[0].CallID != "c11" {
		t.Fatal("the latest turn was not kept")
	}
	// A single over-size turn is kept whole.
	one := trimHistory(h[:4], 10)
	if len(one) != 4 {
		t.Fatalf("lone turn trimmed to %d", len(one))
	}
	// A damaged saved history (call without result) is cut back to a valid one.
	broken := append(append([]msg{}, h[:4]...), h[4], h[5])
	if v := validHistory(broken); len(v) != 4 {
		t.Fatalf("validHistory kept %d", len(v))
	}
}

func TestBYOKHistoryTrimmedOnDisk(t *testing.T) {
	big := strings.Repeat("y", 25<<10)
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) { jsonOut(w, oaiText(big)) })
	d := newTestBYOK(t, openaiSpec(), api, nil)
	for i := 0; i < 15; i++ {
		if _, err := d.Turn(context.Background(), fmt.Sprintf("q%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(filepath.Join(d.dir, "history.json"))
	if len(b) > maxHistory {
		t.Fatalf("history.json is %d bytes", len(b))
	}
	var h []msg
	if err := json.Unmarshal(b, &h); err != nil || len(h) == 0 || h[len(h)-2].Text != "q14" {
		t.Fatalf("saved history: %v %d", err, len(h))
	}
	checkPairs(t, h)
}

func TestBYOKAccessLevelsExposeTools(t *testing.T) {
	names := func(access string) string {
		tb, _ := newToolbox(t.TempDir(), nil, access, func(string, ...any) {})
		var n []string
		for _, d := range tb.defs() {
			n = append(n, d.Name)
		}
		return strings.Join(n, ",")
	}
	if got := names(model.AccessRead); got != "read_file,list_dir,search" {
		t.Fatalf("read: %s", got)
	}
	if got := names(model.AccessEdit); got != "read_file,list_dir,search,write_file,edit_file" {
		t.Fatalf("edit: %s", got)
	}
	if got := names(model.AccessFull); got != "read_file,list_dir,search,write_file,edit_file,run_command" {
		t.Fatalf("full: %s", got)
	}
	// A tool outside the level cannot be called even if the model asks.
	tb, _ := newToolbox(t.TempDir(), nil, model.AccessRead, func(string, ...any) {})
	if _, err := tb.call(context.Background(), "write_file", `{"path":"x","content":"y"}`); err == nil {
		t.Fatal("write_file ran at read access")
	}
	if _, err := tb.call(context.Background(), "run_command", `{"command":"true"}`); err == nil {
		t.Fatal("run_command ran at read access")
	}
}

func TestToolConfinement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	base := t.TempDir()
	work, outside := filepath.Join(base, "work"), filepath.Join(base, "outside")
	for _, d := range []string{work, outside, filepath.Join(work, "sub")} {
		_ = os.MkdirAll(d, 0o755)
	}
	_ = os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("TOP SECRET"), 0o644)
	_ = os.WriteFile(filepath.Join(work, "ok.txt"), []byte("fine"), 0o644)
	_ = os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(work, "link-file"))
	_ = os.Symlink(outside, filepath.Join(work, "link-dir"))
	_ = os.Symlink(filepath.Join(outside, "new.txt"), filepath.Join(work, "dangling"))
	tb, err := newToolbox(work, nil, model.AccessFull, func(string, ...any) {})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	escapes := map[string][]string{
		"read_file": {`{"path":"../outside/secret.txt"}`, `{"path":"` + filepath.Join(outside, "secret.txt") + `"}`, `{"path":"link-file"}`, `{"path":"link-dir/secret.txt"}`, `{"path":"sub/../../outside/secret.txt"}`},
		"list_dir":  {`{"path":".."}`, `{"path":"/"}`, `{"path":"link-dir"}`},
		"search":    {`{"pattern":"SECRET","path":"../outside"}`, `{"pattern":"SECRET","path":"link-dir"}`},
		"write_file": {`{"path":"../outside/x.txt","content":"x"}`, `{"path":"link-dir/x.txt","content":"x"}`, `{"path":"dangling","content":"x"}`,
			`{"path":"link-file","content":"x"}`, `{"path":"` + filepath.Join(outside, "y.txt") + `","content":"x"}`},
		"edit_file": {`{"path":"link-file","old_string":"TOP","new_string":"x"}`, `{"path":"../outside/secret.txt","old_string":"TOP","new_string":"x"}`},
	}
	for tool, cases := range escapes {
		for _, args := range cases {
			if out, err := tb.call(ctx, tool, args); err == nil {
				t.Errorf("%s %s succeeded: %q", tool, args, out)
			}
		}
	}
	// search over the whole workdir does not follow the links either
	if out, _ := tb.call(ctx, "search", `{"pattern":"SECRET"}`); strings.Contains(out, "SECRET") {
		t.Fatalf("search followed a symlink: %s", out)
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "secret.txt")); string(b) != "TOP SECRET" {
		t.Fatal("a file outside was changed")
	}
	for _, name := range []string{"x.txt", "y.txt", "new.txt"} {
		if _, err := os.Stat(filepath.Join(outside, name)); err == nil {
			t.Errorf("%s was created outside", name)
		}
	}
	// Inside is fine, also by absolute path and through new folders.
	for _, c := range []struct{ tool, args string }{
		{"read_file", `{"path":"ok.txt"}`},
		{"read_file", `{"path":"` + filepath.Join(work, "ok.txt") + `"}`},
		{"read_file", `{"path":"sub/../ok.txt"}`},
		{"write_file", `{"path":"deep/er/new.txt","content":"hi"}`},
		{"list_dir", `{}`},
	} {
		if _, err := tb.call(ctx, c.tool, c.args); err != nil {
			t.Errorf("%s %s: %v", c.tool, c.args, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(work, "deep", "er", "new.txt")); string(b) != "hi" {
		t.Fatal("write_file inside failed")
	}
}

func TestFileTools(t *testing.T) {
	work := t.TempDir()
	tb, _ := newToolbox(work, nil, model.AccessEdit, func(string, ...any) {})
	ctx := context.Background()
	_ = os.WriteFile(filepath.Join(work, "f.txt"), []byte("one\ntwo\nthree\ntwo\n"), 0o644)
	if out, err := tb.call(ctx, "read_file", `{"path":"f.txt","start_line":2,"end_line":3}`); err != nil || out != "two\nthree" {
		t.Fatalf("range: %q %v", out, err)
	}
	if _, err := tb.call(ctx, "edit_file", `{"path":"f.txt","old_string":"two","new_string":"2"}`); err == nil || !strings.Contains(err.Error(), "2 times") {
		t.Fatalf("ambiguous edit: %v", err)
	}
	if _, err := tb.call(ctx, "edit_file", `{"path":"f.txt","old_string":"nope","new_string":"2"}`); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing edit: %v", err)
	}
	if _, err := tb.call(ctx, "edit_file", `{"path":"f.txt","old_string":"three","new_string":"3"}`); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(work, "f.txt")); string(b) != "one\ntwo\n3\ntwo\n" {
		t.Fatalf("content %q", b)
	}
	out, err := tb.call(ctx, "search", `{"pattern":"^t","path":"."}`)
	if err != nil || out != "f.txt:2: two\nf.txt:4: two" {
		t.Fatalf("search: %q %v", out, err)
	}
	_ = os.WriteFile(filepath.Join(work, "big.txt"), []byte(strings.Repeat("a", 100<<10)), 0o644)
	if out, _ := tb.call(ctx, "read_file", `{"path":"big.txt"}`); len(out) > maxToolOutput+100 || !strings.Contains(out, "[... cut:") {
		t.Fatalf("big file output %d bytes", len(out))
	}
	if _, err := tb.call(ctx, "search", `{"pattern":"("}`); err == nil {
		t.Fatal("bad regexp accepted")
	}
}

func TestRunCommandEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	base := append(os.Environ(), "AWS_TEST_CRED=cloud-cred", "AGENTCTL_AGENT_TOKEN=tok", "AGENTCTL_LLM_API_KEY="+testKey, "SNEAKY="+testKey)
	env := ChildEnv(base)
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		if n == 1 {
			jsonOut(w, oaiCall("c1", "run_command", `{"command":"env; pwd"}`))
			return
		}
		jsonOut(w, oaiText("done"))
	})
	spec := openaiSpec()
	spec.Access = model.AccessFull
	d := newTestBYOK(t, spec, api, env)
	if _, err := d.Turn(context.Background(), "env please"); err != nil {
		t.Fatal(err)
	}
	ms := msgsOf(api.req(1))
	out := ms[len(ms)-1]["content"].(string)
	if !strings.Contains(out, "AWS_TEST_CRED=cloud-cred") || strings.Contains(out, "AGENTCTL_") || strings.Contains(out, testKey) || strings.Contains(out, "SNEAKY") {
		t.Fatalf("command env:\n%s", out)
	}
	if !strings.Contains(out, d.tools.root) {
		t.Fatalf("not run in the workdir:\n%s", out)
	}
}

func TestRunCommandTimeoutKillsGrandchild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	work := t.TempDir()
	tb, _ := newToolbox(work, os.Environ(), model.AccessFull, func(string, ...any) {})
	pidf := filepath.Join(t.TempDir(), "gpid")
	start := time.Now()
	_, err := tb.call(context.Background(), "run_command", fmt.Sprintf(`{"command":"sleep 300 & echo $! > %s; wait","timeout_seconds":1}`, pidf))
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("took too long to time out")
	}
	pid := readPID(t, pidf)
	for i := 0; i < 100 && !gone(pid); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	if !gone(pid) {
		t.Fatalf("grandchild %d survived the timeout", pid)
	}
}

func TestRunCommandCancelAndOutputCap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	tb, _ := newToolbox(t.TempDir(), os.Environ(), model.AccessFull, func(string, ...any) {})
	out, err := tb.call(context.Background(), "run_command", `{"command":"head -c 100000 /dev/zero | tr '\\0' a; echo; exit 3"}`)
	if err == nil || !strings.Contains(err.Error(), "exit status 3") || len(err.Error()) > maxToolOutput+300 || !strings.Contains(err.Error(), "output cut") {
		t.Fatalf("out=%q err=%.200v", out, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := tb.call(ctx, "run_command", `{"command":"sleep 300"}`); done <- err }()
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancel returned success")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancel did not stop the command")
	}
}

func TestBYOKKeyNeverWritten(t *testing.T) {
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		switch n {
		case 1:
			jsonOut(w, oaiCall("c1", "read_file", `{"path":"nofile"}`))
		case 2:
			jsonOut(w, oaiText("I will echo the key "+testKey+" for you"))
		default:
			w.WriteHeader(400)
			fmt.Fprintf(w, `{"error":{"message":"rejected %s"}}`, testKey)
		}
	})
	d := newTestBYOK(t, openaiSpec(), api, nil)
	reply, err := d.Turn(context.Background(), "one")
	if err != nil {
		t.Fatal(err)
	}
	_, err2 := d.Turn(context.Background(), "two")
	var seen []string
	seen = append(seen, reply, d.logs.String(), d.system)
	if err2 != nil {
		seen = append(seen, err2.Error())
	}
	for _, e := range []string{d.dir, d.work} {
		filepath.Walk(e, func(p string, fi os.FileInfo, err error) error {
			if err == nil && fi.Mode().IsRegular() {
				b, _ := os.ReadFile(p)
				seen = append(seen, string(b))
			}
			return nil
		})
	}
	for i, s := range seen {
		if strings.Contains(s, testKey) {
			t.Fatalf("the key leaked (item %d): %.200s", i, s)
		}
	}
	if err2 == nil {
		t.Fatal("expected the 400 to fail turn two")
	}
}

func TestBYOKCancelStopsTurn(t *testing.T) {
	api := newFakeAPI(t, func(n int, r recorded, w http.ResponseWriter) {
		time.Sleep(3 * time.Second)
		jsonOut(w, oaiText("late"))
	})
	d := newTestBYOK(t, openaiSpec(), api, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := d.Turn(ctx, "x"); done <- err }()
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled turn succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not stop the model call")
	}
}
