package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// The role designer screen (key g on the roles screen). All logic is in
// app.Design: the model only proposes, the checks run in code, and a role is
// created only when c is pressed. See docs/role-designer.md.

const scrDesign screen = "design"

// designBackendFn picks the backend; tests replace it.
var designBackendFn = func(st *model.State) (app.AssistBackend, error) {
	return app.DesignBackend(app.AssistBackendOpts{}, st) // never picks codex
}

type designPhase int

const (
	dpCompose designPhase = iota
	dpReview              // what will be sent
	dpThinking
	dpResult
)

type designState struct {
	phase  designPhase
	in     textinput.Model
	req    app.DesignRequest
	d      *app.Design
	system string
	user   string
	show   bool
	cursor int
	scroll int
	err    string
	seq    int
}

type (
	designReadyMsg struct {
		seq          int
		system, user string
		err          error
	}
	designDoneMsg struct {
		seq int
		d   *app.Design
		err error
	}
	designActMsg struct {
		seq  int
		text string
		busy string
		err  error
	}
)

func (m *Model) design() *designState {
	return stateOf(m, scrDesign, func() *designState { return &designState{} })
}

type designScreen struct{}

func (designScreen) ID() screen          { return scrDesign }
func (designScreen) Title(*Model) string { return "role designer" }
func (designScreen) Keys() []OpenKey     { return []OpenKey{{Key: "g", From: scrRoles}} }
func (designScreen) Help() []HelpRow     { return nil }

func (designScreen) Init(m *Model) tea.Cmd {
	s := m.design()
	in := textinput.New()
	in.Prompt = "> "
	in.Placeholder = "e.g. read-only access to EKS in account 1234, cluster prod"
	in.CharLimit = 1000
	*s = designState{seq: s.seq + 1, in: in}
	return s.in.Focus()
}

func (designScreen) Typing(m *Model) bool { return m.design().phase == dpCompose }

func (designScreen) Other(m *Model, msg tea.Msg) tea.Cmd {
	s := m.design()
	if s.phase != dpCompose {
		return nil
	}
	var cmd tea.Cmd
	s.in, cmd = s.in.Update(msg)
	return cmd
}

func (designScreen) Msg(m *Model, msg tea.Msg) (tea.Cmd, bool) {
	s := m.design()
	switch msg := msg.(type) {
	case designReadyMsg:
		if msg.seq != s.seq {
			return nil, true
		}
		m.clearBusy("preparing the request…")
		if msg.err != nil {
			s.phase, s.err = dpCompose, msg.err.Error()
			return s.in.Focus(), true
		}
		s.phase, s.err, s.system, s.user = dpReview, "", msg.system, msg.user
		return nil, true
	case designDoneMsg:
		if msg.seq != s.seq {
			return nil, true
		}
		m.clearBusy("waiting for the assistant…")
		if msg.err != nil {
			s.phase, s.err = dpCompose, msg.err.Error()
			return s.in.Focus(), true
		}
		s.phase, s.d, s.cursor, s.err = dpResult, msg.d, 0, ""
		return nil, true
	case designActMsg:
		if msg.seq != s.seq {
			return nil, true
		}
		m.clearBusy(msg.busy)
		if msg.err != nil {
			s.err = msg.err.Error()
		} else {
			s.err = ""
			m.setFlash(true, "%s", msg.text)
		}
		return loadCmd(m.app), true
	}
	return nil, false
}

