#!/usr/bin/env bash
# One-command developer setup: checks Go, downloads modules, builds bin/agentctl
# and bin/fakecloud, and runs a fast smoke test in a throwaway workspace.
# Safe to run again. Works with bash 3.2 (macOS). Used by `make setup`.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

die() { echo "dev-setup: error: $*" >&2; exit 1; }
step() { echo "== $*"; }

# ---- Go version ----
command -v go >/dev/null 2>&1 || die "go is not installed. Install Go from https://go.dev/dl/ (version in go.mod)."
want=$(awk '$1 == "go" { print $2; exit }' go.mod)
[ -n "$want" ] || die "could not read the go version from go.mod"
have=$(go env GOVERSION 2>/dev/null | sed 's/^go//')
[ -n "$have" ] || die "could not read the installed Go version"

# vparts: print "major minor patch" (missing parts are 0; suffixes like rc1 are dropped).
vparts() { echo "$1" | sed 's/[^0-9.].*$//' | awk -F. '{ printf "%d %d %d\n", $1, $2, $3 }'; }
set -- $(vparts "$have"); hM=$1 hm=$2 hp=$3
set -- $(vparts "$want"); wM=$1 wm=$2 wp=$3
if [ "$hM" -lt "$wM" ] || { [ "$hM" -eq "$wM" ] && [ "$hm" -lt "$wm" ]; } ||
	{ [ "$hM" -eq "$wM" ] && [ "$hm" -eq "$wm" ] && [ "$hp" -lt "$wp" ]; }; then
	die "Go $want or newer is required (found $have). Upgrade from https://go.dev/dl/."
fi
step "go $have (go.mod wants $want)"

# ---- deps and build ----
step "go mod download"
go mod download || die "go mod download failed (network?)"

step "build bin/agentctl and bin/fakecloud"
mkdir -p bin
go build -o bin/agentctl ./cmd/agentctl || die "building agentctl failed"
go build -o bin/fakecloud ./cmd/fakecloud || die "building fakecloud failed"

# ---- smoke test ----
step "smoke test (temp workspace, temp identity)"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/agentctl-setup.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT INT TERM
export AGENTCTL_IDENTITY_FILE="$TMP/identity.txt"
export AGENTCTL_CACHE_DIR="$TMP/cache"
export AGENTCTL_USER=setup-smoke
unset AGENTCTL_IDENTITY AGENTCTL_WORKSPACE || true
AC="$ROOT/bin/agentctl"
mkdir -p "$TMP/ws"
cd "$TMP/ws"

"$AC" init --name smoke --member setup-smoke >/dev/null 2>&1 || die "smoke: agentctl init failed"
"$AC" agent create smoke-agent --kind custom --runtime none >/dev/null 2>&1 || die "smoke: agent create failed"
list=$("$AC" agents --json 2>&1) || die "smoke: agents --json failed: $list"
case "$list" in *smoke-agent*) ;; *) die "smoke: smoke-agent missing from agents --json: $list" ;; esac
"$AC" doctor >/dev/null 2>&1 || die "smoke: agentctl doctor failed (run bin/agentctl doctor in a workspace to see why)"
echo "   ok: init, agent create, agents --json, doctor"

cd "$ROOT"
cat <<NEXT

Setup done. Next:
  make test            unit tests (race detector)
  make lint            gofmt and go vet
  make e2e             end to end against fakecloud
  make demo            scripted tour against fakecloud
  AGENTS.md            the guide for coding agents; docs/for-agents.md for recipes
  docs/plans/          every PR adds a plan here
NEXT
