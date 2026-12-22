package app

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The assistant's allowlist. A model proposes agentctl commands; only the
// ones described here may ever run, with only the flags listed. The table is
// code, not configuration: a model (or a prompt injection in a file it was
// shown) cannot widen it. The model is treated as hostile: anything not listed
// is refused with a reason that is also shown to the model.

type assistFlag struct {
	Short string // single-letter form, "" if none
	Value bool   // takes a value (otherwise a switch)
	Multi bool   // may be given more than once (--set); any other flag only once
}

type assistCmd struct {
	Path   string // e.g. "role create"
	Usage  string // arguments, for the command reference sent to the model
	Min    int    // positional arguments
	Max    int
	Flags  map[string]assistFlag
	Risky  bool   // needs a second confirmation
	Reads  bool   // changes nothing
	Warn   string // what the second confirmation says; %s are the positional arguments
	Detail string
}

// fl builds a flag table: "name" is a switch, "name=" takes a value, "name=+"
// takes a value and may repeat, "m:module=" adds a short form.
func fl(vals ...string) map[string]assistFlag {
	m := map[string]assistFlag{}
	for _, v := range vals {
		short := ""
		if i := strings.Index(v, ":"); i == 1 {
			short, v = v[:1], v[2:]
		}
		multi := strings.HasSuffix(v, "=+")
		v = strings.TrimSuffix(v, "+")
		m[strings.TrimSuffix(v, "=")] = assistFlag{Short: short, Value: strings.HasSuffix(v, "="), Multi: multi}
	}
	return m
}

// assistCmds is the allowlist. Not here, on purpose: agent commands, module
// commands and --allow (they widen what an agent may run), agent schedule, agent runs,
// agent run-now and agent transcript (a schedule costs tokens and a transcript
// holds command output), alert * and agent alerts (a webhook URL is a credential,
// and a model that could change alert rules could silence them), agent-run, heartbeat,
// join, serve, tui, assist, run, creds, launch, init, keygen, team add and
// remove, secret * and provider * (secrets are typed by the user, never by a
// model), module trust, agent enroll, agent revoke, agent rotate-token,
// orphan purge, refresh, expire, chat, inbox, reply, completion. Also left
// out of the flags below on purpose: --task, --image, --cmd, --arg, --env,
// --base-url, --spec-file, --workdir, --adopt, --access full.
var assistCmds = []assistCmd{
	{Path: "whoami", Reads: true, Detail: "your name and workspace"},
	{Path: "doctor", Reads: true, Detail: "check identity, workspace, modules and runtimes"},
	{Path: "audit", Reads: true, Flags: fl("agent=", "limit="), Detail: "the audit log"},
	{Path: "team list", Reads: true},
	{Path: "orphan list", Reads: true},
	{Path: "module list", Reads: true},
	{Path: "module info", Usage: "MODULE", Min: 1, Max: 1, Reads: true, Detail: "a module's config keys and role spec"},
	{Path: "catalog", Usage: "MODULE [QUERY...]", Min: 1, Max: 8, Reads: true, Flags: fl("kind=", "limit="), Detail: "search the permissions a module can grant"},
	{Path: "who", Usage: "PERMISSION", Min: 1, Max: 1, Reads: true, Flags: fl("m:module="), Detail: "roles and agents that hold a permission"},
	{Path: "perms", Usage: "AGENT", Min: 1, Max: 1, Reads: true, Flags: fl("m:module="), Detail: "what an agent can do"},
	{Path: "unused", Usage: "AGENT", Min: 1, Max: 1, Reads: true, Flags: fl("since=")},
	{Path: "config show", Reads: true, Detail: "agentctl.yaml (secret-looking values are redacted before the model sees them)"},
	{Path: "agent list", Reads: true},
	{Path: "agent show", Usage: "NAME", Min: 1, Max: 1, Reads: true},
	{Path: "role list", Reads: true, Flags: fl("m:module=")},
	{Path: "role show", Usage: "NAME", Min: 1, Max: 1, Reads: true},

	{Path: "agent create", Usage: "NAME", Min: 1, Max: 1,
		Flags:  fl("kind=", "runtime=", "description=", "label=+", "provider=", "model=", "access="),
		Detail: "register an agent (starting it is a separate, high-risk step); --access is read or edit; --runtime local, docker, none or remote"},
	{Path: "agent start", Usage: "NAME", Min: 1, Max: 1, Risky: true, Warn: "This STARTS agent %s: it runs code on your machine or in a container, with the access and credentials it has been given."},
	{Path: "agent stop", Usage: "NAME", Min: 1, Max: 1},
	{Path: "agent delete", Usage: "NAME", Min: 1, Max: 1, Risky: true, Flags: fl("delete-resources", "keep-resources"),
		Warn: "This DELETES agent %s (and its cloud resources unless --keep-resources is given)."},
	{Path: "role create", Usage: "NAME --module MODULE", Min: 1, Max: 1, Flags: fl("m:module=", "description=", "set=+", "no-check"),
		Detail: "--set key=value (YAML value, repeatable), e.g. --set 'managed_policies=[arn:aws:iam::aws:policy/AmazonS3ReadOnlyAccess]'"},
	{Path: "role update", Usage: "NAME", Min: 1, Max: 1, Flags: fl("description=", "set=+", "unset=+", "no-check")},
	{Path: "role add", Usage: "ROLE PERMISSION...", Min: 2, Max: 40, Flags: fl("no-check")},
	{Path: "role remove", Usage: "ROLE PERMISSION...", Min: 2, Max: 40, Risky: true, Warn: "This REMOVES permissions from role %s: every agent holding it loses them after the next sync."},
	{Path: "role delete", Usage: "NAME", Min: 1, Max: 1, Risky: true, Warn: "This DELETES role %s."},
	{Path: "bind", Usage: "AGENT ROLE", Min: 2, Max: 2, Risky: true, Flags: fl("dry-run", "for=", "until=", "permanent"),
		Warn:   "This GRANTS agent %s the role %s and CREATES the cloud resources for it.",
		Detail: "give an agent a role and create the cloud resources; try --dry-run first"},
	{Path: "unbind", Usage: "AGENT ROLE", Min: 2, Max: 2, Risky: true, Flags: fl("delete-resources", "keep-resources"),
		Warn: "This REMOVES role %s from agent %s (and deletes its cloud resources if --delete-resources is given)."},
	{Path: "sync", Risky: true, Flags: fl("agent=", "role=", "check"), Warn: "This RE-APPLIES the bindings in the cloud, which can change or delete cloud resources. Use --check to only look."},
	{Path: "config set", Usage: "KEY VALUE", Min: 2, Max: 2, Detail: "only " + configAllowText + ": other keys can redirect credentials or run code, so you change them yourself"},
	{Path: "config unset", Usage: "KEY", Min: 1, Max: 1, Risky: true, Warn: "This REMOVES config key %s."},
}

