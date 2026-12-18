# Kubernetes module

Each agent gets its own ServiceAccount in the role's namespace, bound to either an existing ClusterRole or a Role built from the spec's rules. Agents get credentials through the TokenRequest API, as a kubeconfig with a token that expires.

## What a binding creates

For agent `reviewer` and role `pod-reader` in namespace `default`:

- ServiceAccount `agentctl-reviewer`, shared by all of the agent's roles in that namespace.
- With `rules`: a Role `agentctl-reviewer--pod-reader` holding those rules.
- RoleBinding `agentctl-reviewer--pod-reader`, pointing at the Role or at the ClusterRole named in `cluster_role`.

```
Plan: bind reviewer to pod-reader
  + create  ServiceAccount default/agentctl-reviewer
  + create  RoleBinding default/agentctl-reviewer--pod-reader  (ClusterRole view → ServiceAccount agentctl-reviewer)
```

All objects carry the labels `app.kubernetes.io/managed-by=agentctl`, `agentctl/agent=<agent>` and `agentctl/role=<role>`, so you can find them with `kubectl get sa,role,rolebinding -l app.kubernetes.io/managed-by=agentctl -A`.

A ClusterRole is bound with a namespaced RoleBinding, so it only applies in that namespace. Changing a role's rules and running `agentctl sync` updates the Role in place. Switching between `cluster_role` and `rules` replaces the RoleBinding, because Kubernetes doesn't allow a binding's `roleRef` to change. Agent and role names are joined with `--` (names may not contain it) so Role and RoleBinding names never collide. Every object carries the label `agentctl/agent-id`; an existing object without the label for this agent (and not recorded in the binding state, as with an adopted orphan) is refused, in dry runs too. Changing the namespace is refused: unbind and bind again.

Unbinding with `--delete-resources` deletes the RoleBinding and the Role. The ServiceAccount is deleted only when no other agentctl RoleBinding in that namespace still uses it.

## Configuration

Either point at a kubeconfig:

| Key | Description |
|---|---|
| `kubeconfig` | kubeconfig path (default `$KUBECONFIG`, then `~/.kube/config`) |
| `context` | context to use (default: `current-context`) |

or give the API server directly:

| Key | Description |
|---|---|
| `server` | API server URL (https; plain http only for localhost/loopback) |
| `token_env` | name of an env var holding an admin bearer token; the name must start with `AGENTCTL_` or be `KUBE_TOKEN` |
| `token` | admin bearer token (prefer `token_env`, since `agentctl.yaml` is not encrypted) |
| `ca_file` | CA bundle for the server |
| `insecure` | skip TLS verification (testing only) |

agentctl reads kubeconfig users that authenticate with a token or a client certificate. Users that need an exec or auth-provider plugin (EKS, GKE and AKS default kubeconfigs) are not supported; for those, set `server` and `token_env` with a token for a ServiceAccount that has the permissions below.

## Connections

A module can hold several clusters. List them in `modules.kubernetes.clusters`; each entry is one of:

```yaml
modules:
  kubernetes:
    clusters:
      - {name: staging, context: gke_proj_eu_staging}          # a kubeconfig context
      - {name: prod, server: https://10.0.0.1:6443, token_secret: kube-prod-token, ca_file: /etc/ca.pem}
```

`kubeconfig` may be added to a context entry; it defaults to the top-level `kubeconfig`, then `$KUBECONFIG`, then `~/.kube/config`. Tokens stay in agentctl secrets or env vars, never in `agentctl.yaml`. Without a `clusters` list, the top-level `kubeconfig`, `context` and `server` settings are one connection named `default`, and existing configs keep working.

A role picks its cluster with the spec field `cluster`. When it names none, agentctl uses this machine's default connection, else the only one.

