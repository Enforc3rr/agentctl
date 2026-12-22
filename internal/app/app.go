// Package app holds the operations shared by the CLI and the TUI. Open returns
// an App (an opened workspace); its methods create and delete agents and
// roles, Bind and Unbind, IssueCredentials, StartAgent, StopAgent,
// RefreshRunning, CheckSilence and the chat helpers, changing state through
// workspace.Update. It must not print, prompt or import cli or tui.
package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Enforc3rr/agentctl/internal/images"
	"github.com/Enforc3rr/agentctl/internal/safefs"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/runtime"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// App is an opened workspace.
type App struct {
	WS  *workspace.Workspace
	Ctx context.Context
	// ImageProgress, when set, hears of the progress of an image build that
	// starting or launching an agent needs (the CLI prints it to stderr).
	ImageProgress func(ImageProgress)
	Clock         func() time.Time // injectable clock for tokens and silence; nil means time.Now
	// ServeStart is when `agentctl serve` started (zero elsewhere); silence is
	// measured from no earlier than this.
	ServeStart time.Time
	// Notice, if set, receives advice worth showing once (a hint, not a
	// warning). The CLI prints it on stderr; the TUI leaves it unset.
	Notice func(string)
	// Version is this build's version (for downloading the matching release
	// for managed agents in docker); AgentctlBinary overrides the Linux
	// binary they run (flag; the config key is runtime.agentctl_binary).
	// Fetcher replaces the GitHub download (tests).
	Version, AgentctlBinary string
	// ContainerUser ("UID[:GID]") overrides the user managed containers run as.
	ContainerUser string
	Fetcher       runtime.Fetcher

	snap storeSnap // the last known module store (see StoreSnapshot)

	silenceRetry time.Time     // CheckSilence does nothing before this
	ensureLast   time.Time     // EnsureRenewals ran at this time
	keepBusy     atomic.Int32  // restarts in progress (a start can build the sandbox and take minutes)
	builtin      *BuiltinServe // the in-process serve, if the TUI started one

	fieldOpts fieldOptionCache // FieldOptions answers, for the session

	// ConnOverride maps a module name to the connection this command was told
	// to use (the global --connection MODULE=NAME flag). It wins over the
	// machine default (see Env).
	ConnOverride map[string]string
	connCache    connCache // plugin answers to Connections, for the session

	creds credsGate // rate limit of credential issuance over the control channel
	// credsAudit replaces the audit write of credential issuance (tests).
	credsAudit func(agentID, action, detail string) error

	mu      sync.Mutex
	plugins map[string]pluginEntry // trusted plugins by path, so their info is asked once
}

// Open finds and opens the workspace from the current folder.
func Open(ctx context.Context) (*App, error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	dir, err := workspace.Find(wd)
	if err != nil {
		return nil, err
	}
	ws, err := workspace.Open(dir)
	if err != nil {
		return nil, err
	}
	return &App{WS: ws, Ctx: ctx}, nil
}

// Actor is who is acting, for the audit log.
func (a *App) Actor() string { return a.WS.Actor() }

// Load reads the state without locking (read-only use).
func (a *App) Load() (*model.State, error) { return a.WS.Load() }

// ---------- modules ----------

// Modules returns built-in plus external modules.
func (a *App) Modules() []module.Module {
	var out []module.Module
	out = append(out, module.Builtins()...)
	out = append(out, a.externals()...)
	sort.Slice(out, func(i, j int) bool { return out[i].Info().Name < out[j].Info().Name })
	return out
}

// Module returns a module by name.
func (a *App) Module(name string) (module.Module, error) {
	if m, ok := module.Builtin(name); ok {
		return m, nil
	}
	for _, e := range a.externals() {
		if e.(interface{ Name() string }).Name() == name {
			return e, nil
		}
	}
	return nil, fmt.Errorf("unknown module %q (built-in: %s; plugins are executables named %s<name> on PATH or in ./modules)", name, strings.Join(builtinNames(), ", "), module.ExternalPrefix)
}

func builtinNames() []string {
	var n []string
	for _, m := range module.Builtins() {
		n = append(n, m.Info().Name)
	}
	return n
}

// Env builds the module env. st may be nil (then secrets are loaded lazily).
func (a *App) Env(name string, st *model.State) *module.Env {
	env := a.baseEnv(name, st)
	env.Connection = a.resolveEnvConnection(name, env)
	return env
}

// baseEnv is Env without the connection.
func (a *App) baseEnv(name string, st *model.State) *module.Env {
	cache := filepath.Join(userCacheDir(), "agentctl", name)
	_ = os.MkdirAll(cache, 0o700)
	return &module.Env{
		Ctx:      a.Ctx,
		Config:   a.WS.ModuleConfig(name),
		CacheDir: cache,
		Secret: func(n string) (string, error) {
			s := st
			if s == nil {
				var err error
				if s, err = a.WS.Load(); err != nil {
					return "", err
				}
			}
			if model.IsReservedSecret(n) {
				return "", fmt.Errorf("secret %q belongs to agentctl itself (an LLM provider key or an alert webhook): modules cannot read it", n)
			}
			v, ok := s.Secrets[n]
			if !ok {
				return "", fmt.Errorf("secret %q not set: run `agentctl secret set %s`", n, n)
			}
			return v, nil
		},
	}
}

func userCacheDir() string {
	if d := os.Getenv("AGENTCTL_CACHE_DIR"); d != "" {
		return d
	}
	d, err := os.UserCacheDir()
	if err != nil {
		return os.TempDir()
	}
	return d
}

// Catalog returns a module's permission catalogue filtered by query.
func (a *App) Catalog(name, query string) ([]module.Permission, error) {
	m, err := a.Module(name)
	if err != nil {
		return nil, err
	}
	return m.Catalog(a.Env(name, nil), query)
}

// CatalogIn is Catalog for one named connection ("" is the resolved one).
func (a *App) CatalogIn(name, query, conn string) ([]module.Permission, error) {
	m, err := a.Module(name)
	if err != nil {
		return nil, err
	}
	env := a.Env(name, nil)
	if conn != "" {
		env.Connection = conn
	}
	return m.Catalog(env, query)
}

// ---------- agents ----------

// CreateAgentOpts are the inputs to CreateAgent.
type CreateAgentOpts struct {
	Name, Kind, Description string
	Runtime                 model.Runtime
	Labels                  map[string]string
	// Managed makes a launched (supervised) agent; see model.ManagedSpec.
	Managed *model.ManagedSpec
}

// CreateAgent adds an agent.
func (a *App) CreateAgent(o CreateAgentOpts) (*model.Agent, error) {
	if err := model.ValidName(o.Name); err != nil {
		return nil, err
	}
	if o.Kind == "" {
		o.Kind = model.KindCustom
	}
	if o.Managed != nil {
		m := *o.Managed
		m.Normalize()
		o.Managed = &m
		if o.Runtime.Type == "" {
			o.Runtime.Type = "local" // not the workspace default: docker is an explicit choice for managed agents
		}
		if err := model.ValidateManaged(o.Kind, o.Runtime.Type, len(o.Runtime.Command) > 0, o.Managed); err != nil {
			return nil, err
		}
		if err := module.CheckEndpoint("--base-url", o.Managed.BaseURL); err != nil {
			return nil, err
		}
		if err := a.CheckCommandRefs(o.Managed.Commands); err != nil {
			return nil, err
		}
		switch {
		case o.Runtime.Type != "docker" && o.Runtime.Image != "":
			return nil, errors.New("--image only applies to the docker runtime")
		case o.Runtime.Type == "docker":
			img, _, err := a.ManagedImage(o.Kind, o.Runtime.Image, o.Managed.Commands)
			if err != nil {
				return nil, err
			}
			o.Runtime.Image = img
			if err := checkImageName(img); err != nil {
				return nil, err
			}
			if control.ListenPort(a.WS.LiveControl().Listen) == 0 {
				return nil, errors.New("managed agents in docker need the network listener: run `agentctl config set control.listen :7443` first (see docs/remote-agents.md)")
			}
		}
	}
	if o.Runtime.Type == "" {
		o.Runtime.Type = a.WS.Config.Runtime.Default
		if o.Runtime.Type == "" {
			o.Runtime.Type = "local"
		}
	}
	if _, err := runtime.Get(o.Runtime.Type); err != nil {
		return nil, err
	}
	if o.Runtime.Type == "remote" && (o.Runtime.Image != "" || len(o.Runtime.Command) > 0 || o.Runtime.Workdir != "") {
		return nil, errors.New("a remote agent runs on another machine: --image, --cmd and --workdir do not apply")
	}
	if o.Runtime.Type == "remote" && control.ListenPort(a.WS.LiveControl().Listen) == 0 {
		return nil, errors.New("a remote agent joins over the network listener, and none is configured on this machine: run `agentctl config set control.listen :7443`, restart `agentctl serve`, then create the agent (see docs/remote-agents.md)")
	}
	if o.Runtime.Type == "docker" && o.Runtime.Image == "" {
		o.Runtime.Image = a.WS.Config.Runtime.DockerImage
	}
	var ag *model.Agent
	err := a.WS.Update(func(st *model.State) error {
		if _, err := st.Agent(o.Name); err == nil {
			return fmt.Errorf("agent %q already exists", o.Name)
		}
		ag = &model.Agent{
			ID: model.NewID("ag"), Name: o.Name, Kind: o.Kind, Description: o.Description,
			Runtime: o.Runtime, Status: model.StatusCreated, Labels: o.Labels, Managed: o.Managed,
			CreatedAt: time.Now().UTC(), CreatedBy: a.Actor(),
		}
		st.Agents = append(st.Agents, ag)
		st.Log(a.Actor(), "agent.create", ag.Name, fmt.Sprintf("id=%s kind=%s runtime=%s", ag.ID, ag.Kind, ag.Runtime.Type))
		return nil
	})
	return ag, err
}

