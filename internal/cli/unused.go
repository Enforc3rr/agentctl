package cli

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
)

func unusedCmd() *cobra.Command {
	var since string
	c := &cobra.Command{
		Use:   "unused AGENT",
		Short: "Show which granted permissions an agent has not used recently",
		Long: `Least-privilege help: asks each module which permissions of the agent's roles
were used, and lists the unused ones (never used, or last used before --since)
first. Supported for AWS (IAM service last accessed data; needs
iam:GenerateServiceLastAccessedDetails and iam:GetServiceLastAccessedDetails).
Other modules print "not supported". It is a report: the exit code is 0 even
when permissions are unused.`,
		Example: `  agentctl unused reviewer
  agentctl unused reviewer --since 30d --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := parseDuration(since)
			if err != nil {
				return err
			}
			if d <= 0 {
				return fmt.Errorf("--since must be positive")
			}
			if d > 400*24*time.Hour {
				fmt.Fprintln(cmd.ErrOrStderr(), "warning: AWS keeps at most 400 days of access data, so older use can't be seen")
			}
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			reps, err := a.UnusedPermissions(args[0], d)
			if err != nil {
				return err
			}
			if g.json {
				if reps == nil {
					reps = []app.UsageReport{}
				}
				return printJSON(cmd.OutOrStdout(), reps)
			}
			if len(reps) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "%s has no bindings.\n", args[0])
				return nil
			}
			dim := os.Getenv("NO_COLOR") == "" && isTTY()
			for _, r := range reps {
				printUsage(cmd.OutOrStdout(), r, since, dim)
			}
			return nil
		},
	}
	c.Flags().StringVar(&since, "since", "90d", "count a permission as unused when not used within this long (30d, 12h)")
	return c
}

func printUsage(w io.Writer, r app.UsageReport, since string, dim bool) {
	fmt.Fprintf(w, "%s / %s\n", r.Module, r.Role)
	switch {
	case r.Error != "":
		fmt.Fprintf(w, "  error: %s\n\n", r.Error)
		return
	case r.Message != "":
		fmt.Fprintf(w, "  %s\n\n", r.Message)
		return
	}
	var unused, used []app.UsageRow
	for _, row := range r.Rows {
		if row.Unused {
			unused = append(unused, row)
		} else {
			used = append(used, row)
		}
	}
	if len(unused) == 0 {
		fmt.Fprintf(w, "  nothing unused in the last %s\n", since)
	} else {
		fmt.Fprintf(w, "  Unused (not used in the last %s):\n", since)
		for _, row := range unused {
			fmt.Fprintf(w, "    %-12s %s\n", lastUsedText(row), row.Permission)
		}
	}
	if len(used) > 0 {
		var parts []string
		for _, row := range used {
			parts = append(parts, row.Permission+" ("+lastUsedText(row)+")")
		}
		line := "  Used: " + strings.Join(parts, ", ")
		if dim {
			line = "\x1b[2m" + line + "\x1b[0m"
		}
		fmt.Fprintln(w, line)
	}
	if len(r.Suggest) > 0 {
		fmt.Fprintf(w, "  Consider: agentctl role remove %s %s\n", r.Role, strings.Join(r.Suggest, " "))
		fmt.Fprintf(w, "  (this changes the role for every agent bound to it)\n")
	}
	if r.Note != "" {
		fmt.Fprintf(w, "  Note: %s\n", r.Note)
	}
	fmt.Fprintln(w)
}

func lastUsedText(row app.UsageRow) string {
	if row.LastUsed == nil {
		return "never"
	}
	return row.LastUsed.Local().Format(time.DateOnly)
}
