package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentcmd"
	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/runtime"
)

// Command sets (docs/plans/0045-module-commands.md): the module describes the
// sets, the operator ticks them on the agent's managed spec, and `agent start`
// resolves them into commands.json for the supervisor and the run_command tool.

// ModuleCommandSets returns the validated command sets of a module. A module
// that offers none gives an error that says so.
func (a *App) ModuleCommandSets(name string) ([]module.CommandSet, error) {
	m, err := a.Module(name)
	if err != nil {
		return nil, err
	}
	sets, ok, err := module.Commands(m, a.Env(name, nil))
	if err != nil {
		return nil, err
	}
	if !ok {
		if werr := whyUnavailable(m); werr != nil {
			return nil, werr
		}
		return nil, fmt.Errorf("module %s offers no command sets", name)
	}
	return sets, nil
}

// CommandModules lists the modules that offer command sets.
func (a *App) CommandModules() []string {
	var out []string
	var names []string
	for _, m := range module.Builtins() {
		names = append(names, m.Info().Name)
	}
	for _, e := range a.externals() {
		if n, ok := e.(interface{ Name() string }); ok {
			names = append(names, n.Name())
		}
	}
	sort.Strings(names)
	for _, n := range names {
		if m, err := a.Module(n); err == nil {
			if _, ok := module.AsCommander(m); ok {
				out = append(out, n)
			}
		}
	}
	return out
}

// CheckCommandRefs checks that every module and set exists, before anything
// is saved or started.
func (a *App) CheckCommandRefs(refs []model.CommandRef) error {
	cache := map[string][]module.CommandSet{}
	for _, r := range refs {
		sets, ok := cache[r.Module]
		if !ok {
			var err error
			if sets, err = a.ModuleCommandSets(r.Module); err != nil {
				return err
			}
			cache[r.Module] = sets
		}
		found := false
		for _, s := range sets {
			found = found || s.ID == r.Set
		}
		if !found {
			return fmt.Errorf("module %s has no command set %q (it has: %s)", r.Module, r.Set, strings.Join(module.SetIDs(sets), ", "))
		}
	}
	return nil
}

