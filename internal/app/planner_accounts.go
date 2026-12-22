package app

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// The account part of a plan (plan 0049). For each module with connections
// the planner decides which account the new roles are made in. The match of
// the request against known names is done here, in code: the model's word for
// it is only a hint. A found account is connected as the first setup step,
// after ctrl+s; ctrl+s on a review that names the project and the account is
// the consent. Nothing in this file names a provider.

// acctChoice is the account decided for one module.
type acctChoice struct {
	acc      Account
	selectIt bool   // make it this machine's default from now on
	ask      string // the answer to the account's own question (a project)
	conn     string // the connection name once it exists
}

// PlanAccount is what the review says about an account.
type PlanAccount struct {
	Module, Label                  string // "gcp", "GCP"
	Name, Target, Identity, Source string
	Warning                        string
	Connect                        bool // connected by the plan (it was only found on this machine)
	Select                         bool // becomes the default from now on
}

// FixIssue is a failure the user can fix by running one command.
type FixIssue struct {
	Problem string
	Command []string
	// Skip, when set, is what pressing c does: carry on without the fix. The
	// step is then counted as done (Edit "no_chat" says so), with Skip as the words.
	Skip string
}

// FixCommand prepares the command of a FixIssue to run in the terminal. The
// program is looked up like any module program (never one inside the
// workspace).
func (a *App) FixCommand(argv []string) (*exec.Cmd, error) {
	if len(argv) == 0 {
		return nil, fmt.Errorf("nothing to run")
	}
	path, err := module.ResolveCommand(argv[0])
	if err != nil {
		return nil, err
	}
	return exec.Command(path, argv[1:]...), nil
}

func (p *planner) accountOpt(ac Account) PlanOption {
	hint := ac.Source
	if ac.Identity != "" {
		hint = strings.TrimSpace(hint + " · " + ac.Identity)
	}
	if !ac.Connected {
		hint = strings.TrimSpace(hint + " · found on this machine")
	}
	return PlanOption{Value: ac.Key, Label: ac.Label(), Hint: strings.TrimPrefix(hint, " · "), Warning: ac.Warning}
}

func accountKnown(accts []Account) string {
	var n []string
	for _, a := range accts {
		n = append(n, a.Label())
	}
	return strings.Join(n, ", ")
}

// accountDef returns the next account question of a module, or nil when the
// account is decided.
func (p *planner) accountDef(mod string) *qdef {
	if !p.a.HasConnections(mod) {
		return nil
	}
	ch := p.acct[mod]
	if ch != nil {
		if ch.acc.Ask != nil && !ch.acc.Connected && ch.ask == "" {
			return p.askAccountQ(mod, ch.acc)
		}
		return nil
	}
	accts, err := p.a.Accounts(mod)
	if err != nil || len(accts) == 0 {
		return nil
	}
	var sel *Account
	for i := range accts {
		if accts[i].Selected {
			sel = &accts[i]
		}
	}
	label := ModuleLabel(mod)
	text := p.request + " " + strings.Join(p.follow, " ")
	// The request text decides, matched here in code. The model's hint only
	// puts an account first in a question; it never selects one.
	named := MatchAccount(text, accts)
	negated := NegatedAccounts(text, accts)
	if len(named) == 0 && len(negated) == 0 {
		if miss := unmatchedName(text, p.acctHint[mod]); miss != "" && len(accts) > 0 {
			note := fmt.Sprintf("There is no %s account or project called %s here.", label, Printable(truncate(miss, 40)))
			if len(accts) == 1 {
				p.defNotes = append(p.defNotes, note+fmt.Sprintf(" Using %s, the only one found.", accts[0].Label()))
			} else {
				p.defNotes = append(p.defNotes, note+" Known: "+accountKnown(accts)+".")
				return p.whichAccountQ(mod, accts, "")
			}
		}
	}
	isNeg := func(a Account) bool {
		for _, n := range negated {
			if n.Key == a.Key {
				return true
			}
		}
		return false
	}
	switch {
	case len(named) == 1:
		t := named[0]
		if sel != nil && sel.Key != t.Key {
			return p.wrongAccountQ(mod, t, *sel)
		}
		p.decideAccount(mod, t, sel == nil)
	case len(named) > 1:
		return p.whichAccountQ(mod, named, "")
	case sel != nil && sel.Reachable && !isNeg(*sel):
		p.decideAccount(mod, *sel, false)
	case sel != nil && !sel.Reachable:
		return p.whichAccountQ(mod, accts, fmt.Sprintf("%s %s cannot be reached from this machine.", label, sel.Label()))
	case len(accts) == 1 && !isNeg(accts[0]):
		p.decideAccount(mod, accts[0], true)
	default:
		return p.whichAccountQ(mod, accts, "")
	}
	return p.accountDef(mod)
}

