# Runtimes and credentials

Each agent has a runtime that says where it runs. Set it with `agent create --runtime`. The workspace default is `runtime.default` in `agentctl.yaml` (`local` after `init`).

```sh
agentctl config set runtime.default docker
agentctl config set runtime.docker_image node:22
```

## local

The agent runs as a detached process on the machine where you run `agent start`.

```sh
agentctl agent create indexer --runtime local --cmd python3,indexer.py --workdir /srv/indexer
agentctl agent create summarizer -- python3 -c "print('a, b')"
```

- `--cmd` takes a comma-separated list. To pass arguments that contain commas or quotes, put the command after `--` instead.
- The process starts in `--workdir`, or in the folder you ran `agent start` from.
- Output goes to `.agentctl/agents/<id>/agent.log`; read it with `agentctl agent logs <name>`.
- The process gets a filtered copy of your environment, then the agent's `--env` values, then its credentials. Only an allowlist passes through: `PATH`, `HOME`, `USER`, `LOGNAME`, `SHELL`, `LANG`, `LC_*`, `TERM`, `TZ`, `TMPDIR`, `SSL_CERT_FILE`, `SSL_CERT_DIR` and `HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY` (and lowercase forms). Your own `AGENTCTL_IDENTITY` (the age private key), `AWS_*`, `GOOGLE_*`, `GITHUB_TOKEN`, `KUBECONFIG` and the like are never passed on, so an agent only holds what its roles grant. `agentctl run` uses the same filter. If an agent needs another variable, set it with `--env`.
- `agent stop` sends SIGTERM to the process group, waits up to 5 seconds, then sends SIGKILL.
- The process belongs to this machine. Another teammate running `agentctl agents` sees the status recorded in the shared state, not a live one.

The local runtime gives no isolation beyond the separate credentials: the agent runs as your OS user and can read your files. Use Docker when that matters.

## docker

One container per agent, through the `docker` CLI (set `AGENTCTL_DOCKER` to use `podman` or another compatible binary).

```sh
agentctl agent create reviewer --runtime docker --image node:22 \
  -- npx -y @anthropic-ai/claude-code -p "review open PRs"
```

`agent start` runs:

```
docker run -d --name agentctl-<name>-<id> \
  --label agentctl.agent=<id> --label agentctl.name=<name> \
  --restart unless-stopped \
  -v <workspace>/.agentctl/agents/<id>/credentials:/run/agentctl:ro \
  --env-file <temporary file, deleted after start> \
  <image> <command...>
```