// RefreshStatus asks each agent's runtime for its live status (does not save).
func (a *App) RefreshStatus(st *model.State) {
	for _, ag := range st.Agents {
		rt, err := runtime.Get(ag.Runtime.Type)
		if err != nil {
			ag.Status = model.StatusUnknown
			continue
		}
		if s, err := rt.Status(ag); err == nil {
			ag.Status = s
		}
		if ag.Runtime.Type == "remote" && a.ControlTokens().Has(ag.ID) {
			ag.Status = model.StatusRunning // joined: its heartbeats say working, idle or silent
		}
	}
}

// DeleteMode says what happens to cloud resources made for an agent.
type DeleteMode string

const (
	ModeDelete DeleteMode = "delete" // remove them from the cloud
	ModeKeep   DeleteMode = "keep"   // keep them as orphans that a new agent can adopt
)

// PlanDeleteAgent returns, per binding, what deleting the resources would do.
func (a *App) PlanDeleteAgent(ref string) (map[string][]module.Change, error) {
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	ag, err := st.Agent(ref)
	if err != nil {
		return nil, err
	}
	out := map[string][]module.Change{}
	for _, b := range st.BindingsForAgent(ag.ID) {
		r := st.RoleByID(b.RoleID)
		if r == nil {
			continue
		}
		m, err := a.Module(r.Module)
		if err != nil {
			return nil, err
		}
		ch, err := m.Unbind(a.roleEnv(r, st), module.Target{Agent: ag, Role: r, State: b.State}, true)
		if err != nil {
			return nil, fmt.Errorf("plan unbind %s: %w", r.Name, err)
		}
		out[r.Name] = ch
	}
	return out, nil
}

// DeleteAgent stops the agent, deletes or keeps its cloud resources, removes
// its local credentials and drops it from the state.
func (a *App) DeleteAgent(ref string, mode DeleteMode) error {
	_, err := a.DeleteAgentWarn(ref, mode)
	return err
}

// DeleteAgentWarn is DeleteAgent that also returns non-fatal warnings (e.g. the
// runtime could not stop the agent) for the caller to show.
func (a *App) DeleteAgentWarn(ref string, mode DeleteMode) ([]string, error) {
	return a.DeleteAgentKeeping(ref, mode, false, false)
}

// DeleteAgentKeeping is DeleteAgentWarn for an agent whose transcripts others
// read: it returns a *ReadersError unless keepTranscripts (they are moved to
// the archive and the grants follow) or force (the grants go with them).
func (a *App) DeleteAgentKeeping(ref string, mode DeleteMode, keepTranscripts, force bool) ([]string, error) {
	if st, err := a.Load(); err == nil {
		if ag, err := st.Agent(ref); err == nil && !keepTranscripts && !force {
			var names []string
			for _, g := range st.ReadersOf(ag.ID) {
				if r := st.AgentByID(g.Reader); r != nil {
					names = append(names, r.Name)
				}
			}
			if len(names) > 0 {
				return nil, &ReadersError{Agent: ag.Name, Readers: names}
			}
		}
	}
	defer guardInterrupt()()
	var failure error
	var warnings []string
	var agentID string
	removed := false
	// Like stop: "do not run" and the agent's lock first, so a restart cannot
	// start a sandbox for an agent that is going away.
	if st, err := a.Load(); err == nil {
		if ag, err := st.Agent(ref); err == nil && keepEligible(ag) {
			a.keepStop(ag.ID, false)
			if unlock, err := a.lockWait(keepLockName(ag.ID), keepLockWait); err == nil {
				defer unlock()
			}
		}
	}
	err := a.WS.Update(func(st *model.State) error {
		ag, err := st.Agent(ref)
		if err != nil {
			return err
		}
		agentID = ag.ID
		if rt, err := runtime.Get(ag.Runtime.Type); err == nil {
			if err := rt.Stop(ag); err != nil {
				warnings = append(warnings, fmt.Sprintf("could not stop agent %s (continuing; check for a leftover process or container): %v", ag.Name, err))
			}
		}
		for _, b := range st.BindingsForAgent(ag.ID) {
			r := st.RoleByID(b.RoleID)
			if r == nil {
				st.RemoveBinding(b.ID)
				st.Log(a.Actor(), "unbind", ag.Name+"/"+b.RoleID, "binding to missing role dropped")
				continue
			}
			if err := a.releaseBinding(st, ag, r, b, mode); err != nil {
				failure = fmt.Errorf("role %s: %w (agent kept; fix and retry)", r.Name, err)
				return nil // save what was done so far
			}
		}
		if keepTranscripts {
			if err := a.archiveTranscripts(st, ag); err != nil {
				return err
			}
		}
		st.RemoveAgent(ag.ID)
		st.Log(a.Actor(), "agent.delete", ag.Name, "resources="+string(mode))
		removed = true
		return nil
	})
	if err != nil {
		return warnings, err
	}
	// Only after the state is saved: a failed save keeps the agent, and it
	// must keep its credentials folder too.
	if removed {
		a.keepStop(agentID, true)
		_ = os.RemoveAll(a.WS.LocalPath("agents", agentID))
		_ = os.RemoveAll(a.readableRoot(agentID)) // the copies it was given
		_ = a.ControlTokens().Do(func(*control.Tx) error { a.endRenewalRun(agentID); return nil })
		_ = os.Remove(a.WS.LocalPath(renewLockName(agentID)))
		_ = os.Remove(a.renewLogPath(agentID))
		a.revokeControl(agentID)
		_ = a.ChatStore().Remove(agentID)
	}
	return warnings, failure
}

// hasResources reports whether deleting the binding would change anything in
// the cloud. Bindings with nothing to delete (e.g. GitHub App tokens) are not
// kept as orphans.
func (a *App) hasResources(st *model.State, ag *model.Agent, r *model.Role, b *model.Binding) bool {
	m, err := a.Module(r.Module)
	if err != nil {
		return true
	}
	ch, err := m.Unbind(a.roleEnv(r, st), module.Target{Agent: ag, Role: r, State: b.State}, true)
	if err != nil {
		return true
	}
	for _, c := range ch {
		if c.Op != "noop" && c.Op != "keep" {
			return true
		}
	}
	return false
}

// releaseBinding unbinds (mode delete) or orphans (mode keep) one binding.
func (a *App) releaseBinding(st *model.State, ag *model.Agent, r *model.Role, b *model.Binding, mode DeleteMode) error {
	switch mode {
	case ModeKeep:
		if len(b.State) > 0 && a.hasResources(st, ag, r, b) {
			st.Orphans = append(st.Orphans, &model.Orphan{
				ID: model.NewID("or"), Module: r.Module, RoleID: r.ID, RoleName: r.Name,
				FormerAgent: ag.Name, State: b.State, OrphanedAt: time.Now().UTC(),
			})
		}
		st.RemoveBinding(b.ID)
		st.Log(a.Actor(), "unbind", ag.Name+"/"+r.Name, "resources kept as orphan")
		return nil
	case ModeDelete:
		m, err := a.Module(r.Module)
		if err != nil {
			return err
		}
		if _, err := m.Unbind(a.roleEnv(r, st), module.Target{Agent: ag, Role: r, State: b.State}, false); err != nil {
			return err
		}
		st.RemoveBinding(b.ID)
		st.Log(a.Actor(), "unbind", ag.Name+"/"+r.Name, "resources deleted")
		return nil
	}
	return fmt.Errorf("unknown mode %q", mode)
}

