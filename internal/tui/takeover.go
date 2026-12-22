package tui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// takeOverMsg carries the review of a take-over.
type takeOverMsg struct {
	plan *app.TakeOverPlan
	opts app.TakeOverOpts
	err  error
}

func takeOverCmd(a *app.App, old string, o app.TakeOverOpts) tea.Cmd {
	return func() tea.Msg {
		p, err := a.TakeOver(context.Background(), old, o)
		return takeOverMsg{p, o, err}
	}
}

// canOfferTakeOver reports whether T applies: a managed agent that is stopped,
// or running but down.
func (m *Model) canOfferTakeOver(ag *model.Agent) bool {
	if !app.CanTakeOver(ag) {
		return false
	}
	if ag.Status != model.StatusRunning {
		return true
	}
	k := m.app.Keep(m.st, ag)
	return k != nil && (k.State == "down" || k.State == "waiting")
}

// startTakeOver is the T key of the list and the agent page.
func (m *Model) startTakeOver(ag *model.Agent) tea.Cmd {
	if ag == nil {
		return nil
	}
	if !m.canOfferTakeOver(ag) {
		m.setFlash(false, "%s is running: take over from an agent that is stopped or down (stop it first, or wait until it is down)", ag.Name)
		return nil
	}
	return m.startBusy("checking what a new agent needs to take over from "+ag.Name+"…", takeOverCmd(m.app, ag.Name, app.TakeOverOpts{}))
}

// takeState is what a take-over review needs besides its rows.
type takeState struct {
	plan *app.TakeOverPlan
	opts app.TakeOverOpts
}

// takeOverReview is the review of a take-over drawn by the generic review,
// with the same rows and words as a new agent: the plan's lines as rows, the
// schedule, session, commands and alerts as the planner words them, then the
// steps, warnings and errors.
func takeOverReview(p *app.TakeOverPlan, o app.TakeOverOpts) *aiReview {
	pl := &app.Plan{Agent: app.PlanAgent{Name: p.New}, Warnings: p.Warnings, Errors: p.Errors}
	rv := newAIReview(pl)
	rv.label, rv.side = "Review", "a new agent that takes over from "+p.Old
	rv.take = &takeState{p, o}
	agent := rvSection{}
	var roles rvSection
	roles.title = "Roles"
	for _, l := range p.Lines {
		switch l.Label {
		case "schedule":
			if p.ScheduleWords != "" {
				agent.rows = append(agent.rows, plain("schedule", p.ScheduleWords, "it does not run early: same as "+p.Old))
				agent.rows = append(agent.rows, plain("session", p.SessionText))
				continue
			}
			agent.rows = append(agent.rows, plain("schedule", "on demand · same"))
		case "access":
			if p.AccessText != "" {
				agent.rows = append(agent.rows, plain("access", p.AccessText))
			}
		case "commands", "alerts":
			// shown below with the planner's own rows
		case "role", "roles":
			roles.rows = append(roles.rows, plain(l.Label, l.Value))
		default:
			agent.rows = append(agent.rows, plain(l.Label, l.Value))
		}
	}
	rv.custom = []rvSection{agent}
	if len(roles.rows) > 0 {
		rv.custom = append(rv.custom, roles)
	}
	if len(p.Commands) > 0 {
		s := rvSection{title: "Commands it may run"}
		for _, cs := range p.Commands {
			row := rvRow{label: cs.Label, parts: []rvPart{{text: cs.Title}}, more: cs.Commands}
			if cs.Warning != "" {
				row.warns = []string{cs.Warning}
			}
			s.rows = append(s.rows, row)
		}
		rv.custom = append(rv.custom, s)
	}
	if al := p.Alerts; al != nil {
		s := rvSection{title: "Alerts", notes: []string{al.Source}}
		for _, r := range al.Rows {
			s.rows = append(s.rows, plain(r.Level, r.Text))
		}
		rv.custom = append(rv.custom, s)
	}
	var steps []rvStep
	for _, st := range p.Steps {
		steps = append(steps, rvStep{text: st})
	}
	rv.custom = append(rv.custom, rvSection{title: "When you press ctrl+s", steps: steps})
	if len(p.Errors) > 0 {
		e := rvSection{title: "Errors"}
		for _, x := range p.Errors {
			e.lines = append(e.lines, wrapPrefixed(errStyle, "  ✕ ", x, 200)...)
		}
		e.lines = append(e.lines, "  "+errStyle.Render("ctrl+s is off until these are fixed."))
		rv.custom = append(rv.custom, e)
	}
	return rv
}

