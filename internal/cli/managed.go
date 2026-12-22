package cli

import (
	"context"
	"errors"
	"fmt"
	"github.com/Enforc3rr/agentctl/internal/agentcmd"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

// managedFlags are the flags that describe a managed agent, shared by
// `agent create` and `launch`.
type managedFlags struct {
	provider, model, task, access, baseURL string
	args                                   []string
	every, at, days, session               string
	allow                                  []string
	err                                    error // from the last spec call (bad --days)
}

func (f *managedFlags) bind(c *cobra.Command) {
	c.Flags().StringVar(&f.provider, "provider", "", "LLM provider for byok agents: "+strings.Join(model.Providers, ", "))
	c.Flags().StringVar(&f.model, "model", "", "model name (optional for claude-code, codex and byok anthropic; required for byok openai and openrouter)")
	c.Flags().StringVar(&f.baseURL, "base-url", "", "API address for byok agents (compatible endpoints; https, or http to localhost)")
	c.Flags().StringVar(&f.task, "task", "", "first instruction, run once when the agent first starts")
	c.Flags().StringVar(&f.access, "access", "", "the agent's own tool access: read, edit (default) or full")
	c.Flags().StringVar(&f.every, "every", "", "repeat the task at this interval, 1m to 7d (5m, 1h, 1d); needs --task")
	c.Flags().StringVar(&f.at, "at", "", "repeat the task at this local time, HH:MM; needs --task")
	c.Flags().StringVar(&f.days, "days", "", "with --at: weekdays, e.g. mon,tue or weekdays (default every day)")
	c.Flags().StringVar(&f.session, "session", "", "scheduled runs: fresh (default, a new session each time) or same (continue the chat session)")
	c.Flags().StringArrayVar(&f.allow, "allow", nil, "a module command set the agent may run, MODULE:SET (repeatable; see `agentctl module commands MODULE`); read and edit access only")
	c.Flags().StringArrayVar(&f.args, "arg", nil, "extra argument for the claude/codex command line (repeatable)")
}

// spec returns the managed spec, or nil when the agent is not a managed one:
// a managed flag was given, or the kind is codex or byok and there is no command.
// A plain --kind claude-code stays an ordinary agent with its own command.
func (f *managedFlags) spec(cmd *cobra.Command, kind string, always, hasCmd bool) *model.ManagedSpec {
	given := false
	for _, n := range []string{"provider", "model", "task", "access", "arg", "base-url", "every", "at", "days", "session", "allow"} {
		given = given || cmd.Flags().Changed(n)
	}
	// Without a managed flag, codex and byok given a command are plain
	// labels, as claude-code always was.
	if !given && !always && (hasCmd || (kind != model.KindCodex && kind != model.KindBYOK)) {
		return nil
	}
	m := &model.ManagedSpec{Provider: f.provider, Model: f.model, BaseURL: f.baseURL, Task: f.task, Access: f.access, ExtraArgs: f.args}
	if f.every != "" || f.at != "" || f.days != "" || f.session != "" {
		d, err := model.ParseDays(f.days)
		m.Schedule = &model.Schedule{Every: f.every, At: f.at, Days: d, Session: f.session}
		f.err = err
	}
	if refs, err := app.ParseCommandRefs(f.allow); err != nil {
		f.err = err
	} else {
		m.Commands = refs
	}
	return m
}

// describeManaged is the one-line summary used by `agent show`.
func describeManaged(m *model.ManagedSpec) string {
	parts := []string{"access " + m.Access}
	if m.Provider != "" {
		parts = append(parts, "provider "+m.Provider)
	}
	if m.Model != "" {
		parts = append(parts, "model "+m.Model)
	}
	if m.BaseURL != "" {
		parts = append(parts, "base URL "+m.BaseURL)
	}
	if m.Schedule != nil {
		parts = append(parts, "schedule "+m.Schedule.Describe()+", session "+m.Schedule.Session)
	}
	if len(m.Commands) > 0 {
		var ids []string
		for _, c := range m.Commands {
			ids = append(ids, c.String())
		}
		parts = append(parts, "commands "+strings.Join(ids, ", "))
	}
	if len(m.ExtraArgs) > 0 {
		parts = append(parts, fmt.Sprintf("args %q", strings.Join(m.ExtraArgs, " ")))
	}
	s := strings.Join(parts, ", ")
	if m.Task != "" {
		t := m.Task
		if r := []rune(t); len(r) > 80 {
			t = string(r[:80]) + "..."
		}
		s += fmt.Sprintf("\nTask       %q", t)
	}
	return s
}

// ---------- agent-run (the supervisor) ----------

func agentRunCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "agent-run AGENT_ID",
		Short:  "Supervise a managed agent (started by `agentctl agent start`)",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := os.Getenv("AGENTCTL_AGENT_DIR")
			url := os.Getenv("AGENTCTL_CONTROL_URL")
			if dir == "" || url == "" || agentTokenOrEmpty() == "" {
				return errors.New("agent-run only works when started by `agentctl agent start` (local runtime, with a control socket)")
			}
			if filepath.Base(dir) != args[0] {
				return fmt.Errorf("agent folder %s does not belong to %s", dir, args[0])
			}
			l, err := agentrun.ReadLaunch(dir)
			if err != nil {
				return err
			}
			wd, _ := os.Getwd()
			apiKey := os.Getenv("AGENTCTL_LLM_API_KEY")
			_ = os.Unsetenv("AGENTCTL_LLM_API_KEY")
			env := agentrun.ChildEnv(os.Environ())
			if kf := os.Getenv(agentrun.KeyFileEnv); kf != "" {
				// In a container the key is a file in a private mount, read once and deleted.
				if err := agentrun.HardenProcess(); err != nil {
					log.Printf("warning: could not make the supervisor non-dumpable: %v", err)
				}
				if apiKey, err = agentrun.ReadKeyFile(kf); err != nil {
					return err
				}
				if l.Kind != model.KindBYOK {
					env = append(env, agentrun.KeyEnv(l.Kind, apiKey, os.Getenv(agentrun.KeyKindEnv))...)
					apiKey = ""
				}
			}
			lg := log.New(cmd.ErrOrStderr(), "", log.LstdFlags)
			rulesHash := os.Getenv(agentrun.RulesHashEnv)
			_ = os.Unsetenv(agentrun.RulesHashEnv)
			rules, err := agentrun.ReadRules(dir, rulesHash)
			if err != nil {
				return fmt.Errorf("the command rules cannot be used (refusing to start without them): %w", err)
			}
			exe, _ := os.Executable()
			if rules != nil && exe == "" {
				return errors.New("cannot find the agentctl binary to serve the run_command tool")
			}
			drv, err := agentrun.New(agentrun.Config{Kind: l.Kind, Spec: l.Spec, Name: l.Name, APIKey: apiKey, Dir: dir, Workdir: wd, Env: env, Log: lg.Printf, Rules: rules, RulesHash: rulesHash, Exe: exe})
			if err != nil {
				return err
			}
			hb, _ := time.ParseDuration(os.Getenv("AGENTCTL_HEARTBEAT_INTERVAL"))
			sup := agentrun.NewSupervisor(agentrun.Options{
				URL: url, Token: agentTokenOrEmpty, Dir: dir, Driver: drv, Task: l.Spec.Task, Log: lg, Heartbeat: hb,
				Schedule: l.Spec.Schedule,
				// Removed from transcripts: the provider key, the control token and the
				// credential values in the agent's environment.
				Secrets: func() []string {
					return append(transcript.EnvSecrets(env), apiKey, agentTokenOrEmpty())
				},
			})
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			lg.Printf("managed agent %s (%s, access %s) started in %s", l.Name, l.Kind, l.Spec.Access, wd)
			err = sup.Run(ctx)
			lg.Printf("managed agent %s stopped", l.Name)
			// Said for the host's restarter: a shutdown or a kill is not "on purpose".
			switch {
			case ctx.Err() != nil:
				_ = agentrun.WriteExit(dir, agentrun.ExitSignal)
			case err != nil:
				_ = agentrun.WriteExit(dir, agentrun.ExitError)
			default:
				_ = agentrun.WriteExit(dir, agentrun.ExitDone)
			}
			return err
		},
	}
}

