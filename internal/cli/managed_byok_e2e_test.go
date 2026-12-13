package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestBYOKEndToEnd runs the real binary: provider set, launch --kind byok
// against a fake OpenAI-compatible server, chat (with a tool call), stop.
func TestBYOKEndToEnd(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("unix only")
	}
	const key = "sk-e2e-0123456789-secret"
	var seenAuth []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = append(seenAuth, r.Header.Get("Authorization"))
		var body struct {
			Messages []map[string]any `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		last := body.Messages[len(body.Messages)-1]
		w.Header().Set("Content-Type", "application/json")
		if last["role"] == "user" && strings.Contains(last["content"].(string), "list") {
			_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"tool_calls","message":{"content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"list_dir","arguments":"{}"}}]}}]}`))
			return
		}
		text := "byok says: " + last["content"].(string)
		out, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": text}}}})
		_, _ = w.Write(out)
	}))
	defer fake.Close()

	root, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	bin := filepath.Join(root, "agentctl")
	if out, err := exec.Command("go", "build", "-o", bin, "github.com/Enforc3rr/agentctl/cmd/agentctl").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	ws := filepath.Join(root, "w")
	env := append(os.Environ(),
		"AGENTCTL_IDENTITY_FILE="+filepath.Join(root, "id.txt"),
		"AGENTCTL_CACHE_DIR="+filepath.Join(root, "cache"),
		"AGENTCTL_WORKSPACE="+ws, "AGENTCTL_NO_ANIMATION=1")
	ac := func(stdin string, args ...string) (string, error) {
		c := exec.Command(bin, args...)
		c.Env = env
		c.Stdin = strings.NewReader(stdin)
		var out bytes.Buffer
		c.Stdout, c.Stderr = &out, &out
		err := c.Run()
		return out.String(), err
	}
	if out, err := ac("", "init", ws); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	ctx, cancel := context.WithCancel(context.Background())
	serve := exec.CommandContext(ctx, bin, "serve")
	serve.Env = env
	if err := serve.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = serve.Wait() })
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(filepath.Join(ws, ".agentctl", "control.sock")); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if out, err := ac(key+"\n", "provider", "set", "openai"); err != nil {
		t.Fatalf("provider set: %v\n%s", err, out)
	}
	// Without a model the launch is refused before anything is created.
	if _, err := ac("", "launch", "nomodel", "--kind", "byok", "--provider", "openai", "--base-url", fake.URL); err == nil {
		t.Fatal("launch without --model succeeded")
	}
	if out, err := ac("", "launch", "bk", "--kind", "byok", "--provider", "openai", "--model", "gpt-e2e", "--base-url", fake.URL, "--access", "read"); err != nil {
		t.Fatalf("launch: %v\n%s", err, out)
	}
	t.Cleanup(func() { _, _ = ac("", "agent", "stop", "bk") })
	out, err := ac("", "chat", "bk", "-m", "hello", "--wait", "20s")
	if err != nil || strings.TrimSpace(out) != "byok says: hello" {
		t.Fatalf("chat: %v %q", err, out)
	}
	if out, err := ac("", "chat", "bk", "-m", "please list files", "--wait", "20s"); err != nil || !strings.Contains(out, "byok says:") {
		t.Fatalf("tool turn: %v %q", err, out)
	}
	for _, a := range seenAuth {
		if a != "Bearer "+key {
			t.Fatalf("Authorization = %q", a)
		}
	}
	logs, _ := ac("", "agent", "logs", "bk")
	if strings.Contains(logs, key) || !strings.Contains(logs, "tool list_dir") {
		t.Fatalf("agent.log:\n%s", logs)
	}
	show, _ := ac("", "--json", "agent", "show", "bk")
	i := strings.Index(show, `"handle": "`)
	hs := show[i+len(`"handle": "`):]
	spid, _ := strconv.Atoi(hs[:strings.IndexAny(hs, `:"`)])
	if out, err := ac("", "agent", "stop", "bk"); err != nil {
		t.Fatalf("stop: %v\n%s", err, out)
	}
	for i := 0; i < 100 && !procGone(spid); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	if !procGone(spid) {
		t.Fatalf("supervisor %d still running", spid)
	}
	// the key is in no file of the workspace
	filepath.Walk(ws, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), key) {
				t.Errorf("key found in %s", p)
			}
		}
		return nil
	})
}
