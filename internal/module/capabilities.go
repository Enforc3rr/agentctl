package module

import "fmt"

// Capabilities a plugin can declare in its info response. Each one turns on
// extra protocol methods; plugins that declare none only get the core ones.
const (
	CapCheck       = "check"       // method check: Checker
	CapPermissions = "permissions" // method permissions: PermissionRefs
	CapEdit        = "edit"        // methods add_permissions, remove_permissions: PermissionEditor
	CapUsage       = "usage"       // method usage: UsageReporter
	CapFlow        = "flow"        // methods flow, match_roles, build_role: Flower
	// CapConnections is declared in connect.go: methods connections,
	// discover, connect, disconnect: Connector
)

// HasCapability reports whether the plugin declares c in its info (runs
// `info` once; the answer is cached).
func (e *External) HasCapability(c string) bool {
	for _, x := range e.Info().Capabilities {
		if x == c {
			return true
		}
	}
	return false
}

// The As* helpers replace plain type assertions on optional interfaces.
// *External deliberately implements none of them, so a plugin that did not
// declare the capability is never asked for a method it may not know.

// AsChecker returns m's Checker, or false.
func AsChecker(m Module) (Checker, bool) {
	if e, ok := m.(*External); ok {
		if !e.HasCapability(CapCheck) {
			return nil, false
		}
		return extChecker{e}, true
	}
	c, ok := m.(Checker)
	return c, ok
}

// AsPermissionRefs returns m's PermissionRefs, or false.
func AsPermissionRefs(m Module) (PermissionRefs, bool) {
	if e, ok := m.(*External); ok {
		if !e.HasCapability(CapPermissions) {
			return nil, false
		}
		return extRefs{e}, true
	}
	r, ok := m.(PermissionRefs)
	return r, ok
}

// PermissionIDs lists the permission ids in a role spec like
// PermissionRefs.RolePermissions, but reports a plugin's failure instead of
// returning nothing. ok is false when m cannot list permissions at all.
func PermissionIDs(m Module, spec map[string]any) (ids []string, ok bool, err error) {
	if e, isExt := m.(*External); isExt {
		if !e.HasCapability(CapPermissions) {
			return nil, false, nil
		}
		resp, err := e.call(nil, Request{Method: "permissions", Spec: spec})
		if err != nil {
			return nil, true, err
		}
		return resp.IDs, true, nil
	}
	if r, isRefs := m.(PermissionRefs); isRefs {
		return r.RolePermissions(spec), true, nil
	}
	return nil, false, nil
}

// AsPermissionEditor returns m's PermissionEditor, or false.
func AsPermissionEditor(m Module) (PermissionEditor, bool) {
	if e, ok := m.(*External); ok {
		if !e.HasCapability(CapEdit) {
			return nil, false
		}
		return extEditor{e}, true
	}
	pe, ok := m.(PermissionEditor)
	return pe, ok
}

// AsUsageReporter returns m's UsageReporter, or false.
func AsUsageReporter(m Module) (UsageReporter, bool) {
	if e, ok := m.(*External); ok {
		if !e.HasCapability(CapUsage) {
			return nil, false
		}
		return extUsage{e}, true
	}
	u, ok := m.(UsageReporter)
	return u, ok
}

type extChecker struct{ e *External }

func (x extChecker) Check(env *Env) (string, error) {
	resp, err := x.e.call(env, Request{Method: "check"})
	if err != nil {
		return "", err
	}
	return resp.Detail, nil
}

type extRefs struct{ e *External }

// RolePermissions has no env and no error: when the plugin fails the
// catalogue check is skipped, as for a module without the interface.
func (x extRefs) RolePermissions(spec map[string]any) []string {
	resp, err := x.e.call(nil, Request{Method: "permissions", Spec: spec})
	if err != nil {
		return nil
	}
	return resp.IDs
}

type extEditor struct{ e *External }

func (x extEditor) AddPermissions(spec map[string]any, ids []string) (map[string]any, error) {
	return x.edit("add_permissions", spec, ids)
}

func (x extEditor) RemovePermissions(spec map[string]any, ids []string) (map[string]any, error) {
	return x.edit("remove_permissions", spec, ids)
}

// edit sends the spec as JSON, so the caller's map is never changed.
func (x extEditor) edit(method string, spec map[string]any, ids []string) (map[string]any, error) {
	resp, err := x.e.call(nil, Request{Method: method, Spec: spec, IDs: ids})
	if err != nil {
		return nil, err
	}
	if len(resp.Spec) == 0 {
		return nil, fmt.Errorf("module %s returned no spec", x.e.name)
	}
	return resp.Spec, nil
}

type extUsage struct{ e *External }

func (x extUsage) Usage(env *Env, t Target) (*Usage, error) {
	resp, err := x.e.call(env, Request{Method: "usage", Target: &t})
	if err != nil {
		return nil, err
	}
	if resp.Usage == nil {
		return nil, fmt.Errorf("module %s returned no usage", x.e.name)
	}
	return resp.Usage, nil
}

// Capabilities lists the optional features m supports, built-in or plugin,
// in Cap* order.
func Capabilities(m Module) []string {
	var out []string
	if _, ok := AsChecker(m); ok {
		out = append(out, CapCheck)
	}
	if _, ok := AsPermissionRefs(m); ok {
		out = append(out, CapPermissions)
	}
	if _, ok := AsPermissionEditor(m); ok {
		out = append(out, CapEdit)
	}
	if _, ok := AsUsageReporter(m); ok {
		out = append(out, CapUsage)
	}
	if _, ok := AsFlower(m); ok {
		out = append(out, CapFlow)
	}
	if _, ok := AsConnector(m); ok {
		out = append(out, CapConnections)
	}
	if _, ok := AsCommander(m); ok {
		out = append(out, CapCommands)
	}
	return out
}
