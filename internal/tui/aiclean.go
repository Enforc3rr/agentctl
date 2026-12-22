package tui

import (
	"errors"
	"strings"
	"unicode"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// Text from the model, from plugins and from command output is data: it must
// never reach the terminal with control sequences (an OSC 52 would write the
// clipboard, a CSI could clear the screen). Everything that comes back from
// the planner or the assistant is cleaned once, here, before the panel keeps
// it; printable() and clean() are also used where it is drawn.

// clean drops control characters (ESC, BEL, C1) but keeps newlines.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return ' '
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, s)
}

func cleanAll(v []string) []string {
	if v == nil {
		return nil
	}
	out := make([]string, len(v))
	for i, s := range v {
		out[i] = printable(s)
	}
	return out
}

func cleanErr(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(clean(err.Error()))
}

// cleanQuestion returns a copy with every displayed string cleaned. Ids and
// option values are identifiers sent back to the planner: they are not shown.
func cleanQuestion(q *app.PlanQuestion) *app.PlanQuestion {
	if q == nil {
		return nil
	}
	c := *q
	c.Module, c.Prompt, c.Hint = printable(q.Module), printable(q.Prompt), clean(q.Hint)
	c.Next = cleanAll(q.Next)
	c.Options = make([]app.PlanOption, len(q.Options))
	for i, o := range q.Options {
		o.Label, o.Hint, o.Warning = printable(o.Label), printable(o.Hint), printable(o.Warning)
		c.Options[i] = o
	}
	return &c
}

func cleanPlan(p *app.Plan) *app.Plan {
	if p == nil {
		return nil
	}
	c := *p
	a := &c.Agent
	a.Name, a.Kind, a.Runtime, a.Model = printable(a.Name), printable(a.Kind), printable(a.Runtime), printable(a.Model)
	a.Instructions = printable(a.Instructions)
	c.Grants, c.Steps, c.Warnings, c.Errors = cleanAll(p.Grants), cleanAll(p.Steps), cleanAll(p.Warnings), cleanAll(p.Errors)
	a.ScheduleText, a.SessionText, a.FirstRun = printable(a.ScheduleText), printable(a.SessionText), printable(a.FirstRun)
	a.AccessText = printable(a.AccessText)
	a.ScheduleWords = printable(a.ScheduleWords)
	c.Commands = make([]app.PlanCommandSet, len(p.Commands))
	for i, cs := range p.Commands {
		cs.Label, cs.Title, cs.Warning, cs.Commands = printable(cs.Label), printable(cs.Title), printable(cs.Warning), cleanAll(cs.Commands)
		c.Commands[i] = cs
	}
	if p.Alerts != nil {
		al := *p.Alerts
		al.Source, al.Notes = printable(al.Source), cleanAll(al.Notes)
		al.Rows = make([]app.PlanAlertRow, len(p.Alerts.Rows))
		for i, r := range p.Alerts.Rows {
			al.Rows[i] = app.PlanAlertRow{Level: printable(r.Level), Text: printable(r.Text)}
		}
		c.Alerts = &al
	}
	c.CLI = clean(p.CLI)
	c.Notes = cleanAll(p.Notes)
	c.Accounts = make([]app.PlanAccount, len(p.Accounts))
	for i, ac := range p.Accounts {
		ac.Label, ac.Name, ac.Target = printable(ac.Label), printable(ac.Name), printable(ac.Target)
		ac.Identity, ac.Source = printable(ac.Identity), printable(ac.Source)
		c.Accounts[i] = ac
	}
	c.Setup = make([]app.SetupStep, len(p.Setup))
	for i, st := range p.Setup {
		st.Title, st.Detail = printable(st.Title), printable(st.Detail)
		c.Setup[i] = st
	}
	c.NewRoles = make([]app.PlanRole, len(p.NewRoles))
	for i, r := range p.NewRoles {
		r.Name, r.Module, r.Description, r.Summary = printable(r.Name), printable(r.Module), printable(r.Description), printable(r.Summary)
		r.Warnings, r.Errors = cleanAll(r.Warnings), cleanAll(r.Errors)
		c.NewRoles[i] = r
	}
	return &c
}

func cleanResult(r *app.PlanResult) *app.PlanResult {
	if r == nil {
		return nil
	}
	c := *r
	c.Agent, c.Failed = printable(r.Agent), printable(r.Failed)
	c.Created = cleanAll(r.Created)
	c.Err = cleanErr(r.Err)
	c.Notes = cleanAll(r.Notes)
	c.Review, c.Notice = cleanPlan(r.Review), clean(r.Notice)
	if r.Issue != nil {
		iss := *r.Issue
		iss.Confirm = clean(iss.Confirm)
		if iss.Fix != nil {
			f := *iss.Fix
			f.Problem = clean(f.Problem)
			iss.Fix = &f
		}
		if iss.Docker != nil {
			d := *iss.Docker
			d.Detail = clean(d.Detail)
			iss.Docker = &d
		}
		c.Issue = &iss
	}
	return &c
}

// cleanDelegate copies the assistant's turn with its texts cleaned. The
// argv of a step is left as it is (it is what would run; the allowlist has
// checked it): it is cleaned where it is shown.
func cleanDelegate(t *app.AssistTurn) *app.AssistTurn {
	if t == nil {
		return nil
	}
	c := *t
	c.Message = clean(t.Message)
	c.Proposals = make([]app.AssistProposal, len(t.Proposals))
	for i, p := range t.Proposals {
		p.Why, p.Refused = printable(p.Why), printable(p.Refused)
		c.Proposals[i] = p
	}
	return &c
}

func cleanTurn(t *app.PlanTurn) *app.PlanTurn {
	if t == nil {
		return nil
	}
	c := *t
	c.Message = clean(t.Message)
	c.Question, c.Plan, c.Delegate = cleanQuestion(t.Question), cleanPlan(t.Plan), cleanDelegate(t.Delegate)
	return &c
}

// stepLine is a step's command line, safe to draw.
func stepLine(s app.AssistStep) string { return printable(s.Line()) }
