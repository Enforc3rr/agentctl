package agentrun

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// claudeDriver runs `claude -p` once per turn. The first turn starts a
// session; the session id from its JSON output is saved, and later turns
// resume it (also after the supervisor restarts).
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
// here.
func claudeArgs(spec model.ManagedSpec, sessionID string) []string {
	args := []string{"-p", "--output-format", "json"}
	switch spec.Access {
	case model.AccessRead:
		// Read-only tools; in print mode nothing else can be approved.
		args = append(args, "--allowedTools=Read,Grep,Glob", "--disallowedTools=Bash,Edit,Write,NotebookEdit")
	case model.AccessFull:
		args = append(args, "--dangerously-skip-permissions")
	default:
		args = append(args, "--permission-mode", "acceptEdits")
	}
	if spec.Model != "" {
		args = append(args, "--model", spec.Model)
	}
	if sessionID != "" {
		args = append(args, "--resume", sessionID)
	}
	return append(args, spec.ExtraArgs...)
}

func (d *claudeDriver) Turn(ctx context.Context, prompt string) (string, error) {
	cmd := exec.CommandContext(ctx, d.bin, claudeArgs(d.cfg.Spec, d.sess.get())...)
	cmd.Dir = d.cfg.Workdir
	cmd.Env = d.cfg.Env
	cmd.Stdin = strings.NewReader(prompt)
	cmd.WaitDelay = 5 * time.Second
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	runErr := cmd.Run()
	var res struct {
		Result    string `json:"result"`
		SessionID string `json:"session_id"`
		IsError   bool   `json:"is_error"`
		Subtype   string `json:"subtype"`
	}
	parseErr := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &res)
	if res.SessionID != "" && !res.IsError {
		_ = d.sess.set(res.SessionID)
	}
	switch {
	case runErr != nil:
		return "", fmt.Errorf("claude: %v: %s", runErr, firstLines(errb.String()+" "+res.Result))
	case parseErr != nil:
		return "", fmt.Errorf("claude: cannot read its output: %v: %s", parseErr, firstLines(out.String()+" "+errb.String()))
	case res.IsError:
		return "", fmt.Errorf("claude: error result %q: %s", res.Subtype, firstLines(res.Result+" "+errb.String()))
	}
	return res.Result, nil
}

// firstLines shortens child output for the log.
func firstLines(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 800 {
		s = s[:800] + "..."
	}
	return s
}
