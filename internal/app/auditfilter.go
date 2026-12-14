package app

import (
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// AuditFilter selects audit entries; zero fields match everything.
type AuditFilter struct {
	Agent  string        // target is the agent or starts with "agent/"
	Action string        // substring of the action, e.g. "bind" or "secret."
	Since  time.Duration // only entries newer than now-Since
	Limit  int           // the last N matching entries (0 = all)
}

// FilterAudit applies f to entries (oldest first, as stored) and keeps order.
func FilterAudit(entries []model.AuditEntry, f AuditFilter, now time.Time) []model.AuditEntry {
	var out []model.AuditEntry
	for _, e := range entries {
		if f.Agent != "" && e.Target != f.Agent && !strings.HasPrefix(e.Target, f.Agent+"/") {
			continue
		}
		if f.Action != "" && !strings.Contains(e.Action, f.Action) {
			continue
		}
		if f.Since > 0 && e.Time.Before(now.Add(-f.Since)) {
			continue
		}
		out = append(out, e)
	}
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[len(out)-f.Limit:]
	}
	return out
}