func (designScreen) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := m.design()
	switch s.phase {
	case dpCompose:
		switch k.String() {
		case "esc":
			m.screen = scrRoles
			return m, nil
		case "enter":
			text := strings.TrimSpace(s.in.Value())
			if text == "" {
				return m, nil
			}
			s.req = app.DesignRequest{Prompt: text}
			a, seq := m.app, s.seq
			return m, m.startBusy("preparing the request…", func() tea.Msg {
				sys, user, err := a.DesignPreview(context.Background(), s.req)
				return designReadyMsg{seq, sys, user, err}
			})
		}
		var cmd tea.Cmd
		s.in, cmd = s.in.Update(k)
		return m, cmd
	case dpReview:
		switch k.String() {
		case "esc":
			s.phase = dpCompose
			return m, s.in.Focus()
		case "tab":
			s.show, s.scroll = !s.show, 0
		case "up", "k":
			s.scroll = max(0, s.scroll-1)
		case "down", "j":
			s.scroll++
		case "enter":
			if m.busy != "" {
				return m, nil
			}
			s.phase = dpThinking
			a, seq, req, st := m.app, s.seq, s.req, m.st
			return m, m.startBusy("waiting for the assistant…", func() tea.Msg {
				be, err := designBackendFn(st)
				if err != nil {
					return designDoneMsg{seq: seq, err: err}
				}
				d, err := a.DesignRoles(context.Background(), be, req)
				return designDoneMsg{seq: seq, d: d, err: err}
			})
		}
	case dpResult:
		return m.designResultKey(k)
	}
	if k.String() == "esc" && s.phase == dpThinking {
		s.seq++ // ignore the answer
		m.busy = ""
		s.phase = dpCompose
		return m, s.in.Focus()
	}
	return m, nil
}

func (m *Model) designResultKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := m.design()
	n := len(s.d.Roles)
	switch k.String() {
	case "esc":
		m.screen = scrRoles
		return m, loadCmd(m.app)
	case "tab", "right", "l":
		s.cursor = (s.cursor + 1) % n
	case "left", "h":
		s.cursor = (s.cursor + n - 1) % n
	case "up", "k":
		s.scroll = max(0, s.scroll-1)
	case "down", "j":
		s.scroll++
	case "c":
		r := s.d.Roles[s.cursor]
		if m.busy != "" || !r.Creatable() {
			s.err = "this role cannot be created yet: fix the errors (e to edit)"
			return m, nil
		}
		d, i, seq := s.d, s.cursor, s.seq
		return m, m.startBusy("creating "+r.Name+"…", func() tea.Msg {
			err := d.Create(i)
			return designActMsg{seq, fmt.Sprintf("Created role %s. Bind it to an agent with b on the roles screen.", r.Name), "creating " + r.Name + "…", err}
		})
	case "e":
		m.designEditForm()
	}
	return m, nil
}

func (m *Model) designEditForm() {
	s := m.design()
	r := s.d.Roles[s.cursor]
	spec, _ := json.Marshal(r.Spec)
	f := newForm("Edit proposed role " + r.Name)
	f.intro = []string{"The spec is JSON on one line. It is checked again when you save; permissions you add are kept but flagged if they are not in the catalogue."}
	f.add("name", "", "", true).in.SetValue(r.Name)
	f.add("description", "", "", false).in.SetValue(r.Description)
	f.add("spec", "{}", "the module's role spec", true).in.SetValue(string(spec))
	f.submit = func() tea.Cmd {
		var sp map[string]any
		if err := json.Unmarshal([]byte(f.value(2)), &sp); err != nil {
			f.err = "spec is not valid JSON: " + err.Error()
			return nil
		}
		name, desc, d, i, seq := f.value(0), f.value(1), s.d, s.cursor, s.seq
		m.form = nil
		return m.startBusy("checking…", func() tea.Msg {
			return designActMsg{seq, "Checked again.", "checking…", d.SetSpec(i, name, desc, sp)}
		})
	}
	m.form = f
}

