package agentcmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/safefs"
)

// Limits of one run.
const (
	DefaultTimeout = 60 * time.Second
	MaxOutput      = 64 << 10
)

// Runner runs calls that pass Rules.Check.
type Runner struct {
	Rules   *Rules
	Timeout time.Duration // default 60 s
	// Environ is the environment to take PATH and locale from (default
	// os.Environ). Nothing else of it reaches the program.
	Environ []string
	// GOOS is for tests (default runtime.GOOS).
	GOOS string
}

func (r *Runner) goos() string {
	if r.GOOS != "" {
		return r.GOOS
	}
	return runtime.GOOS
}

// Result is the outcome of a call. IsError means the call was refused, could
// not run, timed out or the program failed; Text always says what happened.
type Result struct {
	Text    string
	IsError bool
}

// Run checks argv and runs it. It never returns a Go error: whatever happens
// is a Result the model can read.
func (r *Runner) Run(ctx context.Context, argv []string) Result {
	m, err := r.Rules.Check(argv)
	if err != nil {
		return Result{err.Error(), true}
	}
	text, err := r.exec(ctx, m)
	if err != nil {
		return Result{err.Error(), true}
	}
	return Result{Text: text}
}

func (r *Runner) exec(ctx context.Context, m *Match) (string, error) {
	me := r.Rules.Modules[m.Set.Module]
	// No credentials, no run: never the operator's own login.
	if len(me.Files) == 0 && len(me.Env) == 0 {
		return "", fmt.Errorf("the %s module gave this agent no credentials for its commands: refusing to run %s (it would use no login at all, and agentctl never uses yours)", m.Set.Module, m.Program)
	}
	if err := r.checkFiles(me.Files); err != nil {
		return "", fmt.Errorf("this agent has no usable credentials for %s (%v): the operator must bind a role and restart the agent; agentctl never falls back to anyone's own login", m.Set.Module, err)
	}
	prog, err := r.program(m.Program)
	if err != nil {
		return "", err
	}
	scratch, err := os.MkdirTemp("", "agentctl-cmd-")
	if err != nil {
		return "", errors.New("cannot make a private folder for the command")
	}
	defer os.RemoveAll(scratch)
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(tctx, prog, m.Args...)
	cmd.Dir = scratch
	cmd.Env = r.env(me, scratch)
	cmd.Stdin = nil // the null device
	cmd.WaitDelay = 3 * time.Second
	ownGroup(cmd)
	lb := &limited{max: MaxOutput}
	// stderr is also kept apart: it is the tool talking about itself, not data
	// (see the exit status 0 case below). The two writers run concurrently.
	errb := &limited{max: 1 << 14}
	var wmu sync.Mutex
	cmd.Stdout = lockedWriter{&wmu, lb}
	cmd.Stderr = lockedWriter{&wmu, io.MultiWriter(lb, errb)}
	// Linux ties the parent-death signal to the thread that starts the
	// command, so this goroutine keeps its thread until the command ends.
	runtime.LockOSThread()
	runErr := cmd.Run()
	runtime.UnlockOSThread()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	out := strings.ToValidUTF8(lb.buf.String(), "�")
	if lb.dropped > 0 {
		out += fmt.Sprintf("\n[output cut: %d more bytes; the first %d are shown]", lb.dropped, MaxOutput)
	}
	switch {
	case errors.Is(tctx.Err(), context.DeadlineExceeded):
		return "", fmt.Errorf("%s\n[timed out after %s; the command was killed]", out, timeout)
	case runErr != nil:
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			msg := fmt.Sprintf("%s\n[exit status %d]", out, ee.ExitCode())
			if looksUnauthenticated(out) {
				msg += "\n" + r.authHint()
			} else if me.Hint != "" && looksDenied(out) {
				msg += "\n" + me.Hint
			}
			return "", errors.New(msg)
		}
		return "", fmt.Errorf("cannot run %s", m.Program)
	}
	// Some tools exit 0 when the cloud refused them: `gcloud compute instances
	// list` warns on stderr and prints "Listed 0 items". Taken as success, an
	// agent would report that there is nothing there.
	if e := errb.buf.String(); looksUnauthenticated(e) {
		return "", errors.New(out + "\n[the cloud rejected the credentials, so this result is not complete]\n" + r.authHint())
	} else if looksDenied(e) {
		msg := out + "\n[the cloud denied some requests, so this result is not complete]"
		if me.Hint != "" {
			msg += "\n" + me.Hint
		}
		return "", errors.New(msg)
	}
	if out == "" {
		out = "(no output)"
	}
	return out, nil
}

