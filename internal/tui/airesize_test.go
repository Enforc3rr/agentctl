package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
)

func panelW(m *Model) int { return m.aiLayout().panelW }

func TestAIPanelWidths(t *testing.T) {
	for _, c := range []struct{ w, pct, want int }{
		{120, 50, 60}, {160, 50, 80}, {220, 50, 110},
		{120, 30, 44}, {160, 30, 48}, {220, 30, 66},
		{120, 80, 80}, {160, 80, 120}, {220, 80, 176},
	} {
		m := aiSetupWith(t, planFP(), c.w, 40)
		m.ai().pct = c.pct
		if got := panelW(m); got != c.want {
			t.Errorf("width %d at %d%%: panel %d, want %d", c.w, c.pct, got, c.want)
		}
		if l := m.aiLayout(); l.listW < 40 || l.panelW < 44 {
			t.Errorf("width %d at %d%%: list %d panel %d", c.w, c.pct, l.listW, l.panelW)
		}
	}
	m := aiSetupWith(t, planFP(), 110, 40)
	m.ai().pct = 80
	if l := m.aiLayout(); l.listW != 40 || l.panelW != 70 {
		t.Errorf("110 at 80%%: %+v", l)
	}
}

func TestAIPanelResizeKeys(t *testing.T) {
	m := aiSetupWith(t, planFP(), 160, 40)
	if m.aiPct() != 50 {
		t.Fatalf("default %d", m.aiPct())
	}
	typeText(t, m, "hello") // while typing
	press(t, m, "ctrl+right")
	if m.aiPct() != 60 || m.ai().in.Value() != "hello" {
		t.Fatalf("pct %d value %q", m.aiPct(), m.ai().in.Value())
	}
	press(t, m, "ctrl+right", "ctrl+right", "ctrl+right", "ctrl+right")
	if m.aiPct() != 80 {
		t.Fatalf("not clamped to 80: %d", m.aiPct())
	}
	press(t, m, "ctrl+left", "ctrl+left", "ctrl+left", "ctrl+left", "ctrl+left", "ctrl+left")
	if m.aiPct() != 30 {
		t.Fatalf("not clamped to 30: %d", m.aiPct())
	}
	wantIn(t, m.View(), "30% · ctrl+←/→")
	// from the list too
	press(t, m, "esc")
	press(t, m, "ctrl+right")
	if m.aiPct() != 40 {
		t.Fatalf("list focus: %d", m.aiPct())
	}
}

func TestAIPanelFullWidth(t *testing.T) {
	m := aiSetupWith(t, planFP(), 160, 40)
	press(t, m, "ctrl+o")
	if l := m.aiLayout(); l.mode != aiFull || l.panelW != 160 {
		t.Fatalf("layout %+v", l)
	}
	wantIn(t, m.View(), "full width · ctrl+o back to split")
	press(t, m, "ctrl+o")
	if m.aiLayout().mode != aiSide {
		t.Fatal("did not go back to split")
	}
	// stacked layout: no resize
	s := aiSetupWith(t, planFP(), 100, 40)
	press(t, s, "ctrl+right", "ctrl+o")
	if s.aiLayout().mode != aiStack || s.ai().pct != 0 || s.ai().full {
		t.Fatal("stacked layout changed")
	}
}

func TestAIPanelPersists(t *testing.T) {
	m := aiSetupWith(t, planFP(), 160, 40)
	press(t, m, "ctrl+right", "ctrl+right")
	b, err := os.ReadFile(filepath.Join(os.Getenv("AGENTCTL_CACHE_DIR"), "tui.json"))
	if err != nil || !strings.Contains(string(b), `"ai_panel_pct":70`) {
		t.Fatalf("file %q %v", b, err)
	}
	m2 := aiSetupWith2(t, 160)
	if m2.aiPct() != 70 {
		t.Fatalf("new model got %d", m2.aiPct())
	}
	os.WriteFile(filepath.Join(os.Getenv("AGENTCTL_CACHE_DIR"), "tui.json"), []byte(`{"ai_panel_pct":5}`), 0o600)
	if m3 := aiSetupWith2(t, 160); m3.aiPct() != 50 {
		t.Fatalf("bad value gave %d", m3.aiPct())
	}
}

// aiSetupWith2 makes another model on the same cache folder.
func aiSetupWith2(t *testing.T, w int) *Model {
	t.Helper()
	dir := os.Getenv("AGENTCTL_CACHE_DIR")
	m := aiSetupWith(t, planFP(), w, 40)
	t.Setenv("AGENTCTL_CACHE_DIR", dir)
	m.ai().pct = 0
	return m
}

func outText() string {
	var b []string
	b = append(b, "Config (agentctl.yaml → modules.gcp):")
	for i := 0; i < 11; i++ {
		b = append(b, fmt.Sprintf("  key_%02d                string    a very long description that goes on and on and on for quite a while e.g. something-%d", i, i))
	}
	b = append(b, "  long "+strings.Repeat("0123456789", 30))
	return strings.Join(b, "\n")
}

