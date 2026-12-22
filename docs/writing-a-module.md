# Writing a module

A module teaches agentctl about one more place agents need access to: Slack, a database, Vault, an internal API. You can write one in any language. agentctl finds it as an executable and talks to it with one JSON request and one JSON response per call.

## Finding plugins

agentctl looks for executables named `agentctl-module-<name>` in:

1. `<workspace>/modules/`
2. every folder on `PATH`

The first match wins. A plugin can't replace a built-in module (`aws`, `gcp`, `github`, `kubernetes`). The file must be executable. On Windows it must be an `.exe` (`agentctl-module-<name>.exe`); scripts are not picked up there, so build the plugin (see the Go example in `examples/modules/go-plugin`).

```
$ agentctl module list
MODULE      SOURCE                                  CONFIG          DESCRIPTION
aws         built-in                                not configured  AWS IAM: one IAM role per agent per role, ...
echo        /home/me/fleet/modules/agentctl-module-echo  not configured  Example plugin for a fictional echo service
...
```

## The protocol

For every call, agentctl runs:

```
agentctl-module-<name> <method>
```

writes one JSON request to the plugin's stdin, and reads one JSON response from its stdout. Anything on stderr is shown to the user if the call fails. A call has 5 minutes to finish.

To report an error, print `{"error": "message"}`. The exit code is then ignored. If the plugin exits non-zero without printing an error, the call fails with its stderr.

### Request

Every request has the same shape. Fields that don't apply to a method are left out.

```json
{
  "protocol": 1,
  "method": "bind",
  "config": { "region": "x", "secrets": ["gh-pat-bot"] },
  "spec": { },
  "query": "",
  "target": {
    "agent": {
      "id": "ag_053e96b3",
      "name": "reviewer",
      "kind": "claude-code",
      "runtime": { "type": "local", "command": ["./agent.sh"] },
      "status": "stopped",
      "created_at": "2026-12-11T09:57:00Z",
      "created_by": "prateek"
    },
    "role": {
      "id": "ro_1fc9decd",
      "name": "spyrole",
      "module": "spy",
      "spec": { "a": 1 },
      "created_at": "2026-12-11T10:00:41Z",
      "created_by": "prateek"
    },
    "state": { }
  },
  "dry_run": false,
  "secrets": { "gh-pat-bot": "ghp_..." },
  "cache_dir": "/home/me/.cache/agentctl/spy"
}
```

| Field | Meaning |
|---|---|
| `protocol` | always `1` for now. Refuse versions you don't know |
| `method` | same as the first argument |
| `config` | `modules.<name>` from `agentctl.yaml` |
| `spec` | the role spec, for `validate`, `permissions`, `add_permissions` and `remove_permissions` |
| `answers` | the user's answers by local question id, for `match_roles` and `build_role` |
| `roles` | the module's existing roles (id, name, description, spec), for `match_roles` |
| `ids` | the permission ids to add or remove, for `add_permissions` and `remove_permissions` |
| `query` | the search text, for `catalog` only |
| `target` | the agent, the role and the binding state, for `bind`, `unbind`, `credentials`, `effective` and `usage` |
| `target.state` | what your `bind` returned earlier. Empty on a first bind. On `--adopt` it is the orphan's state from a different agent |
| `dry_run` | for `bind` and `unbind`: plan only, change nothing |
| `secrets` | the agentctl secrets named in `config.secrets`, decrypted. Store keys with `agentctl secret set <name>` and list the names in your config |
| `cache_dir` | a folder you may use for caches (created for you) |

### Response

```json
{
  "error": "",
  "info": { },
  "permissions": [ ],
  "changes": [ ],
  "state": { },
  "credentials": { },
  "effective": [ ],
  "detail": "",
  "ids": [ ],
  "spec": { },
  "usage": { },
  "flow": { },
  "matches": [ ],
  "draft": { }
}
```

Fill in only the field for the method you handle.

## Methods

### info

Describe the module. Called by `module list`, `module info`, and before any optional method. It should answer at once: agentctl gives it 30 seconds (other methods get 5 minutes).

```json
{"info": {
  "name": "echo",
  "description": "Example plugin for a fictional echo service",
  "config": [
    {"name": "endpoint", "type": "string", "description": "Echo service URL", "example": "https://echo.example.com"}
  ],
  "role_spec": [
    {"name": "scopes", "type": "[]string", "required": true, "description": "Scopes to grant", "example": "[echo:read, channels:list]"}
  ]
}}
```

