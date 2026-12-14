package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
)

const (
	driftInSync     = app.DriftInSync
	driftDrift      = app.DriftDrift
	driftExpired    = app.DriftExpired
	driftIncomplete = app.DriftIncomplete
	driftError      = app.DriftError
)

type driftRow = app.DriftRow

func printDriftRow(w io.Writer, row driftRow) {
	title := row.Agent + " / " + row.Role
	switch row.Status {
	case driftInSync:
		fmt.Fprintf(w, "%s: in sync\n", title)
	case driftExpired:
		fmt.Fprintf(w, "%s: expired (run `agentctl expire`)\n", title)
	case driftIncomplete:
		fmt.Fprintf(w, "%s: incomplete: bind again to finish\n", title)
	case driftError:
		fmt.Fprintf(w, "%s: error: %s\n", title, row.Error)
	default:
		printChanges(w, title+": drift", row.Changes)
	}
}

// runSyncCheck reports drift for every matching binding. It never applies,
// asks or saves. Exit codes: 0 in sync, 2 drift, 1 errors (errors win).
func runSyncCheck(cmd *cobra.Command, a *app.App, st *model.State, role, agent string) error {
	rows, err := a.SyncCheck(role, agent)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if g.json {
		if err := printJSON(out, rows); err != nil {
			return err
		}
	} else {
		for _, row := range rows {
			printDriftRow(out, row)
		}
	}
	var drift, errs int
	for _, row := range rows {
		switch row.Status {
		case driftError:
			errs++
		case driftDrift, driftIncomplete, driftExpired:
			// Expired bindings still hold cloud access until `expire` runs.
			drift++
		}
	}
	if !g.json {
		switch {
		case len(rows) == 0:
			fmt.Fprintln(out, "Nothing to check.")
		case errs == 0 && drift == 0:
			fmt.Fprintln(out, "Everything is in sync.")
		default:
			fmt.Fprintf(out, "%d drifted, %d could not be checked, %d total. Run `agentctl sync` to fix.\n", drift, errs, len(rows))
		}
	}
	switch {
	case errs > 0:
		return &ExitError{Code: 1}
	case drift > 0:
		return &ExitError{Code: 2}
	}
	return nil
}
