# 0053: The AI panel fills in schedule, commands and alerts

- **PR:** #53 (branch `panel-fills`, based on `main`)
- **Status:** merged (2026-12-22)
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

- [x] 1. Module words (`Words` on options and sets), GCP VM level and words
- [x] 2. Schedule reader and tests
- [x] 3. Planner: schedule question, commands question, access, alerts, start, task text
- [x] 4. Launch path, setup steps and "Same as" text from one spec
- [x] 5. Panel: review rows, multi defaults, repeated warning
- [x] 6. Docs, codemap, tests, real-binary drive

## Out of scope

Transcript readers (take over), changing existing agents, the restyle (new look PR).

## Review and fixes

- Found by driving the real flow with the owner's request (2026-12-22): the VM level was missing, two near-identical new roles were offered, "Start" was off, the sandbox had no gcloud and a warning showed twice. Each is fixed above; the drive below shows the result.
- Existing tests used "monitor my VMs" / "watch my vms" as requests, which now (correctly) start the agent by default and fail on a fake host. The docker planner tests now say "check my VMs".
- One fitting role is not asked about when the request's words settled the module's questions (`agentCfg.wordsSettled`): the review shows it. Without that the owner's request would have asked a role question beside the sign-in. Existing flows (no words) still ask.
- `ongoingRe` does not include bare "every"/"each": a schedule already starts the agent, and "review every file" is not ongoing work.

### Independent review of #53 (2026-12-22), all fixed

- **Schedule is read clause by clause.** A reading is accepted silently only when the clause with the time phrase is fully understood. A negation near it ("not every 5 minutes"), a second time ("at 9am and 5pm"), a limit (until, between, except, only, "for the next ...", "once"), an interval limited to days ("every 5 minutes on weekdays": the schedule model stores days only with a time of day, so the question says it is not supported yet), an unread time word ("every other day", "every 5 minuts", "weekly", "at 9") all turn into one question that quotes the phrase. "each"/"per" no longer make an interval ("for each hour", "100 per hour" are ranges and rates, not schedules); "each 10 minutes" with a number still does. The negation default of the question is "no schedule".
- **Access line** says what is true: "may read files in its own folder and run only the commands below" (claude and byok), and for codex that its read-only sandbox can still read the host.
- **Start** is on for an accepted schedule or a verb with an object ("keep watching my VMs", "monitor the servers"); nouns ("a monitor for my desk", "the daily report"), "write a script that ..." and "fix the scheduler bug" leave it off. Only "do not start (it)", "leave it stopped" force it off. The space key on the review always toggles it.
- **Negation is per clause** (`wordHit`): "do not under any circumstances restart" is negated, "do not reboot them but read serial logs" adds serial logs. A risky set (one with a warning) is never ticked by the default or by words: the question is asked with it unticked and the user ticks it.
- **"Same as"** prints the whole task (quoted, newlines too), so the command makes the same agent; there is no `--task-file`, and no placeholder is shown.
- **Webhook** is picked only from alert words ("alert/tell/notify/message me on slack"), not from a kind merely mentioned.
- **Tests:** the review's failing cases are in the suite (`request_fuzz_test.go`), with a table of 90 sentences written from the words' meaning. The owner's exact request still asks only the sign-in question.

### Second review round (2026-12-22)

