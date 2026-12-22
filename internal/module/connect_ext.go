package module

import (
	"fmt"
	"sort"
)

// AsConnector returns m's Connector, or false. A plugin takes part by
// declaring the "connections" capability; *External itself implements no
// Connector, so a plugin that did not declare it is never asked.
func AsConnector(m Module) (Connector, bool) {
	if e, ok := m.(*External); ok {
		if !e.HasCapability(CapConnections) {
			return nil, false
		}
		return extConnector{e}, true
	}
	c, ok := m.(Connector)
	return c, ok
}

// extConnector speaks the connections methods. Like flow methods they get
// the config but never a secret, 30 seconds and 1 MB of output.
type extConnector struct{ e *External }

func (x extConnector) call(req Request, env *Env) (*Response, error) {
	e, cancel := noSecrets(env)
	defer cancel()
	req.maxOut = flowMaxOutput
	return x.e.call(e, req)
}

// ConnectionField is learned from the answer to `connections` and cached.
func (x extConnector) ConnectionField() string {
	x.e.mu.Lock()
	f := x.e.field
	x.e.mu.Unlock()
	if f == "" {
		_, _ = x.Connections(nil)
		x.e.mu.Lock()
		f = x.e.field
		x.e.mu.Unlock()
	}
	return f
}

func (x extConnector) Connections(env *Env) ([]Connection, error) {
	resp, err := x.call(Request{Method: "connections"}, env)
	if err != nil {
		return nil, err
	}
	if resp.ConnectionField != "" {
		x.e.mu.Lock()
		x.e.field = resp.ConnectionField
		x.e.mu.Unlock()
	}
	return resp.Connections, nil
}

func (x extConnector) Discover(env *Env) (*ConnectStep, error) {
	resp, err := x.call(Request{Method: "discover"}, env)
	if err != nil {
		return nil, err
	}
	if resp.Step == nil {
		return nil, fmt.Errorf("module %s returned no connect step", x.e.name)
	}
	return resp.Step, nil
}

func (x extConnector) Connect(env *Env, picks map[string]string, manual map[string]any, consent []string) (*ConfigPatch, error) {
	resp, err := x.call(Request{Method: "connect", Picks: picks, Manual: manual, Consent: consent}, env)
	if err != nil {
		return nil, err
	}
	if resp.Patch == nil {
		return nil, fmt.Errorf("module %s returned no config patch", x.e.name)
	}
	return resp.Patch, nil
}

func (x extConnector) Disconnect(env *Env, name string) (*ConfigPatch, error) {
	resp, err := x.call(Request{Method: "disconnect", Name: name}, env)
	if err != nil {
		return nil, err
	}
	if resp.Patch == nil {
		return nil, fmt.Errorf("module %s returned no config patch", x.e.name)
	}
	return resp.Patch, nil
}

// ConsentError is returned by Connect when a candidate needs the user's
// consent to run a program or a login and the consent list lacks it.
type ConsentError struct {
	ID     string // the candidate id to pass in the consent list
	Reason string
}

func (e *ConsentError) Error() string { return e.Reason }

// ConsentIDs returns the sorted ids of the candidates in step that need
// consent, for callers that must ask before Connect.
func ConsentIDs(step *ConnectStep) []string {
	var out []string
	for _, c := range step.Candidates {
		if c.Consent {
			out = append(out, c.ID)
		}
	}
	sort.Strings(out)
	return out
}

// FriendlyError is a failure with a short, safe line for the user (the
// reason and the fix) and the full underlying error for logs and --verbose.
// Error returns only the short line.
type FriendlyError struct {
	Short string
	Err   error
}

func (e *FriendlyError) Error() string { return e.Short }
func (e *FriendlyError) Unwrap() error { return e.Err }

// Detail is the full error text, or the short line when there is no cause.
func (e *FriendlyError) Detail() string {
	if e.Err == nil {
		return e.Short
	}
	return e.Err.Error()
}

// FixError is a failure the user can fix by running one command (an expired
// sign-in). The module words Problem and picks Command; the host shows them,
// and runs the command only when the user says so. Command is an argument
// list run directly, never through a shell.
type FixError struct {
	Problem string
	Command []string
	Err     error
}

func (e *FixError) Error() string { return e.Problem }
func (e *FixError) Unwrap() error { return e.Err }
