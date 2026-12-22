package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// audit writes one plan.execute entry. It never holds the prompt or the
// instructions, only a hash of the request.
func (p *planner) audit(target, detail string) error {
	return p.a.WS.Update(func(st *model.State) error {
		st.Log(p.a.Actor(), "plan.execute", target, detail+" prompt=sha256:"+p.promptHash())
		return nil
	})
}

// Execute creates what the reviewed plan lists, in order, through the same
// code as `agentctl role create`, `launch` and `bind`. It stops at the first
// failure and says what was already created.
func (p *planner) Execute(ctx context.Context, progress func(PlanProgress)) (*PlanResult, error) {
	p.mu.Lock()
	if err := p.busy(); err != nil {
		p.mu.Unlock()
		return nil, err
	}
	if p.plan == nil {
		p.mu.Unlock()
		return nil, errors.New("there is no plan to create yet")
	}
	// Execute runs exactly the plan the caller last saw: it is built again
	// (names, roles and the designer's review may have changed) and refused if
	// it differs from what was shown.
	shown := p.shownFP
	pl := p.buildPlan(ctx)
	p.plan = pl
	if shown == "" || p.planFP(pl) != shown {
		p.mu.Unlock()
		return nil, errors.New("the plan changed; review it again")
	}
	if len(pl.Warnings) > 0 && !p.accepted {
		p.mu.Unlock()
		return nil, fmt.Errorf("the plan has %d warning(s) that must be accepted first (Edit accept_warnings true): %s", len(pl.Warnings), pl.Warnings[0])
	}
	if len(pl.Errors) > 0 {
		p.mu.Unlock()
		return nil, fmt.Errorf("the plan has %d problem(s) and cannot be created: %s", len(pl.Errors), pl.Errors[0])
	}
	p.running = true
	p.mu.Unlock()
	defer func() { p.mu.Lock(); p.running = false; p.mu.Unlock() }()

	if progress == nil {
		progress = func(PlanProgress) {}
	}
	res := &PlanResult{Agent: pl.Agent.Name}
	l, _ := launchAgentByID(pl.Agent.Kind)
	step := func(text string) error {
		if err := p.audit(pl.Agent.Name, "step="+text); err != nil {
			return fmt.Errorf("cannot write the audit log, step not run: %w", err)
		}
		return nil
	}
	ok := func(text string) error {
		res.Created = append(res.Created, text)
		if err := p.audit(pl.Agent.Name, "ok step="+text); err != nil {
			return fmt.Errorf("cannot write the audit log, stopping: %w", err)
		}
		return nil
	}
	failed := func(text string, err error) (*PlanResult, error) {
		res.Failed, res.Err = text, errors.New(Redact(err.Error(), p.secrets))
		_ = p.audit(pl.Agent.Name, "failed step="+text)
		return res, nil
	}

	pend := p.usedCfg()
	steps := planSteps(pl, pend)
	// every step is reported: running, then done (or failed)
	report := func(i int, text string, st StepState, since time.Time) {
		progress(PlanProgress{Index: i, Step: text, State: st, Elapsed: time.Since(since)})
	}
	n := 0
	for _, e := range pend {
		text := steps[n]
		idx := n
		n++
		if p.setupDone["cfg:"+e.mod+":"+e.value] {
			report(idx, text, StepDone, time.Now())
			continue
		}
		if err := step(text); err != nil {
			return failed(text, err)
		}
		start := time.Now()
		report(idx, text, StepRunning, start)
		if err := p.a.AddConfigEntry(e.mod, e.entry); err != nil {
			report(idx, text, StepFailed, start)
			return failed(text, err)
		}
		p.setupDone["cfg:"+e.mod+":"+e.value] = true
		report(idx, text, StepDone, start)
		if err := ok(text); err != nil {
			return failed(text, err)
		}
	}
	// what agentctl sets up itself (Docker, the image, the listener)
	spec0 := model.ManagedSpec{Model: pl.Agent.Model, Task: pl.Agent.Instructions}
	if l.API() {
		spec0.Provider = l.Provider
	}
	if len(pl.Setup) > 0 {
		if r, err, cont := p.runSetupSteps(ctx, pl, l.Kind, p.specCommands(spec0), progress, res, step, ok, failed); !cont {
			return r, err
		}
		n += len(pl.Setup)
	}
	for _, r := range pl.NewRoles {
		text := steps[n]
		idx := n
		n++
		if p.setupDone["role:"+r.Name] {
			report(idx, text, StepDone, time.Now())
			continue
		}
		if err := step(text); err != nil {
			return failed(text, err)
		}
		start := time.Now()
		report(idx, text, StepRunning, start)
		if _, err := p.a.CreateRole(r.Name, r.Module, r.Description, r.Spec); err != nil {
			report(idx, text, StepFailed, start)
			return failed(text, err)
		}
		p.setupDone["role:"+r.Name] = true
		report(idx, text, StepDone, start)
		if err := ok(text); err != nil {
			return failed(text, err)
		}
	}

	// the agent and its grants: Launch checks everything before it creates
	// anything, then creates the agent and binds each role
	createText := steps[n]
	createIdx := n
	n++
	if err := step(createText); err != nil {
		return failed(createText, err)
	}
	createStart := time.Now()
	report(createIdx, createText, StepRunning, createStart)
	spec := model.ManagedSpec{Model: pl.Agent.Model, Task: pl.Agent.Instructions}
	if l.API() {
		spec.Provider = l.Provider
	}
	_, err := p.a.Launch(LaunchOpts{Name: pl.Agent.Name, Kind: l.Kind, Runtime: pl.Agent.Runtime, Roles: pl.Grants, Spec: spec, NoStart: true})
	st, _ := p.a.Load()
	bound := map[string]bool{}
	agentMade := false
	if st != nil {
		if ag, e := st.Agent(pl.Agent.Name); e == nil {
			agentMade = true
			for _, b := range st.BindingsForAgent(ag.ID) {
				for _, r := range st.Roles {
					if r.ID == b.RoleID {
						bound[r.Name] = true
					}
				}
			}
		}
	}
	if !agentMade {
		if err == nil {
			err = errors.New("the agent was not created")
		}
		report(createIdx, createText, StepFailed, createStart)
		return failed(createText, err)
	}
	report(createIdx, createText, StepDone, createStart)
	if err := ok(createText); err != nil {
		return failed(createText, err)
	}
	for _, g := range pl.Grants {
		text := steps[n]
		idx := n
		n++
		if bound[g] {
			if err := step(text); err != nil {
				return failed(text, err)
			}
			now := time.Now()
			report(idx, text, StepRunning, now)
			report(idx, text, StepDone, now)
			if err := ok(text); err != nil {
				return failed(text, err)
			}
			continue
		}
		if err == nil {
			err = fmt.Errorf("the role %s was not given", g)
		}
		return failed(text, err)
	}
	if pl.Agent.Start {
		text := steps[n]
		if err := step(text); err != nil {
			return failed(text, err)
		}
		start := time.Now()
		report(n, text, StepRunning, start)
		if _, err := p.a.StartAgent(pl.Agent.Name); err != nil {
			report(n, text, StepFailed, start)
			return failed(text, err)
		}
		report(n, text, StepDone, start)
		if err := ok(text); err != nil {
			return failed(text, err)
		}
	}
	_ = p.audit(pl.Agent.Name, fmt.Sprintf("done steps=%d", len(res.Created)))
	res.Notes = p.resultNotes
	return res, nil
}

// specCommands is the managed spec the setup steps work from. The planner
// gives no command sets yet (the panel fills them in a later plan), so it is
// the spec as it stands.
func (p *planner) specCommands(s model.ManagedSpec) model.ManagedSpec { return s }