// agentCredsCmd is the renewal process `agent start` leaves running on the
// host for an agent with roles: it re-issues the agent's credential files
// before they expire and ends when the agent stops (internal/app/renewal.go).
func agentCredsCmd() *cobra.Command {
	var run string
	var wait time.Duration
	c := &cobra.Command{
		Use:    "agent-creds AGENT_ID --run NUMBER",
		Short:  "Keep a running agent's cloud credentials fresh (started by `agentctl agent start`)",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if run == "" {
				return errors.New("agent-creds only works when started by `agentctl agent start`")
			}
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			// A watchdog on the real clock: when the agent is stopped or started
			// again, end the loop, and if it is stuck in a slow cloud call, exit
			// anyway after a grace period (no orphan outlives its agent).
			done := make(chan struct{})
			defer close(done)
			go func() {
				t := time.NewTicker(2 * time.Second)
				defer t.Stop()
				for {
					select {
					case <-done:
						return
					case <-t.C:
						if !a.RenewalRunIs(args[0], run) {
							cancel()
							// A restart in flight (it may build the sandbox) is waited
							// for, up to 20 minutes; anything else gets 20 seconds.
							limit := time.Now().Add(20 * time.Second)
							for {
								select {
								case <-done:
									return
								case <-time.After(time.Second):
								}
								if time.Now().After(limit) && (!a.KeepBusy() || time.Now().After(limit.Add(20*time.Minute))) {
									os.Exit(0)
								}
							}
						}
					}
				}
			}()
			return a.RunRenewal(ctx, app.RenewOpts{AgentID: args[0], Run: run, WaitLock: wait})
		},
	}
	c.Flags().StringVar(&run, "run", "", "the run number `agent start` gave this process")
	c.Flags().DurationVar(&wait, "wait-lock", 0, "wait this long for an older renewal process of the agent to end")
	return c
}

