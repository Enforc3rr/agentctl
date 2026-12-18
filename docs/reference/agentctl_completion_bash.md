# agentctl completion bash

Generate the autocompletion script for bash

Generate the autocompletion script for the bash shell.

This script depends on the 'bash-completion' package.
If it is not installed already, you can install it via your OS's package manager.

To load completions in your current shell session:

	source <(agentctl completion bash)

To load completions for every new session, execute once:

#### Linux:

	agentctl completion bash > /etc/bash_completion.d/agentctl

#### macOS:

	agentctl completion bash > $(brew --prefix)/etc/bash_completion.d/agentctl

You will need to start a new shell for this setup to take effect.

```
agentctl completion bash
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
