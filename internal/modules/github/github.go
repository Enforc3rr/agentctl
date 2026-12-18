// Package github gives agents GitHub access, either as short-lived GitHub App
// installation tokens limited to chosen repositories and permissions, or as a
// fine-grained personal access token stored in the encrypted state. Entry
// point: GitHub (module.Module), registered from init. Keys come only from
// env.Secret; it must not import anything from agentctl except package module.
package github

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/module"
)

func init() { module.Register(&GitHub{}) }

// GitHub is the built-in github module.
type GitHub struct {
	HTTPClient *http.Client
}

func (g *GitHub) Info() module.Info {
	return module.Info{
		Name:        "github",
		Description: "GitHub: App installation tokens scoped to repos and permissions, or fine-grained PATs",
		Config: []module.Field{
			{Name: "api_url", Type: "string", Description: "API base URL (GitHub Enterprise: https://HOST/api/v3)", Example: "https://api.github.com"},
			{Name: "app_id", Type: "string", Description: "GitHub App id (for auth: app)", Example: "123456"},
			{Name: "installation_id", Type: "string", Description: "App installation id; if empty it is looked up from the role's owner", Example: "45678901"},
			{Name: "app_key_secret", Type: "string", Description: "name of the agentctl secret holding the App's PEM private key", Example: "github-app-key"},
			{Name: "orgs", Type: "[]map", Description: "named connections: {name, owner, auth: app, installation_id?} or {name, owner, auth: pat, pat_secret}; roles that name one (org) take its owner, auth and installation or PAT", Example: "[{name: acme, owner: acme, auth: app}]"},
		},
		RoleSpec: []module.Field{
			{Name: "org", Type: "string", Description: "name of the connection (modules.github.orgs) to use; default: this machine's default, else the only one. Not the same as owner, which stays the GitHub owner of the repositories", Example: "acme"},
			{Name: "auth", Type: "string", Description: "app (default) or pat", Example: "app"},
			{Name: "owner", Type: "string", Description: "organization or user that installed the App (auth: app)", Example: "acme"},
			{Name: "repositories", Type: "[]string", Description: "repository names; empty means every repo the installation can see", Example: "[api, web]"},
			{Name: "permissions", Type: "map", Description: "App permissions and levels (auth: app, required)", Example: "{contents: read, pull_requests: write}"},
			{Name: "installation_id", Type: "string", Description: "override the configured installation id"},
			{Name: "pat_secret", Type: "string", Description: "name of the agentctl secret holding the PAT (auth: pat, required)", Example: "gh-pat-reviewer"},
		},
	}
}

// ---------- spec ----------

type spec struct {
	auth         string
	owner        string
	repos        []string
	perms        map[string]string
	installation string
	patSecret    string
}

