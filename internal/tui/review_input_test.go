package tui

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

func revWide(t *testing.T, v string, w int) {
	t.Helper()
	for i, l := range strings.Split(v, "\n") {
		if lipgloss.Width(l) > w {
			t.Fatalf("line %d is %d wide (> %d): %q", i, lipgloss.Width(l), w, l)
		}
	}
}

// Many warnings at 80x24: the accept screen must let the user scroll to all of them.
func TestReviewInputAcceptManyWarningsScrollable(t *testing.T) {
	fp := planFP()
	for i := 0; i < 14; i++ {
		fp.plan.Warnings = append(fp.plan.Warnings, "warning number "+strings.Repeat("x", i)+" can delete things")
	}
	fp.plan.Warnings = append(fp.plan.Warnings, "LASTWARNING pays with your card")
	m := aiSetupWith(t, fp, 80, 24)
	typeText(t, m, "go")
	press(t, m, "enter", "enter", "enter", "ctrl+s")
	m.View()
	press(t, m, "enter") // not read to the end yet: it only scrolls
	if m.aiCard.phase != rvAccept {
		t.Fatal("enter accepted before the last warning was seen")
	}
	v := ""
	for i := 0; i < 6; i++ {
		v = m.View()
		press(t, m, "pgdown")
	}
	v = m.View()
	if !strings.Contains(v, "Accept these warnings") || !strings.Contains(v, "enter") {
		t.Fatalf("question and keys not pinned:\n%s", v)
	}
	if !strings.Contains(v, "LASTWARNING") {
		t.Fatalf("last warning unreachable in accept phase:\n%s", v)
	}
}

// Sentence starting with e/c/space.
func TestReviewInputTypedSentenceStartingWithE(t *testing.T) {
	fp := planFP()
	m := aiSetupWith(t, fp, 120, 36)
	typeText(t, m, "go")
	press(t, m, "enter", "enter", "enter")
	typeText(t, m, "every hour please")
	v := m.View()
	if !strings.Contains(v, "every hour please") {
		t.Fatalf("typed sentence lost its first letter(s):\n%s", v)
	}
}
func TestReviewInputTypedSentenceStartingWithC(t *testing.T) {
	fp := planFP()
	m := aiSetupWith(t, fp, 120, 36)
	typeText(t, m, "go")
	press(t, m, "enter", "enter", "enter")
	typeText(t, m, "change the name")
	if !strings.Contains(m.View(), "change the name") {
		t.Fatalf("typed sentence mangled:\n%s", m.View())
	}
}

// ? inside typed text at the review.
func TestReviewInputQuestionMarkInText(t *testing.T) {
	fp := planFP()
	m := aiSetupWith(t, fp, 120, 36)
	typeText(t, m, "go")
	press(t, m, "enter", "enter", "enter")
	typeText(t, m, "why?")
	if m.help || !strings.Contains(m.View(), "why?") {
		t.Fatalf("help=%v\n%s", m.help, m.View())
	}
}

func TestReviewInputSizes(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {60, 20}, {100, 30}, {99, 30}, {40, 12}} {
		fp := planFP()
		fp.plan.Agent.Name = "名前名前名前名前" + strings.Repeat("é\u0301", 40)
		fp.plan.Agent.Instructions = strings.Repeat("日本語 text ", 40)
		fp.plan.Warnings = []string{strings.Repeat("W", 300)}
		m := aiSetupWith(t, fp, sz[0], sz[1])
		typeText(t, m, "go")
		press(t, m, "enter", "enter", "enter")
		revWide(t, m.View(), sz[0])
		if n := strings.Count(m.View(), "\n") + 1; n > sz[1] {
			t.Errorf("%v: %d lines", sz, n)
		}
		m.Update(tea.WindowSizeMsg{Width: sz[0] - 7, Height: sz[1]})
		revWide(t, m.View(), sz[0]-7)
		press(t, m, "ctrl+s")
		revWide(t, m.View(), sz[0]-7)
	}
}

// Many agents plus long names
func TestReviewInput500Agents(t *testing.T) {
	a := setup(t)
	for i := 0; i < 500; i++ {
		_, _ = a.CreateAgent(app.CreateAgentOpts{Name: strings.Repeat("n", 30) + string(rune('a'+i%26)) + strings.Repeat("é", i%40) + "x" + strconv.Itoa(i), Kind: model.KindCustom, Runtime: model.Runtime{Type: "none"}})
	}
	m := start(t, a)
	for _, sz := range [][2]int{{80, 24}, {60, 20}, {220, 60}} {
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		revWide(t, m.View(), sz[0])
	}
}

var _ = os.Getenv
var _ = filepath.Join

// Every printable key types into the input at the review, as single keys and
// as one pasted message, and no review state changes by itself.
func TestReviewInputEveryLetterTypes(t *testing.T) {
	first := "abcdefghijklmnopqrstuvwxyz0123456789 "
	for _, paste := range []bool{false, true} {
		fp := planFP()
		m := aiSetupWith(t, fp, 120, 36)
		typeText(t, m, "go")
		press(t, m, "enter", "enter", "enter")
		if m.aiCard == nil || m.aiCard.phase != rvReview {
			t.Fatal("no review")
		}
		start := m.aiCard.plan.Agent.Start
		name := m.aiCard.plan.Agent.Name
		for _, r := range first {
			sentence := string(r) + "xx every hour, check c e i j k please"
			if paste {
				m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(sentence)})
			} else if r == ' ' {
				press(t, m, " ")
				typeText(t, m, sentence[1:])
			} else {
				typeText(t, m, sentence)
			}
			got := m.ai().in.Value()
			want := sentence
			if r == ' ' && !paste {
				want = sentence[1:] // a space with nothing typed is the start toggle
				start = !start
			}
			if got != want {
				t.Fatalf("paste=%v %q: input is %q", paste, sentence, got)
			}
			c := m.aiCard
			if c == nil || c.editing || c.showCLI || c.plan.Agent.Name != name || c.plan.Agent.Start != start {
				t.Fatalf("paste=%v %q: the review changed: %+v", paste, sentence, c)
			}
			press(t, m, "esc") // clears the text first
			if m.ai().in.Value() != "" || m.aiCard == nil {
				t.Fatalf("esc with text did not just clear it")
			}
		}
	}
}

// The review's own keys: enter edits, ctrl+l shows the command line.
func TestReviewInputKeys(t *testing.T) {
	m := aiSetupWith(t, planFP(), 120, 36)
	typeText(t, m, "go")
	press(t, m, "enter", "enter", "enter")
	press(t, m, "ctrl+l")
	if !m.aiCard.showCLI {
		t.Fatal("ctrl+l did not show the command line")
	}
	press(t, m, "enter")
	if !m.aiCard.editing {
		t.Fatal("enter on an empty input did not edit")
	}
}

// Digits and letters type into the input of a question and of the empty state
// unless the input is empty and the digit picks.
func TestQuestionAndEmptyStateTyping(t *testing.T) {
	m := aiSetupWith(t, planFP(), 120, 36)
	typeText(t, m, "a1 ?x")
	if m.help || m.ai().in.Value() != "a1 ?x" {
		t.Fatalf("empty state typed %q help=%v", m.ai().in.Value(), m.help)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2 servers please")})
	if m.ai().in.Value() != "a1 ?x2 servers please" {
		t.Fatalf("paste lost: %q", m.ai().in.Value())
	}
}
