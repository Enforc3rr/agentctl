package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/runtime"
)

// Credentials over the control channel (plan 0029). A remote agent sends a
// "creds" request with its own token; serve answers with the short-lived
// credentials of that agent's bindings. This file holds the wire type and
// the remote side: fetch, validate, write, refresh, remove.

// CredRole names one role a payload holds credentials for. It carries no
// secret values.
type CredRole struct {
	Module  string     `json:"module"`
	Role    string     `json:"role"`
	Expires *time.Time `json:"expires,omitempty"`
}

// Creds is the answer to a "creds" request. Env values may use
// ${AGENTCTL_CREDENTIALS_DIR}; Files are the same files a local agent finds in
// its credentials folder. Failed lists bindings that could not be issued, by
// "module/role", with no cause (a cause can name the operator's accounts).
type Creds struct {
	Env     map[string]string `json:"env,omitempty"`
	Files   map[string]string `json:"files,omitempty"`
	Expires *time.Time        `json:"expires,omitempty"`
	Roles   []CredRole        `json:"roles,omitempty"`
	Failed  []string          `json:"failed,omitempty"`
}

const (
	// ManifestFile lists what WriteCreds wrote, so removal touches nothing else.
	ManifestFile = ".agentctl-creds.json"
	// EnvFile is the dotenv file next to the credential files.
	EnvFile = "credentials.env"
	// CredDirName is the folder (next to the token file) the files go to.
	CredDirName = "credentials"
	// maxCredsBytes caps what a server may make a client write.
	maxCredsBytes = 1 << 20
	maxCredFiles  = 64
)

// ErrRateLimited is the server's answer when an agent asks too often.
var ErrRateLimited = errors.New("rate limited")

var envKeyRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// blockedEnv names variables that change what a program loads or runs. A
// credentials payload never sets them, whatever the server says.
var blockedEnv = map[string]bool{
	"PATH": true, "HOME": true, "SHELL": true, "IFS": true, "ENV": true, "BASH_ENV": true,
	"PROMPT_COMMAND": true, "PS1": true, "PYTHONPATH": true, "PYTHONSTARTUP": true, "PYTHONHOME": true,
	"NODE_OPTIONS": true, "NODE_PATH": true, "PERL5OPT": true, "PERL5LIB": true, "RUBYOPT": true,
	"RUBYLIB": true, "CLASSPATH": true, "JAVA_TOOL_OPTIONS": true, "GIT_SSH_COMMAND": true,
	"GIT_ASKPASS": true, "SSH_ASKPASS": true, "GIT_EXEC_PATH": true, "EDITOR": true, "VISUAL": true,
	"PAGER": true, "TMPDIR": true, "AGENTCTL_AGENT_TOKEN": true, "AGENTCTL_AGENT_TOKEN_FILE": true,
	"AGENTCTL_CONTROL_URL": true, "AGENTCTL_CONTROL_CA": true, "AGENTCTL_CONTROL_CA_SHA256": true,
}

// ValidateCreds checks a payload before anything is written (T5 of plan 0029).
func ValidateCreds(c *Creds) error {
	if c == nil {
		return errors.New("the answer holds no credentials")
	}
	total := 0
	if len(c.Files) > maxCredFiles {
		return errors.New("too many credential files in the answer")
	}
	for name, body := range c.Files {
		if !SafeFileName(name) {
			return fmt.Errorf("refusing unsafe file name %q from the server", name)
		}
		total += len(body)
	}
	for k, v := range c.Env {
		u := strings.ToUpper(k)
		if !envKeyRE.MatchString(k) || blockedEnv[u] || strings.HasPrefix(u, "LD_") || strings.HasPrefix(u, "DYLD_") {
			return fmt.Errorf("refusing environment variable %q from the server", k)
		}
		total += len(k) + len(v)
	}
	if total > maxCredsBytes {
		return errors.New("the credentials answer is too large")
	}
	return nil
}

