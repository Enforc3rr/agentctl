# 0058: PROJECT.md, the source of the project page

- **PR:** #58 (branch `project-page`)
- **Status:** in progress
- **Area:** `PROJECT.md`, `docs/project-architecture.svg`

## Goal

The page at https://dev.prateekkumar.online/agentctl/ was kept in the website's own repo, so it went stale unless someone edited it there. Its text should live next to the code.

## Design

`PROJECT.md` at the root holds the page: YAML frontmatter (title, description, stack, status) and Markdown. The website reads it from the default branch once a day. If it is missing or broken, the site keeps the last good copy. The README stays separate because it is longer and written for people installing the tool.

`docs/project-architecture.svg` is a standalone diagram that follows the reader's light or dark theme on GitHub.

## Items

- [x] 1. `PROJECT.md` with the current page text, the diagram and the sample output from the README
- [x] 2. `docs/project-architecture.svg`

## Out of scope

Changes to the README or to any code.

## Verification

The website's build was run against this branch. No Go code changed, so the Go tests were not run.