// agentToolsCmd is the MCP server claude and codex start for the run_command
// tool (see internal/agentcmd). It reads commands.json from the agent folder
// and serves JSON-RPC on stdin and stdout.
func agentToolsCmd() *cobra.Command {
	var dir, hash string
	c := &cobra.Command{
		Use:    "agent-tools",
		Short:  "Serve a managed agent's run_command tool over MCP (started by claude or codex)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if dir == "" {
				return errors.New("agent-tools needs --agent-dir")
			}
			// read once, checked against the hash the supervisor was started
			// with (given on this process's command line), kept in memory
			rules, err := agentrun.ReadRules(dir, hash)
			if err != nil {
				return err
			}
			if rules == nil {
				return errors.New("this agent has no command rules (commands.json): nothing to serve")
			}
			lg := log.New(cmd.ErrOrStderr(), "agent-tools: ", log.LstdFlags)
			srv := &agentcmd.Server{Runner: &agentcmd.Runner{Rules: rules}, Log: lg.Printf}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return srv.Serve(ctx, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
	c.Flags().StringVar(&dir, "agent-dir", "", "the agent's folder")
	c.Flags().StringVar(&hash, "rules-sha256", "", "SHA-256 of commands.json, given by the supervisor")
	return c
}

// ---------- provider keys ----------

func providerCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "provider",
		Short: "LLM provider API keys for managed agents (anthropic, openai, openrouter)",
		Long: `Keys are kept in the workspace's encrypted state (state.age), like other
secrets, so everyone who can decrypt the workspace can read them. A key goes
only into the environment of the managed agent that needs it: never into a
file, a log or a command line.`,
	}
	var keyStdin bool
	var fromEnv string
	set := &cobra.Command{
		Use:   "set NAME",
		Short: "Store a provider's API key (read from stdin or a hidden prompt)",
		Example: `  agentctl provider set openai            # hidden prompt
  printf %s "$KEY" | agentctl provider set anthropic
  agentctl provider set openrouter --from-env OPENROUTER_API_KEY`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if !model.ValidProvider(name) {
				return fmt.Errorf("unknown provider %q (use %s)", name, strings.Join(model.Providers, ", "))
			}
			key, err := readKey(cmd, keyStdin, fromEnv, "API key (hidden): ")
			if err != nil {
				return err
			}
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if _, err := a.SetProviderKey(name, key); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Stored the %s key.\n", name)
			return nil
		},
	}
	set.Flags().BoolVar(&keyStdin, "key-stdin", false, "read the key from stdin (the default when stdin is not a terminal)")
	set.Flags().StringVar(&fromEnv, "from-env", "", "read the key from this environment variable")
	c.AddCommand(set, &cobra.Command{
		Use:   "list",
		Short: "Show which provider keys are set and when (never any part of the key)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			rows, err := a.ProviderKeys()
			if err != nil {
				return err
			}
			var cells [][]string
			for _, r := range rows {
				cell := "not set"
				if r.Set {
					cell = "set"
					if r.SetAt != nil {
						cell += " " + r.SetAt.Local().Format("2006-01-02 15:04")
					}
				}
				cells = append(cells, []string{r.Name, cell})
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), rows)
			}
			table(cmd.OutOrStdout(), "PROVIDER\tKEY", cells)
			return nil
		},
	}, &cobra.Command{
		Use:   "remove NAME",
		Short: "Delete a provider's API key",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !model.ValidProvider(args[0]) {
				return fmt.Errorf("unknown provider %q (use %s)", args[0], strings.Join(model.Providers, ", "))
			}
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if err := a.RemoveProviderKey(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed the %s key.\n", args[0])
			return nil
		},
	})
	return c
}

