package tui

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Every colour comes from the tokens in styles.go.
func TestNoHexLiteralsOutsideStyles(t *testing.T) {
	re := regexp.MustCompile(`"#[0-9A-Fa-f]{6}"`)
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if f == "styles.go" || strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if re.Match(b) {
			t.Errorf("%s has a hex colour literal: use a token from styles.go", f)
		}
	}
}

// Every main screen fits 80x24: no line wider than 80, a hairline under the
// top bar and above the footer, and a footer with "all keys".
func TestMainScreensFit80x24(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "alpha-agent", "none")
	for _, k := range []string{"", "R", "a", "S", "c", "T", "H", "Y", "O", "I", "K"} {
		m := start(t, a)
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		if k != "" {
			press(t, m, k)
		}
		lines := strings.Split(stripANSI(m.View()), "\n")
		if len(lines) != 24 {
			t.Errorf("key %q: %d lines, want 24", k, len(lines))
		}
		for i, l := range lines {
			if w := lipgloss.Width(l); w > 80 {
				t.Errorf("key %q line %d is %d wide: %q", k, i, w, l)
			}
		}
		if len(lines) == 24 {
			if !strings.HasPrefix(lines[1], "──") || !strings.HasPrefix(lines[22], "──") {
				t.Errorf("key %q: hairlines missing:\n%s", k, strings.Join(lines, "\n"))
			}
			if !strings.Contains(lines[23], "all keys") {
				t.Errorf("key %q: footer lacks '? all keys': %q", k, lines[23])
			}
		}
	}
}

func TestFooterNeverCutsAHint(t *testing.T) {
	foot := hints("enter", "open", "n", "new", "s", "start", "x", "stop", "?", "help")
	for w := 20; w < 80; w += 3 {
		out := stripANSI(fitFooter(foot, w, true))
		if lipgloss.Width(out) > w {
			t.Fatalf("width %d: %q too wide", w, out)
		}
		if strings.Contains(out, "…") || !strings.HasSuffix(strings.TrimSpace(out), "all keys") {
			t.Fatalf("width %d: %q", w, out)
		}
	}
}

// A cursor move fades the bars over several frames (the preview tool relies
// on it to write about five).
func TestCursorMoveAnimatesSeveralFrames(t *testing.T) {
	a := setup(t)
	m := NewPreview(a, SampleState(time.Now()), 120, 36)
	m.PreviewKey("down")
	n := 0
	for m.PreviewMoving() && n < 50 {
		n++
		m.PreviewAdvance(frameTick)
	}
	if n < 5 || n > 8 {
		t.Fatalf("cursor move took %d frames, want about 7", n)
	}
}

func TestFormFooterAlwaysShowsEsc(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	press(t, m, "n")
	for _, f := range []string{"", "tab"} {
		if f != "" {
			press(t, m, f)
		}
		foot := strings.Split(stripANSI(m.View()), "\n")[23]
		if !strings.Contains(foot, "esc") || !strings.Contains(foot, "cancel") {
			t.Fatalf("footer lacks esc cancel: %q", foot)
		}
	}
}

func TestPermissionsListPresetsBeforeRoles(t *testing.T) {
	a := setup(t)
	mustRole(t, a, "reader", "echo:read")
	m := start(t, a)
	press(t, m, "n")
	ch := m.form.fields[lfRoles].choices
	if len(ch) < 2 || !strings.HasPrefix(ch[0], presetPrefix) || strings.HasPrefix(ch[len(ch)-1], presetPrefix) {
		t.Fatalf("choices = %v", ch)
	}
}

func TestEmptyAgentsFooterOnlyWorkingKeys(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	foot := stripANSI(strings.Split(m.View(), "\n")[23])
	for _, bad := range []string{"start", "stop", "delete", "enroll", "filter"} {
		if strings.Contains(foot, bad) {
			t.Fatalf("footer offers %q with no agents: %q", bad, foot)
		}
	}
	if !strings.Contains(foot, "new") || !strings.Contains(foot, "all keys") {
		t.Fatalf("footer = %q", foot)
	}
}

func TestHelpScrollsAndWrapsWithoutCutting(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	press(t, m, "?")
	v := stripANSI(m.View())
	if strings.Contains(v, "…") || !strings.Contains(v, "↓ more") || !strings.Contains(v, "scroll") {
		t.Fatalf("help should scroll and not cut:\n%s", v)
	}
	if m.helpMax == 0 {
		t.Fatal("helpMax not set")
	}
	press(t, m, "pgdown")
	if m.helpOff == 0 || !strings.Contains(stripANSI(m.View()), "↑ more") {
		t.Fatal("pgdown did not scroll")
	}
	press(t, m, "j") // any other key closes (j and k too, as on main)
	if m.help {
		t.Fatal("help still open")
	}
}

func TestBackdropHasNoSelectionBar(t *testing.T) {
	a := setup(t)
	mustAgent(t, a, "alpha-agent", "none")
	m := start(t, a)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if !strings.Contains(stripANSI(m.View()), "▌") {
		t.Fatal("no bar on the plain screen")
	}
	press(t, m, "d")
	m.modal = testModal()
	if strings.Contains(stripANSI(m.View()), "▌ alpha") {
		t.Fatal("selection bar still drawn behind a card")
	}
}
