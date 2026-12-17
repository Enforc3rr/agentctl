package tui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"unicode"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// The review card (mockup 9): everything the plan will create, editable,
// created all at once with ctrl+s. It is drawn over the agents screen.

type aiReviewPhase int

const (
	rvReview aiReviewPhase = iota
	rvRunning
	rvDone
	rvAccept // asking to accept the plan's warnings
)

var aiFields = []struct{ key, label string }{
	{"name", "name"}, {"kind", "agent"}, {"runtime", "runs in"}, {"model", "model"}, {"instructions", "instructions"},
}

type aiReview struct {
	plan    *app.Plan
	cur     int
	edit    textinput.Model
	editing bool
	err     string
	phase   aiReviewPhase
	res     *app.PlanResult

	accepted bool // the warnings were accepted (any edit resets it, as in the engine)
	off, max int  // scroll of a long card
	follow   bool // the focus moved: keep its row in view

	mu   sync.Mutex
	prog []string // steps reported by Execute, in order
}

func newAIReview(p *app.Plan) *aiReview {
	in := textinput.New()
	in.CharLimit = 4000
	return &aiReview{plan: p, edit: in}
}

func (rv *aiReview) progress() []string {
	rv.mu.Lock()
	defer rv.mu.Unlock()
	return append([]string(nil), rv.prog...)
}

func (rv *aiReview) field(key string) string {
	a := rv.plan.Agent
	switch key {
	case "name":
		return a.Name
	case "kind":
		return a.Kind
	case "runtime":
		return a.Runtime
	case "model":
		return a.Model
	}
	return a.Instructions
}

func (rv *aiReview) blocked() bool {
	if len(rv.plan.Errors) > 0 {
		return true
	}
	for _, r := range rv.plan.NewRoles {
		if len(r.Errors) > 0 {
			return true
		}
	}
	return false
}

// kindLabel and runtimeLabel are the wizard's words (app.LaunchAgents, the
// launch form's runtime choices) for the raw values of a plan.
func kindLabel(kind string) string {
	for _, l := range app.LaunchAgents() {
		if l.NameBase == kind {
			return l.Label
		}
	}
	for _, l := range app.LaunchAgents() {
		if l.Kind == kind && l.Provider == "" {
			return l.Label
		}
	}
	return kind
}

func runtimeLabel(rt string) string {
	switch rt {
	case "docker":
		return "Docker container"
	case "local":
		return "This machine"
	}
	return rt
}

// printable drops control characters (newlines become spaces) for display.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return ' '
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, s)
}

func hasStartStep(steps []string) bool {
	for _, s := range steps {
		if strings.HasPrefix(strings.ToLower(s), "start ") {
			return true
		}
	}
	return false
}

