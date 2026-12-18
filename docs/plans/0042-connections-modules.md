# 0042: Connections for Kubernetes, GCP and GitHub

- **PR:** #42 (branch `connections-modules`)
- **Status:** in progress
- **Area:** `internal/modules/kubernetes`, `internal/modules/gcp`, `internal/modules/github`, `internal/fakes`, `docs/modules`

## Goal

The module side of #41 (see docs/plans/0041-connections.md): each of the other three built-ins opts in to connections in its own way. Kubernetes: contexts from the kubeconfig. GCP: gcloud configurations. GitHub: the App's installations per organisation, or a PAT per organisation.

## Design

Implements `module.Connector` (internal/module/connect.go) in each module; config lists `modules.kubernetes.clusters`, `modules.gcp.projects`, `modules.github.orgs`; legacy single configs keep working as one connection.

## Items

- [ ] 1. Kubernetes Connector
- [ ] 2. GCP Connector
- [ ] 3. GitHub Connector
- [ ] 4. Strict fakes, tests and docs/modules

## Out of scope

The host side (app, CLI, TUI, AI): #41.

## Review and fixes

## Verification
