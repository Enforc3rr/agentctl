package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"regexp"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

type qkind int

const (
	qAgent qkind = iota
	qModule
	qRole
	qExtra
	qChange
	qDelegate
	qAccount
	qSchedule
	qCommands
)

// qdef is a question plus what the engine needs to read the answer.
type qdef struct {
	Q        PlanQuestion
	kind     qkind
	mod      string
	local    string
	required bool
	target   string                 // qChange: the value the model proposed
	fopts    map[string]FieldOption // options that came from FieldOptions
	cands    map[string]*roleSel    // role question: option value -> choice
	accts    map[string]Account     // account question: option value -> account
}

// modFlow is a module's flow as the engine uses it: the module's own, or the
// fallback built from its role spec fields.
type modFlow struct {
	mod       string
	m         module.Module
	flow      module.Flow
	flower    module.Flower // nil for the fallback
	fieldOpts bool          // the module can list options for OptionsField
	note      string
}

// maxDraftSpec is the largest role spec a module may propose, in JSON bytes.
const maxDraftSpec = 64 << 10

var flowIDRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// flow returns the flow of a module, built once.
func (p *planner) flow(mod string) *modFlow {
	if mf, ok := p.flows[mod]; ok {
		return mf
	}
	m, err := p.a.Module(mod)
	if err != nil || IsUntrusted(m) {
		p.flows[mod] = nil
		return nil
	}
	mf := &modFlow{mod: mod, m: m}
	if _, ok := module.AsFieldOptioner(m); ok {
		mf.fieldOpts = true
	}
	if fl, ok := module.AsFlower(m); ok {
		f, err := fl.Flow(p.a.Env(mod, nil))
		if err == nil {
			mf.flow, mf.flower = cleanFlow(mod, f), fl
		} else {
			mf.note = "its own questions are not available (" + Printable(truncate(Redact(err.Error(), p.secrets), 120)) + ")"
		}
	}
	if mf.flower == nil {
		mf.flow = fallbackFlow(m.Info())
	}
	p.flows[mod] = mf
	return mf
}

// cleanFlow drops what a module (a plugin may be hostile) declared badly and
// makes every text printable.
func cleanFlow(mod string, f module.Flow) module.Flow {
	var out module.Flow
	seen := map[string]bool{}
	for _, q := range f.Questions {
		if !flowIDRe.MatchString(q.ID) || seen[q.ID] || len(out.Questions) >= 12 {
			continue
		}
		seen[q.ID] = true
		switch q.Kind {
		case module.QuestionMulti, module.QuestionText:
		default:
			q.Kind = module.QuestionChoice
		}
		q.Prompt = Printable(truncate(q.Prompt, 200))
		if q.Prompt == "" {
			q.Prompt = q.ID + "?"
		}
		q.Hint, q.Default = Printable(truncate(q.Hint, 200)), Printable(truncate(q.Default, 200))
		var opts []module.FlowOption
		for _, o := range q.Options {
			if o.Value = strings.TrimSpace(o.Value); o.Value == "" || len(o.Value) > 80 || len(opts) >= 20 {
				continue
			}
			o.Value, o.Label = Printable(o.Value), Printable(truncate(o.Label, 80))
			o.Hint, o.Warning = Printable(truncate(o.Hint, 160)), Printable(truncate(o.Warning, 300))
			if module.ValidateWords(o.Words) != nil {
				o.Words = nil
			}
			opts = append(opts, o)
		}
		q.Options = opts
		out.Questions = append(out.Questions, q)
	}
	for _, id := range f.Presets {
		if pr, ok := PresetByID(id); ok && pr.Module == mod {
			out.Presets = append(out.Presets, id)
		}
	}
	return out
}

// fallbackFlow is the flow of a module that declares none: one text question
// per simple role spec field.
func fallbackFlow(in module.Info) module.Flow {
	var f module.Flow
	for _, fd := range in.RoleSpec {
		switch fd.Type {
		case "string", "[]string", "int", "bool":
		default:
			continue
		}
		if !flowIDRe.MatchString(fd.Name) || len(f.Questions) >= 8 {
			continue
		}
		prompt := strings.TrimSpace(fd.Description)
		if prompt == "" {
			prompt = fd.Name
		}
		hint := ""
		if fd.Example != "" {
			hint = "for example " + fd.Example
		}
		if !fd.Required {
			hint = strings.TrimSpace(hint + " (optional: leave empty to skip)")
		}
		f.Questions = append(f.Questions, module.FlowQuestion{ID: fd.Name, Prompt: Printable(truncate(prompt, 200)), Kind: module.QuestionText, Required: fd.Required, Hint: Printable(truncate(hint, 200))})
	}
	return f
}

