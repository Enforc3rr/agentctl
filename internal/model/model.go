// Package model holds the data agentctl keeps in its encrypted state file:
// State, Agent, Role, Binding, Orphan, AuditEntry and the managed-agent spec
// (managed.go). Entry points: New, NewID, ValidName, ValidateManaged.
// It is pure data and validation; it must not do I/O or import other
// agentctl packages. Changing State fields means a format-version decision
// (see docs/architecture.md).
package model

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Agent kinds. Any string is accepted; these are the common ones.
const (
	KindClaudeCode = "claude-code"
	KindCodex      = "codex"
	KindBYOK       = "byok"
	KindCustom     = "custom"
	KindProcess    = "process"
)

// Agent statuses.
const (
	StatusCreated = "created"
	StatusRunning = "running"
	StatusStopped = "stopped"
	StatusExited  = "exited"
	StatusUnknown = "unknown"
	StatusPaused  = "paused" // a paused container: left alone, never restarted
)

// Agent is one AI agent or program that holds permissions.
type Agent struct {
	ID          string            `yaml:"id" json:"id"`
	Name        string            `yaml:"name" json:"name"`
	Kind        string            `yaml:"kind" json:"kind"`
	Description string            `yaml:"description,omitempty" json:"description,omitempty"`
	Runtime     Runtime           `yaml:"runtime" json:"runtime"`
	Status      string            `yaml:"status" json:"status"`
	Labels      map[string]string `yaml:"labels,omitempty" json:"labels,omitempty"`
	CreatedAt   time.Time         `yaml:"created_at" json:"created_at"`
	CreatedBy   string            `yaml:"created_by" json:"created_by"`
	// Managed is set for agents that agentctl itself launches and supervises
	// (see ManagedSpec). Nil for every other agent.
	Managed *ManagedSpec `yaml:"managed,omitempty" json:"managed,omitempty"`
}

// Runtime says where and how an agent runs.
type Runtime struct {
	Type    string            `yaml:"type" json:"type"` // local | docker | none
	Image   string            `yaml:"image,omitempty" json:"image,omitempty"`
	Command []string          `yaml:"command,omitempty" json:"command,omitempty"`
	Workdir string            `yaml:"workdir,omitempty" json:"workdir,omitempty"`
	Env     map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
	Handle  string            `yaml:"handle,omitempty" json:"handle,omitempty"` // container id or pid
}

// Role is a reusable, named bundle of permissions for one module.
// It exists on its own and can be bound to any number of agents.
type Role struct {
	ID          string         `yaml:"id" json:"id"`
	Name        string         `yaml:"name" json:"name"`
	Module      string         `yaml:"module" json:"module"`
	Description string         `yaml:"description,omitempty" json:"description,omitempty"`
	Spec        map[string]any `yaml:"spec" json:"spec"`
	CreatedAt   time.Time      `yaml:"created_at" json:"created_at"`
	CreatedBy   string         `yaml:"created_by" json:"created_by"`
}

// Binding joins an agent to a role. State is what the module created for it
// (for example the ARN of the IAM role made for this agent).
type Binding struct {
	ID      string            `yaml:"id" json:"id"`
	AgentID string            `yaml:"agent_id" json:"agent_id"`
	RoleID  string            `yaml:"role_id" json:"role_id"`
	State   map[string]string `yaml:"state,omitempty" json:"state,omitempty"`
	// Incomplete is set when an apply failed partway; bind again to finish.
	Incomplete bool      `yaml:"incomplete,omitempty" json:"incomplete,omitempty"`
	CreatedAt  time.Time `yaml:"created_at" json:"created_at"`
	CreatedBy  string    `yaml:"created_by" json:"created_by"`
	// ExpiresAt makes the binding time-boxed: no credentials are issued after
	// it, and `agentctl expire` removes it. Nil means no expiry.
	ExpiresAt *time.Time `yaml:"expires_at,omitempty" json:"expires_at,omitempty"`
}

