package agentrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// The conversation is kept in a provider-neutral form and converted for each
// API call, so history.json does not depend on which provider is in use.

type toolDef struct {
	Name        string
	Description string
	Schema      map[string]any
}

// toolCall is a tool use requested by the model. Args is the JSON text of the
// arguments exactly as the model sent it (it may be malformed for OpenAI).
type toolCall struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Args string `json:"args"`
}

type toolResult struct {
	CallID  string `json:"call_id"`
	Content string `json:"content"`
	IsError bool   `json:"is_error,omitempty"`
}

// msg is one message: a user text, an assistant answer (text and/or tool
// calls), or the user-side results of the previous assistant's tool calls.
type msg struct {
	Role    string       `json:"role"` // user or assistant
	Text    string       `json:"text,omitempty"`
	Calls   []toolCall   `json:"calls,omitempty"`
	Results []toolResult `json:"results,omitempty"`
}

// isTurnStart reports whether m is a user prompt (not a tool result).
func (m msg) isTurnStart() bool { return m.Role == "user" && len(m.Results) == 0 }

type answer struct {
	Text  string
	Calls []toolCall
	Cut   bool // the model hit its output limit (tool calls in it are incomplete)
	// Refused is set when the model refused (its explanation, maybe empty);
	// Filtered when the provider's content filter blocked the answer.
	Refused  *string
	Filtered bool
}

// apiErr is an error answer from the provider.
type apiErr struct {
	Status int
	Code   string
	Msg    string
}

func (e *apiErr) Error() string { return fmt.Sprintf("provider error (HTTP %d): %s", e.Status, e.Msg) }

// isContextLength reports whether err says the prompt was too long.
func isContextLength(err error) bool {
	var e *apiErr
	if !errors.As(err, &e) || e.Status != http.StatusBadRequest {
		return false
	}
	if e.Code == "context_length_exceeded" {
		return true
	}
	l := strings.ToLower(e.Msg)
	for _, w := range []string{"context length", "context window", "maximum context", "prompt is too long", "too long", "too many tokens"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

type provider interface {
	chat(ctx context.Context, system string, msgs []msg, tools []toolDef, out *textOut) (answer, error)
}

// Provider endpoints and defaults.
const (
	anthropicBase    = "https://api.anthropic.com"
	openaiBase       = "https://api.openai.com/v1"
	openrouterBase   = "https://openrouter.ai/api/v1"
	anthropicVersion = "2023-06-01"
	// DefaultAnthropicModel is used when an anthropic byok agent has no --model.
	DefaultAnthropicModel = "claude-opus-5-5"
	// DefaultOpenAIModel and DefaultOpenRouterModel are the suggestions the
	// launch form pre-fills (see app.DefaultModel). The provider code itself
	// still requires an explicit --model for these two.
	DefaultOpenAIModel     = "gpt-5"
	DefaultOpenRouterModel = "openai/gpt-5"
	anthropicMaxTokens     = 8192
	maxRetries             = 3
	maxRetryAfter          = 60 * time.Second
	maxRetryTime           = 3 * time.Minute // all retries of one request together
)

func newProvider(spec model.ManagedSpec, key string, h *httpAPI) (provider, error) {
	base := strings.TrimRight(spec.BaseURL, "/")
	switch spec.Provider {
	case model.ProviderAnthropic:
		if base == "" {
			base = anthropicBase
		}
		m := spec.Model
		if m == "" {
			m = DefaultAnthropicModel
		}
		return &anthropicAPI{h: h, base: base, model: m}, nil
	case model.ProviderOpenAI, model.ProviderOpenRouter:
		if spec.Model == "" {
			return nil, fmt.Errorf("%s agents need --model (there is no default)", spec.Provider)
		}
		if base == "" {
			base = openaiBase
			if spec.Provider == model.ProviderOpenRouter {
				base = openrouterBase
			}
		}
		return &openaiAPI{h: h, base: base, model: spec.Model, openrouter: spec.Provider == model.ProviderOpenRouter}, nil
	}
	return nil, fmt.Errorf("unknown provider %q", spec.Provider)
}

// httpAPI does the POSTs: retries, error messages and key redaction.
type httpAPI struct {
	client *http.Client
	key    string
	// sleep waits between retries; tests replace it.
	sleep func(ctx context.Context, d time.Duration) error
}

func newHTTPAPI(key string) *httpAPI {
	return &httpAPI{client: &http.Client{Timeout: 10 * time.Minute, CheckRedirect: sameHostRedirect}, key: key, sleep: func(ctx context.Context, d time.Duration) error {
		if !sleep(ctx, d) {
			return ctx.Err()
		}
		return nil
	}}
}

// sameHostRedirect never follows a redirect to another host (or from https to
// http), so the key header is not sent anywhere the endpoint did not name.
func sameHostRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("too many redirects")
	}
	first := via[0].URL
	if req.URL.Host != first.Host || (first.Scheme == "https" && req.URL.Scheme != "https") {
		return fmt.Errorf("refusing a redirect from %s to %s: the API key is not sent to another host", first.Host, req.URL.Host)
	}
	return nil
}

