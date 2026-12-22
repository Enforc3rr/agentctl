package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

type dummyScreen struct{ inited, keys int }

const scrDummy screen = "dummy"

func (d *dummyScreen) ID() screen          { return scrDummy }
func (d *dummyScreen) Title(*Model) string { return "Dummy crumb" }
func (d *dummyScreen) Init(*Model) tea.Cmd { d.inited++; return nil }
func (d *dummyScreen) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	d.keys++
	if k.String() == "esc" {
		m.screen = scrAgents
	}
	return m, nil
}
func (d *dummyScreen) View(*Model) (string, string) { return "hello from dummy", hints("esc", "back") }
func (d *dummyScreen) Keys() []OpenKey              { return []OpenKey{{Key: "`"}} }
func (d *dummyScreen) Help() []HelpRow {
	return []HelpRow{{"Dummy", "`", "open the dummy"}}
}

func TestRegistryDummyScreenOpensByKey(t *testing.T) {
	d := &dummyScreen{}
	register(d)
	t.Cleanup(func() { delete(screens, scrDummy) })

	m := New(nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(key("`"))
	if m.screen != scrDummy || d.inited != 1 {
		t.Fatalf("screen = %v, inits = %d", m.screen, d.inited)
	}
	v := m.View()
	if !strings.Contains(v, "hello from dummy") || !strings.Contains(v, "Dummy crumb") {
		t.Fatalf("view:\n%s", v)
	}
	m.Update(key("x"))
	if d.keys != 1 {
		t.Fatalf("screen got %d keys", d.keys)
	}
	var secs []string
	for _, r := range helpRows() {
		if r[1] == "" {
			secs = append(secs, r[0])
		}
	}
	// Other screens (settings, ...) add sections of their own, sorted by name.
	if !strings.HasPrefix(strings.Join(secs, ","), "Agents,Roles,Catalogue,Agent,") || !strings.Contains(strings.Join(secs, ","), "Dummy") {
		t.Fatalf("help sections = %v", secs)
	}
	m.Update(key("esc"))
	if m.screen != scrAgents {
		t.Fatalf("esc did not go home: %v", m.screen)
	}
	// The open key works only from the agents screen.
	m.screen = scrAudit
	m.Update(key("`"))
	if m.screen != scrAudit {
		t.Fatalf("D opened the dummy from the audit screen")
	}
}

func TestRegistryDuplicatePanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("registering an id twice must panic")
		}
	}()
	register(ScreenFuncs{Id: scrAgents})
}

func TestRegistryStateOf(t *testing.T) {
	m := New(nil)
	type st struct{ n int }
	a := stateOf(m, "x", func() *st { return &st{} })
	a.n = 3
	if b := stateOf(m, "x", func() *st { return &st{} }); b.n != 3 {
		t.Fatal("state not kept")
	}
}

// The help view must keep the text it had before the registry.
func TestHelpViewUnchanged(t *testing.T) {
	want := []string{
		"Agents", "↑/↓ j/k", "enter", "s / x", "e", "n", "d", "f", "tab or /", "ctrl+←/→", "ctrl+o", "v", "esc / tab", "r", "R", "c", "a",
		"Roles", "n", "enter", "w", "e / d / b",
		"Catalogue", "enter",
		"Agent", "tab ←/→", "c", "t", "b", "u", "s / x / e", "r", "space", "esc",
	}
	var got []string
	for _, r := range helpRows() {
		// Sections that later screens add come after the built-in ones, and
		// they add rows (S, L) to Agents: this test guards the built-in text.
		if r[1] == "" && r[0] != "Agents" && r[0] != "Roles" && r[0] != "Catalogue" && r[0] != "Agent" {
			break
		}
		if r[0] == "S" || r[0] == "L" {
			continue
		}
		got = append(got, r[0])
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("help keys\n got %v\nwant %v", got, want)
	}
}
