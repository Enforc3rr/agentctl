# 0012: fixes round 2 (identity race, locked config edits, unbind leftovers, GCP lag, Ctrl-C)

- **PR:** #12 (branch `fixes-2`)
- **Status:** merged (b485775, 2026-12-12)
- **Area:** `internal/workspace`, `internal/app`, `internal/modules/gcp`, `internal/modules/kubernetes`, `internal/control/server.go`, `internal/cli`, `docs/cli.md`

## Goal

The first bug sweep (0011) listed suspects it did not fix. This PR fixes eight of them, each with a test: two first runs could create different identity keys, `team` and `config` edits could clobber each other, `unbind` left credentials on disk, GCP failed on a freshly created service account, and Ctrl-C in the middle of a cloud change left resources unrecorded.

## Design

- **Identity.** `EnsureIdentity` creates the key without ever exposing a half-written file: write a temp file in the same directory (0600), fsync, then `os.Link` it into place. If the link fails with EEXIST the loser loads the winner's key. An empty file left by an old crash is replaced with a warning.
- **Config edits under the lock.** `Workspace.UpdateConfig` and `UpdateConfigState` re-read `agentctl.yaml` inside the workspace lock, apply the change, and roll back the file if the state save fails. `team add/remove` and `config set/unset` use them. The previous in-memory config pointer is restored on error.
- **Unbind leftovers.** `unbind` and `expire` drop the unbound role's credential files and env entries (`dropStaleCredentials` in `internal/app/app.go`). A stopped agent's credentials folder is deleted with no cloud calls. A running agent gets its remaining bindings re-issued; the existing pruning removes the stale files and `control-token` is untouched. Failure prints a warning naming `agentctl creds --write`. Issued tokens are not revoked and expire on their own.
- **GCP lag.** `setIamPolicy` retries "service account does not exist" (eventual consistency after `createSA`) up to 4 times over about 10 s, with its own counter, only right after the account was created.
- **Ctrl-C.** `internal/app/interrupt.go`: `guardInterrupt` makes the first SIGINT during `bind`, `unbind`, `agent delete`, `orphan purge`, `expire` and `sync` let the current step finish and be recorded ("finishing the current step ... press Ctrl-C again to abort"); a second exits 130. `SetInterruptHold(true)` is called by the CLI only; the TUI turns it off.
- **Smaller fixes.** Catalogue descriptions are cut by rune (`truncRunes`), an empty Kubernetes TokenRequest token is an error, and `agent delete` removes the credentials folder and revokes the control token only after the state save succeeds.

## Items

- [x] 1. `internal/workspace/workspace.go`: exclusive identity create (temp file, fsync, `os.Link`), test for the race and for an empty leftover file.
- [x] 2. `workspace.go`: `UpdateConfig`, `UpdateConfigState` with rollback; `internal/cli/misc.go` `team add/remove` and `config set/unset` call them; success text printed after the save.
- [x] 3. `internal/app/app.go`: `dropStaleCredentials` for `unbind` and, once per agent after the loop, `Expire`. Tests in `internal/app/app_test.go` and `expire_test.go`.
- [x] 4. `internal/modules/gcp/gcp.go`: propagation retry in `updatePolicy`; `internal/fakes/gcp.go` simulates the lag; test in `gcp_test.go`.
- [x] 5. `internal/app/interrupt.go` and `interrupt_unix_test.go`; wiring in `internal/cli/root.go`.
- [x] 6. Rune-safe catalogue truncation; `internal/modules/kubernetes/kube.go` empty-token error, with `internal/fakes/kube.go` and test.
- [x] 7. `agent delete` cleanup moved after the state save.
- [x] 8. `docs/cli.md`: Ctrl-C section, unbind/expire cleanup, tokens not revoked.
- [x] 9. Review fixes and CI fixes (below).

## Out of scope

- Per-role credential manifests (considered; see the review item 3 below).
- A `doctor` sweep for credential folders of agents that no longer exist.
- Process groups for external plugin children.

## Review and fixes

No blockers. Fixed in `080cd9a` (PR branch commit).

1. Identity: plain O_EXCL create then write leaves a window where the file exists but is empty. A racing run would read it and fail with "holds no AGE-SECRET-KEY line", and a crash in the window left a broken file that `EnsureIdentity` refused to overwrite forever. Fix: temp file, fsync, `os.Link` as described above.
2. `dropStaleCredentials` returned silently when a remaining binding could not be issued, so the leftover stayed while `unbind` printed success. Fix: a warning on stderr.
3. Re-issuing credentials for every remaining binding cost N cloud round trips per `unbind`, and per expired binding in `expire`, even for stopped agents, and ignored Ctrl-C. Fix: stopped agents get the folder deleted with no cloud calls, only running agents re-issue, it is skipped after Ctrl-C, and `expire` does it once per agent.
4. No test or doc for `expire` rewriting credentials. Added both.
5. Smaller items fixed: a comment saying "reloaded from disk" when the code restores the previous pointer; `team add/remove` printed success before the save; the GCP lag retry shared its counter with the etag-conflict budget, and ran for every `updatePolicy` caller (now own counter, only right after `createSA`); the Ctrl-C hold swallowed SIGTERM and printed into the TUI's alt screen (now CLI-only); a docs table row with an empty first cell.

CI failures (the matrix found what the Linux box did not):

6. Linux, `6c796a3` (PR branch commit): `TestPreAuthDeadlineAndBusy` failed with `write: broken pipe` at the connection cap. The server closed a busy connection while the client's request was still unread, so the "server busy" reply could be lost. Fixed in `7e8daed` (PR branch commit) with `drainClose` in `internal/control/server.go`: half-close, drain, then close.
7. Windows, `080cd9a` (PR branch commit): `TestEnsureIdentityReplacesEmptyFile` failed with mode `-rw-rw-rw-`. Windows does not honour 0600. Fixed in `b381570` (PR branch commit): the mode check is skipped on Windows.
8. Windows, `b381570` (PR branch commit): `TestPreAuthDeadlineAndBusy` failed with "An existing connection was forcibly closed by the remote host". Closing an AF_UNIX socket with unread client data makes Windows send a reset that can destroy a reply already written. Fixed by the same `drainClose` (`7e8daed` (PR branch commit)).

## Verification

- gofmt, vet for linux, windows and darwin, `go test -race ./...`, `make e2e` (9 of 9 sections).
- The interrupt test sends a real SIGINT to its own process; it is non-parallel and excluded on Windows by a build tag.
- Not verified: the Ctrl-C hold on Windows; the GCP retry against real GCP (fake only).

## Follow-ups

- External plugin children are started without their own process group (`internal/module/external.go`), so a terminal Ctrl-C also reaches them and can kill a plugin mid-apply, defeating "finish the current step" for plugin modules. Confirmed still the case in the current code.
- A crash between the state save and the credentials cleanup in `agent delete` leaves a credentials folder and a live control token for a deleted agent. I did not find a `doctor` or `sync` sweep for it.
