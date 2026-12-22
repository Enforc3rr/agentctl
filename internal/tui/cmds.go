package tui

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

// Messages produced by background commands.
type (
	stateMsg struct {
		st   *model.State
		act  map[string]control.Activity
		last map[string]transcript.Meta
		err  error
		// alerts: read here, in the background, never while drawing
		marks map[string]app.AlertMark
		astat map[string]*app.AlertStatus
		hooks []app.WebhookInfo
		next  map[string]time.Time
	}
	tickMsg time.Time
	opMsg   struct {
		text string
		err  error
	}
	effMsg struct {
		agentID string
		perms   []app.ModulePerms
		err     error
	}
	modulesMsg struct{ infos []module.Info }
	catalogMsg struct {
		module string
		perms  []module.Permission
		err    error
	}
	bindPlanMsg struct {
		agent, role string
		changes     []module.Change
		err         error
	}
	unbindPlanMsg struct {
		agent, role string
		changes     []module.Change
		err         error
	}
	deletePlanMsg struct {
		agent string
		plans map[string][]module.Change
		err   error
	}
)

const refreshEvery = 3 * time.Second

func tickCmd() tea.Cmd {
	return tea.Tick(refreshEvery, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func loadCmd(a *app.App) tea.Cmd {
	return func() tea.Msg {
		st, err := a.Load()
		var act map[string]control.Activity
		var last map[string]transcript.Meta
		msg := stateMsg{err: err}
		if err == nil {
			a.RefreshStatus(st)
			act = a.Activity(st)
			last = a.LatestRuns(st)
			msg.marks = a.AlertMarks(st)
			msg.hooks = a.WebhooksIn(st)
			msg.next = a.NextRuns(st)
			msg.astat = map[string]*app.AlertStatus{}
			for _, ag := range st.Agents {
				if ag.Managed != nil && ag.Managed.Schedule != nil {
					msg.astat[ag.ID] = a.AlertStatusOf(st, ag)
				}
			}
		}
		msg.st, msg.act, msg.last = st, act, last
		return msg
	}
}

func opCmd(text string, f func() error) tea.Cmd {
	return func() tea.Msg { return opMsg{text, f()} }
}

func effCmd(a *app.App, agentID string) tea.Cmd {
	return func() tea.Msg {
		p, err := a.Effective(agentID, "")
		return effMsg{agentID, p, err}
	}
}

func modulesCmd(a *app.App) tea.Cmd {
	return func() tea.Msg {
		var infos []module.Info
		for _, m := range a.Modules() {
			infos = append(infos, m.Info())
		}
		return modulesMsg{infos}
	}
}

func catalogCmd(a *app.App, mod string) tea.Cmd {
	return func() tea.Msg {
		p, err := a.Catalog(mod, "")
		return catalogMsg{mod, p, err}
	}
}

func bindPlanCmd(a *app.App, agent, role string) tea.Cmd {
	return func() tea.Msg {
		ch, err := a.PlanBind(agent, role, "")
		return bindPlanMsg{agent, role, ch, err}
	}
}

func unbindPlanCmd(a *app.App, agent, role string) tea.Cmd {
	return func() tea.Msg {
		ch, err := a.PlanUnbind(agent, role)
		return unbindPlanMsg{agent, role, ch, err}
	}
}

func deletePlanCmd(a *app.App, agent string) tea.Cmd {
	return func() tea.Msg {
		p, err := a.PlanDeleteAgent(agent)
		return deletePlanMsg{agent, p, err}
	}
}
