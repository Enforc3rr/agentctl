# TUI

Run `agentctl` with no arguments in a terminal, or `agentctl tui`, to open the interactive view. Anything you can do here you can also do with commands.

Press `?` anywhere for the key list, `q` to go back, and `ctrl+c` to quit.

## Agents

The first screen lists every agent with its kind, status, activity, runtime, modules and number of roles. The activity column (`working 2m ago`, `silent 15m`, `-`) comes from [clock-in](clock-in.md) heartbeats. Statuses and activity refresh every 3 seconds: running is green, stopped and exited are grey or red.

| Key | Action |
|---|---|
| `↑` `↓` or `j` `k` | move |
| `g` / `G` or `home` / `end` | first / last agent |
| `enter` | open the agent |
| `n` | new agent (opens a form) |
| `s` / `x` | start / stop the agent |
| `d` | delete the agent |
| `/` | filter by name (`esc` clears) |
| `r` | refresh now |
| `R` | roles screen |
| `c` | permission catalogue (`enter` there adds the highlighted permission to a role) |
| `a` | audit log |
| `q` | quit |

Deleting asks every time. If the agent has cloud resources, the dialog shows the plan for each role and offers `d` delete them, `k` keep as orphans, or `c` cancel; the cursor starts on cancel. An agent with nothing in the cloud gets a plain `y` / `n`.

## Agent detail

A header with the id, kind, runtime, status and who created it, plus the last heartbeat (state and task) when the agent has clocked in, then one tab per module the agent has roles in, plus an "All" tab. Each tab lists the roles and the effective permissions, loaded live from the providers (a spinner shows while they load; errors appear inline).

| Key | Action |
|---|---|
| `tab` / `shift+tab` or `→` / `←` | switch module tab |
| `↑` `↓` | select a role |
| `b` | bind a role: pick one of the roles the agent doesn't have, see the plan, then `y` to apply or `n` to cancel |
| `u` | unbind the selected role: `d` delete the resources, `k` keep as orphan, `c` cancel |
| `c` | chat with the agent: history, a text input (`enter` sends, `esc` closes), replies appear live; needs `agentctl serve`, see [chat](chat.md) |
| `s` / `x` | start / stop |
| `r` | reload permissions |
| `esc` | back to agents |

## Roles

All roles with their module and the agents bound to them. `enter` shows the agents bound to the role (with their expiry) and its spec as YAML, `n` creates a role, `w` asks for a permission and shows which roles grant it and which agents hold them (`↑` `↓` scroll, `esc` closes; same as `agentctl who`), `esc` goes back.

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

New agent: name, runtime (`default` uses the runtime from `agentctl.yaml`, or `local`, `docker`, `none`), command, image (docker only), workdir, kind (default `custom`) and description. The command is split on spaces; single and double quotes keep words together. For anything fancier, such as environment variables or labels, use `agentctl agent create`. After saving, the new agent is selected; press `enter`, then `b` to bind a role.

New role: spec values are read as YAML, like `--set` on the command line, so `[s3:GetObject, s3:ListBucket]` is a list and `60` a number. Empty fields are left out. Before saving, the permissions in the spec are checked against the module's catalogue (for up to 20 seconds). If some are unknown, the form lists them with suggestions, such as `unknown permission "s3:GetObjct" (did you mean s3:GetObject?)`. Fix them, or press `ctrl+s` again without changing anything to save anyway. If the catalogue can't be loaded, the role is saved and the message shows a warning. Bind the role from an agent's detail screen with `b`.

## Catalogue

Pick a module with `↑` `↓` and `enter`. The full permission list loads once (from the cache if there is one), and then you type to filter it live. Every word you type must appear in the permission's id, kind, title or description. The header shows how many entries match. `↑` `↓`, `pgup` and `pgdown` scroll; `esc` clears the search, and pressing it again goes back to the module list.

`enter` on a permission opens a list of the existing roles of that module (`↑` `↓`, `enter` or the number, `esc` cancels). Choosing one adds the permission to the role, like `agentctl role add`, and shows `Added s3:GetObject to s3-reader: run sync to apply to 2 bound agent(s)`. If the module has no roles yet it says so; press `n` on the roles screen to create one.

## Audit

The audit log, newest entry first. `↑` `↓` scroll, `r` reloads, `esc` goes back.

## Animations

The TUI uses a few short, cheap animations: modals and forms reveal top-down in about 180 ms, success messages type in and fade from bright to normal, the header crumb sweeps from the accent colour after a screen switch, and the status of running agents pulses gently. The animation clock only ticks while something is animating (60 ms for the short effects, 300 ms for the pulse alone), so an idle TUI uses no extra CPU.

Set `AGENTCTL_NO_ANIMATION` to `1`, `true`, `yes` or `on` (or set a non-empty `NO_COLOR`) to turn them all off; empty, `0`, `false`, `no` and `off` keep them on. The pulse is also skipped when the terminal has no colour, or when no running agent is visible after filtering; every screen then renders its final frame immediately.

## Narrow terminals

Columns shrink from the right, with the name column last, and long lines are clipped to the window width. The TUI works down to about 40 by 10 characters.
