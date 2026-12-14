package cli

import (
	"context"
	"net"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"
)

func startJoinServer(t *testing.T) (listen string) {
	t.Helper()
	shortWorkspace(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listen = ln.Addr().String()
	ln.Close()
	if _, _, err := run(t, "config", "set", "control.listen", listen); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "agent", "create", "rem", "--runtime", "remote"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	root := NewRoot()
	errb := &syncBuf{}
	root.SetOut(&syncBuf{})
	root.SetErr(errb)
	root.SetArgs([]string{"--yes", "serve"})
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("serve did not stop")
		}
	})
	// Reading serve's stderr under its lock also orders serve's flag parsing
	// before the next NewRoot in this process (the race detector sees no
	// ordering through a TCP dial).
	for i := 0; i < 200; i++ {
		if strings.Contains(errb.String(), "listening on tls://") {
			return listen
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("serve not listening")
	return ""
}

func enrolFields(t *testing.T) (url, tok, fp string) {
	t.Helper()
	out, _, err := run(t, "agent", "enroll", "rem")
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(out)
	return f[2], f[4], f[6]
}

func TestJoinCommand(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("file modes")
	}
	listen := startJoinServer(t)
	caPEM, _, err := run(t, "serve", "ca")
	if err != nil {
		t.Fatal(err)
	}
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, []byte(caPEM), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Run("flags are checked", func(t *testing.T) {
		url := "tls://" + listen
		for _, args := range [][]string{
			{"join", url, "--ca", caFile},                                      // no token
			{"join", url, "--token", "x"},                                      // no pin
			{"join", url, "--token", "x", "--ca", caFile, "--ca-sha256", "00"}, // two pins
			{"join", "unix:///tmp/x.sock", "--token", "x", "--ca", caFile},     // not tls
			{"join", url, "--token", "x", "--ca-sha256", "zz"},                 // bad fingerprint
		} {
			if _, _, err := run(t, args...); err == nil {
				t.Errorf("%v accepted", args)
			}
		}
	})

	t.Run("PEM pin writes the files and refuses to overwrite", func(t *testing.T) {
		url, tok, _ := enrolFields(t)
		dir := filepath.Join(t.TempDir(), "d")
		out, _, err := run(t, "join", url, "--token", tok, "--ca", caFile, "--dir", dir)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, tok) || !strings.Contains(out, "set -a; . ") {
			t.Fatalf("output = %q", out)
		}
		for name, mode := range map[string]os.FileMode{"control-token": 0o600, "control-ca.pem": 0o644, "agent.env": 0o644} {
			fi, err := os.Stat(filepath.Join(dir, name))
			if err != nil || fi.Mode().Perm() != mode {
				t.Errorf("%s: %v %v", name, fi, err)
			}
		}
		env, _ := os.ReadFile(filepath.Join(dir, "agent.env"))
		for _, want := range []string{"AGENTCTL_CONTROL_URL=" + url, "AGENTCTL_CONTROL_CA=" + filepath.Join(dir, "control-ca.pem"), "AGENTCTL_AGENT_TOKEN_FILE=" + filepath.Join(dir, "control-token")} {
			if !strings.Contains(string(env), want) {
				t.Errorf("agent.env lacks %q:\n%s", want, env)
			}
		}
		saved, _ := os.ReadFile(filepath.Join(dir, "control-token"))
		// existing token: refused before the join token is spent
		url2, tok2, _ := enrolFields(t)
		if _, _, err := run(t, "join", url2, "--token", tok2, "--ca", caFile, "--dir", dir); err == nil || !strings.Contains(err.Error(), "--force") {
			t.Fatalf("overwrite: %v", err)
		}
		if now, _ := os.ReadFile(filepath.Join(dir, "control-token")); string(now) != string(saved) {
			t.Fatal("token file overwritten")
		}
		// the refusal did not spend the join token; --force replaces the file
		if _, _, err := run(t, "join", url2, "--token", tok2, "--ca", caFile, "--dir", dir, "--force"); err != nil {
			t.Fatal(err)
		}
		if now, _ := os.ReadFile(filepath.Join(dir, "control-token")); string(now) == string(saved) {
			t.Fatal("--force did not replace the token")
		}
	})

	t.Run("fingerprint pin keeps the CA certificate", func(t *testing.T) {
		url, tok, fp := enrolFields(t)
		dir := filepath.Join(t.TempDir(), "d")
		if _, _, err := run(t, "join", url, "--token", tok, "--ca-sha256", fp, "--dir", dir); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(filepath.Join(dir, "control-ca.pem"))
		if strings.TrimSpace(string(got)) != strings.TrimSpace(caPEM) {
			t.Fatalf("kept CA differs:\n%s", got)
		}
	})

	t.Run("default folder is named after the agent", func(t *testing.T) {
		cfg := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", cfg)
		t.Setenv("HOME", cfg)
		url, tok, fp := enrolFields(t)
		if _, _, err := run(t, "join", url, "--token", tok, "--ca-sha256", fp); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(cfg, "agentctl", "agents", "rem", "control-token")); err != nil {
			t.Fatal(err)
		}
		// a second join without --force keeps the old file and saves the new token beside it
		url, tok, fp = enrolFields(t)
		_, _, err := run(t, "join", url, "--token", tok, "--ca-sha256", fp)
		if err == nil || !strings.Contains(err.Error(), "control-token.new") {
			t.Fatalf("err = %v", err)
		}
		if _, err := os.Stat(filepath.Join(cfg, "agentctl", "agents", "rem", "control-token.new")); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("wrong CA and bad token", func(t *testing.T) {
		url, tok, _ := enrolFields(t)
		if _, _, err := run(t, "join", url, "--token", tok, "--ca-sha256", strings.Repeat("ab", 32), "--dir", filepath.Join(t.TempDir(), "d")); err == nil || !strings.Contains(err.Error(), "pinned CA") {
			t.Fatalf("wrong fingerprint: %v", err)
		}
		if _, _, err := run(t, "join", url, "--token", "nope", "--ca", caFile, "--dir", filepath.Join(t.TempDir(), "d")); err == nil || !strings.Contains(err.Error(), "invalid or expired join token") {
			t.Fatalf("bad token: %v", err)
		}
		// the token survived both refusals
		if _, _, err := run(t, "join", url, "--token", tok, "--ca", caFile, "--dir", filepath.Join(t.TempDir(), "d")); err != nil {
			t.Fatalf("token spent by refused attempts: %v", err)
		}
	})
}
