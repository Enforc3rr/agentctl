package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

// The Runs screen lists what a managed agent did (scheduled runs, chat turns,
// the first task); the transcript screen shows one run. Both read plain files
// in the agent's folder through app.ListRuns and app.ReadRun.
const (
	scrRuns       screen = "runs"
	scrTranscript screen = "transcript"
)

// runsRefresh is how often an open Runs screen reloads.
const runsRefresh = 3 * time.Second

type runsState struct {
	agentID, name string
	from          screen
	runs          []transcript.Meta
	info          *app.ScheduleInfo
	count         int
	err           error
	loaded        bool
	cursor        int
	offset        int
}

type transcriptState struct {
	agentID, name string
	view          *app.RunView
	err           error
	offset        int
	styled        []string
	plain         []string
	width         int
	searching     bool
	input         textinput.Model
	query         string
	matches       []int
	match         int
}

type (
	runsMsg struct {
		agentID string
		runs    []transcript.Meta
		info    *app.ScheduleInfo
		count   int
		err     error
	}
	runViewMsg struct {
		agentID string
		view    *app.RunView
		err     error
	}
	runsTickMsg struct{ agentID string }
)

func (m *Model) runsSt() *runsState {
	return stateOf(m, scrRuns, func() *runsState { return &runsState{} })
}
func (m *Model) trSt() *transcriptState {
	return stateOf(m, scrTranscript, func() *transcriptState {
		in := textinput.New()
		in.Prompt = "/ "
		in.CharLimit = 80
		return &transcriptState{input: in}
	})
}

func loadRunsCmd(a *app.App, id, name string) tea.Cmd {
	return func() tea.Msg {
		runs, err := a.ListRuns(name, 200)
		var info *app.ScheduleInfo
		if err == nil {
			info, err = a.ScheduleInfo(name)
		}
		return runsMsg{id, runs, info, a.CountRuns(name), err}
	}
}

func runsTick(id string) tea.Cmd {
	return tea.Tick(runsRefresh, func(time.Time) tea.Msg { return runsTickMsg{id} })
}

func loadRunCmd(a *app.App, id, name, run string) tea.Cmd {
	return func() tea.Msg {
		v, err := a.ReadRun(name, run)
		return runViewMsg{id, v, err}
	}
}

// openRuns shows the Runs screen of an agent.
func (m *Model) openRuns(ag *model.Agent) tea.Cmd {
	if ag.Managed == nil {
		m.setFlash(false, "%s is not a managed agent: only launched agents record runs", ag.Name)
		return nil
	}
	s := m.runsSt()
	*s = runsState{agentID: ag.ID, name: ag.Name, from: m.screen}
	if m.screen == scrRuns || m.screen == scrTranscript {
		s.from = scrAgents
	}
	m.screen = scrRuns
	// looking at the runs is what clears the mark
	if m.marks != nil {
		m.marks[ag.ID] = app.AlertMark{Renewal: m.marks[ag.ID].Renewal}
	}
	name, a := ag.Name, m.app
	ack := func() tea.Msg {
		if a != nil {
			_ = a.AckAlerts(name)
		}
		return nil
	}
	return tea.Batch(loadRunsCmd(m.app, ag.ID, ag.Name), runsTick(ag.ID), ack)
}

func (m *Model) runsMsg(msg tea.Msg) (tea.Cmd, bool) {
	s := m.runsSt()
	switch x := msg.(type) {
	case runsMsg:
		if x.agentID != s.agentID {
			return nil, true
		}
		s.runs, s.info, s.count, s.err, s.loaded = x.runs, x.info, x.count, x.err, true
		if s.cursor >= len(s.runs) {
			s.cursor = max(0, len(s.runs)-1)
		}
		return nil, true
	case runsTickMsg:
		if m.screen == scrRuns && x.agentID == s.agentID && m.app != nil {
			return tea.Batch(loadRunsCmd(m.app, s.agentID, s.name), runsTick(s.agentID)), true
		}
		return nil, true
	case runViewMsg:
		t := m.trSt()
		if x.agentID != t.agentID {
			return nil, true
		}
		t.err = x.err
		if x.err == nil {
			t.view, t.offset, t.query, t.matches = x.view, 0, "", nil
			t.styled, t.plain, t.width = nil, nil, 0
		}
		return nil, true
	}
	return nil, false
}

