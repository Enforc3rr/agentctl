package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/images"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/runtime"
)

// Managed agents in docker run `agentctl agent-run` inside the container (see
// docs/plans/0022-managed-agents-in-docker.md). The functions here hold the
// docker-specific rules: which image, whether the network listener is set, the
// provider key file, the agentctl binary and the mounts.

// ManagedImage is the image a managed agent of kind uses in docker: the one
// given (a custom image is never replaced), else the workspace default (byok),
// else the image agentctl generates for the kind and the tools its command
// sets need (see internal/images). The *images.Build is nil for an image
// agentctl does not build. The legacy agentctl/<kind>:local tag counts as
// "none given": that image is not trusted any more and a generated one takes
// its place, built when the agent starts.
func (a *App) ManagedImage(kind, image string, cmds []model.CommandRef) (string, *images.Build, error) {
	if image != "" && !images.IsManagedTag(kind, image) {
		return image, nil, nil
	}
	if kind == model.KindBYOK {
		if d := a.WS.Config.Runtime.DockerImage; d != "" {
			return d, nil, nil
		}
		return "", nil, errors.New("no docker image: pass --image or set runtime.docker_image")
	}
	if images.LegacyTag(kind) == "" {
		return "", nil, fmt.Errorf("no docker image for %s agents", kind)
	}
	b, err := a.ImageBuild(kind, cmds)
	if err != nil {
		return "", nil, err
	}
	return b.Tag, b, nil
}

// ManagedNeeds is what a managed docker agent still needs before it can
// start, which agentctl can set up itself.
type ManagedNeeds struct {
	Image    *images.Build // the image to build, nil when it is there or not agentctl's
	Listener bool          // control.listen is not set
}

// PreflightManaged checks, before anything is created or issued, that a managed
// agent could start: for a local one, the CLI on PATH and the key; for a docker
// one, the image (built here when it is missing, cancellable through a.Ctx,
// with progress to a.ImageProgress), the network listener and a stored key. It
// returns the supervisor's environment (local) or the provider key to put in a
// file (docker).
func (a *App) PreflightManaged(kind, runtimeType, image string, spec model.ManagedSpec, secrets map[string]string) (env map[string]string, key string, err error) {
	env, key, _, err = a.preflightManaged(kind, runtimeType, image, spec, secrets, true)
	return env, key, err
}