func (h *httpAPI) redact(s string) string {
	if h.key != "" {
		s = strings.ReplaceAll(s, h.key, "[redacted]")
	}
	return s
}

// post sends body as JSON and returns the response body of a 200. 429 and 5xx
// (and network errors) are retried up to three times, honouring Retry-After.
func (h *httpAPI) post(ctx context.Context, url string, headers map[string]string, body any) ([]byte, error) {
	var out []byte
	err := h.send(ctx, url, headers, body, func(resp *http.Response) (bool, error) {
		b, rerr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if rerr != nil {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			return true, errors.New(h.redact("the provider's answer was cut off while reading it: " + rerr.Error()))
		}
		out = b
		return false, nil
	})
	return out, err
}

// send is post with the handling of a 200 left to ok, which reads resp.Body
// (the caller closes nothing) and says whether a failure may be retried. The
// retry rule for streams lives in ok: it must say false once anything has
// reached the chat.
func (h *httpAPI) send(ctx context.Context, url string, headers map[string]string, body any, ok func(resp *http.Response) (retry bool, err error)) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	var lastErr error
	deadline := time.Now().Add(maxRetryTime)
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return errors.New(h.redact(err.Error()))
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := h.client.Do(req)
		wait := time.Duration(1<<attempt) * time.Second
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			lastErr = errors.New(h.redact("request failed: " + err.Error()))
			if strings.Contains(err.Error(), "refusing a redirect") {
				return lastErr
			}
		case resp.StatusCode == http.StatusOK:
			retry, err := ok(resp)
			resp.Body.Close()
			if err == nil {
				return nil
			}
			if !retry {
				return err
			}
			lastErr = err
		default:
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
			resp.Body.Close()
			code, msg := apiErrorParts(b)
			lastErr = &apiErr{Status: resp.StatusCode, Code: code, Msg: h.redact(msg)}
			if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500 {
				return lastErr // a 4xx other than 429 will not get better
			}
			if ra := retryAfter(resp.Header.Get("Retry-After")); ra >= 0 {
				wait = min(ra, maxRetryAfter)
			}
		}
		if attempt >= maxRetries || time.Now().Add(wait).After(deadline) {
			return lastErr
		}
		if err := h.sleep(ctx, wait); err != nil {
			return err
		}
	}
}

// retryAfter parses a Retry-After header (seconds or an HTTP date); -1 if absent.
func retryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return -1
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(time.Until(t), 0)
	}
	return -1
}

// apiErrorParts pulls the code and message out of an error body
// ({"error":{"message":...,"code":...}} for both providers).
func apiErrorParts(b []byte) (code, msg string) {
	var e struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(b, &e) == nil && len(e.Error) > 0 {
		var inner struct {
			Message string `json:"message"`
			Code    any    `json:"code"`
			Type    string `json:"type"`
		}
		if json.Unmarshal(e.Error, &inner) == nil && inner.Message != "" {
			if c, ok := inner.Code.(string); ok {
				code = c
			}
			return code, inner.Message
		}
		var s string
		if json.Unmarshal(e.Error, &s) == nil && s != "" {
			return "", s
		}
	}
	return "", cutRunes(strings.TrimSpace(string(b)), 500)
}

// ---------- anthropic ----------

type anthropicAPI struct {
	h     *httpAPI
	base  string
	model string
}

func (a *anthropicAPI) chat(ctx context.Context, system string, msgs []msg, tools []toolDef, out *textOut) (answer, error) {
	var ms []map[string]any
	for _, m := range msgs {
		var blocks []map[string]any
		switch {
		case m.Role == "assistant":
			if strings.TrimSpace(m.Text) != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": m.Text})
			}
			for _, c := range m.Calls {
				in := json.RawMessage(c.Args)
				if !json.Valid(in) || !strings.HasPrefix(strings.TrimSpace(c.Args), "{") {
					in = json.RawMessage("{}")
				}
				blocks = append(blocks, map[string]any{"type": "tool_use", "id": c.ID, "name": c.Name, "input": in})
			}
		case len(m.Results) > 0:
			for _, r := range m.Results {
				blocks = append(blocks, map[string]any{"type": "tool_result", "tool_use_id": r.CallID, "content": r.Content, "is_error": r.IsError})
			}
		default:
			t := m.Text
			if strings.TrimSpace(t) == "" {
				t = "(empty message)"
			}
			blocks = append(blocks, map[string]any{"type": "text", "text": t})
		}
		if len(blocks) == 0 {
			blocks = append(blocks, map[string]any{"type": "text", "text": "(empty response)"})
		}
		ms = append(ms, map[string]any{"role": m.Role, "content": blocks})
	}
	var ts []map[string]any
	for _, t := range tools {
		ts = append(ts, map[string]any{"name": t.Name, "description": t.Description, "input_schema": t.Schema})
	}
	body := map[string]any{"model": a.model, "max_tokens": anthropicMaxTokens, "system": system, "messages": ms}
	if len(ts) > 0 {
		body["tools"] = ts
	}
	hdr := map[string]string{"x-api-key": a.h.key, "anthropic-version": anthropicVersion}
	if out != nil {
		body["stream"] = true
		return a.h.stream(ctx, a.base+"/v1/messages", hdr, body, out, parseAnthropicSSE, parseAnthropicJSON)
	}
	raw, err := a.h.post(ctx, a.base+"/v1/messages", hdr, body)
	if err != nil {
		return answer{}, err
	}
	return parseAnthropicJSON(raw)
}

