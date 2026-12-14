# Contributing

Thanks for helping. Bug reports, modules, docs fixes and pull requests are all welcome.

Working with an AI coding agent? Point it at [AGENTS.md](AGENTS.md). Humans will find it a good short tour too, with [docs/for-agents.md](docs/for-agents.md) for step-by-step recipes.

## Setup

You need Go 1.27 or newer. Docker and Python 3 are optional: some tests use them and skip themselves when they are missing.

```sh
git clone https://github.com/Enforc3rr/agentctl
cd agentctl
make setup      # check Go, download modules, build, smoke test (scripts/dev-setup.sh)
make build      # bin/agentctl, bin/fakecloud
make test       # unit tests with the race detector
make lint       # gofmt and go vet
make e2e        # the real binary against fakecloud (and moto, if Docker is available)
```

## Layout

| Path | What it is |
|---|---|
| `cmd/agentctl` | the binary |
| `cmd/fakecloud` | fake GCP, GitHub and Kubernetes APIs for tests and demos |
| `internal/model` | agents, roles, bindings, orphans, audit entries |
| `internal/workspace` | finding, decrypting, locking and saving a workspace |
| `internal/app` | the operations shared by the CLI and the TUI |
| `internal/cli` | cobra commands |
| `internal/tui` | the Bubble Tea UI |
| `internal/module` | the module interface and the plugin protocol |
| `internal/modules/<name>` | built-in modules |
| `internal/agentrun` | drivers and supervisor for managed agents (Claude Code, Codex, BYOK) |
| `internal/control` | the local control socket: heartbeats and operator/agent chat |
| `internal/runtime` | local, docker and none runtimes |
| `internal/fakes` | the fake APIs behind `fakecloud` |
| `tools/` | developer tools: `codemap` (generates `docs/codemap.md`), `newmodule` (module scaffold) |
| `scripts/` | `dev-setup.sh` (`make setup`) and `demo.sh` (`make demo`) |
| `examples/modules` | example plugins |
| `docs/` | documentation; `docs/reference` is generated |
| `test/e2e.sh` | end-to-end script |

## Adding a module

Scaffold with `make new-module NAME=x [PLUGIN=1]`. Most new providers should start as a plugin: see [docs/writing-a-module.md](docs/writing-a-module.md). A plugin can live in its own repository and be installed by putting the executable on `PATH`.

To propose a built-in module:

1. Add `internal/modules/<name>` implementing `module.Module`, registered in `init()` with `module.Register`.
2. Add `internal/modules/all/<name>.go` with a blank import.
3. Talk to the provider's REST API with the standard library where you can. Large SDKs make the binary bigger and slower to build.
4. Add a fake under `internal/fakes` and tests that run bind, sync, unbind, adopt and credentials against it. Make the fake strict: reject what the real API rejects.
5. Write `docs/modules/<name>.md` with what it creates, the config and spec keys, the credentials it hands out, and the permissions agentctl itself needs.

Modules must keep these promises:

- `Bind` with `dryRun` changes nothing and reports what a real run would do.
- `Bind` is idempotent and works from the binding state it returned earlier, including state adopted from another agent.
- `Unbind` tolerates resources that are already gone.
- Credentials are short-lived wherever the provider allows it.

## Pull requests

- Every PR adds or updates a plan in [docs/plans/](docs/plans/README.md), named `NNNN-short-slug.md` (start from `TEMPLATE.md`). CI fails a PR that changes Go code without one.
- Keep changes focused, and include tests.
- Run `make lint test` before pushing. Run `make e2e` if you touched the CLI, a module or a runtime.
- If you change commands or flags, regenerate the reference: `go run ./docs/gen docs/reference`.
- Write docs in plain language: short sentences, real commands and real output.

## Reporting security issues

Please use GitHub's private security advisories instead of public issues. See [docs/team-and-security.md](docs/team-and-security.md).
