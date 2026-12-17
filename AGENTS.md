# AGENTS.md

Guide for AI coding agents (Claude Code, Codex, Cursor and others) and new contributors. Longer recipes: [docs/for-agents.md](docs/for-agents.md).

## What this is

agentctl is a Go CLI and TUI that manages AI agents and their cloud permissions. It keeps a registry of agents (Claude Code, Codex, BYOK, custom programs), runs each in a sandbox (Docker or a local process), and grants each one reusable roles in AWS, GCP, GitHub, Kubernetes or any plugin module. Everything is stored in a workspace: `agentctl.yaml` (plain config, safe to commit) and `state.age` (age-encrypted agents, roles, bindings, secrets, audit log). Repo: github.com/Enforc3rr/agentctl.

## 60-second orientation

- Read [docs/architecture.md](docs/architecture.md) for how the pieces fit and [docs/codemap.md](docs/codemap.md) for a generated map of packages and files (`make codemap` regenerates it, `make codemap-check` verifies it).
- Read [docs/plans/](docs/plans/README.md) for the area you will change. Plans record why things are built the way they are and what was rejected.
- The shape: `cmd/agentctl` calls `internal/cli` (cobra) or `internal/tui` (Bubble Tea). Both call `internal/app`, which holds every operation (so CLI and TUI cannot drift). `app` uses `internal/workspace` (find, decrypt, lock, save), `internal/model` (data types), `internal/module` (module interface and plugin protocol), `internal/modules/*` (aws, gcp, github, kubernetes), `internal/runtime` (local, docker, none, remote), `internal/agentrun` and `internal/control` (managed agents, which can run in Docker, the local control socket for chat, and the opt-in TLS listener for Docker and remote agents).
- Put logic in `internal/app`, not in `cli` or `tui`.

## Setup

```sh
make setup      # about 10s warm, a minute cold: checks Go vs go.mod, downloads modules, builds bin/, smoke test
```

Needs Go at the version in `go.mod`. Docker and Python 3 are optional; tests that need them skip themselves. Safe to re-run.

## Build, test, lint

| Command | What | Time (warm cache) |
|---|---|---|
| `make build` | `bin/agentctl`, `bin/fakecloud` | a few seconds |
| `make test` | `go test -race ./...` | about 1 to 3 min |
| `go test ./internal/app/ -run Name` | one package or test | seconds |
| `make lint` | `gofmt -l .` must print nothing, plus `go vet` | seconds |
| `make e2e` | real binary against fakecloud (moto if Docker) | 1 to 3 min |
| `make demo` | scripted tour against fakecloud | seconds |
| `go run ./docs/gen docs/reference` | regenerate the command reference | seconds |

Run `make lint test` before every push; add `make e2e` if you touched the CLI, a module or a runtime. After changing commands or flags, regenerate `docs/reference`.

## Run the CLI without a terminal

Never use your real identity or workspace. Use a temp one:

```sh
REPO=$PWD                                # the repo root, after `make build`
T=$(mktemp -d)
export AGENTCTL_IDENTITY_FILE=$T/id.txt AGENTCTL_CACHE_DIR=$T/cache AGENTCTL_USER=agent
unset AGENTCTL_IDENTITY AGENTCTL_WORKSPACE
mkdir $T/ws && cd $T/ws
$REPO/bin/agentctl init --name scratch --member agent
$REPO/bin/agentctl agent create bot --kind custom --runtime none
$REPO/bin/agentctl agent list --json
```

- `--json` prints machine-readable output; `--yes` (`-y`) answers confirmations. Without a terminal, a command that would prompt fails with "confirmation needed: re-run with --yes" instead of hanging.
- Env vars: `AGENTCTL_IDENTITY_FILE` (identity path), `AGENTCTL_IDENTITY` (the key itself), `AGENTCTL_WORKSPACE` (workspace dir, else found by walking up for `agentctl.yaml`), `AGENTCTL_CACHE_DIR`, `AGENTCTL_USER` (actor name in the audit log), `AGENTCTL_DOCKER` (docker binary), `AGENTCTL_NO_ANIMATION=1` (TUI).
- Exit codes: 0 ok; 1 error (also `doctor` with a failing check, `sync --check` when a check could not run); 2 `sync --check` found drift. Errors print `error: ...` to stderr. Exit codes come from `*ExitError` in `internal/cli/exit.go`.
- Fake providers: `bin/fakecloud --gcp 127.0.0.1:PORT [--github ADDR --github-key-out F --kube ADDR --kubeconfig-out F]`. Other config keys: `modules.github.api_url`, `modules.kubernetes.kubeconfig`, `modules.aws.endpoint`. `scripts/demo.sh` is a working example; `test/e2e.sh` is the full one. Flags: [docs/testing.md](docs/testing.md).
- Machine-readable lists: `agentctl agent list --json` (alias `agents --json`), `agentctl role list --json` (note `agentctl roles` alone only prints help).

