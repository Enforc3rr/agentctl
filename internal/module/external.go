package module

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// ExternalPrefix is the executable name prefix for plugin modules.
// A plugin named "slack" is an executable called agentctl-module-slack.
const ExternalPrefix = "agentctl-module-"

// infoTimeout caps the `info` call: it should answer at once.
var infoTimeout = 30 * time.Second

// ProtocolVersion is the plugin protocol version sent in every request.
const ProtocolVersion = 1

// Request is sent to an external module as JSON on stdin.
// The method is also passed as the first argument.
type Request struct {
	Protocol int               `json:"protocol"`
	Method   string            `json:"method"` // info | validate | catalog | bind | unbind | credentials | effective | check | permissions | add_permissions | remove_permissions | usage
	Config   map[string]any    `json:"config"`
	Spec     map[string]any    `json:"spec,omitempty"`
	Query    string            `json:"query,omitempty"`
	Target   *Target           `json:"target,omitempty"`
	DryRun   bool              `json:"dry_run,omitempty"`
	Secrets  map[string]string `json:"secrets,omitempty"`
	CacheDir string            `json:"cache_dir,omitempty"`
	IDs      []string          `json:"ids,omitempty"`
	// Answers and Roles are sent with the flow methods match_roles and
	// build_role (capability "flow").
	Answers map[string]string `json:"answers,omitempty"`
	Roles   []*model.Role     `json:"roles,omitempty"`
	// Name, Picks, Manual and Consent are sent with the connections
	// methods connect and disconnect (capability "connections").
	Name    string            `json:"name,omitempty"`
	Picks   map[string]string `json:"picks,omitempty"`
	Manual  map[string]any    `json:"manual,omitempty"`
	Consent []string          `json:"consent,omitempty"`

	maxOut int // when > 0, the most stdout bytes accepted (not sent)
}

// Response is read from an external module's stdout as JSON.
type Response struct {
	Error       string            `json:"error,omitempty"`
	Info        *Info             `json:"info,omitempty"`
	Permissions []Permission      `json:"permissions,omitempty"`
	Changes     []Change          `json:"changes,omitempty"`
	State       map[string]string `json:"state,omitempty"`
	Credentials *Credentials      `json:"credentials,omitempty"`
	Effective   []string          `json:"effective,omitempty"`
	Detail      string            `json:"detail,omitempty"`
	IDs         []string          `json:"ids,omitempty"`
	Spec        map[string]any    `json:"spec,omitempty"`
	Usage       *Usage            `json:"usage,omitempty"`
	Flow        *Flow             `json:"flow,omitempty"`
	Matches     []RoleMatch       `json:"matches,omitempty"`
	Draft       *RoleDraft        `json:"draft,omitempty"`
	// Answers of the connections methods: connections (with the name of the
	// role spec field that pins one), discover, connect and disconnect.
	Connections     []Connection `json:"connections,omitempty"`
	ConnectionField string       `json:"connection_field,omitempty"`
	Step            *ConnectStep `json:"step,omitempty"`
	Patch           *ConfigPatch `json:"patch,omitempty"`
	// Answers of the commands methods (capability "commands").
	CommandSets []CommandSet `json:"command_sets,omitempty"`
	CommandEnv  *CommandEnv  `json:"command_env,omitempty"`
}

// External runs a plugin executable.
type External struct {
	name    string
	path    string
	mu      sync.Mutex
	info    *Info
	infoErr error
	field   string // the connection field, learned from `connections`
}

