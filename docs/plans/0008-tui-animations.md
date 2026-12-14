# 0008: TUI animations with a reduced-motion switch

- **PR:** #8 (branch `tui-motion`)
- **Status:** merged (23505cf, 2026-12-12)
- **Area:** `internal/tui/anim.go`, `internal/tui/tui.go`, `internal/tui/agents.go`, `docs/tui.md`, `go.mod`

## Goal

Add subtle motion to the TUI, as asked for Phase 2, without costing CPU when idle and with a way to turn it off for accessibility, `NO_COLOR` users and dumb terminals.

## Design

- **One animation clock** in `internal/tui/anim.go`. It ticks only while something animates: 60 ms for short effects, 300 ms when only the running-agent pulse is active, and no tick when idle. `Update` is wrapped so the tick command is batched with the inner command (`tea.Batch(cmd, m.track())`).
- **Effects:** modals and forms draw in top-down (about 180 ms, `revealLines` cuts only at line breaks so no escape sequence is split); success flashes type in (about 150 ms) and fade from bright to normal green, errors appear at once; running agents' status pulses through four greens (1.2 s cycle); the header crumb fades from accent to dim on a screen switch.
- **Reduced motion:** `AGENTCTL_NO_ANIMATION` (`1`, `true`, `yes`, `on` turn it off; `0` and empty leave it on) or a non-empty `NO_COLOR` shows the settled frame. `reducedMotion()` reads the environment; `SetAnimations` overrides it.
- Existing TUI tests run with animation off (`TestMain` sets the variable).

## Items

- [x] 1. Clock and tick chain: `internal/tui/anim.go` (`track`, `onAnim`, `progress`, `fastActive`, `pulseActive`).
- [x] 2. Reveal for modals and forms: `revealLines`.
- [x] 3. Flash typewriter and fade: `flashDur`, `flashView`, `fadeAdaptive`.
- [x] 4. Running-agent pulse: `statusStyle`, used by `internal/tui/agents.go`.
- [x] 5. Crumb sweep on screen switch: `crumbStyle`.
- [x] 6. Wire the clock into `Update` in `internal/tui/tui.go`; colour helpers `mixHex`, `mixAdaptive`.
- [x] 7. Reduced-motion switch and docs in `docs/tui.md`.
- [x] 8. Tests: `internal/tui/anim_test.go` (idle tick stops, first frame differs and settles, reduced motion), plus one per review fix.

## Out of scope

- Animation of the detail screens beyond the items above.
- Any configuration beyond the environment variables.

## Review and fixes

The review verified that `tea.Batch` swallows no command, that sizes 0x0, 1x1 and 10x3 do not panic, and that ticks stop once settled. Fixed in `aede294` (PR branch commit):

1. A running agent on the agents screen keeps the 300 ms pulse tick alive. `track()` returned early while `ticking` was true, so the in-flight tick kept its 300 ms step: opening a modal showed one line for up to 300 ms and the 180 ms reveal never animated (same for forms, flashes and the crumb sweep). Fix: generation-counted ticks. A new fast animation starts a fast chain and drops the stale slow one; ticks of an old generation are ignored; toggling `SetAnimations` mid-flight leaves a single chain.
2. An empty `NO_COLOR=` counted as set (`LookupEnv`), but the no-color spec says only non-empty applies, and doctor and unused already used `Getenv(...) != ""`. Fix: non-empty only.
3. `AGENTCTL_NO_ANIMATION` was parsed ad hoc. Fix: explicit parsing, documented.
4. The pulse ticked even when no running agent was visible (a filter hid them all) or the colour profile is Ascii, which contradicted "an idle TUI uses no extra CPU". Fix: pulse only for visible running agents and not on the Ascii profile (`colorProfile()`).
5. A 240 ms crumb sweep ran at every launch. Fix: none at startup.
- New tests for each fix, including env parsing and the slow-to-fast handover.

## Verification

- gofmt, vet for linux, windows, darwin, `go test -race ./...`.
- Smoke test in a real terminal: form reveal grew 3, 6, 11, 15 lines; the pulse cycled colours 78, 115, 158.
- Not verified: terminals with limited colour (only the Ascii path is reasoned about, not run), Windows consoles.

## Follow-ups

None known. `go.mod` changed only to make `github.com/muesli/termenv` a direct dependency (the Ascii check in `anim.go` imports it) instead of an indirect one.
