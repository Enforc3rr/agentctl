# 0017: install.sh time out and retry downloads

- **PR:** #17 (branch `install-timeouts`)
- **Status:** merged (4c6e27e, 2026-12-14)
- **Area:** `install.sh`

## Goal

During the first real install of v0.1.0 a download of `checksums.txt` hung with no end (a one-off network stall; a retry took 0.5 s). An installer piped from `curl | bash` must not hang forever, so every network call needs a timeout and a few retries.

## Design

- **`fetch`** (the download helper): curl gets `--connect-timeout 15 --max-time 300 --retry 3`; wget gets `--timeout=30 --tries=3`.
- **`latest_tag`** (the `/releases/latest` redirect lookup): curl gets `--connect-timeout 15 --max-time 60`; wget gets `--timeout=30`. No `--retry` there, so a failure falls through to the existing "could not reach github.com" message from 0016.
- The `--max-time 300` limit covers a whole download of one release archive, which is a few MB.

## Items

- [x] 1. `install.sh` `fetch`: add `--connect-timeout`, `--max-time`, `--retry` for curl and `--timeout`, `--tries` for wget.
- [x] 2. `install.sh` `latest_tag`: add a connect timeout and 60 s maximum for curl, a timeout for wget.
- [x] 3. Real install of v0.1.0 as the check.

## Out of scope

- Adding the release path to CI (still open, see 0016).
- Resuming partial downloads.

## Review and fixes

No review comments and no CI failures are recorded on this PR. It changes only `install.sh`.

## Verification

- A real install of v0.1.0 with the new flags, per the PR body. Nothing else is recorded.
- Not verified: the timeouts firing (no stall was reproduced); the wget branch (not exercised in CI or by hand per the PR text).

## Follow-ups

None specific to this PR. The tag lookup has no `--retry` (see Design); I did not find an issue about it.
