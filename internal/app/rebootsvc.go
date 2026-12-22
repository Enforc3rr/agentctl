package app

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// The reboot service: one small user-level service, installed once and with a
// yes, that runs `agentctl keep-running watch` after a reboot. The watch
// starts the host process of every agent that should run, and that process
// restarts the agent (keep.go). Without it, agents survive a crash but not a
// reboot until someone opens the TUI or runs `agentctl serve`.
//
// Nothing here runs sudo. Linux needs "linger" for a user service to run
// without a login session; `loginctl enable-linger` for your own user usually
// needs no password, and when it does, the line to run by hand is returned.

// Names of the service on each system.
const (
	SystemdUnit  = "agentctl-keep-running.service"
	LaunchdLabel = "online.agentctl.keep-running"
	WinTask      = "agentctl-keep-running"
)

// Seams for tests: the OS, the home folder, the program, and how commands run
// (by default through PATH, so a fake systemctl on PATH is used).
var (
	svcGOOS = goruntime.GOOS
	svcHome = func() string { h, _ := os.UserHomeDir(); return h }
	svcExe  = func() (string, error) { return Executable() }
	svcUser = func() string {
		if u, err := user.Current(); err == nil && u.Username != "" {
			return u.Username
		}
		return os.Getenv("USER")
	}
	svcUID = func() string { return fmt.Sprint(os.Getuid()) }
	svcRun = func(name string, args ...string) (string, error) {
		out, err := exec.Command(name, args...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
)

// PlanFile is a file the install writes, with its exact content.
type PlanFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// RebootPlan is everything the install will do, to show before asking.
type RebootPlan struct {
	OS        string     `json:"os"`
	Supported bool       `json:"supported"`
	Why       string     `json:"why,omitempty"` // when not supported
	Files     []PlanFile `json:"files,omitempty"`
	Commands  [][]string `json:"commands,omitempty"` // run in this order; none is sudo
	Removal   string     `json:"removal"`            // how to take it away again
	Note      string     `json:"note,omitempty"`     // for example "starts when you log in"
	Warnings  []string   `json:"warnings,omitempty"`
	linger    bool       // a linger step is part of the plan (Linux)
	unit      string
}

// RebootOffer is what a setup step (the AI panel, `agent start`) shows.
type RebootOffer struct {
	Plan      *RebootPlan `json:"plan"`
	Installed bool        `json:"installed"`
}

// OfferRebootService says whether to offer the service, and what installing it
// does. A later PR wires it into the plan's setup steps.
func (a *App) OfferRebootService() RebootOffer {
	p := PlanRebootService()
	return RebootOffer{Plan: p, Installed: p.Supported && RebootServiceInstalled()}
}

// quoteExec quotes one word of ExecStart: systemd expands %specifiers and
// $VARIABLES there, so both are doubled, and quotes and backslashes escaped.
func quoteExec(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$").Replace(s) + `"`
}

// quoteEnv quotes an Environment= assignment: %specifiers are expanded there.
func quoteEnv(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(s) + `"`
}

// Marker is the first line of what we write; a file without it is not ours.
const svcMarker = "managed by `agentctl keep-running install`: it is replaced when you run that again"

// The program is found again at every start: first the path it was installed
// with (a stable one, see stableExe), then the usual places. This is the script
// the service runs ($0 is that path).
const svcLauncher = `for p in "$0" "$HOME/.local/bin/agentctl" /usr/local/bin/agentctl /opt/homebrew/bin/agentctl /usr/bin/agentctl; do if [ -f "$p" ] && [ -x "$p" ] && "$p" keep-running watch --help >/dev/null 2>&1; then rm -f "$1"; exec "$p" keep-running watch; fi; done; m="agentctl was not found (it was installed at $0), or the one found is too old: run agentctl keep-running install again"; echo "$m" >&2; echo "$m" > "$1"; sleep 300; exit 127`

// problemFile is where the launcher says why it found no program; `keep-running
// status` shows it and a working watcher removes it.
func problemFile() string { return filepath.Join(filepath.Dir(DefaultsPath()), "keep-running.problem") }

var svcLookPath = func(n string) (string, error) { return exec.LookPath(n) }

// stableExe is the path the service remembers. The running program's own path
// is resolved through links (a versioned folder such as a Homebrew Cellar), so
// when a stable path (a link, or a copy in a usual place) leads to the same
// file, that one is used: it survives an upgrade.
func stableExe(exe string) string {
	real, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return exe
	}
	var cands []string
	if p, err := svcLookPath("agentctl"); err == nil {
		cands = append(cands, p)
	}
	cands = append(cands, filepath.Join(svcHome(), ".local", "bin", "agentctl"), "/usr/local/bin/agentctl", "/opt/homebrew/bin/agentctl", "/usr/bin/agentctl")
	for _, c := range cands {
		if !filepath.IsAbs(c) {
			continue
		}
		if rc, err := filepath.EvalSymlinks(c); err == nil && rc == real {
			return c
		}
	}
	return exe
}

func (p *RebootPlan) unitPath() string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		base = filepath.Join(svcHome(), ".config")
	}
	return filepath.Join(base, "systemd", "user", SystemdUnit)
}

