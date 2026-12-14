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

	"github.com/Enforc3rr/agentctl/internal/model"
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
	args := []string{"-p", "--output-format", "json", "--setting-sources", "user"}
	if stream {
		args = []string{"-p", "--output-format", "stream-json", "--verbose", "--include-partial-messages", "--setting-sources", "user"}
	}
	switch spec.Access {
	case model.AccessRead:
		args = append(args, "--restricted", "--tools=Read,Grep,Glob", "--permission-mode", "dontAsk",
			"--allowedTools=Read(/"+workdir+"/**),Grep,Glob")
	case model.AccessFull:
		args = append(args, "--dangerously-skip-permissions")
	default:
		args = append(args, "--restricted", "--permission-mode", "acceptEdits")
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

func (d *claudeDriver) Turn(ctx context.Context, prompt string) (string, error) {
	return d.TurnStream(ctx, prompt, nil)
}

// TurnStream is Turn that reports the reply's text as claude writes it (st
// nil: no streaming, claude gives one JSON result).
func (d *claudeDriver) TurnStream(ctx context.Context, prompt string, st *Streamer) (string, error) {
	id := d.sess.get()
	reply, diag, err := d.run(ctx, prompt, id, st)
	if err != nil && id != "" && ctx.Err() == nil && isUnknownSession(diag) {
		d.cfg.logf("claude does not know session %s: starting a new session for this turn", id)
		d.sess.clear()
		st.Reset()
		reply, _, err = d.run(ctx, prompt, "", st)
	}
	return reply, err
}

// run does one claude call. id "" starts a new session. diag is the child's
// output, for recognising a lost session.
func (d *claudeDriver) run(ctx context.Context, prompt, id string, st *Streamer) (reply, diag string, err error) {
	fresh := id == ""
	if fresh {
		id = newUUID()
		_ = d.sess.set(id)
	}
	wd := absWorkdir(d.cfg.Workdir)
	cmd := exec.CommandContext(ctx, d.bin, claudeArgsFor(d.cfg.Spec, wd, id, fresh, st != nil)...)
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
	if st != nil {
		pr, pw := io.Pipe()
		cmd.Stdout = pw
		done := make(chan struct{})
		var cs claudeStream
		go func() {
			defer close(done)
			cs = parseClaudeStream(pr, st, &out)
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
	if res.SessionID != "" && !res.IsError {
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
