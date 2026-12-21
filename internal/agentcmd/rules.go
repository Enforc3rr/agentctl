// Package agentcmd runs the commands a module lets a managed agent run, with
// no shell: Rules (what the host resolved at agent start), Check (one call
// against the rules), Runner (run it safely) and the MCP server that gives
// claude-code and codex the one tool, run_command. It must not import app,
// workspace or any concrete module.
package agentcmd

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// RulesVersion is the format of commands.json.
const RulesVersion = 1

// Limits on one call.
const (
	MaxArgs   = 64
	MaxArgLen = module.MaxValueLen
)

// ModuleEnv is the environment of one module's commands, as the module gave
// it for the agent's bound role.
type ModuleEnv struct {
	Env   map[string]string `json:"env,omitempty"`
	Files []string          `json:"files,omitempty"`
	Vars  map[string]string `json:"vars,omitempty"`
	Hint  string            `json:"hint,omitempty"`
}

// Set is one ticked command set.
type Set struct {
	Module   string           `json:"module"`
	ID       string           `json:"id"`
	Title    string           `json:"title"`
	Commands []module.Command `json:"commands"`
}

// Rules is everything the host resolved at start for one agent. The
// supervisor and the tool read it; the agent cannot change it at read or edit
// access.
type Rules struct {
	Version int `json:"version"`
	// Agent is the agent's name, for hints shown to the model.
	Agent string `json:"agent,omitempty"`
	// CredDir is the credentials folder as the agent sees it.
	CredDir string `json:"cred_dir"`
	// Forbidden are folders a program must not live in (the workspace, the
	// agent's folder, its working folder), as the agent sees them.
	Forbidden []string `json:"forbidden,omitempty"`
	// Programs maps a program name to its absolute path, resolved by the host
	// at start. Empty in a container: the program is looked up there.
	Programs map[string]string    `json:"programs,omitempty"`
	Modules  map[string]ModuleEnv `json:"modules"`
	Sets     []Set                `json:"sets"`
}

// Validate checks rules read from a file as strictly as module output.
func (r *Rules) Validate() error {
	if r.Version != RulesVersion {
		return fmt.Errorf("commands.json has version %d, this build reads %d", r.Version, RulesVersion)
	}
	if r.CredDir == "" {
		return errors.New("commands.json has no credentials folder")
	}
	if len(r.Agent) > 100 || strings.ContainsAny(r.Agent, "\x00\r\n`") {
		return errors.New("commands.json has an invalid agent name")
	}
	for _, s := range r.Sets {
		if err := module.ValidateCommandSets([]module.CommandSet{{ID: s.ID, Title: s.Title, Commands: s.Commands}}); err != nil {
			return err
		}
		me, ok := r.Modules[s.Module]
		if !ok {
			return fmt.Errorf("set %s:%s has no module environment", s.Module, s.ID)
		}
		if err := module.ValidateCommandEnv(&module.CommandEnv{Env: me.Env, Files: me.Files, Vars: me.Vars, Hint: me.Hint}); err != nil {
			return err
		}
	}
	return nil
}

// Match is a call that passed the rules.
type Match struct {
	Set     Set
	Command module.Command
	Program string   // the bare name
	Args    []string // what to pass after the program: path words, then flags as --name=value, then positionals
}

// Refusal is a call the rules do not allow. Its text names what is allowed.
type Refusal struct {
	Reason  string
	Allowed []string
}

func (e *Refusal) Error() string {
	var b strings.Builder
	b.WriteString("not an allowed command")
	if e.Reason != "" {
		b.WriteString(": " + e.Reason)
	}
	if len(e.Allowed) == 0 {
		b.WriteString("\nno commands are allowed for this agent")
	} else {
		b.WriteString("\nallowed commands:")
		for _, a := range e.Allowed {
			b.WriteString("\n  " + a)
		}
	}
	return b.String()
}

// AllowedLines lists the allowed commands, one per line.
func (r *Rules) AllowedLines() []string {
	var out []string
	for _, s := range r.Sets {
		for _, c := range s.Commands {
			out = append(out, c.Line())
		}
	}
	return out
}

func (r *Rules) refuse(format string, a ...any) error {
	return &Refusal{Reason: fmt.Sprintf(format, a...), Allowed: r.AllowedLines()}
}

