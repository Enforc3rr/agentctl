// Package control is the clock-in channel between agents and `agentctl serve`:
// per-agent tokens, the heartbeat store, a Unix-socket server and its client.
package control

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// TokenFile is the credentials-folder file that holds an agent's control token.
const TokenFile = "control-token"

// maxSocketPath is a safe limit for a Unix socket path: macOS allows 103
// bytes, Linux 107.
const maxSocketPath = 100

// NewToken returns a random 32-byte token, hex encoded.
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// HashToken is the SHA-256 (hex) of a token; only this is ever stored.
func HashToken(tok string) string {
	h := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(h[:])
}

// Tokens is the per-machine map of agent id to token hash.
type Tokens struct {
	Path string
	// Lock, if set, serialises writers across processes.
	Lock func() (func(), error)
	mu   sync.Mutex
}

func (t *Tokens) load() (map[string]string, error) {
	m := map[string]string{}
	data, err := os.ReadFile(t.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return m, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", t.Path, err)
	}
	if m == nil { // the file held `null`
		m = map[string]string{}
	}
	return m, nil
}

func (t *Tokens) update(fn func(map[string]string)) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.Lock != nil {
		unlock, err := t.Lock()
		if err != nil {
			return err
		}
		defer unlock()
	}
	m, err := t.load()
	if err != nil {
		m = map[string]string{} // empty or garbage: start over; every old token stops working
	}
	fn(m)
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(t.Path, data, 0o600)
}

// Set records tok as the only valid token of agentID.
func (t *Tokens) Set(agentID, tok string) error {
	h := HashToken(tok)
	return t.update(func(m map[string]string) { m[agentID] = h })
}

// Remove revokes the agent's token.
func (t *Tokens) Remove(agentID string) error {
	return t.update(func(m map[string]string) { delete(m, agentID) })
}

// Verify returns the agent a token belongs to. Hashes are compared in
// constant time.
func (t *Tokens) Verify(tok string) (string, bool) {
	if tok == "" {
		return "", false
	}
	m, err := t.load()
	if err != nil {
		return "", false
	}
	h := []byte(HashToken(tok))
	var found string
	ok := 0
	for id, stored := range m {
		if subtle.ConstantTimeCompare(h, []byte(stored)) == 1 {
			found = id
			ok = 1
		}
	}
	return found, ok == 1
}

// atomicWrite writes data to a temp file in the same folder, then renames.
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
	if err := tmp.Sync(); err != nil {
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

// CheckSocketPath returns a clear error if path is too long for a Unix socket.
func CheckSocketPath(path string) error {
	if len(path) > maxSocketPath {
		return fmt.Errorf("control socket path is too long (%d bytes, limit about %d): %s\nmove the workspace to a shorter path", len(path), maxSocketPath, path)
	}
	return nil
}

// URL renders a socket path as AGENTCTL_CONTROL_URL.
func URL(sock string) string {
	p := filepath.ToSlash(sock)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // Windows drive path: unix:///C:/dir/control.sock
	}
	return "unix://" + p
}

// SocketFromURL parses AGENTCTL_CONTROL_URL back into a socket path.
func SocketFromURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "unix" || u.Host != "" || u.Path == "" {
		return "", fmt.Errorf("unsupported control URL %q (want unix:///absolute/path/control.sock)", raw)
	}
	p := u.Path
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p), nil
}