- **The leftover rule runs over the whole request.** Once one schedule phrase is accepted it is taken out; any time word left anywhere (a number with a unit, a part of the day, a day name, tomorrow, until, except, only, during, starting, "then stop", "at N", a time zone, "interval", "gap") asks. Look-backs ("in the last hour", "older than 2 hours") and a duration inside a condition ("if down for 10 minutes") are harmless. With no phrase accepted, "every/each/har" near a number or unit, a typo of "every", "in 5 minutes", "gap" or a frequency word still asks.
- **A phrase that describes something else** ("the job which runs every hour", "for every 5 minutes" inside a condition) is not a schedule: it asks when the task is ongoing, else nothing.
- **Readings added:** noon 12:00, midnight 00:00, nightly 22:00, "every half (an) hour" 30m, "every quarter hour" 15m, "hour and a half" and 1.5 hours 90m, a bare time ("every day 9pm"), day ranges ("monday to friday", "mon-fri").
- **When it asks, the plain reading is the first choice** ("Every 5m, all the time"), then no schedule, then a typed answer.
- **A follow-up that names a set with a warning** asks that set's question (unticked, warning shown) and says so. A follow-up that changes nothing says "I did not change anything", never "done". "do not run it now" and "not yet" turn start off.
- **Third round:** more leftover words (from N to N, month, year, first/last day of, holiday, skip, pause, "when it is open", a bare am/pm); "each hour", "every single minute" and "5 min interval" read as plain intervals; "after 3 failures" and "timeout of 30 seconds" are harmless.
- **The review shows the schedule first, in words** (second row, after the name): "every 5 minutes, all day, every day"; the edit box still holds the short form.
- Tests: the table has 190+ sentences.
- **Rebased on the new look (#52, d03eff5).** The schedule, session, access, commands and alerts are rows and sections of the generic review (`aireview_rows.go`); enter on a row edits it (schedule, session, commands as `module:set` lists, alerts by words such as "alert me on slack"). A set with a warning keeps it under its row. Rendered at 220x60, 120x36 and 80x24 (scratchpad ux/built/owner-review-*.png); at 80x24 the session moved to its own row after the schedule's words were cut off.

## Verification

Gates on the final code: `gofmt -l .` empty; `go vet ./...` clean for GOOS linux, windows and darwin; `make lint` ok; `go run ./tools/codemap -check` up to date; `go run ./docs/gen docs/reference` no change (no command or flag changed); `go test -race ./...` all packages ok (app 261 s, cli 78 s, tui 147 s); one timing test in `internal/transcript` (`TestRecentReadsNothingWhenTheFolderDidNotChange`, 5.3 ms against its budget) failed once while three builders shared the CPU and passed when run alone; `make e2e` all 14 sections passed. After the last small change (the ongoing-work words) only `go test ./internal/app -run 'TestPanel|TestParse|TestTask'` and the quality gates were rerun, not the whole suite.

New tests: `internal/app/request_schedule_test.go` (every phrase form, unclear ones, sessions), `internal/app/planner_fills_test.go` (a fake module with words and command sets: the owner's request end to end, unclear schedule asks, risky set asks with the default ticked, changes in words, checked edits, Execute stores the same spec, webhook named in the request, no schedule keeps the old behaviour, Docker offers only sets the sandbox can install), `internal/modules/gcp` (VM level and words, valid sets), `internal/tui/aiplan_fills_test.go` (review rows, a warning shown once).

Real binary, `tmux -L test-52`, 220x60, temp identity, cache, config and HOME, fakecloud for GCP, two gcloud configurations, a fake `claude` that answers the planner and, as the managed agent, calls `run_command` through the agent's real MCP server, a fake `gcloud`, and a fake `docker` that answers the checks and starts the container command (`agentctl agent-run`) in a private mount namespace with the real mounts, env file and user (a test double, not a security boundary). The owner's exact request: "assign it to a agent, work of that agent would be to keep on monitor health of my VMs every 5 mins in prateek-devbox, use claude code cli for it." The only question was the Claude sign-in:

```
│ ai  I will set up an agent that checks your VMs.
│ Agent  How should the agent sign in?
│ ▌ ● With my Claude subscription  opens your browser once, to make a token for agents: claude setup-token
│   ○ With an Anthropic API key  paste it here; billed per use
```

The review after the token was pasted (right pane, trimmed to the new parts):

```
Review: deploy vm-monitor
Agent
▌ name         vm-monitor
  agent        Claude Code (CLI)
  runs in      Docker container
  instructions Check the health of every VM in prateek-devbox: state, status checks
               and recent failed operations. Read only. Use the run_command tool to
               run commands: it runs only the commands you were given.
  schedule     every 5 min
               fresh session each run, with the last result
               the first run is when it starts
  access       may run only the commands below, nothing else
  sign-in      your Claude subscription (counts against your plan)
GCP  prateek-devbox
  signed in    your gcloud, configuration default
Roles
  + gcp-prateek-devbox-vm-viewer  new  GCP prateek-devbox · roles/compute.viewer
      ! roles/compute.viewer: sensitive: viewer roles can read data as well as metadata
Commands it may run
  GCP: Read VM status
    gcloud compute instances list  [--project --format --filter --limit --sort-by --zones]
    gcloud compute instances describe ARG  [--project --format --zone]
    gcloud compute operations list  [--project --format --filter --limit --sort-by --zones]
Alerts
  your defaults from Settings
  ok           transcript only
  warning      chat
  alert        chat
When you press ctrl+s
  1  Connect GCP prateek-devbox with your gcloud
  2  Set up the agent's sandbox: Claude Code, gcloud
  3  Let containers on this machine reach agentctl (port 7443)
  4  Create the gcp role gcp-prateek-devbox-vm-viewer
  5  Create agent vm-monitor
  6  Give vm-monitor the role gcp-prateek-devbox-vm-viewer
  7  Start vm-monitor
```

The warning appears once. ctrl+s, the warning accepted, then the final card:

```
│  Created vm-monitor
│    ✓ Connect GCP prateek-devbox with your gcloud
│    ✓ Set up the agent's sandbox: Claude Code, gcloud
│    ✓ Let containers on this machine reach agentctl (port 7443)
│    ✓ Create the gcp role gcp-prateek-devbox-vm-viewer
│    ✓ Create agent vm-monitor
│    ✓ Give vm-monitor the role gcp-prateek-devbox-vm-viewer
│    ✓ Start vm-monitor
│  It was started: press enter on it to see it.
```

`agentctl agent show vm-monitor`: `Managed    access read, schedule every 5 min, session fresh, commands gcp:read-vms` and `Alerts     alert: chat; warning: chat; ok: transcript only; remind 6h`; the role grants `roles/compute.viewer`; the image build line was for `Claude Code, gcloud`. The agent list: `vm-monitor  claude-code  ● running  now · ok`, "Next run in 4 min".

The first scheduled run happened at start, inside the fake container, by the real supervisor: `agentctl agent runs vm-monitor` printed `20261222T112707Z-0ad56f  schedule  12-22 11:27  ok  0s  -  Checked the VMs: [{"name":"web-1","status":"RUNNING"},...`. The transcript (`agent transcript`) holds the prompt (the task, then "End your reply with one line, exactly one of: LEVEL: ok, LEVEL: warning, LEVEL: alert." once), `tool mcp__agentctl__run_command  gcloud compute instances list --format=json` with its output, and the reply ending `LEVEL: ok`. The fake gcloud's own log, from inside the container: `compute instances list --format=json` and `run project=prateek-devbox token=ya29.fak` (the agent's own service-account token through `CLOUDSDK_AUTH_ACCESS_TOKEN_FILE`, not the operator's).

Second pass in the same workspace (the role now exists), then a change in words on the review (esc back to the chat first): the role question offered `Use gcp-prateek-devbox-vm-viewer  existing` and `Create gcp-prateek-devbox-vm-viewer-2  new`, no near copy. "every 10 minutes instead, do not start it, and also let it read serial logs" gave `schedule every 10 min`, a second commands block `GCP: Read serial console logs  gcloud compute instances get-serial-port-output ARG ...`, the warning line `! GCP: Read serial console logs: can show secrets`, and `3  Start vm-monitor  (off · space to toggle)`. "alert me on slack too" added under Alerts: "You asked for slack alerts but no slack webhook is set up yet: add one in Settings, or run `agentctl alert webhook add NAME --kind slack`, then `agentctl agent alerts vm-monitor --alert chat,NAME`." and did not block. The two runs of the first drive that failed were a harness fault (the fake could not write its log as the container user) and are not part of the final record.

Not verified: a real model (it may leave out the runtime, which asks the runtime question as before; and it may not copy the schedule phrase, which does not matter because the code reads the whole request), a real gcloud or Docker (the container was a mount-namespace double), a real Claude sign-in, macOS and Windows runs, a Slack webhook that exists (covered by a unit test only), the second request's "keep one session" in the real binary (unit test only).

## Deviations

- **LEVEL is told once, by the supervisor.** The brief asks that the task tells the agent to end with the LEVEL line when it has a schedule. `agentrun.schedulePrompt` already appends exactly that to every scheduled run, so the planner drops a sentence of the drafted task that mentions `LEVEL:` and the review says nothing about it (the transcript shows it once). The task gets one sentence telling it to use `run_command`.
- **No question for "monitor" without a frequency.** A request that only says "watch my machines" (no timetable words) gets no schedule and no schedule question: asking there changed too many existing flows and the brief names unclear timetables, not missing ones. "regularly", "periodically", "twice an hour", "daily" with no time and out-of-range values do ask.
- **A single fitting role is not asked about** when the request's words settled the module's questions (see Review).
- **Docker filter only for Docker.** A local agent is offered every set (its programs come from the machine); a Docker agent only sets whose tools have a sandbox recipe.
- **Presets are not offered beside a built role**, which also removes the existing `gcp-viewer` preset from the role list when a role can be built from the answers.
- **Alerts have no edit key**; the rows are shown, and a webhook is added from words only (`alert me on <kind or name>`). The CLI line for it is `agent alerts`, run after `launch --no-start`.
- **First run at start** holds for interval schedules with no earlier run; a daily time waits for its time (the review says which).

## Follow-ups

Take-over of an old agent's transcripts; editing an existing agent from the panel; an alert edit key on the review.
