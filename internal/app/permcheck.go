package app

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// UnknownPermission is a permission id in a role spec that is not in the
// module's catalogue, with the closest catalogue ids.
type UnknownPermission struct {
	ID          string   `json:"id"`
	Suggestions []string `json:"suggestions,omitempty"`
}

// CheckPermissions compares the permission ids in a role spec with the
// module's catalogue. Modules that do not implement module.PermissionRefs
// (plugins that don't declare `permissions`) are not checked. An error means the catalogue could not be
// loaded: callers should warn and carry on.
func (a *App) CheckPermissions(moduleName string, spec map[string]any) ([]UnknownPermission, error) {
	return a.CheckNewPermissions(moduleName, nil, spec)
}

// CheckNewPermissions is CheckPermissions for an updated spec: ids already
// in old are not checked again, so a role saved earlier (or with --no-check)
// can still be edited. With nothing new to check the catalogue isn't loaded.
func (a *App) CheckNewPermissions(moduleName string, old, spec map[string]any) ([]UnknownPermission, error) {
	m, err := a.Module(moduleName)
	if err != nil {
		return nil, err
	}
	refs, ok := module.AsPermissionRefs(m)
	if !ok {
		return nil, nil
	}
	seen := map[string]bool{}
	if old != nil {
		for _, id := range refs.RolePermissions(old) {
			seen[id] = true
		}
	}
	var ids []string
	for _, id := range refs.RolePermissions(spec) {
		if !seen[id] {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	perms, err := a.Catalog(moduleName, "")
	if err != nil {
		return nil, err
	}
	return checkIDs(moduleName, ids, perms), nil
}

// checkIDs returns the ids that match nothing in the catalogue.
func checkIDs(moduleName string, ids []string, perms []module.Permission) []UnknownPermission {
	fold := moduleName == "aws" // AWS actions and ARNs are not case-sensitive
	var out []UnknownPermission
	for _, id := range ids {
		pool := poolFor(moduleName, id, perms)
		if len(pool) == 0 {
			continue // that part of the catalogue is unavailable: cannot judge
		}
		if matchesAny(id, pool, fold) {
			continue
		}
		out = append(out, UnknownPermission{ID: id, Suggestions: suggest(id, pool)})
	}
	return out
}

// poolFor picks the catalogue entries an id should be found in. A catalogue
// can be partial (AWS lists policies and actions separately; either can fail).
func poolFor(moduleName, id string, perms []module.Permission) []string {
	var out []string
	for _, p := range perms {
		switch {
		case moduleName == "aws" && strings.HasPrefix(id, "arn:") != (p.Kind == "policy"):
			continue
		case moduleName == "kubernetes" && p.Kind != "role":
			continue
		}
		out = append(out, p.ID)
	}
	return out
}

func matchesAny(id string, pool []string, fold bool) bool {
	if strings.ContainsAny(id, "*?") {
		re, err := globRegexp(id, fold)
		if err != nil {
			return false
		}
		for _, p := range pool {
			if re.MatchString(p) {
				return true
			}
		}
		return false
	}
	for _, p := range pool {
		if p == id || (fold && strings.EqualFold(p, id)) {
			return true
		}
	}
	return false
}

// globRegexp turns an IAM-style wildcard (* any run, ? one char) into a regexp.
func globRegexp(glob string, fold bool) (*regexp.Regexp, error) {
	var b strings.Builder
	if fold {
		b.WriteString("(?is)")
	} else {
		b.WriteString("(?s)")
	}
	b.WriteString("^")
	for _, r := range glob {
		switch r {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// suggest returns up to 3 catalogue ids close to id, nearest first.
func suggest(id string, pool []string) []string {
	want := strings.ToLower(id)
	limit := len(want) / 4
	if limit < 2 {
		limit = 2
	}
	type cand struct {
		id string
		d  int
	}
	var cands []cand
	for _, p := range pool {
		lp := strings.ToLower(p)
		d := levenshtein(want, lp)
		if d > limit {
			continue
		}
		// Same service or prefix ("s3:", "roles/storage.") ranks first.
		if i := strings.IndexAny(want, ":/."); i > 0 && strings.HasPrefix(lp, want[:i+1]) {
			d *= 2
		} else {
			d = d*2 + 1
		}
		cands = append(cands, cand{p, d})
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].d != cands[j].d {
			return cands[i].d < cands[j].d
		}
		return cands[i].id < cands[j].id
	})
	var out []string
	for _, c := range cands {
		if len(out) == 3 {
			break
		}
		out = append(out, c.id)
	}
	return out
}

// levenshtein is the edit distance between two strings.
func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}

// Describe formats an unknown permission for an error message.
func (u UnknownPermission) Describe() string {
	if len(u.Suggestions) == 0 {
		return fmt.Sprintf("unknown permission %q", u.ID)
	}
	return fmt.Sprintf("unknown permission %q (did you mean %s?)", u.ID, strings.Join(u.Suggestions, ", "))
}

// CheckAddedPermissions checks the ids that adding them to a role would add
// against the module's catalogue, like `role add`. Modules whose roles cannot
// be edited permission by permission are left to EditRolePermissions to refuse.
func (a *App) CheckAddedPermissions(roleName string, ids []string) ([]UnknownPermission, error) {
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	r, err := st.Role(roleName)
	if err != nil {
		return nil, err
	}
	m, err := a.Module(r.Module)
	if err != nil {
		return nil, err
	}
	ed, ok := module.AsPermissionEditor(m)
	if !ok {
		return nil, nil
	}
	next, err := ed.AddPermissions(r.Spec, ids)
	if err != nil {
		return nil, err
	}
	return a.CheckNewPermissions(r.Module, r.Spec, next)
}
