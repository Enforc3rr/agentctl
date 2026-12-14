# 0005: Create agents and roles from the TUI

- **PR:** #5 (branch `tui-create`)
- **Status:** merged (e2d67c5, 2026-12-12)
- **Area:** `internal/tui`, `internal/app/spec.go`, `internal/cli`, `docs/tui.md`, `docs/roadmap.md`

## Goal

The roadmap listed "create agents and roles from the TUI", and the TUI said creating was command-line only. This PR adds creation forms on both screens and makes long lists scroll, so the TUI is usable without leaving it.

## Design

- **Agents screen `n`:** a form with name (required), runtime (`default | local | docker | none`, changed with left and right), command (split on spaces, single and double quotes honoured), image, workdir, kind, description. `default` maps to empty, which `CreateAgent` resolves from config, so defaults match `agent create`. On success the new agent is selected and the flash points at `enter` then `b` to bind.
- **Roles screen `n`:** a module picker (untrusted plugins left out), then a form with name, description and one field per `role_spec` entry of the module (type, required flag and description as hint, example as placeholder). Values are parsed as YAML exactly as `--set` does. Permission names are checked against the catalogue with a 20 s timeout; unknown ones show `did you mean ...` and `ctrl+s` again on the unchanged form saves anyway (a signature of the trimmed values stops "save anyway" from saving a different spec). If the catalogue cannot load, the role is saved with a warning, as on the CLI.
- **Forms** (`internal/tui/form.go`): tab, shift+tab, up and down move; enter on the last field or `ctrl+s` saves; esc cancels; errors stay inline. Letters go into fields, so `q` and `?` do not quit or open help.
- **Scrolling:** list modals and the detail screen's bind picker window to the terminal height with `up N more` and `down N more`, plus pgup, pgdown, home, end.
- **Shared parsing:** `--set` parsing moved to `app.ParseSpecValue` and `app.NormalizeSpec` (`internal/app/spec.go`), now used by the CLI and TUI.

## Items

- [x] 1. Move `normalize` and value parsing out of `internal/cli/root.go` into `internal/app/spec.go`.
- [x] 2. Generic form widget: `internal/tui/form.go`.
- [x] 3. Agent create form, role module picker, role form, async results: `internal/tui/create.go`.
- [x] 4. Wire `n` on the agents and roles screens: `agents.go`, `roles.go`, `tui.go`.
- [x] 5. Scrolling modals and bind picker: `modal.go`, `detail.go`.
- [x] 6. Command-line splitter with quotes (TUI-only convenience) with a table test.
- [x] 7. Docs: `docs/tui.md`, `docs/roadmap.md`, `?` help text and footers.
- [x] 8. TUI tests in `internal/tui/tui_test.go`: agent form (runtime choice, command split, required name, duplicate name, esc, `q` and `?` typed into fields), role form (YAML list and number values, unknown permission, suggestion, second `ctrl+s` saves), scrolling with more than 15 options on a short terminal, list truncation.

## Out of scope

- Editing or deleting agents and roles from forms; creation only.

## Review and fixes

The review found no blockers and confirmed the `spec.go` move is behaviour-identical. Fixed in the follow-up commit:

1. The form was clipped from the bottom on short terminals, so the error and the "ctrl+s again to save anyway" line could be invisible: in a 14-row pane the Kubernetes role form lost its border, last fields, hint and error. Fix: the error renders above the fields and fields scroll around the focus (`TestFormShortTerminalKeepsErrorVisible`).
2. Modal window math on tiny terminals: `bodyHeight()` is at least 3, so `room` could be 0 or negative, and an empty option list panicked (`opts[0:1]`). Fix: with no room only the selected option shows, and zero options are safe (`TestModalTinyHeightAndNoOptions` reproduced the panic first).
3. `onAgentCreated` always switched to the agents screen. If the user had closed the form with esc and moved on while the create ran, they were yanked back. Fix: when the form was already closed it flashes and reloads only; selection is set only if the form was still open.
4. `onRoleModules` had no guard: pressing `n` twice queued two loads, and leaving the screen before the result popped the module picker on another screen. Fix: ignored unless still on the roles screen with no modal or form, and `n` is ignored while busy (`TestLateCreateResultDoesNotSwitchScreen`).
5. A late result cleared `m.busy` even when another operation's spinner was showing. Fix: `clearBusy` clears only when the text is its own.
- Docs: digit shortcuts pick the first nine entries regardless of scroll; `ctrl+c` inside a form quits without saving.
- Not changed: the check timeout does not cancel the goroutine (it ends when the check returns), same as the CLI.

## Verification

- `go test -race ./...`, vet for linux and windows, gofmt.
- Manual run in tmux with the built binary: created an agent whose command split into 3 args and an echo-plugin role; typo `echo:wrte` showed `did you mean echo:write?`; module picker on a 14-line terminal.
- Not verified: Windows terminals and macOS Terminal rendering.

## Follow-ups

- Still open: the permission check in the form does not take a context, so a timed-out check keeps running until it returns (the TUI process is long-lived). Not re-checked in detail.
