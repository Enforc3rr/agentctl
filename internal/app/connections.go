package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// ConnectTimeout bounds one Connect or re-check (a cloud call per pick).
const ConnectTimeout = 60 * time.Second

// ConnectionInfo is one connection of a module, with the default marked.
type ConnectionInfo struct {
	module.Connection
	Default bool `json:"default"`
}

// connCache keeps a plugin's answer to `connections` for the session, keyed
// by module and config, so Env does not start the plugin for every call.
type connCache struct {
	mu sync.Mutex
	m  map[string]cachedConns
}

type cachedConns struct {
	key   string
	conns []module.Connection
}

// connector returns the module's Connector. ok is false for a module with no
// connections (including an untrusted plugin).
func (a *App) connector(name string) (module.Module, module.Connector, bool) {
	m, err := a.Module(name)
	if err != nil || IsUntrusted(m) {
		return nil, nil, false
	}
	c, ok := module.AsConnector(m)
	return m, c, ok
}

// HasConnections reports whether the module opts in to connections.
func (a *App) HasConnections(name string) bool {
	_, _, ok := a.connector(name)
	return ok
}

// ConnectionField is the role spec field that pins a connection ("" for a
// module without connections).
func (a *App) ConnectionField(name string) string {
	if _, c, ok := a.connector(name); ok {
		return c.ConnectionField()
	}
	return ""
}

// rawConnections lists the module's connections, caching a plugin's answer.
func (a *App) rawConnections(name string, env *module.Env) ([]module.Connection, error) {
	m, c, ok := a.connector(name)
	if !ok {
		return nil, fmt.Errorf("module %s has no connections", name)
	}
	if _, ext := m.(*module.External); !ext {
		return c.Connections(env)
	}
	cfg, _ := json.Marshal(env.Config)
	key := string(cfg)
	a.connCache.mu.Lock()
	if v, ok := a.connCache.m[name]; ok && v.key == key {
		a.connCache.mu.Unlock()
		return v.conns, nil
	}
	a.connCache.mu.Unlock()
	conns, err := c.Connections(env)
	if err != nil {
		return nil, err
	}
	a.connCache.mu.Lock()
	if a.connCache.m == nil {
		a.connCache.m = map[string]cachedConns{}
	}
	a.connCache.m[name] = cachedConns{key, conns}
	a.connCache.mu.Unlock()
	return conns, nil
}

func hasConn(conns []module.Connection, name string) bool {
	for _, c := range conns {
		if c.Name == name {
			return true
		}
	}
	return false
}

// Connections lists the connections a module has in agentctl.yaml, with this
// machine's default marked. A stored default that no longer exists is
// ignored, with a warning.
func (a *App) Connections(name string) ([]ConnectionInfo, error) {
	conns, err := a.rawConnections(name, a.baseEnv(name, nil))
	if err != nil {
		return nil, err
	}
	def := a.liveDefault(name, conns)
	out := make([]ConnectionInfo, 0, len(conns))
	for _, c := range conns {
		out = append(out, ConnectionInfo{Connection: c, Default: c.Name == def})
	}
	return out, nil
}

// liveDefault is the stored default when it still exists, else "" (and a
// warning when it is stale).
func (a *App) liveDefault(name string, conns []module.Connection) string {
	d := a.storedDefault(name)
	if d == "" {
		return ""
	}
	if !hasConn(conns, d) {
		a.WS.Warn(fmt.Sprintf("the default %s connection %q is no longer in agentctl.yaml; ignoring it (agentctl module default %s --clear, or pick another)", name, d, name))
		return ""
	}
	return d
}

// DefaultConnection returns this machine's default connection of a module,
// or "" when none is set or the stored one is stale.
func (a *App) DefaultConnection(name string) (string, error) {
	conns, err := a.rawConnections(name, a.baseEnv(name, nil))
	if err != nil {
		return "", err
	}
	return a.liveDefault(name, conns), nil
}

