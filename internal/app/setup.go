package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// SetupInfo says why the TUI cannot open a workspace and starts its
// first-run wizard instead.
type SetupInfo struct {
	// Dir is the current folder (the wizard's default place for a workspace).
	Dir string
	// WorkspaceDir is set when a workspace exists in or above Dir but this
	// machine has no identity yet (a teammate's workspace).
	WorkspaceDir string
}

// DetectSetup decides whether openErr (the error of Open in folder wd) is one
// the wizard can fix: no workspace here, or a workspace without an identity.
// Any other error (a broken config, a bad AGENTCTL_WORKSPACE) is not.
func DetectSetup(openErr error, wd string) (SetupInfo, bool) {
	if openErr == nil {
		return SetupInfo{}, false
	}
	if errors.Is(openErr, workspace.ErrNoWorkspace) {
		return SetupInfo{Dir: wd}, true
	}
	if dir, err := workspace.Find(wd); err == nil {
		// Open reads the config before the identity, so if openErr is the
		// identity's own error the config was fine.
		if _, ierr := workspace.LoadIdentity(); ierr != nil && ierr.Error() == openErr.Error() {
			if p, perr := workspace.IdentityPath(); perr == nil {
				if _, serr := os.Stat(p); errors.Is(serr, os.ErrNotExist) && os.Getenv("AGENTCTL_IDENTITY") == "" {
					return SetupInfo{Dir: wd, WorkspaceDir: dir}, true
				}
			}
		}
	}
	return SetupInfo{}, false
}

// NewWorkspaceOpts are the answers of the first-run wizard.
type NewWorkspaceOpts struct {
	Dir     string // folder to create the workspace in
	Name    string // default: the folder name
	Member  string // your name in the team list, default $USER
	Runtime string // default runtime: local (default) or docker
	Image   string // default Docker image, only used with the docker runtime
}

// NewWorkspaceResult describes what CreateWorkspace did.
type NewWorkspaceResult struct {
	App             *App
	IdentityPath    string
	IdentityCreated bool
	PublicKey       string
	GitignoreErr    error
}

// CreateWorkspace is `agentctl init` for the wizard: it creates the identity
// if missing, then the workspace, then applies the runtime defaults.
func CreateWorkspace(ctx context.Context, o NewWorkspaceOpts) (*NewWorkspaceResult, error) {
	if o.Dir == "" {
		return nil, errors.New("folder is required")
	}
	if o.Runtime != "" && o.Runtime != "local" && o.Runtime != "docker" {
		return nil, fmt.Errorf("runtime must be local or docker, not %q", o.Runtime)
	}
	_, created, err := workspace.EnsureIdentity()
	if err != nil {
		return nil, err
	}
	ws, err := workspace.Init(o.Dir, o.Name, o.Member)
	if err != nil {
		return nil, err
	}
	if (o.Runtime != "" && o.Runtime != ws.Config.Runtime.Default) || (o.Image != "" && o.Image != ws.Config.Runtime.DockerImage) {
		err = ws.UpdateConfig(func(c *workspace.Config) error {
			if o.Runtime != "" {
				c.Runtime.Default = o.Runtime
			}
			if o.Image != "" {
				c.Runtime.DockerImage = o.Image
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("workspace created in %s but the runtime defaults were not saved: %w", ws.Dir, err)
		}
	}
	p, _ := workspace.IdentityPath()
	return &NewWorkspaceResult{
		App: &App{WS: ws, Ctx: ctx}, IdentityPath: p, IdentityCreated: created,
		PublicKey: ws.PublicKey(), GitignoreErr: ws.GitignoreErr,
	}, nil
}

// OpenAt opens the workspace in dir (not found by walking up from the
// current folder), for the wizard after it created or located one.
func OpenAt(ctx context.Context, dir string) (*App, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	ws, err := workspace.Open(abs)
	if err != nil {
		return nil, err
	}
	return &App{WS: ws, Ctx: ctx}, nil
}
