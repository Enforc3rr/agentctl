package model

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Access levels of a managed agent's own tools (not its cloud permissions,
// which come from the roles bound to it).
const (
	AccessRead = "read"
	AccessEdit = "edit"
	AccessFull = "full"
)

// LLM providers whose API keys agentctl can store.
const (
	ProviderAnthropic  = "anthropic"
	ProviderOpenAI     = "openai"
	ProviderOpenRouter = "openrouter"
)

// Providers lists the supported provider names.
var Providers = []string{ProviderAnthropic, ProviderOpenAI, ProviderOpenRouter}

// ProviderSecret is the State.Secrets name of a provider's API key.
func ProviderSecret(provider string) string { return "provider/" + provider }

// ClaudeTokenSecret is the State.Secrets name of a Claude subscription token
// (made by `claude setup-token`). It is a secret like a provider key: encrypted
// in the state, redacted everywhere, never in argv or logs.
const ClaudeTokenSecret = "claude/oauth-token"

// ValidProvider reports whether p is a supported provider name.
func ValidProvider(p string) bool {
	for _, x := range Providers {
		if x == p {
			return true
		}
	}
	return false
}

// MaxTask is the longest first instruction, in bytes (same as a chat message).
const MaxTask = 16 << 10

// ManagedSpec describes an agent that agentctl launches and supervises as a
// subprocess (`agentctl launch`). The kind (Agent.Kind) says which driver runs
// it. Nothing machine-specific is stored: the command is computed at start.
type ManagedSpec struct {
	// Provider is the LLM provider (byok only; the CLIs use their own login
	// unless the matching key is stored).
	Provider string `yaml:"provider,omitempty" json:"provider,omitempty"`
	Model    string `yaml:"model,omitempty" json:"model,omitempty"`
	// BaseURL replaces the provider's API address (byok only), for compatible
	// endpoints. It must be https, or http to a loopback host.
	BaseURL string `yaml:"base_url,omitempty" json:"base_url,omitempty"`
	// Task is an optional first instruction, handled as the first message the
	// first time the agent starts.
	Task string `yaml:"task,omitempty" json:"task,omitempty"`
	// Access is read, edit (default) or full.
	Access string `yaml:"access,omitempty" json:"access,omitempty"`
	// ExtraArgs are appended to the claude/codex command line.
	ExtraArgs []string `yaml:"extra_args,omitempty" json:"extra_args,omitempty"`
	// Schedule repeats Task on a timetable (see Schedule). It needs a Task.
	Schedule *Schedule `yaml:"schedule,omitempty" json:"schedule,omitempty"`
	// Commands are the module command sets the agent may run through its
	// run_command tool (read and edit access; full has a shell anyway).
	Commands []CommandRef `yaml:"commands,omitempty" json:"commands,omitempty"`
	// Alerts overrides the workspace's alert defaults for this agent.
	Alerts *AlertRules `yaml:"alerts,omitempty" json:"alerts,omitempty"`
	// NoRestart turns "keep running" off for this agent (format 7). Keeping an
	// agent running is the default, so the switch is stored only when it is off.
	NoRestart bool `yaml:"no_restart,omitempty" json:"no_restart,omitempty"`
}

// KeepsRunning reports whether the agent is restarted after a crash or a reboot.
func (m *ManagedSpec) KeepsRunning() bool { return m != nil && !m.NoRestart }

// CommandRef names one command set of one module.
type CommandRef struct {
	Module string `yaml:"module" json:"module"`
	Set    string `yaml:"set" json:"set"`
}

func (c CommandRef) String() string { return c.Module + ":" + c.Set }

// ParseCommandRef reads "MODULE:SET".
func ParseCommandRef(s string) (CommandRef, error) {
	m, set, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok || m == "" || set == "" || strings.Contains(set, ":") {
		return CommandRef{}, fmt.Errorf("%q: use MODULE:SET, for example gcp:read-vms (see `agentctl module commands MODULE`)", s)
	}
	return CommandRef{Module: m, Set: set}, nil
}

// MaxCommandRefs bounds the ticked sets of one agent.
const MaxCommandRefs = 32

