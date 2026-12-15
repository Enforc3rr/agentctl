# AI role designer: describe the access, get a least-privilege role

- **PR:** #30 (branch `role-designer`)
- **Status:** ready for review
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

Found while testing: TUI busy text must match `clearBusy` exactly or the spinner sticks (fixed by carrying the text in the message). Test modules sort into the settings and catalogue tests, so the TUI fake is named `zzzdsgn`.

## Verification

Fake backends only (scripted `AssistBackend`s; BYOK paths are covered by #27); no real LLM, claude, codex or cloud.

## Follow-ups

Launch-form link to the designer; richer Kubernetes rules checking.
