package gcp

import (
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

func TestCommandSetsAreValidAndMatchTheDesign(t *testing.T) {
	sets, ok, err := module.Commands(&GCP{}, nil)
	if err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
	want := map[string]struct {
		def     bool
		warning string
		lines   []string
	}{
		"read-vms":         {true, "", []string{"gcloud compute instances list, describe", "gcloud compute operations list"}},
		"read-serial-logs": {false, "can show secrets", []string{"gcloud compute instances get-serial-port-output"}},
		"start-stop-vms":   {false, "changes things", []string{"gcloud compute instances start, stop, reset"}},
	}
	if len(sets) != len(want) {
		t.Fatalf("%d sets", len(sets))
	}
	for _, s := range sets {
		w, ok := want[s.ID]
		if !ok || s.Default != w.def || s.Warning != w.warning || strings.Join(s.Summary(), "|") != strings.Join(w.lines, "|") {
			t.Errorf("%s: %+v summary %v", s.ID, s, s.Summary())
		}
		for _, c := range s.Commands {
			for _, f := range c.Flags {
				switch f.Name {
				case "--impersonate-service-account", "--account", "--configuration", "--access-token-file", "--flags-file", "--log-http":
					t.Errorf("%s allows %s", s.ID, f.Name)
				}
			}
		}
	}
}

func TestCommandEnvIsTheAgentsOwnRole(t *testing.T) {
	g := &GCP{}
	env := &module.Env{Config: map[string]any{}}
	tg := module.Target{
		Agent: &model.Agent{Name: "vm-monitor"},
		Role:  &model.Role{Name: "vm-read", Module: "gcp", Spec: map[string]any{"project": "prateek-devbox", "roles": []any{"roles/compute.viewer"}}},
	}
	ce, err := module.CommandEnvFor(g, env, tg)
	if err != nil {
		t.Fatal(err)
	}
	if ce.Vars["project"] != "prateek-devbox" || ce.Env["CLOUDSDK_CORE_PROJECT"] != "prateek-devbox" {
		t.Fatalf("%+v", ce)
	}
	if ce.Env["CLOUDSDK_AUTH_ACCESS_TOKEN_FILE"] != module.CredDirPlaceholder+"/gcp-gcloud-token-vm-read" || ce.Files[0] != "gcp-gcloud-token-vm-read" {
		t.Fatalf("the token file is not the role's: %+v", ce)
	}
	if !strings.HasPrefix(ce.Env["CLOUDSDK_CONFIG"], module.ScratchPlaceholder) || ce.Env["CLOUDSDK_CORE_DISABLE_PROMPTS"] != "1" {
		t.Fatalf("%+v", ce)
	}
	// on a GCE host the metadata server is a way back to the host's own
	// identity: gcloud must never ask it
	for _, proj := range []string{"prateek-devbox", "other-project-1"} {
		tg.Role.Spec = map[string]any{"project": proj, "roles": []any{"roles/compute.viewer"}}
		c2, err := g.CommandEnv(env, tg)
		if err != nil || c2.Env["CLOUDSDK_CORE_CHECK_GCE_METADATA"] != "false" {
			t.Fatalf("metadata check not off for %s: %+v %v", proj, c2, err)
		}
	}
	for k := range ce.Env {
		if k == "CLOUDSDK_CORE_ACCOUNT" || k == "GOOGLE_APPLICATION_CREDENTIALS" || k == "CLOUDSDK_AUTH_ACCESS_TOKEN" || k == "CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE" {
			t.Errorf("the environment sets %s", k)
		}
	}
	if !strings.Contains(ce.Hint, "does not grant cloud permissions") || !strings.Contains(ce.Hint, "vm-read") {
		t.Fatalf("%q", ce.Hint)
	}
	// no project, no commands
	tg.Role.Spec = map[string]any{"roles": []any{"roles/compute.viewer"}}
	if _, err := g.CommandEnv(env, tg); err == nil {
		t.Fatal("a role with no project was accepted")
	}
}
