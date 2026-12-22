package tui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// The review card (mockup 9): everything the plan will create, editable,
// created all at once with ctrl+s. It is drawn over the agents screen.

type aiReviewPhase int

const (
	rvReview aiReviewPhase = iota
	rvRunning
	rvDone
	rvAccept  // asking to accept the plan's warnings
	rvDocker  // Docker is missing, stopped or not allowed: the fix
	rvConfirm // a setup step needs a yes (opening a port to the network)
	rvFix     // a step failed for something one command fixes (an expired sign-in)
)

var aiFields = []struct{ key, label string }{
	{"name", "name"}, {"schedule", "schedule"}, {"session", "session"}, {"kind", "agent"}, {"runtime", "runs in"}, {"model", "model"}, {"instructions", "instructions"}, {"commands", "commands"}, {"alerts", "alerts"},
}

type aiReview struct {
	plan    *app.Plan
	cur     int
	edit    textinput.Model
	editing bool
	err     string
	phase   aiReviewPhase
	res     *app.PlanResult

	accepted bool // the warnings were accepted (any edit resets it, as in the engine)
	off, max int  // scroll of a long card
	seenEnd  bool // the accept card has shown its last warning
	follow   bool // the focus moved: keep its row in view

	mu     sync.Mutex
	states map[int]app.PlanProgress // the newest report of each step, by index in Plan.Steps

	cancel  context.CancelFunc // stops Execute (esc while it runs)
	hidden  bool               // the card is put aside while it runs (tab); the panel stays usable
	started time.Time
	showCLI bool   // ctrl+l: the command line that does the same
	waiting string // "waiting for Docker…" while the daemon starts
	notice  string // one line under the Docker screen after a check

	// A review of something other than a new agent (a take-over after a
	// failure) hands the renderer its own sections and a headline.
	custom   []rvSection
	headline *rvHeadline
	take     *takeState // set for a take-over review: its keys and what it does
	label    string     // the card title when custom is set ("Review")
	side     string     // faint text after it
}

// rvHeadline is a red line with its reason above a review, and the keys that
// answer it: "vm-monitor is down  restarted 3 times", the last error, then
// "s try again now   n new agent that takes over".
type rvHeadline struct {
	title, reason string
	detail        []string
	keys          [][2]string
}

func newAIReview(p *app.Plan) *aiReview {
	in := textinput.New()
	in.CharLimit = 4000
	return &aiReview{plan: p, edit: in}
}

func (rv *aiReview) progress() map[int]app.PlanProgress {
	rv.mu.Lock()
	defer rv.mu.Unlock()
	out := make(map[int]app.PlanProgress, len(rv.states))
	for k, v := range rv.states {
		out[k] = v
	}
	return out
}

func (rv *aiReview) report(pp app.PlanProgress) {
	rv.mu.Lock()
	defer rv.mu.Unlock()
	if rv.states == nil {
		rv.states = map[int]app.PlanProgress{}
	}
	rv.states[pp.Index] = pp
}

// setupTitle is whether a step text is one of the plan's setup steps.
func (rv *aiReview) isSetup(step string) bool {
	for _, st := range rv.plan.Setup {
		if st.Title == step {
			return true
		}
	}
	return false
}

func (rv *aiReview) field(key string) string {
	a := rv.plan.Agent
	switch key {
	case "name":
		return a.Name
	case "kind":
		return a.Kind
	case "runtime":
		return a.Runtime
	case "model":
		return a.Model
	case "schedule":
		return a.ScheduleText
	case "session":
		if a.Schedule != nil {
			return a.Schedule.Session
		}
		return ""
	case "commands":
		var l []string
		for _, r := range a.Commands {
			l = append(l, r.String())
		}
		return strings.Join(l, ",")
	case "alerts":
		return ""
	}
	return a.Instructions
}

func (rv *aiReview) blocked() bool {
	if len(rv.plan.Errors) > 0 {
		return true
	}
	for _, r := range rv.plan.NewRoles {
		if len(r.Errors) > 0 {
			return true
		}
	}
	return false
}

