# 0019: stream agent replies into chat as they are written

- **PR:** #19 (branch `streaming`)
- **Status:** merged (ff84cb8, 2026-12-14)
- **Area:** `internal/control/stream.go`, `internal/control/chat.go`, `internal/control/server.go`, `internal/agentrun/stream.go`, `internal/agentrun/byok_stream.go`, `internal/agentrun/claude.go`, `internal/cli/chat_live.go`, `internal/cli/chat.go`, `internal/tui/chat.go`, `docs/chat.md`, `docs/managed-agents.md`

## Goal

Chat (0013) showed a reply only when the agent had finished it, which for a long turn means a long wait with nothing on screen. The maintainer asked for streaming replies. This shows the reply growing as the agent writes it, without changing what is stored.

## Design

- **Protocol.** A new agent request `chat.delta` carries a stream id, text and an optional `reset`. The server keeps one in-progress stream per agent, in memory only (`StreamInfo{ID, Seq, Text}` in `internal/control/stream.go`; `Chat.Delta`, `Chat.Stream`), capped at 16 KiB and dropped after `StreamTTL` (2 minutes) of silence. The final message is stored exactly as before, so history, `inbox` and old clients do not change. Live `chat.history` polls wake on deltas; deltas take no poll slot. `cleanChunk` strips control characters from each chunk.
- **Wake coalescing.** At most one wake-up per `WakeEvery` (100 ms) per agent, so a flood of deltas cannot make operator polls spin. Readers compare a published snapshot (`stream.publish`).
- **Agent side** (`internal/agentrun/stream.go`): `Streamer` throttles to about 4 updates a second, `Reset` clears the stream. The supervisor's `deltaSender` posts deltas; a failed delta stops streaming but the final message is still sent. `StreamDriver` is optional: Claude Code and BYOK implement it, Codex does not.
- **Claude Code:** `-p --output-format stream-json --verbose --include-partial-messages` (`claudeArgsFor(..., stream=true)`), parsed by `parseClaudeStream`.
- **BYOK:** server-sent events for the Anthropic and OpenAI-compatible APIs (`byok_stream.go`), with key redaction that works across delta boundaries and UTF-8 splits handled.
- **Operator side.** `agentctl chat` live mode and `chat -m --wait` print the text growing on a TTY and finish the line without repeating it (`internal/cli/chat_live.go`, `livePrinter`); pipes and `--json` get only final messages. The TUI chat pane shows the in-progress reply.
- **Scripts.** `agentctl reply --stream` reads stdin incrementally, sends it as deltas (at most about 4 a second), then sends the whole text as the final message.

## Items

- [x] 1. `internal/control/stream.go`: `chat.delta` handling, in-memory stream, TTL timer, ended-id memory, wake coalescing; hooks in `chat.go` and `server.go` (deltas take no poll slot).
- [x] 2. `internal/control/stream_test.go`.
- [x] 3. `internal/agentrun/stream.go`: `Streamer`, `StreamDriver`, `readLines`, `deltaSender`; `supervisor.go` uses them.
- [x] 4. `claude.go`: stream-json mode and `parseClaudeStream`; `codex.go` left non-streaming.
- [x] 5. `byok_stream.go` and `byok_provider.go`: SSE reader and tool-call assembly for both provider families; `byok.go` `TurnStream`.
- [x] 6. `internal/agentrun/stream_test.go` (fake claude scripts, fake SSE servers).
- [x] 7. `internal/cli/chat_live.go`, `chat.go` (`reply --stream`), `chat_stream_test.go`.
- [x] 8. `internal/tui/chat.go` and `chat_test.go`.
- [x] 9. Docs: `docs/chat.md`, `docs/managed-agents.md`.
- [x] 10. Review fixes and the Linux CI fix (below).

## Out of scope

- Codex streaming.
- Storing partial replies: a reply that never gets its final message is lost when the stream expires.
- Docker and remote agents (Phase 3).

## Review and fixes

One blocker, four should-fix items and nits. Fixed in `99e077a` (PR branch commit).

Blocker:

1. In stream mode the claude diagnostics buffer held every non-`stream_event` line, including the `assistant` and `user` lines that carry tool output and file contents. `isUnknownSession` searched all of it for "session ... not found". If a resumed turn failed after the agent read a file containing that text, the session was cleared and the whole prompt re-ran, so tool side effects ran twice. Fix: the check reads only claude's own `system` and error-result lines and stderr. Test: tool output saying "session not found" does not trigger a retry.

Should-fix:

2. No server-side rate limit on `chat.delta`: a flooding agent held the global chat mutex and woke every poller on each delta, so the operator's poll returned and re-issued in a loop. Fix: wakes coalesced to one per 100 ms per agent, and streams expire on a timer that also wakes pollers.
3. A lost-session retry calls `Reset`, but after a failed delta the reset is a no-op. Fix: a failed delta stops streaming but the final message is still sent.
4. `ended` kept one id per agent, so a late delta from stream A could replace stream B's text. Fix: the last 8 ended ids are kept (`endedKeep`).
5. An Anthropic `overloaded_error` after some text is never retried, so the turn becomes "(turn failed)". Accepted; mentioned in the docs.
6. Nits fixed: `reply --stream` always sends a final message (it lingered 2 minutes after a read error); TTL expiry wakes pollers; a lone `\r` line ending, OpenAI tool calls without `index`, and no-argument calls (`{}` as in the Anthropic path) are handled in the SSE reader; tests no longer rely on `Sleep(30ms)` presence checks.

Nit the PR reply does not mention fixing: in interactive chat, `say()` can print the operator's own line into the middle of an open live line.

CI failure:

7. Linux, on `99e077a` (PR branch commit): `TestStreamFloodWakesAreCoalesced` failed with "884 wake-ups in 0.5 s of flooding, want about 10 a second at most". The coalescing allowed pollers to compare against live state that kept changing, so on a fast machine each delta let a poller return at once. It passed locally and failed on fast CI. Fixed in `e0f5aa3` (PR branch commit): wake coalescing also freezes what readers compare against, by publishing the live view once per wake interval.

Other lesson recorded in the PR: error classification must read only the tool's own diagnostics, never model or tool output (item 1).

## Verification

- `go test -race ./internal/...`; the reviewer confirmed SSE parsing, retry after output, key redaction across deltas, UTF-8 splits and escape sanitising.
- Tested with fake claude scripts and fake SSE servers only. Not verified against a real `claude` stream-json run or the real Anthropic and OpenAI streaming APIs, or on Windows beyond CI.

## Follow-ups

- Codex does not stream (documented in `docs/chat.md`).
- Partial replies are not stored; a stream that never ends is lost on expiry.
- The interactive-chat line interleaving nit above.