func plistPath() string {
	return filepath.Join(svcHome(), "Library", "LaunchAgents", LaunchdLabel+".plist")
}

// svcEnv are the variables the service gets: where to find programs (docker,
// claude) and where this user's folders are. Only paths: never a key.
func svcEnv() [][2]string {
	var out [][2]string
	if p := os.Getenv("PATH"); p != "" {
		out = append(out, [2]string{"PATH", p})
	}
	for _, k := range []string{"AGENTCTL_IDENTITY_FILE", "AGENTCTL_CONFIG_DIR", "AGENTCTL_CACHE_DIR", "AGENTCTL_DOCKER"} {
		if v := os.Getenv(k); v != "" {
			out = append(out, [2]string{k, v})
		}
	}
	return out
}

// quoteSingle quotes a whole script as one word for ExecStart (the script has
// no single quote in it).
func quoteSingle(s string) string { return "'" + s + "'" }

func xmlEsc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// PlanRebootService works out what installing would write and run.
func PlanRebootService() *RebootPlan {
	p := &RebootPlan{OS: svcGOOS, unit: SystemdUnit}
	exe, err := svcExe()
	if err != nil || exe == "" {
		p.Why = "cannot find the agentctl program to run"
		return p
	}
	exe = stableExe(exe)
	if os.Getenv("AGENTCTL_IDENTITY") != "" {
		if ip, err := workspace.IdentityPath(); err != nil {
			p.Warnings = append(p.Warnings, "your workspace key is only in AGENTCTL_IDENTITY, which a service does not have")
		} else if _, err := os.Stat(ip); err != nil {
			p.Warnings = append(p.Warnings, "your workspace key is only in the AGENTCTL_IDENTITY environment variable, which the service will not have after a reboot: agents cannot be restarted until the key is in a file (agentctl keygen)")
		}
	}
	switch svcGOOS {
	case "linux":
		p.Supported = true
		var b strings.Builder
		b.WriteString("# " + svcMarker + "\n[Unit]\nDescription=agentctl: keep managed agents running (installed by `agentctl keep-running install`)\nAfter=network-online.target\n\n[Service]\nType=simple\n")
		b.WriteString("ExecStart=/bin/sh -c " + quoteSingle(strings.ReplaceAll(svcLauncher, "$", "$$")) + " " + quoteExec(exe) + " " + quoteExec(problemFile()) + "\nRestart=always\nRestartSec=10\n")
		for _, kv := range svcEnv() {
			b.WriteString("Environment=" + quoteEnv(kv[0]+"="+kv[1]) + "\n")
		}
		b.WriteString("\n[Install]\nWantedBy=default.target\n")
		p.Files = []PlanFile{{Path: p.unitPath(), Content: b.String()}}
		p.Commands = [][]string{
			{"systemctl", "--user", "daemon-reload"},
			{"systemctl", "--user", "enable", "--now", SystemdUnit},
			{"loginctl", "enable-linger", svcUser()},
		}
		p.linger = true
		p.Removal = "agentctl keep-running uninstall   (stops and disables the unit and deletes the file; linger is left as it is)"
		p.Note = "Starts at boot (with linger), without anyone logged in, and is restarted by systemd if it ever stops."
	case "darwin":
		p.Supported = true
		var env strings.Builder
		for _, kv := range svcEnv() {
			env.WriteString("    <key>" + xmlEsc(kv[0]) + "</key><string>" + xmlEsc(kv[1]) + "</string>\n")
		}
		content := `<?xml version="1.0" encoding="UTF-8"?>
<!-- ` + svcMarker + ` -->
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>` + LaunchdLabel + `</string>
  <key>ProgramArguments</key>
  <array><string>/bin/sh</string><string>-c</string><string>` + xmlEsc(svcLauncher) + `</string><string>` + xmlEsc(exe) + `</string><string>` + xmlEsc(problemFile()) + `</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>EnvironmentVariables</key>
  <dict>
` + env.String() + `  </dict>
</dict>
</plist>
`
		p.Files = []PlanFile{{Path: plistPath(), Content: content}}
		p.Commands = [][]string{{"launchctl", "bootout", "gui/" + svcUID() + "/" + LaunchdLabel}, {"launchctl", "bootstrap", "gui/" + svcUID(), plistPath()}}
		p.Removal = "agentctl keep-running uninstall   (launchctl bootout and deletes the file)"
		p.Note = "Starts when you log in (a Mac has no user service before login), and launchd restarts it if it stops."
	case "windows":
		p.Supported = true
		p.Commands = [][]string{{"schtasks", "/Create", "/TN", WinTask, "/SC", "ONLOGON", "/TR", `"` + exe + `" keep-running watch`, "/F"}}
		p.Removal = "agentctl keep-running uninstall   (schtasks /Delete)"
		p.Note = "Starts when you log in, as a scheduled task of your own user."
	default:
		p.Why = "no boot service for " + svcGOOS + " yet"
	}
	return p
}

