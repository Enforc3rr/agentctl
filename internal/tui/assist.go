package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// The general assistant inside the AI panel: the planner hands over requests
// that are not "deploy a new agent" (PlanTurn.Delegate). All logic lives in
// app.AssistSession: the model only proposes, the allowlist is checked in
// code, and every step waits for y here. See docs/assistant.md.

type assistPhase int

const (
	apThinking assistPhase = iota // waiting for the model
	apSteps                       // one proposal at a time
	apRunning                     // a step runs
)

type assistState struct {
	phase   assistPhase
	edit    textinput.Model
	editing bool
	sess    *app.AssistSession
	turn    *app.AssistTurn
	idx     int
	err     string
	seq     int
}

type (
	assistTurnMsg struct {
		seq  int
		turn *app.AssistTurn
		err  error
	}
	assistRanMsg struct {
		seq  int
		line string
		out  string
		err  error
	}
)

func (m *Model) assist() *assistState { return m.ai().dg }

func newAssistInput(prompt, placeholder string) textinput.Model {
	in := textinput.New()
	in.Prompt = prompt
	in.Placeholder = placeholder
	in.CharLimit = 2000
	in.Cursor.SetMode(cursor.CursorStatic)
	return in
}

func (m *Model) assistOnTurn(msg assistTurnMsg) tea.Cmd {
	a := m.assist()
	if a == nil || msg.seq != a.seq {
		return nil
	}
	m.clearBusy("waiting for the assistant…")
	if msg.err != nil {
		a.err = clean(msg.err.Error())
		return m.assistFinish("error: " + a.err)
	}
	a.turn, a.idx, a.phase = cleanDelegate(msg.turn), -1, apSteps
	if a.turn.Message != "" {
		m.aiLog("ai", a.turn.Message)
	}
	return m.assistAdvance()
}

func (m *Model) assistOnRan(msg assistRanMsg) tea.Cmd {
	a := m.assist()
	if a == nil || msg.seq != a.seq {
		return nil
	}
	m.clearBusy("running…")
	a.phase = apSteps
	res := okStyle.Render("ran ") + printable(msg.line)
	if msg.err != nil {
		res = errStyle.Render("failed ") + printable(msg.line) + ": " + printable(msg.err.Error())
	}
	m.aiLog("raw", res)
	if o := strings.TrimSpace(msg.out); o != "" {
		p := m.ai()
		p.setOut(printable(msg.line), o)
		m.aiLog("out", p.outText)
	}
	return m.assistAdvance()
}

// assistFinish ends the delegate's session and goes back to the chat.
func (m *Model) assistFinish(note string) tea.Cmd {
	p := m.ai()
	if note != "" {
		m.aiLog("note", note)
	}
	m.aiLog("note", fmt.Sprintf("Finished. %d/%d steps approved.", approved(p.dg), app.AssistMaxSteps))
	p.dg, p.phase, p.viewing = nil, aiIdle, false
	p.setOut("", "")
	return loadCmd(m.app)
}

// assistAdvance moves to the next proposal that needs the user; refused ones
// are logged and skipped. After the last one it asks the model again.
func (m *Model) assistAdvance() tea.Cmd {
	a := m.assist()
	if a == nil {
		return nil
	}
	for {
		a.idx++
		if a.idx >= len(a.turn.Proposals) {
			break
		}
		p := a.turn.Proposals[a.idx]
		if p.Refused != "" {
			m.aiLog("raw", errStyle.Render("refused ")+printable(strings.Join(p.Argv, " "))+": "+p.Refused)
			continue
		}
		if p.Secret != nil {
			m.assistSecretForm(*p.Secret, p.Why)
		}
		return nil
	}
	if a.turn.Done || len(a.turn.Proposals) == 0 || a.sess.Approved() >= app.AssistMaxSteps {
		return m.assistFinish("")
	}
	return m.assistAsk()
}

func (m *Model) assistAsk() tea.Cmd {
	a := m.assist()
	a.phase = apThinking
	s, seq := a.sess, a.seq
	return m.startBusy("waiting for the assistant…", func() tea.Msg {
		t, err := s.Next(context.Background())
		return assistTurnMsg{seq, t, err}
	})
}

// assistSecretForm asks for a secret in a masked field. The value goes to the
// encrypted state only: it is never shown again and never sent to the model.
func (m *Model) assistSecretForm(sec app.AssistSecret, why string) {
	a := m.assist()
	if sec.Exists {
		// Replacing a stored secret needs its own, explicit confirmation.
		m.modal = &modal{
			title: "Replace a stored secret?",
			body:  []string{fmt.Sprintf("%s %s is ALREADY SET.", printable(sec.Kind), printable(sec.Name)), "Typing a new value will REPLACE it.", "", "Why the assistant says it needs it: " + printable(why)},
			opts: []option{
				{"r", "replace it", func() tea.Cmd { m.assistSecretField(sec, why, true); return nil }},
				{"n", "keep it", func() tea.Cmd {
					a.sess.Note("USER KEPT the existing secret " + sec.Kind + " " + sec.Name)
					return m.assistAdvance()
				}},
			},
			cursor: 1,
		}
		return
	}
	m.assistSecretField(sec, why, false)
}

