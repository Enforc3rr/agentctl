# AI role designer: describe the access, get a least-privilege role

- **PR:** #30 (branch `role-designer`)
- **Status:** merged (2026-12-15)
- **Area:** `internal/app` (designer.go), `internal/cli` (role design), `internal/tui` (roles screen `g`), `docs/role-designer.md`, `docs/tui.md`, `docs/reference`

## Goal

The user said: "I want an optional AI integration that can help me create specific roles on providers. As a human I wouldn't know what all roles are needed to give an agent read only EKS." They describe the access in words and get least-privilege role specs (possibly one per module), explained, checked against the module catalogues, editable, and created only after approval. Optional: nothing is sent unless the user starts it.

## Design

- **Reuse #27.** Backends come from `NewAssistBackend` (claude tool-free, BYOK anthropic/openrouter/openai, codex only on opt-in with its warning). Default order here: claude, anthropic, openrouter, openai (`designBackend`). Secrets are removed with `secretValues`/`Redact`/`redactedYAML`. No new LLM plumbing.
- **`internal/app/designer.go`**: `App.DesignRoles(ctx, be, req DesignRequest) (*Design, error)`. The model returns JSON `{"roles":[{module,name,description,spec,permissions:[{id,why}],notes}],"notes":"..."}`. It is parsed, then checked in code:
  1. Permission ids come from the module's `PermissionRefs`; each is checked with the existing `checkIDs` against `App.Catalog`. Unknown ids are flagged "not found in catalogue: possibly made up" and dropped from the spec (`PermissionEditor.RemovePermissions`) unless `Design.Keep(role, id)` is called. Kubernetes inline `rules` verbs/resources are checked against the verb entries when the catalogue has them.
  2. Risk flags: wildcards (`*`, `service:*`, `Resource *` for AWS actions), and write/admin actions (not Describe/List/Get/View/Read-style) plus always-flagged `iam:*`, `sts:AssumeRole`, `secretsmanager:GetSecretValue`, `s3:GetObject` (data read). For a read-only intent (words read-only, readonly, view, list, describe, get) write actions are refused (removed and reported), not just flagged.
  3. The spec must pass the module's `ValidateRole`; failures are shown and the role cannot be created until fixed.
- **Context sent**: module role-spec schema (`Info().RoleSpec`), redacted module config, existing role names, and catalogue search results for words of the prompt. Nothing else, no state contents. `DesignPreview` returns the exact text so the user sees it first.
- **Approval**: `Design.Create(ctx, i)` runs `CreateRole` (no cloud change until bind) and audits `role.design` with the prompt sha256 (12 hex), backend, and created names; never the prompt. Nothing is created without it.
- **CLI** `agentctl role design "PROMPT" [--module] [--backend] [--model] [--yes-to-create]`: prints roles, grouped permissions with rationale, warnings; prompts create/edit/cancel; edit opens `$EDITOR` on YAML and re-validates. Without a terminal it prints only (and creates only with `--yes-to-create`).
- **TUI**: `g` on the roles screen and a palette action open `scrDesign` (`internal/tui/design.go`): prompt, result with warnings, `c` create, `e` edit (a form on the spec YAML), `esc` cancel.
- The EKS example yields an AWS role and a Kubernetes role; the prompt tells the model IAM alone gives no in-cluster access, and notes are shown.

## Items

- [x] 1. Plan and index row
- [x] 2. `internal/app/designer.go`: types, prompt, parse, validation, create, audit; tests with fake backends
- [x] 3. `agentctl role design` CLI and tests
- [x] 4. TUI screen (`g`, palette) and tests
- [x] 5. Docs: `docs/role-designer.md`, `docs/tui.md`, codemap, reference

## Out of scope

