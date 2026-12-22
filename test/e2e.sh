#!/usr/bin/env bash
# End-to-end test: drives the real agentctl binary through the whole product
# story against fake GCP/GitHub/Kubernetes servers (cmd/fakecloud) and, when
# available, an AWS emulator (moto).
#
#   ./test/e2e.sh                     # from the repo root (or `make e2e`)
#   AGENTCTL_AWS_ENDPOINT=http://127.0.0.1:4566 ./test/e2e.sh   # use a running emulator
#   AGENTCTL_E2E_KEEP=1 ./test/e2e.sh # keep the temp folder for debugging
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

# ---------- setup ----------
WORK="$(mktemp -d "${TMPDIR:-/tmp}/agentctl-e2e.XXXXXX")"
BIN="$ROOT/bin/agentctl"
FAKE="$ROOT/bin/fakecloud"
WS="$WORK/ws"
LOGS="$WORK/logs"
mkdir -p "$WS" "$LOGS" "$WORK/vars"

PIDS=()
CONTAINERS=()
cleanup() {
	local rc=$?
	# Stop agents started by the test (local processes and containers).
	if [ -x "$BIN" ] && [ -f "$WS/agentctl.yaml" ]; then
		for a in $( (cd "$WS" && "$BIN" agents --json 2>/dev/null) | python3 -c 'import json,sys
try:
    print(" ".join(a["name"] for a in json.load(sys.stdin)))
except Exception:
    pass' 2>/dev/null); do
			(cd "$WS" && "$BIN" agent stop "$a" >/dev/null 2>&1) || true
		done
	fi
	for p in "${PIDS[@]:-}"; do [ -n "$p" ] && kill "$p" 2>/dev/null || true; done
	for c in "${CONTAINERS[@]:-}"; do [ -n "$c" ] && docker rm -f "$c" >/dev/null 2>&1 || true; done
	if [ "${AGENTCTL_E2E_KEEP:-}" = "1" ]; then
		echo "kept $WORK"
	else
		rm -rf "$WORK"
	fi
	exit $rc
}
trap cleanup EXIT INT TERM

echo "== build"
go build -o "$BIN" ./cmd/agentctl
go build -o "$FAKE" ./cmd/fakecloud

export AGENTCTL_IDENTITY_FILE="$WORK/me.txt"
export AGENTCTL_CACHE_DIR="$WORK/cache"
export AGENTCTL_USER=e2e-user
unset AGENTCTL_IDENTITY AGENTCTL_WORKSPACE || true
export FAKECLOUD_QUIET=1
export AGENTCTL_GCP_ACCESS_TOKEN=fake-operator-token
# The operator's AWS credentials (the emulator accepts any).
export AWS_ACCESS_KEY_ID=test AWS_SECRET_ACCESS_KEY=test AWS_DEFAULT_REGION=us-east-1
unset AWS_PROFILE AWS_SESSION_TOKEN || true

freeport() { python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1]);s.close()'; }
waitport() { for _ in $(seq 1 100); do (echo >"/dev/tcp/127.0.0.1/$1") 2>/dev/null && return 0; sleep 0.2; done; return 1; }

GCP_PORT=$(freeport); GH_PORT=$(freeport); KUBE_PORT=$(freeport)
"$FAKE" --gcp "127.0.0.1:$GCP_PORT" --github "127.0.0.1:$GH_PORT" --github-key-out "$WORK/app.pem" \
	--kube "127.0.0.1:$KUBE_PORT" --kubeconfig-out "$WORK/kubeconfig" >"$LOGS/fakecloud.log" 2>&1 &
PIDS+=($!)
waitport "$GCP_PORT" && waitport "$GH_PORT" && waitport "$KUBE_PORT" || { echo "fakecloud did not start"; cat "$LOGS/fakecloud.log"; exit 1; }
GCP_URL="http://127.0.0.1:$GCP_PORT"; GH_URL="http://127.0.0.1:$GH_PORT"; KUBE_URL="http://127.0.0.1:$KUBE_PORT"

DOCKER=0
if command -v docker >/dev/null 2>&1 && docker version >/dev/null 2>&1; then DOCKER=1; fi
# Pull the sandbox image up front, with retries: registries time out now and then.
if [ "$DOCKER" = 1 ]; then
	for i in 1 2 3 4 5; do
		docker image inspect alpine:3 >/dev/null 2>&1 && break
		docker pull -q alpine:3 >/dev/null 2>&1 && break
		echo "docker pull alpine:3 failed (attempt $i), retrying" >&2
		sleep $((i * 5))
	done
fi

AWS=0
AWS_URL="${AGENTCTL_AWS_ENDPOINT:-}"
if [ -n "$AWS_URL" ]; then
	AWS=1
elif [ "$DOCKER" = 1 ]; then
	AWS_PORT=$(freeport)
	if cid=$(docker run -d --rm -p "127.0.0.1:$AWS_PORT:5000" -e MOTO_IAM_LOAD_MANAGED_POLICIES=true motoserver/moto 2>"$LOGS/moto.log"); then
		CONTAINERS+=("$cid")
		AWS_URL="http://127.0.0.1:$AWS_PORT"
		for _ in $(seq 1 150); do curl -fsS "$AWS_URL/moto-api/" >/dev/null 2>&1 && { AWS=1; break; }; sleep 0.2; done
	fi
fi
if [ "$AWS" = 1 ]; then echo "AWS emulator: $AWS_URL"; else echo "SKIP AWS: no emulator (set AGENTCTL_AWS_ENDPOINT or install docker)"; fi
[ "$DOCKER" = 1 ] || echo "SKIP docker runtime: docker not available"

# Seed the AWS action catalogue so the test never downloads policies.js.
# (agentctl keeps each module's cache in $AGENTCTL_CACHE_DIR/agentctl/<module>.)
mkdir -p "$AGENTCTL_CACHE_DIR/agentctl/aws"
cat >"$AGENTCTL_CACHE_DIR/agentctl/aws/actions.json" <<'EOF'
[{"id":"s3:GetObject","kind":"action","title":"Amazon S3"},
 {"id":"s3:PutObject","kind":"action","title":"Amazon S3"},
 {"id":"s3:ListBucket","kind":"action","title":"Amazon S3"},
 {"id":"sqs:SendMessage","kind":"action","title":"Amazon SQS"}]
EOF