func readKey(cmd *cobra.Command, keyStdin bool, fromEnv, prompt string) (string, error) {
	var raw string
	switch {
	case fromEnv != "":
		if keyStdin {
			return "", errors.New("use --from-env or --key-stdin, not both")
		}
		raw = os.Getenv(fromEnv)
		if raw == "" {
			return "", fmt.Errorf("environment variable %s is empty or not set", fromEnv)
		}
	default:
		in := cmd.InOrStdin()
		if f, ok := in.(*os.File); ok && !keyStdin && term.IsTerminal(int(f.Fd())) {
			fmt.Fprint(cmd.ErrOrStderr(), prompt)
			b, err := term.ReadPassword(int(f.Fd()))
			fmt.Fprintln(cmd.ErrOrStderr())
			if err != nil {
				return "", err
			}
			raw = string(b)
		} else {
			b, err := io.ReadAll(io.LimitReader(in, 64<<10))
			if err != nil {
				return "", err
			}
			raw = string(b)
		}
	}
	return app.ValidateKey(raw)
}

// warnArgs says on stderr when --arg values can undo the access level.
func warnArgs(w io.Writer, args []string) {
	for _, a := range args {
		l := strings.ToLower(a)
		for _, p := range []string{"--dangerously", "--permission-mode", "--sandbox", "--ask-for-approval", "--full-auto", "--yolo", "--allowedtools", "--allowed-tools", "--tools", "--settings", "--setting-sources", "--add-dir", "--restricted", "--config", "-c=", "-a", "-s"} {
			if l == p || strings.HasPrefix(l, p+"=") {
				fmt.Fprintf(w, "warning: --arg %s can override the access level chosen with --access\n", a)
				break
			}
		}
	}
}

// ---------- launch ----------