// preflightManaged is PreflightManaged; with ensure false it builds nothing
// and reports a missing image and listener in the needs instead of failing,
// which is what the planner shows as setup steps.
func (a *App) preflightManaged(kind, runtimeType, image string, spec model.ManagedSpec, secrets map[string]string, ensure bool) (env map[string]string, key string, needs ManagedNeeds, err error) {
	if runtimeType != "docker" {
		env, err = agentrun.Preflight(kind, spec, secrets)
		return env, "", needs, err
	}
	_, b, err := a.ManagedImage(kind, image, spec.Commands)
	if err != nil {
		return nil, "", needs, err
	}
	if b != nil {
		if ensure {
			ctx := a.Ctx
			if ctx == nil {
				ctx = context.Background()
			}
			if _, err := a.EnsureImage(ctx, b, a.ImageProgress); err != nil {
				return nil, "", needs, err
			}
		} else if err := a.CheckBuild(b); err != nil {
			var nb *ImageNotBuilt
			if !errors.As(err, &nb) {
				return nil, "", needs, err
			}
			needs.Image = b
		}
	}
	if control.ListenPort(a.WS.LiveControl().Listen) == 0 {
		if ensure {
			return nil, "", needs, errors.New("managed agents in docker need the network listener, because the supervisor inside the container reaches `agentctl serve` over TLS: run `agentctl config set control.listen :7443` and `agentctl serve` (see docs/remote-agents.md)")
		}
		needs.Listener = true
	}
	key, err = agentrun.DockerKey(kind, spec, secrets, a.claudeChoice())
	return nil, key, needs, err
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
		f = runtime.GitHubFetcher{CacheDir: downloadCacheDir()}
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

// fallbackUID is the non-root user containers run as when the operator is
// root and the working folder is root's too.
const fallbackUID = 65532

// containerUser is the uid:gid containers run as, on Linux only, so files in
// the working folder stay owned by the operator. A root operator never gets a
// root container: the owner of the working folder is used, or 65532. Elsewhere
// Docker Desktop maps ownership and the image's user is used.
func (a *App) containerUser(custom, agentDir string) (user string, uid, gid int, err error) {
	workdir := custom
	if workdir == "" {
		workdir = agentDir
	}
	if goruntime.GOOS != "linux" {
		return "", -1, -1, nil
	}
	if o := a.ContainerUser; o == "" {
		o = a.WS.Config.Runtime.ContainerUser
		a.ContainerUser = o
	}
	if o := a.ContainerUser; o != "" {
		us, gs, _ := strings.Cut(o, ":")
		u, e1 := strconv.Atoi(us)
		g, e2 := u, error(nil)
		if gs != "" {
			g, e2 = strconv.Atoi(gs)
		}
		if e1 != nil || e2 != nil || u < 1 || g < 0 {
			return "", 0, 0, fmt.Errorf("--container-user %q: use UID[:GID] with a non-root UID", o)
		}
		return fmt.Sprintf("%d:%d", u, g), u, g, nil
	}
	uid, gid = os.Getuid(), os.Getgid()
	if uid == 0 {
		uid, gid = fallbackUID, fallbackUID
		if u, g, ok := fileOwner(workdir); ok && u != 0 {
			uid, gid = u, g
		}
	}
	return fmt.Sprintf("%d:%d", uid, gid), uid, gid, nil
}

// secretDir is the per-start folder that holds only the provider key. It is
// outside the agent folder, which the container mounts read-write.
func (a *App) secretDir(agentID string) string { return a.WS.LocalPath("secrets", agentID) }

// writeSecret makes a fresh private folder with the key (0600) in it, owned by
// the container user when that is not the operator.
func (a *App) writeSecret(agentID, key string, uid, gid int) (string, error) {
	dir := a.secretDir(agentID)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f := filepath.Join(dir, agentrun.KeyFile)
	if err := control.WriteFileAtomic(f, []byte(key+"\n"), 0o600); err != nil {
		return "", err
	}
	if uid >= 0 && uid != os.Getuid() {
		for _, p := range []string{dir, f} {
			if err := os.Lchown(p, uid, gid); err != nil {
				return "", fmt.Errorf("give the secret folder to the container user: %w", err)
			}
		}
	}
	return dir, nil
}

// removeSecret deletes the agent's secret folder (RemoveAll does not follow links).
func (a *App) removeSecret(agentID string) { _ = os.RemoveAll(a.secretDir(agentID)) }

// StaleSecrets lists agents whose secret folder is left over: the agent is not
// running (a crash or reboot skipped the cleanup of `agent stop`).
func (a *App) StaleSecrets(st *model.State) []string {
	ents, err := os.ReadDir(a.WS.LocalPath("secrets"))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if ag, err := st.Agent(e.Name()); err != nil || ag.Status != model.StatusRunning {
			out = append(out, e.Name())
		}
	}
	return out
}

// startCleanup undoes what a failed start left: the token and the key file.
func (a *App) startCleanup(agentID, agentDir string) {
	a.revokeControl(agentID)
	a.endRenewalRun(agentID)
	_ = os.Remove(filepath.Join(agentDir, "credentials", control.TokenFile))
	a.removeSecret(agentID)
}

// checkImageName refuses an image that docker could read as an option or that
// holds whitespace or control characters.
func checkImageName(img string) error {
	if img == "" || strings.HasPrefix(img, "-") || strings.ContainsAny(img, " \t\r\n\x00") {
		return fmt.Errorf("image %q is not a valid image name", img)
	}
	return nil
}

// readOnlyRoot is whether a managed container gets a read-only root
// filesystem: runtime.read_only_root, else on for byok and off for the npm
// CLIs, which write outside the folders agentctl mounts.
func (a *App) readOnlyRoot(kind string) bool {
	if v := a.WS.Config.Runtime.ReadOnlyRoot; v != nil {
		return *v
	}
	return kind == model.KindBYOK
}

// downloadCacheDir is the user's cache folder for downloaded binaries:
// AGENTCTL_CACHE_DIR or the OS user cache folder, never a shared temp folder
// (empty when there is none, which makes a download fail with a clear error).
func downloadCacheDir() string {
	if d := os.Getenv("AGENTCTL_CACHE_DIR"); d != "" {
		return d
	}
	d, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "agentctl")
}