// fallbackSpec builds a role spec from the answers to a fallback flow.
func fallbackSpec(in module.Info, a map[string]string) map[string]any {
	spec := map[string]any{}
	for _, fd := range in.RoleSpec {
		v := strings.TrimSpace(a[fd.Name])
		if v == "" {
			continue
		}
		switch fd.Type {
		case "string":
			spec[fd.Name] = v
		case "[]string":
			var l []any
			for _, x := range splitList(v) {
				l = append(l, x)
			}
			spec[fd.Name] = l
		case "int":
			spec[fd.Name] = module.Int(map[string]any{"v": v}, "v", 0)
		case "bool":
			spec[fd.Name] = module.Bool(map[string]any{"v": v}, "v")
		}
	}
	return spec
}

// active lists the questions of a module's flow that apply to the answers so far.
func (p *planner) active(mod string) []module.FlowQuestion {
	mf := p.flow(mod)
	if mf == nil {
		return nil
	}
	var out []module.FlowQuestion
	for _, q := range mf.flow.Questions {
		if q.DependsOn != "" {
			v := p.answers[mod+"."+q.DependsOn]
			if v == "" || (q.DependsValue != "" && !contains(splitList(v), q.DependsValue)) {
				continue
			}
		}
		out = append(out, q)
	}
	return out
}

// moduleAnswers is what the module's methods get: local ids, active questions only.
func (p *planner) moduleAnswers(mod string) map[string]string {
	out := map[string]string{}
	for _, q := range p.active(mod) {
		if v := p.answers[mod+"."+q.ID]; v != "" {
			out[q.ID] = v
		}
	}
	return out
}

// nextDef finds the first question that has no answer yet.
func (p *planner) nextDef(ctx context.Context) (*qdef, error) {
	if d := p.changeDef(ctx, ""); d != nil {
		return d, nil
	}
	if !p.kindSet {
		return p.agentKindQ(), nil
	}
	if !p.runtimeSet {
		if haveDocker() {
			return p.agentRuntimeQ(), nil
		}
		p.agent.Runtime, p.runtimeSet = "local", true
	}
	if d := p.signinQ(); d != nil {
		return d, nil
	}
	if !p.modulesSet {
		return p.agentModulesQ(), nil
	}
	for _, mod := range p.modules {
		mf := p.flow(mod)
		if mf == nil {
			continue
		}
		if d := p.accountDef(mod); d != nil {
			return d, nil
		}
		act := p.active(mod)
		field := p.a.ConnectionField(mod)
		for i, fq := range act {
			id := mod + "." + fq.ID
			if fq.FromAccount {
				if t := p.acctTarget(mod); t != "" {
					p.answers[id] = t
					delete(p.unverified, id)
					continue
				}
			}
			v, has := p.answers[id]
			if !has && field != "" && fq.ID == field {
				// the user named no connection: use the resolved one (an
				// answer the user gives always wins, see userGiven)
				if conn := p.a.Env(mod, nil).Connection; conn != "" {
					p.answers[id] = conn
					p.defNotes = append(p.defNotes, p.a.defaultNote(mod, field, conn))
					continue
				}
			}
			if has && !p.unverified[id] {
				continue
			}
			d := p.moduleQ(ctx, mf, fq, i+1, len(act)+1)
			if d == nil { // nothing to choose from and not required: skipped
				p.answers[id] = ""
				delete(p.unverified, id)
				continue
			}
			if has {
				delete(p.unverified, id)
				if val, ok := p.checkInferred(d, v); ok {
					p.answers[id] = val
					continue
				}
				delete(p.answers, id) // not one of the options: ask
			}
			return d, nil
		}
		if p.roleSel[mod] == nil {
			d, sel := p.roleQ(ctx, mf, len(act)+1)
			if d != nil && len(d.Q.Options) == 1 && p.cfg.wordsSettled[mod] {
				// the request's words settled the questions and one role fits: no choice to ask, the review shows it
				sel = d.cands[d.Q.Options[0].Value]
				d = nil
			}
			if d != nil {
				return d, nil
			}
			p.roleSel[mod] = sel
		}
	}
	if d := p.schedDef(); d != nil {
		return d, nil
	}
	for _, mod := range p.modules {
		if d := p.cmdDef(mod); d != nil {
			return d, nil
		}
	}
	for _, e := range p.extras {
		if _, ok := p.answers[e.ID]; !ok {
			return p.extraDef(e), nil
		}
	}
	return nil, nil
}

