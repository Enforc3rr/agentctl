# agentctl serve

Run the control server that agents clock in to

Listens on a Unix socket in the workspace's .agentctl folder (control.sock,
mode 0600), records the heartbeats that agents send with 'agentctl heartbeat' and
carries chat messages between you and your agents ('agentctl chat').
Only one server runs per workspace. Stop it with Ctrl-C or SIGTERM.

With --listen ADDR (or control.listen in agentctl.yaml) it also listens on a
TCP port with TLS 1.3, for agents in Docker containers and on other machines.
The listener serves agent requests only (heartbeat, inbox, reply) and the
one-time join of remote agents ('agentctl agent enroll', 'agentctl join'); the
operator (chat, TUI) stays on the local socket. The certificate comes from a
private CA that serve creates in .agentctl/tls, or from --tls-cert and
--tls-key. Clients pin the CA: 'agentctl serve ca' prints it.
See docs/remote-agents.md.

```
agentctl serve [flags]
```

## Flags

```
      --listen string      also listen on this TCP address with TLS 1.3, e.g. :7443 (default: control.listen, else off)
      --tls-ca string      the CA certificate (PEM) that signed --tls-cert; clients and docker agents pin it
      --tls-cert string    use this certificate (PEM) instead of the generated one; needs --tls-key and --tls-ca
      --tls-host strings   extra name for the server certificate (repeatable; also control.tls_hosts)
      --tls-key string     private key for --tls-cert
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

## Subcommands

- [`agentctl serve ca`](agentctl_serve_ca.md) Print the CA certificate and fingerprint that remote clients pin

See also: [`agentctl`](agentctl.md)