// Discover finds agentctl-module-* executables in dirs and on PATH.
// Earlier dirs win. Built-in names are skipped.
func Discover(dirs ...string) []*External {
	all := append([]string{}, dirs...)
	all = append(all, filepath.SplitList(os.Getenv("PATH"))...)
	seen := map[string]bool{}
	var out []*External
	for _, d := range all {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			n := e.Name()
			if !strings.HasPrefix(n, ExternalPrefix) || e.IsDir() {
				continue
			}
			name, ok := pluginName(n)
			if !ok || seen[name] {
				continue
			}
			if _, ok := Builtin(name); ok {
				continue
			}
			p := filepath.Join(d, n)
			st, err := os.Stat(p)
			if err != nil || (goruntime.GOOS != "windows" && st.Mode()&0o111 == 0) {
				continue
			}
			seen[name] = true
			out = append(out, &External{name: name, path: p})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

// pluginName returns the module name for a file called agentctl-module-<name>.
// Windows has no execute bit, so there a plugin must be an .exe.
func pluginName(file string) (string, bool) {
	n := strings.TrimPrefix(file, ExternalPrefix)
	if goruntime.GOOS == "windows" {
		if !strings.EqualFold(filepath.Ext(n), ".exe") {
			return "", false
		}
		n = n[:len(n)-len(".exe")]
	}
	return n, n != ""
}

// NewExternal wraps a plugin executable.
func NewExternal(name, path string) *External { return &External{name: name, path: path} }

func (e *External) call(env *Env, req Request) (*Response, error) {
	req.Protocol = ProtocolVersion
	if env != nil {
		req.Config = env.Config
		req.CacheDir = env.CacheDir
	}
	if req.Config == nil {
		req.Config = map[string]any{}
	}
	// Pass the secrets the config asks for by name (config key "secrets": [names]).
	if env != nil && env.Secret != nil {
		for _, s := range StrList(req.Config, "secrets") {
			v, err := env.Secret(s)
			if err != nil {
				return nil, err
			}
			if req.Secrets == nil {
				req.Secrets = map[string]string{}
			}
			req.Secrets[s] = v
		}
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	if env != nil && env.Ctx != nil {
		ctx = env.Ctx
	}
	timeout := 5 * time.Minute
	if req.Method == "info" {
		// info only describes the plugin; it runs outside any caller's
		// timeout (doctor, role checks), so keep a hung plugin short-lived.
		timeout = infoTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.path, req.Method)
	// If a child the plugin started keeps stdout open after the plugin exits
	// or is killed, stop waiting for the pipes 2 s later instead of hanging.
	// Plugins must not leave daemons attached to stdout.
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdin = bytes.NewReader(body)
	var stdout, stderr bytes.Buffer
	var out io.Writer = &stdout
	lw := &limitWriter{w: &stdout, max: req.maxOut}
	if req.maxOut > 0 {
		out = lw
	}
	cmd.Stdout = out
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	if lw.over {
		return nil, fmt.Errorf("module %s %s: output is larger than %d bytes", e.name, req.Method, req.maxOut)
	}
	var resp Response
	if stdout.Len() > 0 {
		if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
			return nil, fmt.Errorf("module %s: bad JSON on stdout: %w (stderr: %s)", e.name, err, strings.TrimSpace(stderr.String()))
		}
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("module %s: %s", e.name, resp.Error)
	}
	if runErr != nil {
		return nil, fmt.Errorf("module %s %s: %w: %s", e.name, req.Method, runErr, strings.TrimSpace(stderr.String()))
	}
	return &resp, nil
}

// Info asks the plugin to describe itself. A successful answer is cached; a
// failed one is retried on the next call (InfoErr has the last failure).
func (e *External) Info() Info {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.info != nil {
		return *e.info
	}
	info := Info{Name: e.name, Description: "external module"}
	resp, err := e.call(nil, Request{Method: "info"})
	if err == nil && resp.Info != nil {
		info = *resp.Info
	} else if err == nil {
		err = fmt.Errorf("module %s: info returned no info", e.name)
	}
	info.Name = e.name
	info.External = true
	info.Path = e.path
	e.infoErr = err
	if err != nil {
		info.Description = "external module (info failed: " + err.Error() + ")"
		return info
	}
	e.info = &info
	return info
}

// InfoErr returns the error of the last failed `info` call, or nil.
func (e *External) InfoErr() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.infoErr
}

func (e *External) ValidateRole(env *Env, spec map[string]any) error {
	_, err := e.call(env, Request{Method: "validate", Spec: spec})
	return err
}

func (e *External) Catalog(env *Env, query string) ([]Permission, error) {
	resp, err := e.call(env, Request{Method: "catalog", Query: query})
	if err != nil {
		return nil, err
	}
	return Filter(resp.Permissions, query), nil
}

func (e *External) Bind(env *Env, t Target, dryRun bool) ([]Change, map[string]string, error) {
	resp, err := e.call(env, Request{Method: "bind", Target: &t, DryRun: dryRun})
	if err != nil {
		return nil, nil, err
	}
	return resp.Changes, resp.State, nil
}

func (e *External) Unbind(env *Env, t Target, dryRun bool) ([]Change, error) {
	resp, err := e.call(env, Request{Method: "unbind", Target: &t, DryRun: dryRun})
	if err != nil {
		return nil, err
	}
	return resp.Changes, nil
}

func (e *External) Credentials(env *Env, t Target) (*Credentials, error) {
	resp, err := e.call(env, Request{Method: "credentials", Target: &t})
	if err != nil {
		return nil, err
	}
	if resp.Credentials == nil {
		return &Credentials{}, nil
	}
	return resp.Credentials, nil
}

func (e *External) Effective(env *Env, t Target) ([]string, error) {
	resp, err := e.call(env, Request{Method: "effective", Target: &t})
	if err != nil {
		return nil, err
	}
	return resp.Effective, nil
}

// Name is the plugin's module name (from its file name; runs nothing).
func (e *External) Name() string { return e.name }

// Path is the plugin executable's path.
func (e *External) Path() string { return e.path }

// limitWriter passes at most max bytes on and records that more came.
type limitWriter struct {
	w    io.Writer
	max  int
	n    int
	over bool
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if l.n+len(p) > l.max {
		l.over = true
		return 0, fmt.Errorf("output over %d bytes", l.max)
	}
	l.n += len(p)
	return l.w.Write(p)
}
