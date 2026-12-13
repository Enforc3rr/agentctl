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
	args := []string{"-p", "--output-format", "json", "--setting-sources", "user"}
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
	id := d.sess.get()
	reply, diag, err := d.run(ctx, prompt, id)
	if err != nil && id != "" && ctx.Err() == nil && isUnknownSession(diag) {
		d.cfg.logf("claude does not know session %s: starting a new session for this turn", id)
		d.sess.clear()
		reply, _, err = d.run(ctx, prompt, "")
	}
	return reply, err
}

// run does one claude call. id "" starts a new session. diag is the child's
// output, for recognising a lost session.
func (d *claudeDriver) run(ctx context.Context, prompt, id string) (reply, diag string, err error) {
	fresh := id == ""
	if fresh {
		id = newUUID()
		_ = d.sess.set(id)
	}
	wd := absWorkdir(d.cfg.Workdir)
	cmd := exec.CommandContext(ctx, d.bin, claudeArgs(d.cfg.Spec, wd, id, fresh)...)
	cmd.Dir = d.cfg.Workdir
	cmd.Env = d.cfg.Env
	cmd.Stdin = strings.NewReader(prompt)
	cmd.WaitDelay = 5 * time.Second
	ownGroup(cmd)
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
