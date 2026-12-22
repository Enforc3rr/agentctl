package tui

import (
	"fmt"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// The review is drawn from a list of sections, each with rows (a label, a
// value, an optional second line and warnings). Everything the plan will do
// is one section or one row, so a new kind of fact is data, not layout.

const rvLabelW = 14 // the label column of a row, including its two-column indent

// rvPart is a piece of a row's value; field names the plan field it edits
// ("" for a part that cannot be edited here).
type rvPart struct{ text, field string }

type rvRow struct {
	label string
	parts []rvPart // joined with " · "
	more  []string // faint lines under the value
	warns []string // "! ..." lines under the value
	errs  []string // "✕ ..." lines under the value
}

type rvStep struct{ text, detail string }

type rvSection struct {
	title, side string
	rows        []rvRow
	notes       []string // muted lines before the rows
	steps       []rvStep // a numbered list instead of rows
	lines       []string // already styled lines after the rows
}

// plain is a row with one value.
func plain(label, value string, more ...string) rvRow {
	return rvRow{label: label, parts: []rvPart{{text: value}}, more: more}
}

// shortStep drops what the sections above already say: the agent's tools and
// where it runs, and the account behind a role.
func shortStep(s string) string {
	if rest, ok := strings.CutPrefix(s, "Create agent "); ok {
		if i := strings.Index(rest, " ("); i > 0 && strings.HasSuffix(rest, ")") {
			rest = rest[:i]
		}
		return "Create " + rest
	}
	if rest, ok := strings.CutPrefix(s, "Create role "); ok {
		if i := strings.Index(rest, " in "); i > 0 {
			rest = rest[:i]
		}
		return "Create the role " + rest
	}
	return s
}

// sections is the review as data.
func (rv *aiReview) sections() []rvSection {
	p := rv.plan
	var out []rvSection
	agent := rvSection{title: "Agent"}
	head := []rvPart{{rv.field("name"), "name"}, {kindLabel(rv.field("kind")), "kind"}}
	switch rt := rv.field("runtime"); rt {
	case "docker":
		head = append(head, rvPart{"in Docker", "runtime"})
	case "local":
		head = append(head, rvPart{"on this machine", "runtime"})
	default:
		head = append(head, rvPart{rt, "runtime"})
	}
	agent.rows = append(agent.rows, rvRow{label: "name", parts: head})
	if v := rv.field("model"); v != "" {
		agent.rows = append(agent.rows, rvRow{label: "model", parts: []rvPart{{v, "model"}}})
	}
	if p.Agent.Schedule != nil {
		sch := rvRow{label: "schedule", parts: []rvPart{{p.Agent.ScheduleWords, "schedule"}}}
		ses := rvRow{label: "session", parts: []rvPart{{p.Agent.SessionText, "session"}}}
		if p.Agent.FirstRun != "" {
			ses.more = []string{p.Agent.FirstRun}
		}
		agent.rows = append(agent.rows[:1], append([]rvRow{sch, ses}, agent.rows[1:]...)...)
	} else {
		agent.rows = append(agent.rows[:1], append([]rvRow{{label: "schedule", parts: []rvPart{{"on demand (enter to set one)", "schedule"}}}}, agent.rows[1:]...)...)
	}
	task := rv.field("instructions")
	if task == "" {
		task = "-"
	}
	agent.rows = append(agent.rows, rvRow{label: "task", parts: []rvPart{{task, "instructions"}}})
	if x := p.Agent.AccessText; x != "" {
		agent.rows = append(agent.rows, plain("access", x))
	}
	if sg := p.SignIn; sg != nil {
		r := plain("sign-in", sg.Text)
		if len(sg.Change) > 0 {
			r.more = []string{"ctrl+t to change it"}
		}
		agent.rows = append(agent.rows, r)
	}
	out = append(out, agent)

	for _, ac := range p.Accounts {
		s := rvSection{title: ac.Label + "  " + ac.Name}
		if ac.Target != "" && ac.Target != ac.Name {
			s.rows = append(s.rows, plain("manages", ac.Target))
		}
		who := ac.Source
		if who == "" {
			who = "already connected"
		}
		parts := []string{who}
		if ac.Identity != "" {
			parts = append(parts, ac.Identity)
		}
		if ac.Connect {
			parts = append(parts, "found on this machine")
		}
		if ac.Select {
			parts = append(parts, "selected from now on")
		}
		s.rows = append(s.rows, plain("signed in", strings.Join(parts, " · ")))
		out = append(out, s)
	}

	if len(p.NewRoles) > 0 || len(p.Grants) > 0 {
		s := rvSection{title: "Roles", notes: p.Notes}
		isNew := map[string]bool{}
		for _, r := range p.NewRoles {
			isNew[r.Name] = true
			v := r.Name + " · new"
			if r.Summary != "" {
				v += " · " + r.Summary
			}
			row := plain("role", v)
			row.warns, row.errs = r.Warnings, r.Errors
			s.rows = append(s.rows, row)
		}
		for _, g := range p.Grants {
			if !isNew[g] {
				s.rows = append(s.rows, plain("role", g+" · existing"))
			}
		}
		out = append(out, s)
	}

	if len(p.Commands) > 0 {
		s := rvSection{title: "Commands it may run"}
		for _, cs := range p.Commands {
			row := rvRow{label: cs.Label, parts: []rvPart{{cs.Title, "commands"}}, more: cs.Commands}
			if cs.Warning != "" {
				row.warns = []string{cs.Warning}
			}
			s.rows = append(s.rows, row)
		}
		out = append(out, s)
	}
	if al := p.Alerts; al != nil {
		s := rvSection{title: "Alerts", notes: []string{al.Source}}
		for i, r := range al.Rows {
			row := rvRow{label: r.Level, parts: []rvPart{{r.Text, ""}}}
			if i == 0 {
				row.parts[0].field = "alerts"
			}
			s.rows = append(s.rows, row)
		}
		for _, n := range al.Notes {
			s.rows[len(s.rows)-1].warns = append(s.rows[len(s.rows)-1].warns, n)
		}
		out = append(out, s)
	}

	steps := rvSection{title: "When you press ctrl+s"}
	detail := map[int]string{}
	for _, st := range p.Setup {
		detail[st.Step] = st.Detail
	}
	for i, s := range p.Steps {
		steps.steps = append(steps.steps, rvStep{shortStep(s), detail[i]})
	}
	if !hasStartStep(p.Steps) {
		state, st := "off", faintStyle
		if p.Agent.Start {
			state, st = "on", inkStyle
		}
		steps.lines = append(steps.lines, "  "+st.Render(fmt.Sprintf("%d  Start %s  (%s · space to toggle)", len(p.Steps)+1, p.Agent.Name, state)))
	} else {
		steps.lines = append(steps.lines, "  "+faintStyle.Render("space toggles starting the agent"))
	}
	out = append(out, steps)

	if len(p.Errors) > 0 {
		e := rvSection{title: "Errors"}
		for _, x := range p.Errors {
			if !rv.shownUnderRole(x) {
				e.lines = append(e.lines, wrapPrefixed(errStyle, "  ✕ ", x, 200)...)
			}
		}
		e.lines = append(e.lines, "  "+errStyle.Render("ctrl+s is off until these are fixed."))
		out = append(out, e)
	}
	return out
}

// renderRows draws the sections in w cells. It returns the lines and the line
// the focused field is on.
func (rv *aiReview) renderRows(secs []rvSection, w int) (b []string, focusLine int) {
	focus := aiFields[rv.cur].key
	lw := rvLabelW
	for _, s := range secs {
		for _, r := range s.rows {
			lw = max(lw, len(r.label)+4)
		}
	}
	vw := max(20, w-lw)
	for si, s := range secs {
		if si > 0 || len(b) > 0 {
			b = append(b, "")
		}
		if s.title != "" {
			head := titleStyle.Render(s.title)
			if s.side != "" {
				head += "  " + faintStyle.Render(s.side)
			}
			b = append(b, head)
		}
		for _, n := range s.notes {
			b = append(b, wrapPrefixed(dimStyle, "  ", n, w)...)
		}
		for _, r := range s.rows {
			edge, hot := "  ", false
			for _, pt := range r.parts {
				hot = hot || (pt.field != "" && pt.field == focus)
			}
			if hot {
				edge = keyStyle.Render("▌") + " "
				focusLine = len(b)
			}
			label := dimStyle.Render(pad(r.label, lw-2))
			if hot && rv.editing {
				rv.edit.Width = max(10, vw-2)
				b = append(b, edge+label+rv.edit.View())
				continue
			}
			var vals []string
			for _, pt := range r.parts {
				st := inkStyle
				if hot && pt.field == focus && len(r.parts) > 1 {
					st = selStyle
				}
				vals = append(vals, st.Render(printable(pt.text)))
			}
			val := strings.Join(vals, dimStyle.Render(" · "))
			if len(r.parts) == 1 {
				// a long value wraps under itself
				ls := wrapLines(printable(r.parts[0].text), vw)
				b = append(b, edge+label+inkStyle.Render(ls[0]))
				for _, l := range ls[1:] {
					b = append(b, strings.Repeat(" ", lw)+inkStyle.Render(l))
				}
			} else {
				b = append(b, edge+label+trunc(val, vw))
			}
			for _, m := range r.more {
				b = append(b, strings.Repeat(" ", lw)+faintStyle.Render(trunc(printable(m), vw)))
			}
			for _, x := range r.warns {
				b = append(b, wrapPrefixed(warnStyle, strings.Repeat(" ", lw)+"! ", x, w)...)
			}
			for _, x := range r.errs {
				b = append(b, wrapPrefixed(errStyle, strings.Repeat(" ", lw)+"✕ ", x, w)...)
			}
		}
		for i, st := range s.steps {
			b = append(b, wrapNumbered(i+1, st.text, w)...)
			if st.detail != "" {
				for _, l := range wrapLines(printable(st.detail), w-6) {
					b = append(b, "     "+faintStyle.Render(l))
				}
			}
		}
		b = append(b, s.lines...)
	}
	return b, focusLine
}

var _ = app.Plan{}
