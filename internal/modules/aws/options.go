package aws

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// profileResolveTimeout bounds the STS calls that find the account of the
// profiles that do not name it. A var for tests.
var profileResolveTimeout = 5 * time.Second

// OptionFields lists the spec fields that have suggestions (module.FieldOptioner).
func (m *Module) OptionFields() []string { return []string{"account"} }

// profile is what is read of a shared-config profile. Only these two keys
// are ever read: credentials never enter this package's labels or errors.
type profile struct {
	name      string
	ssoID     string // sso_account_id
	roleID    string // the account of role_arn
	accountID string // resolved: ssoID, else roleID, else an STS answer
	static    bool   // the credentials file holds access keys for it
	keys      bool   // access keys in either file (for the label)
	risky     bool   // something runs or contacts a service to get credentials
	// how the profile signs in, for the connect screen
	process, sso, web bool
	source            string // source_profile
	processCmd        string // credential_process
	hasRole           bool
}

// signIn says in a few words how the profile gets credentials.
func (p *profile) signIn() string {
	switch {
	case p.process:
		return "credential_process"
	case p.sso:
		return "SSO"
	case p.web:
		return "web identity"
	case p.hasRole && p.source != "":
		return "role via " + p.source
	case p.hasRole:
		return "assumed role"
	case p.keys:
		return "access keys"
	}
	return "default chain"
}

// known is the account named by the files themselves, without network:
// sso_account_id wins over role_arn whatever the order in the file.
func (p *profile) known() string {
	if p.ssoID != "" {
		return p.ssoID
	}
	return p.roleID
}

// safeToResolve says whether asking STS with the profile cannot run a
// command or start a login: only static keys in the credentials file, with no
// credential_process, credential_source, web_identity_token_file, sso_* or
// source_profile anywhere.
func (p *profile) safeToResolve() bool { return p.static && !p.risky }

// FieldOptions suggests values for the account field from two sources: the
// accounts in modules.aws.accounts, and the profiles of the local AWS shared
// config and credentials files (AWS_CONFIG_FILE, AWS_SHARED_CREDENTIALS_FILE,
// else ~/.aws). A profile's account comes from sso_account_id or the account
// of role_arn; failing that STS GetCallerIdentity is asked with that profile's
// credentials, best effort and in parallel. A profile that does not answer
// stays listed as "profile NAME, account unknown".
func (m *Module) FieldOptions(env *module.Env, field string) ([]module.FieldOption, error) {
	if field != "account" {
		return nil, fmt.Errorf("aws has no suggestions for %q", field)
	}
	s := parseSettings(env.Config)
	profiles := listProfiles()
	m.resolveProfiles(ctxOf(env), s, profiles) // only the ones that are safe: see safeToResolve

	var out []module.FieldOption
	byID := map[string]int{}
	byProfile := map[string]int{}
	for _, a := range s.Accounts {
		val := a.Name
		if val == "" {
			val = a.ID
		}
		if val == "" {
			continue
		}
		label := val
		if a.Name != "" && a.ID != "" {
			label = a.Name + " " + a.ID
		}
		hint := "configured"
		if a.Profile != "" {
			hint += " · profile " + a.Profile
			byProfile[a.Profile] = len(out)
		}
		if a.ID != "" {
			byID[a.ID] = len(out)
		}
		out = append(out, module.FieldOption{Value: val, Label: label, Hint: hint})
	}
	for _, p := range profiles {
		if _, ok := byProfile[p.name]; ok {
			continue // a configured account already uses this profile
		}
		if i, ok := byID[p.accountID]; p.accountID != "" && ok {
			out[i].Hint += " · profile " + p.name
			continue
		}
		out = append(out, profileOption(p))
	}
	return out, nil
}

func profileOption(p profile) module.FieldOption {
	if p.accountID == "" {
		o := module.FieldOption{Value: p.name, Label: "profile " + p.name + " · account unknown, looked up when picked", Unresolved: true}
		if p.risky {
			o.Confirm = "Look up the account for profile " + p.name + "? This runs its credential_process / SSO login."
		}
		return o
	}
	return module.FieldOption{
		Value: p.name, Label: p.name + " " + p.accountID, Hint: "profile " + p.name,
		Needs: &module.ConfigEntry{
			Key:      "accounts",
			Entry:    map[string]any{"name": p.name, "id": p.accountID, "profile": p.name},
			Question: fmt.Sprintf("Add account %s (%s) to AWS settings, managed with profile %s?", p.name, p.accountID, p.name),
		},
	}
}

// ResolveOption asks STS for the account of an Unresolved profile choice.
func (m *Module) ResolveOption(env *module.Env, field string, o module.FieldOption, allowRun bool) (module.FieldOption, error) {
	if !o.Unresolved {
		return o, nil
	}
	if o.Confirm != "" && !allowRun {
		return o, fmt.Errorf("profile %s: looking it up runs its credentials command or login, which needs the user's explicit consent", o.Value)
	}
	ctx, cancel := context.WithTimeout(ctxOf(env), profileResolveTimeout)
	defer cancel()
	// The caller confirmed (o.Confirm) that running the profile's credentials
	// command or login is fine. ctx kills a credential_process child on timeout.
	id, err := callerAccount(ctx, parseSettings(env.Config), o.Value)
	if err != nil {
		return o, fmt.Errorf("profile %s: %w", o.Value, err)
	}
	return profileOption(profile{name: o.Value, accountID: id}), nil
}

