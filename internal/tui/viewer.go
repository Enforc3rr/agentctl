package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// A viewer is a scrollable block of text loaded in the background (agent
// logs, the unused-permissions report). The screens differ only in id and
// title; m.openViewer sets what to load.

const (
	scrLogs   screen = "logs"
	scrUnused screen = "unused"
)

type viewerState struct {
	title   string
	lines   []string
	offset  int
	loading bool
	err     string
	load    func() ([]string, error)
	tail    bool // start at the end (logs)
}

type viewerLoaded struct {
	id    screen
	state *viewerState
	lines []string
	err   error
}

func viewerOf(m *Model, id screen) *viewerState {
	return stateOf(m, id, func() *viewerState { return &viewerState{} })
}

// openViewer shows a viewer screen and starts loading its text.
func (m *Model) openViewer(id screen, title string, tail bool, load func() ([]string, error)) tea.Cmd {
	vs := viewerOf(m, id)
	*vs = viewerState{title: title, loading: true, load: load, tail: tail}
	m.screen = id
	return vs.start(id, m)
}

func (vs *viewerState) start(id screen, m *Model) tea.Cmd {
	vs.loading = true
	load := vs.load
	return tea.Batch(func() tea.Msg {
		lines, err := load()
		return viewerLoaded{id, vs, lines, err}
	}, m.spin.Tick)
}

type viewerScreen struct {
	id    screen
	title string
}

func (v viewerScreen) ID() screen            { return v.id }
func (v viewerScreen) Title(m *Model) string { return v.title + " · " + viewerOf(m, v.id).title }
func (viewerScreen) Init(*Model) tea.Cmd     { return nil }
func (viewerScreen) Keys() []OpenKey         { return nil }
func (viewerScreen) Help() []HelpRow         { return nil }

func (v viewerScreen) Msg(m *Model, msg tea.Msg) (tea.Cmd, bool) {
	l, ok := msg.(viewerLoaded)
	if !ok || l.id != v.id {
		return nil, false
	}
	vs := viewerOf(m, v.id)
	if l.state != vs { // a newer view replaced the one that asked
		return nil, true
	}
	vs.loading = false
	vs.err, vs.lines = "", l.lines
	if l.err != nil {
		vs.err = l.err.Error()
	}
	if vs.tail {
		vs.offset = max(0, len(vs.lines)-m.bodyHeight())
		vs.tail = false
	}
	return nil, true
}

func (v viewerScreen) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	vs := viewerOf(m, v.id)
	page := max(1, m.bodyHeight()-1)
	last := max(0, len(vs.lines)-1)
	switch k.String() {
	case "esc":
		m.screen = scrAgents
	case "up", "k":
		vs.offset = max(0, vs.offset-1)
	case "down", "j":
		vs.offset = min(last, vs.offset+1)
	case "pgup":
		vs.offset = max(0, vs.offset-page)
	case "pgdown":
		vs.offset = min(last, vs.offset+page)
	case "home", "g":
		vs.offset = 0
	case "end", "G":
		vs.offset = max(0, len(vs.lines)-m.bodyHeight())
	case "r":
		if vs.load != nil {
			vs.tail = v.id == scrLogs
			return m, vs.start(v.id, m)
		}
	}
	return m, nil
}

func (v viewerScreen) View(m *Model) (string, string) {
	vs := viewerOf(m, v.id)
	foot := hints("↑/↓", "scroll", "pgup/pgdn", "page", "g/G", "top/end", "r", "reload", "esc", "back")
	if vs.loading && len(vs.lines) == 0 {
		return m.spin.View() + " loading…", foot
	}
	var b strings.Builder
	if vs.err != "" {
		b.WriteString(errStyle.Render("error: "+vs.err) + "\n")
	}
	if len(vs.lines) == 0 && vs.err == "" {
		b.WriteString(dimStyle.Render("Nothing to show.") + "\n")
	}
	for i := vs.offset; i < len(vs.lines) && i < vs.offset+m.bodyHeight(); i++ {
		b.WriteString(vs.lines[i] + "\n")
	}
	return b.String(), foot
}

func init() {
	register(viewerScreen{scrLogs, "logs"})
	register(viewerScreen{scrUnused, "unused permissions"})
}
