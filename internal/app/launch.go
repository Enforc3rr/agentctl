package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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
	Spec       model.ManagedSpec
	// ConfirmBind is called with the plan of each role before it is applied;
	// return false (or an error) to stop. Nil applies without asking.
	ConfirmBind func(role string, plan []module.Change) (bool, error)
	// Progress receives one line per step ("Created agent ...").
	Progress func(string)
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
	probe := spec
	probe.Normalize()
	if err := model.ValidateManaged(o.Kind, o.Runtime, false, &probe); err != nil {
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
	ag, err := a.CreateAgent(CreateAgentOpts{Name: o.Name, Kind: o.Kind, Runtime: model.Runtime{Type: o.Runtime, Image: o.Image, Workdir: workdir}, Managed: &spec})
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
	started, err := a.StartAgent(o.Name)
	if err != nil {
		return nil, stuck("starting", err, "fix that, then `agentctl agent start "+o.Name+"`")
	}
	return started, nil
}

// LaunchBindNext is the hint after a failed bind: the commands to finish by hand.
func LaunchBindNext(agent string, roles []string) string {
	var b []string
	for _, r := range roles {
		b = append(b, "`agentctl bind "+agent+" "+r+"`")
	}
	return strings.Join(b, ", ") + ", then `agentctl agent start " + agent + "`"
}
