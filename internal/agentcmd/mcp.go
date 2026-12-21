package agentcmd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
)

// ToolName is the one tool agentctl offers.
const ToolName = "run_command"

// ServerName is the MCP server's name; claude shows the tool as
// mcp__agentctl__run_command.
const ServerName = "agentctl"

// MaxRequest is the longest request line the server reads.
const MaxRequest = 1 << 20

// Description is the tool's description, with the allowed commands.
func (r *Rules) Description() string {
	var b strings.Builder
	b.WriteString("Run one of the commands this agent is allowed to run, without a shell. Pass the program and its arguments as a list, e.g. [\"gcloud\", \"compute\", \"instances\", \"list\"]. Flags must be written in full, as --flag=value or --flag value. Anything not listed is refused. Output is cut at 64 KB and a call at 60 seconds.\nAllowed commands:")
	for _, l := range r.AllowedLines() {
		b.WriteString("\n- " + l)
	}
	return b.String()
}

// InputSchema is the JSON schema of the tool's arguments.
func InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"argv": map[string]any{
				"type": "array", "items": map[string]any{"type": "string"},
				"minItems": 1, "maxItems": MaxArgs,
				"description": "the program, then its arguments, one list item each",
			},
		},
		"required":             []string{"argv"},
		"additionalProperties": false,
	}
}

// Server is a minimal MCP server over stdio: initialize, ping, tools/list and
// tools/call, nothing else.
type Server struct {
	Runner *Runner
	Log    func(format string, args ...any)
}

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (s *Server) logf(f string, a ...any) {
	if s.Log != nil {
		s.Log(f, a...)
	}
}

// busyText is the answer to a second command while one is running. There is
// no queue: the model waits for the answer and calls again.
const busyText = "another command is still running: agentctl runs one command at a time. Wait for its result, then call again."

type inLine struct {
	line    []byte
	tooLong bool
	err     error
}

// running is the one command in flight.
type running struct {
	id     json.RawMessage
	cancel context.CancelFunc
	gone   bool // cancelled by the client: no answer is sent
}

// Serve reads one JSON request per line from in and writes responses to out
// until in ends or ctx is done. A line over MaxRequest bytes is answered with
// an error and skipped.
//
// A command runs in the background, so ping, tools/list and
// notifications/cancelled are answered while it runs. One command runs at a
// time; a second tools/call is refused at once (busyText). A cancelled
// request (notifications/cancelled with its id) kills the command's process
// group and gets no answer. When in ends or ctx is done the running command
// is killed before Serve returns.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	var wmu sync.Mutex
	enc := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		wmu.Lock()
		defer wmu.Unlock()
		_, err = out.Write(append(b, '\n'))
		return err
	}
	lines := make(chan inLine)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		br := bufio.NewReaderSize(in, 64<<10)
		for {
			line, tooLong, err := readLine(br, MaxRequest)
			select {
			case lines <- inLine{line, tooLong, err}:
			case <-stop:
				return
			}
			if err != nil {
				return
			}
		}
	}()

	var mu sync.Mutex
	var cur *running
	var wg sync.WaitGroup
	current := func() *running { mu.Lock(); defer mu.Unlock(); return cur }
	// finish kills the running command (if any) and waits for it to end.
	finish := func() {
		if r := current(); r != nil {
			r.cancel()
		}
		wg.Wait()
	}
	defer finish()

	for {
		var m inLine
		select {
		case <-ctx.Done():
			return ctx.Err()
		case m = <-lines:
		}
		if m.err != nil {
			if errors.Is(m.err, io.EOF) {
				return nil // the client went away: finish() kills the command
			}
			return m.err
		}
		if m.tooLong {
			if err := enc(errResp(nil, -32600, "request too large")); err != nil {
				return err
			}
			continue
		}
		line := bytes.TrimSpace(m.line)
		if len(line) == 0 {
			continue
		}
		var req rpcReq
		if len(line) > 0 && line[0] == '{' && json.Unmarshal(line, &req) == nil && req.JSONRPC == "2.0" {
			switch {
			case req.Method == "notifications/cancelled" && len(req.ID) == 0:
				var p struct {
					RequestID json.RawMessage `json:"requestId"`
				}
				_ = json.Unmarshal(req.Params, &p)
				mu.Lock()
				if cur != nil && len(p.RequestID) > 0 && bytes.Equal(bytes.TrimSpace(p.RequestID), bytes.TrimSpace(cur.id)) {
					cur.gone = true
					cur.cancel()
				}
				mu.Unlock()
				continue
			case req.Method == "tools/call" && len(req.ID) > 0:
				mu.Lock()
				if cur != nil {
					mu.Unlock()
					if err := enc(okResp(req.ID, map[string]any{
						"content": []any{map[string]any{"type": "text", "text": busyText}}, "isError": true})); err != nil {
						return err
					}
					continue
				}
				cctx, cancel := context.WithCancel(ctx)
				r := &running{id: req.ID, cancel: cancel}
				cur = r
				mu.Unlock()
				wg.Add(1)
				go func() {
					defer wg.Done()
					resp := s.handleCall(cctx, req)
					// free the slot before answering, so the client's next call
					// (sent as soon as it has this answer) is never refused as busy
					mu.Lock()
					gone := r.gone
					cur = nil
					mu.Unlock()
					down := cctx.Err() != nil
					cancel()
					if gone || down {
						return // cancelled or shutting down: no answer
					}
					_ = enc(resp)
				}()
				continue
			}
		}
		resp := s.handle(ctx, line)
		if resp == nil {
			continue
		}
		if err := enc(resp); err != nil {
			return err
		}
	}
}

