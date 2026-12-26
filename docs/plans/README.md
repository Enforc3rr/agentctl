# Implementation plans

Every pull request has a plan here, named `NNNN-short-slug.md` where `NNNN` is the PR number (`0000` is the Phase 1 foundation that predates PRs). Write the plan before or with the code, keep its checklist current while you work, and finish it in the same PR. CI fails a PR that changes non-test Go code without adding or modifying its own plan, `docs/plans/<PR number, 4 digits>-*.md`.

To get NNNN: open the PR as a draft first (`gh pr create --draft`) and name the plan after its number, or use the next free number (`gh pr list --state all --limit 1 --json number`, add 1) and rename the file if the real number differs.

Plans are the project's memory: why something was built the way it was, what was considered and rejected, what review found, and what is still open. Read the plans for the area you are about to change before changing it.

Start from [TEMPLATE.md](TEMPLATE.md).

Commit ids: the one in **Status** is the squash commit on `main`. Other ids in a plan are commits on the PR's branch; open the PR's *Commits* tab to see them.

## Index

| PR | Plan | Status |
|---|---|---|
| Phase 1 | [Phase 1 foundation](0000-phase1-foundation.md) | merged (a470f03, 2026-12-11) |
| [#1](https://github.com/Enforc3rr/agentctl/pull/1) | [Permission check and time-boxed bindings](0001-permission-check-and-expiring-bindings.md) | merged (4e7fc25, 2026-12-11) |
| [#2](https://github.com/Enforc3rr/agentctl/pull/2) | [sync --check drift detection and agentctl doctor](0002-drift-check-and-doctor.md) | merged (0b5e0c7, 2026-12-11) |
| [#3](https://github.com/Enforc3rr/agentctl/pull/3) | [role add/remove, TUI add-to-role and agentctl unused](0003-role-edit-and-unused.md) | merged (3569384, 2026-12-12) |
| [#4](https://github.com/Enforc3rr/agentctl/pull/4) | [Plugin capabilities](0004-plugin-capabilities.md) | merged (1ce3ffa, 2026-12-12) |
| [#5](https://github.com/Enforc3rr/agentctl/pull/5) | [Create agents and roles from the TUI](0005-tui-create-agents-and-roles.md) | merged (e2d67c5, 2026-12-12) |
| [#6](https://github.com/Enforc3rr/agentctl/pull/6) | [Harden PAT roles, expire by binding id, plugin info timeout, role update --unset](0006-hardening-pat-expire-info-unset.md) | merged (be9a747, 2026-12-12) |
| [#7](https://github.com/Enforc3rr/agentctl/pull/7) | [role update --set keeps sibling keys; audit records changed keys](0007-role-update-set-merge.md) | merged (53381f1, 2026-12-12) |
| [#8](https://github.com/Enforc3rr/agentctl/pull/8) | [TUI animations with a reduced-motion switch](0008-tui-animations.md) | merged (23505cf, 2026-12-12) |
| [#9](https://github.com/Enforc3rr/agentctl/pull/9) | [agentctl who, the permission to roles to agents lookup](0009-who-permission-lookup.md) | merged (44ed3a0, 2026-12-12) |
| [#10](https://github.com/Enforc3rr/agentctl/pull/10) | [clock-in (agentctl serve, per-agent tokens, heartbeats)](0010-clock-in.md) | merged (562d7b2, 2026-12-12) |
| [#11](https://github.com/Enforc3rr/agentctl/pull/11) | [bug sweep (creds exit codes, init .gitignore, digit-only ids)](0011-bug-sweep.md) | merged (40c467f, 2026-12-12) |
| [#12](https://github.com/Enforc3rr/agentctl/pull/12) | [fixes round 2 (identity race, locked config edits, unbind leftovers, GCP lag, Ctrl-C)](0012-fixes-round-2.md) | merged (b485775, 2026-12-12) |
| [#13](https://github.com/Enforc3rr/agentctl/pull/13) | [chat with agents over the control server](0013-chat.md) | merged (fff4249, 2026-12-12) |
| [#14](https://github.com/Enforc3rr/agentctl/pull/14) | [managed agents (launch Claude Code and Codex under agentctl)](0014-managed-agents.md) | merged (00e76b2, 2026-12-13) |
| [#15](https://github.com/Enforc3rr/agentctl/pull/15) | [BYOK agents (built-in agent loop for Anthropic, OpenAI and OpenRouter)](0015-byok-driver.md) | merged (e4e8427, 2026-12-13) |
| [#16](https://github.com/Enforc3rr/agentctl/pull/16) | [one-line install script](0016-install-script.md) | merged (0f6be98, 2026-12-14) |
| [#17](https://github.com/Enforc3rr/agentctl/pull/17) | [install.sh time out and retry downloads](0017-install-timeouts.md) | merged (4c6e27e, 2026-12-14) |
| [#18](https://github.com/Enforc3rr/agentctl/pull/18) | [rotate agent control tokens and audit agents going silent](0018-token-rotation-and-silence-audit.md) | merged (27f02d0, 2026-12-14) |
| [#19](https://github.com/Enforc3rr/agentctl/pull/19) | [stream agent replies into chat as they are written](0019-streaming-replies.md) | merged (ff84cb8, 2026-12-14) |
| [#20](https://github.com/Enforc3rr/agentctl/pull/20) | [Make the project easy for agents to pick up](0020-agent-onboarding.md) | merged (2026-12-14) |
| [#21](https://github.com/Enforc3rr/agentctl/pull/21) | [opt-in TLS network listener for `agentctl serve`](0021-network-listener.md) | merged (2026-12-14) |
| [#22](https://github.com/Enforc3rr/agentctl/pull/22) | [managed agents in Docker](0022-managed-agents-in-docker.md) | merged (2026-12-14) |
| [#23](https://github.com/Enforc3rr/agentctl/pull/23) | [Remote agent enrolment with one-time join tokens](0023-remote-enrolment.md) | merged (2026-12-14) |
| [#24](https://github.com/Enforc3rr/agentctl/pull/24) | [TUI foundation: screen registry, first-run wizard, built-in serve](0024-tui-foundation.md) | merged (2026-12-14) |
| [#25](https://github.com/Enforc3rr/agentctl/pull/25) | [TUI: settings and launch screens](0025-tui-setup-and-launch.md) | merged (2026-12-14) |
| [#26](https://github.com/Enforc3rr/agentctl/pull/26) | [TUI parity with the CLI and a command palette](0026-tui-cli-parity.md) | merged (2026-12-14) |
| [#27](https://github.com/Enforc3rr/agentctl/pull/27) | [AI setup assistant (TUI and `agentctl assist`)](0027-ai-setup-assistant.md) | merged (2026-12-14) |
| [#29](https://github.com/Enforc3rr/agentctl/pull/29) | [Cloud credentials for remote agents over the control channel](0029-remote-agent-credentials.md) | merged (2026-12-15) |
| [#30](https://github.com/Enforc3rr/agentctl/pull/30) | [AI role designer](0030-ai-role-designer.md) | merged (2026-12-15) |
| [#31](https://github.com/Enforc3rr/agentctl/pull/31) | [Simple new-agent flow](0031-simple-new-agent.md) | merged (2026-12-16) |
| [#32](https://github.com/Enforc3rr/agentctl/pull/32) | [TUI visual refresh and motion](0032-tui-refresh.md) | merged (2026-12-16) |
| [#28](https://github.com/Enforc3rr/agentctl/pull/28) | [Launch with permission presets and Docker agent images](0028-quick-launch-presets-images.md) | merged (2026-12-15) |
| [#35](https://github.com/Enforc3rr/agentctl/pull/35) | [TUI: make every screen more intuitive](0035-tui-intuitive.md) | merged (2026-12-16) |
| [#33](https://github.com/Enforc3rr/agentctl/pull/33) | [New agent: two-step wizard with module roles](0033-agent-wizard.md) | merged (2026-12-16) |
| [#34](https://github.com/Enforc3rr/agentctl/pull/34) | [Guided role creation with pickers and an AI chat](0034-role-builder.md) | merged (2026-12-16) |
| [#36](https://github.com/Enforc3rr/agentctl/pull/36) | [Role creation text fixes](0036-role-toast-polish.md) | merged (2026-12-16) |
| [#37](https://github.com/Enforc3rr/agentctl/pull/37) | [Faster PR CI: macOS on main only](0037-ci-trim.md) | merged (2026-12-17) |
| [#38](https://github.com/Enforc3rr/agentctl/pull/38) | [AI deploy planner with per-module flows](0038-ai-planner.md) | merged (2026-12-17) |
| [#39](https://github.com/Enforc3rr/agentctl/pull/39) | [AI panel on the main screen](0039-ai-panel.md) | merged (2026-12-17) |
| [#40](https://github.com/Enforc3rr/agentctl/pull/40) | [Resizable AI panel and folded command output](0040-ai-panel-resize.md) | merged (2026-12-18) |
| [#42](https://github.com/Enforc3rr/agentctl/pull/42) | [Connections for Kubernetes, GCP and GitHub](0042-connections-modules.md) | merged (2026-12-18) |
| [#43](https://github.com/Enforc3rr/agentctl/pull/43) | [Connect flow polish from the first real-binary run](0043-connect-polish.md) | merged (2026-12-20) |
| [#41](https://github.com/Enforc3rr/agentctl/pull/41) | [Module connections with a per-machine default (core and AWS)](0041-connections.md) | merged (2026-12-18) |
| [#44](https://github.com/Enforc3rr/agentctl/pull/44) | [Schedules, run records and transcripts for managed agents](0044-schedules-transcripts.md) | merged (2026-12-21) |
| [#45](https://github.com/Enforc3rr/agentctl/pull/45) | [Module command sets for managed agents](0045-module-commands.md) | merged (2026-12-21) |
| [#46](https://github.com/Enforc3rr/agentctl/pull/46) | [Keep a running agent's cloud access fresh](0046-credential-renewal.md) | merged (2026-12-22) |
| [#47](https://github.com/Enforc3rr/agentctl/pull/47) | [Alerts for scheduled agents](0047-alerts.md) | merged (2026-12-22) |
| [#48](https://github.com/Enforc3rr/agentctl/pull/48) | [The panel sets up the sandbox itself](0048-sandbox-setup.md) | merged (2026-12-22) |
| [#49](https://github.com/Enforc3rr/agentctl/pull/49) | [Modules and accounts in the AI panel](0049-panel-modules.md) | merged (2026-12-22) |
| [#50](https://github.com/Enforc3rr/agentctl/pull/50) | [Keep running: managed agents come back after a crash or a reboot](0050-keep-running.md) | merged (2026-12-22) |
| [#55](https://github.com/Enforc3rr/agentctl/pull/55) | [Keep running: follow-ups from the second review](0055-keep-running-followups.md) | merged (2026-12-22) |
| [#52](https://github.com/Enforc3rr/agentctl/pull/52) | [The new look of the TUI](0052-new-look.md) | merged (2026-12-22) |
| [#56](https://github.com/Enforc3rr/agentctl/pull/56) | [Tell the owner when containers cannot reach agentctl](0056-container-reach.md) | merged (2026-12-22) |
| [#53](https://github.com/Enforc3rr/agentctl/pull/53) | [The AI panel fills in schedule, commands and alerts](0053-panel-fills.md) | in progress |
| [#54](https://github.com/Enforc3rr/agentctl/pull/54) | [Take over from an old agent](0054-take-over.md) | merged (2026-12-22) |
| [#58](https://github.com/Enforc3rr/agentctl/pull/58) | [PROJECT.md, the source of the project page](0058-project-page.md) | in progress |
