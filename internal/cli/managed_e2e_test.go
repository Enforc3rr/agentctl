package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestManagedEndToEnd runs the real binary: serve, launch with a fake claude
// on PATH, chat through the real agent-run supervisor, then agent stop must
// leave neither the supervisor, claude nor claude's own child running.
func TestManagedEndToEnd(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("unix only")
	}
	root, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	bin := filepath.Join(root, "agentctl")
	build := exec.Command("go", "build", "-o", bin, "github.com/Enforc3rr/agentctl/cmd/agentctl")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	fakeBin := filepath.Join(root, "bin")
	_ = os.MkdirAll(fakeBin, 0o755)
	pids := filepath.Join(root, "pids")
	script := `#!/bin/sh
in=$(cat)
echo "$*" > "` + root + `/claude.args"
case "$in" in
  hang*) echo $$ > "` + pids + `.claude"; sleep 300 & echo $! > "` + pids + `.grand"; wait;;
esac
printf '{"type":"result","is_error":false,"result":"claude heard: %s","session_id":"s-e2e"}' "$in"
`
	if err := os.WriteFile(filepath.Join(fakeBin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(),
		"PATH="+fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"AGENTCTL_IDENTITY_FILE="+filepath.Join(root, "id.txt"),
		"AGENTCTL_CACHE_DIR="+filepath.Join(root, "cache"),
		"AGENTCTL_WORKSPACE="+filepath.Join(root, "w"),
		"AGENTCTL_NO_ANIMATION=1")
	ac := func(args ...string) (string, error) {
		c := exec.Command(bin, args...)
		c.Env = env
		var out bytes.Buffer
		c.Stdout, c.Stderr = &out, &out
		err := c.Run()
		return out.String(), err
	}
	if out, err := ac("init", filepath.Join(root, "w")); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}
	ctx, cancel := context.WithCancel(context.Background())
	serve := exec.CommandContext(ctx, bin, "serve")
	serve.Env = env
	if err := serve.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = serve.Wait() })
	sock := filepath.Join(root, "w", ".agentctl", "control.sock")
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if out, err := ac("launch", "e2e", "--kind", "claude-code", "--access", "read"); err != nil {
		t.Fatalf("launch: %v\n%s", err, out)
	}
	t.Cleanup(func() { _, _ = ac("agent", "stop", "e2e") })
	out, err := ac("chat", "e2e", "-m", "hello", "--wait", "20s")
	if err != nil || strings.TrimSpace(out) != "claude heard: hello" {
		t.Fatalf("chat: %v %q", err, out)
	}
	args, _ := os.ReadFile(filepath.Join(root, "claude.args"))
	for _, want := range []string{"-p", "--restricted", "--tools=Read,Grep,Glob", "--permission-mode dontAsk", "--setting-sources user", "--session-id "} {
		if !strings.Contains(string(args), want) {
			t.Errorf("claude argv lacks %q: %s", want, args)
		}
	}
	// A second message resumes the session.
	if out, err := ac("chat", "e2e", "-m", "again", "--wait", "20s"); err != nil || !strings.Contains(out, "claude heard: again") {
		t.Fatalf("chat 2: %v %q", err, out)
	}
	if args, _ := os.ReadFile(filepath.Join(root, "claude.args")); !strings.Contains(string(args), "--resume s-e2e") {
		t.Errorf("second turn did not resume: %s", args)
	}
	// Leave a turn running, then stop.
	if _, err := ac("chat", "e2e", "-m", "hang now"); err != nil {
		t.Fatal(err)
	}
	cpid, gpid := readPIDFile(t, pids+".claude"), readPIDFile(t, pids+".grand")
	show, _ := ac("--json", "agent", "show", "e2e")
	i := strings.Index(show, `"handle": "`)
	if i < 0 {
		t.Fatalf("no handle:\n%s", show)
	}
	hs := show[i+len(`"handle": "`):]
	spid, _ := strconv.Atoi(hs[:strings.IndexAny(hs, `:"`)])
	if spid <= 1 {
		t.Fatalf("supervisor pid from %q", hs[:20])
	}
	if out, err := ac("agent", "stop", "e2e"); err != nil {
		t.Fatalf("stop: %v\n%s", err, out)
	}
	for i := 0; i < 100; i++ {
		if procGone(spid) && procGone(cpid) && procGone(gpid) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	for name, pid := range map[string]int{"supervisor": spid, "claude": cpid, "claude's child": gpid} {
		if !procGone(pid) {
			t.Errorf("%s (pid %d) still running after agent stop", name, pid)
			killPID(pid)
		}
	}
}

func readPIDFile(t *testing.T, p string) int {
	t.Helper()
	for i := 0; i < 300; i++ {
		if b, err := os.ReadFile(p); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				return n
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no pid in %s", p)
	return 0
}
