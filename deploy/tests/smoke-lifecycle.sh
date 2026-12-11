#!/usr/bin/env bash
# Checks deploy/smoke-test-lifecycle.sh against a fake dashboard (deploy/tests/fake-dashboard.py) and a fake nexusctl, without
# any cluster: the full cycle with its two human acts and the pull request opened through the dashboard, a failing run, a
# refused pull request, a refused heysusan repository, a refused project name,
# and --dry-run.
#
#   deploy/tests/smoke-lifecycle.sh
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/../.." && pwd)
SCRIPT=$ROOT/deploy/smoke-test-lifecycle.sh
STUB=$ROOT/deploy/tests/fake-dashboard.py
FIXTURE=$ROOT/internal/projects/domain/testdata/board-columns.json
WORK=$(mktemp -d)
server=""
cleanup() {
  [ -z "$server" ] || kill "$server" 2>/dev/null || true
  rm -rf "$WORK"
}
trap cleanup EXIT

failures=0
pass() { echo "ok   $1"; }
flunk() { echo "FAIL $1" >&2; failures=$((failures + 1)); }
# check <name> <command...>: passes when the command succeeds.
check() {
  local name=$1
  shift
  if "$@"; then pass "$name"; else flunk "$name"; fi
}
contains() { grep -qF -- "$2" <<<"$1"; }
nothing_contacted() { [ ! -s "$WORK/requests.log" ] && [ ! -s "$NEXUSCTL_CALLS" ]; }

# A nexusctl that records its arguments and holds like a port-forward until it is killed.
mkdir -p "$WORK/bin"
cat >"$WORK/bin/nexusctl" <<'EOF'
#!/usr/bin/env bash
echo "$*" >>"$NEXUSCTL_CALLS"
exec sleep 600
EOF
chmod +x "$WORK/bin/nexusctl"
export NEXUSCTL_CALLS=$WORK/nexusctl.calls
export PATH=$WORK/bin:$PATH NEXUS_ACCESS=test NEXUS_SMOKE_COLUMN_LIMIT=3 NEXUS_SMOKE_LIMIT=5

