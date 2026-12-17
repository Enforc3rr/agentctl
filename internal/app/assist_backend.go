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
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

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
	// FileAccessOK says the user accepted AssistCodexWarning for this
	// session. codex is never chosen by auto and never used without it.
	FileAccessOK bool
}

// AssistCodexWarning is shown before codex is used, and needs an explicit yes
// every session (user decision, 2026-12-14).
const AssistCodexWarning = "Codex's read-only sandbox can still read any file your user can (your agentctl identity, ~/.aws, ~/.ssh) and send it to OpenAI if something in the workspace tricks it. Claude and the API-key backends cannot read files."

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
		if !o.FileAccessOK {
			return nil, errors.New("codex can read your files: " + AssistCodexWarning + " It is only used when you confirm (interactive) or pass --allow-file-access (no terminal)")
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

// claudeAssistArgs makes claude tool-free and config-free. Every flag was
// checked against `claude --help` (2.1.346) and parsed by that binary:
//   - --tools "": no built-in tools
//   - --strict-mcp-config with an empty --mcp-config: no MCP servers from any
//     user, project or plugin config
//   - --disable-slash-commands: no skills or commands
//   - --setting-sources "": no user, project or local settings, so no hooks,
//     plugins, permissions or CLAUDE.md-style settings (the login is not a
//     setting). --bare is NOT used: it would also stop the OAuth login
//   - --permission-mode dontAsk and --no-session-persistence
//
// The prompt goes on stdin.
func claudeAssistArgs(modelName string) []string {
	args := []string{"-p", "--output-format", "json",
		"--setting-sources", "",
		"--tools", "",
		"--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`,
		"--disable-slash-commands",
		"--permission-mode", "dontAsk", "--no-session-persistence"}
	if modelName != "" {
		args = append(args, "--model", modelName)
	}
	return args
}

// claudeEnv is the whole environment of the claude process: PATH and HOME,
// locale and temp dir, proxy and CA settings, and the variables claude uses to
// log in. Nothing else (AWS_*, GITHUB_TOKEN, AGENTCTL_*, ...) is passed.
func claudeEnv() []string { return claudeEnvFiltered(func(string) bool { return true }) }

func claudeEnvFiltered(ok func(string) bool) []string {
	keep := map[string]bool{"PATH": true, "HOME": true, "USER": true, "LANG": true, "LC_ALL": true, "TERM": true, "TMPDIR": true,
		"XDG_CONFIG_HOME": true, "XDG_DATA_HOME": true, "XDG_STATE_HOME": true, "XDG_CACHE_HOME": true,
		"HTTPS_PROXY": true, "HTTP_PROXY": true, "NO_PROXY": true, "https_proxy": true, "http_proxy": true, "no_proxy": true,
		"SSL_CERT_FILE": true, "SSL_CERT_DIR": true, "NODE_EXTRA_CA_CERTS": true,
		"ANTHROPIC_API_KEY": true, "ANTHROPIC_AUTH_TOKEN": true, "ANTHROPIC_BASE_URL": true,
		"CLAUDE_CODE_OAUTH_TOKEN": true, "CLAUDE_CONFIG_DIR": true}
	if runtime.GOOS == "windows" {
		for k := range windowsEnv {
			keep[k] = true
		}
	}
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if envKept(keep, k) && ok(k) {
			out = append(out, kv)
		}
	}
	return out
}

// windowsEnv are the Windows variables a CLI needs to run and to find its
// login (documented one by one in plan 0027): USERPROFILE, HOMEDRIVE and
// HOMEPATH are the home directory; APPDATA and LOCALAPPDATA hold the login and
// settings; SYSTEMROOT, SYSTEMDRIVE and WINDIR are needed by many programs to
// start at all; TEMP and TMP are the temp dir; PATHEXT lets a .cmd shim be
// found; COMSPEC is what the shim runs through.
var windowsEnv = map[string]bool{"USERPROFILE": true, "HOMEDRIVE": true, "HOMEPATH": true, "APPDATA": true, "LOCALAPPDATA": true,
	"SYSTEMROOT": true, "SYSTEMDRIVE": true, "WINDIR": true, "TEMP": true, "TMP": true, "PATHEXT": true, "COMSPEC": true}

// envKept reports whether the variable name k is in keep. Names are
// case-insensitive on Windows (os.Environ can return "Path"), case-sensitive
// elsewhere.
func envKept(keep map[string]bool, k string) bool {
	if keep[k] {
		return true
	}
	return runtime.GOOS == "windows" && keep[strings.ToUpper(k)]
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
	if b.name == BackendClaude {
		cmd.Env = claudeEnv()
	} else {
		cmd.Env = codexEnv()
	}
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

// codexEnv is the allow-listed environment of the codex process: like
// claudeEnv, with the OpenAI login variables instead of Anthropic's.
func codexEnv() []string {
	keep := map[string]bool{"OPENAI_API_KEY": true, "OPENAI_BASE_URL": true, "CODEX_HOME": true}
	var out []string
	for _, kv := range claudeEnvFiltered(func(k string) bool { return !strings.HasPrefix(k, "ANTHROPIC_") && !strings.HasPrefix(k, "CLAUDE_") }) {
		out = append(out, kv)
	}
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); keep[k] {
			out = append(out, kv)
		}
	}
	return out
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
	for n > 0 && !utf8.RuneStart(s[n]) {
		n-- // never cut a UTF-8 character in two
	}
	return s[:n] + "..."
}
