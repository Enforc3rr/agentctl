// Package workspace finds, loads and saves an agentctl workspace: a folder with
// agentctl.yaml (plain config, safe to commit), state.age (the encrypted
// state) and .agentctl/ (local files and lock files). Entry points: Find, Init,
// Open; Workspace.Load, Save and Update (the locked read-modify-write), and
// LocalLock for named lock files. It must not know about modules, agents'
// behaviour or the terminal.
package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
	"filippo.io/age/armor"
	"gopkg.in/yaml.v3"

	"github.com/Enforc3rr/agentctl/internal/model"
)

const (
	ConfigFile = "agentctl.yaml"
	StateFile  = "state.age"
	LocalDir   = ".agentctl" // per-machine data: agent dirs, logs, lock. Not committed.
)

// Recipient is a team member who can decrypt the state.
type Recipient struct {
	Name string `yaml:"name" json:"name"`
	Key  string `yaml:"key" json:"key"`
}

// RuntimeConfig holds runtime defaults.
type RuntimeConfig struct {
	Default     string `yaml:"default,omitempty" json:"default,omitempty"`           // local | docker
	DockerImage string `yaml:"docker_image,omitempty" json:"docker_image,omitempty"` // default image for docker agents
	// AgentctlBinary is a Linux agentctl for managed agents in docker
	// (otherwise this binary or a cached release is used).
	AgentctlBinary string `yaml:"agentctl_binary,omitempty" json:"agentctl_binary,omitempty"`
	// ReadOnlyRoot sets --read-only for managed containers (default: byok yes,
	// claude-code and codex no).
	// ContainerUser is "UID[:GID]" for managed containers (default: the operator, or a non-root user).
	ContainerUser string `yaml:"container_user,omitempty" json:"container_user,omitempty"`
	ReadOnlyRoot  *bool  `yaml:"read_only_root,omitempty" json:"read_only_root,omitempty"`
}

// ClockInConfig holds clock-in (heartbeat) settings.
type ClockInConfig struct {
	Interval   string `yaml:"interval,omitempty" json:"interval,omitempty"`       // expected heartbeat interval, e.g. 30s
	TokenGrace string `yaml:"token_grace,omitempty" json:"token_grace,omitempty"` // how long a rotated-out control token still works, e.g. 10m
}

// IntervalDuration is the expected heartbeat interval (default 30s).
func (c ClockInConfig) IntervalDuration() time.Duration {
	if d, err := time.ParseDuration(c.Interval); err == nil && d > 0 {
		return d
	}
	return DefaultHeartbeatInterval
}

// DefaultTokenGrace is used when clock_in.token_grace is not set.
const DefaultTokenGrace = 10 * time.Minute

// GraceDuration is how long a rotated-out control token keeps working.
func (c ClockInConfig) GraceDuration() time.Duration {
	if d, err := time.ParseDuration(c.TokenGrace); err == nil && d > 0 {
		return d
	}
	return DefaultTokenGrace
}

// LiveClockIn re-reads only the clock-in settings from agentctl.yaml, for
// long-running processes; on a read error it returns the ones loaded at open.
func (w *Workspace) LiveClockIn() ClockInConfig {
	if cfg, err := readConfig(w.Dir); err == nil {
		return cfg.ClockIn
	}
	return w.Config.ClockIn
}

// TUIConfig holds settings of the terminal UI.
type TUIConfig struct {
	// Serve is the policy for the control server while the TUI is open:
	// auto (start it in the TUI process when none runs, ask on quit if agents
	// run), off (never start it), background (start it, and on quit hand it
	// to a detached `agentctl serve` without asking when agents run).
	Serve string `yaml:"serve,omitempty" json:"serve,omitempty"`
	// Animations is "on" (default) or "off": fades and slides in the TUI.
	// AGENTCTL_NO_ANIMATION=1 turns them off as well.
	Animations string `yaml:"animations,omitempty" json:"animations,omitempty"`
}

// AnimationsOn is tui.animations with the default (on) applied.
func (c TUIConfig) AnimationsOn() bool { return c.Animations != "off" }

// TUI serve policies.
const (
	ServeAuto       = "auto"
	ServeOff        = "off"
	ServeBackground = "background"
)

// ServePolicy is tui.serve with the default (auto) applied.
func (c TUIConfig) ServePolicy() string {
	switch c.Serve {
	case ServeOff, ServeBackground:
		return c.Serve
	}
	return ServeAuto
}

