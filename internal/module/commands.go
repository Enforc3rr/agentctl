package module

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// Command sets: what a managed agent without a shell may run. A module (built
// in or a plugin with the "commands" capability) describes named sets of
// commands; the operator ticks the sets an agent may use; agentctl itself
// checks every call against the rules and runs the program with no shell
// (internal/agentcmd). The host never switches on a module name: everything
// it needs is in these types.
//
// A rule is exact. The program is a bare name. The subcommand is a fixed list
// of words. A flag is allowed only if it is listed, by its exact name
// (abbreviations are refused), and its value must pass its rule. Positional
// arguments are counted and checked. Anything else is refused.

// CapCommands is the plugin capability for Commander: methods commands and
// command_env.
const CapCommands = "commands"

// Value rule kinds.
const (
	ValueFixed   = "fixed"   // exactly Value
	ValueEnum    = "enum"    // one of Enum
	ValuePattern = "pattern" // the whole value matches Pattern (RE2, anchored by agentctl)
	ValueVar     = "var"     // exactly the host-supplied variable Var (see CommandEnv.Vars)
	ValueFree    = "free"    // any text up to Max bytes: use only when nothing narrower fits
)

// Limits on what a module may describe.
const (
	MaxCommandSets    = 16
	maxSetTools       = 4
	MaxSetCommands    = 40
	MaxCommandFlags   = 40
	MaxCommandPath    = 8
	MaxValueLen       = 1024
	DefaultFreeLen    = 256
	maxPatternLen     = 400
	maxEnumValues     = 200
	maxPositionals    = 20
	maxEnvEntries     = 40
	maxEnvValueLen    = 4096
	maxCommandFiles   = 20
	maxCommandVars    = 20
	maxTitleLen       = 80
	maxWarningLen     = 200
	maxProgramNameLen = 40
)

// Placeholders a CommandEnv value may use.
const (
	// CredDirPlaceholder is the agent's credentials folder.
	CredDirPlaceholder = "${AGENTCTL_CREDENTIALS_DIR}"
	// ScratchPlaceholder is a private empty folder made for each call and
	// removed after it.
	ScratchPlaceholder = "${AGENTCTL_SCRATCH_DIR}"
)

// ValueRule says what a flag's value or a positional argument may be.
type ValueRule struct {
	Kind    string   `json:"kind"`
	Value   string   `json:"value,omitempty"`   // fixed
	Enum    []string `json:"enum,omitempty"`    // enum
	Pattern string   `json:"pattern,omitempty"` // pattern
	Var     string   `json:"var,omitempty"`     // var
	Max     int      `json:"max,omitempty"`     // free: most bytes (default 256)
}

// Flag is one allowed option. Switch is a flag with no value (--async);
// otherwise Value says what it takes. A flag may be given once unless Repeat.
type Flag struct {
	Name   string    `json:"name"` // exact, "--zone"
	Switch bool      `json:"switch,omitempty"`
	Repeat bool      `json:"repeat,omitempty"`
	Value  ValueRule `json:"value,omitempty"`
}

// Positionals says how many arguments that are not flags follow the
// subcommand (Min..Max) and what each must look like.
type Positionals struct {
	Min   int       `json:"min,omitempty"`
	Max   int       `json:"max,omitempty"`
	Value ValueRule `json:"value,omitempty"`
}

// Command is one allowed command: Program, the exact subcommand words in Path,
// the flags and the positionals. A call must start with exactly these words.
type Command struct {
	Program string      `json:"program"`
	Path    []string    `json:"path"`
	Flags   []Flag      `json:"flags,omitempty"`
	Args    Positionals `json:"args,omitempty"`
}

// CommandSet is a named group of commands the operator can allow as one.
type CommandSet struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Warning string `json:"warning,omitempty"` // shown next to the title ("can show secrets")
	Default bool   `json:"default,omitempty"` // suggested when an agent is made for the module
	// Tools are the ids of the programs the commands need, for agents that
	// run in Docker: agentctl puts those into the agent's image from its own
	// recipes. A module never supplies install steps, only ids (gcloud).
	Tools []string `json:"tools,omitempty"`
	// Words are words or phrases of a request that point at this set
	// ("serial log"). The AI panel ticks a set whose words are in the request
	// and asks first when it has a Warning. Optional.
	Words    []string  `json:"words,omitempty"`
	Commands []Command `json:"commands"`
}