func (designScreen) View(m *Model) (string, string) {
	s := m.design()
	w := max(20, m.width-2)
	var b strings.Builder
	foot := hints("esc", "back")
	switch s.phase {
	case dpCompose:
		b.WriteString(titleStyle.Render("Design a role with AI") + "\n")
		b.WriteString(dimStyle.Render("Describe the access in plain words. It only proposes: every permission is checked against the catalogue and nothing is created until you press c.") + "\n\n")
		b.WriteString(s.in.View() + "\n")
		if s.err != "" {
			b.WriteString("\n" + errStyle.Render(trunc(s.err, w)) + "\n")
		}
		foot = hints("enter", "continue", "esc", "back")
	case dpReview:
		b.WriteString(titleStyle.Render("Ready to send") + "\n")
		fmt.Fprintf(&b, "The request is %d bytes: rules, module schemas, redacted module config, role names and your words (no secrets).\n", len(s.system)+len(s.user))
		if s.show {
			lines := wrapLines("--- message ---\n"+s.user+"\n--- system rules ---\n"+s.system, w)
			start := min(s.scroll, max(0, len(lines)-1))
			end := min(len(lines), start+max(3, m.bodyHeight()-4))
			b.WriteString(dimStyle.Render(strings.Join(lines[start:end], "\n")) + "\n")
		} else {
			b.WriteString(dimStyle.Render("tab shows exactly what is sent.") + "\n")
		}
		foot = hints("enter", "send", "tab", "show/hide", "esc", "edit request")
	case dpThinking:
		b.WriteString(titleStyle.Render("Designing…") + "\n" + dimStyle.Render("esc cancels.") + "\n")
		foot = hints("esc", "cancel")
	case dpResult:
		b.WriteString(m.designResultView(w))
		foot = hints("tab", "next role", "c", "create", "e", "edit", "↑/↓", "scroll", "esc", "back")
	}
	return b.String(), foot
}

func (m *Model) designResultView(w int) string {
	s := m.design()
	d := s.d
	var lines []string
	if d.Notes != "" {
		lines = append(lines, wrapLines(d.Notes, w)...)
		lines = append(lines, "")
	}
	var tabs []string
	for i, r := range d.Roles {
		t := fmt.Sprintf("%d %s", i+1, r.Name)
		if r.Created {
			t += " (created)"
		}
		if i == s.cursor {
			t = selStyle.Render("[" + t + "]")
		}
		tabs = append(tabs, t)
	}
	lines = append(lines, strings.Join(tabs, "  "), "")
	r := d.Roles[s.cursor]
	lines = append(lines, headStyle.Render(fmt.Sprintf("%s  (module %s)", r.Name, r.Module)))
	if r.Description != "" {
		lines = append(lines, r.Description)
	}
	for _, p := range r.Permissions {
		l := "  - " + p.ID
		if p.Why != "" {
			l += ": " + p.Why
		}
		lines = append(lines, wrapLines(l, w)...)
		for _, f := range p.Flags {
			lines = append(lines, "      "+warnStyle.Render("! "+f))
		}
	}
	shown := map[string]bool{}
	for _, p := range r.Permissions {
		for _, f := range p.Flags {
			shown[p.ID+": "+f] = true
		}
	}
	for _, x := range r.Warnings {
		if !shown[x] {
			lines = append(lines, warnStyle.Render("! "+x))
		}
	}
	if r.Notes != "" {
		lines = append(lines, "", "note: "+r.Notes)
	}
	for _, x := range r.Dropped {
		lines = append(lines, warnStyle.Render("dropped "+x.ID+": "+x.Reason))
	}
	for _, x := range r.Errors {
		lines = append(lines, errStyle.Render("error: "+x))
	}
	lines = append(lines, "", dimStyle.Render("spec:"))
	for _, l := range strings.Split(strings.TrimRight(r.SpecYAML(), "\n"), "\n") {
		lines = append(lines, dimStyle.Render("  "+l))
	}
	if s.err != "" {
		lines = append(lines, "", errStyle.Render(s.err))
	}
	start := min(s.scroll, max(0, len(lines)-1))
	end := min(len(lines), start+max(3, m.bodyHeight()))
	return strings.Join(lines[start:end], "\n") + "\n"
}

func init() {
	register(designScreen{})
	registerAction(Action{Name: "Role: design with AI", Group: "Roles", Key: "R, g", Run: func(m *Model) tea.Cmd {
		return m.open(scrDesign)
	}})
}
