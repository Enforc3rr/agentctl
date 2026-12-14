package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/runtime"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// ---------- workspace and team ----------

func initCmd() *cobra.Command {
	var name, member string
	c := &cobra.Command{
		Use:   "init [DIR]",
		Short: "Create a workspace (agentctl.yaml + encrypted state.age)",
		Long: `Creates a workspace in DIR (default: the current folder). The workspace is
meant to live in a git repo your team shares: agentctl.yaml holds config and
team public keys, state.age holds agents, roles, bindings, secrets and the
audit log, encrypted with age to every team member.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := "."
			if len(args) == 1 {
				dir = args[0]
			}
			_, created, err := workspace.EnsureIdentity()
			if err != nil {
				return err
			}
			ws, err := workspace.Init(dir, name, member)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if created {
				p, _ := workspace.IdentityPath()
				fmt.Fprintf(w, "Created your identity at %s (keep it secret, back it up).\n", p)
			}
			if ws.GitignoreErr != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not add %s/ to .gitignore (%v): add it by hand so credentials are never committed.\n", workspace.LocalDir, ws.GitignoreErr)
			}
			fmt.Fprintf(w, "Created workspace %q in %s.\nYour public key: %s\n\nNext:\n  agentctl agent create <name>\n  agentctl config set modules.aws.region us-east-1\n", ws.Config.Name, ws.Dir, ws.PublicKey())
			return nil
		},
	}
	c.Flags().StringVar(&name, "name", "", "workspace name (default: folder name)")
	c.Flags().StringVar(&member, "member", "", "your name in the team list (default: $USER)")
	return c
}

func keygenCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "keygen",
		Short: "Create your identity if missing and print your public key",
		Long:  "Prints your age public key. Send it to a teammate so they can run `agentctl team add <you> <key>`.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			id, created, err := workspace.EnsureIdentity()
			if err != nil {
				return err
			}
			if created {
				p, _ := workspace.IdentityPath()
				fmt.Fprintf(cmd.ErrOrStderr(), "Created identity at %s\n", p)
			}
			fmt.Fprintln(cmd.OutOrStdout(), id.Recipient().String())
			return nil
		},
	}
}

func whoamiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Show your name, key and workspace",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), map[string]string{"name": a.Actor(), "key": a.WS.PublicKey(), "workspace": a.WS.Dir})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "name       %s\nkey        %s\nworkspace  %s (%s)\n", a.Actor(), a.WS.PublicKey(), a.WS.Config.Name, a.WS.Dir)
			return nil
		},
	}
}

func teamCmd() *cobra.Command {
	c := &cobra.Command{Use: "team", Short: "Manage who can decrypt the workspace state"}
	c.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List team members",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), a.WS.Config.Recipients)
			}
			var rows [][]string
			for _, r := range a.WS.Config.Recipients {
				me := ""
				if r.Key == a.WS.PublicKey() {
					me = "(you)"
				}
				rows = append(rows, []string{r.Name, r.Key, me})
			}
			table(cmd.OutOrStdout(), "NAME\tKEY\t", rows)
			return nil
		},
	}, &cobra.Command{
		Use:   "add NAME PUBLIC_KEY",
		Short: "Add a member and re-encrypt the state to them",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := age.ParseX25519Recipient(args[1]); err != nil {
				return fmt.Errorf("not an age public key: %w", err)
			}
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			err = a.WS.UpdateConfigState(func(cfg *workspace.Config, st *model.State) error {
				for _, r := range cfg.Recipients {
					if r.Name == args[0] || r.Key == args[1] {
						return fmt.Errorf("%s is already a member", r.Name)
					}
				}
				cfg.Recipients = append(cfg.Recipients, workspace.Recipient{Name: args[0], Key: args[1]})
				st.Log(a.Actor(), "team.add", args[0], args[1])
				return nil
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Added %s. Commit agentctl.yaml and state.age so they can pull it.\n", args[0])
			return nil
		},
	}, &cobra.Command{
		Use:   "remove NAME",
		Short: "Remove a member and re-encrypt without them",
		Long: `Re-encrypts the state without this member. They can still read old copies
from git history, so rotate any secrets they could see (agentctl secret set).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			var secrets string
			err = a.WS.UpdateConfigState(func(cfg *workspace.Config, st *model.State) error {
				var keep []workspace.Recipient
				found := false
				for _, r := range cfg.Recipients {
					if r.Name == args[0] {
						found = true
						if r.Key == a.WS.PublicKey() && len(cfg.Recipients) > 1 {
							fmt.Fprintln(cmd.ErrOrStderr(), "note: you are removing yourself; you will lose access after this.")
						}
						continue
					}
					keep = append(keep, r)
				}
				if !found {
					return fmt.Errorf("no member %q", args[0])
				}
				if len(keep) == 0 {
					return fmt.Errorf("cannot remove the last member")
				}
				cfg.Recipients = keep
				st.Log(a.Actor(), "team.remove", args[0], "")
				secrets = strings.Join(st.SecretNames(), ", ")
				return nil
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed %s. Rotate secrets they could read: %s\n", args[0], secrets)
			return nil
		},
	})
	return c
}