// levelCell is the Level column: the level of a finished scheduled run, else
// what it was (chat, task) or how it ended.
func levelWord(r transcript.Meta) string {
	switch {
	case r.Status != transcript.StatusCompleted:
		return r.Status
	case r.Kind != transcript.KindSchedule:
		return r.Kind
	case r.Level != "":
		return r.Level
	}
	return transcript.LevelUnknown
}

func levelStyle(word string) lipgloss.Style {
	switch word {
	case transcript.LevelOK:
		return okStyle
	case transcript.LevelWarning, transcript.LevelUnknown:
		return warnStyle
	case transcript.LevelAlert, transcript.StatusFailed:
		return errStyle
	}
	return dimStyle
}

func levelGlyph(word string) string {
	switch word {
	case transcript.StatusSkipped, transcript.KindChat, transcript.KindTask, transcript.StatusInterrupted, transcript.StatusRunning:
		return "○"
	}
	return "●"
}

func scheduleText(s *model.Schedule) string {
	if s == nil {
		return "–"
	}
	return s.Describe()
}

func sessionText(s *model.Schedule) string {
	if s.Session == model.SessionSame {
		return "same session as chat"
	}
	return "fresh session + last result"
}

func (m *Model) runsKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := m.runsSt()
	switch k.String() {
	case "esc", "backspace", "q":
		m.screen = s.from
		if m.st == nil || m.st.AgentByID(s.agentID) == nil {
			m.screen = scrAgents
		}
	case "up", "k":
		if s.cursor > 0 {
			s.cursor--
		}
	case "down", "j":
		if s.cursor < len(s.runs)-1 {
			s.cursor++
		}
	case "home", "g":
		s.cursor = 0
	case "end", "G":
		s.cursor = max(0, len(s.runs)-1)
	case "enter":
		if s.cursor < len(s.runs) && s.runs[s.cursor].Status != transcript.StatusSkipped {
			return m, m.openTranscript(s.agentID, s.name, s.runs[s.cursor].ID)
		}
	case "r":
		name := s.name
		if s.info == nil || s.info.Schedule == nil {
			m.setFlash(false, "%s has no schedule: set one with `agentctl agent schedule %s --every 5m`", name, name)
			return m, nil
		}
		return m, opAfter(m.app, "Asked "+name+" for a run.", func() error { return m.app.RunNow(name) }, s.agentID)
	case "p":
		name := s.name
		if s.info == nil || s.info.Schedule == nil {
			m.setFlash(false, "%s has no schedule", name)
			return m, nil
		}
		pause := !s.info.Schedule.Paused
		txt := "Paused " + name + "."
		if !pause {
			txt = "Resumed " + name + "."
		}
		return m, opAfter(m.app, txt, func() error {
			_, err := m.app.SetSchedule(name, app.ScheduleChange{Pause: pause, Resume: !pause})
			return err
		}, s.agentID)
	case "d":
		if s.cursor < len(s.runs) {
			m.deleteRunsModal()
		}
	}
	return m, nil
}

// opAfter runs f, shows text, and reloads the runs.
func opAfter(a *app.App, text string, f func() error, id string) tea.Cmd {
	return tea.Batch(opCmd(text, f), func() tea.Msg {
		time.Sleep(300 * time.Millisecond) // the supervisor picks a file up within a second
		return runsTickMsg{id}
	})
}

func (m *Model) deleteRunsModal() {
	s := m.runsSt()
	r := s.runs[s.cursor]
	name, id := s.name, s.agentID
	del := func(what string) func() tea.Cmd {
		return func() tea.Cmd {
			return m.startBusy("deleting…", tea.Batch(opCmd("Deleted "+what+".", func() error {
				ref := r.ID
				if what == "all runs" {
					ref = "all"
				}
				_, err := m.app.DeleteRuns(name, ref)
				return err
			}), func() tea.Msg { return runsTickMsg{id} }))
		}
	}
	m.modal = &modal{
		title: "Delete runs of " + name + "?", danger: true,
		body: []string{"The transcript files are removed from this machine. This cannot be undone."},
		opts: []option{
			{"o", "delete this run (" + r.Start.Format("15:04") + ")", del("the run")},
			{"a", fmt.Sprintf("delete all %d runs", s.count), del("all runs")},
			{"c", "cancel", nil},
		},
		cursor: 2, list: true,
	}
}