A complete GCP example (run it right after the setup block above, in the same shell):

```sh
PORT=19101
FAKECLOUD_QUIET=1 $REPO/bin/fakecloud --gcp 127.0.0.1:$PORT >$T/fake.log 2>&1 &
FPID=$!                                    # kill by PID, never by name
export AGENTCTL_GCP_ACCESS_TOKEN=fake-operator-token
U=http://127.0.0.1:$PORT
bin=$REPO/bin/agentctl
$bin config set modules.gcp.project demo-proj
$bin config set modules.gcp.access_token_env AGENTCTL_GCP_ACCESS_TOKEN
for k in iam_endpoint crm_endpoint iamcredentials_endpoint; do $bin config set modules.gcp.$k $U; done
$bin role create bq-read -m gcp --set 'roles=[roles/bigquery.dataViewer]'
$bin --yes bind bot bq-read
$bin role list --json
$bin perms bot
kill $FPID
```

Without `access_token_env` and `project`, `role create` and `bind` fail with "no credentials" or "no project".

## Drive and test the TUI headlessly

Use your own tmux server so you never touch anyone else's sessions.

```sh
export AGENTCTL_NO_ANIMATION=1          # stable frames
tmux -L test-me new -d -s t -x 120 -y 36 \
  "cd $T/ws && AGENTCTL_NO_ANIMATION=1 AGENTCTL_IDENTITY_FILE=$T/id.txt AGENTCTL_CACHE_DIR=$T/cache $PWD/bin/agentctl tui"
sleep 1
tmux -L test-me capture-pane -p -t t     # read the screen
tmux -L test-me send-keys -t t Down Enter   # drive it ("q" or C-c to quit)
tmux -L test-me send-keys -t t Escape R     # back to agents, then the roles screen
tmux -L test-me kill-server              # clean up YOUR server
```

**Never run `tmux kill-server` without `-L <your-own-name>`, and never `pkill tmux`.** The default tmux server and other `-L` servers on a shared machine belong to other people and sessions. Kill processes by PID, not by name.

With no workspace in the folder, the TUI starts its first-run wizard (welcome, then a checklist); `AGENTCTL_IDENTITY_FILE` decides which identity it creates, so always set it to a temp file. The TUI also runs `serve` inside itself (`serve: built-in` in the header); `agentctl config set tui.serve off` disables that. New screens register themselves, see the recipe in [docs/for-agents.md](docs/for-agents.md).

Keys on the agents screen: `Up`/`Down` (or `j`/`k`) move, `Enter` opens agent detail, `R` opens the roles screen, `n` new agent, `a` audit, `?` all keys. `Esc` goes back one screen, `q` quits from the agents screen, `Ctrl+C` quits anywhere. Full list: [docs/tui.md](docs/tui.md).

For logic tests without a terminal, drive `tui.Model` with key messages (see `internal/tui/tui_test.go`: `key()`, `drain()`). The e2e script also renders the TUI in a pty.

## Add a module

Start as a plugin unless you have a reason not to: an executable named `agentctl-module-NAME` on `PATH` that speaks JSON lines. Scaffold with:

```sh
make new-module NAME=x PLUGIN=1     # a plugin
make new-module NAME=x              # a built-in module
```

(That runs `go run ./tools/newmodule -name x [-plugin]`.) A built-in scaffold also writes a strict fake stub, `internal/fakes/x.go`; serving it from `cmd/fakecloud` is a manual step, only if e2e needs it. Finish with `make codemap` (until you do, `make codemap-check` reports docs/codemap.md stale, as expected). Then follow [docs/writing-a-module.md](docs/writing-a-module.md) and [CONTRIBUTING.md](CONTRIBUTING.md). A built-in needs `internal/modules/NAME`, a blank import in `internal/modules/all/NAME.go`, a strict fake in `internal/fakes`, tests, and `docs/modules/NAME.md`. Rules: `Bind` with `dryRun` changes nothing; `Bind` is idempotent; `Unbind` tolerates things already gone; credentials are short-lived.

