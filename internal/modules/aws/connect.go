package aws

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// connName is the name an account entry is known by.
func (a account) connName() string {
	if a.Name != "" {
		return a.Name
	}
	return a.ID
}

// signInOf says how one profile signs in, command included for a program.
func signInOf(p profile) string {
	switch {
	case p.process:
		return "credential_process:" + p.processCmd
	case p.sso:
		return "sso"
	case p.web:
		return "web_identity"
	case p.static:
		return "static"
	case p.hasRole:
		return "role"
	}
	return "chain"
}

// chainOf describes a profile and its source_profile chain with each
// profile's sign-in method: "dev(role)>base(sso)".
func chainOf(profiles map[string]profile, name string) string {
	var parts []string
	seen := map[string]bool{}
	for name != "" && !seen[name] {
		seen[name] = true
		p, ok := profiles[name]
		if !ok {
			parts = append(parts, name+"(missing)")
			break
		}
		parts = append(parts, name+"("+signInOf(p)+")")
		name = p.source
	}
	return strings.Join(parts, ">")
}

// connectionFingerprint pins, for one named account on this machine, what
// decides which credentials the connection uses: the profile, its
// source_profile chain and sign-in methods (with the credential_process
// command), the admin role (and the operator profile that assumes it), the
// account id and the endpoint. It is recorded at Connect and compared at every
// use, so a committed agentctl.yaml cannot re-point a name at another profile.
func connectionFingerprint(s settings, a *account) module.Fingerprint {
	profiles := map[string]profile{}
	for _, p := range listProfiles() {
		profiles[p.name] = p
	}
	fp := module.Fingerprint{"id": a.ID, "endpoint": s.Endpoint}
	if a.Profile != "" {
		fp["profile"] = a.Profile
		fp["sign_in"] = chainOf(profiles, a.Profile)
	}
	if a.AdminRoleARN != "" {
		fp["admin_role_arn"] = a.AdminRoleARN
		fp["operator_profile"] = s.Profile
		fp["operator_sign_in"] = chainOf(profiles, s.Profile)
	}
	return fp
}

// checkConnectionFingerprint refuses a named connection that was never
// connected on this machine or whose pinned settings changed. The implicit
// legacy connection has no entry and is not pinned.
func checkConnectionFingerprint(env *module.Env, s settings, a *account) error {
	// connect() only has an account for a real accounts entry; the implicit
	// legacy connection is a nil account. An entry named "default" is not
	// that: it is refused, never exempted.
	if strings.EqualFold(a.connName(), legacyConnection) {
		return fmt.Errorf("aws: modules.aws.accounts has an entry named %q, which is reserved for the legacy single-account setup; rename it", a.connName())
	}
	if a.connName() == "" {
		return errors.New("aws: an accounts entry has neither name nor id")
	}
	return module.CheckFingerprint(env.CacheDir, "aws", a.connName(), connectionFingerprint(s, a))
}

func recordFingerprints(env *module.Env, s settings, entries []map[string]any) error {
	for _, e := range entries {
		a := account{Name: module.Str(e, "name"), ID: module.Str(e, "id"), AdminRoleARN: module.Str(e, "admin_role_arn"), Profile: module.Str(e, "profile")}
		if err := module.RecordFingerprint(env.CacheDir, a.connName(), connectionFingerprint(s, &a)); err != nil {
			return fmt.Errorf("%s: record this connection on this machine: %w", a.connName(), err)
		}
	}
	return nil
}

// legacyConnection is the name of the one implicit connection of a config
// that has no modules.aws.accounts (a top-level profile or the default chain).
const legacyConnection = "default"

var _ module.Connector = (*Module)(nil)

// ConnectionField is the role spec field that pins an account.
func (m *Module) ConnectionField() string { return "account" }

// Connections lists modules.aws.accounts, or the one implicit account of a
// legacy config. It reads the config only.
func (m *Module) Connections(env *module.Env) ([]module.Connection, error) {
	s := parseSettings(env.Config)
	var out []module.Connection
	for _, a := range s.Accounts {
		name := a.Name
		if name == "" {
			name = a.ID
		}
		if name == "" {
			continue
		}
		label := name
		if a.Name != "" && a.ID != "" {
			label = a.Name + "  " + a.ID
		}
		detail := ""
		switch {
		case a.Profile != "":
			detail = "profile " + a.Profile
		case a.AdminRoleARN != "":
			detail = "admin role " + a.AdminRoleARN
		default:
			detail = "operator credentials"
		}
		if !module.HasFingerprint(env.CacheDir, name) {
			detail += module.NotConnectedHere
		}
		out = append(out, module.Connection{Name: name, Label: label, Detail: detail})
	}
	if len(out) == 0 {
		how := "default credential chain"
		if s.Profile != "" {
			how = "profile " + s.Profile
		}
		out = append(out, module.Connection{Name: legacyConnection, Label: "default  " + how, Detail: how + " (no accounts configured)", Unconfirmed: !credentialsVisible(s)})
	}
	return out, nil
}