// readLine reads up to max bytes of a line; a longer one is discarded to its
// end and reported.
func readLine(br *bufio.Reader, max int) (line []byte, tooLong bool, err error) {
	for {
		chunk, isPrefix, err := br.ReadLine()
		if err != nil {
			if len(line) > 0 && errors.Is(err, io.EOF) {
				return line, tooLong, nil
			}
			return nil, false, err
		}
		if !tooLong {
			if len(line)+len(chunk) > max {
				tooLong, line = true, nil
			} else {
				line = append(line, chunk...)
			}
		}
		if !isPrefix {
			return line, tooLong, nil
		}
	}
}

func errResp(id json.RawMessage, code int, msg string) map[string]any {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return map[string]any{"jsonrpc": "2.0", "id": id, "error": rpcErr{code, msg}}
}

func okResp(id json.RawMessage, result any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
}

func (s *Server) handle(ctx context.Context, line []byte) any {
	if line[0] == '[' {
		return errResp(nil, -32600, "batches are not supported")
	}
	var req rpcReq
	if err := json.Unmarshal(line, &req); err != nil {
		return errResp(nil, -32700, "parse error")
	}
	isNote := len(req.ID) == 0
	if req.JSONRPC != "2.0" || req.Method == "" {
		if isNote {
			return nil
		}
		return errResp(req.ID, -32600, "invalid request")
	}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		ver := p.ProtocolVersion
		if ver == "" || len(ver) > 20 {
			ver = "2024-11-05"
		}
		return okResp(req.ID, map[string]any{
			"protocolVersion": ver,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": ServerName, "version": "1"},
		})
	case "ping":
		if isNote {
			return nil
		}
		return okResp(req.ID, map[string]any{})
	case "tools/list":
		if isNote {
			return nil
		}
		return okResp(req.ID, map[string]any{"tools": []any{map[string]any{
			"name": ToolName, "description": s.Runner.Rules.Description(), "inputSchema": InputSchema(),
		}}})
	case "tools/call":
		if isNote {
			return nil
		}
		return s.handleCall(ctx, req)
	}
	if isNote || strings.HasPrefix(req.Method, "notifications/") {
		return nil
	}
	return errResp(req.ID, -32601, "method not found")
}

func quote(s string) string {
	if len(s) > 60 {
		s = s[:60] + "..."
	}
	b, _ := json.Marshal(s)
	return string(b)
}

func (s *Server) toolResult(id json.RawMessage, r Result, argv []string) any {
	if argv != nil {
		verdict := "ok"
		if r.IsError {
			verdict = "failed or refused"
		}
		s.logf("run_command %s: %s", verdict, quote(strings.Join(argv, " ")))
	}
	return okResp(id, map[string]any{
		"content": []any{map[string]any{"type": "text", "text": r.Text}},
		"isError": r.IsError,
	})
}

// handleCall answers one tools/call.
func (s *Server) handleCall(ctx context.Context, req rpcReq) any {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return errResp(req.ID, -32602, "invalid params")
	}
	if p.Name != ToolName {
		return errResp(req.ID, -32602, "unknown tool "+quote(p.Name))
	}
	var a struct {
		Argv []string `json:"argv"`
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(p.Arguments, &raw); err != nil || raw == nil {
		return s.toolResult(req.ID, Result{"the arguments must be a JSON object: {\"argv\": [\"program\", \"arg\", ...]}", true}, nil)
	}
	for k := range raw {
		if k != "argv" {
			return s.toolResult(req.ID, Result{"unknown argument " + quote(k) + ": only argv is accepted", true}, nil)
		}
	}
	if err := json.Unmarshal(raw["argv"], &a.Argv); err != nil {
		return s.toolResult(req.ID, Result{"argv must be a list of strings", true}, nil)
	}
	res := s.Runner.Run(ctx, a.Argv)
	return s.toolResult(req.ID, res, a.Argv)
}
