# agentctl doctor

Check your identity, workspace, modules and runtimes

Prints one line per check: ok, warn or fail, with a hint on how to fix each
warn or fail. Module checks make one cheap authenticated read per configured
module (AWS: STS GetCallerIdentity; GCP: read the project's IAM policy; GitHub:
GET /app; Kubernetes: GET /version), 10 seconds at most, all at once. Untrusted
workspace plugins are reported, never run. Secrets are never printed.

Exit code: 0 if nothing failed (warnings are fine), 1 if any check failed.

```
agentctl doctor
```

## Global flags

```
      --json   print machine-readable JSON
  -y, --yes    answer yes to confirmations (for scripts)
```

See also: [`agentctl`](agentctl.md)
