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

	"github.com/Enforc3rr/agentctl/internal/model"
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
	args := []string{"exec", "--skip-git-repo-check", "--json", "--output-last-message", outFile}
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

func (d *codexDriver) Turn(ctx context.Context, prompt string) (string, error) {
	id := d.sess.get()
	reply, diag, err := d.run(ctx, prompt, id)
	if err != nil && id != "" && ctx.Err() == nil && isUnknownSession(diag) {
		d.cfg.logf("codex does not know session %s: starting a new session for this turn", id)
		d.sess.clear()
		reply, _, err = d.run(ctx, prompt, "")
	}
	return reply, err
}

// threadCatcher saves the thread id the moment its event line goes by.
type threadCatcher struct {
	buf  bytes.Buffer
	line []byte
	sess sessionStore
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
			_ = t.sess.set(id)
		}
		t.line = t.line[i+1:]
	}
	return len(p), nil
}

func (d *codexDriver) run(ctx context.Context, prompt, id string) (reply, diag string, err error) {
	outFile := filepath.Join(d.cfg.Dir, "codex-last-message.txt")
	_ = os.Remove(outFile)
	defer os.Remove(outFile)
	cmd := exec.CommandContext(ctx, d.bin, codexArgs(d.cfg.Spec, id, outFile)...)
	cmd.Dir = d.cfg.Workdir
	cmd.Env = d.cfg.Env
	cmd.Stdin = strings.NewReader(prompt)
	cmd.WaitDelay = 5 * time.Second
	ownGroup(cmd)
	tc := &threadCatcher{sess: d.sess}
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
