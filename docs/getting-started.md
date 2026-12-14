# Getting started

This guide sets up a workspace, creates two agents, gives them GitHub, GCP and Kubernetes roles, starts one, and walks through deleting and replacing an agent. It uses `fakecloud`, a small server bundled with agentctl that imitates the GCP, GitHub and Kubernetes APIs, so you can follow along without real accounts. Every output below is from a real run.

> **Prefer a terminal UI?** Run `agentctl` in an empty folder: a first-run wizard creates the workspace and identity, then **Settings** (`S`) configures modules, provider API keys, the network listener and general options with forms, and **Launch** (`L`) creates and starts a Claude Code, Codex or BYOK agent. See [tui.md](tui.md). The steps below do the same with commands, which is what scripts and CI use.

## 1. Build

```sh
git clone https://github.com/Enforc3rr/agentctl && cd agentctl
make build                  # bin/agentctl, bin/fakecloud
export PATH="$PWD/bin:$PATH"
```

## 2. Start the fake cloud

In a second terminal:

```sh
fakecloud --gcp 127.0.0.1:9101 --github 127.0.0.1:9102 --github-key-out /tmp/app.pem \
          --kube 127.0.0.1:9103 --kubeconfig-out /tmp/kubeconfig
```

```
gcp     http://127.0.0.1:9101   (iam_endpoint, crm_endpoint, iamcredentials_endpoint; any bearer token)
github  http://127.0.0.1:9102   (app_id 12345, installation 1 on owner acme: repos api, web, infra; PAT ghp_fakebot = user bot)
kube    http://127.0.0.1:9103   (admin token fake-admin-token; ClusterRoles view, edit, admin)
ready
```

## 3. Create a workspace

```sh
mkdir fleet && cd fleet
agentctl init --member prateek
```

```
Created your identity at /home/prateek/.config/agentctl/identity.txt (keep it secret, back it up).
Created workspace "fleet" in /home/prateek/fleet.
Your public key: age175xwj4wajecmp5hapc8pevxk0eng0lr6y4wea6w3nlma2aw2spws3n4vp2
```

The identity file is your private key. Anyone with it can decrypt the workspace state, so treat it like an SSH key. `agentctl.yaml` and `state.age` can go into git; `.agentctl/` is already in `.gitignore`.

## 4. Point the modules at the fake cloud

```sh
export AGENTCTL_GCP_TOKEN=anything
agentctl config set modules.gcp.project proj-1
agentctl config set modules.gcp.access_token_env AGENTCTL_GCP_TOKEN
for e in iam_endpoint crm_endpoint iamcredentials_endpoint; do
  agentctl config set modules.gcp.$e http://127.0.0.1:9101
done

agentctl config set modules.github.api_url http://127.0.0.1:9102
agentctl config set modules.github.app_id 12345
agentctl config set modules.github.app_key_secret github-app-key
agentctl secret set github-app-key < /tmp/app.pem

agentctl config set modules.kubernetes.kubeconfig /tmp/kubeconfig
```

Against real providers you would leave out the endpoints and `access_token_env`: the GCP module then uses Application Default Credentials, and GitHub uses `https://api.github.com`. The module pages list every key.

Check that agentctl can reach each module with `agentctl doctor`: it prints `ok`, `warn` or `fail` per check, with a hint to fix each problem.

`agentctl secret set` stores the App's private key inside the encrypted state, so teammates get it too and it never sits in a plain file in the repo.

## 5. Create agents

```sh
cat > agent.sh <<'EOF'
#!/bin/sh
echo "hello from $AGENTCTL_AGENT_NAME"
ls "$AGENTCTL_CREDENTIALS_DIR"
sleep 600
EOF
chmod +x agent.sh

agentctl agent create reviewer --kind claude-code --runtime local --cmd "$PWD/agent.sh"
agentctl agent create indexer --runtime none
```

`--cmd` takes a comma-separated list (`--cmd python3,indexer.py`). For arguments that contain commas or quotes, put the command after `--` instead: `agentctl agent create summarizer -- python3 -c "print('a, b')"`. Use absolute paths, because the process starts in whatever folder you run `agentctl agent start` from unless you pass `--workdir`.

`--runtime none` is for agents that run somewhere else (a CI job, another machine) and only need credentials from `agentctl creds`.

## 6. Create roles

Find what you can grant first:

```sh
agentctl catalog gcp bigquery --limit 5
```

```
PERMISSION                 KIND  DESCRIPTION
roles/bigquery.dataEditor  role  BigQuery Data Editor
roles/bigquery.dataViewer  role  BigQuery Data Viewer
roles/bigquery.jobUser     role  BigQuery Job User
```

Then create the roles:

```sh
agentctl role create repo-ci -m github --set owner=acme \
  --set 'repositories=[api, web]' --set 'permissions={contents: read, pull_requests: write}'
agentctl role create bq-writer -m gcp --set 'roles=[roles/bigquery.dataEditor]'
agentctl role create pod-reader -m kubernetes --set namespace=default --set cluster_role=view
```

