# 0048: The panel sets up the sandbox itself

- **PR:** #48 (branch `sandbox-setup`)
- **Status:** merged (2026-12-22)
- **Area:** `internal/app`, `internal/runtime`, `internal/cli`, `internal/tui`, `examples/docker`, `docs`

## Goal

The AI panel's review must never show an error for something agentctl can set up (a missing image, the container listener, Claude sign-in, Docker not running). Each becomes a setup step that runs after ctrl+s, before any role or agent is created. Images get much smaller: only the harness and the tools the agent's commands need.

## Design

See the brief for #48. Details are filled in per item below.

## Items

- [x] 1. Slim generated images (harness + tools by id, content-hash tag)
- [x] 2. EnsureImage with progress, used by planner, form, launch, agent start
- [x] 3. Docker states (missing, stopped, no permission) and the fix flow
- [x] 4. Listener as a setup step
- [x] 5. Claude sign-in (token or API key) and CLI way to store it
- [x] 6. Planner setup steps with structured progress
- [x] 7. Review text wrapping and finalInstructions fix

## Out of scope

GCP account discovery (#49); schedule, commands and alert lines in the panel (#50).

## Review and fixes

Self-review found and fixed: a progress throttle that dropped the last build update (replaced by "only when it changed"); a retry after the user fixed Docker changed the step details and so the plan fingerprint ("the plan changed", fixed by keeping the wording a step was first shown with); `--bare` must not be passed to claude because it ignores OAuth (a test guards it).

### Independent review (round 1) and fixes

1. `setupDone` is now keyed by step id plus what the step was for (image tag, listen address, role spec, config entry); an edit that changes it runs the step again, with progress.
2. Setup steps run first; config entries are written after them, just before the first role. A stopped run says what was kept ("Already done and kept: ...") and only says "Nothing was created" when that is true.
3. Another `serve` process: the run stops before creating anything, says how to restart it, and "check again" confirms the new address answers.
4. The review shows which sign-in is used and who pays, `i` changes it; with both stored the panel asks once and remembers (`claude/signin`); `agentctl claude token use`. Nothing silently wins: with both stored and no choice, starting fails with a message.
5. Base image gained curl, jq and procps. Checked in a real container (727 MB image, random uid 31337, no passwd entry, read-only root, `HOME=/tmp/h`): bash, coreutils, find, grep, sed, awk, git (init and commit), ps, curl, jq, tar, `claude --version`; no model call. Without an explicit HOME such a uid gets `/`, which is read-only; agentctl always sets HOME. Moving off `:local` is said once in the start output and in the audit log.
6. The final call returns `used` ids; answers not named there are appended as plain sentences.
Nits: real port in the listener title (and that port is the one set), "setup log" wording with a plain sentence and raw output behind `l`, docker group warning, Windows start is detached (`cmd /c start`, unverified), the yes to open the port ends with any edit.
Open question answered by a test (`internal/agentrun/serve_restart_test.go`): restarting serve cuts the connection but the agent reconnects by itself (backoff up to 30 s), a reply made while serve was down is kept and delivered, chat messages are on disk. Streamed partial replies are memory only and are lost.

### Independent review (round 2) and fixes

1. The sign-in choice is `State.Claude.SignIn` (state format 7, an older build refuses it), not a secret: it was redacted everywhere and refused in tool arguments as a "secret value". No other non-secret value lives in `Secrets` (provider keys, the Claude token and webhook URLs only).
2. The model's `used` list is no longer trusted. An answer counts as used only if its words (case, spacing and punctuation ignored) are in the final text; the others are appended, and the check is repeated after the prose is cut to fit.
3. After a serve restart is asked for, the probe does a TLS 1.3 handshake verified against the workspace CA with a short timeout: ours, nothing, or another program (which gets its own message).
4. A stopped listener step says what it saved ("The address ... was saved as control.listen."), and a retry restarts serve and checks it instead of calling the step done. Steps reviewed for the same gap: Docker and image change nothing that is lost, config entries are written atomically, roles and the agent are listed in "done" as before.
5. Who pays is recorded when the first credential is stored and stays when one is removed. A missing chosen credential fails a start with a clear message and the panel asks; `claude token remove` and removing the key say what agents will do next.

## Verification

Real Docker on this machine (images removed afterwards): claude-code + gcloud built in about 100 s, 1.17 GB; as a random non-root uid `claude --version` 2.1.347, `gcloud --version` 596.0.1, git works, gsutil and bq absent. Codex alone: 680 MB, `codex --version` 0.177.4. Plain claude-code was not built (estimated about 800 MB). Everything else uses a fake docker and a fake claude; no network, no cloud, no sign-in. Gate results are in the PR description.

## Deviations

- `Planner.Execute` takes `func(PlanProgress)` (structured: state, N of M, label, elapsed) instead of a plain string callback.
- Tool ids come from a new optional `tools` field on module command sets (GCP's three sets say `gcloud`). Unknown ids give a message to use `--image`.
- The legacy `agentctl/<kind>:local` image is not trusted any more; an agent that uses it (or an older content tag) is moved to the current image when it starts. Custom `--image` values are never touched.
- For claude-code in Docker the stored Claude token wins over the API key (never both variables).
- The sign-in question is asked only for Docker agents with nothing stored; a local agent uses the login on the machine.
- The loopback probe for the listener runs only when no Docker bridge address can be bound.
- The planner passes no command sets yet (the panel does that in #50), so the tools list is empty there until then.
- The Windows "start Docker" command uses `%ProgramFiles%\Docker\Docker\Docker Desktop.exe`. The "N of M" total grows as BuildKit prints stages.
- Not verified: macOS, Windows, a real `claude setup-token` and sign-in, the Docker Desktop loopback probe, an arm64 build.

## Follow-ups
