package cli

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/runtime"
)

func agentsAlias() *cobra.Command {
	c := agentListCmd()
	c.Use = "agents"
	c.Short = "List agents (same as `agent list`)"
	return c
}

func agentCmd() *cobra.Command {
	c := &cobra.Command{Use: "agent", Short: "Create, inspect, start, stop and delete agents"}
	c.AddCommand(agentScheduleCmd(), agentAlertsCmd(), agentCommandsCmd(), agentRunsCmd(), agentRunNowCmd(), agentKeepRunningCmd(), agentRestartsCmd(), agentTranscriptCmd(), agentTranscriptsCmd(), agentTakeoverCmd(), agentListCmd(), agentCreateCmd(), agentShowCmd(), agentDeleteCmd(), agentStartCmd(), agentStopCmd(), agentEnrollCmd(), agentRevokeCmd(), agentRotateTokenCmd(), agentLogsCmd())
	return c
}

func agentListCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List agents with status, sandbox and bound modules",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			st, err := a.Load()
			if err != nil {
				return err
			}
			a.RefreshStatus(st)
			act := a.Activity(st)
			if g.json {
				type row struct {
					*model.Agent
					Modules  []string           `json:"modules"`
					Activity *control.Activity  `json:"activity"`
					Renewal  *app.RenewalStatus `json:"renewal"`
					Keep     *app.KeepStatus    `json:"keep"`
				}
				var rows []row
				for _, ag := range st.Agents {
					r := row{Agent: ag, Modules: st.ModulesForAgent(ag.ID), Renewal: a.Renewal(st, ag), Keep: a.Keep(st, ag)}
					if x, ok := act[ag.ID]; ok {
						r.Activity = &x
					}
					rows = append(rows, r)
				}
				if rows == nil {
					rows = []row{}
				}
				return printJSON(cmd.OutOrStdout(), rows)
			}
			if len(st.Agents) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No agents yet. Create one with `agentctl agent create <name>`.")
				return nil
			}
			var rows [][]string
			for _, ag := range st.Agents {
				mods := strings.Join(st.ModulesForAgent(ag.ID), ",")
				if mods == "" {
					mods = "-"
				}
				cell := "-"
				if x, ok := act[ag.ID]; ok {
					cell = x.Short(time.Now())
				}
				status := ag.Status
				if rn := a.Renewal(st, ag); rn != nil && rn.Short() != "" {
					status += " (" + rn.Short() + ")"
				}
				if k := a.Keep(st, ag); k != nil && (ag.Status != model.StatusRunning || k.State == "unreachable" || k.State == "damaged" || k.State == "moved") {
					switch k.State {
					case "down":
						status += " (down: see agent show)"
					case "waiting":
						status += " (restarting)"
					case "unreachable":
						status += " (docker unreachable)"
					case "damaged":
						status += " (keep-running record damaged: see agent show)"
					case "moved":
						status += " (workspace moved: see agent show)"
					}
				}
				rows = append(rows, []string{ag.Name, ag.Kind, status, cell, ag.Runtime.Type, mods, fmt.Sprint(len(st.BindingsForAgent(ag.ID))), ag.ID})
			}
			table(cmd.OutOrStdout(), "NAME\tKIND\tSTATUS\tACTIVITY\tRUNTIME\tMODULES\tROLES\tID", rows)
			return nil
		},
	}
}