func parseAnthropicJSON(raw []byte) (answer, error) {
	var r struct {
		Content []struct {
			Type  string          `json:"type"`
			Text  string          `json:"text"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return answer{}, fmt.Errorf("cannot read the provider's answer: %w", err)
	}
	var out answer
	for _, c := range r.Content {
		switch c.Type {
		case "text":
			if strings.TrimSpace(c.Text) != "" {
				out.Text += c.Text
			}
		case "tool_use":
			args := string(c.Input)
			if args == "" || args == "null" {
				args = "{}"
			}
			out.Calls = append(out.Calls, toolCall{ID: c.ID, Name: c.Name, Args: args})
		}
	}
	out.Cut = r.StopReason == "max_tokens"
	if r.StopReason == "refusal" {
		reason := strings.TrimSpace(out.Text)
		out.Refused, out.Text, out.Calls = &reason, "", nil
	}
	return out, nil
}

// ---------- openai and openrouter (chat completions) ----------

type openaiAPI struct {
	h          *httpAPI
	base       string
	model      string
	openrouter bool
}

func (o *openaiAPI) chat(ctx context.Context, system string, msgs []msg, tools []toolDef, out *textOut) (answer, error) {
	ms := []map[string]any{{"role": "system", "content": system}}
	for _, m := range msgs {
		switch {
		case m.Role == "assistant":
			am := map[string]any{"role": "assistant"}
			if strings.TrimSpace(m.Text) != "" {
				am["content"] = m.Text
			} else {
				am["content"] = nil
			}
			var calls []map[string]any
			for _, c := range m.Calls {
				calls = append(calls, map[string]any{"id": c.ID, "type": "function", "function": map[string]any{"name": c.Name, "arguments": c.Args}})
			}
			if calls != nil {
				am["tool_calls"] = calls
			}
			ms = append(ms, am)
		case len(m.Results) > 0:
			for _, r := range m.Results {
				ms = append(ms, map[string]any{"role": "tool", "tool_call_id": r.CallID, "content": r.Content})
			}
		default:
			t := m.Text
			if strings.TrimSpace(t) == "" {
				t = "(empty message)"
			}
			ms = append(ms, map[string]any{"role": "user", "content": t})
		}
	}
	var ts []map[string]any
	for _, t := range tools {
		ts = append(ts, map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Description, "parameters": t.Schema}})
	}
	// No max_tokens: newer OpenAI models reject it.
	body := map[string]any{"model": o.model, "messages": ms}
	if len(ts) > 0 {
		body["tools"] = ts
	}
	hdr := map[string]string{"Authorization": "Bearer " + o.h.key}
	if o.openrouter {
		hdr["X-Title"] = "agentctl"
	}
	if out != nil {
		body["stream"] = true
		return o.h.stream(ctx, o.base+"/chat/completions", hdr, body, out, parseOpenAISSE, parseOpenAIJSON)
	}
	raw, err := o.h.post(ctx, o.base+"/chat/completions", hdr, body)
	if err != nil {
		return answer{}, err
	}
	return parseOpenAIJSON(raw)
}

func parseOpenAIJSON(raw []byte) (answer, error) {
	var r struct {
		Choices []struct {
			Message struct {
				Content   *string `json:"content"`
				Refusal   *string `json:"refusal"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return answer{}, fmt.Errorf("cannot read the provider's answer: %w", err)
	}
	if len(r.Choices) == 0 {
		return answer{}, errors.New("the provider's answer has no choices")
	}
	c := r.Choices[0]
	var out answer
	if c.Message.Content != nil && strings.TrimSpace(*c.Message.Content) != "" {
		out.Text = *c.Message.Content
	}
	for _, tc := range c.Message.ToolCalls {
		out.Calls = append(out.Calls, toolCall{ID: tc.ID, Name: tc.Function.Name, Args: tc.Function.Arguments})
	}
	out.Cut = c.FinishReason == "length"
	switch {
	case c.Message.Refusal != nil && strings.TrimSpace(*c.Message.Refusal) != "":
		r := strings.TrimSpace(*c.Message.Refusal)
		out.Refused, out.Text, out.Calls = &r, "", nil
	case c.FinishReason == "content_filter":
		out.Filtered, out.Calls = true, nil
	}
	return out, nil
}