// resolveProfiles fills in accountID for the profiles that lack it, in
// parallel, within profileResolveTimeout in all. Failures are left unknown.
func (m *Module) resolveProfiles(ctx context.Context, s settings, ps []profile) {
	ctx, cancel := context.WithTimeout(ctx, profileResolveTimeout)
	defer cancel()
	var wg sync.WaitGroup
	for i := range ps {
		if ps[i].accountID != "" || !ps[i].safeToResolve() {
			continue
		}
		wg.Add(1)
		go func(p *profile) {
			defer wg.Done()
			if id, err := callerAccount(ctx, s, p.name); err == nil {
				p.accountID = id
			}
		}(&ps[i])
	}
	wg.Wait()
}

func callerAccount(ctx context.Context, s settings, profileName string) (string, error) {
	cfg, err := s.profileConfig(ctx, profileName)
	if err != nil {
		return "", friendly(err, profileName)
	}
	id, err := s.stsClient(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return "", friendly(err, profileName)
	}
	if a := sdk.ToString(id.Account); a != "" {
		return a, nil
	}
	return "", errors.New("no account in the answer")
}

// ---- shared files ----

func awsFile(env, def string) string {
	if p := os.Getenv(env); p != "" {
		return p
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(h, ".aws", def)
}

// listProfiles reads the profile names, and sso_account_id or the account of
// role_arn where given, from the shared config and credentials files. No other
// key is read.
func listProfiles() []profile {
	byName := map[string]*profile{}
	read := func(path string, isConfig bool) {
		f, err := os.Open(path)
		if err != nil {
			return
		}
		defer f.Close()
		var cur *profile
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			switch {
			case line == "" || line[0] == '#' || line[0] == ';':
			case line[0] == '[' && strings.HasSuffix(line, "]"):
				name := strings.TrimSpace(line[1 : len(line)-1])
				cur = nil
				if isConfig {
					switch {
					case strings.HasPrefix(name, "profile "):
						name = strings.TrimSpace(strings.TrimPrefix(name, "profile "))
					case name == "default":
					default:
						continue // sso-session, services, ...
					}
				}
				if name == "" {
					continue
				}
				if byName[name] == nil {
					byName[name] = &profile{name: name}
				}
				cur = byName[name]
			case cur != nil:
				k, v, ok := strings.Cut(line, "=")
				if !ok {
					continue
				}
				k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
				switch {
				case k == "sso_account_id":
					if isAccountID(v) {
						cur.ssoID = v
					}
				case k == "role_arn":
					cur.hasRole = true
					if parts := strings.Split(v, ":"); len(parts) >= 5 && isAccountID(parts[4]) {
						cur.roleID = parts[4]
					}
				case k == "aws_access_key_id":
					cur.keys = true
					if !isConfig {
						cur.static = true
					}
				case k == "credential_process", k == "credential_source", k == "web_identity_token_file",
					k == "source_profile", strings.HasPrefix(k, "sso_"):
					cur.risky = true
					switch {
					case k == "credential_process":
						cur.process = true
						cur.processCmd = v
					case k == "web_identity_token_file":
						cur.web = true
					case k == "source_profile":
						cur.source = v
					case strings.HasPrefix(k, "sso_"):
						cur.sso = true
					}
				}
			}
		}
	}
	read(awsFile("AWS_SHARED_CREDENTIALS_FILE", "credentials"), false)
	read(awsFile("AWS_CONFIG_FILE", "config"), true)
	out := make([]profile, 0, len(byName))
	for _, p := range byName {
		p.accountID = p.known()
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

var profileNameRE = regexp.MustCompile(`^[A-Za-z0-9._@+-]+$`)

// CheckConfigEntry validates a new modules.aws.accounts entry before it is
// written (module.ConfigEntryChecker): a sane profile and account name, not
// both profile and admin_role_arn, and no duplicate name or id.
func (m *Module) CheckConfigEntry(key string, entry map[string]any, existing []map[string]any) error {
	if key != "accounts" {
		return nil
	}
	name, id, prof := module.Str(entry, "name"), module.Str(entry, "id"), module.Str(entry, "profile")
	if prof != "" && !profileNameRE.MatchString(prof) {
		return fmt.Errorf("profile name %q: use letters, digits and . _ - @ +", prof)
	}
	if name != "" && !profileNameRE.MatchString(name) {
		return fmt.Errorf("account name %q: use letters, digits and . _ - @ +", name)
	}
	if id != "" && !isAccountID(id) {
		return fmt.Errorf("account id %q: must be 12 digits", id)
	}
	if err := checkAccountKeys(account{Name: name, ID: id, Profile: prof, AdminRoleARN: module.Str(entry, "admin_role_arn")}); err != nil {
		return err
	}
	for _, e := range existing {
		if name != "" && module.Str(e, "name") == name {
			return fmt.Errorf("modules.aws.accounts already has an account named %s", name)
		}
		if id != "" && module.Str(e, "id") == id {
			return fmt.Errorf("modules.aws.accounts already has account %s (%s)", id, module.Str(e, "name"))
		}
	}
	return nil
}
