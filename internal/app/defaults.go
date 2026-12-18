package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"

	"github.com/Enforc3rr/agentctl/internal/control"
)

// The per-machine default connections: a JSON file holding, for each
// workspace, the connection name chosen for each module:
//
//	{"/home/me/infra": {"aws": "prod", "kubernetes": "staging"}}
//
// It lives outside the workspace (never in agentctl.yaml, which is shared)
// because everyone's local profiles and contexts differ. The key is the
// workspace's absolute path: a workspace has no id of its own.
type defaultsFile map[string]map[string]string

// DefaultsPath is where this machine's defaults are stored:
// $AGENTCTL_CONFIG_DIR/defaults.json, else $AGENTCTL_CACHE_DIR/defaults.json
// when set (so test recipes stay isolated), else
// os.UserConfigDir()/agentctl/defaults.json.
func DefaultsPath() string {
	if d := os.Getenv("AGENTCTL_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "defaults.json")
	}
	if d := os.Getenv("AGENTCTL_CACHE_DIR"); d != "" {
		return filepath.Join(d, "defaults.json")
	}
	d, err := os.UserConfigDir()
	if err != nil {
		d = os.TempDir()
	}
	return filepath.Join(d, "agentctl", "defaults.json")
}

func (a *App) workspaceKey() string {
	d := a.WS.Dir
	if abs, err := filepath.Abs(d); err == nil {
		d = abs
	}
	if r, err := filepath.EvalSymlinks(d); err == nil {
		d = r
	}
	return d
}

func readDefaults() (defaultsFile, error) {
	b, err := os.ReadFile(DefaultsPath())
	if errors.Is(err, os.ErrNotExist) {
		return defaultsFile{}, nil
	}
	if err != nil {
		return nil, err
	}
	var f defaultsFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, errors.New("defaults file " + DefaultsPath() + " is not valid JSON: " + err.Error())
	}
	if f == nil {
		f = defaultsFile{}
	}
	return f, nil
}

func writeDefaults(f defaultsFile) error {
	for ws, m := range f {
		if len(m) == 0 {
			delete(f, ws)
		}
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	p := DefaultsPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return control.WriteFileAtomic(p, append(b, '\n'), 0o600)
}

// storedDefault is the raw stored default of a module in this workspace
// (empty when none), without checking that it still exists.
func (a *App) storedDefault(mod string) string {
	f, err := readDefaults()
	if err != nil {
		return ""
	}
	return f[a.workspaceKey()][mod]
}

func (a *App) storeDefault(mod, name string) error {
	f, err := readDefaults()
	if err != nil {
		return err
	}
	key := a.workspaceKey()
	if name == "" {
		delete(f[key], mod)
	} else {
		if f[key] == nil {
			f[key] = map[string]string{}
		}
		f[key][mod] = name
	}
	return writeDefaults(f)
}

// DefaultModules lists the modules that have a stored default here, sorted
// (for tests and diagnostics).
func (a *App) defaultModules() []string {
	f, _ := readDefaults()
	var out []string
	for m := range f[a.workspaceKey()] {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}