// ParseCommandRefs reads --allow values.
func ParseCommandRefs(vals []string) ([]model.CommandRef, error) {
	var out []model.CommandRef
	for _, v := range vals {
		r, err := model.ParseCommandRef(v)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// AgentCommandSet is one ticked set with what it allows.
type AgentCommandSet struct {
	Module   string   `json:"module"`
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Warning  string   `json:"warning,omitempty"`
	Commands []string `json:"commands"`
	// Problem is set when the set cannot be shown (the module is gone, or no
	// longer has it): the start would be refused.
	Problem string `json:"problem,omitempty"`
}

// AgentCommands describes an agent's ticked sets.
type AgentCommands struct {
	Agent   string            `json:"agent"`
	Access  string            `json:"access"`
	Running bool              `json:"running"`
	Sets    []AgentCommandSet `json:"sets"`
	// Note says when the sets are not in use (access full has a shell).
	Note string `json:"note,omitempty"`
}

// AgentCommands lists the command sets of a managed agent.
func (a *App) AgentCommands(ref string) (*AgentCommands, error) {
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	ag, _, err := a.managedAgent(st, ref)
	if err != nil {
		return nil, err
	}
	a.RefreshStatus(st)
	out := &AgentCommands{Agent: ag.Name, Access: ag.Managed.Access, Running: ag.Status == model.StatusRunning}
	if ag.Managed.Access == model.AccessFull {
		out.Note = "access is full: the agent has a shell, so command sets add nothing; they apply at read and edit access"
	}
	for _, r := range ag.Managed.Commands {
		s := AgentCommandSet{Module: r.Module, ID: r.Set, Title: r.String()}
		sets, err := a.ModuleCommandSets(r.Module)
		if err != nil {
			s.Problem = err.Error()
		} else {
			s.Problem = fmt.Sprintf("module %s no longer has the set %s", r.Module, r.Set)
			for _, cs := range sets {
				if cs.ID == r.Set {
					s.Title, s.Warning, s.Problem = cs.Title, cs.Warning, ""
					for _, c := range cs.Commands {
						s.Commands = append(s.Commands, c.Line())
					}
				}
			}
		}
		out.Sets = append(out.Sets, s)
	}
	return out, nil
}

// SetAgentCommands adds and removes command sets on a managed agent and
// records it in the audit log. It does not change a running agent: the rules
// are resolved at start, so the change takes effect at the next start
// (running says whether to tell the operator so).
func (a *App) SetAgentCommands(ref string, add, remove []model.CommandRef) (refs []model.CommandRef, running bool, err error) {
	if err := a.CheckCommandRefs(add); err != nil {
		return nil, false, err
	}
	err = a.WS.Update(func(st *model.State) error {
		ag, _, err := a.managedAgent(st, ref)
		if err != nil {
			return err
		}
		next := model.AddCommands(ag.Managed.Commands, add, remove)
		if len(next) > model.MaxCommandRefs {
			return fmt.Errorf("at most %d command sets", model.MaxCommandRefs)
		}
		if len(add)+len(remove) == 0 {
			return errors.New("nothing to change: give --allow MODULE:SET or --remove MODULE:SET")
		}
		ag.Managed.Commands = next
		refs = next
		var parts []string
		for _, r := range add {
			parts = append(parts, "allow "+r.String())
		}
		for _, r := range remove {
			parts = append(parts, "remove "+r.String())
		}
		st.Log(a.Actor(), "agent.commands", ag.Name, strings.Join(parts, ", "))
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	st, lerr := a.Load()
	if lerr == nil {
		if ag, e := st.Agent(ref); e == nil {
			a.RefreshStatus(st)
			running = ag.Status == model.StatusRunning
		}
	}
	return refs, running, nil
}

// commandRoleFor picks the one bound role whose credentials a module's
// commands use. None or several is refused: which login a command runs as must
// never be a guess.
func commandRoleFor(st *model.State, ag *model.Agent, mod string) (*model.Role, *model.Binding, error) {
	var roles []*model.Role
	var binds []*model.Binding
	for _, b := range st.BindingsForAgent(ag.ID) {
		r := st.RoleByID(b.RoleID)
		if r == nil || r.Module != mod || b.Expired(time.Now()) {
			continue
		}
		roles, binds = append(roles, r), append(binds, b)
	}
	switch len(roles) {
	case 0:
		return nil, nil, fmt.Errorf("agent %s has no %s role (or it expired), so its %s commands would have no credentials, and agentctl never uses yours: bind a role first (agentctl bind %s ROLE) or remove the set (agentctl agent commands %s --remove ...)", ag.Name, mod, mod, ag.Name, ag.Name)
	case 1:
		return roles[0], binds[0], nil
	}
	var names []string
	for _, r := range roles {
		names = append(names, r.Name)
	}
	return nil, nil, fmt.Errorf("agent %s has several %s roles (%s): its commands use one role's credentials and agentctl will not guess which; unbind all but one or remove the %s command sets", ag.Name, mod, strings.Join(names, ", "), mod)
}

// resolveCommandRules turns the agent's ticked sets into the rules for this
// start. nil rules (and no error) means there is nothing to run: no sets, or
// access full (a shell already). Any problem refuses the start. workdir is
// the resolved working folder as the host sees it; inDocker says the agent
// runs in a container.
func (a *App) resolveCommandRules(st *model.State, ag *model.Agent, agentDir, workdir string, inDocker bool) (*agentcmd.Rules, error) {
	m := ag.Managed
	if m == nil || len(m.Commands) == 0 || m.Access == model.AccessFull {
		return nil, nil
	}
	if err := a.CheckCommandRefs(m.Commands); err != nil {
		return nil, fmt.Errorf("agent %s: %w (an unknown command set refuses the start)", ag.Name, err)
	}
	rules := &agentcmd.Rules{Version: agentcmd.RulesVersion, Agent: ag.Name, Modules: map[string]agentcmd.ModuleEnv{}}
	if inDocker {
		rules.CredDir = runtime.ContainerCredDir
		rules.Forbidden = []string{runtime.ContainerAgentDir(ag.ID), runtime.ContainerCredDir, runtime.ContainerWorkdir}
	} else {
		rules.CredDir = filepath.Join(agentDir, "credentials")
		rules.Forbidden = []string{a.WS.Dir, a.WS.LocalPath(), agentDir}
		if workdir != "" {
			rules.Forbidden = append(rules.Forbidden, workdir)
		}
	}
	byMod := map[string][]string{}
	for _, r := range m.Commands {
		byMod[r.Module] = append(byMod[r.Module], r.Set)
	}
	mods := make([]string, 0, len(byMod))
	for k := range byMod {
		mods = append(mods, k)
	}
	sort.Strings(mods)
	for _, mn := range mods {
		mod, err := a.Module(mn)
		if err != nil {
			return nil, err
		}
		sets, _, err := module.Commands(mod, a.Env(mn, st))
		if err != nil {
			return nil, err
		}
		role, b, err := commandRoleFor(st, ag, mn)
		if err != nil {
			return nil, err
		}
		ce, err := module.CommandEnvFor(mod, a.roleEnv(role, st), module.Target{Agent: ag, Role: role, State: b.State})
		if err != nil {
			return nil, fmt.Errorf("%s commands for %s: %w", mn, ag.Name, err)
		}
		rules.Modules[mn] = agentcmd.ModuleEnv{Env: ce.Env, Files: ce.Files, Vars: ce.Vars, Hint: ce.Hint}
		for _, id := range byMod[mn] {
			for _, s := range sets {
				if s.ID == id {
					rules.Sets = append(rules.Sets, agentcmd.Set{Module: mn, ID: s.ID, Title: s.Title, Commands: s.Commands})
				}
			}
		}
	}
	// Programs: resolved now (local) or checked in the image (docker). A
	// program inside the workspace or the agent's folders is refused.
	progs := map[string]bool{}
	for _, s := range rules.Sets {
		for _, c := range s.Commands {
			progs[c.Program] = true
		}
	}
	names := make([]string, 0, len(progs))
	for p := range progs {
		names = append(names, p)
	}
	sort.Strings(names)
	for _, p := range names {
		if inDocker {
			d := runtime.Docker{Bin: runtime.DockerBin()}
			img := ag.Runtime.Image
			if err := d.HasProgram(img, p); err != nil {
				return nil, fmt.Errorf("agent %s: %w", ag.Name, err)
			}
			continue
		}
		path, err := rules.Resolve(p, nil, goruntime.GOOS)
		if err != nil {
			return nil, fmt.Errorf("agent %s: %w", ag.Name, err)
		}
		if rules.Programs == nil {
			rules.Programs = map[string]string{}
		}
		rules.Programs[p] = path
	}
	if err := rules.Validate(); err != nil {
		return nil, err
	}
	return rules, nil
}

// writeCommandRules resolves the rules and leaves them (or, with none,
// nothing) in the agent's folder. Called from prepareManaged, so a start
// that cannot resolve them fails before the agent runs.
//
// It returns the SHA-256 of the file ("" when there are no rules), which the
// caller passes to the supervisor in its environment (agentrun.RulesHashEnv).
func (a *App) writeCommandRules(ag *model.Agent, agentDir, workdir string, inDocker bool) (string, error) {
	st, err := a.Load()
	if err != nil {
		return "", err
	}
	cur, err := st.Agent(ag.ID)
	if err != nil {
		return "", err
	}
	rules, err := a.resolveCommandRules(st, cur, agentDir, workdir, inDocker)
	if err != nil {
		agentrun.ClearRules(agentDir)
		return "", err
	}
	if rules == nil {
		agentrun.ClearRules(agentDir)
		return "", nil
	}
	mode := os.FileMode(0o600)
	if inDocker {
		mode = 0o644
	}
	return agentrun.WriteRules(agentDir, rules, mode)
}
