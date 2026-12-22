// Package gcp gives each agent its own GCP service account and grants it
// project IAM roles. Credentials are short-lived access tokens minted by
// impersonating that service account. Entry point: GCP (module.Module),
// registered from init. It must not import anything from agentctl except
// package module, and must never create service account keys.
package gcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/Enforc3rr/agentctl/internal/module"
)

const cloudPlatform = "https://www.googleapis.com/auth/cloud-platform"

func init() { module.Register(&GCP{}) }

// GCP is the built-in gcp module.
type GCP struct {
	// HTTPClient overrides the HTTP client (tests).
	HTTPClient *http.Client
}

func (g *GCP) Info() module.Info {
	return module.Info{
		Name:        "gcp",
		Description: "Google Cloud: one service account per agent, project IAM roles, short-lived access tokens",
		Config: []module.Field{
			{Name: "project", Type: "string", Description: "default project id for roles that don't set one", Example: "my-project"},
			{Name: "access_token_env", Type: "string", Description: "env var holding an access token to use instead of Application Default Credentials", Example: "AGENTCTL_GCP_ACCESS_TOKEN"},
			{Name: "projects", Type: "[]map", Description: "named connections: {name, project, configuration?} (a gcloud configuration, whose token comes from `gcloud auth print-access-token`) or {name, project, access_token_env}; without it project and access_token_env are one connection named default", Example: "[{name: prod, project: acme-prod, configuration: prod}]"},
			{Name: "iam_endpoint", Type: "string", Description: "IAM API base URL", Example: "https://iam.googleapis.com"},
			{Name: "crm_endpoint", Type: "string", Description: "Cloud Resource Manager API base URL", Example: "https://cloudresourcemanager.googleapis.com"},
			{Name: "iamcredentials_endpoint", Type: "string", Description: "IAM Credentials API base URL", Example: "https://iamcredentials.googleapis.com"},
		},
		RoleSpec: []module.Field{
			{Name: "connection", Type: "string", Description: "name of the connection (modules.gcp.projects) to use; default: this machine's default, else the only one", Example: "prod"},
			{Name: "project", Type: "string", Description: "project to grant roles in (default: the connection's project, else config project)", Example: "my-project"},
			{Name: "roles", Type: "[]string", Required: true, Description: "IAM roles to grant", Example: "[roles/storage.objectViewer, roles/bigquery.dataEditor]"},
			{Name: "token_lifetime_seconds", Type: "int", Description: "access token lifetime, max 3600 (default 3600)", Example: "1800"},
		},
	}
}

// ---------- config and HTTP ----------

type client struct {
	http               *http.Client
	ctx                context.Context
	iam, crm, iamcreds string
	defaultProject     string
	fp                 module.Fingerprint // pinned per connection (see module.CheckFingerprint)
}

func endpoint(cfg map[string]any, key, def string) string {
	if v := module.Str(cfg, key); v != "" {
		return strings.TrimRight(v, "/")
	}
	return def
}

