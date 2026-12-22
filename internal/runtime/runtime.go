// Package runtime starts and stops agents in their sandbox: a Docker
// container, a local process, or nothing at all ("none"). Entry points: Get
// (by name), the Runtime interface and Spec. It must not touch state, roles or
// credentials; the caller passes the final environment in Spec.
package runtime

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/Enforc3rr/agentctl/internal/safefs"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// ContainerCredDir is where the credentials folder is mounted in containers.
const ContainerCredDir = "/run/agentctl"

// CredDirVar is the placeholder modules use in env values for file paths.
const CredDirVar = "${AGENTCTL_CREDENTIALS_DIR}"

// Spec is what Start needs.
type Spec struct {
	Agent    *model.Agent
	AgentDir string            // per-agent folder (holds credentials/ and agent.log)
	Env      map[string]string // credentials env, with CredDirVar not yet expanded
	// HostGateway makes a docker container resolve host.docker.internal to
	// the host (an --add-host on Linux; Docker Desktop already does).
	HostGateway bool
	// Managed, if set, runs a managed agent's supervisor in the container (see
	// ManagedMounts). Docker only.
	Managed *ManagedMounts
}

// Container paths for managed agents in docker.
const (
	ContainerBinary    = "/opt/agentctl/agentctl"
	ContainerWorkdir   = "/work"
	containerAgentRoot = "/agentctl/agents"
	// StopTimeout is how long `docker stop` waits for the supervisor to
	// finish (its SIGTERM handling) before killing the container.
	StopTimeout = 10
)

// ContainerReadable is the fixed folder in a container under which granted
// transcript folders are bound, read-only, one per source agent name.
const ContainerReadable = "/agentctl/readable"

// ReadableMount is one granted transcripts folder: Host is the verified
// folder on the host, Name the source agent's name.
type ReadableMount struct{ Host, Name string }

// ContainerAgentDir is where a managed agent's folder is mounted.
func ContainerAgentDir(agentID string) string { return containerAgentRoot + "/" + agentID }

// ManagedMounts describes what a managed agent's container may see: its own
// folder (read-write), the credentials folder (read-only), the agentctl binary
// (read-only) and, if it is outside the agent folder, the working folder.
type ManagedMounts struct {
	Binary  string // host path of a Linux agentctl for the container's architecture
	Workdir string // host working folder to mount at ContainerWorkdir; "" when it is inside AgentDir
	User    string // "uid:gid" to run as; "" for the image's user
	Rules   string // host path of commands.json, mounted read-only over the file in the agent folder; "" when none
	Secret  string // host folder holding only the provider key file; mounted read-write
	// Readable are other agents' transcript folders this agent may read: each
	// is bound read-only at ContainerReadable/NAME. Only the transcripts
	// folder of one agent, never an agent folder (it holds tokens).
	Readable []ReadableMount
	// ReadOnly makes the root filesystem read-only (tmpfs /tmp).
	ReadOnly bool
}

// Runtime is a sandbox backend.
type Runtime interface {
	Name() string
	Available() error
	Start(s Spec) (handle string, err error)
	Stop(a *model.Agent) error
	Status(a *model.Agent) (string, error)
	Logs(a *model.Agent, agentDir string, w io.Writer) error
	// CredDir is the credentials folder path as the agent sees it.
	CredDir(agentDir string) string
}

// Get returns the runtime by name.
func Get(name string) (Runtime, error) {
	switch name {
	case "local", "":
		return Local{}, nil
	case "docker":
		return Docker{Bin: DockerBin()}, nil
	case "none":
		return None{}, nil
	case "remote":
		return Remote{}, nil
	}
	return nil, fmt.Errorf("unknown runtime %q (use local, docker, none or remote)", name)
}

// DockerBin is the docker CLI ($AGENTCTL_DOCKER or "docker").
func DockerBin() string {
	if b := os.Getenv("AGENTCTL_DOCKER"); b != "" {
		return b
	}
	return "docker"
}

// ExpandEnv replaces CredDirVar with dir in every value.
func ExpandEnv(env map[string]string, dir string) map[string]string {
	out := map[string]string{}
	for k, v := range env {
		out[k] = strings.ReplaceAll(v, CredDirVar, dir)
	}
	return out
}

