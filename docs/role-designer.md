# AI role designer

Say what access an agent needs in plain words and get least-privilege role specs back. It is optional: nothing is sent anywhere unless you start it, and nothing is created until you approve.

```
agentctl role design "read-only access to EKS in account 1234, cluster prod"
```

In the TUI press `g` on the roles screen (or `Role: design with AI` in the command palette).

## What you get

One or more roles, across modules. For the EKS example:

1. an **aws** role with `eks:DescribeCluster` and `eks:ListClusters`, scoped to the cluster ARN;
2. a **kubernetes** role binding the built-in `view` ClusterRole.

Both are needed: IAM permissions let an agent call the EKS API, but do not give it access to objects inside the cluster. Each permission is listed with the reason for it.

## What is checked in code

The model's answer is only a proposal. agentctl then:

- checks every permission id against the module catalogue (`agentctl catalog`). Unknown ids are flagged `not found in catalogue: possibly made up` and removed from the spec. The CLI edit step and `Keep` bring one back explicitly (still flagged);
- refuses write or admin permissions when the request says read-only (read-only, view-only, viewer); otherwise flags them;
- flags wildcards (`eks:*`, `*`, `Resource *`, Kubernetes verb or resource `*`) and sensitive reads (`sts:AssumeRole`, `secretsmanager:GetSecretValue`, `s3:GetObject`, `ssm:GetParameter`, `kms:Decrypt`);
- runs the module's own role validation, as `role create` does. A role with errors cannot be created until you edit it.

## CLI

```
agentctl role design PROMPT... [--module aws] [--backend auto|claude|anthropic|openrouter|openai|codex] [--model M] [--show-context] [--yes-to-create]
```

It prints the request size (`--show-context` prints all of it) and asks before sending (`--yes` skips). Then, for each role: `c` create, `e` edit (opens `$VISUAL` or `$EDITOR` on YAML with name, description and spec; it is checked again), `s` skip, `q` quit. Without a terminal it only prints; `--yes-to-create` creates every role that passed the checks. Creating changes no cloud: bind the role to an agent afterwards.

Backends are those of [the assistant](assistant.md). `auto` tries the claude CLI (tool-free), then stored anthropic, openrouter and openai keys. Codex is used only when named and confirmed.

## TUI keys

Type the request, `enter` to continue, `tab` to show exactly what is sent, `enter` to send. In the result: `tab` or arrows between roles, `c` create, `e` edit (a form with the spec as JSON), `esc` back. Warnings show in the warning colour.

## What is sent

Your request (secrets removed), each module's role-spec keys, its config with secrets redacted, existing role names, and catalogue entries that match words of your request. Never secrets, tokens or state contents beyond role names.

## Audit

`role.design` entries hold the SHA-256 prefix of the prompt, the backend and the module and role name. The prompt itself is not stored.