// kindLabel and runtimeLabel are the wizard's words (app.LaunchAgents, the
// launch form's runtime choices) for the raw values of a plan.
func kindLabel(kind string) string {
	for _, l := range app.LaunchAgents() {
		if l.NameBase == kind {
			return l.Label
		}
	}
	for _, l := range app.LaunchAgents() {
		if l.Kind == kind && l.Provider == "" {
			return l.Label
		}
	}
	return kind
}

func runtimeLabel(rt string) string {
	switch rt {
	case "docker":
		return "Docker container"
	case "local":
		return "This machine"
	}
	return rt
}

// printable drops control characters (newlines become spaces) for display.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return ' '
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, s)
}

func hasStartStep(steps []string) bool {
	for _, s := range steps {
		if strings.HasPrefix(strings.ToLower(s), "start ") {
			return true
		}
	}
	return false
}

// cardParts is what an open card says: a title with a faint note beside it,
// the body, and the line of the body the focus is on.
type cardParts struct {
	title, side string
	danger      bool
	body        []string
	focus       int
	pin         []string // lines kept under the body, always in view
	keys        string   // the keys that answer it, shown under the body ("" when the body shows them)
}

func (rv *aiReview) parts(m *Model, w int) cardParts {
	p := rv.plan
	title := "Review"
	switch rv.phase {
	case rvRunning:
		title = "Creating " + p.Agent.Name
	case rvDone:
		title = "Created " + p.Agent.Name
		if rv.res != nil && rv.res.Failed != "" {
			title = "Stopped part way"
		}
	}
	switch rv.phase {
	case rvDone:
		return cardParts{title: title, danger: rv.res != nil && rv.res.Failed != "", body: rv.doneLines(w), keys: rv.keys()}
	case rvAccept:
		var l []string
		for _, x := range p.Warnings {
			for i, wl := range wrapLines(printable(x), w-6) {
				pre := "  "
				if i == 0 {
					pre = warnStyle.Render("! ")
				}
				l = append(l, pre+warnStyle.Render(wl))
			}
		}
		return cardParts{title: "Warnings", body: l, pin: []string{"", titleStyle.Render("Accept these warnings and create everything?")}, keys: rv.keys()}
	case rvRunning:
		return cardParts{title: title, body: rv.runLines(m, w), keys: rv.keys()}
	case rvDocker:
		return cardParts{title: rv.dockerTitle(), body: rv.dockerLines(w), keys: rv.keys()}
	case rvFix:
		return cardParts{title: "Creating " + p.Agent.Name, danger: true, body: rv.fixLines(w), keys: rv.keys()}
	case rvConfirm:
		return cardParts{title: "One thing needs your yes", body: rv.confirmLines(w), keys: rv.keys()}
	}
	var b []string
	if rv.err != "" { // why the review is shown again: first, where it is seen
		b = append(b, wrapPrefixed(warnStyle, "", rv.err, w)...)
		b = append(b, "")
	}
	secs := rv.sections()
	if rv.custom != nil {
		secs = rv.custom
	}
	rows, fl := rv.renderRows(secs, w)
	focus := len(b) + fl
	b = append(b, rows...)
	for _, x := range p.Warnings {
		if rv.shownUnderRole(x) {
			continue
		}
		b = append(b, "")
		b = append(b, wrapPrefixed(warnStyle, "! ", x, w)...)
	}
	if rv.showCLI && p.CLI != "" {
		b = append(b, "")
		for i, l := range strings.Split(p.CLI, "\n") {
			pre := "  "
			if i == 0 {
				pre = "  Same as: "
			}
			b = append(b, trunc(faintStyle.Render(pre+l), w))
		}
	}
	if len(p.Errors) == 0 && len(p.Setup) > 0 {
		b = append(b, "", "  "+okStyle.Render("✓")+" "+inkStyle.Render("Ready. Nothing left for you to set up."))
	}
	side := "nothing is created until ctrl+s"
	if rv.custom != nil {
		title, side = rv.label, rv.side
	}
	ck := rv.keys()
	if m.ai().in.Value() != "" {
		ck = hints("enter", "send", "esc", "clear")
	}
	return cardParts{title: title, side: side, body: b, focus: focus, keys: ck}
}

