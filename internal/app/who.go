package app

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// HolderAgent is an agent bound to a role that grants a permission.
type HolderAgent struct {
	Name    string `json:"name"`
	ID      string `json:"id"`
	Expiry  string `json:"expiry,omitempty"` // "", "expires in 3h" or "EXPIRED"
	Expired bool   `json:"expired,omitempty"`
	// Incomplete: an apply failed partway, so the agent may hold only part of the role.
	Incomplete bool `json:"incomplete,omitempty"`
}

// PermHolder is a role that grants a permission and the agents bound to it.
// A role whose module cannot list permissions offline has Error set and no
// Matched: it may or may not grant the permission, so callers should say so.
type PermHolder struct {
	Role    string        `json:"role"`
	Module  string        `json:"module"`
	Matched []string      `json:"matched,omitempty"` // the granted ids that matched
	Agents  []HolderAgent `json:"agents"`
	Error   string        `json:"error,omitempty"`
}

// WhoHas finds the roles that grant a permission and the agents bound to
// them, from the saved roles (no cloud API calls; a plugin module runs its
// executable to list a role's permissions). Roles that grant it but have
// no agents are included. Roles whose module is unknown or cannot list its
// permissions (not trusted, plugin failed, no support) come back with Error set. Sorted by module, then role.
func (a *App) WhoHas(query, onlyModule string) ([]PermHolder, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("permission is required")
	}
	if onlyModule != "" {
		if _, err := a.Module(onlyModule); err != nil {
			return nil, err
		}
	}
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	var out []PermHolder
	for _, r := range st.Roles {
		if onlyModule != "" && r.Module != onlyModule {
			continue
		}
		h := PermHolder{Role: r.Name, Module: r.Module, Agents: []HolderAgent{}}
		var ids []string
		m, err := a.Module(r.Module)
		if err == nil {
			if err = whyUnavailable(m); err == nil {
				var ok bool
				if ids, ok, err = module.PermissionIDs(m, r.Spec); err == nil && !ok {
					err = fmt.Errorf("module %s can't list its permissions offline", r.Module)
				}
			}
		}
		if err != nil {
			h.Error = err.Error()
			out = append(out, h)
			continue
		}
		seen := map[string]bool{}
		for _, g := range ids {
			if !seen[g] && permMatches(g, query) {
				seen[g] = true
				h.Matched = append(h.Matched, g)
			}
		}
		if len(h.Matched) == 0 {
			continue
		}
		for _, b := range st.BindingsForRole(r.ID) {
			if ag := st.AgentByID(b.AgentID); ag != nil {
				h.Agents = append(h.Agents, HolderAgent{Name: ag.Name, ID: ag.ID, Expiry: b.ExpiryText(now), Expired: b.Expired(now), Incomplete: b.Incomplete})
			}
		}
		sort.Slice(h.Agents, func(i, j int) bool { return h.Agents[i].Name < h.Agents[j].Name })
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Module != out[j].Module {
			return out[i].Module < out[j].Module
		}
		return out[i].Role < out[j].Role
	})
	return out, nil
}

// permMatches reports whether a granted permission id covers the query,
// ignoring case. They match if equal, or if either one, read as a pattern
// where `*` stands for any run of characters, matches the other taken
// literally. Only `*` is special (GCP ids contain `/`, so no path.Match).
func permMatches(granted, query string) bool {
	g, q := strings.ToLower(granted), strings.ToLower(query)
	return g == q || wildMatch(g, q) || wildMatch(q, g)
}

// wildMatch matches s against pattern, where `*` matches any run of characters.
func wildMatch(pattern, s string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, p := range parts[1 : len(parts)-1] {
		i := strings.Index(s, p)
		if i < 0 {
			return false
		}
		s = s[i+len(p):]
	}
	return strings.HasSuffix(s, last)
}