// ---------- permissions, catalogue ----------

func permsCmd() *cobra.Command {
	var mod string
	return withModuleFlag(&cobra.Command{
		Use:   "perms AGENT",
		Short: "Show what an agent can do, per module (AWS, GCP, GitHub, ...)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			perms, err := a.Effective(args[0], mod)
			if err != nil {
				return err
			}
			if g.json {
				if perms == nil {
					perms = []app.ModulePerms{}
				}
				return printJSON(cmd.OutOrStdout(), perms)
			}
			if len(perms) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No roles bound.")
				return nil
			}
			w := cmd.OutOrStdout()
			cur := ""
			for _, p := range perms {
				if p.Module != cur {
					cur = p.Module
					fmt.Fprintf(w, "[%s]\n", strings.ToUpper(cur))
				}
				fmt.Fprintf(w, "  role %s%s\n", p.Role, expirySuffix(p.Expiry))
				if p.Error != "" {
					fmt.Fprintf(w, "    ! %s\n", p.Error)
				}
				for _, it := range p.Items {
					fmt.Fprintf(w, "    - %s\n", it)
				}
			}
			return nil
		},
	}, &mod)
}

func whoCmd() *cobra.Command {
	var mod string
	return withModuleFlag(&cobra.Command{
		Use:   "who PERMISSION",
		Short: "Show which roles grant a permission, and which agents hold those roles",
		Long: `Reverse of perms: find the roles that grant PERMISSION and the agents bound to them.
Reads the saved roles; it does not call cloud APIs (plugin modules run their executable to list a role's permissions). Matching ignores case; "*" matches any run
of characters on either side, so a role granting s3:* matches s3:GetObject and the
query s3:Get* matches a role granting s3:GetObject. There is no substring match.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			holders, err := a.WhoHas(args[0], mod)
			if err != nil {
				return err
			}
			if g.json {
				if holders == nil {
					holders = []app.PermHolder{}
				}
				return printJSON(cmd.OutOrStdout(), holders)
			}
			w := cmd.OutOrStdout()
			var skipped []string
			found := false
			for _, h := range holders {
				if h.Error != "" {
					skipped = append(skipped, fmt.Sprintf("%s (%s)", h.Role, h.Error))
					continue
				}
				if !found {
					fmt.Fprintln(w, args[0])
					found = true
				}
				fmt.Fprintf(w, "  [%s] role %s (grants %s)\n", strings.ToUpper(h.Module), h.Role, strings.Join(h.Matched, ", "))
				if len(h.Agents) == 0 {
					fmt.Fprintln(w, "    - no agents bound")
				}
				for _, ag := range h.Agents {
					note := ag.Expiry
					if ag.Incomplete {
						note = strings.TrimLeft(note+"; incomplete: run `agentctl bind "+ag.Name+" "+h.Role+"` again", "; ")
					}
					fmt.Fprintf(w, "    - agent %s%s\n", ag.Name, expirySuffix(note))
				}
			}
			if !found {
				if len(skipped) > 0 {
					fmt.Fprintf(w, "No role grants %s (%d role(s) skipped, see below).\n", args[0], len(skipped))
				} else {
					fmt.Fprintf(w, "No role grants %s.\n", args[0])
				}
			}
			if len(skipped) > 0 {
				fmt.Fprintf(w, "Skipped %d role(s) that could not be checked:\n", len(skipped))
				for _, s := range skipped {
					fmt.Fprintf(w, "  - %s\n", s)
				}
			}
			return nil
		},
	}, &mod)
}

func catalogCmd() *cobra.Command {
	var limit int
	var kind string
	c := &cobra.Command{
		Use:   "catalog MODULE [QUERY...]",
		Short: "Search every permission a module can grant",
		Example: `  agentctl catalog aws s3 get
  agentctl catalog gcp bigquery
  agentctl catalog github contents
  agentctl catalog kubernetes pods`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			perms, err := a.Catalog(args[0], strings.Join(args[1:], " "))
			if err != nil {
				return err
			}
			if kind != "" {
				var f = perms[:0]
				for _, p := range perms {
					if p.Kind == kind {
						f = append(f, p)
					}
				}
				perms = f
			}
			total := len(perms)
			if limit > 0 && len(perms) > limit {
				perms = perms[:limit]
			}
			if g.json {
				if perms == nil {
					perms = []module.Permission{}
				}
				return printJSON(cmd.OutOrStdout(), perms)
			}
			var rows [][]string
			for _, p := range perms {
				d := p.Title
				if d == "" {
					d = p.Description
				}
				d = truncRunes(d, 80)
				rows = append(rows, []string{p.ID, p.Kind, d})
			}
			table(cmd.OutOrStdout(), "PERMISSION\tKIND\tDESCRIPTION", rows)
			if total > len(perms) {
				fmt.Fprintf(cmd.ErrOrStderr(), "... %d of %d shown; narrow the query or use --limit 0\n", len(perms), total)
			}
			return nil
		},
	}
	c.Flags().IntVar(&limit, "limit", 50, "max rows (0 = all)")
	c.Flags().StringVar(&kind, "kind", "", "only this kind (action, policy, role, scope, verb...)")
	return c
}

// ---------- credentials ----------

func credsCmd() *cobra.Command {
	var mod, format string
	var write bool
	c := &cobra.Command{
		Use:   "creds AGENT",
		Short: "Issue short-lived credentials for an agent",
		Long: `Mints fresh credentials for every role the agent holds (AWS STS, GCP
access tokens, GitHub App tokens, Kubernetes service-account tokens).
--format env prints export lines: eval "$(agentctl creds my-agent)"`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			ag, is, err := a.IssueCredentials(args[0], mod)
			if err != nil {
				return err
			}
			for _, e := range is.Errors {
				fmt.Fprintln(cmd.ErrOrStderr(), "error:", e)
			}
			for _, w := range is.Warnings {
				fmt.Fprintln(cmd.ErrOrStderr(), "warning:", w)
			}
			if len(is.Errors) > 0 {
				is.Partial = true // keep files of roles that failed this time
			}
			dir, err := a.WriteCredentials(ag, is)
			if err != nil {
				return err
			}
			// Printed values use the host path, also for docker agents.
			env := runtime.ExpandEnv(is.Env, dir)
			if g.json {
				format = "json"
			}
			failed := func() error {
				if len(is.Errors) > 0 {
					return fmt.Errorf("%d binding(s) failed", len(is.Errors))
				}
				return nil
			}
			if write {
				if len(is.Errors) > 0 {
					fmt.Fprintf(cmd.OutOrStdout(), "Wrote credentials for %d of %d binding(s) to %s; failed: %s\n", is.Attempted-is.Failed, is.Attempted, dir, strings.Join(is.Errors, "; "))
				} else {
					fmt.Fprintf(cmd.OutOrStdout(), "Wrote credentials to %s\n", dir)
				}
				return failed()
			}
			switch format {
			case "json":
				if err := printJSON(cmd.OutOrStdout(), map[string]any{"env": env, "files": keys(is.Files), "dir": dir, "expires": is.Expires}); err != nil {
					return err
				}
				return failed()
			case "dotenv":
				for _, k := range sortedKeys(env) {
					fmt.Fprintln(cmd.OutOrStdout(), runtime.DotenvLine(k, env[k]))
				}
			default:
				for _, k := range sortedKeys(env) {
					fmt.Fprintf(cmd.OutOrStdout(), "export %s=%s\n", k, shellQuote(env[k]))
				}
			}
			if is.Expires != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "# expires %s\n", is.Expires.Format(time.RFC3339))
			}
			return failed()
		},
	}
	c.Flags().StringVarP(&mod, "module", "m", "", "only this module")
	c.Flags().StringVar(&format, "format", "env", "env | dotenv | json")
	c.Flags().BoolVar(&write, "write", false, "only write the credential files to the agent's folder (files of bindings that succeeded are written, a failed role's previous files are kept, exit is non-zero if any binding failed)")
	return c
}

func keys(m map[string]string) []string { return sortedKeys(m) }

func sortedKeys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func runCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "run AGENT -- COMMAND [ARGS...]",
		Short: "Run a command locally with the agent's credentials",
		Example: `  agentctl run reviewer -- aws sts get-caller-identity
  agentctl run reviewer -- claude -p "review the open PRs"`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			ag, is, err := a.IssueCredentials(args[0], "")
			if err != nil {
				return err
			}
			if len(is.Errors) > 0 {
				return fmt.Errorf("could not issue credentials: %s", strings.Join(is.Errors, "; "))
			}
			dir, err := a.WriteCredentials(ag, is)
			if err != nil {
				return err
			}
			c := exec.Command(args[1], args[2:]...)
			c.Env = append(runtime.AgentBaseEnv(os.Environ()), runtime.EnvList(ag.Runtime.Env)...)
			c.Env = append(c.Env, runtime.EnvList(runtime.ExpandEnv(is.Env, dir))...)
			c.Stdin, c.Stdout, c.Stderr = os.Stdin, cmd.OutOrStdout(), cmd.ErrOrStderr()
			if ag.Runtime.Workdir != "" {
				c.Dir = ag.Runtime.Workdir
			}
			signal.Ignore(os.Interrupt)
			defer signal.Reset(os.Interrupt)
			err = c.Run()
			if ee, ok := err.(*exec.ExitError); ok {
				os.Exit(ee.ExitCode())
			}
			return err
		},
	}
}

func refreshCmd() *cobra.Command {
	var every time.Duration
	var noRotate bool
	c := &cobra.Command{
		Use:   "refresh",
		Short: "Re-issue credential files for all running agents",
		Long: `Short-lived credentials expire (AWS STS defaults to 1 hour). This rewrites the
credential files of every running agent. SDKs that read credential files
(AWS shared credentials, kubeconfig, ...) pick the new ones up. Use --every
to keep doing it, e.g. agentctl refresh --every 15m.

It also rotates the control token of every running local agent (see
'agentctl agent rotate-token'); the old token works for clock_in.token_grace
(default 10m). Agents must read the token file (AGENTCTL_AGENT_TOKEN_FILE, or
control-token in AGENTCTL_CREDENTIALS_DIR) on every request: a custom agent
that only reads AGENTCTL_AGENT_TOKEN stops working after the grace period.
Pass --no-rotate to leave the tokens alone.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			for {
				res, rotated, err := a.RefreshRunning(!noRotate)
				if err != nil {
					return err
				}
				names := make([]string, 0, len(res))
				for n := range res {
					names = append(names, n)
				}
				sort.Strings(names)
				failed := 0
				for _, n := range names {
					if res[n] != nil {
						failed++
						fmt.Fprintf(cmd.ErrOrStderr(), "%s  %s: %v\n", time.Now().Format(time.TimeOnly), n, res[n])
					} else {
						fmt.Fprintf(cmd.OutOrStdout(), "%s  %s: refreshed\n", time.Now().Format(time.TimeOnly), n)
					}
				}
				if len(names) == 0 {
					fmt.Fprintln(cmd.OutOrStdout(), "No running agents.")
				}
				if len(rotated) > 0 {
					fmt.Fprintf(cmd.OutOrStdout(), "Rotated the control token of %s. Old tokens work for %s; agents must read AGENTCTL_AGENT_TOKEN_FILE (or the control-token file in AGENTCTL_CREDENTIALS_DIR) on each request, because AGENTCTL_AGENT_TOKEN alone stops working after that. Use --no-rotate to skip.\n", strings.Join(rotated, ", "), a.WS.LiveClockIn().GraceDuration())
				}
				if every <= 0 {
					if failed > 0 {
						return fmt.Errorf("%d agent(s) failed", failed)
					}
					return nil
				}
				time.Sleep(every)
			}
		},
	}
	c.Flags().DurationVar(&every, "every", 0, "repeat at this interval")
	c.Flags().BoolVar(&noRotate, "no-rotate", false, "do not rotate control tokens")
	return c
}

