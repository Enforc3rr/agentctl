package agentrun

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"
)

// textOut carries the model's text, as it arrives, to the chat. It redacts
// the API key (also when the key is split across two pieces: a tail that
// could still become the key is held back until the next piece decides) and
// tells the sink to start over when a new model call of the same turn begins
// to write text again, because the final reply is only the last call's text.
type textOut struct {
	key  string
	sink *Streamer

	hold    string // a tail that may be the start of the key
	emitted int    // bytes sent in this request (the retry rule)
	ever    bool   // text was sent earlier in the turn
}

func newTextOut(key string, sink *Streamer) *textOut { return &textOut{key: key, sink: sink} }

// begin starts a request (or a retry of one).
func (o *textOut) begin() { o.hold, o.emitted = "", 0 }

func (o *textOut) streamed() bool { return o.emitted > 0 }

func (o *textOut) send(s string) {
	if s == "" {
		return
	}
	if o.emitted == 0 && o.ever {
		o.sink.Reset()
	}
	o.emitted += len(s)
	o.ever = true
	o.sink.Add(s)
}

// add takes a piece of the model's text.
func (o *textOut) add(s string) {
	o.hold += s
	keep := 0
	if o.key != "" {
		o.hold = strings.ReplaceAll(o.hold, o.key, "[redacted]")
		for k := min(len(o.key)-1, len(o.hold)); k > 0; k-- {
			if strings.HasSuffix(o.hold, o.key[:k]) {
				keep = k
				break
			}
		}
	}
	cut := len(o.hold) - keep
	for cut > 0 && cut < len(o.hold) && !utf8.RuneStart(o.hold[cut]) {
		cut--
	}
	if cut <= 0 {
		return
	}
	o.send(o.hold[:cut])
	o.hold = o.hold[cut:]
}

// flush sends what was held back, once the request has ended well.
func (o *textOut) flush() {
	if o.key != "" {
		o.hold = strings.ReplaceAll(o.hold, o.key, "[redacted]")
	}
	o.send(o.hold)
	o.hold = ""
}

// errStreamBroken marks a stream that ended early or could not be read.
var errStreamBroken = errors.New("the provider's stream ended early")