// lockedWriter serialises writers that share a buffer.
type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// authFailure matches the ways a cloud tool says its credentials were
// rejected (as opposed to a permission the role lacks).
var authFailure = regexp.MustCompile(`(?i)\b401\b|unauthenticated|invalid[ _-]*(authentication[ _-]*)?(grant|credentials?|token)|(token|credentials?)[^\n]{0,30}expired|expired[^\n]{0,30}(token|credentials?)|reauthentication`)

func looksUnauthenticated(s string) bool { return authFailure.MatchString(s) }

// authHint tells the operator (through the model) what to do about rejected
// credentials. They are renewed on the host, so a rejection usually means the
// operator's own login ran out.
func (r *Runner) authHint() string {
	who := "this agent"
	if r.Rules.Agent != "" {
		who = "agent " + quote(r.Rules.Agent)
	}
	return "The credentials of " + who + " were rejected: they are probably expired or revoked. They are renewed automatically while the operator's own cloud login is valid, so the login may have run out: ask the operator to sign in again" +
		" (`agentctl agent show` says if renewal is failing) or to run `agentctl refresh` to issue new ones."
}

func looksDenied(s string) bool {
	l := strings.ToLower(s)
	return strings.Contains(l, "permission") || strings.Contains(l, "403") || strings.Contains(l, "forbidden") || strings.Contains(l, "denied")
}

// checkFiles requires each credential file to be a regular, non-empty file.
func (r *Runner) checkFiles(names []string) error {
	if len(names) == 0 {
		return nil
	}
	d, err := safefs.Open(r.Rules.CredDir)
	if err != nil {
		return errors.New("the credentials folder cannot be opened")
	}
	defer d.Close()
	for _, n := range names {
		b, _, err := d.ReadFile(n, 1<<16)
		if err != nil {
			return fmt.Errorf("credential file %s cannot be read", n)
		}
		if len(bytes.TrimSpace(b)) == 0 {
			return fmt.Errorf("credential file %s is empty", n)
		}
	}
	return nil
}

