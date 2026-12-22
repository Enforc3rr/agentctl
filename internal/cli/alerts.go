package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// alertCmd is `agentctl alert`: webhooks and the workspace defaults. Alerts for
// one agent are `agentctl agent alerts NAME`. None of this is on the
// assistant's allowlist: a webhook URL is a credential.
func alertCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "alert",
		Short: "Alerts for scheduled agents: webhooks and the workspace defaults",
		Long: `A scheduled agent ends each run with a level: ok, warning or alert (a run that
failed counts as alert, a run with no level as warning). These commands set
where each level goes: the agent's chat with a mark in the agents list, and
webhooks (Slack, Discord, any URL). Defaults are set here; each agent can
change its own with "agentctl agent alerts NAME". See docs/alerts.md.`,
	}
	c.AddCommand(alertWebhookCmd(), alertDefaultsCmd())
	return c
}

func alertWebhookCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "webhook",
		Short: "Webhooks that receive alerts (the URL is stored encrypted and never shown again)",
	}
	var kind, fromEnv string
	var allowPrivate, urlStdin bool
	add := &cobra.Command{
		Use:   "add NAME --kind slack|discord|generic",
		Short: "Add a webhook (the URL is read from a hidden prompt or stdin, never from arguments)",
		Long: `The URL is a credential: anyone who has it can post to your channel. It is read
from a hidden prompt, or from stdin when stdin is not a terminal, or from an
environment variable (--from-env). It is stored in the encrypted state and is
never shown again, written to a log or put in an error, and an agent never
sees it. https only; a webhook that must reach a private address
(an internal chat server) needs --allow-private. Adding a name that exists
replaces its URL.`,
		Example: `  agentctl alert webhook add slack-ops --kind slack          # hidden prompt
  printf %s "$URL" | agentctl alert webhook add ops --kind discord
  agentctl alert webhook add pager --kind generic --from-env PAGER_URL`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if kind == "" {
				return errors.New("--kind is required: slack, discord or generic")
			}
			u, err := readWebhookURL(cmd, urlStdin, fromEnv)
			if err != nil {
				return err
			}
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			replaced, err := a.AddWebhook(args[0], kind, u, allowPrivate)
			if err != nil {
				return err
			}
			verb := "Added"
			if replaced {
				verb = "Replaced"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s webhook %s (%s). Send a test message with `agentctl alert webhook test %s`.\n", verb, args[0], kind, args[0])
			return nil
		},
	}
	add.Flags().StringVar(&kind, "kind", "", "slack, discord or generic (a JSON POST)")
	add.Flags().BoolVar(&allowPrivate, "allow-private", false, "let this webhook reach a private, loopback or link-local address")
	add.Flags().BoolVar(&urlStdin, "url-stdin", false, "read the URL from stdin (the default when stdin is not a terminal)")
	add.Flags().StringVar(&fromEnv, "from-env", "", "read the URL from this environment variable")

	list := &cobra.Command{
		Use:   "list",
		Short: "List webhooks, who uses them and how the last delivery went (never the URL)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			ws, err := a.Webhooks()
			if err != nil {
				return err
			}
			if g.json {
				if ws == nil {
					ws = []app.WebhookInfo{}
				}
				return printJSON(cmd.OutOrStdout(), ws)
			}
			if len(ws) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No webhooks. Add one with `agentctl alert webhook add NAME --kind slack`.")
				return nil
			}
			var rows [][]string
			for _, w := range ws {
				var users []string
				if w.Defaults {
					users = append(users, "defaults")
				}
				users = append(users, w.UsedBy...)
				u := strings.Join(users, ", ")
				if u == "" {
					u = "-"
				}
				rows = append(rows, []string{w.Name, w.Kind, u, webhookStatusText(w)})
			}
			table(cmd.OutOrStdout(), "NAME\tKIND\tUSED BY\tLAST DELIVERY", rows)
			return nil
		},
	}

	remove := &cobra.Command{
		Use:   "remove NAME",
		Short: "Remove a webhook and its URL (asks first when agents use it)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			err = a.RemoveWebhook(args[0], false)
			var inUse *app.WebhookInUse
			if errors.As(err, &inUse) {
				ok, cerr := confirm(cmd, inUse.Error()+". Remove it anyway?")
				if cerr != nil {
					return cerr
				}
				if !ok {
					return errors.New("cancelled")
				}
				err = a.RemoveWebhook(args[0], true)
			}
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed webhook %s.\n", args[0])
			return nil
		},
	}

	test := &cobra.Command{
		Use:   "test NAME",
		Short: `Send "agentctl test alert" to a webhook`,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 3*time.Minute)
			defer cancel()
			if err := a.TestWebhook(ctx, args[0]); err != nil {
				return fmt.Errorf("the test message to %s failed: %w", args[0], err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Sent a test message to %s.\n", args[0])
			return nil
		},
	}
	c.AddCommand(add, list, remove, test)
	return c
}

