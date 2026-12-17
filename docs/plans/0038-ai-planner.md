# 0038: AI deploy planner with per-module flows

- **PR:** #38 (branch `ai-planner`)
- **Status:** merged (2026-12-17)
- **Area:** `internal/app`, `internal/tui`, `internal/module`

## Goal

Engine behind the AI panel: from a prompt such as 'deploy an agent with AWS access that reads everything', ask only what can't be inferred (each module defines its questions, the model may add a few), match existing roles or propose new ones, and return a plan that is created only on confirm. Non-deploy requests go to the general assistant.

## Design

- **Contract.** `internal/app/planner_api.go` (unchanged) is shared with #39. `PlanAgent.Kind` carries the launch-form id (`claude-code`, `claude-api`, `codex`, `openai`, `openrouter`) because the contract has no provider field; `LaunchAgents()` maps it to the model kind and provider.
- **Module flows** (`internal/module/flow.go`). Optional `module.Flower`: `Flow(env)` (questions: id, prompt, kind choice/multi/text, required, `depends_on` with an optional `depends_value`, static options or `options_field` resolved through `FieldOptions`, allow-other, default, hint; plus preset ids), `MatchRoles(env, answers, roles)` (best first, with a reason) and `BuildRole(env, answers)` (name, description, spec, summary). Built-ins implement it in their own package (`internal/modules/{aws,gcp,github,kubernetes}/flow.go`); plugins declare capability `flow` and the methods `flow`, `match_roles`, `build_role` (`AsFlower`; no secrets are sent). A module without a flow gets one text question per simple role spec field and a spec built from the answers (`fallbackFlow`). The engine never switches on a module name; a plugin's flow is sanitised (ids, counts, printable text).
- **Engine** (`planner.go`, `planner_flow.go`, `planner_plan.go`, `planner_exec.go`). One model call returns intent, modules, agent fields, drafted instructions, inferred answers and up to 3 extra questions. Everything is validated in code: unknown modules, question ids and option values are dropped and reported in the message; an inferred answer to a picker question must be one of the listed options and is never accepted for an option that needs consent. `intent: other` creates an `AssistSession` and returns `Delegate`. Questions come in order: agent (kind; runtime only when Docker is installed; the services when the request named none), each module's flow then its role question, then the model's extras. The role question offers existing roles that fit, "Create X · new" from `BuildRole`, then presets (a preset equal to the draft is not repeated). Typed text is matched to options (value, label, number), taken as "other" when allowed, or, for a choice it does not match, sent to the model as a follow-up. Follow-ups after the plan is ready change answers and re-ask what they affect.
- **Plan.** Each new role is reviewed with the role designer's `review` (errors go to `Plan.Errors`, warnings to the role and the plan); option and preset warnings are added; the agent is checked as `Launch` will (name, managed spec, preflight). A module that is not set up is an error. `Edit` changes name, instructions, kind, runtime, model, start and rebuilds the plan.
- **Execute.** Rebuilds the plan (errors refuse), then `CreateRole` per new role, `Launch` with the new `NoStart` option (creates the agent and binds the roles, with the same checks first), then `StartAgent` when on. Each step is audited as `plan.execute` before it runs (the audit failing stops it); the first failure stops and returns what exists.
- **Consent.** AWS options that need a look-up that may run a credentials command ask a yes/no question (`<id>.consent`) first; an option that needs an entry in the settings asks, records the entry, and Execute adds it as the first step through `AddConfigEntry`. The plan review runs with the entry overlaid in memory (`App.ConfigOverlay`), so cancelling writes nothing.
- **CLI.** `agentctl assist` always goes through the planner: `other` continues in the old assistant loop (its first turn is handed over), `deploy` asks the questions as prompts, prints the plan and confirms (`--yes` skips it; without a terminal it prints and stops). `agentctl launch --no-start` (new) is what the plan's CLI equivalent uses.
- **Limits.** 25 model calls (shared with the assistant's constant), 32 KiB of an answer read, 3 extra questions, 4 modules, 8 options per extra question.

## Items

- [x] 1. `module.Flower`, plugin capability `flow`, `AsFlower`, helpers (`Slug`, `RoleName`, `SameSet`).
- [x] 2. Flows for aws (account picker, access level, services, buckets), gcp, github, kubernetes.
- [x] 3. The engine replaces `planner_stub.go`: first Ask, questions, role matching, plan, Edit, Execute.
- [x] 4. `launch --no-start`; `agentctl assist` routes through the planner; docs/reference regenerated.
- [x] 5. docs/assistant.md, docs/writing-a-module.md, docs/codemap.md.
- [x] 6. Tests with a fake backend: full flow, existing role, invented module/option/id, `other` delegation, failure mid-way, plugin flow, fallback flow, consent, secrets, limits, CLI.

## Out of scope

- The TUI panel (#39).
- Choosing the agent's own tool access (`read`/`edit`/`full`): the plan uses the default.
- Unresolved plugin options (plugins give static options only).

## Review and fixes

Security review of the PR, and what was changed.

- **Instructions hidden from the confirm (blocker).** The CLI plan showed 200 bytes of up to 16 KiB the agent would get, so a long drafted task could hide an instruction after the visible part. Now the CLI prints all of it, wrapped at 76, with control and invisible characters escaped (`indentWrap`). Test: a 1 KB task with an escape sequence and a bidi override shows in full, wrapped, without raw control characters.
- **Warnings never needed a confirm (blocker).** `--yes` skipped the only prompt and Execute checked only errors, so a plan with a wildcard or data-read warning could be created unseen. New Edit field `accept_warnings` ("true"); Execute refuses while `Plan.Warnings` is non-empty and not accepted, and any other change resets it. CLI: `--yes` does not accept warnings; interactive asks "Accept these warnings?" separately; `--accept-warnings` (same wording as role design) accepts them without a terminal. Tests: Execute refused until accepted, a rename resets it, the CLI paths.
- **Execute could run a different plan than the one shown (blocker).** Scenario: the user reviews a plan, then something changes (an agent with the same name appears, a role changes, a follow-up), and Execute rebuilt and ran the new one. Now every plan returned by Ask, Answer, Edit or Plan() is fingerprinted (sha256 of its JSON); Execute rebuilds, compares and refuses with "the plan changed; review it again" if it differs or was never shown. Test: a name taken after the review refuses Execute and creates nothing.
- **A follow-up overwrote answers the user gave (blocker).** Scenario: the user chose "settings only", the model's follow-up reply sets "read everything", and the plan silently widened. Answers the user gave are authoritative: a different value from the model becomes the yes/no question `<id>.change` ("Change the answer to ... from 'x' to 'y'?") and is applied only on yes. Proposed values must still be listed options. Test: no leaves it, yes applies it and re-asks the role.
- **Settings entry deferred (coordinator).** A pending entry (an AWS profile not in `modules.aws.accounts`) is recorded, is the first plan step, and is written by Execute through `AddConfigEntry`. The role review validates against the entry in memory through a per-planner overlay on the designer (`Design.overlay`); there is no shared mutable field on `App`. Test: abandoning leaves the settings unchanged; Execute adds the entry first.
- **Delegation consent.** A request for the general assistant used to send its bigger context (workspace view, command reference) after the user only agreed to the planner's smaller first request. Now it returns the question `assist.delegate` first (`Preview` shows the assistant's own request); no sends nothing and resets the planner. The CLI asks, or sends with `--yes`.
- **Plugins.** Flow calls get a 30 s timeout and 1 MB of output (module `limitWriter`) and no secrets; a draft spec over 64 KB is refused; a plugin's role summary is replaced by the engine's own description of the spec, with the plugin's words quoted and labelled "(as described by the plugin)". A draft has no module field and a match must name an existing role of the plugin's own module, so a plugin cannot offer roles of another module.
- **Audit.** Each Execute step is audited before it runs (intent) and after it succeeds (result); a write error stops Execute.
- **`truncate` cut UTF-8 characters** (a model reply with accents could become invalid text on screen). It now backs up to a character boundary.


## Verification

`go test -race ./...` (twice: after the first build and after the review fixes), vet for linux, windows and darwin, `make lint`, `make codemap-check`. Not verified: the AWS flow against a real account (the designer's catalogue check needs AWS credentials), and codex or claude as the real backend (fakes only).

## Follow-ups

- Extra questions' answers are only folded into the instructions as notes; a second model call could rewrite them.
- Show the CLI's plan with the same layout as the TUI card.