// env builds the program's environment from nothing: a filtered PATH, the
// locale, a private HOME and TMPDIR, and what the module asked for.
func (r *Runner) env(me ModuleEnv, scratch string) []string {
	environ := r.Environ
	if environ == nil {
		environ = os.Environ()
	}
	get := func(k string) string {
		for _, kv := range environ {
			if n, v, ok := strings.Cut(kv, "="); ok && (n == k || (r.goos() == "windows" && strings.EqualFold(n, k))) {
				return v
			}
		}
		return ""
	}
	env := map[string]string{
		"HOME": scratch, "TMPDIR": scratch, "TEMP": scratch, "TMP": scratch, "USERPROFILE": scratch,
		"PATH": r.safePath(get("PATH")),
	}
	for _, k := range []string{"LANG", "LC_ALL", "TZ", "SYSTEMROOT", "WINDIR"} {
		if v := get(k); v != "" {
			env[k] = v
		}
	}
	rep := strings.NewReplacer(module.CredDirPlaceholder, r.Rules.CredDir, module.ScratchPlaceholder, scratch)
	for k, v := range me.Env {
		env[k] = rep.Replace(v)
	}
	var out []string
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

// safePath keeps the PATH entries that are absolute and outside the
// forbidden folders.
func (r *Runner) safePath(path string) string {
	var keep []string
	for _, d := range filepath.SplitList(path) {
		if d == "" || !filepath.IsAbs(d) || r.forbidden(d) {
			continue
		}
		keep = append(keep, d)
	}
	return strings.Join(keep, string(filepath.ListSeparator))
}

func within(p, root string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// forbidden reports whether p (symlinks resolved when it exists) is inside a
// forbidden folder (also resolved).
func (r *Runner) forbidden(p string) bool {
	cands := []string{filepath.Clean(p)}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		cands = append(cands, real)
	}
	for _, f := range r.Rules.Forbidden {
		fs := []string{filepath.Clean(f)}
		if real, err := filepath.EvalSymlinks(f); err == nil {
			fs = append(fs, real)
		}
		for _, c := range cands {
			for _, x := range fs {
				if within(c, x) || c == x {
					return true
				}
			}
		}
	}
	return false
}

// program returns the absolute path to run. The path resolved by the host at
// start is used if there is one (and is checked again); otherwise the program
// is looked up on PATH, as in a container.
func (r *Runner) program(name string) (string, error) {
	p, err := r.Rules.Resolve(name, r.Environ, r.goos())
	if err != nil {
		return "", err
	}
	return p, nil
}

// Resolve finds the program: the host's resolved path if Programs has it,
// else a lookup on PATH from environ. The result is absolute, a regular
// executable, outside every forbidden folder; on Windows only .exe and .com.
func (r *Rules) Resolve(name string, environ []string, goos string) (string, error) {
	rn := &Runner{Rules: r, GOOS: goos, Environ: environ}
	if p, ok := r.Programs[name]; ok {
		return rn.checkProgram(p, name, goos)
	}
	if environ == nil {
		environ = os.Environ()
	}
	path := ""
	for _, kv := range environ {
		if n, v, ok := strings.Cut(kv, "="); ok && (n == "PATH" || (goos == "windows" && strings.EqualFold(n, "PATH"))) {
			path = v
		}
	}
	var refused error
	exts := []string{""}
	if goos == "windows" {
		exts = []string{".exe", ".com"}
	}
	for _, d := range filepath.SplitList(path) {
		if d == "" || !filepath.IsAbs(d) {
			continue
		}
		for _, e := range exts {
			p, err := rn.checkProgram(filepath.Join(d, name+e), name, goos)
			if err == nil {
				return p, nil
			}
			if !errors.Is(err, fs.ErrNotExist) && refused == nil {
				refused = err
			}
		}
	}
	if refused != nil {
		return "", refused
	}
	if goos == "windows" {
		return "", fmt.Errorf("%s was not found as an .exe on PATH. On Windows many tools (gcloud.cmd, for one) are .cmd scripts, and cmd.exe argument injection cannot be ruled out, so agentctl refuses to run them: use Linux, macOS or a Docker agent", name)
	}
	return "", fmt.Errorf("%s was not found on PATH (install it, or put it in the Docker image)", name)
}

func (r *Runner) checkProgram(p, name, goos string) (string, error) {
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("the path of %s is not absolute", name)
	}
	if goos == "windows" {
		ext := strings.ToLower(filepath.Ext(p))
		if ext != ".exe" && ext != ".com" {
			return "", fmt.Errorf("%s is a %s file: agentctl refuses to run scripts through cmd.exe on Windows (argument injection cannot be ruled out); use Linux, macOS or a Docker agent", name, ext)
		}
	}
	fi, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() || (goos != "windows" && fi.Mode()&0o111 == 0) {
		return "", fmt.Errorf("%s is not an executable file", name)
	}
	if r.forbidden(p) {
		return "", fmt.Errorf("%s is inside the workspace or the agent's folders: refusing to run a program the agent could have written", name)
	}
	return p, nil
}

// limited keeps the first max bytes and counts the rest.
type limited struct {
	buf     bytes.Buffer
	max     int
	dropped int
}

func (l *limited) Write(p []byte) (int, error) {
	room := min(l.max-l.buf.Len(), len(p))
	if room > 0 {
		l.buf.Write(p[:room])
	}
	l.dropped += len(p) - max(room, 0)
	return len(p), nil
}
