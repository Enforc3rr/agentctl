# Testing

agentctl has three layers of tests: Go unit tests, fake cloud servers that the module tests run against, and an end-to-end script that drives the real binary.

## Unit tests

```sh
make test          # go test -race ./...
```

- `internal/app`: the whole agent lifecycle against an in-memory fake module (create, bind, sync, credentials, delete with keep, adopt, unbind, purge, the exact audit trail), team encryption (a teammate can decrypt, a stranger can't), and concurrent writes.
- `internal/module`: the plugin protocol, run through the example Python plugin, plus discovery and error handling.
- `internal/modules/*`: each built-in module against its fake API.
- `internal/tui`: the TUI driven by key messages without a terminal, checking what each screen renders.

## The fakes

`internal/fakes` has stateful HTTP fakes of the APIs the modules call. They try to fail the way the real services do:

- **GCP** (IAM, Cloud Resource Manager, IAM Credentials): service account create, get and delete; `setIamPolicy` needs the current etag and refuses unknown members; `roles.list` returns pages of 5 so paging is exercised.
- **GitHub**: checks the App JWT signature against the App's key, its issuer and its expiry; refuses repositories outside the installation; answers `GET /user` for a PAT with an `X-OAuth-Scopes` header.
- **Kubernetes**: create returns 409 when the object exists; update needs the current `resourceVersion`; a RoleBinding's `roleRef` can't change; TokenRequest needs at least 600 seconds; one API group answers 503 to imitate a broken aggregated API.

`cmd/fakecloud` serves them so you can point a real workspace at them:

```sh
go run ./cmd/fakecloud --gcp 127.0.0.1:9101 --github 127.0.0.1:9102 --github-key-out /tmp/app.pem \
  --kube 127.0.0.1:9103 --kubeconfig-out /tmp/kubeconfig
```

| Flag | Meaning |
|---|---|
| `--gcp ADDR` | serve the fake GCP APIs |
| `--gcp-token TOKEN` | require this bearer token (default: accept any) |
| `--github ADDR` | serve the fake GitHub API (App id 12345, installation 1 on owner `acme`, repos `api`, `web`, `infra`; PAT `ghp_fakebot` for user `bot`) |
| `--github-key-out PATH` | write the App's private key here |
| `--kube ADDR` | serve the fake Kubernetes API (ClusterRoles `view`, `edit`, `admin`) |
| `--kube-token TOKEN` | admin token (default `fake-admin-token`) |
| `--kubeconfig-out PATH` | write a kubeconfig for the fake cluster |

## AWS against moto

The AWS module is tested against [moto](https://github.com/getmoto/moto), which implements IAM and STS. (LocalStack's current image needs an auth token, so it isn't used by default; the test works with either.)

```sh
docker run -d --rm --name moto -p 4566:5000 -e MOTO_IAM_LOAD_MANAGED_POLICIES=true motoserver/moto
AGENTCTL_E2E_LOCALSTACK=1 AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test \
  go test ./internal/modules/aws/ -run LocalStack -v
```

`AGENTCTL_LOCALSTACK_ENDPOINT` changes the endpoint (default `http://127.0.0.1:4566`).

## End to end

```sh
make e2e           # builds bin/agentctl and bin/fakecloud, then runs test/e2e.sh
```

`test/e2e.sh` runs the real binary in a temporary workspace against fakecloud. If Docker is available it also starts moto for AWS and uses the Docker runtime; otherwise those parts are skipped and the script says so. Its sections:

1. workspace and team
2. module config
3. agents
4. roles, catalogue, bind, sync
5. permissions, credentials, sandboxes
6. delete, orphans, adopt, purge
7. audit log
8. non-interactive safety (commands that would prompt fail cleanly without a terminal)
9. TUI (rendered in a pseudo-terminal)
10. network listener: a docker agent over TLS (skips when containers cannot reach the host)
11. a managed byok agent in Docker: chat through the TLS listener against `test/fakellm`, which runs inside the container (the image's entrypoint starts it on `127.0.0.1`, so the "https except loopback" base-URL rule is untouched); also checks the key is absent from `docker inspect`, the env and the mounts (the secret file is deleted once read), that only the three allowed host paths plus the secret folder are mounted, rotation and cleanup (skips the same way)

Options:

| Variable | Effect |
|---|---|
| `AGENTCTL_AWS_ENDPOINT=http://127.0.0.1:4566` | use an AWS emulator that is already running |
| `AGENTCTL_E2E_KEEP=1` | keep the temporary folder for debugging |
| `AGENTCTL_E2E_HOSTNET=1` | section 11 only: run containers with `--network host` (for sandboxes where containers cannot reach host ports; CI does not need it) |

`make setup` runs a quick smoke test (`scripts/dev-setup.sh`); `make demo` is a scripted tour against fakecloud.

CI runs `go vet`, `go test` and a build on Linux and Windows for every pull request, and on Linux, macOS and Windows for every push to main (macOS runners are scarce, so they run once per merge, before any release tag), and the end-to-end script on Linux with moto as a service container (`.github/workflows/ci.yml`).

## Driving the TUI headlessly

To check a real screen without a person, run the TUI in a private tmux server. Always pass `-L test-<name>` so you never touch another tmux server.

```sh
T=$(mktemp -d); export AGENTCTL_IDENTITY_FILE=$T/id.txt AGENTCTL_CACHE_DIR=$T/cache AGENTCTL_USER=tester
mkdir $T/ws && (cd $T/ws && bin/agentctl init --name scratch --member tester && bin/agentctl agent create bot --kind custom --runtime none)
tmux -L test-demo new -d -s t -x 120 -y 36 \
  "cd $T/ws && AGENTCTL_NO_ANIMATION=1 $PWD/bin/agentctl tui"
sleep 1
tmux -L test-demo capture-pane -p -t t          # the screen as text
tmux -L test-demo send-keys -t t Down Enter     # press keys (q quits)
tmux -L test-demo kill-server                   # stops only this private server
```

`AGENTCTL_NO_ANIMATION=1` (or `NO_COLOR`) turns animations off so frames are stable. **Never run `tmux kill-server` without `-L`, and never `pkill tmux`:** the default server may hold other people's sessions. For assertions in Go, drive `tui.Model` with key messages instead (`internal/tui/tui_test.go`).

## Testing your own setup

Before pointing agentctl at a real account, run the flow against the fakes or moto with `--dry-run` on every `bind`, and read the plans. Each module page lists the permissions agentctl's own identity needs.
