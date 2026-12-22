// Package cli wires the agentctl commands with cobra. Entry points: Execute and
// NewRoot; one file per command group (agents.go, roles.go, serve.go, ...).
// Commands parse flags, call package app and print results. They must not hold
// business logic or write state themselves (reads are fine).
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"golang.org/x/term"
	"gopkg.in/yaml.v3"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// Version is set at build time with -ldflags "-X .../cli.Version=v1.2.3".
var Version = "dev"

type globals struct {
	json  bool
	yes   bool
	conns []string // --connection MODULE=NAME
}

var g globals

// TUIFunc starts the TUI; set by main to avoid an import cycle.
var TUIFunc func(*app.App) error

// TUISetupFunc starts the TUI's first-run wizard (no workspace, or no
// identity for it); set by main.
var TUISetupFunc func(app.SetupInfo) error

// Execute runs the CLI.
func Execute() int {
	app.SetInterruptHold(true)
	root := NewRoot()
	if err := root.Execute(); err != nil {
		return exitCode(err)
	}
	return 0
}

// NewRoot builds the command tree.
func NewRoot() *cobra.Command {
	root := &cobra.Command{
		Use:   "agentctl",
		Short: "Manage AI agents, their sandboxes and their cloud permissions",
		Long: `agentctl keeps a registry of AI agents (Claude Code, custom agents, any program
that holds keys), runs each one in its own sandbox (Docker or a local process),
and manages what each agent may do in AWS, GCP, GitHub, Kubernetes and any
plugin module, as reusable roles.

Run with no arguments in a terminal to open the interactive TUI.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       Version,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !isTTY() {
				return cmd.Help()
			}
			return runTUI(cmd)
		},
	}
	root.PersistentFlags().BoolVar(&g.json, "json", false, "print machine-readable JSON")
	root.PersistentFlags().BoolVarP(&g.yes, "yes", "y", false, "answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context")

	root.PersistentFlags().StringArrayVar(&g.conns, "connection", nil, "use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)")

	root.AddCommand(
		initCmd(), keygenCmd(), whoamiCmd(), teamCmd(),
		agentCmd(), agentsAlias(), alertCmd(), roleCmd(), bindCmd(), unbindCmd(), expireCmd(), permsCmd(), whoCmd(), unusedCmd(),
		catalogCmd(), credsCmd(), runCmd(), refreshCmd(), moduleCmd(), orphanCmd(),
		secretCmd(), auditCmd(), configCmd(), syncCmd(), doctorCmd(), assistCmd(), tuiCmd(), serveCmd(), heartbeatCmd(), joinCmd(), agentRunCmd(), agentCredsCmd(), agentToolsCmd(), keepRunningCmd(), providerCmd(), claudeCmd(), launchCmd(), imageCmd(), chatCmd(), inboxCmd(), replyCmd(), versionCmd(),
	)
	return root
}

func runTUI(cmd *cobra.Command) error {
	a, err := openApp(cmd)
	if err != nil {
		// In a terminal, a missing workspace or identity starts the wizard
		// instead of an error. Without one the error stays as it was.
		if wd, werr := os.Getwd(); werr == nil && isTTY() && TUISetupFunc != nil {
			if info, ok := app.DetectSetup(err, wd); ok {
				app.SetInterruptHold(false)
				return TUISetupFunc(info)
			}
		}
		return err
	}
	if TUIFunc == nil {
		return errors.New("TUI not built into this binary")
	}
	app.SetInterruptHold(false) // the TUI owns the terminal
	return TUIFunc(a)
}

func tuiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Open the interactive terminal UI",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return runTUI(cmd) },
	}
}

func versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		Run:   func(cmd *cobra.Command, _ []string) { fmt.Fprintln(cmd.OutOrStdout(), "agentctl", Version) },
	}
}

func openApp(cmd *cobra.Command) (*app.App, error) {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	a, err := app.Open(ctx)
	if err != nil {
		return nil, err
	}
	a.WS.OnWarn = func(m string) { fmt.Fprintln(cmd.ErrOrStderr(), m) }
	a.Notice = func(m string) { fmt.Fprintln(cmd.ErrOrStderr(), m) }
	a.ImageProgress = imageProgressPrinter(cmd.ErrOrStderr())
	a.Version = Version
	for _, kv := range g.conns {
		mod, name, ok := strings.Cut(kv, "=")
		if !ok || mod == "" || name == "" {
			return nil, fmt.Errorf("--connection %q: use MODULE=NAME, for example aws=prod", kv)
		}
		if a.ConnOverride == nil {
			a.ConnOverride = map[string]string{}
		}
		a.ConnOverride[mod] = name
	}
	return a, nil
}

// imageProgressPrinter prints "Setting up the agent image: installing gcloud
// (3 of 9)" to w, once per change of step, so a first start explains the wait.
func imageProgressPrinter(w io.Writer) func(app.ImageProgress) {
	last := ""
	return func(p app.ImageProgress) {
		if t := p.Text(); t != last {
			last = t
			fmt.Fprintln(w, "Setting up the agent image: "+t)
		}
	}
}

// ---------- output helpers ----------

// isTTY reports whether stdin and stdout are terminals (a variable so tests can fake it).
var isTTY = func() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func table(w io.Writer, header string, rows [][]string) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, header)
	for _, r := range rows {
		fmt.Fprintln(tw, strings.Join(r, "\t"))
	}
	tw.Flush()
}

func printChanges(w io.Writer, title string, ch []module.Change) {
	fmt.Fprintln(w, title)
	if len(ch) == 0 {
		fmt.Fprintln(w, "  (no changes)")
		return
	}
	for _, c := range ch {
		sym := map[string]string{"create": "+", "attach": "+", "update": "~", "delete": "-", "detach": "-", "keep": "=", "noop": "="}[c.Op]
		if sym == "" {
			sym = "*"
		}
		line := fmt.Sprintf("  %s %-7s %s", sym, c.Op, c.Resource)
		if c.Detail != "" {
			line += "  (" + c.Detail + ")"
		}
		fmt.Fprintln(w, line)
	}
}

func hasRealChanges(ch []module.Change) bool { return app.HasRealChanges(ch) }

// confirm asks a yes/no question. With --yes it returns true; without a
// terminal it fails so scripts never hang.
func confirm(cmd *cobra.Command, q string) (bool, error) {
	if g.yes {
		return true, nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return false, errors.New("confirmation needed: re-run with --yes")
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "%s [y/N] ", q)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes", nil
}

// choose asks the user to pick one of options (by number or name).
func choose(cmd *cobra.Command, q string, options []string) (string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("%s: no terminal to ask; pass a flag instead", q)
	}
	w := cmd.ErrOrStderr()
	fmt.Fprintln(w, q)
	for i, o := range options {
		fmt.Fprintf(w, "  %d) %s\n", i+1, o)
	}
	fmt.Fprint(w, "> ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	line = strings.TrimSpace(line)
	for i, o := range options {
		if line == fmt.Sprint(i+1) || strings.EqualFold(line, choiceKey(o)) {
			return o, nil
		}
	}
	return "", fmt.Errorf("no valid choice %q", line)
}

// readSpec builds a spec map from --spec-file (YAML/JSON, "-" for stdin) and --set k=v pairs.
func readSpec(file string, sets []string) (map[string]any, error) {
	spec := map[string]any{}
	if file != "" {
		var data []byte
		var err error
		if file == "-" {
			data, err = io.ReadAll(os.Stdin)
		} else {
			data, err = os.ReadFile(file)
		}
		if err != nil {
			return nil, err
		}
		if err := yaml.Unmarshal(data, &spec); err != nil {
			return nil, fmt.Errorf("parse spec: %w", err)
		}
		if spec == nil {
			spec = map[string]any{}
		}
	}
	if err := applySets(spec, sets); err != nil {
		return nil, err
	}
	return app.NormalizeSpec(spec).(map[string]any), nil
}

// applySets applies --set key=value pairs to spec in place. Values parse as
// YAML; dotted keys change one entry of a nested map.
func applySets(spec map[string]any, sets []string) error {
	for _, s := range sets {
		k, v, ok := strings.Cut(s, "=")
		if !ok || k == "" {
			return fmt.Errorf("--set wants key=value, got %q", s)
		}
		// Values parse as YAML so lists and numbers work: --set 'actions=[s3:GetObject]'
		if err := app.SetPath(spec, strings.Split(k, "."), app.ParseSpecValue(v)); err != nil {
			return fmt.Errorf("--set %s: %w", k, err)
		}
	}
	return nil
}

// marshalYAML renders v as YAML with 2-space indentation.
func marshalYAML(v any) []byte {
	var b strings.Builder
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	_ = enc.Encode(v)
	_ = enc.Close()
	return []byte(b.String())
}

// choiceKey is the first word of a menu option without trailing punctuation:
// "keep:   keep them ..." -> "keep".
func choiceKey(o string) string {
	f := strings.Fields(o)
	if len(f) == 0 {
		return ""
	}
	return strings.TrimRight(f[0], ":")
}
