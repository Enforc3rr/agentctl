package tui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// The AI panel on the agents screen (plan 0039). The user types a request;
// the planner (app.Planner) asks what it needs as choices and returns a plan,
// which opens as a review card (aiplan.go). Requests that are not "deploy a
// new agent" come back as a Delegate: the general assistant's proposals, with
// approve / skip / edit / stop (assist.go). The model only proposes; nothing
// is created before ctrl+s on the review card.

const (
	scrAIPanel screen = "aipanel" // key of the panel's state; not a real screen
	aiWideMin         = 100       // columns from which the panel sits beside the list
)

var (
	// newPlannerFn builds the planner of one conversation; tests replace it.
	newPlannerFn = func(m *Model, be app.AssistBackend) (app.Planner, error) { return m.app.NewPlanner(be) }
	// assistBackendFn picks the backend; tests replace it. The zero options
	// mean automatic, which never picks codex.
	assistBackendFn = func(st *model.State, o app.AssistBackendOpts) (app.AssistBackend, error) {
		return app.NewAssistBackend(o, st)
	}
	// aiLookPath finds the claude and codex CLIs; tests replace it.
	aiLookPath = exec.LookPath
)

// aiGenericExamples fill the list when the modules that are on offer fewer
// than three of their own.
var aiGenericExamples = []string{
	"Check the health of my VMs every 5 minutes",
	"Review every pull request on my repo each morning",
	"Read our AWS account and tell me what costs the most",
}

// aiExamples are up to three example sentences: one from each module that is
// on and offers one (its flow info), then generic ones.
func (m *Model) aiExamples() []string {
	if c := stateOf(m, scrAIUses, func() *usesCache { return &usesCache{} }); c.ex != nil {
		return c.ex
	}
	return buildExamples(nil, nil)
}

// examplesMsg carries the examples built in the background for the store
// state taken at `at`.
type examplesMsg struct {
	at time.Time
	ex []string
}

// examplesCmd builds the examples off the UI thread: asking a module for its
// flow can touch files, so drawing never does it.
func examplesCmd(a *app.App) tea.Cmd {
	if a == nil {
		return nil
	}
	return func() tea.Msg {
		rows, _, _, at := a.StoreSnapshot()
		var its []modUse
		for _, r := range rows {
			if !r.Untrusted && r.On {
				its = append(its, modUse{name: r.Name, account: r.Selected, on: true})
			}
		}
		return examplesMsg{at: at, ex: buildExamples(a, its)}
	}
}

const exampleMax = 120

func buildExamples(a *app.App, mods []modUse) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if s != "" && !seen[s] && len(out) < 3 {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, it := range mods {
		if !it.on || a == nil {
			continue
		}
		mod, err := a.Module(it.name)
		if err != nil {
			continue
		}
		fl, ok := module.AsFlower(mod)
		if !ok {
			continue
		}
		f, err := fl.Flow(a.Env(it.name, nil))
		if err != nil {
			continue
		}
		ex := f.Example
		if it.account == "" {
			ex = strings.ReplaceAll(ex, " in {account}", "")
		}
		ex = clean(strings.ReplaceAll(ex, "{account}", app.Printable(it.account)))
		if r := []rune(ex); len(r) > exampleMax {
			ex = strings.TrimSpace(string(r[:exampleMax-1])) + "…"
		}
		add(ex)
	}
	for _, g := range aiGenericExamples {
		dup := false
		for _, o := range out { // a module's own sentence replaces the generic one on the same subject
			if strings.Join(strings.Fields(o)[:min(5, len(strings.Fields(o)))], " ") == strings.Join(strings.Fields(g)[:5], " ") {
				dup = true
			}
		}
		if !dup {
			add(g)
		}
	}
	return out
}

type aiPhase int

const (
	aiIdle      aiPhase = iota
	aiPreview           // showing what the first request sends
	aiWaiting           // a request is out
	aiSettingUp         // no AI configured: picking one
	aiDelegate          // the general assistant's proposals
)

// aiLine is one entry of the transcript. who is "you", "ai", "note", "err",
// "ok" or "raw" (already styled, one logical line).
type aiLine struct {
	who, text string
	at        time.Duration
}

// aiSend is a request that waits for the preview confirm or for the setup.
type aiSend struct {
	answer       bool
	text         string // ask: the text
	qid, value   string // answer
	shown        string // what the transcript shows for it
	retryOnError *app.PlanQuestion
	signedIn     bool // the sign-in question: the key or token is stored now
}

type aiPanel struct {
	focused bool
	away    bool // the first-agent screen has the input focused unless the user left it
	in      textinput.Model
	phase   aiPhase

	be      app.AssistBackend // the picked backend, nil when none works yet
	opts    app.AssistBackendOpts
	probed  bool
	planner app.Planner
	setup   *aiSetupState

	lines  []aiLine
	scroll int

	q      *app.PlanQuestion
	qCur   int
	qPick  map[int]bool
	other  bool // typing the "Other…" value of q
	ex     int  // focused example of the empty state
	prevQ  *app.PlanQuestion
	seq    int
	cancel context.CancelFunc

	pending  *aiSend
	system   string
	user     string
	expanded bool
	pscroll  int

	dg *assistState // the delegate's steps, while phase is aiDelegate

	store    *modStore // the module store, open over the conversation (ctrl+g)
	pct      int       // width of the side panel in percent (0: not read yet)
	full     bool      // ctrl+o: the panel takes the whole body
	outTitle string
	outText  string // the newest command output, for the viewer
	outLines []string
	outWidth int // widest line of outText
	outCount int
	viewing  bool
	vy, vx   int

	// pendingCmd keeps the last request's command for the preview tool.
	pendingCmd tea.Cmd
}

type aiSetupOpt struct {
	kind, label, hint, warn string
}

type aiSetupState struct {
	cur  int
	opts []aiSetupOpt
}

type (
	aiTurnMsg struct {
		seq  int
		turn *app.PlanTurn
		err  error
	}
	aiExecMsg struct {
		seq int
		res *app.PlanResult
		err error
	}
)

func (m *Model) ai() *aiPanel {
	return stateOf(m, scrAIPanel, func() *aiPanel {
		in := textinput.New()
		in.Prompt = "› "
		in.CharLimit = 2000
		in.Cursor.SetMode(cursor.CursorStatic)
		on := lipgloss.NewStyle().Background(surface)
		in.PromptStyle, in.TextStyle, in.PlaceholderStyle = on.Foreground(accent), on.Foreground(ink), on.Foreground(faint)
		in.Cursor.TextStyle = on.Foreground(ink)
		return &aiPanel{in: in}
	})
}

// aiEmptyAuto is whether the assistant is the whole screen because there are
// no agents: its input has the focus from the start.
func (m *Model) aiEmptyAuto() bool {
	return m.app != nil && !m.setup && m.st != nil && m.screen == scrAgents && len(m.st.Agents) == 0
}