func exactAccount(name string, accts []Account) *Account {
	for i := range accts {
		if strings.EqualFold(accts[i].Name, strings.TrimSpace(name)) || strings.EqualFold(accts[i].Target, strings.TrimSpace(name)) {
			return &accts[i]
		}
	}
	return nil
}

func (p *planner) decideAccount(mod string, ac Account, selectIt bool) {
	p.acct[mod] = &acctChoice{acc: ac, selectIt: selectIt && !ac.Selected, conn: ac.Conn}
	delete(p.roleSel, mod)
}

func (p *planner) whichAccountQ(mod string, accts []Account, why string) *qdef {
	q := PlanQuestion{ID: mod + ".account", Module: mod, Prompt: "Which " + ModuleLabel(mod) + " account or project?", Kind: module.QuestionChoice,
		AllowOther: true, Hint: strings.TrimSpace(why + " found on this machine or connected; the request names none, or several fit")}
	d := &qdef{kind: qAccount, mod: mod, local: "account", required: true, accts: map[string]Account{}}
	// accounts with a caution go last: they are never the first thing offered
	ordered := make([]Account, 0, len(accts))
	for _, ac := range accts {
		if ac.Warning == "" {
			ordered = append(ordered, ac)
		}
	}
	for _, ac := range accts {
		if ac.Warning != "" {
			ordered = append(ordered, ac)
		}
	}
	labels := map[string]int{}
	for _, ac := range ordered {
		labels[ac.Label()]++
	}
	for _, ac := range ordered {
		o := p.accountOpt(ac)
		if labels[ac.Label()] > 1 { // the same name from two places: say who each is
			o.Label += " · " + firstNonEmpty(ac.Identity, strings.SplitN(ac.Source, ",", 2)[0])
		}
		q.Options = append(q.Options, o)
		d.accts[ac.Key] = ac
	}
	d.Q = q
	if h := p.acctHint[mod]; h != "" { // the model's hint only orders the options
		for i, o := range d.Q.Options {
			if a := d.accts[o.Value]; strings.EqualFold(a.Name, h) || strings.EqualFold(a.Target, h) {
				d.Q.Options = append([]PlanOption{o}, append(d.Q.Options[:i:i], d.Q.Options[i+1:]...)...)
				break
			}
		}
	}
	return d
}

func (p *planner) wrongAccountQ(mod string, want, sel Account) *qdef {
	label := ModuleLabel(mod)
	q := PlanQuestion{ID: mod + ".account.confirm", Module: mod, Kind: module.QuestionChoice,
		Prompt: fmt.Sprintf("You asked for %s, but %s is selected. Which one should this agent use?", want.Label(), sel.Label()),
		Hint:   "nothing has been created; " + label + " accounts are changed in the module store",
		Options: []PlanOption{
			{Value: "once", Label: want.Label(), Hint: "this agent only"},
			{Value: "select", Label: want.Label(), Hint: "and select it from now on"},
			{Value: "keep", Label: sel.Label(), Hint: "keep the selected account"}}}
	d := &qdef{kind: qAccount, mod: mod, local: "confirm", required: true, accts: map[string]Account{"want": want, "sel": sel}}
	d.Q = q
	return d
}

func (p *planner) askAccountQ(mod string, ac Account) *qdef {
	q := PlanQuestion{ID: mod + ".account.ask", Module: mod, Prompt: ac.Ask.Prompt, Kind: module.QuestionText,
		Hint: ac.Label() + ": " + strings.TrimSpace(ac.Source+" has none set")}
	if len(ac.Ask.Suggestions) > 0 {
		q.Kind, q.AllowOther, q.Default = module.QuestionChoice, true, ac.Ask.Suggestions[0]
		for _, s := range ac.Ask.Suggestions {
			q.Options = append(q.Options, PlanOption{Value: Printable(s), Label: Printable(s), Hint: "known on this machine"})
		}
	}
	return &qdef{Q: q, kind: qAccount, mod: mod, local: "ask", required: true}
}