func agentCreateCmd() *cobra.Command {
	var kind, rt, image, workdir, desc string
	var command, labels, envs []string
	var mf managedFlags
	c := &cobra.Command{
		Use:   "create NAME [-- COMMAND [ARGS...]]",
		Short: "Register a new agent",
		Example: `  agentctl agent create reviewer --kind claude-code --runtime docker --image node:22 --cmd "npx,@anthropic-ai/claude-code"
  agentctl agent create indexer --runtime local --cmd "python3,indexer.py"
  agentctl agent create ci-bot --runtime none     # runs elsewhere, only fetches credentials
  agentctl agent create builder --runtime remote  # runs on another machine: then agent enroll (see docs/remote-agents.md)
  agentctl agent create coder --kind codex --access edit --task "fix the tests"   # managed: agentctl runs it (see launch)
  agentctl agent create summarizer -- python3 -c "print('a, b')"   # command after -- keeps commas and quotes`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				if cmd.ArgsLenAtDash() != 1 {
					return fmt.Errorf("unexpected arguments %q: put the agent's command after --", args[1:])
				}
				if len(command) > 0 {
					return fmt.Errorf("use either --cmd or a command after --, not both")
				}
				command = args[1:]
			}
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			lab, err := model.ParseKV(labels)
			if err != nil {
				return err
			}
			env, err := model.ParseKV(envs)
			if err != nil {
				return err
			}
			if len(lab) == 0 {
				lab = nil
			}
			if len(env) == 0 {
				env = nil
			}
			managed := mf.spec(cmd, kind, false, len(command) > 0)
			if mf.err != nil {
				return mf.err
			}
			warnCommands(cmd.ErrOrStderr(), managed)
			ag, err := a.CreateAgent(app.CreateAgentOpts{
				Name: args[0], Kind: kind, Description: desc, Labels: lab,
				Runtime: model.Runtime{Type: rt, Image: image, Command: command, Workdir: workdir, Env: env},
				Managed: managed,
			})
			if err != nil {
				return err
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), ag)
			}
			if ag.Managed != nil {
				warnArgs(cmd.ErrOrStderr(), ag.Managed.ExtraArgs)
				warnSchedule(cmd.ErrOrStderr(), ag.Managed.Schedule)
				fmt.Fprintf(cmd.OutOrStdout(), "Created managed agent %s (%s, %s).\nNext: give it permissions with `agentctl bind %s <role>`, then `agentctl agent start %s`.\n", ag.Name, ag.ID, ag.Kind, ag.Name, ag.Name)
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Created agent %s (%s, runtime %s).\nNext: give it permissions with `agentctl bind %s <role>`.\n", ag.Name, ag.ID, ag.Runtime.Type, ag.Name)
			return nil
		},
	}
	c.Flags().StringVar(&kind, "kind", model.KindCustom, "agent kind: claude-code, codex, byok, custom, process, or any label (codex and byok, or any of --provider/--model/--task/--access/--arg, make a managed agent)")
	c.Flags().StringVar(&rt, "runtime", "", "sandbox: local, docker, none or remote (default from agentctl.yaml; remote needs control.listen)")
	c.Flags().StringVar(&image, "image", "", "container image for the docker runtime")
	c.Flags().StringSliceVar(&command, "cmd", nil, "command and args, comma-separated")
	c.Flags().StringVar(&workdir, "workdir", "", "working directory")
	c.Flags().StringVar(&desc, "description", "", "what the agent does")
	c.Flags().StringArrayVar(&labels, "label", nil, "label key=value (repeatable)")
	c.Flags().StringArrayVar(&envs, "env", nil, "extra environment KEY=VALUE (repeatable; not secret)")
	mf.bind(c)
	return c
}

func agentShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show NAME",
		Short: "Show an agent, its roles and its effective permissions",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			st, err := a.Load()
			if err != nil {
				return err
			}
			a.RefreshStatus(st)
			ag, err := st.Agent(args[0])
			if err != nil {
				return err
			}
			perms, err := a.Effective(ag.ID, "")
			if err != nil {
				return err
			}
			var activity *control.Activity
			if x, ok := a.Activity(st)[ag.ID]; ok {
				activity = &x
			}
			if g.json {
				var roles []map[string]any
				for _, b := range st.BindingsForAgent(ag.ID) {
					if r := st.RoleByID(b.RoleID); r != nil {
						roles = append(roles, map[string]any{"role": r.Name, "module": r.Module, "state": b.State, "bound_at": b.CreatedAt, "bound_by": b.CreatedBy, "expires_at": b.ExpiresAt})
					}
				}
				return printJSON(cmd.OutOrStdout(), map[string]any{"agent": ag, "roles": roles, "permissions": perms, "activity": activity, "renewal": a.Renewal(st, ag), "keep": a.Keep(st, ag), "alerts": alertsJSON(a, st, ag)})
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "Agent      %s (%s)\nKind       %s\nStatus     %s\nRuntime    %s", ag.Name, ag.ID, ag.Kind, ag.Status, ag.Runtime.Type)
			if ag.Runtime.Image != "" {
				fmt.Fprintf(w, "  image=%s", ag.Runtime.Image)
			}
			if len(ag.Runtime.Command) > 0 {
				fmt.Fprintf(w, "  cmd=%q", strings.Join(ag.Runtime.Command, " "))
			}
			if ag.Runtime.Handle != "" {
				fmt.Fprintf(w, "  handle=%s", ag.Runtime.Handle)
			}
			fmt.Fprintf(w, "\nActivity   %s\n", activityLong(activity))
			if rn := a.Renewal(st, ag); rn != nil {
				fmt.Fprintf(w, "Renewal    %s\n", renewalLong(rn))
			}
			if k := a.Keep(st, ag); k != nil {
				fmt.Fprintf(w, "Keep running  %s\n", keepLong(k))
				for _, l := range keepProblemLines(k) {
					fmt.Fprintf(w, "           %s\n", l)
				}
			}
			if reads, by, _ := a.TranscriptGrants(ag.Name); len(reads)+len(by) > 0 {
				if len(reads) > 0 {
					fmt.Fprintf(w, "Reads      the transcripts of %s (read-only; see `agentctl agent transcripts list`)\n", joinGrants(reads, true))
				}
				if len(by) > 0 {
					fmt.Fprintf(w, "Read by    %s\n", joinGrants(by, false))
				}
			}
			if ag.Managed != nil {
				fmt.Fprintf(w, "Managed    %s\n", describeManaged(ag.Managed))
			}
			if ag.Managed != nil && ag.Managed.Schedule != nil {
				fmt.Fprintf(w, "Alerts     %s\n", alertsLong(a, st, ag))
			}
			fmt.Fprintf(w, "Created    %s by %s\n", ag.CreatedAt.Format(time.RFC3339), ag.CreatedBy)
			if ag.Description != "" {
				fmt.Fprintf(w, "About      %s\n", ag.Description)
			}
			if len(ag.Labels) > 0 {
				var ls []string
				for k, v := range ag.Labels {
					ls = append(ls, k+"="+v)
				}
				sort.Strings(ls)
				fmt.Fprintf(w, "Labels     %s\n", strings.Join(ls, " "))
			}
			if len(perms) == 0 {
				fmt.Fprintln(w, "\nNo roles bound.")
				return nil
			}
			cur := ""
			for _, p := range perms {
				if p.Module != cur {
					cur = p.Module
					fmt.Fprintf(w, "\n[%s]\n", strings.ToUpper(cur))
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
	}
}

// alertsJSON is the "alerts" field of `agent show --json` (nil for agents that
// are not managed).
func alertsJSON(a *app.App, st *model.State, ag *model.Agent) any {
	if ag.Managed == nil {
		return nil
	}
	return map[string]any{"rules": app.RulesFor(st, ag), "status": a.AlertStatusOf(st, ag)}
}

// alertsLong is one line for `agent show`: where each level goes, and what is wrong.
func alertsLong(a *app.App, st *model.State, ag *model.Agent) string {
	v := app.RulesFor(st, ag)
	var parts []string
	for i := len(v.Levels) - 1; i >= 0; i-- {
		parts = append(parts, v.Levels[i].Level+": "+v.Levels[i].Text)
	}
	out := strings.Join(parts, "; ") + "; remind " + v.Remind
	if s := a.AlertStatusOf(st, ag); s != nil {
		for n := range s.Webhooks {
			out += fmt.Sprintf("\n           ! webhook %s is failing (agentctl alert webhook list)", n)
		}
		if s.Muted {
			out += "\n           ! muted: more than 10 alerts in an hour"
		}
	}
	return out
}

