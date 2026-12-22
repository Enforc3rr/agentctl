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
	{"name", "name"}, {"kind", "agent"}, {"runtime", "runs in"}, {"model", "model"}, {"instructions", "instructions"},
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
	follow   bool // the focus moved: keep its row in view

	mu     sync.Mutex
	states map[int]app.PlanProgress // the newest report of each step, by index in Plan.Steps

	cancel  context.CancelFunc // stops Execute (esc while it runs)
	hidden  bool               // the card is put aside while it runs (tab); the panel stays usable
	started time.Time
	waiting string // "waiting for Docker…" while the daemon starts
	notice  string // one line under the Docker screen after a check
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

func (rv *aiReview) view(m *Model) string {
	w := min(m.width-10, 96)
	p := rv.plan
	var b []string
	sec := func(t string) { b = append(b, "", titleStyle.Render(t)) }
	title := "Review: deploy " + p.Agent.Name
	var sub []string
	switch rv.phase {
	case rvReview:
		sub = []string{"Everything below is created when you press ctrl+s. Nothing exists yet."}
	case rvRunning:
		title = "Creating " + p.Agent.Name + "…"
	case rvDone:
		title = "Created " + p.Agent.Name
		if rv.res != nil && rv.res.Failed != "" {
			title = "Stopped part way"
		}
	}
	if rv.phase == rvDone {
		return renderCardMax(m.width, w, title, rv.res != nil && rv.res.Failed != "", nil, strings.Join(rv.doneLines(w-8), "\n"))
	}
	if rv.phase == rvAccept {
		var l []string
		for _, x := range p.Warnings {
			for i, wl := range wrapLines(printable(x), w-14) {
				pre := "  "
				if i == 0 {
					pre = warnStyle.Render("! ")
				}
				l = append(l, pre+warnStyle.Render(wl))
			}
		}
		l = append(l, "", titleStyle.Render("Accept these warnings and create everything?"),
			keycap("enter")+" "+dimStyle.Render("yes, create everything")+"   "+keycap("esc")+" "+dimStyle.Render("no, back to the review")+"   "+faintStyle.Render("(y / n also work)"))
		return renderCardMax(m.width, w, "Warnings", false, nil, strings.Join(l, "\n"))
	}
	if rv.phase == rvRunning {
		return renderCardMax(m.width, w, title, false, nil, strings.Join(rv.runLines(m, w-8), "\n"))
	}
	if rv.phase == rvDocker {
		return renderCardMax(m.width, w, rv.dockerTitle(), false, nil, strings.Join(rv.dockerLines(w-8), "\n"))
	}
	if rv.phase == rvFix {
		return renderCardMax(m.width, w, "Creating "+p.Agent.Name, true, nil, strings.Join(rv.fixLines(w-8), "\n"))
	}
	if rv.phase == rvConfirm {
		return renderCardMax(m.width, w, "One thing needs your yes", false, nil, strings.Join(rv.confirmLines(w-8), "\n"))
	}
	if rv.err != "" { // why the review is shown again: first, where it is seen
		b = append(b, "")
		b = append(b, wrapPrefixed(warnStyle, "", rv.err, w-8)...)
	}
	sec("Agent")
	focusLine := 0
	for i, f := range aiFields {
		v := rv.field(f.key)
		if v == "" {
			if f.key == "model" {
				continue
			}
			v = "-"
		}
		edge := "  "
		if i == rv.cur {
			edge = keyStyle.Render("▌") + " "
			focusLine = len(b) - 1
		}
		if rv.editing && i == rv.cur {
			rv.edit.Width = max(10, w-24)
			v = rv.edit.View()
		} else if f.key == "instructions" {
			ls := wrapLines(printable(v), max(20, w-24))
			b = append(b, edge+dimStyle.Render(pad(f.label, 13))+inkStyle.Render(ls[0]))
			for _, l := range ls[1:] {
				b = append(b, strings.Repeat(" ", 15)+inkStyle.Render(l))
			}
			continue
		} else {
			switch f.key {
			case "kind":
				v = kindLabel(v)
			case "runtime":
				v = runtimeLabel(v)
			}
			v = trunc(inkStyle.Render(v), w-24)
		}
		b = append(b, edge+dimStyle.Render(pad(f.label, 13))+v)
	}
	if sg := p.SignIn; sg != nil {
		for i, l := range wrapLines(printable(sg.Text), max(20, w-24)) {
			pre := strings.Repeat(" ", 15)
			if i == 0 {
				pre = "  " + dimStyle.Render(pad("sign-in", 13))
			}
			b = append(b, pre+inkStyle.Render(l))
		}
		if len(sg.Change) > 0 {
			b = append(b, strings.Repeat(" ", 15)+faintStyle.Render("press i to change it"))
		}
	}
	for _, ac := range p.Accounts {
		sec(ac.Label + "  " + ac.Name)
		if ac.Target != "" && ac.Target != ac.Name {
			b = append(b, "  "+dimStyle.Render(pad("manages", 13))+inkStyle.Render(printable(ac.Target)))
		}
		who := printable(ac.Source)
		if who == "" {
			who = "already connected"
		}
		b = append(b, "  "+dimStyle.Render(pad("signed in", 13))+inkStyle.Render(trunc(who, w-24)))
		var more []string
		if ac.Identity != "" {
			more = append(more, printable(ac.Identity))
		}
		if ac.Connect {
			more = append(more, "found on this machine")
		}
		if ac.Select {
			more = append(more, "selected from now on")
		}
		if len(more) > 0 {
			b = append(b, strings.Repeat(" ", 15)+faintStyle.Render(trunc(strings.Join(more, " · "), w-24)))
		}
	}
	if len(p.NewRoles) > 0 || len(p.Grants) > 0 {
		sec("Roles")
		for _, n := range p.Notes {
			b = append(b, wrapPrefixed(dimStyle, "  ", n, w-8)...)
		}
		isNew := map[string]bool{}
		for _, r := range p.NewRoles {
			isNew[r.Name] = true
			line := "  " + okStyle.Render("+") + " " + titleStyle.Render(r.Name) + "  " + okStyle.Render("new")
			if r.Summary != "" {
				line += "  " + dimStyle.Render(r.Summary)
			}
			b = append(b, trunc(line, w-8))
			for _, x := range r.Warnings {
				b = append(b, wrapPrefixed(warnStyle, "      ! ", x, w-8)...)
			}
			for _, x := range r.Errors {
				b = append(b, wrapPrefixed(errStyle, "      ✕ ", x, w-8)...)
			}
		}
		for _, g := range p.Grants {
			if !isNew[g] {
				b = append(b, "    "+inkStyle.Render(g)+"  "+faintStyle.Render("existing"))
			}
		}
	}
	for _, x := range p.Warnings {
		if rv.shownUnderRole(x) {
			continue
		}
		b = append(b, "")
		b = append(b, wrapPrefixed(warnStyle, "! ", x, w-8)...)
	}
	sec("When you press ctrl+s")
	detail := map[int]string{}
	for _, st := range p.Setup {
		detail[st.Step] = st.Detail
	}
	for i, s := range p.Steps {
		b = append(b, wrapNumbered(i+1, s, w-8)...)
		if d := detail[i]; d != "" {
			for _, l := range wrapLines(printable(d), w-14) {
				b = append(b, "     "+faintStyle.Render(l))
			}
		}
	}
	if !hasStartStep(p.Steps) {
		state, st := "off", faintStyle
		if p.Agent.Start {
			state, st = "on", inkStyle
		}
		b = append(b, "  "+st.Render(fmt.Sprintf("%d  Start %s  (%s · space to toggle)", len(p.Steps)+1, p.Agent.Name, state)))
	} else {
		b = append(b, "  "+faintStyle.Render("space toggles starting the agent"))
	}
	if p.CLI != "" {
		b = append(b, "")
		for i, l := range strings.Split(p.CLI, "\n") {
			pre := "  "
			if i == 0 {
				pre = "  Same as: "
			}
			b = append(b, trunc(faintStyle.Render(pre+l), w-8))
		}
	}
	if len(p.Errors) > 0 {
		sec("Errors")
		for _, x := range p.Errors {
			if rv.shownUnderRole(x) {
				continue
			}
			b = append(b, wrapPrefixed(errStyle, "  ✕ ", x, w-8)...)
		}
		b = append(b, "  "+errStyle.Render("ctrl+s is off until these are fixed."))
	}
	if len(p.Errors) == 0 && len(p.Setup) > 0 {
		b = append(b, "", "  "+okStyle.Render("Ready.")+" "+dimStyle.Render("agentctl sets up the rest itself."))
	}
	b = b[min(1, len(b)):]
	// a short terminal: the subtitle goes and the card scrolls; moving the
	// focus keeps its row in view (pgup/pgdn scroll by hand)
	room := m.bodyTotal() - 4
	if len(b)+len(sub)+2 > room {
		sub = nil
		rv.max = max(0, len(b)-room+2)
		if rv.follow {
			rv.follow = false
			if focusLine < rv.off+1 {
				rv.off = max(0, focusLine-1)
			}
			if focusLine >= rv.off+room-2 {
				rv.off = focusLine - room + 3
			}
		}
		rv.off = max(0, min(rv.off, rv.max))
		end := min(len(b), rv.off+room-2)
		win := append([]string(nil), b[rv.off:end]...)
		if rv.off > 0 {
			win = append([]string{faintStyle.Render("↑ more")}, win...)
		}
		if end < len(b) {
			win = append(win, faintStyle.Render("↓ more"))
		}
		b = win
	} else {
		rv.off, rv.max = 0, 0
	}
	return renderCardMax(m.width, w, title, false, sub, strings.Join(b, "\n"))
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
				out[len(out)-1] += "  " + faintStyle.Render(elapsedText(pp.Elapsed))
			}
			if pp.Total > 0 {
				out = append(out, "     "+progressBar(pp.Done, pp.Total, max(10, w-20))+"  "+dimStyle.Render(fmt.Sprintf("%d of %d", pp.Done, pp.Total)))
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

func (rv *aiReview) footer() string {
	switch {
	case rv.phase == rvAccept:
		return hints("enter", "yes, create everything", "y", "yes", "esc", "no", "n", "no")
	case rv.editing:
		return hints("enter", "apply", "esc", "cancel")
	case rv.phase == rvRunning:
		return hints("l", "setup log", "tab", "AI ↔ list", "esc", "stop")
	case rv.phase == rvDocker:
		d := rv.dockerIssue()
		if d != nil && d.Fix.Display() != "" {
			return hints("enter", "run it", "r", "check again", "w", "without Docker", "esc", "back to review")
		}
		return hints("r", "check again", "w", "without Docker", "esc", "back to review")
	case rv.phase == rvConfirm:
		return hints("enter", "yes", "esc", "no")
	case rv.phase == rvFix:
		return hints("enter", "sign in", "r", "retry", "tab", "AI ↔ list", "esc", "back to review")
	case rv.phase == rvDone && rv.res != nil && rv.res.Failed != "" && rv.isSetup(rv.res.Failed):
		if rv.res.Issue != nil && rv.res.Issue.Restart != "" {
			return hints("r", "check again", "esc", "back to review")
		}
		return hints("r", "try again", "l", "setup log", "esc", "back to review")
	case rv.phase == rvDone:
		return hints("esc", "close")
	case rv.blocked():
		return hints("e", "edit a field", "↑/↓", "field", "space", "toggle start", "i", "sign-in", "esc", "back to chat")
	}
	return hints("ctrl+s", "create all", "e", "edit a field", "space", "toggle start", "esc", "back to chat")
}

// aiCardKey handles keys while the review card is open.
func (m *Model) aiCardKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	rv, p := m.aiCard, m.ai()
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
		case "enter", "y":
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
	switch ks {
	case "pgup":
		rv.off = max(0, rv.off-5)
	case "pgdown":
		rv.off = min(rv.max, rv.off+5)
	case "up", "k":
		rv.cur, rv.follow = max(0, rv.cur-1), true
	case "down", "j":
		rv.cur, rv.follow = min(len(aiFields)-1, rv.cur+1), true
	case "e", "enter":
		if rv.phase == rvReview {
			rv.edit.SetValue(printable(rv.field(aiFields[rv.cur].key)))
			rv.edit.CursorEnd()
			rv.editing, rv.err = true, ""
			return m, rv.edit.Focus()
		}
	case "i":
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
			rv.phase = rvAccept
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
	for _, r := range rv.plan.NewRoles {
		pre := "role " + r.Name + ": "
		if rest, ok := strings.CutPrefix(line, pre); ok {
			for _, x := range append(append([]string{}, r.Errors...), r.Warnings...) {
				if x == rest {
					return true
				}
			}
		}
	}
	return false
}
