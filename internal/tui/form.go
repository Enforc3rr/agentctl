package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// field is one row of a form: a text input, or a fixed list of choices
// cycled with ←/→.
type field struct {
	label, hint string
	required    bool
	choices     []string
	choice      int
	in          textinput.Model
	// secret masks the input (API keys): it is never drawn, only bullets.
	secret bool
	// multi turns choices into a multi-select: left/right move choice, space
	// toggles picked[choice].
	multi  bool
	picked map[int]bool
	// hintFn, if set, makes the hint depend on the current value.
	hintFn func(fl *field) string
	// onChange runs after ←/→ changed the selected choice.
	onChange func()
	// hidden, if set and true, drops the field from the form entirely: it is
	// not drawn, not tabbed to and not required.
	hidden func() bool
	// display maps a choice to the text shown for it (the value stays the
	// choice itself); missing entries show as they are.
	display map[string]string
	// onToggle, if set, runs before space toggles choice i of a multi-select;
	// returning false leaves it unticked.
	onToggle func(i int) bool
	// dimmed, if set, draws the choices it returns true for in the muted colour.
	dimmed func(choice string) bool
	// tag, if set, adds a faint tag after a choice ("(plugin)", "not set up").
	tag func(choice string) string
}

func (fl *field) shownChoice(c string) string {
	if d, ok := fl.display[c]; ok {
		return d
	}
	return c
}

func (fl *field) isHidden() bool { return fl.hidden != nil && fl.hidden() }

// shown lists the indexes of the fields that are not hidden, in tab order.
func (f *form) shown() []int {
	var v []int
	for i, fl := range f.fields {
		if !fl.isHidden() {
			v = append(v, i)
		}
	}
	return v
}

// step moves the focus by d (1 or -1) over the shown fields, wrapping round.
func (f *form) step(d int) tea.Cmd {
	v := f.shown()
	if len(v) == 0 {
		return nil
	}
	pos := -1
	for j, i := range v {
		if i == f.focus {
			pos = j
		}
	}
	if pos < 0 { // the focused field just got hidden
		pos = 0
		if d < 0 {
			pos = len(v) - 1
		}
		return f.setFocus(v[pos])
	}
	return f.setFocus(v[(pos+d+len(v))%len(v)])
}

// form is a vertical list of fields shown like a modal. While it is open it
// gets every key, so letters are typed into the focused field.
type form struct {
	title string
	intro []string
	// fields are in tab order.
	fields []*field
	focus  int
	// err is shown in red under the fields; values are kept after a failed submit.
	err string
	// busy is set while a submit runs in the background (keys are ignored but esc).
	busy bool
	// confirmed is the signature of the values the user was warned about
	// (see Model.submitRole): submitting them unchanged again goes through.
	confirmed string
	// submit is called with valid values (required fields filled in).
	submit func() tea.Cmd
	// ext, if set, replaces the fields: it draws the card body and takes the
	// keys (the permissions step of the new-agent wizard).
	ext formExt
	// onClose runs after esc closed the form.
	onClose func() tea.Cmd
	// note, if set, is a muted line at the bottom of the card; footerFn, if
	// set, replaces the footer keys.
	note     func() string
	footerFn func() string
	// enterSubmits makes enter submit from any field (not just the last).
	enterSubmits bool
	// stash keeps a later step's state with the form before it (the wizard
	// keeps its permissions while you go back to step 1).
	stash any
}

// formExt is a custom body for a form.
type formExt interface {
	update(k tea.KeyMsg) (closed bool, cmd tea.Cmd)
	view(width, height int) string
	footer() string
}

func newForm(title string) *form { return &form{title: title} }

// add appends a free-text field and returns it for further tweaks.
func (f *form) add(label, placeholder, hint string, required bool) *field {
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = placeholder
	in.Cursor.SetMode(cursor.CursorStatic)
	on := lipgloss.NewStyle().Background(surface)
	in.TextStyle, in.PlaceholderStyle, in.PromptStyle = on.Foreground(ink), on.Foreground(faint), on.Foreground(accent)
	in.Cursor.TextStyle = on.Foreground(ink)
	fl := &field{label: label, hint: hint, required: required, in: in}
	f.fields = append(f.fields, fl)
	if len(f.fields) == 1 {
		fl.in.Focus()
	}
	return fl
}

// addChoice appends a field with fixed choices; the first is selected.
func (f *form) addChoice(label, hint string, choices ...string) *field {
	fl := f.add(label, "", hint, false)
	fl.choices = choices
	return fl
}