func (g *GCP) client(env *module.Env) (*client, error) {
	ctx := env.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	for _, k := range []string{"iam_endpoint", "crm_endpoint", "iamcredentials_endpoint"} {
		if err := module.CheckEndpoint("modules.gcp."+k, module.Str(env.Config, k)); err != nil {
			return nil, err
		}
	}
	if err := module.CheckEnvName("modules.gcp.access_token_env", module.Str(env.Config, "access_token_env"), "GOOGLE_OAUTH_ACCESS_TOKEN", "CLOUDSDK_AUTH_ACCESS_TOKEN"); err != nil {
		return nil, err
	}
	c := &client{
		ctx:            ctx,
		iam:            endpoint(env.Config, "iam_endpoint", "https://iam.googleapis.com"),
		crm:            endpoint(env.Config, "crm_endpoint", "https://cloudresourcemanager.googleapis.com"),
		iamcreds:       endpoint(env.Config, "iamcredentials_endpoint", "https://iamcredentials.googleapis.com"),
		defaultProject: module.Str(env.Config, "project"),
	}
	base := g.HTTPClient
	if base == nil {
		base = &http.Client{Timeout: 60 * time.Second}
	}
	var ts oauth2.TokenSource
	// Any token (ADC, access_token_env, gcloud) goes only to Google, or to
	// loopback for tests: a committed endpoint can't redirect it.
	for _, u := range []string{c.iam, c.crm, c.iamcreds} {
		if !googleOrLoopback(u) {
			return nil, fmt.Errorf("gcp: tokens are sent only to https://*.googleapis.com (or loopback), not %s", u)
		}
	}
	conf := module.Str(env.Config, configurationKey)
	connName := module.Str(env.Config, connNameKey)
	var gcloudPath string
	if connName != "" {
		fp := module.Fingerprint{"project": module.Str(env.Config, "project"), "iam_endpoint": c.iam, "crm_endpoint": c.crm, "iamcredentials_endpoint": c.iamcreds,
			"configuration": conf, "access_token_env": module.Str(env.Config, "access_token_env")}
		if v := module.Str(env.Config, credentialsKey); v != "" {
			fp["credentials"] = v
		}
		if conf != "" {
			p, err := module.ResolveCommand("gcloud")
			if err != nil {
				var fx *module.FixError
				if _, lerr := exec.LookPath("gcloud"); lerr != nil {
					fx = &module.FixError{Problem: "gcloud is not installed on this machine, or it is not on the PATH, so there is nothing to sign in with. Install the Google Cloud CLI, then try again.", Err: err}
					return nil, fx
				}
				return nil, fmt.Errorf("gcp: gcloud: %w", err)
			}
			gcloudPath = p
			fp["gcloud"] = p
		}
		if env.Config[grantedKey] != true {
			if err := module.CheckFingerprint(env.CacheDir, "gcp", connName, fp); err != nil {
				return nil, err
			}
		}
		c.fp = fp
	}
	if conf != "" {
		if gcloudPath == "" {
			return nil, errors.New("gcp: a gcloud configuration needs a named connection (agentctl module connect gcp)")
		}
		tok, err := gcloudToken(ctx, gcloudPath, conf)
		if err != nil {
			return nil, err
		}
		ts = oauth2.StaticTokenSource(&oauth2.Token{AccessToken: tok, TokenType: "Bearer"})
	} else if name := module.Str(env.Config, "access_token_env"); name != "" {
		tok := strings.TrimSpace(os.Getenv(name))
		if tok == "" {
			return nil, fmt.Errorf("gcp: env var %s (access_token_env) is empty", name)
		}
		ts = oauth2.StaticTokenSource(&oauth2.Token{AccessToken: tok, TokenType: "Bearer"})
	} else if module.Str(env.Config, credentialsKey) == "vm" {
		ts = google.ComputeTokenSource("", cloudPlatform)
	} else {
		creds, err := google.FindDefaultCredentials(context.WithValue(ctx, oauth2.HTTPClient, base), cloudPlatform)
		if err != nil {
			return nil, fmt.Errorf("gcp: no credentials: run `gcloud auth application-default login` or set modules.gcp.access_token_env (%w)", err)
		}
		ts = creds.TokenSource
	}
	c.http = &http.Client{Timeout: base.Timeout, Transport: &oauth2.Transport{Source: ts, Base: base.Transport}}
	return c, nil
}

type apiError struct {
	Status int
	Msg    string
}

func (e *apiError) Error() string { return fmt.Sprintf("gcp API %d: %s", e.Status, e.Msg) }

// sleep is time.Sleep; tests replace it.
var sleep = time.Sleep

// saLagRetries bounds retries (1s+2s+3s+4s = 10s) while a new service
// account propagates.
const saLagRetries = 4

// saNotVisible reports GCP's "service account does not exist" answer to an
// IAM policy write that references a service account that was just created.
func saNotVisible(err error) bool {
	var ae *apiError
	if !errors.As(err, &ae) || (ae.Status != 400 && ae.Status != 404) {
		return false
	}
	m := strings.ToLower(ae.Msg)
	return strings.Contains(m, "service account") && strings.Contains(m, "does not exist")
}

func isStatus(err error, code int) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.Status == code
}