// aiFocused is true while the panel has the keys (letters are text).
func (m *Model) aiFocused() bool {
	if m.screen != scrAgents {
		return false
	}
	if m.aiEmptyAuto() {
		p := m.ai()
		if !p.away && !p.focused {
			p.focused = true
			p.in.Focus()
		}
	}
	p, ok := m.screenState[scrAIPanel].(*aiPanel)
	return ok && p.focused && m.aiLayout().mode != aiOff
}

func (m *Model) aiFocus() tea.Cmd {
	if m.app == nil || m.st == nil || m.screen != scrAgents {
		return nil
	}
	p := m.ai()
	m.aiProbe()
	p.focused, p.away = true, false
	return p.in.Focus()
}

func (m *Model) aiUnfocus() {
	p := m.ai()
	p.focused, p.full, p.viewing, p.away = false, false, false, true
	p.in.Blur()
}

// modalInPane is whether the open modal belongs to the assistant: it was
// started from the conversation, so it is drawn there, not over everything.
func (m *Model) modalInPane() bool {
	if m.modal == nil || m.modal.list || m.screen != scrAgents || m.aiLayout().mode == aiOff {
		return false
	}
	p, ok := m.screenState[scrAIPanel].(*aiPanel)
	return ok && p.focused
}

// aiLog adds a line to the transcript.
func (m *Model) aiLog(who, text string) {
	p := m.ai()
	p.lines = append(p.lines, aiLine{who: who, text: text, at: m.anim.clock})
	if len(p.lines) > 300 {
		p.lines = p.lines[len(p.lines)-300:]
	}
	p.scroll = 0
}

// aiProbe finds out whether a backend works: the panel then shows its name,
// or the setup.
func (m *Model) aiProbe() {
	p := m.ai()
	if p.probed || m.app == nil {
		return
	}
	p.probed = true
	st := m.st
	if fresh, err := m.app.Load(); err == nil {
		st = fresh
	}
	be, err := assistBackendFn(st, p.opts)
	if err != nil {
		p.be, p.setup = nil, m.aiSetupState()
		return
	}
	p.be, p.setup = be, nil
	if p.phase == aiSettingUp {
		p.phase = aiIdle
	}
}

func (m *Model) aiSetupState() *aiSetupState {
	s := &aiSetupState{}
	if _, err := aiLookPath("claude"); err == nil {
		s.opts = append(s.opts, aiSetupOpt{kind: "claude", label: "Use Claude Code on this machine", hint: "uses your login"})
	}
	if _, err := aiLookPath("codex"); err == nil {
		s.opts = append(s.opts, aiSetupOpt{kind: "codex", label: "Use Codex on this machine", warn: app.AssistCodexWarning})
	}
	s.opts = append(s.opts,
		aiSetupOpt{kind: model.ProviderAnthropic, label: "Anthropic API key", hint: "masked"},
		aiSetupOpt{kind: model.ProviderOpenAI, label: "OpenAI API key", hint: "masked, asks a model name"},
		aiSetupOpt{kind: model.ProviderOpenRouter, label: "OpenRouter API key", hint: "masked, asks a model name"},
	)
	return s
}

// ---- layout ----

const (
	aiOff      = iota
	aiSide     // the list on the left, the assistant on the right
	aiSolo     // the assistant alone: no agents yet, a narrow terminal, or ctrl+o
	aiListOnly // a narrow terminal with the list showing (tab switches)
)

// aiLay is the geometry of the agents screen. listW is the list pane's width
// including its left margin; panelX and panelW place the assistant.
type aiLay struct{ mode, listW, panelX, panelW, panelH int }

// aiGap is the space between the panes: a blank column, the divider, two blanks.
const aiGap = 4

func (m *Model) aiLayout() aiLay {
	if m.app == nil || m.setup || m.st == nil || m.screen != scrAgents {
		return aiLay{}
	}
	r := m.bodyTotal() - m.headRows()
	p, _ := m.screenState[scrAIPanel].(*aiPanel)
	solo := aiLay{aiSolo, 0, gutter, m.width - 2*gutter, r}
	if len(m.st.Agents) == 0 {
		return solo
	}
	if m.width < aiWideMin {
		if p != nil && p.focused {
			return solo
		}
		return aiLay{aiListOnly, m.width, 0, 0, r}
	}
	if p != nil && p.full && p.focused {
		return solo
	}
	list := max(34, m.width*(100-m.aiPct())/100)
	list = min(list, m.width-gutter-aiGap-gutter-40)
	lw := gutter + list
	px := lw + aiGap
	return aiLay{aiSide, lw, px, m.width - gutter - px, r}
}

// aiPct is the side panel's width in percent: the saved one, else 70.
func (m *Model) aiPct() int {
	p := m.ai()
	if p.pct == 0 {
		p.pct = app.AIPanelPct()
		if p.pct == 0 {
			p.pct = 70
		}
	}
	return p.pct
}

// aiResizeKey handles ctrl+left, ctrl+right and ctrl+o (side layout only).
func (m *Model) aiResizeKey(ks string) bool {
	if ks != "ctrl+left" && ks != "ctrl+right" && ks != "ctrl+o" {
		return false
	}
	if m.aiLayout().mode == aiOff || m.width < aiWideMin || len(m.st.Agents) == 0 {
		return false
	}
	p := m.ai()
	if p.viewing { // the keys do nothing behind the output view
		return true
	}
	pct := m.aiPct()
	switch ks {
	case "ctrl+o":
		p.full = !p.full
		if p.full {
			p.focused = true
			p.away = false
			p.in.Focus()
		}
		return true
	case "ctrl+left":
		pct -= 10
	default:
		pct += 10
	}
	if p.full { // no visible effect in full width
		return true
	}
	p.pct = max(30, min(80, pct))
	app.SaveAIPanelPct(p.pct)
	return true
}

// aiSizeLabel is the faint note at the right of the assistant's title.
func (m *Model) aiSizeLabel() string {
	lay := m.aiLayout()
	switch {
	case lay.mode == aiSide:
		// the saved percentage is only the real share while no minimum width limits it
		if want := m.width * (100 - m.aiPct()) / 100; want < 34 || want > m.width-gutter-aiGap-gutter-40 {
			return "ctrl+←/→ resize"
		}
		return fmt.Sprintf("%d%%  ctrl+←/→", m.aiPct())
	case lay.mode == aiSolo && len(m.st.Agents) == 0:
		return "agents: none yet"
	case lay.mode == aiSolo && m.width >= aiWideMin:
		return "full width  ctrl+o back to split"
	}
	return ""
}

// aiHead is the assistant's title row.
func (m *Model) aiHead(w int) string {
	p := m.ai()
	m.aiProbe()
	name := "not set up"
	if p.be != nil {
		name = p.be.Name()
	}
	left := keyStyle.Render("✦") + " " + titleStyle.Render("Assistant") + "  " + dimStyle.Render(name)
	if side := m.aiSizeLabel(); side != "" {
		if gap := w - lipgloss.Width(left) - lipgloss.Width(side); gap >= 2 {
			left += strings.Repeat(" ", gap) + faintStyle.Render(side)
		}
	}
	return trunc(left, w)
}

