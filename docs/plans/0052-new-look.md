# 0052: The new look of the TUI

- **PR:** #52 (branch `new-look`)
- **Status:** in progress
- **Area:** `internal/tui` (styles, panel, list, cards, footer), `tools/tuishots`

## Goal

The owner said the TUI "looks weird" on a 220x60 terminal and asked for the assistant to take 70% of the space. A design pass (approved 2026-12-22) found one root cause: every screen was only checked at 120x36 and 80x24. This PR builds the approved look: one grid, one header row per pane, the assistant first, no change in behaviour or keys.

## Design

- Tokens: faint text #747780 dark and #6B6E76 light (4.5:1), tested.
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

- [ ] 1. Tokens and contrast test
- [ ] 2. Grid helpers and pane header
- [ ] 3. 30/70 split, one pane below 100 columns
- [ ] 4. Pane headers and module dots, "Assistant" title
- [ ] 5. List columns
- [ ] 6. Empty state: the assistant takes the full width
- [ ] 7. Cards inside the pane, keys beside questions
- [ ] 8. Footer
- [ ] 9. Measure, single-pane screens, agent page, sign-in card

## Out of scope

Keep running and Restarts rows (PR #50), any change of keys or app logic.

## Review and fixes

Nothing yet.

## Verification

Nothing yet.

## Follow-ups

None yet.
