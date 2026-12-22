package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// Errors Launch returns for bad options; the CLI words them with flag names.
var (
	ErrLaunchKind    = errors.New("kind must be claude-code, codex or byok")
	ErrLaunchRuntime = errors.New("runtime must be local or docker")
	ErrLaunchImage   = errors.New("an image only applies with the docker runtime")
)

// LaunchOpts describe `agentctl launch` (and the TUI launch screen): create a
// managed agent, bind roles, start it.
type LaunchOpts struct {
	Name, Kind string
	Runtime    string // local or docker
	Image      string // docker only
	Workdir    string // "" means the agent's private folder; ~ is expanded
	Roles      []string
	// Presets are preset ids (see Presets); each creates or reuses a role and
	// binds it after Roles. PresetParams holds their parameters by name
	// ("repositories", "namespace").
	Presets      []string
	PresetParams map[string]string
	// PresetArgs holds parameters per preset id (preset -> name -> value); it
	// wins over PresetParams, which is keyed by parameter name alone.
	PresetArgs map[string]map[string]string
	Spec       model.ManagedSpec
	// NoStart creates the agent and binds its roles but leaves it stopped.
	NoStart bool
	// ConfirmBind is called with the plan of each role before it is applied;
	// return false (or an error) to stop. Nil applies without asking.
	ConfirmBind func(role string, plan []module.Change) (bool, error)
	// Progress receives one line per step ("Created agent ...").
	Progress func(string)
}

// PresetParam is the parameter value given for preset p.
func (o LaunchOpts) PresetParam(p Preset) string {
	if v, ok := o.PresetArgs[p.ID][p.Param]; ok {
		return v
	}
	return o.PresetParams[p.Param]
}

// ExpandWorkdir expands a leading ~, makes the path absolute and checks that
// it is an existing folder. "" stays "".
func ExpandWorkdir(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", nil
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		p = filepath.Join(home, p[1:])
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("workdir %s is not a folder", abs)
	}
	return abs, nil
}

// Launch validates everything that can be checked, then creates the agent,
// binds each role and starts it. Nothing is created when a check fails; when
// a later step fails the error says what was done and what to do next (the
// agent is not deleted).
func (a *App) Launch(o LaunchOpts) (*model.Agent, error) {
	say := o.Progress
	if say == nil {
		say = func(string) {}
	}
	if !model.IsManagedKind(o.Kind) {
		return nil, ErrLaunchKind
	}
	if o.Runtime != "local" && o.Runtime != "docker" {
		return nil, ErrLaunchRuntime
	}
	workdir, err := ExpandWorkdir(o.Workdir)
	if err != nil {
		return nil, err
	}
	spec := o.Spec
	// Everything that can be checked is checked before anything is created.
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	for _, r := range o.Roles {
		if _, err := st.Role(r); err != nil {
			return nil, err
		}
	}
	type resolved struct {
		p     Preset
		param string
	}
	var presets []resolved
	for _, id := range o.Presets {
		p, ok := PresetByID(id)
		if !ok {
			return nil, fmt.Errorf("unknown preset %q (see `agentctl role presets`)", id)
		}
		param, err := p.Resolve(o.PresetParam(p))
		if err != nil {
			return nil, err
		}
		presets = append(presets, resolved{p, param})
	}
	used := map[string]bool{}
	for _, r := range presets {
		if r.p.Param != "" {
			used[r.p.Param] = true
		}
	}
	for k, v := range o.PresetParams {
		if v != "" && !used[k] {
			return nil, fmt.Errorf("preset parameter %q is not used by the selected presets (valid for the chosen presets: %s; all parameters: %s)", k, keysOrNone(used), PresetParamNames())
		}
	}
	for _, r := range presets {
		if err := a.PresetReady(r.p); err != nil {
			return nil, err
		}
	}
	probe := spec
	probe.Normalize()
	if err := model.ValidateManaged(o.Kind, o.Runtime, false, &probe); err != nil {
		return nil, err
	}
	if err := a.CheckCommandRefs(probe.Commands); err != nil {
		return nil, err
	}
	if o.Runtime != "docker" && o.Image != "" {
		return nil, ErrLaunchImage
	}
	if _, _, err := a.PreflightManaged(o.Kind, o.Runtime, o.Image, probe, st.Secrets); err != nil {
		return nil, err
	}
	if _, err := st.Agent(o.Name); err == nil {
		return nil, fmt.Errorf("agent %q already exists", o.Name)
	}
	image := o.Image
	if o.Runtime == "docker" {
		if image, _, err = a.ManagedImage(o.Kind, o.Image, spec.Commands); err != nil {
			return nil, err
		}
	}
	roles := append([]string(nil), o.Roles...)
	for _, r := range presets {
		if r.p.Warning != "" {
			say("warning: " + r.p.Warning)
		}
		name, created, err := a.EnsurePreset(r.p.ID, r.param)
		if err != nil {
			return nil, err
		}
		if created {
			say(fmt.Sprintf("Created role %s from preset %s.", name, r.p.ID))
		} else {
			say(fmt.Sprintf("Using the existing role %s (same spec as preset %s).", name, r.p.ID))
		}
		if !contains(roles, name) {
			roles = append(roles, name)
		}
	}
	o.Roles = roles
	ag, err := a.CreateAgent(CreateAgentOpts{Name: o.Name, Kind: o.Kind, Runtime: model.Runtime{Type: o.Runtime, Image: image, Workdir: workdir}, Managed: &spec})
	if err != nil {
		return nil, err
	}
	say(fmt.Sprintf("Created agent %s (%s, access %s).", ag.Name, o.Kind, ag.Managed.Access))
	var bound []string
	stuck := func(step string, err error, next string) error {
		done := "Created agent " + o.Name
		if len(bound) > 0 {
			done += " and bound " + strings.Join(bound, ", ")
		}
		return fmt.Errorf("%s failed: %w\n%s; it was not deleted. Next: %s", step, err, done, next)
	}
	for i, r := range o.Roles {
		plan, err := a.PlanBind(o.Name, r, "")
		if err != nil {
			return nil, stuck("binding "+r, err, LaunchBindNext(o.Name, o.Roles[i:]))
		}
		if o.ConfirmBind != nil {
			ok, err := o.ConfirmBind(r, plan)
			if err != nil || !ok {
				if err == nil {
					err = errors.New("aborted")
				}
				return nil, stuck("binding "+r, err, LaunchBindNext(o.Name, o.Roles[i:]))
			}
		}
		if _, err := a.Bind(o.Name, r, ""); err != nil {
			return nil, stuck("binding "+r, err, LaunchBindNext(o.Name, o.Roles[i:]))
		}
		bound = append(bound, r)
		say(fmt.Sprintf("Bound %s to %s.", o.Name, r))
	}
	if o.NoStart {
		return ag, nil
	}
	started, err := a.StartAgent(o.Name)
	if err != nil {
		return nil, stuck("starting", err, "fix that, then `agentctl agent start "+o.Name+"`")
	}
	return started, nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// LaunchBindNext is the hint after a failed bind: the commands to finish by hand.
func LaunchBindNext(agent string, roles []string) string {
	var b []string
	for _, r := range roles {
		b = append(b, "`agentctl bind "+agent+" "+r+"`")
	}
	return strings.Join(b, ", ") + ", then `agentctl agent start " + agent + "`"
}

func keysOrNone(m map[string]bool) string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	if len(k) == 0 {
		return "none"
	}
	return strings.Join(k, ", ")
}

