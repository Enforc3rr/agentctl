# 0031: Simple new-agent flow

- **PR:** #31 (branch `simple-new-agent`)
- **Status:** ready for review
- **Area:** `internal/tui`, `internal/app`, `docs/tui.md`

## Goal

Prateek, on the TUI new-agent form (2026-12-16): "this is confusing. why shall I even worry about command etc, I should only be worried about whether docker instance I am starting it should be with claude-code-cli, claude-api, codex-cli, codex-api or openrouter". He chose three choices (which agent, where it runs, what permissions), the name filled in, and a hidden "custom program" entry for today's fields.

## Design

One flow, not two. `n` and `L` (and the palette entry "Agent: new") open the same form, `launchForm` in `internal/tui/launch.go`. It is the #28 launch form, simplified, so the key prompt (`launchKey`), image build offer, listener offer, plan and confirm modals and `app.Launch` are reused unchanged. There is no second path.

- **Fields:** agent (5 plain choices plus "Custom program…"), runs in, permissions, name, model, task. Only the fields that apply are shown: the form got a `field.hidden` func and navigation, required checks and rendering skip hidden fields. Repositories and namespace show only while their preset is ticked; model only for the API-key agents; with "Custom program…" selected everything else is hidden and `enter` opens `newAgentForm` unchanged.
- **Agent choices** live in `app.LaunchAgents()` (label, hint, kind, provider, name base), so the labels and mappings are not in the TUI. `app.DefaultModel(provider)` gives the model default; the OpenAI and OpenRouter defaults are new constants beside `DefaultAnthropicModel` in `internal/agentrun/byok_provider.go` (`gpt-5`, `openai/gpt-5`). They only pre-fill the form: the provider code still requires `--model` for those two, and the CLI is unchanged. `app.SuggestAgentName` gives the first free `base-N`.
- **Runs in:** docker is the default and the image is never asked: `agentctl/<kind>:local` for claude-code and codex (existing build offer), `runtime.docker_image` for API-key agents (what byok used already; alpine by default, it only needs `sh`). If that setting is empty only "This machine" is offered, and the hint says why.
- **Dropped from the form (decision):** access (always `edit`, the default), workdir (a private folder), image, command, kind, description. I dropped them instead of adding an "advanced" toggle: a toggle is one more thing to explain, and the CLI (`agentctl launch --access --workdir`) and Custom program still cover them. This also removes the old full-access warning from the TUI path; presets still warn.
- Name follows the agent choice until the user edits it.
- A test seam `launchFunc` lets tests see the options the app receives.

## Items

- [x] 1. `field.hidden` and visibility-aware navigation, rendering and required checks in `internal/tui/form.go`.
- [x] 2. `app.LaunchAgents`, `DefaultModel`, `SuggestAgentName`, `DockerBYOKImage`; OpenAI and OpenRouter default model constants.
- [x] 3. New `launchForm` and `submitLaunch` (`internal/tui/launch.go`), opened by `n`, `L` and the palette; Custom opens `newAgentForm`.
- [x] 4. Tests: five agents to launch opts, docker image choice, Custom, preset params, missing key, name pre-fill, 80x24, plus the old launch tests ported and the old-form tests now going through Custom.
- [x] 5. Docs: `docs/tui.md` (Launch, keys, Forms), `docs/managed-agents.md` walkthrough.
- [x] 6. Headless walkthrough in tmux.

## Out of scope

Docker Sandboxes microVMs (`sbx`): Prateek decided "for now sandbox is not needed" (2026-12-16). They need KVM, which the dev VPS lacks.

## Review and fixes

- Choice fields change with `←` `→`; `↑` `↓` move between fields (the walkthrough first drove it wrong). Unchanged, but worth knowing for the docs.
- The default `runtime.docker_image` is `alpine:3`, so docker is offered for API-key agents by default; the first draft assumed it was empty.

## Verification

Unit tests drive `tui.Model` (`internal/tui/launch_simple_test.go`, `internal/app/launch_choices_test.go`). Walkthrough: `tmux -L test-na31`, 80x24, temp identity and workspace, a fake `claude` and `docker`, built-in serve on. Screens (trimmed to the form):