// ---------- roles ----------

// CreateRole validates and stores a role.
func (a *App) CreateRole(name, mod, desc string, spec map[string]any) (*model.Role, error) {
	if err := model.ValidName(name); err != nil {
		return nil, err
	}
	m, err := a.Module(mod)
	if err != nil {
		return nil, err
	}
	if err := a.RequireModuleOn(mod); err != nil {
		return nil, err
	}
	if spec == nil {
		spec = map[string]any{}
	}
	if spec, err = a.pinConnection(mod, spec); err != nil {
		return nil, err
	}
	if err := m.ValidateRole(a.Env(mod, nil), spec); err != nil {
		return nil, fmt.Errorf("invalid %s role spec: %w", mod, err)
	}
	var role *model.Role
	err = a.WS.Update(func(st *model.State) error {
		if _, err := st.Role(name); err == nil {
			return fmt.Errorf("role %q already exists", name)
		}
		role = &model.Role{ID: model.NewID("ro"), Name: name, Module: mod, Description: desc, Spec: spec, CreatedAt: time.Now().UTC(), CreatedBy: a.Actor()}
		st.Roles = append(st.Roles, role)
		st.Log(a.Actor(), "role.create", name, "module="+mod)
		return nil
	})
	return role, err
}

// UpdateRole replaces a role's spec. Existing bindings are re-applied by
// `agentctl sync`, not here.
func (a *App) UpdateRole(name, desc string, spec map[string]any) error {
	st, err := a.Load()
	if err != nil {
		return err
	}
	r, err := st.Role(name)
	if err != nil {
		return err
	}
	m, err := a.Module(r.Module)
	if err != nil {
		return err
	}
	// An unchanged spec was valid when it was saved; re-validating it would
	// lock roles saved before a newer check out of description-only updates.
	if !sameSpec(spec, r.Spec) {
		if err := m.ValidateRole(a.Env(r.Module, nil), spec); err != nil {
			return fmt.Errorf("invalid %s role spec: %w", r.Module, err)
		}
	}
	if !sameSpec(spec, r.Spec) {
		// The connection is pinned like on create: it can be changed
		// explicitly, never cleared, and a spec that names none gets the
		// role's own connection (or the machine default when it had none).
		if field := a.ConnectionField(r.Module); field != "" && module.Str(spec, field) == "" {
			if old := module.Str(r.Spec, field); old != "" {
				return fmt.Errorf("role %s is pinned to %s %s: the spec must keep %s (change it to another connection to move the role)", name, r.Module, old, field)
			}
			if spec, err = a.pinConnection(r.Module, spec); err != nil {
				return err
			}
		}
	}
	err = a.WS.Update(func(st *model.State) error {
		r, err := st.Role(name)
		if err != nil {
			return err
		}
		detail := specDiff(r.Spec, spec)
		r.Spec = spec
		if desc != "" && desc != r.Description {
			r.Description = desc
			detail = strings.TrimSpace(detail + " description")
		}
		if detail == "" {
			return ErrNoChange // nothing changed: don't save or audit
		}
		st.Log(a.Actor(), "role.update", name, detail)
		return nil
	})
	return err
}

// EditRolePermissions adds and removes single permission ids in a role's
// spec, validates the result and saves it. It returns the new spec and the
// number of agents bound to the role (they need `agentctl sync`). Modules
// without module.PermissionEditor (plugins that don't declare `edit`) are
// refused.

// ErrNoChange is returned by EditRolePermissions when the role already has
// what was asked; nothing is saved or audited.
var ErrNoChange = errors.New("the role already has that: nothing changed")