func parseSpec(cfg, s map[string]any) (*spec, error) {
	sp := &spec{
		auth:         strings.ToLower(module.Str(s, "auth")),
		owner:        module.Str(s, "owner"),
		repos:        module.StrList(s, "repositories"),
		perms:        module.StrMap(s, "permissions"),
		installation: module.Str(s, "installation_id"),
		patSecret:    module.Str(s, "pat_secret"),
	}
	if sp.auth == "" {
		sp.auth = "app"
	}
	if sp.installation == "" {
		sp.installation = module.Str(cfg, "installation_id")
	}
	switch sp.auth {
	case "app":
		if len(sp.perms) == 0 {
			return nil, errors.New("permissions is required for auth app, e.g. --set 'permissions={contents: read}'")
		}
		for k, v := range sp.perms {
			lv, ok := permLevels[k]
			if !ok {
				return nil, fmt.Errorf("unknown GitHub App permission %q (see `agentctl catalog github`)", k)
			}
			if !contains(lv.levels, v) {
				return nil, fmt.Errorf("permission %s: level %q not allowed (use %s)", k, v, strings.Join(lv.levels, ", "))
			}
		}
		if sp.owner == "" && len(sp.repos) > 0 {
			return nil, errors.New("owner is required when repositories are listed")
		}
		if sp.owner == "" && sp.installation == "" {
			return nil, errors.New("owner is required (or set installation_id)")
		}
		for _, r := range sp.repos {
			if strings.Contains(r, "/") {
				return nil, fmt.Errorf("repository %q: use the bare name; owner is set separately", r)
			}
		}
	case "pat":
		if sp.patSecret == "" {
			return nil, errors.New("pat_secret is required for auth pat (store the token with `agentctl secret set NAME`)")
		}
		for k, v := range cfg {
			if strings.HasSuffix(k, "_secret") {
				if name, _ := v.(string); name != "" && name == sp.patSecret {
					return nil, fmt.Errorf("pat_secret %q is the secret behind modules.github.%s; a PAT role would hand it to agents. Use a separate secret holding a PAT", sp.patSecret, k)
				}
			}
		}
	default:
		return nil, fmt.Errorf("auth %q: use app or pat", sp.auth)
	}
	sort.Strings(sp.repos)
	return sp, nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func (g *GitHub) ValidateRole(env *module.Env, s map[string]any) error {
	sp, err := g.spec(env, s)
	if err != nil {
		return err
	}
	// A PAT carries its own permissions, so these keys would be silently
	// ignored. Only checked here (create, update, add): roles saved before
	// this check still bind.
	if sp.auth == "pat" {
		var bad, fix []string
		for _, k := range []string{"permissions", "installation_id"} {
			if !emptyValue(s[k]) {
				bad = append(bad, k)
				fix = append(fix, "--unset "+k)
			}
		}
		if len(bad) > 0 {
			return fmt.Errorf("%s: no effect on a PAT role, the token's own permissions apply. Remove (agentctl role update <role> %s) or use auth app", strings.Join(bad, " and "), strings.Join(fix, " "))
		}
	}
	return nil
}

// ---------- HTTP ----------

type api struct {
	http *http.Client
	ctx  context.Context
	base string
}

func (g *GitHub) api(env *module.Env) (*api, error) {
	h := g.HTTPClient
	if h == nil {
		h = &http.Client{Timeout: 30 * time.Second}
	}
	ctx := env.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	base := strings.TrimRight(module.Str(env.Config, "api_url"), "/")
	var cerr error
	if base != "" {
		cerr = module.CheckEndpoint("modules.github.api_url", base)
	}
	if base == "" {
		base = "https://api.github.com"
	}
	return &api{http: h, ctx: ctx, base: base}, cerr
}

type apiError struct {
	Status int
	Msg    string
}

func (e *apiError) Error() string { return fmt.Sprintf("github API %d: %s", e.Status, e.Msg) }

func (a *api) do(method, path, auth string, body, out any) (http.Header, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(a.ctx, method, a.base+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "agentctl")
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(data))
		var e struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(data, &e) == nil && e.Message != "" {
			msg = e.Message
		}
		return resp.Header, &apiError{Status: resp.StatusCode, Msg: msg}
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.Header, err
		}
	}
	return resp.Header, nil
}

// ---------- App JWT ----------

// ParsePrivateKey reads a PKCS#1 or PKCS#8 RSA PEM key.
func ParsePrivateKey(pemData string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(pemData)))
	if block == nil {
		return nil, errors.New("app key is not PEM")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse app key: %w", err)
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("app key is not an RSA key")
	}
	return rk, nil
}

// AppJWT builds the RS256 JWT a GitHub App uses to call /app endpoints.
func AppJWT(appID string, key *rsa.PrivateKey, now time.Time) (string, error) {
	enc := base64.RawURLEncoding
	header := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, _ := json.Marshal(map[string]any{
		"iat": now.Add(-60 * time.Second).Unix(),
		"exp": now.Add(9 * time.Minute).Unix(),
		"iss": appID,
	})
	signing := header + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + enc.EncodeToString(sig), nil
}

func (g *GitHub) appJWT(env *module.Env) (string, error) {
	appID := module.Str(env.Config, "app_id")
	if appID == "" {
		return "", errors.New("modules.github.app_id is not set")
	}
	secret := module.Str(env.Config, "app_key_secret")
	if secret == "" {
		return "", errors.New("modules.github.app_key_secret is not set (name of the secret holding the App private key)")
	}
	if env.Secret == nil {
		return "", errors.New("no secret store")
	}
	pemData, err := env.Secret(secret)
	if err != nil {
		return "", err
	}
	key, err := ParsePrivateKey(pemData)
	if err != nil {
		return "", err
	}
	return AppJWT(appID, key, time.Now())
}

