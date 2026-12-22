package runtime

import (
	"os"
	"path/filepath"
	goruntime "runtime"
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
		!strings.HasSuffix(j, " --env-file /ef -- alpine:3 sleep 9 ") {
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

func TestDockerRunArgsManaged(t *testing.T) {
	ag := &model.Agent{ID: "ag_9", Name: "m", Runtime: model.Runtime{Type: "docker", Image: "alpine:3", Workdir: "/work", Command: []string{ContainerBinary, "agent-run", "ag_9"}}}
	s := Spec{Agent: ag, AgentDir: "/h/.agentctl/agents/ag_9", Env: map[string]string{"AGENTCTL_LLM_KEY_FILE": CredDirVar + "/llm-key"},
		Managed: &ManagedMounts{Binary: "/usr/bin/agentctl", Workdir: "/home/me/code", User: "1000:1000", Secret: "/h/.agentctl/secrets/ag_9", ReadOnly: true, Rules: "/h/.agentctl/agents/ag_9/commands.json"}}
	args, body, err := dockerRunArgs(s, "n", "/h/.agentctl/agents/ag_9/credentials", "/ef", "linux")
	if err != nil {
		t.Fatal(err)
	}
	j := " " + strings.Join(args, " ") + " "
	for _, w := range []string{
		" --user 1000:1000 ", " --security-opt no-new-privileges ",
		" -v /h/.agentctl/agents/ag_9:/agentctl/agents/ag_9:rw ",
		" -v /h/.agentctl/agents/ag_9/credentials:/agentctl/agents/ag_9/credentials:ro ",
		" -v /h/.agentctl/agents/ag_9/credentials:/run/agentctl:ro ",
		" -v /usr/bin/agentctl:/opt/agentctl/agentctl:ro ",
		// the command rules: read-only on top of the read-write agent folder
		" -v /h/.agentctl/agents/ag_9/commands.json:/agentctl/agents/ag_9/commands.json:ro ",
		" -v /home/me/code:/work:rw ", " -w /work ",
		" -v /h/.agentctl/secrets/ag_9:/run/agentctl-secret:rw ", " --restart no ", " --cap-drop ALL ", " --pids-limit 512 ", " --read-only --tmpfs /tmp ",
	} {
		if !strings.Contains(j, w) {
			t.Errorf("args lack %q: %v", w, args)
		}
	}
	if !strings.HasSuffix(j, " -- alpine:3 /opt/agentctl/agentctl agent-run ag_9 ") || !strings.Contains(body, "AGENTCTL_LLM_KEY_FILE=/run/agentctl/llm-key\n") {
		t.Errorf("args %v body %q", args, body)
	}
	if strings.Index(j, "ag_9:/agentctl/agents/ag_9:rw") > strings.Index(j, "commands.json:/agentctl/agents/ag_9/commands.json:ro") {
		t.Error("the read-only rules mount comes before the read-write folder it sits in")
	}
	// without Managed nothing of this appears
	s.Managed = nil
	args, _, _ = dockerRunArgs(s, "n", "/c", "/ef", "linux")
	if strings.Contains(strings.Join(args, " "), "no-new-privileges") || strings.Contains(strings.Join(args, " "), "--user") {
		t.Errorf("plain docker agent got managed flags: %v", args)
	}
	if strings.Contains(j, "unless-stopped") {
		t.Error("a managed container must not restart: the key is readable once")
	}
	// an image that looks like an option is refused
	ag.Runtime.Image = "--privileged"
	if _, _, err := dockerRunArgs(s, "n", "/c", "/ef", "linux"); err == nil {
		t.Error("option-like image accepted")
	}
	ag.Runtime.Image = "alpine:3"
	// a colon in a host path cannot be mounted with -v
	s.Managed = &ManagedMounts{Binary: "/a:b/agentctl"}
	if _, _, err := dockerRunArgs(s, "n", "/c", "/ef", "linux"); err == nil {
		t.Error("colon in mount source accepted")
	}
}

func TestDockerStopIsGracefulThenRemoves(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("needs a shell script as the docker CLI")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	bin := filepath.Join(dir, "docker")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$@\" >> '"+log+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := (Docker{Bin: bin}).Stop(&model.Agent{Runtime: model.Runtime{Handle: "abc"}}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(log)
	if string(got) != "stop -t 10 abc\nrm -f abc\n" {
		t.Fatalf("docker calls:\n%s", got)
	}
}

func TestDockerStopFailureStillRemoves(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("needs a shell script as the docker CLI")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	bin := filepath.Join(dir, "docker")
	script := "#!/bin/sh\necho \"$@\" >> '" + log + "'\n[ \"$1\" = stop ] && { echo 'daemon timeout' >&2; exit 1; }\n[ \"$1\" = rm ] && { echo 'cannot remove' >&2; exit 1; }\nexit 0\n"
	os.WriteFile(bin, []byte(script), 0o755)
	err := (Docker{Bin: bin}).Stop(&model.Agent{Runtime: model.Runtime{Handle: "abc"}})
	got, _ := os.ReadFile(log)
	if string(got) != "stop -t 10 abc\nrm -f abc\n" {
		t.Fatalf("rm must run after a failed stop:\n%s", got)
	}
	if err == nil || !strings.Contains(err.Error(), "daemon timeout") || !strings.Contains(err.Error(), "cannot remove") {
		t.Fatalf("both errors expected: %v", err)
	}
}

func TestDockerReadableMountsAreReadOnlyTranscriptFolders(t *testing.T) {
	ag := &model.Agent{ID: "ag_1", Name: "bot", Runtime: model.Runtime{Type: "docker", Image: "alpine:3"}}
	m := &ManagedMounts{Binary: "/bin/agentctl", Readable: []ReadableMount{{Host: "/ws/agents/ag_old/transcripts", Name: "old"}}}
	args, _, err := dockerRunArgs(Spec{Agent: ag, AgentDir: "/ws/agents/ag_1", Managed: m}, "n", "/cred", "/ef", "linux")
	if err != nil {
		t.Fatal(err)
	}
	j := " " + strings.Join(args, " ") + " "
	if !strings.Contains(j, " -v /ws/agents/ag_old/transcripts:/agentctl/readable/old:ro ") || strings.Contains(j, "/ws/agents/ag_old:") {
		t.Fatalf("only the transcripts folder, read-only: %v", args)
	}
}