start_stub() {
  [ -z "$server" ] || { kill "$server" 2>/dev/null || true; wait "$server" 2>/dev/null || true; }
  NEXUS_SMOKE_PORT=$(python3 -I -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
  export NEXUS_SMOKE_PORT
  : >"$WORK/requests.log"
  : >"$NEXUSCTL_CALLS"
  python3 -I "$STUB" --port "$NEXUS_SMOKE_PORT" --log "$WORK/requests.log" "$@" &
  server=$!
  for _ in $(seq 50); do
    if curl -s -o /dev/null "http://127.0.0.1:$NEXUS_SMOKE_PORT/healthz"; then
      : >"$WORK/requests.log" # forget the readiness probe
      return 0
    fi
    sleep 0.1
  done
  echo "the fake dashboard did not start on port $NEXUS_SMOKE_PORT" >&2
  exit 1
}
stub_act() { curl -s -X POST -o /dev/null "http://127.0.0.1:$NEXUS_SMOKE_PORT/_stub/$1/$2"; }
# run_script <args...>: runs the script, leaves its output in out and its exit code in rc.
run_script() {
  rc=0
  out=$("$SCRIPT" "$@" 2>&1) || rc=$?
}

echo "# the columns the script expects are those of the shared fixture"
check "the columnOf port of the fake dashboard passes every case of board-columns.json" python3 -I "$STUB" --check-fixture "$FIXTURE"
while IFS='|' read -r moment column case; do
  got=$(python3 -I -c 'import json,sys; print(next((c["column"] for c in json.load(open(sys.argv[1])) if c["name"]==sys.argv[2]), "missing"))' "$FIXTURE" "$case")
  check "after $moment, $column is the column of the fixture case \"$case\"" [ "$got" = "$column" ]
done < <(sed -n "/^EXPECTED_COLUMNS='/,/'$/p" "$SCRIPT" | sed "s/^EXPECTED_COLUMNS='//; s/'$//")

echo "# happy path: the cycle with its two human acts"
start_stub
run_script gplanchat/sandbox
check "propose and accept stop before the confirmation with exit code 3" [ "$rc" = 3 ]
check "the stop names the confirmation « Prêt »" contains "$out" "Click « Prêt »"
check "the first run prepares the cluster project and prints it" contains "$out" "had no cluster project before this run: the run prepared prj-1a2b3c4d"
check "the card is in design after propose and accept" [ "$(grep -c 'board: the card is in design' <<<"$out")" = 2 ]
check "the port-forward goes through nexusctl with the access" contains "$(cat "$NEXUSCTL_CALLS")" "--nexusconfig test -n nexus-system port-forward svc/nexus-dashboard $NEXUS_SMOKE_PORT:8090"
check "the drafting run gets the change and the request of the item" python3 -I -c '
import json,sys,urllib.request
run=json.load(urllib.request.urlopen("http://127.0.0.1:%s/api/runs/run-1" % sys.argv[1]))
assert run["workflow"]=="openspec-tdd/flow-propose", run
assert run["inputs"]["change"].startswith("test-smoke-"), run
assert run["inputs"]["request"].startswith("Smoke test: change lifecycle\n\nCreated by"), run
' "$NEXUS_SMOKE_PORT"
item=$(sed -n 's/^   item \([^ ]*\) (resume.*/\1/p' <<<"$out")
check "the item is printed" [ -n "$item" ]

stub_act confirm "$item"
run_script --from apply --item "$item" gplanchat/sandbox
check "apply stops before the merge of the pull request with exit code 3" [ "$rc" = 3 ]
check "apply runs until every task is done" [ "$(grep -c 'apply: openspec-tdd/flow-apply' <<<"$out")" = 2 ]
check "the card is in progress after apply" contains "$out" "board: the card is in in-progress"
check "the pull request is opened through the dashboard once, after the last apply" [ "$(grep -c "POST /api/items/$item/pull-request" "$WORK/requests.log")" = 1 ]
check "the opened pull request is printed" contains "$out" "pull request #1: https://forge.example/gplanchat/Sandbox/pulls/1"
check "the card is in review once the pull request is open" contains "$out" "board: the card is in in-review"
check "the stop names the merge of the pull request as the human act" contains "$out" "the pull request of the build branch test/"
check "the stop asks to merge it on the forge" contains "$out" "Merge it on the forge."


stub_act merge "$item"
run_script --from sync --item "$item" gplanchat/sandbox
check "sync and archive pass with exit code 0" [ "$rc" = 0 ]
check "the cycle ends with PASSED" contains "$out" "PASSED: item $item"
[ "$rc" = 0 ] || echo "$out" >&2

echo "# a failing run stops with the step of the cycle"
start_stub --fail-workflow openspec-tdd/flow-accept
run_script gplanchat/sandbox
check "a failed accept exits with code 1" [ "$rc" = 1 ]
check "the failure names the step accept" contains "$out" "FAILED: the step accept of the cycle broke: the run run-2 ended as failed"
check "the failure prints the failed step and its output" contains "$out" "openspec validate: change not found"
check "no step runs after the failure" [ "$(grep -c 'openspec-tdd/flow-apply' "$WORK/requests.log" || true)" = 0 ]
item=$(sed -n 's/^   item \([^ ]*\) (resume.*/\1/p' <<<"$out")
check "the failure of accept says how to resume it" contains "$out" "resume with --from accept --item $item"

echo "# a failing drafting run asks for a new cycle, which --from propose --item would refuse"
start_stub --fail-workflow openspec-tdd/flow-propose
run_script gplanchat/sandbox
item=$(sed -n 's/^   item \([^ ]*\) (resume.*/\1/p' <<<"$out")
check "a failed propose exits with code 1" [ "$rc" = 1 ]
check "the failure names the step propose" contains "$out" "FAILED: the step propose of the cycle broke"
check "the failure does not offer a resume that the script refuses" bash -c '! grep -q -- "--from propose --item" <<<"$1"' _ "$out"
check "the failure asks to close the item and run the cycle again" contains "$out" "close the item $item (POST /api/items/$item/closure), then run the script again without --from and --item"

echo "# a refused pull request stops the cycle with the refusal"
start_stub --refuse-pull-request
run_script gplanchat/sandbox
item=$(sed -n 's/^   item \([^ ]*\) (resume.*/\1/p' <<<"$out")
stub_act confirm "$item"
run_script --from apply --item "$item" gplanchat/sandbox
check "a refused pull request exits with code 1" [ "$rc" = 1 ]
check "the refusal of the operator is printed" contains "$out" "refusal forge_refused: Forgejo a répondu 403"
check "the failure says how to resume" contains "$out" "resume with --from apply --item $item"

echo "# refused arguments"
start_stub
run_script heysusan/susan
check "a heysusan repository exits with code 2" [ "$rc" = 2 ]
check "the refusal says why and how to pass it" contains "$out" "pass --allow-heysusan if this merge is wanted"
run_script park
check "a project name without owner exits with code 2" [ "$rc" = 2 ]
check "the refusal asks for owner/repo" contains "$out" "\"park\" is not a repository name"
run_script --from apply gplanchat/sandbox
check "--from without --item exits with code 2" [ "$rc" = 2 ]
check "no refused call contacts anything" nothing_contacted

echo "# --dry-run"
run_script --dry-run gplanchat/sandbox
check "--dry-run exits with code 0" [ "$rc" = 0 ]
check "--dry-run plans the item creation" contains "$out" "POST /api/items  {\"type\":\"Task\""
for s in propose accept apply sync archive; do
  check "--dry-run plans flow-$s" contains "$out" "\"workflow\":\"openspec-tdd/flow-$s\""
done
check "--dry-run contacts neither the dashboard nor nexusctl" nothing_contacted
run_script --dry-run --allow-heysusan heysusan/susan
check "--allow-heysusan accepts a heysusan repository" [ "$rc" = 0 ]

echo
if [ "$failures" -gt 0 ]; then
  echo "$failures check(s) failed." >&2
  exit 1
fi
echo "All checks passed."