func webhookStatusText(w app.WebhookInfo) string {
	switch {
	case !w.URLSet:
		return "no URL stored"
	case w.Status == nil:
		return "not used yet"
	case w.Status.OK:
		return "ok " + w.Status.Time.Local().Format("2006-01-02 15:04")
	}
	return "failed " + w.Status.Time.Local().Format("2006-01-02 15:04") + ": " + w.Status.Error
}

// readWebhookURL reads the URL from the environment, a hidden prompt or stdin.
// It is never an argument: arguments show in `ps`.
func readWebhookURL(cmd *cobra.Command, urlStdin bool, fromEnv string) (string, error) {
	if fromEnv != "" {
		if urlStdin {
			return "", errors.New("use --from-env or --url-stdin, not both")
		}
		v := strings.TrimSpace(os.Getenv(fromEnv))
		if v == "" {
			return "", fmt.Errorf("environment variable %s is empty or not set", fromEnv)
		}
		return v, nil
	}
	in := cmd.InOrStdin()
	if f, ok := in.(*os.File); ok && !urlStdin && term.IsTerminal(int(f.Fd())) {
		fmt.Fprint(cmd.ErrOrStderr(), "Webhook URL (hidden): ")
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(cmd.ErrOrStderr())
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
	b, err := io.ReadAll(io.LimitReader(in, 8<<10))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// routeFlags adds --ok, --warning, --alert and --remind and turns what was
// given into a RuleChange.
type routeFlags struct{ ok, warning, alert, remind string }

func (r *routeFlags) add(c *cobra.Command, what string) {
	c.Flags().StringVar(&r.ok, "ok", "", "where an ok run goes "+what+": chat, webhook names (comma separated), none, or inherit")
	c.Flags().StringVar(&r.warning, "warning", "", "where a warning goes (a run with no level counts as a warning)")
	c.Flags().StringVar(&r.alert, "alert", "", "where an alert goes (a failed run counts as an alert)")
	c.Flags().StringVar(&r.remind, "remind", "", "repeat a persisting warning or alert at most this often (6h, 1d), 0 for never, inherit to use the default")
}

func (r *routeFlags) change(cmd *cobra.Command) (app.RuleChange, bool, error) {
	ch := app.RuleChange{Routes: map[string]*model.AlertRoute{}}
	changed := false
	for _, x := range []struct{ flag, level, val string }{{"ok", "ok", r.ok}, {"warning", "warning", r.warning}, {"alert", "alert", r.alert}} {
		if !cmd.Flags().Changed(x.flag) {
			continue
		}
		rt, _, err := app.ParseRoute(x.val)
		if err != nil {
			return ch, false, fmt.Errorf("--%s: %w", x.flag, err)
		}
		ch.Routes[x.level] = rt // nil clears: the level inherits
		changed = true
	}
	if cmd.Flags().Changed("remind") {
		v := strings.TrimSpace(r.remind)
		if strings.EqualFold(v, "inherit") || strings.EqualFold(v, "default") {
			v = ""
		} else if _, err := model.ParseRemind(v); err != nil {
			return ch, false, err
		}
		ch.Remind = &v
		changed = true
	}
	return ch, changed, nil
}

func alertDefaultsCmd() *cobra.Command {
	var rf routeFlags
	var reset bool
	c := &cobra.Command{
		Use:   "defaults",
		Short: "Show or change where each level goes, for agents that set nothing of their own",
		Long: `Without flags, shows the defaults. A route is chat (a message in the agent's chat
and the mark in the agents list), webhook names, both separated by a comma,
or none (the transcript only). Built in: ok none; warning chat; alert chat.`,
		Example: `  agentctl alert defaults
  agentctl alert defaults --alert chat,slack-ops
  agentctl alert defaults --warning chat --remind 12h`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			ch, changed, err := rf.change(cmd)
			if err != nil {
				return err
			}
			if reset {
				ch.Reset, changed = true, true
			}
			if changed {
				if err := a.SetAlertDefaults(ch); err != nil {
					return err
				}
			}
			st, err := a.Load()
			if err != nil {
				return err
			}
			v := app.RulesFor(st, nil)
			if g.json {
				return printJSON(cmd.OutOrStdout(), v)
			}
			if changed {
				fmt.Fprintln(cmd.OutOrStdout(), "Saved.")
			}
			printRules(cmd.OutOrStdout(), v)
			return nil
		},
	}
	rf.add(c, "by default")
	c.Flags().BoolVar(&reset, "reset", false, "go back to the built-in defaults")
	return c
}

func printRules(w io.Writer, v app.AlertRulesView) {
	for _, l := range v.Levels {
		fmt.Fprintf(w, "  %-8s %s", l.Level, l.Text)
		if l.Source != "built-in" {
			fmt.Fprintf(w, "  (%s)", l.Source)
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintf(w, "  remind   %s\n", v.Remind)
	for _, m := range v.Missing {
		fmt.Fprintf(w, "  ! the rules name webhook %s, which does not exist\n", m)
	}
}

// agentAlertsCmd is `agentctl agent alerts NAME`.
func agentAlertsCmd() *cobra.Command {
	var rf routeFlags
	var ack, reset bool
	c := &cobra.Command{
		Use:   "alerts NAME",
		Short: "Show or change where an agent's alerts go; --ack clears its mark",
		Long: `Without flags, shows the rules in force for the agent and how its last alert
went. Flags set the agent's own rules; a level it does not set follows the
workspace defaults ("agentctl alert defaults"). --ack marks the agent's runs as
seen, which clears the mark in the agents list.`,
		Example: `  agentctl agent alerts vm-monitor
  agentctl agent alerts vm-monitor --alert chat,slack-ops --warning chat --remind 6h
  agentctl agent alerts vm-monitor --warning inherit
  agentctl agent alerts vm-monitor --ack`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			ch, changed, err := rf.change(cmd)
			if err != nil {
				return err
			}
			if reset {
				ch.Reset, changed = true, true
			}
			if changed {
				if err := a.SetAgentAlerts(args[0], ch); err != nil {
					return err
				}
			}
			if ack {
				if err := a.AckAlerts(args[0]); err != nil {
					return err
				}
			}
			st, err := a.Load()
			if err != nil {
				return err
			}
			ag, err := st.Agent(args[0])
			if err != nil {
				return err
			}
			if ag.Managed == nil {
				return fmt.Errorf("agent %s is not a managed agent: alerts belong to scheduled, launched agents", ag.Name)
			}
			v := app.RulesFor(st, ag)
			status := a.AlertStatusOf(st, ag)
			if g.json {
				return printJSON(cmd.OutOrStdout(), map[string]any{"rules": v, "status": status})
			}
			w := cmd.OutOrStdout()
			if changed {
				fmt.Fprintf(w, "Saved the alert rules of %s.\n", ag.Name)
			}
			if ack {
				fmt.Fprintf(w, "Marked the runs of %s as seen.\n", ag.Name)
			}
			if changed || ack {
				return nil
			}
			fmt.Fprintf(w, "Alerts for %s", ag.Name)
			if !v.Own {
				fmt.Fprint(w, " (no rules of its own: the defaults)")
			}
			fmt.Fprintln(w)
			printRules(w, v)
			if status != nil {
				if status.Last != nil {
					fmt.Fprintf(w, "  last     %s (%s) to %s, %s\n", status.Last.Act, status.Last.Level, status.Last.To, status.Last.Time.Local().Format("2006-01-02 15:04"))
				}
				for n, s := range status.Webhooks {
					fmt.Fprintf(w, "  ! webhook %s is failing since %s: %s\n", n, s.Time.Local().Format("15:04"), s.Error)
				}
				if status.Muted {
					fmt.Fprintln(w, "  ! muted: this agent sent more than 10 alerts in an hour; the rest are held back")
				}
			}
			return nil
		},
	}
	rf.add(c, "for this agent")
	c.Flags().BoolVar(&ack, "ack", false, "mark the agent's runs as seen (clears the mark in the agents list)")
	c.Flags().BoolVar(&reset, "reset", false, "remove the agent's own rules: it follows the defaults")
	return c
}
