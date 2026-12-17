package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

type tuiScripted struct {
	mu      sync.Mutex
	answers []string
	err     error
	sent    []string
}

func (s *tuiScripted) Name() string { return "scripted" }
func (s *tuiScripted) Ask(_ context.Context, system, prompt string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, system+prompt)
	if s.err != nil {
		return "", s.err
	}
	if len(s.answers) == 0 {
		return `{"message":"all done","steps":[],"done":true}`, nil
	}
	a := s.answers[0]
	s.answers = s.answers[1:]
	return a, nil
}

const tuiKey = "sk-ant-api03-TUISECRETTUISECRET"

func assistSetup(t *testing.T, b *tuiScripted) (*Model, *[][]string) {
	t.Helper()
	a := setup(t)
	if err := a.WS.Update(func(st *model.State) error {
		st.Secrets[model.ProviderSecret("anthropic")] = tuiKey
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var ran [][]string
	oldR, oldB, oldD, oldP := app.AssistRunner, assistBackendFn, app.AssistDoctor, newPlannerFn
	app.AssistRunner = func(_ context.Context, argv []string) (string, error) {
		ran = append(ran, argv)
		return "ok " + strings.Join(argv, " "), nil
	}
	app.AssistDoctor = nil
	assistBackendFn = func(*model.State, app.AssistBackendOpts) (app.AssistBackend, error) { return b, nil }
	// a planner that hands every request to the general assistant
	newPlannerFn = func(m *Model, be app.AssistBackend) (app.Planner, error) {
		return &fakePlanner{
			preview: func() (string, string) {
				s, _ := m.app.NewAssistSession(be, "preview")
				return s.Preview(context.Background())
			},
			ask: func(ctx context.Context, text string) (*app.PlanTurn, error) {
				s, err := m.app.NewAssistSession(be, text)
				if err != nil {
					return nil, err
				}
				turn, err := s.Next(ctx)
				if err != nil {
					return nil, err
				}
				return &app.PlanTurn{Delegate: turn, Session: s}, nil
			},
		}, nil
	}
	t.Cleanup(func() { app.AssistRunner, assistBackendFn, app.AssistDoctor, newPlannerFn = oldR, oldB, oldD, oldP })
	m := start(t, a)
	press(t, m, "A")
	if !m.aiFocused() {
		t.Fatal("A did not focus the AI panel")
	}
	return m, &ran
}

func TestAssistTUIHappyPath(t *testing.T) {
	b := &tuiScripted{answers: []string{`{"message":"Plan","steps":[
	  {"argv":["agent","create","bot","--runtime","none"],"why":"make it"},
	  {"argv":["secret","set","x"],"why":"refused"},
	  {"argv":["agent","delete","bot"],"why":"cleanup"}]}`}}
	m, ran := assistSetup(t, b)
	typeText(t, m, "set up a bot")
	press(t, m, "enter")
	wantIn(t, m.View(), "Ready to send to scripted", "tab shows exactly what is sent")
	if len(b.sent) != 0 {
		t.Fatal("sent before the user said so")
	}
	press(t, m, "tab")
	wantIn(t, m.View(), "--- message ---", "Workspace")
	for _, want := range []string{"provider anthropic: set", "Command reference", "set up a bot"} {
		found := false
		for i := 0; i < 200 && !found; i++ {
			m.ai().pscroll = i
			found = strings.Contains(m.View(), want)
			if strings.Contains(m.View(), tuiKey) {
				t.Fatal("the key is on screen")
			}
		}
		if !found {
			t.Fatalf("expanded view never shows %q", want)
		}
	}
	m.ai().pscroll = 0
	press(t, m, "enter")
	if len(b.sent) != 1 || len(*ran) != 0 {
		t.Fatalf("sent %d ran %d", len(b.sent), len(*ran))
	}
	wantIn(t, m.View(), "Step 1 of 3", "agentctl agent create bot --runtime none", "make it")
	press(t, m, "y")
	if len(*ran) != 1 {
		t.Fatalf("ran %v", *ran)
	}
	// step 2 was refused and skipped; step 3 is risky and asks twice
	v := m.View()
	wantIn(t, v, "refused secret set x", "agent delete bot", "asks twice")
	press(t, m, "y")
	wantIn(t, m.View(), "Really run this?")
	if len(*ran) != 1 {
		t.Fatal("risky step ran before the second confirmation")
	}
	press(t, m, "n")
	if len(*ran) != 1 {
		t.Fatal("cancelled step ran")
	}
	press(t, m, "y", "r")
	if got := strings.Join((*ran)[1], " "); got != "agent delete bot --yes" {
		t.Fatalf("ran %v", *ran)
	}
	wantIn(t, m.View(), "Finished.", "2/20 steps approved")
	for i, s := range b.sent {
		if strings.Contains(s, tuiKey) {
			t.Errorf("request %d contains the key", i)
		}
	}
	if len(b.sent) != 2 || !strings.Contains(b.sent[1], "RAN agentctl agent create bot") {
		t.Fatalf("results not fed back: %d", len(b.sent))
	}
}

func TestAssistTUISkipStopEdit(t *testing.T) {
	b := &tuiScripted{answers: []string{`{"steps":[
	  {"argv":["role","list"],"why":"a"},{"argv":["agent","list"],"why":"b"},{"argv":["doctor"],"why":"c"}]}`}}
	m, ran := assistSetup(t, b)
	typeText(t, m, "x")
	press(t, m, "enter", "enter")
	press(t, m, "n") // skip role list
	press(t, m, "e")
	// replace the text with a refused command, then a valid one
	m.assist().edit.SetValue("secret set x")
	press(t, m, "enter")
	wantIn(t, m.View(), "not an allowed command")
	m.assist().edit.SetValue("agent show ghost")
	press(t, m, "enter", "y")
	if len(*ran) != 1 || strings.Join((*ran)[0], " ") != "agent show ghost" {
		t.Fatalf("ran %v", *ran)
	}
	press(t, m, "s") // stop at "doctor"
	if len(*ran) != 1 {
		t.Fatal("ran after stop")
	}
	wantIn(t, m.View(), "Finished.", "stopped")
	if m.ai().dg != nil {
		t.Fatal("the session is still open")
	}
}

func TestAssistTUIErrors(t *testing.T) {
	b := &tuiScripted{err: errors.New("claude failed: boom")}
	m, ran := assistSetup(t, b)
	typeText(t, m, "x")
	press(t, m, "enter", "enter")
	wantIn(t, m.View(), "claude failed: boom")
	if len(*ran) != 0 {
		t.Fatal("ran")
	}
}

func TestAssistTUISecretStaysMasked(t *testing.T) {
	b := &tuiScripted{answers: []string{`{"steps":[{"needs_secret":{"kind":"provider","name":"openai"},"why":"for the bot"}]}`}}
	m, _ := assistSetup(t, b)
	typeText(t, m, "x")
	press(t, m, "enter", "enter")
	wantIn(t, m.View(), "API key for openai", "The assistant asks: for the bot")
	typeText(t, m, "sk-typed-by-user-ZZZ9")
	v := m.View()
	if strings.Contains(v, "typed-by-user") {
		t.Fatalf("secret echoed:\n%s", v)
	}
	press(t, m, "enter")
	st, _ := m.app.Load()
	if st.Secrets[model.ProviderSecret("openai")] != "sk-typed-by-user-ZZZ9" {
		t.Fatal("not stored")
	}
	if strings.Contains(m.View(), "typed-by-user") {
		t.Fatal("shown after saving")
	}
	if len(b.sent) != 2 || strings.Contains(b.sent[1], "typed-by-user") || !strings.Contains(b.sent[1], "is now set") {
		t.Fatalf("second request: %v", b.sent)
	}
}

// Review regressions.
func TestAssistTUIEnterDoesNotApprove(t *testing.T) {
	b := &tuiScripted{answers: []string{`{"steps":[{"argv":["role","list"],"why":"a"}]}`}}
	m, ran := assistSetup(t, b)
	typeText(t, m, "x")
	press(t, m, "enter", "enter") // review, send
	press(t, m, "enter", "enter", "enter")
	if len(*ran) != 0 {
		t.Fatalf("enter approved a step: %v", *ran)
	}
	press(t, m, "y")
	if len(*ran) != 1 {
		t.Fatal("y did not approve")
	}
}

func TestAssistTUIShowsTheWholeCommand(t *testing.T) {
	long := strings.Repeat("a", 90)
	b := &tuiScripted{answers: []string{`{"steps":[{"argv":["role","create","r","-m","aws","--set","description=` + long + `","--no-check"],"why":"x"}]}`}}
	m, _ := assistSetup(t, b)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 40})
	typeText(t, m, "x")
	press(t, m, "enter", "enter")
	v := m.View()
	if strings.Contains(v, "…") {
		t.Errorf("the command is truncated:\n%s", v)
	}
	flat := strings.Join(strings.Fields(v), "")
	if !strings.Contains(flat, long) || !strings.Contains(flat, "--no-check") {
		t.Errorf("the trailing flag is hidden:\n%s", v)
	}
}

