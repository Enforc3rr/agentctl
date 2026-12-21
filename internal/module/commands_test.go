package module

import (
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
)

func okCmd() Command {
	return Command{Program: "gcloud", Path: []string{"compute", "instances", "list"},
		Flags: []Flag{{Name: "--zone", Value: ValueRule{Kind: ValuePattern, Pattern: `[a-z0-9-]+`}}},
		Args:  Positionals{}}
}

func TestValidateCommandSetsRefusals(t *testing.T) {
	good := []CommandSet{{ID: "read", Title: "Read", Commands: []Command{okCmd()}}}
	if err := ValidateCommandSets(good); err != nil {
		t.Fatal(err)
	}
	mut := func(f func(s *CommandSet)) []CommandSet {
		s := CommandSet{ID: "read", Title: "Read", Commands: []Command{okCmd()}}
		s.Commands[0].Flags = append([]Flag(nil), s.Commands[0].Flags...)
		s.Commands[0].Path = append([]string(nil), s.Commands[0].Path...)
		f(&s)
		return []CommandSet{s}
	}
	cases := map[string][]CommandSet{
		"shell":            mut(func(s *CommandSet) { s.Commands[0].Program = "bash" }),
		"sh":               mut(func(s *CommandSet) { s.Commands[0].Program = "sh" }),
		"python3":          mut(func(s *CommandSet) { s.Commands[0].Program = "python3" }),
		"env":              mut(func(s *CommandSet) { s.Commands[0].Program = "env" }),
		"cmd":              mut(func(s *CommandSet) { s.Commands[0].Program = "CMD" }),
		"powershell":       mut(func(s *CommandSet) { s.Commands[0].Program = "PowerShell" }),
		"a path":           mut(func(s *CommandSet) { s.Commands[0].Program = "/usr/bin/gcloud" }),
		"relative path":    mut(func(s *CommandSet) { s.Commands[0].Program = "./gcloud" }),
		"extension":        mut(func(s *CommandSet) { s.Commands[0].Program = "gcloud.cmd" }),
		"space":            mut(func(s *CommandSet) { s.Commands[0].Program = "gcloud x" }),
		"empty program":    mut(func(s *CommandSet) { s.Commands[0].Program = "" }),
		"empty path":       mut(func(s *CommandSet) { s.Commands[0].Path = nil }),
		"path word flag":   mut(func(s *CommandSet) { s.Commands[0].Path = []string{"--version"} }),
		"path word upper":  mut(func(s *CommandSet) { s.Commands[0].Path = []string{"Compute"} }),
		"short flag":       mut(func(s *CommandSet) { s.Commands[0].Flags[0].Name = "-z" }),
		"flag with =":      mut(func(s *CommandSet) { s.Commands[0].Flags[0].Name = "--zone=x" }),
		"flag upper":       mut(func(s *CommandSet) { s.Commands[0].Flags[0].Name = "--Zone" }),
		"dup flag":         mut(func(s *CommandSet) { s.Commands[0].Flags = append(s.Commands[0].Flags, s.Commands[0].Flags[0]) }),
		"bad kind":         mut(func(s *CommandSet) { s.Commands[0].Flags[0].Value.Kind = "regex" }),
		"bad pattern":      mut(func(s *CommandSet) { s.Commands[0].Flags[0].Value.Pattern = `(` }),
		"empty pattern":    mut(func(s *CommandSet) { s.Commands[0].Flags[0].Value.Pattern = `` }),
		"switch with rule": mut(func(s *CommandSet) { s.Commands[0].Flags[0].Switch = true }),
		"no commands":      mut(func(s *CommandSet) { s.Commands = nil }),
		"bad id":           mut(func(s *CommandSet) { s.ID = "Read Things" }),
		"title newline":    mut(func(s *CommandSet) { s.Title = "a\nb" }),
		"empty title":      mut(func(s *CommandSet) { s.Title = " " }),
		"warning newline":  mut(func(s *CommandSet) { s.Warning = "x\ny" }),
		"args max < min":   mut(func(s *CommandSet) { s.Commands[0].Args = Positionals{Min: 2, Max: 1} }),
		"args no rule":     mut(func(s *CommandSet) { s.Commands[0].Args = Positionals{Max: 1} }),
		"fixed empty":      mut(func(s *CommandSet) { s.Commands[0].Flags[0].Value = ValueRule{Kind: ValueFixed} }),
		"enum dash":        mut(func(s *CommandSet) { s.Commands[0].Flags[0].Value = ValueRule{Kind: ValueEnum, Enum: []string{"-x"}} }),
		"duplicate sets":   append(mut(func(*CommandSet) {}), mut(func(*CommandSet) {})...),
	}
	for name, sets := range cases {
		if err := ValidateCommandSets(sets); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestValidateCommandEnv(t *testing.T) {
	ok := &CommandEnv{Env: map[string]string{"CLOUDSDK_CONFIG": ScratchPlaceholder + "/g", "X": CredDirPlaceholder + "/f"}, Files: []string{"gcp-token"}, Vars: map[string]string{"project": "p"}}
	if err := ValidateCommandEnv(ok); err != nil {
		t.Fatal(err)
	}
	bad := []*CommandEnv{
		{Env: map[string]string{"PATH": "/tmp"}},
		{Env: map[string]string{"HOME": "/tmp"}},
		{Env: map[string]string{"LD_PRELOAD": "/x.so"}},
		{Env: map[string]string{"PYTHONPATH": "/x"}},
		{Env: map[string]string{"AGENTCTL_AGENT_TOKEN": "x"}},
		{Env: map[string]string{"BASH_ENV": "/x"}},
		{Env: map[string]string{"X=Y": "z"}},
		{Env: map[string]string{"X": "a\nb"}},
		{Env: map[string]string{"X": "${HOME}"}},
		{Files: []string{"../x"}},
		{Files: []string{"a/b"}},
		{Files: []string{".."}},
		{Vars: map[string]string{"project": "-x"}},
		{Vars: map[string]string{"Project": "x"}},
		{Hint: "a\nb"},
	}
	for i, ce := range bad {
		if ValidateCommandEnv(ce) == nil {
			t.Errorf("case %d accepted: %+v", i, ce)
		}
	}
}

func TestCheckValue(t *testing.T) {
	pat := ValueRule{Kind: ValuePattern, Pattern: `[a-z]+`}
	for v, want := range map[string]bool{"abc": true, "abc1": false, "": false, "-abc": false, "abc\n": false, "ab\ncd": false, "ABC": false} {
		if got := CheckValue(pat, v, nil) == nil; got != want {
			t.Errorf("pattern %q: %v", v, got)
		}
	}
	// an alternation is anchored as a whole, not per branch
	alt := ValueRule{Kind: ValuePattern, Pattern: `a|b`}
	if CheckValue(alt, "ax", nil) == nil || CheckValue(alt, "xb", nil) == nil || CheckValue(alt, "b", nil) != nil {
		t.Fatal("alternation not anchored as a whole")
	}
	if CheckValue(ValueRule{Kind: ValueVar, Var: "project"}, "p1", map[string]string{"project": "p1"}) != nil {
		t.Fatal("var")
	}
	if CheckValue(ValueRule{Kind: ValueVar, Var: "project"}, "p2", map[string]string{"project": "p1"}) == nil {
		t.Fatal("var mismatch accepted")
	}
	if CheckValue(ValueRule{Kind: ValueVar, Var: "project"}, "p1", nil) == nil {
		t.Fatal("var with no value accepted")
	}
	if CheckValue(ValueRule{Kind: ValueFree, Max: 5}, "123456", nil) == nil || CheckValue(ValueRule{Kind: ValueFree}, "ok", nil) != nil {
		t.Fatal("free")
	}
	if CheckValue(ValueRule{Kind: ValueEnum, Enum: []string{"a", "b"}}, "c", nil) == nil {
		t.Fatal("enum")
	}
}

type fakeCmdModule struct {
	Module
	sets []CommandSet
	env  *CommandEnv
}

func (f fakeCmdModule) Info() Info                             { return Info{Name: "fake"} }
func (f fakeCmdModule) CommandSets(*Env) ([]CommandSet, error) { return f.sets, nil }
func (f fakeCmdModule) CommandEnv(*Env, Target) (*CommandEnv, error) {
	return f.env, nil
}

func TestCommandsValidatesBuiltInAnswers(t *testing.T) {
	bad := fakeCmdModule{sets: []CommandSet{{ID: "x", Title: "X", Commands: []Command{{Program: "bash", Path: []string{"a"}}}}}}
	if _, _, err := Commands(bad, nil); err == nil || !strings.Contains(err.Error(), "shell") {
		t.Fatalf("%v", err)
	}
	if _, err := CommandEnvFor(fakeCmdModule{env: &CommandEnv{Env: map[string]string{"PATH": "x"}}}, nil, Target{}); err == nil {
		t.Fatal("reserved env accepted")
	}
	if _, err := CommandEnvFor(fakeCmdModule{}, nil, Target{}); err == nil {
		t.Fatal("nil env accepted")
	}
	if _, ok, _ := Commands(struct{ Module }{}, nil); ok {
		t.Fatal("module without the interface")
	}
}

func TestCommandsOverThePluginProtocol(t *testing.T) {
	e, calls := capPlugin(t, `["commands"]`, `commands) echo '{"command_sets":[{"id":"r","title":"R","commands":[{"program":"tool","path":["list"],"flags":[{"name":"--limit","value":{"kind":"pattern","pattern":"[0-9]+"}}]}]}]}';;
command_env) echo '{"command_env":{"env":{"TOOL_TOKEN_FILE":"${AGENTCTL_CREDENTIALS_DIR}/t"},"files":["t"],"vars":{"project":"p"}}}';;`)
	sets, ok, err := Commands(e, nil)
	if err != nil || !ok || len(sets) != 1 || sets[0].Commands[0].Flags[0].Name != "--limit" {
		t.Fatalf("%+v %v %v", sets, ok, err)
	}
	ce, err := CommandEnvFor(e, nil, Target{Agent: &model.Agent{}, Role: &model.Role{}})
	if err != nil || ce.Files[0] != "t" || ce.Vars["project"] != "p" {
		t.Fatalf("%+v %v", ce, err)
	}
	if caps := Capabilities(e); len(caps) != 1 || caps[0] != CapCommands {
		t.Fatalf("caps %v", caps)
	}
	// A plugin that answers with a shell is refused like a built-in.
	e2, _ := capPlugin(t, `["commands"]`, `commands) echo '{"command_sets":[{"id":"r","title":"R","commands":[{"program":"sh","path":["list"]}]}]}';;`)
	if _, _, err := Commands(e2, nil); err == nil {
		t.Fatal("plugin shell accepted")
	}
	// Without the capability it is never asked.
	e3, calls3 := capPlugin(t, `[]`, "")
	if _, ok := AsCommander(e3); ok {
		t.Fatal("Commander without the capability")
	}
	_ = calls
	_ = calls3
	// An empty command_env is an error.
	e4, _ := capPlugin(t, `["commands"]`, "")
	if _, err := CommandEnvFor(e4, nil, Target{}); err == nil {
		t.Fatal("empty command_env accepted")
	}
}

func TestCommandSummary(t *testing.T) {
	s := CommandSet{Commands: []Command{
		{Program: "gcloud", Path: []string{"compute", "instances", "list"}},
		{Program: "gcloud", Path: []string{"compute", "instances", "describe"}},
		{Program: "gcloud", Path: []string{"compute", "operations", "list"}},
	}}
	got := strings.Join(s.Summary(), "|")
	if got != "gcloud compute instances list, describe|gcloud compute operations list" {
		t.Fatal(got)
	}
}

func TestLaunchersAreDenied(t *testing.T) {
	for _, p := range []string{"ionice", "flock", "npx", "uvx", "bunx", "pipx", "taskset", "nice", "env", "xargs", "bash", "python3", "sudo", "timeout"} {
		if err := CheckProgram(p); err == nil {
			t.Errorf("%s is allowed", p)
		}
	}
}
