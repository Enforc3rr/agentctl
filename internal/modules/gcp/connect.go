package gcp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// Connections for GCP are the entries of modules.gcp.projects:
// {name, project, configuration?} where configuration names a gcloud
// configuration, or {name, project, access_token_env}. A config without that
// list is one implicit connection named "default" (project, access_token_env
// or Application Default Credentials). The role spec field "connection" pins
// the connection; a spec "project" still overrides the connection's project.

const (
	legacyName = "default"
	// configurationKey is an internal config key set by scoped for a gcloud
	// configuration connection. A user-written key of that name is ignored.
	configurationKey = "\x00configuration"
	connNameKey      = "\x00connection"
	credentialsKey   = "\x00credentials"
	grantedKey       = "\x00granted"
)

var _ module.Connector = (*GCP)(nil)

var (
	nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	confRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`)
)

func (g *GCP) ConnectionField() string { return "connection" }

func projectList(cfg map[string]any) []map[string]any { return module.Maps(cfg, "projects") }

// scoped returns env with Config narrowed to one connection: project and
// access_token_env come from the entry, and a gcloud configuration is noted
// under configurationKey. The connection is the spec's "connection", else
// env.Connection, else the only entry. With no projects list the legacy keys
// stay as they are.
func scoped(env *module.Env, spec map[string]any) (*module.Env, error) {
	name := module.Str(spec, "connection")
	if name == "" {
		name = env.Connection
	}
	list := projectList(env.Config)
	cfg := make(map[string]any, len(env.Config)+2)
	for k, v := range env.Config {
		if k != configurationKey && k != connNameKey && k != grantedKey && k != credentialsKey {
			cfg[k] = v
		}
	}
	out := *env
	out.Config = cfg
	if len(list) == 0 {
		if name != "" && name != legacyName {
			return nil, fmt.Errorf("gcp: no connection %q: modules.gcp.projects is empty (the single configured project is %q)", name, legacyName)
		}
		return &out, nil
	}
	var e map[string]any
	switch {
	case name == "" && len(list) == 1:
		e = list[0]
	case name == "":
		return nil, errors.New("gcp: several projects are connected: name one with the role's connection field or set a default")
	default:
		for _, x := range list {
			if module.Str(x, "name") == name {
				e = x
			}
		}
		if e == nil {
			return nil, fmt.Errorf("gcp: no connection %q in modules.gcp.projects", name)
		}
	}
	delete(cfg, "project")
	delete(cfg, "access_token_env")
	cfg["project"] = module.Str(e, "project")
	cfg[connNameKey] = module.Str(e, "name")
	if conf := module.Str(e, "configuration"); conf != "" {
		if !confRe.MatchString(conf) {
			return nil, fmt.Errorf("gcp: connection %q: invalid gcloud configuration name %q (letters, digits, - and _, not starting with -)", module.Str(e, "name"), conf)
		}
		cfg[configurationKey] = conf
	} else if v := module.Str(e, "access_token_env"); v != "" {
		cfg["access_token_env"] = v
	} else if module.Str(e, "credentials") == "vm" {
		cfg[credentialsKey] = "vm"
	}
	return &out, nil
}

func (g *GCP) Connections(env *module.Env) ([]module.Connection, error) {
	list := projectList(env.Config)
	var out []module.Connection
	for _, e := range list {
		c := module.Connection{Name: module.Str(e, "name")}
		c.Label = c.Name + "  " + module.Str(e, "project")
		if conf := module.Str(e, "configuration"); conf != "" {
			c.Detail = "gcloud configuration " + conf
		} else if v := module.Str(e, "access_token_env"); v != "" {
			c.Detail = "access token in $" + v
		} else if module.Str(e, "credentials") == "vm" {
			c.Detail = "this server's own service account"
		} else {
			c.Detail = "Application Default Credentials"
		}
		if !module.HasFingerprint(env.CacheDir, c.Name) {
			c.Detail += module.NotConnectedHere
		}
		out = append(out, c)
	}
	if len(list) == 0 && (module.Str(env.Config, "project") != "" || module.Str(env.Config, "access_token_env") != "") {
		out = append(out, module.Connection{Name: legacyName, Label: legacyName + "  " + module.Str(env.Config, "project"), Detail: "the single project in modules.gcp"})
	}
	return out, nil
}

func (g *GCP) Disconnect(env *module.Env, name string) (*module.ConfigPatch, error) {
	for _, e := range projectList(env.Config) {
		if module.Str(e, "name") == name {
			if err := module.DeleteFingerprint(env.CacheDir, name); err != nil {
				return nil, err
			}
			return &module.ConfigPatch{Key: "projects", Remove: []string{name}}, nil
		}
	}
	if name == legacyName {
		return nil, errors.New("the default project is the single project setting: remove modules.gcp.project and access_token_env instead")
	}
	return nil, fmt.Errorf("no connection %q in modules.gcp.projects", name)
}

// ---------- gcloud ----------

// gcloudDir is where gcloud keeps its configurations.
func gcloudDir() string {
	if d := os.Getenv("CLOUDSDK_CONFIG"); d != "" {
		return d
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(h, ".config", "gcloud")
}

type gcloudConf struct{ name, project, account string }

// readConfigurations parses configurations/config_* (INI, [core] project and
// account). It only reads files.
func readConfigurations() ([]gcloudConf, error) {
	dir := gcloudDir()
	if dir == "" {
		return nil, nil
	}
	files, err := filepath.Glob(filepath.Join(dir, "configurations", "config_*"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	var out []gcloudConf
	for _, f := range files {
		name := strings.TrimPrefix(filepath.Base(f), "config_")
		if !confRe.MatchString(name) {
			continue
		}
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		c := gcloudConf{name: name}
		section := ""
		sc := bufio.NewScanner(fh)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			switch {
			case line == "" || line[0] == '#' || line[0] == ';':
			case line[0] == '[' && line[len(line)-1] == ']':
				section = line[1 : len(line)-1]
			case section == "core":
				if k, v, ok := strings.Cut(line, "="); ok {
					switch strings.TrimSpace(k) {
					case "project":
						c.project = strings.TrimSpace(v)
					case "account":
						c.account = strings.TrimSpace(v)
					}
				}
			}
		}
		fh.Close()
		out = append(out, c)
	}
	return out, nil
}

// gcloudEnv is the environment gcloud runs in: what it needs to find its
// configuration and nothing else (no tokens or agentctl variables).
func gcloudEnv() []string {
	var out []string
	for _, k := range []string{"PATH", "HOME", "USERPROFILE", "APPDATA", "SYSTEMROOT", "TMPDIR", "TEMP", "TMP", "LANG", "CLOUDSDK_CONFIG", "CLOUDSDK_PYTHON", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "SSL_CERT_FILE"} {
		if v := os.Getenv(k); v != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}

// googleOrLoopback reports whether a token may be sent to this endpoint.
func googleOrLoopback(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme == "https" && strings.HasSuffix(u.Hostname(), ".googleapis.com") {
		return true
	}
	return module.IsLoopbackURL(raw)
}

// gcloudToken runs `gcloud auth print-access-token --configuration NAME` by
// the absolute path resolved and pinned by the caller, directly (no shell),
// with a timeout and a filtered environment. gcloud's stderr is never put in
// the error: it can echo account names, paths or tokens.
func gcloudToken(ctx context.Context, gcloud, conf string) (string, error) {
	if !confRe.MatchString(conf) {
		return "", fmt.Errorf("gcp: invalid gcloud configuration name %q", conf)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, gcloud, "auth", "print-access-token", "--configuration", conf)
	cmd.Env = gcloudEnv()
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr // read to tell an expired sign-in apart; never shown
	if err := cmd.Run(); err != nil {
		if signInExpired(stderr.String()) {
			return "", expiredSignIn(err, conf)
		}
		// whatever the reason, gcloud's own words stay out: a plain sentence
		// and the one command that signs in again
		return "", &module.FixError{Problem: "gcloud could not sign in with configuration " + conf + ".", Command: loginCommand(conf), Err: err}
	}
	tok := strings.TrimSpace(out.String())
	if tok == "" {
		return "", fmt.Errorf("gcp: gcloud printed no token for configuration %s", conf)
	}
	return tok, nil
}

// ---------- discover and connect ----------

// activeConfiguration is the name gcloud uses when no configuration is named.
func activeConfiguration() string {
	if d := gcloudDir(); d != "" {
		if b, err := os.ReadFile(filepath.Join(d, "active_config")); err == nil {
			if n := strings.TrimSpace(string(b)); confRe.MatchString(n) {
				return n
			}
		}
	}
	return "default"
}

func (g *GCP) Discover(env *module.Env) (*module.ConnectStep, error) {
	step := &module.ConnectStep{
		Title:       "Connect a Google Cloud project",
		Hint:        "gcloud configurations on this machine",
		Headers:     []string{"Configuration", "Project", "Account"},
		Note:        "Connecting runs `gcloud auth print-access-token --configuration NAME` to get a token, then asks Google which IAM permissions it has on the project. Runs of agents with a configuration connection run gcloud the same way.",
		ManualLabel: "+ a project reached with an access token in an environment variable",
		Manual: []module.Field{
			{Name: "name", Type: "string", Required: true, Description: "connection name", Example: "prod"},
			{Name: "project", Type: "string", Required: true, Description: "project id", Example: "acme-prod"},
			{Name: "access_token_env", Type: "string", Required: true, Description: "env var holding an access token", Example: "AGENTCTL_GCP_ACCESS_TOKEN"},
		},
	}
	connected := map[string]bool{}
	connectedProject := map[string]bool{}
	for _, e := range projectList(env.Config) {
		if c := module.Str(e, "configuration"); c != "" {
			connected[c] = true
		}
		if module.Str(e, "credentials") == "vm" {
			connectedProject["vm"] = true
		}
	}
	confs, err := readConfigurations()
	if err != nil {
		return nil, err
	}
	active := activeConfiguration()
	var known []string
	for _, c := range confs {
		if c.project != "" {
			known = append(known, c.project)
		}
	}
	vm := vmInfo(env.Ctx, env.Fresh)
	if vm != nil {
		known = append(known, vm.Project)
	}
	known = dedupe(known)
	for _, c := range confs {
		cand := module.ConnectCandidate{
			ID: c.name, Name: c.project, Target: c.project, Identity: c.account, Connected: connected[c.name], Consent: true,
			Source:   "your gcloud, configuration " + c.name,
			Columns:  []string{c.name, c.project, c.account},
			Hint:     "runs gcloud to get a token",
			Selected: c.name == active,
		}
		if c.project == "" {
			cand.Name = c.name
			cand.Warning = "no project set in this configuration"
			cand.Ask = &module.CandidateAsk{Field: "project", Prompt: "Which project?", Suggestions: known}
			cand.Base = map[string]any{"configuration": c.name}
		}
		step.Candidates = append(step.Candidates, cand)
	}
	if vm != nil {
		vc := module.ConnectCandidate{
			ID: "vm", Name: vm.Project, Target: vm.Project, Identity: vm.Account, Connected: connectedProject["vm"],
			Source:  "this server's own service account",
			Columns: []string{"this server", vm.Project, vm.Account},
			Hint:    "uses the Google VM's own identity",
		}
		if !vm.canManageIAM() {
			vc.Warning = vmScopeWarning
		}
		step.Candidates = append(step.Candidates, vc)
	}
	step.Empty = "no gcloud configuration found on this machine: run `gcloud auth login`, then press r to look again"
	return step, nil
}

func dedupe(l []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range l {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// neededPermissions are what binding does: create a service account and
// change the project's IAM policy.
var neededPermissions = []string{"iam.serviceAccounts.create", "resourcemanager.projects.setIamPolicy"}

// verifyProject asks Cloud Resource Manager which of the permissions the
// token has on the project.
func (g *GCP) verifyProject(env *module.Env, name, project string) (string, module.Fingerprint, error) {
	c, err := g.client(env)
	if err != nil {
		return "", nil, err
	}
	var res struct {
		Permissions []string `json:"permissions"`
	}
	err = c.do("POST", c.crm+"/v1/projects/"+url.PathEscape(project)+":testIamPermissions", map[string]any{"permissions": neededPermissions}, &res)
	if err != nil {
		return "", nil, fmt.Errorf("%s: test permissions on %s: %w", name, project, err)
	}
	have := map[string]bool{}
	for _, p := range res.Permissions {
		have[p] = true
	}
	var missing []string
	for _, p := range neededPermissions {
		if !have[p] {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		return "", nil, fmt.Errorf("%s: missing %s on project %s", name, strings.Join(missing, " and "), project)
	}
	return fmt.Sprintf("%s: may create service accounts and set IAM policy on %s (testIamPermissions)", name, project), c.fp, nil
}

func (g *GCP) Connect(env *module.Env, picks map[string]string, manual map[string]any, consent []string) (*module.ConfigPatch, error) {
	patch := &module.ConfigPatch{Key: "projects"}
	taken := map[string]bool{}
	check := func(name string) error {
		if !nameRe.MatchString(name) {
			return fmt.Errorf("connection name %q: use letters, digits, . _ - (max 63)", name)
		}
		if name == legacyName || taken[name] {
			return fmt.Errorf("connection name %q is reserved or repeated", name)
		}
		taken[name] = true
		return nil
	}
	// try verifies one connection with its own scoped config.
	try := func(entry map[string]any) error {
		name := module.Str(entry, "name")
		e := *env
		e.Connection = ""
		cfg := map[string]any{}
		for k, v := range env.Config {
			if k != "projects" && k != "project" && k != "access_token_env" {
				cfg[k] = v
			}
		}
		cfg["projects"] = []any{entry}
		e.Config = cfg
		scopedEnv, err := scoped(&e, nil)
		if err != nil {
			return err
		}
		scopedEnv.Config[grantedKey] = true // the user just agreed
		line, fp, err := g.verifyProject(scopedEnv, name, module.Str(entry, "project"))
		if err != nil {
			var ae *apiError
			if errors.As(err, &ae) && ae.Status == 401 && module.Str(entry, "configuration") != "" {
				return expiredSignIn(err, module.Str(entry, "configuration"))
			}
			return err
		}
		if err := module.RecordFingerprint(env.CacheDir, name, fp); err != nil {
			return fmt.Errorf("%s: record this connection on this machine: %w", name, err)
		}
		patch.Add = append(patch.Add, entry)
		patch.Checked = append(patch.Checked, line)
		return nil
	}
	if len(picks) == 0 && module.Str(manual, "configuration") != "" {
		name, conf, project := module.Str(manual, "name"), module.Str(manual, "configuration"), module.Str(manual, "project")
		if err := check(name); err != nil {
			return nil, err
		}
		if !confRe.MatchString(conf) || project == "" {
			return nil, errors.New("a gcloud configuration and a project are needed")
		}
		if !contains(consent, conf) {
			return nil, fmt.Errorf("%s: connecting configuration %q runs gcloud to get a token and needs your consent", name, conf)
		}
		if err := try(map[string]any{"name": name, "project": project, "configuration": conf}); err != nil {
			return nil, err
		}
		return patch, nil
	}
	if len(picks) == 0 {
		name := module.Str(manual, "name")
		if name == "" {
			return nil, errors.New("pick a gcloud configuration or fill in the manual form")
		}
		if err := check(name); err != nil {
			return nil, err
		}
		project, envName := module.Str(manual, "project"), module.Str(manual, "access_token_env")
		if project == "" || envName == "" {
			return nil, errors.New("project and access_token_env are required")
		}
		if err := module.CheckEnvName("access_token_env", envName, "GOOGLE_OAUTH_ACCESS_TOKEN", "CLOUDSDK_AUTH_ACCESS_TOKEN"); err != nil {
			return nil, err
		}
		if err := try(map[string]any{"name": name, "project": project, "access_token_env": envName}); err != nil {
			return nil, err
		}
		return patch, nil
	}
	if name, ok := picks["vm"]; ok && len(picks) == 1 {
		vm := vmInfo(env.Ctx, env.Fresh)
		if vm == nil {
			return nil, errors.New("this machine is not a Google VM (or its metadata server did not answer)")
		}
		if !vm.canManageIAM() {
			return nil, &module.FriendlyError{Short: scopeProblem}
		}
		if err := check(name); err != nil {
			return nil, err
		}
		if err := try(map[string]any{"name": name, "project": vm.Project, "credentials": "vm"}); err != nil {
			return nil, err
		}
		return patch, nil
	}
	confs, err := readConfigurations()
	if err != nil {
		return nil, err
	}
	consented := map[string]bool{}
	for _, id := range consent {
		consented[id] = true
	}
	ids := make([]string, 0, len(picks))
	for id := range picks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		name := picks[id]
		var conf *gcloudConf
		for i := range confs {
			if confs[i].name == id {
				conf = &confs[i]
			}
		}
		if conf == nil {
			return nil, fmt.Errorf("gcloud configuration %q not found in %s", id, filepath.Join(gcloudDir(), "configurations"))
		}
		if err := check(name); err != nil {
			return nil, err
		}
		if !consented[id] {
			return nil, fmt.Errorf("%s: connecting configuration %q runs gcloud to get a token and needs your consent", name, id)
		}
		if conf.project == "" {
			return nil, fmt.Errorf("%s: configuration %q has no project (gcloud config set project ID --configuration %s)", name, id, id)
		}
		if err := try(map[string]any{"name": name, "project": conf.project, "configuration": id}); err != nil {
			return nil, err
		}
	}
	return patch, nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// signInExpired recognises gcloud's words for a sign-in that is gone or too
// old. The text itself is never shown or stored.
func signInExpired(stderr string) bool {
	l := strings.ToLower(stderr)
	for _, k := range []string{"reauthentication", "invalid_grant", "gcloud auth login", "you do not currently have an active account", "token has been expired"} {
		if strings.Contains(l, k) {
			return true
		}
	}
	return false
}

// loginCommand signs gcloud in again. The configuration is named when it is
// not the active one (--configuration is a flag every gcloud command takes).
func loginCommand(conf string) []string {
	if conf != "" && conf != activeConfiguration() && confRe.MatchString(conf) {
		return []string{"gcloud", "auth", "login", "--configuration", conf}
	}
	return []string{"gcloud", "auth", "login"}
}

func expiredSignIn(cause error, conf string) error {
	return &module.FixError{Problem: "Your gcloud sign-in has expired, so Google refused it.", Command: loginCommand(conf), Err: cause}
}