// EnvList turns a map into sorted KEY=VALUE pairs.
func EnvList(env map[string]string) []string {
	var out []string
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// ---------- local ----------

// Local runs the agent as a detached local process.
type Local struct{}

func (Local) Name() string                   { return "local" }
func (Local) Available() error               { return nil }
func (Local) CredDir(agentDir string) string { return filepath.Join(agentDir, "credentials") }

func (l Local) Start(s Spec) (string, error) {
	a := s.Agent
	if len(a.Runtime.Command) == 0 {
		return "", errors.New("local agent has no command: set one with --cmd")
	}
	if st, _ := l.Status(a); st == model.StatusRunning {
		return "", fmt.Errorf("agent %s is already running (pid %s)", a.Name, strings.SplitN(a.Runtime.Handle, ":", 2)[0])
	}
	// The agent's folder can be written by the agent (a Docker agent mounts
	// it): never open agent.log by path, where a link could have been put.
	ad, err := safefs.Open(s.AgentDir)
	if err != nil {
		return "", err
	}
	logf, err := ad.OpenAppend("agent.log", 0o600)
	ad.Close()
	if err != nil {
		return "", fmt.Errorf("agent.log: %w", err)
	}
	defer logf.Close()
	cmd := exec.Command(a.Runtime.Command[0], a.Runtime.Command[1:]...)
	cmd.Dir = a.Runtime.Workdir
	env := AgentBaseEnv(os.Environ())
	env = append(env, EnvList(a.Runtime.Env)...)
	env = append(env, EnvList(ExpandEnv(s.Env, l.CredDir(s.AgentDir)))...)
	cmd.Env = env
	cmd.Stdout = logf
	cmd.Stderr = logf
	cmd.Stdin = nil
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return "", err
	}
	pid := cmd.Process.Pid
	// Reap the child if it exits while this process lives on (the TUI), so a
	// stopped agent never lingers as a zombie that still answers kill(0). On
	// macOS there is no zombie check, so without this Stop waits 5s.
	go func() { _ = cmd.Wait() }()
	// The handle carries the process start time where the OS exposes it, so a
	// recycled pid is never mistaken for the agent (and never signalled).
	if st := procStart(pid); st != "" {
		return strconv.Itoa(pid) + ":" + st, nil
	}
	return strconv.Itoa(pid), nil
}

// localPID returns the agent's pid if that exact process is still alive.
// verified is true only when the recorded start time matched, which is the
// only case where it is safe to signal the whole process group.
func localPID(handle string) (pid int, verified, ok bool) {
	p, start, _ := strings.Cut(handle, ":")
	pid, err := strconv.Atoi(p)
	if err != nil || pid <= 1 || !alive(pid) {
		return 0, false, false
	}
	if start != "" {
		if procStart(pid) != start {
			return 0, false, false // pid reused by another process
		}
		return pid, true, true
	}
	return pid, false, true
}