func (m *Model) runsView() (string, string) {
	s := m.runsSt()
	foot := hints("enter", "transcript", "p", "pause", "r", "run now", "d", "delete runs", "esc", "back")
	var b strings.Builder
	b.WriteString(dimStyle.Render("Agents › ") + titleStyle.Render(s.name) + dimStyle.Render(" › Runs") + "\n\n")
	if s.err != nil {
		b.WriteString(errStyle.Render("error: "+s.err.Error()) + "\n")
		return b.String(), foot
	}
	if !s.loaded {
		b.WriteString(m.spin.View() + " " + dimStyle.Render("loading…") + "\n")
		return b.String(), foot
	}
	if sc := s.info.Schedule; sc != nil {
		line := sc.Describe() + " · " + sessionText(sc)
		switch {
		case !s.info.Running:
			line += " · agent stopped: no runs until it is started"
		case !sc.Paused:
			line += " · next run " + s.info.Next.Local().Format("15:04")
		}
		pk := "pause"
		if sc.Paused {
			pk = "resume"
		}
		b.WriteString(inkStyle.Render(trunc(line, m.width-gutter-12)) + "  " + keycap("p") + " " + dimStyle.Render(pk) + "\n\n")
	} else {
		b.WriteString(dimStyle.Render("No schedule. The agent runs only when you chat with it. Add one: agentctl agent schedule "+s.name+" --every 5m") + "\n\n")
	}
	if len(s.runs) == 0 {
		b.WriteString(dimStyle.Render("No runs recorded yet.") + "\n")
		return b.String(), foot
	}
	var rows [][]string
	for _, r := range s.runs {
		took := "–"
		if d := r.Took(); d > 0 {
			took = d.Round(time.Second).String()
		}
		tok := "–"
		if r.Tokens > 0 {
			tok = transcript.FormatTokens(r.Tokens)
		}
		w := levelWord(r)
		rows = append(rows, []string{r.Start.Format("15:04"), levelGlyph(w) + " " + w, took, tok, transcript.SafeText(r.Summary)})
	}
	visible := max(1, m.bodyHeight()-strings.Count(b.String(), "\n")-3)
	b.WriteString(m.table(tableSpec{
		id: "runs", head: []string{"Time (UTC)", "Level", "Took", "Tokens", "Result"}, rows: rows, max: []int{10, 14, 8, 8, 90},
		sel: s.cursor, offset: &s.offset, visible: visible,
		cell: func(r, c int, txt string, base lipgloss.Style) string {
			switch c {
			case 0:
				return base.Render(txt)
			case 1:
				return base.Foreground(levelStyle(levelWord(s.runs[r])).GetForeground()).Render(txt)
			case 4:
				if s.runs[r].Status == transcript.StatusSkipped {
					return base.Foreground(faint).Render(txt)
				}
				return base.Render(txt)
			}
			return base.Foreground(muted).Render(txt)
		},
	}))
	note := fmt.Sprintf("%d runs", s.count)
	if sc := s.info.Schedule; sc != nil && sc.Every != "" {
		if d, err := model.ParseEvery(sc.Every); err == nil && d < 24*time.Hour {
			note = fmt.Sprintf("%d runs a day · %s", int(24*time.Hour/d), note)
		}
	}
	b.WriteString("\n" + faintStyle.Render(trunc(note+" · transcripts in "+m.shortPaths(s.info.Dir)+" · kept until deleted", m.width-gutter)) + "\n")
	return b.String(), foot
}

// ---------- transcript viewer ----------

func (m *Model) openTranscript(id, name, run string) tea.Cmd {
	t := m.trSt()
	in := t.input
	*t = transcriptState{agentID: id, name: name, input: in}
	t.input.SetValue("")
	m.screen = scrTranscript
	return loadRunCmd(m.app, id, name, run)
}

