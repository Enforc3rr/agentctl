// Package agentrun runs managed agents: the Supervisor that `agentctl agent-run`
// executes (clock in, receive chat messages, run one turn at a time) and the
// Drivers that run a turn: Claude Code, Codex and the built-in BYOK loop.
// Entry points: NewSupervisor, New (driver by kind), Register, Preflight. It
// must not import app or workspace; it learns everything from Launch files and
// its environment.
package agentrun

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/Enforc3rr/agentctl/internal/agentcmd"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// Driver runs the agent's turns. A driver keeps whatever it needs between
// turns (a session id) itself; Turn is never called concurrently.
type Driver interface {
	// Turn gives the agent one prompt and returns its reply. An error means
	// the turn failed; the supervisor never retries it.
	Turn(ctx context.Context, prompt string) (reply string, err error)
}

type freshKey struct{}

// WithFresh marks a turn as a fresh session: the driver must neither read nor
// write the stored chat session (claude's session id, codex's thread, byok's
// history).
func WithFresh(ctx context.Context) context.Context {
	return context.WithValue(ctx, freshKey{}, true)
}

func isFresh(ctx context.Context) bool { v, _ := ctx.Value(freshKey{}).(bool); return v }

// Config is what a driver is built from.
type Config struct {
	Kind string
	Name string // the agent's name
	Spec model.ManagedSpec
	// APIKey is the provider key (byok): from AGENTCTL_LLM_API_KEY, never in
	// Env or on a command line.
	APIKey string
	// Dir is the agent's folder; drivers keep their session file there.
	Dir string
	// Workdir is where the agent works (the process's directory if empty).
	Workdir string
	// Log, if set, receives notes for agent.log.
	Log func(format string, args ...any)
	// Env is the environment of the child process, already filtered (no
	// agentctl control token). It holds the provider key, if one is used.
	Env []string
	// Rules are the command rules resolved at start (nil: the agent has no
	// run_command tool). Exe is the agentctl binary that serves the tool to
	// claude and codex as `agentctl agent-tools`.
	Rules *agentcmd.Rules
	// RulesHash is the SHA-256 of commands.json the host started the supervisor
	// with; the tool server checks the file against it.
	RulesHash string
	Exe       string
}

func (c Config) logf(format string, args ...any) {
	if c.Log != nil {
		c.Log(format, args...)
	}
}

// Factory builds a driver.
type Factory func(Config) (Driver, error)

var factories = map[string]Factory{
	model.KindClaudeCode: newClaude,
	model.KindCodex:      newCodex,
	// model.KindBYOK registers itself in byok.go.
}

// Register adds or replaces the driver for a kind (used by tests and PR B).
func Register(kind string, f Factory) { factories[kind] = f }

// New builds the driver for c.Kind.
func New(c Config) (Driver, error) {
	f := factories[c.Kind]
	if f == nil {
		return nil, fmt.Errorf("no driver for kind %q", c.Kind)
	}
	return f(c)
}

// binaryFor is the CLI a kind needs on PATH ("" if none).
func binaryFor(kind string) string {
	switch kind {
	case model.KindClaudeCode:
		return "claude"
	case model.KindCodex:
		return "codex"
	}
	return ""
}

// Preflight fails early, at `agent start`, when the agent could not run: the
// driver does not exist, or its binary is not on PATH. It returns the
// environment to give the supervisor for the provider key, if any.
func Preflight(kind string, spec model.ManagedSpec, secrets map[string]string) (map[string]string, error) {
	if kind == model.KindBYOK {
		if !model.ValidProvider(spec.Provider) {
			return nil, fmt.Errorf("byok agent has no valid provider (%s)", strings.Join(model.Providers, ", "))
		}
		if err := checkBYOK(spec); err != nil {
			return nil, err
		}
		key := secrets[model.ProviderSecret(spec.Provider)]
		if key == "" {
			return nil, fmt.Errorf("no %s key stored: run `agentctl provider set %s`", spec.Provider, spec.Provider)
		}
		return map[string]string{"AGENTCTL_LLM_API_KEY": key}, nil
	}
	bin := binaryFor(kind)
	if bin == "" {
		return nil, fmt.Errorf("no driver for kind %q", kind)
	}
	if _, err := exec.LookPath(bin); err != nil {
		return nil, fmt.Errorf("%s is not installed (or not on PATH): managed %s agents run the %s CLI", bin, kind, bin)
	}
	env := map[string]string{}
	switch kind {
	case model.KindClaudeCode:
		// Without a stored key the CLI uses the operator's own login (HOME).
		if k := secrets[model.ProviderSecret(model.ProviderAnthropic)]; k != "" {
			env["ANTHROPIC_API_KEY"] = k
		}
	case model.KindCodex:
		if k := secrets[model.ProviderSecret(model.ProviderOpenAI)]; k != "" {
			env["OPENAI_API_KEY"] = k
			env["CODEX_API_KEY"] = k
		}
	}
	return env, nil
}

