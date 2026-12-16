package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// The assistant screen (key A on the agents screen). All logic lives in
// app.AssistSession: the model only proposes, the allowlist is checked in
// code, and every step waits for y here. See docs/assistant.md.

const scrAssist screen = "assist"

// assistBackendFn picks the backend; tests replace it.
var assistBackendFn = func(st *model.State, codex bool) (app.AssistBackend, error) {
	if codex {
		// the user accepted app.AssistCodexWarning for this request
		return app.NewAssistBackend(app.AssistBackendOpts{Name: app.BackendCodex, FileAccessOK: true}, st)
	}
	return app.NewAssistBackend(app.AssistBackendOpts{}, st) // auto never picks codex
}

type assistPhase int

const (
	apCompose  assistPhase = iota // typing the request
	apReview                      // showing what will be sent
	apThinking                    // waiting for the model
	apSteps                       // one proposal at a time
	apRunning                     // a step runs
	apDone
)

type assistState struct {
	phase    assistPhase
	in       textinput.Model
	edit     textinput.Model
	editing  bool
	sess     *app.AssistSession
	backend  string
	system   string
	user     string
	expanded bool
	scroll   int
	turn     *app.AssistTurn
	idx      int
	log      []string
	err      string
	seq      int
	codex    bool // the user chose codex and accepted the file-access warning
}