func launchCmd() *cobra.Command {
	var kind, workdir, rt, image, binary, cuser string
	var noStart bool
	var roles, presets, presetParams []string
	var mf managedFlags
	c := &cobra.Command{
		Use:   "launch NAME --kind claude-code|codex|byok",
		Short: "Create, give permissions to and start a managed agent in one step",
		Long: `Creates an agent that agentctl itself runs and supervises (a Claude Code or
Codex session, or a BYOK agent), binds each --role (with the same plan and
confirmation as 'agentctl bind'; --yes skips it) and starts it. Talk to it with
'agentctl chat NAME'; that needs 'agentctl serve' running. See docs/managed-agents.md.`,
		Example: `  agentctl launch reviewer --kind claude-code --role s3-reader --access read --workdir ~/code/app
  agentctl launch coder --kind codex --task "fix the failing tests" --yes
  agentctl launch helper --kind byok --provider openai --model gpt-4.1
  agentctl launch helper --kind byok --provider openai --model gpt-4.1 --runtime docker   # in a container (needs control.listen)
  agentctl launch coder --kind codex --runtime docker --image my-codex:latest
  agentctl launch coder --kind codex --runtime docker --preset aws-read-all   # AWS read-only in a container`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if !model.IsManagedKind(kind) {
				return fmt.Errorf("--kind must be %s, %s or %s", model.KindClaudeCode, model.KindCodex, model.KindBYOK)
			}
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			a.AgentctlBinary, a.ContainerUser = binary, cuser
			if rt != "local" && rt != "docker" {
				return fmt.Errorf("--runtime must be local or docker")
			}
			if workdir != "" {
				if workdir, err = filepath.Abs(workdir); err != nil {
					return err
				}
				if fi, err := os.Stat(workdir); err != nil || !fi.IsDir() {
					return fmt.Errorf("--workdir %s is not a folder", workdir)
				}
			}
			spec := mf.spec(cmd, kind, true, false)
			if mf.err != nil {
				return mf.err
			}
			warnCommands(cmd.ErrOrStderr(), spec)
			pp := map[string]string{}
			for _, kv := range presetParams {
				k, v, ok := strings.Cut(kv, "=")
				if !ok || k == "" {
					return fmt.Errorf("--preset-param %q: want key=value", kv)
				}
				pp[k] = v
			}
			w, ew := cmd.OutOrStdout(), cmd.ErrOrStderr()
			warnArgs(ew, spec.ExtraArgs)
			warnSchedule(ew, spec.Schedule)
			started, err := a.Launch(app.LaunchOpts{
				Name: name, Kind: kind, Runtime: rt, Image: image, Workdir: workdir, Roles: roles, Presets: presets, PresetParams: pp, Spec: *spec, NoStart: noStart,
				Progress: func(s string) { fmt.Fprintln(ew, s) },
				ConfirmBind: func(role string, plan []module.Change) (bool, error) {
					if !g.json {
						printChanges(ew, fmt.Sprintf("Plan: bind %s to %s", name, role), plan)
					}
					if !hasRealChanges(plan) {
						return true, nil
					}
					return confirm(cmd, "Apply these changes?")
				},
			})
			if errors.Is(err, app.ErrLaunchImage) {
				return errors.New("--image only applies with --runtime docker")
			}
			if err != nil {
				return err
			}
			if g.json {
				return printJSON(w, started)
			}
			if noStart {
				fmt.Fprintf(w, "Created %s and left it stopped. Start it with `agentctl agent start %s`.\n", name, name)
				return nil
			}
			what := "pid"
			if rt == "docker" {
				what = "container"
			}
			fmt.Fprintf(w, "Launched %s (%s %s).\nNext: run `agentctl serve` if it is not running, then `agentctl chat %s`.\n",
				name, what, strings.SplitN(started.Runtime.Handle, ":", 2)[0], name)
			return nil
		},
	}
	c.Flags().StringVar(&kind, "kind", "", "claude-code, codex or byok (required)")
	_ = c.MarkFlagRequired("kind")
	c.Flags().BoolVar(&noStart, "no-start", false, "create the agent and bind its roles but do not start it")
	c.Flags().StringArrayVar(&roles, "role", nil, "role to bind (repeatable)")
	c.Flags().StringArrayVar(&presets, "preset", nil, "permission preset to create (or reuse) and bind, e.g. aws-read-all (repeatable; list with `agentctl role presets`)")
	c.Flags().StringArrayVar(&presetParams, "preset-param", nil, "parameter for a preset, key=value: repositories=api,web (github) or namespace=default (kubernetes)")
	c.Flags().StringVar(&workdir, "workdir", "", "folder the agent works in (default: a private folder in the agent's state)")
	c.Flags().StringVar(&rt, "runtime", "local", "local, or docker (the agent runs in a container; needs control.listen, see docs/managed-agents.md)")
	c.Flags().StringVar(&image, "image", "", "container image for --runtime docker (byok: default is runtime.docker_image; claude-code and codex: agentctl builds a small image the first time, see `agentctl image build`)")
	c.Flags().StringVar(&binary, "agentctl-binary", "", "Linux agentctl binary to run in the container (default: this binary on Linux, else the matching release; config runtime.agentctl_binary)")
	c.Flags().StringVar(&cuser, "container-user", "", "UID[:GID] the container runs as (docker; default: you, or a non-root user if you are root)")
	mf.bind(c)
	return c
}

func bindNext(agent string, roles []string) string {
	var b []string
	for _, r := range roles {
		b = append(b, "`agentctl bind "+agent+" "+r+"`")
	}
	return strings.Join(b, ", ") + ", then `agentctl agent start " + agent + "`"
}