// sync re-applies every binding (after a role update).
func syncCmd() *cobra.Command {
	var role, agent string
	var check bool
	c := &cobra.Command{
		Use:   "sync",
		Short: "Re-apply bindings so the cloud matches each role's current spec",
		Long: `Plans every binding and, after you confirm, applies the changes so the cloud
matches each role's current spec.

With --check nothing is applied, asked or written: it only reports which
bindings drifted. Exit code 0 means everything is in sync, 2 means drift (or
an incomplete binding), 1 means a binding could not be checked. Use it in CI
or cron.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			st, err := a.Load()
			if err != nil {
				return err
			}
			if check {
				return runSyncCheck(cmd, a, st, role, agent)
			}
			type pair struct{ agent, role string }
			var todo []pair
			for _, b := range st.Bindings {
				r := st.RoleByID(b.RoleID)
				ag := st.AgentByID(b.AgentID)
				if r == nil || ag == nil || (role != "" && r.Name != role) || (agent != "" && ag.Name != agent) {
					continue
				}
				if b.Expired(time.Now()) {
					fmt.Fprintf(cmd.ErrOrStderr(), "skipping %s/%s: expired (run `agentctl expire`)\n", ag.Name, r.Name)
					continue
				}
				todo = append(todo, pair{ag.Name, r.Name})
			}
			if len(todo) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "Nothing to sync.")
				return nil
			}
			any := false
			for _, p := range todo {
				plan, err := a.PlanBind(p.agent, p.role, "")
				if err != nil {
					return fmt.Errorf("%s/%s: %w", p.agent, p.role, err)
				}
				printChanges(cmd.ErrOrStderr(), fmt.Sprintf("%s / %s", p.agent, p.role), plan)
				if hasRealChanges(plan) {
					any = true
				}
			}
			if !any {
				fmt.Fprintln(cmd.OutOrStdout(), "Everything is in sync.")
				return nil
			}
			ok, err := confirm(cmd, "Apply these changes?")
			if err != nil || !ok {
				return orAbort(err)
			}
			for _, p := range todo {
				if app.Interrupted() {
					return fmt.Errorf("interrupted: stopped before %s/%s; run `agentctl sync` again to finish", p.agent, p.role)
				}
				if _, err := a.Bind(p.agent, p.role, ""); err != nil {
					return fmt.Errorf("%s/%s: %w", p.agent, p.role, err)
				}
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Synced %d binding(s).\n", len(todo))
			return nil
		},
	}
	c.Flags().StringVar(&role, "role", "", "only bindings of this role")
	c.Flags().StringVar(&agent, "agent", "", "only bindings of this agent")
	c.Flags().BoolVar(&check, "check", false, "only report drift (read-only); exit 2 if the cloud differs from the roles")
	return c
}

// ---------- modules, orphans, secrets, audit, config ----------

func moduleCmd() *cobra.Command {
	c := &cobra.Command{Use: "module", Aliases: []string{"modules"}, Short: "List modules and see their config and role spec"}
	c.AddCommand(&cobra.Command{
		Use:   "trust NAME",
		Short: "Allow a plugin from the workspace modules/ folder to run on this machine",
		Long: `Plugins in <workspace>/modules/ come from the shared repo, so they do not run
until you have read them and trusted them on this machine. Trust is stored
per machine (.agentctl/trusted-modules.json) with the file's SHA-256; if the
file changes (for example after a git pull) you must trust it again.
Plugins installed on your PATH are always trusted.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			h, err := a.TrustModule(args[0])
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Trusted plugin %s (sha256 %s) on this machine.\n", args[0], h[:16])
			return nil
		},
	}, &cobra.Command{
		Use:   "list",
		Short: "List built-in and plugin modules",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			var infos []any
			var rows [][]string
			for _, m := range a.Modules() {
				in := m.Info()
				infos = append(infos, in)
				src := "built-in"
				if in.External {
					src = in.Path
				}
				conf := "not configured"
				if len(a.WS.ModuleConfig(in.Name)) > 0 {
					conf = "configured"
				}
				rows = append(rows, []string{in.Name, src, conf, in.Description})
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), infos)
			}
			table(cmd.OutOrStdout(), "MODULE\tSOURCE\tCONFIG\tDESCRIPTION", rows)
			return nil
		},
	}, &cobra.Command{
		Use:   "info MODULE",
		Short: "Show a module's config keys and role spec keys",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			m, err := a.Module(args[0])
			if err != nil {
				return err
			}
			in := m.Info()
			if !app.IsUntrusted(m) {
				in.Capabilities = module.Capabilities(m)
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), in)
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "%s: %s\n\nConfig (agentctl.yaml → modules.%s):\n", in.Name, in.Description, in.Name)
			for _, f := range in.Config {
				printField(w, f.Name, f.Type, f.Required, f.Description, f.Example)
			}
			fmt.Fprintf(w, "\nRole spec (agentctl role create NAME -m %s --set key=value):\n", in.Name)
			for _, f := range in.RoleSpec {
				printField(w, f.Name, f.Type, f.Required, f.Description, f.Example)
			}
			if app.IsUntrusted(m) {
				fmt.Fprintf(w, "\nSupports: unknown until trusted (agentctl module trust %s)\n", in.Name)
			} else {
				fmt.Fprintf(w, "\nSupports: %s\n", supportsLine(in.Capabilities))
			}
			return nil
		},
	})
	return c
}

