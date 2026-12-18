# 0043: Connect flow polish from the first real-binary run

- **PR:** #43 (branch `connect-polish`)
- **Status:** in progress
- **Area:** `internal/tui` (connect screen), `internal/modules/aws` (discover labels, check errors)

## Goal

Fix what a smoke test of the real binary after #41 and #42 showed, on 2026-12-18:
1. In the connect screen, answering "no, skip" to "Allow it to run?" left the candidate ticked and asked again on the next enter. "Skip" must untick that candidate and carry on with the others.
2. A failed STS check showed the raw AWS SDK error, including a cache file path. Show a short reason with the fix ("SSO session expired or never started: run aws sso login --profile prod-admin"; "no credentials for profile X"; "STS reports account A, not B"). The full error goes to tui.log and the CLI's --verbose.
3. A profile with static keys showed "default chain" under "Signs in with". Show "access keys".
4. The consent dialog repeated "runs a program". Show what would run (the credential_process command, with arguments cut at 60 characters).

## Items

- [ ] 1. Skip unticks
- [ ] 2. Friendly STS errors (CLI and TUI)
- [ ] 3. Static keys label
- [ ] 4. The consent dialog shows the command

## Review and fixes

## Verification
