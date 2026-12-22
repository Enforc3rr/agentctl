package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// finalInstructions is the task the new agent gets: what the model drafted
// (or the request itself), plus the answers to the model's extra questions.
func (p *planner) finalInstructions() string {
	in := p.finalInstructions0()
	if p.instrExact {
		return in
	}
	return truncate(taskForAgent(in, p.cfg.sched != nil, len(p.commandRefs()) > 0), model.MaxTask)
}

func (p *planner) finalInstructions0() string {
	in := p.instr
	if in == "" {
		in = "Your task: " + Redact(p.request, p.secrets)
	}
	if p.instrExact {
		return truncate(in, model.MaxTask)
	}
	// An answer counts as used only if its words are in the task text
	// itself (the model's claim is not trusted). The others go in as plain
	// sentences, without the questions (a question pasted into the task reads
	// as noise). Cutting the prose to fit never cuts an answer: it is checked
	// again after the cut.
	type ans struct{ text, sentence string }
	var all []ans
	for _, e := range p.extras {
		if v := p.answers[e.ID]; v != "" {
			lab := strings.TrimRight(p.answerLabel(e, v), ".")
			all = append(all, ans{lab, "The person who deployed you also said: " + lab + "."})
		}
	}
	covered := func(text, a string) bool { return p.instrFinal && containsAnswer(text, a) }
	base := in
	var tail string
	for i := 0; i < 4; i++ {
		var notes []string
		for _, x := range all {
			if !covered(base, x.text) {
				notes = append(notes, x.sentence)
			}
		}
		tail = ""
		if len(notes) > 0 {
			tail = "\n\n" + strings.Join(notes, " ")
		}
		room := model.MaxTask - len(tail) - 3 // truncate adds "..."
		if room < 0 {
			return truncate(strings.TrimSpace(tail), model.MaxTask)
		}
		cut := in
		if len(in) > model.MaxTask-len(tail) {
			cut = truncate(in, room)
		}
		if cut == base {
			break
		}
		base = cut
	}
	return base + tail
}

// containsAnswer is whether the answer's words are in text, ignoring case,
// spacing and punctuation.
func containsAnswer(text, answer string) bool {
	a := normWords(answer)
	return a != "" && strings.Contains(normWords(text), a)
}