// ---- drawing ----

// aiPrep sets what the input says before it is drawn.
func (m *Model) aiPrep() {
	p := m.ai()
	m.aiProbe()
	switch {
	case m.aiReviewTyping():
		p.in.Placeholder = "Describe what you want, or change anything"
	case p.other:
		p.in.Placeholder = "type your answer"
	case p.q != nil:
		p.in.Placeholder = "or type an answer"
	case p.setup != nil:
		p.in.Placeholder = "ask the assistant (set it up first)"
	case m.aiEmptyBlock():
		p.in.Placeholder = "For example: watch my servers and tell me when one is down"
	default:
		p.in.Placeholder = "Describe what you want"
	}
}

func (m *Model) aiFade(lines []string, at time.Duration) []string {
	if !m.fx() {
		return lines
	}
	t := m.easedP(at, enterDur)
	if t >= 1 {
		return lines
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = fadeANSI(l, t, fadeBG())
	}
	return out
}

// aiMoving is true while a new message fades in.
func (m *Model) aiMoving() bool {
	p, ok := m.screenState[scrAIPanel].(*aiPanel)
	if !ok || m.screen != scrAgents {
		return false
	}
	for i := len(p.lines) - 1; i >= 0 && i >= len(p.lines)-3; i-- {
		if m.anim.clock-p.lines[i].at < enterDur {
			return true
		}
	}
	return false
}

func aiWrap(s string, w int) []string {
	w = max(8, w)
	return strings.Split(ansi.Wrap(s, w, ""), "\n")
}

// aiPanelLines draws the assistant under its title: the module dots, the
// conversation or the open card, and the input bar. Exactly h lines of at most
// cw cells; prose and cards stay within measure.
func (m *Model) aiPanelLines(cw, h int) []string {
	p := m.ai()
	m.aiPrep()
	bw := measureW(cw)
	if m.aiEmptyBlock() {
		return m.aiEmptySolo(cw, h)
	}
	out := m.aiUsesLines(cw)
	out = append(out, "")
	inputRows := 1
	card := m.aiCardLines(bw, h-len(out))
	if card != nil && !m.aiReviewTyping() {
		inputRows = 0
	}
	bodyH := max(1, h-len(out)-inputRows)
	var body []string
	if card != nil {
		body = card
	} else {
		body = m.aiBody(bw, bodyH)
	}
	// the newest lines; PgUp shows older ones
	end := len(body) - p.scroll
	end = max(min(end, len(body)), 0)
	start := max(0, end-bodyH)
	if card != nil {
		start = 0
		end = min(len(body), bodyH)
	}
	win := body[start:end]
	if p.scroll > 0 && len(win) > 0 && card == nil {
		win[len(win)-1] = faintStyle.Render("↓ pgdn for newer")
	}
	for _, l := range win {
		out = append(out, trunc(l, cw))
	}
	for len(out) < h-inputRows {
		out = append(out, "")
	}
	if inputRows > 0 {
		if card != nil {
			out = append(out, m.aiInputBar(bw))
		} else {
			out = append(out, m.aiInputLine(bw))
		}
	}
	if len(out) > h {
		out = out[:h]
	}
	return out
}

// aiCardLines is the open card (the review, a Docker fix, a sign-in choice)
// as lines of the pane, or nil when there is none.
func (m *Model) aiCardLines(w, h int) []string {
	var lines []string
	switch {
	case m.modalInPane():
		lines = m.modal.paneLines(w, h)
	case m.aiCardShown():
		lines = m.aiCard.paneLines(m, w, h)
	default:
		return nil
	}
	return m.aiFade(lines, m.anim.cardAt)
}

// aiEmptyBlock is whether the assistant shows the first-agent screen: no agents,
// nothing said yet, nothing open.
func (m *Model) aiEmptyBlock() bool {
	p := m.ai()
	if m.st == nil || len(m.st.Agents) != 0 || len(p.lines) != 0 || p.q != nil || p.phase != aiIdle || p.store != nil || p.viewing || m.aiCardShown() || m.modalInPane() {
		return false
	}
	showSetup := p.setup != nil && p.pending == nil
	return !showSetup
}

func (m *Model) aiInputBar(w int) string {
	p := m.ai()
	prompt := lipgloss.Width(p.in.Prompt)
	p.in.Width = max(8, w-prompt-1)
	v := strings.TrimRight(p.in.View(), " ")
	if n := lipgloss.Width(v); n < w {
		v += lipgloss.NewStyle().Background(surface).Render(strings.Repeat(" ", w-n))
	}
	return v
}

func (m *Model) aiInputLine(cw int) string {
	p := m.ai()
	switch {
	case p.store != nil:
		return faintStyle.Render("esc goes back to the conversation")
	case p.phase == aiDelegate && p.dg != nil && p.dg.editing:
		p.dg.edit.Width = max(8, cw-len(p.dg.edit.Prompt)-1)
		return p.dg.edit.View()
	case p.phase == aiDelegate:
		return faintStyle.Render("y approve · n skip · e edit · s stop")
	case p.phase == aiPreview:
		return faintStyle.Render("enter sends it · esc goes back")
	case p.phase == aiWaiting:
		return faintStyle.Render("esc cancels")
	case p.phase == aiSettingUp || (p.setup != nil && p.pending == nil && p.q == nil && len(p.lines) == 0):
		return faintStyle.Render("enter picks one · esc goes back")
	}
	return m.aiInputBar(cw)
}

// aiBody lists the lines of the transcript and what is open at its end.
func (m *Model) aiBody(cw, bodyH int) []string {
	p := m.ai()
	var out []string
	if p.phase == aiPreview && p.expanded {
		return m.aiPreviewLines(cw, bodyH)
	}
	if p.store != nil {
		return p.store.lines(cw)
	}
	showSetup := p.phase == aiSettingUp || (p.setup != nil && p.pending == nil && len(p.lines) == 0 && p.phase == aiIdle)
	if len(p.lines) == 0 && p.phase == aiIdle && p.q == nil && !showSetup {
		return m.aiEmpty(cw)
	}
	for _, l := range p.lines {
		out = append(out, m.aiFade(m.aiRenderLine(l, cw), l.at)...)
	}
	switch {
	case showSetup && p.setup != nil:
		out = append(out, m.aiSetupLines(cw)...)
	case p.phase == aiPreview:
		out = append(out, m.aiPreviewSummary(cw)...)
	case p.phase == aiWaiting:
		out = append(out, m.spin.View()+" "+dimStyle.Render("thinking…"))
	case p.phase == aiDelegate:
		out = append(out, m.assistLines(cw)...)
	case p.q != nil:
		out = append(out, m.aiFitQuestion(cw, bodyH, len(out))...)
	}
	return out
}

