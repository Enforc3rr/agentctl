# 0011: bug sweep (creds exit codes, init .gitignore, digit-only ids)

- **PR:** #11 (branch `bug-sweep`)
- **Status:** merged (40c467f, 2026-12-12)
- **Area:** `internal/cli/misc.go`, `internal/app/spec.go`, `internal/workspace/workspace.go`, `docs/cli.md`

## Goal

A sweep of existing Phase 1 code for bugs that lose data or hide failures. It ran in parallel with clock-in (0010). Each fix has a test that fails without it.

## Design

- **`creds` exit code.** `agentctl creds --write` and `--format json` returned 0 when issuing credentials failed; only the env and dotenv modes reported it. All modes now fail with "N binding(s) failed", so scripts do not carry on with missing credentials. The JSON document is still printed before the error.
- **`init` and `.gitignore`.** `workspace.Init` never added `.agentctl/` (issued credentials, logs) to an existing `.gitignore`. It now appends the entry, handles a missing trailing newline, and skips it when already ignored. "Already ignored" uses the last relevant line, so a later negation such as `!.agentctl/` counts, and a CRLF file keeps CRLF. Read and write errors come back as a warning from `Init` that the CLI prints on stderr.
- **Digit-only ids.** `--set account=012345678901` was parsed by YAML into the float `1.2345678901e+10`, breaking zero-padded AWS account ids. `app.ParseSpecValue` (`internal/app/spec.go`) keeps a digit-only value as a string when it has a leading zero or more than 18 digits. `config set` uses the same parser.
- **Test flake.** `TestEditRolePermissions` leaked a role into the global fake cloud, failing another test under `-count>1`. It now cleans up.

## Items

- [x] 1. `internal/cli/misc.go`: `creds` returns an error with a binding count in `--write` and json modes. Test `TestCredsFailureExitsNonZero` in `internal/cli/root_test.go`.
- [x] 2. `internal/workspace/workspace.go`: append `.agentctl/` to an existing `.gitignore` (trailing newline, already-ignored check). Test `TestInitAppendsToExistingGitignore`.
- [x] 3. `internal/app/spec.go`: `ParseSpecValue` keeps leading-zero and 19+ digit values as strings; `config set` in `misc.go` uses it. Test `TestParseSpecValueKeepsDigitIds`.
- [x] 4. `internal/app/edit_test.go`: clean up the fake-cloud resource that leaked between tests.
- [x] 5. Review fixes (below): last-match and CRLF handling, surfaced errors, partial `--write` wording, table test for `ParseSpecValue`.
- [x] 6. `docs/cli.md`: partial `--write` behaviour and the quoting rule for ids nested in lists or maps.

## Out of scope

- Round 2 of fixes (identity race, locked config edits and others), which became 0012.
- `-012`, `+012`, `0o17`, `0x1F` and `1_000` still parse as numbers; they are not ids, and the table test pins that.

## Review and fixes

No blockers. Three should-fix items and several nits, fixed in `8abdeb2` (PR branch commit) (the branch commit that addressed review; PR comment cites `4c045d1` (PR branch commit) after a rebase onto main).

1. Only the first matching ignore line counted, so `.agentctl/` followed later by `!.agentctl/` made `init` skip the append while git tracked the directory. Fix: the last relevant line decides, and comment lines are skipped.
2. Every `.gitignore` failure (a directory, an unreadable or read-only file) was swallowed, and `init` printed nothing and exited 0, although this function exists to keep credentials out of git. Fix: `Init` returns a warning that the CLI prints.
3. With a partial failure, `creds --write` printed "Wrote credentials to DIR" and then exited 1. Fix: it says "Wrote credentials for N of M binding(s) ...; failed: ...". The partial write itself is intentional (failed roles keep their old files) and is now documented.
4. Nits: appended lines in a CRLF file used a bare `\n` (now `\r\n` is reused); the comment on the 18-digit rule said "too long for int64" (fixed); the other number-like forms are pinned in a table test; `docs/cli.md` now says ids nested inside a flow list or map need quotes.

Left as is: the exit code is a bare error mapped to 1, not an `ExitError`; `credentials.env` is rewritten from the succeeded env only, so a failed role's env vars vanish while its files stay (predates this PR).

CI: no failing run recorded on this branch.

## Verification

- gofmt, vet for linux, windows and darwin, `go test -race -count=2 ./...`, `make e2e` (all sections passed).
- Reviewer ran scratch probes of `ParseSpecValue` and a YAML round trip.
- Not verified: Windows-specific `.gitignore` line endings beyond the CRLF unit test.

## Follow-ups

None open from this PR that I could confirm in the current code.
