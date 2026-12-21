package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

// moduleCommandsCmd is `module commands MODULE`.
func moduleCommandsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "commands MODULE",
		Short: "List the command sets a module lets a managed agent run, with the exact commands",
		Long: `A managed agent at read or edit access has no shell. A module can offer named
sets of commands (for example gcloud compute instances list); you tick the
sets an agent may run with --allow MODULE:SET at 'agent create' or 'launch', or
'agentctl agent commands NAME --allow MODULE:SET'. Anything else is refused.
agentctl runs the commands itself, with no shell, as the agent's own bound role.
A set does not grant cloud permissions: the role must already have them.`,
		Example: `  agentctl module commands gcp
  agentctl module commands gcp --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			sets, err := a.ModuleCommandSets(args[0])
			if err != nil {
				return err
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), sets)
			}
			w := cmd.OutOrStdout()
			for _, s := range sets {
				def := ""
				if s.Default {
					def = "  (default)"
				}
				fmt.Fprintf(w, "%s:%s  %s%s\n", args[0], s.ID, s.Title, def)
				if s.Warning != "" {
					fmt.Fprintf(w, "    ! %s\n", s.Warning)
				}
				for _, c := range s.Commands {
					fmt.Fprintf(w, "    %s\n", c.Line())
				}
			}
			return nil
		},
	}
}

// agentCommandsCmd is `agent commands NAME`.
func agentCommandsCmd() *cobra.Command {
	var allow, remove []string
	c := &cobra.Command{
		Use:   "commands NAME",
		Short: "Show or change the module command sets a managed agent may run",
		Long: `Without flags, lists the agent's command sets and their exact commands. With
--allow or --remove, changes them. The rules are worked out when the agent
starts, so a change takes effect at the next start. At access full the agent
has a shell and sets add nothing. Changes are recorded in the audit log.`,
		Example: `  agentctl agent commands vm-monitor
  agentctl agent commands vm-monitor --allow gcp:read-vms
  agentctl agent commands vm-monitor --remove gcp:start-stop-vms`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if len(allow)+len(remove) > 0 {
				add, err := app.ParseCommandRefs(allow)
				if err != nil {
					return err
				}
				rm, err := app.ParseCommandRefs(remove)
				if err != nil {
					return err
				}
				_, running, err := a.SetAgentCommands(args[0], add, rm)
				if err != nil {
					return err
				}
				if !g.json {
					fmt.Fprintf(w, "Updated the command sets of %s.\n", args[0])
					if running {
						fmt.Fprintf(w, "%s is running: the change takes effect at its next start (agentctl agent stop %s; agentctl agent start %s).\n", args[0], args[0], args[0])
					} else {
						fmt.Fprintln(w, "It takes effect at the next start.")
					}
				}
			}
			info, err := a.AgentCommands(args[0])
			if err != nil {
				return err
			}
			if g.json {
				return printJSON(w, info)
			}
			if info.Note != "" {
				fmt.Fprintln(w, "note: "+info.Note)
			}
			if len(info.Sets) == 0 {
				fmt.Fprintf(w, "%s has no command sets. Add one with `agentctl agent commands %s --allow MODULE:SET` (see `agentctl module commands MODULE`).\n", info.Agent, info.Agent)
				return nil
			}
			for _, s := range info.Sets {
				fmt.Fprintf(w, "%s:%s  %s\n", s.Module, s.ID, transcript.SafeText(s.Title))
				if s.Warning != "" {
					fmt.Fprintf(w, "    ! %s\n", transcript.SafeText(s.Warning))
				}
				if s.Problem != "" {
					fmt.Fprintf(w, "    problem: %s (the next start is refused until this is fixed)\n", s.Problem)
				}
				for _, c := range s.Commands {
					fmt.Fprintf(w, "    %s\n", c)
				}
			}
			return nil
		},
	}
	c.Flags().StringArrayVar(&allow, "allow", nil, "allow a command set, MODULE:SET (repeatable)")
	c.Flags().StringArrayVar(&remove, "remove", nil, "remove a command set, MODULE:SET (repeatable)")
	return c
}

// warnCommands says on stderr what an --allow means for the chosen access.
func warnCommands(w interface{ Write([]byte) (int, error) }, m *model.ManagedSpec) {
	if m == nil || len(m.Commands) == 0 {
		return
	}
	if m.Access == model.AccessFull {
		fmt.Fprintln(w, "note: access full has a shell, so the command sets add nothing; they apply at read and edit access.")
	}
	var ids []string
	for _, c := range m.Commands {
		ids = append(ids, c.String())
	}
	fmt.Fprintf(w, "Allowed commands: %s. Credentials come from the agent's own bound role; a set does not grant cloud permissions. See `agentctl agent commands NAME`.\n", strings.Join(ids, ", "))
}