// Expired reports whether the binding has an expiry that has passed.
func (b *Binding) Expired(now time.Time) bool {
	return b.ExpiresAt != nil && !now.Before(*b.ExpiresAt)
}

// ExpiryText describes the expiry for people: "", "expires in 3h12m" or "EXPIRED".
func (b *Binding) ExpiryText(now time.Time) string {
	switch {
	case b.ExpiresAt == nil:
		return ""
	case b.Expired(now):
		return "EXPIRED"
	}
	d := b.ExpiresAt.Sub(now)
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("expires in %dd%dh", int(d.Hours())/24, int(d.Hours())%24)
	case d >= time.Hour:
		return fmt.Sprintf("expires in %dh%dm", int(d.Hours()), int(d.Minutes())%60)
	case d >= time.Minute:
		return fmt.Sprintf("expires in %dm", int(d.Minutes()))
	}
	return "expires in <1m"
}

// Orphan is a cloud resource kept after its agent was deleted or unbound.
// It can be adopted by a new agent or purged.
type Orphan struct {
	ID          string            `yaml:"id" json:"id"`
	Module      string            `yaml:"module" json:"module"`
	RoleID      string            `yaml:"role_id" json:"role_id"`
	RoleName    string            `yaml:"role_name" json:"role_name"`
	FormerAgent string            `yaml:"former_agent" json:"former_agent"`
	State       map[string]string `yaml:"state,omitempty" json:"state,omitempty"`
	OrphanedAt  time.Time         `yaml:"orphaned_at" json:"orphaned_at"`
}

// AuditEntry is one line of the append-only audit log.
type AuditEntry struct {
	Time   time.Time `yaml:"time" json:"time"`
	Actor  string    `yaml:"actor" json:"actor"`
	Action string    `yaml:"action" json:"action"`
	Target string    `yaml:"target" json:"target"`
	Detail string    `yaml:"detail,omitempty" json:"detail,omitempty"`
}

// State is the whole encrypted state file.
type State struct {
	Version  int               `yaml:"version" json:"version"`
	Revision int64             `yaml:"revision,omitempty" json:"revision,omitempty"` // bumped on every save; rollback detection
	Agents   []*Agent          `yaml:"agents" json:"agents"`
	Roles    []*Role           `yaml:"roles" json:"roles"`
	Bindings []*Binding        `yaml:"bindings" json:"bindings"`
	Orphans  []*Orphan         `yaml:"orphans" json:"orphans"`
	Secrets  map[string]string `yaml:"secrets" json:"-"`
	Audit    []AuditEntry      `yaml:"audit" json:"audit"`
	// Alerts are the alert defaults and webhooks (format 6). The webhook URLs
	// are in Secrets, never here.
	Alerts *AlertSettings `yaml:"alerts,omitempty" json:"alerts,omitempty"`
	// Claude is how Claude Code agents in Docker sign in (format 7). It is a
	// choice of who pays, not a secret, so it is not in Secrets (which are
	// redacted from every log and refused in tool arguments).
	Claude *ClaudeSettings `yaml:"claude,omitempty" json:"claude,omitempty"`
	// Readers are the transcript grants (format 9): which agent may read the
	// transcripts of which other agent, read-only.
	Readers []*TranscriptGrant `yaml:"readers,omitempty" json:"readers,omitempty"`
	// TakeOvers are the plans of take-overs that are not finished (format 9),
	// kept in the encrypted state, not in a folder an agent can write: a retry
	// gives only the roles recorded here.
	TakeOvers []*TakeOverRecord `yaml:"take_overs,omitempty" json:"take_overs,omitempty"`
}

// TakeOverRole is one role to bind again; Expires is the old binding's expiry.
type TakeOverRole struct {
	Name    string     `yaml:"name" json:"name"`
	Module  string     `yaml:"module" json:"module"`
	Expires *time.Time `yaml:"expires,omitempty" json:"expires,omitempty"`
}