// renewalLong describes the automatic credential renewal in `agent show`.
func renewalLong(r *app.RenewalStatus) string {
	if r.State == app.RenewalOK {
		if r.Next.IsZero() {
			return "automatic, working"
		}
		return "automatic, working; next at " + r.Next.Local().Format("15:04:05")
	}
	s := "FAILING"
	switch r.State {
	case app.RenewalNeedsLogin:
		s = "NEEDS SIGN-IN"
	case app.RenewalStopped:
		s = "STOPPED"
	}
	if !r.Since.IsZero() {
		s += " since " + r.Since.Local().Format("15:04:05")
	}
	s += ": " + r.Message
	if r.Error != "" {
		s += "\n           detail: " + r.Error
	}
	return s + "\n           fix: " + r.Fix
}

// activityLong is the one-line activity for `agent show`.
func activityLong(x *control.Activity) string {
	if x == nil {
		return "never clocked in"
	}
	if x.NoContact != "" {
		return "no contact: " + x.NoContact
	}
	s := x.Short(time.Now())
	if x.State != "" && x.Silent {
		s += " (last state " + x.State + ")"
	}
	if x.Task != "" {
		s += ", task: " + x.Task
	}
	return s + " (last seen " + x.LastSeen.Local().Format(time.RFC3339) + ")"
}