func (Local) Stop(a *model.Agent) error {
	pid, group, ok := localPID(a.Runtime.Handle)
	if !ok {
		return nil
	}
	if err := terminate(pid, group); err != nil {
		if !alive(pid) {
			return nil
		}
		return err
	}
	for i := 0; i < 50; i++ {
		if !alive(pid) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if alive(pid) {
		return kill(pid, group)
	}
	// Leader gone: make sure no group members linger.
	if group && groupAlive(pid) {
		_ = kill(pid, true)
	}
	return nil
}

func (Local) Status(a *model.Agent) (string, error) {
	if a.Runtime.Handle == "" {
		if a.Status == model.StatusRunning {
			return model.StatusExited, nil
		}
		if a.Status == "" {
			return model.StatusCreated, nil
		}
		return a.Status, nil
	}
	if _, _, ok := localPID(a.Runtime.Handle); ok {
		return model.StatusRunning, nil
	}
	if a.Status == model.StatusStopped {
		return model.StatusStopped, nil
	}
	return model.StatusExited, nil
}

func (Local) Logs(a *model.Agent, agentDir string, w io.Writer) error {
	d, err := safefs.Open(agentDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer d.Close()
	b, cut, err := d.ReadFile("agent.log", maxLogRead)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	_, err = w.Write(b)
	if err == nil && cut {
		_, err = fmt.Fprintf(w, "\n[... agent.log is longer than %d MiB: only the first part is shown]\n", maxLogRead>>20)
	}
	return err
}

// maxLogRead bounds what `agent logs` reads of agent.log.
const maxLogRead = 32 << 20

// ---------- docker ----------

// Docker runs the agent in a container, using the docker CLI.
type Docker struct{ Bin string }

func (Docker) Name() string          { return "docker" }
func (Docker) CredDir(string) string { return ContainerCredDir }
func containerName(a *model.Agent) string {
	return "agentctl-" + a.Name + "-" + strings.TrimPrefix(a.ID, "ag_")
}

func (d Docker) run(args ...string) (string, error) {
	cmd := exec.Command(d.Bin, args...)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("docker %s: %v: %s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

func (d Docker) Available() error {
	if _, err := exec.LookPath(d.Bin); err != nil {
		return fmt.Errorf("docker runtime needs the docker CLI on PATH: %w", err)
	}
	if _, err := d.run("version", "--format", "{{.Server.Version}}"); err != nil {
		return fmt.Errorf("docker daemon not reachable: %w", err)
	}
	return nil
}

func (d Docker) Start(s Spec) (string, error) {
	if err := d.Available(); err != nil {
		return "", err
	}
	a := s.Agent
	if st, _ := d.Status(a); st == model.StatusRunning {
		return "", fmt.Errorf("agent %s is already running (container %s)", a.Name, a.Runtime.Handle)
	}
	if a.Runtime.Image == "" {
		return "", errors.New("docker agent has no image: set one with --image")
	}
	name := containerName(a)
	// Remove an old stopped container with the same name.
	_, _ = d.run("rm", "-f", name)
	credDir := filepath.Join(s.AgentDir, "credentials")
	if err := os.MkdirAll(credDir, 0o700); err != nil {
		return "", err
	}
	// Pass env through an env-file so values never show in `ps`.
	envFile := filepath.Join(s.AgentDir, "docker.env")
	args, envBody, err := dockerRunArgs(s, name, credDir, envFile, goruntime.GOOS)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(envFile, []byte(envBody), 0o600); err != nil {
		return "", err
	}
	id, err := d.run(args...)
	_ = os.Remove(envFile) // docker read it at run time; don't leave tokens on disk
	if err != nil {
		return "", err
	}
	if len(id) > 12 {
		id = id[:12]
	}
	return id, nil
}

// dockerRunArgs builds the `docker run` arguments and the env-file contents
// for s. goos is the host OS (--add-host host-gateway is Linux only).
func dockerRunArgs(s Spec, name, credDir, envFile, goos string) (args []string, envBody string, err error) {
	a := s.Agent
	args = []string{"run", "-d", "--name", name,
		"--label", "agentctl.agent=" + a.ID,
		"--label", "agentctl.name=" + a.Name,
	}
	if s.Managed == nil {
		args = append(args, "--restart", "unless-stopped")
	} else {
		// No restart: the provider key can be read only once per start.
		args = append(args, "--restart", "no")
	}
	if m := s.Managed; m != nil {
		cdir := ContainerAgentDir(a.ID)
		if m.User != "" {
			args = append(args, "--user", m.User)
		}
		args = append(args, "--security-opt", "no-new-privileges", "--cap-drop", "ALL", "--pids-limit", "512")
		if m.ReadOnly {
			args = append(args, "--read-only", "--tmpfs", "/tmp")
		}
		for _, mt := range [][3]string{
			{s.AgentDir, cdir, "rw"},
			{credDir, cdir + "/credentials", "ro"}, // keep the rw agent mount from exposing credentials for writing
			{m.Binary, ContainerBinary, "ro"},
		} {
			a, err := mountArg(mt[0], mt[1], mt[2])
			if err != nil {
				return nil, "", err
			}
			args = append(args, a...)
		}
		if m.Rules != "" {
			a, err := mountArg(m.Rules, cdir+"/commands.json", "ro")
			if err != nil {
				return nil, "", err
			}
			args = append(args, a...)
		}
		if m.Secret != "" {
			a, err := mountArg(m.Secret, "/run/agentctl-secret", "rw")
			if err != nil {
				return nil, "", err
			}
			args = append(args, a...)
		}
		for _, r := range m.Readable {
			a, err := mountArg(r.Host, ContainerReadable+"/"+r.Name, "ro")
			if err != nil {
				return nil, "", err
			}
			args = append(args, a...)
		}
		if m.Workdir != "" {
			a, err := mountArg(m.Workdir, ContainerWorkdir, "rw")
			if err != nil {
				return nil, "", err
			}
			args = append(args, a...)
		}
	}
	args = append(args, "-v", credDir+":"+ContainerCredDir+":ro")
	if s.HostGateway && goos == "linux" {
		args = append(args, "--add-host", "host.docker.internal:host-gateway")
	}
	if a.Runtime.Workdir != "" {
		args = append(args, "-w", a.Runtime.Workdir)
	}
	env := map[string]string{}
	for k, v := range a.Runtime.Env {
		env[k] = v
	}
	for k, v := range ExpandEnv(s.Env, ContainerCredDir) {
		env[k] = v
	}
	var buf strings.Builder
	for _, kv := range EnvList(env) {
		if strings.ContainsAny(kv, "\n\r") {
			k, _, _ := strings.Cut(kv, "=")
			return nil, "", fmt.Errorf("value of %s contains a newline, which docker env-files cannot carry; use a file-based credential or a runtime other than docker", k)
		}
		buf.WriteString(kv + "\n")
	}
	if a.Runtime.Image == "" || strings.HasPrefix(a.Runtime.Image, "-") || strings.ContainsAny(a.Runtime.Image, " \t\r\n") {
		return nil, "", fmt.Errorf("image %q is not a valid image name", a.Runtime.Image)
	}
	args = append(args, "--env-file", envFile, "--", a.Runtime.Image)
	args = append(args, a.Runtime.Command...)
	return args, buf.String(), nil
}

// mountArg is a `-v` pair. The syntax cannot carry a colon in the host path.
func mountArg(src, dst, mode string) ([]string, error) {
	if strings.Contains(strings.TrimPrefix(src, filepath.VolumeName(src)), ":") {
		return nil, fmt.Errorf("cannot mount %s into a container: the path contains a colon", src)
	}
	return []string{"-v", src + ":" + dst + ":" + mode}, nil
}

func (d Docker) Stop(a *model.Agent) error {
	if a.Runtime.Handle == "" {
		return nil
	}
	// A graceful stop first, so a managed agent's supervisor handles SIGTERM.
	// The removal is tried even when the stop failed.
	var errs []error
	if _, err := d.run("stop", "-t", strconv.Itoa(StopTimeout), a.Runtime.Handle); err != nil && !noSuch(err) {
		errs = append(errs, err)
	}
	if _, err := d.run("rm", "-f", a.Runtime.Handle); err != nil && !noSuch(err) {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// ImageArch is the CPU architecture (amd64, arm64) of an image, falling back
// to the daemon's when the image is not pulled yet.
func (d Docker) ImageArch(image string) (string, error) {
	if out, err := d.run("image", "inspect", "--format", "{{.Architecture}}", image); err == nil && out != "" {
		return out, nil
	}
	out, err := d.run("version", "--format", "{{.Server.Arch}}")
	if err != nil || out == "" {
		return "", fmt.Errorf("cannot tell the container architecture: %v", err)
	}
	return out, nil
}

// HasProgram checks that a bare program name is on the PATH inside image (it
// starts a throwaway container with no network, running `sh -c 'command -v'`).
// The image needs a POSIX shell for this check; the agent itself never gets one
// from it. The program name must already be a bare name (module.CheckProgram).
func (d Docker) HasProgram(image, program string) error {
	out, err := d.run("run", "--rm", "--network", "none", "--entrypoint", "sh", image, "-c", `command -v -- "$1"`, "sh", program)
	if err != nil {
		return fmt.Errorf("%s was not found in the image %s (or the image has no sh to check with): the image must contain it: %v", program, image, err)
	}
	if !strings.HasPrefix(strings.TrimSpace(out), "/") {
		return fmt.Errorf("%s in the image %s is not a program file on PATH (got %q)", program, image, out)
	}
	return nil
}

func (d Docker) Status(a *model.Agent) (string, error) {
	if a.Runtime.Handle == "" {
		if a.Status == "" {
			return model.StatusCreated, nil
		}
		return a.Status, nil
	}
	out, err := d.run("inspect", "-f", "{{.State.Status}}", a.Runtime.Handle)
	if err != nil {
		if noSuchContainer(err) { // not "no such file" (a missing socket is an unreachable daemon)
			if a.Status == model.StatusStopped {
				return model.StatusStopped, nil
			}
			return model.StatusExited, nil
		}
		return model.StatusUnknown, err
	}
	switch out {
	case "running", "restarting":
		return model.StatusRunning, nil
	case "created":
		return model.StatusCreated, nil
	case "paused":
		return model.StatusPaused, nil // the owner paused it: not dead, not ours to remove
	case "removing":
		return model.StatusUnknown, nil // going away this moment: look again
	default: // exited, dead
		return model.StatusExited, nil
	}
}

func (d Docker) Logs(a *model.Agent, _ string, w io.Writer) error {
	if a.Runtime.Handle == "" {
		return nil
	}
	cmd := exec.Command(d.Bin, "logs", a.Runtime.Handle)
	cmd.Stdout = w
	cmd.Stderr = w
	return cmd.Run()
}

// ---------- none ----------

// None is for agents agentctl does not run (they run elsewhere and only
// fetch credentials with `agentctl creds`).
type None struct{}

func (None) Name() string                   { return "none" }
func (None) Available() error               { return nil }
func (None) CredDir(agentDir string) string { return filepath.Join(agentDir, "credentials") }
func (None) Start(Spec) (string, error) {
	return "", errors.New("this agent runs outside agentctl (runtime none): use `agentctl creds` or `agentctl run` instead")
}
func (None) Stop(*model.Agent) error { return nil }
func (None) Status(a *model.Agent) (string, error) {
	if a.Status == "" {
		return model.StatusCreated, nil
	}
	return a.Status, nil
}
func (None) Logs(*model.Agent, string, io.Writer) error { return nil }

// Remote is an agent on another machine that enrols with `agentctl agent
// enroll` and clocks in over the TLS listener. agentctl never starts or stops
// it; its liveness comes from heartbeats (see App.RefreshStatus).
type Remote struct{}

func (Remote) Name() string                   { return "remote" }
func (Remote) Available() error               { return nil }
func (Remote) CredDir(agentDir string) string { return filepath.Join(agentDir, "credentials") }
func (Remote) Start(Spec) (string, error)     { return "", errRemoteStartStop }
func (Remote) Stop(*model.Agent) error        { return errRemoteStartStop }
func (Remote) Status(a *model.Agent) (string, error) {
	if a.Status == "" {
		return model.StatusCreated, nil
	}
	return a.Status, nil
}
func (Remote) Logs(*model.Agent, string, io.Writer) error { return nil }

var errRemoteStartStop = errors.New("this agent runs on another machine (runtime remote): agentctl cannot start or stop it. Use `agentctl agent enroll NAME` to let it join and `agentctl agent revoke NAME` to cut its access")

// noSuch reports a docker "no such container/object" error (wording and case vary by version).
func noSuchContainer(err error) bool {
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "no such object") || strings.Contains(m, "no such container")
}

func noSuch(err error) bool { return strings.Contains(strings.ToLower(err.Error()), "no such") }

// AgentBaseEnv filters the operator's environment (KEY=VALUE pairs) down to an
// allowlist, so agents never inherit AGENTCTL_IDENTITY or unrelated cloud
// credentials (AWS_*, GITHUB_TOKEN, KUBECONFIG, ...). Agents get this plus
// their own Runtime.Env and the credentials issued to them.
func AgentBaseEnv(environ []string) []string {
	var out []string
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if ok && baseEnvAllowed(k) {
			out = append(out, kv)
		}
	}
	return out
}

func baseEnvAllowed(k string) bool {
	u := k
	if goruntime.GOOS == "windows" {
		u = strings.ToUpper(k) // Windows env names are case-insensitive ("Path")
	} else if strings.HasSuffix(strings.ToLower(k), "_proxy") {
		u = strings.ToUpper(k) // http_proxy and friends are lowercase by convention
	}
	switch u {
	case "PATH", "HOME", "USER", "LOGNAME", "SHELL", "LANG", "TERM", "TZ", "TMPDIR",
		"SSL_CERT_FILE", "SSL_CERT_DIR", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY",
		"XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME",
		// Windows essentials
		"SYSTEMROOT", "WINDIR", "COMSPEC", "PATHEXT", "USERPROFILE", "APPDATA", "LOCALAPPDATA",
		"TEMP", "TMP", "PROGRAMDATA", "PROGRAMFILES", "HOMEDRIVE", "HOMEPATH", "USERNAME":
		return true
	}
	return strings.HasPrefix(k, "LC_")
}
