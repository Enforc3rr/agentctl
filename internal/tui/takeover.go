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

func (m *Model) onTakeOver(msg takeOverMsg) (tea.Model, tea.Cmd) {
	m.busy = ""
	if msg.err != nil {
		m.setFlash(false, "%v", msg.err)
		return m, nil
	}
	p, o := msg.plan, msg.opts
	md := &modal{title: "Review: a new agent that takes over from " + p.Old}
	body := []string{}
	for _, l := range p.Lines {
		body = append(body, fmt.Sprintf("%s  %s", dimStyle.Render(fmt.Sprintf("%-13s", l.Label)), l.Value))
	}
	body = append(body, "", headStyle.Render("When you press ctrl+s"))
	for i, s := range p.Steps {
		body = append(body, fmt.Sprintf("  %d  %s", i+1, s))
	}
	if len(p.Warnings) > 0 {
		body = append(body, "")
	}
	for _, w := range p.Warnings {
		body = append(body, warnStyle.Render("! "+w))
	}
	for _, e := range p.Errors {
		body = append(body, errStyle.Render("x "+e))
	}
	md.body = body
	other := app.TakeOverOpts{Name: o.Name, Kind: model.KindCodex, WithPredecessors: o.WithPredecessors, Summarize: o.Summarize}
	word := "use Codex"
	if p.NewKind == model.KindCodex {
		other.Kind, word = model.KindClaudeCode, "use Claude Code"
	}
	old := p.Old
	if len(p.Errors) == 0 {
		md.opts = append(md.opts, option{"ctrl+s", "create " + p.New, func() tea.Cmd {
			return m.startBusy("taking over from "+old+"…", func() tea.Msg {
				res, err := m.app.TakeOverExecute(context.Background(), p, nil)
				text := "Took over from " + old + ": " + p.New + " is running."
				if res != nil && len(res.Notes) > 0 && err == nil {
					text += " " + strings.Join(res.Notes, " ")
				}
				return opMsg{text, err}
			})
		}})
	}
	md.opts = append(md.opts,
		option{"a", word, func() tea.Cmd { return m.startBusy("checking…", takeOverCmd(m.app, old, other)) }},
		option{"p", "toggle: also read the earlier agents' transcripts", func() tea.Cmd {
			o2 := o
			o2.WithPredecessors = !o.WithPredecessors
			return m.startBusy("checking…", takeOverCmd(m.app, old, o2))
		}},
		option{"esc", "cancel", nil})
	md.list = true
	md.cursor = 0
	m.modal = md
	return m, nil
}