func (rv *aiReview) view(m *Model) string {
	w := min(m.width-10, 96)
	p := rv.plan
	var b []string
	sec := func(t string) { b = append(b, "", titleStyle.Render(t)) }
	title := "Review: deploy " + p.Agent.Name
	var sub []string
	switch rv.phase {
	case rvReview:
		sub = []string{"Everything below is created when you press ctrl+s. Nothing exists yet."}
	case rvRunning:
		title = "Creating " + p.Agent.Name + "…"
	case rvDone:
		title = "Created " + p.Agent.Name
		if rv.res != nil && rv.res.Failed != "" {
			title = "Stopped part way"
		}
	}
	if rv.phase == rvDone {
		return renderCardMax(m.width, w, title, rv.res != nil && rv.res.Failed != "", nil, strings.Join(rv.doneLines(w-8), "\n"))
	}
	if rv.phase == rvAccept {
		var l []string
		for _, x := range p.Warnings {
			for i, wl := range wrapLines(printable(x), w-14) {
				pre := "  "
				if i == 0 {
					pre = warnStyle.Render("! ")
				}
				l = append(l, pre+warnStyle.Render(wl))
			}
		}
		l = append(l, "", titleStyle.Render("Accept these warnings and create everything?"))
		return renderCardMax(m.width, w, "Warnings", false, nil, strings.Join(l, "\n"))
	}
	if rv.phase == rvRunning {
		return renderCardMax(m.width, w, title, false, nil, strings.Join(rv.runLines(m), "\n"))
	}
	sec("Agent")
	focusLine := 0
	for i, f := range aiFields {
		v := rv.field(f.key)
		if v == "" {
			if f.key == "model" {
				continue
			}
			v = "-"
		}
		edge := "  "
		if i == rv.cur {
			edge = keyStyle.Render("▌") + " "
			focusLine = len(b) - 1
		}
		if rv.editing && i == rv.cur {
			rv.edit.Width = max(10, w-24)
			v = rv.edit.View()
		} else if f.key == "instructions" {
			ls := wrapLines(printable(v), max(20, w-24))
			b = append(b, edge+dimStyle.Render(pad(f.label, 13))+inkStyle.Render(ls[0]))
			for _, l := range ls[1:] {
				b = append(b, strings.Repeat(" ", 15)+inkStyle.Render(l))
			}
			continue
		} else {
			switch f.key {
			case "kind":
				v = kindLabel(v)
			case "runtime":
				v = runtimeLabel(v)
			}
			v = trunc(inkStyle.Render(v), w-24)
		}
		b = append(b, edge+dimStyle.Render(pad(f.label, 13))+v)
	}
	if len(p.NewRoles) > 0 || len(p.Grants) > 0 {
		sec("Roles")
		isNew := map[string]bool{}
		for _, r := range p.NewRoles {
			isNew[r.Name] = true
			line := "  " + okStyle.Render("+") + " " + titleStyle.Render(r.Name) + "  " + okStyle.Render("new")
			if r.Summary != "" {
				line += "  " + dimStyle.Render(r.Summary)
			}
			b = append(b, trunc(line, w-8))
			for _, x := range r.Warnings {
				b = append(b, trunc("      "+warnStyle.Render("! "+x), w-8))
			}
			for _, x := range r.Errors {
				b = append(b, trunc("      "+errStyle.Render("✕ "+x), w-8))
			}
		}
		for _, g := range p.Grants {
			if !isNew[g] {
				b = append(b, "    "+inkStyle.Render(g)+"  "+faintStyle.Render("existing"))
			}
		}
	}
	for _, x := range p.Warnings {
		b = append(b, "", trunc(warnStyle.Render("! "+x), w-8))
	}
	sec("Steps")
	for i, s := range p.Steps {
		b = append(b, trunc(fmt.Sprintf("  %s  %s", faintStyle.Render(fmt.Sprint(i+1)), inkStyle.Render(s)), w-8))
	}
	if !hasStartStep(p.Steps) {
		state, st := "off", faintStyle
		if p.Agent.Start {
			state, st = "on", inkStyle
		}
		b = append(b, "  "+st.Render(fmt.Sprintf("%d  Start %s  (%s · space to toggle)", len(p.Steps)+1, p.Agent.Name, state)))
	} else {
		b = append(b, "  "+faintStyle.Render("space toggles starting the agent"))
	}
	if p.CLI != "" {
		b = append(b, "")
		for i, l := range strings.Split(p.CLI, "\n") {
			pre := "  "
			if i == 0 {
				pre = "  Same as: "
			}
			b = append(b, trunc(faintStyle.Render(pre+l), w-8))
		}
	}
	if len(p.Errors) > 0 {
		sec("Errors")
		for _, x := range p.Errors {
			b = append(b, trunc(errStyle.Render("  ✕ "+x), w-8))
		}
		b = append(b, "  "+errStyle.Render("ctrl+s is off until these are fixed."))
	}
	if rv.err != "" {
		b = append(b, "", trunc(errStyle.Render(rv.err), w-8))
	}
	b = b[min(1, len(b)):]
	// a short terminal: the subtitle goes and the card scrolls; moving the
	// focus keeps its row in view (pgup/pgdn scroll by hand)
	room := m.bodyTotal() - 4
	if len(b)+len(sub)+2 > room {
		sub = nil
		rv.max = max(0, len(b)-room+2)
		if rv.follow {
			rv.follow = false
			if focusLine < rv.off+1 {
				rv.off = max(0, focusLine-1)
			}
			if focusLine >= rv.off+room-2 {
				rv.off = focusLine - room + 3
			}
		}
		rv.off = max(0, min(rv.off, rv.max))
		end := min(len(b), rv.off+room-2)
		win := append([]string(nil), b[rv.off:end]...)
		if rv.off > 0 {
			win = append([]string{faintStyle.Render("↑ more")}, win...)
		}
		if end < len(b) {
			win = append(win, faintStyle.Render("↓ more"))
		}
		b = win
	} else {
		rv.off, rv.max = 0, 0
	}
	return renderCardMax(m.width, w, title, false, sub, strings.Join(b, "\n"))
}

