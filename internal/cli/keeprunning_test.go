package cli

import (
	"bytes"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
)

func runNoYes(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	root := NewRoot()
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errb.String(), err
}

func fakeBoot(t *testing.T) (home, calls string) {
	t.Helper()
	if goruntime.GOOS != "linux" {
		t.Skip("linux unit files")
	}
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AGENTCTL_CONFIG_DIR", filepath.Join(home, "cfg"))
	bin := t.TempDir()
	calls = filepath.Join(bin, "calls.log")
	for _, n := range []string{"systemctl", "loginctl", "sudo"} {
		body := "#!/bin/sh\necho \"" + n + " $*\" >> '" + calls + "'\n"
		if n == "loginctl" {
			body += "if [ \"$1\" = show-user ]; then echo Linger=yes; fi\n"
		}
		if err := os.WriteFile(filepath.Join(bin, n), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	return home, calls
}

func TestKeepRunningInstallNeedsAYesAndShowsTheFile(t *testing.T) {
	home, calls := fakeBoot(t)
	unit := filepath.Join(home, ".config", "systemd", "user", "agentctl-keep-running.service")
	_, _, err := runNoYes(t, "keep-running", "install")
	if err == nil || !strings.Contains(err.Error(), "confirmation needed") {
		t.Fatalf("%v", err)
	}
	if _, err := os.Stat(unit); err == nil {
		t.Fatal("written without a yes")
	}
	if _, err := os.Stat(calls); err == nil {
		t.Fatal("something ran without a yes")
	}
	out, _, err := runNoYes(t, "--yes", "keep-running", "install")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{unit, "ExecStart=", "keep-running watch", "systemctl --user enable --now", "To remove it again: agentctl keep-running uninstall"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(unit); err != nil {
		t.Fatal(err)
	}
	st, _, _ := runNoYes(t, "keep-running", "status")
	if !strings.Contains(st, "installed") || strings.Contains(st, "not installed") {
		t.Fatal(st)
	}
	if _, _, err := runNoYes(t, "keep-running", "uninstall"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unit); err == nil {
		t.Fatal("still there")
	}
	got, _ := os.ReadFile(calls)
	if strings.Contains(string(got), "sudo") {
		t.Fatal("sudo")
	}
}

func TestAgentKeepRunningSwitchAndShow(t *testing.T) {
	setup(t)
	if _, _, err := run(t, "agent", "create", "m", "--kind", "claude-code", "--task", "x"); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, "agent", "keep-running", "m")
	if err != nil || !strings.Contains(out, "keep running on") {
		t.Fatalf("%v %s", err, out)
	}
	out, _, err = run(t, "agent", "keep-running", "m", "off")
	if err != nil || !strings.Contains(out, "off") {
		t.Fatalf("%v %s", err, out)
	}
	if v := mustState(t).FormatVersion(); v != 8 {
		t.Fatalf("format %d", v)
	}
	out, _, _ = run(t, "agent", "show", "m")
	if !strings.Contains(out, "Keep running  off") {
		t.Fatal(out)
	}
	out, _, _ = run(t, "--json", "agent", "list")
	if !strings.Contains(out, `"keep":`) {
		t.Fatal(out)
	}
	if out, _, err = run(t, "agent", "restarts", "m"); err != nil || !strings.Contains(out, "No restarts") {
		t.Fatalf("%v %s", err, out)
	}
	if _, _, err := run(t, "agent", "keep-running", "m", "maybe"); err == nil {
		t.Fatal("accepted")
	}
}

func TestKeepRunningWatchIsHidden(t *testing.T) {
	out, _, _ := run(t, "keep-running", "--help")
	if strings.Contains(out, "watch") {
		t.Fatal(out)
	}
}