// SetDefaultConnection makes conn the default of the module on this machine.
// The connection must exist.
func (a *App) SetDefaultConnection(name, conn string) error {
	conns, err := a.rawConnections(name, a.baseEnv(name, nil))
	if err != nil {
		return err
	}
	if !hasConn(conns, conn) {
		return fmt.Errorf("%s has no connection %q (connections: %s)", name, conn, connNames(conns))
	}
	return a.storeDefault(name, conn)
}

// ClearDefaultConnection forgets this machine's default of the module.
func (a *App) ClearDefaultConnection(name string) error { return a.storeDefault(name, "") }

func connNames(conns []module.Connection) string {
	var n []string
	for _, c := range conns {
		n = append(n, c.Name)
	}
	if len(n) == 0 {
		return "none"
	}
	return strings.Join(n, ", ")
}

// ResolveConnection applies the resolution order: the explicit name (when
// given), this command's --connection override, this machine's default, then
// the only connection. It returns "" when none applies (no connections, or
// several and no default); an explicit name that does not exist is an error.
func (a *App) ResolveConnection(name, explicit string) (string, error) {
	conns, err := a.rawConnections(name, a.baseEnv(name, nil))
	if err != nil {
		return "", err
	}
	return a.resolve(name, explicit, conns)
}

func (a *App) resolve(name, explicit string, conns []module.Connection) (string, error) {
	if explicit == "" {
		explicit = a.ConnOverride[name]
	}
	if explicit != "" {
		if !hasConn(conns, explicit) {
			return "", fmt.Errorf("%s has no connection %q (connections: %s)", name, explicit, connNames(conns))
		}
		return explicit, nil
	}
	if d := a.liveDefault(name, conns); d != "" {
		return d, nil
	}
	if len(conns) == 1 {
		return conns[0].Name, nil
	}
	return "", nil
}

// resolveEnvConnection fills Env.Connection. Failures leave it empty: the
// module then behaves as it did before connections.
func (a *App) resolveEnvConnection(name string, env *module.Env) string {
	if _, _, ok := a.connector(name); !ok {
		return ""
	}
	conns, err := a.rawConnections(name, env)
	if err != nil {
		return ""
	}
	v, err := a.resolve(name, "", conns)
	if err != nil {
		return ""
	}
	return v
}

// pinConnection returns spec with the module's connection field filled in
// when it is empty, so a teammate with another default never binds the role
// somewhere else. With several connections and no default it is an error.
func (a *App) pinConnection(name string, spec map[string]any) (map[string]any, error) {
	_, c, ok := a.connector(name)
	if !ok {
		return spec, nil
	}
	field := c.ConnectionField()
	if field == "" || module.Str(spec, field) != "" {
		return spec, nil
	}
	conns, err := a.rawConnections(name, a.baseEnv(name, nil))
	if err != nil {
		return nil, err
	}
	v, err := a.resolve(name, "", conns)
	if err != nil {
		return nil, err
	}
	// Only a named connection (an entry of the module's config) is pinned,
	// even when it is the only one: a teammate may add a second and set
	// another default later. The implicit legacy connection has no entry
	// and is never pinned.
	if v != "" && a.configEntry(name, v) == nil {
		return spec, nil
	}
	if v == "" {
		if a.namedCount(name, conns) > 1 {
			return nil, fmt.Errorf("%s has several connections (%s) and no default on this machine: pick one: agentctl module default %s NAME, or set %s", name, connNames(conns), name, field)
		}
		return spec, nil
	}
	out := module.CopySpec(spec)
	out[field] = v
	return out, nil
}

// ConnectStep returns the module's own connect screen.
func (a *App) ConnectStep(name string) (*module.ConnectStep, error) {
	_, c, ok := a.connector(name)
	if !ok {
		return nil, fmt.Errorf("module %s has no connections", name)
	}
	env := a.baseEnv(name, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, ConnectTimeout)
	defer cancel()
	env.Ctx = ctx
	st, err := c.Discover(env)
	if err != nil {
		return nil, err
	}
	if st == nil {
		return nil, fmt.Errorf("module %s returned no connect step", name)
	}
	return st, nil
}