func normWords(s string) string {
	var b strings.Builder
	space := true
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

// answerLabel is the label of the option an answer picked, else the answer.
func (p *planner) answerLabel(e extraQ, v string) string {
	for _, o := range e.Options {
		if o.Value == v && o.Label != "" {
			return o.Label
		}
	}
	return v
}

// finalizeTask asks the model once, as the questions end, for the final task
// text with the answers to its extra questions worked in. The result is
// checked like the first draft; without a usable one finalInstructions
// appends the answers instead.
func (p *planner) finalizeTask(ctx context.Context) {
	if p.finalDone || p.instrExact || len(p.extras) == 0 {
		return
	}
	any := false
	for _, e := range p.extras {
		any = any || p.answers[e.ID] != ""
	}
	if !any {
		return
	}
	p.finalDone, p.finalizing = true, true
	r, err := p.callModel(ctx, true)
	p.finalizing = false
	if err != nil {
		return
	}
	in := strings.TrimSpace(r.Agent.Instructions)
	if in == "" || cleanTask(in) != nil {
		return
	}
	p.instr, p.instrFinal = truncate(in, model.MaxTask), true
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
func (p *planner) review(s *roleSel) (errs, warns []string, deferred bool) {
	r := &DesignRole{Module: s.module, Name: s.name, Description: s.draft.Description, Spec: module.CopySpec(s.draft.Spec), why: map[string]string{}}
	p.design().review(r, true)
	return r.Errors, r.Warnings, r.Deferred
}

// buildPlan assembles the reviewed plan from the answers. It creates nothing.
func (p *planner) buildPlan(ctx context.Context) *Plan {
	pl := &Plan{}
	pend := p.usedCfg()
	p.design().overlay = nil
	p.design().deferCloud, p.design().connOf = map[string]bool{}, p.acctConn
	for mod, ch := range p.acct {
		if ch != nil && !ch.acc.Connected && ch.conn == "" {
			p.dsg.deferCloud[mod] = true
		}
	}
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
	warn := func(f string, args ...any) { pl.Warnings = appendOnce(pl.Warnings, fmt.Sprintf(f, args...)) }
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
	var cwarns []string
	pl.Commands, pl.Alerts, cwarns = p.agentCfgPlan(st, &pl.Agent)
	for _, w := range cwarns {
		warn("%s", w)
	}
	spec := specFor(l, pl.Agent)
	probe := spec
	probe.Normalize()
	if err := model.ValidateManaged(l.Kind, pl.Agent.Runtime, false, &probe); err != nil {
		fail("%v", err)
	} else if pl.Agent.Runtime == "docker" {
		// Docker, the image and the listener are set up by the plan's setup
		// steps, never reported as errors.
		if pl.Setup, err = p.dockerSetup(ctx, l.Kind, probe, st.Secrets); err != nil {
			fail("%v", err)
		}
		pl.SignIn = p.signinPlan(st, l)
	} else {
		if _, _, err := p.a.PreflightManaged(l.Kind, pl.Agent.Runtime, "", probe, st.Secrets); err != nil {
			fail("%v", err)
		}
		if p.noDocker {
			warn("Docker is not used for this agent, so it runs directly on this machine and can read what you can read.")
		}
	}

	seen := map[string]bool{}
	for _, mod := range p.modules {
		sel := p.roleSel[mod]
		mf := p.flow(mod)
		if sel == nil || mf == nil {
			continue
		}
		label := ModuleLabel(mod)
		if len(mf.m.Info().Config) > 0 && len(p.a.WS.ModuleConfig(mod)) == 0 && p.acct[mod] == nil {
			fail("%s is not set up yet and no account was found on this machine, so its roles cannot be created or given. Open the module store (ctrl+g) or Settings to set it up, or ask \"set up %s\"", label, mod)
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
			errs, warns, deferred := p.review(sel)
			pr := PlanRole{Name: sel.name, Module: mod, Description: sel.draft.Description, Spec: module.CopySpec(sel.draft.Spec),
				Summary: sel.draft.Summary, Warnings: warns, Errors: errs, Deferred: deferred}
			if deferred {
				pl.Notes = appendOnce(pl.Notes, fmt.Sprintf("%s: the new role is checked against the %s catalogue right after the account is connected. If that finds a problem, only the account is connected and nothing else is created.", label, label))
			}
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
	// the accounts come first: nothing is created before they are connected
	acctSteps, accts := p.accountSteps()
	pl.Accounts = accts
	for _, ac := range accts {
		if ac.Warning == "" {
			continue
		}
		for _, r := range pl.NewRoles {
			if r.Module == ac.Module {
				fail("%s %s cannot create the new role %s: %s", ac.Label, ac.Name, r.Name, ac.Warning)
				break
			}
		}
	}
	pl.Setup = append(acctSteps, pl.Setup...)
	pl.Steps = planSteps(pl, pend)
	for i := range pl.Setup {
		pl.Setup[i].Step = i
	}
	pl.CLI = planCLI(pl, l)
	return pl
}

func planSteps(pl *Plan, pend []pendingEntry) []string {
	var s []string
	// setup first: nothing in the workspace changes before it has worked
	for _, st := range pl.Setup { // the account steps are first in Setup
		s = append(s, st.Title)
	}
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
	a := pl.Agent
	if a.Access != "" {
		c = append(c, "--access", a.Access)
	}
	if s := a.Schedule; s != nil {
		if s.Every != "" {
			c = append(c, "--every", s.Every)
		} else {
			c = append(c, "--at", s.At)
			if len(s.Days) > 0 {
				c = append(c, "--days", strings.Join(s.Days, ","))
			}
		}
		if s.Session == model.SessionSame {
			c = append(c, "--session", s.Session)
		}
	}
	for _, r := range a.Commands {
		c = append(c, "--allow", r.String())
	}
	if t := pl.Agent.Instructions; t != "" {
		c = append(c, "--task", t) // the whole task, so the command makes the same agent
	}
	c = append(c, "--yes")
	// own alert rules are set after the agent exists, so the agent starts last
	late := a.Alerts != nil && !a.Alerts.Empty()
	if !a.Start || late {
		c = append(c, "--no-start")
	}
	lines = append(lines, strings.Join(quoteArgs(c), " "))
	if late {
		al := []string{"agentctl", "agent", "alerts", a.Name}
		for _, cl := range []string{model.LevelOK, model.LevelWarning, model.LevelAlert} {
			if rt := a.Alerts.Route(cl); rt != nil {
				var parts []string
				if rt.Chat {
					parts = append(parts, "chat")
				}
				parts = append(parts, rt.Webhooks...)
				if len(parts) == 0 {
					parts = []string{"none"}
				}
				al = append(al, "--"+cl, strings.Join(parts, ","))
			}
		}
		lines = append(lines, strings.Join(quoteArgs(al), " "))
		if a.Start {
			lines = append(lines, strings.Join(quoteArgs([]string{"agentctl", "agent", "start", a.Name}), " "))
		}
	}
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
	if field == "no_chat" {
		if value != "true" && value != "false" {
			return nil, errors.New(`no_chat is "true" or "false"`)
		}
		p.noChat = value == "true"
		return p.show(), nil
	}
	if field == "accept_listener" {
		if value != "true" && value != "false" {
			return nil, errors.New(`accept_listener is "true" or "false"`)
		}
		p.listenerOK = value == "true"
		return p.show(), nil
	}
	p.accepted = false // any change to the plan must be accepted again
	p.setupSeen = map[string]bool{}
	p.listenerOK = false // the yes was for the plan as it was
	switch field {
	case "signin":
		if p.agent.Runtime != "docker" || p.agent.Kind != model.KindClaudeCode {
			return nil, errors.New("only a Claude Code agent in Docker has a choice of sign-in")
		}
		if value != SignInSubscription && value != SignInAPIKey {
			return nil, errors.New(`the sign-in is "subscription" or "apikey"`)
		}
		st, err := p.a.Load()
		if err != nil {
			return nil, err
		}
		tok := st.Secrets[model.ClaudeTokenSecret] != ""
		key := st.Secrets[model.ProviderSecret(model.ProviderAnthropic)] != ""
		if (value == SignInSubscription && !tok) || (value == SignInAPIKey && !key) {
			return nil, &SignInNeeded{Method: value, Provider: model.ProviderAnthropic}
		}
		if err := p.a.SetClaudeSignIn(value); err != nil {
			return nil, err
		}
	case "no_docker":
		// The user chose to run on this machine because Docker cannot be set
		// up: the review says what that means and its warning is accepted again.
		if value != "true" {
			return nil, errors.New(`no_docker is "true"`)
		}
		p.agent.Runtime, p.noDocker = "local", true
	case "alerts":
		if value == "" {
			return nil, errors.New(`say where alerts go, for example "alert me on slack"`)
		}
		p.follow = append(p.follow, value)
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
		p.agent.Runtime, p.noDocker = value, false
	case "model":
		if value != "" && !validModelName(value) {
			return nil, fmt.Errorf("%q is not a valid model name", Printable(truncate(value, 40)))
		}
		p.agent.Model = value
	case "schedule":
		if err := p.editSchedule(value); err != nil {
			return nil, err
		}
	case "session":
		if err := p.editSession(value); err != nil {
			return nil, err
		}
	case "commands":
		if err := p.editCommands(value); err != nil {
			return nil, err
		}
	case "start":
		switch value {
		case "true", "false":
			p.agent.Start, p.cfg.startSet = value == "true", true
		default:
			return nil, errors.New(`start is "true" or "false"`)
		}
	default:
		return nil, fmt.Errorf("cannot edit %q (name, instructions, kind, runtime, model, schedule, session, commands, start, accept_warnings, accept_listener, no_docker)", Printable(truncate(field, 30)))
	}
	ctx := p.a.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	p.plan = p.buildPlan(ctx)
	return p.show(), nil
}

func appendOnce(l []string, s string) []string {
	for _, x := range l {
		if x == s {
			return l
		}
	}
	return append(l, s)
}