```
### 1 pick the agent
agentctl  scratch · agents · agent · serve: built-in

╭────────────────────────────────────────────────────────────────────────────╮
│ New agent                                                                  │
│                                                                            │
│ > agent        < Claude Code (CLI) >                                       │
│   runs in      < Docker container (recommended) >                          │
│   permissions  [ ] preset:aws-read-all  [ ] preset:aws-view-only  [ ]      │
│ preset:gcp-viewer  [ ] preset:github-read-contents  [ ] preset:k8s-view    │
│   name       * claude-code-1                                               │
│   task                                                                     │
│                                                                            │
│ the claude program; uses your Claude login, or a stored Anthropic key      │
╰────────────────────────────────────────────────────────────────────────────╯


### 2 OpenAI chosen
agentctl  scratch · agents · agent · serve: built-in

╭────────────────────────────────────────────────────────────────────────────╮
│ New agent                                                                  │
│                                                                            │
│ > agent        < OpenAI (API key) >                                        │
│   runs in      < Docker container (recommended) >                          │
│   permissions  [ ] preset:aws-read-all  [ ] preset:aws-view-only  [ ]      │
│ preset:gcp-viewer  [ ] preset:github-read-contents  [ ] preset:k8s-view    │
│   name       * openai-1                                                    │
│   model        gpt-5                                                       │
│   task                                                                     │
│                                                                            │
│ agentctl talks to OpenAI directly with your OpenAI key                     │
╰────────────────────────────────────────────────────────────────────────────╯

### 3 runs in: this machine
agentctl  scratch · agents · agent · serve: built-in

╭────────────────────────────────────────────────────────────────────────────╮
│ New agent                                                                  │
│                                                                            │
│   agent        < OpenAI (API key) >                                        │
│ > runs in      < This machine >                                            │
│   permissions  [ ] preset:aws-read-all  [ ] preset:aws-view-only  [ ]      │
│ preset:gcp-viewer  [ ] preset:github-read-contents  [ ] preset:k8s-view    │
│   name       * openai-1                                                    │
│   model        gpt-5                                                       │
│   task                                                                     │
│                                                                            │
│ a process on this computer, in the agent's own folder                      │
╰────────────────────────────────────────────────────────────────────────────╯

### 4 aws preset ticked (warning in hint)
agentctl  scratch · agents · agent · serve: built-in

╭────────────────────────────────────────────────────────────────────────────╮
│ New agent                                                                  │
│                                                                            │
│   agent        < OpenAI (API key) >                                        │
│   runs in      < This machine >                                            │
│ > permissions  [ ] preset:aws-read-all  [x] preset:aws-view-only  [ ]      │
│ preset:gcp-viewer  [ ] preset:github-read-contents  [ ] preset:k8s-view    │
│ (←/→ move, space toggles)                                                  │
│   name       * openai-1                                                    │
│   model        gpt-5                                                       │
│   task                                                                     │
│                                                                            │
│ AWS: view (mostly metadata): managed policy ViewOnlyAccess: list and       │
│ describe resources and their configuration; far less data than             │
### 5 submit with no key stored
agentctl  scratch · agents · agent · serve: built-in

╭────────────────────────────────────────────────────────────────────────────╮
│ The aws module is not set up                                               │
│                                                                            │
│ Preset aws-view-only needs aws configured first.                           │
│ Settings (S) has a screen for it.                                          │
│                                                                            │
│ > [s] open Settings     [c] cancel                                         │
╰────────────────────────────────────────────────────────────────────────────╯






### 6 custom
agentctl  scratch · agents · agent · serve: built-in

╭────────────────────────────────────────────────────────────────────────────╮
│ New agent                                                                  │
│                                                                            │
│ > agent  < Custom program… >                                               │
│                                                                            │
│ your own script or program: enter opens the full form (command, image,     │
│ workdir, ...)                                                              │
╰────────────────────────────────────────────────────────────────────────────╯






### 7 full form
agentctl  scratch · agents · agent · serve: built-in

╭────────────────────────────────────────────────────────────────────────────╮
│ New agent                                                                  │
│                                                                            │
│ > name       * reviewer                                                    │
│   runtime      < default >                                                 │
│   command      python3 indexer.py                                          │
│   image        node:22                                                     │
│   workdir                                                                  │
│   kind         custom                                                      │
│   description                                                              │
│   managed      < no >                                                      │
│   access       < edit >                                                    │
│   provider     < none >                                                    │
│   model                                                                    │

### github preset ticked: repositories appears
agentctl  scratch · agents · agent · serve: built-in

╭────────────────────────────────────────────────────────────────────────────╮
│ New agent                                                                  │
│                                                                            │
│   agent        < OpenAI (API key) >                                        │
│   runs in      < This machine >                                            │
│ > permissions  [ ] preset:aws-read-all  [ ] preset:aws-view-only  [ ]      │
│ preset:gcp-viewer  [ ] preset:github-read-contents  [x] preset:k8s-view    │
│ (←/→ move, space toggles)                                                  │
│   namespace    default                                                     │
│   name       * openai-1                                                    │
│   model        gpt-5                                                       │
│   task                                                                     │
│                                                                            │
│ Kubernetes: view: the built-in view ClusterRole, bound in one namespace    │
### missing OpenAI key
agentctl  scratch · agents · agent · serve: built-in

╭────────────────────────────────────────────────────────────────────────────╮
│ API key for openai                                                         │
│ The openai key is not set yet; the agent needs it to start.                │
│ Stored encrypted in the workspace; shown only as set / not set afterwards. │
│                                                                            │
│ > key*                                                                     │
│                                                                            │
│ paste the key; it is hidden. It goes only into the environment of the      │
│ managed agent that needs it.                                               │
╰────────────────────────────────────────────────────────────────────────────╯




### typed key is masked
agentctl  scratch · agents · agent · serve: built-in

╭────────────────────────────────────────────────────────────────────────────╮
│ API key for openai                                                         │
│ The openai key is not set yet; the agent needs it to start.                │
│ Stored encrypted in the workspace; shown only as set / not set afterwards. │
│                                                                            │
│ > key* •••••••                                                             │
│                                                                            │
│ paste the key; it is hidden. It goes only into the environment of the      │
│ managed agent that needs it.                                               │
╰────────────────────────────────────────────────────────────────────────────╯




```

- Coordinator review: the permissions row wrapped to column 0 and showed internal ids. Multi-select fields now wrap with a hanging indent under the first checkbox (shared `multiView`), choices have display labels (`field.display`), presets carry plain `Title` and `Hint` in `internal/app/presets.go` (`role presets` shows the name), and the hint line explains the highlighted item. The screens above predate this.

## Follow-ups

- Access and workdir are not in the simple form; add an advanced toggle if people ask.
- The OpenAI and OpenRouter default models are suggestions; `agentctl launch` still requires `--model` for them.
- The key prompt is its own small form after submit, not a field on this form; it returns to the launch on save.
