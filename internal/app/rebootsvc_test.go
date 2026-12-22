package app

import (
	"os"
	"os/exec"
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
	for _, want := range []string{`"/opt/my tools/agentctl"`, "ExecStart=/bin/sh -c '", `exec "$$p" keep-running watch`, "Restart=always", "# managed by", "WantedBy=default.target", `Environment="AGENTCTL_IDENTITY_FILE=`} {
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
	if _, err := InstallRebootService(p); err == nil || !strings.Contains(err.Error(), "not written by agentctl") {
		t.Fatalf("overwrote a file that is not ours: %v", err)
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
	if !strings.Contains(p.Files[0].Content, "keep-running watch") || !strings.Contains(p.Note, "log in") {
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

func TestRebootServiceEscapesDollarPercentAndSpaces(t *testing.T) {
	svcFix(t, "linux")
	svcExe = func() (string, error) { return `/opt/a b/$HOME/100%/agentctl`, nil }
	p := PlanRebootService()
	unit := p.Files[0].Content
	if !strings.Contains(unit, `"/opt/a b/$$HOME/100%%/agentctl"`) {
		t.Fatalf("systemd would expand $HOME or %%/ in the path:\n%s", unit)
	}
	t.Setenv("AGENTCTL_CACHE_DIR", "/c/100%/x")
	if u := PlanRebootService().Files[0].Content; !strings.Contains(u, `AGENTCTL_CACHE_DIR=/c/100%%/x`) {
		t.Fatalf("%s", u)
	}
	calls := fakeTools(t, nil, "systemctl", "loginctl")
	_ = calls
	if _, err := InstallRebootService(p); err != nil {
		t.Fatal(err)
	}
	if got := installedExe(); got != `/opt/a b/$HOME/100%/agentctl` {
		t.Fatalf("status reads %q", got)
	}
}

func TestRebootServiceRefreshAndLinks(t *testing.T) {
	svcFix(t, "linux")
	calls := fakeTools(t, nil, "systemctl", "loginctl")
	if _, err := InstallRebootService(PlanRebootService()); err != nil {
		t.Fatal(err)
	}
	// the program moved: install again refreshes our own file and restarts the unit
	svcExe = func() (string, error) { return "/opt/new/agentctl", nil }
	p := PlanRebootService()
	if _, err := InstallRebootService(p); err != nil {
		t.Fatalf("a file of ours must be refreshed: %v", err)
	}
	if b, _ := os.ReadFile(p.Files[0].Path); !strings.Contains(string(b), "/opt/new/agentctl") {
		t.Fatal("not refreshed")
	}
	if got, _ := os.ReadFile(calls); !strings.Contains(string(got), "systemctl --user restart "+SystemdUnit) {
		t.Fatalf("no restart:\n%s", got)
	}
	// never through a link
	_ = os.Remove(p.Files[0].Path)
	target := filepath.Join(t.TempDir(), "victim")
	_ = os.WriteFile(target, []byte("precious"), 0o644)
	if err := os.Symlink(target, p.Files[0].Path); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallRebootService(p); err == nil || !strings.Contains(err.Error(), "link") {
		t.Fatalf("%v", err)
	}
	if b, _ := os.ReadFile(target); string(b) != "precious" {
		t.Fatal("wrote through the link")
	}
}

func TestRebootServiceStatusSaysActiveAndMoved(t *testing.T) {
	svcFix(t, "linux")
	bin := t.TempDir()
	exe := filepath.Join(bin, "agentctl")
	_ = os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755)
	svcExe = func() (string, error) { return exe, nil }
	fakeTools(t, nil, "systemctl", "loginctl")
	if _, err := InstallRebootService(PlanRebootService()); err != nil {
		t.Fatal(err)
	}
	s := RebootServiceStatus()
	if !s.Installed || s.Active != "yes" || !s.ExeFound || s.Exe != exe {
		t.Fatalf("%+v", s)
	}
	_ = os.Remove(exe)
	s = RebootServiceStatus()
	if s.ExeFound || s.Exe != exe {
		t.Fatalf("a program that is gone must show: %+v", s)
	}
	home := svcHome()
	_ = os.MkdirAll(filepath.Join(home, ".local", "bin"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".local", "bin", "agentctl"), []byte("#!/bin/sh\n"), 0o755)
	if s = RebootServiceStatus(); !s.Moved || !strings.HasSuffix(s.RunsFrom, ".local/bin/agentctl") {
		t.Fatalf("%+v", s)
	}
}

func TestRebootServiceFindsAMovedProgram(t *testing.T) {
	svcFix(t, "linux")
	// a link in a usual place that leads to the running program is the path the service keeps
	real := filepath.Join(t.TempDir(), "Cellar", "1.2.3", "agentctl")
	_ = os.MkdirAll(filepath.Dir(real), 0o755)
	_ = os.WriteFile(real, []byte("#!/bin/sh\n"), 0o755)
	home := svcHome()
	_ = os.MkdirAll(filepath.Join(home, ".local", "bin"), 0o755)
	link := filepath.Join(home, ".local", "bin", "agentctl")
	_ = os.Symlink(real, link)
	if got := stableExe(real); got != link {
		t.Fatalf("a versioned folder must not be what the service remembers: %s", got)
	}
}

// The launcher skips a directory and a file that is not executable, and when
// nothing works it says why and waits.
func TestRebootLauncherSkipsDirectoriesAndSaysWhyWhenNothingIsFound(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("sh")
	}
	dir := t.TempDir()
	good := filepath.Join(dir, "agentctl")
	_ = os.WriteFile(good, []byte("#!/bin/sh\n[ \"$2\" = watch ] && [ \"$3\" = --help ] && exit 0\necho RAN \"$@\" > "+filepath.Join(dir, "ran")+"\n"), 0o755)
	prob := filepath.Join(dir, "problem")
	home := t.TempDir()
	// $0 is a directory: the launcher must go on to the next candidate, which here is in $HOME/.local/bin
	_ = os.MkdirAll(filepath.Join(home, ".local", "bin"), 0o755)
	_ = os.Symlink(good, filepath.Join(home, ".local", "bin", "agentctl"))
	cmd := exec.Command("/bin/sh", "-c", svcLauncher, dir, prob)
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "ran")); !strings.Contains(string(b), "keep-running watch") {
		t.Fatalf("not run: %q", b)
	}
	// nothing usable: the reason is written (the script then sleeps 5 minutes: the test cuts that short)
	script := strings.Replace(svcLauncher, "sleep 300", "sleep 0", 1)
	cmd = exec.Command("/bin/sh", "-c", script, dir, prob) // $0 is a directory, HOME has the link: still found
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin"}
	_ = cmd.Run()
	b, _ := os.ReadFile(prob)
	if !strings.Contains(string(b), "keep-running install again") {
		t.Fatalf("no reason written: %q", b)
	}
	svcFix(t, "linux")
	_ = os.MkdirAll(filepath.Dir(problemFile()), 0o755)
	_ = os.WriteFile(problemFile(), []byte("agentctl was not found"), 0o644)
	if s := RebootServiceStatus(); !strings.Contains(s.Problem, "not found") {
		t.Fatalf("%+v", s)
	}
}
