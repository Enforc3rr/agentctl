package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// view draws the card: the fields, a picker when one is open, and the AI chat
// (right side from 110 columns, under the fields when narrow) or the offer to
// set an AI up.
func (rb *roleBuilder) view(f *form, width, height int) string {
	wide := rb.ai && width >= 110
	maxInner := max(26, min(124, width-2)-6)
	leftW := max(26, min(cardMaxOuter, width-2)-6)
	rows := height
	var top []string
	if !rb.ai {
		top = append(top, keyStyle.Render("✦ ")+inkStyle.Render("Set up an AI to help write this role")+"  "+keycap("ctrl+a"), "")
	}
	rows -= len(top)
	chatRows := 0
	if rb.ai && !wide {
		chatRows = 4
		if rb.chatFocus || rb.ready != nil {
			chatRows = 6
		}
	}
	if wide {
		leftW = 58
	}
	revLines := rb.reviewLines(leftW)
	left := f.body(leftW, max(8, rows-chatRows-len(revLines)))
	if len(revLines) > 0 {
		left += "\n\n" + strings.Join(revLines, "\n")
	}
	var content string
	switch {
	case wide:
		rightW := max(30, min(56, maxInner-leftW-3))
		h := max(10, lipgloss.Height(left))
		bar := strings.TrimRight(strings.Repeat(faintStyle.Render("│")+"\n", h), "\n")
		content = lipgloss.JoinHorizontal(lipgloss.Top,
			lipgloss.NewStyle().Width(leftW).Render(left), " "+bar+" ",
			lipgloss.NewStyle().Width(rightW).Render(rb.chatView(rightW, h)))
	case rb.ai:
		content = left + "\n\n" + rb.chatView(leftW, chatRows)
	default:
		content = left
	}
	if len(top) > 0 {
		content = strings.Join(top, "\n") + "\n" + content
	}
	return renderCardMax(width, min(124, width-2), f.title, false, f.intro, content)
}

// reviewLines is the designer's verdict under the fields, while the form is
// as the AI left it.
func (rb *roleBuilder) reviewLines(w int) []string {
	rv := rb.rev
	if rv == nil || rv.sig != rb.f.signature() {
		return nil
	}
	var out []string
	for _, e := range rv.errs {
		out = append(out, errStyle.Render(trunc("✕ "+e, w)))
	}
	for _, x := range rv.warns {
		out = append(out, warnStyle.Render(trunc("! "+x, w)))
	}
	if len(out) == 0 {
		out = append(out, okStyle.Render(trunc(rv.ok, w)))
	}
	if len(out) > 3 {
		out = out[:3]
	}
	return out
}

// dropdown is the picker drawn right under its field, in the column of the
// input boxes (form.below).
func (rb *roleBuilder) dropdown(i, indent, width int) string {
	if rb.pick == nil || rb.fields[rb.pick.field].idx != i {
		return ""
	}
	pre := strings.Repeat(" ", indent)
	var out []string
	for _, l := range strings.Split(rb.pickerView(width), "\n") {
		out = append(out, pre+l)
	}
	return strings.Join(out, "\n")
}