func TestAIFoldedOutputAndViewer(t *testing.T) {
	m := aiSetupWith(t, planFP(), 160, 40)
	p := m.ai()
	p.setOut("agentctl module info gcp", outText())
	p.phase, p.dg = aiDelegate, &assistState{phase: apSteps, idx: 0, turn: &app.AssistTurn{Proposals: []app.AssistProposal{{Step: app.AssistStep{Argv: []string{"module", "info", "gcp"}}, Why: "check"}}}}
	m.aiLog("out", p.outText)
	press(t, m, "ctrl+left", "ctrl+left", "ctrl+left", "ctrl+left") // 30%: narrow
	v := m.View()
	wantIn(t, v, "key_00", "…", "+5 lines · v view all")
	if strings.Contains(v, "key_08") {
		t.Fatal("more than 8 lines shown")
	}
	for _, l := range strings.Split(v, "\n") {
		if strings.Contains(l, "key_01") && strings.Contains(l, "description") && !strings.Contains(l, "…") {
			t.Fatalf("line not cut: %q", l)
		}
	}
	press(t, m, "v")
	if !p.viewing {
		t.Fatal("v did not open the viewer")
	}
	wantIn(t, m.View(), "Output of", "key_10", "e.g. something-10", "scroll sideways")
	press(t, m, "down", "down")
	if p.vy != 2 {
		t.Fatalf("vy %d", p.vy)
	}
	press(t, m, "right")
	if p.vx != 8 {
		t.Fatalf("vx %d", p.vx)
	}
	if strings.Contains(m.View(), "Config (agentctl") {
		t.Fatal("did not scroll down")
	}
	press(t, m, "esc")
	if p.viewing || !p.focused {
		t.Fatal("esc did not return to the panel")
	}
}

func TestAITypingNeverFiresV(t *testing.T) {
	m := aiSetupWith(t, planFP(), 160, 40)
	p := m.ai()
	p.setOut("x", "a\nb")
	typeText(t, m, "view")
	if p.viewing || p.in.Value() != "view" {
		t.Fatalf("viewing %v value %q", p.viewing, p.in.Value())
	}
	typeText(t, m, "q jnsy")
	if p.viewing || !p.focused || !strings.HasSuffix(p.in.Value(), "q jnsy") {
		t.Fatal("letters leaked")
	}
	var _ tea.Msg
}

// viewerModel opens the output view at the given width.
func viewerModel(t *testing.T, w int) *Model {
	t.Helper()
	m := aiSetupWith(t, planFP(), w, 40)
	p := m.ai()
	p.setOut("agentctl module info gcp", outText())
	p.phase, p.dg = aiDelegate, &assistState{phase: apSteps, idx: 0, turn: &app.AssistTurn{Proposals: []app.AssistProposal{{Step: app.AssistStep{Argv: []string{"module", "info", "gcp"}}, Why: "check"}}}}
	press(t, m, "v")
	if !p.viewing {
		t.Fatal("viewer did not open")
	}
	return m
}

func TestAIViewerIgnoresResizeKeys(t *testing.T) {
	m := viewerModel(t, 160)
	p := m.ai()
	press(t, m, "ctrl+right", "ctrl+left", "ctrl+left", "ctrl+o")
	if m.aiPct() != 50 || p.full || !p.viewing {
		t.Fatalf("pct %d full %v viewing %v", m.aiPct(), p.full, p.viewing)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("AGENTCTL_CACHE_DIR"), "tui.json")); err == nil {
		t.Fatal("tui.json written behind the viewer")
	}
}

func TestAIViewerSidewaysClamp(t *testing.T) {
	m := viewerModel(t, 160)
	p := m.ai()
	for i := 0; i < 60; i++ {
		press(t, m, "right")
	}
	want := p.outWidth - (160 - 2*gutter)
	if p.vx != want {
		t.Fatalf("vx %d, want %d", p.vx, want)
	}
	if !strings.Contains(m.View(), "6789") {
		t.Fatal("the end of the longest line is not visible")
	}
	press(t, m, "left")
	if p.vx != want-8 {
		t.Fatalf("vx after left %d", p.vx)
	}
}

func TestAIFooters(t *testing.T) {
	m := aiSetupWith(t, planFP(), 160, 40)
	if f := m.aiFooter(); !strings.Contains(f, "full width") {
		t.Fatalf("split footer %q", f)
	}
	press(t, m, "ctrl+o")
	f := m.aiFooter()
	if !strings.Contains(f, "back to split") || strings.Contains(f, "full width") {
		t.Fatalf("full footer %q", f)
	}
	press(t, m, "ctrl+o")
	p := m.ai()
	p.phase, p.dg = aiDelegate, &assistState{phase: apSteps, idx: 0, turn: &app.AssistTurn{Proposals: []app.AssistProposal{{Why: "x"}}}}
	if strings.Contains(m.aiFooter(), "view output") {
		t.Fatal("v hint without output")
	}
	p.setOut("x", "a\nb")
	if !strings.Contains(m.aiFooter(), "view output") {
		t.Fatal("v hint missing with output")
	}
}

func TestAIViewerSurvivesShrink(t *testing.T) {
	m := viewerModel(t, 160)
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 40})
	wantIn(t, m.View(), "Output of")
	press(t, m, "ctrl+o", "ctrl+right")
	if !m.ai().viewing {
		t.Fatal("viewer closed by size keys")
	}
	press(t, m, "esc")
	if m.ai().viewing {
		t.Fatal("esc did not close the viewer")
	}
	if strings.Contains(m.View(), "Output of") {
		t.Fatal("viewer still drawn")
	}
}

func TestSaveAIPanelPctOnlyOnChange(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AGENTCTL_CACHE_DIR", dir)
	app.SaveAIPanelPct(60)
	f := filepath.Join(dir, "tui.json")
	st1, err := os.Stat(f)
	if err != nil || st1.Mode().Perm() != 0o600 && os.PathSeparator == '/' {
		t.Fatalf("%v %v", st1, err)
	}
	os.Chtimes(f, st1.ModTime().Add(-3600e9), st1.ModTime().Add(-3600e9))
	old, _ := os.Stat(f)
	app.SaveAIPanelPct(60)
	if now, _ := os.Stat(f); !now.ModTime().Equal(old.ModTime()) {
		t.Fatal("rewrote an unchanged value")
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(m) != 0 {
		t.Fatalf("temp files left: %v", m)
	}
}