// addSecret appends a masked text field (an API key). Its value is shown as
// bullets while typing and is not drawn anywhere else.
func (f *form) addSecret(label, hint string, required bool) *field {
	fl := f.add(label, "", hint, required)
	fl.secret = true
	fl.in.EchoMode = textinput.EchoPassword
	fl.in.EchoCharacter = '•'
	return fl
}

// addMulti appends a multi-select; value is the picked choices joined by ",".
func (f *form) addMulti(label, hint string, choices ...string) *field {
	fl := f.addChoice(label, hint, choices...)
	fl.multi, fl.picked = true, map[int]bool{}
	return fl
}

// setChoice selects the choice named v (if present).
func (fl *field) setChoice(v string) {
	for i, c := range fl.choices {
		if c == v {
			fl.choice = i
		}
	}
}

// pickedValues are the chosen entries of a multi-select, in order.
func (fl *field) pickedValues() []string {
	var out []string
	for i, c := range fl.choices {
		if fl.picked[i] {
			out = append(out, c)
		}
	}
	return out
}

// value is the trimmed text of field i, or the selected choice.
func (f *form) value(i int) string {
	fl := f.fields[i]
	if fl.multi {
		return strings.Join(fl.pickedValues(), ",")
	}
	if len(fl.choices) > 0 {
		return fl.choices[fl.choice]
	}
	return strings.TrimSpace(fl.in.Value())
}

// signature identifies the current values, to tell whether they changed.
func (f *form) signature() string {
	var parts []string
	for i := range f.fields {
		parts = append(parts, f.value(i))
	}
	return strings.Join(parts, "\x00")
}

func (f *form) setFocus(i int) tea.Cmd {
	if i < 0 || i >= len(f.fields) {
		return nil
	}
	f.fields[f.focus].in.Blur()
	f.focus = i
	return f.fields[i].in.Focus()
}

// update handles a key; it returns whether the form closes and a command.
func (f *form) update(k tea.KeyMsg) (bool, tea.Cmd) {
	if f.ext != nil {
		return f.ext.update(k)
	}
	if k.String() == "esc" {
		return true, nil
	}
	if f.busy {
		return false, nil
	}
	fl := f.fields[f.focus]
	switch k.String() {
	case "tab", "down":
		return false, f.step(1)
	case "shift+tab", "up":
		return false, f.step(-1)
	case "ctrl+s":
		return false, f.trySubmit()
	case "enter":
		if v := f.shown(); f.enterSubmits || len(v) == 0 || f.focus == v[len(v)-1] {
			return false, f.trySubmit()
		}
		return false, f.step(1)
	case " ", "space":
		if fl.multi {
			if fl.onToggle == nil || fl.onToggle(fl.choice) {
				fl.picked[fl.choice] = !fl.picked[fl.choice]
			}
			return false, nil
		}
	case "left", "right":
		if n := len(fl.choices); n > 0 {
			if k.String() == "right" {
				fl.choice = (fl.choice + 1) % n
			} else {
				fl.choice = (fl.choice + n - 1) % n
			}
			if fl.onChange != nil {
				fl.onChange()
			}
			return false, nil
		}
	}
	if len(fl.choices) > 0 || fl.multi {
		return false, nil
	}
	var cmd tea.Cmd
	fl.in, cmd = fl.in.Update(k)
	return false, cmd
}

// trySubmit checks the required fields, then runs the submit callback.
func (f *form) trySubmit() tea.Cmd {
	for i, fl := range f.fields {
		if fl.required && !fl.isHidden() && f.value(i) == "" {
			f.err = fl.label + " is required"
			return f.setFocus(i)
		}
	}
	f.err = ""
	return f.submit()
}

