package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/runtime"
)

// DockerState is why Docker can or cannot be used right now. The three
// problems are different and have different fixes.
type DockerState int

const (
	DockerReady    DockerState = iota
	DockerNoBinary             // the docker program is not installed
	DockerStopped              // installed, but the daemon does not answer
	DockerDenied               // the daemon answers but this user may not use its socket
)

// DockerStatus is the result of CheckDocker.
type DockerStatus struct {
	State  DockerState
	Detail string // one line from docker, for the log view
}

// DockerDocsURL is where a person is sent when agentctl has no command for
// their system.
const DockerDocsURL = "https://docs.docker.com/get-docker/"

// CheckDocker tells the three problems apart: no program, a daemon that does
// not answer, a socket this user may not use. It runs `docker version` only.
func CheckDocker(ctx context.Context) DockerStatus {
	bin := runtime.DockerBin()
	if _, err := exec.LookPath(bin); err != nil {
		return DockerStatus{State: DockerNoBinary, Detail: err.Error()}
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "version", "--format", "{{.Server.Version}}").CombinedOutput()
	if err == nil {
		return DockerStatus{State: DockerReady}
	}
	text := strings.TrimSpace(string(out))
	if i := strings.IndexByte(text, '\n'); i > 0 {
		text = text[:i]
	}
	if strings.Contains(strings.ToLower(text), "permission denied") {
		return DockerStatus{State: DockerDenied, Detail: text}
	}
	return DockerStatus{State: DockerStopped, Detail: text}
}

// DockerFix is what agentctl can offer for a Docker problem. Argv is run as
// it is, without a shell, in the user's terminal (so sudo can ask for the
// password). Argv empty means there is nothing to run: show Note and Docs.
type DockerFix struct {
	Problem string   // one plain sentence: "Docker is not installed."
	Title   string   // "Install Docker"
	Argv    []string // fixed, never built from user text
	Note    string   // what happens, and what to do next
	Docs    string   // the docs link when there is no command
	// Wait is whether to wait for the daemon after Argv finishes (not for a
	// permission fix, which needs a new login).
	Wait bool
}

// Display is the command as the user would type it.
func (f DockerFix) Display() string {
	parts := make([]string, len(f.Argv))
	for i, a := range f.Argv {
		parts[i] = a
		if a == "" || strings.ContainsAny(a, " \t") {
			parts[i] = `"` + a + `"`
		}
	}
	return strings.Join(parts, " ")
}

// FixEnv is what DockerFixFor looks at; a struct so tests can fake a system.
type FixEnv struct {
	GOOS     string
	LookPath func(string) (string, error)
	User     string
	Getenv   func(string) string
}

// SystemFixEnv is this machine.
func SystemFixEnv() FixEnv {
	name := ""
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	return FixEnv{GOOS: goruntime.GOOS, LookPath: exec.LookPath, User: name, Getenv: os.Getenv}
}

// DockerFixFor picks the fix for a state on a system. It never offers a
// download piped into a shell.
func DockerFixFor(s DockerState, e FixEnv) DockerFix {
	has := func(n string) bool { _, err := e.LookPath(n); return err == nil }
	docs := DockerFix{Docs: DockerDocsURL}
	switch s {
	case DockerNoBinary:
		docs.Problem, docs.Title = "Docker is not installed.", "Install Docker"
		docs.Note = "agentctl has no install command for this system. Install Docker from " + DockerDocsURL + ", start it, then press r."
		switch e.GOOS {
		case "darwin":
			if has("brew") {
				return DockerFix{Problem: docs.Problem, Title: docs.Title, Argv: []string{"brew", "install", "--cask", "docker"}, Wait: true,
					Note: "Installs Docker Desktop with Homebrew. Open it once from Applications to finish, then agentctl carries on."}
			}
		case "windows":
			if has("winget") {
				return DockerFix{Problem: docs.Problem, Title: docs.Title, Argv: []string{"winget", "install", "-e", "--id", "Docker.DockerDesktop"}, Wait: true,
					Note: "Installs Docker Desktop with winget. Start it afterwards, then agentctl carries on."}
			}
		case "linux":
			switch {
			case has("apt-get"):
				return DockerFix{Problem: docs.Problem, Title: docs.Title, Argv: []string{"sudo", "apt-get", "install", "-y", "docker.io"}, Wait: true,
					Note: "Installs Docker from your distribution with sudo. If it asks for a password, type it in the terminal."}
			case has("dnf"):
				return DockerFix{Problem: docs.Problem, Title: docs.Title, Argv: []string{"sudo", "dnf", "install", "-y", "moby-engine"}, Wait: true,
					Note: "Installs Docker from your distribution with sudo. If it asks for a password, type it in the terminal."}
			}
		}
		return docs
	case DockerStopped:
		base := DockerFix{Problem: "Docker is installed but not running.", Title: "Start Docker", Wait: true}
		switch e.GOOS {
		case "darwin":
			base.Argv = []string{"open", "-a", "Docker"}
			base.Note = "Opens Docker Desktop. agentctl waits for it to be ready (up to 2 minutes)."
		case "windows":
			pf := e.Getenv("ProgramFiles")
			if pf == "" {
				pf = `C:\Program Files`
			}
			// "start" returns at once: the program itself would not return until
			// Docker Desktop quits. Not tried on Windows yet.
			base.Argv = []string{"cmd", "/c", "start", "", pf + `\Docker\Docker\Docker Desktop.exe`}
			base.Note = "Starts Docker Desktop and returns; agentctl waits for it to be ready (up to 2 minutes). Not tried on Windows yet: if it does not start, open Docker Desktop yourself and press r."
		default:
			base.Argv = []string{"sudo", "systemctl", "start", "docker"}
			base.Note = "Starts the Docker service with sudo. If it asks for a password, type it in the terminal."
		}
		return base
	case DockerDenied:
		f := DockerFix{Problem: "Docker is running, but your user may not use it.", Title: "Let your user use Docker", Docs: DockerDocsURL}
		if e.GOOS == "linux" && e.User != "" && has("sudo") {
			f.Argv = []string{"sudo", "usermod", "-aG", "docker", e.User}
			f.Note = "Adds you to the docker group. Anyone in that group can take over this machine (it is as powerful as root), so only do it on your own computer. Then log out and in again (or run `newgrp docker`), start agentctl again, and press r."
			return f
		}
		f.Note = "Add your user to the docker group, log in again, then press r."
		return f
	}
	return DockerFix{}
}

// WaitForDocker polls until the daemon answers, up to timeout, or ctx is
// cancelled. every is the polling interval. It returns the last status.
func WaitForDocker(ctx context.Context, timeout, every time.Duration) DockerStatus {
	deadline := time.Now().Add(timeout)
	for {
		st := CheckDocker(ctx)
		if st.State == DockerReady || ctx.Err() != nil || !time.Now().Add(every).Before(deadline) {
			return st
		}
		select {
		case <-ctx.Done():
			return st
		case <-time.After(every):
		}
	}
}

// DockerProblemText is the one-sentence problem for a state.
func DockerProblemText(s DockerState) string {
	return DockerFixFor(s, FixEnv{GOOS: "linux", LookPath: func(string) (string, error) { return "", fmt.Errorf("none") }, Getenv: os.Getenv}).Problem
}