func (rv *aiReview) runLines(m *Model) []string {
	prog := rv.progress()
	var out []string
	for i, s := range rv.plan.Steps {
		switch {
		case i < len(prog)-1:
			out = append(out, "  "+okStyle.Render("✓")+" "+inkStyle.Render(s))
		case i == len(prog)-1:
			out = append(out, "  "+m.spin.View()+" "+inkStyle.Render(s))
		default:
			out = append(out, "  "+faintStyle.Render("· "+s))
		}
	}
	return out
}

func (rv *aiReview) doneLines(w int) []string {
	r := rv.res
	var out []string
	if r == nil {
		return []string{errStyle.Render(rv.err)}
	}
	for _, s := range r.Created {
		out = append(out, "  "+okStyle.Render("✓")+" "+inkStyle.Render(s))
	}
	if r.Failed != "" {
		out = append(out, "  "+errStyle.Render("✕ "+r.Failed))
		if r.Err != nil {
			for _, l := range wrapLines("why: "+r.Err.Error(), w) {
				out = append(out, "    "+errStyle.Render(l))
			}
		}
		out = append(out, "", dimStyle.Render("What is listed above exists now. Nothing was rolled back."),
			dimStyle.Render("Esc goes back to the chat: ask for what is missing, or fix it on the Roles screen."))
		return out
	}
	next := "It is stopped: select it and press s to start it."
	if rv.plan.Agent.Start {
		next = "It was started: press enter on it to see it."
	}
	return append(out, "", dimStyle.Render(next), faintStyle.Render("esc closes this."))
}

func (rv *aiReview) footer() string {
	switch {
	case rv.phase == rvAccept:
		return hints("enter", "yes, create everything", "esc", "no")
	case rv.editing:
		return hints("enter", "apply", "esc", "cancel")
	case rv.phase == rvRunning:
		return hints("ctrl+c", "quit")
	case rv.phase == rvDone:
		return hints("esc", "close")
	case rv.blocked():
		return hints("e", "edit a field", "↑/↓", "field", "space", "toggle start", "esc", "back to chat")
	}
	return hints("ctrl+s", "create all", "e", "edit a field", "space", "toggle start", "esc", "back to chat")
}

