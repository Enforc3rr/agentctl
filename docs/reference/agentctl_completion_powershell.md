# agentctl completion powershell

Generate the autocompletion script for powershell

Generate the autocompletion script for powershell.

To load completions in your current shell session:

	agentctl completion powershell | Out-String | Invoke-Expression

To load completions for every new session, add the output of the above command
to your powershell profile.

```
agentctl completion powershell [flags]
```

## Flags

```
      --no-descriptions   disable completion descriptions
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl completion`](agentctl_completion.md)
