# agentctl completion zsh

Generate the autocompletion script for zsh

Generate the autocompletion script for the zsh shell.

If shell completion is not already enabled in your environment you will need
to enable it.  You can execute the following once:

	echo "autoload -U compinit; compinit" >> ~/.zshrc

To load completions in your current shell session:

	source <(agentctl completion zsh)

To load completions for every new session, execute once:

#### Linux:

	agentctl completion zsh > "${fpath[1]}/_agentctl"

#### macOS:

	agentctl completion zsh > $(brew --prefix)/share/zsh/site-functions/_agentctl

You will need to start a new shell for this setup to take effect.

```
agentctl completion zsh [flags]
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
