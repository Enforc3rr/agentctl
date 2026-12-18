# agentctl role create

Create a role from a spec file or --set pairs

Create a reusable role. The spec keys depend on the module; see
`agentctl module info <module>` and the searchable list of grantable
permissions with `agentctl catalog <module> [query]`.

```
agentctl role create NAME --module MODULE [flags]
```

## Examples

```
  agentctl role create s3-reader -m aws --set account=prod --set 'managed_policies=[arn:aws:iam::aws:policy/AmazonS3ReadOnlyAccess]'
  agentctl role create bq-writer -m gcp --set project=my-proj --set 'roles=[roles/bigquery.dataEditor]'
  agentctl role create repo-ci -m github --spec-file repo-ci.yaml
  agentctl role create pod-reader -m kubernetes --set namespace=default --set cluster_role=view
```

## Flags

```
      --description string   what the role is for
  -m, --module string        module: aws, gcp, github, kubernetes or a plugin
      --no-check             do not check permission names against the module's catalogue
      --set stringArray      spec key=value; values parse as YAML (repeatable)
  -f, --spec-file string     YAML or JSON spec file (- for stdin)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl role`](agentctl_role.md)
