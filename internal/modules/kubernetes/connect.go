package kubernetes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// Connections for Kubernetes are the clusters of modules.kubernetes.clusters:
// {name, context, kubeconfig?} (a kubeconfig context) or {name, server,
// token_secret | token_env, ca_file?}. A config without that list is one
// implicit connection named "default". The role spec field "cluster" pins
// the connection (module.Connector).

const (
	legacyName = "default"
	nameKey    = "\x00name" // internal cfg key: the connection name, set by clusterConfig and Connect
)

var _ module.Connector = (*Kube)(nil)

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

func (k *Kube) ConnectionField() string { return "cluster" }

func kubeconfigPath(cfg map[string]any) string {
	path := module.Str(cfg, "kubeconfig")
	if path == "" {
		path = strings.Split(os.Getenv("KUBECONFIG"), string(os.PathListSeparator))[0]
	}
	if path == "" {
		path = "~/.kube/config"
	}
	return expandHome(path)
}

func clusterList(cfg map[string]any) []map[string]any { return module.Maps(cfg, "clusters") }

// clusterConfig picks the settings of the named cluster: an explicit name,
// else env.Connection, else the only cluster. It also says whether the
// kubeconfig user's exec plugin may run: that is decided per machine in
// buildConn, never by the shared config.
func clusterConfig(env *module.Env, name string) (map[string]any, error) {
	if name == "" {
		name = env.Connection
	}
	list := clusterList(env.Config)
	if len(list) == 0 {
		if name != "" && name != legacyName {
			return nil, fmt.Errorf("kubernetes: no cluster %q: modules.kubernetes.clusters is empty (the single configured cluster is %q)", name, legacyName)
		}
		return env.Config, nil
	}
	var e map[string]any
	switch {
	case name == "" && len(list) == 1:
		e = list[0]
	case name == "":
		return nil, errors.New("kubernetes: several clusters are connected: name one with the role's cluster field or set a default")
	default:
		for _, x := range list {
			if module.Str(x, "name") == name {
				e = x
			}
		}
		if e == nil {
			return nil, fmt.Errorf("kubernetes: no cluster %q in modules.kubernetes.clusters", name)
		}
	}
	if _, ok := e["exec"]; ok {
		return nil, fmt.Errorf("kubernetes: cluster %q sets exec in the config: exec consent is per machine: run agentctl module connect kubernetes", module.Str(e, "name"))
	}
	cfg := map[string]any{nameKey: module.Str(e, "name")}
	if module.Str(e, "server") != "" {
		for _, key := range []string{"server", "token_secret", "token_env", "ca_file", "insecure"} {
			if v, ok := e[key]; ok {
				cfg[key] = v
			}
		}
		return cfg, nil
	}
	cfg["kubeconfig"] = module.Str(e, "kubeconfig")
	if cfg["kubeconfig"] == "" {
		cfg["kubeconfig"] = module.Str(env.Config, "kubeconfig")
	}
	cfg["context"] = module.Str(e, "context")
	return cfg, nil
}

func (k *Kube) Connections(env *module.Env) ([]module.Connection, error) {
	list := clusterList(env.Config)
	var out []module.Connection
	for _, e := range list {
		c := module.Connection{Name: module.Str(e, "name")}
		if s := module.Str(e, "server"); s != "" {
			c.Label = c.Name + "  " + s
			c.Detail = "API server with a token"
		} else {
			c.Label = c.Name + "  " + module.Str(e, "context")
			c.Detail = "kubeconfig context " + module.Str(e, "context")
		}
		if !module.HasFingerprint(env.CacheDir, c.Name) {
			c.Detail += module.NotConnectedHere
		}
		out = append(out, c)
	}
	if len(list) == 0 {
		for _, key := range []string{"kubeconfig", "context", "server"} {
			if module.Str(env.Config, key) != "" {
				out = append(out, module.Connection{Name: legacyName, Label: legacyName, Detail: "the single cluster in modules.kubernetes"})
				break
			}
		}
	}
	return out, nil
}

func (k *Kube) Disconnect(env *module.Env, name string) (*module.ConfigPatch, error) {
	for _, e := range clusterList(env.Config) {
		if module.Str(e, "name") == name {
			if err := module.DeleteFingerprint(env.CacheDir, name); err != nil {
				return nil, err
			}
			return &module.ConfigPatch{Key: "clusters", Remove: []string{name}}, nil
		}
	}
	if name == legacyName {
		return nil, errors.New("the default cluster is the single kubeconfig/server setting: remove modules.kubernetes.kubeconfig, context and server instead")
	}
	return nil, fmt.Errorf("no cluster %q in modules.kubernetes.clusters", name)
}

