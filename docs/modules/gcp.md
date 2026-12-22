# GCP module

Each binding creates a service account for one agent and grants it the role's IAM roles on a project. Agents get short-lived access tokens for that service account through the IAM Credentials API, so nobody downloads a service account key.

## What a binding creates

For agent `indexer` and role `bq-writer` in project `proj-1`:

- Service account `ag-indexer--bq-writer@proj-1.iam.gserviceaccount.com`. Agent and role names are joined with `--` (names may not contain it, so no two pairs collide). Account ids must be 6 to 30 characters, so long names are cut and given a hash suffix. The account description carries `agentctl agent-id=<id>`; an existing account without that marker for this agent (and not recorded in the binding state, as with an adopted orphan) is refused, in dry runs too.
- A member `serviceAccount:<email>` in the project IAM policy, for each role in the spec. The policy is read and written with its etag, so concurrent edits by others are not lost. On a later sync, roles that left the spec are removed from the member.

```
Plan: bind indexer to bq-writer
  + create  service account ag-indexer--bq-writer@proj-1.iam.gserviceaccount.com  (project proj-1)
  + attach  roles/bigquery.dataEditor  (project proj-1)
```

The binding state holds `project` and `sa_email`.

Unbinding with `--delete-resources` removes the member from every binding in the project policy and deletes the service account. Adopting an orphan reuses the same service account, so grants made to it elsewhere (a bucket ACL, a dataset) still apply.

## Configuration

| Key | Description |
|---|---|
| `project` | default project id for roles that don't set one |
| `access_token_env` | name of an env var holding an access token to use instead of Application Default Credentials (useful in CI and tests). The name must start with `AGENTCTL_` or be `GOOGLE_OAUTH_ACCESS_TOKEN` or `CLOUDSDK_AUTH_ACCESS_TOKEN` |
| `iam_endpoint` | IAM API base URL (default `https://iam.googleapis.com`) |
| `crm_endpoint` | Cloud Resource Manager base URL (default `https://cloudresourcemanager.googleapis.com`) |
| `iamcredentials_endpoint` | IAM Credentials base URL (default `https://iamcredentials.googleapis.com`) |

Without `access_token_env`, agentctl uses Application Default Credentials (`gcloud auth application-default login`, `GOOGLE_APPLICATION_CREDENTIALS`, or the metadata server) with the `cloud-platform` scope.

```sh
agentctl config set modules.gcp.project my-project
```

## Connections

List projects in `modules.gcp.projects`; each entry is one of:

```yaml
modules:
  gcp:
    projects:
      - {name: prod, project: acme-prod, configuration: prod}   # a gcloud configuration
      - {name: ci, project: acme-ci, access_token_env: AGENTCTL_GCP_CI_TOKEN}
```

Without a `projects` list, `project` and `access_token_env` (or Application Default Credentials) are one connection named `default`, and existing configs keep working.

A role picks its connection with the spec field `connection`. The spec's own `project` still overrides the project of the connection. When neither is named, agentctl uses this machine's default connection, else the only one.

Connecting lists the gcloud configurations on this machine (it reads `$CLOUDSDK_CONFIG` or `~/.config/gcloud/configurations/config_*`, the `[core]` project and account; it runs nothing). Every one is marked as needing consent: **getting a token runs `gcloud auth print-access-token --configuration NAME`**. After you agree, connecting runs it, then calls `projects.testIamPermissions` on the project and refuses the connection unless the token has `iam.serviceAccounts.create` and `resourcemanager.projects.setIamPolicy`. Connecting resolves `gcloud` to an absolute path (a relative PATH entry or a gcloud inside the workspace is refused) and runs it by that path, directly, with a 30 s timeout and a filtered environment. gcloud's stderr is never shown (errors give a fixed message and the exit code). Configuration names must be letters, digits, `-` and `_` and may not start with `-`. The gcloud token is sent only to `https://*.googleapis.com` (or loopback, for tests): an `iam_endpoint`, `crm_endpoint` or `iamcredentials_endpoint` anywhere else is refused for a configuration connection.

**Per-machine pinning.** At connect time agentctl records, on this machine only (`connection-fingerprints.json` in the module cache folder, mode 0600), a fingerprint of the configuration name, project, absolute gcloud path, `access_token_env` name and the effective IAM, Resource Manager and IAM Credentials endpoints. Every use recomputes it and refuses on a difference ("connection X changed since you connected it on this machine (project); run agentctl module connect gcp again"), so a committed change can't redirect a token. A connection a teammate added has no record on your machine and must be connected locally first; the list shows "not connected on this machine: c to connect". Disconnect deletes the record. At run time a configuration connection gets its token the same way, by running gcloud. `access_token_env` connections and Application Default Credentials work as before. A project without a gcloud configuration can be added by hand with a name, project and `access_token_env`.

## Role spec

| Key | Type | Description |
|---|---|---|
| `project` | string | project to grant roles in (default: the config project) |
| `roles` | []string | IAM roles to grant, predefined (`roles/...`) or custom (`projects/<p>/roles/<r>`). Required |
| `token_lifetime_seconds` | int | access token lifetime, default 3600. Values above 3600 need the `iam.allowServiceAccountCredentialLifetimeExtension` org policy |

