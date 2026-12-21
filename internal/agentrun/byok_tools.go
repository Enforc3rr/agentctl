package agentrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentcmd"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// Limits of the tools.
const (
	maxToolOutput    = 30 << 10 // bytes returned by any tool
	maxReadFile      = 4 << 20  // largest file read_file or search looks at
	maxWriteFile     = 4 << 20
	maxListEntries   = 500
	maxSearchResults = 100
	defaultCmdSecs   = 120
	maxCmdSecs       = 600
)

// toolbox holds the agent's tools. File tools are confined to root.
type toolbox struct {
	root   string // the workdir, absolute, symlinks resolved
	env    []string
	access string
	log    func(format string, args ...any)
	// cmd runs the module command sets (read and edit access).
	cmd *agentcmd.Runner
}

func newToolbox(workdir string, env []string, access string, log func(string, ...any)) (*toolbox, error) {
	if workdir == "" {
		workdir, _ = os.Getwd()
	}
	abs, err := filepath.Abs(workdir)
	if err != nil {
		return nil, err
	}
	root, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("working folder: %w", err)
	}
	return &toolbox{root: root, env: env, access: access, log: log}, nil
}

func obj(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func num(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }

// defs lists the tools for the access level.
func (t *toolbox) defs() []toolDef {
	ds := []toolDef{
		{"read_file", "Read a text file in the working folder. Optionally only lines start_line..end_line (1-based). Long output is cut.",
			obj(map[string]any{"path": str("file path"), "start_line": num("first line, 1-based"), "end_line": num("last line, inclusive")}, "path")},
		{"list_dir", "List a folder in the working folder (default: the folder itself). Folders end with /.",
			obj(map[string]any{"path": str("folder path, default .")})},
		{"search", "Search files under a path for a regular expression (Go syntax). Returns path:line: text, at most 100 matches.",
			obj(map[string]any{"pattern": str("regular expression"), "path": str("folder or file, default .")}, "pattern")},
	}
	if t.access == model.AccessEdit || t.access == model.AccessFull {
		ds = append(ds,
			toolDef{"write_file", "Create or overwrite a file in the working folder (parent folders are created).",
				obj(map[string]any{"path": str("file path"), "content": str("the whole new content")}, "path", "content")},
			toolDef{"edit_file", "Replace one exact occurrence of old_string with new_string in a file. Fails if old_string is not found or is found more than once.",
				obj(map[string]any{"path": str("file path"), "old_string": str("exact text to replace, unique in the file"), "new_string": str("replacement")}, "path", "old_string", "new_string")})
	}
	if t.cmd != nil && t.access != model.AccessFull {
		ds = append(ds, toolDef{agentcmd.ToolName, t.cmd.Rules.Description(), agentcmd.InputSchema()})
	}
	if t.access == model.AccessFull {
		ds = append(ds, toolDef{"run_command", fmt.Sprintf("Run a shell command in the working folder. It has this agent's cloud credentials in its environment. Default timeout %ds, at most %ds. Output is cut at 30 KB.", defaultCmdSecs, maxCmdSecs),
			obj(map[string]any{"command": str("the shell command"), "timeout_seconds": num("timeout in seconds")}, "command")})
	}
	return ds
}

// call runs a tool. The error text goes back to the model as an error result.
func (t *toolbox) call(ctx context.Context, name, args string) (out string, err error) {
	var a map[string]json.RawMessage
	if strings.TrimSpace(args) == "" {
		args = "{}"
	}
	if e := json.Unmarshal([]byte(args), &a); e != nil || a == nil {
		return "", errors.New("the arguments are not a valid JSON object; send them again as one JSON object")
	}
	s := func(k string) string {
		var v string
		_ = json.Unmarshal(a[k], &v)
		return v
	}
	n := func(k string) int {
		var v int
		_ = json.Unmarshal(a[k], &v)
		return v
	}
	allowed := false
	for _, d := range t.defs() {
		allowed = allowed || d.Name == name
	}
	if !allowed {
		return "", fmt.Errorf("unknown tool %q (not available at access level %s)", name, t.access)
	}
	switch name {
	case "read_file":
		t.log("tool read_file path=%s", cutRunes(s("path"), 100))
		return t.readFile(s("path"), n("start_line"), n("end_line"))
	case "list_dir":
		t.log("tool list_dir path=%s", cutRunes(s("path"), 100))
		return t.listDir(s("path"))
	case "search":
		t.log("tool search pattern=%s path=%s", cutRunes(s("pattern"), 60), cutRunes(s("path"), 100))
		return t.search(ctx, s("pattern"), s("path"))
	case "write_file":
		t.log("tool write_file path=%s bytes=%d", cutRunes(s("path"), 100), len(s("content")))
		return t.writeFile(s("path"), s("content"))
	case "edit_file":
		t.log("tool edit_file path=%s", cutRunes(s("path"), 100))
		return t.editFile(s("path"), s("old_string"), s("new_string"))
	case "run_command":
		if t.access != model.AccessFull {
			return t.runArgv(ctx, a)
		}
		t.log("tool run_command command=%s", cutRunes(strings.ReplaceAll(s("command"), "\n", " "), 80))
		return t.runCommand(ctx, s("command"), n("timeout_seconds"))
	}
	return "", fmt.Errorf("unknown tool %q", name)
}

// runArgv is run_command at read and edit access: argv through the command
// rules, no shell. The call and the refusal are in the transcript like any tool.
func (t *toolbox) runArgv(ctx context.Context, a map[string]json.RawMessage) (string, error) {
	var argv []string
	if len(a) != 1 || json.Unmarshal(a["argv"], &argv) != nil {
		return "", errors.New("run_command takes only argv, a list of strings: {\"argv\": [\"program\", \"arg\"]}")
	}
	t.log("tool run_command argv=%s", cutRunes(strings.ReplaceAll(strings.Join(argv, " "), "\n", " "), 80))
	r := t.cmd.Run(ctx, argv)
	if r.IsError {
		return "", errors.New(r.Text)
	}
	return capOutput(r.Text), nil
}

// confine resolves p (relative to the working folder, or absolute) and
// returns the real path, which must lie inside the working folder after
// symlinks are resolved. A path that does not exist yet is checked through its
// nearest existing parent.
func (t *toolbox) confine(p string) (string, error) {
	if p == "" {
		p = "."
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(t.root, p)
	}
	p = filepath.Clean(p)
	real, err := resolveExisting(p)
	if err != nil {
		return "", err
	}
	if !within(real, t.root) {
		return "", fmt.Errorf("%s is outside the working folder", p)
	}
	return real, nil
}

// protectedNames are never written, at any depth: a folder or file that makes
// other programs run code (git hooks and config, direnv, editor tasks, agent
// tool configuration). Reading them is fine. Compared case-insensitively.
var protectedNames = []string{".git", ".envrc", ".vscode", ".idea", ".claude", ".codex", ".agents", ".mcp.json"}

// protectedPath reports the protected component in p (relative to root), if any.
func protectedPath(rel string) (string, bool) {
	for _, c := range strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' }) {
		for _, n := range protectedNames {
			if strings.EqualFold(c, n) {
				return n, true
			}
		}
	}
	return "", false
}