type (
	assistReadyMsg struct {
		seq          int
		sess         *app.AssistSession
		backend      string
		system, user string
		err          error
	}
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

func (m *Model) assist() *assistState {
	return stateOf(m, scrAssist, func() *assistState { return &assistState{} })
}

func newAssistInput(prompt, placeholder string) textinput.Model {
	in := textinput.New()
	in.Prompt = prompt
	in.Placeholder = placeholder
	in.CharLimit = 2000
	in.Cursor.SetMode(cursor.CursorStatic)
	return in
}

type assistScreen struct{}

func (assistScreen) ID() screen          { return scrAssist }
func (assistScreen) Title(*Model) string { return "assistant" }
func (assistScreen) Headed() bool        { return true }
func (assistScreen) Keys() []OpenKey     { return []OpenKey{{Key: "A"}} }

// Help is empty: the registry test pins the built-in help rows. The keys are
// in docs/tui.md and in the screen footer.
func (assistScreen) Help() []HelpRow { return nil }

func (assistScreen) Init(m *Model) tea.Cmd {
	a := m.assist()
	seq := a.seq + 1
	*a = assistState{seq: seq, in: newAssistInput("> ", "what should I set up? e.g. AWS for my deploy bot with S3 read access")}
	return a.in.Focus()
}

func (assistScreen) Typing(m *Model) bool {
	a := m.assist()
	return a.phase == apCompose || a.editing
}

func (assistScreen) Other(m *Model, msg tea.Msg) tea.Cmd {
	a := m.assist()
	var cmd tea.Cmd
	switch {
	case a.editing:
		a.edit, cmd = a.edit.Update(msg)
	case a.phase == apCompose:
		a.in, cmd = a.in.Update(msg)
	}
	return cmd
}

func (assistScreen) Msg(m *Model, msg tea.Msg) (tea.Cmd, bool) {
	a := m.assist()
	switch msg := msg.(type) {
	case assistReadyMsg:
		if msg.seq != a.seq {
			return nil, true
		}
		m.clearBusy("preparing the request…")
		if msg.err != nil {
			a.phase, a.err = apCompose, msg.err.Error()
			return a.in.Focus(), true
		}
		a.sess, a.backend, a.system, a.user = msg.sess, msg.backend, msg.system, msg.user
		a.phase, a.err = apReview, ""
		return nil, true
	case assistTurnMsg:
		if msg.seq != a.seq {
			return nil, true
		}
		m.clearBusy("waiting for the assistant…")
		if msg.err != nil {
			a.phase, a.err = apDone, msg.err.Error()
			return nil, true
		}
		a.turn, a.idx, a.phase = msg.turn, -1, apSteps
		if msg.turn.Message != "" {
			a.log = append(a.log, "assistant: "+msg.turn.Message)
		}
		return m.assistAdvance(), true
	case assistRanMsg:
		if msg.seq != a.seq {
			return nil, true
		}
		m.clearBusy("running…")
		a.phase = apSteps
		res := okStyle.Render("ran ") + msg.line
		if msg.err != nil {
			res = errStyle.Render("failed ") + msg.line + ": " + msg.err.Error()
		}
		a.log = append(a.log, res)
		if o := strings.TrimSpace(msg.out); o != "" {
			for _, l := range strings.Split(o, "\n") {
				a.log = append(a.log, "    "+dimStyle.Render(l))
			}
		}
		return m.assistAdvance(), true
	}
	return nil, false
}

// assistAdvance moves to the next proposal that needs the user; refused ones
// are logged and skipped. After the last one it asks the model again.
func (m *Model) assistAdvance() tea.Cmd {
	a := m.assist()
	for {
		a.idx++
		if a.idx >= len(a.turn.Proposals) {
			break
		}
		p := a.turn.Proposals[a.idx]
		if p.Refused != "" {
			a.log = append(a.log, errStyle.Render("refused ")+strings.Join(p.Argv, " ")+": "+p.Refused)
			continue
		}
		if p.Secret != nil {
			m.assistSecretForm(*p.Secret, p.Why)
		}
		return nil
	}
	if a.turn.Done || len(a.turn.Proposals) == 0 || a.sess.Approved() >= app.AssistMaxSteps {
		a.phase = apDone
		return nil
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
			body:  []string{fmt.Sprintf("%s %s is ALREADY SET.", sec.Kind, sec.Name), "Typing a new value will REPLACE it.", "", "Why the assistant says it needs it: " + why},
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
		a.log = append(a.log, okStyle.Render("stored ")+fmt.Sprintf("%s %s (the model is only told it is set)", sec.Kind, sec.Name))
		if seq == a.seq {
			return m.assistAdvance()
		}
		return nil
	}
	if sec.Kind == "provider" {
		// the settings screens' masked provider-key form (#25)
		m.setKeyForm(sec.Name, done)
		m.form.intro = append([]string{"The assistant asks: " + why}, m.form.intro...)
		return
	}
	f := newForm("The assistant needs a secret: " + sec.Name)
	f.intro = []string{why, "It is stored encrypted and never sent to the model. esc skips it."}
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

func (assistScreen) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	a := m.assist()
	switch a.phase {
	case apCompose:
		switch k.String() {
		case "esc":
			m.screen = scrAgents
			return m, nil
		case "enter":
			req := strings.TrimSpace(a.in.Value())
			if req == "" {
				return m, nil
			}
			return m, m.assistPrepare(req)
		}
		var cmd tea.Cmd
		a.in, cmd = a.in.Update(k)
		return m, cmd
	case apReview:
		switch k.String() {
		case "tab":
			a.expanded = !a.expanded
			a.scroll = 0
		case "up", "k":
			a.scroll = max(0, a.scroll-1)
		case "down", "j":
			a.scroll++
		case "enter":
			return m, m.assistAsk()
		case "b":
			if a.codex {
				a.codex = false
				return m, m.assistPrepare(a.sess.Request)
			}
			m.modal = &modal{
				title:  "Use Codex?",
				body:   wrapLines("WARNING: "+app.AssistCodexWarning, max(30, m.width-12)),
				opts:   []option{{"r", "use codex anyway", func() tea.Cmd { a.codex = true; return m.assistPrepare(a.sess.Request) }}, {"n", "cancel", nil}},
				cursor: 1,
			}
			return m, nil
		case "esc":
			a.phase = apCompose
			return m, a.in.Focus()
		}
		return m, nil
	case apSteps:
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
			a.log = append(a.log, "stopped")
			a.phase = apDone
		case "n":
			if p.Secret != nil {
				a.sess.Note("USER SKIPPED the secret " + p.Secret.Name + " (it is not set)")
			} else {
				a.sess.Note("USER SKIPPED " + p.Step.Line())
			}
			a.log = append(a.log, dimStyle.Render("skipped ")+m.assistLabel(p))
			return m, m.assistAdvance()
		case "e":
			if p.Secret == nil {
				a.edit = newAssistInput("agentctl ", "")
				a.edit.SetValue(strings.Join(p.Step.Argv, " "))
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
				if high {
					text = "HIGH RISK. " + text
				}
				body := append(wrapLines(step.Line(), max(30, m.width-12)), "")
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
	case apDone:
		if k.String() == "esc" || k.String() == "enter" {
			m.screen = scrAgents
			return m, loadCmd(m.app)
		}
	}
	return m, nil
}

// assistPrepare builds the backend and session and the exact first request.
func (m *Model) assistPrepare(req string) tea.Cmd {
	a := m.assist()
	seq := a.seq
	app0, codex := m.app, a.codex
	return m.startBusy("preparing the request…", func() tea.Msg {
		st, err := app0.Load()
		if err != nil {
			return assistReadyMsg{seq: seq, err: err}
		}
		be, err := assistBackendFn(st, codex)
		if err != nil {
			return assistReadyMsg{seq: seq, err: err}
		}
		s, err := app0.NewAssistSession(be, req)
		if err != nil {
			return assistReadyMsg{seq: seq, err: err}
		}
		sys, user := s.Preview(context.Background())
		return assistReadyMsg{seq: seq, sess: s, backend: be.Name(), system: sys, user: user}
	})
}

func (m *Model) assistRun(step app.AssistStep, confirmed bool) tea.Cmd {
	a := m.assist()
	a.phase = apRunning
	s, seq := a.sess, a.seq
	return m.startBusy("running…", func() tea.Msg {
		out, err := s.Execute(context.Background(), step, confirmed)
		return assistRanMsg{seq, step.Line(), out, err}
	})
}

func (m *Model) assistLabel(p app.AssistProposal) string {
	if p.Secret != nil {
		return "secret " + p.Secret.Kind + " " + p.Secret.Name
	}
	return p.Step.Line()
}

func (assistScreen) View(m *Model) (string, string) {
	a := m.assist()
	w := max(20, m.width-2)
	var b strings.Builder
	foot := hints("esc", "back")
	switch a.phase {
	case apCompose:
		b.WriteString(titleStyle.Render("AI setup assistant") + "\n")
		b.WriteString(dimStyle.Render("It only proposes steps. Each one is checked against an allowlist and runs only after you approve it.") + "\n")
		b.WriteString(dimStyle.Render("Secrets are never sent to it: you type them yourself in a hidden field.") + "\n\n")
		b.WriteString(a.in.View() + "\n")
		if a.err != "" {
			b.WriteString("\n" + errStyle.Render(trunc(a.err, w)) + "\n")
		}
		foot = hints("enter", "continue", "esc", "back")
	case apReview:
		b.WriteString(titleStyle.Render("Ready to send to "+a.backend) + "\n")
		b.WriteString(fmt.Sprintf("The first request is %d bytes: rules, a redacted view of your workspace (no secrets) and your request.\n", len(a.system)+len(a.user)))
		if a.expanded {
			lines := wrapLines("--- message ---\n"+a.user+"\n--- system rules ---\n"+a.system, w)
			start := min(a.scroll, max(0, len(lines)-1))
			end := min(len(lines), start+max(3, m.bodyHeight()-4))
			b.WriteString(dimStyle.Render(strings.Join(lines[start:end], "\n")) + "\n")
		} else {
			b.WriteString(dimStyle.Render("tab shows exactly what is sent.") + "\n")
		}
		foot = hints("enter", "send", "tab", "show/hide what is sent", "b", "switch to/from codex", "↑/↓", "scroll", "esc", "edit request")
	default:
		b.WriteString(titleStyle.Render("Assistant ("+a.backend+")") + dimStyle.Render(fmt.Sprintf("   %d/%d steps approved", approved(a), app.AssistMaxSteps)) + "\n\n")
		keep := max(3, m.bodyHeight()-9)
		start := max(0, len(a.log)-keep)
		for _, l := range a.log[start:] {
			b.WriteString(trunc(l, w) + "\n")
		}
		b.WriteString("\n")
		switch {
		case a.phase == apThinking:
			b.WriteString(dimStyle.Render("waiting for the assistant…") + "\n")
		case a.phase == apRunning:
			b.WriteString(dimStyle.Render("running…") + "\n")
		case a.phase == apDone:
			if a.err != "" {
				b.WriteString(errStyle.Render(trunc("error: "+a.err, w)) + "\n")
			}
			b.WriteString(dimStyle.Render("Finished.") + "\n")
			foot = hints("enter", "back")
		case a.idx >= 0 && a.idx < len(a.turn.Proposals):
			p := a.turn.Proposals[a.idx]
			b.WriteString(headStyle.Render(fmt.Sprintf("Step %d of %d", a.idx+1, len(a.turn.Proposals))) + "\n")
			if p.Secret != nil {
				b.WriteString("needs secret: " + p.Secret.Kind + " " + p.Secret.Name + "\n")
			} else {
				for _, l := range wrapLines(p.Step.Line(), w) {
					b.WriteString(keyStyle.Render(l) + "\n")
				}
				if p.Step.Risky {
					b.WriteString(warnStyle.Render("asks twice: it grants, removes or starts something") + "\n")
				}
			}
			for _, l := range wrapLines("why: "+p.Why, w) {
				b.WriteString(dimStyle.Render(l) + "\n")
			}
			if a.editing {
				b.WriteString("\n" + a.edit.View() + "\n")
				if a.err != "" {
					b.WriteString(errStyle.Render(trunc(a.err, w)) + "\n")
				}
				foot = hints("enter", "check and use", "esc", "cancel edit")
			} else {
				foot = hints("y", "approve (only y)", "n", "skip", "e", "edit", "s", "stop")
			}
		}
	}
	return b.String(), foot
}

func approved(a *assistState) int {
	if a.sess == nil {
		return 0
	}
	return a.sess.Approved()
}

func init() {
	register(assistScreen{})
	registerAction(Action{Name: "Assistant: ask AI to help set up", Group: "Assistant", Key: "A", Run: func(m *Model) tea.Cmd {
		return m.open(scrAssist)
	}})
}
