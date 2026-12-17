# 0039: AI panel on the main screen

- **PR:** #39 (branch `ai-panel`)
- **Status:** merged (2026-12-17)
- **Area:** `internal/app`, `internal/tui`, `internal/module`

## Goal

Prateek asked for an AI panel on the right of the agents screen: type a request, answer the questions it asks as choices, and confirm everything on a final review card. It replaces the separate A assistant.

## Design

- **Panel state** (`internal/tui/aipanel.go`) lives in `screenState`; the agents screen draws it (`agentsView` renders the list at the list width, `aiCompose` joins both). Layouts: side (>= 110 columns), below the list, one input line, or the whole body when focused on a short terminal; off under 6 body rows.
- **Focus.** `Typing` is true while the panel has the focus, so global letter keys (q, ?, :) are text. `tab`, `/` and `A` focus it. The list filter moved from `/` to `f`.
- **Planner.** `newPlannerFn` and `assistBackendFn` are function variables (tests use a fake `app.Planner`). Requests run in a command with a cancel func; `esc` cancels and a sequence number drops late answers.
- **Review card** (`aiplan.go`) is a card like the modals (`Model.aiCard`): edit via `Planner.Edit`, `ctrl+s` runs `Planner.Execute` with a progress list read under a mutex on spinner ticks.
- **Delegate.** The old assistant screen is gone; `assist.go` keeps its logic (proposals, risky confirm, masked secrets) and renders into the panel. The first request and codex opt-in moved into the panel's preview and setup.
- **Contract change:** `PlanQuestion.Next []string` (prompts of the questions still to come) for the faint "Next:" line. Multi answers are sent as comma-joined values. `Execute`'s `progress(step)` is read as "this step starts".

## Items

- [x] 1. Panel layouts, header, focus rules, empty state with examples.
- [x] 2. Conversation, questions (choice, multi, Other, text), scrollback, cancel.
- [x] 3. Review card: sections, edit, start toggle, execute with progress, result, esc back.
- [x] 4. Delegate in the panel; the A screen removed; its tests moved.
- [x] 5. No-AI setup inside the panel (claude, codex confirm, provider key, model name).
- [x] 6. First-send preview with tab to expand.
- [x] 7. tuishots frames (empty, question, role offer, review, executing, result), docs/tui.md, help rows.

## Out of scope

The real planner (#38; `planner_stub.go` stays until the rebase).

## Review and fixes

- A narrow review card clipped its steps: it now drops the subtitle and scrolls (pgup/pgdn).
- Terminals under 6 body rows get no panel (the list keeps its rows).

- Rebased onto #38 (main): the stub is gone, `planner_api.go` is main's, `newPlannerFn` calls the real `a.NewPlanner`.
- Warnings: the first ctrl+s shows them with "Accept these warnings and create everything?" (enter calls `Edit("accept_warnings","true")` then Execute, esc goes back); any edit resets it.
- An Execute refusal ("the plan changed; review it again") returns to the review with the message and the card refreshed from `Planner.Plan()`.
- Instructions show in full, wrapped, control characters stripped; kind labels come from `app.LaunchAgents` (NameBase matches the launch-form ids).
- Yes/no questions (`.change`, delegate consent, `.consent`) render as ordinary choices with "No" focused by default.

- Review round: everything from the planner and the assistant is cleaned once where it enters the panel (`aiclean.go`: control characters and C1 dropped, copies made, ids and option values left alone); step lines and argv are cleaned where shown. `Execute` returning (nil, nil) is a failure. The 80x24 card scrolls with the focused row in view and shows "↑ more" and "↓ more". The plugin's role summary is shown once when it equals the engine's; the start step is "Start NAME".

## Verification

`go test -race ./internal/tui` with a fake planner: ask, answer, Other, multi, number keys, review edit and start toggle, execute success and failure, esc back, errors block ctrl+s, delegate approve/skip/risky/secret, no-AI setup and codex confirm, focus switching, layouts. Real engine: a temp workspace with the echo plugin and a fake `claude` on PATH (no code hook) in `tmux -L test-aipanel`: prompt, a text question, the role offer, the review, ctrl+s created the role, the agent and the grant (audit shows `plan.execute`, no cloud calls). Frames: `go run ./tools/tuishots -out DIR`.

## Follow-ups

- Rebase onto #38, delete `planner_stub.go`, check `progress` and the comma-joined multi answers against the engine.
- Drive the real binary in tmux once the engine lands.