// CommandEnv is what a module's commands need besides their arguments, taken
// from the agent's own bound role. It never falls back to the operator's login:
// when the agent has no credentials, the files in Files are missing and the
// call is refused.
type CommandEnv struct {
	// Env is the environment of the program (the only one it gets besides a
	// minimal PATH). Values may use the placeholders above.
	Env map[string]string `json:"env,omitempty"`
	// Files are credential files, by name in the credentials folder, that must
	// exist and not be empty, or the call is refused.
	Files []string `json:"files,omitempty"`
	// Vars give values to ValueVar rules (for example project).
	Vars map[string]string `json:"vars,omitempty"`
	// Hint is added to the error when the program fails with "permission
	// denied": a command set does not grant cloud permissions.
	Hint string `json:"hint,omitempty"`
}

// Commander is the optional interface of a module that offers command sets.
// A plugin takes part by declaring the "commands" capability (use
// AsCommander).
type Commander interface {
	// CommandSets lists the sets. It must not call a cloud or read secrets.
	CommandSets(env *Env) ([]CommandSet, error)
	// CommandEnv returns the environment for the agent's commands from its
	// bound role t. It must not call a cloud.
	CommandEnv(env *Env, t Target) (*CommandEnv, error)
}

// AsCommander returns m's Commander, or false.
func AsCommander(m Module) (Commander, bool) {
	if e, ok := m.(*External); ok {
		if !e.HasCapability(CapCommands) {
			return nil, false
		}
		return extCommander{e}, true
	}
	c, ok := m.(Commander)
	return c, ok
}

// Commands asks m for its command sets and validates them strictly (built in
// or not). A module without the interface gives (nil, false, nil).
func Commands(m Module, env *Env) (sets []CommandSet, ok bool, err error) {
	c, ok := AsCommander(m)
	if !ok {
		return nil, false, nil
	}
	sets, err = c.CommandSets(env)
	if err != nil {
		return nil, true, err
	}
	if err := ValidateCommandSets(sets); err != nil {
		return nil, true, fmt.Errorf("module %s: %w", m.Info().Name, err)
	}
	return sets, true, nil
}

// CommandEnvFor asks m for the command environment of t and validates it.
func CommandEnvFor(m Module, env *Env, t Target) (*CommandEnv, error) {
	c, ok := AsCommander(m)
	if !ok {
		return nil, fmt.Errorf("module %s offers no command sets", m.Info().Name)
	}
	ce, err := c.CommandEnv(env, t)
	if err != nil {
		return nil, err
	}
	if ce == nil {
		return nil, fmt.Errorf("module %s returned no command environment", m.Info().Name)
	}
	if err := ValidateCommandEnv(ce); err != nil {
		return nil, fmt.Errorf("module %s: %w", m.Info().Name, err)
	}
	return ce, nil
}

type extCommander struct{ e *External }

func (x extCommander) call(req Request, env *Env) (*Response, error) {
	e, cancel := noSecrets(env)
	defer cancel()
	req.maxOut = flowMaxOutput
	return x.e.call(e, req)
}

func (x extCommander) CommandSets(env *Env) ([]CommandSet, error) {
	resp, err := x.call(Request{Method: "commands"}, env)
	if err != nil {
		return nil, err
	}
	return resp.CommandSets, nil
}

func (x extCommander) CommandEnv(env *Env, t Target) (*CommandEnv, error) {
	resp, err := x.call(Request{Method: "command_env", Target: &t}, env)
	if err != nil {
		return nil, err
	}
	if resp.CommandEnv == nil {
		return nil, fmt.Errorf("module %s returned no command environment", x.e.name)
	}
	return resp.CommandEnv, nil
}

// ---------- validation ----------

var (
	setIDRe       = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	toolIDRe      = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)
	programRe     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]{0,39}$`)
	wordRe        = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	flagNameRe    = regexp.MustCompile(`^--[a-z][a-z0-9-]{0,39}$`)
	envNameRe     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,99}$`)
	varNameRe     = regexp.MustCompile(`^[a-z][a-z0-9_]{0,29}$`)
	fileNameRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	placeholderRe = regexp.MustCompile(`\$\{[^}]*\}`)
)

