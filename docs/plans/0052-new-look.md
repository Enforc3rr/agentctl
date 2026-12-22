# 0052: The new look of the TUI

- **PR:** #52 (branch `new-look`)
- **Status:** built, waiting for review
- **Area:** `internal/tui` (styles, panel, list, cards, footer), `tools/tuishots`

## Goal

The owner said the TUI "looks weird" on a 220x60 terminal and asked for the assistant to take 70% of the space. A design pass (approved 2026-12-22) found one root cause: every screen was only checked at 120x36 and 80x24. This PR builds the approved look: one grid, one header row per pane, the assistant first, no change in behaviour or keys.

## Design

- Tokens: faint text #797C85 dark (#747780 is only 4.23:1 on the real canvas #0D1117) and #6B6E76 light, tested.
- Grid: the list gets 30%, the assistant 70% (min list 34 columns); below 100 columns one pane at a time, `tab` switches. With no agents the assistant takes the full width. Both panes start with the same header row and hairline; body from row 6.
- Text measure 96 columns; nothing centred.
- List shows Name, Status, Schedule (fewer at narrow widths); the rest lives on the agent page.
- Review, questions, progress, Docker, sign-in, fix and warnings cards render inside the assistant pane (up to 96 columns). Modals stay only for confirmations started from a list or settings. Keys that answer a card sit inside or next to it, not only in the footer.
- Footer: at most five hints, primary first, `esc` last, the rest behind `?`.
- The review says everything once, shows no internal words, and the CLI equivalent stays behind `c`.
- The "Make a token" card no longer wraps a sentence in the middle.
- The agent page lays out rows so that "Keep running" and "Restarts" (PR #50) fit in; they are not faked here.
- Motion stays 300 to 400 ms with the existing easing; the switch from the empty full-width view to the split when the first agent appears is animated and never blocks input.

## Items

- [x] 1. Tokens and contrast test
- [x] 2. Grid helpers and pane header
- [x] 3. 30/70 split, one pane below 100 columns
- [x] 4. Pane headers and module dots, "Assistant" title
- [x] 5. List columns
- [x] 6. Empty state: the assistant takes the full width
- [x] 7. Cards inside the pane, keys beside questions
- [x] 8. Footer
- [x] 9. Measure, single-pane screens, agent page, sign-in card

## Out of scope

Keep running and Restarts rows (PR #50), any change of keys or app logic.

## Review and fixes

- Driving the real binary found that fast typing reaches Bubble Tea as one multi-rune key message; the typed-change check at the review first ignored it. Fixed (a multi-rune message starts typing), and the input is focused before it takes the key.
- The sign-in failure (`claude setup-token` exits 1) returns to the question with the error under it.
- Examples come from the modules that are on: `module.Flow.Example` (one optional field, `{account}` for the selected account), generic sentences fill the rest. GCP offers one.
- The review can show a take-over (a red headline with its reason and keys, sections, steps): `PreviewTakeOver` and the `take-over` tuishots frame prove it from sample data. The card itself is a later PR.
- Empty states are left-aligned, not centred.

## Verification

- Frames at 220x60, 160x45, 120x36 and 80x24 for 0, 3 and 25 agents with `tools/tuishots -sizes ... -agents N`, a light background with `-light`; the approved-size set is in the scratchpad `ux/built/`.
- Real binary in tmux at 220x60 and 120x36 with a fake `claude` and `gcloud`: first request, sign-in question, token card, failure and success, questions, review, a typed follow-up, agent page, roles, settings.
- gofmt, `go vet ./...` for linux, windows and darwin, codemap check: clean. `go test ./internal/tui`: pass. `go test -race ./...`: everything passes except `internal/app` TestAnotherProgramOnThePortIsNamedAsSuch, which fails the same way on origin/main (not touched here). `make e2e`: all 14 sections passed (the Docker-to-host reachability check skipped itself).

## Follow-ups

- Keep running and Restarts rows on the agent page (PR #50).
- The take-over card itself.
- The footer under a typed follow-up could say "enter send, esc clear".

## Left to do (coordinator round 2, not started in code)

Rebased on origin/main (86d1abc, #50); builds. Still to do:
1. Fit Keep running and Restarts into the agent page as in ux/after/agent-keep-running-220x60.png (keepBlock in detail.go).
2. Selection never moves text: one 2-column bar gutter inside the grid for examples (aiExampleRows), agent-page roles (detail.go, bleed row at width m.width, headings), and every list; headings at the text column.
3. Modules: headings aligned with values, no stray dot in "not connected yet", full-row highlight.
4. Breadcrumb only in the header row, not also in the top bar.
5. The size label must be the real share (120x36 said 80%): show nothing when the minimum list width limits it.
6. Progress: right-align elapsed time and "4 of 9".
7. Card keys only in the card; footer shows what the card does not; wrap keys to a second line, never drop esc.
8. Typing a follow-up: "enter send, esc clear" in both places.
9. Plain words for "set modules.github in Settings".
10. Tests: every list with each row selected keeps text columns; headings and values share columns.
11. Re-render all sizes and counts incl. light and take-over, drive the real binary at 160x45 and 80x24 and the first-agent transition, then race tests and make e2e.
