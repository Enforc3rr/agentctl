# Teams and security

## How the state is protected

A workspace has two shared files:

- `agentctl.yaml`: module settings and the team's public keys. Plain text, safe to commit. Don't put tokens in it (use `agentctl secret set` and refer to the secret by name).
- `state.age`: agents, roles, bindings, orphans, secrets and the audit log, as YAML encrypted with [age](https://age-encryption.org) (X25519) to every public key in `agentctl.yaml`. It is ASCII-armored, so git handles it as text.

Each person has their own private key at `~/.config/agentctl/identity.txt` (the OS config folder; `AGENTCTL_IDENTITY_FILE` overrides the path, and `AGENTCTL_IDENTITY` can hold the key itself, for CI). `agentctl init` and `agentctl keygen` create it with mode 0600. The key never leaves your machine and is never written to the workspace.

Every change re-encrypts the whole state to the current recipient list. A file lock in `.agentctl/state.lock` stops two agentctl processes on one machine from writing at once.

## Working as a team

The workspace is meant to live in a git repository.

Alice sets it up:

```sh
mkdir fleet && cd fleet && git init
agentctl init --member alice
git add agentctl.yaml state.age .gitignore && git commit -m "agentctl workspace"
git push
```

Bob creates his key and sends Alice the public half:

```sh
agentctl keygen
age1qy...bob
```

Alice adds him:

```sh
agentctl team add bob age1qy...bob
git commit -am "Add bob" && git push
```

Bob pulls and can now use the workspace. The audit log records him as `bob`.

```sh
agentctl team list
```

```
NAME   KEY                                                             
alice  age175xwj4wajecmp5hapc8pevxk0eng0lr6y4wea6w3nlma2aw2spws3n4vp2  (you)
bob    age1qy...
```

### Concurrent edits

`state.age` is one encrypted blob, so git can't merge two people's changes to it. Treat it like a lock file:

- `git pull` before you change anything, and commit and push right after.
- Everyone on the team should run the same agentctl release. The state file carries a format version; a build refuses a state written in a newer format ("upgrade agentctl") instead of loading it and dropping fields it doesn't know, such as a binding's expiry (format 2) or an agent's managed spec (format 3, written only while a managed agent exists). Builds from before format 2 don't have that check, so upgrade the whole team together.
- If a pull reports a conflict on `state.age`, keep the remote version (`git checkout --theirs state.age`), then redo your change with agentctl. Your cloud changes already happened; re-running `bind` is safe because binds are idempotent, and it records them again.

### Removing someone

```sh
agentctl team remove bob
```

```
Removed bob. Rotate secrets they could read: gh-pat-bot, github-app-key
```

This re-encrypts the state without Bob's key, so he can't read future versions. He can still decrypt every older `state.age` in the git history, so:

- rotate every secret listed (generate a new GitHub App key, new PATs) and store the new values with `agentctl secret set`;
- remember that he saw agent names, role specs and resource ARNs up to that point. Those are not secrets, but plan accordingly.

Removing someone from the team does not remove their own cloud access. agentctl manages agents' access, not people's.

## What agentctl protects

- **Agents don't share your credentials.** Each agent has its own cloud identity, scoped by its roles. Its actions show up in CloudTrail, GCP audit logs, GitHub audit logs and Kubernetes audit logs under that identity.
- **Agent credentials are short-lived.** AWS STS sessions, GCP access tokens, GitHub App installation tokens and Kubernetes TokenRequest tokens all expire (one hour by default). No long-lived key is created for an agent. The exception is PAT auth for GitHub, where the token lives as long as you made it.
- **Secrets are encrypted at rest** in `state.age`, and `secret list` prints names only.
- **Every change is in the audit log**, with the actor's name, inside the encrypted state.
- **Plans before changes.** `bind` and `unbind` show what will happen in the cloud before anything happens.

## What it does not protect

- **The operator's own access.** agentctl uses your credentials (or the module's admin settings) to create roles and mint tokens. Anyone who can run agentctl in the workspace with a team key can give any agent anything your credentials allow. Use a permission boundary on AWS (see [modules/aws.md](modules/aws.md)) and least-privilege admin roles elsewhere.
- **Credentials on disk.** Issued credentials are written to `.agentctl/agents/<id>/credentials/` with mode 0600, readable by your OS user. Local-runtime agents run as you and can read other agents' credential folders. Use the Docker runtime, or separate machines, if agents must not see each other's credentials.
- **A compromised agent within its token's lifetime.** Deleting or stopping an agent deletes its local credentials, but tokens already handed out stay valid until they expire. With `--delete-resources`, the AWS role or GCP service account is deleted, which stops new tokens being issued for it.
- **The audit log's integrity against a team member.** Anyone with a key can rewrite the state, including the log. The git history is the tamper-evident record; protect the branch.
- **The network listener, if you turn it on.** `control.listen` (kept per machine in `.agentctl/control.json`, so a pulled config cannot enable it) opens a TCP port with TLS 1.3 for Docker and remote agents ([remote agents](remote-agents.md)). It serves agent requests only and the operator stays on the local socket, but anyone who can read an agent's token file can act as that agent, the CA key in `.agentctl/tls/` must stay private, and the port should be firewalled to the addresses that need it. It is off by default.
- **Docker isolation beyond Docker's defaults.** Containers run with Docker's default settings. Add your own hardening (user namespaces, seccomp, read-only root) through the image.

## Rollback and tampering

State is encrypted but not signed: age hides the contents from outsiders, but does not prove who wrote them. Anyone with push access to the repository can edit `agentctl.yaml` (for example add themselves as a recipient) or replace `state.age` with an older or crafted version. agentctl cannot prevent that. It adds two local tripwires:

- The state carries a `revision` counter that rises on every save. Each machine records the highest revision it has seen in `.agentctl/last-revision` and prints a warning if it later loads a lower one (a possible rollback).
- Each machine records a hash of the recipient list in `.agentctl/recipients-hash` and warns when it changes outside its own saves.

These only catch changes a machine can compare against its own history; a fresh clone has no history to compare with. Protect the main branch, require review on changes to `agentctl.yaml` and `state.age`, and read the recipient diff in every pull request. Loaded state is also validated (ids, names, runtime handles, images, commands, env names) before use.

## Reporting a vulnerability

Please report security issues privately through GitHub's security advisories on the repository rather than in a public issue.

## Plugins from the repo

Executables in the workspace `modules/` folder never run until each teammate trusts them on their own machine with `agentctl module trust NAME`. The trust record holds the file's SHA-256 and lives in `.agentctl/`, which is not committed, so a changed plugin is blocked again until someone reviews it.
