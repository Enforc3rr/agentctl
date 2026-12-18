# AWS module

Each binding creates one IAM role for one agent, in the account the role spec names. Agents get credentials by assuming that role through STS, so every agent shows up in CloudTrail under its own role and session name.

## What a binding creates

For agent `reviewer` and role `s3-reader`:

- IAM role `agentctl-reviewer--s3-reader` (prefix configurable; agent and role names are joined with `--`, which names may not contain, so `a-b` + `c` and `a` + `b-c` never collide; names longer than 64 characters are cut and given a hash suffix).
  - Trust policy: allows `sts:AssumeRole` from `trust_principal`, which defaults to the root of the account your own credentials belong to.
  - Tags: `agentctl:agent=reviewer`, `agentctl:agent-id=ag_...`, `agentctl:role=s3-reader`.
  - Permissions boundary, if `permission_boundary_arn` is set.
  - Maximum session duration from `session_seconds`.
- The managed policies in `managed_policies`, attached. On a later sync, policies that agentctl attached and that are no longer in the spec are detached. Policies someone attached by hand are left alone.
- An inline policy named `agentctl-inline` holding `actions` on `resources`, plus any raw `statements`. It is deleted if the spec no longer has any.

The binding state records `account_id`, `role_name`, `role_arn` and the policies agentctl attached.

Unbinding with `--delete-resources` detaches the managed policies, deletes the inline policies and deletes the role.

agentctl only touches a role it owns: the `agentctl:agent-id` tag must match the agent, or the role must already be recorded in the binding state. An existing role with that name that belongs to someone else (or has no tag) is refused with an error, in dry runs too; pick another role name, or use `--adopt` with the orphan that owns it. On every sync the trust policy is reconciled to `trust_principal` (the plan shows "update trust policy" when it differs).

Adopting an orphan keeps the IAM role and its ARN, and updates the `agentctl:agent` tag to the new agent. Anything that trusts that ARN (bucket policies, KMS key policies) keeps working.

## Configuration

`agentctl config set modules.aws.<key> <value>`:

| Key | Description |
|---|---|
| `region` | AWS region (default `us-east-1`) |
| `profile` | named profile for your own credentials; otherwise the default credential chain |
| `endpoint` | custom endpoint for IAM and STS, for emulators such as moto or LocalStack |
| `accounts` | list of `{name, id, admin_role_arn}` or `{name, id, profile}`. agentctl assumes `admin_role_arn` to manage IAM in that account. With `profile` it uses that named profile of your AWS config and credentials files (its own credentials, for example an SSO or per-account key) and does not assume `admin_role_arn`. Setting both is an error (`agentctl doctor` reports it). Before first use in a session agentctl asks STS which account the profile reaches and refuses when it is not `id` |
| `trust_principal` | ARN allowed to assume agent roles (default: root of your own account; see below to narrow it) |
| `role_prefix` | IAM role name prefix (default `agentctl-`) |
| `permission_boundary_arn` | boundary policy attached to every agent role |
| `max_session_seconds` | default credential lifetime (default 3600) |

### Connections

Each entry of `accounts` is a connection named by `name`, and the role spec field `account` pins one. `agentctl module connections aws` lists them. `agentctl module connect aws` reads your AWS config (`~/.aws/config`, `AWS_CONFIG_FILE`), lists the profiles with their account and how they sign in, and adds the ones you pick as `{name, id, profile}` after asking STS which account each reaches: it must match the account the profile names (`sso_account_id` or the `role_arn`), and for a profile that names none the answer is recorded. A profile that runs a program to sign in (`credential_process`, also through `source_profile`) is asked about first (`--consent PROFILE` in scripts), and nothing runs before the yes. An account managed through an admin role is added by hand (`--manual name=prod --manual id=111111111111 --manual admin_role_arn=...`); the role is assumed once to check the account. `agentctl module default aws prod` picks the default on this machine. With no `accounts` at all, a top-level `profile` (or the default credential chain) is one implicit connection called `default`.

### One account

With no `accounts` configured, roles are created in the account your credentials belong to:

```sh
agentctl config set modules.aws.region eu-west-1
```

### An AWS Organization

List the member accounts and the role agentctl should assume in each. `OrganizationAccountAccessRole` exists in every account created through Organizations.

```sh
agentctl config set modules.aws.accounts '[
  {name: prod,    id: "111111111111", admin_role_arn: "arn:aws:iam::111111111111:role/OrganizationAccountAccessRole"},
  {name: staging, id: "222222222222", admin_role_arn: "arn:aws:iam::222222222222:role/OrganizationAccountAccessRole"},
  {name: sandbox, id: "444444444444", profile: sandbox}
]'
```

With one account listed, roles that don't name an account use it. With several, every role must set `account`.

Credentials are always issued by assuming the agent role with your own (operator) credentials, so the agent role's trust policy must allow your principal. The default, the root of your own account, allows any principal in that account whose own IAM policy grants `sts:AssumeRole` on the agent roles. The root principal is broad: any identity in the account with `sts:AssumeRole` permission can assume agent roles. To narrow it, set `trust_principal` to a specific role ARN (for example `arn:aws:iam::111111111111:role/agentctl-operator`) and run `agentctl sync`, which rewrites each agent role's trust policy. For cross-account roles this means your account trusts into the member account, which is the usual Organizations setup. Without `trust_principal`, the default is worked out from whoever runs `agentctl sync`, so a teammate whose credentials live in a different AWS account would repoint the trust policy to their account. Teams should set `trust_principal` explicitly in `agentctl.yaml`.

## Role spec

