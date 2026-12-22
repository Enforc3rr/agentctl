package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

// claudeCmd stores the Claude subscription token that Docker agents of kind
// claude-code sign in with.
func claudeCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "claude",
		Short: "Claude sign-in for claude-code agents in Docker",
		Long: `claude-code agents in Docker cannot use your own login (it is on your machine,
not in the container). They sign in with a token you store here, or with an
Anthropic API key (agentctl provider set anthropic).

Make a token with ` + "`claude setup-token`" + ` (it needs a Claude subscription), then store
it with ` + "`agentctl claude token set`" + `. It is kept in the workspace's encrypted state,
like an API key, and goes only into the container that needs it, in a file that
is read once: never into a log or a command line.`,
	}
	token := &cobra.Command{Use: "token", Short: "The stored Claude subscription token"}
	var stdin bool
	var fromEnv string
	set := &cobra.Command{
		Use:   "set",
		Short: "Store the token (read from stdin or a hidden prompt)",
		Example: `  claude setup-token                       # prints a token after you sign in
  agentctl claude token set                # hidden prompt: paste it
  printf %s "$TOKEN" | agentctl claude token set`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := readKey(cmd, stdin, fromEnv, "Claude token (hidden): ")
			if err != nil {
				return err
			}
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if _, err := a.SetClaudeToken(t); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Stored the Claude token.")
			return nil
		},
	}
	set.Flags().BoolVar(&stdin, "key-stdin", false, "read the token from stdin (the default when stdin is not a terminal)")
	set.Flags().StringVar(&fromEnv, "from-env", "", "read the token from this environment variable")
	token.AddCommand(set, &cobra.Command{
		Use:   "use subscription|apikey",
		Short: "Choose which one agents sign in with when both are stored",
		Long: `When both a Claude token and an Anthropic API key are stored, agentctl asks
once which one Claude Code agents in Docker use, because they are paid by
different people (the token by your Claude plan, the key per use). This sets
that choice without the question.`,
		Args:      cobra.ExactArgs(1),
		ValidArgs: []string{"subscription", "apikey"},
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if err := a.SetClaudeSignIn(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Claude Code agents in Docker now sign in with your %s.\n", map[string]string{"subscription": "Claude subscription", "apikey": "Anthropic API key"}[args[0]])
			return nil
		},
	}, &cobra.Command{
		Use:   "remove",
		Short: "Delete the stored token",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if err := a.RemoveClaudeToken(); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Removed the Claude token.")
			return nil
		},
	}, &cobra.Command{
		Use:   "status",
		Short: "Say whether a token is stored (never any part of it)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			set, err := a.ClaudeTokenSet()
			if err != nil {
				return err
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), map[string]bool{"set": set})
			}
			if set {
				fmt.Fprintln(cmd.OutOrStdout(), "A Claude token is stored.")
			} else {
				fmt.Fprintln(cmd.OutOrStdout(), "No Claude token is stored.")
			}
			return nil
		},
	})
	c.AddCommand(token)
	return c
}