- Credentials are mounted read-only at `/run/agentctl`. Env values that point at credential files use that path.
- Environment values go through an env file, so tokens don't appear on the `docker run` command line or in `ps`. The file is deleted once Docker has read it. Values containing a newline are rejected for docker agents (the env-file format cannot carry them); use a file-based credential instead. Anyone who can run `docker inspect` on the container can still read its environment, as with any container.
- `agent stop` and `agent delete` remove the container.
- With `control.listen` set, a docker agent can clock in and chat through the TLS listener ([remote agents](remote-agents.md)); `agent start` adds `--add-host host.docker.internal:host-gateway` on Linux.
- Managed agents (`launch --runtime docker`) run `agentctl agent-run` in the container with a different set of mounts, a non-root uid on Linux, extra hardening and the provider key as a read-once file: see [managed agents in Docker](managed-agents.md#running-in-docker). `agent stop` for every docker agent is `docker stop -t 10` and then `docker rm -f` (the removal is tried even if the stop fails, and both errors are reported).
- Containers use Docker's default bridge network. If a module endpoint points at `127.0.0.1` (an emulator on the host), the container can't reach it.

## none

For agents that run somewhere agentctl doesn't control: a CI job, a server, a teammate's laptop. `agent start` refuses; the agent gets credentials with:

```sh
eval "$(agentctl creds ci-bot)"          # shell exports
agentctl creds ci-bot --format dotenv     # KEY=VALUE lines
agentctl creds ci-bot --format json       # env, file names, folder, expiry
agentctl run ci-bot -- ./deploy.sh        # one command with the credentials
```

## remote

For agents on another machine that you want to see clock in and chat: `agentctl agent create NAME --runtime remote` (needs `control.listen`), then `agentctl agent enroll NAME` and `agentctl join ...` on the other machine. Like `none`, `agent start` and `agent stop` do not apply. The agent's status comes from its heartbeats: `working`, `idle` or `silent`. Full walkthrough and threat model: [remote agents](remote-agents.md#enrolling-a-remote-agent).

## The credentials folder

Every time credentials are issued, agentctl writes them to `.agentctl/agents/<agent-id>/credentials/` (mode 0700, files 0600):

| File | Written by |
|---|---|
| `credentials.env` | always: every variable, as KEY=VALUE |
| `aws-credentials` | aws: one profile per AWS role |
| `gcp-access-token` | gcp |
| `github-token`, `github-token-<role>` | github |
| `kubeconfig` | kubernetes |
| anything else | plugins |

Every agent also gets:

| Variable | Value |
|---|---|
| `AGENTCTL_AGENT_ID` | the agent's id |
| `AGENTCTL_AGENT_NAME` | the agent's name |
| `AGENTCTL_CREDENTIALS_DIR` | the folder, as the agent sees it |

`agent stop` deletes the folder. `agent delete` deletes the agent's whole local folder.

## Refreshing credentials

Credentials are short-lived: one hour by default for AWS, GCP and GitHub App tokens, and `token_seconds` for Kubernetes. A long-running agent needs new ones before they expire.

### Automatic renewal (managed agents)

`agentctl agent start` of a **managed** local or Docker agent also starts a small background process on the host, `agentctl agent-creds` (hidden command, one per agent, visible in `ps`), **whether or not the agent has roles yet**. It renews the agent's credential files after two thirds of their life (never more often than every 30 seconds), so a scheduled agent keeps its cloud access for weeks with the TUI closed and without `agentctl serve`. Custom agents and remote agents keep the manual `refresh` below.

- **It runs on the host, as you, never in the container.** A **Docker** agent gets no new access: no login of yours is in its environment or folder, and the container mounts only its own folders. A **local** agent runs as your own OS user and is not isolated from this process: it could read the process's environment (your login variables) and its files in `.agentctl/renewal/`, exactly as it can already read anything else you can. The process only re-issues the same credentials the start wrote (it reads the encrypted state, it never rewrites it) and never rotates the control token. Its arguments are the agent id and a run number, no secrets.
- **Each role has its own schedule.** A role that fails backs off by itself (30 seconds, doubling to 5 minutes) and never delays or stops the others. The files of a failed role stay as they are until they expire; nothing marks them fresh. `credentials-expiry` (what a scheduled run waits on) is the earliest expiry of the roles that are **not** failing, so a permanently broken role does not add a 30 second wait to every run. Each attempt has a 2 minute limit; a call that hangs counts as a failure and shows as one. (`agentctl refresh` is still all or nothing: if one role fails it writes nothing.)
- **Your own login must stay valid.** Renewal uses the same login as `refresh` (an AWS SSO session, `gcloud auth`, a GitHub App key). The process gets your environment when `agent start` runs: a login that exists **only in environment variables** is read once, at the start, and cannot be renewed after it expires (use a profile, a key file or a token command instead, or restart the agent after setting a new value).
- **When renewal fails** it says so in `agentctl agent show NAME` (a `Renewal` line naming the failed roles, the fix and the detail), in `agentctl agent list` (`running (needs sign-in)`, `renewal failing`, `renewal stopped`), in `agent list --json` and `agent show --json` (`renewal`: `state`, `message`, `failed_roles`, `error`, `fix`, `since`, `last_ok`, `next`), and for a local agent in `agent.log`. **The agent can read `agent.log`, so it gets only a category and the fix** ("gcp role vm-read: sign-in expired; the operator must sign in again"). The cloud's own message goes, redacted and size-capped, to the host-only log `.agentctl/renewal/AGENT_ID.log` and to `agent show` (not into any folder a Docker agent mounts). The audit log gets one `agent.renewal.failing` entry (roles and category) when it starts failing and one `agent.renewal.recovered` when every role works again, none for working renewals. Sign in again and it recovers by itself.
- **Bindings.** A role bound, unbound or expired while the agent runs is picked up within about 30 seconds (files of removed roles are deleted, as `refresh` does); a binding that ends gets a renewal just after its end time. With no roles the process just waits and looks at the bindings.
- **It ends with the agent**: on `agent stop`, `agent delete`, when the agent exits, or when it is started again (the old process notices within seconds; the new one waits for it). A stop removes the credentials folder and the run marker in one step under the control lock, so a renewal that was in flight cannot write a file after the stop. It is never killed by name; it ends by itself. It also ends when it cannot read the workspace state for 10 minutes, or when five of its attempts are stuck; `agent show` then says `renewal stopped` and why.
- **If the process dies** (a crash, an out-of-memory kill, you logged out of a session that was not under systemd), `agent show` and the list say **`renewal stopped`**, which counts as a failure, never as `ok`. It is started again, at most every 20 seconds, by `agentctl serve` (and the TUI's built-in serve), by opening the TUI, by `agentctl bind` and by `agentctl refresh`, and any of them also starts renewal for an agent that an older agentctl started. **If it crashes while none of those runs, nothing restarts it**: the agent keeps its access until the credentials expire (about an hour), and then loses it until you run one of the commands above or stop and start the agent. Run `agentctl serve` under systemd or launchd if the agent must keep running unattended for weeks.
- **A computer that sleeps**: wall time is looked at every 2 seconds, so a renewal that fell due while asleep runs on waking; a clock set back never lengthens a wait; a scheduled run that finds its healthy credentials expired waits up to 30 seconds for that renewal.
- **Reboots** end every agent and its renewal; start the agent again.
- **Windows and macOS**: the process is started detached (a new session, or no console on Windows). Windows is only covered by the unit tests and CI, not by a live run.

`refresh` still works, for custom agents, agents started by an older version, and as a way to renew at once. Run `agentctl refresh --every 15m` under systemd, launchd or a terminal multiplexer on the machine that runs the agents. Restarting an agent (`agent stop` then `agent start`) also gives it fresh credentials.

When credentials are rewritten, files in the credentials folder that no bound role produces any more (for example a token file after `unbind`) are removed. If two roles write the same file name, the later role wins and a warning is shown; `aws-credentials` is merged instead.

When stopping a local agent, agentctl signals the process group only if the recorded process start time still matches (so a recycled pid is never touched), never signals pid 1 or below, and kills leftover group members after the leader exits.
