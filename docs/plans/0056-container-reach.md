# 0056: Tell the owner when containers cannot reach agentctl

- **PR:** not opened yet (branch `container-reach`; take the real number, rename this file)
- **Status:** in progress
- **Area:** `internal/app` (reach.go, planner_setup.go, doctor.go, app.go), `internal/tui/aiplan_setup.go`

## Goal

A host firewall (ufw on Ubuntu, firewalld) drops container-to-host traffic: the docker agent starts, but its chat is dead and nobody is told.

## Design (as coded so far, untested)

`CheckReach` (reach.go) runs a throwaway container from the agent image with curl and a mounted CA, 5 s limit, and treats a verified TLS handshake as proof of our serve. If it fails while the host reaches serve, it is a firewall: plain-words problem, the exact `sudo ufw allow in on docker0 to any port PORT proto tcp` (firewalld: a `sh -c` pair), interface and port named. New setup step `reach` in the AI panel plan; fix card: enter runs it, `r` checks again, `c` continues without chat (`Edit no_chat`). `agent start` prints one warning line (cached 10 min, never blocks). `agentctl doctor` has a "container reach" row.

## Left to do

- No tests written, nothing run except `go build`. Needed: fake `reachProbe` tests (ok, blocked with ufw/firewalld/none, no serve, no curl), planner step and `c` key tests, doctor row test, the real failing case on this server (do not change the firewall), the plan step count in existing planner tests (they may now see the extra step).
- Item 4: "no contact" in the list and page for an agent that never clocked in since its start (use the credentials/control-token mtime as start time).
- Item 5: `TestAnotherProgramOnThePortIsNamedAsSuch` fix is made (uses `p.listenPort`), not run; look for other tests assuming port 7443 is free.
- Docs (`docs/remote-agents.md`, `docs/doctor`), plan index row, gates, e2e, real-binary drive, PR.
