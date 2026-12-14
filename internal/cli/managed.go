package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// managedFlags are the flags that describe a managed agent, shared by
// `agent create` and `launch`.
type managedFlags struct {
	provider, model, task, access, baseURL string
	args                                   []string
}

func (f *managedFlags) bind(c *cobra.Command) {
	c.Flags().StringVar(&f.provider, "provider", "", "LLM provider for byok agents: "+strings.Join(model.Providers, ", "))
	c.Flags().StringVar(&f.model, "model", "", "model name (optional for claude-code, codex and byok anthropic; required for byok openai and openrouter)")
	c.Flags().StringVar(&f.baseURL, "base-url", "", "API address for byok agents (compatible endpoints; https, or http to localhost)")
	c.Flags().StringVar(&f.task, "task", "", "first instruction, run once when the agent first starts")
	c.Flags().StringVar(&f.access, "access", "", "the agent's own tool access: read, edit (default) or full")
	c.Flags().StringArrayVar(&f.args, "arg", nil, "extra argument for the claude/codex command line (repeatable)")
}

// spec returns the managed spec, or nil when the agent is not a managed one:
// a managed flag was given, or the kind is codex or byok and there is no command.
// A plain --kind claude-code stays an ordinary agent with its own command.
func (f *managedFlags) spec(cmd *cobra.Command, kind string, always, hasCmd bool) *model.ManagedSpec {
	given := false
	for _, n := range []string{"provider", "model", "task", "access", "arg", "base-url"} {
		given = given || cmd.Flags().Changed(n)
	}
	// Without a managed flag, codex and byok given a command are plain
	// labels, as claude-code always was.
	if !given && !always && (hasCmd || (kind != model.KindCodex && kind != model.KindBYOK)) {
		return nil
	}
	return &model.ManagedSpec{Provider: f.provider, Model: f.model, BaseURL: f.baseURL, Task: f.task, Access: f.access, ExtraArgs: f.args}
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
					env = append(env, agentrun.KeyEnv(l.Kind, apiKey)...)
					apiKey = ""
				}
			}
			lg := log.New(cmd.ErrOrStderr(), "", log.LstdFlags)
			drv, err := agentrun.New(agentrun.Config{Kind: l.Kind, Spec: l.Spec, Name: l.Name, APIKey: apiKey, Dir: dir, Workdir: wd, Env: env, Log: lg.Printf})
			if err != nil {
				return err
			}
			hb, _ := time.ParseDuration(os.Getenv("AGENTCTL_HEARTBEAT_INTERVAL"))
			sup := agentrun.NewSupervisor(agentrun.Options{
				URL: url, Token: agentTokenOrEmpty, Dir: dir, Driver: drv, Task: l.Spec.Task, Log: lg, Heartbeat: hb,
			})
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			lg.Printf("managed agent %s (%s, access %s) started in %s", l.Name, l.Kind, l.Spec.Access, wd)
			err = sup.Run(ctx)
			lg.Printf("managed agent %s stopped", l.Name)
			return err
		},
	}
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
			key, err := readKey(cmd, keyStdin, fromEnv)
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

func readKey(cmd *cobra.Command, keyStdin bool, fromEnv string) (string, error) {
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
			fmt.Fprint(cmd.ErrOrStderr(), "API key (hidden): ")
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
	var roles []string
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
  agentctl launch coder --kind codex --runtime docker --image my-codex:latest`,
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
			w, ew := cmd.OutOrStdout(), cmd.ErrOrStderr()
			warnArgs(ew, spec.ExtraArgs)
			started, err := a.Launch(app.LaunchOpts{
				Name: name, Kind: kind, Runtime: rt, Image: image, Workdir: workdir, Roles: roles, Spec: *spec,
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
	c.Flags().StringArrayVar(&roles, "role", nil, "role to bind (repeatable)")
	c.Flags().StringVar(&workdir, "workdir", "", "folder the agent works in (default: a private folder in the agent's state)")
	c.Flags().StringVar(&rt, "runtime", "local", "local, or docker (the agent runs in a container; needs control.listen, see docs/managed-agents.md)")
	c.Flags().StringVar(&image, "image", "", "container image for --runtime docker (byok: default is runtime.docker_image; claude-code and codex need one with the CLI, see examples/docker)")
	c.Flags().StringVar(&binary, "agentctl-binary", "", "Linux agentctl binary to run in the container (default: this binary on Linux, else the matching release; config runtime.agentctl_binary)")
	c.Flags().StringVar(&cuser, "container-user", "", "UID[:GID] the container runs as (docker; default: you, or a non-root user if you are root)")
	mf.bind(c)
	return c
}

// ---------- doctor ----------

func checkManagedTools(a *app.App, st *model.State) []checkResult {
	var out []checkResult
	n, nDocker := 0, 0
	for _, ag := range st.Agents {
		if ag.Managed != nil {
			n++
			if ag.Runtime.Type == "docker" {
				nDocker++
			}
		}
	}
	if nDocker > 0 {
		a.Version = Version
		r := checkResult{Check: "managed docker", Status: docOK}
		src := a.BinaryInfo()
		switch {
		case control.ListenPort(a.WS.LiveControl().Listen) == 0:
			r.Status, r.Message, r.Hint = docFail, fmt.Sprintf("%d managed agent(s) use docker but control.listen is not set", nDocker), "agentctl config set control.listen :7443"
		case src == "":
			r.Status, r.Message, r.Hint = docFail, "this is a development build on a non-Linux host: no Linux agentctl for the containers", "pass --agentctl-binary PATH or set runtime.agentctl_binary"
		default:
			r.Message = fmt.Sprintf("%d managed agent(s); agentctl in the container: %s", nDocker, src)
		}
		out = append(out, r)
	}
	if stale := a.StaleSecrets(st); len(stale) > 0 {
		out = append(out, checkResult{Check: "managed secrets", Status: docWarn, Message: fmt.Sprintf("leftover provider-key folder(s) for %s (a crash or reboot skipped the cleanup)", strings.Join(stale, ", ")), Hint: "run `agentctl agent stop NAME` or `agentctl agent start NAME`; either removes it"})
	}
	for _, bin := range []string{"claude", "codex"} {
		if p, err := exec.LookPath(bin); err == nil {
			out = append(out, checkResult{Check: "managed " + bin, Status: docOK, Message: p})
		} else {
			out = append(out, checkResult{Check: "managed " + bin, Status: docInfo, Message: bin + " is not on PATH (needed for " + bin + " managed agents)"})
		}
	}
	var set, unset []string
	for _, p := range model.Providers {
		if _, ok := st.Secrets[model.ProviderSecret(p)]; ok {
			set = append(set, p)
		} else {
			unset = append(unset, p)
		}
	}
	msg := fmt.Sprintf("keys set: %s; not set: %s (%d managed agent(s))", orNone(set), orNone(unset), n)
	return append(out, checkResult{Check: "provider keys", Status: docInfo, Message: msg})
}

func orNone(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}
