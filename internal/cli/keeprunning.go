package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// nextTry is " (next try at 14:05, in 3m)" for a status that has one.
func nextTry(k *app.KeepStatus) string {
	if k.Next.IsZero() {
		return ""
	}
	return " (next try at " + k.Next.Local().Format("15:04:05") + ", in " + time.Until(k.Next).Round(time.Second).String() + ")"
}

// keepLong is the one line of `agent show` for "Keep running".
func keepLong(k *app.KeepStatus) string {
	switch k.State {
	case "off":
		return "off (it is not restarted after a crash or a reboot; `agentctl agent keep-running <name> on`)"
	case "idle":
		return "on (it is wished from the next start: `agentctl agent start <name>`)"
	case "running":
		return "on, " + restartCount(k)
	case "waiting":
		return "on, restarting" + nextTry(k)
	case "down":
		return "on, DOWN" + nextTry(k)
	case "paused":
		return "on, the container is paused and left alone"
	case "unreachable":
		return "on, UNREACHABLE: the Docker daemon cannot be asked" + nextTry(k)
	case "damaged", "moved":
		return "on, but " + k.Message
	case "other-machine":
		return "on, but " + k.Message
	}
	return k.State
}

func restartCount(k *app.KeepStatus) string {
	n := 0
	for _, r := range k.History {
		if r.OK {
			n++
		}
	}
	switch n {
	case 0:
		return "no restarts yet"
	case 1:
		return "restarted once, " + k.History[0].At.Local().Format("2 Jan 15:04") + " (" + k.History[0].Reason + ")"
	}
	return fmt.Sprintf("restarted %d times, last %s (%s)", n, k.History[0].At.Local().Format("2 Jan 15:04"), k.History[0].Reason)
}

// keepProblemLines says what is wrong, in plain words, and what to do.
func keepProblemLines(k *app.KeepStatus) []string {
	var out []string
	if k.State == "down" || k.State == "waiting" || k.State == "paused" || k.State == "unreachable" || k.State == "damaged" || k.State == "moved" {
		if k.Message != "" {
			out = append(out, "! "+k.Message)
		}
		if k.Fix != "" {
			out = append(out, "  what to do: "+k.Fix)
		}
	}
	if k.Blocked != "" && k.Blocked != k.Message {
		out = append(out, "! "+k.Blocked)
	}
	return out
}

// rebootOfferLine is the one line `agent start` adds when restarts after a
// reboot are not set up. "" when there is nothing to say.
func rebootOfferLine(a *app.App, ag *model.Agent) string {
	if g.json || ag.Managed == nil || !ag.Managed.KeepsRunning() {
		return ""
	}
	o := a.OfferRebootService()
	if o.Plan == nil || !o.Plan.Supported || o.Installed {
		return ""
	}
	return "It comes back after a crash by itself. To also bring it back after a reboot, run `agentctl keep-running install` (it shows what it writes first)."
}

func agentKeepRunningCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "keep-running NAME [on|off]",
		Short: "Show or set whether an agent is restarted after a crash or a reboot",
		Long: `Managed local and Docker agents are restarted by default: after a crash by the
agent's own host process, and after a reboot by the boot service (see
"agentctl keep-running install"). "agent stop" turns the wish off until the next
start. This switch turns restarts off for one agent for good. With no on or off
it shows the state.`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if len(args) == 2 {
				switch args[1] {
				case "on", "off":
					if err := a.SetKeepRunning(args[0], args[1] == "on"); err != nil {
						return err
					}
				default:
					return errors.New("use on or off")
				}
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
			k := a.Keep(st, ag)
			if k == nil {
				return fmt.Errorf("%s is not a managed local or docker agent: it is not restarted", ag.Name)
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), k)
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "%s: keep running %s\n", ag.Name, keepLong(k))
			for _, l := range keepProblemLines(k) {
				fmt.Fprintln(w, l)
			}
			return nil
		},
	}
}

func agentRestartsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "restarts NAME",
		Short: "List the restarts of an agent on this machine, newest first",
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
			h := a.Restarts(ag)
			if g.json {
				if h == nil {
					h = []app.RestartEntry{}
				}
				return printJSON(cmd.OutOrStdout(), h)
			}
			if len(h) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No restarts on this machine.")
				return nil
			}
			var rows [][]string
			for _, r := range h {
				res := "back after " + r.After
				if r.After == "" {
					res = "restarted"
				}
				if !r.OK {
					res = "failed: " + r.Error
				}
				rows = append(rows, []string{r.At.Local().Format("2 Jan 15:04:05"), r.Reason, res})
			}
			table(cmd.OutOrStdout(), "WHEN\tWHY\tRESULT", rows)
			return nil
		},
	}
}

// keepRunningCmd is `agentctl keep-running`: the boot service.
func keepRunningCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "keep-running",
		Short: "Bring agents back after a reboot: install, remove or check the boot service",
		Long: `A managed agent that crashes is brought back by its own host process. After a
reboot nothing is running, so a small service of your own user (not root) is
installed once. It shows exactly what it writes, asks first, and never uses
sudo. Remove it with "agentctl keep-running uninstall".`,
	}
	c.AddCommand(keepInstallCmd(), keepUninstallCmd(), keepStatusCmd(), keepWatchCmd())
	return c
}

