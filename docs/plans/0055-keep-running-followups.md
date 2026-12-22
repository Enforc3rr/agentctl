# 0055: Keep running: follow-ups from the second review

- **PR:** #55 (branch `keep-followups`)
- **Status:** merged (2026-12-22)
- **Area:** `internal/app` (keep.go, rebootsvc.go, app.go, renewal.go, alerthost.go), `internal/cli`, `internal/tui/detail.go`, `internal/workspace`, `docs/managed-agents.md`

## Goal

The second review of [#50](0050-keep-running.md) found no blocker and five smaller gaps. This closes them: a boot service that forgets its workspaces, a damaged wish file that is silent, a launcher that loops on a bad candidate, and a workspace folder that was moved.

## Design

- **Workspace list.** `keep-running uninstall` no longer deletes `keep-running.json` (it holds paths only). `keep-running install` calls `RegisterKeepWorkspaces`: this workspace plus every known one that still exists (`agentctl.yaml` present). Every write goes through `updateKeepRegistry`, which holds a lock (`workspace.LockFile`, new, a thin export) so two `agent start` in different workspaces cannot drop an entry.
- **Damaged wish file.** Every write also writes `ID.json.bak` first; `readKeepChecked` uses the copy when the file is not valid JSON. If both are bad the state is `damaged`: shown on the list and the page with "run `agentctl agent start NAME`", and alerted once like down. `keepWishes` (the boot watcher) also falls back to the copy. `agent start` now writes the wish (`keepBegin`) before `rt.Start`, so a crash in between cannot leave a running agent with none, and `keepStop` undoes it when the start fails afterwards.
- **Launcher.** It skips candidates that are not regular files, not executable, or do not answer `keep-running watch --help` (an older build). When none works it writes the reason to `keep-running.problem` in the config folder, sleeps 5 minutes and exits, so the unit retries every 5 minutes instead of every 10 seconds. `keep-running status` shows the reason; a working watcher removes the file.
- **Moved workspace.** A wish records host, machine id and the workspace path. Same machine and another path is state `moved`: the page says why and what to do. `AdoptKeepWishes` rewrites the path of such wishes; it runs in `EnsureRenewals` (TUI, serve), in `keep-running install` and, implicitly, in `agent start`.
- **Nit.** The failure key can be read from `/proc/PID/environ` by the same user: said in the code comment and the docs (a forged report can only choose a class and a wait of at most 6 hours).

## Items

- [x] 1. Workspace list kept on uninstall, rebuilt on install, written under a lock.
- [x] 2. Damaged wish: last good copy, `damaged` state, alert, wish written before the sandbox starts and undone on failure.
- [x] 3. Launcher: skip non-files and old builds, 5 minute wait, reason in `status`.
- [x] 4. Moved workspace: state `moved`, adoption.
- [x] 5. Docs and the `/proc` note.

## Out of scope

Passing the failure key through a file descriptor instead of the environment.

## Verification

Tests: `TestKeepDamagedWishUsesTheLastGoodCopy`, `TestKeepBothCopiesDamagedIsShownAndAlerted`, `TestKeepFailedStartUndoesTheWish`, `TestKeepWishIsWrittenBeforeTheSandboxStarts`, `TestKeepRegistrySurvivesUninstallAndInstallRebuildsIt`, `TestKeepRegistryUpdatesDoNotDropEntries` (20 concurrent writers), `TestKeepMovedWorkspaceIsShownThenAdopted`, `TestRebootLauncherSkipsDirectoriesAndSaysWhyWhenNothingIsFound` (runs the real `/bin/sh` launcher).

## Follow-ups

None open.

Also fixed here: `TestAnotherProgramOnThePortIsNamedAsSuch` assumed port 7443 was free (it uses the port the plan chose).

Gates: `go vet` clean for linux, windows and darwin; codemap and reference up to date; `go test -race ./...` rc=0; `make e2e` all 15 sections passed. Real binary (temp workspace, fake claude): a damaged wish file with its copy good shows no problem; with both damaged the list says "keep-running record damaged: see agent show" and the page says what to do; `agent stop` then `agent start` writes it again; a wish with another workspace path shows "workspace moved" and `agent start` takes it over. Not run: `keep-running install` (it would write to the service manager).

## Later

- #57: tests no longer depend on the speed of the machine. The stand-in agent lived 30 seconds, so on a slow machine keep running (rightly) started it again in the middle of a renewal test.