// deniedPrograms are shells, interpreters, and programs whose job is to run
// another program: a command set must never name one, because the rules
// would then describe the real program only in appearance.
var deniedPrograms = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "csh": true, "tcsh": true,
	"fish": true, "ash": true, "busybox": true, "rbash": true, "mksh": true, "cmd": true,
	"powershell": true, "pwsh": true, "wsl": true, "bash.exe": true,
	"env": true, "xargs": true, "sudo": true, "su": true, "doas": true, "nice": true, "nohup": true,
	"time": true, "timeout": true, "watch": true, "setsid": true, "stdbuf": true, "command": true,
	"exec": true, "eval": true, "chroot": true, "unshare": true, "nsenter": true, "strace": true,
	"ltrace": true, "gdb": true, "script": true, "screen": true, "tmux": true, "expect": true,
	"awk": true, "gawk": true, "mawk": true, "nawk": true, "sed": true, "find": true, "tar": true,
	"ssh": true, "scp": true, "rsync": true, "nc": true, "ncat": true, "netcat": true, "socat": true,
	"telnet": true, "curl": true, "wget": true, "git": true, "make": true, "gmake": true, "cron": true,
	"osascript": true, "wscript": true, "cscript": true, "mshta": true, "rundll32": true, "regsvr32": true,
	"msiexec": true, "tclsh": true, "wish": true, "java": true, "docker": true, "podman": true,
	// launchers and wrappers that run another program named in their arguments
	"ionice": true, "flock": true, "taskset": true, "chrt": true, "numactl": true, "runuser": true,
	"setpriv": true, "capsh": true, "unbuffer": true, "faketime": true, "parallel": true, "systemd-run": true,
	"at": true, "batch": true, "crontab": true, "toybox": true, "rlwrap": true, "fakeroot": true, "proot": true,
	"bwrap": true, "firejail": true, "pkexec": true, "run0": true, "dbus-launch": true, "xdg-open": true, "open": true,
	"npx": true, "pnpx": true, "pnpm": true, "npm": true, "yarn": true, "bunx": true, "uvx": true, "uv": true,
	"pipx": true, "pip": true, "poetry": true, "tox": true, "nix-shell": true, "nix": true, "cargo": true,
	"start": true, "forfiles": true, "schtasks": true, "wmic": true, "bitsadmin": true, "certutil": true,
	"conhost": true, "wt": true, "cmd.exe": true, "xterm": true, "gnome-terminal": true, "kubectl-exec": true,
}

var deniedProgramPrefixes = []string{"python", "ruby", "perl", "php", "node", "lua", "deno", "bun", "pwsh", "powershell", "bash", "zsh", "tcl", "groovy", "julia", "rscript", "swift"}

// CheckProgram says whether name is a bare program name a command set may use.
func CheckProgram(name string) error {
	if !programRe.MatchString(name) {
		return fmt.Errorf("program %q must be a bare name (letters, digits, _, + and -), never a path", name)
	}
	l := strings.ToLower(name)
	if deniedPrograms[l] {
		return fmt.Errorf("program %q is a shell or a program that runs other programs: not allowed in a command set", name)
	}
	for _, p := range deniedProgramPrefixes {
		if strings.HasPrefix(l, p) {
			return fmt.Errorf("program %q is a shell or an interpreter: not allowed in a command set", name)
		}
	}
	return nil
}

// cleanValue reports why s can never be a value: control characters, bad
// UTF-8, too long, or a leading dash (which a program would take for a flag).
func cleanValue(s string, max int) error {
	if len(s) == 0 {
		return errors.New("is empty")
	}
	if len(s) > max {
		return fmt.Errorf("is longer than %d bytes", max)
	}
	if !utf8.ValidString(s) {
		return errors.New("is not valid UTF-8")
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return errors.New("has a control character (a newline, a tab or NUL)")
		}
	}
	if s[0] == '-' {
		return errors.New("starts with a dash")
	}
	return nil
}

// patternRe compiles a pattern so it must match the whole value.
func patternRe(p string) (*regexp.Regexp, error) {
	if len(p) == 0 || len(p) > maxPatternLen {
		return nil, fmt.Errorf("pattern must be 1 to %d bytes", maxPatternLen)
	}
	return regexp.Compile(`^(?:` + p + `)$`)
}

