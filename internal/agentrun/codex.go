package agentrun

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentcmd"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

// codexDriver runs `codex exec` once per turn. Later turns resume the session
// by the thread id seen in the first turn's output (never `resume --last`,
// which could attach to another codex session of the same user); without an
// id a turn starts fresh. NOTE: these flags follow the Codex CLI docs from
// memory and were not checked against a real install; they all live in
// codexArgs.
type codexDriver struct {
	cfg  Config
	sess sessionStore
	bin  string
}

func newCodex(c Config) (Driver, error) {
	return &codexDriver{cfg: c, sess: sessionStore{filepath.Join(c.Dir, "session-id")}, bin: "codex"}, nil
}

// Streaming: codex is not a StreamDriver. As far as the Codex docs go,
// `codex exec --json` reports each agent message once, complete, in an
// item.completed event (there is no incremental text event), so there is
// nothing to stream. Unverified: codex is not installed here. If a future
// version emits incremental events, parse them in threadCatcher and add
// TurnStream.
//
// codexArgs builds the command line. The prompt is read from stdin ("-").
// outFile is where codex writes its last message. sessionID "" starts a new
// session.
func codexArgs(spec model.ManagedSpec, sessionID, outFile string) []string {
	return codexArgsTool(spec, sessionID, outFile, "", "", "")
}

// codexArgsTool is codexArgs that also registers agentctl's run_command tool
// as an MCP server through -c overrides (read and edit access only). UNVERIFIED:
// the key names (mcp_servers.NAME.command and .args) follow the Codex docs from
// memory and codex is not installed here. Values are TOML; a JSON string is a
// valid TOML basic string for the paths used.
func codexArgsTool(spec model.ManagedSpec, sessionID, outFile, exe, agentDir, rulesHash string) []string {
	args := []string{"exec", "--skip-git-repo-check", "--json", "--output-last-message", outFile}
	if exe != "" && spec.Access != model.AccessFull {
		q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
		args = append(args,
			"-c", "mcp_servers."+agentcmd.ServerName+".command="+q(exe),
			"-c", "mcp_servers."+agentcmd.ServerName+".args="+"["+q("agent-tools")+","+q("--agent-dir")+","+q(agentDir)+","+q("--rules-sha256")+","+q(rulesHash)+"]")
	}
	switch spec.Access {
	case model.AccessRead:
		args = append(args, "--sandbox", "read-only")
	case model.AccessFull:
		args = append(args, "--dangerously-bypass-approvals-and-sandbox")
	default:
		args = append(args, "--sandbox", "workspace-write", "--ask-for-approval", "never")
	}
	if spec.Model != "" {
		args = append(args, "--model", spec.Model)
	}
	args = append(args, spec.ExtraArgs...)
	if sessionID != "" {
		args = append(args, "resume", sessionID)
	}
	return append(args, "-")
}

func (d *codexDriver) toolExe() string {
	if d.cfg.Rules == nil || len(d.cfg.Rules.Sets) == 0 {
		return ""
	}
	return d.cfg.Exe
}

func (d *codexDriver) Turn(ctx context.Context, prompt string) (string, error) {
	if isFresh(ctx) {
		// A fresh run never reads or writes the chat thread.
		reply, _, err := d.run(ctx, prompt, "", false)
		return reply, err
	}
	id := d.sess.get()
	reply, diag, err := d.run(ctx, prompt, id, true)
	if err != nil && id != "" && ctx.Err() == nil && isUnknownSession(diag) {
		d.cfg.logf("codex does not know session %s: starting a new session for this turn", id)
		d.sess.clear()
		reply, _, err = d.run(ctx, prompt, "", true)
	}
	return reply, err
}

// threadCatcher saves the thread id the moment its event line goes by.
type threadCatcher struct {
	buf    bytes.Buffer
	line   []byte
	sess   sessionStore
	noSave bool // a fresh run: the thread id is not kept
	rec    *transcript.Run
	seen   map[string]bool
}

func (t *threadCatcher) Write(p []byte) (int, error) {
	t.buf.Write(p)
	t.line = append(t.line, p...)
	for {
		i := bytes.IndexByte(t.line, '\n')
		if i < 0 {
			break
		}
		if id, _ := parseCodexEvents(t.line[:i]); id != "" {
			t.rec.SetSession(id)
			if !t.noSave {
				_ = t.sess.set(id)
			}
		}
		if t.rec != nil {
			t.seen = recordCodexLine(t.rec, t.line[:i], t.seen)
		}
		t.line = t.line[i+1:]
	}
	return len(p), nil
}

