// Package tui is the interactive terminal UI for agentctl, built on Bubble Tea.
// Entry points: Run and New (Model); one file per screen (agents.go, roles.go,
// chat.go, ...). It calls package app for every change. It must not import cli
// or change state itself.
package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

// Model is the TUI state. It is exported so tests can drive it.
type Model struct {
	app           *app.App
	cancelBuild   context.CancelFunc // stops a running image build (quit, esc)
	width, height int
	screen        screen

	st         *model.State
	act        map[string]control.Activity // clock-in activity of running agents
	lastRuns   map[string]transcript.Meta  // newest run of each managed agent
	marks      map[string]app.AlertMark    // unseen alerts and renewal trouble, per agent (cached by the refresh)
	alertStat  map[string]*app.AlertStatus // what the host process last sent, per scheduled agent
	hooks      []app.WebhookInfo           // webhooks with their last delivery (never the URL)
	nextRun    map[string]time.Time        // when each running scheduled agent runs next
	loadErr    error
	flash      string
	flashOK    bool
	busy       string
	spin       spinner.Model
	help       bool
	helpOff    int  // scroll of the help card
	helpMax    int  // its largest scroll, set when drawn
	inBackdrop bool // drawing the screen behind a card: no selection bar
	modal      *modal
	aiCard     *aiReview // the AI panel's review card
	inPane     bool      // drawing the list pane of the split: tables have no right margin
	listRows   int       // when set, the lines the agents list may use (the pane is shorter than the body)
	form       *form
	// selectAgent / selectRole name an item to put the cursor on once the
	// reloaded state contains it (after creating one).
	selectAgent, selectRole string

	// agents screen
	cursor    int
	offset    int
	filter    textinput.Model
	filtering bool

	anim animState

	// screenState holds the state of registered screens that keep it out of
	// this struct (see stateOf).
	screenState map[screen]any

	setup bool // the first-run wizard: no workspace yet (app is nil)

	// built-in serve (serve.go)
	serveAuto bool // start it when the program starts (Run sets it)
	serveSt   app.ServeStatus
	serveKnow bool
	serveErr  string
	handover  bool // on exit, keep serve running in the background
	// logRestore undoes the stderr redirects, newest last.
	logRestore []func()

	detail detailState
	chat   chatState
	roles  rolesState
	cat    catalogState
	audit  auditState
	who    whoState
}

// New builds the model.
func New(a *app.App) *Model {
	f := textinput.New()
	f.Prompt = "/ "
	f.Placeholder = "filter agents"
	sp := spinner.New()
	sp.Spinner = spinner.Spinner{Frames: []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}, FPS: 80 * time.Millisecond}
	sp.Style = lipgloss.NewStyle().Foreground(accent)
	q := textinput.New()
	q.Prompt = "search: "
	q.Placeholder = "type to filter permissions"
	return &Model{app: a, filter: f, spin: sp, cat: catalogState{input: q}, width: 100, height: 30, anim: animState{off: reducedMotion(), enterTB: true, tabAt: -tabDur, cardAt: -cardDur, closeAt: -closeDur, flashAt: -toastIn, seenScr: scrAgents}, screen: scrAgents}
}

// Init loads the state and starts the refresh timer.
func (m *Model) Init() tea.Cmd {
	if m.setup {
		return nil
	}
	cmds := []tea.Cmd{loadCmd(m.app), tickCmd(), storeRefreshCmd(m.app)}
	if m.serveAuto && m.app != nil {
		cmds = append(cmds, serveStartCmd(m.app))
	}
	cmds = append(cmds, m.track())
	return tea.Batch(cmds...)
}

func (m *Model) setFlash(ok bool, format string, args ...any) {
	m.flash = fmt.Sprintf(format, args...)
	m.flashOK = ok
	m.anim.flashAt = m.anim.clock
}

func (m *Model) startBusy(text string, cmd tea.Cmd) tea.Cmd {
	m.busy = text
	m.flash = ""
	return tea.Batch(cmd, m.spin.Tick)
}

// typing reports whether a text input has focus (then letter keys are text).
func (m *Model) typing() bool {
	t, ok := m.cur().(Typer)
	return ok && t.Typing(m)
}

// Update handles messages, then starts the animation clock if needed.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if am, ok := msg.(animMsg); ok {
		return m, m.onAnim(am)
	}
	if _, ok := msg.(tea.KeyMsg); ok && m.anim.lastCard != "" && m.cardID() == nil {
		m.anim.lastCard = "" // a key during the close finishes it at once
	}
	_, cmd := m.update(msg)
	return m, tea.Batch(cmd, m.track())
}