// ConnectResult is what Connect added.
type ConnectResult struct {
	Names   []string // the connection names added
	Checked []string // what was verified, one line per connection
}

// Connect connects the picked candidates (candidate id to connection name),
// or the manual entry when picks is empty. The module verifies each one, the
// host validates the entries, refuses duplicate names and writes
// agentctl.yaml once. A candidate that needs consent is refused unless its id
// is in consent: this is checked here as well as in the module.
func (a *App) Connect(name string, picks map[string]string, manual map[string]any, consent []string) (*ConnectResult, error) {
	_, c, ok := a.connector(name)
	if !ok {
		return nil, fmt.Errorf("module %s has no connections", name)
	}
	if len(picks) == 0 && len(manual) == 0 {
		return nil, errors.New("nothing to connect: pick a candidate or fill the manual form")
	}
	var used []string
	if len(picks) > 0 {
		step, err := a.ConnectStep(name)
		if err != nil {
			return nil, err
		}
		cands := map[string]module.ConnectCandidate{}
		for _, cd := range step.Candidates {
			cands[cd.ID] = cd
		}
		for id, n := range picks {
			cd, ok := cands[id]
			if !ok {
				return nil, fmt.Errorf("%s did not offer %q to connect", name, id)
			}
			if cd.Connected {
				return nil, fmt.Errorf("%s is already connected", id)
			}
			if strings.TrimSpace(n) == "" {
				return nil, fmt.Errorf("pick %s: a connection name is needed", id)
			}
			if cd.Consent {
				if !contains(consent, id) {
					return nil, &module.ConsentError{ID: id, Reason: "checking " + id + " runs a program or a login: consent needed (--consent " + id + ")"}
				}
				used = append(used, id)
			}
		}
	}
	env := a.baseEnv(name, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, ConnectTimeout)
	defer cancel()
	env.Ctx = ctx
	patch, err := c.Connect(env, picks, manual, used)
	if err != nil {
		return nil, err
	}
	if err := a.ApplyConnectionPatch(name, patch); err != nil {
		return nil, err
	}
	res := &ConnectResult{Checked: patch.Checked}
	for _, e := range patch.Add {
		res.Names = append(res.Names, module.Str(e, "name"))
	}
	return res, nil
}

// CheckConnection re-runs the module's connect check for one existing
// connection without changing any config. It returns the lines the check
// verified. Consent is needed when the check runs a program.
func (a *App) CheckConnection(name, conn string, consent []string) ([]string, error) {
	_, c, ok := a.connector(name)
	if !ok {
		return nil, fmt.Errorf("module %s has no connections", name)
	}
	conns, err := a.rawConnections(name, a.baseEnv(name, nil))
	if err != nil {
		return nil, err
	}
	if !hasConn(conns, conn) {
		return nil, fmt.Errorf("%s has no connection %q (connections: %s)", name, conn, connNames(conns))
	}
	entry := a.configEntry(name, conn)
	if entry == nil {
		return nil, fmt.Errorf("%s: %s is not an entry of agentctl.yaml (a legacy setting): nothing to re-check", name, conn)
	}
	env := a.baseEnv(name, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, ConnectTimeout)
	defer cancel()
	env.Ctx = ctx
	patch, err := c.Connect(env, nil, entry, consent)
	if err != nil {
		return nil, err
	}
	if len(patch.Checked) == 0 {
		return []string{conn + ": checked"}, nil
	}
	return patch.Checked, nil
}

// configEntry finds the entry called conn in any list of modules.<name>.
func (a *App) configEntry(name, conn string) map[string]any {
	for k, v := range a.WS.ModuleConfig(name) {
		for _, m := range module.Maps(map[string]any{k: v}, k) {
			if module.Str(m, "name") == conn {
				cp := map[string]any{}
				for k, x := range m {
					cp[k] = x
				}
				return cp
			}
		}
	}
	return nil
}