func (d *codexDriver) run(ctx context.Context, prompt, id string, persist bool) (reply, diag string, err error) {
	outFile := filepath.Join(d.cfg.Dir, "codex-last-message.txt")
	_ = os.Remove(outFile)
	defer os.Remove(outFile)
	cmd := exec.CommandContext(ctx, d.bin, codexArgsTool(d.cfg.Spec, id, outFile, d.toolExe(), d.cfg.Dir, d.cfg.RulesHash)...)
	cmd.Dir = d.cfg.Workdir
	cmd.Env = d.cfg.Env
	cmd.Stdin = strings.NewReader(prompt)
	cmd.WaitDelay = 5 * time.Second
	ownGroup(cmd)
	tc := &threadCatcher{sess: d.sess, noSave: !persist, rec: transcript.FromContext(ctx)}
	var errb bytes.Buffer
	cmd.Stdout = tc
	cmd.Stderr = &errb
	runErr := cmd.Run()
	_, lastMsg := parseCodexEvents(tc.buf.Bytes())
	diag = tc.buf.String() + " " + errb.String()
	if runErr != nil {
		return "", diag, fmt.Errorf("codex: %v: %s", runErr, firstLines(errb.String()+" "+lastMsg))
	}
	if b, err := os.ReadFile(outFile); err == nil {
		return strings.TrimSpace(string(b)), diag, nil
	}
	return lastMsg, diag, nil
}

// parseCodexEvents reads the JSON-lines events of `codex exec --json`: the
// thread id and the last agent message. Unknown lines are ignored.
func parseCodexEvents(b []byte) (threadID, lastMsg string) {
	for _, line := range bytes.Split(b, []byte("\n")) {
		var ev struct {
			Type     string `json:"type"`
			ThreadID string `json:"thread_id"`
			Item     struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
		}
		if json.Unmarshal(bytes.TrimSpace(line), &ev) != nil {
			continue
		}
		if ev.Type == "thread.started" && ev.ThreadID != "" {
			threadID = ev.ThreadID
		}
		if ev.Item.Type == "agent_message" && ev.Item.Text != "" {
			lastMsg = ev.Item.Text
		}
	}
	return
}

// recordCodexLine records one line of `codex exec --json` in rec: agent
// messages, commands with their output, file changes, tool calls, token usage
// and errors. UNVERIFIED against a real codex (see the note on codexDriver):
// events and item types it does not know are tolerated, shown once as a note
// (seen remembers which), never as an error.
func recordCodexLine(rec *transcript.Run, line []byte, seen map[string]bool) map[string]bool {
	var ev struct {
		Type  string `json:"type"`
		Usage struct {
			In  int `json:"input_tokens"`
			Out int `json:"output_tokens"`
		} `json:"usage"`
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
		Item    struct {
			ID       string          `json:"id"`
			Type     string          `json:"type"`
			Text     string          `json:"text"`
			Command  string          `json:"command"`
			Output   string          `json:"aggregated_output"`
			ExitCode *int            `json:"exit_code"`
			Status   string          `json:"status"`
			Query    string          `json:"query"`
			Server   string          `json:"server"`
			Tool     string          `json:"tool"`
			Args     json.RawMessage `json:"arguments"`
			Result   json.RawMessage `json:"result"`
			Changes  []struct {
				Path string `json:"path"`
				Kind string `json:"kind"`
			} `json:"changes"`
		} `json:"item"`
	}
	if json.Unmarshal(bytes.TrimSpace(line), &ev) != nil {
		return seen
	}
	unknown := func(what string) {
		if seen == nil {
			seen = map[string]bool{}
		}
		if !seen[what] {
			seen[what] = true
			rec.Note("codex event not recognised, not recorded: " + what)
		}
	}
	switch ev.Type {
	case "thread.started", "turn.started", "item.started", "item.updated":
	case "turn.completed":
		rec.AddTokens(ev.Usage.In + ev.Usage.Out)
	case "turn.failed", "error":
		msg := ev.Message
		if msg == "" {
			msg = string(ev.Error)
		}
		rec.Error(msg)
	case "item.completed":
		it := ev.Item
		switch it.Type {
		case "agent_message":
			rec.Text(it.Text)
		case "reasoning":
		case "command_execution":
			rec.Tool(it.ID, "command", it.Command)
			rec.Result(it.ID, it.Output, (it.ExitCode != nil && *it.ExitCode != 0) || it.Status == "failed")
		case "file_change":
			var parts []string
			for _, c := range it.Changes {
				parts = append(parts, c.Kind+" "+c.Path)
			}
			rec.Tool(it.ID, "file_change", strings.Join(parts, "\n"))
		case "mcp_tool_call":
			rec.Tool(it.ID, it.Server+"/"+it.Tool, rec.RedactJSON(string(it.Args)))
			if len(it.Result) > 0 {
				rec.Result(it.ID, rec.RedactJSON(string(it.Result)), it.Status == "failed")
			}
		case "web_search":
			rec.Tool(it.ID, "web_search", it.Query)
		default:
			unknown("item " + it.Type)
		}
	default:
		unknown(ev.Type)
	}
	return seen
}