// paneLines is the card as lines of the assistant pane: its title, the body
// (scrolled when it is longer than the room) and the keys that answer it.
func (rv *aiReview) paneLines(m *Model, w, h int) []string {
	cp := rv.parts(m, w)
	head := titleStyle.Render(cp.title)
	if cp.danger {
		head = errStyle.Bold(true).Render(cp.title)
	}
	if cp.side != "" {
		head += "  " + faintStyle.Render(cp.side)
	}
	out := []string{head, ""}
	if h := rv.headline; h != nil && rv.phase == rvReview {
		pre := []string{errStyle.Bold(true).Render(h.title) + "  " + dimStyle.Render(h.reason)}
		for _, d := range h.detail {
			pre = append(pre, wrapPrefixed(inkStyle, "  ", d, w)...)
		}
		var ks []string
		for _, k := range h.keys {
			ks = append(ks, keycap(k[0])+" "+dimStyle.Render(k[1]))
		}
		if len(ks) > 0 {
			pre = append(pre, "  "+strings.Join(ks, "  "))
		}
		pre = append(pre, "")
		out = append(pre, out...)
	}
	var keys []string
	if cp.keys != "" {
		keys = keyRows(cp.keys, w)
	}
	room := h - len(out) - len(cp.pin)
	if len(keys) > 0 {
		room -= 1 + len(keys)
	}
	room = max(3, room)
	b := cp.body
	if len(b) > room {
		rv.max = len(b) - room + 2
		if rv.follow {
			rv.follow = false
			if cp.focus < rv.off+1 {
				rv.off = max(0, cp.focus-1)
			}
			if cp.focus >= rv.off+room-2 {
				rv.off = cp.focus - room + 3
			}
		}
		rv.off = max(0, min(rv.off, rv.max))
		end := min(len(b), rv.off+room-2)
		win := append([]string(nil), b[rv.off:end]...)
		if rv.off > 0 {
			win = append([]string{faintStyle.Render("↑ more · pgup")}, win...)
		}
		if end < len(b) {
			more := "↓ more · pgdn"
			if rv.phase == rvAccept {
				more = "↓ " + fmt.Sprint(len(b)-end) + " more · pgdn"
			}
			win = append(win, faintStyle.Render(more))
		}
		if rv.phase == rvAccept || rv.take != nil {
			rv.seenEnd = rv.seenEnd || end >= len(b)
		}
		b = win
	} else {
		rv.off, rv.max = 0, 0
		if rv.phase == rvAccept || rv.take != nil {
			rv.seenEnd = true
		}
	}
	if rv.phase == rvAccept {
		keys = keyRows(rv.keys(), w) // the keys follow what has been read
	}
	out = append(out, b...)
	out = append(out, cp.pin...)
	if len(keys) > 0 {
		out = append(out, "")
		out = append(out, keys...)
	}
	return out
}

// keyRow draws hints as keycaps in a row of the pane, the way the footer does.
func keyRow(foot string, w int) string {
	return strings.Join(keyRows(foot, w), "\n")
}

// keyRows is keyRow that wraps to more lines instead of dropping a key.
func keyRows(foot string, w int) []string {
	var rows, cur []string
	used := 0
	for _, seg := range strings.Split(foot, hintSep) {
		k, l, _ := strings.Cut(seg, hintKV)
		if k == "?" {
			continue
		}
		hw := hintWidth(k, l)
		if used > 0 && used+2+hw > w {
			rows, cur, used = append(rows, strings.Join(cur, "  ")), nil, 0
		}
		if used > 0 {
			used += 2
		}
		used += hw
		cur = append(cur, keycap(k)+" "+footerStyle.Render(l))
	}
	if len(cur) > 0 {
		rows = append(rows, strings.Join(cur, "  "))
	}
	return rows
}

