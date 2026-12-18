# 0042: Connections for Kubernetes, GCP and GitHub

- **PR:** #42 (branch `connections-modules`)
- **Status:** ready for review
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

- Kubernetes: `clusters` entries are a kubeconfig context or a server with a token. A context whose user has an exec plugin is a Consent candidate; Connect runs the plugin (no shell, 30 s) and writes `exec: true`, and run time runs a plugin only for entries with that flag, so a committed entry can't make a machine run a program it never agreed to. Role field `cluster`.
- GCP: `projects` entries are a gcloud configuration or an `access_token_env`. Every configuration is Consent. Role field `connection`; the spec `project` still wins. gcloud runs through exec.Command with a timeout and a filtered environment; configuration names are validated so they can't become flags.
- GitHub: the role field is a new `org`, not `owner`. A role's owner is the GitHub owner of its repositories and need not equal a connection's name, and many existing roles carry an owner with no connection. `org` supplies owner, auth, installation_id and pat_secret to roles that leave them out. Discover calls no cloud: it offers the configured installation_id and a manual form (the exception the brief allowed was not needed). Listing all installations with GET /app/installations is left out.
- All three: the name `default` is reserved for the legacy single config; legacy configs are one implicit connection `default`.

## Out of scope

The host side (app, CLI, TUI, AI): #41.

## Review and fixes

- The fake SelfSubjectAccessReview used to answer allowed for anything; it now validates the object and the API group, and can deny pairs (`DenyReview`).
- A global `installation_id` is dropped when a GitHub org entry is used, so it can't leak into another organisation.

## Verification

Unit tests per module (discover and consent marking, connect, refusals, legacy as one connection, routing by spec field and env.Connection). Gates: gofmt, go vet for linux, windows and darwin, make lint, codemap check, go test -race ./....