func (f *form) view(width, height int) string {
	if f.ext != nil {
		return f.ext.view(width, height)
	}
	w := max(26, min(cardMaxOuter, width-2)-6) // the card's inner width
	lw := 0
	vis := f.shown()
	for _, fl := range f.fields {
		if n := lipgloss.Width(fl.label); n > lw && !fl.isHidden() {
			lw = n
		}
	}
	var b strings.Builder
	if f.err != "" {
		b.WriteString(errStyle.Render("✕ "+f.err) + "\n\n")
	}
	hint := f.fields[f.focus].hint
	if fn := f.fields[f.focus].hintFn; fn != nil {
		hint = fn(f.fields[f.focus])
	}
	fixed := 5 + len(f.intro) // border, title, blank and a spare row
	var noteText string
	if f.note != nil {
		if noteText = f.note(); noteText != "" {
			fixed += 2
		}
	}
	if f.err != "" {
		fixed += strings.Count(f.err, "\n") + 2
	}
	hintLines := wrapHint(hint, w, 3)
	if len(hintLines) > 0 {
		fixed += 1 + len(hintLines)
	}
	fpos := 0
	for j, i := range vis {
		if i == f.focus {
			fpos = j
		}
	}
	extra := 0 // wrapped multi-select rows take more than one line
	for _, i := range vis {
		if fl := f.fields[i]; fl.multi {
			extra += strings.Count(multiView(fl, i == f.focus, w-2-(lw+4), lw+4), "\n")
		}
	}
	first, last := 0, len(vis)
	if room := height - fixed - extra; room < len(vis) {
		win := max(1, room-2)
		first = max(0, min(fpos-win/2, len(vis)-win))
		last = min(len(vis), first+win)
	}
	if first > 0 {
		b.WriteString(dimStyle.Render(fmt.Sprintf("  ↑ %d more", first)) + "\n")
	}
	boxW := max(10, w-(lw+4))
	for _, i := range vis[first:last] {
		fl := f.fields[i]
		label := pad(fl.label, lw)
		if fl.required {
			label += "*"
		} else {
			label += " "
		}
		var val string
		switch {
		case fl.multi:
			val = multiView(fl, i == f.focus, w-2-(lw+4), lw+4)
		case len(fl.choices) > 0:
			arrow := faintStyle.Background(surface)
			if i == f.focus {
				arrow = lipgloss.NewStyle().Foreground(accent).Background(surface)
			}
			txt := arrow.Render("‹ ") + lipgloss.NewStyle().Foreground(ink).Background(surface).Render(fl.shownChoice(fl.choices[fl.choice])) + arrow.Render(" ›")
			val = lipgloss.NewStyle().Background(surface).Padding(0, 1).Width(boxW).Render(txt)
		default:
			fl.in.Width = max(6, boxW-3)
			if ph := lipgloss.Width(fl.in.Placeholder); fl.in.Value() == "" && ph > 0 && ph < fl.in.Width {
				fl.in.Width = ph // no unstyled padding after a short placeholder
			}
			val = lipgloss.NewStyle().Background(surface).Padding(0, 1).Width(boxW).Render(fl.in.View())
		}
		if i == f.focus {
			b.WriteString(lipgloss.NewStyle().Foreground(accent).Render("▌ "+label) + " " + val + "\n")
		} else {
			b.WriteString(dimStyle.Render("  "+label) + " " + val + "\n")
		}
	}
	if rest := len(vis) - last; rest > 0 {
		b.WriteString(dimStyle.Render(fmt.Sprintf("  ↓ %d more", rest)) + "\n")
	}
	if len(hintLines) > 0 {
		b.WriteString("\n")
		for _, l := range hintLines {
			b.WriteString(faintStyle.Render(l) + "\n")
		}
	}
	if noteText != "" {
		b.WriteString("\n" + dimStyle.Render(noteText) + "\n")
	}
	return renderCard(width, f.title, false, f.intro, strings.TrimRight(b.String(), "\n"))
}

// multiRows is the most rows a multi-select takes; longer lists scroll.
const multiRows = 3

// wrapHint word-wraps text to width, keeping its own line breaks, and cuts it
// to at most max lines, the last ending in … when something was left out.
func wrapHint(text string, width, max int) []string {
	if text == "" {
		return nil
	}
	if width < 10 {
		width = 10
	}
	var lines []string
	for _, para := range strings.Split(text, "\n") {
		cur := ""
		for _, word := range strings.Fields(para) {
			switch {
			case cur == "":
				cur = word
			case lipgloss.Width(cur)+1+lipgloss.Width(word) <= width:
				cur += " " + word
			default:
				lines = append(lines, cur)
				cur = word
			}
		}
		lines = append(lines, cur)
	}
	if len(lines) > max {
		lines = lines[:max]
		l := []rune(lines[max-1])
		for lipgloss.Width(string(l)+"…") > width && len(l) > 0 {
			l = l[:len(l)-1]
		}
		lines[max-1] = strings.TrimRight(string(l), " ") + "…"
	}
	return lines
}

