package tui

import (
	"fmt"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// manyAgents is a state with n agents, every tenth running.
func manyAgents(n int) *model.State {
	st := SampleState(time.Now())
	st.Agents = nil
	for i := 0; i < n; i++ {
		s := model.StatusStopped
		if i%10 == 0 {
			s = model.StatusRunning
		}
		st.Agents = append(st.Agents, &model.Agent{ID: fmt.Sprintf("ag_%d", i), Name: fmt.Sprintf("agent-%03d", i), Kind: "claude-code", Status: s, Runtime: model.Runtime{Type: "docker"}})
	}
	return st
}

func truecolor(b *testing.B) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	b.Cleanup(func() { lipgloss.SetColorProfile(old) })
}

func benchModel(b *testing.B, w, h, agents int) *Model {
	truecolor(b)
	m := New(nil)
	m.SetAnimations(true)
	m.width, m.height = w, h
	m.st = manyAgents(agents)
	m.anim.clock = time.Minute
	m.anim.enterAt = 0
	m.anim.enterTB = false
	m.track()
	return m
}

// BenchmarkFadeANSI fades one 200x60 frame of styled text.
func BenchmarkFadeANSI(b *testing.B) {
	m := benchModel(b, 200, 60, 200)
	frame := m.View()
	b.SetBytes(int64(len(frame)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = fadeANSI(frame, 0.5, fadeBG())
	}
}

// BenchmarkCursorMove200 is one held-Down step on 200 agents: the key, its
// render, one animation tick and its render.
func BenchmarkCursorMove200(b *testing.B) {
	m := benchModel(b, 120, 36, 200)
	m.View()
	down, up := tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyUp}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		k := down
		if (i/150)%2 == 1 {
			k = up
		}
		m.Update(k)
		_ = m.View()
		m.Update(animMsg{gen: m.anim.gen})
		_ = m.View()
	}
}