// ValidateRule checks one value rule.
func ValidateRule(r ValueRule) error {
	switch r.Kind {
	case ValueFixed:
		if r.Value == "" || len(r.Value) > MaxValueLen || !utf8.ValidString(r.Value) || strings.ContainsAny(r.Value, "\x00\n\r") {
			return errors.New("a fixed value must be 1 to 1024 characters without newlines")
		}
	case ValueEnum:
		if len(r.Enum) == 0 || len(r.Enum) > maxEnumValues {
			return fmt.Errorf("an enum needs 1 to %d values", maxEnumValues)
		}
		for _, v := range r.Enum {
			if err := cleanValue(v, MaxValueLen); err != nil {
				return fmt.Errorf("enum value %q %v", v, err)
			}
		}
	case ValuePattern:
		if _, err := patternRe(r.Pattern); err != nil {
			return fmt.Errorf("pattern %q: %v", r.Pattern, err)
		}
	case ValueVar:
		if !varNameRe.MatchString(r.Var) {
			return fmt.Errorf("variable name %q is not valid", r.Var)
		}
	case ValueFree:
		if r.Max < 0 || r.Max > MaxValueLen {
			return fmt.Errorf("free text may be at most %d bytes", MaxValueLen)
		}
	default:
		return fmt.Errorf("value rule kind %q: use fixed, enum, pattern, var or free", r.Kind)
	}
	return nil
}

// ValidateCommandSets checks what a module returned. It is strict on purpose:
// a plugin's answer is checked the same way as a built-in's.
func ValidateCommandSets(sets []CommandSet) error {
	if len(sets) > MaxCommandSets {
		return fmt.Errorf("more than %d command sets", MaxCommandSets)
	}
	seen := map[string]bool{}
	for _, s := range sets {
		if !setIDRe.MatchString(s.ID) {
			return fmt.Errorf("command set id %q: use lowercase letters, digits and dashes, starting with a letter", s.ID)
		}
		if seen[s.ID] {
			return fmt.Errorf("command set %q is listed twice", s.ID)
		}
		seen[s.ID] = true
		if strings.TrimSpace(s.Title) == "" || len(s.Title) > maxTitleLen || hasControl(s.Title) {
			return fmt.Errorf("command set %s: the title must be 1 to %d characters on one line", s.ID, maxTitleLen)
		}
		if len(s.Warning) > maxWarningLen || hasControl(s.Warning) {
			return fmt.Errorf("command set %s: the warning must be on one line, at most %d characters", s.ID, maxWarningLen)
		}
		if err := ValidateWords(s.Words); err != nil {
			return fmt.Errorf("command set %s: %w", s.ID, err)
		}
		if len(s.Tools) > maxSetTools {
			return fmt.Errorf("command set %s: more than %d tools", s.ID, maxSetTools)
		}
		for _, t := range s.Tools {
			if !toolIDRe.MatchString(t) {
				return fmt.Errorf("command set %s: tool id %q: use lowercase letters, digits and dashes, starting with a letter", s.ID, t)
			}
		}
		if len(s.Commands) == 0 || len(s.Commands) > MaxSetCommands {
			return fmt.Errorf("command set %s: needs 1 to %d commands", s.ID, MaxSetCommands)
		}
		for i, c := range s.Commands {
			if err := ValidateCommand(c); err != nil {
				return fmt.Errorf("command set %s, command %d: %w", s.ID, i+1, err)
			}
		}
	}
	return nil
}

// MaxWords and MaxWordLen bound the request words of an option or a set.
const (
	MaxWords   = 20
	MaxWordLen = 40
)

