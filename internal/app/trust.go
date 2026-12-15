package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// Plugins in <workspace>/modules/ come from the shared repo, so anyone with
// push access could plant one. They only run after this machine's user trusts
// them with `agentctl module trust NAME`, which records the file's SHA-256 in
// .agentctl/trusted-modules.json (not committed). If the file changes, it is
// untrusted again. Plugins on PATH were installed by the user and are trusted.

func (a *App) moduleDir() string { return filepath.Join(a.WS.Dir, "modules") }

func (a *App) trustPath() string { return a.WS.LocalPath("trusted-modules.json") }

func (a *App) loadTrust() map[string]string {
	out := map[string]string{}
	if data, err := os.ReadFile(a.trustPath()); err == nil {
		_ = json.Unmarshal(data, &out)
	}
	return out
}

func fileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (a *App) inWorkspace(e *module.External) bool {
	rel, err := filepath.Rel(a.moduleDir(), e.Path())
	return err == nil && !strings.HasPrefix(rel, "..")
}

// trusted reports whether a discovered plugin may run.
func (a *App) trusted(e *module.External, trust map[string]string) bool {
	if !a.inWorkspace(e) {
		return true
	}
	h, err := fileHash(e.Path())
	return err == nil && trust[e.Path()] == h
}

// externals returns discovered plugins, wrapping untrusted workspace ones.
func (a *App) externals() []module.Module {
	trust := a.loadTrust()
	var out []module.Module
	for _, e := range module.Discover(a.moduleDir()) {
		if a.trusted(e, trust) {
			out = append(out, a.cachedPlugin(e))
		} else {
			out = append(out, untrusted{name: e.Name(), path: e.Path()})
		}
	}
	return out
}

// TrustModule marks a workspace plugin as safe to run on this machine.
func (a *App) TrustModule(name string) (string, error) { return a.TrustModuleHash(name, "") }

// TrustModuleHash is TrustModule that refuses if the file no longer has the
// hash the user was shown (want; empty skips the check).
func (a *App) TrustModuleHash(name, want string) (string, error) {
	for _, e := range module.Discover(a.moduleDir()) {
		if e.Name() != name || !a.inWorkspace(e) {
			continue
		}
		h, err := fileHash(e.Path())
		if err != nil {
			return "", err
		}
		if want != "" && h != want {
			return "", fmt.Errorf("plugin %s changed since you looked at it (sha256 %s): review it again", name, h[:16])
		}
		trust := a.loadTrust()
		trust[e.Path()] = h
		data, _ := json.MarshalIndent(trust, "", "  ")
		if err := os.MkdirAll(a.WS.LocalPath(), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(a.trustPath(), data, 0o600); err != nil {
			return "", err
		}
		return h, nil
	}
	return "", fmt.Errorf("no plugin %q in %s", name, a.moduleDir())
}

// untrusted stands in for a workspace plugin that has not been trusted.
type untrusted struct{ name, path string }

func (u untrusted) Name() string { return u.name }

func (u untrusted) err() error {
	return fmt.Errorf("plugin %s (%s) is not trusted on this machine: read it, then run `agentctl module trust %s`", u.name, u.path, u.name)
}

func (u untrusted) Info() module.Info {
	return module.Info{Name: u.name, Description: "UNTRUSTED workspace plugin: review it, then run `agentctl module trust " + u.name + "`", External: true, Path: u.path}
}
func (u untrusted) ValidateRole(*module.Env, map[string]any) error { return u.err() }
func (u untrusted) Catalog(*module.Env, string) ([]module.Permission, error) {
	return nil, u.err()
}
func (u untrusted) Bind(*module.Env, module.Target, bool) ([]module.Change, map[string]string, error) {
	return nil, nil, u.err()
}
func (u untrusted) Unbind(*module.Env, module.Target, bool) ([]module.Change, error) {
	return nil, u.err()
}
func (u untrusted) Credentials(*module.Env, module.Target) (*module.Credentials, error) {
	return nil, u.err()
}
func (u untrusted) Effective(*module.Env, module.Target) ([]string, error) { return nil, u.err() }

// Plugins lists discovered plugins without running them: untrusted workspace
// plugins are wrapped (see IsUntrusted). Used by `agentctl doctor`.
func (a *App) Plugins() []module.Module { return a.externals() }

// IsUntrusted reports whether m is a workspace plugin this machine has not trusted.
func IsUntrusted(m module.Module) bool {
	_, ok := m.(untrusted)
	return ok
}

// PluginInfo describes a plugin found in the workspace modules folder.
type PluginInfo struct {
	Name    string
	Path    string
	SHA256  string // current hash of the file ("" if unreadable)
	Trusted bool
	InWork  bool // in <workspace>/modules (needs trust); PATH plugins always run
}

// PluginInfos lists discovered plugins with the hash that trusting would pin.
func (a *App) PluginInfos() []PluginInfo {
	trust := a.loadTrust()
	var out []PluginInfo
	for _, e := range module.Discover(a.moduleDir()) {
		h, _ := fileHash(e.Path())
		out = append(out, PluginInfo{Name: e.Name(), Path: e.Path(), SHA256: h, InWork: a.inWorkspace(e), Trusted: a.trusted(e, trust)})
	}
	return out
}
