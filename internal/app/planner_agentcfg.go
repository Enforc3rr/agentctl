package app

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/images"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// What the planner fills in besides the roles (plan 0052): the schedule and
// session, the module command sets, the access level, the alert routes and
// whether the agent starts. Everything is read from the request in code, from
// words that are in it; the model may only point at a phrase. What is unclear
// is asked. Each module names the words that point at its own presets and
// command sets (module.FlowOption.Words, module.CommandSet.Words); nothing
// here knows a provider.

// agentCfg is the planner's state for those fields.
type agentCfg struct {
	sched    *model.Schedule
	schedSet bool   // decided: found in the words, chosen, or declined
	schedWhy string // set while the schedule question is asked: what was unclear
	sameSess bool
	phrase   string              // the model's pointer at the schedule words (checked against the request)
	guess    *model.Schedule     // the plain reading offered first when the schedule is asked
	reask    map[string][]string // risky sets a follow-up named: asked again, unticked
	startSet bool                // the user decided whether to start

	wordsSettled map[string]bool // modules whose questions the request's words answered

	cmd      map[string][]string // module -> ticked set ids; a key means decided
	cmdCache map[string][]module.CommandSet
}

var negSchedRe = regexp.MustCompile(`negation|limit`)

var (
	noSchedRe  = regexp.MustCompile(`\b(no schedule|not on a schedule|without a schedule|(?:do not|don't|dont) (?:schedule|repeat)|run (?:it )?once|only once|just once|on demand|no repeat)\b`)
	noStartRe  = regexp.MustCompile(`\b(?:(?:do not|don't|dont|no need to|without|never) start|not start|(?:do not|don't|dont) run (?:it |the agent )?(?:now|yet)|not yet|leave it (?:stopped|off)|keep it stopped)\b`)
	yesStartRe = regexp.MustCompile(`\b(?:start it|start now|start right away|start immediately|and start|also start|please start|run it now)\b`)
)

// allText is the request and every change the user asked for since.
func (p *planner) allText() string {
	return p.request + " " + strings.Join(p.follow, " ")
}

// wordHit says whether any of words is in text: 1 for a word that stands on
// its own, -1 when every hit follows a negation ("not the serial logs"), 0
// when none is there. Whole words only, so "vm" is not found in "vmware".
func wordHit(text string, words []string) int {
	res := 0
	for _, cl := range clauseRe.Split(strings.ToLower(text), -1) {
		cl = " " + cl + " "
		for _, w := range words {
			w = strings.ToLower(strings.TrimSpace(w))
			if w == "" {
				continue
			}
			re := regexp.MustCompile(`(?:^|[^a-z0-9])` + regexp.QuoteMeta(w) + `(?:[^a-z0-9]|$)`)
			loc := re.FindStringIndex(cl)
			if loc == nil {
				continue
			}
			// negation is per clause: any negation word before the word in
			// its own clause ("do not under any circumstances restart")
			if clauseNegRe.MatchString(cl[:loc[0]+1]) {
				res = -1
				continue
			}
			return 1
		}
	}
	return res
}

var clauseNegRe = regexp.MustCompile(`\b(not|no|never|dont|don't|doesnt|doesn't|without|except|avoid|exclude|excluding|skip|isnt|isn't|nothing)\b`)

// readWords reads the words of one message (the request, or a change asked
// for later) into the schedule, the start switch, the commands and the
// module answers. It never overrides what the user chose by answering.
func (p *planner) readWords(text string, first bool) {
	c := &p.cfg
	low := strings.ToLower(text)
	rs := ParseRequestSchedule(text)
	if rs.Schedule == nil && rs.Unclear == "" && c.phrase != "" {
		rs = ParseRequestSchedule(c.phrase)
	}
	switch {
	case noSchedRe.MatchString(low) && rs.Schedule == nil:
		c.sched, c.schedSet, c.schedWhy = nil, true, ""
	case rs.Schedule != nil:
		s := *rs.Schedule
		c.sched, c.schedSet, c.schedWhy = &s, true, ""
		if !c.startSet {
			p.agent.Start = true
		}
	case rs.Unclear != "":
		c.sched, c.schedSet, c.schedWhy, c.guess = nil, false, rs.Unclear, rs.Guess
	}
	if rs.Session == model.SessionSame {
		c.sameSess = true
	} else if freshSessRe.MatchString(low) {
		c.sameSess = false
	}
	switch {
	case noStartRe.MatchString(low):
		p.agent.Start, c.startSet = false, true
	case yesStartRe.MatchString(low):
		p.agent.Start, c.startSet = true, true
	case first && !c.startSet && (c.sched != nil || AsksOngoingWork(text)):
		p.agent.Start = true
	}
	p.wordAnswers()
	if !first {
		p.changeCommands(text)
	}
}

