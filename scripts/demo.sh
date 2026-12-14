#!/usr/bin/env bash
# Scripted tour: a throwaway workspace, a fake GCP and a role bound to an agent.
# Nothing touches a real cloud. Used by `make demo`. Needs bin/agentctl and bin/fakecloud.
set -eu
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
[ -x "$ROOT/bin/agentctl" ] && [ -x "$ROOT/bin/fakecloud" ] || { echo "demo: run 'make build' first" >&2; exit 1; }
TMP="$(mktemp -d "${TMPDIR:-/tmp}/agentctl-demo.XXXXXX")"
FPID=""
cleanup() { [ -n "$FPID" ] && kill "$FPID" 2>/dev/null || true; rm -rf "$TMP"; }
trap cleanup EXIT INT TERM
export AGENTCTL_IDENTITY_FILE="$TMP/id.txt" AGENTCTL_CACHE_DIR="$TMP/cache" AGENTCTL_USER=demo
export AGENTCTL_GCP_ACCESS_TOKEN=fake-operator-token FAKECLOUD_QUIET=1
unset AGENTCTL_IDENTITY AGENTCTL_WORKSPACE || true
PORT=$(python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])' 2>/dev/null || echo 19101)
"$ROOT/bin/fakecloud" --gcp "127.0.0.1:$PORT" >"$TMP/fake.log" 2>&1 &
FPID=$!
for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do
	(echo >"/dev/tcp/127.0.0.1/$PORT") 2>/dev/null && break
	sleep 0.2
done
mkdir -p "$TMP/ws" && cd "$TMP/ws"
ac() { echo "\$ agentctl $*"; "$ROOT/bin/agentctl" "$@"; echo; }
URL="http://127.0.0.1:$PORT"
ac init --name demo --member demo
ac config set modules.gcp.project demo-proj
ac config set modules.gcp.access_token_env AGENTCTL_GCP_ACCESS_TOKEN
for k in iam_endpoint crm_endpoint iamcredentials_endpoint; do ac config set "modules.gcp.$k" "$URL"; done
ac agent create bot --kind custom --runtime none
ac role create bq-read -m gcp --set 'roles=[roles/bigquery.dataViewer]' --description "read BigQuery"
ac bind bot bq-read --dry-run
ac --yes bind bot bq-read
ac perms bot
ac audit
echo "Demo done. Everything above ran against fakecloud."
