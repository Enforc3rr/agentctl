// Package kubernetes gives each agent a ServiceAccount with a namespaced Role
// or ClusterRole binding. Credentials are short-lived TokenRequest tokens in a
// generated kubeconfig. Entry point: Kube (module.Module), registered
// from init. It must not import anything from agentctl except package module.
package kubernetes

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Enforc3rr/agentctl/internal/module"
)

func init() { module.Register(&Kube{}) }

const (
	rbacAPI      = "/apis/rbac.authorization.k8s.io/v1"
	managedLabel = "app.kubernetes.io/managed-by"
	agentLabel   = "agentctl/agent"
	roleLabel    = "agentctl/role"
	agentIDLabel = "agentctl/agent-id"
)

// Kube is the built-in kubernetes module.
type Kube struct{}

func (k *Kube) Info() module.Info {
	return module.Info{
		Name:        "kubernetes",
		Description: "Kubernetes: one ServiceAccount per agent, namespaced Role/ClusterRole bindings, TokenRequest tokens",
		Config: []module.Field{
			{Name: "kubeconfig", Type: "string", Description: "kubeconfig path (default $KUBECONFIG or ~/.kube/config)", Example: "~/.kube/config"},
			{Name: "context", Type: "string", Description: "kubeconfig context (default: current-context)", Example: "prod-cluster"},
			{Name: "server", Type: "string", Description: "API server URL, instead of a kubeconfig", Example: "https://10.0.0.1:6443"},
			{Name: "token_env", Type: "string", Description: "env var holding an admin bearer token (with server)", Example: "AGENTCTL_KUBE_ADMIN_TOKEN"},
			{Name: "token_secret", Type: "string", Description: "name of an agentctl secret holding an admin bearer token (with server)", Example: "kube-admin-token"},
			{Name: "token", Type: "string", Description: "admin bearer token in plain agentctl.yaml, which is committed: use token_secret or token_env instead"},
			{Name: "ca_file", Type: "string", Description: "CA bundle for server"},
			{Name: "insecure", Type: "bool", Description: "skip TLS verification (testing only)"},
			{Name: "clusters", Type: "[]map", Description: "named connections: {name, context, kubeconfig?} or {name, server, token_secret|token_env, ca_file?}; without it the settings above are one connection named default", Example: "[{name: staging, context: gke_proj_eu_staging}]"},
		},
		RoleSpec: []module.Field{
			{Name: "namespace", Type: "string", Required: true, Description: "namespace the agent gets access in", Example: "default"},
			{Name: "cluster_role", Type: "string", Description: "existing ClusterRole to bind in the namespace (or use rules)", Example: "view"},
			{Name: "rules", Type: "[]map", Description: "RBAC rules for a dedicated Role", Example: "[{apiGroups: [\"\"], resources: [pods], verbs: [get, list]}]"},
			{Name: "token_seconds", Type: "int", Description: "token lifetime (default 3600, min 600)", Example: "3600"},
			{Name: "cluster", Type: "string", Description: "name of the connection (modules.kubernetes.clusters) to bind in; default: this machine's default, else the only one", Example: "staging"},
		},
	}
}

// ---------- connection ----------

type conn struct {
	server string
	token  string
	caData []byte
	insec  bool
	http   *http.Client
	ctx    context.Context
	fp     module.Fingerprint // what buildConn pinned (see module.CheckFingerprint)
}

// execSpec is a kubeconfig user's exec credential plugin.
type execSpec struct {
	APIVersion string   `yaml:"apiVersion"`
	Command    string   `yaml:"command"`
	Args       []string `yaml:"args"`
	Env        []struct {
		Name  string `yaml:"name"`
		Value string `yaml:"value"`
	} `yaml:"env"`
}

func (e *execSpec) envList() []string {
	var out []string
	for _, x := range e.Env {
		out = append(out, x.Name+"="+x.Value)
	}
	return out
}

type kubeconfig struct {
	CurrentContext string `yaml:"current-context"`
	Clusters       []struct {
		Name    string `yaml:"name"`
		Cluster struct {
			Server   string `yaml:"server"`
			CA       string `yaml:"certificate-authority"`
			CAData   string `yaml:"certificate-authority-data"`
			Insecure bool   `yaml:"insecure-skip-tls-verify"`
		} `yaml:"cluster"`
	} `yaml:"clusters"`
	Contexts []struct {
		Name    string `yaml:"name"`
		Context struct {
			Cluster   string `yaml:"cluster"`
			User      string `yaml:"user"`
			Namespace string `yaml:"namespace"`
		} `yaml:"context"`
	} `yaml:"contexts"`
	Users []struct {
		Name string `yaml:"name"`
		User struct {
			Token      string    `yaml:"token"`
			TokenFile  string    `yaml:"tokenFile"`
			Cert       string    `yaml:"client-certificate"`
			CertData   string    `yaml:"client-certificate-data"`
			Key        string    `yaml:"client-key"`
			KeyData    string    `yaml:"client-key-data"`
			Exec       *execSpec `yaml:"exec"`
			AuthPlugin any       `yaml:"auth-provider"`
		} `yaml:"user"`
	} `yaml:"users"`
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[2:])
		}
	}
	return p
}