func (rb *roleBuilder) pickerView(w int) string {
	p := rb.pick
	var b strings.Builder
	if p.loading {
		return b.String() + rb.m.spin.View() + " " + dimStyle.Render("asking the cloud…")
	}
	b.WriteString(p.filter.View() + "\n")
	vis := p.visible()
	n := len(vis) + 1
	first := max(0, min(p.cur-2, n-5))
	for i := first; i < min(n, first+5); i++ {
		label, hint := "Other…", "type your own"
		if i < len(vis) {
			label, hint = vis[i].Label, vis[i].Hint
			if label == "" {
				label = vis[i].Value
			}
		}
		line := pad(label, w/2) + " " + dimStyle.Render(trunc(hint, w-w/2-5))
		if i == p.cur {
			b.WriteString(selStyle.Render("▌ ") + barStyle.Render(pad(label, w/2)) + " " + dimStyle.Render(trunc(hint, w-w/2-5)) + "\n")
		} else {
			b.WriteString("  " + line + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// chatView is the conversation (newest at the bottom, scrollable) and the
// input, h rows in all.
func (rb *roleBuilder) chatView(w, h int) string {
	title := headStyle.Render("AI help")
	if rb.chatFocus {
		title = keyStyle.Render("▌ AI help")
	}
	title += dimStyle.Render("  ctrl+a")
	var lines []string
	const lab = 5 // label column: "you  ", "ai   "
	for _, c := range rb.hist {
		var label string
		st := inkStyle
		switch c.who {
		case "you":
			label, st = dimStyle.Render(pad("you", lab)), inkStyle
		case "ai":
			label = keyStyle.Render(pad("ai", lab))
		case "err":
			label, st = errStyle.Render(pad("✕", lab)), errStyle
		default:
			label, st = strings.Repeat(" ", lab), faintStyle
		}
		for i, l := range wrapLines(c.text, w-lab-1) {
			if i > 0 {
				label = strings.Repeat(" ", lab)
			}
			lines = append(lines, label+st.Render(l))
		}
		lines = append(lines, "")
	}
	if len(rb.hist) == 0 && !rb.thinking {
		lines = append(lines, wrapStyled(dimStyle, "Say what you need and I fill in the form, e.g. read-only to bucket logs-prod in prod.", w-1)...)
	}
	if rb.thinking {
		lines = append(lines, keyStyle.Render(pad("ai", 3))+rb.m.spin.View()+" "+dimStyle.Render("thinking…"))
	} else if len(lines) > 0 {
		lines = lines[:len(lines)-1]
	}
	room := max(1, h-3)
	end := max(0, len(lines)-rb.histOff)
	if rb.histOff > len(lines)-1 {
		rb.histOff = max(0, len(lines)-1)
		end = len(lines) - rb.histOff
	}
	start := max(0, end-room)
	shown := lines[start:end]
	if start > 0 {
		shown = append([]string{dimStyle.Render(fmt.Sprintf("↑ %d earlier", start))}, shown[min(1, len(shown)):]...)
	}
	rb.chatIn.Width = max(6, w-4)
	input := lipgloss.NewStyle().Background(surface).Padding(0, 1).Width(max(10, w-2)).Render(rb.chatIn.View())
	return title + "\n" + strings.Join(shown, "\n") + "\n\n" + input
}

func wrapStyled(st lipgloss.Style, s string, w int) []string {
	var out []string
	for _, l := range wrapLines(s, w) {
		out = append(out, st.Render(l))
	}
	return out
}

// PreviewNewRole opens the guided role form for tools/tuishots. ai says
// whether an AI backend counts as configured; state is "" (empty form),
// "chat" (a finished exchange with the fields filled) or "picker" (the account
// list open).
func (m *Model) PreviewNewRole(mod string, ai bool, state string) {
	m.screen = scrRoles
	m.openNewRole(mod, nil)
	if m.form == nil {
		return
	}
	rb, ok := m.form.hook.(*roleBuilder)
	if !ok {
		return
	}
	rb.ai = ai
	rb.syncAI()
	switch state {
	case "chat":
		rb.note("you", "read-only to bucket logs-prod in prod")
		rb.note("ai", "Scoped to the prod account and one bucket.\nFilled in: name, description, account, actions, resources.")
		rb.setValue("name", "logs-prod-reader")
		rb.setValue("description", "Read the logs-prod bucket")
		rb.setValue("account", "prod")
		rb.setValue("actions", "s3:GetObject, s3:ListBucket")
		rb.setValue("resources", "arn:aws:s3:::logs-prod, arn:aws:s3:::logs-prod/*")
		for _, k := range []string{"name", "description", "account", "actions", "resources"} {
			rb.aiVal[k] = rb.value(k)
		}
		rb.rev = &rbReview{sig: rb.f.signature(), ok: "✓ Review: read-only · 2 permissions · no warnings"}
		rb.note("you", "no, also allow staging")
		rb.thinking = true
		rb.chatFocus = true
	case "picker":
		rb.f.focus = rb.byKey["account"].idx
		rb.pick = &rbPicker{field: indexOf(rb.fields, rb.byKey["account"]), opts: []app.FieldOption{
			{Value: "prod", Label: "prod 111111111111", Hint: "configured"},
			{Value: "dev", Label: "dev 222222222222", Hint: "configured · profile dev"},
			{Value: "sandbox", Label: "sandbox 444444444444", Hint: "profile sandbox"},
			{Value: "legacy", Label: "profile legacy · account unknown, looked up when picked"},
		}}
		rb.pick.filter.Prompt = "> "
		rb.pick.filter.Placeholder = "type to filter"
	}
}
