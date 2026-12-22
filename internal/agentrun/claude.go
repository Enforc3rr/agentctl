package agentrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentcmd"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

// claudeDriver runs `claude -p` once per turn. The first turn gets a session
// id chosen (and saved) before claude starts, so even a turn that is killed
// mid-flight is resumed by the next one; later turns resume it, also after the
// supervisor restarts. If claude no longer knows the session, the id is
// cleared and the turn is retried once as a fresh session.
type claudeDriver struct {
	cfg  Config
	sess sessionStore
	bin  string
}

func newClaude(c Config) (Driver, error) {
	return &claudeDriver{cfg: c, sess: sessionStore{filepath.Join(c.Dir, "session-id")}, bin: "claude"}, nil
}

// claudeArgs builds the command line (the prompt goes on stdin, so a prompt
// starting with "-" can never be taken for an option). All claude flags are
// here; they were checked against `claude --help` of claude 2.1.x.
//
//   - --setting-sources user: the workdir's .claude/settings*.json (project and
//     local) are not loaded, so a repo cannot widen the agent's access. User
//     settings stay, and the login (OAuth/keychain) is not a setting.
//   - read: only Read, Grep and Glob exist (--tools), anything not allowed is
//     denied without asking (dontAsk), Read is allowed only under the workdir
//     and --restricted confines the file tools to the working directory.
//   - edit: --restricted (no shell, no WebFetch, file tools confined to the
//     workdir) plus acceptEdits.
//   - full: no restrictions.
//
// fresh says sessionID is new (--session-id) rather than to be resumed.
func claudeArgs(spec model.ManagedSpec, workdir, sessionID string, fresh bool) []string {
	return claudeArgsFor(spec, workdir, sessionID, fresh, false)
}

// claudeArgsFor is claudeArgs; stream asks for the event stream instead of
// one JSON result. `claude --help` (2.1.x) says --verbose is needed for
// stream-json with --print ("requires --verbose" error otherwise) and that
// --include-partial-messages ("Include partial message chunks as they
// arrive") only works with --print and --output-format=stream-json.
func claudeArgsFor(spec model.ManagedSpec, workdir, sessionID string, fresh, stream bool) []string {
	return claudeArgsTool(spec, workdir, sessionID, fresh, stream, "", "", "")
}

// claudeToolName is how claude names agentctl's one tool: mcp__SERVER__TOOL.
const claudeToolName = "mcp__" + agentcmd.ServerName + "__" + agentcmd.ToolName

// claudeArgsTool is claudeArgsFor that also gives claude the run_command tool
// when exe is set (read and edit access only): an MCP server that is the
// agentctl binary itself, and no other MCP server (--strict-mcp-config). The
// tool is allowed by name on top of the access flags. `claude --help`
// (2.1.x): --mcp-config takes JSON strings, --strict-mcp-config ignores all
// other MCP configuration, --allowedTools takes tool names. The variadic
// options are written with = so they cannot swallow the next flag.
func claudeArgsTool(spec model.ManagedSpec, workdir, sessionID string, fresh, stream bool, exe, agentDir, rulesHash string) []string {
	withTool := exe != "" && spec.Access != model.AccessFull
	args := []string{"-p", "--output-format", "json", "--setting-sources", "user"}
	if stream {
		args = []string{"-p", "--output-format", "stream-json", "--verbose", "--include-partial-messages", "--setting-sources", "user"}
	}
	switch spec.Access {
	case model.AccessRead:
		args = append(args, "--restricted", "--tools=Read,Grep,Glob", "--permission-mode", "dontAsk",
			"--allowedTools=Read(/"+workdir+"/**),Grep,Glob"+map[bool]string{true: "," + claudeToolName}[withTool])
	case model.AccessFull:
		args = append(args, "--dangerously-skip-permissions")
	default:
		args = append(args, "--restricted", "--permission-mode", "acceptEdits")
		if withTool {
			args = append(args, "--allowedTools="+claudeToolName)
		}
	}
	if withTool {
		cfg, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{agentcmd.ServerName: map[string]any{
			"command": exe, "args": []string{"agent-tools", "--agent-dir", agentDir, "--rules-sha256", rulesHash},
		}}})
		args = append(args, "--mcp-config="+string(cfg), "--strict-mcp-config")
	}
	if spec.Model != "" {
		args = append(args, "--model", spec.Model)
	}
	switch {
	case sessionID == "":
	case fresh:
		args = append(args, "--session-id", sessionID)
	default:
		args = append(args, "--resume", sessionID)
	}
	return append(args, spec.ExtraArgs...)
}