// wordAnswers fills the module questions that the request's words settle:
// exactly one option of a question has its words in the request.
func (p *planner) wordAnswers() {
	text := p.allText()
	for _, mod := range p.modules {
		mf := p.flow(mod)
		if mf == nil {
			continue
		}
		for _, q := range mf.flow.Questions {
			id := mod + "." + q.ID
			if _, has := p.answers[id]; has || q.Kind != module.QuestionChoice {
				continue
			}
			var hit []string
			for _, o := range q.Options {
				if wordHit(text, o.Words) > 0 {
					hit = append(hit, o.Value)
				}
			}
			if len(hit) == 1 {
				p.answers[id], p.unverified[id] = hit[0], true
				if p.cfg.wordsSettled == nil {
					p.cfg.wordsSettled = map[string]bool{}
				}
				p.cfg.wordsSettled[mod] = true
			}
		}
	}
}

// orderByWords puts the options whose words are in the request first and makes
// the first of them the default. n is how many of q's options came from fq.
func (p *planner) orderByWords(q *PlanQuestion, fq module.FlowQuestion, n int) {
	text := p.allText()
	var front, back []PlanOption
	for i := 0; i < n && i < len(fq.Options) && i < len(q.Options); i++ {
		if wordHit(text, fq.Options[i].Words) > 0 {
			front = append(front, q.Options[i])
		} else {
			back = append(back, q.Options[i])
		}
	}
	if len(front) == 0 {
		return
	}
	rest := q.Options[min(n, len(q.Options)):]
	q.Options = append(append(front, back...), rest...)
	q.Default = front[0].Value
}

// ---------- command sets ----------

// cmdSets are the command sets a module offers that this agent can use: in
// Docker only those whose programs the sandbox recipes can install.
func (p *planner) cmdSets(mod string) []module.CommandSet {
	if sets, ok := p.cfg.cmdCache[mod]; ok {
		return sets
	}
	if p.cfg.cmdCache == nil {
		p.cfg.cmdCache = map[string][]module.CommandSet{}
	}
	sets, err := p.a.ModuleCommandSets(mod)
	var out []module.CommandSet
	if err == nil {
		for _, s := range sets {
			ok := true
			if p.agent.Runtime == "docker" {
				for _, t := range s.Tools {
					ok = ok && images.HasTool(t)
				}
			}
			if ok {
				out = append(out, s)
			}
		}
	}
	p.cfg.cmdCache[mod] = out
	return out
}

func setByID(sets []module.CommandSet, id string) (module.CommandSet, bool) {
	for _, s := range sets {
		if s.ID == id {
			return s, true
		}
	}
	return module.CommandSet{}, false
}

func setLines(s module.CommandSet) []string {
	var l []string
	for _, c := range s.Commands {
		l = append(l, c.Line())
	}
	return l
}

// cmdDef decides the command sets of a module from the request's words: the
// sets whose words are in it, plus the module's default set when the request
// is a monitoring one. It returns a question only when more than the default
// could be meant (a set with other words, or a risky one).
func (p *planner) cmdDef(mod string) *qdef {
	c := &p.cfg
	if c.cmd == nil {
		c.cmd = map[string][]string{}
	}
	if cur, done := c.cmd[mod]; done {
		if len(c.reask[mod]) == 0 {
			return nil
		}
		q := PlanQuestion{ID: mod + ".commands", Module: mod, Prompt: "Which commands may the agent run?", Kind: module.QuestionMulti,
			Hint: "you named a set with a warning: it stays unticked until you tick it", Default: strings.Join(cur, ",")}
		for _, s := range p.cmdSets(mod) {
			q.Options = append(q.Options, PlanOption{Value: s.ID, Label: s.Title, Hint: truncate(strings.Join(setLines(s), " · "), 160), Warning: s.Warning})
		}
		return &qdef{Q: q, kind: qCommands, mod: mod, local: "commands"}
	}
	sets := p.cmdSets(mod)
	if len(sets) == 0 {
		c.cmd[mod] = nil
		return nil
	}
	text := p.allText()
	var matched, def, askRisky []string
	for _, s := range sets {
		if wordHit(text, s.Words) != 0 && s.Warning != "" {
			askRisky = append(askRisky, s.ID) // asked, never ticked
		} else if wordHit(text, s.Words) > 0 {
			matched = append(matched, s.ID)
		}
		if s.Default && s.Warning == "" {
			def = append(def, s.ID)
		}
	}
	if len(matched) == 0 && len(askRisky) == 0 && !AsksOngoingWork(text) {
		c.cmd[mod] = nil
		return nil
	}
	ticked := uniq(append(append([]string(nil), def...), matched...))
	extra := false
	for _, id := range matched {
		if !contains(def, id) {
			extra = true
		}
	}
	if !extra && len(askRisky) == 0 && len(def) > 0 {
		c.cmd[mod] = ticked
		return nil
	}
	q := PlanQuestion{ID: mod + ".commands", Module: mod, Prompt: "Which commands may the agent run?", Kind: module.QuestionMulti,
		Hint: "asked by the " + ModuleLabel(mod) + " module · anything else is denied without asking", Default: strings.Join(ticked, ",")}
	for _, s := range sets {
		q.Options = append(q.Options, PlanOption{Value: s.ID, Label: s.Title, Hint: truncate(strings.Join(setLines(s), " · "), 160), Warning: s.Warning})
	}
	return &qdef{Q: q, kind: qCommands, mod: mod, local: "commands"}
}

