package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	ReachUnknown                   // it could not be checked (no listener, a docker error, no curl in the image)
	ReachProblem                   // a container cannot reach it, and it is not the firewall: Problem says what and how to fix it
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
	// Cause is what a result that is not OK or Unknown was about; the only
	// reason besides the state that is ever kept in the file.
	Cause reachCause
}

// reachCause is the kind of a problem, kept in the result file instead of any
// text: whoever reads the file builds the words from it.
type reachCause int

const (
	causeNone reachCause = iota
	causeNoImage
	causeName
	causeTLS
	causeListener
	causeRootless
	causeDesktop
	causePodman
	causeNoServe
	causeOtherServe
	causeLast = causeOtherServe
)

// Blocked is whether a firewall keeps containers out.
func (r ReachCheck) Blocked() bool { return r.State == ReachBlocked }

// SkipNote is what continuing without chat means, one sentence.
const ReachSkipNote = "Continue without chat: the agent runs, and scheduled runs still work, but it cannot clock in or answer chat messages."

// reachProbe runs the container and returns curl's exit code. A variable so
// tests need no Docker.
var reachProbe = realReachProbe

func realReachProbe(ctx context.Context, image string, port int, caPEM []byte) (int, string, error) {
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

// validIface is what a bridge interface name may look like (the kernel allows
// 15 bytes): the name is printed in a command to copy, so nothing else passes.
var validIface = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,15}$`)

// bridgeIface is the interface of the default docker bridge network, the one a
// real agent runs on (it is started without --network): "docker0" unless the
// daemon names it otherwise; "" when the name is not a plain one. A variable
// for tests.
var bridgeIface = func() string {
	out, err := exec.Command(runtime.DockerBin(), "network", "inspect", "bridge", "--format", `{{index .Options "com.docker.network.bridge.name"}}`).Output()
	n := strings.TrimSpace(string(out))
	if err != nil || n == "" || n == "<no value>" {
		return "docker0"
	}
	if validIface.MatchString(n) {
		return n
	}
	return ""
}

// dockerFlavor names a container engine whose containers do not arrive on
// docker0 from the host's point of view ("rootless Docker", "Docker Desktop",
// "Podman"), "" for a normal Linux Docker. A firewall rule on docker0 is wrong
// there. A variable for tests.
var dockerFlavor = func() string {
	if goruntime.GOOS != "linux" {
		return "Docker Desktop"
	}
	if v, err := exec.Command(runtime.DockerBin(), "--version").Output(); err == nil && strings.Contains(strings.ToLower(string(v)), "podman") {
		return "Podman"
	}
	out, err := exec.Command(runtime.DockerBin(), "info", "--format", "{{json .SecurityOptions}} {{.OperatingSystem}}").Output()
	if err != nil {
		return ""
	}
	low := strings.ToLower(string(out))
	switch {
	case strings.Contains(low, "rootless"):
		return "rootless Docker"
	case strings.Contains(low, "docker desktop"):
		return "Docker Desktop"
	}
	return ""
}

// reachFix is the plain-words problem and the command for this machine, with
// the command that undoes it.
func reachFix(port int, iface string) (string, *FixIssue) {
	problem := "This machine's firewall blocks containers from reaching agentctl, so the agent could not chat with you or report in. "
	if !validIface.MatchString(iface) {
		p := problem + fmt.Sprintf("allow TCP port %d in from the docker bridge network (containers on this machine) in your firewall, then check again. Do not open it to your network.", port)
		return p, &FixIssue{Problem: p}
	}
	what := fmt.Sprintf("This opens TCP port %d for containers arriving on %s (the containers on this machine) and for nothing else: it is not opened to your network.", port, iface)
	switch firewall() {
	case "ufw":
		cmd := []string{"sudo", "ufw", "allow", "in", "on", iface, "to", "any", "port", strconv.Itoa(port), "proto", "tcp"}
		p := problem + what + " To take it back: sudo ufw delete allow in on " + iface + " to any port " + strconv.Itoa(port) + " proto tcp"
		return p, &FixIssue{Problem: p, Command: cmd}
	case "firewalld":
		sh := fmt.Sprintf("firewall-cmd --zone=docker --add-port=%d/tcp --permanent && firewall-cmd --reload", port)
		undo := fmt.Sprintf(`sudo sh -c "firewall-cmd --zone=docker --remove-port=%d/tcp --permanent && firewall-cmd --reload"`, port)
		p := problem + what + " (firewalld: the docker zone, which exists with firewalld 0.9 and newer when Docker is installed; if the command says the zone is not there, add the port to the zone that holds " + iface + "). To take it back: " + undo
		return p, &FixIssue{Problem: p, Command: []string{"sudo", "sh", "-c", sh}}
	}
	p := problem + fmt.Sprintf("No firewall tool was recognised here: allow TCP port %d in from %s (containers on this machine) in your firewall, then check again. Do not open it to your network.", port, iface)
	return p, &FixIssue{Problem: p}
}

type reachEntry struct {
	at    time.Time
	fails int // checks in a row that could not tell
	r     ReachCheck
}

var (
	reachMu    sync.Mutex
	reachCache = map[string]reachEntry{}
	// reachTTL is how long a result is kept for the same address and image.
	reachTTL = 10 * time.Minute
	// reachUnknownTTL is how long "could not tell" is kept: a few minutes, twice
	// as long after each repeat, so a slow Docker or an image without curl is
	// not tried at every start.
	reachUnknownTTL = 2 * time.Minute
)

func (e reachEntry) fresh(now time.Time) bool {
	ttl := reachTTL
	if e.r.State == ReachBlocked {
		ttl = reachBlockedTTL
	} else if e.r.State == ReachUnknown {
		ttl = reachUnknownTTL << min(e.fails-1, 3)
		if ttl > reachTTL {
			ttl = reachTTL
		}
	}
	return now.Sub(e.at) < ttl
}

// ResetReachCache forgets what this process found.
func ResetReachCache() {
	reachMu.Lock()
	reachCache = map[string]reachEntry{}
	reachMu.Unlock()
}

func (a *App) reachKey(listen, image string) string { return listen + "|" + image + "|" + a.WS.Dir }

func flavorCause(f string) reachCause {
	switch f {
	case "rootless Docker":
		return causeRootless
	case "Podman":
		return causePodman
	}
	return causeDesktop
}

// reachRec is a result as kept in the small file <workspace>/.agentctl/reach.json
// on this machine, so the agent's host process, the CLI, serve and the TUI see
// what another one found. An agent running on this machine can write the file,
// so it holds numbers only: no command, no sentence, no interface name. A reader
// checks every field and builds all words itself, from live values.
type reachRec struct {
	At     time.Time `json:"at"`
	Fails  int       `json:"fails,omitempty"`
	State  int       `json:"state"`
	Cause  int       `json:"cause,omitempty"`
	Listen string    `json:"listen"`
	Port   int       `json:"port"`
}

const (
	reachFileMaxAge = time.Hour // older records are dropped
	reachMaxFails   = 20
	// reachBlockedTTL is short: a rule the user just added should show at
	// once, and the background check is cheap.
	reachBlockedTTL = time.Minute
)

func (a *App) reachFile() string { return a.WS.LocalPath("reach.json") }

// readReachFile returns the records that pass every check for the live
// listener; the rest are dropped.
func (a *App) readReachFile() map[string]reachRec {
	m := map[string]reachRec{}
	b, err := os.ReadFile(a.reachFile())
	if err != nil || len(b) > 1<<20 {
		return m
	}
	var raw map[string]reachRec
	if json.Unmarshal(b, &raw) != nil {
		return m
	}
	listen := a.WS.LiveControl().Listen
	port := control.ListenPort(listen)
	now := time.Now()
	for k, v := range raw {
		switch {
		case port == 0 || v.Listen != listen || v.Port != port,
			!strings.HasPrefix(k, listen+"|"),
			v.State < int(ReachOK) || v.State > int(ReachProblem),
			v.Cause < int(causeNone) || v.Cause > int(causeLast),
			v.Fails < 0 || v.Fails > reachMaxFails,
			v.At.After(now.Add(time.Minute)) || now.Sub(v.At) > reachFileMaxAge:
			continue
		}
		m[k] = v
	}
	return m
}

// reachFromRec builds a result from a record: the words come from here and
// from live values, never from the file. There is no command: the one for this
// machine needs Docker (the bridge interface), which a start does not wait for,
// so the words point to `agentctl doctor`.
func reachFromRec(rec reachRec) ReachCheck {
	r := ReachCheck{State: ReachState(rec.State), Cause: reachCause(rec.Cause), Listen: rec.Listen, Port: rec.Port}
	switch r.State {
	case ReachBlocked:
		r.Problem = "This machine's firewall blocks containers from reaching agentctl, so the agent could not chat with you or report in. Run `agentctl doctor` for the command that fixes it."
	case ReachNoServe:
		if r.Cause == causeOtherServe {
			r.Problem = fmt.Sprintf("Another program, not agentctl serve, answers on %s.", r.Listen)
		} else {
			r.Problem = fmt.Sprintf("agentctl serve is not answering on %s: start it with `agentctl serve`, or the TUI does it for you.", r.Listen)
		}
	case ReachProblem:
		switch r.Cause {
		case causeNoImage:
			r.Problem = "The agent's sandbox image is not on this machine, so the check could not run: run `agentctl image build claude-code` (or codex), then check again."
		case causeName:
			r.Problem = "A container cannot find " + dockerHostName + " (it needs Docker 20.10 or newer on Linux): update Docker, then check again."
		case causeTLS:
			r.Problem = fmt.Sprintf("A container reaches %s but its certificate is not accepted for the name %s: add that name to control.tls_hosts, restart serve, then check again.", r.Listen, dockerHostName)
		case causeListener:
			r.Problem = fmt.Sprintf("agentctl serve listens on %s, which a container cannot reach: see `agentctl doctor`.", r.Listen)
		case causeRootless, causeDesktop, causePodman:
			r.Problem = fmt.Sprintf("A container cannot reach agentctl serve on %s although this machine can, and agentctl cannot name a firewall rule for this kind of Docker: see `agentctl doctor`.", r.Listen)
		default:
			r.Problem = "A container cannot reach agentctl serve: see `agentctl doctor`."
		}
	}
	return r
}

// reachGet is the kept result for key: this process's, else the file's.
func (a *App) reachGet(key string) (reachEntry, bool) {
	reachMu.Lock()
	e, ok := reachCache[key]
	reachMu.Unlock()
	if ok {
		return e, true
	}
	rec, ok := a.readReachFile()[key]
	if !ok {
		return reachEntry{}, false
	}
	return reachEntry{at: rec.At, fails: rec.Fails, r: reachFromRec(rec)}, true
}

func (a *App) writeReachFile(m map[string]reachRec) {
	if b, err := json.Marshal(m); err == nil {
		_ = control.WriteFileAtomic(a.reachFile(), b, 0o600) // best effort: the result is only a cache
	}
}

func (a *App) reachPut(key string, e reachEntry) {
	reachMu.Lock()
	reachCache[key] = e
	reachMu.Unlock()
	unlock, err := a.WS.LocalLock("reach.lock")
	if err != nil {
		return
	}
	defer unlock()
	m := a.readReachFile()
	m[key] = reachRec{At: e.at, Fails: e.fails, State: int(e.r.State), Cause: int(e.r.Cause), Listen: e.r.Listen, Port: e.r.Port}
	a.writeReachFile(m)
}

// ClearReachBlocked forgets a "blocked" result for the live listener, here and
// in the file: it is called when a Docker agent clocked in, which proves a
// container reaches serve now.
func (a *App) ClearReachBlocked() {
	listen := a.WS.LiveControl().Listen
	reachMu.Lock()
	for k, e := range reachCache {
		if e.r.State == ReachBlocked && strings.HasPrefix(k, listen+"|") {
			delete(reachCache, k)
		}
	}
	reachMu.Unlock()
	if _, err := os.Stat(a.reachFile()); err != nil {
		return
	}
	unlock, err := a.WS.LocalLock("reach.lock")
	if err != nil {
		return
	}
	defer unlock()
	m, changed := a.readReachFile(), false
	for k, v := range m {
		if v.State == int(ReachBlocked) {
			delete(m, k)
			changed = true
		}
	}
	if changed {
		a.writeReachFile(m)
	}
}

// ReachClockedIn is called for every heartbeat: when a Docker agent clocks in
// while a "blocked" result is kept, the result is cleared.
func (a *App) ReachClockedIn(agentID string) {
	if !a.reachBlockedKept() {
		return
	}
	st, err := a.Load()
	if err != nil {
		return
	}
	if ag, err := st.Agent(agentID); err == nil && ag.Runtime.Type == "docker" {
		a.ClearReachBlocked()
	}
}

func (a *App) reachBlockedKept() bool {
	listen := a.WS.LiveControl().Listen
	reachMu.Lock()
	for k, e := range reachCache {
		if e.r.State == ReachBlocked && strings.HasPrefix(k, listen+"|") {
			reachMu.Unlock()
			return true
		}
	}
	reachMu.Unlock()
	for _, v := range a.readReachFile() {
		if v.State == int(ReachBlocked) {
			return true
		}
	}
	return false
}

// CheckReach checks, with a throwaway container from image, that a container
// can reach `agentctl serve` through host.docker.internal. fresh skips the
// cache (the user pressed "check again"). It changes nothing but the cache.
func (a *App) CheckReach(ctx context.Context, image string, fresh bool) ReachCheck {
	listen := a.WS.LiveControl().Listen
	port := control.ListenPort(listen)
	if port == 0 {
		return ReachCheck{State: ReachUnknown, Detail: "there is no network listener (control.listen)"}
	}
	key := a.reachKey(listen, image)
	prev, had := a.reachGet(key)
	if had && !fresh && prev.fresh(time.Now()) {
		return prev.r
	}
	r := a.checkReach(ctx, image, listen, port)
	e := reachEntry{at: time.Now(), r: r}
	if r.State == ReachUnknown {
		e.fails = 1
		if had && prev.r.State == ReachUnknown {
			e.fails = prev.fails + 1
		}
	}
	a.reachPut(key, e)
	return r
}

// CachedReach is the last result for the listener and image, if a recent one is
// kept (by this process or another one of this workspace).
func (a *App) CachedReach(image string) (ReachCheck, bool) {
	e, ok := a.reachGet(a.reachKey(a.WS.LiveControl().Listen, image))
	return e.r, ok && e.fresh(time.Now())
}

// reachClass sorts a curl exit code from the check container.
type reachClass int

const (
	reachClassOther   reachClass = iota
	reachClassDone               // verified handshake
	reachClassNoCurl             // the image has no curl
	reachClassDocker             // docker itself failed (exit 125 and the like)
	reachClassName               // the name host.docker.internal did not resolve
	reachClassTLS                // something answered, the TLS check failed
	reachClassNoRoute            // connect timeout or refusal: a firewall, or nothing there
)

func classifyReach(code int, stderr string) reachClass {
	switch {
	case code == 126 || code == 127 || strings.Contains(stderr, "executable file not found"):
		return reachClassNoCurl
	case reachHandshakeDone(code):
		return reachClassDone
	case code == 125:
		return reachClassDocker
	case code == 6:
		return reachClassName
	case code == 35 || code == 51 || code == 58 || code == 59 || code == 60 || code == 77:
		return reachClassTLS
	case code == 7 || code == 28:
		return reachClassNoRoute
	}
	return reachClassOther
}

// listenProblem is a variable for tests.
var listenProblem = listenReachable

// listenReachable says whether a container can get to a listener on this
// address at all: loopback cannot be reached from a container, and nor can an
// address that is not the bridge's or a wildcard.
func listenReachable(listen string) string {
	if control.LoopbackOnly(listen) {
		return fmt.Sprintf("agentctl serve listens only on %s, which a container cannot reach (it is the container's own loopback). Set control.listen to the docker bridge address, or let the AI panel set it up for you.", listen)
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil || host == "" || host == "0.0.0.0" || host == "::" {
		return ""
	}
	if gw, err := dockerBridgeGateway(); err == nil && gw != "" && host != gw {
		return fmt.Sprintf("agentctl serve listens on %s, but containers reach this machine at %s: set control.listen to %s:PORT (or :PORT for every address), or let the AI panel set it up for you.", listen, gw, gw)
	}
	return ""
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
	switch classifyReach(code, stderr) {
	case reachClassDone:
		r.State = ReachOK
		return r
	case reachClassNoCurl:
		r.Detail = "the image has no curl, so the check could not run"
		return r
	case reachClassDocker:
		if strings.Contains(stderr, "Unable to find image") || strings.Contains(stderr, "No such image") {
			r.Cause = causeNoImage
			r.State, r.Problem = ReachProblem, "The agent's sandbox image is not on this machine, so the check could not run: run `agentctl image build claude-code` (or codex), then check again."
			return r
		}
		r.Detail = "docker could not start the check container: " + oneLine(strings.TrimSpace(stderr), 120)
		return r
	case reachClassName:
		r.Cause = causeName
		r.State, r.Problem = ReachProblem, "A container cannot find "+dockerHostName+" (it needs Docker 20.10 or newer on Linux): update Docker, then check again."
		return r
	case reachClassTLS:
		r.Cause = causeTLS
		r.State, r.Problem = ReachProblem, fmt.Sprintf("A container reaches %s but its certificate is not accepted for the name %s: add that name to control.tls_hosts (agentctl config set control.tls_hosts ...), restart serve, then check again.", listen, dockerHostName)
		return r
	case reachClassOther:
		r.Detail = fmt.Sprintf("the check failed in a way agentctl does not know (curl exit %d): %s", code, oneLine(strings.TrimSpace(stderr), 100))
		return r
	}
	// A connect timeout or a refusal. A firewall only when serve is up, bound to
	// an address a container can reach, and the host itself reaches it.
	if why := listenProblem(listen); why != "" {
		r.Cause = causeListener
		r.State, r.Problem = ReachProblem, why
		return r
	}
	switch probeServe(a, listen) {
	case serveOurs:
		if f := dockerFlavor(); f != "" {
			r.Cause = flavorCause(f)
			r.State, r.Problem = ReachProblem, fmt.Sprintf("A container on %s cannot reach agentctl serve on %s although this machine can. %s does not connect containers through docker0, so agentctl cannot name a firewall rule: look at what filters traffic to %s port %d, then check again.", f, listen, f, dockerHostName, port)
			return r
		}
		r.State, r.Iface = ReachBlocked, bridgeIface()
		if !validIface.MatchString(r.Iface) {
			r.Iface = ""
		}
		r.Problem, r.Fix = reachFix(port, r.Iface)
		if r.Fix != nil {
			r.Fix.Skip = ReachSkipNote
		}
	case serveOther:
		r.Cause = causeOtherServe
		r.State, r.Problem = ReachNoServe, fmt.Sprintf("Another program, not agentctl serve, answers on %s.", listen)
	default:
		r.Cause = causeNoServe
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
			from := "the docker bridge network"
			if r.Iface != "" {
				from = r.Iface
			}
			line += " Allow that port in from " + from + " (`agentctl doctor` has the details)"
		}
		return line
	case ReachNoServe:
		return "warning: " + r.Problem + " The agent cannot chat or report in until it does."
	case ReachProblem:
		return "warning: " + r.Problem + " Until then the agent cannot chat or report in (scheduled runs still work)."
	}
	return ""
}

// warnIfUnreachable prints one warning line after a docker agent started, from
// a result that is already kept; it never runs a check, so a start never waits
// for one. The check runs in the agent's host process (ProbeReach), and the
// next start, `agent list`, `agent show` and `agentctl doctor` see its result.
func (a *App) warnIfUnreachable(image string) {
	if r, ok := a.CachedReach(image); ok {
		if line := ReachWarning(r); line != "" {
			a.notice(line)
		}
	}
}

// ProbeReach checks in the background, for the agent's host process, when no
// recent result is kept. It returns at once when one is.
func (a *App) ProbeReach(ctx context.Context, agentID string) string {
	st, err := a.Load()
	if err != nil {
		return ""
	}
	ag, err := st.Agent(agentID)
	if err != nil || ag.Managed == nil || ag.Runtime.Type != "docker" || ag.Runtime.Image == "" {
		return ""
	}
	if _, ok := a.CachedReach(ag.Runtime.Image); ok {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	r := a.CheckReach(ctx, ag.Runtime.Image, false)
	if line := ReachWarning(r); line != "" {
		return line
	}
	return ""
}
