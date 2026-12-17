# 0040: Resizable AI panel and folded command output

- **PR:** #40 (branch `ai-resize`)
- **Status:** in progress (built, awaiting review)
- **Area:** `internal/tui` (aipanel.go, assist rendering), `docs/tui.md`

## Goal

Prateek, 2026-12-17, with a screenshot of the panel on a wide terminal: "make the right hand pane bigger, or allow us to customize the size". The panel was capped at 48 columns, so the assistant's command output (a module's config table) wrapped into an unreadable column.

## Design

Approved mockups 10-13 (scratchpad mock/gen3.py). Decisions:
- Opens at half the screen on the right (from 110 columns); never under 44 columns, and the list keeps at least 40.
- ctrl+left / ctrl+right resize in 10% steps (30% to 80%) and work while typing. ctrl+o toggles full width and back. The panel header shows the size ("50% · ctrl+←/→").
- The size is remembered per machine in the local cache folder (`AGENTCTL_CACHE_DIR` or the OS cache), not in agentctl.yaml.
- Long command output keeps its columns: each line is cut at the panel edge with "…", at most 8 lines are shown, then "+N lines · v view all". v opens the newest output in a full-screen view with up/down and sideways scrolling; esc returns.

## Items

- [x] 1. Width setting, resize keys, full-width toggle
- [x] 2. Persist the width per machine
- [x] 3. Folded output and the output view
- [x] 4. Docs, help and footers; tests; tuishots frames

## Out of scope

Resizing the stacked (narrow terminal) layout.

## Review and fixes

## Verification

- `go test -race ./...`, gofmt, vet on linux, windows and darwin, `make lint`, codemap check.
- Tests in `internal/tui/airesize_test.go`: widths at 120, 160 and 220 columns for 30/50/80%, clamps, ctrl+o, persistence in a new Model, folded output, the viewer, and typing never firing `v`.
- Decisions: `v` works only at an assistant step prompt (a word like "view" typed in the input must never be eaten); ctrl+o does nothing in the stacked layout.
- Frames: `go run ./tools/tuishots -out DIR` now also writes 160x40 frames (ai-half, ai-70, ai-full, ai-output).
