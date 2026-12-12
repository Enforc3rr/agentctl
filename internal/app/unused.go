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
		ur, ok := module.AsUsageReporter(m)
		if !ok {
			rep.Message = "not supported for " + r.Module
			if err := whyUnavailable(m); err != nil {
				rep.Message = err.Error()
			}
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
		rep.Note = joinNotes(rep.Note, a.reviewSuggestion(&rep, m, r.Spec, ag.Name, b.CreatedAt, cutoff))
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

// reviewSuggestion withdraws suggestions that would mislead and says why:
// a binding younger than --since hasn't had the chance to use everything; a
// suggestion covering the whole role means the agent doesn't need the role
// (and the role may be shared, so unbind rather than empty it); and unused
// permissions that no id in the spec covers come from grants that can't be
// trimmed one by one, such as managed policies.
func (a *App) reviewSuggestion(rep *UsageReport, m module.Module, spec map[string]any, agent string, bound, cutoff time.Time) string {
	var notes []string
	unused := 0
	for _, row := range rep.Rows {
		if row.Unused {
			unused++
		}
	}
	if unused == 0 {
		return ""
	}
	if bound.After(cutoff) {
		rep.Suggest = nil
		return "bound " + bound.UTC().Format("2006-01-02") + ", within the --since window: unused permissions may just not have been needed yet, so no removals are suggested"
	}
	if refs, ok := module.AsPermissionRefs(m); ok && len(rep.Suggest) > 0 && len(rep.Suggest) == len(refs.RolePermissions(spec)) {
		rep.Suggest = nil
		notes = append(notes, "nothing in this role was used: consider `agentctl unbind "+agent+" "+rep.Role+"` instead of emptying a role other agents may share")
	}
	covered := 0
	for _, row := range rep.Rows {
		if !row.Unused {
			continue
		}
		for _, id := range rep.Suggest {
			if covers(row.Permission, id) || covers(id, row.Permission) {
				covered++
				break
			}
		}
	}
	if len(rep.Suggest) > 0 && covered < unused {
		notes = append(notes, "some unused permissions come from grants that can't be trimmed one by one (e.g. managed policies): replace those with explicit actions to narrow them")
	} else if _, canEdit := module.AsPermissionEditor(m); canEdit && len(rep.Suggest) == 0 && len(notes) == 0 {
		notes = append(notes, "the unused permissions come from grants that can't be trimmed one by one (e.g. managed policies): replace those with explicit actions to narrow them")
	}
	return strings.Join(notes, "; ")
}

func joinNotes(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "; " + b
}

// suggestRemovals lists the permission ids explicitly in the role's spec that
// an unused row covers: the same id, or for a whole service (no ":") an id
// of that service such as s3:* or s3:GetObject. Nothing is invented.
func suggestRemovals(m module.Module, spec map[string]any, rows []UsageRow) []string {
	_, canEdit := module.AsPermissionEditor(m)
	refs, hasRefs := module.AsPermissionRefs(m)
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
