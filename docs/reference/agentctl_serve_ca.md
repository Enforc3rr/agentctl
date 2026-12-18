# agentctl serve ca

Print the CA certificate and fingerprint that remote clients pin

Creates the private CA in .agentctl/tls if there is none yet, then prints the
CA certificate (PEM) on stdout and its SHA-256 fingerprint on stderr. Copy the PEM
to the remote machine and set AGENTCTL_CONTROL_CA to its path, or set
AGENTCTL_CONTROL_CA_SHA256 to the fingerprint. Only the certificate is printed:
the CA key never leaves .agentctl/tls. With --fingerprint only the
fingerprint is printed, on stdout.

```
agentctl serve ca [flags]
```

## Examples

```
  agentctl serve ca > control-ca.pem
  agentctl serve ca --fingerprint
```

## Flags

```
      --fingerprint     print only the SHA-256 fingerprint
      --tls-ca string   print this CA (the one that signed your --tls-cert) instead of the generated one
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl serve`](agentctl_serve.md)