// ControlConfig holds the opt-in network listener of `agentctl serve`.
//
// It is a per-machine decision, so it lives in .agentctl/control.json (never
// committed), not in agentctl.yaml: pulling a teammate's config must not be
// able to open a port on your machine. A `control` section found in
// agentctl.yaml is ignored (IgnoredControl reports it).
type ControlConfig struct {
	Listen   string   `yaml:"listen,omitempty" json:"listen,omitempty"`       // e.g. ":7443"; empty means no network listener
	TLSHosts []string `yaml:"tls_hosts,omitempty" json:"tls_hosts,omitempty"` // extra names for the server certificate
	TLSCert  string   `yaml:"tls_cert,omitempty" json:"tls_cert,omitempty"`   // bring-your-own certificate (PEM path)
	TLSKey   string   `yaml:"tls_key,omitempty" json:"tls_key,omitempty"`
	TLSCA    string   `yaml:"tls_ca,omitempty" json:"tls_ca,omitempty"` // the CA that signed it; pinned by clients and given to docker agents
}

// ControlFile is the per-machine listener setting.
const ControlFile = "control.json"

// LiveControl reads the per-machine control settings (an unreadable or
// missing file means no listener).
func (w *Workspace) LiveControl() ControlConfig {
	var c ControlConfig
	if b, err := os.ReadFile(w.LocalPath(ControlFile)); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	return c
}

// UpdateControl changes the per-machine control settings under a lock.
func (w *Workspace) UpdateControl(f func(*ControlConfig) error) error {
	unlock, err := w.LocalLock("control-config.lock")
	if err != nil {
		return err
	}
	defer unlock()
	c := w.LiveControl()
	if err := f(&c); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(w.LocalPath(), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), w.LocalPath(ControlFile))
}

// IgnoredControl reports a `control` section in the committed agentctl.yaml,
// which is not honoured.
func (w *Workspace) IgnoredControl() bool {
	cfg := w.Config
	if c, err := readConfig(w.Dir); err == nil {
		cfg = c
	}
	c := cfg.Control
	return c.Listen != "" || len(c.TLSHosts) > 0 || c.TLSCert != "" || c.TLSKey != "" || c.TLSCA != ""
}

// DefaultHeartbeatInterval is used when clock_in.interval is not set.
const DefaultHeartbeatInterval = 30 * time.Second

// Config is agentctl.yaml.
type Config struct {
	Version    int                       `yaml:"version" json:"version"`
	Name       string                    `yaml:"name" json:"name"`
	Recipients []Recipient               `yaml:"recipients" json:"recipients"`
	Runtime    RuntimeConfig             `yaml:"runtime,omitempty" json:"runtime"`
	ClockIn    ClockInConfig             `yaml:"clock_in,omitempty" json:"clock_in"`
	Control    ControlConfig             `yaml:"control,omitempty" json:"control"`
	TUI        TUIConfig                 `yaml:"tui,omitempty" json:"tui"`
	Modules    map[string]map[string]any `yaml:"modules,omitempty" json:"modules"`
}

// Workspace is a loaded workspace.
type Workspace struct {
	Dir      string
	Config   *Config
	identity *age.X25519Identity
	// OnWarn, if set, receives integrity warnings (state rollback, recipient
	// list changes). Each distinct message is delivered once per Workspace.
	OnWarn func(string)
	// GitignoreErr is set by Init when .agentctl/ could not be added to
	// .gitignore (the workspace itself was created).
	GitignoreErr error
	warned       map[string]bool
}

func (w *Workspace) warn(msg string) {
	if w.OnWarn == nil || w.warned[msg] {
		return
	}
	if w.warned == nil {
		w.warned = map[string]bool{}
	}
	w.warned[msg] = true
	w.OnWarn(msg)
}

// Warn delivers msg to OnWarn, once per distinct message.
func (w *Workspace) Warn(msg string) { w.warn(msg) }

func (w *Workspace) recipientsHash() string {
	var parts []string
	for _, r := range w.Config.Recipients {
		parts = append(parts, r.Key)
	}
	sort.Strings(parts)
	h := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(h[:])
}

func (w *Workspace) readLocal(name string) string {
	b, _ := os.ReadFile(w.LocalPath(name))
	return strings.TrimSpace(string(b))
}

func (w *Workspace) writeLocal(name, val string) {
	if os.MkdirAll(w.LocalPath(), 0o700) == nil {
		_ = os.WriteFile(w.LocalPath(name), []byte(val+"\n"), 0o600)
	}
}

