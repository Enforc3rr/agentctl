// Package control is the clock-in channel between agents and `agentctl serve`:
// per-agent tokens (Tokens), the heartbeat Store, silence detection, the chat
// store (Chat), and a Unix-socket Server with its client (Do, Send). It must
// not import app, workspace or module: the caller supplies paths and locks,
// and tokens are stored only as hashes.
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

// maxOld caps the rotated-out hashes kept per agent.
const maxOld = 5

// tokensVersion is the format of control-tokens.json. Version 1 (no version
// field) was a bare map of agent id to hash; binaries from before rotation
// cannot read version 2 and would start the file over, revoking every token.
// Version 3 adds join tokens and the rotation flags of remote agents; a
// version 2 binary refuses it (ErrNewerTokens) instead of wiping it.
const tokensVersion = 3

// ErrNewerTokens means control-tokens.json was written by a newer agentctl.
var ErrNewerTokens = errors.New("control-tokens.json was written by a newer agentctl; upgrade this binary")

// ErrNoToken means the agent has no token entry (stopped, or never started).
var ErrNoToken = errors.New("agent has no control token")

// oldHash is a replaced token hash that still verifies until Expires.
type oldHash struct {
	Hash    string    `json:"hash"`
	Expires time.Time `json:"expires"`
}

// tokenRec is one agent's entry: the current hash and rotated-out hashes in
// their grace period. Version 1 stored a bare string; it is still read.
type tokenRec struct {
	Hash string    `json:"hash"`
	Old  []oldHash `json:"old,omitempty"`
	// Next is a rotation of a remote agent in progress: the hash of the new
	// token T2, minted once when the rotation was requested. Its plaintext is
	// in a 0600 file (Tokens.PendingDir) until the first request that uses
	// it, which makes it the current token and ends the old one at once.
	Next *nextRec `json:"next,omitempty"`
}

type nextRec struct {
	Hash    string    `json:"hash"`
	Expires time.Time `json:"expires"` // the grace period: the rotation is abandoned after it
}

// joinRec is an unused join token: the hash and when it stops working.
type joinRec struct {
	Hash    string    `json:"hash"`
	Expires time.Time `json:"expires"`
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

type tokensFile struct {
	Version int                 `json:"version"`
	Agents  map[string]tokenRec `json:"agents"`
	Joins   map[string]joinRec  `json:"joins,omitempty"`
}

// Tokens is the per-machine map of agent id to token hashes.
type Tokens struct {
	Path string
	// Lock, if set, serialises writers across processes.
	Lock func() (func(), error)
	Now  func() time.Time // injectable clock; nil means time.Now
	// PendingDir holds the plaintext of tokens handed out by a rotation of a
	// remote agent until they are first used (one file per agent, 0600).
	PendingDir string
	mu         sync.Mutex
}

func (t *Tokens) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

func (t *Tokens) load() (*tokensFile, error) {
	f := &tokensFile{Agents: map[string]tokenRec{}, Joins: map[string]joinRec{}}
	data, err := os.ReadFile(t.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return f, nil
		}
		return nil, err
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, fmt.Errorf("parse %s: %w", t.Path, err)
	}
	if rawV, ok := probe["version"]; ok {
		// The version comes first: a newer file may have any other shape, and
		// a file whose version cannot be read is not ours to rewrite.
		var v int
		if err := json.Unmarshal(rawV, &v); err != nil || v > tokensVersion {
			return nil, ErrNewerTokens
		}
		var g tokensFile
		if err := json.Unmarshal(data, &g); err != nil {
			return nil, fmt.Errorf("parse %s: %w", t.Path, err)
		}
		if g.Agents != nil {
			f.Agents = g.Agents
		}
		if g.Joins != nil {
			f.Joins = g.Joins
		}
		return f, nil
	}
	m := map[string]tokenRec{}
	if err := json.Unmarshal(data, &m); err != nil { // version 1
		return nil, fmt.Errorf("parse %s: %w", t.Path, err)
	}
	if m != nil { // the file may have held `null`
		f.Agents = m
	}
	return f, nil
}

// Tx is a locked view of the token map, valid inside Tokens.Do.
type Tx struct {
	t *Tokens
	m map[string]tokenRec
	j map[string]joinRec
}