func (m *Model) aiRenderLine(l aiLine, cw int) []string {
	if l.who != "raw" && l.who != "out" {
		l.text = clean(l.text)
	}
	var label string
	st := inkStyle
	switch l.who {
	case "you":
		label = dimStyle.Render("you")
	case "ai":
		label = keyStyle.Render("ai")
	case "err":
		st = errStyle
	case "ok":
		st = okStyle
	case "note":
		st = dimStyle
	case "raw", "out":
		st = lipgloss.NewStyle()
	}
	const lw = 4
	var out []string
	if l.who == "out" {
		return aiFoldOutput(l.text, cw)
	}
	if label != "" {
		for i, w := range aiWrap(l.text, cw-lw) {
			pre := strings.Repeat(" ", lw)
			if i == 0 {
				pre = label + strings.Repeat(" ", lw-lipgloss.Width(label))
			}
			out = append(out, pre+st.Render(w))
		}
		return append(out, "")
	}
	for _, w := range aiWrap(l.text, cw) {
		if l.who == "raw" {
			out = append(out, w)
		} else {
			out = append(out, st.Render(w))
		}
	}
	return out
}

func (m *Model) aiEmpty(cw int) []string {
	p := m.ai()
	var out []string
	for _, l := range aiWrap("Describe it in your own words. I ask for whatever is missing, show everything for review, and create nothing until you press ctrl+s.", cw) {
		out = append(out, dimStyle.Render(l))
	}
	out = append(out, "", faintStyle.Render("Or start from one of these"))
	out = append(out, m.aiExampleRows(cw, p)...)
	return out
}

// aiExampleRows are the numbered examples; the focused one has the bar.
func (m *Model) aiExampleRows(cw int, p *aiPanel) []string {
	var out []string
	for i, ex := range m.aiExamples() {
		sel := p.focused && p.in.Value() == "" && i == p.ex
		wrapped := aiWrap(ex, cw-6)
		for j, w := range wrapped {
			// the bar sits in a fixed two-column gutter; the number and the text never move
			num := "   "
			if j == 0 {
				num = faintStyle.Render(fmt.Sprint(i+1)) + "  "
			}
			edge := "  "
			if sel && j == 0 {
				edge = keyStyle.Render("▌") + " "
			}
			if sel {
				out = append(out, edge+barStyle.Render(pad(ansi.Strip(num)+w, cw-2)))
			} else {
				out = append(out, edge+num+inkStyle.Render(w))
			}
		}
	}
	return out
}

// aiEmptySolo is the first-agent screen: one question, the input right under
// it, three examples and what an agent can reach. The block is placed a little
// above the middle; its text is left-aligned.
func (m *Model) aiEmptySolo(cw, h int) []string {
	p := m.ai()
	bw := measureW(cw)
	blk := []string{titleStyle.Render("What should your first agent do?"), ""}
	for _, l := range aiWrap("Describe it in your own words. I ask for whatever is missing, show everything for review, and create nothing until you press ctrl+s.", bw) {
		blk = append(blk, dimStyle.Render(l))
	}
	blk = append(blk, "", m.aiInputBar(bw), "", faintStyle.Render("Or start from one of these"))
	blk = append(blk, m.aiExampleRows(bw, p)...)
	if dots := m.aiUsesLines(bw); len(dots) > 0 {
		blk = append(blk, "")
		blk = append(blk, dots...)
		blk = append(blk, faintStyle.Render("What an agent can reach. ctrl+g to change."))
	}
	top := max(0, (h-len(blk))/4)
	left := strings.Repeat(" ", max(0, (cw-bw)/2))
	out := make([]string, 0, h)
	for i := 0; i < top; i++ {
		out = append(out, "")
	}
	for _, l := range blk {
		out = append(out, left+l)
	}
	for len(out) < h {
		out = append(out, "")
	}
	return out[:h]
}

// aiOptionRow draws one choice with the selection bar when focused.
func aiOptionRow(cw int, focused bool, glyph, label, hint string) string {
	base := lipgloss.NewStyle()
	edge := "  "
	if focused {
		base = base.Background(selBg)
		edge = keyStyle.Render("▌") + " "
	}
	text := base.Foreground(ink).Render(glyph + " " + label)
	if hint != "" {
		text += base.Foreground(faint).Render("  " + hint)
	}
	text = trunc(text, cw-2)
	if n := lipgloss.Width(text); n < cw-2 {
		text += base.Render(strings.Repeat(" ", cw-2-n))
	}
	return edge + text
}

// aiOptions are the options of the open question, with "Other…" last.
func aiOptions(q *app.PlanQuestion) []app.PlanOption {
	opts := append([]app.PlanOption(nil), q.Options...)
	if q.AllowOther && q.Kind != "text" {
		opts = append(opts, app.PlanOption{Value: "", Label: "Other…"})
	}
	return opts
}

func aiModuleLabel(mod string) string {
	switch {
	case mod == "":
		return "Agent"
	case len(mod) <= 3:
		return strings.ToUpper(mod)
	}
	return capitalize(mod)
}

func (m *Model) aiQuestionLines(cw int) (out []string, focus, next int) {
	p, q := m.ai(), m.ai().q
	next = -1
	head := keyStyle.Render(aiModuleLabel(q.Module))
	if q.Extra {
		head += faintStyle.Render(" · extra")
	}
	head += "  "
	ind := lipgloss.Width(head)
	pad := strings.Repeat(" ", ind)
	for i, l := range aiWrap(q.Prompt, cw-ind) {
		if i == 0 {
			out = append(out, head+titleStyle.Render(l))
		} else {
			out = append(out, pad+titleStyle.Render(l))
		}
	}
	if q.Hint != "" {
		for _, l := range aiWrap(q.Hint, cw-ind) {
			out = append(out, pad+faintStyle.Render(l))
		}
	}
	out = append(out, "")
	opts := aiOptions(q)
	for i, o := range opts {
		glyph := "○"
		switch {
		case q.Kind == "multi" && p.qPick[i]:
			glyph = "●"
		case q.Kind != "multi" && i == p.qCur:
			glyph = "●"
		}
		if i == p.qCur {
			focus = len(out)
		}
		out = append(out, strings.Repeat(" ", ind-2)+aiOptionRow(cw-ind+2, i == p.qCur && !p.other, glyph, o.Label, o.Hint))
	}
	if p.qCur >= 0 && p.qCur < len(opts) && opts[p.qCur].Warning != "" {
		for _, l := range aiWrap("! "+opts[p.qCur].Warning, cw-ind) {
			out = append(out, pad+warnStyle.Render(l))
		}
	}
	if q.Kind != "text" {
		keys := hints("enter", "choose", "↑/↓", "move", "1-9", "pick", "esc", "back")
		if q.Kind == "multi" {
			keys = hints("space", "tick", "enter", "answer", "↑/↓", "move", "esc", "back")
		}
		out = append(out, "")
		for _, kr := range keyRows(keys, cw-ind) {
			out = append(out, pad+kr)
		}
	}
	if len(q.Next) > 0 || q.Steps > 1 {
		next = len(out)
		out = append(out, "")
		line := ""
		if q.Steps > 1 || q.Step > 1 {
			line = fmt.Sprintf("Step %d of %d.", q.Step, q.Steps)
		}
		if len(q.Next) > 0 {
			next := strings.Join(q.Next, " · ")
			if !strings.ContainsAny(next[max(0, len(next)-1):], ".?!") {
				next += "."
			}
			line = strings.TrimSpace(line + " Next: " + next)
		}
		for _, l := range aiWrap(line, cw-ind) {
			out = append(out, pad+faintStyle.Render(l))
		}
	}
	return out, focus, next
}