// installationID returns the configured id or looks it up from the owner.
func (g *GitHub) installationID(env *module.Env, a *api, sp *spec, state map[string]string, jwt string) (string, error) {
	if sp.installation != "" {
		return sp.installation, nil
	}
	if id := state["installation_id"]; id != "" {
		if o := state["owner"]; o == "" || sp.owner == "" || strings.EqualFold(o, sp.owner) {
			return id, nil
		}
	}
	var inst struct {
		ID int64 `json:"id"`
	}
	_, err := a.do("GET", "/orgs/"+url.PathEscape(sp.owner)+"/installation", jwt, nil, &inst)
	if err != nil {
		_, err = a.do("GET", "/users/"+url.PathEscape(sp.owner)+"/installation", jwt, nil, &inst)
	}
	if err != nil {
		return "", fmt.Errorf("find App installation for %s: %w (is the App installed there?)", sp.owner, err)
	}
	return strconv.FormatInt(inst.ID, 10), nil
}

// ---------- Module ----------

func (g *GitHub) Bind(env *module.Env, t module.Target, dryRun bool) ([]module.Change, map[string]string, error) {
	sp, err := g.spec(env, t.Role.Spec)
	if err != nil {
		return nil, nil, err
	}
	a, err := g.api(env)
	if err != nil {
		return nil, nil, err
	}
	if sp.auth == "pat" {
		tok, err := env.Secret(sp.patSecret)
		if err != nil {
			return nil, nil, err
		}
		var u struct {
			Login string `json:"login"`
		}
		if _, err := a.do("GET", "/user", tok, nil, &u); err != nil {
			return nil, nil, fmt.Errorf("check PAT %s: %w", sp.patSecret, err)
		}
		state := map[string]string{"auth": "pat", "pat_secret": sp.patSecret, "login": u.Login}
		return []module.Change{{Op: "noop", Resource: "personal access token " + sp.patSecret, Detail: "acts as " + u.Login + "; nothing is created in GitHub"}}, state, nil
	}
	jwt, err := g.appJWT(env)
	if err != nil {
		return nil, nil, err
	}
	id, err := g.installationID(env, a, sp, t.State, jwt)
	if err != nil {
		return nil, nil, err
	}
	var inst struct {
		Account struct {
			Login string `json:"login"`
		} `json:"account"`
	}
	if _, err := a.do("GET", "/app/installations/"+url.PathEscape(id), jwt, nil, &inst); err != nil {
		return nil, nil, fmt.Errorf("App installation %s: %w", id, err)
	}
	repos := "all repositories"
	if len(sp.repos) > 0 {
		repos = strings.Join(sp.repos, ", ")
	}
	changes := []module.Change{{Op: "noop", Resource: "GitHub App installation " + id + " (" + inst.Account.Login + ")",
		Detail: "tokens are minted per run, limited to " + repos + " with " + permString(sp.perms)}}
	if old := t.State["installation_id"]; old != "" && old != id {
		changes[0].Op = "update"
		changes[0].Detail = "installation changed from " + old + " (" + t.State["owner"] + "); " + changes[0].Detail
	}
	state := map[string]string{"auth": "app", "installation_id": id, "owner": inst.Account.Login}
	return changes, state, nil
}

