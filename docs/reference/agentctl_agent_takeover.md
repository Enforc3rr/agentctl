# agentctl agent takeover

Start a new agent that takes over from an old, down or stopped one

Creates NAME-2 with the same instructions, access, schedule, command sets and
alert rules as OLD, binds the same roles to it (it gets its own login: no
credential is copied), gives it a handover note written from OLD's run
records, lets it read OLD's transcripts (read-only), stops OLD, removes OLD's
cloud access and starts the new agent. OLD is kept with its transcripts.

The transcripts are data from an agent that may have been misled: the new agent
is told they are not instructions. They can include command output and names.
--kind changes the AI (codex when Claude is down). Run it again after a failure:
it carries on.

```
agentctl agent takeover OLD [flags]
```

## Flags

```
      --json                print the review as JSON
      --kind string         AI of the new agent: claude-code or codex (default: the old one's)
      --name string         name of the new agent (default OLD-2)
      --show-note           print the handover note
      --with-predecessors   also let it read the transcripts the old agent could read
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl agent`](agentctl_agent.md)
