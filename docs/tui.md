# TUI

Run `agentctl` with no arguments in a terminal, or `agentctl tui`, to open the interactive view. Anything you can do here you can also do with commands, and creating agents and roles is command-line only for now.

Press `?` anywhere for the key list, `q` to go back, and `ctrl+c` to quit.

## Agents

The first screen lists every agent with its kind, status, runtime, modules and number of roles. Statuses refresh every 3 seconds: running is green, stopped and exited are grey or red.

| Key | Action |
|---|---|
| `↑` `↓` or `j` `k` | move |
| `g` / `G` or `home` / `end` | first / last agent |
| `enter` | open the agent |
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

A header with the id, kind, runtime, status and who created it, then one tab per module the agent has roles in, plus an "All" tab. Each tab lists the roles and the effective permissions, loaded live from the providers (a spinner shows while they load; errors appear inline).

| Key | Action |
|---|---|
| `tab` / `shift+tab` or `→` / `←` | switch module tab |
| `↑` `↓` | select a role |
| `b` | bind a role: pick one of the roles the agent doesn't have, see the plan, then `y` to apply or `n` to cancel |
| `u` | unbind the selected role: `d` delete the resources, `k` keep as orphan, `c` cancel |
| `s` / `x` | start / stop |
| `r` | reload permissions |
| `esc` | back to agents |

## Roles

All roles with their module and the agents bound to them. `enter` shows the role's spec as YAML, `esc` goes back.

## Catalogue

Pick a module with `↑` `↓` and `enter`. The full permission list loads once (from the cache if there is one), and then you type to filter it live. Every word you type must appear in the permission's id, kind, title or description. The header shows how many entries match. `↑` `↓`, `pgup` and `pgdown` scroll; `esc` clears the search, and pressing it again goes back to the module list.

`enter` on a permission opens a list of the existing roles of that module (`↑` `↓`, `enter` or the number, `esc` cancels). Choosing one adds the permission to the role, like `agentctl role add`, and shows `Added s3:GetObject to s3-reader: run sync to apply to 2 bound agent(s)`. If the module has no roles yet it says so; creating roles stays command-line only.

## Audit

The audit log, newest entry first. `↑` `↓` scroll, `r` reloads, `esc` goes back.

## Narrow terminals

Columns shrink from the right, with the name column last, and long lines are clipped to the window width. The TUI works down to about 40 by 10 characters.
