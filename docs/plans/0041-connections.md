# 0041: Module connections with a per-machine default (core and AWS)

- **PR:** #41 (branch `connections`)
- **Status:** merged (2026-12-18)
- **Area:** `internal/module/connect.go`, `internal/app`, `internal/cli`, `internal/tui`, `internal/modules/aws`, plugin protocol, docs

## Goal

Prateek, 2026-12-17: "add a feature to connect certain accounts to modules. For example I've aws, gcp modules etc. And each of them have 5 profiles, so I should be able to connect one of the profile as default profile that will be used by local ai to create or do any operation." His decisions: whether a module has connections, and how they are added, is each module's own choice (no generic connect flow); the default is used by everything (AI, TUI, CLI) unless something names another; connections are shared in agentctl.yaml, the default is per machine; all four built-ins opt in; shown on the module page in Settings and in the AI panel header. Mockups 14-18 approved.

## Design

Contract: `internal/module/connect.go` (`Connector`, `Connection`, `ConnectStep`, `ConnectCandidate`, `ConfigPatch`, `CapConnections`) and `Env.Connection`. Kubernetes, GCP and GitHub implement it in #42.

## Items

- [x] 1. App: list connections, per-machine default store, resolution into Env.Connection, pin on role create, apply ConfigPatch, audit
- [x] 2. Plugin protocol: connections capability
- [x] 3. AWS Connector
- [x] 4. CLI: module connections / connect / disconnect / default
- [x] 5. TUI: modules list column, module page, connect step, AI panel header
- [x] 6. AI: planner and assistant use the defaults
- [x] 7. Docs and tests

## Out of scope

Kubernetes, GCP and GitHub connectors (#42).

## Review and fixes

- Pinning (revised after review): a role is pinned whenever the resolved connection is a named one, an entry of the module's config list, even when it is the only one. The implicit legacy connection (AWS `default`, no entry) is never pinned, which keeps preset spec comparisons stable. Several named connections and no default still error with "pick one".
- At bind, credentials and dry-run time an unpinned role with several named connections is an error ("role X names no account ... set account=… or recreate it"); the machine default never applies to an existing role. `roleEnv` gives a role's operations its own connection, or the only one, never the default; the default applies to role creation (pinning) and to operations without a role (catalog, doctor, the AI's lookups).
- `module.ConsentError` (new, `connect_ext.go`) lets Connect say which candidate needs a yes; the host checks consent itself before calling Connect too, so a plugin cannot skip it.
- Re-check (`r` in the TUI, `App.CheckConnection`) feeds the connection's own config entry back to Connect as the manual form and discards the patch. AWS Connect accepts `profile` in the manual form for this.
- The plugin `connections` answer carries `connection_field`; the host caches a plugin's answer per session and config.
- Consent for AWS means a `credential_process` on the profile or anywhere along its `source_profile` chain. SSO (cached token) and web identity (token file) start no program in the SDK, so they are not consent candidates, matching mockup 16.
- No workspace id exists, so the defaults file is keyed by the workspace's absolute (symlink-resolved) path.
- "e edit" on the module page opens the module settings form; editing a single account entry is done there (the accounts list is YAML).
- Security review fixes. `App.ApplyConnectionPatch` is connect-only (Add; Remove refused). The patch of a Disconnect goes through the internal `applyPatch` and may remove only the one name being disconnected and add nothing. `Key` must be a list the module declares in `Info().Config` (type `list` or `[]map`); anything else is refused. Entries are validated by the host: a name matching `[A-Za-z0-9][A-Za-z0-9._-]{0,62}` (the same rule the Kubernetes, GCP and GitHub modules already use; deviation from the review's lowercase-only regex, which would refuse GitHub org names with capitals), the reserved `default` refused in any case, string values without control or format characters, nested lists or maps only when the module has a `ConfigEntryChecker`, then the checker's own rules. The audit action follows the operation and the `Checked` lines go through `Printable` with a 160-character cap per line, at most 8 lines and 600 characters in all.
- AWS re-pointing. Each named AWS connection has a per-machine fingerprint (`internal/module/fingerprint.go`): account id, endpoint, the profile and its `source_profile` chain with each sign-in method (sso, web identity, static, role, credential_process with its command), and for admin-role entries the `admin_role_arn` plus the operator profile and its chain. Connect records it (re-check refreshes it), Disconnect deletes it, and `connect()` (bind, issue, catalog, dry-run) and `Check` (doctor) recompute it and refuse on a change or when the connection was never connected here, with #42's wording and the `not connected on this machine: c to connect` detail suffix. The STS account check stays at Connect and on use as #34 does it. The implicit legacy `default` connection is not pinned.
- `UpdateRole` pins like create when the spec changes: a spec without the connection field gets the resolved named connection; a role that was pinned cannot lose the pin; an explicit change to another connection is allowed.
- Disconnect matches roles by connection name and by any plain value of the connection's config entry (an AWS role naming the account id), and refuses removing the last named connection while any role names a connection. Entries with only an `id` count as named (the id is their name) and are pinned.
- Manual forms and re-checks: the host refuses a Consent candidate whose id appears in the entry (an AWS `profile`) unless it is in the consent list, then passes the consent to the module. A manual `admin_role_arn` entry is verified by assuming the role and checking the STS account before it is added (already in `aws.Connect`, now tested).
- Re-review fixes. A committed entry named `default` (any case) is refused in every module: `rawConnections` refuses the config, AWS `connect()` and `Check` refuse it, and only a nil account (no accounts entry) is the implicit legacy connection. A re-check never writes a fingerprint: the host snapshots the module's fingerprints around Connect, restores them, and reports the changed fields (or "not connected here") telling the user to connect again (`c`, with consent). A refused connect patch restores the snapshot, and a Disconnect's record is deleted only once its patch applied. #42's modules were not exposed to the `default` hole (they check any non-empty connection name).
- Not done (nits): the defaults file still has no lock between processes.

## Verification

- `go test -race ./...`, `gofmt -l .`, `go vet` for linux, windows and darwin, `make lint`, codemap check: pass.
- New tests: `internal/app/connections_test.go` (store isolation, stale default, resolution, pin, teammate default, patch audit, consent, disconnect, planner default and user answer, fingerprint, redacted context), `internal/module/connect_ext_test.go` (plugin round trip, no secrets sent, 1 MB cap), `internal/modules/aws/connect_test.go` (Discover runs nothing, STS check, mismatch, consent, admin role), `internal/cli/connect_test.go` (the four commands, `--pick`, `--consent`, `--connection`, numbered list), `internal/tui/connections_test.go` (list columns, module page, connect with consent and names, disconnect, header).
- Screens for mockups 14 to 18: `go run ./tools/tuishots -out DIR` writes `modules`, `module-aws`, `connect-aws` and the agents screen with the "uses" line.
