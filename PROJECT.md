---
title: agentctl
description: A CLI and TUI that gives each AI agent its own short-lived AWS, GCP, GitHub and Kubernetes identity, and can launch and sandbox the agents too.
date: 2026-12-11
status: Active
stack: [Go, Bubble Tea, age, TLS, Docker]
repo: https://github.com/Enforc3rr/agentctl
featured: true
---
<!-- This file is the source of the project page on dev.prateekkumar.online. Edit it here; the site picks up changes once a day. -->

Most AI agents run with their owner's credentials: the same AWS profile, GitHub token and kubeconfig. When one of them deletes something, every audit log says you did it, and the only way to stop it is to rotate your own keys. agentctl gives each agent its own identity instead.

## What it does

- Keeps a registry of your agents: Claude Code, Codex, bring-your-own-key agents on Anthropic, OpenAI or OpenRouter, or any program that needs keys.
- Gives each agent its own cloud identity, built from reusable roles: an IAM role in AWS, a service account in GCP, a GitHub App token, a Kubernetes ServiceAccount. Credentials are short-lived and issued per agent, so revoking one agent leaves the others alone.
- Launches and supervises agents itself, with an access level (read, edit or full), in a local process or a locked-down Docker container.
- Lets you chat with running agents, and records who did what in an encrypted audit log.
- Enrols agents on other machines with a one-time join command, over a TLS listener that pins its own certificate authority.
- Has a terminal UI with a first-run setup wizard, as well as the CLI.

## How it's built

- Written in Go with no cloud SDKs: it talks to the AWS, GCP, GitHub and Kubernetes REST APIs directly, which keeps the binary small.
- All state (agents, roles, bindings, secrets, audit log) lives in one age-encrypted file, so a team can keep it in git and add or remove who can decrypt it.
- New cloud providers plug in as modules: a built-in Go package or a separate executable that speaks JSON lines.
- Tested against strict fakes of each provider API on Linux, macOS and Windows, plus end-to-end runs against moto and Docker.

## Architecture

![One identity per agent, issued from one encrypted state file](docs/project-architecture.svg)

## See it run

```console
$ agentctl agents
NAME      KIND         STATUS   RUNTIME  MODULES            ROLES  ID
reviewer  claude-code  running  local    github,kubernetes  2      ag_053e96b3
indexer   custom       created  none     gcp                1      ag_51a3a524

$ agentctl bind indexer bq-writer
Plan: bind indexer to bq-writer
  + create  service account ag-indexer--bq-writer@proj-1.iam.gserviceaccount.com  (project proj-1)
  + attach  roles/bigquery.dataEditor  (project proj-1)
Apply these changes? [y/N] y
Bound indexer to bq-writer.
```

## Try it

```sh
curl -fsSL https://raw.githubusercontent.com/Enforc3rr/agentctl/main/install.sh | bash
agentctl
```

The installer downloads the release for your platform and checks it against the published checksums. It is open source under the MIT licence.
