package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	goruntime "runtime"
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
	// TTLSeconds is the earliest expiry minus the server's own clock at issue
	// time. The client schedules refresh from it, so a client clock that is
	// wrong cannot make it refresh in a loop or too late.
	TTLSeconds int64      `json:"ttl_seconds,omitempty"`
	Roles      []CredRole `json:"roles,omitempty"`
	Failed     []string   `json:"failed,omitempty"`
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
	"SSL_CERT_FILE": true, "SSL_CERT_DIR": true, "NODE_EXTRA_CA_CERTS": true, "AWS_CA_BUNDLE": true,
	"REQUESTS_CA_BUNDLE": true, "CURL_CA_BUNDLE": true, "HTTP_PROXY": true, "HTTPS_PROXY": true,
	"ALL_PROXY": true, "NO_PROXY": true, "GIT_SSH": true, "PYTHONUSERBASE": true, "XDG_CONFIG_HOME": true,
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
		if !envKeyRE.MatchString(k) || blockedEnv[u] || strings.HasPrefix(u, "LD_") || strings.HasPrefix(u, "DYLD_") || strings.HasPrefix(u, "GIT_CONFIG") {
			return fmt.Errorf("refusing environment variable %q from the server", k)
		}
		total += len(k) + len(v)
	}
	if total > maxCredsBytes {
		return errors.New("the credentials answer is too large")
	}
	return nil
}

// fileNameRE is the allow-list of file names a credentials payload may
// write: exactly the names the built-in modules produce (aws-credentials,
// gcp-access-token, kubeconfig, github-token, and their per-role variants
// NAME-ROLE). Anything else (agent.env, control-token, control-ca.pem, ...)
// is refused, so a payload can never overwrite the agent's own files.
var fileNameRE = regexp.MustCompile(`^(aws-credentials|(gcp-access-token|kubeconfig|github-token)(-[a-z0-9][a-z0-9-]{0,38})?)$`)

// SafeFileName reports whether name is a file this package may write into
// the credentials folder.
func SafeFileName(name string) bool { return fileNameRE.MatchString(name) }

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