// changeCommands applies a later message ("also let it read serial logs",
// "not the start and stop one") to the ticked sets of the modules.
func (p *planner) changeCommands(text string) {
	c := &p.cfg
	for _, mod := range p.modules {
		cur, done := c.cmd[mod]
		if !done {
			continue
		}
		for _, s := range p.cmdSets(mod) {
			switch wordHit(text, s.Words) {
			case 1:
				if s.Warning == "" {
					cur = uniq(append(cur, s.ID))
				} else { // a risky set is ticked by the user, never by a word: ask it, unticked
					if c.reask == nil {
						c.reask = map[string][]string{}
					}
					c.reask[mod] = uniq(append(c.reask[mod], s.ID))
					p.notes = append(p.notes, fmt.Sprintf("%s can do more than you may want (%s), so it is not ticked: tick it below if you want it", s.Title, s.Warning))
				}
			case -1:
				var keep []string
				for _, x := range cur {
					if x != s.ID {
						keep = append(keep, x)
					}
				}
				cur = keep
			}
		}
		c.cmd[mod] = cur
	}
}

func uniq(l []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range l {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

// commandRefs are the ticked sets that still exist, in module order.
func (p *planner) commandRefs() []model.CommandRef {
	var out []model.CommandRef
	for _, mod := range p.modules {
		for _, id := range p.cfg.cmd[mod] {
			if _, ok := setByID(p.cmdSets(mod), id); ok {
				out = append(out, model.CommandRef{Module: mod, Set: id})
			}
		}
	}
	return model.AddCommands(out, nil, nil)
}

// accessText says what a command-only agent can really do, per agent kind.
func accessText(kind string) string {
	if kind == model.KindCodex {
		return "may run only the commands below; its read-only sandbox can still read files on the host"
	}
	return "may read files in its own folder and run only the commands below"
}

// ---------- the schedule ----------

func (p *planner) schedDef() *qdef {
	c := &p.cfg
	if c.schedSet || c.schedWhy == "" {
		return nil
	}
	q := PlanQuestion{ID: "agent.schedule", Prompt: "How often should it run?", Kind: module.QuestionChoice, Options: scheduleChoicesFor(c.guess), Default: "every:15m",
		Hint: truncate("Not clear: "+c.schedWhy+". Pick one, or type it: every 10 minutes, every morning, at 9am", 200)}
	if c.guess != nil {
		q.Default = q.Options[0].Value
	}
	if negSchedRe.MatchString(c.schedWhy) {
		q.Default = "none"
	}
	return &qdef{Q: q, kind: qSchedule, local: "schedule", required: true}
}

// effectiveSchedule is the schedule with its session mode.
func (p *planner) effectiveSchedule() *model.Schedule {
	if p.cfg.sched == nil {
		return nil
	}
	s := *p.cfg.sched
	s.Days = append([]string(nil), s.Days...)
	s.Session = model.SessionFresh
	if p.cfg.sameSess {
		s.Session = model.SessionSame
	}
	return &s
}

// ---------- the review's data ----------

// agentCfgPlan fills the schedule, access and command parts of the plan agent
// and returns what the review lists, with the warnings the sets carry.
func (p *planner) agentCfgPlan(st *model.State, a *PlanAgent) ([]PlanCommandSet, *PlanAlerts, []string) {
	var warns []string
	a.Schedule = p.effectiveSchedule()
	if a.Schedule != nil {
		a.ScheduleText = a.Schedule.Describe()
		a.ScheduleWords = ScheduleWords(a.Schedule)
		a.SessionText = SessionNote(a.Schedule)
		if a.Schedule.Every != "" {
			a.FirstRun = "the first run is when it starts"
		} else {
			a.FirstRun = "the first run is at the next " + a.Schedule.At
		}
	}
	a.Commands = p.commandRefs()
	var sets []PlanCommandSet
	for _, r := range a.Commands {
		s, ok := setByID(p.cmdSets(r.Module), r.Set)
		if !ok {
			continue
		}
		sets = append(sets, PlanCommandSet{Module: r.Module, Label: ModuleLabel(r.Module), ID: s.ID, Title: s.Title, Warning: s.Warning, Commands: setLines(s)})
		if s.Warning != "" {
			warns = append(warns, fmt.Sprintf("%s: %s: %s", ModuleLabel(r.Module), s.Title, s.Warning))
		}
	}
	if len(a.Commands) > 0 {
		a.Access, a.AccessText = model.AccessRead, accessText(a.Kind)
	}
	var pa *PlanAlerts
	if a.Schedule != nil {
		a.Alerts, pa = p.alertPlan(st)
	}
	return sets, pa, warns
}

var alertWordRe = regexp.MustCompile(`\b(alert|alerts|alerting|notify|notifies|notification|notifications|tell me|tell us|message me|message us|ping me|ping us|page me|dm me|send me|send us|post (?:\w+ ){0,2}(?:to|on|in))\b`)

// alertHit is whether a clause ties the word to alerting ("alert me on
// slack"). A kind only mentioned ("the VMs behind our slack bot") is not asked for.
func alertHit(text, word string) bool {
	for _, cl := range clauseRe.Split(strings.ToLower(text), -1) {
		if alertWordRe.MatchString(cl) && wordHit(cl, []string{word}) > 0 {
			return true
		}
	}
	return false
}

var warnWordRe = regexp.MustCompile(`\bwarn(?:ing|ings)?\b`)

// alertPlan is the alert rows of a scheduled agent: the workspace defaults,
// plus a webhook the request names by kind or by name ("alert me on <kind>").
// A kind with no webhook yet is not an error: the review says where to add one.
func (p *planner) alertPlan(st *model.State) (*model.AlertRules, *PlanAlerts) {
	text := strings.ToLower(p.allText())
	var wanted []string
	for _, k := range model.WebhookKinds {
		if alertHit(text, k) {
			wanted = append(wanted, k)
		}
	}
	var hooks []model.Webhook
	if st.Alerts != nil {
		hooks = append(hooks, st.Alerts.Webhooks...)
	}
	sort.Slice(hooks, func(i, j int) bool { return hooks[i].Name < hooks[j].Name })
	pa := &PlanAlerts{Source: "your defaults from Settings"}
	var chosen []string
	for _, h := range hooks {
		if alertHit(text, h.Name) || (contains(wanted, h.Kind) && !hasKind(hooks, chosen, h.Kind)) {
			chosen = append(chosen, h.Name)
		}
	}
	var own *model.AlertRules
	if len(chosen) > 0 {
		own = &model.AlertRules{}
		classes := []string{model.LevelAlert}
		if warnWordRe.MatchString(text) {
			classes = append(classes, model.LevelWarning)
		}
		for _, cl := range classes {
			rt := model.EffectiveRoute(nil, st.Alerts, cl)
			rt.Webhooks = uniq(append(append([]string(nil), rt.Webhooks...), chosen...))
			_ = own.SetRoute(cl, &rt)
		}
		pa.Source = "your defaults, plus the webhook you asked for"
	}
	for _, k := range wanted {
		found := false
		for _, h := range hooks {
			found = found || h.Kind == k
		}
		if !found {
			pa.Notes = append(pa.Notes, fmt.Sprintf("You asked for %s alerts but no %s webhook is set up yet: add one in Settings, or run `agentctl alert webhook add NAME --kind %s`, then `agentctl agent alerts %s --alert chat,NAME`. Until then alerts go where the defaults say.", k, k, k, p.agent.Name))
		}
	}
	view := RulesFor(st, &model.Agent{Managed: &model.ManagedSpec{Alerts: own}})
	for _, lv := range view.Levels {
		pa.Rows = append(pa.Rows, PlanAlertRow{Level: lv.Level, Text: lv.Text})
	}
	return own, pa
}

func hasKind(hooks []model.Webhook, chosen []string, kind string) bool {
	for _, h := range hooks {
		if h.Kind == kind && contains(chosen, h.Name) {
			return true
		}
	}
	return false
}

// specFor is the managed spec of a plan agent: the one Launch gets and the
// setup steps work from.
func specFor(l LaunchAgent, a PlanAgent) model.ManagedSpec {
	spec := model.ManagedSpec{Model: a.Model, Task: a.Instructions, Access: a.Access}
	if l.API() {
		spec.Provider = l.Provider
	}
	if a.Schedule != nil {
		s := *a.Schedule
		spec.Schedule = &s
	}
	spec.Commands = append([]model.CommandRef(nil), a.Commands...)
	if a.Alerts != nil {
		r := *a.Alerts
		spec.Alerts = &r
	}
	return spec
}

// ---------- the task text ----------

var sentenceRe = regexp.MustCompile(`[^.!?\n]+[.!?]*\s*|\n+`)

// taskForAgent adjusts the drafted task to the agent's setup: a scheduled
// run is already told to end with a LEVEL line (the supervisor adds it), so a
// sentence of the draft about it is dropped, and an agent with command sets
// is told to use run_command.
func taskForAgent(in string, scheduled, commands bool) string {
	if scheduled {
		var keep []string
		for _, s := range sentenceRe.FindAllString(in, -1) {
			if strings.Contains(strings.ToUpper(s), "LEVEL:") {
				continue
			}
			keep = append(keep, s)
		}
		in = strings.TrimSpace(strings.Join(keep, ""))
	}
	if commands && !strings.Contains(in, "run_command") {
		in = strings.TrimSpace(in + " Use the run_command tool to run commands: it runs only the commands you were given.")
	}
	return in
}

// ---------- Edit ----------

// editSchedule sets the schedule from text ("every 10 minutes", "10m",
// "08:00", "off") with the same checks as the words of a request.
func (p *planner) editSchedule(v string) error {
	c := &p.cfg
	low := strings.ToLower(strings.TrimSpace(v))
	switch low {
	case "off", "none", "no", "on demand", "":
		c.sched, c.schedSet, c.schedWhy = nil, true, ""
		return nil
	}
	var s *model.Schedule
	if _, err := model.ParseEvery(low); err == nil {
		s = &model.Schedule{Every: low}
	} else if regexp.MustCompile(`^\d\d:\d\d$`).MatchString(low) {
		s = &model.Schedule{At: low}
	} else {
		rs := ParseRequestSchedule(v)
		if rs.Schedule == nil {
			why := rs.Unclear
			if why == "" {
				why = "no timetable found"
			}
			return fmt.Errorf("cannot read a schedule from %q (%s): use for example every 10 minutes, 1h, 08:00 or every morning", Printable(truncate(v, 40)), why)
		}
		s = rs.Schedule
		if rs.Session == model.SessionSame {
			c.sameSess = true
		}
	}
	chk := *s
	chk.Normalize()
	if err := chk.Validate(); err != nil {
		return err
	}
	c.sched, c.schedSet, c.schedWhy = s, true, ""
	if !c.startSet {
		p.agent.Start = true
	}
	return nil
}

// editCommands replaces the ticked sets from "module:set,module:set" ("" or
// "none" ticks nothing). A set the module does not offer here is refused.
func (p *planner) editCommands(v string) error {
	if v == "none" {
		v = ""
	}
	refs, err := ParseCommandRefs(splitList(v))
	if err != nil {
		return err
	}
	next := map[string][]string{}
	for _, m := range p.modules {
		next[m] = nil
	}
	for _, r := range refs {
		if !contains(p.modules, r.Module) {
			return fmt.Errorf("%s is not one of this plan's modules", Printable(truncate(r.Module, 30)))
		}
		if _, ok := setByID(p.cmdSets(r.Module), r.Set); !ok {
			return fmt.Errorf("%s does not offer the command set %q here", ModuleLabel(r.Module), Printable(truncate(r.Set, 30)))
		}
		next[r.Module] = append(next[r.Module], r.Set)
	}
	if p.cfg.cmd == nil {
		p.cfg.cmd = map[string][]string{}
	}
	for m, l := range next {
		p.cfg.cmd[m] = uniq(l)
	}
	return nil
}

func (p *planner) editSession(v string) error {
	switch v {
	case model.SessionFresh:
		p.cfg.sameSess = false
	case model.SessionSame:
		p.cfg.sameSess = true
	default:
		return errors.New(`session is "fresh" or "same"`)
	}
	return nil
}