func (m *Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.anim.lastCard = "" // drawn at the old size
		return m, nil
	case spinner.TickMsg:
		if m.busy == "" && !m.detail.loading && !m.cat.loading {
			return m, nil
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case tickMsg:
		if m.app == nil {
			return m, tickCmd()
		}
		cmds := []tea.Cmd{loadCmd(m.app), tickCmd(), serveStatusCmd(m.app, m.serveAuto, m.screen != scrNotMember)}
		if _, _, have, at := m.app.StoreSnapshot(); have && time.Since(at) > time.Minute {
			cmds = append(cmds, storeRefreshCmd(m.app)) // accounts change on the machine: look again, in the background
		}
		return m, tea.Batch(cmds...)
	case storeLoadedMsg:
		m.storeChanged()
		return m, examplesCmd(m.app)
	case examplesMsg:
		stateOf(m, scrAIUses, func() *usesCache { return &usesCache{} }).ex = msg.ex
		return m, nil
	case storeUsedMsg:
		for _, s := range m.stores() {
			s.used(msg)
		}
		m.storeChanged()
		return m, examplesCmd(m.app)
	case warnMsg:
		m.setFlash(false, "%s", string(msg))
		return m, nil
	case serveMsg:
		m.serveSt, m.serveKnow = msg.st, true
		if msg.err != nil {
			m.serveErr = m.shortPaths(msg.err.Error())
		} else if msg.st.Mode != "off" {
			m.serveErr = ""
		}
		return m, nil
	case stateMsg:
		m.loadErr = msg.err
		var nim *age.NoIdentityMatchError
		if errors.As(msg.err, &nim) {
			// Not a member of this workspace: say how to get added.
			m.loadErr = nil
			if m.screen != scrNotMember {
				m.screen = scrNotMember
			}
		} else if msg.err == nil {
			m.st = msg.st
			m.act = msg.act
			m.lastRuns = msg.last
			m.marks, m.alertStat, m.hooks, m.nextRun = msg.marks, msg.astat, msg.hooks, msg.next
			if m.screen == scrNotMember {
				m.screen = scrAgents
			}
			m.clamp()
			m.selectCreated()
		}
		return m, nil
	case opMsg:
		m.busy = ""
		if msg.err != nil {
			m.setFlash(false, "%v", msg.err)
		} else {
			m.setFlash(true, "%s", msg.text)
		}
		cmds := []tea.Cmd{loadCmd(m.app)}
		if m.screen == scrDetail {
			m.detail.loading = true
			cmds = append(cmds, effCmd(m.app, m.detail.agentID), m.spin.Tick)
		}
		return m, tea.Batch(cmds...)
	case effMsg:
		if msg.agentID == m.detail.agentID {
			m.detail.loading = false
			m.detail.perms, m.detail.err = msg.perms, msg.err
		}
		return m, nil
	case bindPlanMsg:
		return m.onBindPlan(msg)
	case unbindPlanMsg:
		return m.onUnbindPlan(msg)
	case deletePlanMsg:
		return m.onDeletePlan(msg)
	case takeOverMsg:
		return m.onTakeOver(msg)
	case agentCreatedMsg:
		return m.onAgentCreated(msg)
	case tea.KeyMsg:
		return m.onKey(msg)
	}
	// Screens that own a message type handle it.
	for _, sc := range sortedScreens() {
		if h, ok := sc.(MsgHandler); ok {
			if cmd, done := h.Msg(m, msg); done {
				return m, cmd
			}
		}
	}
	// Anything else (cursor blink, ...) goes to the current screen's input.
	if f, ok := m.cur().(Fallback); ok {
		return m, f.Other(m, msg)
	}
	return m, nil
}