func (a *App) EditRolePermissions(roleName string, add, remove []string) (map[string]any, int, error) {
	if len(add) == 0 && len(remove) == 0 {
		return nil, 0, errors.New("no permissions given")
	}
	var spec map[string]any
	bound := 0
	err := a.WS.Update(func(st *model.State) error {
		r, err := st.Role(roleName)
		if err != nil {
			return err
		}
		m, err := a.Module(r.Module)
		if err != nil {
			return err
		}
		ed, ok := module.AsPermissionEditor(m)
		if !ok {
			if err := whyUnavailable(m); err != nil {
				return err
			}
			return fmt.Errorf("module %s does not support role add/remove: use role update", r.Module)
		}
		next := r.Spec
		if len(add) > 0 {
			if next, err = ed.AddPermissions(next, add); err != nil {
				return err
			}
		}
		if len(remove) > 0 {
			if next, err = ed.RemovePermissions(next, remove); err != nil {
				return err
			}
		}
		if sameSpec(next, r.Spec) {
			return ErrNoChange // aborts the update: no save, no audit entry
		}
		if err := m.ValidateRole(a.roleEnv(r, st), next); err != nil {
			return fmt.Errorf("invalid %s role spec: %w", r.Module, err)
		}
		r.Spec = next
		spec, bound = next, len(st.BindingsForRole(r.ID))
		var parts []string
		for _, id := range add {
			parts = append(parts, "+"+id)
		}
		for _, id := range remove {
			parts = append(parts, "-"+id)
		}
		st.Log(a.Actor(), "role.update", roleName, strings.Join(parts, ","))
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return spec, bound, nil
}

// DeleteRole removes a role that has no bindings.
func (a *App) DeleteRole(name string) error {
	return a.WS.Update(func(st *model.State) error {
		r, err := st.Role(name)
		if err != nil {
			return err
		}
		if bs := st.BindingsForRole(r.ID); len(bs) > 0 {
			var names []string
			for _, b := range bs {
				if ag := st.AgentByID(b.AgentID); ag != nil {
					names = append(names, ag.Name)
				}
			}
			return fmt.Errorf("role %s is bound to %s: unbind first", name, strings.Join(names, ", "))
		}
		for _, o := range st.Orphans {
			if o.RoleID == r.ID {
				return fmt.Errorf("role %s has orphaned resources (%s): purge or adopt them first", name, o.ID)
			}
		}
		st.RemoveRole(r.ID)
		st.Log(a.Actor(), "role.delete", name, "")
		return nil
	})
}

// ---------- bindings ----------

// PlanBind returns what binding agent to role would change.
func (a *App) PlanBind(agentRef, roleRef, adopt string) ([]module.Change, error) {
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	ag, r, m, state, err := a.bindInputs(st, agentRef, roleRef, adopt)
	if err != nil {
		return nil, err
	}
	if err := a.guardRoleConnection(r); err != nil {
		return nil, err
	}
	ch, _, err := m.Bind(a.roleEnv(r, st), module.Target{Agent: ag, Role: r, State: state}, true)
	return ch, err
}

func (a *App) bindInputs(st *model.State, agentRef, roleRef, adopt string) (*model.Agent, *model.Role, module.Module, map[string]string, error) {
	ag, err := st.Agent(agentRef)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	r, err := st.Role(roleRef)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	m, err := a.Module(r.Module)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	var state map[string]string
	if b := st.Binding(ag.ID, r.ID); b != nil {
		state = b.State // re-bind = sync
	}
	if adopt != "" {
		o, err := st.Orphan(adopt)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		if o.RoleID != r.ID {
			return nil, nil, nil, nil, fmt.Errorf("orphan %s belongs to role %s, not %s", o.ID, o.RoleName, r.Name)
		}
		if st.Binding(ag.ID, r.ID) != nil {
			return nil, nil, nil, nil, fmt.Errorf("%s is already bound to %s", ag.Name, r.Name)
		}
		state = o.State
	}
	return ag, r, m, state, nil
}

// Bind applies the binding (idempotent: re-binding syncs it).
func (a *App) Bind(agentRef, roleRef, adopt string) ([]module.Change, error) {
	return a.BindExpiring(agentRef, roleRef, adopt, nil)
}

// BindExpiring is Bind that also sets when the binding expires. A nil
// expires leaves an existing expiry as it is (and a new binding has none);
// a zero time makes the binding permanent. Re-binding an expired binding
// with nil expires is refused: renewing it must be a deliberate choice.
func (a *App) BindExpiring(agentRef, roleRef, adopt string, expires *time.Time) ([]module.Change, error) {
	defer guardInterrupt()()
	var changes []module.Change
	var failure error
	err := a.WS.Update(func(st *model.State) error {
		ag, r, m, state, err := a.bindInputs(st, agentRef, roleRef, adopt)
		if err != nil {
			return err
		}
		if b := st.Binding(ag.ID, r.ID); b != nil && expires == nil && b.Expired(time.Now()) {
			return fmt.Errorf("the binding %s/%s expired at %s: renew it with --for or --until, make it permanent with --permanent, or remove it with `agentctl expire`", ag.Name, r.Name, b.ExpiresAt.Format(time.RFC3339))
		}
		permanent := expires != nil && expires.IsZero()
		if permanent {
			expires = nil
		}
		if err := a.guardRoleConnection(r); err != nil {
			return err
		}
		env := a.roleEnv(r, st)
		target := module.Target{Agent: ag, Role: r, State: state}
		ch, newState, err := m.Bind(env, target, false)
		if err != nil {
			if st.Binding(ag.ID, r.ID) != nil {
				return err
			}
			// The apply may have created some resources before failing.
			// Record the binding with the state a plan reports now, so a
			// retry finishes it and unbind/delete can clean it up.
			plan, partial, perr := m.Bind(env, target, true)
			if perr != nil || len(partial) == 0 || !anyExists(plan) {
				return err
			}
			st.Bindings = append(st.Bindings, &model.Binding{ID: model.NewID("bi"), AgentID: ag.ID, RoleID: r.ID, State: partial, Incomplete: true, ExpiresAt: expires, CreatedAt: time.Now().UTC(), CreatedBy: a.Actor()})
			if adopt != "" {
				st.RemoveOrphan(adopt)
			}
			st.Log(a.Actor(), "bind.failed", ag.Name+"/"+r.Name, err.Error())
			failure = fmt.Errorf("%w\nthe binding is recorded as incomplete: run `agentctl bind %s %s` again to finish it, or unbind it", err, ag.Name, r.Name)
			return nil
		}
		changes = ch
		if b := st.Binding(ag.ID, r.ID); b != nil {
			b.State = newState
			b.Incomplete = false
			detail := summarize(ch)
			switch {
			case permanent:
				b.ExpiresAt = nil
				detail += "; no expiry"
			case expires != nil:
				b.ExpiresAt = expires
				detail += "; expires " + expires.Format(time.RFC3339)
			}
			st.Log(a.Actor(), "bind.sync", ag.Name+"/"+r.Name, detail)
			return nil
		}
		st.Bindings = append(st.Bindings, &model.Binding{ID: model.NewID("bi"), AgentID: ag.ID, RoleID: r.ID, State: newState, ExpiresAt: expires, CreatedAt: time.Now().UTC(), CreatedBy: a.Actor()})
		detail := summarize(ch)
		if expires != nil {
			detail += "; expires " + expires.Format(time.RFC3339)
		}
		if adopt != "" {
			st.RemoveOrphan(adopt)
			detail = "adopted " + adopt + "; " + detail
		}
		st.Log(a.Actor(), "bind", ag.Name+"/"+r.Name, detail)
		return nil
	})
	if err == nil {
		err = failure
	}
	a.ensureRenewalOf(agentRef) // a running agent whose renewal process died gets one again
	return changes, err
}

// anyExists reports whether a plan shows at least one resource that already
// exists (noop/keep), i.e. a failed apply left something behind.
func anyExists(ch []module.Change) bool {
	for _, c := range ch {
		if c.Op == "noop" || c.Op == "keep" {
			return true
		}
	}
	return false
}

func summarize(ch []module.Change) string {
	var parts []string
	for _, c := range ch {
		if c.Op == "noop" {
			continue
		}
		parts = append(parts, c.Op+" "+c.Resource)
	}
	if len(parts) == 0 {
		return "no changes"
	}
	return strings.Join(parts, "; ")
}

// PlanUnbind returns what deleting the binding's resources would change.
func (a *App) PlanUnbind(agentRef, roleRef string) ([]module.Change, error) {
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	ag, err := st.Agent(agentRef)
	if err != nil {
		return nil, err
	}
	r, err := st.Role(roleRef)
	if err != nil {
		return nil, err
	}
	b := st.Binding(ag.ID, r.ID)
	if b == nil {
		return nil, fmt.Errorf("%s is not bound to %s", ag.Name, r.Name)
	}
	m, err := a.Module(r.Module)
	if err != nil {
		return nil, err
	}
	return m.Unbind(a.roleEnv(r, st), module.Target{Agent: ag, Role: r, State: b.State}, true)
}

// Unbind removes one binding, deleting or keeping its resources.
func (a *App) Unbind(agentRef, roleRef string, mode DeleteMode) error {
	return a.unbindWith(agentRef, roleRef, mode, nil)
}

// unbindWith is Unbind; with, when set, changes the state in the same write.
func (a *App) unbindWith(agentRef, roleRef string, mode DeleteMode, with func(st *model.State, ag *model.Agent, r *model.Role)) error {
	defer guardInterrupt()()
	var agentID string
	err := a.WS.Update(func(st *model.State) error {
		ag, err := st.Agent(agentRef)
		if err != nil {
			return err
		}
		r, err := st.Role(roleRef)
		if err != nil {
			return err
		}
		b := st.Binding(ag.ID, r.ID)
		if b == nil {
			return fmt.Errorf("%s is not bound to %s", ag.Name, r.Name)
		}
		agentID = ag.ID
		if err := a.releaseBinding(st, ag, r, b, mode); err != nil {
			return err
		}
		if with != nil {
			with(st, ag, r)
		}
		return nil
	})
	if err == nil {
		a.dropStaleCredentials(agentID)
	}
	return err
}

// warnOut receives warnings from cleanup that must not fail the command.
var warnOut io.Writer = os.Stderr

// dropStaleCredentials removes an unbound role's credentials from the local
// folders of the given agents (each once). It does nothing for an agent with
// no credentials folder yet, and nothing at all after an interrupt.
//
//   - Agent not running: the credential files and credentials.env are deleted.
//     No cloud call is made; the next start or `creds --write` issues them again.
//   - Agent running: the folder is rewritten from its remaining bindings. If
//     that fails, a warning says so and the old files stay until the next
//     `creds --write`.
//
// control-token is never touched. Tokens that were already issued are not
// revoked; they expire on their own.
func (a *App) dropStaleCredentials(agentIDs ...string) {
	seen := map[string]bool{}
	for _, id := range agentIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if Interrupted() {
			return
		}
		credDir := a.WS.LocalPath("agents", id, "credentials")
		if _, err := os.Stat(credDir); err != nil {
			continue
		}
		st, err := a.Load()
		if err != nil {
			continue
		}
		ag, err := st.Agent(id)
		if err != nil {
			continue
		}
		if !a.agentRunning(ag) {
			ents, _ := os.ReadDir(credDir)
			for _, e := range ents {
				if e.Name() == control.TokenFile {
					continue
				}
				if err := os.RemoveAll(filepath.Join(credDir, e.Name())); err != nil {
					fmt.Fprintf(warnOut, "warning: could not remove %s from the credentials of %s: %v\n", e.Name(), ag.Name, err)
				}
			}
			continue
		}
		ag, is, err := a.IssueCredentials(id, "")
		if err == nil && len(is.Errors) > 0 {
			err = errors.New(strings.Join(is.Errors, "; "))
		}
		if err == nil {
			_, err = a.WriteCredentials(ag, is)
		}
		if err != nil {
			fmt.Fprintf(warnOut, "warning: the unbound role's credential files may still be in the credentials folder of %s (%v); run `agentctl creds %s --write`\n", ag.Name, err, ag.Name)
		}
	}
}

func (a *App) agentRunning(ag *model.Agent) bool {
	rt, err := runtime.Get(ag.Runtime.Type)
	if err != nil {
		return false
	}
	st, _ := rt.Status(ag)
	return st == model.StatusRunning
}

// ExpiredBinding is a binding whose expiry has passed.
type ExpiredBinding struct {
	BindingID string    `json:"binding_id"`
	Agent     string    `json:"agent"`
	Role      string    `json:"role"`
	Module    string    `json:"module"`
	ExpiresAt time.Time `json:"expires_at"`
	Error     string    `json:"error,omitempty"` // set by Expire when removal failed
}

// ListExpired returns every binding that has expired, oldest expiry first.
func (a *App) ListExpired() ([]ExpiredBinding, error) {
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	var out []ExpiredBinding
	for _, b := range st.Bindings {
		if !b.Expired(now) {
			continue
		}
		ag, r := st.AgentByID(b.AgentID), st.RoleByID(b.RoleID)
		if ag == nil || r == nil {
			continue
		}
		out = append(out, ExpiredBinding{BindingID: b.ID, Agent: ag.Name, Role: r.Name, Module: r.Module, ExpiresAt: *b.ExpiresAt})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ExpiresAt.Before(out[j].ExpiresAt) })
	return out, nil
}

