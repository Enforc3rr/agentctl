# 0034: Guided role creation with pickers and an AI chat

- **PR:** #34 (branch `role-builder`)
- **Status:** done, pending review
- **Area:** `internal/tui`, `internal/app`, `internal/module`, `internal/modules/aws`, `internal/modules/gcp`, `internal/fakes`

## Goal

Prateek asked that role creation stop asking for raw YAML: fields should offer choices fetched from the configured clouds (for AWS, the configured accounts and local profiles), offer to set up an AI if none is configured, and have a chat panel where the AI fills in the fields from what he describes.

## Design

- `openNewRole(module, onCreated)` in `create.go` is the one entry point (roles screen `n`, and the new-agent flow of #33). `onCreated` runs with the role name after it is saved, never on cancel.
- The form is the normal `form` plus a `formExt` hook (`form.go`, additive: keys first, own view, own footer, `back` form for side trips, button rows, label tint, value marker). `rolebuilder.go` holds the logic, `rolebuilder_view.go` the drawing.
- Labels are humanised spec keys; hint is the field description plus a type sentence; placeholder is the example (list brackets removed). Required fields first, then optional, then `Advanced ▸` (optional ints and `statements`, `rules`, `session_seconds`, `token_*_seconds`, `installation_id`). Values parse by type (list: commas, newlines or spaces; int; text literal; maps YAML behind the scenes).
- Pickers: `module.FieldOptioner` (`OptionFields`, `FieldOptions`) is optional, built-ins only. `app.FieldOptions(ctx, module, field)` adds a 5 s timeout and a session cache of successes. AWS `account` = configured accounts first, then the local AWS profiles (shared config and credentials files; only `sso_account_id` and `role_arn` are read). A profile's account comes from those keys, else STS GetCallerIdentity with the profile's credentials (parallel, 5 s in all); a failing profile stays listed as "profile NAME, account unknown" and is looked up again when picked. A picked profile that is not in `modules.aws.accounts` is added after a confirm (`app.AddConfigEntry`, same write as `config set`). `modules.aws.accounts` entries gain an optional `profile` key: the account is then managed with that profile's credentials instead of assuming `admin_role_arn` (profile wins). There was no config validation of accounts to extend (an entry without `admin_role_arn` uses the operator's credentials), so none was added. GCP `project` = configured project. The picker filters as you type, shows a spinner, has "Other…", and on error closes with the reason in the field hint.
- AI: no backend: banner and `ctrl+a` opens the Anthropic key form (`setKeyForm`, reused), esc or save returns to the role form with values kept. Backend present: chat panel; each message becomes `PrepareDesign` (restricted to the module, current values and earlier requests in the prompt, redacted as before) then `Ask`; the first send of a session shows the #30 preview and waits for enter. The reply fills fields (changed ones flash through the animation clock) and stays editable. On save, a role the AI proposed goes through `Design.SetSpec` and `Design.Create`: errors block, warnings need a second `ctrl+s`.
- The "a" key of the brief was changed to `ctrl+a`: a plain letter would be typed into the name field.

## Items

- [x] 1. `openNewRole` in create.go; roles screen uses it.
- [x] 2. Guided form: labels, hints, placeholders, no YAML text, Advanced fold, list parsing.
- [x] 3. `module.FieldOptioner`, `app.FieldOptions`, `ResolveFieldOption`, `AddConfigEntry`; AWS account (configured + local profiles), GCP project; the strict fake STS accepts GetCallerIdentity for the operator key.
- [x] 3b. `profile` key of `modules.aws.accounts` (connect, Info, docs/modules/aws.md).
- [x] 4. Picker (space or enter, filter, spinner, Other, error fallback).
- [x] 5. No-AI banner and key setup; chat panel, preview before first send, esc cancels, flash, designer review on save.
- [x] 6. docs/tui.md, docs/role-designer.md, tools/tuishots screens.

- Mockup review (2026-12-16): fields are one uniform surface block with the picker's ▾ inside it (`surfaceCell` re-applies the background after every reset, the same cause #33 fixed in `form.view`); placeholders read "e.g. ..." in faint; fields the AI filled show a persistent "✓ AI" until edited (plus the flash); chat messages are labelled `you` and `ai` with indented replies and a "thinking" line; a review line under the fields shows the designer's verdict while the form is as the AI left it (not recomputed on manual edits: the full review still runs on save); the picker opens as a dropdown under its field (`form.below`); wording "give", shorter Advanced hint, one "fields" per footer.

