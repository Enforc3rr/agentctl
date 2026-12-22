package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/runtime"
)

// Container reach: a docker agent talks to `agentctl serve` through
// host.docker.internal. A firewall on the host (ufw on Ubuntu, firewalld) often
// drops that traffic: the agent starts, but it never clocks in and its chat is
// dead, and nothing says why. CheckReach starts a throwaway container from the
// agent's image, opens a TLS connection from it to the listener and checks the
// answer against this workspace's CA, so only our own serve passes.

// ReachState is the outcome of a check.
type ReachState int

const (
	ReachOK      ReachState = iota // a container reached our serve
	ReachBlocked                   // the host reaches serve, a container does not: a firewall
	ReachNoServe                   // nothing answers on the address, even from the host
	ReachUnknown                   // it could not be checked (no listener, no docker, no curl in the image)
)

// ReachCheck is what CheckReach found.
type ReachCheck struct {
	State  ReachState
	Listen string // control.listen
	Port   int
	Iface  string // the docker bridge interface a firewall rule is about
	// Problem is the plain-words problem and what the fix opens; "" when OK.
	Problem string
	// Fix is the command for this machine, nil when none is known.
	Fix *FixIssue
	// Detail is why the check could not tell (ReachUnknown).
	Detail string
}

// Blocked is whether a firewall keeps containers out.
func (r ReachCheck) Blocked() bool { return r.State == ReachBlocked }

// SkipNote is what continuing without chat means, one sentence.
const ReachSkipNote = "Continue without chat: the agent runs, and scheduled runs still work, but it cannot clock in or answer chat messages."

// reachProbe runs the container and returns curl's exit code. A variable so
// tests need no Docker.
var reachProbe = func(ctx context.Context, image string, port int, caPEM []byte) (int, string, error) {
	dir, err := os.MkdirTemp("", "agentctl-reach-")
	if err != nil {
		return 0, "", err
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0o755); err != nil {
		return 0, "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "ca.pem"), caPEM, 0o644); err != nil { // the CA is public
		return 0, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	args := []string{"run", "--rm", "--pull=never"}
	if goruntime.GOOS == "linux" { // the flags of a real agent (runtime.dockerRunArgs)
		args = append(args, "--add-host", dockerHostName+":host-gateway")
	}
	args = append(args, "-v", dir+":/reach:ro", "--entrypoint", "curl", "--", image,
		"-sS", "--max-time", "5", "--cacert", "/reach/ca.pem", "-o", "/dev/null",
		"https://"+dockerHostName+":"+strconv.Itoa(port)+"/")
	cmd := exec.CommandContext(ctx, runtime.DockerBin(), args...)
	var out strings.Builder
	cmd.Stderr = &out
	err = cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), out.String(), nil
	}
	if err != nil {
		return 0, out.String(), err
	}
	return 0, "", nil
}

// reachHandshakeDone: curl's exit codes after a TLS handshake that was verified
// against the CA: 0, an HTTP error (22), an empty reply or a closed connection
// (52, 56): serve speaks its own protocol, not HTTP.
func reachHandshakeDone(code int) bool {
	return code == 0 || code == 22 || code == 52 || code == 56
}

// firewall names the firewall that is on, "ufw", "firewalld" or "". A
// variable for tests.
var firewall = func() string {
	if _, err := exec.LookPath("ufw"); err == nil {
		if b, err := os.ReadFile("/etc/ufw/ufw.conf"); err == nil && strings.Contains(strings.ToLower(string(b)), "enabled=yes") {
			return "ufw"
		}
	}
	if p, err := exec.LookPath("firewall-cmd"); err == nil {
		if out, err := exec.Command(p, "--state").Output(); err == nil && strings.TrimSpace(string(out)) == "running" {
			return "firewalld"
		}
	}
	return ""
}

// bridgeIface is the docker bridge interface name ("docker0" by default). A
// variable for tests.
var bridgeIface = func() string {
	out, err := exec.Command(runtime.DockerBin(), "network", "inspect", "bridge", "--format", `{{index .Options "com.docker.network.bridge.name"}}`).Output()
	if n := strings.TrimSpace(string(out)); err == nil && n != "" && n != "<no value>" && !strings.ContainsAny(n, " \t\r\n/") {
		return n
	}
	return "docker0"
}

// reachFix is the plain-words problem and the command for this machine.
func reachFix(port int, iface string) (string, *FixIssue) {
	what := fmt.Sprintf("This opens TCP port %d for containers arriving on %s (the containers on this machine) and for nothing else: it is not opened to your network.", port, iface)
	problem := "This machine's firewall blocks containers from reaching agentctl, so the agent could not chat with you or report in. "
	switch firewall() {
	case "ufw":
		cmd := []string{"sudo", "ufw", "allow", "in", "on", iface, "to", "any", "port", strconv.Itoa(port), "proto", "tcp"}
		return problem + what, &FixIssue{Problem: problem + what, Command: cmd}
	case "firewalld":
		sh := fmt.Sprintf("firewall-cmd --zone=docker --add-port=%d/tcp --permanent && firewall-cmd --reload", port)
		return problem + what, &FixIssue{Problem: problem + what + " (firewalld: the docker zone, then a reload)", Command: []string{"sudo", "sh", "-c", sh}}
	}
	p := problem + fmt.Sprintf("No firewall tool was recognised here: allow TCP port %d in from %s (containers on this machine) in your firewall, then check again. Do not open it to your network.", port, iface)
	return p, &FixIssue{Problem: p}
}