## One plan per PR

Every PR adds or updates `docs/plans/NNNN-short-slug.md` (NNNN is the PR number, zero-padded to 4 digits), starting from [docs/plans/TEMPLATE.md](docs/plans/TEMPLATE.md). Write it before or with the code, keep the checklist current, finish it in the same PR. CI fails a PR that changes non-test Go code without adding or modifying its own `docs/plans/NNNN-*.md`.

To get NNNN: open the PR as a draft first (`gh pr create --draft`) and name the plan after its number, or guess the next free number (`gh pr list --state all --limit 1 --json number`, add 1) and rename the file if the real number differs. Add a row to the index in `docs/plans/README.md`.

## Conventions

- **Errors**: lower-case, no trailing period, wrap with `%w` (`fmt.Errorf("load state: %w", err)`). Say what to do (`run agentctl init`, `upgrade agentctl`). CLI exits via `*ExitError`.
- **No big SDKs.** Talk to provider REST APIs with `net/http`. Dependencies bloat the binary and slow builds; justify any new one in the plan.
- **Fakes must be strict.** Fakes in `internal/fakes` reject what the real API rejects (etags, 409s, expired JWTs, unknown members). A lenient fake hides bugs.
- **Tests never hit real clouds or LLM APIs.** Use fakes, httptest servers for LLM providers, and `agentrun.Register` for fake drivers. Tests that need Docker or Python skip themselves.
- **Cross-platform** (CI runs Linux and Windows on pull requests and adds macOS on main, so a macOS-only break shows up after merge: keep the rules below): OS-specific code goes in `_unix.go` / `_windows.go` (or `_linux.go` / `_other.go`) files with build tags, as in `internal/workspace/lock_unix.go`. Unix socket paths are limited to about 104 bytes on macOS, so tests that bind sockets use `os.MkdirTemp("", "ac")`, never `t.TempDir()` (which is long). Use `filepath`, not `path`, for files.
- **State format**: `model.StateVersion` rises only when a new field would be silently dropped by an older build; `FormatVersion()` writes the lowest version that is safe. Older builds refuse newer state. See the recipe in [docs/for-agents.md](docs/for-agents.md).
- **Security**: secrets live only in `state.age`; never in logs, `agent.log`, error text, or command-line arguments (argv shows in `ps`). Pass secrets by env var or file. Child processes get a filtered environment (`agentrun` strips the control token). Never commit `.agentctl/`, identities, or kubeconfigs.
- **Docs**: plain language, short sentences, real commands. `docs/reference` is generated; do not edit by hand.
- gofmt everything; no `panic` on user input.

## Releases

Maintainers tag `vX.Y.Z` on main. `.github/workflows/release.yml` runs goreleaser (`.goreleaser.yaml`): static binaries for linux, darwin and windows on amd64 and arm64, plus `checksums.txt`, on a GitHub release. The version is injected with `-X .../internal/cli.Version`. `install.sh` downloads the release binary for the user's OS, verifies the checksum, and falls back to `go install`. Do not tag or publish unless asked.

## When stuck

- A failing e2e: `AGENTCTL_E2E_KEEP=1 make e2e` keeps the temp folder; logs are under `logs/`.
- "How is X done?": grep for a sibling feature and copy its tests; see the recipes in [docs/for-agents.md](docs/for-agents.md).
- Why is it like this: `docs/plans/`, then `git log -S`.
- Product docs: [docs/concepts.md](docs/concepts.md), [docs/cli.md](docs/cli.md), [docs/tui.md](docs/tui.md), [docs/managed-agents.md](docs/managed-agents.md), [docs/chat.md](docs/chat.md), [docs/remote-agents.md](docs/remote-agents.md), [docs/team-and-security.md](docs/team-and-security.md).
- Run `bin/agentctl doctor` in a workspace to check module config.
- Still stuck: stop and ask a human; do not guess at credentials or touch real clouds.