func TestAssistTUIRiskyModalIsSpecificAndNotQuickApproved(t *testing.T) {
	b := &tuiScripted{answers: []string{`{"steps":[{"argv":["agent","delete","ghost"],"why":"x"}]}`}}
	m, ran := assistSetup(t, b)
	typeText(t, m, "x")
	press(t, m, "enter", "enter", "y")
	wantIn(t, m.View(), "Really run this?", `DELETES agent "ghost"`)
	press(t, m, "y", "enter") // type-ahead: neither y nor enter runs it
	if len(*ran) != 0 {
		t.Fatalf("the second confirmation was skipped by type-ahead: %v", *ran)
	}
}

func TestAssistTUIReplacingASecretNeedsItsOwnConfirmation(t *testing.T) {
	b := &tuiScripted{answers: []string{`{"steps":[{"needs_secret":{"kind":"provider","name":"anthropic"},"why":"for the bot"}]}`}}
	m, _ := assistSetup(t, b)
	typeText(t, m, "x")
	press(t, m, "enter", "enter")
	wantIn(t, m.View(), "Replace a stored secret?", "ALREADY SET", "REPLACE")
	press(t, m, "n")
	st, _ := m.app.Load()
	if st.Secrets[model.ProviderSecret("anthropic")] != tuiKey {
		t.Fatal("changed without consent")
	}
	if len(b.sent) != 2 || !strings.Contains(b.sent[1], "USER KEPT") {
		t.Fatalf("the model was not told: %d", len(b.sent))
	}
}

func TestAssistInPalette(t *testing.T) {
	a := setup(t)
	m := start(t, a)
	press(t, m, ":")
	typeText(t, m, "assist")
	wantIn(t, m.View(), "Assistant: ask AI to help set up", "A")
	press(t, m, "enter")
	if !m.aiFocused() {
		t.Fatal("the palette did not focus the AI panel")
	}
}
