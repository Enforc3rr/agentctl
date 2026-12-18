# 0042: Connections for Kubernetes, GCP and GitHub

- **PR:** #42 (branch `connections-modules`)
- **Status:** merged (2026-12-18)
- **Area:** `internal/modules/kubernetes`, `internal/modules/gcp`, `internal/modules/github`, `internal/fakes`, `docs/modules`

## Goal

The module side of #41 (see docs/plans/0041-connections.md): each of the other three built-ins opts in to connections in its own way. Kubernetes: contexts from the kubeconfig. GCP: gcloud configurations. GitHub: the App's installations per organisation, or a PAT per organisation.

## Design

Implements `module.Connector` (internal/module/connect.go) in each module; config lists `modules.kubernetes.clusters`, `modules.gcp.projects`, `modules.github.orgs`; legacy single configs keep working as one connection.

## Items

- [x] 1. Kubernetes Connector
- [x] 2. GCP Connector
- [x] 3. GitHub Connector
- [x] 4. Strict fakes, tests and docs/modules

Decisions:

- Kubernetes: `clusters` entries are a kubeconfig context or a server with a token. A context whose user has an exec plugin is a Consent candidate; Connect runs the plugin (no shell, 30 s) and records consent per machine (see Review and fixes). Role field `cluster`.
- GCP: `projects` entries are a gcloud configuration or an `access_token_env`. Every configuration is Consent. Role field `connection`; the spec `project` still wins. gcloud runs through exec.Command with a timeout and a filtered environment; configuration names are validated so they can't become flags.
- GitHub: the role field is a new `org`, not `owner`. A role's owner is the GitHub owner of its repositories and need not equal a connection's name, and many existing roles carry an owner with no connection. `org` supplies owner, auth, installation_id and pat_secret to roles that leave them out. Discover calls no cloud: it offers the configured installation_id and a manual form (the exception the brief allowed was not needed). Listing all installations with GET /app/installations is left out.
- All three: the name `default` is reserved for the legacy single config; legacy configs are one implicit connection `default`.

## Out of scope

The host side (app, CLI, TUI, AI): #41.

## Review and fixes

- Re-review leftovers: InsideWorkspace checks the literal and the resolved path; any GCP token (ADC, access_token_env, gcloud) goes only to https://*.googleapis.com or loopback; a tokenFile in a kubeconfig that lives in the workspace is refused, including for the implicit default connection.

- Security review round (PR comment): consent keyed on the exec spec alone did not bind context, cluster, project or endpoints, and tokens could follow committed endpoints. Principle: anything that decides where a credential goes or what runs is pinned per machine at Connect and re-checked on every use. Replaced the narrow consent hash with a per-connection fingerprint (`internal/module/fingerprint.go`, `connection-fingerprints.json` in CacheDir, 0600, atomic): Kubernetes pins kubeconfig path, context, user, server, CA hash, insecure, auth method and the exec absolute path and spec (or server, secret names, CA for server entries); GCP pins configuration, project, absolute gcloud path and the three endpoints. Mismatch or no record fails naming the changed field; Disconnect deletes the record; Connections() appends "not connected on this machine: c to connect". Also: gcloud token only to *.googleapis.com or loopback; kube insecure only for loopback; tokenFile, exec commands and gcloud inside the workspace refused; relative exec refused; commands run by absolute path; gcloud stderr never shown; GitHub orgs refuse role overrides of installation_id/pat_secret, PAT proof is an active org membership (or own login), several orgs with none chosen is an error; Kubernetes access review is cluster-wide (namespace-scoped identities refused). Fakes: SSAR honours namespace and ScopedTo, testIamPermissions knows Projects, GitHub has /user/memberships/orgs. The implicit `default` connection of each module is not fingerprinted (it is the pre-existing top-level config) and never runs an exec plugin. Tests cover committed server, endpoint, context and project changes, tokenFile in the repo, relative and in-repo exec, role pat_secret override.

- Security (coordinator review): the first version wrote `exec: true` into the shared agentctl.yaml and ran a kubeconfig exec plugin for such entries. Failure scenario: anyone who can commit adds `{name: x, kubeconfig: ./evil.yaml, context: c, exec: true}`, and every teammate's agentctl runs evil.yaml's plugin. Fixed: `exec` in config is refused; consent is stored per machine in env.CacheDir (`exec-consent.json`, 0600, atomic) as a sha256 of the exec spec keyed by connection name and absolute kubeconfig path; run time runs a plugin only if the hash matches, else it fails asking for `agentctl module connect kubernetes`. GCP does the same for gcloud (`gcloud-consent.json`) and validates configuration names (no leading `-`). Tests: committed exec refused, changed command refused, consent on one CacheDir not valid on another, flag-like configuration refused.

- The fake SelfSubjectAccessReview used to answer allowed for anything; it now validates the object and the API group, and can deny pairs (`DenyReview`).
- A global `installation_id` is dropped when a GitHub org entry is used, so it can't leak into another organisation.

## Verification

Unit tests per module (discover and consent marking, connect, refusals, legacy as one connection, routing by spec field and env.Connection). Gates: gofmt, go vet for linux, windows and darwin, make lint, codemap check, go test -race ./....