// supportsLine names the commands a module's optional capabilities enable.
func supportsLine(caps []string) string {
	names := map[string]string{
		module.CapCheck:       "doctor credential check",
		module.CapPermissions: "permission name check",
		module.CapEdit:        "role add/remove",
		module.CapUsage:       "unused",
	}
	var out []string
	for _, c := range caps {
		if n, ok := names[c]; ok {
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return "core methods only"
	}
	return strings.Join(out, ", ")
}

func printField(w io.Writer, name, typ string, req bool, desc, ex string) {
	r := ""
	if req {
		r = " (required)"
	}
	fmt.Fprintf(w, "  %-22s %-9s %s%s\n", name, typ, desc, r)
	if ex != "" {
		fmt.Fprintf(w, "  %-22s %-9s e.g. %s\n", "", "", ex)
	}
}

func orphanCmd() *cobra.Command {
	c := &cobra.Command{Use: "orphan", Aliases: []string{"orphans"}, Short: "Cloud resources kept from deleted agents"}
	c.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List kept resources that a new agent can adopt",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			st, err := a.Load()
			if err != nil {
				return err
			}
			if g.json {
				o := st.Orphans
				if o == nil {
					o = []*model.Orphan{}
				}
				return printJSON(cmd.OutOrStdout(), o)
			}
			if len(st.Orphans) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No orphans.")
				return nil
			}
			var rows [][]string
			for _, o := range st.Orphans {
				var res []string
				for _, k := range sortedKeys(o.State) {
					res = append(res, k+"="+o.State[k])
				}
				rows = append(rows, []string{o.ID, o.Module, o.RoleName, o.FormerAgent, o.OrphanedAt.Format("2006-01-02"), strings.Join(res, " ")})
			}
			table(cmd.OutOrStdout(), "ID\tMODULE\tROLE\tFORMER AGENT\tSINCE\tRESOURCES", rows)
			fmt.Fprintln(cmd.OutOrStdout(), "\nAdopt with `agentctl bind <agent> <role> --adopt <id>`, or delete with `agentctl orphan purge <id>`.")
			return nil
		},
	}, &cobra.Command{
		Use:   "purge ID",
		Short: "Delete an orphan's cloud resources",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			ok, err := confirm(cmd, "Delete the cloud resources of "+args[0]+"?")
			if err != nil || !ok {
				return orAbort(err)
			}
			if err := a.PurgeOrphan(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Purged %s.\n", args[0])
			return nil
		},
	})
	return c
}

