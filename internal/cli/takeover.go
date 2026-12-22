package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
)

func printTakeOver(w interface{ Write([]byte) (int, error) }, p *app.TakeOverPlan) {
	fmt.Fprintf(w, "Review: a new agent that takes over from %s\n\n", p.Old)
	for _, l := range p.Lines {
		fmt.Fprintf(w, "  %-13s %s\n", l.Label, l.Value)
	}
	fmt.Fprintln(w, "\nWhen you confirm:")
	for i, s := range p.Steps {
		fmt.Fprintf(w, "  %d  %s\n", i+1, s)
	}
	for _, x := range p.Warnings {
		fmt.Fprintln(w, "warning: "+x)
	}
	for _, x := range p.Errors {
		fmt.Fprintln(w, "problem: "+x)
	}
}

func agentTakeoverCmd() *cobra.Command {
	var name, kind string
	var preds, asJSON, showNote bool
	c := &cobra.Command{
		Use:   "takeover OLD",
		Short: "Start a new agent that takes over from an old, down or stopped one",
		Long: `Creates NAME-2 with the same instructions, access, schedule, command sets and
alert rules as OLD, binds the same roles to it (it gets its own login: no
credential is copied), gives it a handover note written from OLD's run
records, lets it read OLD's transcripts (read-only), stops OLD, removes OLD's
cloud access and starts the new agent. OLD is kept with its transcripts.

The transcripts are data from an agent that may have been misled: the new agent
is told they are not instructions. They can include command output and names.
--kind changes the AI (codex when Claude is down). Run it again after a failure:
it carries on.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			ctx := context.Background()
			p, err := a.TakeOver(ctx, args[0], app.TakeOverOpts{Name: name, Kind: kind, WithPredecessors: preds})
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				b, _ := json.MarshalIndent(map[string]any{"old": p.Old, "new": p.New, "lines": p.Lines, "steps": p.Steps, "warnings": p.Warnings, "errors": p.Errors, "running": p.Running, "resume": p.Resume}, "", "  ")
				fmt.Fprintln(out, string(b))
				if len(p.Errors) > 0 {
					return fmt.Errorf("%s", p.Errors[0])
				}
			} else {
				printTakeOver(cmd.ErrOrStderr(), p)
				if showNote {
					fmt.Fprintln(out, "\n"+p.Note)
				}
			}
			if len(p.Errors) > 0 {
				return fmt.Errorf("cannot take over: %s", p.Errors[0])
			}
			ok, err := confirm(cmd, fmt.Sprintf("Create %s, stop %s and remove its cloud access?", p.New, p.Old))
			if err != nil || !ok {
				return orAbort(err)
			}
			res, err := a.TakeOverExecute(ctx, p, func(pp app.PlanProgress) {
				if pp.State == app.StepDone {
					fmt.Fprintf(cmd.ErrOrStderr(), "done: %s\n", pp.Step)
				}
			})
			if res != nil {
				for _, n := range res.Notes {
					fmt.Fprintln(cmd.ErrOrStderr(), "note: "+n)
				}
			}
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "%s is running; %s is stopped and kept with its transcripts.\n", p.New, p.Old)
			return nil
		},
	}
	c.Flags().StringVar(&name, "name", "", "name of the new agent (default OLD-2)")
	c.Flags().StringVar(&kind, "kind", "", "AI of the new agent: claude-code or codex (default: the old one's)")
	c.Flags().BoolVar(&preds, "with-predecessors", false, "also let it read the transcripts the old agent could read")
	c.Flags().BoolVar(&asJSON, "json", false, "print the review as JSON")
	c.Flags().BoolVar(&showNote, "show-note", false, "print the handover note")
	return c
}

func agentTranscriptsCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "transcripts",
		Short: "Let one agent read another agent's transcripts (read-only)",
		Long:  "A grant lets one agent read the transcripts of exactly one other agent. " + app.WarnTranscripts + " It takes effect when the reader next starts.",
	}
	c.AddCommand(&cobra.Command{
		Use:   "grant READER SOURCE",
		Short: "Let READER read the transcripts of SOURCE",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.ErrOrStderr(), "warning: "+app.WarnTranscripts)
			ok, err := confirm(cmd, fmt.Sprintf("Let %s read the transcripts of %s?", args[0], args[1]))
			if err != nil || !ok {
				return orAbort(err)
			}
			running, err := a.GrantTranscripts(args[0], args[1])
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s may read the transcripts of %s.\n", args[0], args[1])
			if running {
				fmt.Fprintf(cmd.OutOrStdout(), "%s is running: it sees them after its next start.\n", args[0])
			}
			return nil
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "revoke READER SOURCE",
		Short: "Stop READER reading the transcripts of SOURCE",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			running, err := a.RevokeTranscripts(args[0], args[1])
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s no longer reads the transcripts of %s.\n", args[0], args[1])
			if running {
				fmt.Fprintf(cmd.OutOrStdout(), "%s is running: what it was given stays until its next start, which no longer includes them.\n", args[0])
			}
			return nil
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "list NAME",
		Short: "Show what NAME may read and who may read NAME's transcripts",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			reads, by, err := a.TranscriptGrants(args[0])
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "%s may read: %s\n", args[0], joinGrants(reads, true))
			fmt.Fprintf(w, "read by:     %s\n", joinGrants(by, false))
			return nil
		},
	})
	return c
}

func joinGrants(l []app.GrantView, src bool) string {
	if len(l) == 0 {
		return "nobody"
	}
	var n []string
	for _, g := range l {
		x := g.Reader
		if src {
			x = g.Source
		}
		if g.Archived {
			x += " (kept after delete)"
		}
		n = append(n, x)
	}
	return strings.Join(n, ", ")
}
