package app

import (
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
)

func TestLaunchAgentsAndDefaults(t *testing.T) {
	l := LaunchAgents()
	if len(l) != 5 {
		t.Fatalf("%d agents", len(l))
	}
	for _, x := range l {
		if x.API() != (x.Kind == model.KindBYOK) || (x.API() && DefaultModel(x.Provider) == "") {
			t.Fatalf("%+v", x)
		}
	}
	if DefaultModel("") != "" {
		t.Fatal("model for no provider")
	}
}

func TestSuggestAgentName(t *testing.T) {
	st := &model.State{Agents: []*model.Agent{{Name: "codex-1"}, {Name: "codex-2"}}}
	if got := SuggestAgentName(st, "codex"); got != "codex-3" {
		t.Fatal(got)
	}
	if got := SuggestAgentName(st, "claude-code"); got != "claude-code-1" {
		t.Fatal(got)
	}
	if got := SuggestAgentName(nil, "x"); got != "x-1" {
		t.Fatal(got)
	}
}
