package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

// warnSchedule says on stderr what a schedule costs.
func warnSchedule(w io.Writer, s *model.Schedule) {
	if s == nil {
		return
	}
	if s.Every != "" {
		if d, err := model.ParseEvery(s.Every); err == nil && d < 15*time.Minute {
			fmt.Fprintf(w, "note: every %s means %d runs a day, and each one uses tokens (or API credit) of the agent's provider.\n", s.Every, int((24*time.Hour)/d))
		}
	}
	fmt.Fprintln(w, "Transcripts of every run are kept in the agent's folder until you delete them (`agentctl agent runs NAME --delete all`).")
}

func levelOrStatus(m transcript.Meta) string { return m.LevelOrStatus() }

func agentScheduleCmd() *cobra.Command {
	var every, at, days, session string
	var pause, resume, off bool
	c := &cobra.Command{
		Use:   "schedule NAME",
		Short: "Show or change how often a managed agent repeats its task",
		Long: `Without flags, shows the schedule. With flags, changes it; a running agent
picks the change up at once. The task (--task at create or launch) is what each
run does. A fresh session (the default) starts a new conversation every run and
never touches the chat session; "same" continues it.`,
		Example: `  agentctl agent schedule vm-monitor
  agentctl agent schedule vm-monitor --every 5m
  agentctl agent schedule report --at 08:30 --days weekdays --session fresh
  agentctl agent schedule vm-monitor --pause
  agentctl agent schedule vm-monitor --off`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			ch := app.ScheduleChange{Pause: pause, Resume: resume, Off: off}
			f := cmd.Flags()
			if f.Changed("every") {
				ch.Every = &every
			}
			if f.Changed("at") {
				ch.At = &at
			}
			if f.Changed("days") {
				ch.Days = &days
			}
			if f.Changed("session") {
				ch.Session = &session
			}
			if pause && resume {
				return errors.New("use --pause or --resume, not both")
			}
			if off && (ch.Every != nil || ch.At != nil || ch.Days != nil || ch.Session != nil || pause || resume) {
				return errors.New("--off cannot be combined with other changes")
			}
			if ch.Every != nil || ch.At != nil || ch.Days != nil || ch.Session != nil || pause || resume || off {
				s, err := a.SetSchedule(args[0], ch)
				if err != nil {
					return err
				}
				if !g.json {
					if s == nil {
						fmt.Fprintf(cmd.OutOrStdout(), "Schedule of %s is off.\n", args[0])
					} else {
						fmt.Fprintf(cmd.OutOrStdout(), "Schedule of %s: %s, session %s.\n", args[0], s.Describe(), s.Session)
						warnSchedule(cmd.ErrOrStderr(), s)
					}
					return nil
				}
			}
			info, err := a.ScheduleInfo(args[0])
			if err != nil {
				return err
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), info)
			}
			w := cmd.OutOrStdout()
			if info.Schedule == nil {
				fmt.Fprintf(w, "%s has no schedule. Add one with `agentctl agent schedule %s --every 5m`.\n", args[0], args[0])
				return nil
			}
			fmt.Fprintf(w, "Schedule   %s\nSession    %s\nTask       %s\n", info.Schedule.Describe(), info.Schedule.Session, transcript.SafeText(oneLine(info.Task, 100)))
			switch {
			case !info.Running:
				fmt.Fprintln(w, "Next run   the agent is not running (scheduled runs happen only while it is started)")
			case info.Schedule.Paused:
				fmt.Fprintln(w, "Next run   paused")
			default:
				fmt.Fprintf(w, "Next run   %s\n", info.Next.Local().Format("2006-01-02 15:04"))
			}
			if info.Last != nil {
				fmt.Fprintf(w, "Last run   %s  %s  %s\n", info.Last.Start.Format("2006-01-02 15:04 UTC"), levelOrStatus(*info.Last), transcript.SafeText(info.Last.Summary))
			}
			return nil
		},
	}
	c.Flags().StringVar(&every, "every", "", "repeat at this interval, 1m to 7d (5m, 1h, 1d)")
	c.Flags().StringVar(&at, "at", "", "repeat at this local time, HH:MM")
	c.Flags().StringVar(&days, "days", "", "with --at: weekdays, e.g. mon,tue or weekdays")
	c.Flags().StringVar(&session, "session", "", "fresh (a new session each run) or same (continue the chat session)")
	c.Flags().BoolVar(&pause, "pause", false, "stop scheduled runs until --resume")
	c.Flags().BoolVar(&resume, "resume", false, "resume a paused schedule")
	c.Flags().BoolVar(&off, "off", false, "remove the schedule")
	return c
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}