// credentialsVisible says whether anything on this machine shows credentials
// for the implicit default connection: a profile or keys in the environment, a
// shared credentials or config file with a default profile, a web identity or
// container role, or a custom endpoint. It reads files only.
func credentialsVisible(s settings) bool {
	if s.Profile != "" || s.Endpoint != "" {
		return true
	}
	for _, k := range []string{"AWS_ACCESS_KEY_ID", "AWS_PROFILE", "AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_CONTAINER_CREDENTIALS_FULL_URI"} {
		if os.Getenv(k) != "" {
			return true
		}
	}
	for _, p := range listProfiles() {
		if p.name == "default" {
			return true
		}
	}
	return false
}

// Discover reads the shared AWS config files and lists the profiles that
// could be connected. It runs nothing and calls no service.
func (m *Module) Discover(env *module.Env) (*module.ConnectStep, error) {
	s := parseSettings(env.Config)
	connected := map[string]bool{}
	for _, a := range s.Accounts {
		if a.Profile != "" {
			connected[a.Profile] = true
		}
	}
	step := &module.ConnectStep{
		Title:   "Connect an AWS account",
		Hint:    "profiles found in ~/.aws/config",
		Headers: []string{"Profile", "Account", "Signs in with"},
		Note:    "Ticked profiles are checked with STS (who am I) before they are added. A profile that runs a program to sign in asks first. Nothing is saved until the names step.",

		ManualLabel: "+ an account managed through an admin role",
		Manual: []module.Field{
			{Name: "name", Type: "string", Required: true, Description: "connection name", Example: "prod"},
			{Name: "id", Type: "string", Required: true, Description: "12-digit account id", Example: "111111111111"},
			{Name: "admin_role_arn", Type: "string", Required: true, Description: "role agentctl assumes to manage the account", Example: "arn:aws:iam::111111111111:role/OrganizationAccountAccessRole"},
		},
	}
	all := listProfiles()
	byName := map[string]profile{}
	for _, p := range all {
		byName[p.name] = p
	}
	for _, p := range all {
		acct := p.accountID
		if acct == "" {
			acct = "found when checked"
		}
		c := module.ConnectCandidate{
			ID:        p.name,
			Name:      p.name,
			Columns:   []string{p.name, acct, p.signIn()},
			Consent:   runsProgram(byName, p.name),
			Connected: connected[p.name],
		}
		if c.Consent {
			c.Warning = "runs a program"
			if cmd := processCommand(byName, p.name); cmd != "" {
				c.Hint = cmd
			}
		}
		step.Candidates = append(step.Candidates, c)
	}
	step.Empty = "no AWS profile found on this machine: run `aws configure sso` (or `aws configure`), then press r to look again"
	return step, nil
}

// Connect checks the picked profiles (or the manual entry) with STS and
// returns the entries to add. A pick's account id must match what its profile
// says; a profile that runs a program needs its id in consent.
func (m *Module) Connect(env *module.Env, picks map[string]string, manual map[string]any, consent []string) (*module.ConfigPatch, error) {
	s := parseSettings(env.Config)
	ctx := ctxOf(env)
	patch := &module.ConfigPatch{Key: "accounts"}
	profiles := map[string]profile{}
	for _, p := range listProfiles() {
		profiles[p.name] = p
	}
	allowed := func(p profile) error {
		if runsProgram(profiles, p.name) && !hasStr(consent, p.name) {
			return &module.ConsentError{ID: p.name, Reason: fmt.Sprintf("profile %s signs in with %s, which runs a program: consent needed", p.name, p.signIn())}
		}
		return nil
	}
	ids := make([]string, 0, len(picks))
	for id := range picks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		name := strings.TrimSpace(picks[id])
		p, ok := profiles[id]
		if !ok {
			return nil, fmt.Errorf("no profile %q in the AWS config", id)
		}
		if err := allowed(p); err != nil {
			return nil, err
		}
		got, err := checkProfile(ctx, s, p.name, p.known())
		if err != nil {
			return nil, err
		}
		patch.Add = append(patch.Add, map[string]any{"name": name, "id": got, "profile": p.name})
		patch.Checked = append(patch.Checked, fmt.Sprintf("%s: STS says account %s", name, got))
	}
	if len(picks) == 0 {
		name, id := module.Str(manual, "name"), module.Str(manual, "id")
		if name == "" || id == "" {
			return nil, errors.New("name and id are needed")
		}
		if !isAccountID(id) {
			return nil, fmt.Errorf("account id %q: must be 12 digits", id)
		}
		switch prof, arn := module.Str(manual, "profile"), module.Str(manual, "admin_role_arn"); {
		case prof != "" && arn != "":
			return nil, errors.New("set one of profile and admin_role_arn")
		case prof != "":
			if p, ok := profiles[prof]; ok {
				if err := allowed(p); err != nil {
					return nil, err
				}
			}
			if _, err := checkProfile(ctx, s, prof, id); err != nil {
				return nil, err
			}
			patch.Add = append(patch.Add, map[string]any{"name": name, "id": id, "profile": prof})
		case arn != "":
			got, err := checkAdminRole(ctx, s, arn)
			if err != nil {
				return nil, err
			}
			if got != id {
				return nil, fmt.Errorf("admin role %s reaches account %s, not %s", arn, got, id)
			}
			patch.Add = append(patch.Add, map[string]any{"name": name, "id": id, "admin_role_arn": arn})
		default:
			return nil, errors.New("set admin_role_arn")
		}
		patch.Checked = append(patch.Checked, fmt.Sprintf("%s: STS says account %s", name, id))
	}
	if err := recordFingerprints(env, s, patch.Add); err != nil {
		return nil, err
	}
	return patch, nil
}