func (rv *aiReview) runLines(m *Model, w int) []string {
	st := rv.progress()
	var out []string
	hasImage := false
	for _, x := range rv.plan.Setup {
		hasImage = hasImage || x.ID == app.SetupImage
	}
	for i, text := range rv.plan.Steps {
		pp, has := st[i]
		switch {
		case has && pp.State == app.StepDone:
			out = append(out, wrapMark(okStyle.Render("✓"), inkStyle, text, w)...)
		case has && pp.State == app.StepFailed:
			out = append(out, wrapMark(errStyle.Render("✕"), titleStyle, text, w)...)
		case has && pp.State == app.StepRunning:
			out = append(out, wrapMark(keyStyle.Render("◐"), titleStyle, text, w)...)
			if pp.Elapsed > 0 {
				e := elapsedText(pp.Elapsed)
				gap := max(2, w-lipgloss.Width(out[len(out)-1])-len(e))
				out[len(out)-1] += strings.Repeat(" ", gap) + faintStyle.Render(e)
			}
			if pp.Total > 0 {
				cnt := fmt.Sprintf("%d of %d", pp.Done, pp.Total)
				out = append(out, "     "+progressBar(pp.Done, pp.Total, max(10, w-5-2-len(cnt)))+"  "+dimStyle.Render(cnt)) // ends at the column the time ends at
			}
			if pp.Label != "" {
				out = append(out, "     "+dimStyle.Render(pp.Label))
			}
		default:
			out = append(out, wrapMark(faintStyle.Render("○"), faintStyle, text, w)...)
		}
	}
	if hasImage {
		out = append(out, "")
		for _, l := range wrapLines("Only the first agent waits for this. The next one with the same tools starts right away.", w-4) {
			out = append(out, "  "+faintStyle.Render(l))
		}
	}
	out = append(out, "", "  "+faintStyle.Render("You can keep using agentctl meanwhile (tab)."))
	if rv.waiting != "" {
		out = append(out, "", "  "+warnStyle.Render(rv.waiting))
	}
	return out
}

// elapsedText is "1m 04s" or "7s".
func elapsedText(d time.Duration) string {
	s := int(d.Seconds())
	if s < 60 {
		return fmt.Sprintf("%ds", s)
	}
	return fmt.Sprintf("%dm %02ds", s/60, s%60)
}

func progressBar(done, total, w int) string {
	if total <= 0 {
		return ""
	}
	n := min(w, done*w/total)
	return keyStyle.Render(strings.Repeat("━", n)) + faintStyle.Render(strings.Repeat("━", w-n))
}

// wrapPrefixed wraps text to w cells with the prefix on its first line and
// spaces under it, in style. Nothing is cut with an ellipsis.
func wrapPrefixed(st lipgloss.Style, prefix, text string, w int) []string {
	pw := lipgloss.Width(prefix)
	ls := wrapLines(printable(text), max(10, w-pw))
	out := make([]string, 0, len(ls))
	for i, l := range ls {
		pre := strings.Repeat(" ", pw)
		if i == 0 {
			pre = prefix
		}
		out = append(out, st.Render(pre+l))
	}
	return out
}

// wrapNumbered is a numbered step wrapped under its text.
func wrapNumbered(n int, text string, w int) []string {
	num := fmt.Sprintf("  %s  ", faintStyle.Render(fmt.Sprint(n)))
	nw := lipgloss.Width(num)
	ls := wrapLines(printable(text), max(10, w-nw))
	var out []string
	for i, l := range ls {
		pre := strings.Repeat(" ", nw)
		if i == 0 {
			pre = num
		}
		out = append(out, pre+inkStyle.Render(l))
	}
	return out
}

// wrapMark is a state mark followed by wrapped text.
func wrapMark(mark string, st lipgloss.Style, text string, w int) []string {
	ls := wrapLines(printable(text), max(10, w-6))
	var out []string
	for i, l := range ls {
		pre := "     "
		if i == 0 {
			pre = "  " + mark + "  "
		}
		out = append(out, pre+st.Render(l))
	}
	return out
}