// lookup builds the question with this id, whether or not it is answered.
func (p *planner) lookup(ctx context.Context, id string) (*qdef, error) {
	if strings.HasSuffix(id, ".change") {
		if d := p.changeDef(ctx, strings.TrimSuffix(id, ".change")); d != nil {
			return d, nil
		}
	}
	switch id {
	case "agent.kind":
		return p.agentKindQ(), nil
	case "agent.runtime":
		return p.agentRuntimeQ(), nil
	case "agent.modules":
		return p.agentModulesQ(), nil
	case "agent.signin":
		if d := p.signinQ(); d != nil {
			return d, nil
		}
	case "agent.schedule":
		p.cfg.schedWhy = "asked again"
		return p.schedDef(), nil
	}
	for _, mod := range p.modules {
		if id == mod+".commands" {
			delete(p.cfg.cmd, mod)
			if d := p.cmdDef(mod); d != nil {
				return d, nil
			}
		}
	}
	for _, e := range p.extras {
		if e.ID == id {
			return p.extraDef(e), nil
		}
	}
	for _, mod := range p.modules {
		if id == mod+".account" || id == mod+".account.confirm" || id == mod+".account.ask" {
			if ch := p.acct[mod]; id == mod+".account.ask" && ch != nil && ch.acc.Ask != nil {
				return p.askAccountQ(mod, ch.acc), nil
			}
			if all, _ := p.a.Accounts(mod); len(all) > 0 && id == mod+".account" {
				return p.whichAccountQ(mod, all, ""), nil
			}
		}
		mf := p.flow(mod)
		if mf == nil {
			continue
		}
		act := p.active(mod)
		if id == mod+".role" {
			if d, _ := p.roleQ(ctx, mf, len(act)+1); d != nil {
				return d, nil
			}
		}
		for i, fq := range act {
			if id == mod+"."+fq.ID {
				if d := p.moduleQ(ctx, mf, fq, i+1, len(act)+1); d != nil {
					return d, nil
				}
			}
		}
	}
	return nil, fmt.Errorf("there is no question %q to answer right now", Printable(truncate(id, 40)))
}

func (p *planner) agentKindQ() *qdef {
	q := PlanQuestion{ID: "agent.kind", Prompt: "Which agent should run this?", Kind: module.QuestionChoice, Default: "claude-code",
		Hint: "Claude Code and Codex use their own login; the API agents use a stored key"}
	for _, l := range LaunchAgents() {
		q.Options = append(q.Options, PlanOption{Value: l.NameBase, Label: l.Label, Hint: l.Hint})
	}
	return &qdef{Q: q, kind: qAgent, local: "kind", required: true}
}

func (p *planner) agentRuntimeQ() *qdef {
	q := PlanQuestion{ID: "agent.runtime", Prompt: "Where should it run?", Kind: module.QuestionChoice, Default: "local",
		Options: []PlanOption{{Value: "local", Label: "On this machine", Hint: "local"}, {Value: "docker", Label: "In a container", Hint: "docker, isolated"}}}
	return &qdef{Q: q, kind: qAgent, local: "runtime", required: true}
}

func (p *planner) agentModulesQ() *qdef {
	q := PlanQuestion{ID: "agent.modules", Prompt: "What should it get access to?", Kind: module.QuestionMulti, Default: "none",
		Hint: "pick the services it needs; none deploys it without cloud access"}
	for _, m := range p.a.Modules() {
		if IsUntrusted(m) || !p.a.ModuleEnabled(m.Info().Name) {
			continue
		}
		in := m.Info()
		q.Options = append(q.Options, PlanOption{Value: in.Name, Label: ModuleLabel(in.Name), Hint: Printable(truncate(in.Description, 80))})
	}
	q.Options = append(q.Options, PlanOption{Value: "none", Label: "No cloud access"})
	return &qdef{Q: q, kind: qAgent, local: "modules", required: true}
}

func (p *planner) extraDef(e extraQ) *qdef {
	q := PlanQuestion{ID: e.ID, Prompt: e.Prompt, Kind: e.Kind, Options: e.Options, Extra: true}
	return &qdef{Q: q, kind: qExtra, local: e.ID}
}