// RebootServiceInstalled reports whether the service's file (or task) exists.
func RebootServiceInstalled() bool {
	switch svcGOOS {
	case "linux":
		_, err := os.Stat((&RebootPlan{}).unitPath())
		return err == nil
	case "darwin":
		_, err := os.Stat(plistPath())
		return err == nil
	case "windows":
		_, err := svcRun("schtasks", "/Query", "/TN", WinTask)
		return err == nil
	}
	return false
}

// RebootInstallResult is what the install did.
type RebootInstallResult struct {
	Wrote  []string `json:"wrote"`
	Ran    []string `json:"ran"`
	Manual []string `json:"manual,omitempty"` // lines for the user to run themselves (never sudo run by us)
}

// InstallRebootService does what plan says. The caller has shown the plan and
// got a yes. A file of ours (it has the marker) is replaced, which is how the
// service is refreshed after the program moved or changed; a file without the
// marker is never touched, and neither is a link. Files are written through a
// temporary file and renamed.
func InstallRebootService(plan *RebootPlan) (*RebootInstallResult, error) {
	if plan == nil || !plan.Supported {
		why := "not supported here"
		if plan != nil && plan.Why != "" {
			why = plan.Why
		}
		return nil, errors.New("cannot set up the boot service: " + why)
	}
	res := &RebootInstallResult{}
	refreshed := false
	for _, f := range plan.Files {
		if fi, err := os.Lstat(f.Path); err == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				return res, fmt.Errorf("%s is a link: not writing through it; remove it, then run this again", f.Path)
			}
			old, err := os.ReadFile(f.Path)
			if err != nil {
				return res, err
			}
			if !strings.Contains(string(old), svcMarker) {
				return res, fmt.Errorf("%s exists and was not written by agentctl: move it away or remove it, then run this again", f.Path)
			}
			refreshed = refreshed || string(old) != f.Content
		}
		if err := os.MkdirAll(filepath.Dir(f.Path), 0o755); err != nil {
			return res, err
		}
		tmp, err := os.CreateTemp(filepath.Dir(f.Path), ".agentctl-keep-*")
		if err != nil {
			return res, err
		}
		_, werr := tmp.WriteString(f.Content)
		cerr := tmp.Close()
		if werr != nil || cerr != nil {
			os.Remove(tmp.Name())
			return res, errors.Join(werr, cerr)
		}
		_ = os.Chmod(tmp.Name(), 0o644)
		if err := os.Rename(tmp.Name(), f.Path); err != nil {
			os.Remove(tmp.Name())
			return res, err
		}
		res.Wrote = append(res.Wrote, f.Path)
	}
	cmds := plan.Commands
	if refreshed && svcGOOS == "linux" {
		cmds = append(append([][]string{}, cmds...), []string{"systemctl", "--user", "restart", SystemdUnit})
	}
	for _, c := range cmds {
		line := strings.Join(c, " ")
		if c[0] == "loginctl" {
			if linger(c[len(c)-1]) {
				continue // already on
			}
			if out, err := svcRun(c[0], c[1:]...); err != nil {
				res.Manual = append(res.Manual, "sudo loginctl enable-linger "+c[len(c)-1]+"   (needed so the service runs after a reboot with nobody logged in; "+oneLine(out, 100)+")")
				continue
			}
			res.Ran = append(res.Ran, line)
			continue
		}
		if out, err := svcRun(c[0], c[1:]...); err != nil {
			if c[0] == "launchctl" && len(c) > 1 && c[1] == "bootout" {
				continue // nothing was loaded yet
			}
			return res, fmt.Errorf("`%s` failed: %v: %s", line, err, oneLine(out, 200))
		}
		res.Ran = append(res.Ran, line)
	}
	return res, nil
}

var errUnknownSvc = errors.New("unknown")

func isExecutable(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular() && (fi.Mode()&0o111 != 0 || svcGOOS == "windows")
}

func linger(user string) bool {
	out, err := svcRun("loginctl", "show-user", user, "-p", "Linger")
	return err == nil && strings.Contains(out, "Linger=yes")
}