## Out of scope

- Searchable AWS managed-policy picker, Kubernetes namespace picker (the kube fake has no namespace list) and GitHub repository picker (needs an installation token round trip in the fake). The interface makes each a small addition.
- Plugins offering options (built-ins only for now).
- One item per line editing: the field is one line; a pasted multi-line list becomes one line and is split again on save.

## Review and fixes

- Long values overflowed the fixed-width left column: a textinput's scroll is only recomputed when its width changes, so `form.body` now recomputes it and clips the box.
- Prateek chose configured accounts + local profiles on 2026-12-16: the current-credentials (STS) and Organizations sources, their go.mod changes (organizations, aws-sdk-go-v2 and smithy-go bumps) and the fake Organizations call were removed.

### Security review (blockers and nits, 2026-12-16)

- **Wrong account.** Failure scenario: a profile re-pointed (or mistyped) at another account made `connect()` create IAM roles there while config, trust ARNs and audit named the configured id. Fix: `connect()` asks STS `GetCallerIdentity` with the profile's credentials and refuses with "profile X reaches account A, but modules.aws.accounts says B; fix the profile or the id". The success is cached for 5 minutes (profile, id, endpoint; `TestProfileAccountCheckExpires` with an injectable clock), so a profile re-pointed mid-session is caught. Tests: `TestConnectRefusesProfileOfAnotherAccount`, `TestConnectUsesAccountProfile`, `TestProfileAccountCheckIsCached`.
- **Both keys.** Failure scenario: an entry with `profile` and `admin_role_arn` silently used the profile. Fix: both is an error in `connect()`, in `Check` (doctor) and when adding an entry. Test: `TestAccountWithProfileAndAdminRoleIsRefused`. The test that asserted "profile wins" was replaced. Follow-up: chaining (the profile as base credentials, then assume `admin_role_arn`).
- **Commands run on open.** Failure scenario: opening the picker made the SDK run `credential_process`, `credential_source`, web identity or SSO for every profile without a known account. Fix: on open only `sso_account_id` / `role_arn` (read from the file) and profiles with static keys in the credentials file and none of `credential_process`, `credential_source`, `web_identity_token_file`, `sso_*`, `source_profile` are resolved. The others are listed as unknown with a confirm ("Look up the account for profile NAME? This runs its credential_process / SSO login."); only a yes resolves, and the app API enforces it: `ResolveFieldOption(..., allowRun)` and `ResolveOption(..., allowRun)` refuse a choice with a Confirm question without consent (`TestResolveFieldOptionNeedsConsent`). Tests: `TestFieldOptionsDoesNotRunProfileCommands` (a marker file proves the command did not run on open, and did on resolve), `TestRoleBuilderPickUnresolvedProfile` (no lookup before yes, none on no).
- **Nits.** `sso_account_id` beats `role_arn` whatever the file order (`TestProfilePrecedenceIsDeterministic`). New entries are checked before writing by `module.ConfigEntryChecker` (AWS: profile and account names `[A-Za-z0-9._@+-]`, 12-digit id, no both keys, no duplicate name or id; `TestCheckConfigEntry`, `TestAddConfigEntryRunsTheModulesCheck`). The FieldOptions cache key includes a hash of agentctl.yaml and the module config, so an edit elsewhere is a miss (`TestFieldOptionsCacheFollowsConfigFile`). The timeout context is passed to the SDK, but the SDK's credentials cache detaches the refresh from the caller's context, so a hung `credential_process` child is not killed: the lookup returns at the timeout and the child ends on its own (`TestResolveOptionTimesOutHungCredentialProcess`).

## Verification

- Tests: `internal/modules/aws/options_test.go` (configured first, profiles from temp AWS files, sso and role_arn without network, STS with the profile's own credentials, failing profile unknown and retried, no secrets in labels, account `profile` used by connect), `internal/app/fieldoptions_test.go` (cache, error not cached, timeout), `internal/tui/rolebuilder_test.go` (picker flow, Other, error fallback, chat fills fields at 120x36 and 80x24, follow-up carries values, designer warning needs a second ctrl+s, chat error and cancel, no-AI key setup keeps values, `openNewRole` callback).
- Screens checked in `tools/tuishots` output (`role-new-noai`, `role-new-chat`, `role-new-picker`, at 120x36 and 80x24).

## Follow-ups

- More pickers (namespaces, repositories, managed policies).
- Let plugins declare option fields.