// Has reports whether the agent has a token entry.
func (x *Tx) Has(agentID string) bool { _, ok := x.m[agentID]; return ok }

// Set records tok as the only valid token of agentID.
func (x *Tx) Set(agentID, tok string) {
	x.m[agentID] = tokenRec{Hash: HashToken(tok)}
	x.t.dropPending(agentID)
}

// Remove revokes the agent's token, old hashes and join token included.
func (x *Tx) Remove(agentID string) {
	delete(x.m, agentID)
	delete(x.j, agentID)
	x.t.dropPending(agentID)
}

// SetJoin records tok as the only unused join token of agentID, valid until
// expires. An earlier unused join token of the agent stops working.
func (x *Tx) SetJoin(agentID, tok string, expires time.Time) {
	x.j[agentID] = joinRec{Hash: HashToken(tok), Expires: expires.UTC()}
}

// HasJoin reports whether the agent has an unused, unexpired join token.
func (x *Tx) HasJoin(agentID string) bool {
	j, ok := x.j[agentID]
	return ok && j.Expires.After(x.t.now())
}

// MarkRotate starts a rotation of a remote agent's token: it mints the new
// token T2 once, keeps its plaintext in the pending file and its hash as
// Next, valid for grace. The current token stays current until T2 is first
// used; requests with the current token are handed the same T2 until then.
// Calling it again replaces an unused T2. It never creates an entry.
func (x *Tx) MarkRotate(agentID string, grace time.Duration) error {
	r, ok := x.m[agentID]
	if !ok || r.Hash == "" {
		return ErrNoToken
	}
	if x.t.PendingDir == "" {
		return errors.New("no folder for pending token rotations")
	}
	tok, err := NewToken()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(x.t.PendingDir, 0o700); err != nil {
		return err
	}
	if err := WriteFileAtomic(x.t.pendingPath(agentID), []byte(tok+"\n"), 0o600); err != nil {
		return err
	}
	r.Next = &nextRec{Hash: HashToken(tok), Expires: x.t.now().Add(grace).UTC()}
	x.m[agentID] = r
	return nil
}

func (t *Tokens) pendingPath(agentID string) string {
	return filepath.Join(t.PendingDir, agentID+".pending")
}

func (t *Tokens) dropPending(agentID string) {
	if t.PendingDir != "" {
		_ = os.Remove(t.pendingPath(agentID))
	}
}

// validTokenFormat reports whether s looks like a token from NewToken (64
// lower-case hex digits). Join tokens and rotated tokens are checked against
// it before any work is done for them.
func validTokenFormat(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Rotate makes tok the current token of an agent that already has one. The
// previous hash stays valid for grace, as an expiry stored with it. It never
// creates an entry: that would hand a token to a stopped agent.
func (x *Tx) Rotate(agentID, tok string, grace time.Duration) error {
	r, ok := x.m[agentID]
	if !ok || r.Hash == "" {
		return ErrNoToken
	}
	if grace > 0 {
		r.Old = append(r.Old, oldHash{Hash: r.Hash, Expires: x.t.now().Add(grace).UTC()})
	}
	if len(r.Old) > maxOld {
		r.Old = r.Old[len(r.Old)-maxOld:]
	}
	r.Hash = HashToken(tok)
	x.m[agentID] = r
	return nil
}

// ErrBadJoin is the one answer to an expired, used, unknown or misdirected
// join token, so the answer does not say which it was.
var ErrBadJoin = errors.New("invalid or expired join token")

// Do runs fn with the token map under the in-process and cross-process locks
// and saves the result if fn returns nil. Start, stop, revoke and rotation
// all go through it, so fn can write the agent's token file and the hash as
// one step. fn must not call other Tokens methods.
func (t *Tokens) Do(fn func(*Tx) error) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.Lock != nil {
		unlock, err := t.Lock()
		if err != nil {
			return err
		}
		defer unlock()
	}
	f, err := t.load()
	if errors.Is(err, ErrNewerTokens) {
		return err // never wipe a file we cannot read
	}
	if err != nil {
		f = &tokensFile{Agents: map[string]tokenRec{}, Joins: map[string]joinRec{}} // garbage: start over; every old token stops working
	}
	if err := fn(&Tx{t: t, m: f.Agents, j: f.Joins}); err != nil {
		return err
	}
	t.prune(f.Agents)
	t.pruneJoins(f.Joins)
	f.Version = tokensVersion
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(t.Path, data, 0o600)
}

