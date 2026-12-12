package tui

import (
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
	case "esc", "ctrl+c":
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

func (md *modal) view(width int) string {
	var b strings.Builder
	b.WriteString(titleStyle.Render(md.title) + "\n\n")
	for _, l := range md.body {
		b.WriteString(l + "\n")
	}
	if len(md.body) > 0 {
		b.WriteString("\n")
	}
	var opts []string
	for i, o := range md.opts {
		s := "[" + o.key + "] " + o.label
		if o.key == "" {
			s = "    " + o.label
		}
		if i == md.cursor {
			s = selStyle.Render("> " + s)
		} else {
			s = dimStyle.Render("  " + s)
		}
		opts = append(opts, s)
	}
	if md.list {
		b.WriteString(strings.Join(opts, "\n"))
	} else {
		b.WriteString(strings.Join(opts, "   "))
	}
	w := width - 4
	if w > 90 {
		w = 90
	}
	if w < 30 {
		w = 30
	}
	return modalStyle.Width(w).Render(b.String())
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
