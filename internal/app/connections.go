package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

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

// reservedDefault refuses a connection list entry named "default": that name
// belongs to the implicit single-connection setup, and an entry carrying it
// would be exempt from per-connection checks.
func reservedDefault(m module.Module, cfg map[string]any) error {
	for _, f := range m.Info().Config {
		if f.Type != "list" && f.Type != "[]map" {
			continue
		}
		for _, e := range module.Maps(cfg, f.Name) {
			if strings.EqualFold(entryName(e), "default") {
				return fmt.Errorf("modules.%s.%s: the name \"default\" is reserved for the legacy single-connection setup; rename the entry", m.Info().Name, f.Name)
			}
		}
	}
	return nil
}

// rawConnections lists the module's connections, caching a plugin's answer.
func (a *App) rawConnections(name string, env *module.Env) ([]module.Connection, error) {
	m, c, ok := a.connector(name)
	if !ok {
		return nil, fmt.Errorf("module %s has no connections", name)
	}
	if err := reservedDefault(m, env.Config); err != nil {
		return nil, err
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
	return a.connectStep(name, false)
}

func (a *App) connectStep(name string, fresh bool) (*module.ConnectStep, error) {
	_, c, ok := a.connector(name)
	if !ok {
		return nil, fmt.Errorf("module %s has no connections", name)
	}
	env := a.baseEnv(name, nil)
	env.Fresh = fresh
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
	if len(manual) > 0 {
		u, err := a.manualConsent(name, manual, consent)
		if err != nil {
			return nil, err
		}
		used = append(used, u...)
	}
	env := a.baseEnv(name, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, ConnectTimeout)
	defer cancel()
	env.Ctx = ctx
	snap := module.SnapshotFingerprints(env.CacheDir)
	patch, err := c.Connect(env, picks, manual, used)
	if err != nil {
		_ = module.RestoreFingerprints(env.CacheDir, snap)
		return nil, err
	}
	if err := a.ApplyConnectionPatch(name, patch); err != nil {
		// a fingerprint stands only for a connection that was written
		_ = module.RestoreFingerprints(env.CacheDir, snap)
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
	used, err := a.manualConsent(name, entry, consent)
	if err != nil {
		return nil, err
	}
	env := a.baseEnv(name, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, ConnectTimeout)
	defer cancel()
	env.Ctx = ctx
	// A re-check never re-pins: whatever Connect recorded is undone, and a
	// fingerprint that differs from the recorded one is reported instead.
	snap := module.SnapshotFingerprints(env.CacheDir)
	patch, err := c.Connect(env, nil, entry, used)
	now := module.SnapshotFingerprints(env.CacheDir)
	if rerr := module.RestoreFingerprints(env.CacheDir, snap); rerr != nil {
		return nil, rerr
	}
	if err != nil {
		return nil, err
	}
	if was, ok := snap.Of(conn); ok {
		if cur, ok := now.Of(conn); ok {
			if d := module.FingerprintDiff(was, cur); len(d) > 0 {
				return nil, fmt.Errorf("%s: connection %s changed since you connected it on this machine (%s); this check did not re-pin it: connect it again (c) to accept the change", name, conn, strings.Join(d, ", "))
			}
		}
	} else if _, ok := now.Of(conn); ok {
		return nil, fmt.Errorf("%s: connection %s was not connected on this machine: connect it (c) instead of re-checking", name, conn)
	}
	if len(patch.Checked) == 0 {
		return []string{conn + ": checked"}, nil
	}
	return patch.Checked, nil
}

// manualConsent is the host's consent gate for a manual form or a re-check:
// a plain value of the entry that is the id of a candidate marked Consent
// (an AWS profile that runs a program) needs that id in consent. It returns
// the consented ids the entry uses, to hand to the module.
func (a *App) manualConsent(name string, entry map[string]any, consent []string) ([]string, error) {
	step, err := a.ConnectStep(name)
	if err != nil || step == nil {
		return nil, nil // the module's own checks still run
	}
	var used []string
	for _, cd := range step.Candidates {
		if cd.Consent && entryHolds(entry, cd.ID) {
			if !contains(consent, cd.ID) {
				return nil, &module.ConsentError{ID: cd.ID, Reason: "checking " + cd.ID + " runs a program or a login: consent needed (--consent " + cd.ID + ")"}
			}
			used = append(used, cd.ID)
		}
	}
	return used, nil
}

// configEntry finds the entry called conn in any list of modules.<name>.
func (a *App) configEntry(name, conn string) map[string]any {
	for k, v := range a.WS.ModuleConfig(name) {
		for _, m := range module.Maps(map[string]any{k: v}, k) {
			if entryName(m) == conn {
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

var connNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// patchListKey is the one config key a connection patch may touch: a field
// of the module's own Info().Config of type "list".
func patchListKey(m module.Module, key string) bool {
	for _, f := range m.Info().Config {
		if f.Name == key && (f.Type == "list" || f.Type == "[]map") {
			return true
		}
	}
	return false
}

// checkPatchEntry validates one added entry: a sane name (never the reserved
// legacy one), scalar values without control characters, nested values only
// when the module's own checker is there to judge them.
func checkPatchEntry(e map[string]any, nested bool) error {
	n := module.Str(e, "name")
	if n == "" {
		return errors.New("a connection needs a name")
	}
	if strings.EqualFold(n, "default") {
		return errors.New(`the connection name "default" is reserved`)
	}
	if !connNameRe.MatchString(n) {
		return fmt.Errorf("connection name %q: use letters, digits, . _ - (at most 63 characters)", Printable(n))
	}
	for k, v := range e {
		switch x := v.(type) {
		case string:
			if hasControl(x) || hasControl(k) {
				return fmt.Errorf("connection %s: %s has control characters", n, Printable(k))
			}
		case bool, int, int64, float64, nil:
		default:
			if !nested {
				return fmt.Errorf("connection %s: %s must be a plain value, not a list or map", n, Printable(k))
			}
		}
	}
	return nil
}

func hasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return true
		}
	}
	return false
}

// auditText makes module text safe for the audit log and caps its length.
func auditText(s string, n int) string {
	return truncate(Printable(s), n)
}

// ApplyConnectionPatch applies the patch of a Connect: it may only add. See
// applyPatch.
func (a *App) ApplyConnectionPatch(name string, p *module.ConfigPatch) error {
	if p != nil && len(p.Remove) > 0 {
		return errors.New("a connect patch may only add connections")
	}
	return a.applyPatch(name, p, "")
}

// applyPatch validates a module's ConfigPatch and writes agentctl.yaml once.
// Key must be a list the module declares in its config. A connect patch
// (disconnect == "") only adds; the patch of a Disconnect only removes the
// one name being disconnected. Added entries are validated here and with the
// module's ConfigEntryChecker; a name that exists is refused. The audit line
// is module.connect or module.disconnect with the sanitized Checked lines.
func (a *App) applyPatch(name string, p *module.ConfigPatch, disconnect string) error {
	if p == nil || p.Key == "" {
		return errors.New("the module returned no config change")
	}
	m, err := a.Module(name)
	if err != nil {
		return err
	}
	if !patchListKey(m, p.Key) {
		return fmt.Errorf("module %s may not change modules.%s.%s: it is not a list the module declares", name, name, Printable(p.Key))
	}
	if disconnect == "" && len(p.Remove) > 0 {
		return errors.New("a connect patch may only add connections")
	}
	if disconnect != "" {
		if len(p.Add) > 0 {
			return errors.New("a disconnect patch may only remove a connection")
		}
		if len(p.Remove) != 1 || p.Remove[0] != disconnect {
			return fmt.Errorf("a disconnect of %s may remove only %s", Printable(disconnect), Printable(disconnect))
		}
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
			if mm, ok := x.(map[string]any); ok && drop[entryName(mm)] {
				removed[entryName(mm)] = true
				continue
			}
			kept = append(kept, x)
		}
		for _, n := range p.Remove {
			if !removed[n] {
				return fmt.Errorf("modules.%s.%s has no entry named %s", name, p.Key, Printable(n))
			}
		}
		for _, e := range p.Add {
			if err := checkPatchEntry(e, checker != nil); err != nil {
				return err
			}
			n := module.Str(e, "name")
			existing := module.Maps(map[string]any{p.Key: kept}, p.Key)
			for _, ex := range existing {
				if entryName(ex) == n {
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
		if disconnect != "" {
			action = "module.disconnect"
			names = p.Remove
		}
		detail := strings.Join(names, ", ")
		for i, c := range p.Checked {
			if i == 8 {
				detail += "; ..."
				break
			}
			if i == 0 {
				detail += ": "
			} else {
				detail += "; "
			}
			detail += auditText(c, 160)
		}
		st.Log(a.Actor(), action, name, truncate(detail, 600))
		return nil
	})
	a.fieldOpts.mu.Lock()
	a.fieldOpts.m = nil // the choices changed
	a.fieldOpts.mu.Unlock()
	return err
}

// entryName is the name a connection entry goes by: its name, else its id.
func entryName(e map[string]any) string {
	if n := module.Str(e, "name"); n != "" {
		return n
	}
	return module.Str(e, "id")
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
	if a.configEntry(name, conn) != nil && a.namedCount(name, conns) == 1 {
		if pinned := a.pinnedRoles(name); len(pinned) > 0 {
			return fmt.Errorf("%s connection %s is the last one and roles name a connection (%s): change or delete them first", name, conn, strings.Join(pinned, ", "))
		}
	}
	env := a.baseEnv(name, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, ConnectTimeout)
	defer cancel()
	env.Ctx = ctx
	snap := module.SnapshotFingerprints(env.CacheDir)
	patch, err := c.Disconnect(env, conn)
	if err != nil {
		_ = module.RestoreFingerprints(env.CacheDir, snap)
		return err
	}
	if err := a.applyPatch(name, patch, conn); err != nil {
		_ = module.RestoreFingerprints(env.CacheDir, snap) // the entry stays: so does its record
		return err
	}
	if a.storedDefault(name) == conn {
		return a.storeDefault(name, "")
	}
	return nil
}

// RolesPinning lists the roles of the module whose connection field resolves
// to conn: it names the connection, or holds any plain value of its config
// entry (an AWS role may name an account by id).
func (a *App) RolesPinning(name, conn string) ([]string, error) {
	field := a.ConnectionField(name)
	if field == "" {
		return nil, nil
	}
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	entry := a.configEntry(name, conn)
	var out []string
	for _, r := range st.Roles {
		if r.Module != name {
			continue
		}
		v := module.Str(r.Spec, field)
		if v == "" {
			continue
		}
		if v == conn || entryHolds(entry, v) {
			out = append(out, r.Name)
		}
	}
	return out, nil
}

// entryHolds reports whether a string value of the entry equals v.
func entryHolds(entry map[string]any, v string) bool {
	for _, x := range entry {
		if s, ok := x.(string); ok && s == v {
			return true
		}
	}
	return false
}

// pinnedRoles lists the roles of the module that name any connection.
func (a *App) pinnedRoles(name string) []string {
	field := a.ConnectionField(name)
	st, err := a.Load()
	if field == "" || err != nil {
		return nil
	}
	var out []string
	for _, r := range st.Roles {
		if r.Module == name && module.Str(r.Spec, field) != "" {
			out = append(out, r.Name)
		}
	}
	return out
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
		return err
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