| Key | Type | Description |
|---|---|---|
| `account` | string | account name or id (required when several accounts are configured) |
| `managed_policies` | []string | managed policy ARNs to attach |
| `actions` | []string | IAM actions to allow in the inline policy, wildcards allowed |
| `resources` | []string | resources for `actions` (default `*`) |
| `statements` | list | raw IAM policy statements added to the inline policy |
| `session_seconds` | int | credential lifetime, 900 to 43200 (default `max_session_seconds`) |

At least one of `managed_policies`, `actions` or `statements` is required.

```sh
agentctl role create s3-reader -m aws --set account=prod \
  --set 'managed_policies=[arn:aws:iam::aws:policy/AmazonS3ReadOnlyAccess]'

agentctl role create reports-writer -m aws --set account=prod \
  --set 'actions=[s3:PutObject, s3:GetObject]' \
  --set 'resources=[arn:aws:s3:::reports/*]'
```

Or as a file:

```yaml
# reports-writer.yaml
account: prod
actions: [s3:PutObject, s3:GetObject]
resources: ["arn:aws:s3:::reports/*"]
session_seconds: 1800
```

```sh
agentctl role create reports-writer -m aws -f reports-writer.yaml
```

## Catalogue

`agentctl catalog aws <query>` searches two lists:

- every managed policy visible to you (`iam:ListPolicies`), kind `policy`;
- every IAM action of every AWS service, from the policy generator data AWS publishes at `https://awspolicygen.s3.amazonaws.com/js/policies.js`, kind `action`.

The action list is downloaded once and cached for 7 days in the user cache folder (`AGENTCTL_CACHE_DIR` overrides it). The first download can take a while on a slow link.

```sh
agentctl catalog aws s3 getobject
agentctl catalog aws --kind policy readonly
```

## Credentials

`agentctl creds`, `run` and `agent start` call `sts:AssumeRole` on the agent's role with session name `agentctl-<agent>`. The result is written as a profile named after the role into `aws-credentials` in the agent's credentials folder, and the agent gets:

| Variable | Value |
|---|---|
| `AWS_SHARED_CREDENTIALS_FILE` | `<credentials folder>/aws-credentials` |
| `AWS_PROFILE` | the role name |
| `AWS_REGION`, `AWS_DEFAULT_REGION` | the configured region |
| `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN`, `AWS_SECURITY_TOKEN` | set to empty |
| `AWS_ENDPOINT_URL` | only when `endpoint` is configured |

The key variables are blanked on purpose. Without that, `agentctl run` and `eval "$(agentctl creds ...)"` would pass your own keys through, and AWS SDKs prefer environment keys over the profile, so the agent would quietly run as you.

Because credentials come from a file, `agentctl refresh` can rotate them under a running agent: AWS SDKs re-read the shared credentials file when the old session expires.

If an agent holds several AWS roles, the file has one profile per role and `AWS_PROFILE` points at one of them. The agent can pick another with `AWS_PROFILE=<role name>`.

## Unused permissions

`agentctl unused AGENT` asks IAM for the "last accessed" report of each agent role: it calls `GenerateServiceLastAccessedDetails` for the role with action-level granularity, polls `GetServiceLastAccessedDetails` once a second until the job completes (60 seconds at most), and lists every service the role may call with the time it last authenticated, or `never`. For the services where AWS tracks single actions (management actions of S3, IAM, EC2 and Lambda), each action is listed as `service:Action` too. AWS keeps 400 days of history and the data can lag by about 4 hours, so a permission used a minute ago can still show as unused. The report is printed with that note.

The operator needs `iam:GenerateServiceLastAccessedDetails` and `iam:GetServiceLastAccessedDetails` (see below). The emulators used by the tests do not implement these two calls (moto returns an error), so against them the command reports the error for the binding and exits 0.

## Permissions agentctl needs

The credentials you run agentctl with (or the `admin_role_arn` in each account) need:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": [
        "iam:CreateRole", "iam:DeleteRole", "iam:GetRole", "iam:UpdateRole", "iam:TagRole",
        "iam:PutRolePermissionsBoundary",
        "iam:AttachRolePolicy", "iam:DetachRolePolicy", "iam:ListAttachedRolePolicies",
        "iam:PutRolePolicy", "iam:DeleteRolePolicy", "iam:GetRolePolicy", "iam:ListRolePolicies",
        "iam:ListPolicies"
      ],
      "Resource": "*"
    },
    {
      "Effect": "Allow",
      "Action": ["sts:AssumeRole"],
      "Resource": [
        "arn:aws:iam::*:role/agentctl-*",
        "arn:aws:iam::*:role/OrganizationAccountAccessRole"
      ]
    },
    { "Effect": "Allow", "Action": "sts:GetCallerIdentity", "Resource": "*" }
  ]
}
```

For `agentctl unused` (optional), also allow `iam:GenerateServiceLastAccessedDetails` and `iam:GetServiceLastAccessedDetails`.

To limit the blast radius, scope the IAM actions to `arn:aws:iam::*:role/agentctl-*` and set a `permission_boundary_arn`, then add a condition that `iam:CreateRole` requires that boundary (`iam:PermissionsBoundary`). With that in place, even a mistaken role spec cannot grant more than the boundary allows.

## Trying it locally

The module works against [moto](https://github.com/getmoto/moto):

```sh
docker run -d --name moto -p 4566:5000 -e MOTO_IAM_LOAD_MANAGED_POLICIES=true motoserver/moto
export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test
agentctl config set modules.aws.endpoint http://127.0.0.1:4566
```

Docker agents reach the host's emulator only with host networking, since the endpoint is passed to them as written.
