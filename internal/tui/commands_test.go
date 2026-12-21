package tui

import (
	"strings"
	"testing"

	_ "github.com/Enforc3rr/agentctl/internal/modules/gcp"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

func TestAgentPageListsCommandSets(t *testing.T) {
	a := setup(t)
	if _, err := a.CreateAgent(app.CreateAgentOpts{Name: "mon", Kind: model.KindClaudeCode, Managed: &model.ManagedSpec{Access: model.AccessRead,
		Commands: []model.CommandRef{{Module: "gcp", Set: "read-vms"}, {Module: "gcp", Set: "start-stop-vms"}}}}); err != nil {
		t.Fatal(err)
	}
	mustAgent(t, a, "plain", "local")
	m := New(a)
	m.width, m.height = 120, 40
	drain(t, m, loadCmd(a))
	open := func(name string) string {
		for i, ag := range m.visibleAgents() {
			if ag.Name == name {
				m.cursor = i
			}
		}
		_, cmd := m.Update(key("enter"))
		drain(t, m, cmd)
		v := m.View()
		_, cmd = m.Update(key("esc"))
		drain(t, m, cmd)
		return v
	}
	v := open("mon")
	for _, want := range []string{"Commands it may run", "gcp:read-vms  Read VM status", "gcloud compute instances list", "gcloud compute operations list", "gcp:start-stop-vms  Start and stop VMs", "! changes things", "gcloud compute instances reset"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q in:\n%s", want, v)
		}
	}
	if strings.Contains(open("plain"), "Commands it may run") {
		t.Fatal("a plain agent shows a commands block")
	}
}