func agentRunsCmd() *cobra.Command {
	var del string
	var limit int
	c := &cobra.Command{
		Use:   "runs NAME",
		Short: "List the recorded runs of a managed agent (scheduled, chat and first task)",
		Long: `Every turn an agent takes is recorded with a transcript, kept until you delete
it. --delete RUN removes one run, --delete all removes every run (asks first).`,
		Example: `  agentctl agent runs vm-monitor
  agentctl agent runs vm-monitor --json --limit 50
  agentctl agent runs vm-monitor --delete all`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if del != "" {
				q := fmt.Sprintf("Delete run %s of %s and its transcript?", del, args[0])
				if del == "all" {
					q = fmt.Sprintf("Delete all %d runs of %s and their transcripts? This cannot be undone.", a.CountRuns(args[0]), args[0])
				}
				ok, err := confirm(cmd, q)
				if err != nil || !ok {
					return orAbort(err)
				}
				n, err := a.DeleteRuns(args[0], del)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Deleted %d run(s).\n", n)
				return nil
			}
			runs, err := a.ListRuns(args[0], limit)
			if err != nil {
				return err
			}
			if g.json {
				if runs == nil {
					runs = []transcript.Meta{}
				}
				return printJSON(cmd.OutOrStdout(), runs)
			}
			if len(runs) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No runs yet.")
				return nil
			}
			var rows [][]string
			for _, m := range runs {
				took := "-"
				if d := m.Took(); d > 0 {
					took = d.Round(time.Second).String()
				}
				rows = append(rows, []string{m.ID, m.Kind, m.Start.Format("01-02 15:04"), levelOrStatus(m), took, transcript.FormatTokens(m.Tokens), transcript.SafeText(oneLine(m.Summary, 60))})
			}
			table(cmd.OutOrStdout(), "RUN\tKIND\tSTART (UTC)\tLEVEL\tTOOK\tTOKENS\tRESULT", rows)
			return nil
		},
	}
	c.Flags().StringVar(&del, "delete", "", "delete a run by id, or `all`")
	c.Flags().IntVar(&limit, "limit", 30, "show the newest N runs (0: all)")
	return c
}

func agentRunNowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "run-now NAME",
		Short: "Ask a running agent for one scheduled run, now",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if err := a.RunNow(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Asked %s for a run. See it with `agentctl agent runs %s`.\n", args[0], args[0])
			return nil
		},
	}
}

func agentTranscriptCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "transcript NAME [RUN|last]",
		Short: "Print the transcript of one run",
		Long: `Prints what the agent was asked, what it said, each tool it called with the
output, and its reply. Secrets the agent was given and common token formats were
removed before writing, but transcripts still hold command output: treat them
as sensitive. Control characters are shown escaped.`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			run := "last"
			if len(args) > 1 {
				run = args[1]
			}
			v, err := a.ReadRun(args[0], run)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if g.json {
				// JSON escapes control characters itself.
				return printJSON(w, v)
			}
			printRun(w, v)
			return nil
		},
	}
}

func printRun(w io.Writer, v *app.RunView) {
	m := v.Meta
	fmt.Fprintf(w, "run %s  %s  %s  %s", m.ID, m.Kind, m.Start.Format("2006-01-02 15:04:05 UTC"), levelOrStatus(m))
	if d := m.Took(); d > 0 {
		fmt.Fprintf(w, "  %s", d.Round(time.Second))
	}
	if m.Tokens > 0 {
		fmt.Fprintf(w, "  %s tokens", transcript.FormatTokens(m.Tokens))
	}
	if m.Session != "" {
		fmt.Fprintf(w, "  session %s", transcript.SafeText(oneLine(m.Session, 8)))
	}
	fmt.Fprintln(w)
	for _, e := range v.Events {
		fmt.Fprint(w, "\n", FormatEvent(e))
	}
}

// FormatEvent renders one transcript event as text, control characters escaped.
func FormatEvent(e transcript.Event) string {
	t := transcript.SafeText(e.Text)
	switch e.Type {
	case transcript.EvTool:
		return fmt.Sprintf("tool %s  %s\n", transcript.SafeText(e.Name), t)
	case transcript.EvResult:
		s := indentRun(t)
		if e.Error {
			s = "  (error)\n" + s
		}
		return s
	case transcript.EvDenied:
		return fmt.Sprintf("denied %s  %s\n", transcript.SafeText(e.Name), t)
	default:
		return e.Type + "\n" + t + "\n"
	}
}

func indentRun(s string) string {
	return "  " + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n  ") + "\n"
}