// Launch is the non-secret description of a managed agent that `agent start`
// leaves in the agent's folder for the supervisor (the supervisor has no
// access to the encrypted state).
type Launch struct {
	Kind string            `json:"kind"`
	Name string            `json:"name"`
	Spec model.ManagedSpec `json:"spec"`
}

const launchFile = "managed.json"

// WriteLaunch stores l in dir.
func WriteLaunch(dir string, l Launch) error {
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, launchFile), b)
}

// ReadLaunch loads what WriteLaunch stored.
func ReadLaunch(dir string) (Launch, error) {
	var l Launch
	b, err := os.ReadFile(filepath.Join(dir, launchFile))
	if err != nil {
		return l, err
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return l, fmt.Errorf("%s: %w", launchFile, err)
	}
	return l, nil
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path) // CreateTemp makes the file 0600
}

// ChildEnv turns the supervisor's environment into the child's: everything
// except agentctl's own variables (the control token and URL, the LLM key for
// the built-in loop), so a tool the agent runs cannot read the chat.
func ChildEnv(environ []string) []string {
	var out []string
	for _, kv := range environ {
		if strings.HasPrefix(kv, "AGENTCTL_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// sessionStore keeps one session id in a file in the agent's folder.
type sessionStore struct{ path string }

func (s sessionStore) get() string {
	b, err := os.ReadFile(s.path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (s sessionStore) clear() { _ = os.Remove(s.path) }

func (s sessionStore) set(id string) error {
	if id == "" || strings.ContainsAny(id, "\n\r\x00") || len(id) > 200 {
		return nil
	}
	return writeFileAtomic(s.path, []byte(id+"\n"))
}

// newUUID returns a random version 4 UUID (claude's --session-id wants one).
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// isUnknownSession reports whether a CLI's output says the session or thread
// it was asked to resume does not exist.
func isUnknownSession(out string) bool {
	l := strings.ToLower(out)
	if strings.Contains(l, "no conversation found") {
		return true
	}
	if !strings.Contains(l, "session") && !strings.Contains(l, "thread") && !strings.Contains(l, "conversation") {
		return false
	}
	for _, w := range []string{"not found", "no such", "unknown", "does not exist", "invalid"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

// cutRunes shortens s to at most n characters.
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "..."
}

// absWorkdir is the folder as claude will see it: absolute, symlinks resolved.
func absWorkdir(wd string) string {
	if wd == "" {
		wd, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(wd); err == nil {
		wd = abs
	}
	if r, err := filepath.EvalSymlinks(wd); err == nil {
		wd = r
	}
	return strings.TrimSuffix(filepath.ToSlash(wd), "/")
}

// Limit is the longest reply sent to the chat, in bytes (the chat itself
// takes 16 KiB).
const Limit = 15000

// Truncate cuts s at limit bytes (on a character boundary) and says so.
func Truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + fmt.Sprintf("\n[... cut: the reply was longer than %d bytes]", limit)
}

// KeyFile is the provider key's file name in a docker agent's credentials
// folder, and KeyFileEnv the variable that holds its path. In a container the
// key is never in the environment (`docker inspect` shows it).
const (
	KeyFile    = "llm-key"
	KeyFileEnv = "AGENTCTL_LLM_KEY_FILE"
)

// DockerKey returns the provider key a managed agent needs in a container, or
// an error saying what is missing. The host's own login (~/.claude, ~/.codex)
// is not available in a container, so claude-code and codex need a stored key.
func DockerKey(kind string, spec model.ManagedSpec, secrets map[string]string, signin string) (string, error) {
	switch kind {
	case model.KindBYOK:
		if !model.ValidProvider(spec.Provider) {
			return "", fmt.Errorf("byok agent has no valid provider (%s)", strings.Join(model.Providers, ", "))
		}
		if err := checkBYOK(spec); err != nil {
			return "", err
		}
		if k := secrets[model.ProviderSecret(spec.Provider)]; k != "" {
			return k, nil
		}
		return "", fmt.Errorf("no %s key stored: run `agentctl provider set %s`", spec.Provider, spec.Provider)
	case model.KindClaudeCode, model.KindCodex:
		if kind == model.KindClaudeCode {
			method, err := ClaudeSignIn(secrets, signin)
			if err != nil {
				return "", err
			}
			if method == SignInSubscription {
				return secrets[model.ClaudeTokenSecret], nil
			}
		}
		p := model.ProviderForKind(kind)
		if k := secrets[model.ProviderSecret(p)]; k != "" {
			return k, nil
		}
		return "", fmt.Errorf("%s agents in docker need a stored %s key (run `agentctl provider set %s`): your own login in ~/.%s is not available inside the container%s", kind, p, p, map[string]string{model.KindClaudeCode: "claude", model.KindCodex: "codex"}[kind], map[string]string{model.KindClaudeCode: ", or store a Claude subscription token with `agentctl claude token set`"}[kind])
	}
	return "", fmt.Errorf("no driver for kind %q", kind)
}

// KeyKindEnv names the variable that tells the supervisor in a container what
// the key file holds: "oauth" for a Claude subscription token, else an API key.
// It is not a secret.
const KeyKindEnv = "AGENTCTL_LLM_KEY_KIND"

// KeyKindOAuth is the KeyKindEnv value for a Claude subscription token.
const KeyKindOAuth = "oauth"

// DockerKeyKind is "oauth" when DockerKey would give a Claude subscription
// token, else "".
func DockerKeyKind(kind string, secrets map[string]string, signin string) string {
	if kind == model.KindClaudeCode {
		if m, err := ClaudeSignIn(secrets, signin); err == nil && m == SignInSubscription {
			return KeyKindOAuth
		}
	}
	return ""
}

// The two ways a Claude Code agent in Docker signs in.
const (
	SignInSubscription = "subscription"
	SignInAPIKey       = "apikey"
)

// ClaudeSignIn is the way a Claude Code agent in Docker signs in. choice is
// the recorded one (State.Claude): it is used, and if its credential is not
// stored that is an error, never a quiet switch to the other one, because they
// are paid by different people. Without a recorded choice only a single stored
// credential is used; with both stored it is an error. "" when nothing is stored.
func ClaudeSignIn(secrets map[string]string, choice string) (string, error) {
	tok := secrets[model.ClaudeTokenSecret] != ""
	key := secrets[model.ProviderSecret(model.ProviderAnthropic)] != ""
	switch choice {
	case SignInSubscription:
		if tok {
			return choice, nil
		}
		return "", errors.New("Claude Code agents in Docker are set to sign in with your Claude subscription, but no token is stored: run `agentctl claude token set`, or switch to your API key with `agentctl claude token use apikey`")
	case SignInAPIKey:
		if key {
			return choice, nil
		}
		return "", errors.New("Claude Code agents in Docker are set to sign in with your Anthropic API key, but none is stored: run `agentctl provider set anthropic`, or switch to your Claude subscription with `agentctl claude token use subscription`")
	}
	switch {
	case tok && key:
		return "", errors.New("both a Claude subscription token and an Anthropic API key are stored: choose which one agents use with `agentctl claude token use subscription` or `agentctl claude token use apikey`")
	case tok:
		return SignInSubscription, nil
	case key:
		return SignInAPIKey, nil
	}
	return "", nil
}

// KeyEnv is the environment a CLI driver's child gets for a key read from the
// key file (the same variables Preflight sets for a local agent). A Claude
// subscription token goes in CLAUDE_CODE_OAUTH_TOKEN and never also in
// ANTHROPIC_API_KEY: with both, the CLI would not know which to use.
func KeyEnv(kind, key, keyKind string) []string {
	switch kind {
	case model.KindClaudeCode:
		if keyKind == KeyKindOAuth {
			return []string{"CLAUDE_CODE_OAUTH_TOKEN=" + key}
		}
		return []string{"ANTHROPIC_API_KEY=" + key}
	case model.KindCodex:
		return []string{"OPENAI_API_KEY=" + key, "CODEX_API_KEY=" + key}
	}
	return nil
}

// SecretMount is where the per-start secret folder (nothing but the key file)
// is mounted in the container.
const SecretMount = "/run/agentctl-secret"

// ReadKeyFile reads the key from the file named by AGENTCTL_LLM_KEY_FILE and
// deletes the file at once, so the agent's tools cannot read it later. The
// key is therefore available once per start: a restarted supervisor must be
// started again with `agentctl agent start`.
func ReadKeyFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("the provider key is not available (it is readable once, at start): restart the agent with `agentctl agent start`: %w", err)
	}
	if err := os.Remove(path); err != nil {
		return "", fmt.Errorf("remove the provider key file after reading it: %w", err)
	}
	k := strings.TrimSpace(string(b))
	if k == "" {
		return "", fmt.Errorf("the provider key file %s is empty", path)
	}
	return k, nil
}