func readFileOrData(file, data, base string) ([]byte, error) {
	if data != "" {
		return base64.StdEncoding.DecodeString(data)
	}
	if file == "" {
		return nil, nil
	}
	file = expandHome(file)
	if !filepath.IsAbs(file) && base != "" {
		file = filepath.Join(base, file)
	}
	return os.ReadFile(file)
}

// connect opens the connection for a role: cluster is the role spec's cluster
// field, else env.Connection, else the legacy single config.
func connect(env *module.Env, cluster string) (*conn, error) {
	cfg, err := clusterConfig(env, cluster)
	if err != nil {
		return nil, err
	}
	return buildConn(env, cfg, false)
}

// buildConn turns one connection's settings (the legacy top-level keys, or a
// clusters entry in the same shape) into a client. For a named connection it
// computes a fingerprint of everything that decides where the credential goes
// or what runs (kubeconfig path, context, server, CA, insecure flag, auth
// method, exec command by absolute path) and refuses unless it equals what
// Connect recorded on this machine; granted is true only inside Connect, which
// then records c.fp. Nothing is sent or run before that check.
func buildConn(env *module.Env, cfg map[string]any, granted bool) (*conn, error) {
	ctx := env.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	c := &conn{ctx: ctx}
	fp := module.Fingerprint{}
	connName := module.Str(cfg, nameKey)
	var certPEM, keyPEM []byte
	var pending *execSpec
	var pendingCmd, userName string
	if server := module.Str(cfg, "server"); server != "" {
		if err := module.CheckEndpoint("modules.kubernetes.server", server); err != nil {
			return nil, err
		}
		if err := module.CheckEnvName("modules.kubernetes.token_env", module.Str(cfg, "token_env"), "KUBE_TOKEN"); err != nil {
			return nil, err
		}
		c.server = server
		c.token = module.Str(cfg, "token")
		fp["server"] = strings.TrimRight(server, "/")
		fp["token_secret"], fp["token_env"] = module.Str(cfg, "token_secret"), module.Str(cfg, "token_env")
		if n := module.Str(cfg, "token_secret"); n != "" && env.Secret != nil {
			v, err := env.Secret(n)
			if err != nil {
				return nil, fmt.Errorf("kubernetes: token_secret: %w", err)
			}
			c.token = v
		}
		if n := module.Str(cfg, "token_env"); n != "" {
			c.token = os.Getenv(n)
			if c.token == "" {
				return nil, fmt.Errorf("kubernetes: env var %s (token_env) is empty", n)
			}
		}
		c.insec = module.Bool(cfg, "insecure")
		fp["insecure"] = fmt.Sprint(c.insec)
		if f := module.Str(cfg, "ca_file"); f != "" {
			abs, _ := filepath.Abs(expandHome(f))
			b, err := os.ReadFile(abs)
			if err != nil {
				return nil, err
			}
			c.caData = b
			fp["ca_file"], fp["ca"] = abs, module.HashBytes(b)
		}
	} else {
		path := kubeconfigPath(cfg)
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("kubernetes: read kubeconfig: %w (set modules.kubernetes.kubeconfig or server)", err)
		}
		var kc kubeconfig
		if err := yaml.Unmarshal(data, &kc); err != nil {
			return nil, fmt.Errorf("kubernetes: parse %s: %w", path, err)
		}
		name := module.Str(cfg, "context")
		if name == "" {
			name = kc.CurrentContext
		}
		var clusterName string
		for _, x := range kc.Contexts {
			if x.Name == name {
				clusterName, userName = x.Context.Cluster, x.Context.User
			}
		}
		if clusterName == "" {
			return nil, fmt.Errorf("kubernetes: context %q not found in %s", name, path)
		}
		fp["kubeconfig"], fp["context"], fp["user"] = path, name, userName
		base := filepath.Dir(path)
		for _, cl := range kc.Clusters {
			if cl.Name == clusterName {
				c.server = cl.Cluster.Server
				c.insec = cl.Cluster.Insecure
				if c.caData, err = readFileOrData(cl.Cluster.CA, cl.Cluster.CAData, base); err != nil {
					return nil, fmt.Errorf("kubernetes: cluster CA: %w", err)
				}
				fp["server"], fp["insecure"] = strings.TrimRight(c.server, "/"), fmt.Sprint(c.insec)
				fp["ca"] = module.HashBytes(c.caData)
			}
		}
		for _, u := range kc.Users {
			if u.Name != userName {
				continue
			}
			c.token = u.User.Token
			fp["auth"] = "none"
			if c.token != "" {
				fp["auth"] = "token"
			}
			if c.token == "" && u.User.TokenFile != "" {
				tf, _ := filepath.Abs(expandHome(u.User.TokenFile))
				if module.InsideWorkspace(tf) || module.InsideWorkspace(path) {
					return nil, fmt.Errorf("kubernetes: tokenFile %s (kubeconfig %s) is inside the workspace: refused", tf, path)
				}
				b, err := os.ReadFile(tf)
				if err != nil {
					return nil, err
				}
				c.token = strings.TrimSpace(string(b))
				fp["auth"], fp["token_file"] = "tokenFile", tf
			}
			if certPEM, err = readFileOrData(u.User.Cert, u.User.CertData, base); err != nil {
				return nil, err
			}
			if keyPEM, err = readFileOrData(u.User.Key, u.User.KeyData, base); err != nil {
				return nil, err
			}
			if certPEM != nil {
				fp["client_cert"], fp["client_key_file"] = module.HashBytes(certPEM), u.User.Key
			}
			if c.token == "" && certPEM == nil && (u.User.Exec != nil || u.User.AuthPlugin != nil) {
				if u.User.Exec == nil {
					return nil, errors.New("kubernetes: this cluster signs in with an auth-provider plugin, which agentctl does not run; use an exec plugin or a token")
				}
				abs, err := module.ResolveCommand(u.User.Exec.Command)
				if err != nil {
					return nil, fmt.Errorf("kubernetes: user %q exec plugin: %w", userName, err)
				}
				resolved := *u.User.Exec
				resolved.Command = abs
				fp["auth"], fp["exec_command"], fp["exec"] = "exec", abs, execHash(&resolved)
				pending, pendingCmd = &resolved, abs
			}
		}
		if c.server == "" {
			return nil, fmt.Errorf("kubernetes: cluster %q has no server", clusterName)
		}
	}
	c.server = strings.TrimRight(c.server, "/")
	if c.insec && !module.IsLoopbackURL(c.server) {
		return nil, fmt.Errorf("kubernetes: insecure (skip TLS verification) is allowed only for loopback servers, not %s", c.server)
	}
	tcfg := &tls.Config{InsecureSkipVerify: c.insec} //nolint:gosec // loopback only, see above
	if len(c.caData) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(c.caData) {
			return nil, errors.New("kubernetes: CA data holds no PEM certificates")
		}
		tcfg.RootCAs = pool
	}
	if certPEM != nil && keyPEM != nil {
		cert, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			return nil, fmt.Errorf("kubernetes: client certificate: %w", err)
		}
		tcfg.Certificates = []tls.Certificate{cert}
	}
	// Pin before anything runs or is sent.
	switch {
	case connName == "" && pending != nil:
		return nil, fmt.Errorf("kubernetes: this cluster signs in by running %s: connect it first (agentctl module connect kubernetes)", pendingCmd)
	case connName != "" && !granted:
		if err := module.CheckFingerprint(env.CacheDir, "kubernetes", connName, fp); err != nil {
			return nil, err
		}
	}
	c.fp = fp
	if pending != nil {
		var err error
		if c.token, err = runExec(ctx, pendingCmd, pending.Args, pending.envList()); err != nil {
			return nil, fmt.Errorf("kubernetes: user %q exec plugin: %w", userName, err)
		}
	}
	c.http = &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: tcfg, Proxy: http.ProxyFromEnvironment}}
	return c, nil
}