func agentDeleteCmd() *cobra.Command {
	var keep, del, keepTranscripts, deleteTranscripts bool
	c := &cobra.Command{
		Use:   "delete NAME",
		Short: "Delete an agent; asks what to do with the cloud resources made for it",
		Long: `Stops the agent, removes its local credentials and drops it from the registry.
Roles survive and can be bound to other agents. For the cloud resources made
for this agent (per-agent IAM roles, service accounts, ...) you choose:
  delete  remove them from the cloud
  keep    keep them as orphans that a new agent can adopt (agentctl bind --adopt)
Without --delete-resources or --keep-resources you are asked every time.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if keep && del {
				return fmt.Errorf("pick one of --keep-resources and --delete-resources")
			}
			plans, err := a.PlanDeleteAgent(args[0])
			if err != nil {
				return err
			}
			if n := a.CountRuns(args[0]); n > 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "This also deletes the agent's folder, with its %d recorded run(s) and transcripts.\n", n)
			}
			mode := app.ModeDelete
			switch {
			case keep:
				mode = app.ModeKeep
			case del:
				mode = app.ModeDelete
				var names []string
				for n := range plans {
					names = append(names, n)
				}
				sort.Strings(names)
				for _, n := range names {
					printChanges(cmd.ErrOrStderr(), "Role "+n+": deleting its resources would:", plans[n])
				}
				ok, err := confirm(cmd, fmt.Sprintf("Delete agent %s and its cloud resources?", args[0]))
				if err != nil || !ok {
					return orAbort(err)
				}
			case len(plans) == 0:
				// nothing in the cloud: just confirm
				ok, err := confirm(cmd, fmt.Sprintf("Delete agent %s?", args[0]))
				if err != nil || !ok {
					return orAbort(err)
				}
			default:
				w := cmd.ErrOrStderr()
				var names []string
				for n := range plans {
					names = append(names, n)
				}
				sort.Strings(names)
				for _, n := range names {
					printChanges(w, "Role "+n+": deleting its resources would:", plans[n])
				}
				if g.yes {
					return fmt.Errorf("agent has cloud resources: pass --delete-resources or --keep-resources with --yes")
				}
				choice, err := choose(cmd, "What should happen to the cloud resources made for this agent?", []string{
					"delete: remove them from the cloud",
					"keep:   keep them as orphans a new agent can adopt",
					"cancel",
				})
				if err != nil {
					return err
				}
				switch choiceKey(choice) {
				case "keep":
					mode = app.ModeKeep
				case "cancel":
					return fmt.Errorf("aborted")
				}
			}
			keepT, dropT := keepTranscripts, deleteTranscripts
			if _, by, _ := a.TranscriptGrants(args[0]); len(by) > 0 && !keepT && !dropT {
				var names []string
				for _, g := range by {
					names = append(names, g.Reader)
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "%s read this agent's transcripts. Deleting the agent removes them.\n", strings.Join(names, ", "))
				if g.yes {
					return fmt.Errorf("pass --keep-transcripts or --delete-transcripts with --yes")
				}
				choice, err := choose(cmd, "What should happen to the transcripts?", []string{
					"keep:   keep them for the readers (read-only)",
					"delete: delete them with the agent; the readers lose them",
					"cancel",
				})
				if err != nil {
					return err
				}
				switch choiceKey(choice) {
				case "keep":
					keepT = true
				case "delete":
					dropT = true
				default:
					return fmt.Errorf("aborted")
				}
			}
			warns, err := a.DeleteAgentKeeping(args[0], mode, keepT, dropT)
			for _, w := range warns {
				fmt.Fprintln(cmd.ErrOrStderr(), "warning:", w)
			}
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted agent %s (cloud resources: %s).\n", args[0], mode)
			return nil
		},
	}
	c.Flags().BoolVar(&keep, "keep-resources", false, "keep cloud resources as orphans")
	c.Flags().BoolVar(&del, "delete-resources", false, "delete cloud resources")
	c.Flags().BoolVar(&keepTranscripts, "keep-transcripts", false, "keep the transcripts that other agents read (moved to the archive, read-only)")
	c.Flags().BoolVar(&deleteTranscripts, "delete-transcripts", false, "delete the transcripts even though other agents read them")
	return c
}

func orAbort(err error) error {
	if err != nil {
		return err
	}
	return fmt.Errorf("aborted")
}

func agentStartCmd() *cobra.Command {
	var binary, cuser string
	c := &cobra.Command{
		Use:   "start NAME",
		Short: "Issue fresh credentials and start the agent in its sandbox (not for remote agents)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			a.AgentctlBinary, a.ContainerUser = binary, cuser
			ag, err := a.StartAgent(args[0])
			if err != nil {
				return err
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), ag)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Started %s (%s %s).\n", ag.Name, ag.Runtime.Type, strings.SplitN(ag.Runtime.Handle, ":", 2)[0])
			if line := rebootOfferLine(a, ag); line != "" {
				fmt.Fprintln(cmd.OutOrStdout(), line)
			}
			return nil
		},
	}
	c.Flags().StringVar(&binary, "agentctl-binary", "", "Linux agentctl binary for a managed agent in docker (default: see `launch --help`)")
	c.Flags().StringVar(&cuser, "container-user", "", "UID[:GID] a managed agent's container runs as (docker)")
	return c
}

func agentStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop NAME",
		Short: "Stop the agent and wipe its local credential files",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if err := a.StopAgent(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Stopped %s.\n", args[0])
			return nil
		},
	}
}

func agentRotateTokenCmd() *cobra.Command {
	var grace time.Duration
	c := &cobra.Command{
		Use:   "rotate-token NAME",
		Short: "Issue a new control token to a running agent",
		Long: `Makes a new control token for a running local agent and writes it to the
control-token file in its credentials folder. Agents that read the file on each
request (agentctl heartbeat, inbox and reply, the managed-agent supervisor, the
examples) switch over without a restart. The old token keeps working for
--grace (default clock_in.token_grace, else 10m), then stops. 'agentctl refresh' does this for every
running agent. A remote agent's file is not ours to write: the rotation is queued and
agentctl serve hands the new token to the agent with its next request, which
stores it in its token file. A stopped agent has no token to rotate.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if !cmd.Flags().Changed("grace") {
				grace = a.WS.LiveClockIn().GraceDuration()
			}
			ok, err := a.RotateAgentToken(args[0], grace)
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("%s has no control token to rotate (it is not running as a local or docker agent, or a remote agent that has not joined yet)", args[0])
			}
			if st, err := a.Load(); err == nil {
				if ag, err := st.Agent(args[0]); err == nil && ag.Runtime.Type == "remote" {
					fmt.Fprintf(cmd.OutOrStdout(), "Queued a rotation of the control token of %s: `agentctl serve` hands the new token to the agent with its next request, and the old one then works for %s.\n", args[0], grace)
					return nil
				}
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Rotated the control token of %s; the old one works for %s.\n", args[0], grace)
			return nil
		},
	}
	c.Flags().DurationVar(&grace, "grace", 0, "how long the old token keeps working (default clock_in.token_grace, else 10m)")
	return c
}

func agentLogsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logs NAME",
		Short: "Print the agent's output",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			st, err := a.Load()
			if err != nil {
				return err
			}
			ag, err := st.Agent(args[0])
			if err != nil {
				return err
			}
			rt, err := runtime.Get(ag.Runtime.Type)
			if err != nil {
				return err
			}
			dir, err := a.WS.AgentDir(ag.ID)
			if err != nil {
				return err
			}
			return rt.Logs(ag, dir, cmd.OutOrStdout())
		},
	}
}

func agentEnrollCmd() *cobra.Command {
	var ttl time.Duration
	var url string
	var force bool
	c := &cobra.Command{
		Use:   "enroll NAME",
		Short: "Issue a one-time join command for a remote agent",
		Long: `Makes a one-time join token for an agent with runtime remote (create it with
'agentctl agent create NAME --runtime remote') and prints the command to run on
the remote machine: 'AGENTCTL_JOIN_TOKEN=... agentctl join tls://HOST:PORT --ca-sha256 ...'.
Only the token's hash is stored here. It works once, for this agent only, until
--ttl passes (default 15m, at most 24h); enrolling again voids the earlier
unused token. The join replaces any control token the agent already has, which
cuts that agent off, so enrolling such an agent needs --force. The
command goes to stdout and the notes to stderr, so it can be piped or copied.
Send the command over a channel you trust: whoever uses it first becomes the
agent. 'agentctl serve' must run with a network listener (control.listen).`,
		Example: `  agentctl agent enroll builder
  agentctl agent enroll builder --ttl 1h --url tls://build-hub.example.com:7443
  agentctl agent enroll builder --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			e, err := a.Enroll(args[0], ttl, url, force || g.yes)
			if err != nil {
				return err
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), e)
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Join command for %s, good for one use until %s. Run it on the remote machine:\n", e.Agent, e.Expires.Local().Format(time.RFC3339))
			fmt.Fprintln(cmd.OutOrStdout(), e.Command)
			fmt.Fprintln(cmd.ErrOrStderr(), "The token is passed in the environment, not as an argument, so `ps` on the remote machine does not show it. It is still in your shell history there: start the line with a space if your shell ignores space-prefixed commands (HISTCONTROL=ignorespace), or use `agentctl join --token-file` or `--token-stdin`.")
			fmt.Fprintln(cmd.ErrOrStderr(), "Send it over a channel you trust, and check the CA fingerprint ("+e.Fingerprint+") with the person on the other side. `agentctl serve` must be running with a network listener.")
			return nil
		},
	}
	c.Flags().DurationVar(&ttl, "ttl", app.DefaultJoinTTL, "how long the join token works (at most 24h)")
	c.Flags().BoolVar(&force, "force", false, "enrol an agent that already has a control token (the join replaces it and cuts that agent off)")
	c.Flags().StringVar(&url, "url", "", "where the remote machine reaches serve, tls://host[:port] (default: control.tls_hosts or the listen address)")
	return c
}

func agentRevokeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "revoke NAME",
		Short: "Cut an agent's access to agentctl serve now",
		Long: `Removes the agent's control token (the old tokens of a rotation too) and any
unused join token, whatever its runtime, and clears its heartbeat. Its next
request is refused. A running local agent is not stopped (use 'agent stop'), a
remote agent can be enrolled again with 'agent enroll'. Cloud credentials
already issued to it stay valid until they expire. Audited as agent.revoke.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if err := a.RevokeAgent(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Revoked the control token and any join token of %s.\n", args[0])
			return nil
		},
	}
}