// TakeOverRecord is the plan of an unfinished take-over from the agent OldID.
type TakeOverRecord struct {
	OldID string         `yaml:"old_id" json:"old_id"`
	Old   string         `yaml:"old" json:"old"`
	New   string         `yaml:"new" json:"new"`
	Kind  string         `yaml:"kind" json:"kind"`
	Roles []TakeOverRole `yaml:"roles,omitempty" json:"roles,omitempty"`
	// Removed are the roles the take-over itself unbound from the old agent
	// (written in the same state write as each unbind): a retry gives a
	// recorded role only if the old agent still holds it or it is listed here.
	Removed []string  `yaml:"removed,omitempty" json:"removed,omitempty"`
	By      string    `yaml:"by" json:"by"`
	At      time.Time `yaml:"at" json:"at"`
	Pred    bool      `yaml:"with_predecessors,omitempty" json:"with_predecessors,omitempty"`
}

// TakeOverOf is the record of an unfinished take-over from the agent id.
func (s *State) TakeOverOf(oldID string) *TakeOverRecord {
	for _, r := range s.TakeOvers {
		if r.OldID == oldID {
			return r
		}
	}
	return nil
}

// SetTakeOver stores r, replacing the record of the same old agent.
func (s *State) SetTakeOver(r *TakeOverRecord) {
	s.DropTakeOver(r.OldID)
	s.TakeOvers = append(s.TakeOvers, r)
}

// DropTakeOver removes the record of the old agent.
func (s *State) DropTakeOver(oldID string) {
	out := s.TakeOvers[:0]
	for _, r := range s.TakeOvers {
		if r.OldID != oldID {
			out = append(out, r)
		}
	}
	s.TakeOvers = out
}

// TranscriptGrant lets one agent (Reader) read the transcripts of exactly one
// other agent (Source), read-only. Both are agent ids, so a rename changes
// nothing. When Source is deleted with its transcripts kept, Archived is set
// and SourceName is what the grant shows.
type TranscriptGrant struct {
	ID         string    `yaml:"id" json:"id"`
	Reader     string    `yaml:"reader" json:"reader"`
	Source     string    `yaml:"source" json:"source"`
	SourceName string    `yaml:"source_name,omitempty" json:"source_name,omitempty"`
	Archived   bool      `yaml:"archived,omitempty" json:"archived,omitempty"`
	At         time.Time `yaml:"at" json:"at"`
	By         string    `yaml:"by" json:"by"`
}

// ReadersOf lists the grants whose source is the agent id.
func (s *State) ReadersOf(source string) []*TranscriptGrant {
	var out []*TranscriptGrant
	for _, g := range s.Readers {
		if g.Source == source {
			out = append(out, g)
		}
	}
	return out
}

// SourcesOf lists the grants held by the reader agent id.
func (s *State) SourcesOf(reader string) []*TranscriptGrant {
	var out []*TranscriptGrant
	for _, g := range s.Readers {
		if g.Reader == reader {
			out = append(out, g)
		}
	}
	return out
}

// Grant finds the grant of source to reader, nil if none.
func (s *State) Grant(reader, source string) *TranscriptGrant {
	for _, g := range s.Readers {
		if g.Reader == reader && g.Source == source {
			return g
		}
	}
	return nil
}

// ClaudeSettings holds the recorded sign-in of Claude Code agents in Docker.
type ClaudeSettings struct {
	// SignIn is "subscription" (a Claude token, paid by the plan) or "apikey"
	// (an Anthropic API key, billed per use). It is recorded when the first
	// credential is stored and only changed on purpose.
	SignIn string `yaml:"signin" json:"signin"`
}

// ClaudeSignIn is the recorded sign-in, "" if none.
func (s *State) ClaudeSignIn() string {
	if s.Claude == nil {
		return ""
	}
	return s.Claude.SignIn
}