type reachEntry struct {
	at time.Time
	r  ReachCheck
}

var (
	reachMu    sync.Mutex
	reachCache = map[string]reachEntry{}
	// reachTTL is how long a result is kept for the same address and image.
	reachTTL = 10 * time.Minute
)

// ResetReachCache forgets what was found (a fix was just applied).
func ResetReachCache() {
	reachMu.Lock()
	reachCache = map[string]reachEntry{}
	reachMu.Unlock()
}

// CheckReach checks, with a throwaway container from image, that a container
// can reach `agentctl serve` through host.docker.internal. fresh skips the
// cache (the user pressed "check again"). It changes nothing.
func (a *App) CheckReach(ctx context.Context, image string, fresh bool) ReachCheck {
	listen := a.WS.LiveControl().Listen
	port := control.ListenPort(listen)
	if port == 0 {
		return ReachCheck{State: ReachUnknown, Detail: "there is no network listener (control.listen)"}
	}
	key := listen + "|" + image + "|" + a.WS.Dir
	reachMu.Lock()
	if e, ok := reachCache[key]; ok && !fresh && time.Since(e.at) < reachTTL {
		reachMu.Unlock()
		return e.r
	}
	reachMu.Unlock()
	r := a.checkReach(ctx, image, listen, port)
	if r.State != ReachUnknown {
		reachMu.Lock()
		reachCache[key] = reachEntry{time.Now(), r}
		reachMu.Unlock()
	}
	return r
}

// CachedReach is the last result for the listener and image, if one is kept.
func (a *App) CachedReach(image string) (ReachCheck, bool) {
	listen := a.WS.LiveControl().Listen
	reachMu.Lock()
	defer reachMu.Unlock()
	e, ok := reachCache[listen+"|"+image+"|"+a.WS.Dir]
	return e.r, ok && time.Since(e.at) < reachTTL
}

func (a *App) checkReach(ctx context.Context, image, listen string, port int) ReachCheck {
	r := ReachCheck{State: ReachUnknown, Listen: listen, Port: port}
	if image == "" {
		r.Detail = "no sandbox image to start the check from"
		return r
	}
	caPEM, err := a.ControlCAPEM("")
	if err != nil {
		r.Detail = err.Error()
		return r
	}
	code, stderr, err := reachProbe(ctx, image, port, caPEM)
	if err != nil {
		r.Detail = "the check container could not be started: " + oneLine(err.Error(), 100)
		return r
	}
	if code == 126 || code == 127 || strings.Contains(stderr, "executable file not found") || strings.Contains(stderr, "no such file or directory") {
		r.Detail = "the image has no curl, so the check could not run"
		return r
	}
	if reachHandshakeDone(code) {
		r.State = ReachOK
		return r
	}
	// It failed. Is it the firewall, or does serve not answer at all?
	switch probeServe(a, listen) {
	case serveOurs:
		r.State, r.Iface = ReachBlocked, bridgeIface()
		r.Problem, r.Fix = reachFix(port, r.Iface)
		if r.Fix != nil {
			r.Fix.Skip = ReachSkipNote
		}
	case serveOther:
		r.State, r.Problem = ReachNoServe, fmt.Sprintf("Another program, not agentctl serve, answers on %s.", listen)
	default:
		r.State, r.Problem = ReachNoServe, fmt.Sprintf("agentctl serve is not answering on %s: start it with `agentctl serve`, or the TUI does it for you.", listen)
	}
	return r
}

// ReachWarning is the one line `agent start` prints when a check shows that a
// container cannot reach serve; "" when it can (or could not be checked). It
// never blocks a start.
func ReachWarning(r ReachCheck) string {
	switch r.State {
	case ReachBlocked:
		line := "warning: this machine's firewall blocks containers from reaching agentctl serve (port " + strconv.Itoa(r.Port) + "), so the agent cannot chat or report in; scheduled runs still work."
		if r.Fix != nil && len(r.Fix.Command) > 0 {
			line += " Fix: " + strings.Join(r.Fix.Command, " ") + " (`agentctl doctor` has the details)"
		} else {
			line += " Allow that port in from " + r.Iface + " (`agentctl doctor` has the details)"
		}
		return line
	case ReachNoServe:
		return "warning: " + r.Problem + " The agent cannot chat or report in until it does."
	}
	return ""
}


// warnIfUnreachable prints one warning line after a docker agent started when a
// container cannot reach serve. The result is cached for the address and image,
// the check is short, and nothing here can fail or delay a start for long.
func (a *App) warnIfUnreachable(image string) {
	ctx, cancel := context.WithTimeout(a.ctxOrBackgroundReach(), 20*time.Second)
	defer cancel()
	if line := ReachWarning(a.CheckReach(ctx, image, false)); line != "" {
		a.notice(line)
	}
}

func (a *App) ctxOrBackgroundReach() context.Context {
	if a.Ctx != nil {
		return a.Ctx
	}
	return context.Background()
}
