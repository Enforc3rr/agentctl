# agentctl completion fish

Generate the autocompletion script for fish

Generate the autocompletion script for the fish shell.

To load completions in your current shell session:

	agentctl completion fish | source

To load completions for every new session, execute once:

	agentctl completion fish > ~/.config/fish/completions/agentctl.fish

You will need to start a new shell for this setup to take effect.

```
agentctl completion fish [flags]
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
