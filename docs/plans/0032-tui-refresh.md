# 0032: TUI visual refresh and motion

- **PR:** #32 (branch `tui-refresh`)
- **Status:** merged (2026-12-16)
- **Area:** `internal/tui`, `internal/workspace` (config key), `tools/tuishots`, `docs/tui.md`

## Goal

Prateek (2026-12-16): "Check and work upon the animations too, current animations look bad and TUI isn't good." Before: modals and forms wiped in line by line (a box showed without its bottom border for two frames), running agents pulsed in four hard colour steps, flashes typed out, and the screens were plain text with a `>` cursor and a crowded footer.

## Design

Restraint: one type system, lots of space, nothing shouting. Neutral chrome, colour only where it means something, no painted terminal background (backgrounds only for the selection bar, pills, keycaps and input fields). One easing curve, `cubic-bezier(.2,.8,.2,1)`, as on the website.

Tokens (`styles.go`, light / dark): ink `#111316` / `#E6E8EB`, muted `#5F6168` / `#8E9099`, faint `#9A9CA3` / `#5B5E66`, line `#E2E4E8` / `#262A31`, surface `#EEF0F3` / `#171A20`, select `#E3EDFB` / `#172436`, accent `#0A64D8` / `#3291FF`, ok `#1A7F37` / `#3FB950`, warn `#9A6700` / `#D29922`, bad `#CF222E` / `#F85149`. A `canvas` colour (assumed terminal background) is the target of fades only. A test rejects hex literals outside `styles.go`.

Shared components (`components.go`, `topbar.go`, `help.go`): top bar with a sliding tab pill and a crumb, one table renderer (faint header, full-width select bar with `▌` edge), glyph+word status cells, centred empty states, status line, keycap footer that fits and never cuts a hint, cards (max 76 wide, line-coloured border), two-column help.

Motion (`anim.go`): `ease()` solves the bezier with Newton steps; `fadeANSI` blends a rendered string toward the background so any component fades without restyling; 33ms ticks only while something moves, 100ms for the running dot, one wake-up tick for the toast hold. Fades need truecolor; 256-colour, ASCII, `NO_COLOR`, `AGENTCTL_NO_ANIMATION` and `tui.animations off` render settled frames.

## Items

- [x] 1. Tokens and styles; shared components (table, cards, keycaps, status line, empty state, top bar, hairlines).
- [x] 2. Every screen moved onto them (agents, detail, roles, audit, catalogue, settings and its sections, list screens, palette, help, wizard, forms and modals).
- [x] 3. Motion rewrite: screen enter stagger, tab pill slide, selection bar fade, card fade-and-rise with dimmed backdrop, toast lifecycle, breathing dot, braille spinner. Removed `revealLines`, the typewriter, `crumbStyle` and the 4-step pulse.
- [x] 3b. Motion tuned after review (2026-12-16, "more motion"): enter 350ms/30ms stagger/12 rows, startup bar 300ms first, pill 380ms, cards 320ms with a 2-row rise and a 160ms close fade, bars 200ms, toast 250ms/4s/500ms, dot sinks 55%.
- [x] 4. `tui.animations` config key (`on`/`off`), shown in Settings, General.
- [x] 5. `tools/tuishots` (settled screens at 120x36 and 80x24; `-frames` for every animation frame).
- [x] 6. Tests: ease, fadeANSI, idle ticks, running-dot ticks, input during animation, reduced motion and 256-colour, selection fade, toast, no hex literals, 80x24 fit, footer; existing tests updated to the new rendering.
- [x] 7. `docs/tui.md`.
- [x] 8. Review round (2026-12-16): View is pure (Update and `track` note cursors and the open card); only mid-fade lines are faded (settled backdrop dim, resting agent rows and footers are cached); `fadeANSI` is one builder and handles colon forms and clamps to 0..255 (`FuzzFadeANSI`); ASCII glyph fallback; a replaced slow tick keeps its elapsed time; light-background and NO_COLOR tests.

Scrollable help: the help card scrolls with `↑` `↓` `pgup` `pgdown` (markers `↑ more` and `↓ more`). It keeps main's "any key closes" with this one key change: those four keys scroll instead of closing; `j` and `k` still close.

Glyph fallback: with `AGENTCTL_ASCII=1`, an Ascii colour profile, or a Windows console whose output code page is not 65001, every glyph is replaced from one table in `styles.go` (`*` running, `o` stopped, `x` exited, `~` starting, `|` edge, `-` rules, `+-|` borders, `v more` and `^ more`).

## Out of scope

Mouse support, themes beyond light and dark, changing keys or behaviour (the `>` cursor is gone, and `↑` `↓` `pgup` `pgdown` scroll the help instead of closing it).

## Review and fixes

- The backdrop dim also uses `fadeANSI`, so it is skipped whenever fades are (no truecolor injected into 256-colour output).
- The serve badge no longer shows the pid; a serve that fails to start shows its reason on the status line.

## Verification

- `go test -race ./...`, `go vet` on linux, windows and darwin, `gofmt`, `make codemap-check`.
- `go run ./tools/tuishots -out DIR` and `-frames`. Screens: agents, agents empty, detail, roles, audit, settings, new-agent form, delete confirmation, help, palette, toast, error, wizard welcome, at 120x36 and 80x24. Frames: startup, tab switch, cursor move, form open, toast, running dot.
- Idle CPU measured in a tmux server of its own (see the PR description).

## Follow-ups

- List screens say "N items"; give each a real unit.