// aiFitQuestion draws the open question so that its header and the focused
// option are always visible: older chat scrolls away first, then the "Next"
// line, then options far from the focus.
func (m *Model) aiFitQuestion(cw, bodyH, before int) []string {
	q, focus, next := m.aiQuestionLines(cw)
	if len(q) <= bodyH {
		return q
	}
	if next >= 0 {
		q = q[:next]
	}
	if len(q) <= bodyH {
		return q
	}
	// pin the header (rows before the options), window the options around the focus
	first := 0
	for i := range q {
		if strings.Contains(q[i], "●") || strings.Contains(q[i], "○") {
			first = i
			break
		}
	}
	head := q[:first]
	for len(head) > 1 && len(head)+1 > bodyH {
		head = append(head[:1:1], head[2:]...) // drop hint lines, keep the title
	}
	room := max(1, bodyH-len(head))
	rest := q[first:]
	f := max(0, focus-first)
	start := max(0, min(f-room+1, len(rest)-room))
	if f < room {
		start = 0
	}
	return append(append([]string(nil), head...), rest[start:min(len(rest), start+room)]...)
}

func (m *Model) aiSetupLines(cw int) []string {
	p := m.ai()
	out := []string{titleStyle.Render("Set up the assistant"), ""}
	for _, l := range aiWrap("The assistant has no AI tool yet. Pick one; the key is stored encrypted and never shown or sent anywhere else.", cw) {
		out = append(out, dimStyle.Render(l))
	}
	out = append(out, "")
	for i, o := range p.setup.opts {
		glyph := "○"
		if i == p.setup.cur {
			glyph = "●"
		}
		out = append(out, aiOptionRow(cw, p.focused && i == p.setup.cur, glyph, o.label, o.hint))
	}
	if o := p.setup.opts[p.setup.cur]; o.warn != "" {
		for _, l := range aiWrap("! "+o.warn, cw-2) {
			out = append(out, "  "+warnStyle.Render(l))
		}
	}
	return out
}

func (m *Model) aiPreviewSummary(cw int) []string {
	p := m.ai()
	name := "the assistant"
	if p.be != nil {
		name = p.be.Name()
	}
	out := []string{titleStyle.Render("Ready to send to " + name)}
	msg := fmt.Sprintf("The first request is %d bytes: rules, a redacted view of your workspace (no secrets) and your request.", len(p.system)+len(p.user)+len(p.pending.text))
	for _, l := range aiWrap(msg, cw) {
		out = append(out, dimStyle.Render(l))
	}
	return append(out, faintStyle.Render("tab shows exactly what is sent."))
}

func (m *Model) aiPreviewLines(cw, bodyH int) []string {
	p := m.ai()
	req := ""
	if p.pending != nil {
		req = p.pending.text
		if p.pending.answer {
			req = p.pending.shown
		}
	}
	all := aiWrap("--- your request ---\n"+req+"\n--- message ---\n"+p.user+"\n--- system rules ---\n"+p.system, cw)
	start := min(p.pscroll, max(0, len(all)-1))
	end := min(len(all), start+max(3, bodyH))
	out := make([]string, 0, end-start)
	for _, l := range all[start:end] {
		out = append(out, dimStyle.Render(l))
	}
	return out
}

// ---- sending ----

// aiSubmit starts a request: ask (free text) or answer (a choice).
func (m *Model) aiSubmit(s aiSend) tea.Cmd {
	p := m.ai()
	if s.answer && s.qid == app.SignInQuestionID && !s.signedIn {
		return m.aiSignIn(s)
	}
	if !s.answer {
		if cmd, ok := m.takeOverWords(s.text); ok {
			return cmd
		}
	}
	m.aiProbe()
	if p.be == nil {
		p.pending, p.phase = &s, aiSettingUp
		return nil
	}
	if p.planner == nil {
		pl, err := newPlannerFn(m, p.be)
		if err != nil {
			m.aiLog("err", clean(err.Error()))
			return nil
		}
		p.planner = pl
		p.system, p.user = pl.Preview(context.Background())
		p.system, p.user = clean(p.system), clean(p.user)
		p.pending, p.phase, p.expanded, p.pscroll = &s, aiPreview, false, 0
		return nil
	}
	return m.aiDispatch(s)
}

func (m *Model) aiDispatch(s aiSend) tea.Cmd {
	p := m.ai()
	shown := s.text
	if s.answer {
		shown = s.shown
	}
	m.aiLog("you", shown)
	p.prevQ, p.q, p.other = p.q, nil, false
	p.phase, p.pending = aiWaiting, nil
	p.in.SetValue("")
	p.seq++
	seq, pl := p.seq, p.planner
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	run := func() tea.Msg {
		var t *app.PlanTurn
		var err error
		if s.answer {
			t, err = pl.Answer(ctx, s.qid, s.value)
		} else {
			t, err = pl.Ask(ctx, s.text)
		}
		return aiTurnMsg{seq, t, err}
	}
	p.pendingCmd = run
	return m.startBusy("waiting for the assistant…", run)
}

func (m *Model) aiSetQuestion(q *app.PlanQuestion) {
	p := m.ai()
	p.q, p.qCur, p.qPick, p.other = q, 0, map[int]bool{}, false
	for i, o := range aiOptions(q) {
		if q.Default != "" && o.Value == q.Default {
			p.qCur = i
			if q.Kind == "multi" {
				p.qPick[i] = true
			}
		}
		if q.Kind == "multi" && q.Default != "" {
			for _, d := range strings.Split(q.Default, ",") {
				if d == o.Value {
					p.qPick[i] = true
				}
			}
		}
	}
}

func (m *Model) aiOnTurn(msg aiTurnMsg) tea.Cmd {
	p := m.ai()
	if msg.seq != p.seq {
		return nil
	}
	m.clearBusy("waiting for the assistant…")
	p.cancel = nil
	p.phase = aiIdle
	if msg.err != nil {
		p.q, p.prevQ = p.prevQ, nil
		m.aiLog("err", clean(msg.err.Error()))
		return nil
	}
	p.prevQ = nil
	t := cleanTurn(msg.turn)
	if t == nil {
		return nil
	}
	if t.Message != "" {
		m.aiLog("ai", t.Message)
	}
	switch {
	case t.Delegate != nil && t.Session != nil:
		p.seq++
		p.dg = &assistState{sess: t.Session, turn: t.Delegate, idx: -1, seq: p.seq, phase: apSteps}
		p.phase = aiDelegate
		if t.Delegate.Message != "" && t.Delegate.Message != t.Message {
			m.aiLog("ai", t.Delegate.Message)
		}
		return m.assistAdvance()
	case t.Plan != nil:
		m.aiLog("note", "The plan is ready. Review it before anything is created.")
		m.aiCard = newAIReview(t.Plan)
	case t.Question != nil:
		m.aiSetQuestion(t.Question)
	}
	return nil
}