// ValidateWords checks a list of request words: short, on one line.
func ValidateWords(w []string) error {
	if len(w) > MaxWords {
		return fmt.Errorf("more than %d request words", MaxWords)
	}
	for _, x := range w {
		if strings.TrimSpace(x) == "" || len(x) > MaxWordLen || hasControl(x) {
			return fmt.Errorf("request word %q: 1 to %d characters on one line", x, MaxWordLen)
		}
	}
	return nil
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// ValidateCommand checks one command's rules.
func ValidateCommand(c Command) error {
	if err := CheckProgram(c.Program); err != nil {
		return err
	}
	if len(c.Path) == 0 || len(c.Path) > MaxCommandPath {
		return fmt.Errorf("%s: the subcommand needs 1 to %d words", c.Program, MaxCommandPath)
	}
	for _, w := range c.Path {
		if !wordRe.MatchString(w) {
			return fmt.Errorf("%s: subcommand word %q: use lowercase letters, digits and dashes", c.Program, w)
		}
	}
	if len(c.Flags) > MaxCommandFlags {
		return fmt.Errorf("%s: more than %d flags", c.Program, MaxCommandFlags)
	}
	seen := map[string]bool{}
	for _, f := range c.Flags {
		if !flagNameRe.MatchString(f.Name) {
			return fmt.Errorf("flag %q: use a long flag such as --zone (short flags and anything else are refused)", f.Name)
		}
		if seen[f.Name] {
			return fmt.Errorf("flag %s is listed twice", f.Name)
		}
		seen[f.Name] = true
		if f.Switch {
			if f.Value.Kind != "" {
				return fmt.Errorf("flag %s is a switch and takes no value rule", f.Name)
			}
			continue
		}
		if err := ValidateRule(f.Value); err != nil {
			return fmt.Errorf("flag %s: %w", f.Name, err)
		}
	}
	a := c.Args
	if a.Min < 0 || a.Max < a.Min || a.Max > maxPositionals {
		return fmt.Errorf("positional arguments: need 0 <= min <= max <= %d", maxPositionals)
	}
	if a.Max > 0 {
		if err := ValidateRule(a.Value); err != nil {
			return fmt.Errorf("positional arguments: %w", err)
		}
	} else if a.Value.Kind != "" {
		return errors.New("positional arguments: a rule without a maximum")
	}
	return nil
}

// reservedEnv are variables a command set may not set: they decide where a
// program is found or make it load code.
var reservedEnv = map[string]bool{
	"PATH": true, "HOME": true, "USERPROFILE": true, "TMPDIR": true, "TEMP": true, "TMP": true,
	"SHELL": true, "IFS": true, "ENV": true, "BASH_ENV": true, "CDPATH": true, "PS4": true,
	"PROMPT_COMMAND": true, "LD_PRELOAD": true, "LD_LIBRARY_PATH": true, "LD_AUDIT": true,
	"JAVA_TOOL_OPTIONS": true, "_JAVA_OPTIONS": true, "JDK_JAVA_OPTIONS": true, "COMSPEC": true,
	"PATHEXT": true, "SYSTEMROOT": true, "WINDIR": true, "SHELLOPTS": true, "BASHOPTS": true,
}

var reservedEnvPrefixes = []string{"AGENTCTL_", "LD_", "DYLD_", "PYTHON", "PERL", "RUBY", "NODE_", "BASH_FUNC_"}

// ValidateCommandEnv checks what a module returned for CommandEnv.
func ValidateCommandEnv(ce *CommandEnv) error {
	if len(ce.Env) > maxEnvEntries {
		return fmt.Errorf("more than %d environment variables", maxEnvEntries)
	}
	for k, v := range ce.Env {
		if !envNameRe.MatchString(k) {
			return fmt.Errorf("environment variable name %q is not valid", k)
		}
		u := strings.ToUpper(k)
		if reservedEnv[u] {
			return fmt.Errorf("environment variable %s may not be set by a command set", k)
		}
		for _, p := range reservedEnvPrefixes {
			if strings.HasPrefix(u, p) {
				return fmt.Errorf("environment variable %s may not be set by a command set (reserved prefix %s)", k, p)
			}
		}
		if len(v) > maxEnvValueLen || !utf8.ValidString(v) || strings.ContainsAny(v, "\x00\n\r") {
			return fmt.Errorf("environment variable %s: the value must be one line, at most %d bytes", k, maxEnvValueLen)
		}
		for _, p := range placeholderRe.FindAllString(v, -1) {
			if p != CredDirPlaceholder && p != ScratchPlaceholder {
				return fmt.Errorf("environment variable %s: unknown placeholder %s", k, p)
			}
		}
	}
	if len(ce.Files) > maxCommandFiles {
		return fmt.Errorf("more than %d credential files", maxCommandFiles)
	}
	for _, f := range ce.Files {
		if !fileNameRe.MatchString(f) || f == "." || f == ".." || strings.Contains(f, "..") {
			return fmt.Errorf("credential file name %q is not a bare file name", f)
		}
	}
	if len(ce.Vars) > maxCommandVars {
		return fmt.Errorf("more than %d variables", maxCommandVars)
	}
	for k, v := range ce.Vars {
		if !varNameRe.MatchString(k) {
			return fmt.Errorf("variable name %q is not valid", k)
		}
		if err := cleanValue(v, MaxValueLen); err != nil {
			return fmt.Errorf("variable %s %v", k, err)
		}
	}
	if len(ce.Hint) > 400 || hasControl(ce.Hint) {
		return errors.New("the hint must be one line, at most 400 characters")
	}
	return nil
}

// ---------- display ----------

// Line is a command as one line for a person: program, subcommand and
// flags, e.g. "gcloud compute instances describe NAME [--zone ...]".
func (c Command) Line() string {
	var b strings.Builder
	b.WriteString(c.Program)
	for _, w := range c.Path {
		b.WriteByte(' ')
		b.WriteString(w)
	}
	for i := 0; i < c.Args.Max; i++ {
		if i < c.Args.Min {
			b.WriteString(" ARG")
		} else {
			b.WriteString(" [ARG]")
		}
		if i == 1 && c.Args.Max > 3 {
			b.WriteString(fmt.Sprintf(" ... (up to %d)", c.Args.Max))
			break
		}
	}
	var fl []string
	for _, f := range c.Flags {
		fl = append(fl, f.Name)
	}
	if len(fl) > 0 {
		b.WriteString("  [" + strings.Join(fl, " ") + "]")
	}
	return b.String()
}

// Summary lists a set's commands compactly, grouping commands that differ
// only in the last word: "gcloud compute instances list, describe".
func (s CommandSet) Summary() []string {
	type group struct {
		prefix string
		last   []string
	}
	var order []string
	groups := map[string]*group{}
	for _, c := range s.Commands {
		p := append([]string{c.Program}, c.Path[:len(c.Path)-1]...)
		key := strings.Join(p, " ")
		g := groups[key]
		if g == nil {
			g = &group{prefix: key}
			groups[key] = g
			order = append(order, key)
		}
		g.last = append(g.last, c.Path[len(c.Path)-1])
	}
	var out []string
	for _, k := range order {
		out = append(out, groups[k].prefix+" "+strings.Join(groups[k].last, ", "))
	}
	return out
}

// SetIDs returns the ids of sets, sorted.
func SetIDs(sets []CommandSet) []string {
	var ids []string
	for _, s := range sets {
		ids = append(ids, s.ID)
	}
	sort.Strings(ids)
	return ids
}

// CheckValue says whether v passes rule r. vars gives the values of ValueVar
// rules. Whatever the rule, a value has no control characters, is valid UTF-8,
// is not empty, is at most MaxValueLen bytes and does not start with a dash.
func CheckValue(r ValueRule, v string, vars map[string]string) error {
	max := MaxValueLen
	if r.Kind == ValueFree {
		max = r.Max
		if max <= 0 {
			max = DefaultFreeLen
		}
	}
	if err := cleanValue(v, max); err != nil {
		return err
	}
	switch r.Kind {
	case ValueFixed:
		if v != r.Value {
			return fmt.Errorf("must be exactly %q", r.Value)
		}
	case ValueEnum:
		for _, e := range r.Enum {
			if e == v {
				return nil
			}
		}
		return fmt.Errorf("must be one of %s", strings.Join(r.Enum, ", "))
	case ValuePattern:
		re, err := patternRe(r.Pattern)
		if err != nil {
			return err
		}
		if !re.MatchString(v) {
			return fmt.Errorf("does not match the allowed form %s", r.Pattern)
		}
	case ValueVar:
		want, ok := vars[r.Var]
		if !ok || want == "" {
			return fmt.Errorf("no value is set for %s", r.Var)
		}
		if v != want {
			return fmt.Errorf("must be exactly %q (this agent's %s)", want, r.Var)
		}
	case ValueFree:
	default:
		return fmt.Errorf("unknown rule kind %q", r.Kind)
	}
	return nil
}