// render builds the styled and the plain lines of the run at width w.
func (t *transcriptState) render(w int) {
	if t.view == nil || (t.styled != nil && t.width == w) {
		return
	}
	t.width = w
	t.styled, t.plain = nil, nil
	add := func(styled, plain string) {
		for i, l := range strings.Split(ansi.Wrap(styled, w, ""), "\n") {
			t.styled = append(t.styled, l)
			_ = i
		}
		for _, l := range strings.Split(ansi.Wrap(plain, w, ""), "\n") {
			t.plain = append(t.plain, l)
		}
	}
	head := func(word string, st lipgloss.Style) { add(st.Bold(true).Render(word), word) }
	body := func(text string, st lipgloss.Style) {
		for _, l := range strings.Split(strings.TrimRight(transcript.SafeText(text), "\n"), "\n") {
			add(st.Render(l), l)
		}
	}
	blank := func() { add("", "") }
	if len(t.view.Events) == 0 {
		body("(no events recorded: "+t.view.Meta.Summary+")", dimStyle)
	}
	for i, e := range t.view.Events {
		if i > 0 && e.Type != transcript.EvResult {
			blank()
		}
		switch e.Type {
		case transcript.EvPrompt:
			head("prompt", selStyle)
			body(e.Text, inkStyle)
		case transcript.EvText:
			head("text", dimStyle)
			body(e.Text, dimStyle)
		case transcript.EvTool:
			line := transcript.SafeText(strings.Join(strings.Fields(e.Text), " "))
			add(selStyle.Bold(true).Render("tool")+"  "+inkStyle.Render(transcript.SafeText(e.Name)+"  "+line), "tool  "+e.Name+"  "+line)
		case transcript.EvResult:
			lines := strings.Split(strings.TrimRight(transcript.SafeText(e.Text), "\n"), "\n")
			st := dimStyle
			if e.Error {
				st = errStyle
			}
			for j, l := range lines {
				if j == 20 {
					add("      "+faintStyle.Render(fmt.Sprintf("… %d more lines (agentctl agent transcript %s)", len(lines)-j, t.name)), fmt.Sprintf("… %d more lines", len(lines)-j))
					break
				}
				add("      "+st.Render(l), "      "+l)
			}
		case transcript.EvDenied:
			add(selStyle.Bold(true).Render("tool")+"  "+inkStyle.Render(transcript.SafeText(e.Name))+"   "+errStyle.Render("× denied: "+transcript.SafeText(e.Text)), "tool  "+e.Name+"   × denied: "+e.Text)
		case transcript.EvReply:
			head("reply", selStyle)
			for _, l := range strings.Split(strings.TrimRight(transcript.SafeText(e.Text), "\n"), "\n") {
				if lv := transcript.ParseLevel(l); lv != transcript.LevelUnknown && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(strings.Trim(l, "*`_"))), "LEVEL:") {
					add(levelStyle(lv).Bold(true).Render(l), l)
				} else {
					add(inkStyle.Render(l), l)
				}
			}
		case transcript.EvError:
			head("error", errStyle)
			body(e.Text, errStyle)
		default:
			head(transcript.SafeText(e.Type), dimStyle)
			body(e.Text, dimStyle)
		}
	}
	blank()
	add(faintStyle.Render("Keys given to this agent and common token formats are removed from transcripts before they are written."),
		"Keys given to this agent and common token formats are removed from transcripts before they are written.")
}

func (t *transcriptState) find(q string) {
	t.query, t.matches, t.match = q, nil, 0
	if q == "" {
		return
	}
	lq := strings.ToLower(q)
	for i, l := range t.plain {
		if strings.Contains(strings.ToLower(l), lq) {
			t.matches = append(t.matches, i)
		}
	}
}

func (m *Model) transcriptKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	t := m.trSt()
	h := max(3, m.bodyHeight()-3)
	if t.searching {
		switch k.String() {
		case "esc":
			t.searching = false
			t.input.Blur()
		case "enter":
			t.searching = false
			t.input.Blur()
			t.render(m.width - gutter)
			t.find(t.input.Value())
			if len(t.matches) > 0 {
				t.offset = max(0, t.matches[0]-1)
			} else if t.query != "" {
				m.setFlash(false, "no match for %q", t.query)
			}
		default:
			var cmd tea.Cmd
			t.input, cmd = t.input.Update(k)
			return m, cmd
		}
		return m, nil
	}
	last := max(0, len(t.plain)-h)
	switch k.String() {
	case "esc", "backspace", "q":
		if t.query != "" {
			t.query, t.matches = "", nil
			return m, nil
		}
		m.screen = scrRuns
		return m, loadRunsCmd(m.app, t.agentID, t.name)
	case "up", "k":
		t.offset = max(0, t.offset-1)
	case "down", "j":
		t.offset = min(last, t.offset+1)
	case "pgup", "ctrl+b":
		t.offset = max(0, t.offset-h)
	case "pgdown", "ctrl+f", " ":
		t.offset = min(last, t.offset+h)
	case "home", "g":
		t.offset = 0
	case "end", "G":
		t.offset = last
	case "/":
		t.searching = true
		t.input.SetValue("")
		return m, t.input.Focus()
	case "n", "N":
		if len(t.matches) > 0 {
			d := 1
			if k.String() == "N" {
				d = len(t.matches) - 1
			}
			t.match = (t.match + d) % len(t.matches)
			t.offset = min(last, max(0, t.matches[t.match]-1))
		}
	case "[", "]":
		if t.view == nil {
			return m, nil
		}
		id := t.view.Prev
		if k.String() == "]" {
			id = t.view.Next
		}
		if id == "" {
			m.setFlash(false, "no %s run", map[string]string{"[": "earlier", "]": "later"}[k.String()])
			return m, nil
		}
		return m, loadRunCmd(m.app, t.agentID, t.name, id)
	}
	return m, nil
}