The name agentctl uses always comes from the file name, whatever `info.name` says.

`capabilities` is optional. It lists the extra methods the plugin implements: `check`, `permissions`, `edit` (both `add_permissions` and `remove_permissions`), `usage`, `flow` (`flow`, `match_roles` and `build_role`) and `commands` (`commands` and `command_env`), each described under [Optional methods](#optional-methods). agentctl calls an optional method only if the plugin declares it, and ignores values it doesn't know, so a plugin without the field keeps working as before. `agentctl module info NAME` ends with a `Supports:` line naming what the module's capabilities turn on, for built-in modules and plugins alike. In `module info --json`, `capabilities` is what agentctl will actually use: the declared values it knows, or for built-in modules the interfaces they implement.

```json
{"info": {"name": "echo", "capabilities": ["check", "permissions", "edit", "usage"]}}
```

### validate

Check a role spec before it is saved (`role create`, `role update`). Return `{}` if it is fine, or an error that tells the user what to fix.

### catalog

List everything a role could grant. agentctl filters the list by `query` again on its side, so returning the full list every time is fine.

```json
{"permissions": [
  {"id": "echo:read", "kind": "scope", "title": "Read echoes"},
  {"id": "channels:join", "kind": "action", "title": "Join a channel", "description": "optional longer text"}
]}
```

`kind` is free text; the built-in modules use `action`, `policy`, `role`, `scope` and `verb`. `agentctl catalog <module> --kind <kind>` filters on it.

### bind

Create what the agent needs for the role, or with `dry_run: true`, describe what you would create. Return the plan and the state to store.

```json
{
  "changes": [{"op": "create", "resource": "echo token tok-1a2b3c", "detail": "scopes echo:read"}],
  "state": {"token_id": "tok-1a2b3c"}
}
```

Rules:

- **Be idempotent.** `bind` runs again for `sync`, after `role update`, and after a failed apply. Read what exists, create what's missing, fix what differs, and report `noop` for what is already right.
- **Make the dry run accurate.** Read the live state and report what a real run would do. Users approve the plan, then the real run happens.
- **Use deterministic names.** If an apply fails halfway, the next bind should find what the first one created. Derive names from the agent and role names, not random ids.
- **Honour `target.state`.** On adopt it names resources made for a different agent. Reuse them and update ownership tags or labels.
- **Keep state small.** It is a string map, stored encrypted in the workspace and sent back on every later call.

Ops: `create`, `attach`, `update`, `delete`, `detach`, `noop`, `keep`. A plan made only of `noop` and `keep` is applied without asking.

### unbind

Delete what `bind` created, or describe it with `dry_run: true`. agentctl calls the dry run when it asks the user whether to keep or delete resources, and to decide whether there is anything worth keeping: if your dry run returns only `noop` changes, no orphan is recorded.

`unbind` is also used by `orphan purge`, where `target.agent.id` is empty and `target.agent.name` is the former agent's name. Work from `target.state`.

Tolerate resources that are already gone.

### credentials

Return short-lived credentials for the binding.

```json
{"credentials": {
  "env": {"ECHO_TOKEN": "...", "ECHO_TOKEN_FILE": "${AGENTCTL_CREDENTIALS_DIR}/echo-token"},
  "files": {"echo-token": "...\n"},
  "expires": "2026-12-11T11:00:00Z"
}}
```

- `files` are written into the agent's credentials folder with mode 0600. Names must be plain file names with no slashes.
- `${AGENTCTL_CREDENTIALS_DIR}` in env values is replaced with the folder's path as the agent sees it: a host path for local agents, `/run/agentctl` inside Docker.
- If an agent can hold several roles of your module, also set per-role variables and files (the GitHub module uses `GITHUB_TOKEN_<ROLE>` and `github-token-<role>`). agentctl warns when two roles set the same variable to different values.
- Prefer file-based credentials when the client can re-read them. `agentctl refresh` rewrites the files under running agents; environment variables can't change after a process starts.

### effective

Return human-readable lines describing what the agent can do through this binding. Read the live system if you can.

```json
{"effective": ["echo:read (token tok-1a2b3c)"]}
```

## Optional methods

These are the plugin side of the optional interfaces built-in modules implement (`Checker`, `PermissionRefs`, `PermissionEditor`, `UsageReporter` in `internal/module/module.go`, `Flower` in `internal/module/flow.go`). Declare the capability in `info` to turn each on. They are an additive part of protocol version 1.

### check

Capability `check`. Make the cheapest authenticated read the provider offers to prove `config` and `secrets` work, and return a short detail for `agentctl doctor` (never a secret), or an error. `doctor` gives it 10 seconds.

```json
{"detail": "echo endpoint https://echo.example.com"}
```

### permissions

Capability `permissions`. The request has `spec`; return the permission ids in it, the ones that should exist in your `catalog`. agentctl checks them when a role is created or updated and suggests the closest name for a typo. The request has no `config` or secrets, and if the call fails the check is skipped.

```json
{"ids": ["echo:read", "channels:list"]}
```

### add_permissions and remove_permissions

Capability `edit`. For `agentctl role add` / `remove`. The request has `spec` and `ids`; return the new spec with those ids added or removed, built the same way `permissions` reads it. Return the whole spec, not a diff, and never an empty one (agentctl treats a missing or empty `spec` as an error). Adding an id that is already there is a no-op. Removing an id that is absent must be an error naming it. `permissions`, `add_permissions` and `remove_permissions` must be pure functions of the request: agentctl may call them more than once for one command (for example to find which ids are new before checking them against the catalogue), and sends them no config or secrets. Roles of plugins without this capability get `module X does not support role add/remove: use role update`.

```json
{"spec": {"scopes": ["echo:read", "echo:write"]}}
```

### usage

Capability `usage`. For `agentctl unused`. The request has `target`; return what the provider records about when each granted permission was last used. Only report what it really records, and use `note` for tracking limits or data lag. A missing `usage` is an error.

```json
{"usage": {
  "items": [
    {"permission": "echo:read", "used": true, "last_used": "2026-12-11T09:00:00Z"},
    {"permission": "echo:admin", "used": false}
  ],
  "note": "usage data lags by a day"
}}
```

### flow, match_roles and build_role

Capability `flow`. These three describe how the AI panel and `agentctl assist` set up access for your module; see [Module flows](#module-flows). `flow` returns the questions, `match_roles` (request: `answers`, `roles`) says which existing roles satisfy the answers and `build_role` (request: `answers`) proposes a new role. All three must be pure functions of the request and must not contact the provider: `config` is sent, secrets are not (a plugin cannot list options from the provider here, so give static `options`).

```json
{"flow": {"questions": [{"id": "scope", "prompt": "Which scope?", "kind": "choice", "required": true,
                         "options": [{"value": "echo:read", "label": "Read echoes"}]}]}}
{"matches": [{"role": "echo-reader", "reason": "only echo:read"}]}
{"draft": {"name": "echo-reader", "description": "read echoes", "spec": {"scopes": ["echo:read"]}, "summary": "Echo · read"}}
```

### commands and command_env

A plugin is trusted code: it runs with your rights, and the program names agentctl denies (shells, interpreters and launchers such as `env`, `xargs`, `ionice`, `flock`, `npx`, `uvx`, `pipx`) are a safety net, not a complete list. Only install plugins you trust. Return `CLOUDSDK`-style variables that stop a tool from finding someone else's identity (for gcloud, `CLOUDSDK_CORE_CHECK_GCE_METADATA=false`).

Capability `commands`. A module can offer named sets of commands for managed agents that have no shell (see [Module command sets](managed-agents.md#module-command-sets)); agentctl checks every call against your rules and runs the program itself. Both methods must be pure: they must not contact the provider, `config` is sent and secrets are not (30 seconds, 1 MB of output).

`commands` returns `command_sets`:

```json
{"command_sets": [{"id": "read-things", "title": "Read things", "warning": "", "default": true,
  "commands": [{"program": "echoctl", "path": ["things", "list"],
                "flags": [{"name": "--limit", "value": {"kind": "pattern", "pattern": "[0-9]{1,4}"}},
                          {"name": "--project", "value": {"kind": "var", "var": "project"}},
                          {"name": "--async", "switch": true}],
                "args": {"min": 0, "max": 1, "value": {"kind": "pattern", "pattern": "[a-z0-9-]{1,40}"}}}]}]}
```

- `program` is a bare name (letters, digits, `_`, `+`, `-`). Shells, interpreters and programs that run other programs (`sh`, `bash`, `cmd`, `powershell`, `python*`, `perl`, `env`, `xargs`, `ssh`, `curl`, `git`, ...) are refused, as is anything with a path or an extension.
- `path` is the exact subcommand, lowercase words. The call must start with them.
- A flag is a long flag, `--name`, allowed by its exact name only (programs may accept abbreviations, so abbreviations are refused). It may be given once unless `"repeat": true`. `switch: true` takes no value. A value rule `kind` is `fixed` (`value`), `enum` (`enum`), `pattern` (`pattern`, RE2, agentctl anchors it to the whole value), `var` (must equal a value you return in `command_env.vars`, for example the role's project) or `free` (any text up to `max` bytes: use it only when nothing narrower fits). Whatever the kind, a value is never empty, never has a control character and never starts with a dash.
- `args` counts and checks the positional arguments.
- `tools` (optional, on a set) lists the tool ids the commands need installed in a Docker agent's image, such as `["gcloud"]`: up to 4, lowercase letters, digits and dashes. agentctl builds the image with them the first time. Only ids agentctl knows are accepted (today `gcloud`); an agent that needs another gets the message to use `--image`.
- Limits: 16 sets, 40 commands per set, 40 flags per command. agentctl validates the answer of a plugin exactly as it does a built-in's, and refuses the whole answer on the first problem.

`command_env` (request: `target`, the agent and the bound role) returns the environment for the commands, from that agent's own role:

```json
{"command_env": {"env": {"ECHO_TOKEN_FILE": "${AGENTCTL_CREDENTIALS_DIR}/echo-token-reader", "ECHO_CONFIG": "${AGENTCTL_SCRATCH_DIR}/echo"},
                 "files": ["echo-token-reader"], "vars": {"project": "acme"},
                 "hint": "A command set does not grant permissions: the role needs echo:read."}}
```

- `env` is the whole environment of the program, besides a filtered `PATH`, the locale and a private `HOME` and temp folder. `${AGENTCTL_CREDENTIALS_DIR}` is the agent's credentials folder (write the file from `credentials`), `${AGENTCTL_SCRATCH_DIR}` a private empty folder made for each call. `PATH`, `HOME`, temp variables, `LD_*`, `DYLD_*`, `PYTHON*`, `PERL*`, `RUBY*`, `NODE_*`, `BASH_ENV` and `AGENTCTL_*` cannot be set.
- `files` are credential files that must exist and not be empty, or the call is refused. **Never fall back to the operator's own login**: if the agent has no credentials, return the file name anyway and let the call be refused.
- `hint` is added to the error when the program fails with a permission error.
- With several roles of your module bound to one agent the start is refused; agentctl will not choose.

### connections, discover, connect and disconnect

Capability `connections`. A module with connections (accounts, clusters, projects, organisations) opts in by declaring it; whether a module has any, and how one is added, is the module's own choice and agentctl never switches on a module name. See [Connections](#connections). All four methods get `config` but no secrets, 30 seconds and 1 MB of output, like the flow methods.

- `connections` returns `{"connection_field": "account", "connections": [{"name": "prod", "label": "prod  111111111111", "detail": "profile prod-admin"}]}`: the connections in `config` (read the config only; call nothing) and the name of the role spec field that pins one.
- `discover` returns `{"step": {...}}`, a `ConnectStep`: `title`, `hint`, `headers`, `candidates` (`id`, `columns`, `name`, `hint`, `warning`, `consent`, `connected`), `note`, and an optional manual form (`manual_label`, `manual` fields). It may read local files and must not run programs or call the provider.
- `connect` (request: `picks`, a map from candidate id to the chosen name; `manual`, the form values; `consent`, the candidate ids the user agreed may run a program) verifies each connection really reaches what it claims and answers `{"patch": {"key": "accounts", "add": [{"name": "prod", ...}], "checked": ["prod: account 111111111111"]}}`. Refuse a `consent: true` candidate that is not in `consent`. Write nothing yourself.
- `disconnect` (request: `name`) answers `{"patch": {"key": "accounts", "remove": ["prod"]}}`.

The host validates the patch (a built-in's `ConfigEntryChecker`), refuses a name that already exists, writes `agentctl.yaml` once and audits `module.connect` or `module.disconnect` with the `checked` lines.

## Examples

Two working plugins ship with agentctl:

- [`examples/modules/agentctl-module-echo`](../examples/modules/agentctl-module-echo): Python 3, standard library only. It implements every optional method. Copy it to start a new module.
- [`examples/modules/go-plugin`](../examples/modules/go-plugin/main.go): a Go plugin with its own copies of the protocol types, so it doesn't import agentctl. Build it with `go build -o modules/agentctl-module-hello ./examples/modules/go-plugin`.

Trying the echo plugin. Run this from your workspace folder, and replace `/path/to/agentctl` with your clone of this repository:

```sh
mkdir -p modules && cp /path/to/agentctl/examples/modules/agentctl-module-echo modules/
agentctl module trust echo   # workspace plugins only run after you trust them on your machine
agentctl module info echo
agentctl catalog echo chan
agentctl role create echo-reader -m echo --set 'scopes=[echo:read, channels:list]'
agentctl bind reviewer echo-reader -y
agentctl creds reviewer -m echo
```

Plugins written in Go can import `github.com/Enforc3rr/agentctl/internal/module` only from inside this repository (Go's internal package rule). Outside it, copy the types as the Go example does.

## Testing a plugin

- Call it by hand: `echo '{"protocol":1,"method":"catalog","config":{}}' | ./agentctl-module-echo catalog`.
- Go tests in this repo run plugins through the real host code: see `internal/module/external_test.go`.
- Run the full flow in a throwaway workspace: `AGENTCTL_IDENTITY_FILE=/tmp/id.txt agentctl init /tmp/ws`, then create, bind, creds, delete with `--keep-resources`, adopt, purge.
- Check that a second `bind` returns only `noop`, and that `bind --dry-run` changes nothing.

## Health check (`agentctl doctor`)

Modules can implement the optional `module.Checker` interface (`Check(env *Env) (detail string, err error)`): make the cheapest authenticated read the provider offers, return a short detail such as the account or project (never a secret), or the error. `agentctl doctor` calls it with a 10 second timeout. A plugin takes part by declaring the `check` capability and handling the [`check`](#check) method. Without it, `doctor` only confirms that a trusted plugin answers `info`. Untrusted workspace plugins are reported and not run.

## Optional built-in interfaces

Besides `module.Checker`, built-in modules (Go, in `internal/module/module.go`) can implement these. Plugins take part in each through a capability and a protocol method (see [Optional methods](#optional-methods)); host code reaches them through `module.AsChecker`, `AsPermissionRefs`, `AsPermissionEditor`, `AsUsageReporter`, `AsFlower`, `AsConnector` and `AsCommander`, which only return plugins that declared the capability.

- `PermissionRefs` (capability `permissions`): `RolePermissions(spec) []string` lists the permission ids in a spec, so `role create`, `update` and `add` can check them against the catalogue and suggest the closest name.
- `PermissionEditor` (capability `edit`): `AddPermissions(spec, ids)` and `RemovePermissions(spec, ids)` return a new spec (never change the input) for `agentctl role add` / `remove` and the TUI's "add to role". Use the same ids `RolePermissions` reports. Adding an id that is already there is a no-op; removing one that is absent must be an error naming it. Roles of modules without it get `module X does not support role add/remove: use role update`.
- `Commander` (capability `commands`): `CommandSets(env)` and `CommandEnv(env, target)`, see [commands and command_env](#commands-and-command_env). Call it through `module.Commands` and `module.CommandEnvFor`, which validate the answer. The GCP module is the example (`internal/modules/gcp/commands.go`).
- `UsageReporter` (capability `usage`): `Usage(env, target) (*Usage, error)` returns `UsageItem`s (permission, last used time, used flag) plus a `Note` about tracking limits, for `agentctl unused`. Only report what the provider really records. Modules without it print `not supported for <module>`. The AWS module does it with IAM service last accessed data; GCP's IAM Recommender could do the same later.

## Module flows

The AI panel (and `agentctl assist` for a new agent) asks the user a few questions, finds a role that fits the answers or builds one, and shows a plan. What it asks comes from the module, so each module adapts the conversation to its own service and the engine never switches on a module name. A module describes its flow by implementing `module.Flower` (`internal/module/flow.go`), built-in or plugin (capability `flow`, methods above):

- `Flow(env) (Flow, error)`: the questions. A `FlowQuestion` has an `id` (local to the module; the engine asks it as `<module>.<id>`), a `prompt`, a `kind` (`choice`, `multi` or `text`), `required`, `depends_on` (and optionally `depends_value`) to ask it only when an earlier answer has a value, a static `options` list, `options_field` to take the options from `FieldOptions` of a role spec field (built-in modules only: the AWS account question reuses the role builder's picker and its consent rules), `allow_other`, a `default` and a `hint`. The flow may also list `presets` (ids from `agentctl role presets`) to offer next to the built role.
- `MatchRoles(env, answers, roles) ([]RoleMatch, error)`: the existing roles of the module that satisfy the answers, best first, each with a short reason ("only one bucket"). Be strict: a role that grants more than was asked does not match.
- `BuildRole(env, answers) (*RoleDraft, error)`: a name, description, spec and one-line summary for a new role. It is only a proposal: the engine runs the role designer's review on the spec and a new role needs the user's confirm.

`answers` is keyed by the local question id; a `multi` answer is comma-separated. The engine checks everything a plugin declares: bad ids, more than 12 questions or 20 options, and unprintable text are dropped.

Request words (optional). A flow option and a command set may carry `words`: words or phrases of a user's request that point at them (`["vm", "virtual machine"]`, up to 20, 40 characters each, one line). The AI panel matches them in code, whole words only, ignoring a word right after "not", "don't" and the like. When exactly one option of a question has its words in the request, that option is the answer (it still has to be one of the options); when several do, they are listed first and the first is the default. A command set whose words are in the request is ticked; a set with a `warning` or other than the default asks first ("Which commands may the agent run?", `<module>.commands`, defaults ticked). A monitoring request (monitor, watch, every ...) takes the module's `default` set without asking. Modules decide what their words mean; the engine never switches on a module name, and a plugin that sets no words behaves as before.

A module without a flow still works: the engine asks one text question per simple role spec field (`string`, `[]string`, `int`, `bool`; required ones must be answered) and builds the spec from the answers. Declare a flow when the choices are better than free text, as for accounts, access levels or namespaces. The built-in flows are in `internal/modules/*/flow.go`.

## Connections

Some modules manage several things of the same kind: five AWS accounts, three clusters. A module that does says so by implementing `module.Connector` (`internal/module/connect.go`; a plugin by declaring the `connections` capability): `ConnectionField`, `Connections`, `Discover`, `Connect`, `Disconnect`. The host only lists what the module returns, renders its connect step, applies the config patch it returns and remembers which connection is the default on this machine (`agentctl module default MODULE NAME`). Rules for a connector:

- `Connections` and `Discover` read config and local files only. They never run a program and never call a cloud.
- A candidate whose use runs a program or a login (`credential_process`, an exec plugin, `gcloud`) is marked `Consent`, and `Connect` refuses it unless its id is in the consent list. The host also checks this. `agentctl module connect --yes` never implies consent.
- `Connect` verifies each connection really reaches what it claims before returning it (AWS: STS must report the account the profile says).
- Accounts on this machine. A candidate may carry `Target` (what it manages: a project, a cluster), `Identity` (who it signs in as), `Source` ("your gcloud, configuration default") and `Selected` (the one the tool itself prefers). The AI panel offers the candidates that are not connected yet, names `Target` and `Identity` in the review, and connects the one in use as the first step of a plan: ctrl+s on that review is the consent. The panel matches the request against `Name` and `Target` in code; it never trusts the model for that.
- A candidate that lacks something only the user knows sets `Ask` (`Field`, `Prompt`, `Suggestions`) and `Base`; the host asks, then calls `Connect` with the manual entry `Base` plus the answer.
- A flow question with `from_account` is answered by the chosen account's `Target` and not asked.
- A failure the user fixes with one command (an expired sign-in) is returned as `*module.FixError{Problem, Command}`; the panel shows both and runs the command only when the user presses enter. Never put a program's raw error output in `Problem`.
- Anything that touches the machine's own identity (the GCP module's Google VM service account, read through the metadata server) must be injectable and never run in tests, and must never be reachable by the agent itself.
- No secrets in `agentctl.yaml`: a connection that needs a token names a secret.
- With `Env.Connection` set and the spec's connection field empty, use that connection. The host pins the resolved connection into new roles (when there are several connections, or a default), so a teammate's different default never moves a role.

Resolution order: an explicit choice (the role spec field, `--connection MODULE=NAME`, an answer in the AI panel), then the default on this machine, then the only connection. The default is per machine and workspace (`$AGENTCTL_CONFIG_DIR/defaults.json`, else `$AGENTCTL_CACHE_DIR/defaults.json`, else the user config folder), never in `agentctl.yaml`.

## Trusting workspace plugins

Plugins on your `PATH` run as soon as agentctl finds them. Plugins in the workspace `modules/` folder come from the shared repo, so anyone who can push could add one. agentctl lists them as `UNTRUSTED` and refuses to run them until you read the file and run:

```sh
agentctl module trust echo
```

Trust is stored per machine in `.agentctl/trusted-modules.json` together with the file's SHA-256. If the file changes, for example after a `git pull`, it is untrusted again until you review and trust it again.