// Expire removes the given expired bindings and deletes their cloud
// resources. It keeps going after a failure and records it in Error. A
// binding that was renewed since it was listed is left alone.
func (a *App) Expire(items []ExpiredBinding) []ExpiredBinding {
	defer guardInterrupt()()
	var affected []string
	for i := range items {
		it := &items[i]
		it.Error = ""
		if Interrupted() {
			it.Error = "interrupted before this one was started"
			continue
		}
		if it.BindingID == "" {
			it.Error = "no binding id: list expired bindings with ListExpired (agentctl expire) first"
			continue
		}
		var agentID string
		err := a.WS.Update(func(st *model.State) error {
			// By binding id, so an agent or role deleted and re-created
			// under the same name since the listing is never touched.
			var b *model.Binding
			for i := range st.Bindings {
				if st.Bindings[i].ID == it.BindingID {
					b = st.Bindings[i]
				}
			}
			if b == nil || !b.Expired(time.Now()) {
				return nil // already removed, or renewed since it was listed
			}
			ag, r := st.AgentByID(b.AgentID), st.RoleByID(b.RoleID)
			if ag == nil || r == nil {
				return fmt.Errorf("binding %s refers to a missing agent or role", b.ID)
			}
			agentID = ag.ID
			exp := b.ExpiresAt.Format(time.RFC3339)
			if err := a.releaseBinding(st, ag, r, b, ModeDelete); err != nil {
				return err
			}
			st.Log(a.Actor(), "unbind.expired", ag.Name+"/"+r.Name, "binding expired at "+exp)
			return nil
		})
		if err != nil {
			it.Error = err.Error()
		} else if agentID != "" {
			affected = append(affected, agentID)
		}
	}
	a.dropStaleCredentials(affected...)
	return items
}

// PurgeOrphan deletes an orphan's cloud resources.
func (a *App) PurgeOrphan(id string) error {
	defer guardInterrupt()()
	return a.WS.Update(func(st *model.State) error {
		o, err := st.Orphan(id)
		if err != nil {
			return err
		}
		m, err := a.Module(o.Module)
		if err != nil {
			return err
		}
		role := st.RoleByID(o.RoleID)
		if role == nil {
			role = &model.Role{ID: o.RoleID, Name: o.RoleName, Module: o.Module, Spec: map[string]any{}}
		}
		ghost := &model.Agent{ID: "", Name: o.FormerAgent}
		if _, err := m.Unbind(a.Env(o.Module, st), module.Target{Agent: ghost, Role: role, State: o.State}, false); err != nil {
			return err
		}
		st.RemoveOrphan(id)
		st.Log(a.Actor(), "orphan.purge", id, o.Module+"/"+o.RoleName+" from "+o.FormerAgent)
		return nil
	})
}

// ---------- permissions and credentials ----------

// ModulePerms is one binding's effective permissions.
type ModulePerms struct {
	Module string   `json:"module"`
	Role   string   `json:"role"`
	Items  []string `json:"items"`
	Error  string   `json:"error,omitempty"`
	// Expiry is "expires in 3h12m" or "EXPIRED" for a time-boxed binding.
	Expiry string `json:"expiry,omitempty"`
}

// Effective returns what the agent can do, per binding.
func (a *App) Effective(agentRef, onlyModule string) ([]ModulePerms, error) {
	st, err := a.Load()
	if err != nil {
		return nil, err
	}
	ag, err := st.Agent(agentRef)
	if err != nil {
		return nil, err
	}
	var out []ModulePerms
	for _, b := range st.BindingsForAgent(ag.ID) {
		r := st.RoleByID(b.RoleID)
		if r == nil || (onlyModule != "" && r.Module != onlyModule) {
			continue
		}
		mp := ModulePerms{Module: r.Module, Role: r.Name, Expiry: b.ExpiryText(time.Now())}
		m, err := a.Module(r.Module)
		if err == nil {
			mp.Items, err = m.Effective(a.roleEnv(r, st), module.Target{Agent: ag, Role: r, State: b.State})
		}
		if err != nil {
			mp.Error = err.Error()
		}
		if b.Incomplete {
			msg := fmt.Sprintf("binding incomplete (an apply failed partway): run `agentctl bind %s %s` again", ag.Name, r.Name)
			if mp.Error != "" {
				msg += "; " + mp.Error
			}
			mp.Error = msg
		}
		out = append(out, mp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Module != out[j].Module {
			return out[i].Module < out[j].Module
		}
		return out[i].Role < out[j].Role
	})
	return out, nil
}

// Issued is the merged credentials for an agent.
type Issued struct {
	Env      map[string]string
	Files    map[string]string
	Expires  *time.Time
	Errors   []string
	Warnings []string
	// Attempted is the number of non-expired bindings credentials were
	// requested for; Failed how many of them had an error.
	Attempted, Failed int
	Partial           bool // issued for one module only: WriteCredentials must not prune other files
	// Roles lists the bindings that were issued (no values), and FailedRoles the
	// "module/role" of those that were not.
	Roles       []IssuedRole
	FailedRoles []string
	// Incomplete: a role is missing (it failed and had no earlier credentials),
	// so WriteCredentials must not prune files or rewrite credentials.env.
	Incomplete bool

	from, fileFrom map[string]string // env var or file -> the role that set it
}

// IssuedRole is one issued binding.
type IssuedRole struct {
	Module, Role string
	Expires      *time.Time
}

// IssueCredentials mints fresh credentials for every binding of the agent.
func (a *App) IssueCredentials(agentRef, onlyModule string) (*model.Agent, *Issued, error) {
	st, err := a.Load()
	if err != nil {
		return nil, nil, err
	}
	ag, err := st.Agent(agentRef)
	if err != nil {
		return nil, nil, err
	}
	is := newIssued(ag)
	is.Partial = onlyModule != ""
	for _, b := range st.BindingsForAgent(ag.ID) {
		r := st.RoleByID(b.RoleID)
		if r == nil || (onlyModule != "" && r.Module != onlyModule) {
			continue
		}
		if b.Expired(time.Now()) {
			is.Warnings = append(is.Warnings, expiredWarning(r, b))
			continue
		}
		is.Attempted++
		c, err := a.issueOne(st, ag, b, r)
		is.add(r, c, err)
	}
	return ag, is, nil
}

func expiredWarning(r *model.Role, b *model.Binding) string {
	return fmt.Sprintf("binding %s/%s expired at %s: no credentials issued (run `agentctl expire` to remove it, or bind again with --for)", r.Module, r.Name, b.ExpiresAt.Format(time.RFC3339))
}

// issueOne asks the role's module for the binding's credentials. Errors name
// the role ("module/role: ...").
func (a *App) issueOne(st *model.State, ag *model.Agent, b *model.Binding, r *model.Role) (*module.Credentials, error) {
	m, err := a.Module(r.Module)
	if err != nil {
		return nil, err
	}
	if err = a.guardRoleConnection(r); err == nil {
		var c *module.Credentials
		if c, err = m.Credentials(a.roleEnv(r, st), module.Target{Agent: ag, Role: r, State: b.State}); err == nil {
			return c, nil
		}
	}
	return nil, fmt.Errorf("%s/%s: %w", r.Module, r.Name, err)
}

func newIssued(ag *model.Agent) *Issued {
	return &Issued{Env: map[string]string{
		"AGENTCTL_AGENT_ID":        ag.ID,
		"AGENTCTL_AGENT_NAME":      ag.Name,
		"AGENTCTL_CREDENTIALS_DIR": runtime.CredDirVar,
	}, Files: map[string]string{}, from: map[string]string{}, fileFrom: map[string]string{}}
}