// AddCommands returns refs with add included and remove removed, sorted and
// without repeats.
func AddCommands(refs, add, remove []CommandRef) []CommandRef {
	set := map[CommandRef]bool{}
	for _, r := range refs {
		set[r] = true
	}
	for _, r := range add {
		set[r] = true
	}
	for _, r := range remove {
		delete(set, r)
	}
	var out []CommandRef
	for r := range set {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

// IsManagedKind reports whether kind is one agentctl can launch itself.
func IsManagedKind(kind string) bool {
	return kind == KindClaudeCode || kind == KindCodex || kind == KindBYOK
}

// ProviderForKind is the provider whose key a kind uses by default.
func ProviderForKind(kind string) string {
	switch kind {
	case KindClaudeCode:
		return ProviderAnthropic
	case KindCodex:
		return ProviderOpenAI
	}
	return ""
}

// Normalize fills the defaults (access edit).
func (m *ManagedSpec) Normalize() {
	m.Provider = strings.TrimSpace(m.Provider)
	m.Model = strings.TrimSpace(m.Model)
	if m.Access == "" {
		m.Access = AccessEdit
	}
	if m.Schedule != nil {
		m.Schedule.Normalize()
	}
	if len(m.Commands) > 0 {
		m.Commands = AddCommands(m.Commands, nil, nil)
	}
}

// ValidateManaged checks a spec against the agent's kind and runtime type.
func ValidateManaged(kind, runtimeType string, hasCommand bool, m *ManagedSpec) error {
	if !IsManagedKind(kind) {
		return fmt.Errorf("managed agents are of kind %s, %s or %s, not %q", KindClaudeCode, KindCodex, KindBYOK, kind)
	}
	if runtimeType != "local" && runtimeType != "docker" && runtimeType != "" {
		return errors.New("managed agents run with --runtime local or docker")
	}
	if hasCommand {
		return errors.New("a managed agent runs agentctl's own driver: do not give it --cmd or a command")
	}
	switch m.Access {
	case AccessRead, AccessEdit, AccessFull:
	default:
		return fmt.Errorf("access %q: use %s, %s or %s", m.Access, AccessRead, AccessEdit, AccessFull)
	}
	if len(m.Task) > MaxTask {
		return fmt.Errorf("task is too long (max %d KiB)", MaxTask>>10)
	}
	if m.Schedule != nil {
		if strings.TrimSpace(m.Task) == "" {
			return errors.New("a schedule needs a task: what should the agent do on each run? (--task)")
		}
		if err := m.Schedule.Validate(); err != nil {
			return err
		}
	}
	if err := m.Alerts.Validate(nil); err != nil {
		return fmt.Errorf("alerts: %w", err)
	}
	if len(m.Commands) > MaxCommandRefs {
		return fmt.Errorf("at most %d command sets", MaxCommandRefs)
	}
	for _, c := range m.Commands {
		if _, err := ParseCommandRef(c.String()); err != nil {
			return fmt.Errorf("command set %q: use MODULE:SET", c.String())
		}
	}
	for _, a := range m.ExtraArgs {
		if strings.ContainsAny(a, "\x00\n\r") {
			return errors.New("extra args must not contain newlines or NUL")
		}
	}
	if strings.ContainsAny(m.Model, " \t\n\r\x00") || strings.HasPrefix(m.Model, "-") {
		return fmt.Errorf("model %q is not a valid model name", m.Model)
	}
	if strings.ContainsAny(m.BaseURL, " \t\n\r\x00") {
		return errors.New("base URL must not contain spaces or control characters")
	}
	switch kind {
	case KindBYOK:
		if !ValidProvider(m.Provider) {
			return fmt.Errorf("byok agents need --provider (%s)", strings.Join(Providers, ", "))
		}
		if m.Model == "" && m.Provider != ProviderAnthropic {
			return fmt.Errorf("%s agents need --model (there is no default)", m.Provider)
		}
		if len(m.ExtraArgs) > 0 {
			return errors.New("--arg only applies to claude-code and codex agents")
		}
	default:
		if m.BaseURL != "" {
			return errors.New("--base-url only applies to byok agents")
		}
		if m.Provider != "" && m.Provider != ProviderForKind(kind) {
			return fmt.Errorf("%s agents use the %s provider (or their own login): --provider is only for byok", kind, ProviderForKind(kind))
		}
	}
	return nil
}
