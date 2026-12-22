package tui

import (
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
	s   aiSend
	err error
}

// aiSignIn handles the answer to the sign-in question before the planner
// sees it. Cancelling leaves the question open.
func (m *Model) aiSignIn(s aiSend) tea.Cmd {
	p := m.ai()
	provider := model.ProviderAnthropic
	if p.q != nil && p.q.Provider != "" {
		provider = p.q.Provider
	}
	proceed := func(m *Model) tea.Cmd {
		s.signedIn = true
		return m.aiSubmit(s)
	}
	switch s.value {
	case app.SignInSubscription:
		m.modal = &modal{
			title: "Make a token with your Claude subscription",
			body: []string{"agentctl runs `claude setup-token` in this terminal. It opens your browser once",
				"and prints a token. Copy it, then paste it on the next screen.",
				"The token is stored encrypted in this workspace and is used for Claude Code agents only."},
			opts: []option{
				{"enter", "run claude setup-token", func() tea.Cmd {
					c := exec.Command("claude", "setup-token")
					c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
					return tea.ExecProcess(c, func(err error) tea.Msg { return claudeSetupTokenDoneMsg{s, err} })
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
	m.claudeTokenForm(func(m *Model) tea.Cmd {
		s := msg.s
		s.signedIn = true
		return m.aiSubmit(s)
	})
	return nil
}