// StateVersion is the state format this build writes. 2 added binding
// expiry; a build that knows only an older format refuses to load a newer
// one, so it can't silently drop fields it doesn't know (and with them, e.g.,
// a binding's expiry) on its next save.
//
// 3 added Agent.Managed (launched agents): an older build would drop the spec
// on its next save and silently turn the agent into one with no command.
//
// 4 added ManagedSpec.Schedule.
//
// 5 added ManagedSpec.Commands: an older build would drop the ticked command
// sets and the agent would silently lose its commands (or, worse, an operator
// would believe a set was removed that a newer build still honours).
//
// 6 added State.Alerts and ManagedSpec.Alerts: an older build would drop the
// webhooks and rules, and alerts would silently stop (or, with a webhook URL
// secret left behind, an operator would think a webhook was gone).
//
// 7 added State.Claude (the recorded way Claude Code agents in Docker sign
// in): an older build would drop it, and the agents could then silently be
// billed to the other credential.
//
// 8 added ManagedSpec.NoRestart: an older build would drop the "keep running is
// off" switch on its next save and restart an agent its owner turned off.
//
// 9 added State.Readers (transcript grants): an older build would drop them
// on its next save, and a revoked or granted read would silently change.
const StateVersion = 9

// FormatVersion is the format version to write: 9 only when transcript
// grants exist, 8 only when some agent has
// keep running turned off, 7 only when a Claude sign-in
// is recorded, 6 only when alerts are set,
// 5 only when some agent has
// command sets, 4 when some agent has a schedule, 3 when some agent has a
// managed spec (an older build would drop them), else 2, so workspaces that
// use none of these still open in older builds.
func (s *State) FormatVersion() int {
	v := 2
	if len(s.Readers) > 0 || len(s.TakeOvers) > 0 {
		v = 9
	}
	if s.Claude != nil && s.Claude.SignIn != "" {
		v = max(v, 7)
	}
	if !s.Alerts.Empty() {
		v = max(v, 6)
	}
	for _, a := range s.Agents {
		if a.Managed == nil {
			continue
		}
		v = max(v, 3)
		if a.Managed.Schedule != nil {
			v = max(v, 4)
		}
		if len(a.Managed.Commands) > 0 {
			v = max(v, 5)
		}
		if !a.Managed.Alerts.Empty() {
			v = max(v, 6)
		}
		if a.Managed.NoRestart {
			v = max(v, 8)
		}
	}
	return v
}

// New returns an empty state.
func New() *State {
	return &State{Version: StateVersion, Secrets: map[string]string{}}
}

// NewID returns a short random id with a prefix, e.g. "ag_3f9c1a2b".
func NewID(prefix string) string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return prefix + "_" + hex.EncodeToString(b)
}

// ValidName reports whether s is usable as an agent or role name:
// 1-40 chars of lowercase letters, digits and dashes, starting with a letter.
func ValidName(s string) error {
	if len(s) == 0 || len(s) > 40 {
		return fmt.Errorf("name %q must be 1-40 characters", s)
	}
	if strings.Contains(s, "--") {
		return fmt.Errorf("name %q must not contain consecutive dashes (\"--\" is reserved as a separator)", s)
	}
	for i, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9' && i > 0) || (r == '-' && i > 0 && i < len(s)-1)
		if !ok {
			return fmt.Errorf("name %q: use lowercase letters, digits and dashes, starting with a letter", s)
		}
	}
	return nil
}

// Agent finds an agent by name or id.
func (s *State) Agent(ref string) (*Agent, error) {
	for _, a := range s.Agents {
		if a.Name == ref || a.ID == ref {
			return a, nil
		}
	}
	return nil, fmt.Errorf("agent %q not found", ref)
}

// AgentByID returns the agent with this id, or nil.
func (s *State) AgentByID(id string) *Agent {
	for _, a := range s.Agents {
		if a.ID == id {
			return a
		}
	}
	return nil
}

// Role finds a role by name or id.
func (s *State) Role(ref string) (*Role, error) {
	for _, r := range s.Roles {
		if r.Name == ref || r.ID == ref {
			return r, nil
		}
	}
	return nil, fmt.Errorf("role %q not found", ref)
}

// RoleByID returns the role with this id, or nil.
func (s *State) RoleByID(id string) *Role {
	for _, r := range s.Roles {
		if r.ID == id {
			return r
		}
	}
	return nil
}

