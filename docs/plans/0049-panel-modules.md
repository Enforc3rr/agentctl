# 0049: Modules and accounts in the AI panel

- **PR:** #49 (branch `panel-modules`, based on `sandbox-setup` = #48)
- **Status:** in progress
- **Area:** `internal/module`, `internal/modules/gcp`, `internal/app`, `internal/tui`, `docs`

## Goal

"gcp is configured on my machine, yet I get this error." The panel treated "configured" as "modules.gcp is non-empty". Now the AI panel works with what is on the machine: it offers accounts it finds (gcloud configurations, the Google VM's own service account), connects the one you choose as the first setup step of a plan, asks when the account is unclear or wrong, and lets you turn modules on and off and pick the account per module from a module store.

## Design

- A module owns discovery and its texts. `module.ConnectCandidate` gets optional `Target`, `Identity`, `Source`, `Ask` and `Base`; the host only shows and stores them. No provider name appears in `internal/app` or `internal/tui`.
- `app.Accounts(module)` joins the connected connections with the candidates found on the machine (the module's own `Discover`, which reads files only).
- Per-machine module switches live in `modules.json` next to `defaults.json` (never in `agentctl.yaml`). Existing workspaces: a module with config starts on; with nothing configured, a module with an account found on the machine starts on.
- Planner: per module an account decision (code matches the request against known names; the model only hints), questions "Which project?" and the wrong-account question, a first plan step that connects (and optionally selects) the account through `App.Connect` with consent, a fix flow for an expired sign-in (`module.FixError`).
- GCP: discovery of gcloud configurations with project and account, the active account when a configuration has no project (asks for it), and the VM's own service account via the metadata server (injectable, never in tests, only on a Google VM).
- Panel: default width 70% (a saved width stays), header with modules and accounts, a module store screen.

## Items

- [x] 1. Default panel width 70%
- [x] 2. Module and candidate types, per-machine on/off, `app.Accounts`, module store data
- [x] 3. GCP discovery: configurations, active account without project, VM service account, permissions and scopes
- [x] 4. Planner: account decision, questions, connect step first, fix flow
- [x] 5. Panel: header, review, questions, failure screen
- [x] 6. Module store screen
- [x] 7. Forms: "not set up yet" offers settings; docs, codemap

## Out of scope

Keep running, take over, schedules in the panel (#50 to #52). The visual restyle (design pass).

## Review and fixes

- The model's word for the account is `<module>.use_account`, not `<module>.account`: a module's own flow already has a question called account (AWS), and the first name swallowed its answers.
- With 70% for the panel the agents list at 120 columns is 36 wide. Its headers read "Las…" and the alert strip was cut. Below 46 columns a list with scheduled agents now shows the name (with the status as a dot) and the last run with the alert mark, and the strip under the list wraps.

## Verification

Fake modules, fake gcloud, a fake metadata fetch and a temp config dir only; no cloud, LLM or sign-in call. Gates: gofmt -l empty; go vet with GOOS linux, windows, darwin; make lint; codemap check; `go test -race ./...` all ok. Not run: a real gcloud, a real Google VM metadata server, tmux drive of the TUI, e2e. docs/reference unchanged (no command or flag changed).

## Deviations

- ctrl+o is already "AI full width", so the module store opens with ctrl+g.
- A module with no config keys at all counts as set up, so it starts on; otherwise a module with nothing configured and nothing found starts off.
- The role builder form is unchanged: only the new-agent form got the "found on this machine" wording. The role builder's modules come from the module being edited.
- The "this agent only" choice pins the new role to the chosen connection (`connection` spec field, whatever the module calls it); it does not change the default.
- When no account is selected, connecting one through the panel also selects it.

## Follow-ups