// SafeFileName reports whether name is a plain file name this package may
// write into the credentials folder.
func SafeFileName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`+"\x00") || strings.HasPrefix(name, ".") {
		return false
	}
	switch name {
	case EnvFile, TokenFile, CAFile:
		return false
	}
	return len(name) <= 128
}

// FetchCreds asks the server named by AGENTCTL_CONTROL_URL for this agent's
// credentials (module "" means all). The token is read from the token file on
// every call, so rotation works. The answer is validated.
func FetchCreds(ctx context.Context, module string) (*Creds, error) {
	url := os.Getenv("AGENTCTL_CONTROL_URL")
	if url == "" {
		return nil, errors.New("AGENTCTL_CONTROL_URL is not set: load agent.env (see `agentctl join`) or pass --agent-dir")
	}
	tok, err := AgentToken()
	if err != nil {
		return nil, err
	}
	if tok == "" {
		return nil, errors.New("no control token: run `agentctl join` first")
	}
	resp, err := Do(ctx, url, Request{Type: "creds", Token: tok, Module: module}, 60*time.Second)
	if err != nil {
		if strings.Contains(err.Error(), ErrRateLimited.Error()) {
			return nil, fmt.Errorf("%w: %v", ErrRateLimited, err)
		}
		return nil, err
	}
	if err := ValidateCreds(resp.Creds); err != nil {
		return nil, err
	}
	return resp.Creds, nil
}

type manifest struct {
	Files   []string   `json:"files"`
	Expires *time.Time `json:"expires,omitempty"`
}

// WriteCreds writes the payload into dir (created 0700; files 0600, replaced
// atomically) and returns the environment with ${AGENTCTL_CREDENTIALS_DIR}
// expanded. Files an earlier call wrote that the payload no longer holds are
// removed (an unbound role), and only those: it never deletes other files.
// With partial set (some bindings failed) nothing is removed.
func WriteCreds(dir string, c *Creds, partial bool) (map[string]string, error) {
	if err := ValidateCreds(c); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	old := readManifest(dir)
	names := make([]string, 0, len(c.Files))
	for name, body := range c.Files {
		if err := WriteFileAtomic(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	sort.Strings(names)
	if partial { // keep the files of roles that failed this time
		seen := map[string]bool{}
		for _, n := range names {
			seen[n] = true
		}
		for _, n := range old.Files {
			if !seen[n] {
				names = append(names, n)
			}
		}
		sort.Strings(names)
	} else {
		keep := map[string]bool{}
		for _, n := range names {
			keep[n] = true
		}
		for _, n := range old.Files {
			if !keep[n] && SafeFileName(n) {
				_ = os.Remove(filepath.Join(dir, n))
			}
		}
	}
	env := runtime.ExpandEnv(c.Env, dir)
	var b strings.Builder
	for _, k := range runtime.SortedKeys(env) {
		b.WriteString(runtime.DotenvLine(k, env[k]) + "\n")
	}
	if err := WriteFileAtomic(filepath.Join(dir, EnvFile), []byte(b.String()), 0o600); err != nil {
		return nil, err
	}
	mb, _ := json.Marshal(manifest{Files: names, Expires: c.Expires})
	if err := WriteFileAtomic(filepath.Join(dir, ManifestFile), mb, 0o600); err != nil {
		return nil, err
	}
	return env, nil
}

func readManifest(dir string) manifest {
	var m manifest
	if b, err := os.ReadFile(filepath.Join(dir, ManifestFile)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// RemoveCreds deletes what WriteCreds wrote into dir (the files in its
// manifest, credentials.env and the manifest) and the folder if that leaves
// it empty. Nothing else is touched.
func RemoveCreds(dir string) error {
	m := readManifest(dir)
	var first error
	rm := func(n string) {
		if err := os.Remove(filepath.Join(dir, n)); err != nil && !errors.Is(err, os.ErrNotExist) && first == nil {
			first = err
		}
	}
	for _, n := range m.Files {
		if SafeFileName(n) {
			rm(n)
		}
	}
	rm(EnvFile)
	rm(ManifestFile)
	_ = os.Remove(dir) // only succeeds when empty
	return first
}

// SyncOpts drives SyncCreds. Fetch, Now and After exist for tests.
type SyncOpts struct {
	Dir    string
	Module string
	Fetch  func(ctx context.Context, module string) (*Creds, error)
	Now    func() time.Time
	After  func(d time.Duration) <-chan time.Time
	// OnWrite is called after every successful write (nil: ignored).
	OnWrite func(c *Creds, env map[string]string)
	// Logf receives progress lines, never values.
	Logf func(format string, args ...any)
}

// ErrRevoked is returned by SyncCreds when the server says the token is dead.
var ErrRevoked = errors.New("this agent was revoked: credentials removed")

// RefreshAt returns when to fetch again: two thirds of the way from now to
// expiry, but never later than 60 seconds before it.
func RefreshAt(now, expires time.Time) time.Time {
	left := expires.Sub(now)
	if left <= 0 {
		return now
	}
	wait := left * 2 / 3
	if left-wait < time.Minute {
		wait = left - time.Minute
	}
	if wait < 0 {
		wait = 0
	}
	return now.Add(wait)
}

// SyncCreds is the remote supervisor loop: fetch, write, sleep until
// RefreshAt, repeat. A revoked token removes the files and returns
// ErrRevoked. Errors retry after 30s doubling to 5 minutes; files that have
// expired meanwhile are removed. When ctx ends the files are removed and it
// returns nil.
func SyncCreds(ctx context.Context, o SyncOpts) error {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.After == nil {
		o.After = time.After
	}
	if o.Fetch == nil {
		o.Fetch = FetchCreds
	}
	logf := o.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	defer func() { _ = RemoveCreds(o.Dir) }() // stop: nothing stays on disk
	backoff := 30 * time.Second
	var expires *time.Time
	for {
		wait := backoff
		c, err := o.Fetch(ctx, o.Module)
		switch {
		case err == nil:
			env, werr := WriteCreds(o.Dir, c, len(c.Failed) > 0)
			if werr != nil {
				logf("could not write credentials: %v", werr)
				break
			}
			if o.OnWrite != nil {
				o.OnWrite(c, env)
			}
			expires = c.Expires
			backoff = 30 * time.Second
			if len(c.Failed) > 0 {
				logf("could not issue: %s", strings.Join(c.Failed, ", "))
				wait = backoff // try the failed ones again soon
			} else if c.Expires != nil {
				wait = RefreshAt(o.Now(), *c.Expires).Sub(o.Now())
			} else {
				wait = 30 * time.Minute
			}
			logf("credentials written to %s", o.Dir)
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, ErrUnauthorized):
			_ = RemoveCreds(o.Dir)
			return ErrRevoked
		default:
			logf("could not fetch credentials: %v", err)
			if errors.Is(err, ErrRateLimited) {
				wait = time.Minute
			} else if backoff *= 2; backoff > 5*time.Minute {
				backoff = 5 * time.Minute
			}
			if expires != nil && !o.Now().Before(*expires) {
				_ = RemoveCreds(o.Dir) // expired and no new ones: leave nothing behind
				expires = nil
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-o.After(wait):
		}
	}
}

// AWSCredentialProcess renders the aws-credentials file of c as the JSON an AWS
// SDK expects from a `credential_process` command, for one profile (the role
// name). With an empty profile it is the only one, else an error. The
// expiration is that role's own.
func AWSCredentialProcess(c *Creds, profile string) ([]byte, error) {
	profiles := map[string]map[string]string{}
	var order []string
	cur := ""
	for _, line := range strings.Split(c.Files["aws-credentials"], "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]"):
			cur = line[1 : len(line)-1]
			profiles[cur] = map[string]string{}
			order = append(order, cur)
		case cur != "" && strings.Contains(line, "="):
			k, v, _ := strings.Cut(line, "=")
			profiles[cur][strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if len(order) == 0 {
		return nil, errors.New("no AWS role is bound to this agent")
	}
	if profile == "" {
		if len(order) > 1 {
			return nil, fmt.Errorf("several AWS roles are bound (%s): name one with --profile", strings.Join(order, ", "))
		}
		profile = order[0]
	}
	p, ok := profiles[profile]
	if !ok {
		return nil, fmt.Errorf("no AWS role %q is bound to this agent (have: %s)", profile, strings.Join(order, ", "))
	}
	out := map[string]any{"Version": 1, "AccessKeyId": p["aws_access_key_id"], "SecretAccessKey": p["aws_secret_access_key"], "SessionToken": p["aws_session_token"]}
	for _, r := range c.Roles {
		if r.Module == "aws" && r.Role == profile && r.Expires != nil {
			out["Expiration"] = r.Expires.UTC().Format(time.RFC3339)
		}
	}
	if _, ok := out["Expiration"]; !ok && c.Expires != nil {
		out["Expiration"] = c.Expires.UTC().Format(time.RFC3339)
	}
	return json.Marshal(out)
}
