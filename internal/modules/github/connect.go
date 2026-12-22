package github

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// Connections for GitHub are the organisations (or users) of
// modules.github.orgs: {name, owner, auth: app, installation_id?} or {name,
// owner, auth: pat, pat_secret}. The role spec field that pins one is "org",
// not "owner": a role's owner is the GitHub owner of its repositories and
// may differ from the connection's name (see docs/plans/0042). A config
// without orgs is one implicit connection named "default" (the App in
// app_id), and roles keep working as they did.

const legacyName = "default"

var _ module.Connector = (*GitHub)(nil)

var (
	nameRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	ownerRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
)

func (g *GitHub) ConnectionField() string { return "org" }

func orgList(cfg map[string]any) []map[string]any { return module.Maps(cfg, "orgs") }

// spec parses a role spec after merging in the connection it names (the
// spec's org, else env.Connection, else the only org). The role's own owner,
// auth, installation_id and pat_secret win over the connection's, except
// that an owner naming another account than an explicitly chosen connection
// is refused, since the connection's installation or token belongs to its
// owner.
func (g *GitHub) spec(env *module.Env, s map[string]any) (*spec, error) {
	name := module.Str(s, "org")
	explicit := name != "" || env.Connection != ""
	if name == "" {
		name = env.Connection
	}
	list := orgList(env.Config)
	if len(list) == 0 {
		if name != "" && name != legacyName {
			return nil, fmt.Errorf("github: no org %q: modules.github.orgs is empty (the single configured App is %q)", name, legacyName)
		}
		return parseSpec(env.Config, s)
	}
	var e map[string]any
	switch {
	case name == "" && len(list) == 1:
		e = list[0]
	case name == "":
		return nil, errors.New("github: several orgs are connected and none is chosen: set the role's org field or this machine's default")
	default:
		for _, x := range list {
			if module.Str(x, "name") == name {
				e = x
			}
		}
		if e == nil {
			return nil, fmt.Errorf("github: no org %q in modules.github.orgs", name)
		}
	}
	owner := module.Str(e, "owner")
	if so := module.Str(s, "owner"); so != "" && !strings.EqualFold(so, owner) {
		if explicit {
			return nil, fmt.Errorf("github: role owner %q differs from org %q (owner %s)", so, module.Str(e, "name"), owner)
		}
		return parseSpec(env.Config, s)
	}
	// A role that pins a connection may not carry its own installation or
	// secret: they would bypass what Connect verified for that owner.
	for _, key := range []string{"installation_id", "pat_secret"} {
		if v := module.Str(s, key); v != "" && v != module.Str(e, key) {
			if explicit {
				return nil, fmt.Errorf("github: role %s %q differs from org %q: a role that uses an org takes its %s from the connection", key, v, module.Str(e, "name"), key)
			}
			return parseSpec(env.Config, s)
		}
	}
	auth := strings.ToLower(module.Str(e, "auth"))
	if auth == "" {
		auth = "app"
	}
	if sa := strings.ToLower(module.Str(s, "auth")); sa != "" && sa != auth {
		return nil, fmt.Errorf("github: role auth %s differs from org %q (auth %s)", sa, module.Str(e, "name"), auth)
	}
	merged := make(map[string]any, len(s)+4)
	for k, v := range s {
		merged[k] = v
	}
	merged["auth"] = auth
	merged["owner"] = owner
	cfg := make(map[string]any, len(env.Config))
	for k, v := range env.Config {
		if k != "installation_id" && k != "orgs" {
			cfg[k] = v
		}
	}
	switch auth {
	case "app":
		if module.Str(merged, "installation_id") == "" && module.Str(e, "installation_id") != "" {
			merged["installation_id"] = module.Str(e, "installation_id")
		}
	case "pat":
		if module.Str(merged, "pat_secret") == "" {
			merged["pat_secret"] = module.Str(e, "pat_secret")
		}
	}
	return parseSpec(cfg, merged)
}

