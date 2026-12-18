# GitHub module

Agents get GitHub tokens in one of two ways:

- **App auth (default).** You register one GitHub App for your organization. For each run, agentctl mints an installation token limited to the role's repositories and permissions. Tokens expire after an hour and nothing is created in GitHub when you bind.
- **PAT auth.** The role points at a fine-grained personal access token stored as an agentctl secret. Use this for personal accounts or when you can't install an App.

## Setting up the GitHub App

1. In your organization's settings, open **Developer settings → GitHub Apps → New GitHub App**.
2. Give it a name such as `acme-agents`, untick **Webhook → Active**, and set the permissions to the highest level any agent will need (for example Contents: read and write, Pull requests: read and write). An installation token can only narrow these.
3. Create the App, note its **App ID**, and generate a **private key** (a `.pem` file).
4. Install the App on the organization and choose which repositories it can see.
5. Tell agentctl about it:

```sh
agentctl config set modules.github.app_id 123456
agentctl config set modules.github.app_key_secret github-app-key
agentctl secret set github-app-key < acme-agents.2026-12-11.private-key.pem
```

Then delete the downloaded `.pem`, since the key now lives in the encrypted state. The installation id is looked up from the role's `owner` (organization first, then user). Set `installation_id` to skip the lookup.

## Configuration

| Key | Description |
|---|---|
| `api_url` | API base URL (default `https://api.github.com`; GitHub Enterprise Server: `https://HOST/api/v3`) |
| `app_id` | GitHub App id, for App auth |
| `installation_id` | App installation id; if empty it is looked up from the role's owner |
| `api_url` | API base URL; must be https unless the host is loopback |
| `app_key_secret` | name of the agentctl secret holding the App's PEM private key |

## Connections

List the organisations or users you manage in `modules.github.orgs`:

```yaml
modules:
  github:
    orgs:
      - {name: acme, owner: acme, auth: app}                        # installation looked up from the owner
      - {name: acme-eu, owner: acme-eu, auth: app, installation_id: "45678901"}
      - {name: me, owner: octocat, auth: pat, pat_secret: gh-pat-octocat}
```

Without `orgs`, `app_id` is one connection named `default`, and existing configs and roles keep working as they are.

A role picks its connection with the spec field `org`, not `owner`: a role's `owner` is the GitHub owner of its repositories, and a connection name need not match it. The connection supplies the role's `owner`, `auth`, `installation_id` or `pat_secret` when the role leaves them out (the role's own values win, but an `owner` that differs from an explicitly chosen connection is refused). When a role names no connection, agentctl uses this machine's default connection, else the only one; with several and no default, binding is refused.

Connecting never calls GitHub while listing: it offers the `installation_id` already configured, plus a form for an owner entered by hand. Connect then checks with GitHub: for an App, that the installation belongs to the owner (`GET /app/installations/ID` with the App's JWT, after a lookup from the owner when no id is given); for a PAT, that the token works and either is the owner's own login or has an active membership of the organisation (`GET /user/memberships/orgs/OWNER`, state `active`; public visibility is not proof). A role that names an `org` may not carry its own `installation_id` or `pat_secret` that differ from the connection's. With several orgs and none chosen (no `org`, no default), binding fails instead of falling back. Nothing in GitHub runs a program, so no consent is needed.

## Role spec

| Key | Type | Description |
|---|---|---|
| `auth` | string | `app` (default) or `pat` |
| `owner` | string | organization or user that installed the App (App auth) |
| `repositories` | []string | bare repository names; empty means every repository the installation can see |
| `permissions` | map | App permissions and levels, e.g. `{contents: read, pull_requests: write}`. Required for App auth |
| `installation_id` | string | override the configured installation id |
| `pat_secret` | string | name of the agentctl secret holding the token (PAT auth, required). It may not name the secret behind any `*_secret` key of the module config (`app_key_secret`, `token_secret`), because a PAT role hands its secret to the agent |

Unknown permission names and invalid levels are rejected when the role is created. `agentctl catalog github` lists the valid ones.

```sh
agentctl role create repo-ci -m github --set owner=acme \
  --set 'repositories=[api, web]' \
  --set 'permissions={contents: read, pull_requests: write}'

echo -n "$PAT" | agentctl secret set gh-pat-bot
agentctl role create bot-pat -m github --set auth=pat --set pat_secret=gh-pat-bot
```

A PAT role grants exactly what the token itself can do, so it takes no `permissions` or `installation_id`: `role create` and `role update` refuse them, and `role add` refuses to add permissions. Narrow the token on GitHub instead. PAT roles saved before this check still bind, and description-only updates work; to change anything else in one, first remove the ignored keys: `agentctl role update ROLE --unset permissions --unset installation_id`.

## What binding does

App auth checks that the installation is reachable and records it. PAT auth checks the token with `GET /user`. Neither creates anything in GitHub:

```
Plan: bind reviewer to repo-ci
  = noop    GitHub App installation 1 (acme)  (tokens are minted per run, limited to api, web with contents=read,pull_requests=write)
```

If the role's `owner` or `installation_id` later changes, the next bind (and its dry run) detects it, shows an `update` and records the new installation instead of keeping the old one.

Because nothing is created, unbinding or deleting the agent leaves no orphan. A minted App token stays valid until it expires (at most one hour).

## Credentials

| Variable | Value |
|---|---|
| `GITHUB_TOKEN`, `GH_TOKEN` | the token (read by `gh`, Actions tooling and most libraries) |
| `GITHUB_TOKEN_<ROLE>` | the same token under a per-role name, e.g. `GITHUB_TOKEN_REPO_CI` |

Files `github-token` and `github-token-<role>` hold the same values.

If an agent has two GitHub roles, `GITHUB_TOKEN` comes from one of them and agentctl warns:

```
warning: GITHUB_TOKEN is set by roles repo-ci and bot-pat; bot-pat wins (use the per-role files in the credentials folder for the other)
```

Use the per-role variables or files to pick the right token.

## Effective permissions

```
$ agentctl perms reviewer -m github
[GITHUB]
  role bot-pat
    - personal access token gh-pat-bot acting as bot (scopes: repo, read:org)
  role repo-ci
    - repo: acme/api
    - repo: acme/web
    - permission: contents=read
    - permission: pull_requests=write
```

## Catalogue

`agentctl catalog github <query>` lists every App permission (repository, organization and account permissions) with each level it allows, e.g. `pull_requests:read`, `pull_requests:write`. The list is built into agentctl. If GitHub adds a permission before agentctl knows about it, role creation will reject it; please open an issue.

## Trying it locally

`fakecloud --github 127.0.0.1:9102 --github-key-out /tmp/app.pem` runs a fake API with App id 12345 installed on owner `acme` (repos `api`, `web`, `infra`) and a PAT `ghp_fakebot`. It checks the App JWT signature, so a wrong key fails the same way it would on GitHub.
