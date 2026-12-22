# TUI

Run `agentctl` with no arguments in a terminal, or `agentctl tui`, to open the interactive view. Anything you can do here you can also do with commands.

Press `?` anywhere for the key list, `q` to go back, and `ctrl+c` to quit.

## The look

One type system, lots of space, nothing shouting. The chrome is neutral and colour lives only where it means something. The terminal background is never painted: backgrounds mark only the selected row, pills, keycaps and input fields.

```
  ◆ agentctl   acme    Agents   Roles   Audit   Settings                        ● serve on   prateek
────────────────────────────────────────────────────────────────────────────────────────────────────
  Agents   3 · 1 running

  Name         Kind         Status     Activity  Runtime  Modules     Roles
▌ reviewer     claude-code  ● running  -         docker   aws,github  2
  triage-bot   codex        ○ stopped  -         local    -           0
  nightly-etl  custom       ✕ exited   -         docker   gcp         1

  ✓ Started reviewer.
────────────────────────────────────────────────────────────────────────────────────────────────────
  enter  open   n  new   s  start   x  stop   /  filter   ?  all keys
```

- **Top bar.** `◆ agentctl`, the workspace, the main screens as tabs (Agents, Roles, Audit, Settings), serve status and your name, then a hairline. The active tab is a pill. A deeper screen keeps the nearest tab active and adds a muted crumb (`› reviewer`). Narrow terminals drop the user, then the crumb, then the inactive tabs; the serve status stays.
- **Body.** A 2-cell gutter, a bold title with a muted summary, a blank line, then the content.
- **Tables.** One renderer for every table: faint header, the selected row as a full-width bar with a `▌` edge in the accent colour (there is no `>` cursor). Status cells are glyph plus word, never colour alone: `● running`, `○ created`, `◐ starting`, `✕ exited`.
- **Empty states.** Centred: a bold line, a muted sentence and a keycap for the action.
- **Status line** (above the footer): `✓` and the text for a success, `✕ error:` and the text for an error, a spinner while busy.
- **Footer.** A hairline and key hints as keycaps, most important first. It shows as many as fit, never cuts one mid-word, and `? all keys` is always last.
- **Help** (`?`): a card with two columns of keys; `↑` `↓` `pgup` `pgdown` scroll it (`↑ more` and `↓ more` mark the cut), any other key closes it, `j` and `k` included.
- **ASCII glyphs**: set `AGENTCTL_ASCII=1` (it is also used with `NO_COLOR`-style Ascii terminals and on a Windows console whose code page is not 65001) to draw `*` `o` `x` `~` for the status dots and `+-|` for borders.
- **Cards** (forms, confirmations, help, the palette): centred, at most 76 cells wide, a rounded border in the line colour, a bold title (red for a destructive confirmation), muted hints. In forms the focused label has a `▌` in the accent colour and the inputs sit on a raised background.

The colours are a fixed set of tokens in `internal/tui/styles.go` (light and dark variants, picked by the terminal): ink, muted, faint, line, surface, select, accent, ok, warn and bad. A test fails if a hex colour appears anywhere else in the package.

## Motion

Short, eased, and only while something changes. Everything uses one curve, `cubic-bezier(.2, .8, .2, 1)`, and runs at 30 fps. All durations are constants at the top of `internal/tui/anim.go`. When nothing moves there are no ticks at all, apart from the slow breathing of the dot of a running agent.

| What | Motion |
|---|---|
| Screen enter | Rows fade in, each 30ms after the one above (the first 12 rows), 350ms each. Plays on every screen switch. At startup the top bar fades in first (300ms), then the rows. |
| Tab pill | On switching between main screens the pill slides from the old tab to the new one over 380ms; the label inside the pill is always the bright one (the text colours swap when the pill passes the midpoint). |
| Selection bar | The new row's bar and the old one's cross-fade over 200ms. The `▌` edge moves at once, so holding `↓` never lags. |
| Cards | Open over 320ms: a fade, a rise (two rows lower, then one, then in place) and the content behind dims to 25%. Closing fades out over 160ms while the backdrop brightens; a key during the close finishes it at once. |
| Status line | A success fades in (250ms), stays for 4 seconds, fades out (500ms) and clears. An error appears at once and stays until the next action. |
| Running dot | The `●` of a running agent breathes on a 2.4 second period, sinking 55% toward the background (the word does not). |
| Spinner | Braille dots in the accent colour, for busy states. |

Keys are never delayed: a key during an animation applies at once and the animation re-targets or jumps to its end.

Fades need a truecolor terminal. On 256-colour, ASCII or `NO_COLOR` terminals every frame is the settled one (the spinner still spins). Turn the animations off with `AGENTCTL_NO_ANIMATION=1`, or in the workspace with `agentctl config set tui.animations off` (also in Settings, General); `on` brings them back.