func (c *client) do(method, u string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(c.ctx, method, u, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(data))
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error.Message != "" {
			msg = e.Error.Message
		}
		return &apiError{Status: resp.StatusCode, Msg: msg}
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// ---------- IAM policy ----------

type binding struct {
	Role      string          `json:"role"`
	Members   []string        `json:"members"`
	Condition json.RawMessage `json:"condition,omitempty"`
}

type policy struct {
	Version  int       `json:"version,omitempty"`
	Etag     string    `json:"etag,omitempty"`
	Bindings []binding `json:"bindings,omitempty"`
	// keep unknown fields such as auditConfigs
	AuditConfigs json.RawMessage `json:"auditConfigs,omitempty"`
}

func (c *client) getPolicy(project string) (*policy, error) {
	var p policy
	err := c.do("POST", c.crm+"/v1/projects/"+url.PathEscape(project)+":getIamPolicy",
		map[string]any{"options": map[string]any{"requestedPolicyVersion": 3}}, &p)
	if err != nil {
		return nil, fmt.Errorf("get IAM policy of %s: %w", project, err)
	}
	return &p, nil
}

func (c *client) setPolicy(project string, p *policy) error {
	if p.Version < 3 {
		p.Version = 3
	}
	err := c.do("POST", c.crm+"/v1/projects/"+url.PathEscape(project)+":setIamPolicy", map[string]any{"policy": p}, nil)
	if err != nil {
		return fmt.Errorf("set IAM policy of %s: %w", project, err)
	}
	return nil
}

func hasMember(b binding, m string) bool {
	for _, x := range b.Members {
		if x == m {
			return true
		}
	}
	return false
}

// rolesOf returns the unconditional roles that include member.
func rolesOf(p *policy, member string, includeConditional bool) []string {
	var out []string
	for _, b := range p.Bindings {
		if (len(b.Condition) == 0 || includeConditional) && hasMember(b, member) {
			out = append(out, b.Role)
		}
	}
	sort.Strings(out)
	return out
}

// reconcile edits p so member holds exactly want (unconditional bindings only).
// It returns whether anything changed and the added/removed roles.
func reconcile(p *policy, member string, want []string) (added, removed []string) {
	wantSet := map[string]bool{}
	for _, r := range want {
		wantSet[r] = true
	}
	have := map[string]bool{}
	var out []binding
	for _, b := range p.Bindings {
		if len(b.Condition) == 0 && hasMember(b, member) {
			have[b.Role] = true
			if !wantSet[b.Role] {
				removed = append(removed, b.Role)
				b.Members = without(b.Members, member)
			}
		}
		if len(b.Members) > 0 {
			out = append(out, b)
		}
	}
	for _, r := range want {
		if have[r] {
			continue
		}
		added = append(added, r)
		done := false
		for i := range out {
			if out[i].Role == r && len(out[i].Condition) == 0 {
				out[i].Members = append(out[i].Members, member)
				done = true
				break
			}
		}
		if !done {
			out = append(out, binding{Role: r, Members: []string{member}})
		}
	}
	p.Bindings = out
	sort.Strings(added)
	sort.Strings(removed)
	return added, removed
}

// removeAll removes member from every binding (including conditional ones).
func removeAll(p *policy, member string) []string {
	var removed []string
	var out []binding
	for _, b := range p.Bindings {
		if hasMember(b, member) {
			removed = append(removed, b.Role)
			b.Members = without(b.Members, member)
		}
		if len(b.Members) > 0 {
			out = append(out, b)
		}
	}
	p.Bindings = out
	sort.Strings(removed)
	return removed
}

func without(list []string, m string) []string {
	var out []string
	for _, x := range list {
		if x != m {
			out = append(out, x)
		}
	}
	return out
}

// updatePolicy runs edit on a fresh policy and writes it, retrying on etag
// conflicts. With waitForSA (right after createSA) it also retries, on its own
// budget, while the new service account is not yet visible.
func (c *client) updatePolicy(project string, waitForSA bool, edit func(*policy) bool) error {
	lagTries, etagTries := 0, 0
	for {
		p, err := c.getPolicy(project)
		if err != nil {
			return err
		}
		if !edit(p) {
			return nil
		}
		err = c.setPolicy(project, p)
		if err == nil {
			return nil
		}
		if (isStatus(err, 409) || isStatus(err, 412)) && etagTries < 4 {
			etagTries++
			sleep(time.Duration(etagTries) * 300 * time.Millisecond)
			continue
		}
		// A service account created moments ago may not be visible to the
		// resource manager yet (eventual consistency): wait and retry.
		if waitForSA && saNotVisible(err) && lagTries < saLagRetries {
			lagTries++
			sleep(time.Duration(lagTries) * time.Second)
			continue
		}
		return err
	}
}

// ---------- service accounts ----------

var saIDRe = regexp.MustCompile(`^[a-z]([-a-z0-9]*[a-z0-9])$`)

// accountID builds the service account id for agent+role: 6-30 chars.
func accountID(agent, role string) string {
	id := strings.ToLower(module.ShortName(30, "ag-"+agent+"--"+role))
	id = strings.Trim(id, "-")
	for len(id) < 6 {
		id += "0"
	}
	return id
}

func saEmail(id, project string) string { return id + "@" + project + ".iam.gserviceaccount.com" }

func (c *client) saURL(project, email string) string {
	return c.iam + "/v1/projects/" + url.PathEscape(project) + "/serviceAccounts/" + url.PathEscape(email)
}

func (c *client) saExists(project, email string) (bool, error) {
	ok, _, err := c.saGet(project, email)
	return ok, err
}

func (c *client) saGet(project, email string) (bool, string, error) {
	var out struct {
		Description string `json:"description"`
		DisplayName string `json:"displayName"`
	}
	err := c.do("GET", c.saURL(project, email), nil, &out)
	if err == nil {
		return true, out.Description + "\n" + out.DisplayName, nil
	}
	if isStatus(err, 404) {
		return false, "", nil
	}
	return false, "", fmt.Errorf("get service account %s: %w", email, err)
}

const ownerMarker = "agentctl agent-id="

// saOwner extracts the agent id recorded in a service account's text, or "".
func saOwner(text string) string {
	i := strings.Index(text, ownerMarker)
	if i < 0 {
		return ""
	}
	rest := text[i+len(ownerMarker):]
	if j := strings.IndexAny(rest, " \n;,"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

func (c *client) createSA(project, id, agent, agentID, role string) (string, error) {
	var out struct {
		Email string `json:"email"`
	}
	err := c.do("POST", c.iam+"/v1/projects/"+url.PathEscape(project)+"/serviceAccounts", map[string]any{
		"accountId": id,
		"serviceAccount": map[string]any{
			"displayName": "agentctl " + agent + " / " + role,
			"description": "Managed by agentctl for agent " + agent + ", role " + role + "; " + ownerMarker + agentID,
		},
	}, &out)
	if err != nil {
		return "", fmt.Errorf("create service account %s: %w", id, err)
	}
	if out.Email == "" {
		out.Email = saEmail(id, project)
	}
	return out.Email, nil
}

// ---------- spec ----------

type spec struct {
	project  string
	roles    []string
	lifetime int
}

var roleRe = regexp.MustCompile(`^(roles/[A-Za-z0-9_.]+|projects/[^/]+/roles/[A-Za-z0-9_.]+|organizations/[0-9]+/roles/[A-Za-z0-9_.]+)$`)

func parseSpec(cfg, s map[string]any) (*spec, error) {
	sp := &spec{project: module.Str(s, "project"), roles: module.StrList(s, "roles"), lifetime: module.Int(s, "token_lifetime_seconds", 3600)}
	if sp.project == "" {
		sp.project = module.Str(cfg, "project")
	}
	if sp.project == "" {
		return nil, errors.New("no project: set spec project or modules.gcp.project")
	}
	if len(sp.roles) == 0 {
		return nil, errors.New("roles is required, e.g. --set 'roles=[roles/storage.objectViewer]'")
	}
	for _, r := range sp.roles {
		if !roleRe.MatchString(r) {
			return nil, fmt.Errorf("role %q: expected roles/NAME, projects/P/roles/NAME or organizations/N/roles/NAME", r)
		}
	}
	if sp.lifetime < 60 || sp.lifetime > 43200 {
		return nil, fmt.Errorf("token_lifetime_seconds %d: must be 60-43200 (above 3600 needs an org policy exception)", sp.lifetime)
	}
	sort.Strings(sp.roles)
	return sp, nil
}

func (g *GCP) ValidateRole(env *module.Env, s map[string]any) error {
	// A connection that can't be resolved yet (several, no default) is not
	// an error here: the spec may name its own project.
	if e2, err := scoped(env, s); err == nil {
		env = e2
	}
	_, err := parseSpec(env.Config, s)
	return err
}

// target resolves the project and service account email for a binding.
func target(env *module.Env, t module.Target) (*spec, string, string, error) {
	sp, err := parseSpec(env.Config, t.Role.Spec)
	if err != nil {
		return nil, "", "", err
	}
	project := sp.project
	if p := t.State["project"]; p != "" {
		project = p
	}
	email := t.State["sa_email"]
	if email == "" {
		email = saEmail(accountID(t.Agent.Name, t.Role.Name), project)
	}
	return sp, project, email, nil
}

// ---------- Module ----------

func (g *GCP) Bind(env *module.Env, t module.Target, dryRun bool) ([]module.Change, map[string]string, error) {
	env, err := scoped(env, t.Role.Spec)
	if err != nil {
		return nil, nil, err
	}
	sp, project, email, err := target(env, t)
	if err != nil {
		return nil, nil, err
	}
	if t.State["project"] != "" && t.State["project"] != sp.project {
		return nil, nil, fmt.Errorf("role project changed from %s to %s: unbind and bind again", t.State["project"], sp.project)
	}
	c, err := g.client(env)
	if err != nil {
		return nil, nil, err
	}
	var changes []module.Change
	exists, text, err := c.saGet(project, email)
	if err != nil {
		return nil, nil, err
	}
	if exists && t.State["sa_email"] != email {
		if owner := saOwner(text); owner != t.Agent.ID {
			if owner == "" {
				owner = "none: not created by agentctl"
			}
			return nil, nil, fmt.Errorf("service account %s already exists and is not managed by this binding (owned by agent-id %s); use --adopt with its orphan id, or pick another role name", email, owner)
		}
	}
	saRes := "service account " + email
	if !exists {
		changes = append(changes, module.Change{Op: "create", Resource: saRes, Detail: "project " + project})
	} else {
		changes = append(changes, module.Change{Op: "noop", Resource: saRes, Detail: "exists"})
	}
	member := "serviceAccount:" + email
	p, err := c.getPolicy(project)
	if err != nil {
		return nil, nil, err
	}
	added, removed := reconcile(p, member, sp.roles)
	for _, r := range added {
		changes = append(changes, module.Change{Op: "attach", Resource: r, Detail: "project " + project})
	}
	for _, r := range removed {
		changes = append(changes, module.Change{Op: "detach", Resource: r, Detail: "no longer in role spec"})
	}
	if len(added) == 0 && len(removed) == 0 {
		changes = append(changes, module.Change{Op: "noop", Resource: "project IAM policy " + project, Detail: "roles already granted"})
	}
	state := map[string]string{"project": project, "sa_email": email}
	if dryRun {
		return changes, state, nil
	}
	if !exists {
		id := strings.SplitN(email, "@", 2)[0]
		got, err := c.createSA(project, id, t.Agent.Name, t.Agent.ID, t.Role.Name)
		if err != nil {
			return nil, nil, err
		}
		email = got
		member = "serviceAccount:" + email
		state["sa_email"] = email
	}
	err = c.updatePolicy(project, true, func(p *policy) bool {
		a, r := reconcile(p, member, sp.roles)
		return len(a)+len(r) > 0
	})
	if err != nil {
		return nil, state, err
	}
	return changes, state, nil
}

func (g *GCP) Unbind(env *module.Env, t module.Target, dryRun bool) ([]module.Change, error) {
	env, err := scoped(env, t.Role.Spec)
	if err != nil {
		return nil, err
	}
	project, email := t.State["project"], t.State["sa_email"]
	if project == "" || email == "" {
		_, p, e, err := target(env, t)
		if err != nil {
			return nil, err
		}
		project, email = p, e
	}
	c, err := g.client(env)
	if err != nil {
		return nil, err
	}
	member := "serviceAccount:" + email
	p, err := c.getPolicy(project)
	if err != nil {
		return nil, err
	}
	var changes []module.Change
	for _, r := range rolesOf(p, member, true) {
		changes = append(changes, module.Change{Op: "detach", Resource: r, Detail: "project " + project})
	}
	exists, text, err := c.saGet(project, email)
	if err != nil {
		return nil, err
	}
	if exists && t.State["sa_email"] == "" {
		if owner := saOwner(text); owner != t.Agent.ID {
			return nil, fmt.Errorf("service account %s is not managed by this binding (owner %q); refusing to delete it", email, owner)
		}
	}
	if exists {
		changes = append(changes, module.Change{Op: "delete", Resource: "service account " + email})
	} else {
		changes = append(changes, module.Change{Op: "noop", Resource: "service account " + email, Detail: "already gone"})
	}
	if dryRun {
		return changes, nil
	}
	if err := c.updatePolicy(project, false, func(p *policy) bool { return len(removeAll(p, member)) > 0 }); err != nil {
		return nil, err
	}
	if exists {
		if err := c.do("DELETE", c.saURL(project, email), nil, nil); err != nil && !isStatus(err, 404) {
			return nil, fmt.Errorf("delete service account %s: %w", email, err)
		}
	}
	return changes, nil
}

func (g *GCP) Credentials(env *module.Env, t module.Target) (*module.Credentials, error) {
	env, err := scoped(env, t.Role.Spec)
	if err != nil {
		return nil, err
	}
	sp, project, email, err := target(env, t)
	if err != nil {
		return nil, err
	}
	c, err := g.client(env)
	if err != nil {
		return nil, err
	}
	lifetime := sp.lifetime
	var out struct {
		AccessToken string `json:"accessToken"`
		ExpireTime  string `json:"expireTime"`
	}
	err = c.do("POST", c.iamcreds+"/v1/projects/-/serviceAccounts/"+url.PathEscape(email)+":generateAccessToken", map[string]any{
		"scope":    []string{cloudPlatform},
		"lifetime": fmt.Sprintf("%ds", lifetime),
	}, &out)
	if err != nil {
		return nil, fmt.Errorf("mint token for %s (you need roles/iam.serviceAccountTokenCreator on it): %w", email, err)
	}
	cr := &module.Credentials{
		Env: map[string]string{
			"CLOUDSDK_AUTH_ACCESS_TOKEN": out.AccessToken,
			"GOOGLE_OAUTH_ACCESS_TOKEN":  out.AccessToken,
			"GOOGLE_CLOUD_PROJECT":       project,
			"CLOUDSDK_CORE_PROJECT":      project,
		},
		Files: map[string]string{
			"gcp-access-token":                out.AccessToken + "\n",
			"gcp-access-token-" + t.Role.Name: out.AccessToken + "\n",
			// For gcloud's access token file (command sets): no newline.
			"gcp-gcloud-token-" + t.Role.Name: out.AccessToken,
		},
	}
	if ts, err := time.Parse(time.RFC3339, out.ExpireTime); err == nil {
		cr.Expires = &ts
	}
	return cr, nil
}

func (g *GCP) Effective(env *module.Env, t module.Target) ([]string, error) {
	env, err := scoped(env, t.Role.Spec)
	if err != nil {
		return nil, err
	}
	_, project, email, err := target(env, t)
	if err != nil {
		return nil, err
	}
	c, err := g.client(env)
	if err != nil {
		return nil, err
	}
	exists, err := c.saExists(project, email)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("service account %s is missing: run `agentctl bind` again", email)
	}
	p, err := c.getPolicy(project)
	if err != nil {
		return nil, err
	}
	out := []string{"service account: " + email}
	for _, r := range rolesOf(p, "serviceAccount:"+email, true) {
		out = append(out, "role: "+r+" on project "+project)
	}
	return out, nil
}

// ---------- catalogue ----------

type roleInfo struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Stage       string `json:"stage"`
	Deleted     bool   `json:"deleted"`
}

type cacheFile struct {
	Fetched time.Time  `json:"fetched"`
	Roles   []roleInfo `json:"roles"`
}

func (c *client) listRoles(base string) ([]roleInfo, error) {
	var all []roleInfo
	token := ""
	for page := 0; page < 100; page++ {
		u := base + "?view=BASIC&pageSize=1000"
		if token != "" {
			u += "&pageToken=" + url.QueryEscape(token)
		}
		var out struct {
			Roles         []roleInfo `json:"roles"`
			NextPageToken string     `json:"nextPageToken"`
		}
		if err := c.do("GET", u, nil, &out); err != nil {
			return nil, err
		}
		all = append(all, out.Roles...)
		if out.NextPageToken == "" {
			break
		}
		token = out.NextPageToken
	}
	return all, nil
}

func cached(env *module.Env, key string, ttl time.Duration, fetch func() ([]roleInfo, error)) ([]roleInfo, error) {
	h := sha256.Sum256([]byte(key))
	path := ""
	if env.CacheDir != "" {
		path = filepath.Join(env.CacheDir, "roles-"+hex.EncodeToString(h[:8])+".json")
		if data, err := os.ReadFile(path); err == nil {
			var cf cacheFile
			if json.Unmarshal(data, &cf) == nil && time.Since(cf.Fetched) < ttl {
				return cf.Roles, nil
			}
		}
	}
	roles, err := fetch()
	if err != nil {
		return nil, err
	}
	if path != "" {
		if data, err := json.Marshal(cacheFile{Fetched: time.Now(), Roles: roles}); err == nil {
			_ = os.WriteFile(path, data, 0o600)
		}
	}
	return roles, nil
}

func (g *GCP) Catalog(env *module.Env, query string) ([]module.Permission, error) {
	env, err := scoped(env, nil)
	if err != nil {
		return nil, err
	}
	c, err := g.client(env)
	if err != nil {
		return nil, err
	}
	roles, err := cached(env, "predefined|"+c.iam, 7*24*time.Hour, func() ([]roleInfo, error) {
		r, err := c.listRoles(c.iam + "/v1/roles")
		if err != nil {
			return nil, fmt.Errorf("list GCP roles: %w", err)
		}
		return r, nil
	})
	if err != nil {
		return nil, err
	}
	if p := c.defaultProject; p != "" {
		custom, err := cached(env, "custom|"+c.iam+"|"+p, time.Hour, func() ([]roleInfo, error) {
			return c.listRoles(c.iam + "/v1/projects/" + url.PathEscape(p) + "/roles")
		})
		if err == nil {
			roles = append(roles, custom...)
		}
	}
	var perms []module.Permission
	for _, r := range roles {
		if r.Deleted {
			continue
		}
		desc := r.Description
		if r.Stage != "" && r.Stage != "GA" {
			desc = strings.TrimSpace(desc + " [" + r.Stage + "]")
		}
		perms = append(perms, module.Permission{ID: r.Name, Kind: "role", Title: r.Title, Description: desc})
	}
	sort.Slice(perms, func(i, j int) bool { return perms[i].ID < perms[j].ID })
	return module.Filter(perms, query), nil
}

// RolePermissions lists the predefined roles in a spec. Project and
// organization custom roles are skipped: the catalogue only knows the
// default project's.
func (g *GCP) RolePermissions(spec map[string]any) []string {
	var out []string
	for _, r := range module.StrList(spec, "roles") {
		if strings.HasPrefix(r, "roles/") {
			out = append(out, r)
		}
	}
	return out
}

// Check reads the configured project's IAM policy (module.Checker).
func (g *GCP) Check(env *module.Env) (string, error) {
	env, err := scoped(env, nil)
	if err != nil {
		return "", err
	}
	c, err := g.client(env)
	if err != nil {
		return "", err
	}
	if c.defaultProject == "" {
		return "", errors.New("modules.gcp.project is not set")
	}
	if _, err := c.getPolicy(c.defaultProject); err != nil {
		return "", err
	}
	return "project " + c.defaultProject, nil
}