# ---------- helpers ----------
ac() { (cd "$WS" && "$BIN" "$@"); }
fail() { echo "    FAIL: $*" >&2; exit 1; }
ok() { echo "    ok: $*"; }
has() { # has "haystack" "needle" "what"
	case "$1" in *"$2"*) ok "${3:-contains $2}" ;; *) printf '%s\n' "$1" | sed 's/^/      | /' >&2; fail "${3:-expected '$2'}" ;; esac
}
hasnt() {
	case "$1" in *"$2"*) printf '%s\n' "$1" | sed 's/^/      | /' >&2; fail "${3:-unexpected '$2'}" ;; *) ok "${3:-no $2}" ;; esac
}
# jcheck JSON 'python expression over d' 'what'
jcheck() {
	if printf '%s' "$1" | python3 -c 'import json,sys
d=json.load(sys.stdin)
sys.exit(0 if eval(sys.argv[1]) else 1)' "$2"; then ok "$3"; else printf '%s\n' "$1" | head -40 | sed 's/^/      | /' >&2; fail "$3 [$2]"; fi
}
# must_fail "what" cmd...: the command fails (within 10s, no hang) and prints output
must_fail() {
	local what=$1; shift
	local out rc
	set +e
	out=$(cd "$WS" && timeout 10 "$BIN" "$@" </dev/null 2>&1)
	rc=$?
	set -e
	[ "$rc" = 124 ] && fail "$what: hung (timeout)"
	[ "$rc" = 0 ] && { printf '%s\n' "$out" | sed 's/^/      | /' >&2; fail "$what: succeeded"; }
	LAST_OUT=$out
	ok "$what (exit $rc)"
}
save() { printf '%s' "$2" >"$WORK/vars/$1"; }
load() { cat "$WORK/vars/$1"; }
gcp_get() { curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer x" "$GCP_URL/v1/projects/proj-e2e/serviceAccounts/$1"; }
kube_get() { curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer fake-admin-token" "$KUBE_URL/api/v1/namespaces/$1"; }
kube_get_rbac() { curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer fake-admin-token" "$KUBE_URL/apis/rbac.authorization.k8s.io/v1/namespaces/$1"; }
aws_role_exists() { # prints yes/no
	curl -s "$AWS_URL/" -H 'Authorization: AWS4-HMAC-SHA256 Credential=test/20260101/us-east-1/iam/aws4_request, SignedHeaders=host, Signature=x' \
		--data "Action=GetRole&Version=2010-05-08&RoleName=$1" | grep -q "<RoleName>$1</RoleName>" && echo yes || echo no
}

RESULTS=()
FAILED=0
section() { # section "name" function
	local name=$1 fn=$2 rc
	# AGENTCTL_E2E_ONLY="16 17" runs just those sections (for a quick look)
	if [ -n "${AGENTCTL_E2E_ONLY:-}" ] && ! case " $AGENTCTL_E2E_ONLY " in *" ${name%%.*} "*) true ;; *) false ;; esac; then return 0; fi
	echo "== $name"
	set +e
	(set -e; "$fn")
	rc=$?
	set -e
	if [ "$rc" = 0 ]; then RESULTS+=("PASS  $name"); else RESULTS+=("FAIL  $name"); FAILED=$((FAILED + 1)); fi
}

# ---------- 1. workspace and team ----------
s1_team() {
	out=$(ac init --name e2e --member e2e-user)
	has "$out" "Created workspace" "init"
	[ -f "$WS/agentctl.yaml" ] && [ -f "$WS/state.age" ] || fail "workspace files missing"
	head -1 "$WS/state.age" | grep -q "BEGIN AGE ENCRYPTED FILE" || fail "state not age-armored"
	grep -q "^.agentctl/" "$WS/.gitignore" || fail ".gitignore missing .agentctl/"
	must_fail "init twice" init
	out=$(ac whoami --json)
	jcheck "$out" 'd["name"]=="e2e-user" and d["key"].startswith("age1")' "whoami"
	me=$(ac keygen 2>/dev/null)
	[ "$me" = "$(printf '%s' "$out" | python3 -c 'import json,sys;print(json.load(sys.stdin)["key"])')" ] || fail "keygen key differs from whoami"
	ok "keygen prints the same key"

	bobkey=$(AGENTCTL_IDENTITY_FILE="$WORK/bob.txt" "$BIN" keygen 2>/dev/null)
	ac team add bob "$bobkey" >/dev/null
	must_fail "team add duplicate" team add bob "$bobkey"
	must_fail "team add bad key" team add carol not-a-key
	out=$(cd "$WS" && AGENTCTL_IDENTITY_FILE="$WORK/bob.txt" "$BIN" whoami)
	has "$out" "bob" "bob is recognised"
	(cd "$WS" && AGENTCTL_IDENTITY_FILE="$WORK/bob.txt" "$BIN" agents >/dev/null) || fail "bob cannot read state"
	ok "bob can decrypt"
	bobsecret=$(grep AGE-SECRET-KEY "$WORK/bob.txt")
	(cd "$WS" && AGENTCTL_IDENTITY="$bobsecret" "$BIN" agents >/dev/null) || fail "AGENTCTL_IDENTITY does not work"
	ok "AGENTCTL_IDENTITY works"
	ac team remove bob >/dev/null
	set +e
	err=$(cd "$WS" && AGENTCTL_IDENTITY_FILE="$WORK/bob.txt" timeout 10 "$BIN" agents 2>&1)
	rc=$?
	set -e
	[ "$rc" != 0 ] || fail "bob can still read after removal"
	has "$err" "team add" "removed member gets a helpful error"
	must_fail "remove last member" team remove e2e-user
	out=$(ac team list --json)
	jcheck "$out" 'len(d)==1 and d[0]["name"]=="e2e-user"' "team list"
}

# ---------- 2. module config ----------
s2_config() {
	ac config set modules.gcp.project proj-e2e >/dev/null
	ac config set modules.gcp.access_token_env AGENTCTL_GCP_ACCESS_TOKEN >/dev/null
	for k in iam_endpoint crm_endpoint iamcredentials_endpoint; do ac config set "modules.gcp.$k" "$GCP_URL" >/dev/null; done
	ac config set modules.github.api_url "$GH_URL" >/dev/null
	ac config set modules.github.app_id 12345 >/dev/null
	ac config set modules.github.app_key_secret gh-app-key >/dev/null
	ac secret set gh-app-key <"$WORK/app.pem" >/dev/null
	printf 'ghp_fakebot' | ac secret set gh-pat-bot >/dev/null
	ac config set modules.kubernetes.kubeconfig "$WORK/kubeconfig" >/dev/null
	if [ "$AWS" = 1 ]; then
		ac config set modules.aws.endpoint "$AWS_URL" >/dev/null
		ac config set modules.aws.region us-east-1 >/dev/null
	fi
	mkdir -p "$WS/modules"
	cp examples/modules/agentctl-module-echo "$WS/modules/"
	chmod +x "$WS/modules/agentctl-module-echo"
	out=$(ac module list)
	has "$out" "UNTRUSTED" "untrusted workspace plugin is flagged"
	must_fail "not trusted" catalog echo
	ac module trust echo >/dev/null
	must_fail "unknown config key" config set bogus.key 1
	out=$(ac config show)
	has "$out" "proj-e2e" "config show"
	hasnt "$out" "BEGIN" "no private key in config"
	out=$(ac secret list)
	has "$out" "gh-app-key" "secret list"
	hasnt "$out" "PRIVATE KEY" "secret values hidden"
	grep -q "PRIVATE KEY" "$WS/state.age" && fail "secret visible in state.age"
	ok "secret not visible in state.age"
	out=$(ac module list --json)
	jcheck "$out" '{m["name"] for m in d} >= {"aws","gcp","github","kubernetes","echo"}' "module list has built-ins and echo plugin"
	for m in aws gcp github kubernetes echo; do
		out=$(ac module info "$m")
		has "$out" "Role spec" "module info $m"
	done
	must_fail "unknown module" module info nope

	# doctor: configured modules answer a cheap probe; the untrusted-then-trusted plugin loads.
	rc=0; out=$(ac doctor 2>&1) || rc=$?
	[ "$rc" = 0 ] || { printf '%s\n' "$out" | sed 's/^/      | /' >&2; fail "doctor exit $rc (want 0)"; }
	has "$out" "ok    module gcp" "doctor: gcp probe ok"
	has "$out" "ok    module github" "doctor: github probe ok"
	has "$out" "ok    module kubernetes" "doctor: kubernetes probe ok"
	has "$out" "ok    module echo        echo endpoint" "doctor: plugin check runs"
	hasnt "$out" "PRIVATE KEY" "doctor prints no secrets"
	if [ "$AWS" = 1 ]; then has "$out" "ok    module aws" "doctor: aws probe ok"; fi
	out=$(ac doctor --json)
	jcheck "$out" 'all(r["status"] != "fail" for r in d) and any(r["check"]=="identity" for r in d)' "doctor --json has no failures"
}

# ---------- 3. agents ----------
s3_agents() {
	cat >"$WORK/agent.sh" <<'EOF'
#!/bin/sh
# Test agent: records the credentials it can see, every second.
while true; do
	{
		echo "NAME=$AGENTCTL_AGENT_NAME"
		env | grep -E '^(AWS_PROFILE|AWS_SHARED_CREDENTIALS_FILE|CLOUDSDK_AUTH_ACCESS_TOKEN|GITHUB_TOKEN|KUBECONFIG|ECHO_TOKEN)=' | sort
		[ -n "${AWS_SHARED_CREDENTIALS_FILE:-}" ] && [ -f "$AWS_SHARED_CREDENTIALS_FILE" ] && echo "AWSFILE=present"
		[ -n "${KUBECONFIG:-}" ] && grep -q "token:" "$KUBECONFIG" 2>/dev/null && echo "KUBEFILE=present"
	} >"$SEEN.tmp"
	mv "$SEEN.tmp" "$SEEN"
	sleep 1
done
EOF
	chmod +x "$WORK/agent.sh"
	ac agent create agent-a --kind claude-code --runtime local --cmd "sh,$WORK/agent.sh" --env "SEEN=$WORK/seen-a" --label team=platform >/dev/null
	if [ "$DOCKER" = 1 ]; then
		ac agent create agent-b --kind custom --runtime docker --image alpine:3 --cmd "sleep,600" >/dev/null
	else
		ac agent create agent-b --kind custom --runtime none >/dev/null
	fi
	ac agent create agent-c --kind process --runtime none --description "runs in CI" >/dev/null
	must_fail "duplicate agent" agent create agent-a
	must_fail "bad agent name" agent create "Agent_A"
	must_fail "bad runtime" agent create agent-x --runtime vm
	out=$(ac agents --json)
	jcheck "$out" '[a["name"] for a in d]==["agent-a","agent-b","agent-c"] and all(a["status"]=="created" for a in d)' "three agents, all created"
	jcheck "$out" 'd[0]["kind"]=="claude-code" and d[0]["labels"]=={"team":"platform"}' "kind and labels stored"
	out=$(ac agents)
	has "$out" "NAME" "table header"
	must_fail "start none-runtime agent" agent start agent-c
}

# ---------- 4. roles, catalogue, bind ----------
s4_roles() {
	ac role create gcp-bq -m gcp --set 'roles=[roles/bigquery.dataViewer]' --description "read BigQuery" >/dev/null
	ac role create gh-ci -m github --set owner=acme --set 'repositories=[api, web]' --set 'permissions={contents: read, pull_requests: write}' >/dev/null
	ac role create gh-pat -m github --set auth=pat --set pat_secret=gh-pat-bot >/dev/null
	ac role create kube-view -m kubernetes --set namespace=team-a --set cluster_role=view >/dev/null
	ac role create kube-pods -m kubernetes --set namespace=team-a --set 'rules=[{apiGroups: [""], resources: [pods], verbs: [get, list]}]' >/dev/null
	ac role create echo-read -m echo --set 'scopes=[echo:read]' >/dev/null
	if [ "$AWS" = 1 ]; then
		ac role create s3-read -m aws --set 'managed_policies=[arn:aws:iam::aws:policy/AmazonS3ReadOnlyAccess]' --set 'actions=[s3:GetObject]' --set 'resources=[arn:aws:s3:::reports/*]' >/dev/null
		must_fail "aws role without permissions" role create aws-empty -m aws
		must_fail "aws role with a bad action" role create aws-bad -m aws --set 'actions=[notanaction]'
	fi
	must_fail "gcp role without roles" role create gcp-empty -m gcp
	must_fail "github role with bad level" role create gh-bad -m github --set owner=acme --set 'permissions={contents: admin}'
	must_fail "kube role without namespace" role create kube-bad -m kubernetes --set cluster_role=view
	must_fail "echo role with unknown scope" role create echo-bad -m echo --set 'scopes=[echo:nope]'
	must_fail "duplicate role" role create gcp-bq -m gcp --set 'roles=[roles/viewer]'
	must_fail "gcp role with a typo'd permission" role create gcp-typo -m gcp --set 'roles=[roles/bigquery.dataViewr]'
	has "$LAST_OUT" "did you mean roles/bigquery.dataViewer" "typo suggests the right role"
	must_fail "github role with a typo'd level" role create gh-typo -m github --set owner=acme --set 'permissions={contents: raed}'
	ac role create gcp-typo -m gcp --set 'roles=[roles/bigquery.dataViewr]' --no-check >/dev/null || fail "--no-check did not bypass the check"
	ac role delete gcp-typo >/dev/null
	out=$(ac role list --json)
	jcheck "$out" 'len(d)==(7 if '"$AWS"' else 6)' "role list count"

	# Catalogue search, per module.
	out=$(ac catalog gcp bigquery --json)
	jcheck "$out" 'any(p["id"].startswith("roles/bigquery") for p in d) and all("bigquery" in (p["id"]+p.get("title","")+p.get("description","")).lower() for p in d)' "catalog gcp bigquery"
	out=$(ac catalog github contents --json)
	jcheck "$out" 'any(p["id"].startswith("contents") for p in d)' "catalog github contents"
	out=$(ac catalog kubernetes pods --json)
	jcheck "$out" 'any("pods" in p["id"] for p in d)' "catalog kubernetes pods"
	out=$(ac catalog echo chan --json)
	jcheck "$out" 'len(d)==2' "catalog echo chan"
	if [ "$AWS" = 1 ]; then
		out=$(ac catalog aws s3 get --limit 0 --json 2>/dev/null)
		jcheck "$out" 'any(p["id"]=="s3:GetObject" for p in d)' "catalog aws s3 get (from seeded cache)"
		out=$(ac catalog aws AmazonS3ReadOnly --json 2>/dev/null)
		jcheck "$out" 'any(p["kind"]=="policy" for p in d)' "catalog aws managed policies"
	fi
	out=$(ac catalog gcp --limit 3 2>&1)
	has "$out" "of" "catalog --limit reports truncation"

	# Dry run creates nothing.
	out=$(ac bind agent-a gcp-bq --dry-run)
	has "$out" "+ create" "gcp dry-run plan"
	[ "$(gcp_get ag-agent-a--gcp-bq@proj-e2e.iam.gserviceaccount.com)" = 404 ] || fail "dry-run created a GCP service account"
	ok "gcp dry-run created nothing"
	out=$(ac bind agent-a kube-pods --dry-run)
	has "$out" "+ create" "kube dry-run plan"
	[ "$(kube_get team-a/serviceaccounts/agentctl-agent-a)" = 404 ] || fail "dry-run created a ServiceAccount"
	ok "kube dry-run created nothing"
	if [ "$AWS" = 1 ]; then
		out=$(ac bind agent-a s3-read --dry-run)
		has "$out" "+ create" "aws dry-run plan"
		[ "$(aws_role_exists agentctl-agent-a--s3-read)" = no ] || fail "aws dry-run created the role"
		ok "aws dry-run created nothing"
	fi
	st=$(ac agent show agent-a --json)
	jcheck "$st" 'not d["roles"]' "nothing bound after dry runs"

	# Apply.
	for r in gcp-bq gh-ci kube-view kube-pods echo-read; do ac bind agent-a "$r" -y >/dev/null 2>&1 || fail "bind agent-a $r"; done
	[ "$AWS" = 1 ] && { ac bind agent-a s3-read -y >/dev/null 2>&1 || fail "bind agent-a s3-read"; }
	ok "agent-a bound to all roles"
	[ "$(gcp_get ag-agent-a--gcp-bq@proj-e2e.iam.gserviceaccount.com)" = 200 ] || fail "GCP service account missing after bind"
	[ "$(kube_get team-a/serviceaccounts/agentctl-agent-a)" = 200 ] || fail "ServiceAccount missing after bind"
	[ "$(kube_get_rbac team-a/roles/agentctl-agent-a--kube-pods)" = 200 ] || fail "Role missing after bind"
	[ "$(kube_get_rbac team-a/rolebindings/agentctl-agent-a--kube-view)" = 200 ] || fail "RoleBinding missing after bind"
	if [ "$AWS" = 1 ]; then [ "$(aws_role_exists agentctl-agent-a--s3-read)" = yes ] || fail "IAM role missing after bind"; fi
	ok "cloud resources exist"

	for r in gcp-bq gh-pat kube-pods echo-read; do ac bind agent-b "$r" -y >/dev/null 2>&1 || fail "bind agent-b $r"; done
	[ "$AWS" = 1 ] && { ac bind agent-b s3-read -y >/dev/null 2>&1 || fail "bind agent-b s3-read"; }
	ac bind agent-c gh-ci -y >/dev/null 2>&1 || fail "bind agent-c gh-ci"
	ok "agent-b and agent-c bound"

	out=$(ac sync -y 2>&1)
	has "$out" "in sync" "sync is a no-op right after binding"

	# Role update + sync applies the change.
	out=$(ac role update kube-pods --set 'rules=[{apiGroups: [""], resources: [pods, pods/log], verbs: [get, list, watch]}]')
	has "$out" "agentctl sync" "role update points at sync"
	out=$(ac sync -y 2>&1)
	has "$out" "Synced" "sync applied the update"
	role=$(curl -s -H "Authorization: Bearer fake-admin-token" "$KUBE_URL/apis/rbac.authorization.k8s.io/v1/namespaces/team-a/roles/agentctl-agent-a--kube-pods")
	jcheck "$role" '"watch" in d["rules"][0]["verbs"] and "pods/log" in d["rules"][0]["resources"]' "Role updated in the cluster"
	out=$(ac sync -y 2>&1)
	has "$out" "in sync" "second sync is a no-op"

	# role add / remove edit single permissions without rewriting the spec.
	out=$(ac role add gcp-bq roles/bigquery.dataEditor)
	has "$out" "Added 1 permission(s) to gcp-bq. 2 agent(s) are bound: run \`agentctl sync\` to apply." "role add reports the bound agents"
	out=$(ac role show gcp-bq)
	has "$out" "roles/bigquery.dataEditor" "role show lists the added role"
	has "$out" "roles/bigquery.dataViewer" "role add kept the existing role"
	must_fail "role add with a typo'd permission" role add gcp-bq roles/bigquery.dataEditr
	has "$LAST_OUT" "did you mean roles/bigquery.dataEditor" "role add suggests the right role"
	ac role add gcp-bq roles/not.checked --no-check >/dev/null || fail "role add --no-check"
	ac role remove gcp-bq roles/not.checked roles/bigquery.dataEditor >/dev/null || fail "role remove"
	out=$(ac role show gcp-bq)
	hasnt "$out" "roles/bigquery.dataEditor" "role remove dropped the role"
	has "$out" "roles/bigquery.dataViewer" "role remove kept the other role"
	must_fail "role remove of an absent permission" role remove gcp-bq roles/bigquery.dataEditor
	has "$LAST_OUT" "roles/bigquery.dataEditor is not in this role" "role remove names the absent permission"
	ac role add gh-ci contents:write issues:read >/dev/null || fail "role add github"
	out=$(ac role show gh-ci --json)
	jcheck "$out" 'd["role"]["spec"]["permissions"]=={"contents":"write","pull_requests":"write","issues":"read"}' "github role add replaces the level"
	ac role remove gh-ci issues >/dev/null || fail "role remove github by name"
	ac role add gh-ci contents:read >/dev/null || fail "restore github level"
	# A kubernetes role binds one ClusterRole: adding one replaces it, removing the only one is refused.
	ac role add kube-view edit >/dev/null || fail "kubernetes role add replaces the cluster_role"
	out=$(ac --json role show kube-view)
	jcheck "$out" 'd["role"]["spec"]["cluster_role"]=="edit"' "k8s cluster_role replaced"
	must_fail "kubernetes role remove of the only cluster_role" role remove kube-view edit
	has "$LAST_OUT" "only permission" "k8s remove explains the role needs a permission"
	ac role add kube-view view >/dev/null || fail "restore k8s cluster_role"
	# The echo plugin declares the edit and permissions capabilities.
	ac role add echo-read echo:write >/dev/null || fail "plugin role add"
	ac role show echo-read | grep -q -- "- echo:write" || fail "plugin role add saved echo:write"
	must_fail "plugin role add with a typo" role add echo-read echo:wrte
	has "$LAST_OUT" "did you mean echo:write" "plugin catalogue check suggests the closest id"
	ac role remove echo-read echo:write >/dev/null || fail "plugin role remove"
	must_fail "plugin role remove of an absent id" role remove echo-read echo:write
	ok "plugin role add/remove round trip"
	out=$(ac sync --check 2>&1) || fail "sync --check after role add/remove round trip: $out"
	if [ "$AWS" = 1 ]; then
		ac role add s3-read s3:ListBucket >/dev/null || fail "role add aws action"
		out=$(ac role show s3-read --json)
		jcheck "$out" '"s3:ListBucket" in d["role"]["spec"]["actions"] and "s3:GetObject" in d["role"]["spec"]["actions"]' "aws action added next to the existing one"
		ac role remove s3-read s3:ListBucket >/dev/null || fail "role remove aws action"
		out=$(ac role show s3-read --json)
		jcheck "$out" 'd["role"]["spec"]["actions"]==["s3:GetObject"]' "aws action removed"
	fi

	# unused: a report, always exit 0. moto does not implement the IAM
	# access report calls, so for AWS a clean per-binding error is expected.
	out=$(ac unused agent-a 2>&1) || fail "unused exited non-zero: $out"
	has "$out" "gcp / gcp-bq" "unused lists the gcp binding"
	has "$out" "not supported for gcp" "unused: gcp is not supported"
	has "$out" "fictional usage data" "unused: the echo plugin reports usage"
	if [ "$AWS" = 1 ]; then
		has "$out" "aws / s3-read" "unused lists the aws binding"
		has "$out" "generate service last accessed details" "unused reports the unsupported emulator call per binding"
	fi
	out=$(ac unused agent-a --json --since 30d) || fail "unused --json exited non-zero"
	jcheck "$out" 'len(d)>=5 and all("module" in r and "role" in r for r in d)' "unused --json rows"
	must_fail "unused with a bad --since" unused agent-a --since soon
	must_fail "unused for an unknown agent" unused nobody

	# Drift detection: sync --check is read-only and exits 2 on drift.
	rc=0; out=$(ac sync --check 2>&1) || rc=$?
	[ "$rc" = 0 ] || fail "sync --check exit $rc after sync (want 0): $out"
	has "$out" "a / kube-pods: in sync" "sync --check: everything in sync, exit 0"
	ac role update kube-pods --set 'rules=[{apiGroups: [""], resources: [pods], verbs: [get, list]}]' >/dev/null
	rc=0; out=$(ac sync --check 2>&1) || rc=$?
	[ "$rc" = 2 ] || fail "sync --check exit $rc after role update (want 2): $out"
	has "$out" "agent-a / kube-pods: drift" "sync --check reports the drifted binding"
	hasnt "$out" "error:" "drift exit has no error line"
	out=$(ac sync --check --json) || true
	jcheck "$out" 'any(r["agent"]=="agent-a" and r["role"]=="kube-pods" and r["status"]=="drift" and r["changes"] for r in d) and any(r["status"]=="in_sync" for r in d)' "sync --check --json statuses"
	rc=0; ac sync --check --agent agent-c >/dev/null 2>&1 || rc=$?
	[ "$rc" = 0 ] || fail "sync --check --agent agent-c exit $rc (want 0: it has no kube-pods)"
	ok "sync --check --agent filter"
	ac sync -y >/dev/null 2>&1 || fail "sync -y after drift"
	rc=0; ac sync --check >/dev/null 2>&1 || rc=$?
	[ "$rc" = 0 ] || fail "sync --check exit $rc after sync -y (want 0)"
	ok "sync -y clears the drift"
	ac role update kube-pods --set 'rules=[{apiGroups: [""], resources: [pods, pods/log], verbs: [get, list, watch]}]' >/dev/null
	ac sync -y >/dev/null 2>&1 || fail "sync -y restoring kube-pods"

	# Time-boxed binding: expires, then `expire` removes it.
	must_fail "bind --for beyond 90 days" bind agent-c echo-read --for 91d
	ac bind agent-c echo-read --for 1s -y >/dev/null 2>&1 || fail "bind agent-c echo-read --for 1s"
	out=$(ac perms agent-c)
	has "$out" "role echo-read  (" "perms shows the expiry"
	sleep 2
	out=$(ac expire -y 2>&1)
	has "$out" "Removed  agent-c / echo-read" "expire removed the expired binding"
	st=$(ac agent show agent-c --json)
	jcheck "$st" 'all(r["role"]!="echo-read" for r in d["roles"]) and any(r["role"]=="gh-ci" for r in d["roles"])' "only the expired binding is gone"
	out=$(ac expire -y)
	has "$out" "No expired bindings" "expire with nothing to do"
}

# ---------- 5. permissions, credentials, sandboxes ----------
s5_creds() {
	out=$(ac perms agent-a --json)
	jcheck "$out" '{p["module"] for p in d} >= {"gcp","github","kubernetes","echo"} and not any(p.get("error") for p in d)' "perms agent-a covers every module, no errors"
	jcheck "$out" 'any("roles/bigquery.dataViewer" in i for p in d if p["module"]=="gcp" for i in p["items"])' "gcp effective role"
	jcheck "$out" 'any("contents" in i for p in d if p["module"]=="github" for i in p["items"])' "github effective permission"
	jcheck "$out" 'any("watch" in i for p in d if p["role"]=="kube-pods" for i in p["items"])' "kube effective rules (after update)"
	if [ "$AWS" = 1 ]; then
		jcheck "$out" 'any("AmazonS3ReadOnlyAccess" in i for p in d if p["module"]=="aws" for i in p["items"])' "aws effective managed policy"
	fi
	out=$(ac perms agent-a -m kubernetes --json)
	jcheck "$out" 'all(p["module"]=="kubernetes" for p in d) and len(d)==2' "perms --module filter"
	out=$(ac agent show agent-a)
	has "$out" "[GCP]" "agent show groups by module"
	out=$(ac agent show agent-a --json)
	jcheck "$out" 'd["agent"]["name"]=="agent-a" and len(d["roles"])==(6 if '"$AWS"' else 5)' "agent show --json"

	out=$(ac creds agent-a 2>"$WORK/creds.err")
	has "$out" "export CLOUDSDK_AUTH_ACCESS_TOKEN=" "creds env: gcp token"
	has "$out" "export GITHUB_TOKEN=" "creds env: github token"
	has "$out" "export KUBECONFIG=" "creds env: kubeconfig"
	has "$out" "export ECHO_TOKEN=" "creds env: echo plugin"
	[ "$AWS" = 1 ] && has "$out" "export AWS_PROFILE=" "creds env: aws profile"
	out=$(ac creds agent-a --format json)
	jcheck "$out" '"kubeconfig" in d["files"] and d["env"]["AGENTCTL_AGENT_NAME"]=="agent-a"' "creds json"
	out=$(ac creds agent-a --format dotenv)
	has "$out" "AGENTCTL_AGENT_ID=ag_" "creds dotenv"
	out=$(ac creds agent-a -m github --format json)
	jcheck "$out" '"GITHUB_TOKEN" in d["env"] and "CLOUDSDK_AUTH_ACCESS_TOKEN" not in d["env"]' "creds --module filter"
	# The token is scoped as the role says.
	tok=$(ac creds agent-a -m github --format json | python3 -c 'import json,sys;print(json.load(sys.stdin)["env"]["GITHUB_TOKEN"])')
	[ -n "$tok" ] || fail "no github token"
	out=$(ac run agent-a -- sh -c 'echo "token=$GITHUB_TOKEN name=$AGENTCTL_AGENT_NAME"; cat "$KUBECONFIG" | grep -c token:')
	has "$out" "name=agent-a" "run passes agent env"
	has "$out" "token=ghs_" "run passes github token"
	if [ "$AWS" = 1 ]; then
		out=$(ac run agent-a -- sh -c 'echo "key=[$AWS_ACCESS_KEY_ID] profile=$AWS_PROFILE"; grep -c aws_session_token "$AWS_SHARED_CREDENTIALS_FILE"')
		has "$out" "key=[]" "run blanks the operator's AWS keys"
		has "$out" "profile=s3-read" "run sets the AWS profile"
	fi
	set +e
	ac run agent-a -- sh -c 'exit 7' >/dev/null 2>&1
	rc=$?
	set -e
	[ "$rc" = 7 ] || fail "run did not pass through exit code (got $rc)"
	ok "run passes through exit codes"

	# Start the local agent; it must see its credentials.
	ac agent start agent-a >/dev/null
	for _ in $(seq 1 50); do [ -s "$WORK/seen-a" ] && break; sleep 0.2; done
	seen=$(cat "$WORK/seen-a" 2>/dev/null || true)
	has "$seen" "NAME=agent-a" "local agent is running"
	has "$seen" "CLOUDSDK_AUTH_ACCESS_TOKEN=ya29" "local agent sees gcp token"
	has "$seen" "GITHUB_TOKEN=ghs_" "local agent sees github token"
	has "$seen" "KUBEFILE=present" "local agent reads its kubeconfig"
	has "$seen" "ECHO_TOKEN=" "local agent sees echo token"
	[ "$AWS" = 1 ] && has "$seen" "AWSFILE=present" "local agent sees aws credentials file"
	out=$(ac agents --json)
	jcheck "$out" '[a["status"] for a in d if a["name"]=="agent-a"]==["running"]' "agent-a running"
	must_fail "start twice" agent start agent-a
	logs=$(ac agent logs agent-a)
	ok "agent logs readable (${#logs} bytes)"

	if [ "$DOCKER" = 1 ]; then
		ac agent start agent-b >/dev/null
		out=$(ac agents --json)
		jcheck "$out" '[a["status"] for a in d if a["name"]=="agent-b"]==["running"]' "agent-b container running"
		cid=$(printf '%s' "$out" | python3 -c 'import json,sys;print([a["runtime"]["handle"] for a in json.load(sys.stdin) if a["name"]=="agent-b"][0])')
		in=$(docker exec "$cid" cat /run/agentctl/credentials.env)
		has "$in" "AGENTCTL_AGENT_NAME=agent-b" "container sees credentials.env"
		has "$in" "GITHUB_TOKEN=ghp_fakebot" "container sees the PAT"
		has "$in" "KUBECONFIG=/run/agentctl/kubeconfig" "paths point inside the container"
		env=$(docker exec "$cid" env)
		has "$env" "CLOUDSDK_AUTH_ACCESS_TOKEN=ya29" "container env has gcp token"
		docker exec "$cid" test -s /run/agentctl/kubeconfig || fail "kubeconfig not mounted"
		ok "kubeconfig mounted"
		ps=$(ps -eo args | grep -c "ya29" || true)
		[ "$ps" -le 1 ] || fail "token visible in process list"
		ok "tokens not on any command line"
	fi

	# Refresh rewrites credential files of running agents.
	before=$(md5sum "$WS/.agentctl/agents/"*/credentials/credentials.env | sort)
	out=$(ac refresh)
	has "$out" "agent-a: refreshed" "refresh agent-a"
	[ "$DOCKER" = 1 ] && has "$out" "agent-b: refreshed" "refresh agent-b"
	after=$(md5sum "$WS/.agentctl/agents/"*/credentials/credentials.env | sort)
	[ "$before" != "$after" ] || fail "refresh did not change credentials"
	ok "credentials changed"
	# Local agents: files 0600. Docker agents: files 0644 so a non-root container
	# user can read the mount, but the agent folder above is 0700 on the host.
	for d in "$WS/.agentctl/agents/"*/; do
		[ "$(stat -c %a "$d")" = 700 ] || fail "agent folder $d is $(stat -c %a "$d"), want 700"
		f="$d/credentials/credentials.env"
		[ -f "$f" ] || continue
		p=$(stat -c %a "$f")
		[ "$p" = 600 ] || [ "$p" = 644 ] || fail "credential file $f is $p"
	done
	ok "credential files are private on the host (agent folders 0700)"

	# Stop wipes credentials.
	aid=$(ac agents --json | python3 -c 'import json,sys;print([a["id"] for a in json.load(sys.stdin) if a["name"]=="agent-a"][0])')
	save agent-a-id "$aid"
	ac agent stop agent-a >/dev/null
	[ ! -e "$WS/.agentctl/agents/$aid/credentials" ] || fail "stop left credentials behind"
	ok "stop wiped credentials"
	out=$(ac agents --json)
	jcheck "$out" '[a["status"] for a in d if a["name"]=="agent-a"]==["stopped"]' "agent-a stopped"
	sleep 1.5
	m1=$(stat -c %Y "$WORK/seen-a"); sleep 2; m2=$(stat -c %Y "$WORK/seen-a")
	[ "$m1" = "$m2" ] || fail "agent-a process still running after stop"
	ok "agent-a process is gone"
	if [ "$DOCKER" = 1 ]; then
		ac agent stop agent-b >/dev/null
		docker ps -q --filter "label=agentctl.name=agent-b" | grep -q . && fail "container still running"
		ok "agent-b container removed"
	fi
}

# ---------- 6. delete, orphans, adopt, purge ----------
s6_lifecycle() {
	out=$(ac agent delete agent-a --keep-resources)
	has "$out" "Deleted agent agent-a" "delete agent-a keeping resources"
	[ ! -e "$WS/.agentctl/agents/$(load agent-a-id)" ] || fail "agent folder left behind"
	orph=$(ac orphan list --json)
	# github (App tokens) and echo? echo creates a token id, so it is kept. GitHub has nothing to keep.
	jcheck "$orph" 'all(o["former_agent"]=="agent-a" for o in d) and "github" not in {o["module"] for o in d}' "orphans from agent-a, none for github"
	jcheck "$orph" '{o["role_name"] for o in d} >= {"gcp-bq","kube-view","kube-pods"}' "gcp and kube resources kept"
	[ "$(gcp_get ag-agent-a--gcp-bq@proj-e2e.iam.gserviceaccount.com)" = 200 ] || fail "keep mode deleted the GCP service account"
	[ "$(kube_get_rbac team-a/roles/agentctl-agent-a--kube-pods)" = 200 ] || fail "keep mode deleted the Role"
	if [ "$AWS" = 1 ]; then
		jcheck "$orph" '"s3-read" in {o["role_name"] for o in d}' "aws role kept"
		[ "$(aws_role_exists agentctl-agent-a--s3-read)" = yes ] || fail "keep mode deleted the IAM role"
	fi
	ok "resources still exist"

	# A new agent adopts every orphan.
	ac agent create agent-d --runtime none >/dev/null
	for row in $(printf '%s' "$orph" | python3 -c 'import json,sys
for o in json.load(sys.stdin): print(o["id"]+":"+o["role_name"])'); do
		id=${row%%:*}; role=${row#*:}
		must_fail "adopt into the wrong role" bind agent-d "$( [ "$role" = gcp-bq ] && echo kube-view || echo gcp-bq )" --adopt "$id" -y
		ac bind agent-d "$role" --adopt "$id" -y >/dev/null 2>&1 || fail "adopt $id ($role)"
	done
	ok "agent-d adopted the orphans"
	out=$(ac orphan list --json)
	jcheck "$out" 'd==[]' "no orphans left"
	out=$(ac perms agent-d --json)
	jcheck "$out" 'not any(p.get("error") for p in d) and {"gcp-bq","kube-pods"} <= {p["role"] for p in d}' "agent-d has the adopted permissions"
	out=$(ac creds agent-d -m gcp --format json)
	jcheck "$out" 'd["env"]["CLOUDSDK_AUTH_ACCESS_TOKEN"].startswith("ya29")' "agent-d gets tokens for the adopted service account"

	# Delete agent-b with its resources.
	out=$(ac agent delete agent-b --delete-resources -y)
	has "$out" "Deleted agent agent-b" "delete agent-b with resources"
	[ "$(gcp_get ag-agent-b--gcp-bq@proj-e2e.iam.gserviceaccount.com)" = 404 ] || fail "GCP service account of agent-b still exists"
	[ "$(kube_get team-a/serviceaccounts/agentctl-agent-b)" = 404 ] || fail "ServiceAccount of agent-b still exists"
	[ "$(kube_get_rbac team-a/roles/agentctl-agent-b--kube-pods)" = 404 ] || fail "Role of agent-b still exists"
	if [ "$AWS" = 1 ]; then [ "$(aws_role_exists agentctl-agent-b--s3-read)" = no ] || fail "IAM role of agent-b still exists"; fi
	ok "agent-b's cloud resources are gone"
	if [ "$DOCKER" = 1 ]; then
		docker ps -aq --filter "label=agentctl.name=agent-b" | grep -q . && fail "agent-b container left behind"
		ok "no agent-b container"
	fi

	# Unbind keep → orphan → purge.
	ac unbind agent-d kube-pods --keep-resources >/dev/null
	oid=$(ac orphan list --json | python3 -c 'import json,sys;print(json.load(sys.stdin)[0]["id"])')
	must_fail "purge without --yes (no terminal)" orphan purge "$oid"
	has "$LAST_OUT" "--yes" "purge explains --yes"
	ac orphan purge "$oid" -y >/dev/null
	[ "$(kube_get_rbac team-a/roles/agentctl-agent-a--kube-pods)" = 404 ] || fail "purge left the Role"
	ok "orphan purged"

	# Roles survive agents; delete is blocked while bound.
	must_fail "delete bound role" role delete gcp-bq
	has "$LAST_OUT" "agent-d" "error names the bound agent"
	ac unbind agent-d gcp-bq --delete-resources -y >/dev/null
	[ "$(gcp_get ag-agent-a--gcp-bq@proj-e2e.iam.gserviceaccount.com)" = 404 ] || fail "unbind --delete-resources left the service account"
	ok "unbind deleted the adopted service account"
	ac role delete gcp-bq >/dev/null
	out=$(ac role list --json)
	jcheck "$out" '"gcp-bq" not in [r["name"] for r in d]' "role deleted"
	must_fail "bind unknown role" bind agent-d gcp-bq -y
}

# ---------- 7. audit ----------
s7_audit() {
	out=$(ac audit --limit 0 --json)
	jcheck "$out" 'all(e["actor"] in ("e2e-user",) for e in d)' "every entry has the actor"
	jcheck "$out" '[e["action"] for e in d][:1]==["team.add"]' "audit starts with team.add"
	python3 - "$out" <<'EOF' || fail "audit order"
import json, sys
acts = [(e["action"], e["target"]) for e in json.loads(sys.argv[1])]
want = [("team.add","bob"),("team.remove","bob"),("secret.set","gh-app-key"),("agent.create","agent-a"),
        ("role.create","gcp-bq"),("bind","agent-a/gcp-bq"),("role.update","kube-pods"),("bind.sync","agent-a/kube-pods"),
        ("agent.start","agent-a"),("agent.stop","agent-a"),("agent.delete","agent-a"),("bind","agent-d/gcp-bq"),
        ("agent.delete","agent-b"),("orphan.purge",None),("role.delete","gcp-bq")]
i = 0
for a in acts:
    if i < len(want) and a[0] == want[i][0] and (want[i][1] is None or a[1] == want[i][1]):
        i += 1
if i != len(want):
    print("missing in order:", want[i], file=sys.stderr); sys.exit(1)
adopt = [e for e in json.loads(sys.argv[1]) if e["action"] == "bind" and e["detail"].startswith("adopted")]
if not adopt:
    print("no adopt entry", file=sys.stderr); sys.exit(1)
EOF
	ok "audit has the expected sequence"
	out=$(ac audit --agent agent-d --json)
	jcheck "$out" 'd and all(e["target"].startswith("agent-d") for e in d)' "audit --agent filter"
}

# ---------- 8. non-interactive safety ----------
s8_safety() {
	ac agent create agent-e --runtime none >/dev/null
	ac role create echo-e -m echo --set 'scopes=[echo:write]' >/dev/null
	must_fail "bind needs --yes without a terminal" bind agent-e echo-e
	has "$LAST_OUT" "--yes" "bind explains --yes"
	ac bind agent-e echo-e -y >/dev/null
	must_fail "delete agent with resources and --yes but no mode" agent delete agent-e -y
	has "$LAST_OUT" "--delete-resources" "delete names the flags"
	must_fail "delete agent with resources, no terminal" agent delete agent-e
	must_fail "unbind with resources, no terminal" unbind agent-e echo-e
	must_fail "both modes" agent delete agent-e --keep-resources --delete-resources
	out=$(ac agents --json)
	jcheck "$out" '"agent-e" in [a["name"] for a in d]' "agent-e still exists after refused deletes"
	ac agent create agent-f --runtime none >/dev/null
	must_fail "delete agent without resources, no terminal" agent delete agent-f
	ac agent delete agent-f -y >/dev/null
	ok "delete -y works when there is nothing in the cloud"
	# Interactive prompts in a real terminal: bind asks y/N, delete asks delete/keep/cancel.
	ac agent create agent-g --runtime none >/dev/null
	python3 - "$BIN" "$WS" <<'PY' || fail "interactive prompts"
import os, pty, select, sys, time
binary, ws = sys.argv[1], sys.argv[2]
def talk(args, answers):
    pid, fd = pty.fork()
    if pid == 0:
        os.chdir(ws); os.execv(binary, [binary] + args)
    out = b""; pending = list(answers)
    end = time.time() + 20
    while time.time() < end:
        r, _, _ = select.select([fd], [], [], 0.2)
        if fd in r:
            try: data = os.read(fd, 4096)
            except OSError: break
            if not data: break
            out += data
            if pending and pending[0][0].encode() in out.split(b"\x00")[-1]:
                os.write(fd, pending.pop(0)[1].encode()); out += b"\x00"
    _, st = os.waitpid(pid, 0)
    return os.WEXITSTATUS(st), out.replace(b"\x00", b"").decode("utf-8", "replace")
rc, out = talk(["bind", "agent-g", "echo-e"], [("[y/N]", "n\n")])
assert rc != 0 and "aborted" in out, ("bind n", rc, out)
rc, out = talk(["bind", "agent-g", "echo-e"], [("[y/N]", "y\n")])
assert rc == 0 and "Bound agent-g" in out, ("bind y", rc, out)
rc, out = talk(["agent", "delete", "agent-g"], [("> ", "3\n")])
assert rc != 0 and "aborted" in out, ("delete cancel", rc, out)
rc, out = talk(["agent", "delete", "agent-g"], [("> ", "keep\n")])
assert rc == 0 and "keep" in out, ("delete keep", rc, out)
print("    ok: interactive bind and delete prompts work")
PY
	out=$(ac orphan list --json)
	jcheck "$out" 'any(o["former_agent"]=="agent-g" for o in d)' "interactive keep made an orphan"
	ac agent delete agent-e --delete-resources -y >/dev/null
	must_fail "unknown agent" agent show nobody
	must_fail "unknown command" frobnicate
	out=$(cd "$WORK" && timeout 10 "$BIN" agents 2>&1 || true)
	has "$out" "agentctl init" "outside a workspace: points at init"
	out=$(cd "$WORK" && AGENTCTL_WORKSPACE="$WS" timeout 10 "$BIN" agents)
	has "$out" "agent-c" "AGENTCTL_WORKSPACE works"
	out=$(cd "$WS" && timeout 10 "$BIN" </dev/null)
	has "$out" "agentctl" "no args without a terminal prints help"
}

# ---------- 9. TUI ----------
s9_tui() {
	python3 - "$BIN" "$WS" <<'EOF' || fail "TUI smoke test"
import os, pty, select, sys, time, struct, fcntl, termios, re
binary, ws = sys.argv[1], sys.argv[2]
pid, fd = pty.fork()
if pid == 0:
    os.chdir(ws)
    os.environ["TERM"] = "xterm-256color"
    os.execv(binary, [binary, "tui"])
fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", 30, 110, 0, 0))
buf = b""
def pump(secs):
    global buf
    end = time.time() + secs
    while time.time() < end:
        r, _, _ = select.select([fd], [], [], 0.1)
        if fd in r:
            try:
                data = os.read(fd, 65536)
            except OSError:
                return False
            if not data:
                return False
            buf += data
            # Answer terminal queries (background colour, cursor position).
            if b"\x1b]11;?" in data:
                os.write(fd, b"\x1b]11;rgb:0000/0000/0000\x1b\\")
            if b"\x1b[6n" in data:
                os.write(fd, b"\x1b[1;1R")
    return True
pump(2.5)
text = re.sub(rb"\x1b\[[0-9;?]*[a-zA-Z]|\x1b\][^\x07\x1b]*(\x07|\x1b\\\\)", b"", buf).decode("utf-8", "replace")
for want in ("agent-c", "agent-d"):
    if want not in text:
        print("TUI output missing", want, file=sys.stderr); print(text[-2000:], file=sys.stderr); sys.exit(1)
os.write(fd, b"q")
alive = pump(3)
_, status = os.waitpid(pid, 0)
if os.WEXITSTATUS(status) != 0 or b"panic" in buf:
    print("TUI exit", status, file=sys.stderr); sys.exit(1)
print("    ok: TUI showed agents and quit cleanly")
EOF
}

# ---------- 10. network listener: a docker agent over TLS ----------
s10_listener() {
	if [ "$DOCKER" != 1 ]; then echo "    SKIP: docker not available"; return 0; fi
	local port cid spid
	port=$(freeport)
	ac config set control.listen ":$port" >/dev/null
	ac agent create agent-tls --kind custom --runtime docker --image alpine:3 --cmd "sleep,600" >/dev/null
	( cd "$WS" && exec "$BIN" serve ) >"$LOGS/serve-tls.log" 2>&1 &
	spid=$!
	trap 'kill "$spid" 2>/dev/null; docker rm -f "$(docker ps -aq --filter label=agentctl.name=agent-tls)" >/dev/null 2>&1' EXIT
	waitport "$port" || { cat "$LOGS/serve-tls.log"; fail "serve did not listen on $port"; }
	# the port opens a moment before the line is written
	for _ in $(seq 100); do grep -q "TLS 1.3" "$LOGS/serve-tls.log" && break; sleep 0.1; done
	has "$(cat "$LOGS/serve-tls.log")" "TLS 1.3" "serve announces the TLS listener"
	ac agent start agent-tls >/dev/null
	cid=$(docker ps -q --filter label=agentctl.name=agent-tls)
	[ -n "$cid" ] || fail "agent-tls container not running"
	env=$(docker exec "$cid" env)
	has "$env" "AGENTCTL_CONTROL_URL=tls://host.docker.internal:$port" "container gets the tls control URL"
	has "$env" "AGENTCTL_CONTROL_CA=/run/agentctl/control-ca.pem" "container gets the CA path"
	has "$env" "AGENTCTL_AGENT_TOKEN_FILE=/run/agentctl/control-token" "container gets the token file path"
	hasnt "$env" "AGENTCTL_AGENT_TOKEN=" "plain token is not in the container env"
	# A static build for the container (alpine has no glibc).
	CGO_ENABLED=0 GOOS=linux go build -o "$WORK/agentctl-linux" ./cmd/agentctl
	docker cp "$WORK/agentctl-linux" "$cid:/tmp/agentctl" >/dev/null
	# Some sandboxes (nested docker, strict firewalls) never let a container reach the host.
	if ! docker exec "$cid" sh -c "nc -z -w 3 host.docker.internal $port" >/dev/null 2>&1; then
		echo "    SKIP: the container cannot reach the host on port $port (host firewall or sandboxed docker)"
		ac agent stop agent-tls >/dev/null
		kill "$spid" 2>/dev/null || true
		trap - EXIT
		return 0
	fi
	docker exec "$cid" /tmp/agentctl heartbeat --state working --task "e2e over tls" || { cat "$LOGS/serve-tls.log"; fail "heartbeat from the container over tls"; }
	out=$(ac agents)
	has "$out" "working" "agent-tls shows its heartbeat"
	docker exec "$cid" /tmp/agentctl reply "hello from the container" || fail "reply from the container"
	ac agent rotate-token agent-tls >/dev/null
	docker exec "$cid" /tmp/agentctl heartbeat --state idle || fail "heartbeat after rotation"
	# A missing CA file is refused from inside the container.
	if docker exec -e AGENTCTL_CONTROL_CA=/nonexistent "$cid" /tmp/agentctl heartbeat >/dev/null 2>&1; then fail "heartbeat with a missing CA file succeeded"; fi
	ok "missing CA file is refused"
	out=$(ac doctor 2>&1 || true)
	has "$out" "listener" "doctor reports the listener"
	ac agent stop agent-tls >/dev/null
	ac agent delete agent-tls --delete-resources -y >/dev/null
	[ -z "$(docker ps -aq --filter label=agentctl.name=agent-tls)" ] || fail "agent-tls container left behind"
	kill "$spid" 2>/dev/null || true
	trap - EXIT
}

# ---------- 11. managed agent (byok) in Docker, chat over the TLS listener ----------
# docker_hostnet makes `docker run` use host networking when
# AGENTCTL_E2E_HOSTNET=1 (and host.docker.internal point at the host), by
# exporting AGENTCTL_DOCKER as a wrapper script. Call it inside a section.
docker_hostnet() {
	[ "${AGENTCTL_E2E_HOSTNET:-}" = 1 ] || return 0
	cat >"$WORK/docker-hostnet" <<'WRAP'
#!/bin/sh
if [ "$1" = run ]; then
	shift; a=""
	while [ $# -gt 0 ]; do
		if [ "$1" = --add-host ]; then shift; shift; continue; fi
		a="$a '$1'"; shift
	done
	eval "set -- $a"
	exec docker run --network host --add-host host.docker.internal:127.0.0.1 "$@"
fi
exec docker "$@"
WRAP
	chmod 755 "$WORK/docker-hostnet"
	export AGENTCTL_DOCKER="$WORK/docker-hostnet"
}

# The fake provider runs inside the container: the image's entrypoint starts
# test/fakellm on 127.0.0.1, which the byok base-URL rule allows (http only to
# loopback), so no TLS or test CA is needed and the rule is not weakened. Only
# the supervisor's way back to `agentctl serve` crosses the container network.
# AGENTCTL_E2E_HOSTNET=1 runs containers with --network host (for sandboxes
# where containers cannot reach host ports); CI uses the normal bridge.
s11_managed_docker() {
	if [ "$DOCKER" != 1 ]; then echo "    SKIP: docker not available"; return 0; fi
	local port spid cid arch img dir key=sk-e2e-not-a-real-key out
	port=$(freeport)
	arch=$(docker version --format '{{.Server.Arch}}')
	dir="$WORK/dk-image"
	mkdir -p "$dir"
	CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$dir/fakellm" ./test/fakellm
	CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$WORK/agentctl-linux-$arch" ./cmd/agentctl
	printf '#!/bin/sh\n/fakellm 127.0.0.1:18080 &\nexec "$@"\n' >"$dir/entry.sh"
	chmod 755 "$dir/entry.sh"
	printf 'FROM alpine:3\nCOPY fakellm entry.sh /\nENTRYPOINT ["/entry.sh"]\n' >"$dir/Dockerfile"
	img="agentctl-e2e-byok:$$"
	docker build -q -t "$img" "$dir" >/dev/null || fail "building the test image"
	docker_hostnet
	ac config set control.listen ":$port" >/dev/null
	printf %s "$key" | ac provider set openai >/dev/null
	( cd "$WS" && exec "$BIN" serve ) >"$LOGS/serve-dk.log" 2>&1 &
	spid=$!
	trap 'kill "$spid" 2>/dev/null; docker rm -f "$(docker ps -aq --filter label=agentctl.name=e2e-dk)" >/dev/null 2>&1; docker rmi -f "$img" >/dev/null 2>&1' EXIT
	waitport "$port" || { cat "$LOGS/serve-dk.log"; fail "serve did not listen on $port"; }
	# Early failures, before anything is created.
	ac config set control.listen "" >/dev/null
	must_fail "docker managed agent without a listener" launch e2e-dk0 --kind byok --provider openai --model fake --runtime docker --image "$img"
	has "$LAST_OUT" "control.listen" "the error names control.listen"
	ac config set control.listen ":$port" >/dev/null
	# agentctl builds the claude-code/codex images itself now (no network in e2e),
	# so only the refusal of an unknown tool is checked here.
	must_fail "image build with an unknown tool" image build codex --tool nope
	has "$LAST_OUT" "does not know how to install" "the error says the tool is unknown"
	ac launch e2e-dk --kind byok --provider openai --model fake --base-url http://127.0.0.1:18080 \
		--runtime docker --image "$img" --agentctl-binary "$WORK/agentctl-linux-$arch" --yes >/dev/null
	cid=$(docker ps -q --filter label=agentctl.name=e2e-dk)
	[ -n "$cid" ] || fail "e2e-dk container not running"
	out=$(ac agent show e2e-dk)
	has "$out" "docker  image=$img" "agent show names runtime and image"
	# The key is only in a file in the credentials mount, never in docker's view of the container.
	hasnt "$(docker inspect "$cid")" "$key" "docker inspect does not show the provider key"
	hasnt "$(docker exec "$cid" env)" "$key" "the container env does not hold the provider key"
	# The supervisor reads the key file once and deletes it, so the agent's tools find nothing.
	[ -z "$(docker exec "$cid" ls /run/agentctl-secret)" ] || fail "the key file is still in the secret mount"
	ok "the key file was deleted after the supervisor read it"
	hasnt "$(docker exec "$cid" sh -c 'ls /run/agentctl; ls /agentctl/agents/*')" "llm-key" "the key is not in the credentials or the agent folder"
	has "$(docker exec "$cid" sh -c 'ls /agentctl/agents/*')" "managed.json" "agent folder is mounted"
	has "$(docker inspect --format '{{.HostConfig.RestartPolicy.Name}} {{.HostConfig.ReadonlyRootfs}} {{.HostConfig.PidsLimit}}' "$cid")" "no true 512" "no restart policy, read-only root, pids limit"
	# Mounts: only the agent folder, credentials and the binary.
	local agid
	agid=$(docker inspect --format '{{index .Config.Labels "agentctl.agent"}}' "$cid")
	for m in $(docker inspect --format '{{range .Mounts}}{{.Source}} {{end}}' "$cid"); do
		case "$m" in
		"$WS/.agentctl/agents/$agid" | "$WS/.agentctl/agents/$agid/credentials" | "$WS/.agentctl/secrets/$agid" | "$WORK/agentctl-linux-$arch") ;;
		*) fail "container mounts $m, which is not one of the allowed paths" ;;
		esac
	done
	ok "only the agent folder, its credentials, its secret folder and the binary are mounted"
	if ! docker exec "$cid" sh -c "nc -z -w 3 host.docker.internal $port" >/dev/null 2>&1; then
		echo "    SKIP: the container cannot reach the host on port $port (set AGENTCTL_E2E_HOSTNET=1 here; CI reaches it)"
		ac agent stop e2e-dk >/dev/null
		kill "$spid" 2>/dev/null || true
		trap - EXIT
		docker rmi -f "$img" >/dev/null 2>&1 || true
		return 0
	fi
	out=$(ac chat e2e-dk -m "hello docker" --wait 60s 2>&1) || { echo "$out" >&2; docker logs "$cid" >&2; cat "$LOGS/serve-dk.log" >&2; fail "chat with the docker agent"; }
	has "$out" "fake reply: hello docker" "chat reply came back through the TLS listener"
	hasnt "$(docker logs "$cid" 2>&1)" "$key" "the container log has no key"
	ac agent rotate-token e2e-dk >/dev/null
	out=$(ac chat e2e-dk -m "after rotation" --wait 60s 2>&1) || fail "chat after token rotation"
	has "$out" "fake reply: after rotation" "chat works after token rotation"
	ac agent stop e2e-dk >/dev/null
	[ -z "$(docker ps -aq --filter label=agentctl.name=e2e-dk)" ] || fail "container left behind after stop"
	ok "stop removed the container"
	[ -z "$(find "$WS/.agentctl" -name llm-key 2>/dev/null)" ] && [ ! -d "$WS/.agentctl/secrets/$agid" ] || fail "key file or secret folder left after stop"
	ok "stop removed the secret folder"
	ac agent delete e2e-dk --delete-resources -y >/dev/null
	kill "$spid" 2>/dev/null || true
	trap - EXIT
	docker rmi -f "$img" >/dev/null 2>&1 || true
}

# ---------- 12. codex in docker with AWS read-only from a preset ----------
# The user story: `agentctl launch NAME --kind codex --runtime docker --preset
# aws-read-all`. A fake `codex` (a script in a small image; real OpenAI is never
# called) answers each turn with what it can see: it reads the credentials file
# named by AWS_SHARED_CREDENTIALS_FILE and calls STS GetCallerIdentity on moto
# with the access key from that file, so the reply proves the per-agent identity
# (not the operator's "test" key) is the one the container uses.
# moto does not enforce IAM policies, so "read-only" is checked as "ReadOnlyAccess
# is attached to the agent's role", not as a denied write.
s12_codex_aws_preset() {
	if [ "$DOCKER" != 1 ] || [ "$AWS" != 1 ]; then echo "    SKIP: needs docker and the AWS emulator"; return 0; fi
	local port spid cid arch img dir out agid before after moto motoip orig_aws=$AWS_URL
	port=$(freeport)
	arch=$(docker version --format '{{.Server.Arch}}')
	dir="$WORK/cx-image"
	mkdir -p "$dir"
	CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$WORK/agentctl-linux-$arch" ./cmd/agentctl
	# The agent's own moto. The host reaches it on a published 127.0.0.1 port (the
	# AWS module refuses plain http to anything but loopback). A container cannot
	# use that loopback, so the fake codex's image carries E2E_STS_URL: the moto
	# container's bridge IP, which other containers reach on the default bridge
	# (as CI does) and on host networking. No flag or env of agentctl is bent for this.
	local mport
	mport=$(freeport)
	moto=$(docker run -d --rm --name "agentctl-e2e-moto-$$" -p "127.0.0.1:$mport:5000" -e MOTO_IAM_LOAD_MANAGED_POLICIES=true motoserver/moto 2>/dev/null) || fail "could not start moto for this section"
	for _ in $(seq 1 150); do curl -fsS -m 2 "http://127.0.0.1:$mport/moto-api/" >/dev/null 2>&1 && break; sleep 0.2; done
	motoip=$(docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$moto")
	AWS_URL="http://127.0.0.1:$mport"
	ac config set modules.aws.endpoint "$AWS_URL" >/dev/null
	ok "moto for this section: host $AWS_URL, containers http://$motoip:5000"
	cat >"$dir/codex" <<'FAKE'
#!/bin/sh
# Fake codex: `codex exec ... --output-last-message FILE -` (prompt on stdin).
out=""; while [ $# -gt 0 ]; do [ "$1" = --output-last-message ] && out=$2; shift; done
cat >/dev/null
f=${AWS_SHARED_CREDENTIALS_FILE:-}
akid=$(sed -n 's/^aws_access_key_id *= *//p' "$f" 2>/dev/null | head -1)
who=$(wget -q -O- --header "Authorization: AWS4-HMAC-SHA256 Credential=$akid/20260101/us-east-1/sts/aws4_request, SignedHeaders=host, Signature=x" \
	--post-data "Action=GetCallerIdentity&Version=2011-06-15" "${E2E_STS_URL:-${AWS_ENDPOINT_URL:-http://127.0.0.1:1}}/" 2>&1 | sed -n 's/.*<Arn>\(.*\)<\/Arn>.*/\1/p')
echo "credfile=$f profile=${AWS_PROFILE:-} akid=${akid%"${akid#????}"}... arn=$who" >"$out"
FAKE
	chmod 755 "$dir/codex"
	printf 'FROM alpine:3\nCOPY codex /usr/local/bin/codex\nENV E2E_STS_URL=http://%s:5000\n' "$motoip" >"$dir/Dockerfile"
	img="agentctl-e2e-codex:$$"
	docker build -q -t "$img" "$dir" >/dev/null || fail "building the fake codex image"
	docker_hostnet
	ac config set control.listen ":$port" >/dev/null
	printf %s sk-e2e-not-a-real-key | ac provider set openai >/dev/null
	( cd "$WS" && exec "$BIN" serve ) >"$LOGS/serve-cx.log" 2>&1 &
	spid=$!
	# Sections run in their own subshell, so this trap replaces nothing outside
	# it; one cleanup function serves the failure (trap) and success paths.
	cleanup_cx() {
		kill "$spid" 2>/dev/null || true
		[ -z "${moto:-}" ] || docker rm -f "$moto" >/dev/null 2>&1 || true
		docker rm -f "$(docker ps -aq --filter label=agentctl.name=e2e-cx)" >/dev/null 2>&1 || true
		docker rmi -f "$img" >/dev/null 2>&1 || true
	}
	trap cleanup_cx EXIT
	waitport "$port" || { cat "$LOGS/serve-cx.log"; fail "serve did not listen on $port"; }

	out=$(ac role presets)
	has "$out" "aws-read-all" "role presets lists aws-read-all"
	has "$out" "can read your data" "the ReadOnlyAccess warning is printed"
	has "$out" "Lambda environment variables" "the warning names Lambda environment variables"
	must_fail "unknown preset" launch e2e-cx0 --kind codex --runtime docker --image "$img" --preset nope
	must_fail "misspelt preset parameter" launch e2e-cx0 --kind codex --runtime docker --image "$img" --preset aws-read-all --preset-param namespaces=x
	has "$LAST_OUT" "not used" "the error names the bad parameter"
	[ -z "$(ac agents --json | python3 -c 'import json,sys;print("".join(a["name"] for a in json.load(sys.stdin) if a["name"]=="e2e-cx0"))')" ] || fail "a failed launch created an agent"
	out=$(ac launch e2e-cx --kind codex --runtime docker --image "$img" --preset aws-read-all \
		--agentctl-binary "$WORK/agentctl-linux-$arch" --yes 2>&1) || { echo "$out" >&2; fail "launch with the preset"; }
	has "$out" "Created role aws-read-all from preset aws-read-all" "the preset created its role"
	has "$out" "can read your data" "launch warned about ReadOnlyAccess"
	jcheck "$(ac role list --json)" 'any(r["name"]=="aws-read-all" and "e2e-cx" in r["agents"] for r in d)' "the preset role is bound to the agent"
	[ "$(aws_role_exists agentctl-e2e-cx--aws-read-all)" = yes ] || fail "the IAM role was not created in the emulator"
	has "$(curl -s "$AWS_URL/" -H 'Authorization: AWS4-HMAC-SHA256 Credential=test/20260101/us-east-1/iam/aws4_request, SignedHeaders=host, Signature=x' --data 'Action=ListAttachedRolePolicies&Version=2010-05-08&RoleName=agentctl-e2e-cx--aws-read-all')" "policy/ReadOnlyAccess" "ReadOnlyAccess is attached to the agent's IAM role"
	# Launching again reuses the role instead of failing.
	ac agent stop e2e-cx >/dev/null
	ac agent delete e2e-cx --delete-resources -y >/dev/null
	out=$(ac launch e2e-cx --kind codex --runtime docker --image "$img" --preset aws-read-all \
		--agentctl-binary "$WORK/agentctl-linux-$arch" --yes 2>&1) || { echo "$out" >&2; fail "second launch"; }
	has "$out" "Using the existing role aws-read-all" "an identical role is reused"

	cid=$(docker ps -q --filter label=agentctl.name=e2e-cx)
	[ -n "$cid" ] || fail "e2e-cx container not running"
	# The path in the container is the container path, never the host path.
	has "$(docker exec "$cid" printenv AWS_SHARED_CREDENTIALS_FILE)" "/run/agentctl/aws-credentials" "AWS_SHARED_CREDENTIALS_FILE is the container path"
	hasnt "$(docker exec "$cid" env)" "$WS" "no host path in the container env"
	# The credentials folder is a read-only mount: the agent cannot rewrite its own credentials.
	if docker exec "$cid" sh -c 'echo x >>/run/agentctl/aws-credentials' >/dev/null 2>&1; then fail "the container could write to /run/agentctl"; fi
	if docker exec "$cid" sh -c 'touch /run/agentctl/new-file' >/dev/null 2>&1; then fail "the container could create a file in /run/agentctl"; fi
	ok "/run/agentctl is read-only inside the container"
	before=$(docker exec "$cid" cat /run/agentctl/aws-credentials)
	has "$before" "aws_access_key_id" "the credentials file is mounted in the container"
	hasnt "$before" "aws_access_key_id = test" "the file holds the agent's key, not the operator's"
	if ! docker exec "$cid" sh -c "nc -z -w 3 host.docker.internal $port && wget -q -O- -T 3 http://$motoip:5000/moto-api/ >/dev/null" >/dev/null 2>&1; then
		echo "    SKIP: the container cannot reach serve or the AWS emulator at http://$motoip:5000 (set AGENTCTL_E2E_HOSTNET=1 here): chat and identity checks skipped"
	else
		out=$(ac chat e2e-cx -m "who are you" --wait 60s 2>&1) || { echo "$out" >&2; docker logs "$cid" >&2; fail "chat with the codex agent"; }
		has "$out" "credfile=/run/agentctl/aws-credentials" "the fake codex read the container path"
		has "$out" "arn:aws:sts::" "STS answered for the agent's credentials"
		has "$out" "assumed-role/agentctl-e2e-cx--aws-read-all/" "the identity is the agent's own IAM role session"
		hasnt "$out" "user/" "it is not the operator's identity"
		# A refresh on the host is visible in the running container.
		ac refresh >/dev/null
		after=$(docker exec "$cid" cat /run/agentctl/aws-credentials)
		[ "$before" != "$after" ] || fail "the refreshed credentials did not reach the container"
		ok "a host refresh is visible in the container"
		out=$(ac chat e2e-cx -m "again" --wait 60s 2>&1) || fail "chat after refresh"
		has "$out" "assumed-role/agentctl-e2e-cx--aws-read-all/" "still the agent's identity after refresh"
	fi
	ac agent stop e2e-cx >/dev/null
	[ -z "$(docker ps -aq --filter label=agentctl.name=e2e-cx)" ] || fail "container left behind after stop"
	ac agent delete e2e-cx --delete-resources -y >/dev/null
	[ "$(aws_role_exists agentctl-e2e-cx--aws-read-all)" = no ] || fail "the IAM role was left in the emulator"
	cleanup_cx
	ac config set modules.aws.endpoint "$orig_aws" >/dev/null
	trap - EXIT
}

# ---------- 13. automatic credential renewal of a managed local agent ----------
# A managed byok agent (the fake LLM from test/fakellm, never a real provider)
# with a GCP role whose token lives 60 s: `agent start` leaves a renewal process
# that writes a new token file before the old one runs out, with no serve and
# no `refresh`. Then stop ends the process and wipes the folder.
s13_renewal() {
	local llm lpid key=sk-e2e-not-a-real-key out agid cred f1 f2 rpid i
	go build -o "$WORK/fakellm" ./test/fakellm
	llm=$(freeport)
	"$WORK/fakellm" "127.0.0.1:$llm" >"$LOGS/fakellm-rn.log" 2>&1 &
	lpid=$!
	trap 'kill "$lpid" 2>/dev/null' EXIT
	waitport "$llm" || fail "fakellm did not listen"
	printf %s "$key" | ac provider set openai >/dev/null
	ac role create gcp-short -m gcp --set 'roles=[roles/bigquery.dataViewer]' --set token_lifetime_seconds=60 >/dev/null || fail "role with a 60 s token"
	ac agent create e2e-rn --kind byok --provider openai --model fake --base-url "http://127.0.0.1:$llm" --runtime local >/dev/null || fail "create the managed agent"
	ac bind e2e-rn gcp-short -y >/dev/null || fail "bind"
	ac agent start e2e-rn >/dev/null || fail "start"
	agid=$(ac --json agent show e2e-rn | python3 -c 'import json,sys;print(json.load(sys.stdin)["agent"]["id"])')
	cred="$WS/.agentctl/agents/$agid/credentials"
	f1=$(cat "$cred"/gcp-gcloud-token-gcp-short 2>/dev/null) || fail "no token file after start"
	[ -f "$cred/credentials-expiry" ] || fail "no credentials-expiry file"
	ok "start wrote the token and its expiry"
	for i in $(seq 1 50); do [ -f "$WS/.agentctl/renewal/$agid.json" ] && break; sleep 0.2; done
	out=$(ac --json agent show e2e-rn)
	jcheck "$out" 'd["renewal"]["state"]=="ok"' "agent show --json: renewal ok"
	has "$(ac agent show e2e-rn)" "automatic, working" "agent show says renewal works"
	rpid=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["pid"])' "$WS/.agentctl/renewal/$agid.json")
	kill -0 "$rpid" || fail "the renewal process $rpid is not running"
	if [ -r "/proc/$rpid/cmdline" ]; then
		hasnt "$(tr '\0' ' ' <"/proc/$rpid/cmdline")" "$key" "no secret in the renewal process arguments"
		has "$(tr '\0' ' ' <"/proc/$rpid/cmdline")" "agent-creds $agid" "the renewal process is agent-creds for this agent"
	fi
	for i in $(seq 1 90); do
		f2=$(cat "$cred"/gcp-gcloud-token-gcp-short 2>/dev/null || true)
		[ -n "$f2" ] && [ "$f2" != "$f1" ] && break
		sleep 1
	done
	[ "$f2" != "$f1" ] || { cat "$WS/.agentctl/renewal/$agid.log" >&2; fail "the token was not renewed within 90 s (no refresh was run)"; }
	ok "the token was renewed on its own"
	hasnt "$(ac audit --json 2>/dev/null)" "agent.renewal" "no audit entry for working renewals"
	ac agent stop e2e-rn >/dev/null
	[ ! -d "$cred" ] || fail "credentials left after stop"
	for i in $(seq 1 50); do kill -0 "$rpid" 2>/dev/null || break; sleep 0.2; done
	if kill -0 "$rpid" 2>/dev/null; then fail "the renewal process outlived the stop"; fi
	ok "stop wiped the folder and ended the renewal process"
	ac agent delete e2e-rn --delete-resources -y >/dev/null
	ac role delete gcp-short >/dev/null 2>&1 || true
	kill "$lpid" 2>/dev/null || true
	trap - EXIT
}

# ---------- 14. alerts: webhook secret, rules, a test message to a local fake ----------
# A fake webhook on loopback (python, no network). The real binary stores the
# URL as a secret, sends the test message to it (http only to loopback with
# --allow-private) and must never print the URL, put it in agentctl.yaml, the
# audit log or the process arguments.
s14_alerts() {
	local port url hook out agid pid i
	port=$(freeport)
	url="http://127.0.0.1:$port/hooks/E2ESECRETTOKEN"
	hook="$WORK/hook.jsonl"
	: >"$hook"
	python3 - "$port" "$hook" <<'PY' &
import http.server, sys, json
out = sys.argv[2]
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0))).decode()
        with open(out, "a") as f:
            f.write(json.dumps({"path": self.path, "type": self.headers.get("Content-Type"), "body": body}) + "\n")
        self.send_response(200); self.end_headers(); self.wfile.write(b"ok")
    def log_message(self, *a): pass
http.server.HTTPServer(("127.0.0.1", int(sys.argv[1])), H).serve_forever()
PY
	pid=$!
	trap 'kill "$pid" 2>/dev/null' EXIT
	waitport "$port" || fail "fake webhook did not listen"
	# the URL is refused when it is not https (and not an allowed private one)
	must_fail "an http webhook without --allow-private" alert webhook add bad --kind generic --url-stdin <<<"$url"
	hasnt "$LAST_OUT" "E2ESECRETTOKEN" "the refusal does not echo the URL"
	out=$(printf %s "$url" | ac alert webhook add ops --kind generic --allow-private) || fail "add a webhook"
	hasnt "$out" "E2ESECRETTOKEN" "add does not print the URL"
	out=$(ac alert webhook list)
	has "$out" "ops" "the webhook is listed"
	hasnt "$out" "E2ESECRETTOKEN" "list does not show the URL"
	hasnt "$(ac secret list)" "webhook" "the webhook is not in the secret list"
	must_fail "secret set refuses a webhook name" secret set webhook/ops --stdin </dev/null
	ac alert defaults --alert chat,ops --remind 2h >/dev/null || fail "set the defaults"
	has "$(ac alert defaults)" "ops" "defaults name the webhook"
	ac agent create e2e-al --kind byok --provider openai --model fake --base-url http://127.0.0.1:1 --task "check" --every 5m --runtime local >/dev/null || fail "create a scheduled agent"
	ac agent alerts e2e-al --warning chat --alert chat >/dev/null || fail "set the agent's rules"
	has "$(ac agent alerts e2e-al)" "chat" "agent alerts shows the rules"
	jcheck "$(ac --json agent show e2e-al)" '"alerts" in d' "agent show --json has the alerts"
	ac alert webhook test ops -y >/dev/null || fail "send a test message"
	for i in $(seq 1 25); do [ -s "$hook" ] && break; sleep 0.2; done
	[ -s "$hook" ] || fail "the fake webhook got nothing"
	jcheck "$(cat "$hook")" 'd["path"].endswith("E2ESECRETTOKEN") and "agentctl test alert" in d["body"]' "the fake got the test message on the secret path"
	hasnt "$(cat "$hook")" "e2e-al" "the test message names no agent"
	# nowhere else
	for f in "$WS/agentctl.yaml" "$WS/.agentctl/audit.log" "$WS"/audit*; do
		[ -f "$f" ] && hasnt "$(cat "$f")" "E2ESECRETTOKEN" "no URL in $(basename "$f")"
	done
	hasnt "$(ac audit --json 2>/dev/null)" "E2ESECRETTOKEN" "no URL in the audit log"
	has "$(ac audit --json 2>/dev/null)" "alert.webhook.add" "the add is audited"
	# removing a webhook that the defaults use asks first
	must_fail "remove a webhook in use, no -y" alert webhook remove ops
	ac alert webhook remove ops -y >/dev/null || fail "remove with --force"
	hasnt "$(ac alert webhook list)" "ops" "removed"
	ac agent delete e2e-al -y >/dev/null 2>&1 || true
	kill "$pid" 2>/dev/null || true
	trap - EXIT
}

# ---------- 15. keep running: a killed local agent comes back, a stopped one does not ----------
# A managed byok agent against the fake LLM. kill -9 of its supervisor (the pid
# in the agent's handle, recorded by agentctl) is restarted by the agent's host
# process within a minute and listed; after `agent stop` a kill-free wait shows
# it stays stopped and the audit log has no restart.
s15_keep_running() {
	local llm lpid out pid i st
	go build -o "$WORK/fakellm" ./test/fakellm
	llm=$(freeport)
	"$WORK/fakellm" "127.0.0.1:$llm" >"$LOGS/fakellm-kr.log" 2>&1 &
	lpid=$!
	trap 'kill "$lpid" 2>/dev/null' EXIT
	waitport "$llm" || fail "fakellm did not listen"
	printf %s sk-e2e-not-a-real-key | ac provider set openai >/dev/null
	ac agent create e2e-kr --kind byok --provider openai --model fake --base-url "http://127.0.0.1:$llm" --runtime local >/dev/null || fail "create"
	out=$(ac agent start e2e-kr) || fail "start"
	has "$out" "keep-running install" "start offers the boot service in one line"
	pid=$(ac --json agent show e2e-kr | python3 -c 'import json,sys;print(json.load(sys.stdin)["agent"]["runtime"]["handle"].split(":")[0])')
	kill -9 "$pid" || fail "kill the supervisor"
	for i in $(seq 1 60); do
		st=$(ac --json agent show e2e-kr | python3 -c 'import json,sys;d=json.load(sys.stdin)["agent"];print(d["status"], d["runtime"]["handle"].split(":")[0])')
		[ "${st%% *}" = running ] && [ "${st##* }" != "$pid" ] && break
		sleep 1
	done
	[ "${st%% *}" = running ] && [ "${st##* }" != "$pid" ] || fail "the killed agent did not come back within 60 s ($st)"
	ok "a killed agent came back with a new supervisor"
	has "$(ac agent restarts e2e-kr)" "crash" "agent restarts lists the crash"
	has "$(ac audit --json 2>/dev/null)" "agent.restart" "the restart is in the audit log"
	ac agent stop e2e-kr >/dev/null || fail "stop"
	sleep 25
	st=$(ac --json agent show e2e-kr | python3 -c 'import json,sys;print(json.load(sys.stdin)["agent"]["status"])')
	[ "$st" = running ] && fail "a stopped agent was started again"
	ok "a stopped agent stays stopped"
	ac agent delete e2e-kr -y >/dev/null 2>&1 || true
	kill "$lpid" 2>/dev/null || true
	trap - EXIT
}

s16_take_over() {
	local llm lpid out
	go build -o "$WORK/fakellm" ./test/fakellm
	llm=$(freeport)
	"$WORK/fakellm" "127.0.0.1:$llm" >"$LOGS/fakellm-to.log" 2>&1 &
	lpid=$!
	trap 'kill "$lpid" 2>/dev/null' EXIT
	waitport "$llm" || fail "fakellm did not listen"
	printf %s sk-e2e-not-a-real-key | ac provider set openai >/dev/null
	ac agent create e2e-old --kind byok --provider openai --model fake --base-url "http://127.0.0.1:$llm" --runtime local --task "check things" >/dev/null || fail "create"
	ac agent start e2e-old >/dev/null || fail "start old"
	ac agent stop e2e-old >/dev/null || fail "stop old"
	out=$(ac agent takeover e2e-old --yes 2>&1) || fail "takeover: $out"
	has "$out" "e2e-old-2" "takeover names the new agent"
	has "$(ac agent list)" "e2e-old-2" "the new agent is listed"
	has "$(ac agent transcripts list e2e-old-2)" "e2e-old" "the new agent may read the old transcripts"
	has "$(ac audit --json 2>/dev/null)" "transcripts.grant" "the grant is audited"
	ac agent transcripts revoke e2e-old-2 e2e-old >/dev/null || fail "revoke"
	has "$(ac agent transcripts list e2e-old-2)" "nobody" "revoked"
	ac agent delete e2e-old-2 -y >/dev/null 2>&1 || true
	ac agent delete e2e-old -y >/dev/null 2>&1 || true
	kill "$lpid" 2>/dev/null || true
	trap - EXIT
}

s17_take_over_docker() {
	if [ "$DOCKER" != 1 ]; then echo "    SKIP: docker not available"; return 0; fi
	local port spid cidn arch img dir out agid i
	port=$(freeport)
	arch=$(docker version --format '{{.Server.Arch}}')
	dir="$WORK/dk-to-image"
	mkdir -p "$dir"
	CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$dir/fakellm" ./test/fakellm
	CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$WORK/agentctl-linux-$arch" ./cmd/agentctl
	printf '#!/bin/sh\n/fakellm 127.0.0.1:18080 &\nexec "$@"\n' >"$dir/entry.sh"
	chmod 755 "$dir/entry.sh"
	printf 'FROM alpine:3\nCOPY fakellm entry.sh /\nENTRYPOINT ["/entry.sh"]\n' >"$dir/Dockerfile"
	img="agentctl-e2e-to:$$"
	docker build -q -t "$img" "$dir" >/dev/null || fail "building the test image"
	docker_hostnet
	ac config set control.listen ":$port" >/dev/null
	printf %s sk-e2e-not-a-real-key | ac provider set openai >/dev/null
	( cd "$WS" && exec "$BIN" serve ) >"$LOGS/serve-to.log" 2>&1 &
	spid=$!
	trap 'kill "$spid" 2>/dev/null; docker rm -f $(docker ps -aq --filter label=agentctl.name=e2e-dko --filter label=agentctl.name=e2e-dkn) >/dev/null 2>&1; docker rmi -f "$img" >/dev/null 2>&1' EXIT
	waitport "$port" || fail "serve did not listen on $port"
	ac launch e2e-dko --kind byok --provider openai --model fake --base-url http://127.0.0.1:18080 \
		--runtime docker --image "$img" --agentctl-binary "$WORK/agentctl-linux-$arch" --task "check" --every 1m --yes >/dev/null || fail "launch the old docker agent"
	for i in $(seq 1 40); do
		[ -n "$(ac agent runs e2e-dko 2>/dev/null | sed 1d)" ] && break
		sleep 1
	done
	[ -n "$(ac agent runs e2e-dko 2>/dev/null | sed 1d)" ] || fail "the old agent made no transcript"
	ac agent stop e2e-dko >/dev/null || fail "stop old"
	ac config set runtime.agentctl_binary "$WORK/agentctl-linux-$arch" >/dev/null || fail "config agentctl_binary"
	out=$(ac agent takeover e2e-dko --name e2e-dkn --yes 2>&1) || { echo "$out" >&2; fail "takeover between docker agents"; }
	cidn=$(docker ps -q --filter label=agentctl.name=e2e-dkn)
	[ -n "$cidn" ] || fail "the new container is not running"
	agid=$(docker inspect --format '{{index .Config.Labels "agentctl.agent"}}' "$cidn")
	has "$(docker exec "$cidn" sh -c 'ls /agentctl/readable/e2e-dko')" ".jsonl" "the old transcripts are readable in the new container"
	if docker exec "$cidn" sh -c 'touch /agentctl/readable/e2e-dko/x' >/dev/null 2>&1; then fail "the readable folder is writable inside the container"; fi
	ok "the readable folder is read-only inside the container"
	[ "$(docker inspect --format '{{range .Mounts}}{{if eq .Destination "/agentctl/readable/e2e-dko"}}{{.RW}}{{end}}{{end}}' "$cidn")" = false ] || fail "the readable mount is not read-only"
	for m in $(docker inspect --format '{{range .Mounts}}{{.Source}} {{end}}' "$cidn"); do
		case "$m" in
		"$WS/.agentctl/agents/$agid" | "$WS/.agentctl/agents/$agid/credentials" | "$WS/.agentctl/secrets/$agid" | "$WORK/agentctl-linux-$arch" | "$WS/.agentctl/readable/$agid/e2e-dko") ;;
		*) fail "container mounts $m, which is not one of the allowed paths" ;;
		esac
	done
	ok "no folder of the old agent is mounted, only the copy"
	hasnt "$(docker exec "$cidn" sh -c 'ls /agentctl/agents')" "$(ac --json agent show e2e-dko | python3 -c 'import json,sys;print(json.load(sys.stdin)["agent"]["id"])')" "the old agent's folder is not in the container"
	ac agent transcripts revoke e2e-dkn e2e-dko >/dev/null || fail "revoke"
	ac agent stop e2e-dkn >/dev/null && ac agent start e2e-dkn >/dev/null || fail "restart the new agent"
	cidn=$(docker ps -q --filter label=agentctl.name=e2e-dkn)
	hasnt "$(docker exec "$cidn" sh -c 'ls /agentctl/readable 2>&1')" "e2e-dko" "a revoked grant is gone after a restart"
	ac agent stop e2e-dkn >/dev/null || true
	ac agent delete e2e-dkn --delete-resources -y >/dev/null 2>&1 || true
	ac agent delete e2e-dko --delete-resources -y >/dev/null 2>&1 || true
	kill "$spid" 2>/dev/null || true
	trap - EXIT
	docker rmi -f "$img" >/dev/null 2>&1 || true
}