// toolExe is the agentctl binary to serve run_command, or "" when the agent
// has no command rules.
func (d *claudeDriver) toolExe() string {
	if d.cfg.Rules == nil || len(d.cfg.Rules.Sets) == 0 {
		return ""
	}
	return d.cfg.Exe
}

func (d *claudeDriver) Turn(ctx context.Context, prompt string) (string, error) {
	return d.TurnStream(ctx, prompt, nil)
}

// TurnStream is Turn that reports the reply's text as claude writes it (st
// nil: no streaming, claude gives one JSON result).
func (d *claudeDriver) TurnStream(ctx context.Context, prompt string, st *Streamer) (string, error) {
	if isFresh(ctx) {
		// A fresh run never reads or writes the chat session.
		reply, _, err := d.run(ctx, prompt, "", st, false)
		return reply, err
	}
	id := d.sess.get()
	reply, diag, err := d.run(ctx, prompt, id, st, true)
	if err != nil && id != "" && ctx.Err() == nil && isUnknownSession(diag) {
		d.cfg.logf("claude does not know session %s: starting a new session for this turn", id)
		d.sess.clear()
		st.Reset()
		reply, _, err = d.run(ctx, prompt, "", st, true)
	}
	return reply, err
}

// run does one claude call. id "" starts a new session (saved for the next
// turn only if persist). diag is the child's output, for recognising a lost
// session. With a transcript run in ctx, claude is asked for the event stream
// even when nothing is streamed to the chat, and the events are recorded.
func (d *claudeDriver) run(ctx context.Context, prompt, id string, st *Streamer, persist bool) (reply, diag string, err error) {
	fresh := id == ""
	if fresh {
		id = newUUID()
		if persist {
			_ = d.sess.set(id)
		}
	}
	rec := transcript.FromContext(ctx)
	rec.SetSession(id)
	stream := st != nil || rec != nil
	wd := absWorkdir(d.cfg.Workdir)
	cmd := exec.CommandContext(ctx, d.bin, withReadable(claudeArgsTool(d.cfg.Spec, wd, id, fresh, stream, d.toolExe(), d.cfg.Dir, d.cfg.RulesHash), d.cfg.Spec.Access, ReadReadable(d.cfg.Dir))...)
	cmd.Dir = d.cfg.Workdir
	cmd.Env = d.cfg.Env
	cmd.Stdin = strings.NewReader(prompt)
	cmd.WaitDelay = 5 * time.Second
	ownGroup(cmd)
	var out, errb bytes.Buffer
	cmd.Stderr = &errb
	var res claudeResult
	var parseErr error
	var runErr error
	if stream {
		pr, pw := io.Pipe()
		cmd.Stdout = pw
		done := make(chan struct{})
		var cs claudeStream
		go func() {
			defer close(done)
			cs = parseClaudeStreamRec(pr, st, &out, rec)
			_, _ = io.Copy(io.Discard, pr) // never leave the child blocked on a full pipe
		}()
		runErr = cmd.Run()
		pw.Close()
		<-done
		res, parseErr = cs.res, cs.err
	} else {
		cmd.Stdout = &out
		runErr = cmd.Run()
		parseErr = json.Unmarshal(bytes.TrimSpace(out.Bytes()), &res)
	}
	if res.SessionID != "" && !res.IsError && persist {
		_ = d.sess.set(res.SessionID)
	}
	diag = out.String() + " " + errb.String()
	switch {
	case runErr != nil:
		return "", diag, fmt.Errorf("claude: %v: %s", runErr, firstLines(errb.String()+" "+res.Result))
	case parseErr != nil:
		return "", diag, fmt.Errorf("claude: cannot read its output: %v: %s", parseErr, firstLines(out.String()+" "+errb.String()))
	case res.IsError:
		return "", diag, fmt.Errorf("claude: error result %q: %s", res.Subtype, firstLines(res.Result+" "+errb.String()))
	}
	return res.Result, diag, nil
}

// firstLines shortens child output for the log (by character, not byte).
func firstLines(s string) string {
	s = strings.TrimSpace(s)
	return cutRunes(s, 800)
}