// answerAccount stores the answer to an account question. ok is false with a
// message when it does not fit.
func (p *planner) answerAccount(d *qdef, val string) string {
	mod := d.mod
	switch d.local {
	case "account":
		ac, ok := d.accts[val]
		if !ok {
			all, _ := p.a.Accounts(mod)
			if m := MatchAccount(val, all); len(m) == 1 {
				ac, ok = m[0], true
			} else if e := exactAccount(val, all); e != nil {
				ac, ok = *e, true
			} else {
				return fmt.Sprintf("There is no %s account or project called %s. Known: %s.", ModuleLabel(mod), Printable(truncate(val, 40)), accountKnown(all))
			}
		}
		p.decideAccount(mod, ac, !hasSelected(mod, p))
	case "confirm":
		switch val {
		case "once", "select":
			p.decideAccount(mod, d.accts["want"], val == "select")
		default:
			p.decideAccount(mod, d.accts["sel"], false)
		}
	case "ask":
		if ch := p.acct[mod]; ch != nil {
			ch.ask = strings.TrimSpace(val)
		}
	}
	return ""
}

func hasSelected(mod string, p *planner) bool {
	all, _ := p.a.Accounts(mod)
	for _, a := range all {
		if a.Selected {
			return true
		}
	}
	return false
}

// acctConn is the connection a module's roles are made in ("" when none is
// decided or it does not exist yet).
func (p *planner) acctConn(mod string) string {
	if ch := p.acct[mod]; ch != nil {
		return ch.conn
	}
	return ""
}

// acctTarget is what the chosen account manages ("" when unknown).
func (p *planner) acctTarget(mod string) string {
	ch := p.acct[mod]
	if ch == nil {
		return ""
	}
	if ch.acc.Ask != nil && !ch.acc.Connected {
		return ch.ask
	}
	return ch.acc.Target
}

// accountSteps are the plan's account steps, in module order: the ones that
// connect an account or select it from now on.
func (p *planner) accountSteps() ([]SetupStep, []PlanAccount) {
	var steps []SetupStep
	var pa []PlanAccount
	for _, mod := range p.modules {
		ch := p.acct[mod]
		if ch == nil {
			continue
		}
		ac := ch.acc
		if ch.conn != "" {
			ac.Connected = true // connected by an earlier try of this plan
		}
		pt := p.acctTarget(mod)
		label := ModuleLabel(mod)
		name := ac.Label()
		if ac.Ask != nil && !ac.Connected && ch.ask != "" {
			name = ch.ask
		}
		pa = append(pa, PlanAccount{Module: mod, Label: label, Name: name, Target: pt, Identity: ac.Identity, Source: ac.Source, Warning: ac.Warning, Connect: !ac.Connected, Select: ch.selectIt})
		if ac.Connected && !ch.selectIt {
			continue
		}
		s := SetupStep{ID: "account:" + mod}
		switch {
		case !ac.Connected:
			via := ac.Source
			if i := strings.Index(via, ","); i > 0 {
				via = via[:i]
			}
			s.Title = fmt.Sprintf("Connect %s %s", label, name)
			if via != "" {
				s.Title += " with " + via
			}
			s.Detail = strings.TrimSpace(ac.Identity)
			if ch.selectIt {
				s.Detail = strings.TrimSpace(s.Detail + " · selected from now on")
			}
		default:
			s.Title = fmt.Sprintf("Select %s %s from now on", label, name)
			s.Detail = "the AI uses it when you name no other"
		}
		steps = append(steps, s)
	}
	return steps, pa
}