func (rv *aiReview) doneLines(w int) []string {
	r := rv.res
	var out []string
	if r == nil {
		return []string{errStyle.Render(rv.err)}
	}
	for _, s := range r.Created {
		out = append(out, "  "+okStyle.Render("✓")+" "+inkStyle.Render(s))
	}
	if r.Failed != "" && rv.isSetup(r.Failed) {
		return rv.failedSetupLines(w)
	}
	if r.Failed != "" {
		out = append(out, "  "+errStyle.Render("✕ "+r.Failed))
		if r.Err != nil {
			for _, l := range wrapLines("why: "+r.Err.Error(), w) {
				out = append(out, "    "+errStyle.Render(l))
			}
		}
		out = append(out, "", dimStyle.Render("What is listed above exists now. Nothing was rolled back."),
			dimStyle.Render("Esc goes back to the chat: ask for what is missing, or fix it on the Roles screen."))
		return out
	}
	for _, n := range r.Notes {
		out = append(out, "", "  "+warnStyle.Render(n))
	}
	next := "It is stopped: select it and press s to start it."
	if rv.plan.Agent.Start {
		next = "It was started: press enter on it to see it."
	}
	return append(out, "", dimStyle.Render(next), faintStyle.Render("esc closes this."))
}

// footer is what the key row of the card does not say: the keys that work
// beside it (the footer adds "? all keys" itself).
func (rv *aiReview) footer() string { return "" }

// keys is the key row drawn inside the card.
func (rv *aiReview) keys() string {
	if rv.take != nil && rv.phase == rvReview {
		return rv.takeKeys()
	}
	switch {
	case rv.phase == rvAccept:
		if !rv.seenEnd {
			return hints("pgdn", "read on", "↑/↓", "scroll", "esc", "no, back to the review")
		}
		return hints("enter", "yes, create everything", "esc", "no, back to the review", "pgup", "read again")
	case rv.editing:
		return hints("enter", "apply", "esc", "cancel")
	case rv.phase == rvRunning:
		return hints("l", "setup log", "esc", "stop")
	case rv.phase == rvDocker:
		d := rv.dockerIssue()
		if d != nil && d.Fix.Display() != "" {
			return hints("enter", "run it", "r", "check again", "w", "without Docker", "esc", "back to review")
		}
		return hints("r", "check again", "w", "without Docker", "esc", "back to review")
	case rv.phase == rvConfirm:
		return hints("enter", "yes", "esc", "no")
	case rv.phase == rvFix:
		return hints("enter", "sign in", "r", "retry", "esc", "back to review")
	case rv.phase == rvDone && rv.res != nil && rv.res.Failed != "" && rv.isSetup(rv.res.Failed):
		if rv.res.Issue != nil && rv.res.Issue.Restart != "" {
			return hints("r", "check again", "esc", "back to review")
		}
		return hints("r", "try again", "l", "setup log", "esc", "back to review")
	case rv.phase == rvDone:
		return hints("esc", "close")
	case rv.blocked():
		return hints("enter", "edit", "↑/↓", "field", "ctrl+l", "command line", "esc", "back")
	}
	if sg := rv.plan.SignIn; sg != nil && len(sg.Change) > 0 {
		return hints("ctrl+s", "create", "enter", "edit", "↑/↓", "field", "space", "start or not", "ctrl+l", "command line", "ctrl+t", "sign-in", "esc", "back")
	}
	return hints("ctrl+s", "create", "enter", "edit", "↑/↓", "field", "space", "start or not", "ctrl+l", "command line", "esc", "back")
}

