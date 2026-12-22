package app

import (
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
)

func intentState() *model.State {
	mk := func(n string) *model.Agent {
		return &model.Agent{ID: "ag_" + n, Name: n, Kind: model.KindClaudeCode, Runtime: model.Runtime{Type: "local"}, Managed: &model.ManagedSpec{Task: "x"}}
	}
	return &model.State{Agents: []*model.Agent{mk("vm-monitor"), mk("vm-monitor-2"), mk("backups"), {ID: "ag_plain", Name: "plain", Kind: "custom", Runtime: model.Runtime{Type: "none"}}}}
}

func TestTakeOverIntent(t *testing.T) {
	st := intentState()
	one := func(text, want string) {
		t.Helper()
		in := ReadTakeOverIntent(st, text)
		if !in.Asked || len(in.Agents) != 1 || in.Agents[0].Name != want {
			t.Errorf("%q: %+v", text, in)
		}
	}
	one("start a new agent that takes over from vm-monitor", "vm-monitor")
	one("Replace vm-monitor with a new agent", "vm-monitor")
	one("vm-monitor crashed, start a new one with its role and transcripts", "vm-monitor")
	one("start a new agent that takes over from vm-monitor-2", "vm-monitor-2")
	// asks which one: no agent named, or several
	in := ReadTakeOverIntent(st, "start a new agent that takes over from the old one")
	if !in.Asked || len(in.Agents) != 0 {
		t.Errorf("no agent named must ask: %+v", in)
	}
	in = ReadTakeOverIntent(st, "a new agent that takes over from vm-monitor or backups")
	if !in.Asked || len(in.Agents) != 2 {
		t.Errorf("two named must ask: %+v", in)
	}
	for _, no := range []string{
		"monitor the VM and restart it if it crashed",
		"create an agent to replace old backups",
		"create an agent that checks vm-monitor every 5 minutes",
		"when vm-monitor crashes, start a new one",
		"replace backups with a new agent if it fails",
		"restart vm-monitor",
		"the new agent should take over the on-call rota from Bob",
		"vm-monitor crashed",
		"start a new agent that watches my VMs",
		"replace plain with a new agent", // not an agent a take-over can start from
	} {
		if in := ReadTakeOverIntent(st, no); in.Asked && len(in.Agents) > 0 || (in.Asked && no != "") {
			t.Errorf("%q must not trigger: %+v", no, in)
		}
	}
}