// add records one role's outcome: its error (if any) and, when c is not nil,
// its credentials merged into the whole. A role that failed may still bring
// the credentials it had before (c and err both set): the renewal process
// keeps a failed role's old files that way. A role with neither is missing
// from the result (Incomplete).
func (is *Issued) add(r *model.Role, c *module.Credentials, err error) {
	if err != nil {
		is.Errors = append(is.Errors, err.Error())
		is.Failed++
		is.FailedRoles = append(is.FailedRoles, r.Module+"/"+r.Name)
		if c == nil {
			is.Incomplete = true
		}
	}
	if c == nil {
		return
	}
	if err == nil {
		is.Roles = append(is.Roles, IssuedRole{Module: r.Module, Role: r.Name, Expires: c.Expires})
	}
	badKey := false
	for k, v := range c.Env {
		if !runtime.ValidEnvKey(k) {
			if !badKey && err == nil {
				is.Failed++
				is.FailedRoles = append(is.FailedRoles, r.Module+"/"+r.Name)
				badKey = true
			}
			if err == nil {
				is.Errors = append(is.Errors, fmt.Sprintf("%s/%s: invalid environment variable name %q", r.Module, r.Name, k))
			}
			continue
		}
		if prev, ok := is.Env[k]; ok && prev != v && is.from[k] != "" {
			is.Warnings = append(is.Warnings, fmt.Sprintf("%s is set by roles %s and %s; %s wins (use the per-role files in the credentials folder for the other)", k, is.from[k], r.Name, r.Name))
		}
		is.Env[k] = v
		is.from[k] = r.Name
	}
	for k, v := range c.Files {
		if old, ok := is.Files[k]; ok {
			if k == "aws-credentials" {
				v = old + "\n" + v // several AWS roles: one profile each
			} else {
				is.Warnings = append(is.Warnings, fmt.Sprintf("file %s is written by roles %s and %s; %s wins", k, is.fileFrom[k], r.Name, r.Name))
			}
		}
		is.Files[k] = v
		is.fileFrom[k] = r.Name
	}
	if c.Expires != nil && (is.Expires == nil || c.Expires.Before(*is.Expires)) {
		is.Expires = c.Expires
	}
}

