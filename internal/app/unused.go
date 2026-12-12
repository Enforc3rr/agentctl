package app

import (
	"sort"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// UsageRow is one permission in an unused-permissions report.
type UsageRow struct {
	Permission string     `json:"permission"`
	LastUsed   *time.Time `json:"last_used,omitempty"`
	Unused     bool       `json:"unused"` // never used, or last used before the cut-off
	Detail     string     `json:"detail,omitempty"`
}

// UsageReport is the usage of one binding. Rows list the unused permissions
// first. Message says why there are no rows (module not supported), Error
// that the module failed. Suggest holds ids in the role's spec that could be
// removed with `agentctl role remove`.
type UsageReport struct {
	Module  string     `json:"module"`
	Role    string     `json:"role"`
	Rows    []UsageRow `json:"rows,omitempty"`
	Note    string     `json:"note,omitempty"`
	Message string     `json:"message,omitempty"`
	Error   string     `json:"error,omitempty"`
	Suggest []string   `json:"suggest,omitempty"`
}

// UnusedPermissions reports, per binding of the agent, which granted
// permissions were not used within since. A binding that fails is reported,
// it does not fail the call.
func (a *App) UnusedPermissions(agentRef string, since time.Duration) ([]UsageReport, error) {
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	ag, err := st.Agent(agentRef)
	if err != nil {
		return nil, err
	}
	cutoff := time.Now().Add(-since)
	var out []UsageReport
	for _, b := range st.BindingsForAgent(ag.ID) {
		r := st.RoleByID(b.RoleID)
		if r == nil {
			continue
		}
		rep := UsageReport{Module: r.Module, Role: r.Name}
		m, err := a.Module(r.Module)
		if err != nil {
			rep.Error = err.Error()
			out = append(out, rep)
			continue
		}
		ur, ok := m.(module.UsageReporter)
		if !ok {
			rep.Message = "not supported for " + r.Module
			out = append(out, rep)
			continue
		}
		u, err := ur.Usage(a.Env(r.Module, st), module.Target{Agent: ag, Role: r, State: b.State})
		if err != nil {
			rep.Error = err.Error()
			out = append(out, rep)
			continue
		}
		rep.Note = u.Note
		for _, it := range u.Items {
			unused := !it.Used || it.LastUsed == nil || it.LastUsed.Before(cutoff)
			rep.Rows = append(rep.Rows, UsageRow{Permission: it.Permission, LastUsed: it.LastUsed, Unused: unused, Detail: it.Detail})
		}
		sort.SliceStable(rep.Rows, func(i, j int) bool { return rep.Rows[i].Unused && !rep.Rows[j].Unused })
		rep.Suggest = suggestRemovals(m, r.Spec, rep.Rows)
		out = append(out, rep)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Module != out[j].Module {
			return out[i].Module < out[j].Module
		}
		return out[i].Role < out[j].Role
	})
	return out, nil
}

// suggestRemovals lists the permission ids explicitly in the role's spec that
// an unused row covers: the same id, or for a whole service (no ":") an id
// of that service such as s3:* or s3:GetObject. Nothing is invented.
func suggestRemovals(m module.Module, spec map[string]any, rows []UsageRow) []string {
	_, canEdit := m.(module.PermissionEditor)
	refs, hasRefs := m.(module.PermissionRefs)
	if !canEdit || !hasRefs {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, id := range refs.RolePermissions(spec) {
		for _, row := range rows {
			if row.Unused && covers(row.Permission, id) && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out
}

func covers(perm, id string) bool {
	if strings.EqualFold(perm, id) {
		return true
	}
	return !strings.Contains(perm, ":") && strings.HasPrefix(strings.ToLower(id), strings.ToLower(perm)+":")
}
