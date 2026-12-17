package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// finalInstructions is the task the new agent gets: what the model drafted
// (or the request itself), plus the answers to the model's extra questions.
func (p *planner) finalInstructions() string {
	in := p.instr
	if in == "" {
		in = "Your task: " + Redact(p.request, p.secrets)
	}
	if p.instrExact {
		return truncate(in, model.MaxTask)
	}
	var notes []string
	for _, e := range p.extras {
		if v := p.answers[e.ID]; v != "" {
			notes = append(notes, fmt.Sprintf("- %s %s", e.Prompt, v))
		}
	}
	if len(notes) > 0 {
		in += "\n\nNotes from the person who deployed you:\n" + strings.Join(notes, "\n")
	}
	return truncate(in, model.MaxTask)
}

func (p *planner) design() *Design {
	if p.dsg == nil {
		p.dsg = &Design{app: p.a, cat: map[string]catEntry{}}
	}
	p.dsg.ReadOnly = DetectReadOnly(p.request + " " + strings.Join(p.follow, " "))
	return p.dsg
}

// review runs the role designer's checks on a role the plan would create:
// errors block Execute, warnings are shown and accepted with the review card.
func (p *planner) review(s *roleSel) (errs, warns []string) {
	r := &DesignRole{Module: s.module, Name: s.name, Description: s.draft.Description, Spec: module.CopySpec(s.draft.Spec), why: map[string]string{}}
	p.design().review(r, true)
	return r.Errors, r.Warnings
}

// buildPlan assembles the reviewed plan from the answers. It creates nothing.
func (p *planner) buildPlan(ctx context.Context) *Plan {
	pl := &Plan{}
	pend := p.usedCfg()
	p.design().overlay = nil
	if len(pend) > 0 {
		p.dsg.overlay = func(name string, cfg map[string]any) map[string]any {
			out := map[string]any{}
			for k, v := range cfg {
				out[k] = v
			}
			for _, e := range pend {
				if e.mod == name {
					l, _ := out[e.entry.Key].([]any)
					out[e.entry.Key] = append(append([]any(nil), l...), e.entry.Entry)
				}
			}
			return out
		}
	}
	fail := func(f string, args ...any) { pl.Errors = append(pl.Errors, Redact(fmt.Sprintf(f, args...), p.secrets)) }
	warn := func(f string, args ...any) { pl.Warnings = append(pl.Warnings, fmt.Sprintf(f, args...)) }
	st, err := p.a.Load()
	if err != nil {
		fail("%v", err)
		return pl
	}
	l, ok := launchAgentByID(p.agent.Kind)
	if !ok {
		fail("no agent kind chosen")
		return pl
	}
	if p.agent.Name == "" {
		p.agent.Name, p.nameAuto = SuggestAgentName(st, l.NameBase), true
	}
	pl.Agent = PlanAgent{Name: p.agent.Name, Kind: p.agent.Kind, Runtime: p.agent.Runtime, Model: p.agent.Model,
		Instructions: p.finalInstructions(), Start: p.agent.Start}
	if err := model.ValidName(pl.Agent.Name); err != nil {
		fail("%v", err)
	} else if _, err := st.Agent(pl.Agent.Name); err == nil {
		fail("an agent named %q already exists: pick another name", pl.Agent.Name)
	}
	spec := model.ManagedSpec{Model: pl.Agent.Model, Task: pl.Agent.Instructions}
	if l.API() {
		spec.Provider = l.Provider
	}
	probe := spec
	probe.Normalize()
	if err := model.ValidateManaged(l.Kind, pl.Agent.Runtime, false, &probe); err != nil {
		fail("%v", err)
	} else if _, _, err := p.a.PreflightManaged(l.Kind, pl.Agent.Runtime, "", probe, st.Secrets); err != nil {
		fail("%v", err)
	}

	seen := map[string]bool{}
	for _, mod := range p.modules {
		sel := p.roleSel[mod]
		mf := p.flow(mod)
		if sel == nil || mf == nil {
			continue
		}
		label := ModuleLabel(mod)
		if len(mf.m.Info().Config) > 0 && len(p.a.WS.ModuleConfig(mod)) == 0 {
			fail("%s is not set up yet, so its roles cannot be created or given. Set it up first (Settings, or ask \"set up %s\")", label, mod)
			continue
		}
		for _, q := range mf.flow.Questions {
			for _, o := range q.Options {
				if o.Warning != "" && contains(splitList(p.answers[mod+"."+q.ID]), o.Value) {
					warn("%s: %s", label, o.Warning)
				}
			}
		}
		if sel.warning != "" {
			warn("%s: %s", label, sel.warning)
		}
		switch sel.kind {
		case "none":
			fail("%s: no role could be offered (%s)", label, sel.err)
		case "existing":
			if r, err := st.Role(sel.name); err != nil || r.Module != mod {
				fail("the role %q no longer exists", sel.name)
				continue
			}
			if !seen[sel.name] {
				seen[sel.name] = true
				pl.Grants = append(pl.Grants, sel.name)
			}
		case "new":
			if _, err := st.Role(sel.name); err == nil {
				fail("a role named %q already exists: go back and pick it, or rename the new one", sel.name)
				continue
			}
			errs, warns := p.review(sel)
			pr := PlanRole{Name: sel.name, Module: mod, Description: sel.draft.Description, Spec: module.CopySpec(sel.draft.Spec),
				Summary: sel.draft.Summary, Warnings: warns, Errors: errs}
			pl.NewRoles = append(pl.NewRoles, pr)
			for _, e := range errs {
				fail("role %s: %s", sel.name, e)
			}
			for _, w := range warns {
				warn("role %s: %s", sel.name, w)
			}
			if !seen[sel.name] {
				seen[sel.name] = true
				pl.Grants = append(pl.Grants, sel.name)
			}
		}
	}
	pl.Steps = planSteps(pl, pend)
	pl.CLI = planCLI(pl, l)
	return pl
}