// aiCardKey handles keys while the review card is open.
func (m *Model) aiCardKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	rv, p := m.aiCard, m.ai()
	if rv.take != nil {
		return m.takeKey(k)
	}
	ks := k.String()
	switch rv.phase {
	case rvRunning:
		switch ks {
		case "l":
			m.aiShowBuildLog()
		case "tab":
			rv.hidden = true // the panel stays usable; the card comes back when it is done
		case "esc":
			if rv.cancel != nil {
				rv.cancel()
			}
		}
		return m, nil
	case rvDocker:
		return m.aiDockerKey(k)
	case rvConfirm:
		return m.aiConfirmKey(k)
	case rvFix:
		return m.aiFixKey(k)
	case rvDone:
		if rv.res != nil && rv.res.Failed != "" && rv.isSetup(rv.res.Failed) {
			switch ks {
			case "r":
				return m, m.aiExecuteSetup()
			case "l":
				m.aiShowBuildLog()
				return m, nil
			case "esc":
				rv.phase, rv.res = rvReview, nil
				m.aiLog("note", "Back in the review. The plan is kept.")
				return m, nil
			}
			return m, nil
		}
	}
	if rv.phase == rvAccept {
		switch ks {
		case "up", "down", "pgup", "pgdown":
			d := map[string]int{"up": -1, "down": 1, "pgup": -5, "pgdown": 5}[ks]
			rv.off = max(0, min(rv.max, rv.off+d))
			return m, nil
		case "enter", "y":
			if !rv.seenEnd {
				rv.off = min(rv.max, rv.off+5)
				return m, nil
			}
			plan, err := p.planner.Edit("accept_warnings", "true")
			if err != nil {
				rv.phase, rv.err = rvReview, clean(err.Error())
				return m, nil
			}
			if plan != nil {
				rv.plan = cleanPlan(plan)
			}
			rv.accepted = true
			return m, m.aiExecute()
		case "esc", "n":
			rv.phase = rvReview
		}
		return m, nil
	}
	if rv.editing {
		switch ks {
		case "esc":
			rv.editing, rv.err = false, ""
		case "enter":
			f := aiFields[rv.cur].key
			plan, err := p.planner.Edit(f, strings.TrimSpace(rv.edit.Value()))
			if err != nil {
				rv.err = clean(err.Error())
				return m, nil
			}
			if plan != nil {
				rv.plan = cleanPlan(plan)
			}
			rv.accepted = false
			rv.editing, rv.err = false, ""
		default:
			var cmd tea.Cmd
			rv.edit, cmd = rv.edit.Update(k)
			return m, cmd
		}
		return m, nil
	}
	if rv.phase == rvReview {
		// The input bar under the review takes a typed change. Every printable
		// key is text, always: the review's own keys are enter, the arrows,
		// space (with nothing typed), esc and ctrl keys.
		typed := p.in.Value() != ""
		text := k.Type == tea.KeyRunes || k.Type == tea.KeySpace
		switch {
		case ks == "enter" && typed:
			text := strings.TrimSpace(p.in.Value())
			if text == "" {
				p.in.SetValue("")
				return m, nil
			}
			m.aiCard = nil
			return m, m.aiSubmit(aiSend{text: text})
		case ks == "esc" && typed:
			p.in.SetValue("")
			return m, nil
		case text && (typed || ks != " "):
			fc := p.in.Focus()
			var cmd tea.Cmd
			p.in, cmd = p.in.Update(k)
			return m, tea.Batch(fc, cmd)
		case ks == "ctrl+u", ks == "backspace", ks == "left", ks == "right", ks == "home", ks == "end", ks == "delete":
			if typed {
				var cmd tea.Cmd
				p.in, cmd = p.in.Update(k)
				return m, cmd
			}
		}
	}
	switch ks {
	case "pgup":
		rv.off = max(0, rv.off-5)
	case "pgdown":
		rv.off = min(rv.max, rv.off+5)
	case "up":
		rv.cur, rv.follow = max(0, rv.cur-1), true
	case "down":
		rv.cur, rv.follow = min(len(aiFields)-1, rv.cur+1), true
	case "enter":
		if rv.phase == rvReview {
			rv.edit.SetValue(printable(rv.field(aiFields[rv.cur].key)))
			rv.edit.CursorEnd()
			rv.editing, rv.err = true, ""
			return m, rv.edit.Focus()
		}
	case "ctrl+l":
		if rv.phase == rvReview {
			rv.showCLI = !rv.showCLI
		}
	case "ctrl+t":
		if rv.phase == rvReview && rv.plan.SignIn != nil && len(rv.plan.SignIn.Change) > 0 {
			m.modal = &modal{title: "How should the agent sign in?",
				body: []string{"Your Claude subscription counts against your plan.", "An Anthropic API key is billed per use."},
				opts: []option{
					{"s", "my Claude subscription", func() tea.Cmd { return m.aiChangeSignIn(app.SignInSubscription) }},
					{"a", "an Anthropic API key", func() tea.Cmd { return m.aiChangeSignIn(app.SignInAPIKey) }},
					{"c", "cancel", nil},
				}}
		}
	case " ":
		if rv.phase == rvReview {
			plan, err := p.planner.Edit("start", fmt.Sprint(!rv.plan.Agent.Start))
			if err != nil {
				rv.err = clean(err.Error())
			} else if plan != nil {
				rv.plan, rv.err, rv.accepted = cleanPlan(plan), "", false
			}
		}
	case "ctrl+s":
		if rv.phase != rvReview {
			return m, nil
		}
		if rv.blocked() {
			rv.err = "Fix the errors first: ctrl+s is off while there are any."
			return m, nil
		}
		if len(rv.plan.Warnings) > 0 && !rv.accepted {
			rv.phase, rv.off, rv.seenEnd = rvAccept, 0, false
			return m, nil
		}
		return m, m.aiExecute()
	case "esc":
		m.aiCard = nil
		if rv.phase == rvDone && rv.res != nil && rv.res.Failed == "" {
			// done: a fresh conversation next time
			p.planner, p.q = nil, nil
			m.selectAgent = rv.res.Agent
			return m, loadCmd(m.app)
		}
		if rv.phase == rvDone {
			return m, loadCmd(m.app)
		}
		m.aiLog("note", "Back in the chat. The plan is kept: ask for a change, or ask again.")
	}
	return m, nil
}