func (m *Model) transcriptView() (string, string) {
	t := m.trSt()
	foot := hints("↑/↓", "scroll", "[ ]", "prev/next run", "/", "search", "esc", "back")
	if t.err != nil {
		return errStyle.Render("error: "+t.err.Error()) + "\n", foot
	}
	if t.view == nil {
		return m.spin.View() + " " + dimStyle.Render("loading…") + "\n", foot
	}
	w := m.width - gutter
	t.render(w)
	r := t.view.Meta
	var b strings.Builder
	meta := levelWord(r)
	if d := r.Took(); d > 0 {
		meta += " · " + d.Round(time.Second).String()
	}
	if r.Tokens > 0 {
		meta += " · " + transcript.FormatTokens(r.Tokens) + " tokens"
	}
	if r.Session != "" {
		meta += " · session " + transcript.SafeText(cutRunes(r.Session, 4)) + "…"
	}
	b.WriteString(dimStyle.Render(t.name+" › Runs › ") + titleStyle.Render(r.Start.Format("15:04")+" UTC") + "   " + dimStyle.Render(trunc(meta, max(10, w-30))) + "\n\n")
	h := max(3, m.bodyHeight()-3)
	end := min(len(t.styled), t.offset+h)
	hit := map[int]bool{}
	for _, i := range t.matches {
		hit[i] = true
	}
	for i := t.offset; i < end; i++ {
		l := t.styled[i]
		if hit[i] {
			l = lipgloss.NewStyle().Background(selBg).Render(ansi.Strip(l))
		}
		b.WriteString(bleed + strings.Repeat(" ", gutter) + l + "\n")
	}
	switch {
	case t.searching:
		b.WriteString("\n" + t.input.View())
	case t.query != "":
		b.WriteString("\n" + dimStyle.Render(fmt.Sprintf("/%s  match %d of %d  (n next, N previous, esc clears)", t.query, min(t.match+1, len(t.matches)), len(t.matches))))
	}
	return b.String(), foot
}

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func init() {
	register(ScreenFuncs{
		Id: scrRuns, Name: "runs", NoTitle: true, LeadHeadOn: true,
		KeyFn:  func(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) { return m.runsKey(k) },
		ViewFn: func(m *Model) (string, string) { return m.runsView() },
		MsgFn:  func(m *Model, msg tea.Msg) (tea.Cmd, bool) { return m.runsMsg(msg) },
		Rows: []HelpRow{
			{"Runs", "t", "from the agents list or an agent: its runs (scheduled, chat, first task)"},
			{"Runs", "enter", "open the transcript of the run"},
			{"Runs", "p", "pause or resume the schedule"},
			{"Runs", "r", "run now (the agent must be running)"},
			{"Runs", "d", "delete this run or all runs (asks first)"},
		},
	})
	register(ScreenFuncs{
		Id: scrTranscript, Name: "transcript", NoTitle: true, LeadHeadOn: true,
		KeyFn:  func(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) { return m.transcriptKey(k) },
		ViewFn: func(m *Model) (string, string) { return m.transcriptView() },
		TypeFn: func(m *Model) bool { return m.trSt().searching },
		MsgFn:  func(m *Model, msg tea.Msg) (tea.Cmd, bool) { return m.runsMsg(msg) },
		OtherFn: func(m *Model, msg tea.Msg) tea.Cmd {
			if t := m.trSt(); t.searching {
				var cmd tea.Cmd
				t.input, cmd = t.input.Update(msg)
				return cmd
			}
			return nil
		},
		Rows: []HelpRow{
			{"Runs", "↑/↓ pgup/pgdn g/G", "scroll a transcript"},
			{"Runs", "[ / ]", "previous / next run"},
			{"Runs", "/  n  N", "search the transcript, next, previous match"},
		},
	})
}