// runsProgram says whether signing in with the profile runs a program: its
// own credential_process, or one anywhere along its source_profile chain.
// (SSO reads a cached token and web identity a token file: neither starts
// anything.)
func runsProgram(profiles map[string]profile, name string) bool {
	seen := map[string]bool{}
	for name != "" && !seen[name] {
		seen[name] = true
		p, ok := profiles[name]
		if !ok {
			return false
		}
		if p.process {
			return true
		}
		name = p.source
	}
	return false
}

func hasStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// checkProfile asks STS which account the profile reaches. want, when not
// empty, must equal it.
func checkProfile(ctx context.Context, s settings, profileName, want string) (string, error) {
	cfg, err := s.profileConfig(ctx, profileName)
	if err != nil {
		return "", friendly(err, profileName)
	}
	id, err := s.stsClient(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return "", friendly(err, profileName)
	}
	got := sdk.ToString(id.Account)
	if want != "" && got != want {
		return "", fmt.Errorf("STS reports account %s, not %s, for profile %s: fix the profile or the id", got, want, profileName)
	}
	return got, nil
}

// checkAdminRole assumes the role with the operator's credentials and returns
// the account STS reports for it.
func checkAdminRole(ctx context.Context, s settings, arn string) (string, error) {
	base, err := s.baseConfig(ctx)
	if err != nil {
		return "", friendly(err, "")
	}
	c := base.Copy()
	c.Credentials = sdk.NewCredentialsCache(stscreds.NewAssumeRoleProvider(s.stsClient(base), arn, func(o *stscreds.AssumeRoleOptions) {
		o.RoleSessionName = "agentctl-connect"
	}))
	id, err := s.stsClient(c).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		fe := friendly(err, "")
		var f *module.FriendlyError
		if errors.As(fe, &f) {
			f.Short = "cannot assume " + arn + ": " + f.Short
		}
		return "", fe
	}
	return sdk.ToString(id.Account), nil
}

// Disconnect removes an account from modules.aws.accounts.
func (m *Module) Disconnect(env *module.Env, name string) (*module.ConfigPatch, error) {
	s := parseSettings(env.Config)
	if len(s.Accounts) == 0 && name == legacyConnection {
		return nil, errors.New("default is the single-account setup (no accounts list): clear modules.aws.profile with `agentctl config unset` instead")
	}
	for _, a := range s.Accounts {
		if a.Name == name || (a.Name == "" && a.ID == name) {
			n := a.Name
			if n == "" {
				n = a.ID
			}
			if err := module.DeleteFingerprint(env.CacheDir, n); err != nil {
				return nil, err
			}
			return &module.ConfigPatch{Key: "accounts", Remove: []string{n}}, nil
		}
	}
	return nil, fmt.Errorf("no account %q in modules.aws.accounts", name)
}

// processCommand finds the credential_process along the profile's
// source_profile chain, cleaned and cut for display.
func processCommand(profiles map[string]profile, name string) string {
	seen := map[string]bool{}
	for name != "" && !seen[name] {
		seen[name] = true
		p, ok := profiles[name]
		if !ok {
			return ""
		}
		if p.process {
			return shorten(p.processCmd, 60)
		}
		name = p.source
	}
	return ""
}

// shorten drops control characters and cuts s to n runes with an ellipsis.
func shorten(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