// BindingsForAgent returns the agent's bindings.
func (s *State) BindingsForAgent(agentID string) []*Binding {
	var out []*Binding
	for _, b := range s.Bindings {
		if b.AgentID == agentID {
			out = append(out, b)
		}
	}
	return out
}

// BindingsForRole returns the role's bindings.
func (s *State) BindingsForRole(roleID string) []*Binding {
	var out []*Binding
	for _, b := range s.Bindings {
		if b.RoleID == roleID {
			out = append(out, b)
		}
	}
	return out
}

// Binding returns the binding of agent to role, or nil.
func (s *State) Binding(agentID, roleID string) *Binding {
	for _, b := range s.Bindings {
		if b.AgentID == agentID && b.RoleID == roleID {
			return b
		}
	}
	return nil
}

// RemoveBinding deletes a binding by id.
func (s *State) RemoveBinding(id string) {
	out := s.Bindings[:0]
	for _, b := range s.Bindings {
		if b.ID != id {
			out = append(out, b)
		}
	}
	s.Bindings = out
}

// RemoveAgent deletes an agent by id.
func (s *State) RemoveAgent(id string) {
	out := s.Agents[:0]
	for _, a := range s.Agents {
		if a.ID != id {
			out = append(out, a)
		}
	}
	for _, a := range s.Agents {
		if a.ID == id {
			// a take-over plan that made this agent is stale now
			for _, r := range append([]*TakeOverRecord(nil), s.TakeOvers...) {
				if r.New == a.Name {
					s.DropTakeOver(r.OldID)
				}
			}
		}
	}
	s.Agents = out
	// An agent that is gone reads nothing; its transcripts go with it unless
	// they were archived (then the grant stays, see Archived).
	g := s.Readers[:0]
	for _, r := range s.Readers {
		if r.Reader == id || (r.Source == id && !r.Archived) {
			continue
		}
		g = append(g, r)
	}
	s.Readers = g
	s.DropTakeOver(id)
}

// RemoveRole deletes a role by id.
func (s *State) RemoveRole(id string) {
	out := s.Roles[:0]
	for _, r := range s.Roles {
		if r.ID != id {
			out = append(out, r)
		}
	}
	s.Roles = out
}

// Orphan finds an orphan by id.
func (s *State) Orphan(id string) (*Orphan, error) {
	for _, o := range s.Orphans {
		if o.ID == id {
			return o, nil
		}
	}
	return nil, fmt.Errorf("orphan %q not found", id)
}

// RemoveOrphan deletes an orphan by id.
func (s *State) RemoveOrphan(id string) {
	out := s.Orphans[:0]
	for _, o := range s.Orphans {
		if o.ID != id {
			out = append(out, o)
		}
	}
	s.Orphans = out
}

// Log appends an audit entry.
func (s *State) Log(actor, action, target, detail string) {
	s.Audit = append(s.Audit, AuditEntry{Time: time.Now().UTC(), Actor: actor, Action: action, Target: target, Detail: detail})
}

