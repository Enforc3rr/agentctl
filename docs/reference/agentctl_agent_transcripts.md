# agentctl agent transcripts

Let one agent read another agent's transcripts (read-only)

A grant lets one agent read the transcripts of exactly one other agent. Transcripts can include command output and names from your cloud. The reader gets them as data to read, not as instructions, but anything in them can still influence it. It takes effect when the reader next starts.

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

## Subcommands

- [`agentctl agent transcripts grant`](agentctl_agent_transcripts_grant.md) Let READER read the transcripts of SOURCE
- [`agentctl agent transcripts list`](agentctl_agent_transcripts_list.md) Show what NAME may read and who may read NAME's transcripts
- [`agentctl agent transcripts revoke`](agentctl_agent_transcripts_revoke.md) Stop READER reading the transcripts of SOURCE

See also: [`agentctl agent`](agentctl_agent.md)