func (t *Tokens) pruneJoins(j map[string]joinRec) {
	now := t.now()
	for id, r := range j {
		if !r.Expires.After(now) {
			delete(j, id)
		}
	}
}

// Join exchanges a join token for a new control token in one step: under the
// lock it finds the unused, unexpired join token (comparing every stored hash
// in constant time), calls check with the agent id (which may refuse, for an
// agent that is gone or not remote, and returns its name), deletes the join
// token, and makes a fresh control token the agent's only one. replaced says
// the agent already had a control token, which is now revoked. Nothing is
// saved unless everything succeeds. A bad token gives ErrBadJoin whatever the
// reason.
func (t *Tokens) Join(joinTok string, check func(agentID string) (name string, err error)) (agentID, name, newTok string, replaced bool, err error) {
	agentID, name, newTok, replaced, _, err = t.JoinUndo(joinTok, check)
	return
}

// JoinUndo is Join that also returns undo, which puts the agent's previous
// token state back (or removes the new entry if there was none) if the new
// token is still the current one. The join token stays spent. Serve calls it
// when the audit entry cannot be written.
func (t *Tokens) JoinUndo(joinTok string, check func(agentID string) (name string, err error)) (agentID, name, newTok string, replaced bool, undo func() error, err error) {
	// Malformed tokens never reach the lock or the disk.
	if !validTokenFormat(joinTok) {
		return "", "", "", false, nil, ErrBadJoin
	}
	h := []byte(HashToken(joinTok))
	var prev tokenRec
	err = t.Do(func(x *Tx) error {
		now := t.now()
		found := ""
		match := 0
		for id, j := range x.j {
			if subtle.ConstantTimeCompare(h, []byte(j.Hash)) == 1 && j.Expires.After(now) {
				found, match = id, 1
			}
		}
		if match != 1 {
			return ErrBadJoin
		}
		var cerr error
		if name, cerr = check(found); cerr != nil {
			return ErrBadJoin
		}
		tok, terr := NewToken()
		if terr != nil {
			return terr
		}
		delete(x.j, found)
		prev, replaced = x.m[found]
		x.Set(found, tok)
		agentID, newTok = found, tok
		return nil
	})
	if err != nil {
		return "", "", "", false, nil, err
	}
	had, id, nt := replaced, agentID, newTok
	undo = func() error {
		return t.Do(func(x *Tx) error {
			if cur, ok := x.m[id]; ok && cur.Hash == HashToken(nt) {
				if had {
					x.m[id] = prev
				} else {
					delete(x.m, id)
				}
			}
			return nil
		})
	}
	return agentID, name, newTok, replaced, undo, nil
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
		if r.Next != nil && !r.Next.Expires.After(now) {
			r.Next = nil // the grace period ended without T2 being used: abandoned
			t.dropPending(id)
		}
		m[id] = r
	}
}