// aiCardKey handles keys while the review card is open.
func (m *Model) aiCardKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	rv, p := m.aiCard, m.ai()
	ks := k.String()
	if rv.phase == rvRunning {
		return m, nil
	}
	if rv.phase == rvAccept {
		switch ks {
		case "enter":
			plan, err := p.planner.Edit("accept_warnings", "true")
			if err != nil {
				rv.phase, rv.err = rvReview, clean(err.Error())
				return m, nil
			}
			if plan != nil {
				rv.plan = cleanPlan(plan)
			}
			rv.accepted = true
			return m, m.aiExecute()
		case "esc":
			rv.phase = rvReview
		}
		return m, nil
	}
	if rv.editing {
		switch ks {
		case "esc":
			rv.editing, rv.err = false, ""
		case "enter":
			f := aiFields[rv.cur].key
			plan, err := p.planner.Edit(f, strings.TrimSpace(rv.edit.Value()))
			if err != nil {
				rv.err = clean(err.Error())
				return m, nil
			}
			if plan != nil {
				rv.plan = cleanPlan(plan)
			}
			rv.accepted = false
			rv.editing, rv.err = false, ""
		default:
			var cmd tea.Cmd
			rv.edit, cmd = rv.edit.Update(k)
			return m, cmd
		}
		return m, nil
	}
	switch ks {
	case "pgup":
		rv.off = max(0, rv.off-5)
	case "pgdown":
		rv.off = min(rv.max, rv.off+5)
	case "up", "k":
		rv.cur, rv.follow = max(0, rv.cur-1), true
	case "down", "j":
		rv.cur, rv.follow = min(len(aiFields)-1, rv.cur+1), true
	case "e", "enter":
		if rv.phase == rvReview {
			rv.edit.SetValue(printable(rv.field(aiFields[rv.cur].key)))
			rv.edit.CursorEnd()
			rv.editing, rv.err = true, ""
			return m, rv.edit.Focus()
		}
	case " ":
		if rv.phase == rvReview {
			plan, err := p.planner.Edit("start", fmt.Sprint(!rv.plan.Agent.Start))
			if err != nil {
				rv.err = clean(err.Error())
			} else if plan != nil {
				rv.plan, rv.err, rv.accepted = cleanPlan(plan), "", false
			}
		}
	case "ctrl+s":
		if rv.phase != rvReview {
			return m, nil
		}
		if rv.blocked() {
			rv.err = "Fix the errors first: ctrl+s is off while there are any."
			return m, nil
		}
		if len(rv.plan.Warnings) > 0 && !rv.accepted {
			rv.phase = rvAccept
			return m, nil
		}
		return m, m.aiExecute()
	case "esc":
		m.aiCard = nil
		if rv.phase == rvDone && rv.res != nil && rv.res.Failed == "" {
			// done: a fresh conversation next time
			p.planner, p.q = nil, nil
			m.selectAgent = rv.res.Agent
			return m, loadCmd(m.app)
		}
		if rv.phase == rvDone {
			return m, loadCmd(m.app)
		}
		m.aiLog("note", "Back in the chat. The plan is kept: ask for a change, or ask again.")
	}
	return m, nil
}

func (m *Model) aiExecute() tea.Cmd {
	rv, p := m.aiCard, m.ai()
	rv.phase, rv.err = rvRunning, ""
	p.seq++
	seq, pl := p.seq, p.planner
	return m.startBusy("creating…", func() tea.Msg {
		res, err := pl.Execute(context.Background(), func(step string) {
			rv.mu.Lock()
			rv.prog = append(rv.prog, step)
			rv.mu.Unlock()
		})
		return aiExecMsg{seq, res, err}
	})
}

func (m *Model) aiOnExec(msg aiExecMsg) tea.Cmd {
	p, rv := m.ai(), m.aiCard
	if msg.seq != p.seq || rv == nil {
		return nil
	}
	m.clearBusy("creating…")
	if msg.err != nil && msg.res == nil {
		// the engine refused (the plan changed, warnings not accepted): back to the review
		rv.phase, rv.err, rv.accepted = rvReview, clean(msg.err.Error()), false
		if pl := p.planner.Plan(); pl != nil {
			rv.plan = cleanPlan(pl)
		}
		return nil
	}
	rv.phase = rvDone
	rv.res = cleanResult(msg.res)
	if rv.res == nil {
		rv.res = &app.PlanResult{Failed: "nothing was reported; check agentctl agent list"}
	}
	switch r := rv.res; {
	case r.Failed != "":
		m.aiLog("err", "Stopped at: "+r.Failed)
	default:
		m.aiLog("ok", "Created "+r.Agent+": "+plural(len(r.Created), "step", "steps")+" done.")
	}
	return loadCmd(m.app)
}

var _ = lipgloss.Width