// checkIntegrity compares what this machine last saw (.agentctl/last-revision,
// .agentctl/recipients-hash) with what was just loaded. age does not
// authenticate the writer, so this is a tripwire, not a guarantee.
func (w *Workspace) checkIntegrity(st *model.State) {
	if last, err := strconv.ParseInt(w.readLocal("last-revision"), 10, 64); err == nil {
		if st.Revision < last {
			w.warn(fmt.Sprintf("WARNING: %s revision %d is older than %d, which this machine saw before: the state may have been rolled back. Check git history.", StateFile, st.Revision, last))
		} else if st.Revision > last {
			w.writeLocal("last-revision", strconv.FormatInt(st.Revision, 10))
		}
	} else {
		w.writeLocal("last-revision", strconv.FormatInt(st.Revision, 10))
	}
	cur := w.recipientsHash()
	if prev := w.readLocal("recipients-hash"); prev != "" && prev != cur {
		w.warn(fmt.Sprintf("WARNING: the recipient list in %s changed since this machine last saw it. Anyone listed can decrypt all secrets; review the change.", ConfigFile))
	}
	w.writeLocal("recipients-hash", cur)
}

// IdentityPath returns where this user's age identity lives.
func IdentityPath() (string, error) {
	if p := os.Getenv("AGENTCTL_IDENTITY_FILE"); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "agentctl", "identity.txt"), nil
}

// ErrNoIdentity is wrapped by LoadIdentity when this machine has no identity file.
var ErrNoIdentity = errors.New("no identity")

type noIdentityError struct{ path string }

func (e *noIdentityError) Error() string {
	return fmt.Sprintf("no identity at %s: run `agentctl init` or `agentctl keygen`", e.path)
}
func (e *noIdentityError) Is(t error) bool { return t == ErrNoIdentity }

// LoadIdentity reads the user's identity from AGENTCTL_IDENTITY or the identity file.
func LoadIdentity() (*age.X25519Identity, error) {
	if raw := strings.TrimSpace(os.Getenv("AGENTCTL_IDENTITY")); raw != "" {
		return age.ParseX25519Identity(raw)
	}
	p, err := IdentityPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, &noIdentityError{p}
		}
		return nil, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "AGE-SECRET-KEY-") {
			return age.ParseX25519Identity(line)
		}
	}
	return nil, fmt.Errorf("%s holds no AGE-SECRET-KEY line", p)
}

// beforeIdentityWrite is a test seam for the window between the existence
// check and the link into place.
var beforeIdentityWrite func()

// identityWarn reports a repaired identity file; tests replace it.
var identityWarn = func(msg string) { fmt.Fprintln(os.Stderr, msg) }

// EnsureIdentity loads the identity, creating one if none exists.
// It returns the identity and whether it was created.
//
// The key is written to a temp file next to the target, synced, and then
// hard-linked into place: the identity file never exists half-written, and if
// a concurrent first run linked first, theirs is kept. An empty file (left by
// an older version that crashed between create and write) is replaced.
func EnsureIdentity() (*age.X25519Identity, bool, error) {
	id, err := LoadIdentity()
	if err == nil {
		return id, false, nil
	}
	if os.Getenv("AGENTCTL_IDENTITY") != "" {
		return nil, false, err
	}
	p, perr := IdentityPath()
	if perr != nil {
		return nil, false, perr
	}
	replaceEmpty := false
	if data, rerr := os.ReadFile(p); rerr == nil {
		if len(strings.TrimSpace(string(data))) != 0 {
			return nil, false, err // file exists but is broken: don't overwrite it
		}
		replaceEmpty = true
	}
	id, err = age.GenerateX25519Identity()
	if err != nil {
		return nil, false, err
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, err
	}
	content := fmt.Sprintf("# agentctl identity. Keep this secret.\n# public key: %s\n%s\n", id.Recipient(), id)
	tmp, err := os.CreateTemp(dir, ".identity-*")
	if err != nil {
		return nil, false, err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return nil, false, err
	}
	_, werr := tmp.WriteString(content)
	if werr == nil {
		werr = tmp.Sync()
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return nil, false, werr
	}
	if beforeIdentityWrite != nil {
		beforeIdentityWrite()
	}
	if replaceEmpty {
		identityWarn(fmt.Sprintf("warning: %s was empty (an earlier run was interrupted); creating a new identity", p))
		if err := os.Rename(tmp.Name(), p); err != nil {
			return nil, false, err
		}
		return id, true, nil
	}
	if err := os.Link(tmp.Name(), p); err != nil {
		if errors.Is(err, os.ErrExist) {
			existing, lerr := LoadIdentity() // another run won
			return existing, false, lerr
		}
		return nil, false, err
	}
	return id, true, nil
}

