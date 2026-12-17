package app

import (
	"context"
	"errors"
	"fmt"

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
func (p *planner) Execute(ctx context.Context, progress func(step string)) (*PlanResult, error) {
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
		progress = func(string) {}
	}
	res := &PlanResult{Agent: pl.Agent.Name}
	l, _ := launchAgentByID(pl.Agent.Kind)
	step := func(text string) error {
		progress(text)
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
	n := 0
	for _, e := range pend {
		text := steps[n]
		n++
		if err := step(text); err != nil {
			return failed(text, err)
		}
		if err := p.a.AddConfigEntry(e.mod, e.entry); err != nil {
			return failed(text, err)
		}
		if err := ok(text); err != nil {
			return failed(text, err)
		}
	}
	for _, r := range pl.NewRoles {
		text := steps[n]
		n++
		if err := step(text); err != nil {
			return failed(text, err)
		}
		if _, err := p.a.CreateRole(r.Name, r.Module, r.Description, r.Spec); err != nil {
			return failed(text, err)
		}
		if err := ok(text); err != nil {
			return failed(text, err)
		}
	}

	// the agent and its grants: Launch checks everything before it creates
	// anything, then creates the agent and binds each role
	createText := steps[n]
	n++
	if err := step(createText); err != nil {
		return failed(createText, err)
	}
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
		return failed(createText, err)
	}
	if err := ok(createText); err != nil {
		return failed(createText, err)
	}
	for _, g := range pl.Grants {
		text := steps[n]
		n++
		if bound[g] {
			if err := step(text); err != nil {
				return failed(text, err)
			}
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
		if _, err := p.a.StartAgent(pl.Agent.Name); err != nil {
			return failed(text, err)
		}
		if err := ok(text); err != nil {
			return failed(text, err)
		}
	}
	_ = p.audit(pl.Agent.Name, fmt.Sprintf("done steps=%d", len(res.Created)))
	return res, nil
}