func planSteps(pl *Plan, pend []pendingEntry) []string {
	var s []string
	for _, e := range pend {
		s = append(s, cfgStep(e))
	}
	for _, r := range pl.NewRoles {
		s = append(s, fmt.Sprintf("Create the %s role %s", r.Module, r.Name))
	}
	s = append(s, fmt.Sprintf("Create agent %s", pl.Agent.Name))
	for _, g := range pl.Grants {
		s = append(s, fmt.Sprintf("Give %s the role %s", pl.Agent.Name, g))
	}
	if pl.Agent.Start {
		s = append(s, "Start "+pl.Agent.Name)
	}
	return s
}

func planCLI(pl *Plan, l LaunchAgent) string {
	var lines []string
	for _, r := range pl.NewRoles {
		c := []string{"agentctl", "role", "create", r.Name, "-m", r.Module}
		if r.Description != "" {
			c = append(c, "--description", r.Description)
		}
		for _, k := range sortedKeys(r.Spec) {
			b, _ := json.Marshal(r.Spec[k])
			c = append(c, "--set", k+"="+string(b))
		}
		lines = append(lines, strings.Join(quoteArgs(c), " "))
	}
	c := []string{"agentctl", "launch", pl.Agent.Name, "--kind", l.Kind}
	if l.API() {
		c = append(c, "--provider", l.Provider)
	}
	if pl.Agent.Model != "" {
		c = append(c, "--model", pl.Agent.Model)
	}
	c = append(c, "--runtime", pl.Agent.Runtime)
	for _, g := range pl.Grants {
		c = append(c, "--role", g)
	}
	if t := pl.Agent.Instructions; t != "" && len(t) <= 160 && !strings.ContainsAny(t, "\n\r") {
		c = append(c, "--task", t)
	} else if t != "" {
		c = append(c, "--task", "<the instructions shown above>")
	}
	c = append(c, "--yes")
	if !pl.Agent.Start {
		c = append(c, "--no-start")
	}
	lines = append(lines, strings.Join(quoteArgs(c), " "))
	return strings.Join(lines, "\n")
}

// Edit changes one field of the plan under review and checks the plan again.
func (p *planner) Edit(field, value string) (*Plan, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.busy(); err != nil {
		return nil, err
	}
	if p.plan == nil {
		return nil, errors.New("there is no plan to edit yet")
	}
	value = strings.TrimSpace(value)
	if field == "accept_warnings" {
		switch value {
		case "true", "false":
			p.accepted = value == "true"
		default:
			return nil, errors.New(`accept_warnings is "true" or "false"`)
		}
		return p.show(), nil
	}
	p.accepted = false // any change to the plan must be accepted again
	switch field {
	case "name":
		if err := model.ValidName(value); err != nil {
			return nil, err
		}
		p.agent.Name, p.nameAuto = value, false
	case "instructions":
		if len(value) > model.MaxTask {
			return nil, fmt.Errorf("the instructions are too long (max %d KiB)", model.MaxTask>>10)
		}
		if err := cleanTask(value); err != nil {
			return nil, err
		}
		p.instr, p.instrExact = value, true
	case "kind":
		if _, ok := launchAgentByID(value); !ok {
			return nil, fmt.Errorf("unknown agent kind %q", Printable(truncate(value, 30)))
		}
		p.setKind(value)
		if p.nameAuto {
			p.agent.Name = ""
		}
	case "runtime":
		if value != "local" && value != "docker" {
			return nil, errors.New("runtime is local or docker")
		}
		p.agent.Runtime = value
	case "model":
		if value != "" && !validModelName(value) {
			return nil, fmt.Errorf("%q is not a valid model name", Printable(truncate(value, 40)))
		}
		p.agent.Model = value
	case "start":
		switch value {
		case "true", "false":
			p.agent.Start = value == "true"
		default:
			return nil, errors.New(`start is "true" or "false"`)
		}
	default:
		return nil, fmt.Errorf("cannot edit %q (name, instructions, kind, runtime, model, start, accept_warnings)", Printable(truncate(field, 30)))
	}
	ctx := p.a.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	p.plan = p.buildPlan(ctx)
	return p.show(), nil
}