// ErrNoWorkspace is what Find returns when no agentctl.yaml is found.
var ErrNoWorkspace = errors.New("no agentctl workspace here or in any parent folder: run `agentctl init`")

// Find walks up from start looking for agentctl.yaml. AGENTCTL_WORKSPACE overrides.
func Find(start string) (string, error) {
	if w := os.Getenv("AGENTCTL_WORKSPACE"); w != "" {
		if _, err := os.Stat(filepath.Join(w, ConfigFile)); err != nil {
			return "", fmt.Errorf("AGENTCTL_WORKSPACE=%s has no %s", w, ConfigFile)
		}
		return filepath.Abs(w)
	}
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, ConfigFile)); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", ErrNoWorkspace
		}
		dir = parent
	}
}

// CheckInit reports why a workspace cannot be created in dir, without
// changing anything (so a caller can validate before creating an identity).
func CheckInit(dir string) error {
	if fi, err := os.Stat(dir); err == nil && !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	if _, err := os.Stat(filepath.Join(dir, ConfigFile)); err == nil {
		return fmt.Errorf("%s already exists in %s", ConfigFile, dir)
	}
	if _, err := os.Stat(filepath.Join(dir, StateFile)); err == nil {
		return fmt.Errorf("%s exists without %s; restore %s from git instead of re-initialising", StateFile, ConfigFile, ConfigFile)
	}
	return nil
}

// Init creates a workspace in dir with the current user as the only recipient.
func Init(dir, name, member string) (*Workspace, error) {
	if err := CheckInit(dir); err != nil {
		return nil, err
	}
	id, _, err := EnsureIdentity()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if name == "" {
		name = filepath.Base(abs)
	}
	if member == "" {
		member = DefaultUser()
	}
	cfg := &Config{
		Version:    1,
		Name:       name,
		Recipients: []Recipient{{Name: member, Key: id.Recipient().String()}},
		Runtime:    RuntimeConfig{Default: "local", DockerImage: "alpine:3"},
		Modules:    map[string]map[string]any{},
	}
	ws := &Workspace{Dir: abs, Config: cfg, identity: id}
	if err := ws.SaveConfig(); err != nil {
		return nil, err
	}
	if err := ws.Save(model.New()); err != nil {
		return nil, err
	}
	if err := ensureLocalDirIgnored(filepath.Join(abs, ".gitignore")); err != nil {
		ws.GitignoreErr = err
	}
	return ws, nil
}

// localDirPatterns are the .gitignore lines that name the local folder.
var localDirPatterns = []string{LocalDir, LocalDir + "/", "/" + LocalDir, "/" + LocalDir + "/", LocalDir + "/*", "**/" + LocalDir, "**/" + LocalDir + "/"}

// localDirIgnored reports whether .gitignore content ignores .agentctl/. As in
// git, the last matching line decides, so a later "!.agentctl/" un-ignores it.
func localDirIgnored(content string) bool {
	ignored := false
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		neg := strings.HasPrefix(line, "!")
		pat := strings.TrimPrefix(line, "!")
		for _, p := range localDirPatterns {
			if pat == p {
				ignored = !neg
				break
			}
		}
	}
	return ignored
}

// ensureLocalDirIgnored makes sure .agentctl/ (credentials, logs) is ignored
// by the .gitignore at path, creating the file or appending to an existing
// one (keeping its CRLF or LF line endings), so initialising inside an
// existing repo never leaves credentials committable.
func ensureLocalDirIgnored(path string) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if localDirIgnored(string(data)) {
		return nil
	}
	nl := "\n"
	if strings.Contains(string(data), "\r\n") {
		nl = "\r\n"
	}
	add := LocalDir + "/" + nl
	if len(data) > 0 && !strings.HasSuffix(string(data), "\n") {
		add = nl + add
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(add); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Open loads the workspace at dir (found with Find) and the user's identity.
func Open(dir string) (*Workspace, error) {
	cfg, err := readConfig(dir)
	if err != nil {
		return nil, err
	}
	id, err := LoadIdentity()
	if err != nil {
		return nil, err
	}
	return &Workspace{Dir: dir, Config: cfg, identity: id}, nil
}

func readConfig(dir string) (*Config, error) {
	data, err := os.ReadFile(filepath.Join(dir, ConfigFile))
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", ConfigFile, err)
	}
	if cfg.Modules == nil {
		cfg.Modules = map[string]map[string]any{}
	}
	return &cfg, nil
}

