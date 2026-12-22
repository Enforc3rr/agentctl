# 0049: Modules and accounts in the AI panel

- **PR:** #49 (branch `panel-modules`, based on `main`)
- **Status:** merged (2026-12-22)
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
- Blocker (coordinator drive): a new role's check against the module catalogue needs credentials that only exist after the connect step. The review now defers that one check (`PlanRole.Deferred`) and says once, in plain words, that the role is checked right after the account is connected. At Execute it runs straight after the account step and before everything else: an error stops with only the account connected (the message says so) and shows the review again with the error; a warning the user has not seen and accepted also stops and shows the review again. Local checks still run in the review. Tests: planner (waits, error stops, new warning), TUI (says once, goes back to the review).
- A problem or warning shown under its role is not repeated under Errors or Warnings.
- The module list says what to do when no account is found, in the module's own words (`ConnectStep.Empty`; AWS: run `aws configure sso`, then r). The AWS implicit "default credential chain" connection is marked `Unconfirmed` when nothing on the machine shows credentials and is not listed as an account (it still resolves). The list says before enter that connecting signs in with the account's tool. A failed sign-in shows the module's sentence and the command to run, not the raw tool error.
- The header says "pick an account" when a module is on, several accounts exist and none is selected ("no account" when there is none).
- Independent review: (1) the model's hint only puts an account first in a question; selection is the request text matched in code, the stored default, or an answer. (2) Looking for accounts (a module's Discover, the VM metadata server) never runs in a render or a key handler: a background command fills a snapshot (`App.StoreSnapshot`, `RefreshStore`), the header and list read only that, "looking for accounts" shows only before the first look; test with a Discover that blocks. (3) The connect step looks the account up again and, if id, target, identity or source differ from the review, connects nothing and shows the review again. (4) On/off is checked again in Execute, in CreateRole (every path) and in the role designer, with an error naming the module store; existing roles and bindings are untouched. (5) A VM service account with only default scopes carries a warning (list and question), is listed last, and when it is the only account and the plan creates a role, the review shows an error before ctrl+s with the fix. (6) A name in the request that matches no account is said so; with one account it is used ("Using X, the only one found"), with several the question carries the sentence; the same project from two places gets distinguishing labels. (7) A damaged modules.json uses the last good copy (modules.json.good), else "configured modules on, the rest off", with one warning (`ModulesWarning`). (8) A name after a negation (not, except, but, without, ...) is never auto-picked.

## Verification

Fake modules, fake gcloud, a fake metadata fetch and a temp config dir only; no cloud, LLM or sign-in call. Gates: gofmt -l empty; go vet with GOOS linux, windows, darwin; make lint; codemap check; `go test -race ./...` all ok. Not run: a real gcloud, a real Google VM metadata server, tmux drive of the TUI, e2e. docs/reference unchanged (no command or flag changed).

Final gates after the rebase onto main and the review fixes: gofmt -l empty; go vet clean for GOOS linux, windows and darwin; make lint passes; codemap check up to date; `go test -race ./...` passed in every package (app 218 s, tui 173 s, cli 63 s). #48's planner_setup tests ran unchanged and passed.

Real binary, tmux -L test-49, 220x60, fake claude, fake gcloud (prints a fake token), fakecloud for GCP, fake docker, temp identity, cache, config and gcloud dirs. Request "monitor VMs in prateek-devbox every 5 minutes". Header before the run: "GCP pick an account" (two gcloud configurations, none selected). The review (right pane):

```
│ ✦ AI  claude                                                                                                                              70% · ctrl+←
│ ○ AWS  ● GCP pick an account  ○ GitHub  ○ Kubernetes   ctrl+g  modules
│ ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
──────────────────────────────────────────────────────────────────────────────────────────╮
Review: deploy vm-monitor                                                                 │
Everything below is created when you press ctrl+s. Nothing exists yet.                    │
Agent                                                                                     │
▌ name         vm-monitor                                                                 │
  agent        Claude Code (CLI)                                                          │
  runs in      Docker container                                                           │
  instructions Check the health of every VM in prateek-devbox: state and failed           │
               operations. Read only. End with LEVEL: ok, warning or alert.               │
  sign-in      your Claude subscription (counts against your plan)                        │
               press i to change it                                                       │
GCP  prateek-devbox                                                                       │
  signed in    your gcloud, configuration default                                         │
               you@example.com · found on this machine · selected from now on             │
Roles                                                                                     │
  GCP: the new role is checked against the GCP catalogue right after the account is       │
  connected. If that finds a problem, only the account is connected and nothing else is   │
  created.                                                                                │
  + gcp-prateek-devbox-viewer  new  GCP prateek-devbox · roles/viewer                     │
      ! roles/viewer: sensitive: viewer roles can read data as well as metadata           │
When you press ctrl+s                                                                     │
  1  Connect GCP prateek-devbox with your gcloud                                          │
     you@example.com · selected from now on                                               │
  2  Set up the agent's sandbox: Claude Code                                              │
     first time only, about 800 MB; built on this machine                                 │
  3  Let containers on this machine reach agentctl (port 7443)                            │
     so the agent in the container can talk to this machine                               │
  4  Create the gcp role gcp-prateek-devbox-viewer                                        │
  5  Create agent vm-monitor                                                              │
  6  Give vm-monitor the role gcp-prateek-devbox-viewer                                   │
  7  Start vm-monitor  (off · space to toggle)                                            │
  Same as: agentctl role create gcp-prateek-devbox-viewer -m gcp --description 'view mo…  │
  agentctl launch vm-monitor --kind claude-code --runtime docker --role gcp-prateek-dev…  │
  Ready. agentctl sets up the rest itself.                                                │
──────────────────────────────────────────────────────────────────────────────────────────╯
│ > describe what you want
```

