# agentctl config set

Set a config key, e.g. modules.aws.region us-east-1 (VALUE parses as YAML; quote ids with leading zeros inside lists or maps)

```
agentctl config set KEY VALUE
```

## Examples

```
  agentctl config set runtime.default docker
  agentctl config set modules.aws.region us-east-1
  agentctl config set modules.aws.accounts '[{name: prod, id: "111111111111", admin_role_arn: "arn:aws:iam::111111111111:role/OrganizationAccountAccessRole"}]'
  agentctl config set modules.gcp.project my-project
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl config`](agentctl_config.md)