func printRebootPlan(w io.Writer, p *app.RebootPlan) {
	fmt.Fprintf(w, "This sets up the boot service on %s.\n\n", p.OS)
	for _, f := range p.Files {
		fmt.Fprintf(w, "It writes %s:\n", f.Path)
		for _, l := range strings.Split(strings.TrimRight(f.Content, "\n"), "\n") {
			fmt.Fprintln(w, "    "+l)
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintln(w, "It runs, in this order:")
	for _, c := range p.Commands {
		fmt.Fprintln(w, "    "+strings.Join(c, " "))
	}
	if p.Note != "" {
		fmt.Fprintln(w, "\n"+p.Note)
	}
	for _, x := range p.Warnings {
		fmt.Fprintln(w, "! "+x)
	}
	fmt.Fprintln(w, "\nTo remove it again: "+p.Removal)
	fmt.Fprintln(w)
}

func keepInstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "install",
		Short: "Install the boot service (shows what it writes and runs, asks first)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p := app.PlanRebootService()
			if !p.Supported {
				return errors.New("cannot set up the boot service: " + p.Why)
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), p)
			}
			printRebootPlan(cmd.OutOrStdout(), p)
			ok, err := confirm(cmd, "Install it?")
			if err != nil {
				return err
			}
			if !ok {
				fmt.Fprintln(cmd.OutOrStdout(), "Nothing was installed.")
				return nil
			}
			// the workspace the service looks after: this one (a moved folder takes
			// its wishes over) and every known one that still exists
			if a, aerr := openApp(cmd); aerr == nil {
				if n := a.AdoptKeepWishes(); n > 0 {
					fmt.Fprintf(cmd.OutOrStdout(), "Took over the keep-running wishes of %d agent(s) of this moved workspace folder.\n", n)
				}
				a.RegisterKeepWorkspaces()
			}
			res, err := app.InstallRebootService(p)
			if res != nil {
				for _, f := range res.Wrote {
					fmt.Fprintln(cmd.OutOrStdout(), "wrote  "+f)
				}
				for _, r := range res.Ran {
					fmt.Fprintln(cmd.OutOrStdout(), "ran    "+r)
				}
			}
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Done. Agents that were started on this machine come back after a reboot.")
			if res != nil {
				for _, m := range res.Manual {
					fmt.Fprintln(cmd.OutOrStdout(), "\nOne step is left for you (agentctl never runs sudo for you):\n    "+m)
				}
			}
			return nil
		},
	}
}

func keepUninstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: "Remove the boot service",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ran, err := app.RemoveRebootService()
			for _, r := range ran {
				fmt.Fprintln(cmd.OutOrStdout(), r)
			}
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Removed. Agents still restart after a crash while the machine is up.")
			return nil
		},
	}
}

func keepStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Say whether the boot service is installed",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s := app.RebootServiceStatus()
			if g.json {
				return printJSON(cmd.OutOrStdout(), s)
			}
			w := cmd.OutOrStdout()
			if s.Installed {
				fmt.Fprintf(w, "Boot service: installed, active: %s.\n", s.Active)
				if s.Problem != "" {
					fmt.Fprintln(w, "! it found no program to run (it tries again every 5 minutes): "+s.Problem)
				}
				switch {
				case s.Active == "no":
					fmt.Fprintln(w, "! it is installed but not running: run `agentctl keep-running install` again")
				}
				switch {
				case s.ExeFound:
					fmt.Fprintln(w, "Program:", s.Exe)
				case s.Moved:
					fmt.Fprintf(w, "! the program it was installed with (%s) is gone; it finds one at %s. Run `agentctl keep-running install` again to refresh it\n", s.Exe, s.RunsFrom)
				case s.Exe != "":
					fmt.Fprintf(w, "! the program it was installed with (%s) is gone and none was found in the usual places: agents will not come back after a reboot. Run `agentctl keep-running install` again\n", s.Exe)
				}
			} else {
				fmt.Fprintln(w, "Boot service: not installed. After a reboot, agents stay stopped. Run `agentctl keep-running install`.")
			}
			if s.Linger != "" {
				fmt.Fprintln(w, "Linger (runs without a login):", s.Linger)
			}
			fmt.Fprintf(w, "Workspaces it looks after: %d\n", len(s.Workspaces))
			for _, d := range s.Workspaces {
				fmt.Fprintln(w, "  "+d)
			}
			return nil
		},
	}
}

func keepWatchCmd() *cobra.Command {
	var once bool
	var every time.Duration
	c := &cobra.Command{
		Use:    "watch",
		Short:  "Look after the agents of every registered workspace (run by the boot service)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			last := ""
			for {
				probs := app.KeepWatch(ctx, func(dir string) (*app.App, error) { return app.OpenAt(ctx, dir) })
				// a problem is logged when it appears, not every round
				if text := strings.Join(probs, "\n"); text != last {
					last = text
					for _, p := range probs {
						fmt.Fprintln(cmd.ErrOrStderr(), "keep-running: "+p)
					}
				}
				if once {
					return nil
				}
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(every):
				}
			}
		},
	}
	c.Flags().BoolVar(&once, "once", false, "one round, then exit")
	c.Flags().DurationVar(&every, "every", 30*time.Second, "time between rounds")
	return c
}
