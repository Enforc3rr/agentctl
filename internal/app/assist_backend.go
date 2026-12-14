package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// AssistBackend answers one prompt with text. It has no tools: whatever the
// model says, nothing runs unless the user approves a checked step.
type AssistBackend interface {
	Name() string
	Ask(ctx context.Context, system, prompt string) (string, error)
}

// Assist backend names.
const (
	BackendAuto   = "auto"
	BackendClaude = "claude"
	BackendCodex  = "codex"
)

const assistTimeout = 5 * time.Minute

// AssistBackendOpts selects a backend. BaseURL is for tests (an httptest
// server); it is not a CLI flag, so a model cannot choose where a key goes.
type AssistBackendOpts struct {
	Name    string // auto, claude, codex, anthropic, openai, openrouter
	Model   string
	BaseURL string
}

// NewAssistBackend picks a backend. auto takes the first available: the claude
// CLI, the codex CLI, then a provider key in the state (anthropic, openai,
// openrouter).
func NewAssistBackend(o AssistBackendOpts, st *model.State) (AssistBackend, error) {
	name := o.Name
	if name == "" {
		name = BackendAuto
	}
	if name == BackendAuto {
		switch {
		case have("claude"):
			name = BackendClaude
		case have("codex"):
			name = BackendCodex
		default:
			for _, p := range model.Providers {
				if st != nil && st.Secrets[model.ProviderSecret(p)] != "" && (p == model.ProviderAnthropic || o.Model != "") {
					name = p
					break
				}
			}
		}
		if name == BackendAuto {
			return nil, errors.New("no assistant backend is available: install the claude or codex CLI, or store a provider key (agentctl provider set anthropic) and, for openai or openrouter, pass --model")
		}
	}
	switch name {
	case BackendClaude:
		if !have("claude") {
			return nil, errors.New("the claude CLI is not on PATH")
		}
		return cliBackend{name: name, model: o.Model}, nil
	case BackendCodex:
		if !have("codex") {
			return nil, errors.New("the codex CLI is not on PATH")
		}
		return cliBackend{name: name, model: o.Model}, nil
	}
	if !model.ValidProvider(name) {
		return nil, fmt.Errorf("unknown backend %q (auto, claude, codex, %s)", name, strings.Join(model.Providers, ", "))
	}
	key := ""
	if st != nil {
		key = st.Secrets[model.ProviderSecret(name)]
	}
	if key == "" {
		return nil, fmt.Errorf("no %s key stored: run `agentctl provider set %s`", name, name)
	}
	return byokBackend{provider: name, model: o.Model, base: o.BaseURL, key: key}, nil
}

func have(bin string) bool { _, err := exec.LookPath(bin); return err == nil }

// ---------- BYOK ----------

type byokBackend struct{ provider, model, base, key string }

func (b byokBackend) Name() string { return b.provider }

func (b byokBackend) Ask(ctx context.Context, system, prompt string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, assistTimeout)
	defer cancel()
	return agentrun.Ask(ctx, b.provider, b.model, b.base, b.key, system, prompt)
}

// ---------- claude and codex CLIs ----------

type cliBackend struct{ name, model string }

func (b cliBackend) Name() string { return b.name }

// claudeAssistArgs: no tools at all (--tools ""), nothing to ask permission
// for (dontAsk), no session kept, project settings and hooks not loaded
// (--setting-sources user). The prompt goes on stdin. Checked against
// `claude --help` of claude 2.1.x.
func claudeAssistArgs(modelName string) []string {
	args := []string{"-p", "--output-format", "json", "--setting-sources", "user",
		"--tools", "", "--permission-mode", "dontAsk", "--no-session-persistence"}
	if modelName != "" {
		args = append(args, "--model", modelName)
	}
	return args
}

// codexAssistArgs: read-only sandbox, no session saved, the last message goes
// to outFile, the prompt on stdin. NOT verified against a real codex (it is
// not installed where this was written); the flags follow the Codex CLI docs.
func codexAssistArgs(modelName, outFile string) []string {
	args := []string{"exec", "--skip-git-repo-check", "--sandbox", "read-only", "--ephemeral", "--output-last-message", outFile}
	if modelName != "" {
		args = append(args, "--model", modelName)
	}
	return append(args, "-")
}

func (b cliBackend) Ask(ctx context.Context, system, prompt string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, assistTimeout)
	defer cancel()
	dir, err := os.MkdirTemp("", "agentctl-assist-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	full := system + "\n\n" + prompt
	var args []string
	out := filepath.Join(dir, "last.txt")
	if b.name == BackendClaude {
		args = claudeAssistArgs(b.model)
	} else {
		args = codexAssistArgs(b.model, out)
	}
	cmd := exec.CommandContext(ctx, b.name, args...)
	cmd.Dir = dir // an empty folder: nothing of the workspace is in reach
	cmd.Env = cleanEnv()
	cmd.Stdin = strings.NewReader(full)
	cmd.WaitDelay = 5 * time.Second
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(se.String())
		if msg == "" {
			msg = strings.TrimSpace(so.String())
		}
		return "", fmt.Errorf("%s failed: %v: %s", b.name, err, truncate(msg, 400))
	}
	if b.name == BackendClaude {
		var r struct {
			Result  string `json:"result"`
			IsError bool   `json:"is_error"`
		}
		if err := json.Unmarshal(so.Bytes(), &r); err != nil {
			return "", fmt.Errorf("cannot read claude's output: %v", err)
		}
		if r.IsError {
			return "", fmt.Errorf("claude reported an error: %s", truncate(r.Result, 400))
		}
		return strings.TrimSpace(r.Result), nil
	}
	t, err := os.ReadFile(out)
	if err != nil {
		return "", fmt.Errorf("codex wrote no answer: %v", err)
	}
	return strings.TrimSpace(string(t)), nil
}

// cleanEnv is the environment for a backend CLI: the login and PATH it needs,
// without agentctl's own variables (identity, workspace).
func cleanEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "AGENTCTL_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