type claudeResult struct {
	Result    string `json:"result"`
	SessionID string `json:"session_id"`
	IsError   bool   `json:"is_error"`
	Subtype   string `json:"subtype"`
}

type claudeStream struct {
	res claudeResult
	err error
}

// maxClaudeDiag bounds the output kept for recognising a lost session.
const maxClaudeDiag = 64 << 10

// parseClaudeStream reads claude's `--output-format stream-json
// --include-partial-messages` lines: stream_event lines carry the raw API
// events (text_delta pieces go to st), the last line is the "result" with
// the final text and the session id. Lines of sub-agents (parent_tool_use_id
// set) are not the reply and are skipped. Other lines (system, assistant,
// user) are not: diag, which is searched for a lost session, holds only
// claude's own lines (system, error results, non-JSON). When a new API message starts
// after text was already shown (a tool ran in between), the streamed text
// starts over, because the result is only the last message.
func parseClaudeStream(r io.Reader, st *Streamer, diag *bytes.Buffer) (cs claudeStream) {
	return parseClaudeStreamRec(r, st, diag, nil)
}

// parseClaudeStreamRec is parseClaudeStream that also records the assistant's
// text, tool calls and results, permission denials and the token count in rec
// (nil: nothing recorded).
func parseClaudeStreamRec(r io.Reader, st *Streamer, diag *bytes.Buffer, rec *transcript.Run) (cs claudeStream) {
	var initID string
	gotResult, shown, newMsg := false, false, false
	keep := func(line []byte) {
		if diag.Len() < maxClaudeDiag {
			diag.Write(line)
			diag.WriteByte('\n')
		}
	}
	err := readLines(r, 16<<20, func(line []byte) {
		line = bytes.TrimSpace(line)
		var ev struct {
			Type      string          `json:"type"`
			Subtype   string          `json:"subtype"`
			SessionID string          `json:"session_id"`
			Parent    json.RawMessage `json:"parent_tool_use_id"`
			Event     struct {
				Type  string `json:"type"`
				Delta struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"delta"`
			} `json:"event"`
		}
		if json.Unmarshal(line, &ev) != nil {
			keep(line) // not JSON: claude's own words
			return
		}
		if rec != nil && (ev.Type == "assistant" || ev.Type == "user" || ev.Type == "result") {
			recordClaudeLine(rec, ev.Type, line)
		}
		switch ev.Type {
		case "stream_event":
			if p := string(ev.Parent); p != "" && p != "null" {
				return
			}
			switch ev.Event.Type {
			case "message_start":
				newMsg = true
			case "content_block_delta":
				if ev.Event.Delta.Type == "text_delta" && ev.Event.Delta.Text != "" {
					if newMsg && shown {
						st.Reset()
					}
					newMsg, shown = false, true
					st.Add(ev.Event.Delta.Text)
				}
			}
			return
		case "system":
			if ev.Subtype == "init" && ev.SessionID != "" {
				initID = ev.SessionID
			}
			keep(line)
		case "result":
			if json.Unmarshal(line, &cs.res) == nil {
				gotResult = true
				// Only an error result is claude speaking about itself; a
				// success result is the model's text.
				if cs.res.IsError {
					keep(line)
				}
			}
		}
		// assistant and user lines carry the model's text and tool output
		// (file contents): never part of the diagnostics.
	})
	switch {
	case err != nil:
		cs.err = err
	case !gotResult:
		cs.err = errors.New("no result line in claude's output")
	}
	if cs.res.SessionID == "" {
		cs.res.SessionID = initID
	}
	return cs
}

// recordClaudeLine writes the events of one assistant, user or result line of
// claude's stream-json: text, tool_use, tool_result, permission denials and
// usage. Unknown shapes are skipped.
func recordClaudeLine(rec *transcript.Run, typ string, line []byte) {
	var l struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		Usage struct {
			In     int `json:"input_tokens"`
			Out    int `json:"output_tokens"`
			Create int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
		Denials []struct {
			Tool  string          `json:"tool_name"`
			ID    string          `json:"tool_use_id"`
			Input json.RawMessage `json:"tool_input"`
		} `json:"permission_denials"`
	}
	if json.Unmarshal(line, &l) != nil {
		return
	}
	if typ == "result" {
		rec.AddTokens(l.Usage.In + l.Usage.Out + l.Usage.Create)
		for _, d := range l.Denials {
			rec.Denied(d.ID, d.Tool, "permission denied: "+toolInputText(rec, d.Input))
		}
		return
	}
	var items []struct {
		Type    string          `json:"type"`
		Text    string          `json:"text"`
		ID      string          `json:"id"`
		Name    string          `json:"name"`
		Input   json.RawMessage `json:"input"`
		UseID   string          `json:"tool_use_id"`
		Content json.RawMessage `json:"content"`
		IsError bool            `json:"is_error"`
	}
	if json.Unmarshal(l.Message.Content, &items) != nil {
		var s string // a user message may be a plain string
		if json.Unmarshal(l.Message.Content, &s) == nil && typ == "assistant" && s != "" {
			rec.Text(s)
		}
		return
	}
	for _, it := range items {
		switch {
		case it.Type == "text" && typ == "assistant" && it.Text != "":
			rec.Text(it.Text)
		case it.Type == "tool_use":
			rec.Tool(it.ID, it.Name, toolInputText(rec, it.Input))
		case it.Type == "tool_result":
			rec.Result(it.UseID, toolResultText(it.Content), it.IsError)
		}
	}
}

// toolInputText shows a tool's input: the command of a shell call, else the
// JSON.
func toolInputText(rec *transcript.Run, raw json.RawMessage) string {
	var o map[string]any
	if json.Unmarshal(raw, &o) == nil {
		if c, ok := o["command"].(string); ok {
			return c
		}
		if l, ok := o["argv"].([]any); ok && len(o) == 1 {
			// Each argument is redacted before it is quoted: a secret that
			// quoting would change (a quote, a backslash) must still be found.
			if line, ok := argvLine(l, rec.Redact); ok {
				return line
			}
		}
	}
	return rec.RedactJSON(string(bytes.TrimSpace(raw)))
}

// toolResultText flattens a tool_result's content (a string, or text blocks).
func toolResultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		var parts []string
		for _, b := range blocks {
			if b.Type == "text" {
				parts = append(parts, b.Text)
			} else if b.Type != "" {
				parts = append(parts, "["+b.Type+"]")
			}
		}
		return strings.Join(parts, "\n")
	}
	return string(bytes.TrimSpace(raw))
}

// argvLine shows a run_command call as one line with each argument redacted,
// then quoted only when it needs it, so what ran is readable.
func argvLine(l []any, redact func(string) string) (string, bool) {
	var parts []string
	for _, x := range l {
		a, ok := x.(string)
		if !ok {
			return "", false
		}
		a = redact(a)
		if a == "" || strings.ContainsAny(a, " \t\"'\\$`;&|<>()*?[]{}!#~") {
			b, _ := json.Marshal(a)
			a = string(b)
		}
		parts = append(parts, a)
	}
	return strings.Join(parts, " "), true
}

// ruleEscape escapes a path for a Claude permission rule: the characters that
// have a meaning in a rule pattern. ok is false for a path with a comma or a
// control character, which cannot be written safely in --allowedTools (a comma
// separates rules): that path gets no rule.
func ruleEscape(p string) (string, bool) {
	var b strings.Builder
	for _, r := range p {
		switch {
		case r == ',' || r < 0x20 || r == 0x7f:
			return "", false
		case strings.ContainsRune(`\()[]{}*?!#`, r):
			b.WriteRune('\\')
		}
		b.WriteRune(r)
	}
	return b.String(), true
}

// withReadable lets the file tools of an agent read the transcript folders it
// was granted, and only read them. --add-dir opens the folder to the tools; at
// read access one Read allow rule per folder is the only way in. At edit and
// full access deny rules for Edit, Write and NotebookEdit on the folder are
// added as well. Claude may not honour a deny rule under
// --dangerously-skip-permissions (unverified), so the folder is also a copy
// that agentctl made (the source is never touched) with read-only files:
// that, not the rule, is what protects the source at full access.
func withReadable(args []string, access string, l []Readable) []string {
	for _, r := range l {
		esc, ok := ruleEscape(r.Path)
		if !ok {
			continue
		}
		args = append(args, "--add-dir="+r.Path)
		if access == model.AccessRead {
			args = append(args, "--allowedTools=Read(/"+esc+"/**)")
			continue
		}
		args = append(args, "--disallowedTools=Edit(/"+esc+"/**)", "--disallowedTools=Write(/"+esc+"/**)", "--disallowedTools=NotebookEdit(/"+esc+"/**)")
	}
	return args
}