To look at the screens and every animation frame without a terminal: `go run ./tools/tuishots -out DIR` writes the settled screens as ANSI files (`NAME-120x36.ansi`, `NAME-80x24.ansi`), and with `-frames` one file per 33ms of every animation under `DIR/anim-NAME/`. It uses made-up data, so it needs no real workspace.

## First run

Outside a workspace, in a terminal, the TUI opens a welcome screen instead of exiting. (Without a terminal, `agentctl` still prints its help and `agentctl tui` still says `run agentctl init`.)

1. **Welcome.** Two lines on what agentctl is, then `enter` creates a workspace in the current folder and `p` in another one. A form asks for the folder, the workspace name, your name in the team list, the default runtime (`local` or `docker`) and the default image (docker only). It does what `agentctl init` does: creates your identity if missing, then `agentctl.yaml` and `state.age`.
2. **Created.** It shows where your identity lives and warns you to back it up: it decrypts every workspace you belong to, and nobody can recover it for you. Never commit it.
3. **Next steps.** A checklist: connect a module and add an API key (both open [Settings](#settings)), launch an agent (opens the [launch form](#launch)); the last row goes to the agents screen.

If the folder holds a workspace but this machine has no identity, the wizard offers to create one and then shows the not-a-member screen. If the identity exists but is not one of the workspace's keys (a teammate's workspace), the TUI opens the same screen. It shows your public key and the command for a teammate: `agentctl team add <you> <key>`. Once they commit the change and you pull it, `r` (or the 3 second refresh) lets you in.

## Serve

Chat and heartbeats need `agentctl serve`. When the TUI starts and no serve runs for the workspace, it starts the control server inside its own process and shows the state at the right of the top bar: `● serve on` (the built-in one, or another process: the pid is in the screen state) or `○ serve off`. The per-machine listener settings (`control.listen` in `.agentctl/control.json`) apply as for `agentctl serve`. The TUI never writes to the terminal behind your back: stray warnings go to `.agentctl/tui.log` (and show on the status line), and a serve that cannot start shows its reason on the status line.

When you quit and agents are running, the TUI asks: `s` stops the built-in serve, `k` keeps it running in the background, `c` cancels. Keeping it starts a detached `agentctl serve --wait-lock` (its own session, log in `.agentctl/serve.log`). serve takes the serve lock before it binds the socket or the `control.listen` port, so the new process simply waits while the built-in server still holds them. Once it is alive the TUI stops the built-in server, which frees the lock, the socket and the port, and waits until the new server answers on the socket (and the port); the gap is a few tens of milliseconds, and if the new server never comes up the TUI says so and points at `serve.log`. Stop it with `kill <pid>` (the TUI prints the pid). `ctrl+c` quits at once without the question and stops serve (under the `background` policy it keeps it).

A second TUI on the same workspace shows `● serve on` too (it sees another process running serve); every 3 seconds it re-checks and starts the built-in serve itself if nothing runs any more (policy `auto` or `background`). No serve starts in a workspace your identity cannot read. The status check dials the socket and never takes the serve lock. The pid is shown only if that process is alive and has the start time serve recorded (Linux; elsewhere liveness only). On Windows the lock is a real `LockFileEx` lock, like `flock` on Unix.

While the TUI runs, file descriptor 2 itself points at `.agentctl/tui.log` (Unix `dup`, Windows `SetStdHandle`), so Go runtime panics and child processes cannot paint over the screen either; it is restored on exit and on a panic. The first-run wizard logs to the null device until the workspace exists, then switches to its `tui.log`.

Set the default with `agentctl config set tui.serve auto|off|background`:

| Policy | Start | Quit with agents running |
|---|---|---|
| `auto` (default) | built-in serve if none runs | ask |
| `background` | same | keep it running in the background, no question |
| `off` | never | just quit |

## Screens and the registry

Every screen registers itself; `internal/tui/tui.go` only dispatches. A screen implements `Screen` (title, init, update, view, open keys, help rows) in its own file and calls `register()` from `init()`. Keys that open it from the agents screen, its `?` rows and its message handlers come from the same value. The first-run screens (`welcome`, `next steps`, `not a member`) are registered this way too, and the checklist is a registry of its own (`registerChecklist`): an item turns on when the screen it points at is registered. See [for-agents.md](for-agents.md#add-a-tui-screen).

Agent detail also lists the module command sets of a managed agent (the sets and the exact commands it may run through `run_command`); change them with `agentctl agent commands`, at its next start.

## Keys that mean the same everywhere

`n` new, `enter` open, `d` delete (always asks, and the button says what will happen), `e` edit (on agent detail `e` enrolls a remote agent), `s` set or start, `/` filter (on the agents screen `/` asks the AI and `f` filters), `r` refresh, `esc` back, `?` all keys. On a list screen the footer shows the common keys first; rarer ones are under `?`. Role words are plain: you give a role to an agent (`b`) and remove it (`u`); the CLI calls these `bind` and `unbind`.

## Agents

The first screen lists every agent with its kind, status, activity, runtime, modules and number of roles. The activity column (`working 2m ago`, `silent 15m`, `-`) comes from [clock-in](clock-in.md) heartbeats. Statuses and activity refresh every 3 seconds: a running agent is a green `●`, stopped and created are a faint `○`, exited a red `✕`.

| Key | Action |
|---|---|
| `↑` `↓` or `j` `k` | move |
| `g` / `G` or `home` / `end` | first / last agent |
| `enter` | open the agent |
| `n` | new agent (the two-step [launch](#launch) wizard: agent, modules and instructions, then roles per module) |
| `s` / `x` | start / stop the agent |
| `d` | delete the agent |
| `f` | filter by name (`esc` clears) |
| `tab` or `/` | focus the [AI panel](#ai-panel) |
| `r` | refresh now |
| `R` | roles screen |
| `c` | permission catalogue (`enter` there adds the highlighted permission to a role) |
| `a` | audit log |
| `S` | [settings](#settings) |
| `L` | [launch](#launch) a managed agent (same form as `n`) |
| `A` | focus the [AI panel](#ai-panel) (same as `tab`) |
| `q` | quit |

Deleting asks every time. If the agent has cloud resources, the dialog shows the plan for each role and offers `d` delete the agent and its cloud resources, `k` delete the agent and keep the resources as orphans, or `c` cancel; the cursor starts on cancel. An agent with nothing in the cloud gets a plain `y` / `n`.

## Settings

`S` on the agents screen opens a menu of four sections; `enter` opens one, `esc` goes back. Every section calls the same functions as the matching command, so the two cannot disagree.

| Section | What it does | Same as |
|---|---|---|
| Modules | Lists the built-in modules and installed plugins with the number of **connections** and the **default on this machine** (★; "no connections" for a module that has none). `enter` on a module with connections opens its page (below); `e` (or `enter` on a module without connections) opens a form with one field per config key of that module (taken from the module's own info: the keys and examples `agentctl module info` prints, so plugins work too; required keys are marked, an empty value removes a key, lists and maps are YAML). Saving writes `agentctl.yaml`, then runs the module's check and shows it under the list: green `ok`, or red with a `fix:` hint. `c` re-runs the check. An untrusted plugin is not run: trust it first. | `config set modules.NAME.KEY`, `module info`, `doctor` |
| Provider API keys | `anthropic`, `openai`, `openrouter` as `set` or `not set`. `s` stores a key in a masked field, `d` deletes one after a confirmation. A key is never shown, logged or echoed, before or after saving. | `provider set`, `list`, `remove` |
| Network listener | `control.listen`, TLS hosts, your own certificate, key and CA paths (per machine, `.agentctl/control.json`), and the CA fingerprint remote machines pin. `serve` binds the port when it starts, so after a change the TUI offers to restart the built-in serve (`y`); with a separate `agentctl serve` it tells you to restart that. | `config set control.*`, `doctor` |
| General | `runtime.default`, `runtime.docker_image`, `runtime.container_user`, `clock_in.interval`, `clock_in.token_grace`, `tui.serve`, `tui.animations`. | `config set` |

### Module page and connect

The page of a module with connections shows **Connections** above the module-wide settings: `★` marks the default on this machine, `enter` makes the selected one the default, `c` connects (the last row does too), `d` disconnects after a confirmation (refused while a role uses it), `e` edits the module settings, `r` re-checks the selected connection with the module's own check and shows `✓` or `✗` with a time (nothing is changed). Connect shows what the module found on this machine as its own screen: `space` ticks, `enter` goes on; a candidate that runs a program or a login asks for a yes first; then each connection gets a name; the module checks every pick before anything is written, and a failed check shows its reason in the form. The module can also offer a manual form (for AWS, an account managed through an admin role). The AI panel's header lists the defaults it uses ("uses ★ AWS prod").

## Launch

`n` or `L` on the agents screen (also the palette entries "Agent: new" and launch, and the "launch an agent" step of the first-run checklist) opens a two-step wizard. Step 1 asks what the agent is; step 2 asks what it may do, per module, from the roles you already have.

**Step 1: New agent**

```
╭──────────────────────────────────────────────────────────────────────────╮
│  New agent                                                               │
│                                                                          │
│    name        *  claude-code-1                                          │
│    agent          ‹ Claude Code (CLI) ›                                  │
│    runs in        ‹ Docker container (recommended) ›                     │
│  ▌ modules       [x] AWS  [ ] GCP (not set up)  [x] GitHub               │
│                  [ ] Kubernetes (not set up)                             │
│    instructions   e.g. Review open PRs in acme/api and list risks        │
╰──────────────────────────────────────────────────────────────────────────╯
```

- **name**: filled in as `claude-code-1`, `claude-api-1`, `codex-1`, `openai-1` or `openrouter-1` (the first free number); edit it if you like. It follows the agent you pick until you change it yourself.
- **agent** (`←` `→`): `Claude Code (CLI)` (uses your Claude login, or a stored Anthropic key), `Claude API (Anthropic key)`, `Codex (CLI)`, `OpenAI API`, `OpenRouter API`, or `Custom program…`, which opens the full form described under [Forms](#forms) for your own script (no roles are asked there; bind them from the agent screen). A hint under the form says what the focused choice does.
- **runs in**: `Docker container (recommended)` or `This machine`. The image is chosen for you and built on its own the first time (a progress line shows where it is; `esc` stops it), or `runtime.docker_image` for the API-key agents (only `This machine` is offered if that is empty). Docker needs the network listener: without one the form offers to enable it (the docker bridge address on port 7443 where possible, else every interface with a firewall warning) or to open the Network settings.
- **model**: only for the API-key agents, pre-filled (`claude-opus-5-5` for Anthropic, `gpt-5` for OpenAI, `openai/gpt-5` for OpenRouter) and editable. It is remembered per provider: switching providers never carries a model typed for another one.
- **modules** (`←` `→` move, `space` ticks): the modules of this workspace, AWS, GCP, GitHub and Kubernetes first, then trusted plugins. A module that is not configured is dimmed and says `(not set up)`; `space` on it offers to open Settings instead of ticking it. Tick none for an agent with no cloud access.
- **instructions**: optional; stored as the agent's task, the first instruction, run once when it first starts.

`enter` on the last field or `ctrl+s` creates the agent when no module is ticked, and otherwise goes to step 2. The card changes with the same open animation as any card (settled when animations are off).

**Step 2: Permissions for NAME**

One section per ticked module. Each lists, as checkboxes (several are fine):

- the roles that already exist for the module, those bound to other agents first, each with its description or a one-line summary of its spec;
- the module's presets by plain name (`AWS: read everything`, `AWS: view settings only`, `GCP: viewer`, `GitHub: read repositories`, `Kubernetes: view a namespace`; CLI ids `aws-read-all`, `aws-view-only`, `gcp-viewer`, `github-read-contents`, `k8s-view`), marked `preset: creates role ID`; ticking one creates its role when the agent is created, or reuses an identical one;
- `+ New role…`, which opens role creation for the module; when the role is saved you are back here with it ticked (cancelling comes back too).

A note under each section says what the ticked roles allow, with the warnings of the presets (ReadOnlyAccess can read data: S3 objects, Lambda environment variables, SSM parameters and more). The faint lines under the card explain the highlighted row. Ticking `GitHub: read repositories` or `Kubernetes: view a namespace` adds a row under it for the repositories (required) or the namespace (default `default`).

Keys: `↑` `↓` move, `space` (or `enter`) toggles, `tab` / `shift+tab` jump between sections, `ctrl+s` creates the agent, `esc` goes back to step 1 with everything kept. The card scrolls with `↑ more` and `↓ more` markers on small terminals (it fits 80x24). Creating shows the plan for each role first ("Give role X to NAME", as with `agentctl bind`) and gives every ticked role. If one fails or is declined, the wizard closes with a result saying what was created, which role failed and why, and to give the missing roles from the agent's page (`b`); the agent is kept. Walkthrough: [Codex in Docker with AWS read-only](managed-agents.md#codex-in-docker-with-aws-read-only-from-the-tui).

The agent's tool access is `edit` and its folder is a private one; for `read` or `full` access or your own folder use `agentctl launch --access ... --workdir ...`.

If the agent needs a provider key (the API-key agents, or any agent in Docker) and none is stored, a masked field asks for it first and then the launch goes on. Submitting runs the same function as `agentctl launch` (`app.Launch`), then opens the new agent. If a step after creation fails (for example a declined plan), the agent is kept and the form names the command to finish with.

## Agent detail

A header with the status and id, kind, runtime and who created it, plus the last heartbeat (state and task) when the agent has clocked in. The first thing under it is the access line: `Access: 2 roles in aws, github`, or `No access yet` with the key to fix it. Then the roles, grouped by module (tabs filter by module when there are several), one line per role: its name and what it grants, loaded live from the providers (a spinner shows while they load; errors appear inline). The selected role also shows who gave it and when.

| Key | Action |
|---|---|
| `tab` / `shift+tab` or `→` / `←` | switch module tab |
| `↑` `↓` | select a role |
| `b` | give a role: pick one of the roles the agent doesn't have, see the plan, then `y` to apply or `n` to cancel |
| `u` | remove the selected role from the agent: `d` also delete its cloud resources, `k` keep them as orphans, `c` cancel |
| `t` | runs and transcripts of a managed agent (see below) |
| `a` | the agent's alert rules (see [alerts](alerts.md)) |
| `c` | chat with the agent: history, a text input (`enter` sends, `esc` closes), replies appear live; needs `agentctl serve`, see [chat](chat.md) |
| `s` / `x` | start / stop |
| `ctrl+t` (list), `T` (agent page) | take over from a stopped or down agent: review, then ctrl+s creates the new agent |
| `space` | keep running on or off for a managed agent: the row shows restarts, what is wrong and what to do |
| `r` | reload permissions |
| `esc` | back to agents |

## Alerts

A scheduled agent that has something to report shows `● 2 new` in an `Alerts` column of the agents list (`●` and the count only in a narrow list) and `· N alerts` in the title. `m` clears the mark of the selected agent; opening its runs with `t` does too. Under the list, when at least 5 agents still fit, the selected agent's last run, where the message went and when it runs next. A failing webhook shows as `!` (`! webhook` when it is the only thing). An agent whose cloud access cannot be renewed shows `· needs sign-in` after its status (a `!` in a narrow list, with the words under the list). Settings › Alerts sets the defaults (`space` toggles chat, `←/→` picks a webhook or the reminder interval) and the webhooks (`a` add, `t` test, `d` remove, both after a confirmation; the URL is typed masked and never shown again). `a` on an agent's page opens its own rules, with a `From` column (agent, defaults or built-in) and `i` to follow the defaults again. See [alerts](alerts.md).

## Runs and transcripts

On the agents list, when some agent has a schedule, a list with room (120 columns or more for the list itself) shows `Schedule` and `Last run`. A narrower list, which is the default 120-column terminal with the AI panel open, drops Modules and Roles and shows one compact `Last run` column instead: `2m ago · alert`, `—` for an agent with no run, `paused` when its schedule is paused. `t` on an agent (list or detail) opens its **Runs** screen: the schedule line (`every 5 min · fresh session + last result · next run 14:15`), then one row per run with time (UTC), level, duration, tokens and a one-line result. `enter` opens the transcript, `p` pauses or resumes the schedule, `r` asks for a run now, `d` deletes this run or all runs after a confirmation, `esc` goes back.

The transcript viewer shows prompt, tool calls with their output (long results folded at 20 lines; `agentctl agent transcript` prints all), denied calls and the reply, with the LEVEL line coloured. `↑`/`↓`, `pgup`/`pgdn`, `g`/`G` scroll, `[` and `]` go to the previous and next run, `/` searches (`n`/`N` next and previous match, `esc` clears). Control characters are shown escaped. Only managed agents have runs. See [Transcripts](managed-agents.md#transcripts).

## Roles

All roles with their module and the agents bound to them. `enter` shows the agents bound to the role (with their expiry) and its spec as YAML, `n` creates a role, `w` asks for a permission and shows which roles grant it and which agents hold them (`↑` `↓` scroll, `esc` closes; same as `agentctl who`), `g` [designs a role with AI](role-designer.md), `esc` goes back.

`n` first asks for a module (a list: `↑` `↓`, `pgup`, `pgdown`, `home`, `end`, `enter` or the number; the numbers 1 to 9 always pick the first nine entries, wherever the list is scrolled; plugins you have not trusted are left out), then opens a form with the role's name, a description and one field per spec key of that module. The hint under the field shows its type, whether it is required and what it does; the greyed placeholder is an example. On a short terminal the form scrolls with the focused field, and an error always shows at the top. `ctrl+c` quits the TUI from a form too, without saving it.

## Forms

`n` on the agents and roles screens opens a form. While it is open every key goes to the form, so `q` and `?` are typed into the field.

| Key | Action |
|---|---|
| `tab` / `↓` | next field |
| `shift+tab` / `↑` | previous field |
| `←` / `→` | change the value of a choice field such as `< local >` |
| `enter` | next field; on the last field it saves |
| `ctrl+s` | save |
| `esc` | cancel and close the form |

Fields marked `*` are required. If saving fails, the error shows in red under the fields and the form stays open with everything you typed, so you can fix it and save again.

Custom program (the last choice of the new-agent form; it shows today's full form): name, runtime (`default` uses the runtime from `agentctl.yaml`, or `local`, `docker`, `none`), command, image (docker only), workdir, kind (default `custom`) and description. The command is split on spaces; single and double quotes keep words together. For anything fancier, such as environment variables or labels, use `agentctl agent create`. After saving, the new agent is selected; press `enter`, then `b` to bind a role.

New role (`n` on the roles screen, and from the new-agent flow): a guided form with plain labels ("Managed policies", "Session length"), the field's description as the hint and an example as the placeholder. Required fields come first; rarely needed ones (raw statements, session length, token lifetime) are folded under `Advanced ▸` (`enter` opens it). Lists take items separated by commas, or one per line when pasted. Maps and rules are YAML or JSON. Empty fields are left out. Fields marked `▾` have a picker: press `space` (or `enter` on an empty field) to see choices from the cloud, type to filter, `enter` to pick, or choose "Other…" to type your own. For AWS `Account` the list has the accounts in `modules.aws.accounts` first (`prod 111111111111`, `configured`), then the profiles of your local AWS files (`AWS_CONFIG_FILE`, `AWS_SHARED_CREDENTIALS_FILE`, else `~/.aws`). Opening the list never runs a profile's credentials command: a profile's account is read from `sso_account_id` (first) or `role_arn`, or looked up through STS only for profiles that are plain static keys in the credentials file. Every other profile shows as `profile NAME · account unknown, looked up when picked`, and picking it first asks "Look up the account for profile NAME? This runs its credential_process / SSO login." Picking a profile that is not in `modules.aws.accounts` asks "Add account sandbox (444444444444) to AWS settings, managed with profile sandbox?"; yes saves it (like `config set`) and fills the field with its name. Secret values of a profile are never read. GCP `Project` offers the configured project. If the cloud does not answer in 5 seconds or refuses, the hint says why and you type the value.

AI help: with no AI configured the form says "Set up an AI to help write this role" (`ctrl+a` asks for an Anthropic key, then returns to the form with your values kept; the claude CLI also counts). With one configured the form has a chat panel (right side from 110 columns, under the fields when narrower). `ctrl+a` or `tab` past the last field moves into it. Say what you need, for example "read-only to bucket logs-prod in prod": the first message shows what will be sent (`tab` shows it all, `enter` sends), then the form fields are filled, flash briefly and keep a faint `✓ AI` until you edit them, and a review line under the fields shows the designer's verdict. Follow-ups refine the current values. `esc` cancels a request in flight. The role designer's safety review (see [role-designer.md](role-designer.md)) runs when you save a role the AI proposed: errors block it, warnings need a second `ctrl+s`. Before saving, the permissions in the spec are checked against the module's catalogue (for up to 20 seconds). If some are unknown, the form lists them with suggestions, such as `unknown permission "s3:GetObjct" (did you mean s3:GetObject?)`. Fix them, or press `ctrl+s` again without changing anything to save anyway. If the catalogue can't be loaded, the role is saved and the message shows a warning. Bind the role from an agent's detail screen with `b`.

## Catalogue

Pick a module with `↑` `↓` and `enter`. The full permission list loads once (from the cache if there is one), and then you type to filter it live. Every word you type must appear in the permission's id, kind, title or description. The header shows how many entries match. `↑` `↓`, `pgup` and `pgdown` scroll; `esc` clears the search, and pressing it again goes back to the module list.

`enter` on a permission opens a list of the existing roles of that module (`↑` `↓`, `enter` or the number, `esc` cancels). Choosing one adds the permission to the role, like `agentctl role add`, and shows `Added s3:GetObject to s3-reader: run sync to apply to 2 bound agent(s)`. If the module has no roles yet it says so; press `n` on the roles screen to create one.

## Command palette

`:` or `ctrl+p` (when no text input, form or modal has focus) opens a list of every action by name. Type to filter: each letter must appear in order, so `rotk` finds "Agent: rotate control token". `↑` `↓` move, `enter` runs the action, `esc` closes. Each row shows the key that does the same thing from its screen, or `palette` when the palette is the only way. Actions that act on an agent use the selected agent on the agents screen, the open agent on the detail screen, and otherwise ask which one.

## Everything the CLI does

| Screen | Key (agents screen) | What it does | CLI |
|---|---|---|---|
| Team | `T` | members, your name and public key to send to a teammate; `n` add (name, key), `d` remove (confirm; removing yourself asks you to type your name, and is refused if you are the last member) | `team list/add/remove`, `whoami` |
| Secrets | `K` | names only; `n` new and `s` replace (masked field, never shown again), `d` delete (confirm) | `secret list/set/remove` |
| Doctor | `H` | every check with its fix hint | `doctor` |
| Sync | `Y` | drift of every binding; `a` apply one (shows the plan, confirm); `e` remove expired bindings (confirm) | `sync`, `sync --check`, `expire` |
| Orphans | `O` | kept cloud resources; `p` purge (confirm) | `orphan list/purge` |
| Plugins | `I` | workspace plugins with path and sha256; `t` trust (confirm; refused if the file changed) | `module trust` |
| Roles | `R` | `e` add and remove permissions (checked against the catalogue), `d` delete (confirm), `b` give the role to an agent | `role add/remove/delete`, `bind` |

Palette only: rotate an agent's control token, revoke its access (confirm), show its logs, write its credential files (the folder is shown, never the values), list its unused permissions, refresh every running agent.

Not in the TUI, on purpose: `run` and `creds` without `--write` (they put live credentials in a child process or on the screen), `role update` from a file, and the commands that run inside an agent (`heartbeat`, `inbox`, `reply`, `join`, `agent-run`). Settings, providers and launch are in the settings screens (#25). The full table is in `docs/plans/0026-tui-cli-parity.md`.

## Audit

The audit log, newest entry first. `↑` `↓` scroll, `r` reloads, `esc` goes back. `/` (or `f`) filters by agent, action (part of the name, such as `bind` or `secret.`), time (`since`, a duration like `24h`) and the last N matches, like `agentctl audit --agent --limit`; `x` clears the filter.

## AI panel

The agents screen has an AI panel on the right (from 110 columns wide it takes half the width; below the list when narrower; one input line on a short terminal). `tab`, `/` or `A` focuses it; with the focus, letters are text and never fire list keys. `tab` or `esc` (when it is not waiting) goes back to the list; `esc` while it waits cancels the request.

- **Modules and accounts.** The line under the panel title always lists the modules (`● GCP prateek-devbox` on, `○ GitHub` off) and the account each uses, also when none is set up, with `ctrl+g modules`. `ctrl+g` opens the module store over the conversation (esc returns to it as it was); Settings › Modules shows the same component. Per module: `space` on or off (per machine, kept in `modules.json` beside `defaults.json`, never in `agentctl.yaml`), `→` its accounts (connected ones and the ones the module found on this machine), `enter` uses an account (a found one is connected first; the module may ask one more thing, such as a project). Looking for accounts runs in the background (the header says "looking for accounts" only the first time; `r` looks again); a module with several accounts and none selected shows "pick an account", and one with none found says what to run. A module that is off is not offered to the AI and gets no new roles (checked again when the plan runs, in `role create` and in the role designer); agents that already use it keep working. A workspace plugin turns on only after it is trusted (Settings › Plugins).
- **Which account.** A plan that needs an account found on this machine lists "Connect GCP name with your gcloud" as step 1, before anything is created, and the review names project, sign-in and identity. The panel asks "Which project?" only when the request names none and several fit. When the request names an account that is not the selected one it asks: this agent only, select it from now on, or keep the selected one. A name that matches nothing lists what exists. An expired sign-in stops the plan with the module's fix command (enter runs it here, r tries again).
- **Size.** From 100 columns the list gets 30% and the assistant 70% (a width you saved stays), the list never under 34 columns and the assistant never under 40. Below 100 columns one pane shows at a time and `tab` switches. With no agents the assistant takes the full width until the first agent exists. `ctrl+←` / `ctrl+→` change the split in 10% steps (30% to 80%), with the focus on the list or the panel, also while typing. `ctrl+o` toggles full width (the list is hidden) and back; `esc` or `tab` also leave full width. The pane header shows the size (`70%  ctrl+←/→`, or `full width  ctrl+o back to split`). The percentage is remembered per machine in `tui.json` in the user cache folder (`AGENTCTL_CACHE_DIR`, else the OS cache folder under `agentctl`), never in `agentctl.yaml`.
- **Command output.** Output of assistant steps is never word-wrapped: each line keeps its spacing and is cut at the panel edge with `…`. At most 8 lines show, then `+N lines · v view all`. At an assistant step prompt, `v` opens the newest output full screen: `↑`/`↓`, `pgup`/`pgdn` and `←`/`→` (sideways) scroll, `esc` goes back. `v` only works at the step prompt, never while you type, so letters in the input always stay text.
- **Ask.** Type a request and `enter`. On the empty panel, `↑`/`↓` or `1`-`3` pick an example and `enter` sends it. The first request of a conversation shows what will be sent (`tab` shows all of it) and waits for `enter`.
- **Questions** come as choices: `↑`/`↓` move, `enter` or `1`-`9` answer, `Other…` opens a text field, `space` ticks in a multiple choice. Typed text in the input is sent as your own message. `pgup`/`pgdn` scroll the conversation.
- **Review.** When the plan is ready the assistant pane shows it as sections (the agent, each account, the roles, the steps), each fact once and in plain words. `enter` edits the focused field (`↑`/`↓` move), `ctrl+t` changes the sign-in, `space` turns "start" on or off (off by default; with text typed it is a space), `ctrl+l` shows the equivalent command line, `ctrl+s` creates everything at once (off while there are errors), `esc` goes back to the chat. The input bar stays under the review: every printable key types there, always (no letter is a shortcut): type a change and `enter` sends it as a follow-up; `esc` clears the text first. Long warnings before creating scroll (`↑`/`↓`, `pgup`/`pgdn`); `enter` or `y` accepts only after the last one was on screen. Nothing exists before `ctrl+s`. Questions, progress, Docker, sign-in and fix cards also draw inside the pane, with their keys next to them.
- **Schedule, commands and alerts.** The panel reads how often the agent runs from your words ("every 5 mins", "hourly", "every morning" is 08:00, "each night" 22:00, "at 9am", weekdays, day names; "keep one session" asks for one continuing conversation, otherwise each run is fresh). A phrase it cannot read for sure ("twice an hour", "every 30 seconds", "daily" with no time) is asked once with choices. The review shows the schedule (`e` edits it: "every 10 minutes", "08:00", "off"), the first run, and for an agent with command sets the access ("may run only the commands below"), a **Commands it may run** list with the exact commands (each module asks which sets, only when more than its default could be meant) and the **Alerts** rows from Settings. "alert me on <webhook kind or name>" adds an existing webhook to that agent's alert route; with none set up the review says where to add one and does not block. The agent starts by default when the request asks for ongoing work (`space` turns it off). Changes in words work on the review too: "every 10 minutes instead", "do not start it", "also let it read serial logs". The "Same as" lines reproduce the agent (`--every`, `--at`, `--session`, `--allow`, `--access read`, `agent alerts`).
- **Setup steps.** The review never shows an error for something agentctl can set up itself. These appear under "When you press ctrl+s", before anything is created: getting Docker ready, building the agent's image (first time only, with the size said up front), and letting containers reach agentctl on a port. A running card shows a mark for each step (`✓` done, `◐` now, `○` waiting), a bar with "4 of 9", what it is doing and the time. `l` shows the setup log, `tab` puts the card aside so you can keep using agentctl, `esc` stops. If a step fails nothing has been created and the plan is kept: the card says in plain words what to do, and `r` tries again from the step that failed (finished steps are not repeated).
- **Docker is missing or stopped.** A screen says which of three things it is (not installed, not running, or you are not allowed to use it) and offers the one command that fixes it on your system (`enter` runs it here, and the command is shown first), `r` to check again, and `w` to run the agent directly on this machine instead. Running without Docker is never chosen for you; it adds a warning you have to accept.
- **Opening the port.** If containers can only reach this machine through every network interface, the card asks for a yes before it opens the port to your network. On a normal Linux Docker it does not ask: it listens on the Docker bridge address only. If another `agentctl serve` process is running, agentctl cannot restart it for you: the card stops before creating anything, says to restart it, and `r` checks that the new address answers before going on. Restarting the built-in serve is safe for agents already connected: they reconnect by themselves within about 30 seconds.
- **Signing in Claude Code.** An agent in Docker cannot use the login on your machine. If nothing is stored, the panel asks how it should sign in: with your Claude subscription (it runs `claude setup-token` in your terminal, you sign in in the browser once, and paste the token it prints; it is stored encrypted) or with an Anthropic API key. Without the `claude` program on this machine only the API key is offered. The question is asked once. The review always says which sign-in the agent uses and who pays ("your Claude subscription (counts against your plan)" or "your Anthropic API key (billed per use)"), and `ctrl+t` changes it. Who pays is recorded when the first credential is stored and never changes by itself: storing a second one says that agents keep the first, and removing the chosen one says that agents will not start until it is stored again or you switch (the other credential is not used automatically; the panel asks again). The same from the shell: `agentctl claude token set`, `agentctl claude token use subscription|apikey`.
- **Other requests** (give or remove a role, create a role, set up a module) go to the setup assistant: its steps show in the panel one at a time. `y` approves (only `y`), `n` skips, `e` edits (checked again), `s` or `esc` stops. Steps that grant, remove or start something ask a second time; a step that needs an API key opens a masked field and the value never goes to the model. Details and the security design: [assistant](assistant.md).
- **No AI set up.** The panel offers to use Claude Code or Codex on this machine (Codex asks for confirmation: it can read your files), or to store an Anthropic, OpenAI or OpenRouter key in a masked field. Then it continues with your request.

## Animations

See [Motion](#motion) above. `AGENTCTL_NO_ANIMATION` set to `1`, `true`, `yes` or `on` (or a non-empty `NO_COLOR`) turns them off; empty, `0`, `false`, `no` and `off` keep them on. `tui.animations off` in `agentctl.yaml` does the same per workspace.

## Narrow terminals

Columns shrink from the right, with the name column last, and long lines are clipped to the window width. The TUI works down to about 40 by 10 characters.
