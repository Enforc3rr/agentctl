# 0053: The AI panel fills in schedule, commands and alerts

- **PR:** #53 (branch `panel-fills`, based on `main`)
- **Status:** in progress
- **Area:** `internal/module`, `internal/modules/gcp`, `internal/app`, `internal/tui` (data and minimal rendering only), `docs`

## Goal

The owner's request: "assign it to a agent, work of that agent would be to keep on monitor health of my VMs every 5 mins in prateek-devbox, use claude code cli for it." The panel must turn those words into a started agent that runs every 5 minutes in a fresh session, with the VM-reading role, the matching command set, gcloud in its sandbox and the alert defaults, asking at most for the Claude sign-in. Today the panel only makes an agent with a task and a role.

## Design

- **Schedule from the words.** `ParseRequestSchedule` (`internal/app/request_schedule.go`) reads "every N minutes/hours", "hourly", "every morning" (08:00), "each night" (22:00), "at 9am", weekdays and day names, and "one session". The model may only point at a phrase (`agent.schedule_phrase`); a phrase that is not in the request is ignored. Unclear or outside 1 minute to 7 days (for example "twice an hour", "every 30 seconds") asks one question, `agent.schedule`, with sensible choices. Session is fresh unless the words clearly ask for one continuing conversation.
- **Modules map words to their own things.** `module.FlowOption.Words` and `module.CommandSet.Words` (optional JSON `words`) name request words. The host picks the one option whose words are in the request, orders matching options first, and ticks matching command sets; it never switches on a module name. Old plugins set none and behave as before. GCP gets "View virtual machines" (`roles/compute.viewer`) and words for its three sets.
- **Commands.** Each module's sets become one question per module (`<module>.commands`, multi, default ticked, warning beside risky sets) only when more than the default could be meant (a risky or non-default set matched). A monitoring request takes the default set without asking. In Docker a set whose tools are not in the sandbox recipes is not offered. The review lists the exact commands.
- **Access.** An agent with command sets gets access `read`; the review says "may run only the commands below".
- **Alerts.** The review shows the three levels as they are in force (Settings defaults). A kind or name of a webhook in the request ("alert me on <kind>") adds an existing webhook to the alert (and warning) route; with none set up the review says where to add one and does not block.
- **Start.** On by default when there is a schedule or the request asks for ongoing work (monitor, watch, every ...); "do not start it" or the space key turns it off.
- **Task text.** A scheduled run already ends with the LEVEL instruction (`agentrun.schedulePrompt`), so a sentence of the drafted task about LEVEL is dropped; with command sets one sentence tells the agent to use `run_command`.
- **One path.** The planner builds the same `model.ManagedSpec` (`specFor`) for the setup steps, Launch and the "Same as" text (`--access`, `--every`/`--at`/`--days`, `--session`, `--allow`, `agent alerts`).
- **Changes in words and edits.** A later message ("every 10 minutes instead", "do not start it", "also let it read serial logs") goes through the same readers; `Edit` takes `schedule`, `session` and `commands`.
- **Role choices.** With a built role from the answers no preset is offered beside it (the near-copy `gcp-viewer`).
- **Repeated warning.** A warning shown under its role is not repeated at the bottom of the review.

## Items

- [ ] 1. Module words (`Words` on options and sets), GCP VM level and words
- [ ] 2. Schedule reader and tests
- [ ] 3. Planner: schedule question, commands question, access, alerts, start, task text
- [ ] 4. Launch path, setup steps and "Same as" text from one spec
- [ ] 5. Panel: review rows, multi defaults, repeated warning
- [ ] 6. Docs, codemap, tests, real-binary drive

## Out of scope

Transcript readers (take over), changing existing agents, the restyle (new look PR).

## Review and fixes

## Verification

## Deviations

## Follow-ups