// multiView draws a multi-select as [x] picked, [ ] not, the cursor entry in
// the accent colour. Entries wrap at width, and continuation lines start at
// column indent, under the first checkbox. It takes at most multiRows rows:
// a longer list scrolls to keep the cursor entry in view, with "↑ N more" and
// "↓ N more" markers (N counts entries) on the first and last row.
func multiView(fl *field, focused bool, width, indent int) string {
	if len(fl.choices) == 0 {
		return dimStyle.Render("(none to choose from)")
	}
	type tok struct {
		plain string
		out   string
	}
	var toks []tok
	for i, c := range fl.choices {
		box := "[ ] "
		if fl.picked[i] {
			box = "[x] "
		}
		t := box + fl.shownChoice(c)
		tag := ""
		if fl.tag != nil {
			tag = fl.tag(c)
		}
		plain, tagOut := t, ""
		if tag != "" {
			plain, tagOut = t+"  "+tag, "  "+faintStyle.Render(tag)
		}
		switch {
		case focused && i == fl.choice:
			toks = append(toks, tok{plain, selStyle.Render(t) + tagOut})
		case fl.dimmed != nil && fl.dimmed(c):
			toks = append(toks, tok{plain, faintStyle.Render(t) + tagOut})
		default:
			toks = append(toks, tok{plain, t + tagOut})
		}
	}
	if width < 20 {
		width = 20
	}
	type row struct {
		text  string
		count int // entries on the row
		cur   bool
	}
	wrap := func(width int) []row {
		var rows []row
		cur := row{}
		curW := 0
		for i, t := range toks {
			w := lipgloss.Width(t.plain)
			if cur.count > 0 && curW+2+w > width {
				rows = append(rows, cur)
				cur, curW = row{}, 0
			}
			if cur.count > 0 {
				cur.text += "  "
				curW += 2
			}
			cur.text += t.out
			cur.count++
			curW += w
			if i == fl.choice {
				cur.cur = true
			}
		}
		return append(rows, cur)
	}
	rows := wrap(width)
	var lines []string
	if len(rows) <= multiRows {
		for _, r := range rows {
			lines = append(lines, r.text)
		}
	} else {
		rows = wrap(width - 10) // room for the markers
		at := 0
		for i, r := range rows {
			if r.cur {
				at = i
			}
		}
		first := max(0, min(at-multiRows/2, len(rows)-multiRows))
		last := min(len(rows), first+multiRows)
		above, below := 0, 0
		for i, r := range rows {
			if i < first {
				above += r.count
			} else if i >= last {
				below += r.count
			}
		}
		for i := first; i < last; i++ {
			lines = append(lines, rows[i].text)
		}
		if above > 0 {
			lines[0] += dimStyle.Render(fmt.Sprintf("  ↑ %d more", above))
		}
		if below > 0 {
			lines[len(lines)-1] += dimStyle.Render(fmt.Sprintf("  ↓ %d more", below))
		}
	}
	return strings.Join(lines, "\n"+strings.Repeat(" ", indent))
}

// multiFormHints replace formHints while a multi-select is focused.
var multiFormHints = hints("←/→", "move", "space", "toggle", "esc", "cancel", "ctrl+s", "save", "tab", "next")

var formHints = hints("tab", "next", "esc", "cancel", "ctrl+s", "save", "←/→", "choose", "enter", "next / save", "shift+tab", "prev")

// splitCommand splits a command line into arguments like a minimal shell:
// whitespace separates words; single quotes keep everything literally;
// double quotes keep whitespace and allow \" and \\. Backslashes elsewhere
// are literal, so Windows paths work.
func splitCommand(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inWord := false
	var quote rune
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case quote == '"':
			switch {
			case r == '"':
				quote = 0
			case r == '\\' && i+1 < len(rs) && (rs[i+1] == '"' || rs[i+1] == '\\'):
				i++
				cur.WriteRune(rs[i])
			default:
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case r == ' ' || r == '\t' || r == '\n':
			if inWord {
				args = append(args, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated %c in command", quote)
	}
	if inWord {
		args = append(args, cur.String())
	}
	return args, nil
}

// footer is the key line under the form; a focused multi-select shows its own keys.
func (f *form) footer() string {
	if f.footerFn != nil {
		return f.footerFn()
	}
	if f.ext != nil {
		return f.ext.footer()
	}
	if f.focus < len(f.fields) && f.fields[f.focus].multi {
		return multiFormHints
	}
	return formHints
}
