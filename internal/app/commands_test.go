package app

import (
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/agentcmd"
	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// cmdMod is a module with command sets, on top of the in-memory fake cloud.
type cmdMod struct {
	*fakeModule
	dropSet bool // the module no longer has its set
}

var cmdm = &cmdMod{fakeModule: fake}

func init() { module.Register(cmdm) }

func (c *cmdMod) Info() module.Info {
	return module.Info{Name: "cmdcloud", Description: "test module with commands"}
}

func (c *cmdMod) Credentials(_ *module.Env, t module.Target) (*module.Credentials, error) {
	return &module.Credentials{
		Env:   map[string]string{"CMD_TOKEN": "tok-" + t.Role.Name},
		Files: map[string]string{"cmd-token-" + t.Role.Name: "tok-" + t.Role.Name},
	}, nil
}

func (c *cmdMod) CommandSets(*module.Env) ([]module.CommandSet, error) {
	if c.dropSet {
		return []module.CommandSet{{ID: "other", Title: "Other", Commands: []module.Command{{Program: "cmdtool", Path: []string{"x"}}}}}, nil
	}
	return []module.CommandSet{
		{ID: "read", Title: "Read things", Default: true, Commands: []module.Command{
			{Program: "cmdtool", Path: []string{"list"}, Flags: []module.Flag{{Name: "--limit", Value: module.ValueRule{Kind: module.ValuePattern, Pattern: `[0-9]+`}}}},
		}},
		{ID: "write", Title: "Change things", Warning: "changes things", Commands: []module.Command{
			{Program: "cmdtool", Path: []string{"delete"}, Args: module.Positionals{Min: 1, Max: 1, Value: module.ValueRule{Kind: module.ValuePattern, Pattern: `[a-z]+`}}},
		}},
	}, nil
}

func (c *cmdMod) CommandEnv(_ *module.Env, t module.Target) (*module.CommandEnv, error) {
	f := "cmd-token-" + t.Role.Name
	return &module.CommandEnv{
		Env:   map[string]string{"CMD_TOKEN_FILE": module.CredDirPlaceholder + "/" + f},
		Files: []string{f}, Vars: map[string]string{"project": "p"},
	}, nil
}

// cmdSetup makes an app with a managed claude-code agent "mon", a role on the
// cmdcloud module bound to it, a fake supervisor and a fake cmdtool on PATH.
func cmdSetup(t *testing.T, refs ...model.CommandRef) *App {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	cmdm.dropSet = false
	a := newApp(t)
	fakeSupervisor(t, filepath.Join(t.TempDir(), "sup"))
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "cmdtool"), []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "mon", Kind: model.KindClaudeCode, Managed: &model.ManagedSpec{Access: model.AccessRead, Commands: refs}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateRole("cr", "cmdcloud", "", map[string]any{"perms": []any{"read"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Bind("mon", "cr", ""); err != nil {
		t.Fatal(err)
	}
	return a
}

// claudeDir is the folder of the fake claude that fakeSupervisor put on PATH.
func claudeDir(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("claude")
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(p)
}

func agentDirOf(t *testing.T, a *App, name string) string {
	t.Helper()
	st, err := a.Load()
	if err != nil {
		t.Fatal(err)
	}
	ag, err := st.Agent(name)
	if err != nil {
		t.Fatal(err)
	}
	return a.WS.LocalPath("agents", ag.ID)
}

func TestStartResolvesTheTickedSetsIntoRules(t *testing.T) {
	a := cmdSetup(t, model.CommandRef{Module: "cmdcloud", Set: "read"})
	if _, err := a.StartAgent("mon"); err != nil {
		t.Fatal(err)
	}
	defer a.StopAgent("mon")
	dir := agentDirOf(t, a, "mon")
	rules, err := readRules(dir)
	if err != nil || rules == nil {
		t.Fatalf("%v %v", rules, err)
	}
	if len(rules.Sets) != 1 || rules.Sets[0].ID != "read" || rules.CredDir != filepath.Join(dir, "credentials") {
		t.Fatalf("%+v", rules)
	}
	if p := rules.Programs["cmdtool"]; !filepath.IsAbs(p) || strings.HasPrefix(p, a.WS.Dir) {
		t.Fatalf("program %q", p)
	}
	me := rules.Modules["cmdcloud"]
	if len(me.Files) != 1 || me.Files[0] != "cmd-token-cr" {
		t.Fatalf("%+v", me)
	}
	if _, err := os.Stat(filepath.Join(rules.CredDir, me.Files[0])); err != nil {
		t.Fatalf("the credential file the rules ask for was not written: %v", err)
	}
	for _, f := range rules.Forbidden {
		if f == "" {
			t.Fatal("empty forbidden")
		}
	}
	if fi, _ := os.Stat(filepath.Join(dir, agentrun.RulesFile)); fi == nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi)
	}
	// the set allows what it lists and nothing else
	if _, err := rules.Check([]string{"cmdtool", "list", "--limit=3"}); err != nil {
		t.Fatal(err)
	}
	if _, err := rules.Check([]string{"cmdtool", "delete", "x"}); err == nil {
		t.Fatal("a set that was not ticked is allowed")
	}
	// running it through the runner works and uses the agent's own credentials
	res := (&agentcmd.Runner{Rules: rules}).Run(t.Context(), []string{"cmdtool", "list"})
	if res.IsError || !strings.Contains(res.Text, "ok") {
		t.Fatalf("%+v", res)
	}
	// stop, drop the sets, start again: no rules left behind
	if err := a.StopAgent("mon"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.SetAgentCommands("mon", nil, []model.CommandRef{{Module: "cmdcloud", Set: "read"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StartAgent("mon"); err != nil {
		t.Fatal(err)
	}
	if r, err := readRules(dir); r != nil || err != nil {
		t.Fatalf("stale rules after the sets were removed: %v %v", r, err)
	}
}

func TestStartRefusesWhatItCannotResolve(t *testing.T) {
	ref := model.CommandRef{Module: "cmdcloud", Set: "read"}
	t.Run("no role of the module", func(t *testing.T) {
		a := cmdSetup(t, ref)
		if err := a.Unbind("mon", "cr", ModeDelete); err != nil {
			t.Fatal(err)
		}
		_, err := a.StartAgent("mon")
		if err == nil || !strings.Contains(err.Error(), "never uses yours") {
			t.Fatalf("%v", err)
		}
		if r, _ := readRules(agentDirOf(t, a, "mon")); r != nil {
			t.Fatal("rules were left behind by a refused start")
		}
	})
	t.Run("two roles of the module", func(t *testing.T) {
		a := cmdSetup(t, ref)
		if _, err := a.CreateRole("cr2", "cmdcloud", "", map[string]any{"perms": []any{"read"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Bind("mon", "cr2", ""); err != nil {
			t.Fatal(err)
		}
		_, err := a.StartAgent("mon")
		if err == nil || !strings.Contains(err.Error(), "several cmdcloud roles") {
			t.Fatalf("%v", err)
		}
	})
	t.Run("the module lost the set", func(t *testing.T) {
		a := cmdSetup(t, ref)
		cmdm.dropSet = true
		defer func() { cmdm.dropSet = false }()
		_, err := a.StartAgent("mon")
		if err == nil || !strings.Contains(err.Error(), `no command set "read"`) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("program not installed", func(t *testing.T) {
		a := cmdSetup(t, ref)
		t.Setenv("PATH", claudeDir(t)+string(os.PathListSeparator)+t.TempDir())
		_, err := a.StartAgent("mon")
		if err == nil || !strings.Contains(err.Error(), "cmdtool was not found") {
			t.Fatalf("%v", err)
		}
	})
	t.Run("program inside the workspace", func(t *testing.T) {
		a := cmdSetup(t, ref)
		bin := filepath.Join(a.WS.Dir, "bin")
		_ = os.MkdirAll(bin, 0o755)
		_ = os.WriteFile(filepath.Join(bin, "cmdtool"), []byte("#!/bin/sh\n"), 0o755)
		t.Setenv("PATH", bin+string(os.PathListSeparator)+claudeDir(t))
		_, err := a.StartAgent("mon")
		if err == nil || !strings.Contains(err.Error(), "inside the workspace") {
			t.Fatalf("%v", err)
		}
	})
	t.Run("expired binding", func(t *testing.T) {
		a := cmdSetup(t, ref)
		if err := a.WS.Update(func(st *model.State) error {
			past := a.now().Add(-1)
			for _, b := range st.Bindings {
				b.ExpiresAt = &past
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := a.StartAgent("mon"); err == nil {
			t.Fatal("started with an expired role")
		}
	})
}

func TestAccessFullHasNoRules(t *testing.T) {
	a := cmdSetup(t, model.CommandRef{Module: "cmdcloud", Set: "read"})
	if err := a.WS.Update(func(st *model.State) error { st.Agents[0].Managed.Access = model.AccessFull; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := a.StartAgent("mon"); err != nil {
		t.Fatal(err)
	}
	defer a.StopAgent("mon")
	if r, _ := readRules(agentDirOf(t, a, "mon")); r != nil {
		t.Fatal("rules for an agent that has a shell")
	}
	info, err := a.AgentCommands("mon")
	if err != nil || info.Note == "" {
		t.Fatalf("%+v %v", info, err)
	}
}

func TestSetAgentCommandsAuditsValidatesAndSaysWhenItApplies(t *testing.T) {
	a := cmdSetup(t)
	read := model.CommandRef{Module: "cmdcloud", Set: "read"}
	write := model.CommandRef{Module: "cmdcloud", Set: "write"}
	if _, _, err := a.SetAgentCommands("mon", []model.CommandRef{{Module: "cmdcloud", Set: "nope"}}, nil); err == nil || !strings.Contains(err.Error(), "read, write") {
		t.Fatalf("%v", err)
	}
	if _, _, err := a.SetAgentCommands("mon", []model.CommandRef{{Module: "nomod", Set: "x"}}, nil); err == nil {
		t.Fatal("unknown module accepted")
	}
	if _, _, err := a.SetAgentCommands("mon", nil, nil); err == nil {
		t.Fatal("empty change accepted")
	}
	refs, running, err := a.SetAgentCommands("mon", []model.CommandRef{write, read, read}, nil)
	if err != nil || running || len(refs) != 2 || refs[0] != read {
		t.Fatalf("%v %v %v", refs, running, err)
	}
	st, _ := a.Load()
	if st.FormatVersion() != 5 {
		t.Fatalf("version %d", st.FormatVersion())
	}
	var audited bool
	for _, e := range st.Audit {
		audited = audited || (e.Action == "agent.commands" && e.Target == "mon" && strings.Contains(e.Detail, "allow cmdcloud:write"))
	}
	if !audited {
		t.Fatal("not audited")
	}
	// a running agent keeps the rules it started with, and is told so
	if _, err := a.StartAgent("mon"); err != nil {
		t.Fatal(err)
	}
	defer a.StopAgent("mon")
	if _, running, err = a.SetAgentCommands("mon", nil, []model.CommandRef{write}); err != nil || !running {
		t.Fatalf("running=%v %v", running, err)
	}
	rules, _ := readRules(agentDirOf(t, a, "mon"))
	if rules == nil || len(rules.Sets) != 2 {
		t.Fatalf("a change must not touch a running agent's rules: %+v", rules)
	}
	info, err := a.AgentCommands("mon")
	if err != nil || len(info.Sets) != 1 || info.Sets[0].Commands[0] != "cmdtool list  [--limit]" || !info.Running {
		t.Fatalf("%+v %v", info, err)
	}
	// a plain agent has no command sets to change
	if _, err := a.CreateAgent(CreateAgentOpts{Name: "plain", Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.SetAgentCommands("plain", []model.CommandRef{read}, nil); err == nil {
		t.Fatal("command sets on an agent that is not managed")
	}
}

func TestCreateWithAnUnknownSetCreatesNothing(t *testing.T) {
	a := newApp(t)
	_, err := a.CreateAgent(CreateAgentOpts{Name: "m", Kind: model.KindClaudeCode, Managed: &model.ManagedSpec{Commands: []model.CommandRef{{Module: "cmdcloud", Set: "zzz"}}}})
	if err == nil {
		t.Fatal("accepted")
	}
	if st, _ := a.Load(); len(st.Agents) != 0 {
		t.Fatal("the agent was created")
	}
	if _, err := ParseCommandRefs([]string{"nocolon"}); err == nil {
		t.Fatal("bad ref")
	}
}

// readRules reads the rules the way the supervisor would: against the hash of
// the file as the host wrote it ("" when there is no file).
func readRules(dir string) (*agentcmd.Rules, error) {
	b, err := os.ReadFile(filepath.Join(dir, agentrun.RulesFile))
	h := ""
	if err == nil {
		h = agentrun.HashRules(b)
	}
	return agentrun.ReadRules(dir, h)
}
