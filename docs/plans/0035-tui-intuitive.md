# 0035: TUI: make every screen more intuitive

- **PR:** #35 (branch `tui-intuitive`)
- **Status:** implemented, awaiting review
- **Area:** `internal/tui`

## Goal

Prateek asked to make all screens more intuitive: plain labels, clear next steps, empty states that say what to do, and the same key for the same action on every screen. Out of scope: the new-agent flow (#33), role creation and designer (#34).

## Design

Walked each screen at 120x36 and 80x24 (tools/tuishots) as a first-time user. Confusing things found, and what changed:

| Screen | Confusing | Change |
|---|---|---|
| Agents | footer showed 10 keys including rare ones (enroll, catalogue, audit); empty state said "bind"; filter miss gave no way out; delete buttons said "delete them" | footer: open, new, start, stop, delete, filter; rare keys stay under `?`; empty state says what an agent is; "Press esc to clear it"; delete buttons say "delete agent X", "delete agent, keep resources as orphans", "cancel, keep it" |
| Agent detail | status and access buried; raw `(token tok-...)` ids; permissions as several lines per role; "bind/unbind" | an access line first (`Access: 2 roles in aws, github` or `No access yet` with the key); roles grouped by module, one line each: name and what it grants; who gave it shown for the selected role; tabs only when there are 2+ modules; actions "give role (b)", "remove role (u)"; picker has a hint and a dead end that says what to do |
| Roles | "spec", "bound agents" jargon; empty state without next step | "What X allows", "Agents that have X"; "Press n to create one, or g to describe it to the AI"; `b` is "give to agent" |
| Audit | filter on `f` | `/` filters (`f` still works); empty state explains what is logged |
| Secrets, Team | remove on `x`, add on `a`: different from the rest | `d` deletes/removes, `n` adds; plain empty states |
| Providers | `x` removes | `d` deletes (`x` still works) |
| Settings, Modules | CLI commands as intro | intro says what to do first |
| Sync, Doctor | empty states without a next step | say what to do |
| Modals | "Unbind", "delete them" | buttons name the result; long ones are one per line |

## Items

- [x] 1. Walk every screen, write the findings above.
- [x] 2. Agents: footer, empty state, filter miss, delete buttons.
- [x] 3. Agent detail: access line, roles grouped by module with one-line grants, give/remove role, no raw ids.
- [x] 4. Roles, audit, secrets, team, providers, settings, sync, doctor: wording and consistent keys.
- [x] 5. Empty-state subtitles wrap on narrow terminals.
- [x] 6. docs/tui.md, help rows, tests, tuishots (secrets, team, sync added).

## Out of scope

launch.go, create.go, design.go, form.go widgets. The modal title "Bind X to Y" is kept because the new-agent flow (#33) shares it and its tests assert it; the buttons and result messages use "give role".

## Review and fixes

Independent review (no blockers). Fixed: docs/tui.md said `e` is always edit, but on agent detail it enrolls a remote agent; the doc now says so. Left as nits: the agents footer drops `/ filter` at 80x24 (it is under `?`); the bind modal title still says "Bind X to Y" until #33 lands; secrets and team frames only showed loading in tuishots.


- Wrapped empty-state text showed up truncated behind the help card; fixed by wrapping and shortening.
- Delete modal options overflowed horizontally; they now render one per line.

## Verification

`go test -race ./...`, vet on linux, windows and darwin, `make lint`, `make codemap-check`. Frames read in `scratchpad/frames-35` at both sizes. New tests: internal/tui/intuitive_test.go.

## Follow-ups

- Chat, viewer, palette, first-run wizard and serve were read in frames and code but not reworded beyond keys; revisit after #33/#34 land.
- The "Bind X to Y" modal title should become "Give role" once #33 is merged and its tests are updated.
