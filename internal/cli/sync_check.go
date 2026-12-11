package cli

import (
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// Drift statuses reported by `sync --check`.
const (
	driftInSync     = "in_sync"
	driftDrift      = "drift"
	driftExpired    = "expired"
	driftIncomplete = "incomplete"
	driftError      = "error"
)

// driftRow is the result for one binding.
type driftRow struct {
	Agent   string          `json:"agent"`
	Role    string          `json:"role"`
	Module  string          `json:"module"`
	Status  string          `json:"status"`
	Changes []module.Change `json:"changes"`
	Error   string          `json:"error,omitempty"`
}

// checkBinding plans one binding without applying or saving anything.
func checkBinding(a *app.App, ag *model.Agent, r *model.Role, b *model.Binding, now time.Time) driftRow {
	row := driftRow{Agent: ag.Name, Role: r.Name, Module: r.Module, Changes: []module.Change{}}
	switch {
	case b.Expired(now):
		row.Status = driftExpired
	case b.Incomplete:
		row.Status = driftIncomplete
	default:
		plan, err := a.PlanBind(ag.Name, r.Name, "")
		if err != nil {
			row.Status, row.Error = driftError, err.Error()
			return row
		}
		for _, c := range plan {
			if hasRealChanges([]module.Change{c}) {
				row.Changes = append(row.Changes, c)
			}
		}
		row.Status = driftInSync
		if len(row.Changes) > 0 {
			row.Status = driftDrift
		}
	}
	return row
}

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
	// A mistyped filter must not turn a CI gate into a silent pass.
	if role != "" {
		if _, err := st.Role(role); err != nil {
			return err
		}
	}
	if agent != "" {
		if _, err := st.Agent(agent); err != nil {
			return err
		}
	}
	rows := []driftRow{}
	now := time.Now()
	for _, b := range st.Bindings {
		r := st.RoleByID(b.RoleID)
		ag := st.AgentByID(b.AgentID)
		if r == nil || ag == nil || (role != "" && r.Name != role) || (agent != "" && ag.Name != agent) {
			continue
		}
		rows = append(rows, checkBinding(a, ag, r, b, now))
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
