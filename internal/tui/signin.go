package tui

import (
	"errors"
	"os"
	"os/exec"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// The agent's sign-in (plan 0048, mockup 31). The planner only asks the
// question (subscription or API key). The secret never passes through it: the
// panel takes it here, in a masked field, stores it encrypted, and only then
// answers the question.

// claudeSetupTokenDoneMsg arrives when `claude setup-token` has ended.
type claudeSetupTokenDoneMsg struct {
	proceed func(m *Model) tea.Cmd // what to do once the token is stored
	err     error
}

// aiSignIn handles the answer to the sign-in question before the planner
// sees it. Cancelling leaves the question open. A credential that is already
// stored (both are, when the question is asked only to choose) needs no
// field: the answer goes straight on.
func (m *Model) aiSignIn(s aiSend) tea.Cmd {
	p := m.ai()
	provider := model.ProviderAnthropic
	stored := false
	if p.q != nil {
		if p.q.Provider != "" {
			provider = p.q.Provider
		}
		for _, v := range p.q.Stored {
			stored = stored || v == s.value
		}
	}
	proceed := func(m *Model) tea.Cmd {
		s.signedIn = true
		return m.aiSubmit(s)
	}
	if stored {
		return proceed(m)
	}
	return m.signInStore(s.value, provider, proceed)
}

// signInStore takes the credential for a way to sign in (a token made by
// `claude setup-token`, or an API key) in a masked field, stores it, then
// calls proceed.
func (m *Model) signInStore(method, provider string, proceed func(m *Model) tea.Cmd) tea.Cmd {
	switch method {
	case app.SignInSubscription:
		m.modal = &modal{
			title: "Make a token with your Claude subscription",
			body: []string{"agentctl runs `claude setup-token` in this terminal. It opens your browser once and prints a token. Copy it, then paste it on the next screen.",
				"",
				"The token is stored encrypted in this workspace and is used for Claude Code agents only."},
			opts: []option{
				{"enter", "run claude setup-token", func() tea.Cmd {
					c := exec.Command("claude", "setup-token")
					c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
					return tea.ExecProcess(c, func(err error) tea.Msg { return claudeSetupTokenDoneMsg{proceed, err} })
				}},
				{"c", "cancel", nil},
			},
		}
		return nil
	default:
		m.setKeyForm(provider, proceed)
		return nil
	}
}

// aiChangeSignIn is the review's "i": switch the way the agent signs in. The
// planner says when the other one is not stored yet; it is then asked for here.
func (m *Model) aiChangeSignIn(method string) tea.Cmd {
	rv, p := m.aiCard, m.ai()
	if rv == nil || p.planner == nil {
		return nil
	}
	apply := func(m *Model) tea.Cmd {
		pl, err := m.ai().planner.Edit("signin", method)
		if err != nil {
			rv.err = clean(err.Error())
			return nil
		}
		if pl != nil {
			rv.plan = cleanPlan(pl)
		}
		rv.accepted, rv.err = false, ""
		return nil
	}
	pl, err := p.planner.Edit("signin", method)
	var need *app.SignInNeeded
	if errors.As(err, &need) {
		return m.signInStore(method, need.Provider, apply)
	}
	if err != nil {
		rv.err = clean(err.Error())
		return nil
	}
	if pl != nil {
		rv.plan = cleanPlan(pl)
	}
	rv.accepted, rv.err = false, ""
	return nil
}

// claudeTokenForm is the masked field for the token `claude setup-token` made.
func (m *Model) claudeTokenForm(onSaved func(m *Model) tea.Cmd) {
	f := newForm("Claude token")
	f.intro = []string{"Paste the token `claude setup-token` printed. It is stored encrypted in the workspace and shown only as set."}
	f.addSecret("token", "paste the token; it is hidden. It goes only into the container of a Claude Code agent.", true)
	f.submit = func() tea.Cmd {
		t := f.fields[0].in.Value()
		return m.saveCmd(f, "storing the Claude token…", "Stored the Claude token.", func() error {
			_, err := m.app.SetClaudeToken(t)
			return err
		}, onSaved)
	}
	m.form = f
}

func (m *Model) onClaudeSetupTokenDone(msg claudeSetupTokenDoneMsg) tea.Cmd {
	if msg.err != nil {
		m.setFlash(false, "claude setup-token did not finish: %v", msg.err)
		return nil
	}
	m.claudeTokenForm(msg.proceed)
	return nil
}