section "1. workspace and team" s1_team
section "2. module config" s2_config
section "3. agents" s3_agents
section "4. roles, catalogue, bind, sync" s4_roles
section "5. permissions, credentials, sandboxes" s5_creds
section "6. delete, orphans, adopt, purge" s6_lifecycle
section "7. audit log" s7_audit
section "8. non-interactive safety" s8_safety
section "9. TUI" s9_tui
section "10. network listener (docker agent over TLS)" s10_listener
section "11. managed agent in docker (byok chat over TLS)" s11_managed_docker
section "12. codex in docker with an AWS preset" s12_codex_aws_preset
section "13. automatic credential renewal (local managed agent)" s13_renewal
section "14. alerts (webhook secret, rules, test message)" s14_alerts
section "15. keep running (killed agent returns, stopped one stays)" s15_keep_running
section "16. take over from an old agent (note, grant, revoke)" s16_take_over
section "17. take over between docker agents (read-only copy, revoke)" s17_take_over_docker

echo
echo "== summary"
[ "$AWS" = 1 ] || echo "SKIP  AWS checks (no emulator)"
[ "$DOCKER" = 1 ] || echo "SKIP  docker runtime checks (no docker)"
for r in "${RESULTS[@]}"; do echo "$r"; done
if [ "$FAILED" -gt 0 ]; then
	echo "$FAILED section(s) failed"
	exit 1
fi
echo "all sections passed"