Linking from the launch form (#28 edits it; follow-up). Binding after creation. Running anything on a cloud.

## Review and fixes

Principle after review: what is created must be exactly what was checked and shown, and every check fails closed.

Earlier: the TUI busy text must match `clearBusy` exactly or the spinner sticks (the text travels in the message); test modules sort into the settings and catalogue tests, so the TUI fake is `zzzdsgn`; catalogue lookups per word could hang without cloud credentials (now one load per module, 30 s timeout); role-level warnings were not shown in the TUI.

Review of the pushed PR, with the scenario and the fix:

1. **AWS `statements` bypassed every check.** `{Effect: Allow, NotAction: "iam:*", Resource: "*"}` had no permission rows and was creatable. Fix: `checkStatements` feeds each `Action` through the catalogue, read-only and wildcard checks and refuses NotAction, NotResource, Principal, NotPrincipal, non-Allow effects and a missing Resource; `Resource *` is a warning; statements show in full in the spec dump.
2. **Read-only did not stop Kubernetes `verbs: ["*"]`**, and rules never showed secrets, `resourceNames`, `apiGroups *` or `nonResourceURLs`. Fix: `checkRules` allows only get, list and watch under read-only and warns on those fields.
3. **Edits dropped every refusal** (`SetSpec` marked ids as kept). A read-only request could end in `*:*`. Fix: `Keep` and the kept set are gone; edits run the same checks, offenders are errors (never silently changed), and the message points to `agentctl role create`.
4. **Catalogue failure failed open.** Outage, no credentials, timeout, empty pool or a module without permission ids accepted unknown ids. Fix: each is an error that blocks creation, with the reason.
5. **Read-only classification** passed `sts:GetSessionToken`, `ssm:GetParameter`, `s3:GetObjectVersion`, `dynamodb:Scan`. Fix: `classify` (anchored, trimmed, case-insensitive): credential actions are not read-only, data readers are allowed with a warning, unknown names count as writes, and the catalogue access level is used when a module provides it (the AWS list does not today).
6. **Intent came only from a regex.** Fix: explicit setting (`--read-only`/`--no-read-only`, TUI `r`), pre-filled from the words, stricter of that and the model's `read_only` unless the user set it.
7. **`--yes-to-create` created roles with warnings.** Fix: refused unless `--accept-warnings`; interactive create and the TUI ask for an explicit accept.
8. **Races and duplicates:** `Design` has a mutex (`Create`, `SetSpec`, `With`), `Create` re-reviews right before storing, `PrepareDesign` builds the context once so the preview is what is sent and each catalogue loads once; auto backend skips openrouter and openai without `--model`.

Re-review of 12c7f2b:

9. **Keys differing only in case** (`verbs` and `Verbs`, `Action` and `action`): the checks read one key and the module could use the other. Fix: `caseDupKeys` refuses any spec with such keys at any depth, before any other check; statements and rules are then checked exactly as stored (case-sensitive keys, `Effect` exactly `Allow`, verbs exactly as written), so nothing is normalised for checking while the original is stored.
10. **`?` wildcard** passed as a literal action. Fix: `?` counts as a wildcard everywhere (ids, resources) and an action with `?` is classed as a write, so it is refused under read-only (the simplest acceptable rule).
11. **Smaller gaps:** under read-only, Kubernetes resources `*`, `*/*`, `pods/*` and exec, attach, portforward, proxy and token subresources are refused (warnings elsewhere); secrets are a data-read warning needing an explicit yes; more credential Gets (`redshift:GetClusterCredentials`, `sso:GetRoleCredentials`, `eks:GetToken`, `lightsail:GetInstanceAccessDetails`, `rds:GenerateDBAuthToken`...) plus a name rule (credential, password, authtoken, authorizationtoken, accessdetails, sessiontoken, federationtoken, securitytoken) for new ones.

Not changed: the audit hash is an unsalted 12-hex SHA-256 prefix of the prompt (a low-entropy prompt is guessable); GCP custom roles and Kubernetes ClusterRoles beyond `view` are unchecked.

## Verification

Fake backends only (scripted `AssistBackend`s; BYOK paths are covered by #27); no real LLM, claude, codex or cloud.

## Follow-ups

- Classify by an allowlist of known read actions instead of name patterns: `lambda:GetFunctionConfiguration` (shows environment variables), `ecr:BatchGetImage` (pulls image layers) and `apigateway:GET` still count as plain reads (re-review of da189fb).
- Trim and refuse a trailing newline or whitespace inside action ids.
- The audit entry's prompt hash is an unsalted 12-hex SHA-256 prefix; a short prompt could be guessed by someone who can already read the state. Use a keyed hash or drop it.
- A test for the partial-catalogue path (an empty pool for one id kind).

Launch-form link to the designer; richer Kubernetes rules checking.