// moduleQ builds one question of a module's flow, or nil when it has nothing
// to choose from and is not required.
func (p *planner) moduleQ(ctx context.Context, mf *modFlow, fq module.FlowQuestion, step, steps int) *qdef {
	q := PlanQuestion{ID: mf.mod + "." + fq.ID, Module: mf.mod, Step: step, Steps: steps, Prompt: fq.Prompt, Kind: fq.Kind,
		AllowOther: fq.AllowOther, Hint: fq.Hint}
	d := &qdef{kind: qModule, mod: mf.mod, local: fq.ID, required: fq.Required, fopts: map[string]FieldOption{}}
	for _, o := range fq.Options {
		l := o.Label
		if l == "" {
			l = o.Value
		}
		q.Options = append(q.Options, PlanOption{Value: o.Value, Label: l, Hint: o.Hint, Warning: o.Warning})
	}
	nStatic := len(q.Options)
	if fq.OptionsField != "" && mf.fieldOpts {
		fos, err := p.a.FieldOptions(ctx, mf.mod, fq.OptionsField)
		for _, fo := range fos {
			if fo.Value == "" {
				continue
			}
			po := PlanOption{Value: Printable(fo.Value), Label: Printable(fo.Label), Hint: Printable(fo.Hint), Warning: Printable(fo.Confirm)}
			if po.Label == "" {
				po.Label = po.Value
			}
			if fo.Needs != nil {
				po.Hint = strings.TrimSpace(po.Hint + " · added to settings when picked")
			}
			q.Options = append(q.Options, po)
			d.fopts[po.Value] = fo
		}
		if err != nil {
			q.Hint = strings.TrimSpace(q.Hint + " (could not list them: " + Printable(truncate(Redact(err.Error(), p.secrets), 120)) + ")")
		}
	}
	if q.Kind != module.QuestionText && len(q.Options) == 0 {
		if !fq.Required {
			return nil
		}
		q.Kind = module.QuestionText
	}
	for _, o := range q.Options {
		if o.Value == fq.Default {
			q.Default = fq.Default
		}
	}
	if q.Kind == module.QuestionText {
		q.Default = fq.Default
	}
	p.orderByWords(&q, fq, nStatic)
	d.Q = q
	return d
}

// checkInferred accepts an answer the model proposed only if it is one of the
// listed options (or any text for a text question). Options that need the
// user's consent are never accepted this way.
func (p *planner) checkInferred(d *qdef, v string) (string, bool) {
	q := d.Q
	if q.Kind == module.QuestionText {
		return v, true
	}
	var out []string
	for _, part := range splitList(v) {
		o, ok := matchOption(q.Options, part)
		if !ok {
			return "", false
		}
		if fo, has := d.fopts[o]; has && (fo.Unresolved || fo.Needs != nil || fo.Confirm != "") {
			return "", false
		}
		out = append(out, o)
	}
	if q.Kind == module.QuestionChoice && len(out) != 1 {
		return "", false
	}
	return strings.Join(out, ","), len(out) > 0
}