// Prune rewrites the file without expired old hashes (serve calls it at
// start; Verify already ignores them).
func (t *Tokens) Prune() error {
	if _, err := os.Stat(t.Path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return t.Do(func(*Tx) error { return nil })
}

// Has reports whether the agent has a control token (no lock: a read).
func (t *Tokens) Has(agentID string) bool {
	f, err := t.load()
	if err != nil {
		return false
	}
	r, ok := f.Agents[agentID]
	return ok && r.Hash != ""
}

// Set records tok as the only valid token of agentID.
func (t *Tokens) Set(agentID, tok string) error {
	return t.Do(func(x *Tx) error { x.Set(agentID, tok); return nil })
}

// Remove revokes the agent's token, old hashes included.
func (t *Tokens) Remove(agentID string) error {
	return t.Do(func(x *Tx) error { x.Remove(agentID); return nil })
}

// Verify returns the agent a token belongs to. Hashes are compared in
// constant time; an old hash counts only until its expiry.
func (t *Tokens) Verify(tok string) (string, bool) {
	id, ok, _ := t.verify(tok)
	return id, ok
}

// tokenKind says which of an agent's tokens a request used.
type tokenKind int

const (
	kindCurrent tokenKind = iota
	kindOld               // rotated out, inside its grace period
	kindNext              // the new token of a rotation in progress
)

func (t *Tokens) verify(tok string) (string, bool, tokenKind) {
	if tok == "" {
		return "", false, kindCurrent
	}
	f, err := t.load()
	if err != nil {
		return "", false, kindCurrent
	}
	now := t.now()
	h := []byte(HashToken(tok))
	var found string
	kind := kindCurrent
	ok := 0
	check := func(id, stored string, k tokenKind) {
		if subtle.ConstantTimeCompare(h, []byte(stored)) == 1 {
			found, kind = id, k
			ok = 1
		}
	}
	for id, r := range f.Agents {
		check(id, r.Hash, kindCurrent)
		for _, o := range r.Old {
			if o.Expires.After(now) {
				check(id, o.Hash, kindOld)
			}
		}
		if r.Next != nil && r.Next.Expires.After(now) {
			check(id, r.Next.Hash, kindNext)
		}
	}
	if ok != 1 {
		return "", false, kindCurrent
	}
	return found, true, kind
}

// Promote makes the new token of a rotation the current one, if tok is it
// and its rotation is still open. The previous token and every older one
// stop working at once: the grace period only covers the time before the
// agent picked the new token up.
func (t *Tokens) Promote(agentID, tok string) error {
	h := HashToken(tok)
	return t.Do(func(x *Tx) error {
		r, ok := x.m[agentID]
		if !ok || r.Next == nil || !r.Next.Expires.After(x.t.now()) || subtle.ConstantTimeCompare([]byte(h), []byte(r.Next.Hash)) != 1 {
			return nil
		}
		x.m[agentID] = tokenRec{Hash: r.Next.Hash}
		x.t.dropPending(agentID)
		return nil
	})
}

// PendingFor returns the new token of an open rotation to the holder of the
// agent's current token, the same one every time until it is used. It reads
// and never mints, and never answers a rotated-out token. "" means nothing
// to hand out.
func (t *Tokens) PendingFor(agentID, tok string) string {
	f, err := t.load()
	if err != nil {
		return ""
	}
	r, ok := f.Agents[agentID]
	if !ok || r.Next == nil || !r.Next.Expires.After(t.now()) || subtle.ConstantTimeCompare([]byte(HashToken(tok)), []byte(r.Hash)) != 1 {
		return ""
	}
	b, err := os.ReadFile(t.pendingPath(agentID))
	if err != nil {
		return ""
	}
	pt := strings.TrimSpace(string(b))
	if subtle.ConstantTimeCompare([]byte(HashToken(pt)), []byte(r.Next.Hash)) != 1 {
		return ""
	}
	return pt
}

// AgentToken returns the calling agent's token. The token file
// (AGENTCTL_AGENT_TOKEN_FILE, else the control-token file in
// AGENTCTL_CREDENTIALS_DIR) is read on every call so a rotated token is
// picked up. Only a file that does not exist falls back to
// AGENTCTL_AGENT_TOKEN; an empty or unreadable file is an error, because the
// env copy is stale after a rotation. An empty result means no token at all.
func AgentToken() (string, error) {
	path := os.Getenv(TokenFileEnv)
	if path == "" {
		if dir := os.Getenv("AGENTCTL_CREDENTIALS_DIR"); dir != "" {
			path = filepath.Join(dir, TokenFile)
		}
	}
	if path != "" {
		b, err := os.ReadFile(path)
		switch {
		case err == nil:
			if t := strings.TrimSpace(string(b)); t != "" {
				return t, nil
			}
			return "", fmt.Errorf("token file %s is empty", path)
		case !errors.Is(err, os.ErrNotExist):
			return "", fmt.Errorf("cannot read token file: %w", err)
		}
	}
	return os.Getenv("AGENTCTL_AGENT_TOKEN"), nil
}

// WriteFileAtomic writes data to a temp file in the same folder, syncs it,
// renames it over path and syncs the folder (where supported). On Windows a
// rename onto a file an agent has open can fail briefly, so it is retried.
func WriteFileAtomic(path string, data []byte, mode os.FileMode) error {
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
	for i := 0; ; i++ {
		err = os.Rename(tmp.Name(), path)
		if err == nil || runtime.GOOS != "windows" || i >= 10 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if d, err := os.Open(filepath.Dir(path)); err == nil {
			_ = d.Sync()
			d.Close()
		}
	}
	return nil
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