// ApplyConnectionPatch applies a module's ConfigPatch: it validates the added
// entries with the module's ConfigEntryChecker, refuses a name that exists,
// writes agentctl.yaml once and audits module.connect or module.disconnect
// with the patch's Checked lines.
func (a *App) ApplyConnectionPatch(name string, p *module.ConfigPatch) error {
	if p == nil || p.Key == "" {
		return errors.New("the module returned no config change")
	}
	m, err := a.Module(name)
	if err != nil {
		return err
	}
	checker, _ := m.(module.ConfigEntryChecker)
	err = a.WS.UpdateConfigState(func(cfg *workspace.Config, st *model.State) error {
		mc := cfg.Modules[name]
		if mc == nil {
			mc = map[string]any{}
			cfg.Modules[name] = mc
		}
		list, _ := mc[p.Key].([]any)
		drop := map[string]bool{}
		for _, n := range p.Remove {
			drop[n] = true
		}
		var kept []any
		removed := map[string]bool{}
		for _, x := range list {
			if mm, ok := x.(map[string]any); ok && drop[module.Str(mm, "name")] {
				removed[module.Str(mm, "name")] = true
				continue
			}
			kept = append(kept, x)
		}
		for _, n := range p.Remove {
			if !removed[n] {
				return fmt.Errorf("modules.%s.%s has no entry named %s", name, p.Key, n)
			}
		}
		for _, e := range p.Add {
			n := module.Str(e, "name")
			if n == "" {
				return errors.New("a connection needs a name")
			}
			existing := module.Maps(map[string]any{p.Key: kept}, p.Key)
			for _, ex := range existing {
				if module.Str(ex, "name") == n {
					return fmt.Errorf("modules.%s.%s already has %s", name, p.Key, n)
				}
			}
			if checker != nil {
				if err := checker.CheckConfigEntry(p.Key, e, existing); err != nil {
					return err
				}
			}
			kept = append(kept, e)
		}
		if len(kept) == 0 {
			delete(mc, p.Key)
		} else {
			mc[p.Key] = kept
		}
		action := "module.connect"
		var names []string
		for _, e := range p.Add {
			names = append(names, module.Str(e, "name"))
		}
		if len(p.Add) == 0 {
			action = "module.disconnect"
			names = p.Remove
		}
		detail := strings.Join(names, ", ")
		if len(p.Checked) > 0 {
			detail += ": " + strings.Join(p.Checked, "; ")
		}
		st.Log(a.Actor(), action, name, detail)
		return nil
	})
	a.fieldOpts.mu.Lock()
	a.fieldOpts.m = nil // the choices changed
	a.fieldOpts.mu.Unlock()
	return err
}

// Disconnect removes a connection. It refuses while a role pins it, naming
// the roles. A default that pointed at it is forgotten.
func (a *App) Disconnect(name, conn string) error {
	_, c, ok := a.connector(name)
	if !ok {
		return fmt.Errorf("module %s has no connections", name)
	}
	conns, err := a.rawConnections(name, a.baseEnv(name, nil))
	if err != nil {
		return err
	}
	if !hasConn(conns, conn) {
		return fmt.Errorf("%s has no connection %q (connections: %s)", name, conn, connNames(conns))
	}
	roles, err := a.RolesPinning(name, conn)
	if err != nil {
		return err
	}
	if len(roles) > 0 {
		return fmt.Errorf("%s connection %s is used by role %s: change or delete them first", name, conn, strings.Join(roles, ", "))
	}
	env := a.baseEnv(name, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, ConnectTimeout)
	defer cancel()
	env.Ctx = ctx
	patch, err := c.Disconnect(env, conn)
	if err != nil {
		return err
	}
	if err := a.ApplyConnectionPatch(name, patch); err != nil {
		return err
	}
	if a.storedDefault(name) == conn {
		return a.storeDefault(name, "")
	}
	return nil
}