func secretCmd() *cobra.Command {
	c := &cobra.Command{Use: "secret", Aliases: []string{"secrets"}, Short: "Secrets kept in the encrypted state (GitHub App keys, PATs, ...)"}
	c.AddCommand(&cobra.Command{
		Use:   "set NAME",
		Short: "Store a secret read from stdin (or typed at a hidden prompt)",
		Example: `  agentctl secret set github-app-key < app.private-key.pem
  agentctl secret set gh-pat-bot`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.HasPrefix(args[0], "provider/") {
				return fmt.Errorf("%s is an LLM provider key: use `agentctl provider set %s`", args[0], strings.TrimPrefix(args[0], "provider/"))
			}
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			var val []byte
			if term.IsTerminal(int(os.Stdin.Fd())) {
				fmt.Fprint(cmd.ErrOrStderr(), "value (hidden): ")
				val, err = term.ReadPassword(int(os.Stdin.Fd()))
				fmt.Fprintln(cmd.ErrOrStderr())
			} else {
				val, err = io.ReadAll(os.Stdin)
			}
			if err != nil {
				return err
			}
			v := strings.TrimRight(string(val), "\r\n")
			if v == "" {
				return fmt.Errorf("empty secret")
			}
			return a.WS.Update(func(st *model.State) error {
				_, existed := st.Secrets[args[0]]
				st.Secrets[args[0]] = v
				action := "secret.set"
				if existed {
					action = "secret.rotate"
				}
				st.Log(a.Actor(), action, args[0], "")
				fmt.Fprintf(cmd.OutOrStdout(), "Stored secret %s.\n", args[0])
				return nil
			})
		},
	}, &cobra.Command{
		Use:   "list",
		Short: "List secret names (never values)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			st, err := a.Load()
			if err != nil {
				return err
			}
			names := st.SecretNames()
			if g.json {
				if names == nil {
					names = []string{}
				}
				return printJSON(cmd.OutOrStdout(), names)
			}
			for _, n := range names {
				fmt.Fprintln(cmd.OutOrStdout(), n)
			}
			return nil
		},
	}, &cobra.Command{
		Use:   "remove NAME",
		Short: "Delete a secret",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			return a.WS.Update(func(st *model.State) error {
				if _, ok := st.Secrets[args[0]]; !ok {
					return fmt.Errorf("no secret %q", args[0])
				}
				delete(st.Secrets, args[0])
				st.Log(a.Actor(), "secret.remove", args[0], "")
				fmt.Fprintf(cmd.OutOrStdout(), "Removed secret %s.\n", args[0])
				return nil
			})
		},
	})
	return c
}