func (m *Model) onKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if k.String() == "ctrl+c" {
		return m.quit(true)
	}
	if m.modal != nil {
		cur := m.modal
		closed, cmd := cur.update(k)
		if closed && m.modal == cur { // an option may have opened another modal
			m.modal = nil
		}
		return m, cmd
	}
	if m.form != nil {
		cur := m.form
		closed, cmd := cur.update(k)
		if closed && m.form == cur {
			m.form = cur.back // nil, or the form this one was opened from
			if cur.onClose != nil {
				cmd = tea.Batch(cmd, cur.onClose())
			}
		}
		return m, cmd
	}
	if m.aiCardShown() {
		return m.aiCardKey(k)
	}
	if m.help {
		switch k.String() {
		case "up":
			m.helpOff--
		case "down":
			m.helpOff++
		case "pgup":
			m.helpOff -= m.bodyTotal() - 6
		case "pgdown":
			m.helpOff += m.bodyTotal() - 6
		default:
			m.help = false
		}
		m.helpOff = max(0, min(m.helpOff, m.helpMax))
		return m, nil
	}
	if !m.typing() {
		switch k.String() {
		case "?":
			m.help, m.helpOff = true, 0
			return m, nil
		case ":", "ctrl+p":
			if cmd := m.openPalette(); cmd != nil {
				return m, cmd
			}
		case "q":
			if r, ok := m.cur().(Rooted); m.screen == scrAgents || (ok && r.Root()) {
				return m.quit(false)
			}
			m.screen = scrAgents
			return m, nil
		}
		if t := keyTarget(m.screen, k.String()); t != nil {
			return m, m.open(t.ID())
		}
	}
	return m.cur().Update(m, k)
}

// Carded is implemented by screens drawn as a card over another screen (the
// command palette): View returns the card, Under the screen behind it.
type Carded interface{ Under(m *Model) Screen }

// bodyTotal is the number of rows between the hairline and the status line.
func (m *Model) bodyTotal() int { return max(5, m.height-5) }

// headed reports whether View adds the title row for the screen.
func headedScreen(s Screen) bool {
	if h, ok := s.(Headed); ok && h.Headed() {
		return false
	}
	return true
}

// bodyHeight is the number of lines available to a screen's content, less one
// (the convention of the screens: they use bodyHeight()+1 lines).
func (m *Model) bodyHeight() int {
	n := m.bodyTotal()
	base := m.cur()
	if c, ok := base.(Carded); ok {
		base = c.Under(m)
	}
	if m.listRows > 0 {
		return m.listRows
	}
	if lh, ok := base.(LeadHeaded); ok && lh.LeadHead() {
		n -= m.headRows() - 1
	}
	if headedScreen(base) {
		n -= m.headRows() + 1 // the header and one blank row under it
	}
	return max(3, n-1)
}

// body lays out a screen's content: the title row, a blank line, then the
// content with its gutter, clipped and padded to the body height.
func (m *Model) bodyLines(s Screen, body string) []string {
	total := m.bodyTotal()
	var lines []string
	if headedScreen(s) {
		lines = append(lines, m.headLines(s)...)
		lines = append(lines, "")
	}
	content := strings.Split(strings.TrimRight(body, "\n"), "\n")
	if lh, ok := s.(LeadHeaded); ok && lh.LeadHead() && len(content) > 0 {
		if m.height >= 30 {
			lines = append(lines, "")
		}
		lines = append(lines, trunc(strings.Repeat(" ", gutter)+content[0], m.width), m.rule(m.width), "")
		content = content[1:]
		if len(content) > 0 && content[0] == "" {
			content = content[1:]
		}
	}
	room := total - len(lines)
	if len(content) > room {
		content = content[:room]
	}
	for _, l := range content {
		if rest, ok := strings.CutPrefix(l, bleed); ok {
			lines = append(lines, trunc(rest, m.width))
		} else if l == "" {
			lines = append(lines, "")
		} else {
			lines = append(lines, trunc(strings.Repeat(" ", gutter)+l, m.width))
		}
	}
	for len(lines) < total {
		lines = append(lines, "")
	}
	return lines
}

// cardString is the card that is open (modal, form, help, palette), or "".
func (m *Model) cardString() string {
	switch {
	case m.paneCard():
		return "" // drawn inside the assistant pane
	case m.modal != nil:
		return m.modal.view(m.width, m.bodyTotal())
	case m.form != nil:
		return m.form.view(m.width, m.bodyTotal())
	case m.help:
		return m.helpCard()
	}
	if _, ok := m.cur().(Carded); ok {
		card, _ := m.cur().View(m)
		return card
	}
	return ""
}

// dimSettled is a backdrop line at the settled dim; the result is remembered,
// so holding a key over an open card does not fade the same lines again.
func (m *Model) dimSettled(line string) string {
	a := &m.anim
	if out, ok := a.dimMemo[line]; ok {
		return out
	}
	if a.dimMemo == nil || len(a.dimMemo) > 512 {
		a.dimMemo = map[string]string{}
	}
	out := fadeANSI(line, cardDim, fadeBG())
	a.dimMemo[line] = out
	return out
}

