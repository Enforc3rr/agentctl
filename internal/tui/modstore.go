package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// The module store (plan 0049): which modules the AI may use on this machine,
// and which account each one uses. One component, shown in the AI pane
// (ctrl+g, over the conversation, esc returns to it as it was) and in
// Settings › Modules. Everything it says about an account comes from the
// module through app.Accounts.

type modStore struct {
	app    *app.App
	rows   []app.ModuleRow
	accts  map[string][]app.Account
	cur    int  // module row
	inAcct bool // the focus is on the accounts list
	acur   int
	msg    string
	ask    *textinput.Model // a found account that needs one more answer (a project)
	askFor *app.Account
}

func newModStore(a *app.App) *modStore {
	s := &modStore{app: a}
	s.reload()
	return s
}

func (s *modStore) reload() {
	s.rows = s.app.ModuleStore()
	s.accts = map[string][]app.Account{}
	if s.cur >= len(s.rows) {
		s.cur = max(0, len(s.rows)-1)
	}
	if s.cur < len(s.rows) {
		r := s.rows[s.cur]
		if !r.Untrusted && r.HasAccounts {
			s.accts[r.Name], _ = s.app.Accounts(r.Name)
		}
	}
}

func (s *modStore) accounts() []app.Account {
	if s.cur >= len(s.rows) {
		return nil
	}
	return s.accts[s.rows[s.cur].Name]
}

func (s *modStore) footer() string {
	switch {
	case s.ask != nil:
		return hints("enter", "connect it", "esc", "cancel")
	case s.inAcct:
		return hints("↑/↓", "move", "enter", "use this account", "←", "modules", "esc", "back")
	}
	return hints("↑/↓", "move", "space", "on/off", "→", "accounts", "enter", "use this account", "esc", "back")
}

// lines draws the store in at most w cells per line.
func (s *modStore) lines(w int) []string {
	var out []string
	out = append(out, titleStyle.Render("Modules")+"  "+dimStyle.Render("what the AI may use, and with which account"), "")
	out = append(out, "      "+faintStyle.Render(pad("Module", 14)+pad("Account", 28)+"Signed in with"))
	for i, r := range s.rows {
		box := "[ ]"
		if r.On {
			box = "[x]"
		}
		acct, via := "", ""
		switch {
		case r.Untrusted:
			via = "plugin, not trusted yet"
		case r.Selected != "":
			acct = "★ " + app.Printable(r.Selected)
			if r.More > 0 {
				acct += fmt.Sprintf("  +%d more", r.More)
			}
			via = r.SelectedVia
		case r.Found > 0:
			acct, via = fmt.Sprintf("%d found on this machine", r.Found), "turn on to use it"
			if r.On {
				via = "enter on an account to use it"
			}
		case r.HasAccounts:
			acct, via = "none found", "needs an account: Settings › Modules"
		case r.Plugin:
			via = "plugin"
		}
		edge := "  "
		if i == s.cur && !s.inAcct {
			edge = keyStyle.Render("▌") + " "
		}
		label := pad(r.Label, 14)
		acctSt, viaSt := inkStyle, dimStyle
		if r.Untrusted {
			viaSt = warnStyle
		}
		if !r.On {
			acctSt = dimStyle
		}
		line := edge + "  " + box + " " + inkStyle.Render(label) + acctSt.Render(pad(trunc(acct, 27), 28)) + viaSt.Render(trunc(via, max(10, w-52)))
		if i == s.cur && !s.inAcct {
			line = lipgloss.NewStyle().Background(selBg).Render(pad(line, w))
		}
		out = append(out, trunc(line, w))
	}
	if as := s.accounts(); len(as) > 0 && s.cur < len(s.rows) {
		out = append(out, "", keyStyle.Bold(true).Render(s.rows[s.cur].Label+" accounts on this machine"))
		for i, a := range as {
			edge := "  "
			if s.inAcct && i == s.acur {
				edge = keyStyle.Render("▸") + " "
			}
			star := " "
			if a.Selected {
				star = warnStyle.Render("★")
			}
			where := a.Source
			if a.Identity != "" {
				where = strings.TrimSpace(where + " · " + a.Identity)
			}
			if !a.Connected {
				where += " · not connected yet"
			}
			out = append(out, trunc(edge+star+" "+inkStyle.Render(pad(app.Printable(a.Label()), 22))+dimStyle.Render(app.Printable(where)), w))
		}
	}
	if s.ask != nil && s.askFor != nil {
		out = append(out, "", inkStyle.Render(s.askFor.Ask.Prompt)+"  "+s.ask.View())
		if len(s.askFor.Ask.Suggestions) > 0 {
			out = append(out, faintStyle.Render("known here: "+strings.Join(s.askFor.Ask.Suggestions, ", ")))
		}
	}
	if s.msg != "" {
		out = append(out, "")
		out = append(out, wrapPrefixed(warnStyle, "", s.msg, w)...)
	}
	out = append(out, "", faintStyle.Render("A module that is off is never offered to the AI and gets no new roles."),
		faintStyle.Render("Agents that already use it keep working."))
	return out
}

