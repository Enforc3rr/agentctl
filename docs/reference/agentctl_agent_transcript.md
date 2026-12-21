# agentctl agent transcript

Print the transcript of one run

Prints what the agent was asked, what it said, each tool it called with the
output, and its reply. Secrets the agent was given and common token formats were
removed before writing, but transcripts still hold command output: treat them
as sensitive. Control characters are shown escaped.

```
agentctl agent transcript NAME [RUN|last]
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl agent`](agentctl_agent.md)