// View renders the screen: top bar, hairline, body, status line, footer.
func (m *Model) View() string {
	scr := m.cur()
	base := scr
	var card, foot string
	carded := false
	if c, ok := scr.(Carded); ok {
		carded = true
		base = c.Under(m)
		card, foot = scr.View(m)
	}
	m.inBackdrop = (m.modal != nil && !m.modalInPane()) || m.form != nil || m.help || carded ||
		(m.fx() && m.anim.lastCard != "" && m.anim.clock-m.anim.closeAt < closeDur)
	body, bfoot := base.View(m)
	m.inBackdrop = false
	if foot == "" {
		foot = bfoot
	}
	lines := m.bodyLines(base, body)

	switch {
	case m.modal != nil && m.modalInPane() && m.form == nil && !m.help:
		foot = m.modal.footer()
	case m.modal != nil:
		card, foot = m.modal.view(m.width, m.bodyTotal()), m.modal.footer()
	case m.form != nil:
		card, foot = m.form.view(m.width, m.bodyTotal()), m.form.footer()
	case m.aiCardShown() && !m.help:
		foot = m.aiTabFooter() // the card says its own keys
		if foot == "" && m.aiCard.phase == rvRunning {
			foot = hints("tab", "put this aside")
		}
		if m.aiCard.phase == rvReview && m.ai().in.Value() != "" {
			foot = hints("enter", "send", "esc", "clear")
		}
	case m.help:
		card, foot = m.helpCard(), hints("↑/↓", "scroll", "esc", "close")
	}

	top, hair := m.topBar(), m.rule(m.width)
	if m.fx() {
		a := &m.anim
		for i := range lines {
			d := a.clock - a.enterAt - m.rowDelay(i)
			if t := ease(float64(d) / float64(enterDur)); t < 1 {
				lines[i] = fadeANSI(lines[i], t, fadeBG())
			}
		}
		if a.enterTB {
			t := ease(float64(a.clock-a.enterAt) / float64(startBarDur))
			top, hair = fadeANSI(top, t, fadeBG()), fadeANSI(hair, t, fadeBG())
		}
	}
	if card != "" {
		if m.fx() { // the content behind the card dims; the card fades in
			e := m.easedP(m.anim.cardAt, cardDur)
			bg := fadeBG()
			t := 1 - (1-cardDim)*e
			for i := range lines {
				if e >= 1 {
					lines[i] = m.dimSettled(lines[i])
				} else {
					lines[i] = fadeANSI(lines[i], t, bg)
				}
			}
			card = fadeANSI(card, e, bg)
		}
		dy := 0
		if p := m.progress(m.anim.cardAt, cardDur); m.fx() && p < 2.0/3 {
			dy = 1 // the card rises into place: 2 rows, then 1, then in place
			if p < 1.0/3 {
				dy = 2
			}
		}
		lines = overlay(lines, card, m.width, dy)
	} else if m.fx() && m.anim.lastCard != "" {
		if p := m.progress(m.anim.closeAt, closeDur); p < 1 {
			e := ease(p)
			bg := fadeBG()
			t := cardDim + (1-cardDim)*e
			for i := range lines {
				lines[i] = fadeANSI(lines[i], t, bg)
			}
			lines = overlay(lines, fadeANSI(m.anim.lastCard, 1-e, bg), m.width, 0)
		}
	}
	canHelp := card == "" && !m.typing()
	var b strings.Builder
	b.WriteString(trunc(top, m.width) + "\n" + hair + "\n")
	b.WriteString(strings.Join(lines, "\n") + "\n")
	b.WriteString(trunc(m.statusLine(), m.width) + "\n")
	b.WriteString(m.rule(m.width) + "\n")
	b.WriteString(fitFooter(foot, m.width, canHelp))
	if useASCII() {
		return asciify(b.String())
	}
	return b.String()
}

// clamp keeps cursors inside lists after the state changes.
func (m *Model) clamp() {
	n := len(m.visibleAgents())
	if m.cursor >= n {
		m.cursor = n - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.screen == scrDetail && m.st != nil && m.st.AgentByID(m.detail.agentID) == nil {
		m.screen = scrAgents
		m.closeChat()
	}
	if m.roles.cursor >= len(m.st.Roles) {
		m.roles.cursor = len(m.st.Roles) - 1
	}
	if m.roles.cursor < 0 {
		m.roles.cursor = 0
	}
}

// paneCard is whether the open card is drawn inside the assistant pane (the
// review and every state of it, and modals started from the conversation).
func (m *Model) paneCard() bool {
	if m.form != nil || m.help {
		return false
	}
	return m.aiCardShown() || (m.modal != nil && m.modalInPane())
}
