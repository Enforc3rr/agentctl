package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// The doctor checks live in internal/app (the TUI runs them too); these
// aliases keep the CLI code and tests short.
type checkResult = app.CheckResult

const (
	docOK   = app.DocOK
	docWarn = app.DocWarn
	docFail = app.DocFail
	docInfo = app.DocInfo
	docSkip = app.DocSkip
)

func checkListener(a *app.App, now time.Time) []checkResult { return app.CheckListener(a, now) }

func doctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check your identity, workspace, modules and runtimes",
		Long: `Prints one line per check: ok, warn or fail, with a hint on how to fix each
warn or fail. Module checks make one cheap authenticated read per module that
is configured or used by a role (AWS: STS GetCallerIdentity; GCP: read the
project's IAM policy; GitHub: GET /app; Kubernetes: a SelfSubjectAccessReview),
10 seconds at most, all at once. Untrusted
workspace plugins are reported, never run. Secrets are never printed.

Exit code: 0 if nothing failed (warnings are fine), 1 if any check failed.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			res := app.RunDoctor(ctx, Version)
			w := cmd.OutOrStdout()
			if g.json {
				if err := printJSON(w, res); err != nil {
					return err
				}
			} else {
				printDoctor(w, res)
			}
			for _, r := range res {
				if r.Status == docFail {
					return &ExitError{Code: 1}
				}
			}
			return nil
		},
	}
}

func printDoctor(w io.Writer, res []checkResult) {
	dim := os.Getenv("NO_COLOR") == "" && isTTY()
	for _, r := range res {
		line := fmt.Sprintf("%-5s %-18s %s", r.Status, r.Check, r.Message)
		if dim && (r.Status == docSkip || r.Status == docInfo) {
			line = "\x1b[2m" + line + "\x1b[0m"
		}
		fmt.Fprintln(w, line)
		if r.Hint != "" {
			fmt.Fprintf(w, "%-5s %-18s fix: %s\n", "", "", r.Hint)
		}
	}
}