// key handles one key. closed is true when the store should go away.
func (s *modStore) key(m *Model, k tea.KeyMsg) (closed bool, cmd tea.Cmd) {
	ks := k.String()
	if s.ask != nil {
		switch ks {
		case "esc":
			s.ask, s.askFor = nil, nil
		case "enter":
			v := s.ask.Value()
			ac := *s.askFor
			s.ask, s.askFor = nil, nil
			s.use(ac, v)
		default:
			in, c := s.ask.Update(k)
			*s.ask = in
			return false, c
		}
		return false, nil
	}
	s.msg = ""
	switch ks {
	case "esc":
		if s.inAcct {
			s.inAcct = false
			return false, nil
		}
		return true, nil
	case "up", "k":
		if s.inAcct {
			s.acur = max(0, s.acur-1)
		} else if s.cur > 0 {
			s.cur--
			s.acur = 0
			s.reload()
		}
	case "down", "j":
		if s.inAcct {
			s.acur = min(len(s.accounts())-1, s.acur+1)
		} else if s.cur < len(s.rows)-1 {
			s.cur++
			s.acur = 0
			s.reload()
		}
	case "right", "l":
		if len(s.accounts()) > 0 {
			s.inAcct = true
		}
	case "left", "h":
		s.inAcct = false
	case " ":
		if s.inAcct || s.cur >= len(s.rows) {
			return false, nil
		}
		r := s.rows[s.cur]
		if r.Untrusted {
			s.msg = r.Label + " is a plugin from this workspace that you have not trusted yet. Trust it in Settings › Plugins first."
			return false, nil
		}
		if err := s.app.SetModuleEnabled(r.Name, !r.On); err != nil {
			s.msg = err.Error()
		}
		s.reload()
	case "enter":
		if s.cur >= len(s.rows) {
			return false, nil
		}
		r := s.rows[s.cur]
		if r.Untrusted {
			return false, m.open(scrPlugins)
		}
		as := s.accounts()
		if len(as) == 0 {
			return false, nil
		}
		ac := as[min(s.acur, len(as)-1)]
		if !s.inAcct { // enter on a module row: its starred account is already in use
			s.inAcct = true
			return false, nil
		}
		if ac.Ask != nil && !ac.Connected {
			in := textinput.New()
			in.Prompt = "> "
			in.Focus()
			in.SetValue(firstOf(ac.Ask.Suggestions))
			s.ask, s.askFor = &in, &ac
			return false, nil
		}
		s.use(ac, "")
	}
	return false, nil
}

func firstOf(l []string) string {
	if len(l) > 0 {
		return l[0]
	}
	return ""
}

// use makes the account the one the AI uses: connecting a found one runs the
// module's own check, which is what the user asked for by pressing enter.
func (s *modStore) use(ac app.Account, ask string) {
	if err := s.app.UseAccount(ac, ask); err != nil {
		s.msg = clean(err.Error())
		if _, cmd, ok := app.FixOf(err); ok {
			s.msg += " Run " + strings.Join(cmd, " ") + " yourself, then try again."
		}
	} else {
		s.msg = ""
		if ac.Module != "" && !s.rowOn(ac.Module) {
			_ = s.app.SetModuleEnabled(ac.Module, true)
		}
	}
	s.reload()
}

func (s *modStore) rowOn(name string) bool {
	for _, r := range s.rows {
		if r.Name == name {
			return r.On
		}
	}
	return false
}