// aiMsg handles the messages of the panel's commands.
func (m *Model) aiMsg(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case aiTurnMsg:
		return m.aiOnTurn(msg), true
	case aiExecMsg:
		return m.aiOnExec(msg), true
	case claudeSetupTokenDoneMsg:
		return m.onClaudeSetupTokenDone(msg), true
	case dockerFixedMsg:
		return m.aiOnDockerFixed(msg), true
	case fixDoneMsg:
		return m.aiOnFixDone(msg), true
	case dockerWaitMsg:
		return m.aiOnDockerWait(msg), true
	case assistTurnMsg:
		return m.assistOnTurn(msg), true
	case assistRanMsg:
		return m.assistOnRan(msg), true
	}
	return nil, false
}

// ---- keys ----

func (m *Model) aiKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := m.ai()
	ks := k.String()
	if p.viewing {
		return m, m.aiViewKey(ks)
	}
	if p.store != nil {
		closed, cmd := p.store.key(m, k)
		if closed {
			p.store = nil
		}
		return m, cmd
	}
	if m.aiResizeKey(ks) {
		return m, nil
	}
	if ks == "v" && len(p.outLines) > 0 && p.phase == aiDelegate && p.dg != nil && !p.dg.editing {
		p.viewing, p.vy, p.vx = true, 0, 0
		return m, nil
	}
	switch ks {
	case "pgup":
		p.scroll += 5
		return m, nil
	case "pgdown":
		p.scroll = max(0, p.scroll-5)
		return m, nil
	}
	switch p.phase {
	case aiWaiting:
		if ks == "esc" {
			if p.cancel != nil {
				p.cancel()
			}
			p.seq++
			m.busy = ""
			p.phase, p.q, p.prevQ = aiIdle, p.prevQ, nil
			m.aiLog("note", "cancelled")
		}
		return m, nil
	case aiPreview:
		switch ks {
		case "tab":
			p.expanded, p.pscroll = !p.expanded, 0
		case "up":
			p.pscroll = max(0, p.pscroll-1)
		case "down":
			p.pscroll++
		case "enter":
			s := *p.pending
			return m, m.aiDispatch(s)
		case "esc":
			// back to the input with the text kept
			if p.pending != nil && !p.pending.answer {
				p.in.SetValue(p.pending.text)
				p.in.CursorEnd()
			}
			p.pending, p.phase, p.planner = nil, aiIdle, nil
		}
		return m, nil
	case aiSettingUp:
		return m.aiSetupKey(k)
	case aiDelegate:
		return m.assistKey(k)
	}
	if p.setup != nil && len(p.lines) == 0 && p.pending == nil {
		return m.aiSetupKey(k)
	}
	return m.aiChatKey(k)
}

func (m *Model) aiChatKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := m.ai()
	ks := k.String()
	empty := p.in.Value() == ""
	q := p.q
	var opts []app.PlanOption
	if q != nil {
		opts = aiOptions(q)
	}
	switch ks {
	case "tab":
		m.aiUnfocus()
		return m, nil
	case "esc":
		if p.other {
			p.other = false
			p.in.SetValue("")
			return m, nil
		}
		m.aiUnfocus()
		return m, nil
	case "up", "down":
		d := 1
		if ks == "up" {
			d = -1
		}
		switch {
		case q != nil && len(opts) > 0:
			p.qCur = (p.qCur + d + len(opts)) % len(opts)
		case q == nil && len(p.lines) == 0 && empty:
			p.ex = (p.ex + d + len(m.aiExamples())) % len(m.aiExamples())
		}
		return m, nil
	case "?":
		if empty && q == nil && m.aiEmptyBlock() {
			m.help, m.helpOff = true, 0
			return m, nil
		}
	case " ":
		if q != nil && q.Kind == "multi" && empty && p.qCur < len(opts) && opts[p.qCur].Label != "Other…" {
			p.qPick[p.qCur] = !p.qPick[p.qCur]
			return m, nil
		}
	case "enter":
		return m, m.aiEnter()
	}
	if len(ks) == 1 && ks[0] >= '1' && ks[0] <= '9' && empty && !p.other {
		n := int(ks[0] - '1')
		switch {
		case q != nil && n < len(opts):
			p.qCur = n
			if q.Kind == "multi" {
				p.qPick[n] = !p.qPick[n]
				return m, nil
			}
			return m, m.aiEnter()
		case q == nil && len(p.lines) == 0 && n < len(m.aiExamples()):
			p.ex = n
			return m, m.aiEnter()
		}
	}
	var cmd tea.Cmd
	p.in, cmd = p.in.Update(k)
	return m, cmd
}

// aiEnter is enter in the chat: send the typed text, or answer the question,
// or send the focused example.
func (m *Model) aiEnter() tea.Cmd {
	p := m.ai()
	text := strings.TrimSpace(p.in.Value())
	q := p.q
	switch {
	case p.other && q != nil:
		if text == "" {
			return nil
		}
		return m.aiSubmit(aiSend{answer: true, qid: q.ID, value: text, shown: text})
	case text != "" && q != nil && q.Kind == "text":
		return m.aiSubmit(aiSend{answer: true, qid: q.ID, value: text, shown: text})
	case text != "":
		return m.aiSubmit(aiSend{text: text})
	case q == nil:
		if len(p.lines) == 0 {
			return m.aiSubmit(aiSend{text: m.aiExamples()[p.ex]})
		}
		return nil
	case q.Kind == "text":
		return nil
	}
	opts := aiOptions(q)
	if p.qCur < 0 || p.qCur >= len(opts) {
		return nil
	}
	if q.Kind == "multi" {
		var vals, labels []string
		for i, o := range opts {
			if p.qPick[i] && o.Label != "Other…" {
				vals, labels = append(vals, o.Value), append(labels, o.Label)
			}
		}
		if opts[p.qCur].Label == "Other…" {
			p.other = true
			return p.in.Focus()
		}
		if len(vals) == 0 { // nothing ticked: the focused one
			vals, labels = []string{opts[p.qCur].Value}, []string{opts[p.qCur].Label}
		}
		return m.aiSubmit(aiSend{answer: true, qid: q.ID, value: strings.Join(vals, ","), shown: strings.Join(labels, ", ")})
	}
	o := opts[p.qCur]
	if q.AllowOther && o.Label == "Other…" && o.Value == "" {
		p.other = true
		return p.in.Focus()
	}
	return m.aiSubmit(aiSend{answer: true, qid: q.ID, value: o.Value, shown: o.Label})
}

// ---- setup ----