// AssistStep is a proposed step that passed the allowlist.
type AssistStep struct {
	Argv    []string
	Why     string
	Risky   bool   // a second confirmation is needed
	High    bool   // high risk: the warning is shown in red and names what is granted or run
	Warning string // what the second confirmation says, specific to this step
	Reads   bool
}

// Line is the step as a command line for display (never run through a shell).
func (s AssistStep) Line() string { return "agentctl " + strings.Join(quoteArgs(s.Argv), " ") }

func quoteArgs(a []string) []string {
	out := make([]string, len(a))
	for i, s := range a {
		if s == "" || strings.ContainsAny(s, " \t\n\r'\"$`\\;&|<>()*?[]{}#~") {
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

// cleanText refuses text that could spoof what the user sees: control
// characters (C0, DEL, C1, which include ESC, newline and CR), Unicode format
// characters (bidi overrides, zero-width), line and paragraph separators, and
// invalid UTF-8.
func cleanText(what, s string) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("%s is not valid UTF-8", what)
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || r == unicode.ReplacementChar {
			return fmt.Errorf("%s has a control or invisible character (U+%04X): refused, it could make the approval screen lie", what, r)
		}
	}
	return nil
}

// configAllowed lists the only config keys the assistant may set. Each one is
// an identifier or a timing, decided from the module code: none of them
// redirects credentials, trust or code. Everything else (endpoints, server,
// api_url, kubeconfig, insecure, context, profile, trust_principal, accounts,
// *_arn, *_env, *_secret, ca_file, runtime.*, control.*, tui.*, name, ...)
// is refused: change it yourself.
var configAllowed = map[string]*regexp.Regexp{
	"modules.aws.region":   regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]$`),
	"modules.gcp.project":  regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`),
	"clock_in.interval":    regexp.MustCompile(`^[0-9]{1,4}(s|m|h)$`),
	"clock_in.token_grace": regexp.MustCompile(`^[0-9]{1,4}(s|m|h)$`),
}

const configAllowText = "modules.aws.region, modules.gcp.project, clock_in.interval and clock_in.token_grace"

