# Shared helpers of the smoke tests that call the dashboard API through a port-forward. Load with « . deploy/lib/smoke.sh ».
#
# Do not load deploy/lib/nexus.sh in the same script: both define fail().
#
# NEXUS_SMOKE_PORT sets the local port of the port-forward (18090 by default); the local tests point it at a stub server.

SMOKE_PORT=${NEXUS_SMOKE_PORT:-18090}
BASE=http://127.0.0.1:$SMOKE_PORT

fail() { echo "FAILED: $1" >&2; exit 1; }
step() { echo "== $*"; }
# api <method> <path> [JSON body]: prints the response body, then the HTTP status on the last line.
api() {
  local body=()
  [ -n "${3:-}" ] && body=(-H 'Content-Type: application/json' -d "$3")
  curl -s -m 20 -X "$1" "${body[@]}" -w '\n%{http_code}' "$BASE$2"
}
code() { tail -n1 <<<"$1"; }
json() { sed '$d' <<<"$1"; }
# get <python expression on d>: reads the JSON on standard input.
get() { python3 -c "import sys,json; d=json.load(sys.stdin); print($1)"; }
# wait_for <seconds> <description> <command...>: retries the command every second until it succeeds.
wait_for() {
  local limit=$1 what=$2
  shift 2
  for _ in $(seq "$limit"); do "$@" && return 0; sleep 1; done
  fail "timed out: $what"
}

# open_port_forward: opens the port-forward to svc/nexus-dashboard with the access NEXUS_ACCESS, closes it on exit, and waits
# for /healthz to answer 204.
open_port_forward() {
  step "port-forward to the dashboard with the access $NEXUS_ACCESS"
  nexusctl --nexusconfig "$NEXUS_ACCESS" -n nexus-system port-forward svc/nexus-dashboard "$SMOKE_PORT:8090" >/dev/null &
  smoke_pf=$!
  trap 'kill $smoke_pf 2>/dev/null' EXIT
  wait_for 30 "$BASE/healthz does not answer 204 (has the access $NEXUS_ACCESS expired? nexusadm grant list; is port $SMOKE_PORT already taken?)" smoke_healthy
}
smoke_healthy() { [ "$(code "$(api GET /healthz)")" = 204 ]; }

# wait_run_end <run> <seconds>: waits until the run ends or waits for a person, and leaves its status in run_status.
run_status=""
wait_run_end() {
  smoke_run=$1
  wait_for "$2" "the run $1 has not ended" smoke_run_ended
}
smoke_run_ended() {
  run_status=$(json "$(api GET "/api/runs/$smoke_run")" | get "d.get('status','')")
  case $run_status in completed|failed|cancelled|lost|waiting|awaiting_answer) return 0 ;; *) return 1 ;; esac
}

# print_run_steps <run detail JSON>: one line per step, then the output of the failed steps and the failure outside awf.
print_run_steps() {
  python3 -c '
import json,sys
d=json.loads(sys.argv[1])
for s in d.get("steps",[]):
    print("   step %-22s %-10s %s" % (s.get("name",""), s.get("status",""), (s.get("error") or s.get("message") or "")[:160]))
for s in d.get("steps",[]):
    if s.get("status") == "failed" and s.get("output"):
        print("   output of the step %s:" % s.get("name",""))
        for line in s["output"].splitlines()[-20:]:
            print("     " + line)
f=d.get("failure")
if f:
    print("   failure outside awf: %s: %s" % (f.get("reason",""), f.get("message","")))
' "$1"
}