// RemoveRebootService takes the service away again (the one command).
func RemoveRebootService() ([]string, error) {
	var ran []string
	do := func(name string, args ...string) {
		if _, err := svcRun(name, args...); err == nil {
			ran = append(ran, name+" "+strings.Join(args, " "))
		}
	}
	switch svcGOOS {
	case "linux":
		p := (&RebootPlan{}).unitPath()
		do("systemctl", "--user", "disable", "--now", SystemdUnit)
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return ran, err
		}
		ran = append(ran, "removed "+p)
		do("systemctl", "--user", "daemon-reload")
	case "darwin":
		do("launchctl", "bootout", "gui/"+svcUID()+"/"+LaunchdLabel)
		if err := os.Remove(plistPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return ran, err
		}
		ran = append(ran, "removed "+plistPath())
	case "windows":
		do("schtasks", "/Delete", "/TN", WinTask, "/F")
	default:
		return nil, errors.New("no boot service for " + svcGOOS)
	}
	// the list of workspaces stays: it holds paths only, and a later install uses it
	return ran, nil
}

// RebootStatus is for `keep-running status`.
type RebootStatus struct {
	Installed  bool     `json:"installed"`
	Active     string   `json:"active"`              // yes, no or unknown: the service manager's answer
	Linger     string   `json:"linger,omitempty"`    // linux: yes, no or unknown
	Exe        string   `json:"exe,omitempty"`       // the program the service was installed with
	ExeFound   bool     `json:"exe_found,omitempty"` // that path still holds a program
	RunsFrom   string   `json:"runs_from,omitempty"` // where the service would find one now
	Moved      bool     `json:"moved,omitempty"`     // the install path is gone but a program is elsewhere
	Workspaces []string `json:"workspaces"`
	Problem    string   `json:"problem,omitempty"` // why the launcher found no program, if it did not
}

var svcExeRe = regexp.MustCompile(`(?s)ExecStart=/bin/sh -c '.*' "((?:[^"\\]|\\.)*)"`)

// installedExe reads the program path out of the unit or plist we wrote.
func installedExe() string {
	switch svcGOOS {
	case "linux":
		b, err := os.ReadFile((&RebootPlan{}).unitPath())
		if err != nil {
			return ""
		}
		if m := svcExeRe.FindStringSubmatch(string(b)); m != nil {
			return strings.NewReplacer(`\\`, `\`, `\"`, `"`, "$$", "$", "%%", "%").Replace(m[1])
		}
	case "darwin":
		b, err := os.ReadFile(plistPath())
		if err != nil {
			return ""
		}
		strs := regexp.MustCompile(`<string>(.*?)</string>`).FindAllStringSubmatch(string(b), -1)
		for i, m := range strs {
			if m[1] == "-c" && i+2 < len(strs) {
				return strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">").Replace(strs[i+2][1])
			}
		}
	}
	return ""
}

// RebootServiceStatus reads, never changes.
func RebootServiceStatus() RebootStatus {
	s := RebootStatus{Installed: RebootServiceInstalled(), Workspaces: KeepWorkspaces(), Active: "unknown"}
	if b, err := os.ReadFile(problemFile()); err == nil && len(b) < 2000 {
		s.Problem = strings.TrimSpace(string(b))
	}
	if s.Installed {
		var err error
		switch svcGOOS {
		case "linux":
			_, err = svcRun("systemctl", "--user", "is-active", "--quiet", SystemdUnit)
		case "darwin":
			_, err = svcRun("launchctl", "print", "gui/"+svcUID()+"/"+LaunchdLabel)
		case "windows":
			_, err = svcRun("schtasks", "/Query", "/TN", WinTask)
		default:
			err = errUnknownSvc
		}
		switch {
		case err == nil:
			s.Active = "yes"
		case err != errUnknownSvc:
			s.Active = "no"
		}
		if s.Exe = installedExe(); s.Exe != "" {
			s.ExeFound = isExecutable(s.Exe)
			if s.ExeFound {
				s.RunsFrom = s.Exe
			} else {
				for _, c := range []string{filepath.Join(svcHome(), ".local", "bin", "agentctl"), "/usr/local/bin/agentctl", "/opt/homebrew/bin/agentctl", "/usr/bin/agentctl"} {
					if isExecutable(c) {
						s.RunsFrom, s.Moved = c, true
						break
					}
				}
			}
		}
	}
	if svcGOOS == "linux" {
		out, err := svcRun("loginctl", "show-user", svcUser(), "-p", "Linger")
		switch {
		case err != nil:
			s.Linger = "unknown"
		case strings.Contains(out, "Linger=yes"):
			s.Linger = "yes"
		default:
			s.Linger = "no"
		}
	}
	return s
}