func checkConfigKey(k, v string, set bool) error {
	re, ok := configAllowed[k]
	if !ok {
		return fmt.Errorf("config key %q is not allowed for the assistant (only %s): keys like endpoints, server, kubeconfig, insecure, context, profile, trust_principal, accounts, runtime.* and credentials can redirect credentials or run code. Change it yourself in Settings (S) or with `agentctl config set`", k, configAllowText)
	}
	if set && !re.MatchString(v) {
		return fmt.Errorf("value %q is not valid for %s", v, k)
	}
	return nil
}

// highGrant finds admin or wildcard grants in role values.
var highGrant = regexp.MustCompile(`(?i)\*|administrator|poweruser|fullaccess|cluster-admin|roles/(owner|editor)|\badmin\b`)

type parsedStep struct {
	cmd   *assistCmd
	flags map[string][]string // by long name
	pos   []string
	rest  []string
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

// AssistCobraParse, when set (cli does), parses an argv with the real
// command's flag set and returns the flags that were given and the positional
// arguments. CheckAssistStep requires that it agrees with our own parser, so
// the allowlist never sees a different command line than the one that runs.
var AssistCobraParse func(argv []string) (flags []string, pos []string, err error)

// CheckAssistStep validates a proposed command line against the allowlist.
// secrets are the stored secret values: an argument that contains one is
// refused, so a model that learned a secret cannot pass it on. The error says
// why the step is refused. (On the edit path secrets may be nil; Execute
// checks again with the real list.)
func CheckAssistStep(argv []string, why string, secrets []string) (AssistStep, error) {
	if len(argv) == 0 {
		return AssistStep{}, fmt.Errorf("empty command")
	}
	if len(argv) > 60 {
		return AssistStep{}, fmt.Errorf("too many arguments")
	}
	if err := cleanText("the explanation", why); err != nil {
		return AssistStep{}, err
	}
	for _, a := range argv {
		if len(a) > 4000 {
			return AssistStep{}, fmt.Errorf("an argument is too long")
		}
		if err := cleanText("an argument", a); err != nil {
			return AssistStep{}, err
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
	p, err := parseAssist(c, rest)
	if err != nil {
		return AssistStep{}, err
	}
	if AssistCobraParse != nil {
		if err := crossCheck(argv, p); err != nil {
			return AssistStep{}, err
		}
	}
	if c.Path == "config set" || c.Path == "config unset" {
		v := ""
		if len(p.pos) > 1 {
			v = p.pos[1]
		}
		if err := checkConfigKey(p.pos[0], v, c.Path == "config set"); err != nil {
			return AssistStep{}, err
		}
	}
	step := AssistStep{Argv: append([]string(nil), argv...), Why: why, Risky: c.Risky, Reads: c.Reads}
	// The risk comes from the parsed flags: duplicates and explicit values
	// were refused, so "--dry-run" is present or it is not.
	if _, ok := p.flags["dry-run"]; ok && c.Path == "bind" {
		step.Risky = false
	}
	if _, ok := p.flags["check"]; ok && c.Path == "sync" {
		step.Risky = false
	}
	if step.Risky && c.Warn != "" {
		step.Warning = fmt.Sprintf(strings.ReplaceAll(c.Warn, "%s", "%q"), anySlice(p.pos)...)
	}
	if c.Path == "agent start" {
		step.High = true
	}
	// Admin or wildcard grants in a role: refused to be quiet about.
	if strings.HasPrefix(c.Path, "role ") && c.Path != "role list" && c.Path != "role show" && c.Path != "role delete" && c.Path != "role remove" {
		var vals []string
		for _, v := range p.flags["set"] {
			_, val, _ := strings.Cut(v, "=")
			vals = append(vals, val)
		}
		if c.Path == "role add" {
			vals = append(vals, p.pos[1:]...)
		}
		if m := highGrant.FindString(strings.Join(vals, " ")); m != "" {
			step.Risky, step.High = true, true
			step.Warning = fmt.Sprintf("HIGH RISK: this role grants administrator or wildcard access (matched %q). Any agent bound to it gets all of it.", m)
		}
	}
	return step, nil
}

func anySlice(s []string) []any {
	out := make([]any, len(s))
	for i := range s {
		out[i] = s[i]
	}
	return out
}

// parseAssist is our strict parser: unlisted flags, `--`, `--yes`, repeated
// flags (except the repeatable ones), explicit switch values (--dry-run=false),
// clustered short flags and dash-leading values are refused.
func parseAssist(c *assistCmd, rest []string) (*parsedStep, error) {
	byShort := map[string]string{}
	for n, f := range c.Flags {
		if f.Short != "" {
			byShort[f.Short] = n
		}
	}
	p := &parsedStep{cmd: c, flags: map[string][]string{}, rest: rest}
	add := func(name, val string) error {
		f := c.Flags[name]
		if _, dup := p.flags[name]; dup && !f.Multi {
			return fmt.Errorf("--%s was given twice: refused (the last one would win and could hide the first)", name)
		}
		p.flags[name] = append(p.flags[name], val)
		if f.Value {
			return checkFlagValue(name, val)
		}
		return nil
	}
	for i := 0; i < len(rest); i++ {
		t := rest[i]
		switch {
		case t == "--":
			return nil, fmt.Errorf("`--` is not allowed")
		case t == "-y" || t == "--yes" || strings.HasPrefix(t, "--yes="):
			return nil, fmt.Errorf("--yes is not allowed: agentctl asks the user to confirm each step itself")
		case strings.HasPrefix(t, "--"):
			name, val, hasVal := strings.Cut(t[2:], "=")
			f, ok := c.Flags[name]
			if name == "json" {
				if hasVal {
					return nil, fmt.Errorf("--json takes no value")
				}
				p.flags["json"] = []string{""}
				continue
			}
			if !ok {
				return nil, fmt.Errorf("flag --%s is not allowed for `%s` (allowed: %s)", name, c.Path, flagNames(c))
			}
			if !f.Value {
				if hasVal {
					return nil, fmt.Errorf("--%s=%s: switches take no value here (--%s=false would turn a safety switch off)", name, val, name)
				}
				if err := add(name, ""); err != nil {
					return nil, err
				}
				continue
			}
			if !hasVal {
				if i+1 >= len(rest) {
					return nil, fmt.Errorf("--%s needs a value", name)
				}
				i++
				val = rest[i]
			}
			if err := add(name, val); err != nil {
				return nil, err
			}
		case strings.HasPrefix(t, "-") && len(t) > 1:
			name, ok := byShort[strings.TrimPrefix(t, "-")]
			if !ok {
				return nil, fmt.Errorf("flag %s is not allowed for `%s`", t, c.Path)
			}
			if i+1 >= len(rest) {
				return nil, fmt.Errorf("%s needs a value", t)
			}
			i++
			if err := add(name, rest[i]); err != nil {
				return nil, err
			}
		default:
			p.pos = append(p.pos, t)
		}
	}
	if len(p.pos) < c.Min || len(p.pos) > c.Max {
		return nil, fmt.Errorf("`%s` takes %s", c.Path, c.argsText())
	}
	return p, nil
}

// crossCheck makes the real command parse the line and requires the same
// flags and positional arguments as our parser found.
func crossCheck(argv []string, p *parsedStep) error {
	flags, pos, err := AssistCobraParse(argv)
	if err != nil {
		return fmt.Errorf("agentctl would not accept this: %v", err)
	}
	mine := make([]string, 0, len(p.flags))
	for n := range p.flags {
		mine = append(mine, n)
	}
	sort.Strings(mine)
	sort.Strings(flags)
	if strings.Join(mine, ",") != strings.Join(flags, ",") || strings.Join(p.pos, "\x00") != strings.Join(pos, "\x00") {
		return fmt.Errorf("agentctl reads this line differently from the allowlist (flags %v vs %v): refused", flags, mine)
	}
	return nil
}

func (c *assistCmd) argsText() string {
	if c.Min == c.Max {
		return fmt.Sprintf("%d argument(s): %s", c.Min, c.Usage)
	}
	return fmt.Sprintf("%d to %d arguments: %s", c.Min, c.Max, c.Usage)
}

func checkFlagValue(name, val string) error {
	if strings.HasPrefix(val, "-") {
		return fmt.Errorf("--%s: a value cannot start with a dash", name)
	}
	if name == "access" && val != "read" && val != "edit" {
		return fmt.Errorf("--access %s is not allowed: only read or edit", val)
	}
	if name == "set" || name == "unset" {
		k, _, _ := strings.Cut(val, "=")
		if secretKey(k) {
			return fmt.Errorf("--%s %s looks like a secret field: secrets are not set by the assistant", name, k)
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

// Printable makes untrusted text safe to print: control, format and
// separator characters (and bad UTF-8) become visible \u{...} escapes.
func Printable(s string) string {
	var b strings.Builder
	for i, r := range s {
		if r == utf8.RuneError {
			if _, n := utf8.DecodeRuneInString(s[i:]); n <= 1 {
				fmt.Fprintf(&b, "\\x%02x", s[i])
				continue
			}
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			fmt.Fprintf(&b, "\\u{%04x}", r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