func auditCmd() *cobra.Command {
	var limit int
	var agent string
	c := &cobra.Command{
		Use:   "audit",
		Short: "Show the audit log (who granted what to which agent, when)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			st, err := a.Load()
			if err != nil {
				return err
			}
			var es []model.AuditEntry
			for _, e := range st.Audit {
				if agent != "" && e.Target != agent && !strings.HasPrefix(e.Target, agent+"/") {
					continue
				}
				es = append(es, e)
			}
			if limit > 0 && len(es) > limit {
				es = es[len(es)-limit:]
			}
			if g.json {
				if es == nil {
					es = []model.AuditEntry{}
				}
				return printJSON(cmd.OutOrStdout(), es)
			}
			var rows [][]string
			for _, e := range es {
				rows = append(rows, []string{e.Time.Local().Format("2006-01-02 15:04:05"), e.Actor, e.Action, e.Target, e.Detail})
			}
			table(cmd.OutOrStdout(), "TIME\tACTOR\tACTION\tTARGET\tDETAIL", rows)
			return nil
		},
	}
	c.Flags().IntVar(&limit, "limit", 50, "last N entries (0 = all)")
	c.Flags().StringVar(&agent, "agent", "", "only entries about this agent")
	return c
}

func configCmd() *cobra.Command {
	c := &cobra.Command{Use: "config", Short: "Read and change agentctl.yaml"}
	c.AddCommand(&cobra.Command{
		Use:   "show",
		Short: "Print agentctl.yaml",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), a.WS.Config)
			}
			out := marshalYAML(a.WS.Config)
			_, err = cmd.OutOrStdout().Write(out)
			return err
		},
	}, &cobra.Command{
		Use:   "set KEY VALUE",
		Short: "Set a config key, e.g. modules.aws.region us-east-1 (VALUE parses as YAML; quote ids with leading zeros inside lists or maps)",
		Example: `  agentctl config set runtime.default docker
  agentctl config set modules.aws.region us-east-1
  agentctl config set modules.aws.accounts '[{name: prod, id: "111111111111", admin_role_arn: "arn:aws:iam::111111111111:role/OrganizationAccountAccessRole"}]'
  agentctl config set modules.gcp.project my-project`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			v := app.NormalizeSpec(app.ParseSpecValue(args[1]))
			parts := strings.Split(args[0], ".")
			if parts[0] == "control" {
				return setControl(cmd, a, parts, v)
			}
			err = a.WS.UpdateConfig(func(cfg *workspace.Config) error {
				switch {
				case parts[0] == "runtime" && len(parts) == 2 && parts[1] == "default":
					s := fmt.Sprint(v)
					if _, err := runtime.Get(s); err != nil {
						return err
					}
					cfg.Runtime.Default = s
				case parts[0] == "runtime" && len(parts) == 2 && parts[1] == "docker_image":
					cfg.Runtime.DockerImage = fmt.Sprint(v)
				case parts[0] == "runtime" && len(parts) == 2 && parts[1] == "agentctl_binary":
					cfg.Runtime.AgentctlBinary = fmt.Sprint(v)
				case parts[0] == "runtime" && len(parts) == 2 && parts[1] == "container_user":
					cfg.Runtime.ContainerUser = fmt.Sprint(v)
				case parts[0] == "runtime" && len(parts) == 2 && parts[1] == "read_only_root":
					b, err := strconv.ParseBool(fmt.Sprint(v))
					if err != nil {
						return fmt.Errorf("runtime.read_only_root must be true or false")
					}
					cfg.Runtime.ReadOnlyRoot = &b
				case parts[0] == "clock_in" && len(parts) == 2 && parts[1] == "interval":
					d, err := time.ParseDuration(fmt.Sprint(v))
					if err != nil || d <= 0 {
						return fmt.Errorf("clock_in.interval must be a duration like 30s or 1m")
					}
					cfg.ClockIn.Interval = fmt.Sprint(v)
				case parts[0] == "clock_in" && len(parts) == 2 && parts[1] == "token_grace":
					d, err := time.ParseDuration(fmt.Sprint(v))
					if err != nil || d <= 0 {
						return fmt.Errorf("clock_in.token_grace must be a duration like 10m or 1h")
					}
					cfg.ClockIn.TokenGrace = fmt.Sprint(v)
				case parts[0] == "tui" && len(parts) == 2 && parts[1] == "serve":
					s := fmt.Sprint(v)
					if s != workspace.ServeAuto && s != workspace.ServeOff && s != workspace.ServeBackground {
						return fmt.Errorf("tui.serve must be auto, off or background")
					}
					cfg.TUI.Serve = s
				case parts[0] == "name" && len(parts) == 1:
					cfg.Name = fmt.Sprint(v)
				case parts[0] == "modules" && len(parts) >= 3:
					mc := cfg.Modules[parts[1]]
					if mc == nil {
						mc = map[string]any{}
						cfg.Modules[parts[1]] = mc
					}
					if err := setPath(mc, parts[2:], v); err != nil {
						return fmt.Errorf("%s: %w", args[0], err)
					}
				default:
					return fmt.Errorf("unknown key %q (try runtime.default, runtime.docker_image, runtime.agentctl_binary, runtime.read_only_root, runtime.container_user, clock_in.interval, clock_in.token_grace, control.listen, control.tls_hosts, tui.serve, name, modules.<module>.<key>)", args[0])
				}
				return nil
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Set %s.\n", args[0])
			return nil
		},
	}, &cobra.Command{
		Use:   "unset KEY",
		Short: "Remove a module config key, e.g. modules.aws.endpoint",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			parts := strings.Split(args[0], ".")
			if parts[0] != "modules" || len(parts) < 2 {
				return fmt.Errorf("only modules.<module>[.<key>] can be unset")
			}
			err = a.WS.UpdateConfig(func(cfg *workspace.Config) error {
				if len(parts) == 2 {
					delete(cfg.Modules, parts[1])
					return nil
				}
				m := cfg.Modules[parts[1]]
				for _, p := range parts[2 : len(parts)-1] {
					next, ok := m[p].(map[string]any)
					if !ok {
						return fmt.Errorf("%s not set", args[0])
					}
					m = next
				}
				delete(m, parts[len(parts)-1])
				return nil
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Unset %s.\n", args[0])
			return nil
		},
	})
	return c
}