// Check matches argv (program first) against the rules. Nothing is run.
func (r *Rules) Check(argv []string) (*Match, error) {
	if len(argv) == 0 {
		return nil, r.refuse("argv is empty")
	}
	if len(argv) > MaxArgs {
		return nil, r.refuse("more than %d arguments", MaxArgs)
	}
	for i, a := range argv {
		switch {
		case len(a) > MaxArgLen:
			return nil, r.refuse("argument %d is longer than %d bytes", i, MaxArgLen)
		case !utf8.ValidString(a):
			return nil, r.refuse("argument %d is not valid UTF-8", i)
		case strings.ContainsFunc(a, func(c rune) bool { return c < 0x20 || c == 0x7f }):
			return nil, r.refuse("argument %d has a control character (a newline, a tab or NUL)", i)
		}
	}
	prog := argv[0]
	if prog == "" || strings.ContainsAny(prog, `/\`) {
		return nil, r.refuse("the program must be a bare name such as gcloud, not a path")
	}
	var firstErr error
	known := false
	for _, s := range r.Sets {
		for _, c := range s.Commands {
			if c.Program != prog || !hasPrefix(argv[1:], c.Path) {
				continue
			}
			known = true
			args, err := r.matchArgs(s, c, argv[1+len(c.Path):])
			if err == nil {
				return &Match{Set: s, Command: c, Program: prog, Args: append(append([]string{}, c.Path...), args...)}, nil
			}
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if known {
		return nil, r.refuse("%v", firstErr)
	}
	return nil, r.refuse("%s %s is not in any allowed set", prog, strings.Join(argv[1:min(len(argv), 4)], " "))
}

func hasPrefix(a, p []string) bool {
	if len(a) < len(p) {
		return false
	}
	for i := range p {
		if a[i] != p[i] {
			return false
		}
	}
	return true
}

// matchArgs checks the flags and positionals after the subcommand. A flag
// is only its exact name, in the form --flag=value or --flag value (the value
// is passed on as one argument, --flag=value, so the program cannot read it
// as anything else). Single-dash words, "--" and abbreviations are refused.
func (r *Rules) matchArgs(s Set, c module.Command, rest []string) ([]string, error) {
	vars := r.Modules[s.Module].Vars
	flags := map[string]module.Flag{}
	for _, f := range c.Flags {
		flags[f.Name] = f
	}
	seen := map[string]bool{}
	var flagArgs, pos []string
	for i := 0; i < len(rest); i++ {
		t := rest[i]
		if !strings.HasPrefix(t, "-") {
			pos = append(pos, t)
			continue
		}
		name, val, hasVal := strings.Cut(t, "=")
		f, ok := flags[name]
		if !ok {
			return nil, fmt.Errorf("flag %q is not allowed here (flags must be written in full)", name)
		}
		if seen[name] && !f.Repeat {
			return nil, fmt.Errorf("flag %s is given more than once", name)
		}
		seen[name] = true
		if f.Switch {
			if hasVal {
				return nil, fmt.Errorf("flag %s takes no value", name)
			}
			flagArgs = append(flagArgs, name)
			continue
		}
		if !hasVal {
			if i+1 >= len(rest) {
				return nil, fmt.Errorf("flag %s needs a value", name)
			}
			i++
			val = rest[i]
		}
		if err := module.CheckValue(f.Value, val, vars); err != nil {
			return nil, fmt.Errorf("value of %s %v", name, err)
		}
		flagArgs = append(flagArgs, name+"="+val)
	}
	if len(pos) < c.Args.Min || len(pos) > c.Args.Max {
		return nil, fmt.Errorf("%s %s takes %s", c.Program, strings.Join(c.Path, " "), countText(c.Args.Min, c.Args.Max))
	}
	for _, p := range pos {
		if err := module.CheckValue(c.Args.Value, p, vars); err != nil {
			return nil, fmt.Errorf("argument %q %v", p, err)
		}
	}
	return append(flagArgs, pos...), nil
}

func countText(min, max int) string {
	switch {
	case max == 0:
		return "no positional arguments"
	case min == max:
		return fmt.Sprintf("%d positional argument(s)", min)
	}
	return fmt.Sprintf("%d to %d positional arguments", min, max)
}
