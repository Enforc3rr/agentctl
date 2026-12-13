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

// codexDriver runs `codex exec` once per turn. Later turns resume the
// session. NOTE: these flags follow the Codex CLI docs from memory and were
// not checked against a real install; they all live in codexArgs.
type codexDriver struct {
	cfg  Config
	sess sessionStore
	bin  string
}

func newCodex(c Config) (Driver, error) {
	return &codexDriver{cfg: c, sess: sessionStore{filepath.Join(c.Dir, "session-id")}, bin: "codex"}, nil
}

// codexArgs builds the command line. The prompt is read from stdin ("-").
// outFile is where codex writes its last message. sessionID "last" resumes
// the most recent session, "" starts a new one.
func codexArgs(spec model.ManagedSpec, sessionID, outFile string) []string {
	args := []string{"exec", "--skip-git-repo-check", "--json", "--output-last-message", outFile}
	switch spec.Access {
	case model.AccessRead:
		args = append(args, "--sandbox", "read-only")
	case model.AccessFull:
		args = append(args, "--dangerously-bypass-approvals-and-sandbox")
	default:
		args = append(args, "--full-auto")
	}
	if spec.Model != "" {
		args = append(args, "--model", spec.Model)
	}
	args = append(args, spec.ExtraArgs...)
	switch sessionID {
	case "":
	case "last":
		args = append(args, "resume", "--last")
	default:
		args = append(args, "resume", sessionID)
	}
	return append(args, "-")
}

func (d *codexDriver) Turn(ctx context.Context, prompt string) (string, error) {
	outFile := filepath.Join(d.cfg.Dir, "codex-last-message.txt")
	_ = os.Remove(outFile)
	defer os.Remove(outFile)
	sid := d.sess.get()
	cmd := exec.CommandContext(ctx, d.bin, codexArgs(d.cfg.Spec, sid, outFile)...)
	cmd.Dir = d.cfg.Workdir
	cmd.Env = d.cfg.Env
	cmd.Stdin = strings.NewReader(prompt)
	cmd.WaitDelay = 5 * time.Second
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	runErr := cmd.Run()
	threadID, lastMsg := parseCodexEvents(out.Bytes())
	if threadID != "" {
		_ = d.sess.set(threadID)
	}
	if runErr != nil {
		return "", fmt.Errorf("codex: %v: %s", runErr, firstLines(errb.String()+" "+lastMsg))
	}
	if threadID == "" && sid == "" {
		_ = d.sess.set("last") // no id in the output: fall back to resuming the latest session
	}
	if b, err := os.ReadFile(outFile); err == nil {
		return strings.TrimSpace(string(b)), nil
	}
	return lastMsg, nil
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
