#!/usr/bin/env bash
# Checks the factory installed on the nexus cluster end to end, through the dashboard API as a client would: an item, a run of the
# `ask` workflow in a pod of the project, the question the run asks, the answer, the resumption in a new pod, then the end of the run.
#
#   NEXUS_ACCESS=smoke-test deploy/smoke-test.sh [project]        (default: park, the project prepared on nexus; the project must be prepared)
#
# The script talks to the cluster through a port-forward of the dashboard Service (`svc/nexus-dashboard` in `nexus-system`), opened
# with the access named in NEXUS_ACCESS, and calls the API at http://127.0.0.1:18090. With SSO on, the Ingress address answers with a
# redirect to Forgejo, so the script does not use it. Request the access first:
#
#   nexusadm grant request smoke-test --port-forward nexus-system --duration 30m --holder <name> --reason "<reason>"
#
# It leaves behind an item of type Spike, "End-to-end smoke test", and two runs: close the Spike whenever you want. It touches neither
# the repository, nor the code, nor the secrets.
set -euo pipefail
. "$(dirname "$0")/lib/smoke.sh"

PROJECT=${1:-park}

[ -n "${NEXUS_ACCESS:-}" ] || fail "NEXUS_ACCESS is empty. The script reaches the dashboard through a port-forward and needs the name of an access that allows it. Request one with: nexusadm grant request smoke-test --port-forward nexus-system --duration 30m --holder <name> --reason \"<reason>\", then run NEXUS_ACCESS=smoke-test $0."

open_port_forward
state=$(json "$(api GET /api/source)" | get "d['state']")
[ "$state" = available ] || fail "the operator source is \"$state\" (expected: available)."

step "an item"
answer=$(api POST /api/items '{"type":"Spike","title":"End-to-end smoke test","priority":"P3","description":"Created by deploy/smoke-test.sh. You can close it."}')
[ "$(code "$answer")" = 201 ] || fail "item creation: $(code "$answer") $(json "$answer")"
item=$(json "$answer" | get "d['id']")
echo "   $item"

before=$(json "$(api GET '/api/runs?limit=200')" | get "' '.join(r['id'] for r in d['items'])")

step "a run of the ask workflow in the project $PROJECT"
answer=$(api POST "/api/items/$item/runs" "{\"project\":\"$PROJECT\",\"workflow\":\"ask\"}")
[ "$(code "$answer")" = 201 ] || fail "run start: $(code "$answer") $(json "$answer")"
first=$(json "$answer" | get "d['run_id']")
echo "   $first"

step "the run asks its question"
request=""
open_request() {
  local list
  list=$(json "$(api GET '/api/requests?state=open')")
  request=$(get "next((r['id'] for r in d['requests'] if r['run']=='$first'), '')" <<<"$list")
  [ -n "$request" ]
}
wait_for 240 "the request of the run $first did not appear (did the pod start? nexusctl -n $PROJECT get pods)" open_request
echo "   $request"

step "the answer"
encoded=$(python3 -c "import sys,urllib.parse; print(urllib.parse.quote(sys.argv[1], safe=''))" "$request")
status=$(code "$(api POST "/api/requests/$encoded/answer" '{"answer":"A"}')")
case $status in
  202) ;;
  502)
    # The answer is recorded but the state file of the run has not arrived yet: resume again, as a person would.
    echo "   answer recorded, resumption rejected: retrying"
    resumed() { [ "$(code "$(api POST "/api/requests/$encoded/resumption" '')")" = 202 ]; }
    wait_for 90 "the resumption could not be ordered" resumed
    ;;
  *) fail "answer to the request: $status" ;;
esac

step "the resumed run completes"
second=""
completed() {
  local list
  list=$(json "$(api GET '/api/runs?limit=200')")
  second=$(get "next((r['id'] for r in d['items'] if r['workflow']=='ask' and r['project']=='$PROJECT' and r['status']=='completed' and r['id'] not in '$before'.split() and r['id']!='$first'), '')" <<<"$list")
  [ -n "$second" ]
}
wait_for 240 "the resumed run has not completed" completed
echo "   $second"

step "the workflow of the run is readable"
readable=$(json "$(api GET "/api/runs/$second")" | get "d['workflowReadable']")
echo "   workflowReadable = $readable"

echo
echo "PASSED: item $item, first run $first (stops at the question), resumed run $second (completed), project $PROJECT."