// WriteCredentials writes credential files and credentials.env into the
// agent's local folder, returning the folder.
func (a *App) WriteCredentials(ag *model.Agent, is *Issued) (string, error) {
	agentDir, err := a.WS.AgentDir(ag.ID)
	if err != nil {
		return "", err
	}
	credDir := filepath.Join(agentDir, "credentials")
	// Docker agents may run as a non-root user, so the mounted folder must be
	// readable by everyone inside the container. On the host it stays private:
	// the agent folder above it is 0700.
	dirMode, fileMode := os.FileMode(0o700), os.FileMode(0o600)
	if ag.Runtime.Type == "docker" {
		dirMode, fileMode = 0o755, 0o644
	}
	// The agent can write its own folder (a Docker agent mounts it), so every
	// access goes through safefs: no link in place of the credentials folder
	// can make a chmod or a write land somewhere else.
	ad, err := safefs.Open(agentDir)
	if err != nil {
		return "", err
	}
	if err := ad.Chmod(".", 0o700); err != nil {
		ad.Close()
		return "", err
	}
	ad.Close()
	cd, err := safefs.OpenCreate(agentDir, "credentials")
	if err != nil {
		return "", err
	}
	defer cd.Close()
	if err := cd.Chmod(".", dirMode); err != nil {
		return "", err
	}
	for name, content := range is.Files {
		if strings.ContainsAny(name, `/\`) || name == "." || name == ".." || name == "credentials.env" || name == control.TokenFile || name == control.CAFile || name == agentrun.KeyFile || name == agentrun.ExpiryFile {
			return "", fmt.Errorf("module returned unsafe file name %q", name)
		}
		if err := cd.WriteFile(name, []byte(content), fileMode); err != nil {
			return "", err
		}
	}
	// Drop files from roles that were unbound, so a running agent does not
	// keep old credentials (a PAT, a kubeconfig) on disk.
	if !is.Partial && !is.Incomplete {
		names, _, err := cd.Names(100000)
		if err != nil {
			return "", err
		}
		for _, n := range names {
			if _, keep := is.Files[n]; keep || n == "credentials.env" || n == control.TokenFile || n == control.CAFile || n == agentrun.KeyFile || n == agentrun.ExpiryFile {
				continue
			}
			if err := cd.RemoveAll(n); err != nil {
				return "", err
			}
		}
	}
	if !is.Partial { // a one-module issue knows only its own expiry
		if is.Expires != nil {
			if err := cd.WriteFile(agentrun.ExpiryFile, []byte(is.Expires.UTC().Format(time.RFC3339)+"\n"), fileMode); err != nil {
				return "", err
			}
		} else if err := cd.Remove(agentrun.ExpiryFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	rt, err := runtime.Get(ag.Runtime.Type)
	if err != nil {
		return "", err
	}
	if is.Incomplete {
		return credDir, nil // the missing role's environment is still in credentials.env
	}
	env := runtime.ExpandEnv(is.Env, rt.CredDir(agentDir))
	var b strings.Builder
	for _, k := range runtime.SortedKeys(env) {
		b.WriteString(runtime.DotenvLine(k, env[k]) + "\n")
	}
	if err := cd.WriteFile("credentials.env", []byte(b.String()), fileMode); err != nil {
		return "", err
	}
	return credDir, nil
}

// writeAtomic replaces path so a running agent never reads a half-written file.
func writeAtomic(path string, data []byte, mode os.FileMode) error {
	return control.WriteFileAtomic(path, data, mode)
}

// StartAgent issues credentials, writes them, and starts the agent's sandbox.
func (a *App) StartAgent(ref string) (*model.Agent, error) {
	return a.startAgent(ref, startOpts{})
}

// startOpts are for the restarter (keep.go). restart marks a start the
// restarter makes under wish generation gen; locked says the caller already
// holds the agent's keep lock; ctx cancels a build of the sandbox; beforeStart
// is a test seam that runs after the last check and before the sandbox starts.
type startOpts struct {
	restart, locked bool
	gen             string
	ctx             context.Context
	beforeStart     func()
	afterStart      func() // test seam: runs right after the sandbox started
}

func (a *App) startAgent(ref string, o startOpts) (*model.Agent, error) {
	if !o.locked {
		if st, err := a.Load(); err == nil {
			if cur, err := st.Agent(ref); err == nil && keepEligible(cur) {
				// One start or stop of an agent at a time, restarts included.
				unlock, err := a.lockWait(keepLockName(cur.ID), keepLockWait)
				if err != nil {
					return nil, fmt.Errorf("%s: %w; try again in a moment", cur.Name, err)
				}
				defer unlock()
			}
		}
	}
	if o.restart && o.ctx != nil {
		// the build of the sandbox follows the restart's context (a stop cancels it)
		a.mu.Lock()
		old := a.Ctx
		a.Ctx = o.ctx
		a.mu.Unlock()
		defer func() { a.mu.Lock(); a.Ctx = old; a.mu.Unlock() }()
	}
	// Managed agents: check what they need before anything is issued.
	var mgdEnv map[string]string
	var mgdKey, mgdKeyKind string
	var mounts *runtime.ManagedMounts
	if st0, err := a.Load(); err == nil {
		if cur, err := st0.Agent(ref); err == nil && cur.Runtime.Type == "remote" {
			_, err := runtime.Remote{}.Start(runtime.Spec{})
			return nil, err // before anything is issued
		} else if err == nil && cur.Managed != nil {
			if cur.Runtime.Type == "docker" {
				// An image agentctl made follows the agent's commands: the
				// older :local tag, or one built before the commands changed,
				// is replaced by the current generated image.
				img, _, err := a.ManagedImage(cur.Kind, cur.Runtime.Image, cur.Managed.Commands)
				if err != nil {
					return nil, err
				}
				if img != cur.Runtime.Image {
					old := cur.Runtime.Image
					if err := a.setAgentImage(cur.ID, img); err != nil {
						return nil, err
					}
					cur.Runtime.Image = img
					if old == images.LegacyTag(cur.Kind) {
						// said once: the agent is on the new image from now on
						a.notice(legacyImageNote(cur.Name, img))
						_ = a.WS.Update(func(st *model.State) error {
							st.Log(a.Actor(), "agent.image-moved", cur.Name, "from="+old+" to="+img+" (node, npm and python are no longer in the image)")
							return nil
						})
					}
				}
			}
			if mgdEnv, mgdKey, err = a.PreflightManaged(cur.Kind, cur.Runtime.Type, cur.Runtime.Image, *cur.Managed, st0.Secrets); err != nil {
				return nil, err
			}
			if cur.Runtime.Type == "docker" {
				mgdKeyKind = agentrun.DockerKeyKind(cur.Kind, st0.Secrets, st0.ClaudeSignIn())
			}
			if cur.Runtime.Type == "docker" {
				d := runtime.Docker{Bin: runtime.DockerBin()}
				if err := d.Available(); err != nil {
					return nil, err
				}
				bin, src, err := a.agentBinary(d, cur.Runtime.Image)
				if err != nil {
					return nil, err
				}
				a.notice("agentctl in the container: " + src + " " + bin)
				mounts = &runtime.ManagedMounts{Binary: bin, ReadOnly: a.readOnlyRoot(cur.Kind)}
			}
		}
	}
	ag, is, err := a.IssueCredentials(ref, "")
	if err != nil {
		return nil, err
	}
	if len(is.Errors) > 0 {
		return nil, errors.New("could not issue credentials:\n  " + strings.Join(is.Errors, "\n  "))
	}
	if _, err := a.WriteCredentials(ag, is); err != nil {
		return nil, err
	}
	rt, err := runtime.Get(ag.Runtime.Type)
	if err != nil {
		return nil, err
	}
	agentDir, _ := a.WS.AgentDir(ag.ID)
	// Issue the token only once the start can go ahead: a running agent keeps
	// the token it has, and a failed start leaves no valid token behind.
	if st, _ := rt.Status(ag); st == model.StatusRunning {
		return nil, fmt.Errorf("agent %s is already running", ag.Name)
	}
	a.removeSecret(ag.ID) // leftovers of a crash or reboot
	// A new run number for the renewal process (after the "already running"
	// check: a refused start must not end the running agent's renewal).
	renewRun := ""
	if renewalWanted(ag) {
		if renewRun, err = a.beginRenewalRun(ag.ID); err != nil {
			return nil, fmt.Errorf("prepare credential renewal: %w", err)
		}
	}
	env := map[string]string{}
	for k, v := range is.Env {
		env[k] = v
	}
	a.clearHeartbeat(ag.ID) // a fresh run shows nothing until it clocks in
	cenv, err := a.issueControlToken(ag, filepath.Join(agentDir, "credentials"))
	if err != nil {
		return nil, err
	}
	for k, v := range cenv {
		env[k] = v
	}
	failKey := ""
	if keepEligible(ag) {
		// signs the supervisor's report of why a turn failed; the host keeps its copy
		failKey = newGen() + newGen()
		env[agentrun.FailureKeyEnv] = failKey
	}
	startAg := ag
	if ag.Managed != nil {
		for k, v := range mgdEnv {
			env[k] = v
		}
		if startAg, err = a.prepareManaged(ag, agentDir, env, mounts); err != nil {
			a.startCleanup(ag.ID, agentDir)
			return nil, err
		}
		if mounts != nil {
			user, uid, gid, uerr := a.containerUser(mounts.Workdir, agentDir)
			if uerr != nil {
				a.startCleanup(ag.ID, agentDir)
				return nil, uerr
			}
			mounts.User = user
			if uid >= 0 && uid != os.Getuid() {
				// A root operator: hand the container user what it must write.
				if err := chownTree(agentDir, uid, gid, "credentials"); err != nil {
					a.startCleanup(ag.ID, agentDir)
					return nil, fmt.Errorf("give the agent folder to the container user: %w", err)
				}
				if mounts.Workdir != "" {
					// Never change the ownership of a folder the operator chose.
					if u, _, ok := fileOwner(mounts.Workdir); ok && u != uid {
						a.startCleanup(ag.ID, agentDir)
						return nil, fmt.Errorf("the working folder %s belongs to uid %d, but the container would run as uid %d: run agentctl as a non-root user, or chown %s to %d yourself, or set --container-user to a non-root uid that owns it", mounts.Workdir, u, uid, mounts.Workdir, uid)
					}
				}
			}
			if mounts.Secret, err = a.writeSecret(ag.ID, mgdKey, uid, gid); err != nil {
				a.startCleanup(ag.ID, agentDir)
				return nil, err
			}
			env[agentrun.KeyFileEnv] = agentrun.SecretMount + "/" + agentrun.KeyFile
			if mgdKeyKind != "" {
				env[agentrun.KeyKindEnv] = mgdKeyKind
			}
		}
	}
	if o.restart {
		// the last look before the sandbox starts: a stop wins
		if !a.keepStillWanted(ag.ID, o.gen) {
			a.startCleanup(ag.ID, agentDir)
			return nil, errKeepStopped
		}
		if o.beforeStart != nil {
			o.beforeStart()
		}
	}
	if !o.restart {
		// The wish is written BEFORE the sandbox starts, so a crash between the
		// two cannot leave a running agent without one; it is undone below
		// when the start fails.
		st0, _ := a.Load()
		a.keepBegin(ag, st0, failKey)
	}
	handle, err := rt.Start(runtime.Spec{Agent: startAg, AgentDir: agentDir, Env: env, Managed: mounts,
		HostGateway: strings.HasPrefix(env["AGENTCTL_CONTROL_URL"], "tls://"+dockerHost+":")})
	if err != nil {
		a.startCleanup(ag.ID, agentDir)
		if !o.restart {
			a.keepStop(ag.ID, false)
		}
		return nil, err
	}
	if o.afterStart != nil {
		o.afterStart()
	}
	err = a.WS.Update(func(st *model.State) error {
		cur, err := st.Agent(ag.ID)
		if err != nil {
			return err
		}
		cur.Runtime.Handle = handle
		cur.Status = model.StatusRunning
		st.Log(a.Actor(), "agent.start", cur.Name, rt.Name()+" "+handle)
		ag = cur
		return nil
	})
	if err != nil {
		// The sandbox is running but the state could not say so (for example
		// the agent was deleted meanwhile): do not leave it behind.
		cp := *startAg
		cp.Runtime.Handle = handle
		_ = rt.Stop(&cp)
		a.startCleanup(ag.ID, agentDir)
		a.removeSecret(ag.ID)
		if !o.restart {
			a.keepStop(ag.ID, false)
		}
	} else if o.restart {
		// right after the start: a stop that came in meanwhile wins
		if !a.keepConfirm(ag.ID, o.gen, failKey) {
			a.endRenewalRun(ag.ID)
			_ = a.stopAgent(ag.ID, true)
			return nil, errKeepStopped
		}
	}
	if err == nil && !o.restart && ag.Runtime.Type == "docker" && ag.Managed != nil {
		a.warnIfUnreachable(ag.Runtime.Image)
	}
	if renewRun != "" {
		if err != nil {
			a.endRenewalRun(ag.ID)
		} else {
			a.startRenewal(ag, renewRun)
		}
	}
	return ag, err
}

// Executable is how the supervisor command finds this binary (a variable for
// tests). The path is computed at every start and never stored.
var Executable = os.Executable

// prepareManaged returns a copy of ag whose command is the supervisor, writes
// the supervisor's non-secret description into the agent folder and adds its
// environment (env is changed).
//
// With mounts set (docker) the supervisor is the binary mounted in the
// container, paths in env and the command are container paths, and mounts is
// completed with the working folder.
func (a *App) prepareManaged(ag *model.Agent, agentDir string, env map[string]string, mounts *runtime.ManagedMounts) (*model.Agent, error) {
	cp := *ag
	if mounts != nil {
		cp.Runtime.Command = []string{runtime.ContainerBinary, "agent-run", ag.ID}
	} else {
		exe, err := Executable()
		if err != nil {
			return nil, fmt.Errorf("cannot find the agentctl binary to supervise the agent: %w", err)
		}
		cp.Runtime.Command = []string{exe, "agent-run", ag.ID}
	}
	def := filepath.Join(agentDir, "work") // holds no credentials or tokens: those are in ../credentials
	if cp.Runtime.Workdir == "" {
		cp.Runtime.Workdir = def
	}
	if abs, err := filepath.Abs(cp.Runtime.Workdir); err == nil {
		cp.Runtime.Workdir = abs
	}
	if err := os.MkdirAll(cp.Runtime.Workdir, 0o700); err != nil {
		return nil, err
	}
	// Resolve symlinks (the folder and every parent) before the check, and use
	// the resolved path from here on, so a link cannot point the agent at the
	// workspace's tokens after the check.
	resolved, err := checkManagedWorkdir(cp.Runtime.Workdir, def, a.WS.LocalPath())
	if err != nil {
		return nil, err
	}
	cp.Runtime.Workdir = resolved
	if r, err := evalExisting(def); err == nil {
		def = r
	}
	agentrun.ClearControl(agentDir) // the state says what the schedule is
	agentrun.ClearFailure(agentDir) // a start begins with no report of why the last run failed
	rulesHash, err := a.writeCommandRules(ag, agentDir, resolved, mounts != nil)
	if err != nil {
		return nil, err
	}
	if rulesHash != "" {
		env[agentrun.RulesHashEnv] = rulesHash
		if mounts != nil {
			// a second, read-only mount over the file in the read-write agent mount
			mounts.Rules = filepath.Join(agentDir, agentrun.RulesFile)
		}
	}
	if err := agentrun.WriteLaunch(agentDir, agentrun.Launch{Kind: ag.Kind, Name: ag.Name, Spec: *ag.Managed}); err != nil {
		return nil, err
	}
	if st, lerr := a.Load(); lerr == nil {
		notes, err := a.prepareReadable(st, ag, agentDir, mounts)
		if err != nil {
			return nil, fmt.Errorf("prepare the transcripts %s may read: %w", ag.Name, err)
		}
		for _, n := range notes {
			a.notice(n)
		}
	}
	if mounts != nil {
		cdir := runtime.ContainerAgentDir(ag.ID)
		home := filepath.Join(agentDir, "home")
		if err := os.MkdirAll(home, 0o700); err != nil {
			return nil, err
		}
		if cp.Runtime.Workdir == def {
			cp.Runtime.Workdir = cdir + "/work"
		} else {
			mounts.Workdir, cp.Runtime.Workdir = cp.Runtime.Workdir, runtime.ContainerWorkdir
		}
		env["AGENTCTL_AGENT_DIR"] = cdir
		env["HOME"] = cdir + "/home"
	} else {
		env["AGENTCTL_AGENT_DIR"] = agentDir
	}
	env["AGENTCTL_HEARTBEAT_INTERVAL"] = (a.WS.HeartbeatInterval() / 2).String()
	return &cp, nil
}

// StopAgent stops the agent's sandbox and wipes its credential files and its
// secret folder, also when stopping the sandbox fails (the error is returned
// after the cleanup, and the agent stays marked as it was).
func (a *App) StopAgent(ref string) error {
	// "Do not run" goes first, with a new generation, so a restart that is under
	// way sees it before it starts the sandbox or right after, and gives up.
	// Then wait a short while for that restart to finish; if it does not, stop
	// anyway (a restart that finishes later notices and stops its own sandbox).
	// If the stop itself fails the agent keeps running without a wish: it is not
	// restarted if it dies, and `agent start` brings the wish back.
	if st, err := a.Load(); err == nil {
		if ag, err := st.Agent(ref); err == nil && keepEligible(ag) {
			a.keepStop(ag.ID, false)
			if unlock, err := a.lockWait(keepLockName(ag.ID), keepLockWait); err == nil {
				defer unlock()
			}
		}
	}
	return a.stopAgent(ref, true)
}

// stopAgent is StopAgent without the lock and the wish (the restarter holds
// the lock, and a stop that came in has already cleared the wish).
func (a *App) stopAgent(ref string, _ bool) error {
	var stopErr error
	err := a.WS.Update(func(st *model.State) error {
		ag, err := st.Agent(ref)
		if err != nil {
			return err
		}
		rt, err := runtime.Get(ag.Runtime.Type)
		if err != nil {
			return err
		}
		if stopErr = rt.Stop(ag); stopErr == nil {
			ag.Status = model.StatusStopped
			st.Log(a.Actor(), "agent.stop", ag.Name, "")
		}
		a.removeSecret(ag.ID)
		a.wipeCredentials(ag.ID) // the credentials folder and the token, under the control lock
		return nil
	})
	if err != nil {
		return err
	}
	return stopErr
}

// RefreshRunning re-issues credentials for every running agent and, if
// rotate is set, rotates the control token of each local one. It returns the
// per-agent result and the names whose token was rotated.
func (a *App) RefreshRunning(rotate bool) (map[string]error, []string, error) {
	st, err := a.Load()
	if err != nil {
		return nil, nil, err
	}
	a.RefreshStatus(st)
	out := map[string]error{}
	var rotated []string
	for _, ag := range st.Agents {
		if ag.Status != model.StatusRunning {
			continue
		}
		_, is, err := a.IssueCredentials(ag.ID, "")
		if err == nil && len(is.Errors) > 0 {
			err = errors.New(strings.Join(is.Errors, "; "))
		}
		if err == nil {
			_, err = a.WriteCredentials(ag, is)
		}
		if err == nil && rotate {
			ok, rerr := a.RotateToken(ag, 0)
			if ok {
				rotated = append(rotated, ag.Name) // audited even if a later step failed
			}
			if rerr != nil {
				err = fmt.Errorf("rotating the control token: %w", rerr)
			}
		}
		out[ag.Name] = err
		a.EnsureRenewal(ag)
	}
	if aerr := a.auditRotations(rotated, 0); aerr != nil {
		fmt.Fprintf(os.Stderr, "warning: rotated %d token(s) but could not write the audit entry: %v\n", len(rotated), aerr)
	}
	return out, rotated, nil
}

// sameSpec compares specs as JSON, so a plugin's answer (where numbers come
// back as float64 and lists as []any) equals an unchanged spec.
func sameSpec(a, b map[string]any) bool {
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return reflect.DeepEqual(a, b)
	}
	return bytes.Equal(ja, jb)
}

// whyUnavailable explains why a module offers no optional capability when the
// reason is not "it doesn't support it": an untrusted plugin, or a plugin
// whose `info` failed.
func whyUnavailable(m module.Module) error {
	if u, ok := m.(untrusted); ok {
		return u.err()
	}
	if e, ok := m.(*module.External); ok {
		if err := e.InfoErr(); err != nil {
			return fmt.Errorf("plugin %s did not describe itself: %w", e.Name(), err)
		}
	}
	return nil
}

type pluginEntry struct {
	ext  *module.External
	mod  time.Time
	size int64
}

// cachedPlugin returns the plugin already seen at e's path if the file is
// unchanged, so one command (or a TUI session) asks it for info once.
func (a *App) cachedPlugin(e *module.External) *module.External {
	st, err := os.Stat(e.Path())
	if err != nil {
		return e
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if c, ok := a.plugins[e.Path()]; ok && c.mod.Equal(st.ModTime()) && c.size == st.Size() {
		return c.ext
	}
	if a.plugins == nil {
		a.plugins = map[string]pluginEntry{}
	}
	a.plugins[e.Path()] = pluginEntry{ext: e, mod: st.ModTime(), size: st.Size()}
	return e
}

// specDiff names the top-level keys that changed: +added, -removed, ~changed.
// Values are left out: they can be long, and the audit log is shared.
func specDiff(old, next map[string]any) string {
	var out []string
	for _, k := range sortedKeys(next) {
		if v, ok := old[k]; !ok {
			out = append(out, "+"+k)
		} else if !sameSpec(map[string]any{k: v}, map[string]any{k: next[k]}) {
			out = append(out, "~"+k)
		}
	}
	for _, k := range sortedKeys(old) {
		if _, ok := next[k]; !ok {
			out = append(out, "-"+k)
		}
	}
	return strings.Join(out, " ")
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// legacyImageNote tells, once, that an agent left the old agentctl/<kind>:local
// image. That image was built on Node and had node, npm, curl and more; the new
// one has only what the agent needs.
func legacyImageNote(name, img string) string {
	return name + " now runs in " + img + ", a smaller image that replaces the old :local one. node and npm are no longer in it (it has git, curl, jq, ps and the usual tools; gcloud when the agent needs it). If the agent needs more, build your own image and pass it with --image: agentctl never replaces an image you named."
}

// setAgentImage records the image an agent now uses.
func (a *App) setAgentImage(id, image string) error {
	return a.WS.Update(func(st *model.State) error {
		ag, err := st.Agent(id)
		if err != nil {
			return err
		}
		ag.Runtime.Image = image
		return nil
	})
}