// truncRunes shortens s to at most n characters (not bytes), ending in "..."
// when it cuts.
func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-3]) + "..."
}

// setControl sets a control.* key. These are per-machine and kept in
// .agentctl/control.json, never in the committed agentctl.yaml.
func setControl(cmd *cobra.Command, a *app.App, parts []string, v any) error {
	if len(parts) != 2 {
		return fmt.Errorf("unknown key %q (try control.listen, control.tls_hosts, control.tls_cert, control.tls_key, control.tls_ca)", strings.Join(parts, "."))
	}
	str := fmt.Sprint(v)
	if str == "<nil>" {
		str = ""
	}
	err := a.WS.UpdateControl(func(c *workspace.ControlConfig) error {
		switch parts[1] {
		case "listen":
			if str != "" {
				if err := control.CheckListenAddr(str); err != nil {
					return fmt.Errorf("control.listen: %w", err)
				}
			}
			c.Listen = str
		case "tls_hosts":
			hosts, err := toStrings(v)
			if err != nil {
				return fmt.Errorf("control.tls_hosts must be a list of names, e.g. '[build.example.com, 10.0.0.5]'")
			}
			c.TLSHosts = hosts
		case "tls_cert":
			c.TLSCert = str
		case "tls_key":
			c.TLSKey = str
		case "tls_ca":
			c.TLSCA = str
		default:
			return fmt.Errorf("unknown key %q (try control.listen, control.tls_hosts, control.tls_cert, control.tls_key, control.tls_ca)", strings.Join(parts, "."))
		}
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Set %s (this machine only: .agentctl/control.json).\n", strings.Join(parts, "."))
	return nil
}

// toStrings turns a parsed YAML value (a string or a list) into names.
func toStrings(v any) ([]string, error) {
	switch x := v.(type) {
	case nil:
		return nil, nil
	case string:
		if strings.TrimSpace(x) == "" {
			return nil, nil
		}
		return []string{strings.TrimSpace(x)}, nil
	case []any:
		var out []string
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("not a string: %v", e)
			}
			out = append(out, strings.TrimSpace(s))
		}
		return out, nil
	}
	return nil, fmt.Errorf("not a list")
}