type apiError struct {
	Status int
	Msg    string
}

func (e *apiError) Error() string { return fmt.Sprintf("kubernetes API %d: %s", e.Status, e.Msg) }

func notFound(err error) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.Status == 404
}

func (c *conn) do(method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(c.ctx, method, c.server+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(data))
		var st struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(data, &st) == nil && st.Message != "" {
			msg = st.Message
		}
		return &apiError{Status: resp.StatusCode, Msg: msg}
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// ---------- spec ----------

// Rule is an RBAC PolicyRule.
type Rule struct {
	APIGroups       []string `json:"apiGroups"`
	Resources       []string `json:"resources,omitempty"`
	Verbs           []string `json:"verbs"`
	ResourceNames   []string `json:"resourceNames,omitempty"`
	NonResourceURLs []string `json:"nonResourceURLs,omitempty"`
}

type spec struct {
	namespace   string
	clusterRole string
	rules       []Rule
	tokenSecs   int
}

func parseSpec(s map[string]any) (*spec, error) {
	sp := &spec{namespace: module.Str(s, "namespace"), clusterRole: module.Str(s, "cluster_role"), tokenSecs: module.Int(s, "token_seconds", 3600)}
	if sp.namespace == "" {
		return nil, errors.New("namespace is required")
	}
	for _, m := range module.Maps(s, "rules") {
		r := Rule{APIGroups: apiGroups(m["apiGroups"]), Resources: module.StrList(m, "resources"), Verbs: module.StrList(m, "verbs"), ResourceNames: module.StrList(m, "resourceNames")}
		if len(r.Resources) == 0 || len(r.Verbs) == 0 {
			return nil, errors.New("each rule needs resources and verbs")
		}
		sp.rules = append(sp.rules, r)
	}
	if _, ok := s["rules"]; ok && len(sp.rules) == 0 {
		return nil, errors.New("rules must be a list of {apiGroups, resources, verbs}")
	}
	if (sp.clusterRole == "") == (len(sp.rules) == 0) {
		return nil, errors.New("set exactly one of cluster_role or rules")
	}
	if sp.tokenSecs < 600 {
		return nil, errors.New("token_seconds must be at least 600 (Kubernetes minimum)")
	}
	return sp, nil
}

// apiGroups keeps "" (the core group), which StrList would drop.
func apiGroups(v any) []string {
	switch t := v.(type) {
	case nil:
		return []string{""}
	case []any:
		out := []string{}
		for _, x := range t {
			out = append(out, strings.TrimSpace(fmt.Sprint(x)))
		}
		if len(out) == 0 {
			out = []string{""}
		}
		return out
	case string:
		var out []string
		for _, x := range strings.Split(t, ",") {
			out = append(out, strings.TrimSpace(x))
		}
		return out
	}
	return []string{fmt.Sprint(v)}
}

func (k *Kube) ValidateRole(env *module.Env, s map[string]any) error {
	_, err := parseSpec(s)
	return err
}

type names struct {
	ns, sa, role, binding string
}

func resolve(t module.Target, sp *spec) names {
	n := names{
		ns:      sp.namespace,
		sa:      t.State["service_account"],
		role:    t.State["role"],
		binding: t.State["role_binding"],
	}
	if t.State["namespace"] != "" {
		n.ns = t.State["namespace"]
	}
	if n.sa == "" {
		n.sa = module.ShortName(63, "agentctl-"+t.Agent.Name)
	}
	base := module.ShortName(63, "agentctl-"+t.Agent.Name+"--"+t.Role.Name)
	if n.binding == "" {
		n.binding = base
	}
	if n.role == "" && len(sp.rules) > 0 {
		n.role = base
	}
	return n
}

func nsPath(ns string) string { return "/namespaces/" + url.PathEscape(ns) }

func (n names) saPath() string {
	return "/api/v1" + nsPath(n.ns) + "/serviceaccounts/" + url.PathEscape(n.sa)
}
func (n names) rolePath(name string) string {
	return rbacAPI + nsPath(n.ns) + "/roles/" + url.PathEscape(name)
}
func (n names) bindingPath() string {
	return rbacAPI + nsPath(n.ns) + "/rolebindings/" + url.PathEscape(n.binding)
}

func labels(t module.Target) map[string]string {
	return map[string]string{managedLabel: "agentctl", agentLabel: t.Agent.Name, agentIDLabel: t.Agent.ID, roleLabel: t.Role.Name}
}

type object struct {
	APIVersion string `json:"apiVersion,omitempty"`
	Kind       string `json:"kind,omitempty"`
	Metadata   struct {
		Name            string            `json:"name"`
		Namespace       string            `json:"namespace,omitempty"`
		Labels          map[string]string `json:"labels,omitempty"`
		ResourceVersion string            `json:"resourceVersion,omitempty"`
	} `json:"metadata"`
	Rules    []Rule `json:"rules,omitempty"`
	RoleRef  *ref   `json:"roleRef,omitempty"`
	Subjects []subj `json:"subjects,omitempty"`
}

type ref struct {
	APIGroup string `json:"apiGroup"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
}

type subj struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
}

func (c *conn) get(path string) (*object, error) {
	var o object
	if err := c.do("GET", path, nil, &o); err != nil {
		if notFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &o, nil
}

// checkOwner refuses to touch an existing object that this binding does not
// own: it must carry our agent-id label, or its name must be recorded in the
// binding's state (sync, or adopt of an orphan).
func checkOwner(kind string, ns string, o *object, id string, recorded bool, legacyName ...string) error {
	legacy := ""
	if len(legacyName) > 0 {
		legacy = legacyName[0]
	}
	if o == nil || recorded {
		return nil
	}
	owner := o.Metadata.Labels[agentIDLabel]
	if owner == id {
		return nil
	}
	// Objects made before agent-id labels existed: accept if agentctl made
	// them for an agent of this name. Only the per-agent ServiceAccount
	// passes legacyName, since it is shared by all of that agent's roles.
	if owner == "" && legacy != "" && o.Metadata.Labels[managedLabel] == "agentctl" && o.Metadata.Labels[agentLabel] == legacy {
		return nil
	}
	if owner == "" {
		owner = "none: not created by agentctl"
	}
	return fmt.Errorf("%s %s/%s already exists and is not managed by this binding (owned by agent-id %s); use --adopt with its orphan id, or pick another role name", kind, ns, o.Metadata.Name, owner)
}

func rulesEqual(a, b []Rule) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return bytes.Equal(ja, jb)
}

// ---------- Module ----------

func (k *Kube) Bind(env *module.Env, t module.Target, dryRun bool) ([]module.Change, map[string]string, error) {
	sp, err := parseSpec(t.Role.Spec)
	if err != nil {
		return nil, nil, err
	}
	if ns := t.State["namespace"]; ns != "" && ns != sp.namespace {
		return nil, nil, fmt.Errorf("role namespace changed from %s to %s: unbind and bind again", ns, sp.namespace)
	}
	c, err := connect(env, module.Str(t.Role.Spec, "cluster"))
	if err != nil {
		return nil, nil, err
	}
	n := resolve(t, sp)
	// A spec switch from rules to cluster_role leaves an old Role to delete.
	oldRole := ""
	if len(sp.rules) == 0 && n.role != "" {
		oldRole, n.role = n.role, ""
	}
	var changes []module.Change
	lb := labels(t)

	sa, err := c.get(n.saPath())
	if err != nil {
		return nil, nil, err
	}
	if err := checkOwner("ServiceAccount", n.ns, sa, t.Agent.ID, t.State["service_account"] != "", t.Agent.Name); err != nil {
		return nil, nil, err
	}
	if sa == nil {
		changes = append(changes, module.Change{Op: "create", Resource: "ServiceAccount " + n.ns + "/" + n.sa})
	} else {
		changes = append(changes, module.Change{Op: "noop", Resource: "ServiceAccount " + n.ns + "/" + n.sa, Detail: "exists"})
	}

	var role *object
	if n.role != "" {
		role, err = c.get(n.rolePath(n.role))
		if err != nil {
			return nil, nil, err
		}
		if err := checkOwner("Role", n.ns, role, t.Agent.ID, t.State["role"] != ""); err != nil {
			return nil, nil, err
		}
		switch {
		case role == nil:
			changes = append(changes, module.Change{Op: "create", Resource: "Role " + n.ns + "/" + n.role, Detail: describeRules(sp.rules)})
		case !rulesEqual(role.Rules, sp.rules):
			changes = append(changes, module.Change{Op: "update", Resource: "Role " + n.ns + "/" + n.role, Detail: describeRules(sp.rules)})
		default:
			changes = append(changes, module.Change{Op: "noop", Resource: "Role " + n.ns + "/" + n.role, Detail: "rules match"})
		}
	}
	want := &ref{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: sp.clusterRole}
	if n.role != "" {
		want = &ref{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: n.role}
	}
	wantSubj := []subj{{Kind: "ServiceAccount", Name: n.sa, Namespace: n.ns}}
	rb, err := c.get(n.bindingPath())
	if err != nil {
		return nil, nil, err
	}
	if err := checkOwner("RoleBinding", n.ns, rb, t.Agent.ID, t.State["role_binding"] != ""); err != nil {
		return nil, nil, err
	}
	rbRes := "RoleBinding " + n.ns + "/" + n.binding
	recreate := false
	switch {
	case rb == nil:
		changes = append(changes, module.Change{Op: "create", Resource: rbRes, Detail: want.Kind + " " + want.Name + " → ServiceAccount " + n.sa})
	case rb.RoleRef == nil || *rb.RoleRef != *want:
		recreate = true
		changes = append(changes, module.Change{Op: "update", Resource: rbRes, Detail: "roleRef → " + want.Kind + " " + want.Name + " (recreated: roleRef is immutable)"})
	case len(rb.Subjects) != 1 || rb.Subjects[0] != wantSubj[0]:
		changes = append(changes, module.Change{Op: "update", Resource: rbRes, Detail: "subjects → ServiceAccount " + n.sa})
	default:
		changes = append(changes, module.Change{Op: "noop", Resource: rbRes, Detail: "up to date"})
	}
	if oldRole != "" {
		changes = append(changes, module.Change{Op: "delete", Resource: "Role " + n.ns + "/" + oldRole, Detail: "role now uses cluster_role"})
	}
	state := map[string]string{"namespace": n.ns, "service_account": n.sa, "role_binding": n.binding}
	if n.role != "" {
		state["role"] = n.role
	}
	if sp.clusterRole != "" {
		state["cluster_role"] = sp.clusterRole
	}
	if dryRun {
		return changes, state, nil
	}

	if sa == nil {
		o := object{APIVersion: "v1", Kind: "ServiceAccount"}
		o.Metadata.Name, o.Metadata.Namespace, o.Metadata.Labels = n.sa, n.ns, map[string]string{managedLabel: "agentctl", agentLabel: t.Agent.Name, agentIDLabel: t.Agent.ID}
		if err := c.do("POST", "/api/v1"+nsPath(n.ns)+"/serviceaccounts", o, nil); err != nil && !isConflict(err) {
			return nil, nil, fmt.Errorf("create ServiceAccount: %w", err)
		}
	}
	if n.role != "" {
		o := object{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "Role", Rules: sp.rules}
		o.Metadata.Name, o.Metadata.Namespace, o.Metadata.Labels = n.role, n.ns, lb
		if role == nil {
			err = c.do("POST", rbacAPI+nsPath(n.ns)+"/roles", o, nil)
		} else if !rulesEqual(role.Rules, sp.rules) {
			o.Metadata.ResourceVersion = role.Metadata.ResourceVersion
			err = c.do("PUT", n.rolePath(n.role), o, nil)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("write Role: %w", err)
		}
	}
	o := object{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "RoleBinding", RoleRef: want, Subjects: wantSubj}
	o.Metadata.Name, o.Metadata.Namespace, o.Metadata.Labels = n.binding, n.ns, lb
	switch {
	case rb == nil:
		err = c.do("POST", rbacAPI+nsPath(n.ns)+"/rolebindings", o, nil)
	case recreate:
		if err = c.do("DELETE", n.bindingPath(), nil, nil); err == nil || notFound(err) {
			err = c.do("POST", rbacAPI+nsPath(n.ns)+"/rolebindings", o, nil)
		}
	case len(rb.Subjects) != 1 || rb.Subjects[0] != wantSubj[0]:
		o.Metadata.ResourceVersion = rb.Metadata.ResourceVersion
		err = c.do("PUT", n.bindingPath(), o, nil)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("write RoleBinding: %w", err)
	}
	if oldRole != "" {
		if err := c.do("DELETE", n.rolePath(oldRole), nil, nil); err != nil && !notFound(err) {
			return nil, nil, fmt.Errorf("delete old Role: %w", err)
		}
	}
	return changes, state, nil
}

func isConflict(err error) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.Status == 409
}

func describeRules(rs []Rule) string {
	var parts []string
	for _, r := range rs {
		parts = append(parts, ruleString(r))
	}
	return strings.Join(parts, "; ")
}

func ruleString(r Rule) string {
	var groups []string
	for _, g := range r.APIGroups {
		if g == "" {
			g = "core"
		}
		groups = append(groups, g)
	}
	s := strings.Join(r.Verbs, ",") + " on " + strings.Join(r.Resources, ",")
	if len(r.ResourceNames) > 0 {
		s += " named " + strings.Join(r.ResourceNames, ",")
	}
	if len(r.NonResourceURLs) > 0 {
		s = strings.Join(r.Verbs, ",") + " on URLs " + strings.Join(r.NonResourceURLs, ",")
	}
	return s + " (" + strings.Join(groups, ",") + ")"
}

func (k *Kube) Unbind(env *module.Env, t module.Target, dryRun bool) ([]module.Change, error) {
	n := names{ns: t.State["namespace"], sa: t.State["service_account"], role: t.State["role"], binding: t.State["role_binding"]}
	fromState := n.ns != "" && n.sa != "" && n.binding != ""
	if !fromState {
		sp, err := parseSpec(t.Role.Spec)
		if err != nil {
			return nil, err
		}
		n = resolve(t, sp)
	}
	c, err := connect(env, module.Str(t.Role.Spec, "cluster"))
	if err != nil {
		return nil, err
	}
	var changes []module.Change
	rb, err := c.get(n.bindingPath())
	if err != nil {
		return nil, err
	}
	if rb != nil {
		changes = append(changes, module.Change{Op: "delete", Resource: "RoleBinding " + n.ns + "/" + n.binding})
	}
	if err := checkOwner("RoleBinding", n.ns, rb, t.Agent.ID, fromState); err != nil {
		return nil, err
	}
	var role *object
	if n.role != "" {
		if role, err = c.get(n.rolePath(n.role)); err != nil {
			return nil, err
		}
		if err := checkOwner("Role", n.ns, role, t.Agent.ID, fromState); err != nil {
			return nil, err
		}
		if role != nil {
			changes = append(changes, module.Change{Op: "delete", Resource: "Role " + n.ns + "/" + n.role})
		}
	}
	// Keep the ServiceAccount if another agentctl RoleBinding still uses it.
	var list struct {
		Items []object `json:"items"`
	}
	if err := c.do("GET", rbacAPI+nsPath(n.ns)+"/rolebindings?labelSelector="+url.QueryEscape(managedLabel+"=agentctl"), nil, &list); err != nil {
		return nil, err
	}
	inUse := ""
	for _, it := range list.Items {
		if it.Metadata.Name == n.binding {
			continue
		}
		for _, s := range it.Subjects {
			if s.Kind == "ServiceAccount" && s.Name == n.sa && (s.Namespace == "" || s.Namespace == n.ns) {
				inUse = it.Metadata.Name
			}
		}
	}
	sa, err := c.get(n.saPath())
	if err != nil {
		return nil, err
	}
	if err := checkOwner("ServiceAccount", n.ns, sa, t.Agent.ID, fromState); err != nil {
		return nil, err
	}
	switch {
	case sa == nil:
	case inUse != "":
		changes = append(changes, module.Change{Op: "keep", Resource: "ServiceAccount " + n.ns + "/" + n.sa, Detail: "still used by RoleBinding " + inUse})
	default:
		changes = append(changes, module.Change{Op: "delete", Resource: "ServiceAccount " + n.ns + "/" + n.sa})
	}
	if len(changes) == 0 {
		changes = append(changes, module.Change{Op: "noop", Resource: "RoleBinding " + n.ns + "/" + n.binding, Detail: "already gone"})
	}
	if dryRun {
		return changes, nil
	}
	if rb != nil {
		if err := c.do("DELETE", n.bindingPath(), nil, nil); err != nil && !notFound(err) {
			return nil, err
		}
	}
	if role != nil {
		if err := c.do("DELETE", n.rolePath(n.role), nil, nil); err != nil && !notFound(err) {
			return nil, err
		}
	}
	if sa != nil && inUse == "" {
		if err := c.do("DELETE", n.saPath(), nil, nil); err != nil && !notFound(err) {
			return nil, err
		}
	}
	return changes, nil
}

func (k *Kube) Credentials(env *module.Env, t module.Target) (*module.Credentials, error) {
	sp, err := parseSpec(t.Role.Spec)
	if err != nil {
		return nil, err
	}
	n := resolve(t, sp)
	c, err := connect(env, module.Str(t.Role.Spec, "cluster"))
	if err != nil {
		return nil, err
	}
	var tr struct {
		Status struct {
			Token               string    `json:"token"`
			ExpirationTimestamp time.Time `json:"expirationTimestamp"`
		} `json:"status"`
	}
	body := map[string]any{"apiVersion": "authentication.k8s.io/v1", "kind": "TokenRequest", "spec": map[string]any{"expirationSeconds": sp.tokenSecs}}
	if err := c.do("POST", n.saPath()+"/token", body, &tr); err != nil {
		return nil, fmt.Errorf("TokenRequest for %s/%s: %w", n.ns, n.sa, err)
	}
	if tr.Status.Token == "" {
		return nil, fmt.Errorf("TokenRequest for %s/%s returned no token", n.ns, n.sa)
	}
	cluster := map[string]any{"server": c.server}
	if len(c.caData) > 0 {
		cluster["certificate-authority-data"] = base64.StdEncoding.EncodeToString(c.caData)
	}
	if c.insec {
		cluster["insecure-skip-tls-verify"] = true
	}
	kc := map[string]any{
		"apiVersion":      "v1",
		"kind":            "Config",
		"current-context": "agentctl",
		"clusters":        []any{map[string]any{"name": "agentctl", "cluster": cluster}},
		"users":           []any{map[string]any{"name": n.sa, "user": map[string]any{"token": tr.Status.Token}}},
		"contexts":        []any{map[string]any{"name": "agentctl", "context": map[string]any{"cluster": "agentctl", "user": n.sa, "namespace": n.ns}}},
	}
	out, err := yaml.Marshal(kc)
	if err != nil {
		return nil, err
	}
	cr := &module.Credentials{
		Env:   map[string]string{"KUBECONFIG": "${AGENTCTL_CREDENTIALS_DIR}/kubeconfig"},
		Files: map[string]string{"kubeconfig": string(out), "kubeconfig-" + t.Role.Name: string(out)},
	}
	if !tr.Status.ExpirationTimestamp.IsZero() {
		e := tr.Status.ExpirationTimestamp
		cr.Expires = &e
	}
	return cr, nil
}

func (k *Kube) Effective(env *module.Env, t module.Target) ([]string, error) {
	sp, err := parseSpec(t.Role.Spec)
	if err != nil {
		return nil, err
	}
	n := resolve(t, sp)
	c, err := connect(env, module.Str(t.Role.Spec, "cluster"))
	if err != nil {
		return nil, err
	}
	rb, err := c.get(n.bindingPath())
	if err != nil {
		return nil, err
	}
	if rb == nil || rb.RoleRef == nil {
		return nil, fmt.Errorf("RoleBinding %s/%s is missing: run `agentctl bind` again", n.ns, n.binding)
	}
	var src *object
	label := ""
	if rb.RoleRef.Kind == "ClusterRole" {
		src, err = c.get(rbacAPI + "/clusterroles/" + url.PathEscape(rb.RoleRef.Name))
		label = "ClusterRole " + rb.RoleRef.Name
	} else {
		src, err = c.get(n.rolePath(rb.RoleRef.Name))
		label = "Role " + rb.RoleRef.Name
	}
	if err != nil {
		return nil, err
	}
	if src == nil {
		return nil, fmt.Errorf("%s referenced by %s/%s does not exist", label, n.ns, n.binding)
	}
	out := []string{"service account: " + n.ns + "/" + n.sa + " via " + label}
	for _, r := range src.Rules {
		out = append(out, ruleString(r)+" in ns "+n.ns)
	}
	return out, nil
}

// ---------- catalogue ----------

type resourceList struct {
	GroupVersion string `json:"groupVersion"`
	Resources    []struct {
		Name       string   `json:"name"`
		Namespaced bool     `json:"namespaced"`
		Kind       string   `json:"kind"`
		Verbs      []string `json:"verbs"`
	} `json:"resources"`
}

func (k *Kube) Catalog(env *module.Env, query string) ([]module.Permission, error) {
	c, err := connect(env, "")
	if err != nil {
		return nil, err
	}
	var lists []resourceList
	var core resourceList
	if err := c.do("GET", "/api/v1", nil, &core); err != nil {
		return nil, fmt.Errorf("discovery /api/v1: %w", err)
	}
	lists = append(lists, core)
	var groups struct {
		Groups []struct {
			Name             string `json:"name"`
			PreferredVersion struct {
				GroupVersion string `json:"groupVersion"`
			} `json:"preferredVersion"`
		} `json:"groups"`
	}
	if err := c.do("GET", "/apis", nil, &groups); err != nil {
		return nil, fmt.Errorf("discovery /apis: %w", err)
	}
	for _, g := range groups.Groups {
		var rl resourceList
		if err := c.do("GET", "/apis/"+g.PreferredVersion.GroupVersion, nil, &rl); err != nil {
			continue // aggregated APIs can be down; skip them
		}
		lists = append(lists, rl)
	}
	var perms []module.Permission
	for _, rl := range lists {
		group := ""
		if i := strings.Index(rl.GroupVersion, "/"); i > 0 {
			group = rl.GroupVersion[:i]
		}
		for _, r := range rl.Resources {
			name := r.Name
			if group != "" {
				name += "." + group
			}
			scope := "cluster-scoped"
			if r.Namespaced {
				scope = "namespaced"
			}
			for _, v := range r.Verbs {
				perms = append(perms, module.Permission{
					ID: name + ": " + v, Kind: "verb",
					Title:       v + " " + r.Name + " (" + rl.GroupVersion + ")",
					Description: r.Kind + ", " + scope + `; rule: {apiGroups: ["` + group + `"], resources: [` + r.Name + `], verbs: [` + v + `]}`,
				})
			}
		}
	}
	var crs struct {
		Items []object `json:"items"`
	}
	if err := c.do("GET", rbacAPI+"/clusterroles", nil, &crs); err == nil {
		for _, cr := range crs.Items {
			perms = append(perms, module.Permission{ID: cr.Metadata.Name, Kind: "role", Title: "ClusterRole " + cr.Metadata.Name, Description: fmt.Sprintf("%d rules; use cluster_role: %s", len(cr.Rules), cr.Metadata.Name)})
		}
	}
	sort.SliceStable(perms, func(i, j int) bool {
		if perms[i].Kind != perms[j].Kind {
			return perms[i].Kind > perms[j].Kind // verbs before roles
		}
		return perms[i].ID < perms[j].ID
	})
	return module.Filter(perms, query), nil
}

// RolePermissions lists the ClusterRole a spec binds. Inline rules are not
// checked: the catalogue's verb entries are not an exhaustive rule grammar.
func (k *Kube) RolePermissions(spec map[string]any) []string {
	if cr := module.Str(spec, "cluster_role"); cr != "" {
		return []string{cr}
	}
	return nil
}

// Check reads /version with the configured credentials (module.Checker).
func (k *Kube) Check(env *module.Env) (string, error) {
	c, err := connect(env, "")
	if err != nil {
		return "", err
	}
	var v struct {
		GitVersion string `json:"gitVersion"`
	}
	if err := c.do("GET", "/version", nil, &v); err != nil {
		return "", err
	}
	// /version is readable without credentials on most clusters, so it
	// proves only that the server answers. A SelfSubjectAccessReview needs a
	// valid identity (system:authenticated) and changes nothing.
	review := map[string]any{
		"apiVersion": "authorization.k8s.io/v1",
		"kind":       "SelfSubjectAccessReview",
		"spec": map[string]any{"resourceAttributes": map[string]any{
			"verb": "create", "resource": "serviceaccounts", "namespace": "default",
		}},
	}
	var res struct {
		Status struct {
			Allowed bool `json:"allowed"`
		} `json:"status"`
	}
	if err := c.do("POST", "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews", review, &res); err != nil {
		return "", fmt.Errorf("credentials rejected: %w", err)
	}
	detail := "server " + v.GitVersion + ", credentials ok"
	if !res.Status.Allowed {
		detail += " (cannot create serviceaccounts in default: bind will fail there)"
	}
	return detail, nil
}