func (m *Model) aiSetupKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := m.ai()
	s := p.setup
	if s == nil {
		return m, nil
	}
	switch ks := k.String(); ks {
	case "up":
		s.cur = (s.cur - 1 + len(s.opts)) % len(s.opts)
	case "down", "tab":
		if ks == "tab" {
			m.aiUnfocus()
			return m, nil
		}
		s.cur = (s.cur + 1) % len(s.opts)
	case "esc":
		if p.phase == aiSettingUp {
			// go back to the input with the request kept
			if p.pending != nil && !p.pending.answer {
				p.in.SetValue(p.pending.text)
			}
			p.pending, p.phase = nil, aiIdle
		}
		m.aiUnfocus()
	case "enter":
		return m, m.aiSetupPick(s.opts[s.cur])
	default:
		if len(ks) == 1 && ks[0] >= '1' && int(ks[0]-'1') < len(s.opts) && ks[0] <= '9' {
			s.cur = int(ks[0] - '1')
			return m, m.aiSetupPick(s.opts[s.cur])
		}
	}
	return m, nil
}

func (m *Model) aiSetupPick(o aiSetupOpt) tea.Cmd {
	p := m.ai()
	switch o.kind {
	case "claude":
		p.opts = app.AssistBackendOpts{Name: app.BackendClaude}
		return m.aiSetupDone()
	case "codex":
		m.modal = &modal{
			title: "Use Codex?",
			body:  wrapLines("WARNING: "+app.AssistCodexWarning, max(30, m.width-12)),
			opts: []option{{"r", "use codex anyway", func() tea.Cmd {
				p.opts = app.AssistBackendOpts{Name: app.BackendCodex, FileAccessOK: true}
				return m.aiSetupDone()
			}}, {"n", "cancel", nil}},
			cursor: 1,
		}
	default:
		prov := o.kind
		m.setKeyForm(prov, func(m *Model) tea.Cmd {
			if prov == model.ProviderAnthropic {
				p.opts = app.AssistBackendOpts{Name: prov}
				return m.aiSetupDone()
			}
			m.aiModelForm(prov)
			return nil
		})
		if m.form != nil {
			m.form.intro = append([]string{"Used by the AI panel to plan agents and roles. It is stored like any provider key."}, m.form.intro...)
		}
	}
	return nil
}

// aiModelForm asks for the model name of openai and openrouter (they have no default).
func (m *Model) aiModelForm(prov string) {
	p := m.ai()
	f := newForm("Model for " + prov)
	f.intro = []string{prov + " has no default model: name the one the AI panel should use."}
	f.add("model", "e.g. gpt-4o or anthropic/claude-sonnet-4", "", true)
	f.submit = func() tea.Cmd {
		name := strings.TrimSpace(f.value(0))
		if name == "" {
			f.err = "a model name is needed"
			return nil
		}
		m.form = nil
		p.opts = app.AssistBackendOpts{Name: prov, Model: name}
		return m.aiSetupDone()
	}
	m.form = f
}

// aiSetupDone re-checks the backend and carries on where the user was.
func (m *Model) aiSetupDone() tea.Cmd {
	p := m.ai()
	p.probed = false
	m.aiProbe()
	if p.be == nil {
		m.aiLog("err", "That AI is not usable yet. Pick another one.")
		return nil
	}
	m.aiLog("note", "Using "+p.be.Name()+".")
	p.phase = aiIdle
	if s := p.pending; s != nil {
		p.pending = nil
		return m.aiSubmit(*s)
	}
	return nil
}

// ---- footer ----

func (m *Model) aiFooter() string {
	p := m.ai()
	if p.store != nil {
		return p.store.footer()
	}
	if p.viewing {
		return hints("↑/↓", "scroll", "pgup/pgdn", "page", "←/→", "scroll sideways", "esc", "back to the assistant")
	}
	switch p.phase {
	case aiWaiting:
		return hints("esc", "cancel")
	case aiPreview:
		return hints("enter", "send", "tab", "show or hide what is sent", "↑/↓", "scroll", "esc", "back")
	case aiSettingUp:
		return hints("↑/↓", "choose", "enter", "use it", "esc", "list")
	case aiDelegate:
		if p.dg != nil && p.dg.editing {
			return hints("enter", "check and use", "esc", "cancel edit")
		}
		f := []string{"y", "approve (only y)", "n", "skip", "e", "edit", "s", "stop"}
		if len(p.outLines) > 0 {
			f = append(f, "v", "view output")
		}
		return hints(append(f, m.aiSizeHints()...)...)
	}
	switch {
	case p.setup != nil && len(p.lines) == 0:
		return hints("↑/↓", "choose", "enter", "use it", "esc", "list")
	case p.other:
		return hints("enter", "answer", "esc", "back to the choices")
	case p.q != nil && p.in.Value() != "":
		return hints("enter", "send", "esc", "clear")
	case p.q != nil:
		return m.aiTabFooter() // the question lists its own keys
	}
	if m.aiEmptyBlock() {
		return hints("enter", "send", "1-3", "pick an example", "?", "all keys", "esc", "more keys")
	}
	f := []string{"enter", "send"}
	if len(m.st.Agents) > 0 {
		f = append(f, "tab", "assistant ↔ list")
	}
	f = append(f, "pgup", "older")
	f = append(f, m.aiSizeHints()...)
	return hints(append(f, "esc", "back")...)
}

// aiSizeHints are the footer hints for the size keys (none in the stacked layout).
func (m *Model) aiSizeHints() []string {
	switch m.aiLayout().mode {
	case aiSolo:
		if m.width >= aiWideMin && len(m.st.Agents) > 0 {
			return []string{"ctrl+o", "back to split"}
		}
	case aiSide:
		return []string{"ctrl+←/→", "resize", "ctrl+o", "full width"}
	}
	return nil
}

func errCancelled(err error) bool { return errors.Is(err, context.Canceled) }

// setOut keeps the newest command output for the viewer.
func (p *aiPanel) setOut(title, text string) {
	p.outTitle, p.outText = title, clean(text)
	p.outLines, p.outWidth = nil, 0
	if p.outText == "" {
		return
	}
	p.outLines = strings.Split(strings.TrimRight(p.outText, "\n"), "\n")
	for _, l := range p.outLines {
		p.outWidth = max(p.outWidth, ansi.StringWidth(l))
	}
}

// aiViewing is true while the output view is on screen.
func (m *Model) aiViewing() bool {
	p, ok := m.screenState[scrAIPanel].(*aiPanel)
	return ok && m.screen == scrAgents && p.viewing && p.focused && m.aiLayout().mode != aiOff
}

// aiMaxOut is how many lines of a command's output the panel shows.
const aiMaxOut = 8