After ctrl+s, accepting the data-read warning (y, enter), the final card:

```
│ ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
│         ╭─────────────────────────────────────────────────────────────────╮
│         │  Created vm-monitor                                             │
│         │    ✓ Connect GCP prateek-devbox with your gcloud                │
│         │    ✓ Set up the agent's sandbox: Claude Code                    │
│         │    ✓ Let containers on this machine reach agentctl (port 7443)  │
│         │    ✓ Create the gcp role gcp-prateek-devbox-viewer              │
│         │    ✓ Create agent vm-monitor                                    │
│         │    ✓ Give vm-monitor the role gcp-prateek-devbox-viewer         │
│         │  It is stopped: select it and press s to start it.              │
│         │  esc closes this.                                               │
│         ╰─────────────────────────────────────────────────────────────────╯
│ > describe what you want
```

`agentctl agent list` showed vm-monitor (docker), the role gcp-prateek-devbox-viewer with connection prateek-devbox, defaults.json selected prateek-devbox. gcloud was run only for `auth print-access-token --configuration default`, after ctrl+s.

Last round: `make e2e` passed (all sections), plus the gates below rerun on the final code.

Sign-in failure and retry, real binary (fake gcloud that exits 1 without a word until `gcloud auth login` has run): ctrl+s stopped on the first step with

```
│ ✦ AI  claude                                                                                                                              70% · ctrl+←
│ ○ AWS  ● GCP pick an account  ○ GitHub  ○ Kubernetes   ctrl+g  modules
│ ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
│         ╭──────────────────────────────────────────────────────────────────╮
│         │  Creating vm-monitor                                             │
│         │    ✕  Connect GCP prateek-devbox with your gcloud                │
│         │      gcloud could not sign in with configuration default.        │
│         │      Fix                                                         │
│         │       gcloud auth login                                          │
│         │       enter  run it here, then carry on                          │
│         │       r  try again, if you ran it yourself                       │
│         │    ○  Set up the agent's sandbox: Claude Code                    │
│         │    ○  Let containers on this machine reach agentctl (port 7443)  │
│         │    ○  Create the gcp role gcp-prateek-devbox-viewer              │
│         │    ○  Create agent vm-monitor                                    │
│         │    ○  Give vm-monitor the role gcp-prateek-devbox-viewer         │
│         │    Nothing was created. Your plan is kept.                       │
│         ╰──────────────────────────────────────────────────────────────────╯
│ > describe what you want
```

Enter ran `gcloud auth login` here, the run carried on by itself, and ended on the "Created vm-monitor" card with every step ticked; the header changed to "GCP prateek-devbox" at once.

## Deviations

- ctrl+o is already "AI full width", so the module store opens with ctrl+g.
- A module with no config keys at all counts as set up, so it starts on; otherwise a module with nothing configured and nothing found starts off.
- The role builder form is unchanged: only the new-agent form got the "found on this machine" wording. The role builder's modules come from the module being edited.
- The "this agent only" choice pins the new role to the chosen connection (`connection` spec field, whatever the module calls it); it does not change the default.
- When no account is selected, connecting one through the panel also selects it.

- CreateRole and the designer refuse only a module that is explicitly turned off (or, with a damaged switches file and no good copy, one that is not set up). A module that was never switched and has nothing configured is not blocked there, so the CLI keeps working on a bare workspace; the panel still starts such a module off.
- The VM metadata answer is cached for 5 minutes, so "the VM identity changed" is only detected when the cache has expired.
- The fingerprint of a GCP connection does not cover GCE_METADATA_HOST (review nit).

## Follow-ups