// SecretNames returns the stored secret names, sorted.
func (s *State) SecretNames() []string {
	var names []string
	for k := range s.Secrets {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// ModulesForAgent returns the sorted module names an agent has bindings in.
func (s *State) ModulesForAgent(agentID string) []string {
	seen := map[string]bool{}
	for _, b := range s.BindingsForAgent(agentID) {
		if r := s.RoleByID(b.RoleID); r != nil {
			seen[r.Module] = true
		}
	}
	var out []string
	for m := range seen {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

// ParseKV parses "k=v" pairs.
func ParseKV(pairs []string) (map[string]string, error) {
	out := map[string]string{}
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("expected key=value, got %q", p)
		}
		out[k] = v
	}
	return out, nil
}

// ValidID reports whether id looks like one NewID makes ("ag_0123abcd").
func ValidID(id string) bool {
	p, h, ok := strings.Cut(id, "_")
	if !ok || len(p) < 2 || len(p) > 3 || len(h) != 8 {
		return false
	}
	for _, r := range p {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	for _, r := range h {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

// Validate checks ids and names, which are used in local file paths and
// cloud resource names.
func (s *State) Validate() error {
	for _, a := range s.Agents {
		if !ValidID(a.ID) {
			return fmt.Errorf("agent %q has a malformed id %q", a.Name, a.ID)
		}
		if err := ValidName(a.Name); err != nil {
			return fmt.Errorf("agent %s: %w", a.ID, err)
		}
		if err := validateRuntime(&a.Runtime); err != nil {
			return fmt.Errorf("agent %s: %w", a.Name, err)
		}
		if a.Managed != nil {
			if err := ValidateManaged(a.Kind, a.Runtime.Type, len(a.Runtime.Command) > 0, a.Managed); err != nil {
				return fmt.Errorf("agent %s: %w", a.Name, err)
			}
		}
	}
	for _, r := range s.Roles {
		if !ValidID(r.ID) {
			return fmt.Errorf("role %q has a malformed id %q", r.Name, r.ID)
		}
		if err := ValidName(r.Name); err != nil {
			return fmt.Errorf("role %s: %w", r.ID, err)
		}
	}
	for _, b := range s.Bindings {
		if !ValidID(b.ID) || !ValidID(b.AgentID) || !ValidID(b.RoleID) {
			return fmt.Errorf("binding %q has a malformed id", b.ID)
		}
	}
	for _, g := range s.Readers {
		if !ValidID(g.ID) || !ValidID(g.Reader) || !ValidID(g.Source) {
			return fmt.Errorf("transcript grant %q has a malformed id", g.ID)
		}
		if g.Archived {
			if err := ValidName(g.SourceName); err != nil {
				return fmt.Errorf("transcript grant %s: %w", g.ID, err)
			}
		}
	}
	for _, o := range s.Orphans {
		if !ValidID(o.ID) {
			return fmt.Errorf("orphan has a malformed id %q", o.ID)
		}
	}
	return nil
}

var (
	localHandleRe  = regexp.MustCompile(`^([0-9]+)(:[0-9]+)?$`)
	dockerHandleRe = regexp.MustCompile(`^[0-9a-f]{0,64}$`)
	envKeyRe       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// validateRuntime rejects forged runtime fields: handles are signalled or
// passed to docker, and image/command end up on a command line.
func validateRuntime(r *Runtime) error {
	switch r.Type {
	case "local":
		if r.Handle != "" {
			m := localHandleRe.FindStringSubmatch(r.Handle)
			if m == nil {
				return fmt.Errorf("malformed local handle %q", r.Handle)
			}
			if pid, err := strconv.Atoi(m[1]); err != nil || pid <= 1 {
				return fmt.Errorf("invalid local pid in handle %q", r.Handle)
			}
		}
	case "docker":
		if !dockerHandleRe.MatchString(r.Handle) {
			return fmt.Errorf("malformed docker handle %q", r.Handle)
		}
	case "remote":
		if r.Handle != "" || r.Image != "" || len(r.Command) > 0 || r.Workdir != "" {
			return fmt.Errorf("a remote agent runs on another machine: it has no handle, image, command or workdir")
		}
	case "none", "":
	default:
		return fmt.Errorf("unknown runtime type %q", r.Type)
	}
	if strings.HasPrefix(r.Image, "-") || strings.ContainsAny(r.Image, " \t\r\n") {
		return fmt.Errorf("invalid image %q", r.Image)
	}
	if len(r.Command) > 0 && strings.HasPrefix(r.Command[0], "-") {
		return fmt.Errorf("command must not start with '-': %q", r.Command[0])
	}
	for k := range r.Env {
		if !envKeyRe.MatchString(k) {
			return fmt.Errorf("invalid environment variable name %q", k)
		}
	}
	return nil
}

// AgentByIDName returns the id of the agent called name, "" if none.
func (s *State) AgentByIDName(name string) string {
	for _, a := range s.Agents {
		if a.Name == name {
			return a.ID
		}
	}
	return ""
}
