package runtime

import (
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
)

func TestDockerRunArgs(t *testing.T) {
	ag := &model.Agent{ID: "ag_1", Name: "bot", Runtime: model.Runtime{Type: "docker", Image: "alpine:3", Command: []string{"sleep", "9"}, Env: map[string]string{"A": "1"}}}
	env := map[string]string{
		"AGENTCTL_CONTROL_URL": "tls://host.docker.internal:7443",
		"AGENTCTL_CONTROL_CA":  CredDirVar + "/control-ca.pem",
	}
	join := func(a []string) string { return " " + strings.Join(a, " ") + " " }

	args, body, err := dockerRunArgs(Spec{Agent: ag, Env: env, HostGateway: true}, "agentctl-bot-1", "/cred", "/ef", "linux")
	if err != nil {
		t.Fatal(err)
	}
	if j := join(args); !strings.Contains(j, " --add-host host.docker.internal:host-gateway ") || !strings.Contains(j, " -v /cred:/run/agentctl:ro ") ||
		!strings.HasSuffix(j, " --env-file /ef alpine:3 sleep 9 ") {
		t.Fatalf("args = %v", args)
	}
	if !strings.Contains(body, "AGENTCTL_CONTROL_CA=/run/agentctl/control-ca.pem\n") || !strings.Contains(body, "A=1\n") {
		t.Fatalf("env file = %q", body)
	}
	for _, c := range []struct {
		goos string
		gw   bool
	}{{"darwin", true}, {"windows", true}, {"linux", false}} {
		args, _, _ := dockerRunArgs(Spec{Agent: ag, Env: env, HostGateway: c.gw}, "n", "/cred", "/ef", c.goos)
		if strings.Contains(join(args), "--add-host") {
			t.Errorf("%s gateway=%v: unexpected --add-host in %v", c.goos, c.gw, args)
		}
	}
	// no token ever lands in the args
	if strings.Contains(join(args), "TOKEN") {
		t.Fatal("env leaked into args")
	}
	if _, _, err := dockerRunArgs(Spec{Agent: ag, Env: map[string]string{"K": "a\nb"}}, "n", "/c", "/e", "linux"); err == nil {
		t.Fatal("newline value accepted")
	}
}
