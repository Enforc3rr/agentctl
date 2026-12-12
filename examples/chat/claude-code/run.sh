#!/bin/sh
# Chat bridge for Claude Code: a starting point, not a finished product.
#
# Waits for operator messages (agentctl inbox), runs each through Claude Code
# in non-interactive print mode and sends the output back (agentctl reply).
#
#   agentctl agent create claude -- sh examples/chat/claude-code/run.sh
#   agentctl agent start claude
#   agentctl chat claude -m "list the TODOs in this repo" --wait 120s
#
# Assumptions (check `claude --help` for your version):
#   -p / --print    run one prompt non-interactively and print the answer
#   -c / --continue continue the most recent conversation in this directory,
#                   so later messages see earlier ones
# The first call has nothing to continue; claude then starts a new session,
# so this tries --continue first and falls back to a fresh session.
# claude runs with its normal permission settings: in print mode it cannot ask
# you to approve tools, so allow what you need with --allowedTools in
# CLAUDE_ARGS, and nothing more.
set -u
CLAUDE_ARGS=${CLAUDE_ARGS:-}

while :; do
  # --json gives one object per line; without jq we read plain text, which is
  # fine for one message at a time.
  msg=$(agentctl inbox --wait 25s) || { sleep 2; continue; }
  [ -n "$msg" ] || continue
  # shellcheck disable=SC2086
  out=$(claude -p "$msg" --continue $CLAUDE_ARGS 2>&1) || out=$(claude -p "$msg" $CLAUDE_ARGS 2>&1) || true
  [ -n "$out" ] || out="(claude produced no output)"
  printf '%s' "$out" | agentctl reply - || sleep 2
done
