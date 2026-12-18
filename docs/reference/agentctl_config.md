# agentctl config

Read and change agentctl.yaml

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

## Subcommands

- [`agentctl config set`](agentctl_config_set.md) Set a config key, e.g. modules.aws.region us-east-1 (VALUE parses as YAML; quote ids with leading zeros inside lists or maps)
- [`agentctl config show`](agentctl_config_show.md) Print agentctl.yaml
- [`agentctl config unset`](agentctl_config_unset.md) Remove a module config key, e.g. modules.aws.endpoint

See also: [`agentctl`](agentctl.md)