`--set` values are parsed as YAML, so lists and maps work inline. For bigger specs, write a YAML file and pass `--spec-file`.

## 7. Bind

```sh
agentctl bind indexer bq-writer
```

```
Plan: bind indexer to bq-writer
  + create  service account ag-indexer--bq-writer@proj-1.iam.gserviceaccount.com  (project proj-1)
  + attach  roles/bigquery.dataEditor  (project proj-1)
Apply these changes? [y/N] y
Bound indexer to bq-writer.
```

```sh
agentctl bind reviewer repo-ci -y
agentctl bind reviewer pod-reader -y
```

`--dry-run` prints the plan and stops. `-y` skips the question, for scripts.

## 8. Look at an agent

```sh
agentctl agents
```

```
NAME      KIND         STATUS   RUNTIME  MODULES            ROLES  ID
reviewer  claude-code  created  local    github,kubernetes  2      ag_053e96b3
indexer   custom       created  none     gcp                1      ag_51a3a524
```

```sh
agentctl perms indexer
```

```
[GCP]
  role bq-writer
    - service account: ag-indexer--bq-writer@proj-1.iam.gserviceaccount.com
    - role: roles/bigquery.dataEditor on project proj-1
```

`agentctl agent show reviewer` prints the same per-module view along with the runtime details.

## 9. Credentials and running

```sh
agentctl agent start reviewer
agentctl agent logs reviewer
```

```
Started reviewer (local 266601).
hello from reviewer
credentials.env
github-token
github-token-repo-ci
kubeconfig
```

`start` issues fresh credentials, writes them into the agent's credentials folder, and starts the process with environment variables pointing at them. For an agent that runs elsewhere:

```sh
eval "$(agentctl creds indexer)"
```

```
export AGENTCTL_AGENT_ID='ag_51a3a524'
export AGENTCTL_AGENT_NAME='indexer'
export AGENTCTL_CREDENTIALS_DIR='/home/prateek/fleet/.agentctl/agents/ag_51a3a524/credentials'
export CLOUDSDK_AUTH_ACCESS_TOKEN='ya29.fake-ag-indexer--bq-writer-1'
export CLOUDSDK_CORE_PROJECT='proj-1'
export GOOGLE_CLOUD_PROJECT='proj-1'
export GOOGLE_OAUTH_ACCESS_TOKEN='ya29.fake-ag-indexer--bq-writer-1'
# expires 2026-12-11T10:57:04Z
```

Or run one command with them: `agentctl run indexer -- bq ls`.

## 10. Replace an agent

Delete `indexer` but keep its service account, so a new version of the agent can pick it up:

```sh
agentctl agent delete indexer
```

Without a flag, agentctl shows what deleting the resources would do and asks:

```
Role bq-writer — deleting its resources would:
  - detach  roles/bigquery.dataEditor  (project proj-1)
  - delete  service account ag-indexer--bq-writer@proj-1.iam.gserviceaccount.com
What should happen to the cloud resources made for this agent?
  1) delete  — remove them from the cloud
  2) keep    — keep them as orphans a new agent can adopt
  3) cancel
> 2
Deleted agent indexer (cloud resources: keep).
```

In scripts, pass `--keep-resources` or `--delete-resources`; `-y` alone is refused when there is something in the cloud to decide about.

```sh
agentctl orphan list
```

```
ID           MODULE  ROLE       FORMER AGENT  SINCE       RESOURCES
or_4e412761  gcp     bq-writer  indexer       2026-12-11  project=proj-1 sa_email=ag-indexer--bq-writer@proj-1.iam.gserviceaccount.com
```

```sh
agentctl agent create indexer-v2 --runtime none
agentctl bind indexer-v2 bq-writer --adopt or_4e412761
```

```
Plan: bind indexer-v2 to bq-writer
  = noop    service account ag-indexer--bq-writer@proj-1.iam.gserviceaccount.com  (exists)
  = noop    project IAM policy proj-1  (roles already granted)
Bound indexer-v2 to bq-writer.
```

The new agent now uses the same service account, so anything that trusted that account (a bucket policy, a dataset ACL) keeps working.

To take a role away and delete what it created:

```sh
agentctl unbind indexer-v2 bq-writer --delete-resources
```

## 11. Audit

```sh
agentctl audit --limit 5
```

```
TIME                 ACTOR    ACTION        TARGET                DETAIL
2026-12-11 09:57:09  prateek  agent.delete  indexer               resources=keep
2026-12-11 09:57:09  prateek  agent.create  indexer-v2            id=ag_2e8c3229 kind=custom runtime=none
2026-12-11 09:57:09  prateek  bind          indexer-v2/bq-writer  adopted or_4e412761; no changes
2026-12-11 09:57:09  prateek  unbind        indexer-v2/bq-writer  resources deleted
...
```

## Next

- Add teammates: [team-and-security.md](team-and-security.md)
- Run agents in Docker: [runtimes.md](runtimes.md)
- Set up real AWS accounts: [modules/aws.md](modules/aws.md)
- Use the TUI: `agentctl` with no arguments, see [tui.md](tui.md)
