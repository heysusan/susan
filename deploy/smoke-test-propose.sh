#!/usr/bin/env bash
# Checks the drafting path of the board end to end on the nexus cluster, through the dashboard API as the board does: a Task item of
# the project, then the « Rédiger le change » action, which starts openspec-tdd/flow-propose with the change name and the request. The
# run must clone the repository of the project, draft the change and push the branch docs/propose-<change>.
#
#   NEXUS_ACCESS=smoke-test deploy/smoke-test-propose.sh [project]     (default: park, repository gplanchat/park)
#
# Same access as deploy/smoke-test.sh (a port-forward to svc/nexus-dashboard in nexus-system):
#
#   nexusadm grant request smoke-test --port-forward nexus-system --duration 30m --holder <name> --reason "<reason>"
#
# It leaves behind a Task item « Smoke test: drafting » and, when the run succeeds, the branch docs/propose-smoke-<date> in the
# repository of the project. Close the item and delete the branch whenever you want.
set -euo pipefail
. "$(dirname "$0")/lib/smoke.sh"

PROJECT=${1:-park}
# A new change name starts with a type and a dash: flow-propose of pack openspec-tdd 0.11.0 stops on an untyped one.
CHANGE=test-smoke-$(date +%Y%m%d-%H%M)
LIMIT=${NEXUS_SMOKE_LIMIT:-1800}

[ -n "${NEXUS_ACCESS:-}" ] || fail "NEXUS_ACCESS is empty: request the smoke-test access first (see the head of this script)."

open_port_forward

step "a Task item of the project $PROJECT"
answer=$(api POST /api/items "{\"type\":\"Task\",\"title\":\"Smoke test: drafting\",\"priority\":\"P3\",\"project\":\"$PROJECT\",\"description\":\"Created by deploy/smoke-test-propose.sh. Add a CONTRIBUTING note that says how to run the tests. You can close it.\"}")
[ "$(code "$answer")" = 201 ] || fail "item creation: $(code "$answer") $(json "$answer")"
item=$(json "$answer" | get "d['id']")
echo "   $item"

step "« Rédiger le change » : openspec-tdd/flow-propose, change $CHANGE"
body=$(python3 -c 'import json,sys; print(json.dumps({"project":sys.argv[1],"workflow":"openspec-tdd/flow-propose","inputs":{"change":sys.argv[2],"request":"Smoke test: drafting\n\nAdd a CONTRIBUTING note that says how to run the tests."}}))' "$PROJECT" "$CHANGE")
answer=$(api POST "/api/items/$item/runs" "$body")
[ "$(code "$answer")" = 201 ] || fail "run start refused: $(code "$answer") $(json "$answer")"
run=$(json "$answer" | get "d['run_id']")
echo "   $run"

step "the run ends (limit ${LIMIT}s)"
wait_run_end "$run" "$LIMIT"
status=$run_status
echo "   status: $status"
print_run_steps "$(json "$(api GET "/api/runs/$run")")"
[ "$status" = completed ] || fail "the run $run ended as $status (details: GET /api/runs/$run)."

echo
echo "PASSED: item $item, run $run completed, change $CHANGE drafted in the project $PROJECT (branch docs/propose-$CHANGE)."
