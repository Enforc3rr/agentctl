package module

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// A connection fingerprint pins, on this machine, everything that decides
// where a credential goes or what runs for a connection: kubeconfig path,
// context, server URL, CA, exec command, gcloud path, API endpoints. Connect
// records it in Env.CacheDir (per machine, never in the shared agentctl.yaml)
// and every use recomputes and compares it, so a committed config change can
// never silently redirect a token or change what runs. Values are strings
// (paths, URLs, hashes of file contents), never secrets.

const fingerprintFile = "connection-fingerprints.json"

// Fingerprint maps a field name to its value.
type Fingerprint map[string]string

// HashBytes is the hex sha256 of b, for fingerprinting file contents.
func HashBytes(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func readFingerprints(cacheDir string) map[string]Fingerprint {
	m := map[string]Fingerprint{}
	if cacheDir == "" {
		return m
	}
	if b, err := os.ReadFile(filepath.Join(cacheDir, fingerprintFile)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func writeFingerprints(cacheDir string, m map[string]Fingerprint) error {
	if cacheDir == "" {
		return errors.New("no per-machine cache folder")
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(cacheDir, ".fingerprints-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(cacheDir, fingerprintFile))
}

// RecordFingerprint stores the fingerprint of a connection (atomic, 0600).
func RecordFingerprint(cacheDir, name string, fp Fingerprint) error {
	m := readFingerprints(cacheDir)
	m[name] = fp
	return writeFingerprints(cacheDir, m)
}

// DeleteFingerprint forgets a connection (Disconnect).
func DeleteFingerprint(cacheDir, name string) error {
	m := readFingerprints(cacheDir)
	if _, ok := m[name]; !ok {
		return nil
	}
	delete(m, name)
	return writeFingerprints(cacheDir, m)
}

// HasFingerprint reports whether the connection was connected on this machine.
func HasFingerprint(cacheDir, name string) bool {
	_, ok := readFingerprints(cacheDir)[name]
	return ok
}

// NotConnectedHere is appended to the Detail of a connection that has no
// fingerprint on this machine.
const NotConnectedHere = " · not connected on this machine: c to connect"

// CheckFingerprint compares fp with what Connect recorded. mod is the module
// name for the message ("kubernetes").
func CheckFingerprint(cacheDir, mod, name string, fp Fingerprint) error {
	rec, ok := readFingerprints(cacheDir)[name]
	if !ok {
		return fmt.Errorf("%s: connection %s was not connected on this machine; run agentctl module connect %s", mod, name, mod)
	}
	var changed []string
	for k, v := range fp {
		if rec[k] != v {
			changed = append(changed, k)
		}
	}
	for k := range rec {
		if _, ok := fp[k]; !ok {
			changed = append(changed, k)
		}
	}
	if len(changed) > 0 {
		sort.Strings(changed)
		return fmt.Errorf("%s: connection %s changed since you connected it on this machine (%s); run agentctl module connect %s again", mod, name, strings.Join(changed, ", "), mod)
	}
	return nil
}

// WorkspaceDir is the directory of the workspace agentctl.yaml: $AGENTCTL_WORKSPACE,
// else the nearest folder upwards from the working directory that holds one.
// Empty when there is none.
func WorkspaceDir() string {
	if d := os.Getenv("AGENTCTL_WORKSPACE"); d != "" {
		if a, err := filepath.Abs(d); err == nil {
			return a
		}
	}
	d, err := os.Getwd()
	if err != nil {
		return ""
	}
	for {
		if _, err := os.Stat(filepath.Join(d, "agentctl.yaml")); err == nil {
			return d
		}
		p := filepath.Dir(d)
		if p == d {
			return ""
		}
		d = p
	}
}

// InsideWorkspace reports whether path lies in the workspace directory,
// judged on the literal path and on the symlink-resolved one: either inside
// is enough, so neither a link out of the workspace nor a link into it hides
// a file.
func InsideWorkspace(path string) bool {
	ws := WorkspaceDir()
	if ws == "" {
		return false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return true
	}
	paths, roots := []string{abs}, []string{ws}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		paths = append(paths, r)
	}
	if r, err := filepath.EvalSymlinks(ws); err == nil {
		roots = append(roots, r)
	}
	for _, p := range paths {
		for _, root := range roots {
			if rel, err := filepath.Rel(root, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return true
			}
		}
	}
	return false
}

// ResolveCommand returns the absolute path of a command to run. A command
// with a path separator must be absolute; others are looked up on PATH
// (a relative PATH entry is refused). A command inside the workspace is
// refused: the repository must not decide what runs.
func ResolveCommand(cmd string) (string, error) {
	if cmd == "" {
		return "", errors.New("no command")
	}
	var abs string
	if strings.ContainsRune(cmd, filepath.Separator) || strings.ContainsRune(cmd, '/') {
		if !filepath.IsAbs(cmd) {
			return "", fmt.Errorf("command %q is a relative path: use an absolute path or a name on PATH", cmd)
		}
		abs = filepath.Clean(cmd)
		if _, err := os.Stat(abs); err != nil {
			return "", err
		}
	} else {
		p, err := exec.LookPath(cmd)
		if err != nil {
			return "", fmt.Errorf("command %q: %w", cmd, err)
		}
		if abs, err = filepath.Abs(p); err != nil {
			return "", err
		}
	}
	if InsideWorkspace(abs) {
		return "", fmt.Errorf("command %s is inside the workspace: the repository must not decide what runs", abs)
	}
	return abs, nil
}

// IsLoopbackURL reports whether the URL's host is localhost or a loopback IP.
func IsLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := u.Hostname()
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// FingerprintSnapshot is a copy of every recorded fingerprint of a module, so
// the host can undo what a Connect or Disconnect wrote when it must not stand
// (a re-check, or a config patch that was refused).
type FingerprintSnapshot map[string]Fingerprint

// SnapshotFingerprints copies the recorded fingerprints.
func SnapshotFingerprints(cacheDir string) FingerprintSnapshot {
	return FingerprintSnapshot(readFingerprints(cacheDir))
}

// RestoreFingerprints puts a snapshot back.
func RestoreFingerprints(cacheDir string, s FingerprintSnapshot) error {
	return writeFingerprints(cacheDir, map[string]Fingerprint(s))
}

// FingerprintOf returns the recorded fingerprint of a connection.
func (s FingerprintSnapshot) Of(name string) (Fingerprint, bool) {
	f, ok := s[name]
	return f, ok
}

// FingerprintDiff lists the fields (sorted) that differ between two fingerprints.
func FingerprintDiff(a, b Fingerprint) []string {
	var out []string
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			out = append(out, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
