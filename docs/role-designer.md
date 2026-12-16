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

The model's answer is only a proposal, and every check fails closed: what is created is exactly what was checked and shown. agentctl:

- checks every permission id (including each `Action` of raw AWS `statements`) against the module catalogue. Unknown ids are flagged `possibly made up` and removed from a proposal. If the catalogue cannot be loaded (no credentials, outage, 30 second timeout, empty), or the module lists no permission ids, the role is shown but **cannot be created**, with the reason;
- refuses, in raw AWS `statements`, `NotAction`, `NotResource`, `Principal`, `NotPrincipal`, any Effect but Allow and a missing `Resource`; flags `Resource *`;
- classifies each id: metadata reads, data or secret reads (`s3:GetObject*`, `ssm:GetParameter*`, `secretsmanager:GetSecretValue`, `kms:Decrypt`, `dynamodb:Scan` and the like), credential-minting actions (`sts:GetSessionToken`, `sts:AssumeRole*`, `ecr:GetAuthorizationToken`, `ec2:GetPasswordData`, `iam:PassRole`, `eks:AccessKubernetesApi`) and everything else, which counts as a write. The catalogue's access level (List, Read, Write, Permissions management, Tagging) is used when the module provides it; the AWS action list does not carry one yet, so names decide, and anything not known to be a metadata read counts as a write. Ids are trimmed and matched case-insensitively;
- under **read-only**, refuses writes and credential actions; data reads are allowed with a warning. For Kubernetes rules only `get`, `list` and `watch` are allowed (`*`, `create`, `update`, `patch`, `delete`, `deletecollection`, `escalate`, `bind`, `impersonate`, `approve`, `sign` are refused);
- flags wildcards, `Resource *`, secrets, `resourceNames`, `apiGroups: ["*"]`, `resources: ["*"]` and `nonResourceURLs` as warnings;
- refuses any spec with keys that differ only in case (anywhere), checks statements and rules exactly as they will be stored (case-sensitive keys), treats `?` like `*` (an action with `?` is refused under read-only), and refuses Kubernetes resources `*`, `*/*` and exec, attach, portforward, proxy or token subresources under read-only;
- rejects spec keys the module does not know, and runs the module's own role validation as `role create` does.

**Warnings need an explicit yes.** A role with errors cannot be created. A role with warnings is created only after you accept them: type `yes` in the CLI, press `c` a second time in the TUI, or pass `--accept-warnings` with `--yes-to-create`.

**Edits** (`$EDITOR`, the TUI form) run the same checks again, and `Create` checks once more right before it stores the role. An edit never changes what you typed and never turns a refusal into a warning. If you really need something the rules refuse, create it yourself with `agentctl role create`; the designer never will.

**Read-only is a setting you see.** It is pre-filled from your words (read-only, view-only, read access, look at, can't change) and from the model's own `read_only` declaration (the stricter wins), and you can set it: `--read-only` or `--no-read-only` in the CLI, `r` on the "Ready to send" screen in the TUI. It is sent to the model with the request.

## CLI

```
agentctl role design PROMPT... [--module aws] [--read-only|--no-read-only] [--backend auto|claude|anthropic|openrouter|openai|codex] [--model M] [--show-context] [--yes-to-create [--accept-warnings]]
```

It prints the read-only setting and the request size (`--show-context` prints all of it) and asks before sending (`--yes` skips). Then, for each role: `c` create, `e` edit (opens `$VISUAL` or `$EDITOR` on YAML with name, description and spec, shown in full including statements and rules; it is checked again), `s` skip, `q` quit. Without a terminal it only prints; `--yes-to-create` creates every role that passed the checks and has no warnings. Creating changes no cloud: bind the role to an agent afterwards.

Backends are those of [the assistant](assistant.md). `auto` tries the claude CLI (tool-free), then a stored anthropic key, then openrouter and openai only when `--model` is given (they have no default model). Codex is used only when named and confirmed.

## TUI keys

Type the request, `enter` to continue, `r` toggles read-only, `tab` shows exactly what is sent, `enter` sends. In the result: `tab` or arrows between roles, `c` create (a second `c` accepts warnings), `e` edit (a form with the spec as JSON), `esc` back. Warnings show in the warning colour.

## In the new-role form

The TUI's guided new-role form ([tui.md](tui.md)) has a chat panel that uses the same designer, limited to the module of the form. Each message sends your words plus the current field values (so follow-ups refine them) through the same redaction and the same "what is sent" preview, shown before the first send of a form session. The answer fills the form fields; saving a role the AI proposed runs the designer's review again on what is in the form, so a hand edit cannot turn a refusal into a warning. The audit entry is the same `role.design`.

## What is sent

Your request (secrets removed), each module's role-spec keys, its config with secrets redacted, existing role names, and catalogue entries that match words of your request. Never secrets, tokens or state contents beyond role names.

## Audit

`role.design` entries hold the SHA-256 prefix of the prompt, the backend and the module and role name. The prompt itself is not stored.
