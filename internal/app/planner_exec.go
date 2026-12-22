package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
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
	prev := p.plan
	// turned off since the plan was built: nothing new is made in it
	mods := map[string]bool{}
	for _, r := range prev.NewRoles {
		mods[r.Module] = true
	}
	for _, ac := range prev.Accounts {
		mods[ac.Module] = true
	}
	for mod := range mods {
		if err := p.a.RequireModuleOn(mod); err != nil {
			p.mu.Unlock()
			return nil, err
		}
	}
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
	for _, s := range pl.Setup {
		if s.ID == SetupDocker {
			res.dockerStep = s.Title
		}
	}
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
		res.Partial = append([]string(nil), p.partial...)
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
	var acctSetup, otherSetup []SetupStep
	for _, s := range pl.Setup {
		if isAccountStep(s.ID) {
			acctSetup = append(acctSetup, s)
		} else {
			otherSetup = append(otherSetup, s)
		}
	}
	spec0 := model.ManagedSpec{Model: pl.Agent.Model, Task: pl.Agent.Instructions}
	if l.API() {
		spec0.Provider = l.Provider
	}
	// accounts first (a found account is connected: ctrl+s was the consent),
	// then what agentctl sets up itself (Docker, the image, the listener):
	// if it fails, the workspace config has not been touched
	if len(acctSetup) > 0 {
		sub := *pl
		sub.Setup = acctSetup
		if r, err, cont := p.runSetupSteps(ctx, &sub, l.Kind, p.specCommands(spec0), progress, res, step, ok, failed); !cont {
			if msg := p.acctChanged; msg != "" && r != nil {
				p.mu.Lock()
				p.acctChanged, p.accepted, p.setupSeen = "", false, map[string]bool{}
				p.plan = p.buildPlan(ctx)
				rv := p.show()
				p.mu.Unlock()
				res.Failed, res.Err, res.Issue = "", nil, nil
				res.Review, res.Notice = rv, msg
				return res, nil
			}
			return r, err
		}
		n += len(acctSetup)
		// the checks that needed the account run now, before anything else
		if rv, msg := p.recheckDeferred(ctx, pl); rv != nil {
			res.Review, res.Notice = rv, msg
			return res, nil
		}
	}
	if len(otherSetup) > 0 {
		sub := *pl
		sub.Setup = otherSetup
		if r, err, cont := p.runSetupSteps(ctx, &sub, l.Kind, p.specCommands(spec0), progress, res, step, ok, failed); !cont {
			return r, err
		}
		n += len(otherSetup)
	}
	for _, e := range pend {
		text := steps[n]
		idx := n
		n++
		key := cfgKey(e)
		if p.isDone("cfg:"+e.mod+":"+e.value, key) {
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
		p.markDone("cfg:"+e.mod+":"+e.value, key)
		report(idx, text, StepDone, start)
		if err := ok(text); err != nil {
			return failed(text, err)
		}
	}
	for _, r := range pl.NewRoles {
		text := steps[n]
		idx := n
		n++
		if p.isDone("role:"+r.Name, roleKey(r)) {
			report(idx, text, StepDone, time.Now())
			continue
		}
		if err := step(text); err != nil {
			return failed(text, err)
		}
		start := time.Now()
		report(idx, text, StepRunning, start)
		spec := module.CopySpec(r.Spec)
		if f := p.a.ConnectionField(r.Module); f != "" && module.Str(spec, f) == "" && p.acctConn(r.Module) != "" {
			spec[f] = p.acctConn(r.Module) // the roles are made in the account the review named
		}
		if _, err := p.a.CreateRole(r.Name, r.Module, r.Description, spec); err != nil {
			report(idx, text, StepFailed, start)
			return failed(text, err)
		}
		p.markDone("role:"+r.Name, roleKey(r))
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

// isDone is whether a step finished for exactly this purpose. A step whose
// purpose changed (another agent kind, another image, another role spec) is
// not done: it runs again.
func (p *planner) isDone(id, key string) bool {
	v, ok := p.setupDone[id]
	return ok && v == key
}

func (p *planner) markDone(id, key string) { p.setupDone[id] = key }

func cfgKey(e pendingEntry) string {
	b, _ := json.Marshal(e.entry)
	return hashKey(e.mod + "|" + string(b))
}

func roleKey(r PlanRole) string {
	b, _ := json.Marshal([]any{r.Module, r.Description, r.Spec})
	return hashKey(string(b))
}

func hashKey(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}