func (rv *aiReview) takeKeys() string {
	t := rv.take
	other := "Codex"
	if t.plan.NewKind == model.KindCodex {
		other = "Claude Code"
	}
	if len(t.plan.Errors) > 0 {
		return hints("ctrl+a", "use "+other, "ctrl+p", "older transcripts", "esc", "cancel")
	}
	return hints("ctrl+s", "create "+t.plan.New, "ctrl+a", "use "+other, "ctrl+p", "older transcripts", "esc", "cancel")
}

// takeKey handles the keys of a take-over review. No input bar shows, and
// the keys are ctrl keys anyway, so a typed letter never changes the plan.
func (m *Model) takeKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	rv := m.aiCard
	t := rv.take
	p, o, old := t.plan, t.opts, t.plan.Old
	switch k.String() {
	case "esc":
		m.aiCard = nil
	case "ctrl+a":
		o.Kind = model.KindCodex
		if p.NewKind == model.KindCodex {
			o.Kind = model.KindClaudeCode
		}
		m.aiCard = nil
		return m, m.startBusy("checking…", takeOverCmd(m.app, old, o))
	case "ctrl+p":
		o.WithPredecessors = !o.WithPredecessors
		o.Kind = p.NewKind
		m.aiCard = nil
		return m, m.startBusy("checking…", takeOverCmd(m.app, old, o))
	case "up", "pgup":
		rv.off = max(0, rv.off-5)
	case "down", "pgdown":
		rv.off = min(rv.max, rv.off+5)
	case "ctrl+s":
		if len(p.Errors) > 0 {
			return m, nil
		}
		if len(p.Warnings) > 0 && !rv.seenEnd {
			rv.off = rv.max // the warning first, as the accept screen does
			return m, nil
		}
		m.aiCard = nil
		return m, m.startBusy("taking over from "+old+"…", func() tea.Msg {
			res, err := m.app.TakeOverExecute(context.Background(), p, nil)
			text := "Took over from " + old + ": " + p.New + " is running."
			if res != nil && len(res.Notes) > 0 && err == nil {
				text += " " + strings.Join(res.Notes, " ")
			}
			return opMsg{text, err}
		})
	}
	return m, nil
}

func (m *Model) onTakeOver(msg takeOverMsg) (tea.Model, tea.Cmd) {
	m.busy = ""
	if msg.err != nil {
		m.setFlash(false, "%v", msg.err)
		return m, nil
	}
	m.screen = scrAgents
	rv := takeOverReview(msg.plan, msg.opts)
	if ag, err := m.st.Agent(msg.plan.Old); err == nil && m.app != nil {
		if k := m.app.Keep(m.st, ag); k != nil && k.State == "down" {
			rv.headline = &rvHeadline{title: ag.Name + " is down", reason: fmt.Sprintf("tried %d times", k.Tries), detail: []string{k.Message}}
		}
	}
	m.aiCard = rv
	return m, m.aiFocus()
}

// takeOverWords is the word route of the assistant panel: a request that
// clearly asks for a take-over and names one agent opens the same review as
// ctrl+t; one that asks for it without naming one agent gets a question that
// lists the agents (stopped or down first). Anything else goes on to the AI.
func (m *Model) takeOverWords(text string) (tea.Cmd, bool) {
	if m.app == nil || m.st == nil {
		return nil, false
	}
	in := app.ReadTakeOverIntent(m.st, text)
	if !in.Asked {
		return nil, false
	}
	m.aiLog("you", text)
	m.ai().in.SetValue("")
	if len(in.Agents) == 1 {
		return m.startTakeOver(in.Agents[0]), true
	}
	var down, up []string
	for _, ag := range m.st.Agents {
		if !app.CanTakeOver(ag) {
			continue
		}
		if m.canOfferTakeOver(ag) {
			down = append(down, ag.Name)
		} else {
			up = append(up, ag.Name)
		}
	}
	names := append(down, up...)
	if len(names) == 0 {
		m.aiLog("note", "There is no managed agent to take over from.")
		return nil, true
	}
	if len(in.Agents) > 1 {
		names = nil
		for _, ag := range in.Agents {
			names = append(names, ag.Name)
		}
	}
	m.aiLog("note", "Which agent should the new one take over from? "+strings.Join(names, ", ")+". Say, for example: start a new agent that takes over from "+names[0]+".")
	return nil, true
}