// roleQ builds the role question of a module: roles that fit, then a new
// role, then presets. When no role can be offered it returns the reason as a
// selection of kind none.
func (p *planner) roleQ(ctx context.Context, mf *modFlow, steps int) (*qdef, *roleSel) {
	mod := mf.mod
	st, err := p.a.Load()
	if err != nil {
		return nil, &roleSel{kind: "none", module: mod, err: err.Error()}
	}
	env := p.a.Env(mod, st)
	if c := p.acctConn(mod); c != "" {
		env.Connection = c
	}
	answers := p.moduleAnswers(mod)
	var roles []*model.Role
	for _, r := range st.Roles {
		if r.Module == mod {
			roles = append(roles, r)
		}
	}
	d := &qdef{kind: qRole, mod: mod, local: "role", required: true, cands: map[string]*roleSel{}}
	q := PlanQuestion{ID: mod + ".role", Module: mod, Step: steps, Steps: steps, Kind: module.QuestionChoice,
		Prompt: "Which " + ModuleLabel(mod) + " role should it use?", Hint: "nothing is created until you confirm the review"}
	add := func(o PlanOption, sel *roleSel) {
		q.Options = append(q.Options, o)
		d.cands[o.Value] = sel
	}
	byName := map[string]bool{}
	var matches []module.RoleMatch
	if mf.flower != nil {
		matches, _ = mf.flower.MatchRoles(env, answers, roles)
	} else {
		matches = genericMatch(mf.m.Info(), answers, roles)
	}
	for _, m := range matches {
		if r, err := st.Role(m.Role); err == nil && r.Module == mod && !byName[r.Name] {
			byName[r.Name] = true
			add(PlanOption{Value: "role:" + r.Name, Label: "Use " + Printable(r.Name), Hint: "existing" + reasonText(Printable(truncate(m.Reason, 100)))},
				&roleSel{kind: "existing", name: r.Name, module: mod})
		}
	}
	var draft *module.RoleDraft
	var derr error
	if mf.flower != nil {
		draft, derr = mf.flower.BuildRole(env, answers)
	} else {
		in := mf.m.Info()
		spec := fallbackSpec(in, answers)
		if len(spec) == 0 {
			derr = fmt.Errorf("no answers to build a role from")
		} else {
			draft = &module.RoleDraft{Name: module.RoleName(mod, "role"), Spec: spec, Description: "created from the AI panel", Summary: ModuleLabel(mod) + " · " + specText(spec)}
		}
	}
	if derr == nil && draft != nil {
		if draft.Spec == nil {
			draft.Spec = map[string]any{}
		}
		if b, _ := json.Marshal(draft.Spec); len(b) > maxDraftSpec {
			derr, draft = fmt.Errorf("the module proposed a role spec of %d bytes (limit %d)", len(b), maxDraftSpec), nil
		}
	}
	if derr == nil && draft != nil {
		if _, plugin := mf.m.(*module.External); plugin {
			// a plugin's own words are labelled; the engine describes the spec
			own := ModuleLabel(mod) + " · " + truncate(specText(draft.Spec), 120)
			norm := func(x string) string { return strings.ToLower(strings.Join(strings.Fields(x), "")) }
			if sm := strings.TrimSpace(draft.Summary); sm != "" && norm(sm) != norm(own) {
				own += fmt.Sprintf(" · %q (as described by the plugin)", truncate(sm, 100))
			}
			draft.Summary = own
		}
		draft.Name = p.uniqueRoleName(st, mod, cleanDraftName(draft.Name, mod))
		draft.Description, draft.Summary = Printable(truncate(draft.Description, 200)), Printable(truncate(draft.Summary, 200))
		add(PlanOption{Value: "new", Label: "Create " + draft.Name, Hint: "new" + reasonText(draft.Summary)}, &roleSel{kind: "new", name: draft.Name, module: mod, draft: draft})
	}
	for _, id := range mf.flow.Presets {
		if draft != nil {
			break // one new role, built from the answers: a preset next to it would be a near copy
		}
		pr, ok := PresetByID(id)
		if !ok {
			continue
		}
		param := ""
		if pr.Param != "" {
			param = answers[pr.Param]
		}
		param, err := pr.Resolve(param)
		if err != nil {
			continue
		}
		spec := pr.Spec(param)
		if draft != nil && sameSpec(draft.Spec, spec) {
			continue
		}
		name := pr.RoleName(param)
		if r, err := st.Role(name); err == nil {
			if r.Module == mod && sameSpec(r.Spec, spec) && !byName[name] {
				byName[name] = true
				add(PlanOption{Value: "role:" + name, Label: "Use " + name, Hint: "existing · preset " + pr.ID, Warning: pr.Warning}, &roleSel{kind: "existing", name: name, module: mod, warning: pr.Warning})
			}
			continue
		}
		add(PlanOption{Value: "preset:" + pr.ID, Label: "Create " + name, Hint: "new · preset: " + pr.Title, Warning: pr.Warning},
			&roleSel{kind: "new", name: name, module: mod, warning: pr.Warning,
				draft: &module.RoleDraft{Name: name, Spec: spec, Description: pr.Title + " (preset " + pr.ID + ")", Summary: pr.Title}})
	}
	if len(q.Options) == 0 {
		why := "nothing to offer"
		if derr != nil {
			why = derr.Error()
		}
		return nil, &roleSel{kind: "none", module: mod, err: Redact(why, p.secrets)}
	}
	q.Default = q.Options[0].Value
	d.Q = q
	return d, nil
}

func reasonText(s string) string {
	if s == "" {
		return ""
	}
	return " · " + s
}

var nonRoleName = regexp.MustCompile(`[^a-z0-9-]+`)