// PrepareDir makes sure dir is a private folder of ours. A folder that
// already exists is never changed: it is refused if it is a symlink, not a
// folder, not owned by the current user or readable by others (looser than
// 0700). Missing folders are created one level at a time with mode 0700
// (never through a link), so a symlink can only be one that was already there
// above the first folder we create.
func PrepareDir(dir string) error {
	dir = filepath.Clean(dir)
	fi, err := os.Lstat(dir)
	switch {
	case err == nil:
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing %s: it is a symbolic link", dir)
		}
		if !fi.IsDir() {
			return fmt.Errorf("refusing %s: not a folder", dir)
		}
		if !ownedByMe(fi) {
			return fmt.Errorf("refusing %s: it belongs to another user", dir)
		}
		if goruntime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
			return fmt.Errorf("refusing %s: mode %o is looser than 0700 (agentctl does not change a folder it did not create; chmod 700 it or choose another --dir)", dir, fi.Mode().Perm())
		}
		return nil
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	parent := filepath.Dir(dir)
	if parent != dir {
		if _, err := os.Lstat(parent); errors.Is(err, os.ErrNotExist) {
			if err := PrepareDir(parent); err != nil {
				return err
			}
		}
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	if fi, err := os.Lstat(dir); err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("refusing %s: it changed while it was created", dir)
	}
	return nil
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
	if err := PrepareDir(dir); err != nil {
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

// SyncOpts drives SyncCreds. Fetch, Now, After and Jitter exist for tests.
type SyncOpts struct {
	Dir    string
	Module string
	Fetch  func(ctx context.Context, module string) (*Creds, error)
	Now    func() time.Time
	After  func(d time.Duration) <-chan time.Time
	// Jitter returns a number in [0,1); error and retry waits are scaled by
	// 0.75 to 1.25 with it. Nil means math/rand.
	Jitter func() float64
	// OnWrite is called after every successful write (nil: ignored).
	OnWrite func(c *Creds, env map[string]string)
	// Logf receives progress lines, never values.
	Logf func(format string, args ...any)
}

// ErrRevoked is returned by SyncCreds when the server says the token is dead.
var ErrRevoked = errors.New("this agent was revoked: credentials removed")

const (
	// MinRefreshWait is the least time between two full fetches of --watch,
	// whatever the clocks say.
	MinRefreshWait = time.Minute
	errBackoffBase = 30 * time.Second
	errBackoffMax  = 5 * time.Minute
	retryBase      = time.Minute // first retry of a binding that failed
	retryMax       = 10 * time.Minute
	noExpiryWait   = 30 * time.Minute
)

// RefreshAfter is how long to wait before fetching again for credentials that
// live ttl more: two thirds of it, but not later than a minute before expiry
// and never less than MinRefreshWait. ttl comes from the server (its expiry
// minus its own clock), so the client's wall clock cannot skew it.
func RefreshAfter(ttl time.Duration) time.Duration {
	wait := ttl * 2 / 3
	if ttl-wait < time.Minute {
		wait = ttl - time.Minute
	}
	if wait < MinRefreshWait {
		wait = MinRefreshWait
	}
	return wait
}

func credTTL(c *Creds, now time.Time) time.Duration {
	switch {
	case c.TTLSeconds > 0:
		return time.Duration(c.TTLSeconds) * time.Second
	case c.Expires != nil: // an older server: trust the client clock, the floor still applies
		return c.Expires.Sub(now)
	}
	return 0
}

func failedModules(failed []string) map[string]bool {
	m := map[string]bool{}
	for _, f := range failed {
		mod, _, _ := strings.Cut(f, "/")
		m[mod] = true
	}
	return m
}

// SyncCreds is the remote supervisor loop: fetch, write, sleep, repeat.
//
//   - Refresh is scheduled from the server-given lifetime (RefreshAfter).
//   - Errors retry after 30s doubling to 5 minutes, with jitter. A rate limit
//     waits a minute. A token that is being rotated retries in 2 seconds (the
//     answer carries the new token, which the next call uses).
//   - A binding that keeps failing is retried on its own (a request for just
//     its module) after 1, 2, 4, 8 and then 10 minutes; the credentials that
//     work are not minted again for it and stay in place until their refresh.
//   - Files that expired while the server could not be reached are removed.
//   - A revoked token removes the files and returns ErrRevoked; when ctx ends
//     the files are removed and it returns nil.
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
	if o.Jitter == nil {
		o.Jitter = rand.Float64
	}
	logf := o.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	jit := func(d time.Duration) time.Duration { return time.Duration(float64(d) * (0.75 + 0.5*o.Jitter())) }
	defer func() { _ = RemoveCreds(o.Dir) }() // stop: nothing stays on disk

	var cur *Creds
	var deadline, mainDue, retryDue time.Time
	failed := map[string]bool{}
	failN, errN := 0, 0

	for {
		now := o.Now()
		doMain := !now.Before(mainDue)
		doRetry := !doMain && len(failed) > 0 && !now.Before(retryDue)
		var wait time.Duration
		if doMain || doRetry {
			mods := []string{o.Module}
			if doRetry {
				mods = mods[:0]
				for m := range failed {
					mods = append(mods, m)
				}
				sort.Strings(mods)
			}
			var err error
			for _, m := range mods {
				var c *Creds
				if c, err = o.Fetch(ctx, m); err != nil {
					break
				}
				ttl := credTTL(c, now)
				if doMain {
					cur, deadline = c, time.Time{}
				} else {
					cur = mergeCreds(cur, c, m)
					delete(failed, m)
				}
				if ttl > 0 && (deadline.IsZero() || now.Add(ttl).Before(deadline)) {
					deadline = now.Add(ttl)
				}
				for fm := range failedModules(c.Failed) {
					failed[fm] = true
				}
				if doMain {
					wait := noExpiryWait
					if ttl > 0 {
						wait = RefreshAfter(ttl)
					}
					mainDue = now.Add(wait)
				}
				env, werr := WriteCreds(o.Dir, cur, len(cur.Failed) > 0 || !doMain || o.Module != "" || len(failed) > 0)
				if werr != nil {
					err = werr
					break
				}
				if o.OnWrite != nil {
					o.OnWrite(cur, env)
				}
				logf("credentials written to %s", o.Dir)
			}
			switch {
			case err == nil:
				errN = 0
				if len(failed) == 0 {
					failN, retryDue = 0, time.Time{}
				} else {
					failN++
					d := retryBase << (failN - 1)
					if d > retryMax || d <= 0 {
						d = retryMax
					}
					retryDue = now.Add(jit(d))
					names := make([]string, 0, len(failed))
					for m := range failed {
						names = append(names, m)
					}
					sort.Strings(names)
					logf("could not issue the bindings of: %s (retrying only those, next in about %s)", strings.Join(names, ", "), d)
				}
			case ctx.Err() != nil:
				return nil
			case errors.Is(err, ErrUnauthorized):
				_ = RemoveCreds(o.Dir)
				return ErrRevoked
			default:
				logf("could not fetch credentials: %v", err)
				switch {
				case strings.Contains(err.Error(), "token rotated"):
					wait = 2 * time.Second
				case errors.Is(err, ErrRateLimited):
					wait = time.Minute
				default:
					errN++
					d := errBackoffBase << (errN - 1)
					if d > errBackoffMax || d <= 0 {
						d = errBackoffMax
					}
					wait = jit(d)
				}
				if !deadline.IsZero() && !now.Before(deadline) {
					_ = RemoveCreds(o.Dir) // expired and no new ones: leave nothing behind
					deadline, cur = time.Time{}, nil
				}
			}
		}
		if wait == 0 {
			next := mainDue
			if len(failed) > 0 && retryDue.Before(next) {
				next = retryDue
			}
			if wait = next.Sub(o.Now()); wait < time.Second {
				wait = time.Second
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-o.After(wait):
		}
	}
}

// mergeCreds overlays the answer for one module onto what is already there.
func mergeCreds(cur, add *Creds, module string) *Creds {
	if cur == nil {
		return add
	}
	out := &Creds{Env: map[string]string{}, Files: map[string]string{}, Expires: cur.Expires, TTLSeconds: cur.TTLSeconds}
	for k, v := range cur.Env {
		out.Env[k] = v
	}
	for k, v := range add.Env {
		out.Env[k] = v
	}
	for k, v := range cur.Files {
		out.Files[k] = v
	}
	for k, v := range add.Files {
		out.Files[k] = v
	}
	for _, r := range cur.Roles {
		if r.Module != module {
			out.Roles = append(out.Roles, r)
		}
	}
	out.Roles = append(out.Roles, add.Roles...)
	return out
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
