package app

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
)

// fakeTools puts scripts for the given programs on a PATH of their own; each
// appends its arguments to calls.log. A program named in fail exits with 1.
func fakeTools(t *testing.T, fail map[string]bool, names ...string) (logPath string) {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	dir := t.TempDir()
	logPath = filepath.Join(dir, "calls.log")
	for _, n := range append(names, "sudo") {
		body := "#!/bin/sh\necho \"" + n + " $*\" >> '" + logPath + "'\n"
		if n == "loginctl" {
			body += "if [ \"$1\" = show-user ]; then echo Linger=no; fi\n"
		}
		if fail[n] {
			body += "echo refused >&2\nexit 1\n"
		}
		if err := os.WriteFile(filepath.Join(dir, n), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	return logPath
}

func svcFix(t *testing.T, goos string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AGENTCTL_CONFIG_DIR", filepath.Join(home, "cfg"))
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(home, "id.txt"))
	og, oh, oe := svcGOOS, svcHome, svcExe
	svcGOOS, svcHome = goos, func() string { return home }
	svcExe = func() (string, error) { return "/opt/my tools/agentctl", nil }
	t.Cleanup(func() { svcGOOS, svcHome, svcExe = og, oh, oe })
}

func TestRebootServiceLinuxInstallShowsWritesAndRemoves(t *testing.T) {
	svcFix(t, "linux")
	calls := fakeTools(t, nil, "systemctl", "loginctl")
	p := PlanRebootService()
	if !p.Supported || len(p.Files) != 1 {
		t.Fatalf("%+v", p)
	}
	unit := p.Files[0].Content
	for _, want := range []string{`ExecStart="/opt/my tools/agentctl" keep-running watch`, "Restart=always", "WantedBy=default.target", `Environment="AGENTCTL_IDENTITY_FILE=`} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit lacks %q:\n%s", want, unit)
		}
	}
	if _, err := os.Stat(p.Files[0].Path); err == nil {
		t.Fatal("planning must write nothing")
	}
	res, err := InstallRebootService(p)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p.Files[0].Path)
	if string(b) != unit {
		t.Fatal("the file written is not the file shown")
	}
	got, _ := os.ReadFile(calls)
	for _, want := range []string{"systemctl --user daemon-reload", "systemctl --user enable --now " + SystemdUnit, "loginctl enable-linger"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("missing call %q in\n%s", want, got)
		}
	}
	if strings.Contains(string(got), "sudo") {
		t.Fatal("sudo was run")
	}
	if len(res.Manual) != 0 || !RebootServiceInstalled() {
		t.Fatalf("%+v", res)
	}
	// every command shown is one that was run, and none is sudo
	for _, c := range p.Commands {
		if c[0] == "sudo" {
			t.Fatal("sudo in the plan")
		}
	}
	if _, err := RemoveRebootService(); err != nil {
		t.Fatal(err)
	}
	if RebootServiceInstalled() {
		t.Fatal("still installed")
	}
	got, _ = os.ReadFile(calls)
	if !strings.Contains(string(got), "disable --now "+SystemdUnit) {
		t.Fatal(string(got))
	}
}

func TestRebootServiceLingerRefusedGivesTheLineNeverSudo(t *testing.T) {
	svcFix(t, "linux")
	calls := fakeTools(t, map[string]bool{"loginctl": true}, "systemctl", "loginctl")
	res, err := InstallRebootService(PlanRebootService())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Manual) != 1 || !strings.HasPrefix(res.Manual[0], "sudo loginctl enable-linger ") {
		t.Fatalf("%+v", res.Manual)
	}
	got, _ := os.ReadFile(calls)
	if strings.Contains(string(got), "sudo ") {
		t.Fatalf("sudo was run:\n%s", got)
	}
}

func TestRebootServiceKeepsAForeignFile(t *testing.T) {
	svcFix(t, "linux")
	fakeTools(t, nil, "systemctl", "loginctl")
	p := PlanRebootService()
	_ = os.MkdirAll(filepath.Dir(p.Files[0].Path), 0o755)
	_ = os.WriteFile(p.Files[0].Path, []byte("mine"), 0o644)
	if _, err := InstallRebootService(p); err == nil {
		t.Fatal("overwrote a file that is not ours")
	}
	if b, _ := os.ReadFile(p.Files[0].Path); string(b) != "mine" {
		t.Fatal("changed")
	}
}

func TestRebootServicePlanHoldsNoSecret(t *testing.T) {
	svcFix(t, "linux")
	t.Setenv("AGENTCTL_IDENTITY", "AGE-SECRET-KEY-1ABCDEFSECRET")
	p := PlanRebootService()
	all := p.Files[0].Content + strings.Join(p.Warnings, "\n")
	if strings.Contains(all, "SECRET") {
		t.Fatal("the key is in the plan")
	}
	if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "AGENTCTL_IDENTITY") {
		t.Fatalf("a key that exists only in the environment must be warned about: %v", p.Warnings)
	}
}

func TestRebootServiceMacAndWindows(t *testing.T) {
	svcFix(t, "darwin")
	calls := fakeTools(t, nil, "launchctl")
	p := PlanRebootService()
	if !strings.Contains(p.Files[0].Content, "<string>keep-running</string><string>watch</string>") || !strings.Contains(p.Note, "log in") {
		t.Fatalf("%+v", p)
	}
	if _, err := InstallRebootService(p); err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveRebootService(); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(calls)
	if !strings.Contains(string(got), "launchctl bootstrap gui/") || !strings.Contains(string(got), "launchctl bootout gui/") {
		t.Fatal(string(got))
	}
	svcGOOS = "windows"
	w := PlanRebootService()
	if len(w.Files) != 0 || w.Commands[0][0] != "schtasks" || !strings.Contains(strings.Join(w.Commands[0], " "), "ONLOGON") {
		t.Fatalf("%+v", w)
	}
	svcGOOS = "plan9"
	if p := PlanRebootService(); p.Supported {
		t.Fatal("supported?")
	}
}
