package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// connectionCmds are the module connections, connect, disconnect and default
// commands. What a module offers to connect is the module's own: the CLI
// only renders its connect step and passes the answers back.
func connectionCmds() []*cobra.Command {
	list := &cobra.Command{
		Use:   "connections MODULE",
		Short: "List a module's connections; the default on this machine is marked",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			conns, err := a.Connections(args[0])
			if err != nil {
				return err
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), conns)
			}
			if len(conns) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "%s has no connections. Add one: agentctl module connect %s\n", args[0], args[0])
				return nil
			}
			var rows [][]string
			for _, c := range conns {
				star := " "
				if c.Default {
					star = "★"
				}
				rows = append(rows, []string{star, c.Name, c.Label, c.Detail})
			}
			table(cmd.OutOrStdout(), " \tNAME\tLABEL\tMANAGED BY", rows)
			return nil
		},
	}

	var picks, consent, manual []string
	var verbose bool
	connect := &cobra.Command{
		Use:   "connect MODULE",
		Short: "Connect an account, cluster or project to a module",
		Long: `Shows what the module found on this machine and connects the ones you pick.
Each pick is checked first (for AWS, STS must report the profile's account).
Interactively you tick from a numbered list; in scripts use --pick ID[=NAME]
(repeatable) or --manual KEY=VALUE for an entry the module did not find.
A candidate that runs a program or a login needs --consent ID: --yes never
implies it.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			return runConnect(cmd, a, args[0], picks, manual, consent, verbose)
		},
	}
	connect.Flags().StringArrayVar(&picks, "pick", nil, "candidate ID or ID=NAME to connect (repeatable)")
	connect.Flags().StringArrayVar(&consent, "consent", nil, "candidate ID that may run a program or a login to be checked (repeatable)")
	connect.Flags().BoolVar(&verbose, "verbose", false, "print the full error of a failed check")
	connect.Flags().StringArrayVar(&manual, "manual", nil, "KEY=VALUE of the module's manual form (repeatable)")

	disconnect := &cobra.Command{
		Use:   "disconnect MODULE CONNECTION",
		Short: "Remove a connection (refused while a role uses it)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if roles, err := a.RolesPinning(args[0], args[1]); err == nil && len(roles) > 0 {
				return fmt.Errorf("%s connection %s is used by role %s: change or delete them first", args[0], args[1], strings.Join(roles, ", "))
			}
			ok, err := confirm(cmd, fmt.Sprintf("Disconnect %s from %s?", args[1], args[0]))
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("cancelled")
			}
			if err := a.Disconnect(args[0], args[1]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Disconnected %s from %s.\n", args[1], args[0])
			return nil
		},
	}

	var clear bool
	def := &cobra.Command{
		Use:   "default MODULE [CONNECTION]",
		Short: "Show or set the connection used when nothing names another (this machine only)",
		Long: `The default is stored per machine and per workspace, never in agentctl.yaml.
The AI panel, the TUI and the CLI all use it when nothing names a connection.
A role created without a connection is pinned to it.`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			switch {
			case clear:
				if len(args) > 1 {
					return errors.New("--clear takes no connection name")
				}
				if err := a.ClearDefaultConnection(args[0]); err != nil {
					return err
				}
				fmt.Fprintf(w, "Cleared the default %s connection on this machine.\n", args[0])
			case len(args) == 2:
				if err := a.SetDefaultConnection(args[0], args[1]); err != nil {
					return err
				}
				fmt.Fprintf(w, "Default %s connection on this machine: %s\n", args[0], args[1])
			default:
				d, err := a.DefaultConnection(args[0])
				if err != nil {
					return err
				}
				if g.json {
					return printJSON(w, map[string]string{"module": args[0], "default": d})
				}
				if d == "" {
					fmt.Fprintf(w, "No default %s connection on this machine. Set one: agentctl module default %s NAME\n", args[0], args[0])
				} else {
					fmt.Fprintf(w, "%s: %s\n", args[0], d)
				}
			}
			return nil
		},
	}
	def.Flags().BoolVar(&clear, "clear", false, "forget the default")
	return []*cobra.Command{list, connect, disconnect, def}
}

func runConnect(cmd *cobra.Command, a *app.App, mod string, picks, manual, consent []string, verbose bool) error {
	w := cmd.OutOrStdout()
	if !a.HasConnections(mod) {
		return fmt.Errorf("module %s has no connections", mod)
	}
	step, err := a.ConnectStep(mod)
	if err != nil {
		return err
	}
	pickMap := map[string]string{}
	var manualMap map[string]any
	if len(picks) > 0 || len(manual) > 0 {
		sug := map[string]string{}
		for _, c := range step.Candidates {
			sug[c.ID] = c.Name
		}
		for _, p := range picks {
			id, name, _ := strings.Cut(p, "=")
			if name == "" {
				name = sug[id]
			}
			if name == "" {
				name = id
			}
			pickMap[id] = name
		}
		if len(manual) > 0 {
			manualMap = map[string]any{}
			for _, kv := range manual {
				k, v, ok := strings.Cut(kv, "=")
				if !ok {
					return fmt.Errorf("--manual %q: use KEY=VALUE", kv)
				}
				manualMap[k] = v
			}
		}
	} else {
		if !isTTY() {
			return errors.New("nothing to ask on a non-terminal: pass --pick ID[=NAME] (see `agentctl module connect " + mod + "` in a terminal for the list)")
		}
		in := bufio.NewReader(cmd.InOrStdin())
		pickMap, manualMap, consent, err = askConnect(in, w, step)
		if err != nil {
			return err
		}
	}
	res, err := a.Connect(mod, pickMap, manualMap, consent)
	if err != nil {
		var fe *module.FriendlyError
		if verbose && errors.As(err, &fe) {
			fmt.Fprintf(cmd.ErrOrStderr(), "detail: %s\n", fe.Detail())
		}
		return err
	}
	for _, l := range res.Checked {
		fmt.Fprintf(w, "✓ %s\n", l)
	}
	fmt.Fprintf(w, "Connected %s to %s. Make one the default: agentctl module default %s NAME\n", strings.Join(res.Names, ", "), mod, mod)
	return nil
}

// askConnect renders the module's connect step as a numbered list.
func askConnect(in *bufio.Reader, w io.Writer, step *module.ConnectStep) (map[string]string, map[string]any, []string, error) {
	fmt.Fprintln(w, step.Title)
	if step.Hint != "" {
		fmt.Fprintln(w, step.Hint)
	}
	fmt.Fprintf(w, "\n     %s\n", strings.Join(step.Headers, "  |  "))
	for i, c := range step.Candidates {
		mark := ""
		switch {
		case c.Connected:
			mark = "  (connected)"
		case c.Consent:
			mark = "  (runs a program or login: asks first)"
		}
		fmt.Fprintf(w, "%3d) %s%s\n", i+1, strings.Join(c.Columns, "  |  "), mark)
		if c.Warning != "" {
			fmt.Fprintf(w, "       ! %s\n", c.Warning)
		}
	}
	if step.ManualLabel != "" {
		fmt.Fprintf(w, "  m) %s\n", step.ManualLabel)
	}
	if step.Note != "" {
		fmt.Fprintf(w, "\n%s\n", step.Note)
	}
	fmt.Fprint(w, "\nNumbers to connect, comma separated (enter to cancel): ")
	line := readLine(in)
	if line == "" {
		return nil, nil, nil, errors.New("cancelled")
	}
	if strings.EqualFold(line, "m") && step.ManualLabel != "" {
		man := map[string]any{}
		for _, f := range step.Manual {
			fmt.Fprintf(w, "%s (%s): ", f.Name, f.Description)
			man[f.Name] = readLine(in)
		}
		return nil, man, nil, nil
	}
	picks := map[string]string{}
	var consent []string
	var idx []int
	for _, p := range strings.Split(line, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n < 1 || n > len(step.Candidates) {
			return nil, nil, nil, fmt.Errorf("%q is not in the list", strings.TrimSpace(p))
		}
		idx = append(idx, n-1)
	}
	sort.Ints(idx)
	for _, i := range idx {
		c := step.Candidates[i]
		if c.Connected {
			return nil, nil, nil, fmt.Errorf("%s is already connected", c.ID)
		}
		if c.Consent {
			fmt.Fprintf(w, "Checking %s runs a program or a login. Allow it? [y/N] ", c.ID)
			if !yes(readLine(in)) {
				return nil, nil, nil, fmt.Errorf("%s needs your consent: not connected", c.ID)
			}
			consent = append(consent, c.ID)
		}
		def := c.Name
		if def == "" {
			def = c.ID
		}
		fmt.Fprintf(w, "Name for %s [%s]: ", c.ID, def)
		name := readLine(in)
		if name == "" {
			name = def
		}
		picks[c.ID] = name
	}
	return picks, nil, consent, nil
}