func (m *Model) assistSecretField(sec app.AssistSecret, why string, replace bool) {
	a := m.assist()
	s, seq := a.sess, a.seq
	done := func(m *Model) tea.Cmd {
		s.SecretStored(sec)
		m.aiLog("raw", okStyle.Render("stored ")+fmt.Sprintf("%s %s (the model is only told it is set)", sec.Kind, sec.Name))
		if seq == a.seq {
			return m.assistAdvance()
		}
		return nil
	}
	if sec.Kind == "provider" {
		// the settings screens' masked provider-key form (#25)
		m.setKeyForm(sec.Name, done)
		m.form.intro = append([]string{"The assistant asks: " + printable(why)}, m.form.intro...)
		return
	}
	f := newForm("The assistant needs a secret: " + printable(sec.Name))
	f.intro = []string{printable(why), "It is stored encrypted and never sent to the model. esc skips it."}
	f.addSecret("value", "paste it; nothing is echoed", true)
	f.submit = func() tea.Cmd {
		v := f.fields[0].in.Value()
		if err := s.SetSecret(sec, v, replace); err != nil {
			f.err = err.Error()
			return nil
		}
		f.fields[0].in.SetValue("")
		m.form = nil
		return done(m)
	}
	m.form = f
}

// assistKey handles keys while the delegate's proposals are open.
func (m *Model) assistKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	a := m.assist()
	if a == nil || a.phase != apSteps {
		return m, nil
	}
	if a.editing {
		switch k.String() {
		case "esc":
			a.editing = false
		case "enter":
			argv, err := splitCommand(a.edit.Value())
			if err == nil {
				var st app.AssistStep
				st, err = app.CheckAssistStep(argv, a.turn.Proposals[a.idx].Why, nil)
				if err == nil {
					a.turn.Proposals[a.idx].Step = st
					a.editing, a.err = false, ""
					return m, nil
				}
			}
			a.err = err.Error()
		default:
			var cmd tea.Cmd
			a.edit, cmd = a.edit.Update(k)
			return m, cmd
		}
		return m, nil
	}
	if a.idx < 0 || a.idx >= len(a.turn.Proposals) {
		return m, nil
	}
	p := a.turn.Proposals[a.idx]
	switch k.String() {
	case "esc", "s":
		a.sess.Note("The user stopped the session.")
		return m, m.assistFinish("stopped")
	case "n":
		if p.Secret != nil {
			a.sess.Note("USER SKIPPED the secret " + p.Secret.Name + " (it is not set)")
		} else {
			a.sess.Note("USER SKIPPED " + p.Step.Line())
		}
		m.aiLog("raw", dimStyle.Render("skipped ")+m.assistLabel(p))
		return m, m.assistAdvance()
	case "e":
		if p.Secret == nil {
			a.edit = newAssistInput("agentctl ", "")
			a.edit.SetValue(printable(strings.Join(p.Step.Argv, " ")))
			a.editing, a.err = true, ""
			return m, a.edit.Focus()
		}
	case "y": // only y: a held or typed-ahead enter must never approve
		if p.Secret != nil {
			m.assistSecretForm(*p.Secret, p.Why)
			return m, nil
		}
		if p.Step.Risky {
			step := p.Step
			text, high := a.sess.Explain(step)
			text = clean(text)
			if high {
				text = "HIGH RISK. " + text
			}
			body := append(wrapLines(stepLine(step), max(30, m.width-12)), "")
			body = append(body, wrapLines(text, max(30, m.width-12))...)
			m.modal = &modal{
				title:  "Really run this?",
				body:   body,
				opts:   []option{{"r", "run it", func() tea.Cmd { return m.assistRun(step, true) }}, {"n", "cancel", nil}},
				cursor: 1,
			}
			return m, nil
		}
		return m, m.assistRun(p.Step, false)
	}
	return m, nil
}

func (m *Model) assistRun(step app.AssistStep, confirmed bool) tea.Cmd {
	a := m.assist()
	a.phase = apRunning
	s, seq := a.sess, a.seq
	return m.startBusy("running…", func() tea.Msg {
		out, err := s.Execute(context.Background(), step, confirmed)
		return assistRanMsg{seq, stepLine(step), out, err}
	})
}

func (m *Model) assistLabel(p app.AssistProposal) string {
	if p.Secret != nil {
		return "secret " + printable(p.Secret.Kind+" "+p.Secret.Name)
	}
	return stepLine(p.Step)
}

// assistLines draws the open proposal at the end of the transcript.
func (m *Model) assistLines(w int) []string {
	a := m.assist()
	var out []string
	switch {
	case a == nil:
	case a.phase == apThinking:
		out = append(out, m.spin.View()+" "+dimStyle.Render("waiting for the assistant…"))
	case a.phase == apRunning:
		out = append(out, m.spin.View()+" "+dimStyle.Render("running…"))
	case a.idx >= 0 && a.idx < len(a.turn.Proposals):
		p := a.turn.Proposals[a.idx]
		out = append(out, headStyle.Render(fmt.Sprintf("Step %d of %d", a.idx+1, len(a.turn.Proposals)))+dimStyle.Render(fmt.Sprintf("   %d/%d approved", approved(a), app.AssistMaxSteps)))
		if p.Secret != nil {
			out = append(out, "needs secret: "+printable(p.Secret.Kind+" "+p.Secret.Name))
		} else {
			for _, l := range wrapLines(stepLine(p.Step), w) {
				out = append(out, keyStyle.Render(l))
			}
			if p.Step.Risky {
				out = append(out, warnStyle.Render("asks twice: it grants, removes or starts something"))
			}
		}
		for _, l := range wrapLines("why: "+p.Why, w) {
			out = append(out, dimStyle.Render(l))
		}
		if a.err != "" {
			out = append(out, errStyle.Render(trunc(a.err, w)))
		}
	}
	return out
}

func approved(a *assistState) int {
	if a.sess == nil {
		return 0
	}
	return a.sess.Approved()
}

func init() {
	registerAction(Action{Name: "Assistant: ask AI to help set up", Group: "Assistant", Key: "A", Run: func(m *Model) tea.Cmd {
		m.screen = scrAgents
		return m.aiFocus()
	}})
}
