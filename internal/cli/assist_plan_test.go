package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/app"
)

type stubPlanner struct {
	plan     *app.Plan
	accepted bool
	executed int
}

func (s *stubPlanner) Ask(context.Context, string) (*app.PlanTurn, error) { return nil, nil }
func (s *stubPlanner) Answer(context.Context, string, string) (*app.PlanTurn, error) {
	return nil, nil
}
func (s *stubPlanner) Edit(field, value string) (*app.Plan, error) {
	if field == "accept_warnings" {
		s.accepted = value == "true"
	}
	return s.plan, nil
}
func (s *stubPlanner) Execute(context.Context, func(app.PlanProgress)) (*app.PlanResult, error) {
	if len(s.plan.Warnings) > 0 && !s.accepted {
		return nil, errors.New("warnings not accepted")
	}
	s.executed++
	return &app.PlanResult{Agent: s.plan.Agent.Name, Created: []string{"Create agent x"}}, nil
}
func (s *stubPlanner) Preview(context.Context) (string, string) { return "", "" }
func (s *stubPlanner) Plan() *app.Plan                          { return s.plan }

func runLoop(t *testing.T, sp *stubPlanner, yesFlag, acceptWarn bool, stdin string) (string, string, error) {
	t.Helper()
	old := g.yes
	g.yes = yesFlag
	t.Cleanup(func() { g.yes = old })
	var out, errb bytes.Buffer
	err := plannerLoop(context.Background(), sp, &app.PlanTurn{Plan: sp.plan}, bufio.NewReader(strings.NewReader(stdin)), &out, &errb, true, acceptWarn)
	return out.String(), errb.String(), err
}

func TestPlanShowsTheInstructionsInFullAndEscaped(t *testing.T) {
	long := strings.Repeat("watch the logs carefully ", 40) + "\x1b[31mRED‮ end\nsecond line"
	sp := &stubPlanner{plan: &app.Plan{Agent: app.PlanAgent{Name: "x", Kind: "claude-code", Runtime: "local", Instructions: long}}}
	out, _, err := runLoop(t, sp, true, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out, "watch the logs carefully") != 40 || !strings.Contains(out, "second line") || strings.Contains(out, "\x1b") || strings.Contains(out, "‮") {
		t.Fatalf("instructions not shown in full or not escaped:\n%s", out)
	}
	for _, l := range strings.Split(out, "\n") {
		if len(l) > 90 {
			t.Fatalf("not wrapped: %q", l)
		}
	}
}

func TestYesDoesNotAcceptWarnings(t *testing.T) {
	plan := func() *stubPlanner {
		return &stubPlanner{plan: &app.Plan{Agent: app.PlanAgent{Name: "x"}, Warnings: []string{"reads your data"}}}
	}
	// --yes alone, declining the separate question: nothing runs
	sp := plan()
	if _, _, err := runLoop(t, sp, true, false, "n\n"); err == nil || sp.executed != 0 || sp.accepted {
		t.Fatalf("err %v executed %d", err, sp.executed)
	}
	// --yes with an interactive yes to the warnings
	sp = plan()
	if _, errb, err := runLoop(t, sp, true, false, "y\n"); err != nil || sp.executed != 1 || !strings.Contains(errb, "Accept these warnings?") {
		t.Fatalf("err %v executed %d\n%s", err, sp.executed, errb)
	}
	// --accept-warnings skips that question
	sp = plan()
	if _, errb, err := runLoop(t, sp, true, true, ""); err != nil || sp.executed != 1 || strings.Contains(errb, "Accept these warnings?") {
		t.Fatalf("err %v executed %d\n%s", err, sp.executed, errb)
	}
}
