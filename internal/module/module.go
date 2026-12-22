// Package module defines the provider interface every permission module
// implements (Module: Info, ValidateRole, Catalog, Bind, Unbind, Credentials,
// Effective), the optional interfaces (Checker, PermissionRefs,
// PermissionEditor, UsageReporter), the built-in registry (Register, Builtin)
// and the JSON-protocol bridge to external plugins (External, external.go).
// It must not import app, cli or any concrete module.
package module

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// Env is what a module gets on every call.
type Env struct {
	Ctx      context.Context
	Config   map[string]any                    // modules.<name> from agentctl.yaml
	Secret   func(name string) (string, error) // reads a secret from the encrypted state
	CacheDir string                            // per-module cache folder, created by the host
	// Connection is the connection to use when the operation names none: the
	// explicit choice, else this machine's default, else the only one (see
	// connect.go). Empty for a module without connections.
	Connection string
	// Fresh asks a module not to use what it remembered about this machine
	// (set when the choice is about to be acted on, not just shown).
	Fresh bool
}

// Field documents one key of a role spec or module config.
type Field struct {
	Name        string `json:"name"`
	Type        string `json:"type"` // string | []string | map | int | bool
	Required    bool   `json:"required,omitempty"`
	Description string `json:"description"`
	Example     string `json:"example,omitempty"`
}

// Info describes a module.
type Info struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Config      []Field `json:"config"`
	RoleSpec    []Field `json:"role_spec"`
	External    bool    `json:"external,omitempty"`
	Path        string  `json:"path,omitempty"`
	// Capabilities is what a plugin opts in to beyond the core methods:
	// check, permissions, edit, usage (see the Cap* constants). Unknown
	// values are ignored. Built-in modules leave it empty: they implement the
	// optional interfaces directly.
	Capabilities []string `json:"capabilities,omitempty"`
}