func (m *Model) aiExecute() tea.Cmd { return m.aiExecuteSetup() }

func (m *Model) aiOnExec(msg aiExecMsg) tea.Cmd {
	p, rv := m.ai(), m.aiCard
	if msg.seq != p.seq || rv == nil {
		return nil
	}
	m.clearBusy("creating…")
	rv.cancel, rv.hidden = nil, false
	if msg.err != nil && msg.res == nil {
		// the engine refused (the plan changed, warnings not accepted): back to the review
		rv.phase, rv.err, rv.accepted = rvReview, clean(msg.err.Error()), false
		if pl := p.planner.Plan(); pl != nil {
			rv.plan = cleanPlan(pl)
		}
		return nil
	}
	if msg.res != nil && msg.res.Review != nil {
		// a check that waited for the account found something: the review again
		r := cleanResult(msg.res)
		rv.phase, rv.res, rv.plan, rv.accepted, rv.err = rvReview, nil, r.Review, false, r.Notice
		m.aiLog("note", r.Notice)
		return tea.Batch(loadCmd(m.app), storeRefreshCmd(m.app))
	}
	rv.phase = rvDone
	rv.res = cleanResult(msg.res)
	if rv.res == nil {
		rv.res = &app.PlanResult{Failed: "nothing was reported; check agentctl agent list"}
	}
	switch r := rv.res; {
	case m.aiOnSetupFailed(rv):
		m.aiLog("err", "Stopped at: "+r.Failed)
	case r.Failed != "":
		m.aiLog("err", "Stopped at: "+r.Failed)
	default:
		m.aiLog("ok", "Created "+r.Agent+": "+plural(len(r.Created), "step", "steps")+" done.")
	}
	return tea.Batch(loadCmd(m.app), storeRefreshCmd(m.app))
}

var _ = lipgloss.Width

// shownUnderRole says whether a plan-level line repeats one already shown
// under its role ("role NAME: ..."): the same problem appears once.
func (rv *aiReview) shownUnderRole(line string) bool {
	for _, cs := range rv.plan.Commands {
		if line == cs.Label+": "+cs.Title+": "+cs.Warning {
			return true
		}
	}
	for _, r := range rv.plan.NewRoles {
		pre := "role " + r.Name + ": "
		if rest, ok := strings.CutPrefix(line, pre); ok {
			for _, x := range append(append([]string{}, r.Errors...), r.Warnings...) {
				if x == rest {
					return true
				}
			}
		}
		for _, x := range r.Warnings {
			if strings.HasSuffix(line, ": "+x) && strings.Count(line, ": ") <= 1+strings.Count(x, ": ") {
				return true // "GCP: roles/viewer: sensitive ..." repeats the role's own line
			}
		}
	}
	return false
}
