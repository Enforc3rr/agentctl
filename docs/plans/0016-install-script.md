# 0016: one-line install script

- **PR:** #16 (branch `install-script`)
- **Status:** merged (0f6be98, 2026-12-14)
- **Area:** `install.sh`, `.github/workflows/ci.yml`, `README.md`

## Goal

Give users one command to install agentctl without sudo: `curl -fsSL https://raw.githubusercontent.com/Enforc3rr/agentctl/main/install.sh | bash`. The goreleaser config already existed; no release had been tagged yet, so the script also had to work without one.

## Design

- **Detection.** `detect_os` (Linux, Darwin) and `detect_arch` (amd64, arm64). On Windows (MINGW, MSYS, CYGWIN) it stops and points to the release `.zip` or `go install`.
- **Release path** (`from_release`): downloads `agentctl_<ver>_<os>_<arch>.tar.gz` and `checksums.txt` from the release, verifies the SHA-256 (`sha256sum` or `shasum -a 256`), extracts `agentctl` and installs it. The archive name, `checksums.txt` format and binary-at-archive-root match `.goreleaser.yaml` (checked by the reviewer).
- **Latest tag** (`latest_tag`): reads the redirect of `https://github.com/Enforc3rr/agentctl/releases/latest`, so no API token or rate limit. A redirect to `/releases/tag/<tag>` is a release; a redirect to `/releases` means none yet; anything else is a network failure.
- **Fallback** (`from_source`): with no release, or `AGENTCTL_FROM_SOURCE=1`, it runs `go install github.com/Enforc3rr/agentctl/cmd/agentctl@<ref>` with `GOBIN` set to the install directory.
- **Install directory** (`pick_dir`): `AGENTCTL_INSTALL_DIR` if set (made absolute), else `/usr/local/bin` if writable, else `~/.local/bin`. It warns if the directory is not on `PATH`.
- **Settings:** `AGENTCTL_VERSION` (with or without `v`), `AGENTCTL_INSTALL_DIR`, `AGENTCTL_FROM_SOURCE`.
- **Everything runs inside `main "$@"`**, so a truncated download runs nothing.
- **CI:** an `install-script` job in `.github/workflows/ci.yml` runs shellcheck and a real install through the source fallback.

## Items

- [x] 1. `install.sh`: `say`, `die`, `have`, `fetch` (curl or wget, https only, TLS 1.2 for curl).
- [x] 2. `detect_os`, `detect_arch`, `pick_dir`.
- [x] 3. `latest_tag` via the `/releases/latest` redirect.
- [x] 4. `from_release` with checksum verification; `sha256_of`.
- [x] 5. `from_source` using `go install`.
- [x] 6. `main` wrapper, PATH hint, `agentctl version` print.
- [x] 7. CI job `install-script` (shellcheck, install with the script).
- [x] 8. README install section.
- [x] 9. Review fixes and the ShellCheck CI fix (below).

## Out of scope

- Timeouts and retries on downloads (0017).
- A Windows installer; a package manager formula.
- Testing the release path in CI before a tag exists.

## Review and fixes

No blockers. Fixed in `a9bcb16` (PR branch commit).

1. `AGENTCTL_VERSION=0.1.0` (no `v`) built a 404 URL and made `go install @0.1.0` fail. Fix: normalised to `v${V#v}`.
2. A transient curl or wget failure was read as "no release", so the script silently built `@latest` from source with no checksum, or died with a misleading message. Fix: only a redirect to `/releases` counts as no release; a network error stops with "could not reach github.com to find the latest release ...".
3. Install was not atomic and `2>/dev/null` hid the real error; copying onto a running binary fails with ETXTBSY. Fix: copy to `$dir/.agentctl.part.$$`, `chmod`, then `mv -f` into place; errors are shown.
4. `GOBIN` must be absolute, so a relative `AGENTCTL_INSTALL_DIR` broke the source path. Fix: made absolute.
5. Nits fixed: a failing `mktemp -d` now reports, the trap quoting no longer breaks on a `TMPDIR` containing `'` (it uses `TMP_INSTALL`), and the CI install job also runs on macOS (bash 3.2, BSD tools).

CI failure:

6. `install-script (ubuntu-latest)` failed on `a9bcb16` (PR branch commit): ShellCheck reported SC2015 (info level, "A && B || C is not if-then-else") on the install line. Fixed in `f4effca` (PR branch commit) by using `if ! { a && b && c; }; then ...`.

Nits not changed: the trap replaces any existing EXIT trap; BusyBox wget lacks `--https-only` and `-S`, so it looks like "no release" (it now fails at the tag lookup instead).

## Verification

- Locally: the source fallback against GitHub; the release path against a fake release; a tampered archive (refused, nothing installed).
- CI on Linux and macOS exercises only the source fallback, because no release existed at merge.
- Not verified at merge: the real release path (first real run was after v0.1.0, see 0017); Windows (unsupported by design); BusyBox wget.

## Follow-ups

- The CI `install-script` job still only covers the source fallback (its step is named "source fallback until a release exists"). Now that releases exist, a pinned-version run would exercise the checksum and tar path. Open.