// Permission is one grantable item in a module's catalogue.
type Permission struct {
	ID          string `json:"id"`   // e.g. "s3:GetObject", "roles/storage.admin"
	Kind        string `json:"kind"` // action | policy | role | scope | verb
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

// Change is one step of a plan.
type Change struct {
	Op       string `json:"op"`       // create | update | delete | attach | detach | keep | noop
	Resource string `json:"resource"` // human-readable resource name
	Detail   string `json:"detail,omitempty"`
}

// Credentials are short-lived credentials for one binding.
// Files are written to the agent's credentials folder; Env values may use
// ${AGENTCTL_CREDENTIALS_DIR} to point at them.
type Credentials struct {
	Env     map[string]string `json:"env,omitempty"`
	Files   map[string]string `json:"files,omitempty"`
	Expires *time.Time        `json:"expires,omitempty"`
}

// Target is the agent+role a call is about. State is the binding state
// returned by an earlier Bind (empty on first bind).
type Target struct {
	Agent *model.Agent      `json:"agent"`
	Role  *model.Role       `json:"role"`
	State map[string]string `json:"state,omitempty"`
}

// Module is a permission provider.
type Module interface {
	Info() Info
	// ValidateRole checks a role spec before it is saved.
	ValidateRole(env *Env, spec map[string]any) error
	// Catalog lists every permission this module can grant, filtered by query
	// (case-insensitive substring; empty returns all).
	Catalog(env *Env, query string) ([]Permission, error)
	// Bind creates (or, when dryRun, only plans) what the agent needs for the role.
	// It returns the plan and the binding state to store.
	Bind(env *Env, t Target, dryRun bool) ([]Change, map[string]string, error)
	// Unbind deletes (or, when dryRun, plans deleting) what Bind created.
	Unbind(env *Env, t Target, dryRun bool) ([]Change, error)
	// Credentials issues short-lived credentials for a bound agent.
	Credentials(env *Env, t Target) (*Credentials, error)
	// Effective lists what the agent can actually do through this binding.
	Effective(env *Env, t Target) ([]string, error)
}

// PermissionRefs is an optional interface: a module that implements it lists
// the permission ids in a role spec that should exist in its Catalog, so
// typos can be caught before the role is saved. A plugin takes part by
// declaring the "permissions" capability (use AsPermissionRefs).
type PermissionRefs interface {
	RolePermissions(spec map[string]any) []string
}

// PermissionEditor is an optional interface: a module that implements it can
// add or remove single permission ids in a role spec (`agentctl role add` and
// `role remove`) without the caller rewriting the whole spec. Both methods
// return a new spec and leave the input untouched. Adding an id that is
// already there is a no-op; removing one that is absent is an error naming
// it. The ids are the ones RolePermissions reports. A plugin takes part by
// declaring the "edit" capability (use AsPermissionEditor).
type PermissionEditor interface {
	AddPermissions(spec map[string]any, ids []string) (map[string]any, error)
	RemovePermissions(spec map[string]any, ids []string) (map[string]any, error)
}

// UsageItem is one granted permission and when it was last used.
type UsageItem struct {
	Permission string     `json:"permission"`
	LastUsed   *time.Time `json:"last_used,omitempty"`
	Used       bool       `json:"used"`
	Detail     string     `json:"detail,omitempty"`
}

// Usage is a module's report of which granted permissions were used.
type Usage struct {
	Items []UsageItem `json:"items"`
	Note  string      `json:"note,omitempty"` // tracking limits, data lag
}

// UsageReporter is an optional interface for `agentctl unused`: Usage reports
// when the permissions of one binding were last used. A plugin takes part by
// declaring the "usage" capability (use AsUsageReporter).
type UsageReporter interface {
	Usage(env *Env, t Target) (*Usage, error)
}

// Checker is an optional interface for `agentctl doctor`: Check makes the
// cheapest authenticated read the module can, to prove its config and
// credentials work. It returns a short detail for the report (never a
// secret). Modules without it are only checked for loading. A plugin takes
// part by declaring the "check" capability (use AsChecker).
type Checker interface {
	Check(env *Env) (detail string, err error)
}

var (
	mu       sync.RWMutex
	builtins = map[string]Module{}
)

// Register adds a built-in module. Called from init() in each module package.
func Register(m Module) {
	mu.Lock()
	defer mu.Unlock()
	builtins[m.Info().Name] = m
}

// Builtins returns the built-in modules sorted by name.
func Builtins() []Module {
	mu.RLock()
	defer mu.RUnlock()
	var out []Module
	for _, m := range builtins {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Info().Name < out[j].Info().Name })
	return out
}

// Builtin returns a built-in module by name.
func Builtin(name string) (Module, bool) {
	mu.RLock()
	defer mu.RUnlock()
	m, ok := builtins[name]
	return m, ok
}

// Filter returns permissions whose id, title or description contains every
// word of query (case-insensitive).
func Filter(perms []Permission, query string) []Permission {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return perms
	}
	var out []Permission
	for _, p := range perms {
		hay := strings.ToLower(p.ID + " " + p.Title + " " + p.Description + " " + p.Kind)
		ok := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, p)
		}
	}
	return out
}

// --- spec helpers shared by modules ---

// Str reads a string key.
func Str(m map[string]any, key string) string {
	if v, ok := m[key]; ok && v != nil {
		return strings.TrimSpace(fmt.Sprint(v))
	}
	return ""
}