func cleanDraftName(n, mod string) string {
	n = strings.Trim(nonRoleName.ReplaceAllString(strings.ToLower(n), "-"), "-")
	for strings.Contains(n, "--") {
		n = strings.ReplaceAll(n, "--", "-")
	}
	if n == "" || n[0] < 'a' || n[0] > 'z' {
		n = mod + "-" + n
	}
	if len(n) > 40 {
		n = strings.Trim(n[:40], "-")
	}
	return n
}

// uniqueRoleName adds -2, -3... until no role (or role already chosen for
// another module) has the name.
func (p *planner) uniqueRoleName(st *model.State, mod, base string) string {
	taken := func(n string) bool {
		if _, err := st.Role(n); err == nil {
			return true
		}
		for m, s := range p.roleSel {
			if m != mod && s.kind == "new" && s.name == n {
				return true
			}
		}
		return false
	}
	name := base
	for i := 2; taken(name); i++ {
		suf := fmt.Sprintf("-%d", i)
		b := base
		if len(b)+len(suf) > 40 {
			b = strings.Trim(b[:40-len(suf)], "-")
		}
		name = b + suf
	}
	return name
}

// genericMatch is MatchRoles for a module without a flow: roles whose spec
// holds every answered value.
func genericMatch(in module.Info, a map[string]string, roles []*model.Role) []module.RoleMatch {
	if len(a) == 0 {
		return nil
	}
	var out []module.RoleMatch
	for _, r := range roles {
		ok := true
		for _, fd := range in.RoleSpec {
			v := strings.TrimSpace(a[fd.Name])
			if v == "" {
				continue
			}
			if fd.Type == "[]string" {
				ok = ok && module.SameSet(module.StrList(r.Spec, fd.Name), splitList(v))
			} else {
				ok = ok && strings.EqualFold(module.Str(r.Spec, fd.Name), v)
			}
		}
		if ok {
			out = append(out, module.RoleMatch{Role: r.Name, Reason: "same values"})
		}
	}
	return out
}

// ---------- consent for risky or config-changing options ----------

type consentState struct {
	q    PlanQuestion
	d    *qdef
	fo   FieldOption
	kind string // run: look the choice up (may run a credentials command); config: add a settings entry
}

func yesNoQ(id, mod, prompt, hint string) PlanQuestion {
	return PlanQuestion{ID: id, Module: mod, Prompt: prompt, Hint: hint, Kind: module.QuestionChoice, Default: "no",
		Options: []PlanOption{{Value: "no", Label: "No"}, {Value: "yes", Label: "Yes"}}}
}

// beginConsent handles a picked option that is not ready to use: a profile
// whose account is unknown (looking it up may run a credentials command, so
// it needs a yes) or an account that must be added to settings first.
func (p *planner) beginConsent(ctx context.Context, d *qdef, fo FieldOption) (*PlanTurn, error) {
	field := ""
	if mf := p.flow(d.mod); mf != nil {
		for _, q := range mf.flow.Questions {
			if q.ID == d.local {
				field = q.OptionsField
			}
		}
	}
	if fo.Unresolved {
		if fo.Confirm != "" {
			q := yesNoQ(d.Q.ID+".consent", d.mod, fo.Confirm, "answering yes runs it now")
			p.consent = &consentState{q: q, d: d, fo: fo, kind: "run"}
			return p.consentTurn(), nil
		}
		r, err := p.a.ResolveFieldOption(ctx, d.mod, field, fo, false)
		if err != nil {
			return p.reask(d, Printable(Redact(err.Error(), p.secrets))), nil
		}
		fo = r
	}
	return p.afterResolved(ctx, d, fo)
}

func (p *planner) afterResolved(ctx context.Context, d *qdef, fo FieldOption) (*PlanTurn, error) {
	if fo.Needs != nil {
		q := yesNoQ(d.Q.ID+".consent", d.mod, Printable(fo.Needs.Question), "the entry is added to agentctl.yaml when you confirm the plan, not before")
		p.consent = &consentState{q: q, d: d, fo: fo, kind: "config"}
		return p.consentTurn(), nil
	}
	p.setAnswer(d.Q.ID, d.mod, fo.Value)
	p.consent, p.plan = nil, nil
	return p.advance(ctx, "")
}

func (p *planner) consentTurn() *PlanTurn {
	q := p.consent.q
	p.pending = &qdef{Q: q, kind: qAgent, local: "consent"}
	return &PlanTurn{Question: &q}
}

