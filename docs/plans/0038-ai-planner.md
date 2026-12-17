# 0038: AI deploy planner with per-module flows

- **PR:** #38 (branch `ai-planner`)
- **Status:** in progress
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

(to be filled in after review)

## Verification

`go test -race ./...`, vet for linux, windows and darwin, `make lint`, `make codemap-check`. Not verified: the AWS flow against a real account (the designer's catalogue check needs AWS credentials), and codex or claude as the real backend (fakes only).

## Follow-ups

- Extra questions' answers are only folded into the instructions as notes; a second model call could rewrite them.
- Show the CLI's plan with the same layout as the TUI card.