// StrList reads a []string key; a single string or comma-separated string also works.
func StrList(m map[string]any, key string) []string {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	var out []string
	switch t := v.(type) {
	case []any:
		for _, x := range t {
			if s := strings.TrimSpace(fmt.Sprint(x)); s != "" {
				out = append(out, s)
			}
		}
	case []string:
		for _, s := range t {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	case string:
		for _, s := range strings.Split(t, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	default:
		out = append(out, fmt.Sprint(t))
	}
	return out
}

// StrMap reads a map[string]string key.
func StrMap(m map[string]any, key string) map[string]string {
	out := map[string]string{}
	switch t := m[key].(type) {
	case map[string]any:
		for k, v := range t {
			out[k] = fmt.Sprint(v)
		}
	case map[string]string:
		for k, v := range t {
			out[k] = v
		}
	}
	return out
}

// Int reads an int key with a default.
func Int(m map[string]any, key string, def int) int {
	switch t := m[key].(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	case string:
		var n int
		if _, err := fmt.Sscanf(t, "%d", &n); err == nil {
			return n
		}
	}
	return def
}

// Bool reads a bool key.
func Bool(m map[string]any, key string) bool {
	switch t := m[key].(type) {
	case bool:
		return t
	case string:
		return t == "true" || t == "yes" || t == "1"
	}
	return false
}

// Maps reads a list of maps (e.g. Kubernetes rules).
func Maps(m map[string]any, key string) []map[string]any {
	var out []map[string]any
	if l, ok := m[key].([]any); ok {
		for _, x := range l {
			if mm, ok := x.(map[string]any); ok {
				out = append(out, mm)
			}
		}
	}
	return out
}

// ShortName builds a deterministic cloud resource name from parts, cut to max
// length with a hash suffix when too long.
func ShortName(max int, parts ...string) string {
	s := strings.Join(parts, "-")
	if len(s) <= max {
		return s
	}
	h := fnv32(s)
	suffix := fmt.Sprintf("-%08x", h)
	return strings.TrimRight(s[:max-len(suffix)], "-") + suffix
}

func fnv32(s string) uint32 {
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}

// --- helpers for PermissionEditor implementations ---

// CopySpec returns a shallow copy of a spec.
func CopySpec(spec map[string]any) map[string]any {
	out := make(map[string]any, len(spec)+1)
	for k, v := range spec {
		out[k] = v
	}
	return out
}

// AddToList appends the ids that are not in list yet, keeping the order and
// dropping duplicates.
func AddToList(list, ids []string) []string { return AddToListBy(list, ids, nil) }

// AddToListBy is AddToList where two ids are the same when key gives the
// same result (e.g. strings.ToLower for case-insensitive AWS actions). The
// spelling already in list is kept. A nil key compares exactly.
func AddToListBy(list, ids []string, key func(string) string) []string {
	if key == nil {
		key = func(s string) string { return s }
	}
	seen := map[string]bool{}
	var out []string
	for _, x := range append(append([]string{}, list...), ids...) {
		if !seen[key(x)] {
			seen[key(x)] = true
			out = append(out, x)
		}
	}
	return out
}

// RemoveFromList drops the ids from list. It also returns the ids that were
// not in list.
func RemoveFromList(list, ids []string) (out, missing []string) {
	return RemoveFromListBy(list, ids, nil)
}

// RemoveFromListBy is RemoveFromList comparing by key (nil: exactly).
func RemoveFromListBy(list, ids []string, key func(string) string) (out, missing []string) {
	if key == nil {
		key = func(s string) string { return s }
	}
	drop := map[string]bool{}
	for _, id := range ids {
		drop[key(id)] = true
	}
	found := map[string]bool{}
	for _, x := range list {
		if drop[key(x)] {
			found[key(x)] = true
			continue
		}
		out = append(out, x)
	}
	for _, id := range ids {
		if !found[key(id)] {
			missing = append(missing, id)
		}
	}
	return out, missing
}

// NotInRole is the error for removing ids the role does not have.
func NotInRole(missing []string) error {
	if len(missing) == 1 {
		return fmt.Errorf("%s is not in this role", missing[0])
	}
	return fmt.Errorf("%s are not in this role", strings.Join(missing, ", "))
}

// SetList stores list under key as []any (the shape specs have after YAML
// decoding), or deletes the key when list is empty.
func SetList(spec map[string]any, key string, list []string) {
	if len(list) == 0 {
		delete(spec, key)
		return
	}
	v := make([]any, len(list))
	for i, x := range list {
		v[i] = x
	}
	spec[key] = v
}

// Unregister removes a built-in module (for tests that register their own).
func Unregister(name string) {
	mu.Lock()
	defer mu.Unlock()
	delete(builtins, name)
}
