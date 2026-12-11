---
title: Giving every AI agent its own keys
description: Why I built agentctl, a CLI that gives each AI agent its own short-lived AWS, GCP, GitHub and Kubernetes identity, and the design decisions behind it.
date: 2026-12-11
tags: [ai-agents, security, go, platform-engineering]
draft: true
---

Count the AI agents running on your machines. Mine are a Claude Code session that reviews pull requests, a few scripts that summarise and index things, and some experiments I forget about. Unless you've set something up, every one of them uses your credentials: the same AWS profile, the same GitHub token, the same kubeconfig.

That works until you ask a simple question: which agent deleted that object in the bucket? CloudTrail says you did. So does the GitHub audit log. When one agent misbehaves, the only way to stop it is to rotate your own keys, which breaks every other agent along with your afternoon.

So I built [agentctl](https://github.com/Enforc3rr/agentctl). It keeps a list of your agents, gives each one its own identity in AWS, GCP, GitHub and Kubernetes, and hands out short-lived credentials per agent. Each agent can run in its own Docker container or as a local process. This post covers the design decisions and why I made them.

## What it looks like

```console
$ agentctl agents
NAME      KIND         STATUS   RUNTIME  MODULES            ROLES
reviewer  claude-code  running  local    github,kubernetes  2
indexer   custom       created  none     gcp                1

$ agentctl bind indexer bq-writer
Plan: bind indexer to bq-writer
  + create  service account ag-indexer-bq-writer@proj-1.iam.gserviceaccount.com
  + attach  roles/bigquery.dataEditor  (project proj-1)
Apply these changes? [y/N] y
Bound indexer to bq-writer.
```

The indexer now has its own GCP service account. When it runs, it gets a one-hour access token for that account and nothing else. In AWS the same bind would create an IAM role called `agentctl-indexer-<role>`, and the agent would assume it through STS. On GitHub it gets an App installation token limited to the repositories and permissions the role lists.

## Roles live apart from agents

The first decision was the data model. I wanted to define "read the reports bucket in the prod account" once and give it to any agent, so a role is a reusable bundle of permissions for one provider, and a binding connects one agent to one role.

I didn't want agents to share one cloud identity per role, though. If three agents hold `s3-reader`, they get three IAM roles, one each. That costs a few more IAM objects, and in exchange every action in CloudTrail names the agent that did it, and you can cut off one agent without touching the others.

Agents come and go much faster than permissions do. I rewrite an agent's prompt, swap the model, or replace the whole thing with a better version, and the access it needs stays the same. Keeping roles separate means the replacement takes over the existing roles.

## Asking on every delete

This one came up while I was working out what should happen when you delete an agent. My first instinct was to delete everything it owned. Then I thought about the IAM role whose ARN is written into a bucket policy somewhere, or the service account that someone granted access to a dataset by hand. Deleting those breaks things that agentctl can't see.

So agentctl asks every time:

```
Role bq-writer — deleting its resources would:
  - detach  roles/bigquery.dataEditor  (project proj-1)
  - delete  service account ag-indexer-bq-writer@proj-1.iam.gserviceaccount.com
What should happen to the cloud resources made for this agent?
  1) delete  — remove them from the cloud
  2) keep    — keep them as orphans a new agent can adopt
  3) cancel
```

If you keep them, they become orphans. A new agent can adopt an orphan with `agentctl bind new-agent bq-writer --adopt or_4e412761`, and it inherits the same service account, so every grant made to that account elsewhere keeps working. Or you purge it later. In scripts you have to say which one you want with `--keep-resources` or `--delete-resources`; plain `--yes` is refused, because I don't want a CI job to make that choice by default.

The same idea runs through every change: `bind` reads the live state first and shows a plan before it touches anything, much like `terraform plan`. A plan with nothing to do applies without asking.

## A file, encrypted, in git

agentctl is open source and meant for teams, so the state had to be shared. I didn't want to require a database server for a tool that might manage five agents.

The workspace is a folder you keep in git. `agentctl.yaml` holds module settings and the team's public keys. Everything else, the agents, roles, bindings, secrets such as a GitHub App private key, and the audit log, goes into `state.age`, encrypted with [age](https://age-encryption.org) to every teammate's key. Adding someone is `agentctl team add bob age1...`, which re-encrypts the file to include them. Removing someone re-encrypts without them, and agentctl prints the secrets you should rotate, because they can still read the old copies in git history.

The trade-off is merging. One encrypted blob can't be merged, so two people changing the state at the same time get a conflict, and one of them redoes their change. Binds are idempotent, so redoing one is safe. For the team sizes I have in mind that's acceptable, and a database backend is on the roadmap for when it stops being acceptable.

## Plugins are just executables

AWS, GCP, GitHub and Kubernetes are built in, but every team has something else: Slack bots, Vault, an internal API. I wanted anyone to add a provider without forking the project or learning Go.

A module is any executable called `agentctl-module-<name>` on your `PATH` or in the workspace's `modules/` folder. agentctl runs it with a method name, writes one JSON request to stdin and reads one JSON response from stdout. There are seven methods: describe yourself, validate a role, list what you can grant, bind, unbind, issue credentials, and list what an agent can do. The example plugin in the repo is about 120 lines of Python with no dependencies.

The built-in modules implement the same interface in Go, so a plugin has the same powers as the AWS module: it gets plans, orphans, adoption and the searchable catalogue for free.

## Why Go

Most of my backend work is in TypeScript with NestJS, so I considered writing agentctl in TypeScript. I chose Go for distribution. A CLI that manages credentials should be a single static binary you can drop on a laptop or a CI runner, with no runtime to install. Go also has the best terminal UI library I know of in Bubble Tea, and AWS, GCP and Docker are all at home there.

For GCP, GitHub and Kubernetes I called the REST APIs directly instead of pulling in the official SDKs. The Kubernetes client alone would have doubled the build time on a small machine, and the parts agentctl needs (a few CRUD calls, a TokenRequest, signing a JWT) are short.

## Testing without three cloud accounts

I didn't want to test against real accounts on every change, and I didn't want mocks that agree with whatever the code does. So each provider got a stateful fake that tries to fail the way the real API does. The GCP fake rejects a policy update with a stale etag. The GitHub fake checks the App's JWT signature against its key and refuses repositories outside the installation. The Kubernetes fake refuses to change a RoleBinding's `roleRef`, because the real API server does too, and one of its API groups always returns 503 to imitate a broken aggregated API. All three run behind a small `fakecloud` binary, so the end-to-end script can drive the real CLI through the whole story: create agents, bind, start them, delete with keep, adopt, purge.

AWS runs against [moto](https://github.com/getmoto/moto), which implements IAM and STS well enough to create roles, attach policies and assume them. That test caught a bug I'm glad I didn't ship: `agentctl run` passed my own AWS keys through to the agent's environment, and AWS SDKs prefer environment keys over profiles, so the agent quietly ran as me. The fix blanks those variables for every agent, and the test checks that the caller identity is the agent's role.

None of this replaces a run against real accounts, which is the next step. The fakes are strict, but they are my reading of the APIs.

## What's next

Phase 1 answers "who is this agent and what can it do". Phase 2 is about "what is it doing right now". Agents will clock in to agentctl with heartbeats, so the agent list shows which ones are working, idle or silent, and you'll be able to open a chat with a running agent from the TUI. Phase 1 already gives every agent a stable id and a private credentials folder, which is where its control-channel token will go.

If you run more than one agent and they all share your keys, try it. The code is MIT licensed, and the repo has a getting-started guide that uses the fake cloud, so you can go through it without a cloud account.