// UpdateConfig edits agentctl.yaml under the workspace lock: it re-reads the
// file (so a concurrent edit is not lost), runs fn, then saves. On any error
// the in-memory config is reloaded from disk.
func (w *Workspace) UpdateConfig(fn func(*Config) error) error {
	unlock, err := w.lock()
	if err != nil {
		return err
	}
	defer unlock()
	return w.updateConfigLocked(func(c *Config) error { return fn(c) }, nil)
}

// UpdateConfigState edits the config and the state together under the lock.
// The config is written first and restored if saving the state fails, so the
// two never end up out of step.
func (w *Workspace) UpdateConfigState(fn func(*Config, *model.State) error) error {
	unlock, err := w.lock()
	if err != nil {
		return err
	}
	defer unlock()
	st, err := w.Load()
	if err != nil {
		return err
	}
	return w.updateConfigLocked(func(c *Config) error { return fn(c, st) }, st)
}

func (w *Workspace) updateConfigLocked(fn func(*Config) error, st *model.State) error {
	path := filepath.Join(w.Dir, ConfigFile)
	old, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	cfg, err := readConfig(w.Dir)
	if err != nil {
		return err
	}
	prev := w.Config
	w.Config = cfg
	fail := func(err error) error {
		w.Config = prev
		return err
	}
	if err := fn(cfg); err != nil {
		return fail(err)
	}
	if err := w.SaveConfig(); err != nil {
		return fail(err)
	}
	if st != nil {
		if err := w.Save(st); err != nil {
			_ = atomicWrite(path, old, 0o644)
			return fail(err)
		}
	}
	return nil
}

// PublicKey is the current user's age public key.
func (w *Workspace) PublicKey() string { return w.identity.Recipient().String() }

// Actor is the name used in the audit log: the recipient name matching this identity.
func (w *Workspace) Actor() string {
	pk := w.PublicKey()
	for _, r := range w.Config.Recipients {
		if r.Key == pk {
			return r.Name
		}
	}
	return DefaultUser()
}

// DefaultUser guesses a display name for the current user.
func DefaultUser() string {
	if u := os.Getenv("AGENTCTL_USER"); u != "" {
		return u
	}
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return "unknown"
}

// SaveConfig writes agentctl.yaml.
func (w *Workspace) SaveConfig() error {
	var buf bytes.Buffer
	buf.WriteString("# agentctl workspace config. Safe to commit: holds no secrets.\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(w.Config); err != nil {
		return err
	}
	return atomicWrite(filepath.Join(w.Dir, ConfigFile), buf.Bytes(), 0o644)
}

// ModuleConfig returns modules.<name> from the config (never nil).
func (w *Workspace) ModuleConfig(name string) map[string]any {
	if c, ok := w.Config.Modules[name]; ok && c != nil {
		return c
	}
	return map[string]any{}
}

// LocalPath returns a path under the per-machine .agentctl folder.
func (w *Workspace) LocalPath(parts ...string) string {
	return filepath.Join(append([]string{w.Dir, LocalDir}, parts...)...)
}

// HeartbeatInterval is the expected time between an agent's heartbeats.
func (w *Workspace) HeartbeatInterval() time.Duration {
	return w.Config.ClockIn.IntervalDuration()
}

// LockFile takes an exclusive cross-process lock on the file at path (created
// when missing), for files outside a workspace.
func LockFile(path string) (func(), error) { return lockFile(path) }

// LocalLock takes an exclusive cross-process lock on a file under .agentctl,
// for per-machine files written by more than one process.
func (w *Workspace) LocalLock(name string) (func(), error) {
	if err := os.MkdirAll(w.LocalPath(), 0o700); err != nil {
		return nil, err
	}
	return lockFile(w.LocalPath(name))
}

// TryLocalLock is LocalLock without waiting: ok is false if another process
// holds the lock (not supported on Windows, where it always succeeds).
func (w *Workspace) TryLocalLock(name string) (unlock func(), ok bool, err error) {
	if err := os.MkdirAll(w.LocalPath(), 0o700); err != nil {
		return nil, false, err
	}
	return tryLockFile(w.LocalPath(name))
}