func (p *planner) answerConsent(ctx context.Context, value string) (*PlanTurn, error) {
	c := p.consent
	v, _ := matchOption(c.q.Options, value)
	if v != "yes" {
		p.consent = nil
		return p.reask(c.d, "Not done. Pick another."), nil
	}
	field := ""
	if mf := p.flow(c.d.mod); mf != nil {
		for _, q := range mf.flow.Questions {
			if q.ID == c.d.local {
				field = q.OptionsField
			}
		}
	}
	switch c.kind {
	case "run":
		r, err := p.a.ResolveFieldOption(ctx, c.d.mod, field, c.fo, true)
		if err != nil {
			p.consent = nil
			return p.reask(c.d, Printable(Redact(err.Error(), p.secrets))), nil
		}
		p.consent = nil
		return p.afterResolved(ctx, c.d, r)
	case "config":
		fo := c.fo
		p.pendingCfg = append(p.pendingCfg, pendingEntry{mod: c.d.mod, value: fo.Value, entry: *fo.Needs})
		fo.Needs = nil
		p.consent = nil
		return p.afterResolved(ctx, c.d, fo)
	}
	return nil, fmt.Errorf("unknown consent step")
}

// changeDef builds the yes/no question for a change the model proposed to an
// answer the user gave (only for id when it is not empty). A proposal that is
// not a valid option is dropped.
func (p *planner) changeDef(ctx context.Context, only string) *qdef {
	var ids []string
	for id := range p.proposed {
		if only == "" || only == id {
			ids = append(ids, id)
		}
	}
	sortStrings(ids)
	for _, id := range ids {
		mod, local, _ := strings.Cut(id, ".")
		mf := p.flow(mod)
		if mf == nil {
			delete(p.proposed, id)
			continue
		}
		act := p.active(mod)
		var d *qdef
		for i, fq := range act {
			if fq.ID == local {
				d = p.moduleQ(ctx, mf, fq, i+1, len(act)+1)
			}
		}
		if d == nil {
			delete(p.proposed, id)
			continue
		}
		val, ok := p.checkInferred(d, p.proposed[id])
		if !ok || val == p.answers[id] {
			delete(p.proposed, id)
			continue
		}
		label := func(v string) string {
			for _, o := range d.Q.Options {
				if o.Value == v {
					return o.Label
				}
			}
			return v
		}
		prompt := fmt.Sprintf("Change the answer to %q from '%s' to '%s'?", strings.TrimSpace(d.Q.Prompt), Printable(truncate(label(p.answers[id]), 60)), Printable(truncate(label(val), 60)))
		q := yesNoQ(id+".change", mod, prompt, "you gave the first answer; the assistant suggested the change")
		return &qdef{Q: q, kind: qChange, mod: mod, local: id, target: val, required: true}
	}
	return nil
}

// SignInQuestionID is the id of the question asked when a docker agent has no
// way to sign in to its provider. The panel answers it after it has stored
// the key or token (the secret never passes through the planner).
const SignInQuestionID = "agent.signin"

