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

// takeOverReview is the review of a take-over drawn by the generic review:
// the plan's lines as rows, its steps, its warnings and errors.
func takeOverReview(p *app.TakeOverPlan, o app.TakeOverOpts) *aiReview {
	pl := &app.Plan{Agent: app.PlanAgent{Name: p.New}, Warnings: p.Warnings, Errors: p.Errors}
	rv := newAIReview(pl)
	rv.label, rv.side = "Review", "a new agent that takes over from "+p.Old
	rv.take = &takeState{p, o}
	var rows []rvRow
	for _, l := range p.Lines {
		rows = append(rows, plain(l.Label, l.Value))
	}
	rv.custom = []rvSection{{rows: rows}}
	var steps []rvStep
	for _, s := range p.Steps {
		steps = append(steps, rvStep{text: s})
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