// AgentDir returns (and creates) the per-machine folder for an agent.
func (w *Workspace) AgentDir(agentID string) (string, error) {
	d := w.LocalPath("agents", agentID)
	return d, os.MkdirAll(d, 0o700)
}

// Load decrypts the state.
func (w *Workspace) Load() (*model.State, error) {
	f, err := os.Open(filepath.Join(w.Dir, StateFile))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r, err := age.Decrypt(armor.NewReader(f), w.identity)
	if err != nil {
		return nil, fmt.Errorf("decrypt %s: %w (is your key %s a recipient? ask a teammate to run `agentctl team add`)", StateFile, err, w.PublicKey())
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	st := model.New()
	if err := yaml.Unmarshal(data, st); err != nil {
		return nil, fmt.Errorf("parse state: %w", err)
	}
	if st.Version > model.StateVersion {
		return nil, fmt.Errorf("%s was written by a newer agentctl (state format %d, this build knows %d): upgrade agentctl", StateFile, st.Version, model.StateVersion)
	}
	if st.Secrets == nil {
		st.Secrets = map[string]string{}
	}
	// age encrypts but does not authenticate the writer: anyone who can push
	// to the repo could craft a state. Reject ids that would escape local paths.
	if err := st.Validate(); err != nil {
		return nil, fmt.Errorf("state %s is invalid: %w", StateFile, err)
	}
	w.checkIntegrity(st)
	return st, nil
}

// Save encrypts the state to every recipient in the config.
func (w *Workspace) Save(st *model.State) error {
	if len(w.Config.Recipients) == 0 {
		return errors.New("no recipients in agentctl.yaml: nobody could decrypt the state")
	}
	var recips []age.Recipient
	for _, r := range w.Config.Recipients {
		rc, err := age.ParseX25519Recipient(r.Key)
		if err != nil {
			return fmt.Errorf("recipient %s: %w", r.Name, err)
		}
		recips = append(recips, rc)
	}
	st.Revision++
	st.Version = st.FormatVersion()
	plain, err := yaml.Marshal(st)
	if err != nil {
		st.Revision--
		return err
	}
	var buf bytes.Buffer
	aw := armor.NewWriter(&buf)
	ew, err := age.Encrypt(aw, recips...)
	if err != nil {
		return err
	}
	if _, err := ew.Write(plain); err != nil {
		return err
	}
	if err := ew.Close(); err != nil {
		return err
	}
	if err := aw.Close(); err != nil {
		return err
	}
	if err := atomicWrite(filepath.Join(w.Dir, StateFile), buf.Bytes(), 0o600); err != nil {
		return err
	}
	w.writeLocal("last-revision", strconv.FormatInt(st.Revision, 10))
	w.writeLocal("recipients-hash", w.recipientsHash())
	return nil
}

// Update locks the workspace, loads the state, runs fn, and saves if fn succeeds.
func (w *Workspace) Update(fn func(*model.State) error) error {
	unlock, err := w.lock()
	if err != nil {
		return err
	}
	defer unlock()
	st, err := w.Load()
	if err != nil {
		return err
	}
	if err := fn(st); err != nil {
		// Save anyway if fn recorded partial progress? No: fn is responsible
		// for returning nil after recording partial changes it wants kept.
		return err
	}
	return w.Save(st)
}

// ErrBusy is returned by UpdateWithin when the workspace lock stays taken.
var ErrBusy = errors.New("workspace is busy")

// UpdateWithin is Update that gives up with ErrBusy if the workspace lock
// is not free within wait, so a caller that must not queue (the control
// server) fails fast instead.
func (w *Workspace) UpdateWithin(wait time.Duration, fn func(*model.State) error) error {
	if err := os.MkdirAll(w.LocalPath(), 0o700); err != nil {
		return err
	}
	deadline := time.Now().Add(wait)
	var unlock func()
	for {
		u, ok, err := tryLockFile(w.LocalPath("state.lock"))
		if err != nil {
			return err
		}
		if ok {
			unlock = u
			break
		}
		if time.Now().After(deadline) {
			return ErrBusy
		}
		time.Sleep(25 * time.Millisecond)
	}
	defer unlock()
	st, err := w.Load()
	if err != nil {
		return err
	}
	if err := fn(st); err != nil {
		return err
	}
	return w.Save(st)
}

func (w *Workspace) lock() (func(), error) {
	if err := os.MkdirAll(w.LocalPath(), 0o700); err != nil {
		return nil, err
	}
	return lockFile(w.LocalPath("state.lock"))
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