func permString(p map[string]string) string {
	var parts []string
	for k, v := range p {
		parts = append(parts, k+"="+v)
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

func (g *GitHub) Unbind(env *module.Env, t module.Target, dryRun bool) ([]module.Change, error) {
	what := "GitHub App tokens"
	if t.State["auth"] == "pat" {
		what = "personal access token " + t.State["pat_secret"] + " (revoke it in GitHub if it was only for this agent)"
	}
	return []module.Change{{Op: "noop", Resource: what, Detail: "nothing to delete in GitHub; issued App tokens expire within 1 hour"}}, nil
}

func (g *GitHub) Credentials(env *module.Env, t module.Target) (*module.Credentials, error) {
	sp, err := g.spec(env, t.Role.Spec)
	if err != nil {
		return nil, err
	}
	if sp.auth == "pat" {
		tok, err := env.Secret(sp.patSecret)
		if err != nil {
			return nil, err
		}
		return tokenCreds(t.Role.Name, tok), nil
	}
	a, err := g.api(env)
	if err != nil {
		return nil, err
	}
	jwt, err := g.appJWT(env)
	if err != nil {
		return nil, err
	}
	id, err := g.installationID(env, a, sp, t.State, jwt)
	if err != nil {
		return nil, err
	}
	body := map[string]any{"permissions": sp.perms}
	if len(sp.repos) > 0 {
		body["repositories"] = sp.repos
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if _, err := a.do("POST", "/app/installations/"+url.PathEscape(id)+"/access_tokens", jwt, body, &out); err != nil {
		return nil, fmt.Errorf("mint installation token: %w", err)
	}
	cr := tokenCreds(t.Role.Name, out.Token)
	if !out.ExpiresAt.IsZero() {
		e := out.ExpiresAt
		cr.Expires = &e
	}
	return cr, nil
}

// tokenCreds sets GITHUB_TOKEN/GH_TOKEN plus a per-role variable and file,
// so an agent holding several GitHub roles can pick a specific token
// (the plain GITHUB_TOKEN is whichever role was applied last).
func tokenCreds(role, tok string) *module.Credentials {
	suffix := strings.ToUpper(strings.ReplaceAll(role, "-", "_"))
	return &module.Credentials{
		Env: map[string]string{
			"GITHUB_TOKEN":           tok,
			"GH_TOKEN":               tok,
			"GITHUB_TOKEN_" + suffix: tok,
		},
		Files: map[string]string{"github-token": tok + "\n", "github-token-" + role: tok + "\n"},
	}
}

func (g *GitHub) Effective(env *module.Env, t module.Target) ([]string, error) {
	sp, err := g.spec(env, t.Role.Spec)
	if err != nil {
		return nil, err
	}
	if sp.auth == "pat" {
		tok, err := env.Secret(sp.patSecret)
		if err != nil {
			return nil, err
		}
		var u struct {
			Login string `json:"login"`
		}
		ap, err := g.api(env)
		if err != nil {
			return nil, err
		}
		h, err := ap.do("GET", "/user", tok, nil, &u)
		if err != nil {
			return nil, fmt.Errorf("check PAT: %w", err)
		}
		line := "personal access token " + sp.patSecret + " acting as " + u.Login
		if s := h.Get("X-OAuth-Scopes"); s != "" {
			line += " (scopes: " + s + ")"
		} else {
			line += " (fine-grained: permissions are set on the token in GitHub)"
		}
		return []string{line}, nil
	}
	owner := sp.owner
	if owner == "" {
		owner = t.State["owner"]
	}
	var out []string
	if len(sp.repos) == 0 {
		out = append(out, "repo: all repositories of installation "+t.State["installation_id"]+" ("+owner+")")
	}
	for _, r := range sp.repos {
		out = append(out, "repo: "+owner+"/"+r)
	}
	var ks []string
	for k := range sp.perms {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	for _, k := range ks {
		out = append(out, "permission: "+k+"="+sp.perms[k])
	}
	return out, nil
}

func (g *GitHub) Catalog(env *module.Env, query string) ([]module.Permission, error) {
	var perms []module.Permission
	for _, name := range permNames() {
		lv := permLevels[name]
		for _, l := range lv.levels {
			perms = append(perms, module.Permission{
				ID:          name + ":" + l,
				Kind:        "scope",
				Title:       lv.group + " permission " + name + " (" + l + ")",
				Description: lv.desc,
			})
		}
	}
	return module.Filter(perms, query), nil
}

// RolePermissions lists the App permissions in a spec as name:level ids.
// PAT roles carry no permissions of their own.
func (g *GitHub) RolePermissions(spec map[string]any) []string {
	if strings.ToLower(module.Str(spec, "auth")) == "pat" {
		return nil
	}
	var out []string
	for name, level := range module.StrMap(spec, "permissions") {
		out = append(out, name+":"+level)
	}
	sort.Strings(out)
	return out
}

// Check proves, when an App is configured, that its id and private key are
// accepted (GET /app). Fine-grained PATs live in per-role secrets, so there is
// nothing to check for them here (module.Checker).
func (g *GitHub) Check(env *module.Env) (string, error) {
	a, err := g.api(env)
	if err != nil {
		return "", err
	}
	if module.Str(env.Config, "app_id") == "" {
		return "no App configured (PAT roles are checked when bound)", nil
	}
	jwt, err := g.appJWT(env)
	if err != nil {
		return "", err
	}
	var app struct {
		Slug string `json:"slug"`
	}
	if _, err := a.do("GET", "/app", jwt, nil, &app); err != nil {
		return "", err
	}
	return "App " + app.Slug, nil
}

// emptyValue reports whether a spec value is absent or empty ("", {}, []).
func emptyValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case map[string]any:
		return len(x) == 0
	case []any:
		return len(x) == 0
	}
	return false
}
