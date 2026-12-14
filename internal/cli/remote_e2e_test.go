package cli

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"
)

// TestRemoteEnrolEndToEnd runs the real binary: init, serve --listen, a
// remote agent, enrol, join from a "remote machine" that has no workspace,
// heartbeat, a chat round trip, rotation delivered on the next request, and
// revoke.
func TestRemoteEnrolEndToEnd(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("uses a POSIX shell for agent.env")
	}
	root, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	bin := filepath.Join(root, "agentctl")
	if out, err := exec.Command("go", "build", "-o", bin, "github.com/Enforc3rr/agentctl/cmd/agentctl").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listen := ln.Addr().String()
	ln.Close()

	opEnv := append(os.Environ(),
		"AGENTCTL_IDENTITY_FILE="+filepath.Join(root, "id.txt"),
		"AGENTCTL_CACHE_DIR="+filepath.Join(root, "cache"),
		"AGENTCTL_WORKSPACE="+filepath.Join(root, "w"),
		"AGENTCTL_NO_ANIMATION=1")
	// The remote machine: no workspace, no identity, only a home folder.
	home := filepath.Join(root, "home")
	_ = os.MkdirAll(home, 0o700)
	remEnv := []string{"PATH=" + root + string(os.PathListSeparator) + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config")}
	runIn := func(env []string, args ...string) (string, string, error) {
		c := exec.Command(bin, args...)
		c.Env = env
		c.Dir = home
		var o, e bytes.Buffer
		c.Stdout, c.Stderr = &o, &e
		err := c.Run()
		return o.String(), e.String(), err
	}
	op := func(args ...string) (string, string, error) { return runIn(opEnv, args...) }
	sh := func(script string) (string, error) { // on the remote machine
		c := exec.Command("sh", "-c", script)
		c.Env = remEnv
		c.Dir = home
		out, err := c.CombinedOutput()
		return string(out), err
	}

	if o, e, err := op("init", filepath.Join(root, "w")); err != nil {
		t.Fatalf("init: %v\n%s%s", err, o, e)
	}
	if _, _, err := op("agent", "create", "rem", "--runtime", "remote"); err == nil {
		t.Fatal("remote agent created without a listener")
	}
	if o, e, err := op("config", "set", "control.listen", listen); err != nil {
		t.Fatalf("config: %v\n%s%s", err, o, e)
	}
	if o, e, err := op("agent", "create", "rem", "--runtime", "remote"); err != nil {
		t.Fatalf("create: %v\n%s%s", err, o, e)
	}
	if _, e, err := op("agent", "start", "rem"); err == nil || !strings.Contains(e, "agent enroll") {
		t.Fatalf("start: %v %q", err, e)
	}

	ctx, cancel := context.WithCancel(context.Background())
	serve := exec.CommandContext(ctx, bin, "serve")
	serve.Env = opEnv
	serveErr := &syncBuf{}
	serve.Stderr = serveErr
	if err := serve.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = serve.Wait() })
	for i := 0; i < 100; i++ {
		if c, err := net.DialTimeout("tcp", listen, 100*time.Millisecond); err == nil {
			c.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	cmdLine, e, err := op("agent", "enroll", "rem", "--ttl", "5m")
	if err != nil {
		t.Fatalf("enroll: %v\n%s", err, e)
	}
	fields := strings.Fields(cmdLine)
	if len(fields) != 6 || !strings.HasPrefix(fields[0], "AGENTCTL_JOIN_TOKEN=") || fields[1] != "agentctl" || fields[2] != "join" || fields[3] != "tls://"+listen || fields[4] != "--ca-sha256" {
		t.Fatalf("join command = %q", cmdLine)
	}
	joinTok := strings.TrimPrefix(fields[0], "AGENTCTL_JOIN_TOKEN=")
	// enroll again for an agent without a token needs no --force, but the first token is now void
	dir := filepath.Join(root, "remote-agent")
	// the command as printed, run in the remote environment
	args := []string{"join", fields[3], "--ca-sha256", fields[5], "--dir", dir}
	jenv := append(append([]string{}, remEnv...), "AGENTCTL_JOIN_TOKEN="+joinTok)
	out, e, err := runIn(jenv, args...)
	if err != nil {
		t.Fatalf("join: %v\n%s%s", err, out, e)
	}
	if !strings.Contains(out, "set -a; . ") {
		t.Fatalf("join output has no usage line: %s", out)
	}
	if strings.Contains(out+e, joinTok) {
		t.Fatal("join printed the join token")
	}
	if fi, err := os.Stat(filepath.Join(dir, "control-token")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file: %v %v", fi, err)
	}
	// the one-time token is spent, and an existing token is not overwritten
	if _, _, err := runIn(jenv, args...); err == nil {
		t.Fatal("second join into the same folder succeeded")
	}
	if _, e, err := runIn(jenv, append(args, "--force")...); err == nil || !strings.Contains(e, "invalid or expired join token") {
		t.Fatalf("replayed join token: %v %q", err, e)
	}
	use := ". " + filepath.Join(dir, "agent.env") + "; "
	remote := func(rest string) (string, error) { return sh("set -a; " + use + "set +a; " + rest) }

	if o, err := remote("agentctl heartbeat --state working --task 'e2e task'"); err != nil {
		t.Fatalf("heartbeat: %v\n%s", err, o)
	}
	list, _, _ := op("agent", "list")
	if !strings.Contains(list, "remote") || !strings.Contains(list, "working") {
		t.Fatalf("agent list does not show the remote agent working:\n%s", list)
	}

	// chat: the operator writes, the remote agent reads and replies
	type chatRes struct {
		out string
		err error
	}
	res := make(chan chatRes, 1)
	go func() {
		o, _, err := op("chat", "rem", "-m", "hi", "--wait", "30s")
		res <- chatRes{o, err}
	}()
	var inbox string
	for i := 0; i < 40 && !strings.Contains(inbox, "hi"); i++ {
		inbox, _ = remote("agentctl inbox --wait 1s")
	}
	if !strings.Contains(inbox, "hi") {
		t.Fatalf("remote agent never saw the message: %q", inbox)
	}
	if o, err := remote("agentctl reply 'hello from afar'"); err != nil {
		t.Fatalf("reply: %v\n%s", err, o)
	}
	select {
	case r := <-res:
		if r.err != nil || !strings.Contains(r.out, "hello from afar") {
			t.Fatalf("chat = %q %v", r.out, r.err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("chat did not return")
	}

	// rotation: queued by the operator, delivered with the agent's next request
	before, _ := os.ReadFile(filepath.Join(dir, "control-token"))
	if o, e, err := op("agent", "rotate-token", "rem"); err != nil || !strings.Contains(o, "Queued") {
		t.Fatalf("rotate: %v %q %s", err, o, e)
	}
	if now, _ := os.ReadFile(filepath.Join(dir, "control-token")); !bytes.Equal(now, before) {
		t.Fatal("operator rewrote the remote token file")
	}
	for i := 0; i < 2; i++ {
		if o, err := remote("agentctl heartbeat --state idle"); err != nil {
			t.Fatalf("heartbeat after rotate %d: %v\n%s", i, err, o)
		}
		if i == 0 {
			if now, _ := os.ReadFile(filepath.Join(dir, "control-token")); bytes.Equal(now, before) || len(strings.TrimSpace(string(now))) != 64 {
				t.Fatalf("token file not rotated: %q", now)
			}
		}
	}

	// revoke: the next heartbeat fails
	if o, e, err := op("agent", "revoke", "rem"); err != nil {
		t.Fatalf("revoke: %v %s%s", err, o, e)
	}
	if o, err := remote("agentctl heartbeat --state working"); err == nil || !strings.Contains(o, "unauthorized") {
		t.Fatalf("heartbeat after revoke: %v\n%s", err, o)
	}
	audit, _, _ := op("audit")
	for _, want := range []string{"agent.enroll", "agent.join", "agent.token.rotate", "agent.revoke"} {
		if !strings.Contains(audit, want) {
			t.Errorf("audit lacks %s:\n%s", want, audit)
		}
	}
	if strings.Contains(audit, joinTok) {
		t.Error("audit contains the join token")
	}
	if !strings.Contains(serveErr.String(), "listening on tls://") {
		t.Errorf("serve stderr: %s", serveErr.String())
	}
}