// PresetParamNames lists every parameter name a preset takes.
func PresetParamNames() string {
	var k []string
	for _, p := range presetList {
		if p.Param != "" {
			k = append(k, p.Param)
		}
	}
	return strings.Join(k, ", ")
}

// LaunchAgent is one entry of the simple "which agent" list shared by the TUI
// launch form: a plain label, a one-line hint and what it means underneath.
type LaunchAgent struct {
	Label, Hint string
	Kind        string // claude-code, codex or byok
	Provider    string // byok only
	NameBase    string // the suggested name is NameBase-N
}

// API reports whether the agent runs agentctl's own loop against an LLM API
// with a stored key (so it needs a model).
func (l LaunchAgent) API() bool { return l.Kind == model.KindBYOK }

// LaunchAgents lists the five agents a user can pick, in display order.
func LaunchAgents() []LaunchAgent {
	return []LaunchAgent{
		{"Claude Code (CLI)", "the claude program; uses your Claude login, or a stored Anthropic key", model.KindClaudeCode, "", "claude-code"},
		{"Claude API (Anthropic key)", "agentctl talks to Claude directly with your Anthropic key", model.KindBYOK, model.ProviderAnthropic, "claude-api"},
		{"Codex (CLI)", "the codex program; uses your Codex login, or a stored OpenAI key", model.KindCodex, "", "codex"},
		{"OpenAI API", "agentctl talks to OpenAI directly with your OpenAI key", model.KindBYOK, model.ProviderOpenAI, "openai"},
		{"OpenRouter API", "agentctl talks to any model on OpenRouter with your key", model.KindBYOK, model.ProviderOpenRouter, "openrouter"},
	}
}

// DefaultModel is the model the launch form pre-fills for an API provider.
func DefaultModel(provider string) string {
	switch provider {
	case model.ProviderAnthropic:
		return agentrun.DefaultAnthropicModel
	case model.ProviderOpenAI:
		return agentrun.DefaultOpenAIModel
	case model.ProviderOpenRouter:
		return agentrun.DefaultOpenRouterModel
	}
	return ""
}

// SuggestAgentName returns base-N for the first N (from 1) that no agent in
// st uses.
func SuggestAgentName(st *model.State, base string) string {
	for n := 1; ; n++ {
		name := fmt.Sprintf("%s-%d", base, n)
		if st == nil {
			return name
		}
		if _, err := st.Agent(name); err != nil {
			return name
		}
	}
}

// DockerBYOKImage is the container image API-key agents use in docker: the
// workspace's runtime.docker_image. "" means docker cannot be offered for them.
func (a *App) DockerBYOKImage() string { return a.WS.Config.Runtime.DockerImage }