// signinQ asks how a docker agent signs in, only when it is a docker agent
// that needs a key and none is stored. A container cannot use the login on
// this machine. The answer is a choice only; the key or token is stored by the
// caller (the TUI asks for it in a masked field, `agentctl provider set` and
// `agentctl claude token set` do it from the command line).
func (p *planner) signinQ() *qdef {
	if p.agent.Runtime != "docker" || !p.kindSet {
		return nil
	}
	l, ok := launchAgentByID(p.agent.Kind)
	if !ok {
		return nil
	}
	st, err := p.a.Load()
	if err != nil {
		return nil
	}
	provider := model.ProviderForKind(l.Kind)
	if l.API() {
		provider = l.Provider
	}
	if provider == "" || l.Kind == model.KindBYOK && p.a.WS.Config.Runtime.DockerImage == "" {
		return nil
	}
	claude := l.Kind == model.KindClaudeCode
	var stored []string
	missing := ""
	if claude {
		if st.Secrets[model.ClaudeTokenSecret] != "" {
			stored = append(stored, SignInSubscription)
		}
		if st.Secrets[model.ProviderSecret(model.ProviderAnthropic)] != "" {
			stored = append(stored, SignInAPIKey)
		}
		choice := st.ClaudeSignIn()
		m, cerr := agentrun.ClaudeSignIn(st.Secrets, choice)
		if cerr == nil && m != "" {
			return nil // one way to sign in, recorded or the only one stored
		}
		if choice != "" {
			missing = choice
		}
	} else if st.Secrets[model.ProviderSecret(provider)] != "" {
		return nil
	}
	q := PlanQuestion{ID: SignInQuestionID, Provider: provider, Prompt: "How should the agent sign in?", Kind: module.QuestionChoice,
		Hint: "a sandbox cannot use the login on your machine; it is stored encrypted in this workspace and asked only once", Stored: stored}
	switch {
	case missing != "":
		q.Hint = "agents were set to sign in with " + map[string]string{SignInSubscription: "your Claude subscription", SignInAPIKey: "your Anthropic API key"}[missing] + ", which is not stored any more. Pick again: the choice is remembered, and it decides who pays"
	case len(stored) == 2:
		q.Hint = "both a Claude subscription token and an Anthropic API key are stored; they are paid by different people. Your choice is remembered (change it in the review)"
	}
	if claude {
		isStored := func(v string) bool {
			for _, s := range stored {
				if s == v {
					return true
				}
			}
			return false
		}
		if ClaudeCLIOnHost() || isStored(SignInSubscription) {
			h := "opens your browser once, to make a token for agents: claude setup-token"
			if isStored(SignInSubscription) {
				h = "counts against your plan"
			}
			q.Options = append(q.Options, PlanOption{Value: SignInSubscription, Label: "With my Claude subscription", Hint: h})
			q.Default = SignInSubscription
		} else {
			q.Hint += ". The claude command is not on this machine, so only an API key can be used here"
		}
		h := "paste it here; billed per use"
		if isStored(SignInAPIKey) {
			h = "billed per use"
		}
		q.Options = append(q.Options, PlanOption{Value: SignInAPIKey, Label: "With " + signinName(provider) + " API key", Hint: h})
	} else {
		q.Options = append(q.Options, PlanOption{Value: SignInAPIKey, Label: "With " + signinName(provider) + " API key", Hint: "paste it here; billed per use"})
	}
	if q.Default == "" {
		q.Default = SignInAPIKey
	}
	return &qdef{Q: q, kind: qAgent, local: "signin", required: true}
}

// Answers of the sign-in question.
const (
	SignInSubscription = agentrun.SignInSubscription
	SignInAPIKey       = agentrun.SignInAPIKey
)

func signinName(provider string) string {
	switch provider {
	case model.ProviderAnthropic:
		return "an Anthropic"
	case model.ProviderOpenAI:
		return "an OpenAI"
	case model.ProviderOpenRouter:
		return "an OpenRouter"
	}
	return "a"
}

// signedIn is whether the pending docker agent now has a way to sign in.
func (p *planner) signedIn() bool { return p.signinQ() == nil }

// signinPlan is the review's line about how a docker agent signs in and who
// pays: nil when the agent does not sign in with a stored credential.
func (p *planner) signinPlan(st *model.State, l LaunchAgent) *PlanSignIn {
	switch l.Kind {
	case model.KindClaudeCode:
		m, err := agentrun.ClaudeSignIn(st.Secrets, st.ClaudeSignIn())
		if err != nil || m == "" {
			return nil
		}
		ps := &PlanSignIn{Method: m, Change: []string{SignInSubscription, SignInAPIKey}}
		if m == SignInSubscription {
			ps.Text = "your Claude subscription (counts against your plan)"
		} else {
			ps.Text = "your Anthropic API key (billed per use)"
		}
		return ps
	case model.KindCodex:
		if st.Secrets[model.ProviderSecret(model.ProviderOpenAI)] != "" {
			return &PlanSignIn{Method: SignInAPIKey, Text: "your OpenAI API key (billed per use)"}
		}
	}
	return nil
}

// chooseSignIn records the answer to the sign-in question. What was picked
// must be stored. With both stored it is remembered, so the question is asked
// once.
func (p *planner) chooseSignIn(val string) error {
	if p.agent.Kind != model.KindClaudeCode {
		if !p.signedIn() {
			return errors.New("nothing is stored")
		}
		return nil
	}
	st, err := p.a.Load()
	if err != nil {
		return err
	}
	tok := st.Secrets[model.ClaudeTokenSecret] != ""
	key := st.Secrets[model.ProviderSecret(model.ProviderAnthropic)] != ""
	if (val == SignInSubscription && !tok) || (val != SignInSubscription && !key) {
		return errors.New("nothing is stored")
	}
	_ = tok
	_ = key
	return p.a.SetClaudeSignIn(val) // explicit: who pays is recorded on purpose
}
