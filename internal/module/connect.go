package module

// Connections are the accounts, clusters, projects or organisations a module
// can manage, such as AWS accounts, Kubernetes contexts, gcloud
// configurations or GitHub organisations. Having connections at all is each
// module's own choice, and so is how they are found, checked and stored: a
// module opts in by implementing Connector (a plugin by declaring the
// "connections" capability). The host (internal/app, cli, tui) never switches
// on a module name. It only lists what a module returns, renders the
// module's connect step, applies the config patch the module returns, and
// remembers which connection is the default on this machine.
//
// The default is per machine and per workspace, never in agentctl.yaml,
// because everyone's local profiles differ. When an operation names no
// connection, the host puts the resolved one in Env.Connection. Resolution
// order: an explicit choice (a role spec's ConnectionField, a CLI flag, an
// answer in the AI panel), then this machine's default, then the only
// connection when there is exactly one. A role created without a connection
// is pinned at creation: the host writes the resolved name into its
// ConnectionField, so a teammate with a different default never binds it
// somewhere else.

// Connection is one connection a module has in its config.
type Connection struct {
	// Name is stable and unique within the module. It is the value of the
	// module's ConnectionField in a role spec ("prod").
	Name   string `json:"name"`
	Label  string `json:"label,omitempty"`  // one line: "prod  111111111111"
	Detail string `json:"detail,omitempty"` // how it is managed: "profile prod-admin (SSO)"
	// Unconfirmed is set on an implicit connection (a default that needs no
	// config) when nothing on this machine shows credentials for it. It still
	// resolves, but it is not listed as an account.
	Unconfirmed bool `json:"unconfirmed,omitempty"`
}

// ConnectCandidate is one thing a module found that could be connected,
// such as a profile in ~/.aws/config or a context in a kubeconfig.
type ConnectCandidate struct {
	ID      string   `json:"id"`
	Columns []string `json:"columns"`        // one cell per ConnectStep.Headers
	Name    string   `json:"name,omitempty"` // the suggested connection name
	Hint    string   `json:"hint,omitempty"`
	Warning string   `json:"warning,omitempty"` // shown in the warning colour
	// Consent is set when checking or using this candidate runs a program or
	// a login (credential_process, an exec plugin, gcloud). The host asks
	// first and passes the yes in Connect's consent list.
	Consent   bool `json:"consent,omitempty"`
	Connected bool `json:"connected,omitempty"` // already in the config: shown ticked and disabled
	// Target is what the account manages, in the module's words (a project,
	// a cluster, an organisation); Identity is who it signs in as; Source says
	// where it was found ("your gcloud, configuration default"). The host only
	// shows them and matches the request against Name and Target.
	Target   string `json:"target,omitempty"`
	Identity string `json:"identity,omitempty"`
	Source   string `json:"source,omitempty"`
	// Ask is set when the candidate lacks something only the user knows (a
	// project for an account that has none). The host asks, then connects the
	// manual entry Base plus the answer under Ask.Field.
	Ask  *CandidateAsk  `json:"ask,omitempty"`
	Base map[string]any `json:"base,omitempty"`
	// Selected marks the one the module itself prefers (gcloud's active
	// configuration).
	Selected bool `json:"selected,omitempty"`
}

// CandidateAsk is a question a candidate needs answered before it can be
// connected.
type CandidateAsk struct {
	Field       string   `json:"field"` // key of the manual entry the answer goes into
	Prompt      string   `json:"prompt"`
	Suggestions []string `json:"suggestions,omitempty"`
}

// ConnectStep is the module's own connect screen, described as data: what it
// found on this machine, plus an optional form for one entered by hand.
type ConnectStep struct {
	// Empty is the module's own sentence for "found nothing on this machine":
	// what to run to get an account. Shown in the module list.
	Empty      string             `json:"empty,omitempty"`
	Title      string             `json:"title"` // "Connect an AWS account"
	Hint       string             `json:"hint,omitempty"`
	Headers    []string           `json:"headers,omitempty"`
	Candidates []ConnectCandidate `json:"candidates,omitempty"`
	Note       string             `json:"note,omitempty"` // under the list: what the check does
	// Manual is the form for a connection that was not found (an admin
	// role, an API URL and a token secret); empty means none.
	ManualLabel string  `json:"manual_label,omitempty"` // "+ an account managed through an admin role"
	Manual      []Field `json:"manual,omitempty"`
}

// ConfigPatch changes one list key of the module's config, modules.<name>.<Key>
// in agentctl.yaml. Entries are maps with a "name" key. The host validates
// Add with the module's ConfigEntryChecker when it has one, refuses a name
// that already exists, and writes the file once.
type ConfigPatch struct {
	Key    string           `json:"key"`
	Add    []map[string]any `json:"add,omitempty"`
	Remove []string         `json:"remove,omitempty"` // names
	// Checked says what was verified, one line per connection, for the
	// result screen and the audit log ("prod: STS says account 111111111111").
	Checked []string `json:"checked,omitempty"`
}

// Connector is the optional interface of a module that has connections.
type Connector interface {
	// ConnectionField names the role spec field that pins a connection,
	// e.g. "account". It must be a field of Info().RoleSpec.
	ConnectionField() string
	// Connections lists the connections in the module's config. It must not
	// call a cloud or read secrets. A legacy single-account config may be
	// returned as one connection.
	Connections(env *Env) ([]Connection, error)
	// Discover returns the module's connect step. It may read local files
	// (~/.aws/config, a kubeconfig) but must not run programs or call a
	// cloud.
	Discover(env *Env) (*ConnectStep, error)
	// Connect checks the picked candidates, or the manual entry when picks
	// is empty, and returns the entries to add. picks maps a candidate ID to
	// the connection name the user chose. consent lists the candidate IDs
	// the user agreed may run a program: a Consent candidate missing from it
	// must be refused. Nothing is written by the module itself.
	Connect(env *Env, picks map[string]string, manual map[string]any, consent []string) (*ConfigPatch, error)
	// Disconnect returns the patch that removes a connection.
	Disconnect(env *Env, name string) (*ConfigPatch, error)
}

// CapConnections is the plugin capability for Connector: methods
// connections, discover, connect and disconnect. Plugins get no secrets and
// the same time and output limits as flow methods.
const CapConnections = "connections"
