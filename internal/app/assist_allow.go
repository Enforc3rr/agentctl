package app

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// The assistant's allowlist. A model proposes agentctl commands; only the
// ones described here may ever run, with only the flags listed. The table is
// code, not configuration: a model (or a prompt injection in a file it was
// shown) cannot widen it. Anything not listed is refused with a reason that
// is also shown to the model.

type assistFlag struct {
	Short string // single-letter form, "" if none
	Value bool   // takes a value (otherwise a switch)
}

type assistCmd struct {
	Path   string // e.g. "role create"
	Usage  string // arguments, for the command reference sent to the model
	Min    int    // positional arguments
	Max    int
	Flags  map[string]assistFlag
	Risky  bool // needs a second confirmation: it deletes or grants something or runs code
	Reads  bool // changes nothing
	Detail string
}

func fl(vals ...string) map[string]assistFlag {
	m := map[string]assistFlag{}
	for _, v := range vals {
		short := ""
		if i := strings.Index(v, ":"); i == 1 {
			short, v = v[:1], v[2:]
		}
		value := strings.HasSuffix(v, "=")
		m[strings.TrimSuffix(v, "=")] = assistFlag{Short: short, Value: value}
	}
	return m
}

// assistCmds is the allowlist. Not here, on purpose: agent-run, heartbeat,
// join, serve, tui, assist, run, creds, launch, init, keygen, team add and
// remove, secret *, provider set and remove (secrets are typed by the user,
// never by a model), module trust, orphan purge, refresh, expire, chat, inbox,
// reply, completion.
var assistCmds = []assistCmd{
	{Path: "whoami", Reads: true, Detail: "your name and workspace"},
	{Path: "doctor", Reads: true, Detail: "check identity, workspace, modules and runtimes"},
	{Path: "audit", Reads: true, Flags: fl("agent=", "limit="), Detail: "the audit log"},
	{Path: "team list", Reads: true},
	{Path: "provider list", Reads: true, Detail: "which provider keys are set (never the values)"},
	{Path: "orphan list", Reads: true},
	{Path: "module list", Reads: true},
	{Path: "module info", Usage: "MODULE", Min: 1, Max: 1, Reads: true, Detail: "a module's config keys and role spec"},
	{Path: "catalog", Usage: "MODULE [QUERY...]", Min: 1, Max: 8, Reads: true, Flags: fl("kind=", "limit="), Detail: "search the permissions a module can grant"},
	{Path: "who", Usage: "PERMISSION", Min: 1, Max: 1, Reads: true, Flags: fl("m:module="), Detail: "roles and agents that hold a permission"},
	{Path: "perms", Usage: "AGENT", Min: 1, Max: 1, Reads: true, Flags: fl("m:module="), Detail: "what an agent can do"},
	{Path: "unused", Usage: "AGENT", Min: 1, Max: 1, Reads: true, Flags: fl("since=")},
	{Path: "config show", Reads: true, Detail: "agentctl.yaml"},
	{Path: "agent list", Reads: true},
	{Path: "agent show", Usage: "NAME", Min: 1, Max: 1, Reads: true},
	{Path: "role list", Reads: true, Flags: fl("m:module=")},
	{Path: "role show", Usage: "NAME", Min: 1, Max: 1, Reads: true},

	{Path: "agent create", Usage: "NAME", Min: 1, Max: 1,
		Flags:  fl("kind=", "runtime=", "image=", "description=", "label=", "provider=", "model=", "task=", "access="),
		Detail: "register an agent; --access is read or edit; --runtime local, docker, none or remote"},
	{Path: "agent start", Usage: "NAME", Min: 1, Max: 1, Risky: true, Detail: "start a managed agent (it runs code)"},
	{Path: "agent stop", Usage: "NAME", Min: 1, Max: 1},
	{Path: "agent delete", Usage: "NAME", Min: 1, Max: 1, Risky: true, Flags: fl("delete-resources", "keep-resources")},
	{Path: "role create", Usage: "NAME --module MODULE", Min: 1, Max: 1, Flags: fl("m:module=", "description=", "set=", "no-check"),
		Detail: "--set key=value (YAML value, repeatable), e.g. --set 'managed_policies=[arn:aws:iam::aws:policy/AmazonS3ReadOnlyAccess]'"},
	{Path: "role update", Usage: "NAME", Min: 1, Max: 1, Flags: fl("description=", "set=", "unset=", "no-check")},
	{Path: "role add", Usage: "ROLE PERMISSION...", Min: 2, Max: 40, Flags: fl("no-check")},
	{Path: "role remove", Usage: "ROLE PERMISSION...", Min: 2, Max: 40, Risky: true},
	{Path: "role delete", Usage: "NAME", Min: 1, Max: 1, Risky: true},
	{Path: "bind", Usage: "AGENT ROLE", Min: 2, Max: 2, Risky: true, Flags: fl("dry-run", "for=", "until=", "permanent", "adopt="),
		Detail: "give an agent a role and create the cloud resources; try --dry-run first"},
	{Path: "unbind", Usage: "AGENT ROLE", Min: 2, Max: 2, Risky: true, Flags: fl("delete-resources", "keep-resources")},
	{Path: "sync", Risky: true, Flags: fl("agent=", "role=", "check")},
	{Path: "config set", Usage: "KEY VALUE", Min: 2, Max: 2, Detail: "only modules.* and runtime.default / runtime.docker_image; no endpoints, files or secrets"},
	{Path: "config unset", Usage: "KEY", Min: 1, Max: 1, Risky: true},
}