```sh
agentctl role create bq-writer -m gcp --set 'roles=[roles/bigquery.dataEditor, roles/bigquery.jobUser]'
agentctl role create gcs-reader -m gcp --set project=data-lake --set 'roles=[roles/storage.objectViewer]'
```

## Catalogue

`agentctl catalog gcp <query>` lists every predefined IAM role (`roles.list`), plus the custom roles of the configured project. The list is cached for 7 days.

```
$ agentctl catalog gcp bigquery --limit 3
PERMISSION                 KIND  DESCRIPTION
roles/bigquery.dataEditor  role  BigQuery Data Editor
roles/bigquery.dataViewer  role  BigQuery Data Viewer
roles/bigquery.jobUser     role  BigQuery Job User
```

## Credentials

agentctl calls `generateAccessToken` on the agent's service account and gives the agent:

| Variable | Value |
|---|---|
| `CLOUDSDK_AUTH_ACCESS_TOKEN` | the token (read by `gcloud`) |
| `GOOGLE_OAUTH_ACCESS_TOKEN` | the token (read by Terraform and some client libraries) |
| `GOOGLE_CLOUD_PROJECT`, `CLOUDSDK_CORE_PROJECT` | the role's project |

The token is also written to `gcp-gcloud-token-<role>` (no trailing newline, for gcloud's access token file; see [Command sets](#command-sets)) and to `gcp-access-token` (the default) and `gcp-access-token-<role>` in the credentials folder, so an agent with several GCP roles can pick one. Endpoint keys (`iam_endpoint`, `crm_endpoint`, `iamcredentials_endpoint`) must be https, except for localhost/loopback.

## Command sets

A managed agent at `read` or `edit` access has no shell. The GCP module offers three command sets that agentctl runs for it as `gcloud`, with no shell, signed in as the agent's own service account (see [Module command sets](../managed-agents.md#module-command-sets)). List them with `agentctl module commands gcp`.

| Set | Commands | Notes |
|---|---|---|
| `gcp:read-vms` (default) | `gcloud compute instances list`, `describe NAME`; `gcloud compute operations list` | |
| `gcp:read-serial-logs` | `gcloud compute instances get-serial-port-output NAME` | warning: can show secrets |
| `gcp:start-stop-vms` | `gcloud compute instances start`, `stop`, `reset` NAME... (up to 5) | warning: changes things |

Allowed flags, by exact name only: `--zone`, `--zones`, `--filter`, `--format`, `--limit`, `--sort-by`, `--project` (only the role's own project), plus `--port` and `--start` for serial output and `--async` for start and stop. Everything else is refused, including `--impersonate-service-account`, `--account`, `--configuration`, `--access-token-file`, `--flags-file`, `--log-http` and every abbreviation. `--format` is a plain name (`json`, `yaml`, `text`, `csv`, `value`, `table`, `flattened`) with an optional list of keys (`value(name,zone.basename())`, `table(name,status:label=STATE)`): no quotes, slashes or `@`, so it names no file. `--filter` allows letters, digits and the usual operators, and no backslash, backtick, semicolon, pipe, ampersand, `@` or braces.

The environment is `CLOUDSDK_AUTH_ACCESS_TOKEN_FILE` (this role's token file, renewed automatically for a managed agent, or by `agentctl refresh`), `CLOUDSDK_CORE_CHECK_GCE_METADATA=false` (on a Google VM gcloud must never ask the metadata server, which would be the VM's own identity), a private empty `CLOUDSDK_CONFIG` for each call, `CLOUDSDK_CORE_PROJECT` (the role's project), and prompts, usage reporting and update checks off. **Unverified against a real gcloud**: that gcloud reads the token file without a trailing newline (the file is written without one), and that these flags exist on the installed version; the tests use a fake `gcloud`.

A set does not grant permissions. Give the role `roles/compute.viewer` to read VMs, and `roles/compute.instanceAdmin.v1` to start and stop them. A permission error from gcloud is followed by a reminder of this. Without credentials for the agent's own role, the command is refused: it never uses your gcloud login or application default credentials. gcloud must be on `PATH` (a `.cmd` install is refused on Windows) or in the Docker image.

## Permissions agentctl needs

The identity agentctl runs as needs, on each project it manages:

- `roles/iam.serviceAccountAdmin` to create and delete service accounts;
- `roles/resourcemanager.projectIamAdmin` to read and change the project IAM policy;
- `roles/iam.serviceAccountTokenCreator` to mint tokens for the agents' service accounts. You can grant this on the project or on each agent service account.

The IAM, Cloud Resource Manager and IAM Credentials APIs must be enabled on the project.

## Trying it locally

`fakecloud --gcp 127.0.0.1:9101` imitates the three APIs. Set the three endpoint keys to that URL and `access_token_env` to any variable that holds a value. See [getting-started.md](../getting-started.md).
