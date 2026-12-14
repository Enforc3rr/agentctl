## Summary

<!-- What changed and why, in a few sentences. -->

## Plan

<!-- Link the plan file for this PR: docs/plans/NNNN-short-slug.md (CI requires one for Go changes). -->

## Verification

<!-- Commands you ran and what you saw: make lint test, make e2e, a TUI or CLI check. Say what you did not verify. -->

## Checklist

- [ ] Plan added or updated (`docs/plans/NNNN-slug.md`, with its index row)
- [ ] `gofmt -l .` is clean, `go vet ./...` and `make test` pass
- [ ] Docs updated (and `go run ./docs/gen docs/reference` if commands or flags changed)
- [ ] No secrets in code, logs, argv, tests or fixtures
- [ ] Cross-platform: OS-specific code in `_unix`/`_windows` files, socket dirs from `os.MkdirTemp("", "ac")`, no real cloud or LLM calls in tests