// stream posts body (which asks for "stream": true) and reads the answer as
// server-sent events, or as one JSON document if the server did not stream.
// Retries follow the rules of post, with one more: once any text of this
// request has gone to the chat the request is never repeated.
func (h *httpAPI) stream(ctx context.Context, url string, hdr map[string]string, body any, out *textOut,
	sse func(io.Reader, *textOut) (answer, error), js func([]byte) (answer, error)) (answer, error) {
	var ans answer
	err := h.send(ctx, url, hdr, body, func(resp *http.Response) (bool, error) {
		out.begin()
		if mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt != "text/event-stream" {
			b, rerr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
			if rerr != nil {
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				return true, errors.New(h.redact("the provider's answer was cut off while reading it: " + rerr.Error()))
			}
			var err error
			ans, err = js(b)
			return false, err
		}
		var err error
		ans, err = sse(io.LimitReader(resp.Body, 64<<20), out)
		if err == nil {
			out.flush()
			return false, nil
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		retry := !out.streamed()
		var ae *apiErr
		switch {
		case errors.As(err, &ae):
			ae.Msg = h.redact(ae.Msg)
			retry = retry && (ae.Status == http.StatusTooManyRequests || ae.Status >= 500)
		case errors.Is(err, errStreamBroken):
			err = errors.New(h.redact(err.Error()))
		default:
			retry = false
			err = errors.New(h.redact(err.Error()))
		}
		return retry, err
	})
	return ans, err
}

// readSSE reads server-sent events from r and calls fn for each one with
// its event name and joined data lines. fn returns done to stop early. A
// stream that ends without fn saying done is not an error here: the caller
// knows what a complete stream looks like.
func readSSE(r io.Reader, fn func(event, data string) (done bool, err error)) error {
	const maxLine = 4 << 20
	br := bufio.NewReaderSize(r, 64<<10)
	var event string
	var data []string
	dispatch := func() (bool, error) {
		if len(data) == 0 {
			event = ""
			return false, nil
		}
		ev, d := event, strings.Join(data, "\n")
		event, data = "", nil
		return fn(ev, d)
	}
	skipLF := false
	for {
		var line []byte
		for {
			c, err := br.ReadByte()
			if err != nil {
				if errors.Is(err, io.EOF) {
					if len(line) > 0 { // a last line without its terminator
						break
					}
					_, derr := dispatch()
					return derr
				}
				return fmt.Errorf("%w: %v", errStreamBroken, err)
			}
			if c == '\n' && skipLF {
				skipLF = false
				continue
			}
			skipLF = false
			if c == '\r' {
				skipLF = true // CR, LF and CR LF all end a line
				break
			}
			if c == '\n' {
				break
			}
			if line = append(line, c); len(line) > maxLine {
				return fmt.Errorf("%w: an event line is too long", errStreamBroken)
			}
		}
		l := string(line)
		switch {
		case l == "":
			if done, err := dispatch(); err != nil || done {
				return err
			}
		case strings.HasPrefix(l, ":"):
		default:
			name, val, _ := strings.Cut(l, ":")
			val = strings.TrimPrefix(val, " ")
			switch name {
			case "event":
				event = val
			case "data":
				data = append(data, val)
			}
		}
	}
}

// ---------- anthropic ----------

// parseAnthropicSSE reads a Messages API stream: message_start,
// content_block_start / content_block_delta (text_delta, input_json_delta) /
// content_block_stop, message_delta (stop_reason), message_stop, ping, and
// error events. Text goes to out as it arrives; tool_use blocks are put
// together from their JSON fragments.
func parseAnthropicSSE(r io.Reader, out *textOut) (answer, error) {
	type block struct {
		typ, id, name string
		text, args    strings.Builder
	}
	blocks := map[int]*block{}
	var stop string
	complete := false
	err := readSSE(r, func(event, data string) (bool, error) {
		var ev struct {
			Type  string `json:"type"`
			Index int    `json:"index"`
			Block struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Name string `json:"name"`
				Text string `json:"text"`
			} `json:"content_block"`
			Delta struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				PartialJSON string `json:"partial_json"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return false, fmt.Errorf("cannot read an event of the provider's stream: %w", err)
		}
		if ev.Type == "" {
			ev.Type = event
		}
		switch ev.Type {
		case "content_block_start":
			b := &block{typ: ev.Block.Type, id: ev.Block.ID, name: ev.Block.Name}
			blocks[ev.Index] = b
			if b.typ == "text" && ev.Block.Text != "" {
				b.text.WriteString(ev.Block.Text)
				out.add(ev.Block.Text)
			}
		case "content_block_delta":
			b := blocks[ev.Index]
			if b == nil {
				b = &block{typ: "text"}
				blocks[ev.Index] = b
			}
			switch ev.Delta.Type {
			case "text_delta":
				b.text.WriteString(ev.Delta.Text)
				out.add(ev.Delta.Text)
			case "input_json_delta":
				b.args.WriteString(ev.Delta.PartialJSON)
			}
		case "message_delta":
			if ev.Delta.StopReason != "" {
				stop = ev.Delta.StopReason
			}
		case "message_stop":
			complete = true
			return true, nil
		case "error":
			return false, streamAPIError(ev.Error.Type, ev.Error.Message)
		}
		return false, nil
	})
	if err != nil {
		return answer{}, err
	}
	if !complete {
		return answer{}, errStreamBroken
	}
	idx := make([]int, 0, len(blocks))
	for i := range blocks {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	var res answer
	for _, i := range idx {
		b := blocks[i]
		switch b.typ {
		case "text":
			if strings.TrimSpace(b.text.String()) != "" {
				res.Text += b.text.String()
			}
		case "tool_use":
			args := strings.TrimSpace(b.args.String())
			if args == "" || args == "null" {
				args = "{}"
			}
			res.Calls = append(res.Calls, toolCall{ID: b.id, Name: b.name, Args: args})
		}
	}
	res.Cut = stop == "max_tokens"
	if stop == "refusal" {
		reason := strings.TrimSpace(res.Text)
		res.Refused, res.Text, res.Calls = &reason, "", nil
	}
	return res, nil
}

// streamAPIError turns an error event into an apiErr whose status says
// whether the same request may be tried again.
func streamAPIError(typ, msg string) error {
	status := http.StatusBadRequest
	switch typ {
	case "overloaded_error":
		status = 529
	case "api_error", "server_error":
		status = http.StatusInternalServerError
	case "rate_limit_error", "rate_limit_exceeded":
		status = http.StatusTooManyRequests
	}
	if msg == "" {
		msg = typ
	}
	return &apiErr{Status: status, Code: typ, Msg: msg}
}

// ---------- openai and openrouter ----------

// parseOpenAISSE reads a chat completions stream: choices[0].delta.content
// goes to out, tool_calls are put together by index (the id and the name
// come first, then fragments of the arguments), finish_reason arrives near
// the end and `data: [DONE]` closes the stream. An {"error": ...} chunk
// (OpenRouter sends one mid-stream) is an error.
func parseOpenAISSE(r io.Reader, out *textOut) (answer, error) {
	type call struct {
		id, name string
		args     strings.Builder
	}
	calls := map[int]*call{}
	lastSlot := 0
	var text, refusal strings.Builder
	finish := ""
	complete := false
	err := readSSE(r, func(_, data string) (bool, error) {
		if strings.TrimSpace(data) == "[DONE]" {
			complete = true
			return true, nil
		}
		var ch struct {
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				Delta struct {
					Content   *string `json:"content"`
					Refusal   *string `json:"refusal"`
					ToolCalls []struct {
						Index    *int   `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			return false, fmt.Errorf("cannot read an event of the provider's stream: %w", err)
		}
		if len(ch.Error) > 0 && string(ch.Error) != "null" {
			code, msg := apiErrorParts([]byte(`{"error":` + string(ch.Error) + `}`))
			e := streamAPIError(code, msg)
			if ae, ok := e.(*apiErr); ok && ae.Status == http.StatusBadRequest {
				ae.Status = http.StatusInternalServerError // an error in the stream is the provider's
			}
			return false, e
		}
		if len(ch.Choices) == 0 {
			return false, nil // a usage chunk
		}
		c := ch.Choices[0]
		if c.Delta.Content != nil && *c.Delta.Content != "" {
			text.WriteString(*c.Delta.Content)
			out.add(*c.Delta.Content)
		}
		if c.Delta.Refusal != nil {
			refusal.WriteString(*c.Delta.Refusal)
		}
		for _, tc := range c.Delta.ToolCalls {
			slot := lastSlot
			switch {
			case tc.Index != nil:
				slot = *tc.Index
			case tc.ID != "": // some compatible providers send no index: a new id is a new call
				slot = -1
				for i, x := range calls {
					if x.id == tc.ID {
						slot = i
					}
				}
				if slot < 0 {
					slot = len(calls)
					for calls[slot] != nil {
						slot++
					}
				}
			}
			lastSlot = slot
			cl := calls[slot]
			if cl == nil {
				cl = &call{}
				calls[slot] = cl
			}
			if cl.id == "" {
				cl.id = tc.ID
			}
			if cl.name == "" {
				cl.name = tc.Function.Name
			}
			cl.args.WriteString(tc.Function.Arguments)
		}
		if c.FinishReason != nil && *c.FinishReason != "" {
			finish = *c.FinishReason
		}
		return false, nil
	})
	if err != nil {
		return answer{}, err
	}
	if !complete && finish == "" {
		return answer{}, errStreamBroken
	}
	if finish == "error" {
		return answer{}, &apiErr{Status: http.StatusInternalServerError, Code: "error", Msg: "the provider ended the stream with an error"}
	}
	var res answer
	if strings.TrimSpace(text.String()) != "" {
		res.Text = text.String()
	}
	idx := make([]int, 0, len(calls))
	for i := range calls {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	for _, i := range idx {
		c := calls[i]
		args := strings.TrimSpace(c.args.String())
		if args == "" {
			args = "{}" // a call without arguments, as Anthropic's is
		}
		res.Calls = append(res.Calls, toolCall{ID: c.id, Name: c.name, Args: args})
	}
	res.Cut = finish == "length"
	switch {
	case strings.TrimSpace(refusal.String()) != "":
		rs := strings.TrimSpace(refusal.String())
		res.Refused, res.Text, res.Calls = &rs, "", nil
	case finish == "content_filter":
		res.Filtered, res.Calls = true, nil
	}
	return res, nil
}
