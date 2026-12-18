# 0041: Module connections with a per-machine default (core and AWS)

- **PR:** #41 (branch `connections`)
- **Status:** in progress
- **Area:** `internal/module/connect.go`, `internal/app`, `internal/cli`, `internal/tui`, `internal/modules/aws`, plugin protocol, docs

## Goal

Prateek, 2026-12-17: "add a feature to connect certain accounts to modules. For example I've aws, gcp modules etc. And each of them have 5 profiles, so I should be able to connect one of the profile as default profile that will be used by local ai to create or do any operation." His decisions: whether a module has connections, and how they are added, is each module's own choice (no generic connect flow); the default is used by everything (AI, TUI, CLI) unless something names another; connections are shared in agentctl.yaml, the default is per machine; all four built-ins opt in; shown on the module page in Settings and in the AI panel header. Mockups 14-18 approved.

## Design

Contract: `internal/module/connect.go` (`Connector`, `Connection`, `ConnectStep`, `ConnectCandidate`, `ConfigPatch`, `CapConnections`) and `Env.Connection`. Kubernetes, GCP and GitHub implement it in #42.

## Items

- [ ] 1. App: list connections, per-machine default store, resolution into Env.Connection, pin on role create, apply ConfigPatch, audit
- [ ] 2. Plugin protocol: connections capability
- [ ] 3. AWS Connector
- [ ] 4. CLI: module connections / connect / disconnect / default
- [ ] 5. TUI: modules list column, module page, connect step, AI panel header
- [ ] 6. AI: planner and assistant use the defaults
- [ ] 7. Docs and tests

## Out of scope

Kubernetes, GCP and GitHub connectors (#42).

## Review and fixes

## Verification
