package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/runtime"
)

// Managed agents in docker run `agentctl agent-run` inside the container (see
// docs/plans/0022-managed-agents-in-docker.md). The functions here hold the
// docker-specific rules: which image, whether the network listener is set, the
// provider key file, the agentctl binary and the mounts.

// ManagedImage is the image a managed agent of kind uses in docker: the one
// given, else (byok only) the workspace default. claude-code and codex need an
// image with their CLI installed, so there is no default for them.
func (a *App) ManagedImage(kind, image string) (string, error) {
	if image != "" {
		return image, nil
	}
	if kind == model.KindBYOK {
		if d := a.WS.Config.Runtime.DockerImage; d != "" {
			return d, nil
		}
		return "", errors.New("no docker image: pass --image or set runtime.docker_image")
	}
	dir := map[string]string{model.KindClaudeCode: "claude-code", model.KindCodex: "codex"}[kind]
	return "", fmt.Errorf("%s agents in docker need --image with the %s CLI installed (an example Dockerfile is in examples/docker/%s of the agentctl repository; see docs/managed-agents.md)", kind, kind, dir)
}

// PreflightManaged checks, before anything is created or issued, that a managed
// agent could start: for a local one, the CLI on PATH and the key; for a docker
// one, the image, the network listener and a stored key. It returns the
// supervisor's environment (local) or the provider key to put in a file (docker).
func (a *App) PreflightManaged(kind, runtimeType, image string, spec model.ManagedSpec, secrets map[string]string) (env map[string]string, key string, err error) {
	if runtimeType != "docker" {
		env, err = agentrun.Preflight(kind, spec, secrets)
		return env, "", err
	}
	if _, err = a.ManagedImage(kind, image); err != nil {
		return nil, "", err
	}
	if control.ListenPort(a.WS.LiveControl().Listen) == 0 {
		return nil, "", errors.New("managed agents in docker need the network listener, because the supervisor inside the container reaches `agentctl serve` over TLS: run `agentctl config set control.listen :7443` and `agentctl serve` (see docs/remote-agents.md)")
	}
	key, err = agentrun.DockerKey(kind, spec, secrets)
	return nil, key, err
}

// agentBinary picks the Linux agentctl for the container of ag.
func (a *App) agentBinary(d runtime.Docker, image string) (path, source string, err error) {
	arch, err := d.ImageArch(image)
	if err != nil {
		return "", "", err
	}
	return a.binarySelector().Select(arch)
}

func (a *App) binarySelector() runtime.BinarySelector {
	f := a.Fetcher
	if f == nil {
		f = runtime.GitHubFetcher{CacheDir: userCacheDir()}
	}
	over := a.AgentctlBinary
	if over == "" {
		over = a.WS.Config.Runtime.AgentctlBinary
	}
	return runtime.BinarySelector{Override: over, Version: a.Version, Executable: Executable, Fetcher: f}
}

// BinaryInfo describes where a docker managed agent's agentctl would come from,
// for `doctor`, without downloading anything.
func (a *App) BinaryInfo() string {
	sel := a.binarySelector()
	switch {
	case sel.Override != "":
		return "override " + sel.Override
	case goruntime.GOOS == "linux":
		return "this executable if it is a static Linux build for the image's architecture, else a cached release"
	case sel.Version == "" || sel.Version == "dev":
		return ""
	}
	return "cached release " + sel.Version + " (downloaded and verified on first use)"
}

// containerUser is the uid:gid containers run as, on Linux only, so files in
// the working folder stay owned by the operator. Elsewhere Docker Desktop maps
// ownership and the image's user is used.
func containerUser() string {
	if goruntime.GOOS != "linux" {
		return ""
	}
	return fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())
}

// writeKeyFile puts the provider key in the credentials folder (0600) for the
// supervisor in the container to read.
func writeKeyFile(credDir, key string) error {
	return control.WriteFileAtomic(filepath.Join(credDir, agentrun.KeyFile), []byte(key+"\n"), 0o600)
}

// startCleanup undoes what a failed start left: the token and the key file.
func (a *App) startCleanup(agentID, agentDir string) {
	a.revokeControl(agentID)
	_ = os.Remove(filepath.Join(agentDir, "credentials", control.TokenFile))
	_ = os.Remove(filepath.Join(agentDir, "credentials", agentrun.KeyFile))
}
