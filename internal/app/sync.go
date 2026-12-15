package app

import (
	"fmt"
	"reflect"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// Drift statuses reported by `sync --check` and the TUI sync screen.
const (
	DriftInSync     = "in_sync"
	DriftDrift      = "drift"
	DriftExpired    = "expired"
	DriftIncomplete = "incomplete"
	DriftError      = "error"
)

// DriftRow is the result for one binding.
type DriftRow struct {
	Agent   string          `json:"agent"`
	Role    string          `json:"role"`
	Module  string          `json:"module"`
	Status  string          `json:"status"`
	Changes []module.Change `json:"changes"`
	Error   string          `json:"error,omitempty"`
}

// HasRealChanges reports whether a plan does anything (not only noop/keep).
func HasRealChanges(ch []module.Change) bool {
	for _, c := range ch {
		if c.Op != "noop" && c.Op != "keep" {
			return true
		}
	}
	return false
}

// CheckBinding plans one binding without applying or saving anything.
func (a *App) CheckBinding(ag *model.Agent, r *model.Role, b *model.Binding, now time.Time) DriftRow {
	row := DriftRow{Agent: ag.Name, Role: r.Name, Module: r.Module, Changes: []module.Change{}}
	switch {
	case b.Expired(now):
		row.Status = DriftExpired
	case b.Incomplete:
		row.Status = DriftIncomplete
	default:
		plan, err := a.PlanBind(ag.Name, r.Name, "")
		if err != nil {
			row.Status, row.Error = DriftError, err.Error()
			return row
		}
		for _, c := range plan {
			if HasRealChanges([]module.Change{c}) {
				row.Changes = append(row.Changes, c)
			}
		}
		row.Status = DriftInSync
		if len(row.Changes) > 0 {
			row.Status = DriftDrift
		}
	}
	return row
}

// SyncCheck reports drift for every binding matching the (optional) role
// and agent names. A mistyped filter is an error, so a gate never passes silently.
func (a *App) SyncCheck(role, agent string) ([]DriftRow, error) {
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	if role != "" {
		if _, err := st.Role(role); err != nil {
			return nil, err
		}
	}
	if agent != "" {
		if _, err := st.Agent(agent); err != nil {
			return nil, err
		}
	}
	rows := []DriftRow{}
	now := time.Now()
	for _, b := range st.Bindings {
		r := st.RoleByID(b.RoleID)
		ag := st.AgentByID(b.AgentID)
		if r == nil || ag == nil || (role != "" && r.Name != role) || (agent != "" && ag.Name != agent) {
			continue
		}
		rows = append(rows, a.CheckBinding(ag, r, b, now))
	}
	return rows, nil
}

// PlanChangedError is returned by SyncApply when the plan differs from the
// one the user approved; Changes is the new plan, to show before applying.
type PlanChangedError struct{ Changes []module.Change }

func (e *PlanChangedError) Error() string {
	return "the plan changed since you looked at it: review the new plan"
}

func realChanges(ch []module.Change) []module.Change {
	out := []module.Change{}
	for _, c := range ch {
		if HasRealChanges([]module.Change{c}) {
			out = append(out, c)
		}
	}
	return out
}

// SyncApply re-applies one binding so the cloud matches the role's spec, but
// only if the plan is still the one the user approved (approved, as shown by
// CheckBinding). If it differs it applies nothing and returns a
// *PlanChangedError with the new plan. Expired bindings are refused (they
// belong to expire).
func (a *App) SyncApply(agent, role string, approved []module.Change) error {
	st, err := a.Load()
	if err != nil {
		return err
	}
	ag, err := st.Agent(agent)
	if err != nil {
		return err
	}
	r, err := st.Role(role)
	if err != nil {
		return err
	}
	for _, b := range st.BindingsForAgent(ag.ID) {
		if b.RoleID == r.ID && b.Expired(time.Now()) {
			return fmt.Errorf("%s/%s is expired: run expire", agent, role)
		}
	}
	plan, err := a.PlanBind(agent, role, "")
	if err != nil {
		return err
	}
	now := realChanges(plan)
	if !reflect.DeepEqual(now, realChanges(approved)) {
		return &PlanChangedError{Changes: now}
	}
	_, err = a.Bind(agent, role, "")
	return err
}
