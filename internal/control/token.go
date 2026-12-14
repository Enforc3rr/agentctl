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
	"time"
)

// TokenFile is the credentials-folder file that holds an agent's control token.
const TokenFile = "control-token"

// TokenFileEnv names the env var that holds the path of the token file.
const TokenFileEnv = "AGENTCTL_AGENT_TOKEN_FILE"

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

// DefaultGrace is how long a rotated-out token keeps working.
const DefaultGrace = 10 * time.Minute

// oldHash is a replaced token hash that still verifies until Expires.
type oldHash struct {
	Hash    string    `json:"hash"`
	Expires time.Time `json:"expires"`
}

// tokenRec is one agent's entry: the current hash and rotated-out hashes in
// their grace period. On disk it is a bare string (the format before
// rotation existed) when there are no old hashes, else an object.
type tokenRec struct {
	Hash string    `json:"hash"`
	Old  []oldHash `json:"old,omitempty"`
}

func (r tokenRec) MarshalJSON() ([]byte, error) {
	if len(r.Old) == 0 {
		return json.Marshal(r.Hash)
	}
	type plain tokenRec
	return json.Marshal(plain(r))
}

func (r *tokenRec) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*r = tokenRec{Hash: s}
		return nil
	}
	type plain tokenRec
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*r = tokenRec(p)
	return nil
}

// Tokens is the per-machine map of agent id to token hashes.
type Tokens struct {
	Path string
	// Lock, if set, serialises writers across processes.
	Lock func() (func(), error)
	Now  func() time.Time // injectable clock; nil means time.Now
	mu   sync.Mutex
}

func (t *Tokens) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

func (t *Tokens) load() (map[string]tokenRec, error) {
	m := map[string]tokenRec{}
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
		m = map[string]tokenRec{}
	}
	return m, nil
}

func (t *Tokens) update(fn func(map[string]tokenRec)) error {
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
		m = map[string]tokenRec{} // empty or garbage: start over; every old token stops working
	}
	fn(m)
	t.prune(m)
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(t.Path, data, 0o600)
}

// prune drops old hashes whose grace period is over.
func (t *Tokens) prune(m map[string]tokenRec) {
	now := t.now()
	for id, r := range m {
		keep := r.Old[:0:0]
		for _, o := range r.Old {
			if o.Expires.After(now) {
				keep = append(keep, o)
			}
		}
		r.Old = keep
		m[id] = r
	}
}

// Prune rewrites the file without expired old hashes (serve calls it at
// start; Verify already ignores them).
func (t *Tokens) Prune() error {
	if _, err := os.Stat(t.Path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return t.update(func(map[string]tokenRec) {})
}

// Set records tok as the only valid token of agentID.
func (t *Tokens) Set(agentID, tok string) error {
	h := HashToken(tok)
	return t.update(func(m map[string]tokenRec) { m[agentID] = tokenRec{Hash: h} })
}

// Rotate makes tok the current token of agentID. The previous hash stays
// valid for grace, as an expiry stored with it.
func (t *Tokens) Rotate(agentID, tok string, grace time.Duration) error {
	h := HashToken(tok)
	return t.update(func(m map[string]tokenRec) {
		r := m[agentID]
		if r.Hash != "" && grace > 0 {
			r.Old = append(r.Old, oldHash{Hash: r.Hash, Expires: t.now().Add(grace).UTC()})
		}
		r.Hash = h
		m[agentID] = r
	})
}

// Remove revokes the agent's token, old hashes included.
func (t *Tokens) Remove(agentID string) error {
	return t.update(func(m map[string]tokenRec) { delete(m, agentID) })
}

// Verify returns the agent a token belongs to. Hashes are compared in
// constant time; an old hash counts only until its expiry.
func (t *Tokens) Verify(tok string) (string, bool) {
	if tok == "" {
		return "", false
	}
	m, err := t.load()
	if err != nil {
		return "", false
	}
	now := t.now()
	h := []byte(HashToken(tok))
	var found string
	ok := 0
	check := func(id, stored string) {
		if subtle.ConstantTimeCompare(h, []byte(stored)) == 1 {
			found = id
			ok = 1
		}
	}
	for id, r := range m {
		check(id, r.Hash)
		for _, o := range r.Old {
			if o.Expires.After(now) {
				check(id, o.Hash)
			}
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