// aiFoldOutput shows command output as it is: no word wrap, every line cut at
// the panel edge with "…", at most aiMaxOut lines, then how many are left.
func aiFoldOutput(text string, cw int) []string {
	lines := strings.Split(strings.TrimRight(clean(text), "\n"), "\n")
	var out []string
	for i, l := range lines {
		if i == aiMaxOut {
			break
		}
		out = append(out, "  "+dimStyle.Render(ansi.Truncate(strings.TrimRight(l, " "), max(1, cw-2), "…")))
	}
	if n := len(lines) - aiMaxOut; n > 0 {
		out = append(out, "  "+faintStyle.Render(fmt.Sprintf("+%d lines · v view all", n)))
	}
	return append(out, "")
}

// aiViewKey handles the keys of the full-screen output view.
func (m *Model) aiViewKey(ks string) tea.Cmd {
	p := m.ai()
	page := max(1, m.bodyTotal()-4)
	n := len(p.outLines)
	maxX := max(0, p.outWidth-(m.width-2*gutter))
	last := max(0, n-1)
	switch ks {
	case "esc", "q", "v":
		p.viewing = false
	case "up", "k":
		p.vy = max(0, p.vy-1)
	case "down", "j":
		p.vy = min(last, p.vy+1)
	case "pgup":
		p.vy = max(0, p.vy-page)
	case "pgdown":
		p.vy = min(last, p.vy+page)
	case "home", "g":
		p.vy, p.vx = 0, 0
	case "end", "G":
		p.vy = max(0, n-page)
	case "left", "h":
		p.vx = max(0, p.vx-8)
	case "right", "l":
		p.vx = min(maxX, p.vx+8)
	}
	return nil
}

// aiViewLines draws the output view in exactly h lines of at most w cells.
func (m *Model) aiViewLines(w, h int) []string {
	p := m.ai()
	lines := p.outLines
	p.vx = min(p.vx, max(0, p.outWidth-w))
	head := "Output of " + keyStyle.Render(p.outTitle) + "  " + faintStyle.Render(fmt.Sprintf("%d lines", len(lines)))
	out := []string{trunc(head, w), lipgloss.NewStyle().Foreground(lineCol).Render(strings.Repeat("─", max(0, w)))}
	for i := p.vy; i < len(lines) && len(out) < h; i++ {
		l := ansi.Cut(lines[i], p.vx, p.vx+w)
		out = append(out, l)
	}
	for len(out) < h {
		out = append(out, "")
	}
	return out
}

// usesCache remembers the modules the panel header shows: reading them asks
// every module with connections, which is too much for every frame.
type usesCache struct {
	at      time.Time
	items   []modUse
	ex      []string // the panel's examples, built in the background
	looking bool     // nothing has been looked for yet
}

type modUse struct {
	name, label, account string
	on                   bool
	pick, none           bool // on, with accounts but none selected / with no account at all
}

// aiStoreOpen opens the module store over the conversation and gives the
// panel the keys.
func (m *Model) aiStoreOpen() tea.Cmd {
	if m.app == nil {
		return nil
	}
	p := m.ai()
	p.store = newModStore(m.app)
	p.focused = true
	return tea.Batch(p.in.Focus(), storeRefreshCmd(m.app))
}

// stores are the module lists that are open (in the AI pane, in Settings).
func (m *Model) stores() []*modStore {
	var out []*modStore
	if p := m.ai(); p.store != nil {
		out = append(out, p.store)
	}
	if s := modState(m); s.store != nil {
		out = append(out, s.store)
	}
	return out
}

// storeChanged reads the new state into what is on screen.
func (m *Model) storeChanged() {
	for _, s := range m.stores() {
		s.reload()
	}
	stateOf(m, scrAIUses, func() *usesCache { return &usesCache{} }).at = time.Time{}
}

// aiModules lists the modules and the account each uses, from the last known
// state: drawing never looks for accounts (a module's Discover can take
// seconds). Before the first look it says so quietly.
func (m *Model) aiModules() []modUse {
	c := stateOf(m, scrAIUses, func() *usesCache { return &usesCache{} })
	if m.app == nil {
		return nil
	}
	rows, _, have, at := m.app.StoreSnapshot()
	if !c.at.IsZero() && c.at.Equal(at) && c.looking == !have {
		return c.items
	}
	c.at, c.looking, c.items = at, !have, nil
	for _, r := range rows {
		if r.Untrusted {
			continue
		}
		u := modUse{name: r.Name, label: r.Label, account: r.Selected, on: r.On}
		if r.On && r.Selected == "" && r.HasAccounts {
			u.pick, u.none = r.Found+r.More > 0, r.Found+r.More == 0
		}
		c.items = append(c.items, u)
	}
	return c.items
}

const scrAIUses screen = "ai-uses"

// aiUsesLines is the line under the panel title: the modules the AI may use
// and the account each one uses, with the key that changes them.
func (m *Model) aiUsesLines(cw int) []string {
	items := m.aiModules()
	if c := stateOf(m, scrAIUses, func() *usesCache { return &usesCache{} }); c.looking && len(items) == 0 {
		return []string{faintStyle.Render("looking for accounts…")}
	}
	if len(items) == 0 || cw < 24 {
		return nil
	}
	on := lipgloss.NewStyle().Foreground(okColor).Render("●")
	var parts []string
	for _, it := range items {
		switch {
		case !it.on:
			parts = append(parts, faintStyle.Render("○ "+it.label))
		case it.account != "":
			parts = append(parts, on+" "+inkStyle.Render(it.label)+" "+dimStyle.Render(app.Printable(it.account)))
		case it.pick:
			parts = append(parts, on+" "+inkStyle.Render(it.label)+" "+warnStyle.Render("pick an account"))
		case it.none:
			parts = append(parts, on+" "+inkStyle.Render(it.label)+" "+warnStyle.Render("no account"))
		default:
			parts = append(parts, on+" "+inkStyle.Render(it.label))
		}
	}
	return aiWrap(strings.Join(parts, "  "), cw)
}

// aiNormalize turns the list body into lines that carry their own gutter.
func (m *Model) aiNormalize(body string, w int) []string {
	var out []string
	for _, l := range strings.Split(strings.TrimRight(body, "\n"), "\n") {
		if rest, ok := strings.CutPrefix(l, bleed); ok {
			out = append(out, trunc(rest, w))
		} else if l == "" {
			out = append(out, "")
		} else {
			out = append(out, trunc(strings.Repeat(" ", gutter)+l, w))
		}
	}
	return out
}

// aiReviewTyping is whether the review is open and takes a typed change.
func (m *Model) aiReviewTyping() bool {
	return m.aiCardShown() && m.aiCard.phase == rvReview && !m.aiCard.editing && m.modal == nil && m.aiCard.take == nil
}

// aiTabHint is the footer hint for tab, only when there is a list to go to.
func (m *Model) aiTabHint() []string {
	if m.st != nil && len(m.st.Agents) > 0 {
		return []string{"tab", "assistant ↔ list"}
	}
	return nil
}

// aiTabFooter is the footer beside a card or a question: only tab, and only
// when there is a list to go to ("? all keys" is added by the footer).
func (m *Model) aiTabFooter() string {
	if h := m.aiTabHint(); len(h) > 0 {
		return hints(h...)
	}
	return ""
}