Connecting reads the contexts of your kubeconfig (file reads only: nothing runs and no cluster is called) and lists each with its API URL and user. A context whose user has an `exec` plugin or an `auth-provider` is marked as needing consent, because using it runs a program. After you agree, connecting runs the exec plugin (directly, no shell, 30 s timeout) to get a token and records your consent on this machine only, in the module cache folder (`exec-consent.json`, mode 0600): a hash of the exact plugin spec (apiVersion, command, args, env), keyed by connection name and kubeconfig path. At run time agentctl runs a plugin only if its current spec matches that record; if the command changed, or on another machine, it stops and asks you to connect again. An `exec` key in `agentctl.yaml` is refused, because that file is shared. Then connecting asks the cluster, with a `SelfSubjectAccessReview`, whether the identity may create `serviceaccounts`, `roles` and `rolebindings`, and refuses the connection if not. A cluster that is not in your kubeconfig can be added by hand with a name, API server URL, `token_secret` and optional `ca_file`.

## Role spec

| Key | Type | Description |
|---|---|---|
| `namespace` | string | namespace the agent gets access in. Required |
| `cluster_role` | string | existing ClusterRole to bind in the namespace |
| `rules` | []map | RBAC rules for a dedicated Role: `apiGroups`, `resources`, `verbs`, optional `resourceNames` |
| `token_seconds` | int | token lifetime (default 3600, minimum 600) |

Set exactly one of `cluster_role` and `rules`.

```sh
agentctl role create pod-reader -m kubernetes --set namespace=default --set cluster_role=view
```

```yaml
# deployer.yaml
namespace: apps
rules:
  - apiGroups: [apps]
    resources: [deployments]
    verbs: [get, list, watch, update, patch]
  - apiGroups: [""]
    resources: [pods, pods/log]
    verbs: [get, list]
token_seconds: 1800
```

```sh
agentctl role create deployer -m kubernetes -f deployer.yaml
```

## Credentials

agentctl requests a token for the agent's ServiceAccount (`serviceaccounts/<sa>/token`) and writes a kubeconfig to the credentials folder with the cluster's server and CA, the token, and the role's namespace as the default. The file is written as `kubeconfig` (the default, which `KUBECONFIG` points at) and `kubeconfig-<role>`, so an agent with several Kubernetes roles can pick one. `kubectl` and client libraries read it as usual.

## Effective permissions

`agentctl perms` lists the rules as "verbs on resources (group) in namespace". For a ClusterRole the rules are read live from the cluster:

```
[KUBERNETES]
  role pod-reader
    - service account: default/agentctl-reviewer via ClusterRole view
    - get,list,watch on pods,services,configmaps (core) in ns default
    - get,list,watch on deployments (apps) in ns default
```

## Catalogue

`agentctl catalog kubernetes <query>` walks the cluster's API discovery and lists every resource with every verb it supports (`pods: get`, `pods/exec: create`, `deployments.apps: patch`), plus the cluster's existing ClusterRoles. API groups that fail discovery are skipped.

## Permissions agentctl needs

In each namespace it manages, the admin identity needs:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: agentctl-admin
rules:
  - apiGroups: [""]
    resources: [serviceaccounts]
    verbs: [get, create, delete]
  - apiGroups: [""]
    resources: [serviceaccounts/token]
    verbs: [create]
  - apiGroups: [rbac.authorization.k8s.io]
    resources: [roles, rolebindings]
    verbs: [get, list, create, update, delete]
  - apiGroups: [rbac.authorization.k8s.io]
    resources: [clusterroles]
    verbs: [get, list, bind]
  - apiGroups: [rbac.authorization.k8s.io]
    resources: [roles]
    verbs: [escalate]
```

Kubernetes only lets you grant permissions you hold yourself, unless you have `bind` (for referencing a ClusterRole) and `escalate` (for writing a Role). The rules above include both. To limit what agents can ever get, drop `escalate` and give the admin only the permissions agents may receive.

## Trying it locally

`fakecloud --kube 127.0.0.1:9103 --kubeconfig-out /tmp/kubeconfig` serves a fake API with ClusterRoles `view`, `edit` and `admin`, and writes a kubeconfig you can point the module at. `kind` or `k3d` clusters also work: their kubeconfigs use client certificates.