func (g *GitHub) Connections(env *module.Env) ([]module.Connection, error) {
	list := orgList(env.Config)
	var out []module.Connection
	for _, e := range list {
		c := module.Connection{Name: module.Str(e, "name")}
		c.Label = c.Name + "  " + module.Str(e, "owner")
		if strings.EqualFold(module.Str(e, "auth"), "pat") {
			c.Detail = "personal access token (secret " + module.Str(e, "pat_secret") + ")"
		} else if id := module.Str(e, "installation_id"); id != "" {
			c.Detail = "GitHub App installation " + id
		} else {
			c.Detail = "GitHub App, installation looked up from the owner"
		}
		out = append(out, c)
	}
	if len(list) == 0 && module.Str(env.Config, "app_id") != "" {
		out = append(out, module.Connection{Name: legacyName, Label: legacyName, Detail: "GitHub App " + module.Str(env.Config, "app_id") + ", owner taken from each role"})
	}
	return out, nil
}

func (g *GitHub) Disconnect(env *module.Env, name string) (*module.ConfigPatch, error) {
	for _, e := range orgList(env.Config) {
		if module.Str(e, "name") == name {
			return &module.ConfigPatch{Key: "orgs", Remove: []string{name}}, nil
		}
	}
	if name == legacyName {
		return nil, errors.New("the default connection is the App in modules.github.app_id: remove app_id, installation_id and app_key_secret instead")
	}
	return nil, fmt.Errorf("no org %q in modules.github.orgs", name)
}

func (g *GitHub) Discover(env *module.Env) (*module.ConnectStep, error) {
	step := &module.ConnectStep{
		Title:       "Connect a GitHub organisation or user",
		Hint:        "an App installation already configured, or enter an owner by hand",
		Headers:     []string{"Owner", "Auth", "Installation"},
		Note:        "Connecting checks with GitHub that the installation belongs to the owner (App), or that the token can see the owner (PAT).",
		ManualLabel: "+ an organisation or user, through the App or a PAT",
		Manual: []module.Field{
			{Name: "name", Type: "string", Required: true, Description: "connection name", Example: "acme"},
			{Name: "owner", Type: "string", Required: true, Description: "organisation or user", Example: "acme"},
			{Name: "auth", Type: "string", Required: true, Description: "app or pat", Example: "app"},
			{Name: "installation_id", Type: "string", Description: "App installation id (auth app; looked up from the owner when empty)"},
			{Name: "pat_secret", Type: "string", Description: "agentctl secret holding a PAT (auth pat)", Example: "gh-pat-acme"},
		},
	}
	if id := module.Str(env.Config, "installation_id"); id != "" {
		have := false
		for _, e := range orgList(env.Config) {
			have = have || module.Str(e, "installation_id") == id
		}
		step.Candidates = append(step.Candidates, module.ConnectCandidate{
			ID: id, Columns: []string{"(read from GitHub when connecting)", "app", id},
			Hint: "the installation_id already configured", Connected: have,
		})
	}
	step.Empty = "no GitHub organisation or user is connected: set modules.github in Settings, then press r to look again"
	return step, nil
}