// RolesPinning lists the roles of the module whose connection field names conn.
func (a *App) RolesPinning(name, conn string) ([]string, error) {
	field := a.ConnectionField(name)
	if field == "" {
		return nil, nil
	}
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range st.Roles {
		if r.Module == name && module.Str(r.Spec, field) == conn {
			out = append(out, r.Name)
		}
	}
	return out, nil
}

// connectionsContext lists each module's connections and its default for a
// model's context: names, ids and labels only, never details or secrets.
func (a *App) connectionsContext(secrets []string) string {
	var b strings.Builder
	for _, m := range a.Modules() {
		name := m.Info().Name
		if !a.HasConnections(name) {
			continue
		}
		conns, err := a.Connections(name)
		if err != nil || len(conns) == 0 {
			continue
		}
		fmt.Fprintf(&b, "- %s (role field %s):\n", name, a.ConnectionField(name))
		for _, c := range conns {
			star := ""
			if c.Default {
				star = " [default on this machine]"
			}
			fmt.Fprintf(&b, "  - %s: %s%s\n", Printable(c.Name), Printable(Redact(c.Label, secrets)), star)
		}
	}
	return b.String()
}

// defaultNote is the planner's message when it fills the connection question
// from the resolved connection instead of asking.
func (a *App) defaultNote(mod, field, conn string) string {
	conns, _ := a.Connections(mod)
	label, which, other := conn, "the only", ""
	for _, c := range conns {
		if c.Name == conn {
			if rest := strings.TrimSpace(strings.TrimPrefix(c.Label, c.Name)); rest != "" {
				label = c.Name + " (" + rest + ")"
			}
			if c.Default {
				which = "your default"
			}
		} else if other == "" {
			other = c.Name
		}
	}
	if a.ConnOverride[mod] == conn {
		which = "the requested"
	}
	msg := fmt.Sprintf("I'll use %s %s %s, %s.", which, ModuleLabel(mod), field, Printable(label))
	if other != "" {
		msg += fmt.Sprintf(" Say \"use %s\" to pick another.", Printable(other))
	}
	return msg
}

// namedCount counts the connections that are entries of the module's config.
func (a *App) namedCount(name string, conns []module.Connection) int {
	n := 0
	for _, c := range conns {
		if a.configEntry(name, c.Name) != nil {
			n++
		}
	}
	return n
}

// guardRoleConnection refuses an operation on a role that names no
// connection while the module has several named ones. The machine default
// never decides which account an existing role is granted in: it applies
// when a role is created (it is pinned) and to operations without a role.
func (a *App) guardRoleConnection(r *model.Role) error {
	_, c, ok := a.connector(r.Module)
	if !ok {
		return nil
	}
	field := c.ConnectionField()
	if field == "" || module.Str(r.Spec, field) != "" {
		return nil
	}
	conns, err := a.rawConnections(r.Module, a.baseEnv(r.Module, nil))
	if err != nil {
		return nil
	}
	if a.namedCount(r.Module, conns) > 1 {
		return fmt.Errorf("role %s names no %s and %s has several connections (%s); set %s=… (agentctl role update) or recreate the role", r.Name, field, r.Module, connNames(conns), field)
	}
	return nil
}

// roleEnv is Env for an operation on a role: the role's own connection wins;
// an unpinned role gets the only connection, never the machine default.
func (a *App) roleEnv(r *model.Role, st *model.State) *module.Env {
	env := a.Env(r.Module, st)
	_, c, ok := a.connector(r.Module)
	if !ok {
		return env
	}
	field := c.ConnectionField()
	if field == "" {
		return env
	}
	if v := module.Str(r.Spec, field); v != "" {
		env.Connection = v
		return env
	}
	env.Connection = ""
	if conns, err := a.rawConnections(r.Module, a.baseEnv(r.Module, st)); err == nil && len(conns) == 1 {
		env.Connection = conns[0].Name
	}
	return env
}
