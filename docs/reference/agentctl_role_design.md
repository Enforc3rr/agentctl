# agentctl role design

Ask an AI to design least-privilege roles from a plain-words request

Describe the access ("read-only access to EKS in account 1234, cluster prod")
and an AI proposes role specs, possibly several across modules (EKS needs an AWS
role and a Kubernetes role). Every permission is checked against the module
catalogues: ids that do not exist are flagged and dropped, write actions are
refused for a read-only request, wildcards and sensitive actions are flagged, and
the module validates the spec as role create does. You see each role with the
reason for each permission, then choose create, edit ($EDITOR) or cancel.
Nothing is created without that choice, and no cloud changes until you bind.

What is sent: your request, each module's role-spec keys, its config with secrets
removed, existing role names and catalogue matches (--show-context prints it).
Backends are the same as agentctl assist (--backend auto tries claude, then
anthropic, openrouter, openai; codex only when named and confirmed).

```
agentctl role design PROMPT... [flags]
```

## Examples

```
  agentctl role design "read-only access to EKS in account 1234, cluster prod"
  agentctl role design --module gcp "let the bot read BigQuery tables in project p1"
  agentctl role design --yes-to-create "read-only view of the GitHub repo acme/web"
```

## Flags

```
      --accept-warnings     with --yes-to-create: also create roles that have warnings (wildcards, data reads, Resource *)
      --allow-file-access   without a terminal: accept that --backend codex can read your files
      --backend string      auto, claude, codex, anthropic, openai or openrouter (default "auto")
      --model string        model name (openai and openrouter need one)
      --module strings      design only for these modules (repeatable)
      --no-read-only        allow write permissions, with warnings, even if your words say read-only
      --read-only           refuse write, admin and credential permissions (default: on when your words say read-only)
      --show-context        print everything that is sent before sending it
      --yes-to-create       create every proposed role that passed the checks, without asking (the only way to create without a terminal); refuses roles with warnings unless --accept-warnings
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl role`](agentctl_role.md)