// AssistStep is a proposed step that passed the allowlist.
type AssistStep struct {
	Argv  []string
	Why   string
	Risky bool // a second confirmation is needed
	Reads bool
}

// Line is the step as a command line for display (never run through a shell).
func (s AssistStep) Line() string { return "agentctl " + strings.Join(quoteArgs(s.Argv), " ") }

func quoteArgs(a []string) []string {
	out := make([]string, len(a))
	for i, s := range a {
		if s == "" || strings.ContainsAny(s, " \t\n'\"$`\\;&|<>()*?[]{}#~") {
			s = "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
		out[i] = s
	}
	return out
}

// Secret-looking text: provider and cloud keys, tokens and private keys. It
// is checked in every argument and removed from everything sent to a model.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`sk-[A-Za-z0-9_\-]{8,}`),
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{12,}`),
	regexp.MustCompile(`github_pat_[A-Za-z0-9_]{12,}`),
	regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{12,}`),
	regexp.MustCompile(`xox[abprs]-[A-Za-z0-9\-]{8,}`),
	regexp.MustCompile(`AIza[0-9A-Za-z_\-]{20,}`),
	regexp.MustCompile(`ya29\.[0-9A-Za-z_\-]{20,}`),
	regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._\-]{12,}`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`eyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{5,}`),
}

// looksSecret reports whether s contains secret-looking text.
func looksSecret(s string) bool {
	for _, re := range secretPatterns {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

var secretKeyWords = []string{"secret", "token", "password", "passwd", "private", "credential", "apikey", "api_key", "key"}

// secretKey reports whether a config key or field name holds a secret. A name
// ending in _env or _file names where a secret lives (an env var), not the
// secret, and is fine.
func secretKey(k string) bool {
	k = strings.ToLower(k)
	if strings.HasSuffix(k, "_env") || strings.HasSuffix(k, "_file") || strings.HasSuffix(k, "_arn") || strings.HasSuffix(k, "key_id") {
		return false
	}
	for _, w := range secretKeyWords {
		if strings.Contains(k, w) {
			return true
		}
	}
	for _, seg := range strings.FieldsFunc(k, func(r rune) bool { return r == '.' || r == '_' || r == '-' }) {
		if seg == "pat" || seg == "pem" {
			return true
		}
	}
	return false
}

func findAssistCmd(argv []string) (*assistCmd, []string) {
	for n := 2; n >= 1; n-- {
		if len(argv) < n {
			continue
		}
		p := strings.Join(argv[:n], " ")
		for i := range assistCmds {
			if assistCmds[i].Path == p {
				return &assistCmds[i], argv[n:]
			}
		}
	}
	return nil, nil
}

// CheckAssistStep validates a proposed command line against the allowlist.
// secrets are the stored secret values: an argument that contains one is
// refused, so a model that learned a secret cannot pass it on. The returned
// step has the argv unchanged. The error says why the step is refused.
func CheckAssistStep(argv []string, why string, secrets []string) (AssistStep, error) {
	if len(argv) == 0 {
		return AssistStep{}, fmt.Errorf("empty command")
	}
	if len(argv) > 60 {
		return AssistStep{}, fmt.Errorf("too many arguments")
	}
	for _, a := range argv {
		if len(a) > 4000 || strings.ContainsRune(a, 0) {
			return AssistStep{}, fmt.Errorf("an argument is too long or has a NUL byte")
		}
		if looksSecret(a) {
			return AssistStep{}, fmt.Errorf("an argument looks like a secret: secrets are never passed by the assistant (a needs_secret step lets the user type it)")
		}
		for _, s := range secrets {
			if len(s) >= 6 && strings.Contains(a, s) {
				return AssistStep{}, fmt.Errorf("an argument contains a stored secret")
			}
		}
	}
	if argv[0] == "agentctl" {
		argv = argv[1:]
	}
	if len(argv) > 0 && strings.HasPrefix(argv[0], "-") {
		return AssistStep{}, fmt.Errorf("start with a command, not a flag")
	}
	c, rest := findAssistCmd(argv)
	if c == nil {
		name := strings.Join(argv[:min(len(argv), 2)], " ")
		return AssistStep{}, fmt.Errorf("%q is not an allowed command (allowed: %s)", name, strings.Join(assistPaths(), ", "))
	}
	byShort := map[string]string{}
	for n, f := range c.Flags {
		if f.Short != "" {
			byShort[f.Short] = n
		}
	}
	pos := 0
	var cfgKey string
	for i := 0; i < len(rest); i++ {
		t := rest[i]
		switch {
		case t == "--":
			return AssistStep{}, fmt.Errorf("`--` is not allowed")
		case t == "-y" || t == "--yes" || strings.HasPrefix(t, "--yes="):
			return AssistStep{}, fmt.Errorf("--yes is not allowed: agentctl asks the user to confirm each step itself")
		case strings.HasPrefix(t, "--"):
			name, val, hasVal := strings.Cut(t[2:], "=")
			f, ok := c.Flags[name]
			if name == "json" && !hasVal {
				continue
			}
			if !ok {
				return AssistStep{}, fmt.Errorf("flag --%s is not allowed for `%s` (allowed: %s)", name, c.Path, flagNames(c))
			}
			if f.Value && !hasVal {
				if i+1 >= len(rest) {
					return AssistStep{}, fmt.Errorf("--%s needs a value", name)
				}
				i++
				val = rest[i]
			} else if !f.Value && hasVal && val != "true" && val != "false" {
				return AssistStep{}, fmt.Errorf("--%s is a switch", name)
			}
			if f.Value {
				if err := checkFlagValue(c, name, val); err != nil {
					return AssistStep{}, err
				}
			}
		case strings.HasPrefix(t, "-") && len(t) > 1:
			name, ok := byShort[strings.TrimPrefix(t, "-")]
			if !ok {
				return AssistStep{}, fmt.Errorf("flag %s is not allowed for `%s`", t, c.Path)
			}
			if i+1 >= len(rest) {
				return AssistStep{}, fmt.Errorf("%s needs a value", t)
			}
			i++
			if err := checkFlagValue(c, name, rest[i]); err != nil {
				return AssistStep{}, err
			}
		default:
			if pos == 0 && c.Path == "config set" {
				cfgKey = t
			}
			pos++
		}
	}
	if pos < c.Min || pos > c.Max {
		return AssistStep{}, fmt.Errorf("`%s` takes %s", c.Path, c.argsText())
	}
	if c.Path == "config set" || c.Path == "config unset" {
		if cfgKey == "" {
			for _, t := range rest {
				if !strings.HasPrefix(t, "-") {
					cfgKey = t
					break
				}
			}
		}
		if err := checkConfigKey(cfgKey); err != nil {
			return AssistStep{}, err
		}
	}
	risky := c.Risky
	if (c.Path == "bind" || c.Path == "sync") && hasSwitch(rest, "dry-run", "check") {
		risky = false
	}
	return AssistStep{Argv: append([]string(nil), argv...), Why: why, Risky: risky, Reads: c.Reads}, nil
}

func hasSwitch(rest []string, names ...string) bool {
	for _, t := range rest {
		for _, n := range names {
			if t == "--"+n {
				return true
			}
		}
	}
	return false
}

func (c *assistCmd) argsText() string {
	if c.Min == c.Max {
		return fmt.Sprintf("%d argument(s): %s", c.Min, c.Usage)
	}
	return fmt.Sprintf("%d to %d arguments: %s", c.Min, c.Max, c.Usage)
}

func checkFlagValue(c *assistCmd, name, val string) error {
	if strings.HasPrefix(val, "-") && name != "limit" {
		return fmt.Errorf("--%s: a value cannot start with a dash", name)
	}
	if name == "access" && val != "read" && val != "edit" {
		return fmt.Errorf("--access %s is not allowed: only read or edit", val)
	}
	if name == "set" {
		k, _, _ := strings.Cut(val, "=")
		if secretKey(k) {
			return fmt.Errorf("--set %s looks like a secret field: secrets are not set by the assistant", k)
		}
	}
	return nil
}

// checkConfigKey allows modules.* and two runtime keys, and refuses keys that
// hold secrets, redirect network traffic or point at files.
func checkConfigKey(k string) error {
	l := strings.ToLower(k)
	if l == "" {
		return fmt.Errorf("a config key is needed")
	}
	if l != "runtime.default" && l != "runtime.docker_image" && !strings.HasPrefix(l, "modules.") {
		return fmt.Errorf("config key %q is not allowed: only modules.*, runtime.default and runtime.docker_image", k)
	}
	if secretKey(l) {
		return fmt.Errorf("config key %q looks like a secret: not allowed", k)
	}
	for _, w := range []string{"endpoint", "api_url", "base_url", "kubeconfig", "binary", "ca_file", "command", "plugin"} {
		if strings.Contains(l, w) {
			return fmt.Errorf("config key %q redirects traffic or points at a file or program: set it yourself", k)
		}
	}
	return nil
}

func flagNames(c *assistCmd) string {
	var n []string
	for k := range c.Flags {
		n = append(n, "--"+k)
	}
	sort.Strings(n)
	return strings.Join(n, " ")
}

func assistPaths() []string {
	var p []string
	for _, c := range assistCmds {
		p = append(p, c.Path)
	}
	return p
}

// AssistReference is the command reference sent to the model, built from the
// allowlist so that what the model is told is what is enforced.
func AssistReference() string {
	var b strings.Builder
	for _, c := range assistCmds {
		fmt.Fprintf(&b, "- agentctl %s", c.Path)
		if c.Usage != "" {
			b.WriteString(" " + c.Usage)
		}
		var fs []string
		for n, f := range c.Flags {
			s := "--" + n
			if f.Short != "" {
				s = "-" + f.Short + "/" + s
			}
			if f.Value {
				s += " V"
			}
			fs = append(fs, s)
		}
		sort.Strings(fs)
		if len(fs) > 0 {
			b.WriteString("  [" + strings.Join(fs, " ") + "]")
		}
		if c.Detail != "" {
			b.WriteString("  # " + c.Detail)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// AllowedAssistFlags lists the allowed command paths and flags (for tests that
// check the table against the real command tree).
func AllowedAssistFlags() map[string][]string {
	out := map[string][]string{}
	for _, c := range assistCmds {
		for n := range c.Flags {
			out[c.Path] = append(out[c.Path], n)
		}
		if _, ok := out[c.Path]; !ok {
			out[c.Path] = nil
		}
	}
	return out
}