// ---------- discover ----------

func loadKubeconfig(path string) (*kubeconfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var kc kubeconfig
	if err := yaml.Unmarshal(data, &kc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return &kc, nil
}

// runsProgram reports whether using this kubeconfig user runs a program.
func runsProgram(kc *kubeconfig, user string) (string, bool) {
	for _, u := range kc.Users {
		if u.Name == user {
			if u.User.Exec != nil {
				return "exec plugin " + u.User.Exec.Command, true
			}
			if u.User.AuthPlugin != nil {
				return "auth-provider plugin", true
			}
		}
	}
	return "", false
}

func (k *Kube) Discover(env *module.Env) (*module.ConnectStep, error) {
	step := &module.ConnectStep{
		Title:       "Connect a Kubernetes cluster",
		Hint:        "contexts in your kubeconfig",
		Headers:     []string{"Context", "API server", "User"},
		Note:        "Connecting checks, with a SelfSubjectAccessReview, that the identity may create serviceaccounts, roles and rolebindings.",
		ManualLabel: "+ a cluster reached by API URL and token",
		Manual: []module.Field{
			{Name: "name", Type: "string", Required: true, Description: "connection name", Example: "staging"},
			{Name: "server", Type: "string", Required: true, Description: "API server URL", Example: "https://10.0.0.1:6443"},
			{Name: "token_secret", Type: "string", Required: true, Description: "agentctl secret holding an admin bearer token", Example: "kube-staging-token"},
			{Name: "ca_file", Type: "string", Description: "CA bundle file"},
		},
	}
	connected := map[string]bool{}
	for _, e := range clusterList(env.Config) {
		if c := module.Str(e, "context"); c != "" {
			connected[c] = true
		}
	}
	path := kubeconfigPath(env.Config)
	kc, err := loadKubeconfig(path)
	if err != nil {
		if os.IsNotExist(err) {
			step.Hint = "no kubeconfig at " + path
			step.Empty = "no kubeconfig found at " + path + ": set KUBECONFIG or log in to your cluster (for example `aws eks update-kubeconfig`), then press r to look again"
			return step, nil
		}
		return nil, err
	}
	servers := map[string]string{}
	for _, c := range kc.Clusters {
		servers[c.Name] = c.Cluster.Server
	}
	for _, x := range kc.Contexts {
		cand := module.ConnectCandidate{
			ID: x.Name, Name: x.Name, Connected: connected[x.Name],
			Columns: []string{x.Name, servers[x.Context.Cluster], x.Context.User},
		}
		if what, ok := runsProgram(kc, x.Context.User); ok {
			cand.Consent = true
			cand.Warning = "connecting runs the " + what + " from your kubeconfig"
		}
		step.Candidates = append(step.Candidates, cand)
	}
	step.Empty = "no context found in " + path + ": log in to your cluster, then press r to look again"
	return step, nil
}

// ---------- connect ----------

// reviewResources are what binding creates in a cluster.
var reviewResources = []struct{ group, resource string }{
	{"", "serviceaccounts"},
	{rbacGroup, "roles"},
	{rbacGroup, "rolebindings"},
}

const rbacGroup = "rbac.authorization.k8s.io"

// verify asks the cluster whether this identity may create what bind creates.
func verify(c *conn, name string) (string, error) {
	var denied []string
	for _, r := range reviewResources {
		// Cluster-wide (no namespace): the identity must be able to create these
		// in any namespace a role may name. A namespace-scoped identity is
		// refused; connect it with a cluster-wide admin identity instead.
		attrs := map[string]any{"verb": "create", "resource": r.resource}
		if r.group != "" {
			attrs["group"] = r.group
		}
		review := map[string]any{"apiVersion": "authorization.k8s.io/v1", "kind": "SelfSubjectAccessReview", "spec": map[string]any{"resourceAttributes": attrs}}
		var res struct {
			Status struct {
				Allowed bool `json:"allowed"`
			} `json:"status"`
		}
		if err := c.do("POST", "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews", review, &res); err != nil {
			return "", fmt.Errorf("%s: access review: %w", name, err)
		}
		if !res.Status.Allowed {
			denied = append(denied, r.resource)
		}
	}
	if len(denied) > 0 {
		return "", fmt.Errorf("%s: this identity may not create %s, which binding needs", name, strings.Join(denied, ", "))
	}
	return name + ": may create serviceaccounts, roles and rolebindings cluster-wide (SelfSubjectAccessReview)", nil
}

func (k *Kube) Connect(env *module.Env, picks map[string]string, manual map[string]any, consent []string) (*module.ConfigPatch, error) {
	patch := &module.ConfigPatch{Key: "clusters"}
	taken := map[string]bool{}
	add := func(name string) error {
		if !nameRe.MatchString(name) {
			return fmt.Errorf("connection name %q: use letters, digits, . _ - (max 63)", name)
		}
		if name == legacyName || taken[name] {
			return fmt.Errorf("connection name %q is reserved or repeated", name)
		}
		taken[name] = true
		return nil
	}
	if len(picks) == 0 {
		name := module.Str(manual, "name")
		if name == "" || len(manual) == 0 {
			return nil, errors.New("pick a context or fill in the manual form")
		}
		if err := add(name); err != nil {
			return nil, err
		}
		cfg := map[string]any{nameKey: name}
		entry := map[string]any{"name": name}
		for _, key := range []string{"server", "token_secret", "token_env", "ca_file"} {
			if v := module.Str(manual, key); v != "" {
				cfg[key], entry[key] = v, v
			}
		}
		if cfg["server"] == nil || (cfg["token_secret"] == nil && cfg["token_env"] == nil) {
			return nil, errors.New("server and token_secret (or token_env) are required")
		}
		if cfg["token_secret"] != nil && env.Secret == nil {
			return nil, errors.New("no secret store to read token_secret")
		}
		c, err := buildConn(env, cfg, true)
		if err != nil {
			return nil, err
		}
		line, err := verify(c, name)
		if err != nil {
			return nil, err
		}
		if err := module.RecordFingerprint(env.CacheDir, name, c.fp); err != nil {
			return nil, fmt.Errorf("%s: record this connection on this machine: %w", name, err)
		}
		patch.Add = append(patch.Add, entry)
		patch.Checked = append(patch.Checked, line)
		return patch, nil
	}
	path := kubeconfigPath(env.Config)
	kc, err := loadKubeconfig(path)
	if err != nil {
		return nil, fmt.Errorf("read kubeconfig: %w", err)
	}
	consented := map[string]bool{}
	for _, id := range consent {
		consented[id] = true
	}
	for id, name := range picks {
		user := ""
		found := false
		for _, x := range kc.Contexts {
			if x.Name == id {
				user, found = x.Context.User, true
			}
		}
		if !found {
			return nil, fmt.Errorf("context %q is not in %s", id, path)
		}
		if err := add(name); err != nil {
			return nil, err
		}
		_, runs := runsProgram(kc, user)
		if runs && !consented[id] {
			return nil, fmt.Errorf("%s: context %q runs a program from your kubeconfig and needs your consent", name, id)
		}
		cfg := map[string]any{"kubeconfig": module.Str(env.Config, "kubeconfig"), "context": id, nameKey: name}
		c, err := buildConn(env, cfg, true)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		line, err := verify(c, name)
		if err != nil {
			return nil, err
		}
		entry := map[string]any{"name": name, "context": id}
		if kcfg := module.Str(env.Config, "kubeconfig"); kcfg != "" {
			entry["kubeconfig"] = kcfg
		}
		if err := module.RecordFingerprint(env.CacheDir, name, c.fp); err != nil {
			return nil, fmt.Errorf("%s: record this connection on this machine: %w", name, err)
		}
		patch.Add = append(patch.Add, entry)
		patch.Checked = append(patch.Checked, line)
	}
	return patch, nil
}

// ---------- exec credential plugin ----------

func execHash(e *execSpec) string {
	b, _ := json.Marshal(struct {
		APIVersion string   `json:"apiVersion"`
		Command    string   `json:"command"`
		Args       []string `json:"args"`
		Env        []string `json:"env"`
	}{e.APIVersion, e.Command, e.Args, e.envList()})
	return module.HashBytes(b)
}

// runExec runs a kubeconfig exec credential plugin (client.authentication.k8s.io
// ExecCredential) and returns its token. command is an absolute path
// resolved and pinned by buildConn. It runs directly, never through a shell,
// with a timeout and without agentctl's own variables.
func runExec(ctx context.Context, command string, args, env []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, command, args...)
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "AGENTCTL_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, env...)
	cmd.Env = append(cmd.Env, `KUBERNETES_EXEC_INFO={"apiVersion":"client.authentication.k8s.io/v1","kind":"ExecCredential","spec":{"interactive":false}}`)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s failed: %w", filepath.Base(command), err)
	}
	var ec struct {
		Status struct {
			Token string `json:"token"`
		} `json:"status"`
	}
	if err := json.Unmarshal(out.Bytes(), &ec); err != nil || ec.Status.Token == "" {
		return "", fmt.Errorf("%s printed no ExecCredential token", filepath.Base(command))
	}
	return ec.Status.Token, nil
}
