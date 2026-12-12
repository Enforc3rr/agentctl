#!/usr/bin/env bash
# Chat bridge for Claude Code: a starting point, not a finished product.
#
# Waits for operator messages (agentctl inbox), runs each through Claude Code
# in non-interactive print mode and sends the output back (agentctl reply).
#
#   agentctl agent create claude -- bash examples/chat/claude-code/run.sh
#   agentctl agent start claude
#   agentctl chat claude -m "list the TODOs in this repo" --wait 120s
#
# Assumptions (check `claude --help` for your version):
#   -p / --print     run one prompt non-interactively and print the answer;
#                    the prompt is read from standard input, so a message that
#                    starts with "-" can never be taken for an option
#   -c / --continue  continue the most recent conversation in this directory,
#                    so later messages see earlier ones
#
# Behaviour worth knowing:
#   - Delivery is at most once: agentctl counts a message as served when
#     `agentctl inbox` prints it, so a message being worked on when this script
#     is killed is not offered again.
#   - Messages that arrive together are joined into one prompt.
#   - The first message starts a new session; later ones use --continue. Set
#     CLAUDE_CONTINUE=1 to continue the last session from the start.
#   - A failed claude run is not retried (it may have had side effects); the
#     operator is told and the details go to the log file, never into the chat.
#   - Replies are cut at 15000 bytes (the chat limit is 16 KiB) with a note.
#   - In print mode claude cannot ask you to approve tools. Allow what you need
#     in CLAUDE_ARGS (e.g. CLAUDE_ARGS="--allowedTools Read,Grep"), and
#     nothing more. CLAUDE_ARGS is split on spaces, not by the shell, so an
#     argument cannot itself contain spaces.
set -u
set -f # no globbing of anything below

LOG=${CLAUDE_BRIDGE_LOG:-${TMPDIR:-/tmp}/agentctl-claude-bridge.log}
LIMIT=15000
args=()
read -r -a args <<<"${CLAUDE_ARGS:-}"
continue_session=${CLAUDE_CONTINUE:-0}

while :; do
  msg=$(agentctl inbox --wait 25s) || {
    sleep 2
    continue
  }
  [ -n "$msg" ] || continue

  opts=(${args[@]+"${args[@]}"}) # (bash 3.2 on macOS dislikes an empty array under set -u)
  [ "$continue_session" = 1 ] && opts+=(--continue)
  if out=$(printf '%s' "$msg" | claude -p "${opts[@]}" 2>>"$LOG"); then
    continue_session=1
  else
    out="(claude failed; see $LOG on the agent's machine)"
  fi
  [ -n "$out" ] || out="(claude produced no output)"
  if [ "$(printf '%s' "$out" | wc -c)" -gt "$LIMIT" ]; then
    out="$(printf '%s' "$out" | head -c "$LIMIT")
[... cut: the reply was longer than $LIMIT bytes]"
  fi
  printf '%s' "$out" | agentctl reply - 2>>"$LOG" || sleep 2
done
