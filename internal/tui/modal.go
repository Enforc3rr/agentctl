package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// option is one choice in a modal. run may be nil (cancel).
type option struct {
	key, label string
	run        func() tea.Cmd
}

type modal struct {
	title  string
	body   []string
	opts   []option
	cursor int
	// list shows the options one per line (for pickers with many entries).
	list bool
	// top is the first visible option of a list; page is the window size of
	// the last render (for pgup/pgdown).
	top, page int
	// cancel, if set, runs when the modal is closed with esc (so a background
	// job waiting for the answer is not left hanging).
	cancel func() tea.Cmd
	// danger marks a destructive confirmation: its title is shown in red.
	danger bool
}

// update handles a key; it returns whether the modal closes and the command to run.
func (md *modal) update(k tea.KeyMsg) (bool, tea.Cmd) {
	// Option shortcuts win over navigation keys (e.g. "k" = keep).
	for i, o := range md.opts {
		if k.String() == o.key {
			return true, md.pick(i)
		}
	}
	switch k.String() {
	case "left", "up", "h", "k", "shift+tab":
		if md.cursor > 0 {
			md.cursor--
		}
		return false, nil
	case "right", "down", "l", "j", "tab":
		if md.cursor < len(md.opts)-1 {
			md.cursor++
		}
		return false, nil
	case "pgup", "pgdown":
		if md.list {
			step := md.page
			if step < 1 {
				step = 10
			}
			if k.String() == "pgup" {
				step = -step
			}
			md.cursor = max(0, min(len(md.opts)-1, md.cursor+step))
		}
		return false, nil
	case "home", "end":
		if md.list {
			md.cursor = 0
			if k.String() == "end" {
				md.cursor = max(0, len(md.opts)-1)
			}
		}
		return false, nil
	case "esc", "ctrl+c":
		if md.cancel != nil {
			return true, md.cancel()
		}
		return true, nil
	case "enter":
		return true, md.pick(md.cursor)
	}
	return false, nil
}

func (md *modal) pick(i int) tea.Cmd {
	if i < 0 || i >= len(md.opts) || md.opts[i].run == nil {
		return nil
	}
	return md.opts[i].run()
}

// footer is the hint line shown while the modal is open.
func (md *modal) footer() string {
	if md.list {
		return hints("↑/↓", "choose", "enter", "select", "esc", "cancel")
	}
	return hints("←/→", "choose", "enter", "select", "esc", "cancel")
}

// view renders the modal as a card; height is the room available, used to
// window a list.
func (md *modal) view(width, height int) string {
	title, body := md.content(width, height)
	return renderCard(width, title, md.danger, nil, body)
}

// paneLines is the modal as lines of the assistant pane.
func (md *modal) paneLines(w, h int) []string {
	_, body := md.content(w+6, h)
	head := titleStyle.Render(md.title)
	if md.danger {
		head = errStyle.Bold(true).Render(md.title)
	}
	return append([]string{head, ""}, strings.Split(body, "\n")...)
}

// content is the body of the card: the text and the options.
func (md *modal) content(width, height int) (string, string) {
	var body strings.Builder
	w := max(26, min(cardMaxOuter, width-2)-6)
	if width > cardMaxOuter+6 { // drawn in the assistant pane: the whole measure
		w = min(width-6, measure)
	}
	for _, l := range md.body {
		for _, x := range aiWrap(l, w) { // a sentence wraps at a word, never in the middle of one
			body.WriteString(x + "\n")
		}
	}
	if len(md.body) > 0 {
		body.WriteString("\n")
	}
	var opts []string
	for i, o := range md.opts {
		sel := i == md.cursor
		if md.list {
			// One line per option, so the scroll window counts lines right.
			opts = append(opts, renderBar(w, sel, 1, func(base lipgloss.Style) string {
				if o.key == "" {
					return base.Render(trunc(o.label, w-2))
				}
				return keycap(o.key) + base.Render(" "+trunc(o.label, w-6))
			}))
			continue
		}
		cap := keycap(o.key)
		label := footerStyle.Render(o.label)
		edge := " "
		if sel {
			cap = lipgloss.NewStyle().Foreground(accent).Background(surface).Bold(true).Padding(0, 1).Render(o.key)
			label = titleStyle.Render(o.label)
			edge = lipgloss.NewStyle().Foreground(accent).Render("▌")
		}
		if o.key == "" {
			cap = ""
		}
		opts = append(opts, edge+cap+" "+label)
	}
	if md.list {
		// Chrome: border (2), title and blank (2), body and its blank.
		room := height - 4 - len(md.body)
		if len(md.body) > 0 {
			room--
		}
		md.page = max(1, room-2)
		if len(opts) > 0 && room < 3 {
			// No room for the "more" markers: show only the selected option.
			opts = opts[md.cursor : md.cursor+1]
		} else if len(opts) > 0 && len(opts) > room {
			win := max(1, room-2) // two lines for the "more" markers
			if md.cursor < md.top {
				md.top = md.cursor
			}
			if md.cursor >= md.top+win {
				md.top = md.cursor - win + 1
			}
			md.top = max(0, min(md.top, len(opts)-win))
			var lines []string
			if md.top > 0 {
				lines = append(lines, dimStyle.Render(fmt.Sprintf("  ↑ %d more", md.top)))
			}
			lines = append(lines, opts[md.top:md.top+win]...)
			if rest := len(opts) - md.top - win; rest > 0 {
				lines = append(lines, dimStyle.Render(fmt.Sprintf("  ↓ %d more", rest)))
			}
			opts = lines
		}
		body.WriteString(strings.Join(opts, "\n"))
	} else {
		body.WriteString(strings.Join(opts, "   "))
	}
	return md.title, body.String()
}

// planLines renders a plan the way the CLI does.
func planLines(ch []module.Change) []string {
	if len(ch) == 0 {
		return []string{dimStyle.Render("  (no changes)")}
	}
	var out []string
	for _, c := range ch {
		sym := map[string]string{"create": "+", "attach": "+", "update": "~", "delete": "-", "detach": "-", "keep": "=", "noop": "="}[c.Op]
		if sym == "" {
			sym = "*"
		}
		line := "  " + sym + " " + lipgloss.NewStyle().Width(7).Render(c.Op) + " " + c.Resource
		if c.Detail != "" {
			line += dimStyle.Render("  (" + c.Detail + ")")
		}
		switch sym {
		case "+":
			line = okStyle.Render(line)
		case "-":
			line = errStyle.Render(line)
		case "~":
			line = warnStyle.Render(line)
		}
		out = append(out, line)
	}
	return out
}
