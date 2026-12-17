# 0038: AI deploy planner with per-module flows

- **PR:** #38 (branch `ai-planner`)
- **Status:** in progress
- **Area:** `internal/app`, `internal/tui`, `internal/module`

## Goal

Engine behind the AI panel: from a prompt such as 'deploy an agent with AWS access that reads everything', ask only what can't be inferred (each module defines its questions, the model may add a few), match existing roles or propose new ones, and return a plan that is created only on confirm. Non-deploy requests go to the general assistant.

## Design

To be written with the code.

## Items

- [ ] 1. To be written.

## Out of scope

## Review and fixes

## Verification

## Follow-ups