// confineWrite is confine for paths that will be written: it also refuses
// protectedNames, both in the path as given and after symlinks are resolved.
func (t *toolbox) confineWrite(path string) (string, error) {
	p, err := t.confine(path)
	if err != nil {
		return "", err
	}
	given := path
	if filepath.IsAbs(path) {
		given = t.rel(filepath.Clean(path))
	}
	for _, rel := range []string{given, t.rel(p)} {
		if n, bad := protectedPath(rel); bad {
			return "", fmt.Errorf("writing to %s is not allowed (%s paths can run code or change tool settings); ask the operator to change it", path, n)
		}
	}
	return p, nil
}

// regularFile checks that p (already resolved) is a regular file, so a FIFO
// or device cannot make a read or an edit block.
func regularFile(p string) (os.FileInfo, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		return nil, errors.New("is a folder: use list_dir")
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	return fi, nil
}

// writeAtomic writes through a temp file in the same folder and renames it, so
// a hard link to the old file is not written through.
func writeAtomic(p string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(p), ".agentctl-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

func within(p, root string) bool {
	r, err := filepath.Rel(root, p)
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

// resolveExisting is EvalSymlinks that also works for paths that do not exist
// yet (the nearest existing parent is resolved and the rest appended). A
// dangling symlink is refused: writing through it would leave the folder.
func resolveExisting(p string) (string, error) {
	r, err := filepath.EvalSymlinks(p)
	if err == nil {
		return r, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if _, lerr := os.Lstat(p); lerr == nil {
		return "", fmt.Errorf("%s is a symlink to a missing target", p)
	}
	parent := filepath.Dir(p)
	if parent == p {
		return "", err
	}
	rp, err := resolveExisting(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(rp, filepath.Base(p)), nil
}

// cap cuts tool output at maxToolOutput bytes (on a character boundary).
func capOutput(s string) string {
	if len(s) <= maxToolOutput {
		return s
	}
	return Truncate(s, maxToolOutput)
}

func (t *toolbox) rel(p string) string {
	if r, err := filepath.Rel(t.root, p); err == nil {
		return filepath.ToSlash(r)
	}
	return p
}

func (t *toolbox) readFile(path string, from, to int) (string, error) {
	p, err := t.confine(path)
	if err != nil {
		return "", err
	}
	fi, err := regularFile(p)
	if err != nil {
		return "", fmt.Errorf("%s: %v", path, err)
	}
	if fi.Size() > maxReadFile {
		return "", fmt.Errorf("file is %d bytes, over the %d byte limit: read a part with search", fi.Size(), maxReadFile)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return "", errors.New("binary file")
	}
	text := strings.ToValidUTF8(string(b), "�")
	if from > 0 || to > 0 {
		lines := strings.Split(text, "\n")
		if from < 1 {
			from = 1
		}
		if to < 1 || to > len(lines) {
			to = len(lines)
		}
		if from > to {
			return "", fmt.Errorf("start_line %d is past end_line/the end of the file (%d lines)", from, len(lines))
		}
		text = strings.Join(lines[from-1:to], "\n")
	}
	return capOutput(text), nil
}

func (t *toolbox) listDir(path string) (string, error) {
	p, err := t.confine(path)
	if err != nil {
		return "", err
	}
	es, err := os.ReadDir(p)
	if err != nil {
		return "", err
	}
	var names []string
	for _, e := range es {
		n := e.Name()
		if e.IsDir() {
			n += "/"
		}
		names = append(names, n)
	}
	sort.Strings(names)
	note := ""
	if len(names) > maxListEntries {
		note = fmt.Sprintf("\n[... %d more entries not shown]", len(names)-maxListEntries)
		names = names[:maxListEntries]
	}
	if len(names) == 0 {
		return "(empty folder)", nil
	}
	return capOutput(strings.Join(names, "\n") + note), nil
}

func (t *toolbox) search(ctx context.Context, pattern, path string) (string, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", fmt.Errorf("bad pattern: %v", err)
	}
	start, err := t.confine(path)
	if err != nil {
		return "", err
	}
	var out []string
	count := 0
	walkErr := filepath.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return ctx.Err() // unreadable entries are skipped
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() { // symlinks are not followed
			return nil
		}
		if fi, err := d.Info(); err != nil || fi.Size() > 1<<20 {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil || bytes.IndexByte(b, 0) >= 0 {
			return nil
		}
		for i, line := range strings.Split(string(b), "\n") {
			if re.MatchString(line) {
				out = append(out, fmt.Sprintf("%s:%d: %s", t.rel(p), i+1, cutRunes(strings.TrimRight(line, "\r"), 300)))
				if count++; count >= maxSearchResults {
					return fs.SkipAll
				}
			}
		}
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, fs.SkipAll) {
		return "", walkErr
	}
	if len(out) == 0 {
		return "no matches", nil
	}
	res := strings.Join(out, "\n")
	if count >= maxSearchResults {
		res += fmt.Sprintf("\n[... stopped at %d matches]", maxSearchResults)
	}
	return capOutput(res), nil
}

func (t *toolbox) writeFile(path, content string) (string, error) {
	if len(content) > maxWriteFile {
		return "", fmt.Errorf("content is over %d bytes", maxWriteFile)
	}
	if path == "" {
		return "", errors.New("path is required")
	}
	p, err := t.confineWrite(path)
	if err != nil {
		return "", err
	}
	if fi, err := os.Lstat(p); err == nil && !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s exists and is not a regular file", path)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	// The parent now exists: check again, in case it was made through a symlink.
	if p2, err := t.confineWrite(path); err != nil || p2 != p {
		return "", errors.New("path changed while writing; refusing")
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Lstat(p); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := writeAtomic(p, []byte(content), mode); err != nil {
		return "", err
	}
	return fmt.Sprintf("wrote %d bytes to %s", len(content), t.rel(p)), nil
}

func (t *toolbox) editFile(path, old, repl string) (string, error) {
	if old == "" {
		return "", errors.New("old_string is empty")
	}
	p, err := t.confineWrite(path)
	if err != nil {
		return "", err
	}
	fi, err := regularFile(p)
	if err != nil {
		return "", fmt.Errorf("%s: %v", path, err)
	}
	if fi.Size() > maxReadFile {
		return "", fmt.Errorf("file is %d bytes, over the %d byte limit", fi.Size(), maxReadFile)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	switch n := strings.Count(string(b), old); {
	case n == 0:
		return "", errors.New("old_string was not found in the file")
	case n > 1:
		return "", fmt.Errorf("old_string was found %d times: add surrounding text so it is unique", n)
	}
	out := strings.Replace(string(b), old, repl, 1)
	if len(out) > maxWriteFile {
		return "", fmt.Errorf("the result would be over %d bytes", maxWriteFile)
	}
	if err := writeAtomic(p, []byte(out), fi.Mode().Perm()); err != nil {
		return "", err
	}
	return "edited " + t.rel(p), nil
}

// limitedBuffer keeps the first max bytes written and counts the rest.
type limitedBuffer struct {
	buf     bytes.Buffer
	max     int
	dropped int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	room := l.max - l.buf.Len()
	if room > len(p) {
		room = len(p)
	}
	if room > 0 {
		l.buf.Write(p[:room])
	}
	l.dropped += len(p) - max(room, 0)
	return len(p), nil
}

func (t *toolbox) runCommand(ctx context.Context, command string, secs int) (string, error) {
	if strings.TrimSpace(command) == "" {
		return "", errors.New("command is empty")
	}
	if secs <= 0 {
		secs = defaultCmdSecs
	}
	secs = min(secs, maxCmdSecs)
	tctx, cancel := context.WithTimeout(ctx, time.Duration(secs)*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(tctx, "cmd", "/C", command)
	} else {
		cmd = exec.CommandContext(tctx, "sh", "-c", command)
	}
	cmd.Dir = t.root
	cmd.Env = t.env
	cmd.WaitDelay = 3 * time.Second
	ownGroup(cmd) // timeout or cancel kills the command's whole process group
	lb := &limitedBuffer{max: maxToolOutput}
	cmd.Stdout, cmd.Stderr = lb, lb
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	out := strings.ToValidUTF8(lb.buf.String(), "�")
	if lb.dropped > 0 {
		out += fmt.Sprintf("\n[... output cut: %d more bytes]", lb.dropped)
	}
	switch {
	case errors.Is(tctx.Err(), context.DeadlineExceeded):
		return "", fmt.Errorf("%s\n[timed out after %ds; the command was killed]", out, secs)
	case runErr != nil:
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			return "", fmt.Errorf("%s\n[exit status %d]", out, ee.ExitCode())
		}
		return "", runErr
	}
	if out == "" {
		out = "(no output)"
	}
	return out, nil
}
