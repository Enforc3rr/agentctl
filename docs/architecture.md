# Architecture

How agentctl is put together, what each flow does step by step, which files each process writes, and which rules a change must not break. For a file-by-file index of the code see [codemap.md](codemap.md) (generated). For why things were built the way they are, read the plans in [docs/plans/](plans/) (named `NNNN-slug.md`, `NNNN` being the PR number; [PR numbers by area](#plans-by-area) at the end).

## 1. The big picture

agentctl is a Go CLI and TUI that gives AI agents their own, narrow, short-lived cloud permissions, and can also run the agents. Everything lives in a **workspace**, a folder you can commit:

```
my-workspace/
  agentctl.yaml     plain config: name, recipients (age public keys), runtime defaults,
                    modules.<name> settings, clock_in settings. Safe to commit.
  state.age         the whole state (agents, roles, bindings, orphans, secrets, audit log),
                    encrypted with age to every recipient. Safe to commit.
  modules/          optional plugin executables (run only after `agentctl module trust`)
  .agentctl/        per-machine data. Never committed (init adds it to .gitignore).
```

The per-machine files in `.agentctl/` are listed in [section 4](#4-files-on-disk-and-who-writes-them). A user's private key (the age identity) is outside the workspace, at `workspace.IdentityPath()` (`AGENTCTL_IDENTITY_FILE`, or `AGENTCTL_IDENTITY` in the environment).

### Layers

```
cmd/agentctl            main: blank-imports internal/modules/all, hands tui.Run to cli
   |
internal/cli            cobra commands: parse flags, call app, print
internal/tui            Bubble Tea screens: call app
   |
internal/app            the operations both front ends share (type App = an opened workspace)
   |
internal/model          State, Agent, Role, Binding, Orphan, ManagedSpec (pure data)
internal/workspace      find/open workspace, encrypt/decrypt state, locks
internal/module         Module interface, registry, plugin bridge (External)
internal/modules/*      aws, gcp, github, kubernetes (register themselves in init)
internal/runtime        Docker / Local / None sandboxes
internal/control        tokens, heartbeats, chat, silence, the Unix-socket server and client
internal/agentrun       the supervisor and drivers of managed agents
```

Rules of the layering: `cli` and `tui` never write state, they call `app`; `app` is the only place that combines workspace, modules, runtimes and control; `control`, `agentrun`, `runtime`, `workspace` never import `app`; a built-in module imports only `module` (and `model` through it).

### Dependency diagram

```mermaid
graph TD
  cmdagentctl["cmd/agentctl"] --> cli
  cmdagentctl --> tui
  cmdagentctl --> modulesall["modules/all"]
  modulesall --> aws
  modulesall --> gcp
  modulesall --> github
  modulesall --> kubernetes
  cli --> app
  tui --> app
  cli --> agentrun
  app --> agentrun
  app --> workspace
  app --> module
  app --> runtime
  app --> control
  agentrun --> control
  agentrun --> module
  aws --> module
  gcp --> module
  github --> module
  kubernetes --> module
  module --> model
  workspace --> model
  runtime --> model
  agentrun --> model
  control
  fakecloud["cmd/fakecloud"] --> fakes
```

(Edges are the real imports, simplified: `cli`, `tui` and `app` also import `model`, `control` and `module` directly. Regenerate the exact list with `make codemap`; each package section ends with its internal imports.)

## 2. Lifecycle flows

Function names are exact; `a` is an `*app.App` from `app.Open`.

### init

1. `cli.initCmd` (`internal/cli/misc.go`) calls `workspace.EnsureIdentity`: loads the age identity or creates it (`workspace.IdentityPath`).
2. `workspace.Init(dir, name, member)` refuses if `agentctl.yaml` or `state.age` exists, writes `agentctl.yaml` (`Workspace.SaveConfig`) with the user as the only recipient, writes an empty encrypted state (`Workspace.Save(model.New())`) and adds `.agentctl/` to `.gitignore` (`ensureLocalDirIgnored`).
3. Every later command: `app.Open` -> `workspace.Find` (walks up to `agentctl.yaml`) -> `workspace.Open` (parses config, loads the identity).

### agent create, start, stop

- **create**: `cli.agentCreateCmd` -> `App.CreateAgent`. Validates the name (`model.ValidName`), fills the runtime from `agentctl.yaml` defaults, checks `runtime.Get`, then `WS.Update` appends an `Agent` (`model.NewID("ag")`, status `created`) and calls `st.Log("agent.create")`.
- **start**: `cli.agentStartCmd` -> `App.StartAgent(ref)`:
  1. A managed agent first runs `App.PreflightManaged`: `agentrun.Preflight` (binary on PATH, provider key present) for a local one; for a docker one the image, the network listener, the key (`agentrun.DockerKey`) and the Linux binary for the container (`runtime.BinarySelector`), so nothing is issued for a start that cannot work.
  2. `App.IssueCredentials` loops over the agent's bindings, skips expired ones (`Binding.Expired`), calls `Module.Credentials` for each and merges env and files, with warnings for clashes.
  3. `App.WriteCredentials` writes `agents/<id>/credentials/*` and `credentials.env` atomically and deletes files of roles that were unbound.
  4. `runtime.Get(type)`; refuses if `Runtime.Status` is already running.
  5. `App.clearHeartbeat`, then `App.issueControlToken` (local runtime only; see [credentials and clock-in](#serve-with-clock-in)).
  6. Managed only: `App.prepareManaged` swaps the command for `<this binary> agent-run <id>`, writes `managed.json` with `agentrun.WriteLaunch` and sets `AGENTCTL_AGENT_DIR`. In docker the command is `/opt/agentctl/agentctl agent-run <id>` with container paths, the provider key goes to `credentials/llm-key` (0600, `AGENTCTL_LLM_KEY_FILE`) and `runtime.ManagedMounts` adds the mounts (see [managed agents](managed-agents.md#running-in-docker), plan 0022).
  7. `Runtime.Start(runtime.Spec{...})` returns a handle (container id or pid). On failure the token is revoked (`App.revokeControl`).
  8. `WS.Update` records `Handle`, status `running` and `agent.start` in the audit log.
- **stop**: `cli.agentStopCmd` -> `App.StopAgent`: inside `WS.Update`, `Runtime.Stop`, status `stopped`, delete `agents/<id>/credentials`, `App.revokeControl` (token hash and heartbeat gone), audit `agent.stop`.
- **delete**: `App.PlanDeleteAgent` shows the plan, `App.DeleteAgent` / `DeleteAgentWarn` release each binding with a `DeleteMode` (keep resources as `Orphan`s or delete them).

### bind, sync, unbind

- **bind**: `cli.bindCmd` -> `App.PlanBind` (calls `Module.Bind(env, target, dryRun=true)`, nothing changes) -> the user confirms -> `App.Bind` -> `App.BindExpiring`. Inside `WS.Update`: `App.bindInputs` resolves agent, role, module and the state to reuse (from an existing binding or an adopted `Orphan`); `Module.Bind(env, target, false)` creates or reconciles cloud resources and returns `(changes, newState)`; the `Binding` is stored with that `State`; the audit log gets `bind` or `bind.sync`. If the apply fails midway after creating something, the binding is saved with `Incomplete: true` and `bind.failed` is logged, so a retry finishes it and unbind can clean up. `guardInterrupt` holds Ctrl-C until the state is saved.
- **sync**: `cli.syncCmd` loops over every binding: `PlanBind`, confirm, `Bind`. `Bind` is idempotent, so syncing an unchanged binding is a `noop`. `sync --check` (`internal/cli/sync_check.go`, `checkBinding`) only plans and reports drift (`in_sync`, `drift`, `expired`, `incomplete`, `error`).
- **unbind**: `cli.unbindCmd` -> `App.PlanUnbind` -> `App.Unbind(agent, role, mode)`: with `--delete-resources` it calls `Module.Unbind`; otherwise the module resources become an `Orphan` (adoptable by a later `bind --adopt`, removable with `App.PurgeOrphan`). `dropStaleCredentials` removes the credential files of the removed role.
- **expire**: `App.ListExpired` and `App.Expire` unbind time-boxed bindings whose `ExpiresAt` has passed.

### credentials

`cli.credsCmd` and `cli.runCmd` -> `App.IssueCredentials(agentRef, onlyModule)` -> (`creds`: print, or `WriteCredentials`) / (`run`: `WriteCredentials`, then exec the command with the merged env). Every call mints fresh short-lived credentials; nothing long-lived is stored for a module (the GitHub PAT mode keeps the user's PAT as a secret in `state.Secrets`). Credential file names returned by a module are validated in `WriteCredentials` (no path separators, not `credentials.env`, not the token file).

### serve with clock-in

`cli.serveCmd` (`internal/cli/serve.go`):

1. `app.Open`, `a.Load()` to fail early on an unreadable state, `os.MkdirAll(.agentctl, 0700)`.
2. `control.NewServer(socket, tokens, heartbeatStore, onFirstClockIn)`; `srv.Lock = a.ServeLock`. `Server.Listen` takes the lock (`App.ServeLock` takes `serve.lock` with `TryLocalLock`, so a second serve fails at once), refuses a non-socket path, dials a stale socket before removing it, then `listenPrivate` creates the socket with mode 0600.
3. `control.NewOperatorToken(path)` writes a random operator token to `.agentctl/operator-token`; only its hash (`control.HashToken`) stays in memory, and the file is removed on exit.
4. `srv.EnableChat(a.ChatStore(), hash, a.ResolveAgentID)` registers the chat handlers (see next flow). `NewServer` itself registers `heartbeat`.
5. `a.ControlTokens().Prune()` drops expired rotated-out hashes.
6. A goroutine calls `App.CheckSilence` every `clock_in.interval` (re-read each time with `Workspace.LiveClockIn`).
7. `srv.Serve(ctx, ln)` accepts connections. `Server.handle` reads one JSON line per request (limit `MaxLine`), `Server.prepare` authenticates it: an operator request needs the operator token and a handler in `OpHandlers`; an agent request is verified with `Tokens.Verify(token)`, which returns the **agent id from the token, never from the request**, then the handler from `Handlers` runs with that id.

An agent clocks in with `agentctl heartbeat` (`cli.heartbeatCmd` -> `control.Send` with `Request{Type: "heartbeat"}`): it reads `AGENTCTL_CONTROL_URL` and the token from `AGENTCTL_AGENT_TOKEN_FILE`. The server's `heartbeat` handler calls `Store.Record`; on the agent's first heartbeat it calls the a first-clock-in callback callback, `App.RecordFirstClockIn`, which writes `agent.clockin` to the audit log.

Token issue happens in `App.issueControlToken` at start: `control.NewToken`, then inside `Tokens.Do` (under `control.lock`) write `credentials/control-token` with `control.WriteFileAtomic` and `Tx.Set(agentID, token)`, which stores only the SHA-256. Docker agents get a token only when `control.listen` is set: the token file and `control-ca.pem` go into the mounted credentials folder, with `AGENTCTL_CONTROL_URL=tls://host.docker.internal:PORT` (see `docs/remote-agents.md`).

Remote agents (runtime `remote`) get their token differently: `App.Enroll` stores a one-time join hash with `Tx.SetJoin`; `agentctl join` sends the pre-auth `join` request over the TLS listener, and `Tokens.Join` consumes the join token and installs the control token in one `Do` call. Rotation for them is `Tx.MarkRotate` (mints T2 once, plaintext in `.agentctl/rotations/`), `Tokens.PendingFor` (hands out that same T2 to the holder of the current token) and `Tokens.Promote` (first use of T2 ends the old token); `control.Do` stores the rotated token with `WriteFileAtomic`.

### chat and streaming

Operator side (`cli.chatCmd`, `cli.inboxCmd`, `cli.replyCmd`, `tui/chat.go`): every call is `App.ChatCall(ctx, control.Request{Type: ...}, wait)`, which reads the operator token file (missing means `ErrServeDown`), checks the socket path and calls `control.Do`.

- `chat.send`: `OpHandlers["chat.send"]` (in `Server.EnableChat`) -> `Chat.Append(agentID, FromOperator, text)` appends to `chat/<id>.jsonl`.
- `chat.history`: `OpHandlers["chat.history"]` -> `pollResponse` -> `Chat.PollLive`, a long poll (`Wait`, at most `MaxWait`) that returns messages after a cursor and, with `Live`, the reply in progress.
- Agent side: `recv` (`Handlers["recv"]`) long-polls for operator messages with `Chat.Poll`; `send` stores the agent's reply with `Chat.AppendStream`.
- Streaming: while a turn runs, the agent sends `chat.delta` requests (`Chat.Delta`: partial text kept **in memory only**, with a sequence number and an expiry timer `StreamTTL`). Readers with `Live` are woken at most every `WakeEvery`. The final `send` carries the same `Stream` id, which ends the stream (`Chat.endStream`), so the stored message replaces the live text.
- Limits: long polls use their own slots (`maxAgentPolls`, `maxOpPolls`) so they cannot starve other requests; text is cleaned with `CleanText` and capped at `MaxText`.

### launch of a managed agent

`cli.launchCmd` (`internal/cli/managed.go`): validate everything first (`model.ValidateManaged`, `agentrun.Preflight`), `App.CreateAgent` with a `ManagedSpec`, then for each `--role` `PlanBind` + confirm + `Bind`, then `App.StartAgent` (above, with `prepareManaged`).

The process that runs is `agentctl agent-run <id>` (`cli.agentRunCmd`, hidden):

1. Reads `AGENTCTL_AGENT_DIR`, `AGENTCTL_CONTROL_URL` and the token; refuses if the folder name is not the agent id.
2. `agentrun.ReadLaunch(dir)` reads the non-secret `managed.json`.
3. Takes `AGENTCTL_LLM_API_KEY` from the environment and unsets it (in docker it reads the key from `AGENTCTL_LLM_KEY_FILE` instead), then `agentrun.New(agentrun.Config{Kind: ...})` builds the driver from the `factories` registry: `newClaude`, `newCodex`, or `newBYOK` (registered by `init` in `byok.go`). The child env is `agentrun.ChildEnv(os.Environ())`, which drops agentctl's own variables so tools the agent runs cannot read the control token or the key.
4. `agentrun.NewSupervisor(Options{...}).Run(ctx)`:
   - `Supervisor.heartbeats` clocks in at every interval and whenever the state changes (`idle`, `working`).
   - an optional first `Task` runs once, after `waitReachable` sees serve; `markTaskDone` records it before the turn so it runs at most once.
   - loop: flush the reply spool (`flushSpool`), `Supervisor.recv` (long poll for `recv`), join the messages, `Supervisor.handle`: calls `Driver.Turn` (or `StreamDriver.TurnStream` with a `Streamer` that sends `chat.delta`), formats with `FormatReply`, and `Supervisor.reply` sends it. If serve is down the reply is spooled to a file in the agent folder and delivered in order before any new message; a reply is never dropped for being late.
   - A turn is never retried (it may have had side effects). A rejected token (`control.ErrUnauthorized`) ends the supervisor.

### refresh with token rotation

`cli.refreshCmd` -> `App.RefreshRunning(rotate)`: for each running agent `IssueCredentials` + `WriteCredentials` (running agents see new files at once, because writes are atomic), then if `rotate`, `App.RotateToken(ag, grace)`:

1. Inside `Tokens.Do` (`control.lock`): reload the state, check the agent is local and running (`Runtime.Status`) and has a token (`Tx.Has`); otherwise do nothing.
2. `control.NewToken`, `WriteFileAtomic` to `credentials/control-token` (a failure here leaves the old token current).
3. `Tx.Rotate(id, newToken, grace)` stores the new hash and keeps the old hash valid for `grace` (`clock_in.token_grace`, default `workspace.DefaultTokenGrace` = 10 minutes); at most `maxOld` old hashes are kept.
4. `RotateToken` returns `rotated = true` whenever the file changed; `App.auditRotations` then logs `agent.token.rotate` for all names in one `WS.Update` (the token is never in the entry). `App.RotateAgentToken` does the same for one agent (`agent rotate-token`).

Agents must re-read the token file on each request; `AGENTCTL_AGENT_TOKEN` alone stops working after the grace period. The supervisor reads it through its `Options.Token` function.

### the silence audit

`App.CheckSilence` (called by serve every interval):

1. Skips if inside the back-off set by a failed save (`silenceBackoff`, 5 minutes).
2. `Load` the state, `RefreshStatus`, read `HeartbeatStore().All()`, load open episodes from `silence.json` (`SilenceStore.Load`), `settlePending` resolves episodes left `pending` by a crash by searching the newest `recentAudit` audit entries.
3. `control.DetectSilence(heartbeats, running, open, now, interval, serveStart)` returns events and the next episode map. Silence is measured from the later of the last heartbeat and `a.ServeStart`, since nothing can clock in while serve is down.
4. Save the episodes **marked pending first** (`saveEpisodes`), then **re-open the workspace** (`workspace.Open`) and write all `agent.silent` and `agent.back` entries in one `ws.Update`, then clear the pending marks. If the audit write fails the episodes stay pending and the next check settles or repeats them; so an entry is neither lost nor duplicated across a serve restart.

## 3. State format versions and their rules

- `agentctl.yaml` has `version: 1` (`Config.Version`).
- `state.age` decrypts to YAML of `model.State`. `State.Version` is the format; `model.StateVersion` (now 3) is what this build writes at most. `Revision` is bumped on every `Workspace.Save`.
  - **v1**: the Phase 1 format. **v2** added `Binding.ExpiresAt`. **v3** added `Agent.Managed`.
  - **Write the lowest version that keeps the data**: `State.FormatVersion` returns 3 only if some agent has a `Managed` spec, else 2, so workspaces not using managed agents still open in older builds.
  - **Refuse newer**: `Workspace.Load` fails if `st.Version > model.StateVersion` ("written by a newer agentctl"). A build must never load a state it does not fully understand, because its next save would silently drop the new fields.
  - **Adding a field that older builds would drop on save means a new version number**, a bump in `FormatVersion` conditional on the field being used, and a plan that says so. Additive fields with safe zero values need no bump.
- `Load` calls `State.Validate`: ids and names are checked so a crafted state (age encrypts but does not authenticate the writer) cannot escape `.agentctl/agents/<id>` with path tricks.
- Rollback tripwire: `.agentctl/last-revision` and `.agentctl/recipients-hash` are compared on every `Load` (`Workspace.checkIntegrity`); a lower revision or a changed recipient list produces a warning, not an error.
- Other persisted formats: `control-tokens.json` has a legacy shape (a bare map of agent id to hash) that is still read; keep reading old shapes when you change a file format.

## 4. Files on disk and who writes them

In the workspace root (committed):

| File | Written by |
|---|---|
| `agentctl.yaml` | `Workspace.SaveConfig`, `UpdateConfig`, `UpdateConfigState` (`config set`, `team add`, `init`); locked read-modify-write |
| `state.age` | only `Workspace.Save`, via `Workspace.Update` (atomic temp file and rename, mode 0600) |
| `modules/agentctl-module-*` | the user or a repo; run only after `App.TrustModule` |

In `.agentctl/` (per machine, never committed; created 0700):

| File | Written by | Notes |
|---|---|---|
| `state.lock` | `Workspace.lock` | held for the whole of `Workspace.Update` |
| `control.lock` | `Workspace.LocalLock("control.lock")` | guards `control-tokens.json` and `heartbeats.json` |
| `chat.lock` | `Workspace.LocalLock("chat.lock")` | guards `chat/` file changes |
| `serve.lock` | `App.ServeLock` | held for the life of `agentctl serve`; `TryLocalLock` |
| `control.sock` | `Server.listen` | Unix socket, mode 0600 |
| `control.json` | `Workspace.UpdateControl` | per-machine listener settings (`control.listen` and friends), never committed |
| `tls/` | `CertStore` | opt-in listener: `ca.pem`, `ca-key.pem` (0600), `server.pem`, `server-key.pem` (0600) |
| `operator-token` | `control.NewOperatorToken` (serve) | removed when serve exits |
| `control-tokens.json` | `control.Tokens` (start, stop, rotate, revoke, prune) | SHA-256 hashes only, plus rotated-out hashes with expiry |
| `heartbeats.json` | `control.Store` (serve on heartbeat; start and stop clear entries) | last state, task, time per agent id |
| `silence.json` | `control.SilenceStore` (`CheckSilence`) | open silence episodes, with `pending` marks |
| `chat/<id>.jsonl`, `<id>.mark`, `<id>.1.jsonl` | `control.Chat` (serve) | messages; `.mark` is the highest id delivered to the agent; the file is rotated to `.1.jsonl` when full; deleted by `Chat.Remove` |
| `last-revision`, `recipients-hash` | `Workspace.writeLocal` | rollback tripwire |
| `trusted-modules.json` | `App.TrustModule` | SHA-256 of each trusted workspace plugin |
| `agents/<id>/` | `Workspace.AgentDir` (0700) | one folder per agent, below |

Module caches (`Env.CacheDir`, e.g. the GCP role catalogue) live outside the workspace, under the user cache dir (`<UserCacheDir>/agentctl/<module>`, see `App.Env`); they are safe to delete.

In `agents/<id>/`:

| Path | Written by |
|---|---|
| `credentials/` (`credentials.env`, module files, `control-token`) | `App.WriteCredentials`, `issueControlToken`, `RotateToken`; deleted by `StopAgent` |
| `agent.log` | the runtime (`Local.Start` opens it append-only); read by `agent logs` |
| `managed.json` | `agentrun.WriteLaunch` at start (managed agents; no secrets) |
| `reply-spool.jsonl`, the first-task marker, driver session files | the supervisor (`spoolAdd`, `markTaskDone`) and the drivers |
| `work/` | default working folder of a managed agent; holds no credentials |

## 5. Concurrency and locking

Many processes touch one workspace at once: any number of CLI commands, the TUI, one `serve`, and one `agent-run` per running agent.

1. **Workspace lock (`state.lock`)**: every write to `state.age` goes through `Workspace.Update(fn)`, which locks, **loads fresh**, runs `fn` and saves. Never `Load` then `Save` with a gap. Cross-process file locks: `lockFile` / `tryLockFile` (flock on Unix, `lock_windows.go` on Windows, where `TryLocalLock` always succeeds).
2. **`Update` holds the lock while `fn` runs**, and `Bind`, `Unbind` and `DeleteAgent` call modules (network) inside it, on purpose: the cloud change and the state that records it commit together. Do not add slow or interactive work to an `Update` callback that does not need to be there, and never prompt inside one.
3. **`control.lock`** serializes `control-tokens.json` and `heartbeats.json`. Token file write and hash write happen under one `Tokens.Do`, so start, stop, rotate and revoke cannot interleave between the file and the hash. `Workspace.Load` takes no lock, which is why `RotateToken` can call `a.Load` inside `Tokens.Do`; keep it that way, and do not call `Workspace.Update` from inside a `Tokens.Do` callback (lock order is `state.lock` then `control.lock`: `StopAgent` calls `revokeControl` inside its `Update`, so the reverse nesting could deadlock).
4. **`chat.lock`** guards changes to `chat/` files. `serve` keeps one `Chat` for its life (its message cache lives in it); other processes use a fresh `ChatStore()` only to delete files, under the same lock file.
5. **Re-open before update in serve.** `serve` runs for days. It must not write state through the `Workspace` it opened at start: `agentctl.yaml` (recipients) may have changed, and a save would encrypt to the old list. `RecordFirstClockIn` and `CheckSilence` call `workspace.Open(a.WS.Dir)` and update through that fresh workspace; `ResolveAgentID` re-reads state per request. Any new long-running writer must do the same.
6. **Atomic file replacement** for anything a running agent reads (`WriteCredentials`, `control.WriteFileAtomic`, `Workspace.Save`): write a temp file in the same folder, then rename (`control.WriteFileAtomic` also fsyncs).
7. **One serve per workspace**: `serve.lock` plus the stale-socket dial in `Server.listen`.
8. **`guardInterrupt`** (`internal/app/interrupt.go`) delays Ctrl-C during `Bind`/`Unbind` and similar so a half-applied change is still recorded.

## 6. Security model (one page)

- **Secrets at rest**: `state.age` is encrypted with age to the recipients in `agentctl.yaml`; secrets (GitHub App keys, PATs, LLM provider keys) live only there (`State.Secrets`, never serialized to JSON output). Modules read them only through `Env.Secret`. Nothing secret goes in `agentctl.yaml`, logs, audit entries or the vault.
- **Trust in the repo**: age does not authenticate the writer. So `Load` validates the state, `checkIntegrity` warns on rollback and recipient changes, config values that name env vars or URLs are checked (`module.CheckEnvName`: `AGENTCTL_` prefix or an allowlist; `module.CheckEndpoint`: https, or http to loopback only) so a committed config cannot read arbitrary env vars or send credentials in clear text.
- **Plugins**: a plugin in `<workspace>/modules/` comes from the shared repo, so it runs only after `agentctl module trust NAME` records its SHA-256 locally (`App.TrustModule`, `trusted-modules.json`); a changed file is untrusted again. Plugins on PATH were installed by the user. A plugin cannot replace a built-in.
- **Agents get least privilege and short lives**: each binding makes a separate identity per agent and role (named with a `--` separator, which names cannot contain, so pairs never collide); credentials are minted per call and expire (AWS STS, GCP impersonation tokens, GitHub installation tokens, Kubernetes TokenRequest). Binding can be time-boxed (`ExpiresAt`, no credentials after it). Modules refuse to touch resources they do not own (agent-id marker) unless adopted from an `Orphan`.
- **Agent environment**: `runtime.AgentBaseEnv` passes agents an allowlist of the operator's environment, so they never inherit `AGENTCTL_IDENTITY` or cloud credentials. Credential files and the agent folder are 0600/0700 (docker mounts are the exception, 0755/0644 on the credentials folder only).
- **Control channel**: a Unix socket with mode 0600 in `.agentctl`; one JSON request per line with a size limit; two separate token kinds (agent, operator), neither valid for the other's methods; tokens are random, stored as SHA-256, compared in constant time, and rotatable with a grace period; the agent id is derived from the token, so an agent can only read and write its own conversation; one bad connection cannot crash the server (`recover` in `Server.handle`). The opt-in TLS listener (`Server.Remote`, TLS 1.3, pinned-CA clients) serves only agent handlers, throttles failed auth per IP, and shares the connection cap; operator requests are refused on it.
- **Managed agents**: the supervisor strips agentctl's own variables from the child environment (`ChildEnv`), takes the LLM key from the environment and unsets it, never puts it on a command line, and refuses a working folder that contains or sits inside `.agentctl` (`checkManagedWorkdir`). Chat text from agents is cleaned (`CleanText`) of control characters and spoofing characters before it is stored or shown.
- **Audit log**: append-only entries in the state (`State.Log`) for bind, unbind, start, stop, rotate, first clock-in, silence; actor names come from `App.Actor`. Entries never contain tokens.

## 7. Invariants a change must not break

1. All state writes go through `Workspace.Update`. No `Load`-modify-`Save`.
2. `state.age` is never loaded when `Version > model.StateVersion`; a field older builds would drop requires a version bump through `FormatVersion`.
3. `Bind` and `Unbind` with `dryRun=true` change nothing, in the cloud or in state. `Bind` is idempotent: the same input is a `noop`.
4. A module returns **credentials, never stores them**, and only touches resources it created or was given by adoption. A module imports only `internal/module`.
5. Tokens are stored as hashes only; the agent id comes from the verified token, never from the request body.
6. The token file is written before its hash, under `control.lock`; stop and revoke remove both.
7. Anything a running agent reads is replaced atomically.
8. Long-running processes (`serve`) re-open the workspace before writing state.
9. `cli` and `tui` contain no business logic and do not write state; `app` does not print or prompt.
10. Secrets never appear in `agentctl.yaml`, JSON output, audit entries, command lines or logs.
11. Per-machine data stays in `.agentctl/` and is never committed; ids that become paths are validated.
12. A failed turn of a managed agent is never retried; a reply is never dropped for being late.
13. Every Go change ships with a plan in `docs/plans/` (CI enforces it) and a regenerated `docs/codemap.md` (CI enforces it).

## Plans by area

The plans in [docs/plans/](plans/) explain the why. The number is the PR number (`0000` is the Phase 1 foundation); open the directory for the exact file names.

| Area | PRs |
|---|---|
| Foundation: model, workspace, modules, runtimes, CLI | 0 |
| Permission checks against the catalogue, expiring bindings | 1 |
| Drift check (`sync --check`) and `doctor` | 2 |
| Role add/remove, `unused`, plugin capabilities | 3, 4 |
| TUI: create agents and roles, animations | 5, 8 |
| Hardening (PAT roles, expire, plugin info), role update, bug sweeps | 6, 7, 11, 12 |
| `who` permission lookup | 9 |
| Clock-in: `serve`, tokens, heartbeats | 10 |
| Chat over the control server, streaming replies | 13, 19 |
| Managed agents, the supervisor and drivers, BYOK | 14, 15 |
| Managed agents in Docker | 22 |
| Install script | 16, 17 |
| Token rotation and the silence audit | 18 |
| This onboarding and navigation work (codemap, newmodule, CI) | 20 |

See also the user docs: [concepts](concepts.md), [clock-in](clock-in.md), [chat](chat.md), [managed agents](managed-agents.md), [runtimes](runtimes.md), [team and security](team-and-security.md), [writing a module](writing-a-module.md), [testing](testing.md).
