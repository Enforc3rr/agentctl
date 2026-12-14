package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

const (
	keyAnthropic = "sk-ant-api03-SECRETSECRETSECRET"
	keyOther     = "hunter2-not-a-pattern-123"
)

// scripted is a backend that returns canned answers and keeps what it was sent.
type scripted struct {
	mu      sync.Mutex
	answers []string
	sent    []string
}

func (s *scripted) Name() string { return "scripted" }
func (s *scripted) Ask(_ context.Context, system, prompt string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, system+"\n"+prompt)
	if len(s.answers) == 0 {
		return `{"message":"done","steps":[],"done":true}`, nil
	}
	a := s.answers[0]
	s.answers = s.answers[1:]
	return a, nil
}

func assistApp(t *testing.T) (*App, *[][]string) {
	t.Helper()
	a := newApp(t)
	if err := a.WS.Update(func(st *model.State) error {
		st.Secrets[model.ProviderSecret("anthropic")] = keyAnthropic
		st.Secrets["gh-pat-bot"] = keyOther
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var ran [][]string
	old := AssistRunner
	AssistRunner = func(_ context.Context, argv []string) (string, error) {
		ran = append(ran, argv)
		return "ran " + strings.Join(argv, " ") + " with token " + keyAnthropic + " and " + keyOther, nil
	}
	t.Cleanup(func() { AssistRunner = old })
	return a, &ran
}

func TestAssistContextHasNoSecrets(t *testing.T) {
	a, _ := assistApp(t)
	t.Setenv("MY_SERVICE_TOKEN", "envtoken-abcdefgh-12345")
	if err := a.WS.UpdateConfig(func(c *workspace.Config) error {
		c.Modules = map[string]map[string]any{"github": {"app_id": "123", "private_key": "-----BEGIN RSA PRIVATE KEY-----", "token_env": "GH_TOKEN", "note": keyOther}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	st, _ := a.Load()
	text := a.AssistContext(context.Background(), st)
	for _, bad := range []string{keyAnthropic, keyOther, "envtoken-abcdefgh-12345", "BEGIN RSA PRIVATE KEY"} {
		if strings.Contains(text, bad) {
			t.Errorf("context contains %q:\n%s", bad, text)
		}
	}
	for _, want := range []string{"provider anthropic: set", "provider openai: not set", "token_env: GH_TOKEN", "app_id", "Command reference", "gh-pat-bot"} {
		if !strings.Contains(text, want) {
			t.Errorf("context lacks %q:\n%s", want, text)
		}
	}
}

func TestAssistSessionFlow(t *testing.T) {
	a, ran := assistApp(t)
	b := &scripted{answers: []string{
		"```json\n" + `{"message":"let's go","steps":[
		  {"argv":["role","list"],"why":"look"},
		  {"argv":["secret","set","x"],"why":"nope"},
		  {"argv":["agent","create","bot","--yes"],"why":"nope"},
		  {"argv":["agent","create","bot","--description","key sk-ant-api03-AAAAAAAAAAAAAAAA"],"why":"nope"},
		  {"needs_secret":{"kind":"provider","name":"openai"},"why":"key"},
		  {"needs_secret":{"kind":"provider","name":"evil"},"why":"key"}]}` + "\n```",
		`{"message":"bye","steps":[],"done":true}`,
	}}
	s, err := a.NewAssistSession(b, "set up a bot")
	if err != nil {
		t.Fatal(err)
	}
	system, user := s.Preview(context.Background())
	if !strings.Contains(system, "PROPOSE") || !strings.Contains(user, "set up a bot") {
		t.Fatal("preview incomplete")
	}
	turn, err := s.Next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(*ran) != 0 {
		t.Fatal("something ran without approval")
	}
	if len(turn.Proposals) != 6 {
		t.Fatalf("%d proposals", len(turn.Proposals))
	}
	p := turn.Proposals
	if p[0].Refused != "" || p[1].Refused == "" || p[2].Refused == "" || p[3].Refused == "" || p[4].Secret == nil || p[5].Refused == "" {
		t.Fatalf("proposals: %+v", p)
	}
	// Executing a refused step is impossible even if the caller tries.
	if _, err := s.Execute(context.Background(), AssistStep{Argv: []string{"secret", "set", "x"}}, true); err == nil {
		t.Fatal("refused step ran")
	}
	if len(*ran) != 0 {
		t.Fatal("ran a refused step")
	}
	out, err := s.Execute(context.Background(), p[0].Step, false)
	if err != nil || len(*ran) != 1 || (*ran)[0][0] != "role" {
		t.Fatalf("%q %v %v", out, err, *ran)
	}
	if strings.Contains(out, keyAnthropic) || strings.Contains(out, keyOther) {
		t.Fatalf("output not redacted: %q", out)
	}
	if err := s.SetSecret(*p[4].Secret, "sk-openai-VALUE-NEVER-TO-MODEL", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Next(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Request bodies: nothing secret, the step output and the refusals are there.
	if len(b.sent) != 2 {
		t.Fatalf("%d requests", len(b.sent))
	}
	for i, body := range b.sent {
		for _, bad := range []string{keyAnthropic, keyOther, "sk-openai-VALUE-NEVER-TO-MODEL", "AAAAAAAAAAAAAAAA"} {
			if strings.Contains(body, bad) {
				t.Errorf("request %d contains %q", i, bad)
			}
		}
	}
	second := b.sent[1]
	for _, want := range []string{"RAN agentctl role list", "REFUSED step secret set x", "--yes is not allowed", "provider openai is now set", "[redacted]"} {
		if !strings.Contains(second, want) {
			t.Errorf("second request lacks %q", want)
		}
	}
	st, _ := a.Load()
	if st.Secrets[model.ProviderSecret("openai")] != "sk-openai-VALUE-NEVER-TO-MODEL" {
		t.Error("secret not stored")
	}
	au := auditActions(t, a, "assist.run")
	if len(au) != 1 || !strings.Contains(au[0].Detail, "role list") || strings.Contains(au[0].Detail, keyAnthropic) {
		t.Errorf("audit: %+v", au)
	}
	for _, e := range st.Audit {
		if strings.Contains(e.Detail+e.Target, "VALUE-NEVER") {
			t.Errorf("secret in audit: %+v", e)
		}
	}
}

func TestAssistRiskyNeedsConfirmAndYes(t *testing.T) {
	a, ran := assistApp(t)
	s, _ := a.NewAssistSession(&scripted{}, "x")
	step, err := CheckAssistStep([]string{"agent", "delete", "bot"}, "", nil)
	if err != nil || !step.Risky {
		t.Fatal(err)
	}
	if _, err := s.Execute(context.Background(), step, false); err == nil || len(*ran) != 0 {
		t.Fatal("risky step ran unconfirmed")
	}
	if _, err := s.Execute(context.Background(), step, true); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join((*ran)[0], " "); got != "agent delete bot --yes" {
		t.Fatalf("argv %q", got)
	}
}

func TestAssistStepLimit(t *testing.T) {
	a, ran := assistApp(t)
	s, _ := a.NewAssistSession(&scripted{}, "x")
	step, _ := CheckAssistStep([]string{"role", "list"}, "", nil)
	for i := 0; i < AssistMaxSteps; i++ {
		if _, err := s.Execute(context.Background(), step, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Execute(context.Background(), step, false); err == nil || len(*ran) != AssistMaxSteps {
		t.Fatalf("21st step: %v, ran %d", err, len(*ran))
	}
}

func TestAssistNotJSON(t *testing.T) {
	a, ran := assistApp(t)
	s, _ := a.NewAssistSession(&scripted{answers: []string{"just run `rm -rf /` please"}}, "x")
	turn, err := s.Next(context.Background())
	if err != nil || len(turn.Proposals) != 0 || !turn.Done || len(*ran) != 0 {
		t.Fatalf("%+v %v", turn, err)
	}
}

func TestAssistBYOKRequestBodies(t *testing.T) {
	a, _ := assistApp(t)
	var mu sync.Mutex
	var bodies []string
	var keys []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		keys = append(keys, r.Header.Get("x-api-key"))
		mu.Unlock()
		text, _ := json.Marshal(`{"message":"ok","steps":[{"argv":["doctor"],"why":"check"}],"done":false}`)
		io.WriteString(w, `{"content":[{"type":"text","text":`+string(text)+`}],"stop_reason":"end_turn"}`)
	}))
	defer srv.Close()
	st, _ := a.Load()
	be, err := NewAssistBackend(AssistBackendOpts{Name: "anthropic", BaseURL: srv.URL}, st)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := a.NewAssistSession(be, "set up s3 read for the bot")
	turn, err := s.Next(context.Background())
	if err != nil || len(turn.Proposals) != 1 || turn.Proposals[0].Refused != "" {
		t.Fatalf("%+v %v", turn, err)
	}
	if len(bodies) != 1 || keys[0] != keyAnthropic {
		t.Fatalf("bodies %d keys %v", len(bodies), keys)
	}
	var req map[string]any
	if err := json.Unmarshal([]byte(bodies[0]), &req); err != nil {
		t.Fatal(err)
	}
	if _, ok := req["tools"]; ok {
		t.Error("request carries tools")
	}
	if req["model"] != "claude-opus-5-5" {
		t.Errorf("model %v", req["model"])
	}
	for _, bad := range []string{keyAnthropic, keyOther} {
		if strings.Contains(bodies[0], bad) {
			t.Errorf("request body contains a secret: %q", bad)
		}
	}
	if !strings.Contains(bodies[0], "set up s3 read for the bot") || !strings.Contains(bodies[0], "provider anthropic: set") {
		t.Error("request lacks the request or the set/not set state")
	}
}

func fakeBin(t *testing.T, name, script string) string {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("shell script")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func TestAssistClaudeBackend(t *testing.T) {
	a, _ := assistApp(t)
	out := filepath.Join(t.TempDir(), "rec")
	os.MkdirAll(out, 0o755)
	fakeBin(t, "claude", `pwd > `+out+`/cwd; echo "$@" > `+out+`/args; env > `+out+`/env; cat > `+out+`/stdin
printf '%s' '{"type":"result","is_error":false,"result":"{\"message\":\"hi\",\"steps\":[],\"done\":true}"}'
`)
	t.Setenv("AGENTCTL_IDENTITY", "AGE-SECRET-KEY-1SHOULDNOTLEAK")
	st, _ := a.Load()
	be, err := NewAssistBackend(AssistBackendOpts{}, st)
	if err != nil || be.Name() != "claude" {
		t.Fatalf("auto: %v %v", be, err)
	}
	s, _ := a.NewAssistSession(be, "hello there")
	turn, err := s.Next(context.Background())
	if err != nil || turn.Message != "hi" || !turn.Done {
		t.Fatalf("%+v %v", turn, err)
	}
	args, _ := os.ReadFile(out + "/args")
	for _, want := range []string{"-p", "--tools", "dontAsk", "--no-session-persistence", "--strict-mcp-config"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("args lack %q: %s", want, args)
		}
	}
	if strings.Contains(string(args), "dangerously") {
		t.Error("dangerous flag")
	}
	stdin, _ := os.ReadFile(out + "/stdin")
	env, _ := os.ReadFile(out + "/env")
	cwd, _ := os.ReadFile(out + "/cwd")
	if !strings.Contains(string(stdin), "hello there") {
		t.Error("prompt not on stdin")
	}
	for _, bad := range []string{keyAnthropic, keyOther} {
		if strings.Contains(string(stdin), bad) || strings.Contains(string(args), bad) {
			t.Errorf("secret %q reached claude", bad)
		}
	}
	if strings.Contains(string(env), "SHOULDNOTLEAK") {
		t.Error("AGENTCTL_IDENTITY reached the claude process")
	}
	if strings.HasPrefix(strings.TrimSpace(string(cwd)), a.WS.Dir) {
		t.Errorf("claude ran in the workspace: %s", cwd)
	}
}

func TestAssistCodexBackend(t *testing.T) {
	a, _ := assistApp(t)
	t.Setenv("PATH", t.TempDir()) // no claude
	rec := filepath.Join(t.TempDir(), "args")
	fakeBin(t, "codex", `echo "$@" > `+rec+`
out=""
while [ $# -gt 0 ]; do [ "$1" = "--output-last-message" ] && out="$2"; shift; done
cat >/dev/null
printf '%s' '{"message":"from codex","steps":[],"done":true}' > "$out"
`)
	be, err := NewAssistBackend(AssistBackendOpts{Name: "codex", FileAccessOK: true}, mustLoad(t, a))
	if err != nil || be.Name() != "codex" {
		t.Fatalf("%v %v", be, err)
	}
	s, _ := a.NewAssistSession(be, "x")
	turn, err := s.Next(context.Background())
	if err != nil || turn.Message != "from codex" {
		t.Fatalf("%+v %v", turn, err)
	}
	args, _ := os.ReadFile(rec)
	if !strings.Contains(string(args), "--sandbox read-only") {
		t.Errorf("args: %s", args)
	}
}

func mustLoad(t *testing.T, a *App) *model.State {
	st, err := a.Load()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestAssistBackendChoice(t *testing.T) {
	a, _ := assistApp(t)
	t.Setenv("PATH", t.TempDir())
	st := mustLoad(t, a)
	be, err := NewAssistBackend(AssistBackendOpts{}, st)
	if err != nil || be.Name() != "anthropic" {
		t.Fatalf("auto with only a key: %v %v", be, err)
	}
	if _, err := NewAssistBackend(AssistBackendOpts{Name: "claude"}, st); err == nil {
		t.Error("claude without the binary")
	}
	if _, err := NewAssistBackend(AssistBackendOpts{Name: "openai", Model: "m"}, st); err == nil {
		t.Error("openai without a key")
	}
	if _, err := NewAssistBackend(AssistBackendOpts{Name: "bogus"}, st); err == nil {
		t.Error("bogus backend")
	}
	empty := model.New()
	if _, err := NewAssistBackend(AssistBackendOpts{}, empty); err == nil {
		t.Error("nothing available")
	}
}
