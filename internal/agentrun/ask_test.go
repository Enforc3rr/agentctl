package agentrun

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAskNoToolsAnthropicAndOpenAI(t *testing.T) {
	var bodies []string
	var hdrs []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		hdrs = append(hdrs, r.Header.Clone())
		if strings.HasSuffix(r.URL.Path, "/messages") {
			io.WriteString(w, `{"content":[{"type":"text","text":" hello "}],"stop_reason":"end_turn"}`)
			return
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"hi"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	got, err := Ask(context.Background(), "anthropic", "", srv.URL, "sk-test-123", "SYS", "PROMPT")
	if err != nil || got != "hello" {
		t.Fatalf("anthropic: %q %v", got, err)
	}
	got, err = Ask(context.Background(), "openai", "gpt-x", srv.URL, "sk-test-456", "SYS", "PROMPT")
	if err != nil || got != "hi" {
		t.Fatalf("openai: %q %v", got, err)
	}
	for i, b := range bodies {
		var m map[string]any
		if err := json.Unmarshal([]byte(b), &m); err != nil {
			t.Fatal(err)
		}
		if _, ok := m["tools"]; ok {
			t.Errorf("request %d carries tools: %s", i, b)
		}
		if strings.Contains(b, "sk-test") {
			t.Errorf("request %d body contains the key", i)
		}
	}
	if hdrs[0].Get("x-api-key") != "sk-test-123" || hdrs[1].Get("Authorization") != "Bearer sk-test-456" {
		t.Errorf("auth headers: %v %v", hdrs[0], hdrs[1])
	}
	if _, err := Ask(context.Background(), "openai", "", srv.URL, "k", "s", "p"); err == nil {
		t.Error("openai without a model must fail")
	}
	if _, err := Ask(context.Background(), "anthropic", "", srv.URL, "", "s", "p"); err == nil {
		t.Error("no key must fail")
	}
}
