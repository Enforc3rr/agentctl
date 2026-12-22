package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// The top bar: logo, workspace, the main screens as tabs (the active one a
// pill that slides when you switch), a crumb for deeper screens, serve status
// and the user. Row 2 is a hairline.

var topTabs = []string{"Agents", "Roles", "Audit", "Settings"}

// tabOf is the tab a screen belongs to (the nearest main screen), or -1.
func tabOf(id screen) int {
	switch id {
	case scrAgents, scrDetail, scrLaunch, scrLogs, scrUnused, scrAgentAlerts:
		return 0
	case scrRoles, scrCatalog, scrWho, scrDesign:
		return 1
	case scrAudit:
		return 2
	case scrSettings, scrSetModules, scrSetModule, scrSetConnect, scrSetProviders, scrSetNetwork, scrSetGeneral,
		scrTeam, scrSecrets, scrSync, scrOrphans, scrPlugins, scrDoctor, scrSetAlerts:
		return 3
	}
	return -1
}

// tabRoot is true for the screen a tab itself shows (no crumb needed).
func tabRoot(id screen) bool {
	return id == scrAgents || id == scrRoles || id == scrAudit || id == scrSettings
}

// tabIndex is the active tab of the current screen (the palette keeps the tab
// of the screen it was opened on).
func (m *Model) tabIndex() int {
	if m.setup {
		return -1
	}
	id := m.screen
	if id == scrPalette {
		id = paletteOf(m).prev
	}
	return tabOf(id)
}

// crumb is the muted trail after the tabs on deeper screens.
func (m *Model) crumb() string {
	id := m.screen
	if id == scrPalette || tabRoot(id) {
		return ""
	}
	if id == scrDetail {
		if a := m.detailAgent(); a != nil {
			return a.Name
		}
	}
	return strings.TrimPrefix(strings.TrimPrefix(m.screenTitle(m.cur()), "Settings › "), "Agents › ")
}

// RawTitler is implemented by a screen whose title holds a name that must keep
// its own case ("Agents › vm-monitor › Alerts").
type RawTitler interface{ RawTitle(m *Model) string }

func (m *Model) screenTitle(s Screen) string {
	if r, ok := s.(RawTitler); ok {
		return r.RawTitle(m)
	}
	return capitalize(s.Title(m))
}

func lerpInt(a, b int, t float64) int {
	return a + int(float64(b-a)*t+copySign(0.5, float64(b-a)))
}

func copySign(x, s float64) float64 {
	if s < 0 {
		return -x
	}
	return x
}

// tabStrip draws the tabs. With all=false only the active one is shown.
func (m *Model) tabStrip(all bool) string {
	if m.setup {
		return ""
	}
	act := m.tabIndex()
	if !all {
		if act < 0 {
			return ""
		}
		return pillStyle.Render(topTabs[act])
	}
	pos := make([]int, len(topTabs))
	wid := make([]int, len(topTabs))
	var plain []rune
	owner := []int{}
	for i, t := range topTabs {
		pos[i], wid[i] = len(plain), len(t)+2
		for _, r := range " " + t + " " {
			plain, owner = append(plain, r), append(owner, i)
		}
		if i < len(topTabs)-1 {
			plain, owner = append(plain, ' '), append(owner, -1)
		}
	}
	pl, pw, textTab := -1, 0, act
	if act >= 0 {
		pl, pw = pos[act], wid[act]
		a := &m.anim
		if from := a.tabFrom; m.fx() && from >= 0 && from != act && a.clock-a.tabAt < tabDur {
			p := m.easedP(a.tabAt, tabDur)
			pl, pw = lerpInt(pos[from], pos[act], p), lerpInt(wid[from], wid[act], p)
			// The label inside the pill is the bright one: swap the text
			// colours once the pill's centre passes the midway point.
			fc, ac := float64(pos[from])+float64(wid[from])/2, float64(pos[act])+float64(wid[act])/2
			if cur := float64(pl) + float64(pw)/2; (cur-fc)/(ac-fc) < 0.5 {
				textTab = from
			}
		}
	}
	var out strings.Builder
	for i := 0; i < len(plain); {
		inPill := pl >= 0 && i >= pl && i < pl+pw
		on := owner[i] == textTab && owner[i] >= 0
		j := i
		for j < len(plain) && (pl >= 0 && j >= pl && j < pl+pw) == inPill && (owner[j] == textTab && owner[j] >= 0) == on {
			j++
		}
		st := lipgloss.NewStyle().Foreground(muted)
		if on {
			st = st.Foreground(ink).Bold(true)
		}
		if inPill {
			st = st.Background(surface)
		}
		out.WriteString(st.Render(string(plain[i:j])))
		i = j
	}
	return out.String()
}

// serveBadge is "● serve on" or "○ serve off".
func (m *Model) serveBadge() string {
	if !m.serveKnow || m.app == nil {
		return ""
	}
	switch m.serveSt.Mode {
	case "built-in", "running":
		return okStyle.Render("●") + dimStyle.Render(" serve on")
	}
	return faintStyle.Render("○ serve off")
}

// topBar is row 1. On narrow terminals it drops the user, then the crumb,
// then the inactive tabs; the serve status stays.
func (m *Model) topBar() string {
	logo := strings.Repeat(" ", gutter) + lipgloss.NewStyle().Foreground(accent).Render("◆") + " " + keyStyle.Bold(true).Render("agentctl")
	name, user := "", ""
	if m.app != nil && m.app.WS != nil {
		name, user = m.app.WS.Config.Name, m.app.Actor()
	}
	crumb := "" // the header row of the screen says where you are, once
	badge := m.serveBadge()
	for level := 0; level <= 3; level++ {
		left := logo
		if name != "" && level < 3 {
			left += "   " + dimStyle.Render(name)
		}
		if tabs := m.tabStrip(level < 3); tabs != "" {
			left += "   " + tabs
		}
		if crumb != "" && level < 2 {
			left += "  " + faintStyle.Render("›") + " " + dimStyle.Render(crumb)
		}
		right := badge
		if user != "" && level < 1 {
			if right != "" {
				right += "   "
			}
			right += dimStyle.Render(user)
		}
		if right != "" {
			right += strings.Repeat(" ", gutter)
		}
		space := m.width - lipgloss.Width(left) - lipgloss.Width(right)
		if space >= 2 || level == 3 {
			if space < 1 {
				return trunc(left, max(1, m.width-lipgloss.Width(right)-1)) + " " + right
			}
			return left + strings.Repeat(" ", space) + right
		}
	}
	return ""
}

// titleRow is the screen title with its muted summary.
func (m *Model) titleRow(s Screen) string {
	t := m.screenTitle(s)
	row := strings.Repeat(" ", gutter) + titleStyle.Render(t)
	if sm, ok := s.(Summarizer); ok {
		if x := sm.Summary(m); x != "" {
			row += "   " + dimStyle.Render(x)
		}
	}
	return trunc(row, m.width)
}

// Summarizer is implemented by screens that show a muted summary after the
// title ("3 · 1 running").
type Summarizer interface{ Summary(m *Model) string }

// Headed is implemented by screens that draw their own header (agent detail,
// the wizard, chat): View then adds no title row.
type Headed interface{ Headed() bool }