type installation struct {
	Account struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"account"`
	RepositorySelection string `json:"repository_selection"`
}

func (g *GitHub) Connect(env *module.Env, picks map[string]string, manual map[string]any, consent []string) (*module.ConfigPatch, error) {
	patch := &module.ConfigPatch{Key: "orgs"}
	a, err := g.api(env)
	if err != nil {
		return nil, err
	}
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
	// appInstallation reads one installation with the App's JWT.
	appInstallation := func(jwt, id string) (*installation, error) {
		if _, err := strconv.ParseInt(id, 10, 64); err != nil {
			return nil, fmt.Errorf("installation id %q is not a number", id)
		}
		var in installation
		if _, err := a.do("GET", "/app/installations/"+url.PathEscape(id), jwt, nil, &in); err != nil {
			return nil, fmt.Errorf("App installation %s: %w", id, err)
		}
		return &in, nil
	}
	if len(picks) > 0 {
		jwt, err := g.appJWT(env)
		if err != nil {
			return nil, err
		}
		for id, name := range picks {
			if id != module.Str(env.Config, "installation_id") {
				return nil, fmt.Errorf("installation %q is not one Discover offered", id)
			}
			if err := check(name); err != nil {
				return nil, err
			}
			in, err := appInstallation(jwt, id)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			patch.Add = append(patch.Add, map[string]any{"name": name, "owner": in.Account.Login, "auth": "app", "installation_id": id})
			patch.Checked = append(patch.Checked, fmt.Sprintf("%s: installation %s belongs to %s (%s, %s repositories)", name, id, in.Account.Login, in.Account.Type, in.RepositorySelection))
		}
		return patch, nil
	}
	name, owner := module.Str(manual, "name"), module.Str(manual, "owner")
	if name == "" || owner == "" {
		return nil, errors.New("name and owner are required")
	}
	if err := check(name); err != nil {
		return nil, err
	}
	if !ownerRe.MatchString(owner) {
		return nil, fmt.Errorf("owner %q is not a GitHub login", owner)
	}
	switch auth := strings.ToLower(module.Str(manual, "auth")); auth {
	case "app":
		jwt, err := g.appJWT(env)
		if err != nil {
			return nil, err
		}
		id := module.Str(manual, "installation_id")
		entry := map[string]any{"name": name, "owner": owner, "auth": "app"}
		if id != "" {
			entry["installation_id"] = id
		} else {
			var inst struct {
				ID int64 `json:"id"`
			}
			if _, err := a.do("GET", "/orgs/"+url.PathEscape(owner)+"/installation", jwt, nil, &inst); err != nil {
				if _, err = a.do("GET", "/users/"+url.PathEscape(owner)+"/installation", jwt, nil, &inst); err != nil {
					return nil, fmt.Errorf("%s: the App is not installed on %s: %w", name, owner, err)
				}
			}
			id = strconv.FormatInt(inst.ID, 10)
		}
		in, err := appInstallation(jwt, id)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if !strings.EqualFold(in.Account.Login, owner) {
			return nil, fmt.Errorf("%s: installation %s belongs to %s, not %s", name, id, in.Account.Login, owner)
		}
		patch.Add = append(patch.Add, entry)
		patch.Checked = append(patch.Checked, fmt.Sprintf("%s: installation %s belongs to %s (%s, %s repositories)", name, id, in.Account.Login, in.Account.Type, in.RepositorySelection))
	case "pat":
		secret := module.Str(manual, "pat_secret")
		if secret == "" {
			return nil, errors.New("pat_secret is required for auth pat")
		}
		for k, v := range env.Config {
			if strings.HasSuffix(k, "_secret") {
				if n, _ := v.(string); n == secret {
					return nil, fmt.Errorf("pat_secret %q is the secret behind modules.github.%s: use a separate secret holding a PAT", secret, k)
				}
			}
		}
		if env.Secret == nil {
			return nil, errors.New("no secret store")
		}
		tok, err := env.Secret(secret)
		if err != nil {
			return nil, err
		}
		var u struct {
			Login string `json:"login"`
		}
		if _, err := a.do("GET", "/user", tok, nil, &u); err != nil {
			return nil, fmt.Errorf("%s: check PAT %s: %w", name, secret, err)
		}
		// Public visibility of an organisation proves nothing: require an
		// active membership. A user owner must be the token's own login.
		how := "is the owner's own login"
		if !strings.EqualFold(u.Login, owner) {
			var m struct {
				State string `json:"state"`
			}
			if _, err := a.do("GET", "/user/memberships/orgs/"+url.PathEscape(owner), tok, nil, &m); err != nil {
				return nil, fmt.Errorf("%s: %s is not a member of %s: %w", name, u.Login, owner, err)
			}
			if m.State != "active" {
				return nil, fmt.Errorf("%s: membership of %s in %s is %q, not active", name, u.Login, owner, m.State)
			}
			how = "is an active member of " + owner
		}
		patch.Add = append(patch.Add, map[string]any{"name": name, "owner": owner, "auth": "pat", "pat_secret": secret})
		patch.Checked = append(patch.Checked, fmt.Sprintf("%s: PAT of %s %s", name, u.Login, how))
	default:
		return nil, fmt.Errorf("auth %q: use app or pat", module.Str(manual, "auth"))
	}
	return patch, nil
}