// runAccountStep connects and/or selects the account of a module.
func (p *planner) runAccountStep(mod string) (*SetupIssue, error) {
	ch := p.acct[mod]
	if ch == nil {
		return nil, fmt.Errorf("no account was chosen for %s", mod)
	}
	if !ch.acc.Connected && ch.conn == "" {
		// connect exactly what the review showed: look again, and if anything
		// differs, connect nothing and show the review again
		if fresh, why := p.a.stillSame(ch.acc); why != "" {
			ch.acc = fresh
			p.acctChanged = fmt.Sprintf("%s changed since you looked at the review: %s. Nothing was connected. Review the plan again.", ModuleLabel(mod), why)
			return nil, errAccountChanged
		}
		conn, _, err := p.a.ConnectAccount(ch.acc, ch.ask)
		if err != nil {
			var fx *module.FixError
			if asFix(err, &fx) {
				return &SetupIssue{StepID: "account:" + mod, Fix: &FixIssue{Problem: Printable(fx.Problem), Command: fx.Command}}, err
			}
			return nil, err
		}
		ch.conn = conn
	}
	if ch.selectIt {
		return nil, p.a.SetDefaultConnection(mod, ch.conn)
	}
	return nil, nil
}

func asFix(err error, out **module.FixError) bool {
	for err != nil {
		if f, ok := err.(*module.FixError); ok {
			*out = f
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func isAccountStep(id string) bool { return strings.HasPrefix(id, "account:") }

// FixOf says whether err is one a single command fixes, and gives the
// module's words and the command.
func FixOf(err error) (problem string, command []string, ok bool) {
	var fx *module.FixError
	if asFix(err, &fx) {
		return Printable(fx.Problem), fx.Command, true
	}
	return "", nil, false
}

// recheckDeferred repeats, now that the accounts are connected, the role
// checks that needed them. It returns nil when nothing is new. Otherwise it
// returns the plan as it now stands (to be reviewed and accepted again) and
// the plain sentence saying why: an error means only the account is connected;
// a warning the user has not seen means the review is shown again.
func (p *planner) recheckDeferred(ctx context.Context, pl *Plan) (*Plan, string) {
	var errs, fresh []string
	seen := map[string]bool{}
	for _, w := range pl.Warnings {
		seen[w] = true
	}
	any := false
	for _, r := range pl.NewRoles {
		if !r.Deferred {
			continue
		}
		any = true
		if d := p.design(); d != nil {
			delete(d.deferCloud, r.Module)
			delete(d.cat, r.Module) // the answer "waits for the account" is not kept
		}
		sel := p.roleSel[r.Module]
		if sel == nil {
			continue
		}
		e, w, _ := p.review(sel)
		for _, x := range e {
			errs = append(errs, fmt.Sprintf("role %s: %s", r.Name, x))
		}
		for _, x := range w {
			if t := fmt.Sprintf("role %s: %s", r.Name, x); !seen[t] {
				fresh = append(fresh, t)
			}
		}
	}
	if !any || len(errs)+len(fresh) == 0 {
		return nil, ""
	}
	p.mu.Lock()
	p.accepted = false
	p.setupSeen = map[string]bool{}
	p.plan = p.buildPlan(ctx)
	rv := p.show()
	p.mu.Unlock()
	if len(errs) > 0 {
		return rv, "The account is connected, but the new role did not pass the check against the cloud, so nothing else was created: " + strings.Join(errs, "; ")
	}
	return rv, "The account is connected. The check against the cloud found something new, so nothing else was created yet: " + strings.Join(fresh, "; ") + ". Review the plan again."
}

var errAccountChanged = errors.New("the account changed since the review")

// stillSame looks the account up again. It returns what is found now and a
// plain description of what differs ("" when it is the same).
func (a *App) stillSame(shown Account) (Account, string) {
	var now *Account
	for _, f := range a.foundAccounts(shown.Module, true) {
		if f.CandID == shown.CandID {
			f := f
			now = &f
			break
		}
	}
	if now == nil {
		return shown, shown.Label() + " is no longer found on this machine"
	}
	var diff []string
	if shown.Ask == nil && now.Target != shown.Target {
		diff = append(diff, fmt.Sprintf("it manages %s now, not %s", now.Target, shown.Target))
	}
	if now.Identity != shown.Identity {
		diff = append(diff, fmt.Sprintf("it signs in as %s now, not %s", now.Identity, shown.Identity))
	}
	if now.Source != shown.Source {
		diff = append(diff, fmt.Sprintf("it comes from %s now, not %s", now.Source, shown.Source))
	}
	if len(diff) == 0 {
		return shown, ""
	}
	n := *now
	n.Ask, n.Base = shown.Ask, shown.Base
	return n, strings.Join(diff, "; ")
}

func firstNonEmpty(l ...string) string {
	for _, x := range l {
		if x != "" {
			return x
		}
	}
	return ""
}
