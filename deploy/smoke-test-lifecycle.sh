#!/usr/bin/env bash
# Plays the whole cycle of a change on the nexus cluster, through the dashboard API as the board does: a Task item of the
# repository owner/repo, then the board actions propose, accept, apply, sync and archive, each through POST /api/items/{id}/runs
# with the workflow and the inputs the board sends (dashboard/src/domain/board.ts, dashboard/src/application/board.ts). Once
# every task is applied, it opens the pull request of the build branch as « Ouvrir la pull request » does, through
# POST /api/items/{id}/pull-request. After each step it reads GET /api/board and checks the column of the card.
#
#   NEXUS_ACCESS=smoke-test deploy/smoke-test-lifecycle.sh [options] owner/repo
#
#   --dry-run          prints the planned API calls; contacts nothing and needs no access
#   --from <step>      resumes the cycle at propose, accept, apply, sync or archive; needs --item after propose
#   --item <id>        the item of the cycle to resume
#   --change <name>    the change name of a new item (default: test-smoke-<date>-<time>)
#   --allow-heysusan   accepts a repository of the heysusan organisation
#
# Same access as deploy/smoke-test.sh (a port-forward to svc/nexus-dashboard in nexus-system):
#
#   nexusadm grant request smoke-test --port-forward nexus-system --duration 2h --holder <name> --reason "<reason>"
#
# The repository can be any repository of the cluster forge: the first run prepares its cluster project prj-xxxxxxxx when none
# holds it yet, and the script prints that project. The cycle merges into the main branch of the repository, so the script
# stops on a repository of heysusan unless --allow-heysusan.
#
# Two transitions are human acts, and the script stops before each with exit code 3 and the command that resumes it:
#   - the confirmation « Prêt » of the accepted change on the board (backlog to ready);
#   - the merge of the pull request of the build branch into main (in-review to done), or of the branch without one.
#
# Exit codes: 0 cycle passed, 1 a step failed, 2 wrong arguments, 3 stopped for a human act.
#
# Environment: NEXUS_SMOKE_LIMIT (seconds a run may last, 1800), NEXUS_SMOKE_COLUMN_LIMIT (seconds the card may take to reach
# its column, 180: the dashboard reads the forge at interval), NEXUS_SMOKE_APPLY_RUNS (apply runs at most, 30),
# NEXUS_SMOKE_PORT (local port, 18090).
set -euo pipefail
. "$(dirname "$0")/lib/smoke.sh"

LIMIT=${NEXUS_SMOKE_LIMIT:-1800}
COLUMN_LIMIT=${NEXUS_SMOKE_COLUMN_LIMIT:-180}
APPLY_RUNS=${NEXUS_SMOKE_APPLY_RUNS:-30}
STEPS=(propose accept apply sync archive)

# The column of the card at each moment of the cycle, with the case of internal/projects/domain/testdata/board-columns.json
# (the fixture of columnOf, shared by the dashboard and its Go side) that places it there. deploy/tests/smoke-lifecycle.sh
# checks each case against the fixture.
#   - accept: flow-accept merges the change into main (accepted: main); columnOf treats every accepted place but none alike.
#   - apply: flow-apply is a work run (internal/projects/domain/runkind.go), so the item counts as started: in-progress.
# moment|column|case of the fixture
EXPECTED_COLUMNS='created|idea|backlog with nothing on the forge is an idea
propose|design|backlog with a drafting branch is in design
accept|design|backlog accepted on a branch is in design
confirmed|ready|ready with a finished run stays ready
apply|in-progress|in progress keeps its status
pull-request|in-review|in review keeps its status
merged|done|done keeps its status
sync|done|done keeps its status
archive|done|done keeps its status'
expected_column() { awk -F'|' -v m="$1" '$1 == m { print $2 }' <<<"$EXPECTED_COLUMNS"; }

usage() {
  sed -n '8,15p' "$0" | sed 's/^# \{0,1\}//' >&2
  exit 2
}
usage_error() {
  echo "$1" >&2
  echo >&2
  usage
}

DRY_RUN=false ALLOW_HEYSUSAN=false FROM=propose ITEM="" CHANGE="" REPO=""
while [ $# -gt 0 ]; do
  case $1 in
    --dry-run) DRY_RUN=true ;;
    --allow-heysusan) ALLOW_HEYSUSAN=true ;;
    --from) [ $# -ge 2 ] || usage_error "--from needs a step: ${STEPS[*]}."; FROM=$2; shift ;;
    --item) [ $# -ge 2 ] || usage_error "--item needs the identifier of an item."; ITEM=$2; shift ;;
    --change) [ $# -ge 2 ] || usage_error "--change needs a change name, such as test-smoke-lifecycle."; CHANGE=$2; shift ;;
    -h|--help) usage ;;
    -*) usage_error "Unknown option $1." ;;
    *) [ -z "$REPO" ] || usage_error "One repository only: $REPO is already given."; REPO=$1 ;;
  esac
  shift
done

[ -n "$REPO" ] || usage_error "The repository is missing. Pass it as owner/repo, such as gplanchat/park."
[[ $REPO =~ ^[^/[:space:]]+/[^/[:space:]]+$ ]] \
  || usage_error "\"$REPO\" is not a repository name. Pass the repository of the forge as owner/repo, such as gplanchat/park, not the name of a cluster project."
OWNER=${REPO%%/*}
if [ "${OWNER,,}" = heysusan ] && [ "$ALLOW_HEYSUSAN" = false ]; then
  usage_error "$REPO belongs to heysusan: the cycle merges a test change into its main branch. Use a test repository, or pass --allow-heysusan if this merge is wanted."
fi
from_index=-1
for i in "${!STEPS[@]}"; do [ "${STEPS[$i]}" = "$FROM" ] && from_index=$i; done
[ "$from_index" -ge 0 ] || usage_error "Unknown step \"$FROM\". The steps are: ${STEPS[*]}."
if [ "$FROM" = propose ]; then
  [ -z "$ITEM" ] || usage_error "--item resumes a cycle and needs --from accept, apply, sync or archive: propose creates its own item."
  CHANGE=${CHANGE:-test-smoke-$(date +%Y%m%d-%H%M)}
  # A change name starts with a type and a dash (CHANGE_TYPES of dashboard/src/domain/backlog.ts): the board offers no draft otherwise.
  [[ $CHANGE =~ ^(build|chore|ci|docs|feat|fix|perf|refactor|revert|spike|style|test)-.+$ ]] \
    || usage_error "\"$CHANGE\" has no type: start the change name with a type and a dash, such as test-$CHANGE."
else
  [ -n "$ITEM" ] || usage_error "--from $FROM resumes a cycle: pass the item with --item <id> (printed by the run that stopped)."
  [ -z "$CHANGE" ] || usage_error "--change applies to a new item only: the item $ITEM already has its change."
fi

resume_hint() { echo "Resume with: NEXUS_ACCESS=$NEXUS_ACCESS $0 --from $1 --item $ITEM $REPO"; }
# pause <what to do> [next step]: stops the cycle before a human act, with the command that resumes it after that act.
pause() {
  echo
  echo "STOPPED: $1"
  [ -z "${2:-}" ] || resume_hint "$2"
  exit 3
}
# broke <step> <message>: stops the cycle on a failure of a step.
broke() { fail "the step $1 of the cycle broke: $2"; }
# resume_from <step>: how to go on after a stop at that step. propose creates its own item, and --item refuses it: a cycle
# stopped at propose starts again with a new item, once the item of the failed one is closed.
resume_from() {
  if [ "$1" = propose ]; then
    echo "close the item $ITEM (POST /api/items/$ITEM/closure), then run the script again without --from and --item"
  else
    echo "resume with --from $1 --item $ITEM"
  fi
}

TITLE="Smoke test: change lifecycle"
DESCRIPTION="Created by deploy/smoke-test-lifecycle.sh. Add a CONTRIBUTING note that says how to run the tests. You can close it."
TITLE_DESCRIPTION_REQUEST="$TITLE

$DESCRIPTION"

if [ "$DRY_RUN" = true ]; then
  echo "Dry run: nothing is contacted. Planned calls on the dashboard API, through a port-forward on 127.0.0.1:$SMOKE_PORT:"
  item=${ITEM:-<new item>}
  change=${CHANGE:-<change of $ITEM>}
  plan_board() { echo "  GET  /api/board?client=<client of the item>&perColumn=200   expect the card $item in the column $(expected_column "$1")"; }
  if [ "$FROM" = propose ]; then
    echo "  GET  /api/repositories?owner=$OWNER&limit=500   the cluster project of $REPO before the first run"
    echo "  POST /api/items  {\"type\":\"Task\",\"title\":\"$TITLE\",\"priority\":\"P3\",\"project\":\"$REPO\",\"change\":\"$change\",...}"
    plan_board created
  else
    echo "  GET  /api/items/$item   the change and the project of the item"
  fi
  for s in "${STEPS[@]:$from_index}"; do
    case $s in
      apply) plan_board confirmed; echo "  (stop if the card is not ready: confirm « Prêt » on the board, then --from apply)" ;;
      sync) plan_board merged; echo "  (stop if the card is not done: merge the build branch, through its pull request or not, then --from sync)" ;;
    esac
    inputs="{\"change\":\"$change\"}"
    [ "$s" = propose ] && inputs="{\"change\":\"$change\",\"request\":\"$TITLE\\n\\n...\"}"
    repeat=""
    [ "$s" = apply ] && repeat="   (again until every task of tasks.md is done, $APPLY_RUNS runs at most)"
    echo "  POST /api/items/$item/runs  {\"project\":\"$REPO\",\"workflow\":\"openspec-tdd/flow-$s\",\"inputs\":$inputs}$repeat"
    echo "  GET  /api/runs/<run>   until the run ends ($LIMIT s at most); expect completed"
    plan_board "$s"
    [ "$s" = accept ] && echo "  (stop: confirm « Prêt » on the board, then --from apply)"
    if [ "$s" = apply ]; then
      echo "  POST /api/items/$item/pull-request   once every task is done, as « Ouvrir la pull request »; expect 201 or 200"
      plan_board pull-request
      echo "  (stop: merge the pull request on the forge, then --from sync)"
    fi
  done
  exit 0
fi

[ -n "${NEXUS_ACCESS:-}" ] || fail "NEXUS_ACCESS is empty. The script reaches the dashboard through a port-forward and needs the name of an access that allows it. Request one with: nexusadm grant request smoke-test --port-forward nexus-system --duration 2h --holder <name> --reason \"<reason>\", then run NEXUS_ACCESS=smoke-test $0 $REPO."

open_port_forward

# read_item: the item in item_json.
item_json=""
read_item() {
  local answer
  answer=$(api GET "/api/items/$ITEM")
  [ "$(code "$answer")" = 200 ] || fail "reading the item $ITEM: $(code "$answer") $(json "$answer")"
  item_json=$(json "$answer")
}
item_field() { get "$1" <<<"$item_json"; }

# card_column: the column of the card of the item on the board filtered by its client, in column; empty when it is on none.
column=""
card_column() {
  local answer
  answer=$(api GET "/api/board?client=$CLIENT&perColumn=200")
  [ "$(code "$answer")" = 200 ] || { column=""; return 0; }
  column=$(json "$answer" | get "next((c['id'] for c in d['columns'] if any(k['item']['id']=='$ITEM' for k in c['cards'])), '')")
}
# expect_column <moment> [other accepted column...]: waits until the card is in the column of the moment, or in one of the others.
expect_column() {
  local moment=$1 wanted
  wanted=$(expected_column "$moment")
  shift
  in_wanted() {
    card_column
    local c
    for c in "$wanted" "$@"; do [ "$column" = "$c" ] && return 0; done
    return 1
  }
  for _ in $(seq "$COLUMN_LIMIT"); do
    if in_wanted "$@"; then
      echo "   board: the card is in $column"
      return 0
    fi
    sleep 1
  done
  local seen=${column:-no column of the board filtered by client=$CLIENT}
  fail "after $moment, the card $ITEM is in $seen after ${COLUMN_LIMIT}s, expected $wanted (case \"$(awk -F'|' -v m="$moment" '$1 == m { print $3 }' <<<"$EXPECTED_COLUMNS")\" of internal/projects/domain/testdata/board-columns.json). Read GET /api/items/$ITEM: its status and its progress place the card."
}

# set_client: the client of the item, which filters the board; an item without client shows on no column of a filtered board.
CLIENT=""
set_client() {
  CLIENT=$(item_field "d.get('client','')")
  [ -n "$CLIENT" ] || fail "the item $ITEM has no client: the dashboard does not list $REPO among the repositories of its forge yet, so the board shows the card under no client. Wait for the next read of the repositories (GET /api/repositories gives its state), then $(resume_from "$FROM")."
}

# print_refusal <answer>: prints the refusal of a Problem, else its code and detail, on stderr.
print_refusal() {
  json "$1" | python3 -c '
import json,sys
try:
    d=json.load(sys.stdin)
except ValueError:
    sys.exit(0)
r=d.get("refusal")
if r:
    print("   refusal %s: %s" % (r.get("code",""), r.get("title","")))
    print("   %s" % r.get("hint",""))
elif d.get("detail"):
    print("   %s: %s" % (d.get("code",""), d.get("detail","")))
' >&2
}

first_run=true
project_before=""
# run_step <step>: launches the workflow of the step with the inputs of the board, waits for its end, and stops on any end but completed.
run_step() {
  local s=$1 body answer run detail project
  read_item
  body=$(python3 -c '
import json,sys
item=json.loads(sys.argv[1])
inputs={"change": item.get("change","")}
if sys.argv[2] == "propose":
    d=item.get("description","")
    inputs["request"]=item["title"] if d == "" else item["title"] + "\n\n" + d
print(json.dumps({"project": item.get("project",""), "workflow": "openspec-tdd/flow-" + sys.argv[2], "inputs": inputs}))
' "$item_json" "$s")
  step "$s: openspec-tdd/flow-$s, change $(item_field "d.get('change','')")"
  answer=$(api POST "/api/items/$ITEM/runs" "$body")
  if [ "$(code "$answer")" != 201 ]; then
    print_refusal "$answer"
    broke "$s" "the run was not started (HTTP $(code "$answer")). Read the refusal above, fix its cause, then $(resume_from "$s")."
  fi
  run=$(json "$answer" | get "d['run_id']")
  echo "   run $run"
  wait_run_end "$run" "$LIMIT"
  detail=$(json "$(api GET "/api/runs/$run")")
  project=$(get "d.get('project') or ''" <<<"$detail")
  echo "   status: $run_status, cluster project: ${project:-unknown}"
  if [ "$first_run" = true ]; then
    first_run=false
    case $project_before in
      "") ;;
      none) echo "   $REPO had no cluster project before this run: the run prepared ${project:-a project the run detail does not name}." ;;
      *) echo "   $REPO was already held by $project_before before this run." ;;
    esac
  fi
  print_run_steps "$detail"
  case $run_status in
    completed) ;;
    waiting|awaiting_answer) broke "$s" "the run $run waits for an answer (status $run_status). Answer it on the dashboard, wait for its end, then resume with --from $(next_step "$s") --item $ITEM." ;;
    *) broke "$s" "the run $run ended as $run_status. The failed step and its output are above; GET /api/runs/$run gives the rest. Fix the cause, then $(resume_from "$s")." ;;
  esac
}
next_step() {
  local i
  for i in "${!STEPS[@]}"; do [ "${STEPS[$i]}" = "$1" ] && { echo "${STEPS[$((i + 1))]:-archive}"; return; }; done
}

# wait_progress <python predicate on the item d> <what is awaited> <step>: polls the item until the progress read on the forge
# satisfies the predicate; the dashboard reads the forge at interval, so one read right after a run can be stale.
wait_progress() {
  for _ in $(seq "$COLUMN_LIMIT"); do
    read_item
    [ "$(item_field "bool($1)")" = True ] && return 0
    sleep 1
  done
  return 1
}
progress_field() { item_field "(d.get('progress') or {}).get('$1')"; }
tasks_open() { item_field "(lambda t: -1 if not t else t['total'] - t['done'])((d.get('progress') or {}).get('tasks'))"; }

if [ "$FROM" = propose ]; then
  step "the cluster project of $REPO before the first run"
  answer=$(api GET "/api/repositories?owner=$OWNER&limit=500")
  [ "$(code "$answer")" = 200 ] || fail "reading the repositories of $OWNER: $(code "$answer") $(json "$answer")"
  project_before=$(json "$answer" | get "next(((r['project'] or 'none') for r in d['repositories'] if r['fullName'].lower()=='${REPO,,}'), '')")
  [ -n "$project_before" ] || fail "$REPO is not among the repositories the dashboard lists for $OWNER. Check the name on the forge, or wait for the next read of the repositories (GET /api/repositories gives its state)."
  echo "   ${project_before/#none/none yet}"

  step "a Task item of $REPO, change $CHANGE"
  body=$(python3 -c 'import json,sys; print(json.dumps({"type":"Task","title":sys.argv[1],"priority":"P3","project":sys.argv[2],"change":sys.argv[3],"description":sys.argv[4]}))' "$TITLE" "$REPO" "$CHANGE" "$DESCRIPTION")
  answer=$(api POST /api/items "$body")
  [ "$(code "$answer")" = 201 ] || fail "item creation: $(code "$answer") $(json "$answer")"
  ITEM=$(json "$answer" | get "d['id']")
  echo "   item $ITEM (resume a stopped cycle with --item $ITEM)"
  read_item
  set_client
  expect_column created
else
  read_item
  [ -n "$(item_field "d.get('change','')")" ] || fail "the item $ITEM has no change name, so the board offers none of the cycle actions. Start a new cycle without --from."
  [ "$(item_field "(d.get('repository') or d.get('project') or '').lower()")" = "${REPO,,}" ] \
    || fail "the item $ITEM belongs to $(item_field "d.get('repository') or d.get('project') or 'no project'"), not to $REPO. Pass the repository of the item."
  set_client
fi

for s in "${STEPS[@]:$from_index}"; do
  case $s in
    propose|accept)
      run_step "$s"
      expect_column "$s"
      if [ "$s" = accept ]; then
        wait_progress "(d.get('progress') or {}).get('accepted') == 'main'" || true
        case $(progress_field accepted) in
          main) pause "the change is accepted on main; confirming it is a human act. Click « Prêt » on its card (column Conception of the board), or ask the owner of $REPO to." apply ;;
          *) broke accept "the accepted change is in \"$(progress_field accepted)\", expected main: merge the acceptance into main, then confirm « Prêt » on the board and resume with --from apply." ;;
        esac
      fi
      ;;
    apply)
      card_column
      [ "$column" = ready ] || [ "$column" = in-progress ] \
        || pause "the card is in ${column:-no column}, not ready: confirm « Prêt » on its card first." apply
      for n in $(seq "$APPLY_RUNS"); do
        read_item
        before=$(tasks_open)
        [ "$before" -ne 0 ] || break
        run_step apply
        if [ "$before" -lt 0 ]; then
          wait_progress "(d.get('progress') or {}).get('tasks')" || true
        else
          wait_progress "(lambda t: bool(t) and t['total'] - t['done'] < $before)((d.get('progress') or {}).get('tasks'))" || true
        fi
        after=$(tasks_open)
        echo "   tasks left: $after (run $n)"
        [ "$after" -ge 0 ] || broke apply "the change has no numbered task in tasks.md after the run: GET /api/items/$ITEM gives its progress."
        [ "$before" -lt 0 ] || [ "$after" -lt "$before" ] || broke apply "the run checked no task of tasks.md ($after left before and after). Read its log, fix the cause, then resume with --from apply --item $ITEM."
      done
      [ "$(tasks_open)" -eq 0 ] || broke apply "tasks are still open after $APPLY_RUNS runs. Raise NEXUS_SMOKE_APPLY_RUNS, then resume with --from apply --item $ITEM."
      expect_column apply ready in-review done
      branch=$(progress_field changeBranch)
      if [ "$column" = ready ] || [ "$column" = in-progress ]; then
        step "pull request of the build branch $branch, as « Ouvrir la pull request »"
        answer=$(api POST "/api/items/$ITEM/pull-request")
        case $(code "$answer") in
          200|201) echo "   pull request #$(json "$answer" | get "d['number']"): $(json "$answer" | get "d['url']")" ;;
          *)
            print_refusal "$answer"
            broke apply "the pull request was not opened (HTTP $(code "$answer")). Read the refusal above, fix its cause, then resume with --from apply --item $ITEM."
            ;;
        esac
        expect_column pull-request
      fi
      case $column in
        in-review) pause "the pull request of the build branch $branch is open: merging it into main is a human act. Merge it on the forge." sync ;;
      esac
      ;;
    sync|archive)
      if [ "$s" = sync ] || [ "$FROM" = archive ]; then
        card_column
        [ "$column" = done ] || pause "the card is in ${column:-no column}, not done: merge the pull request of the build branch, or the branch itself, into main first. The dashboard reads the forge at interval (NEXUS_DASHBOARD_REFRESH, one minute by default): resume after the next read." "$s"
        read_item
        [ "$(progress_field draftingBranch)" != True ] || [ "$(progress_field accepted)" != main ] \
          || fail "the drafting branch docs/propose-$(item_field "d.get('change','')") is still on the forge while the change is on main, and the board offers neither sync nor archive. Delete that branch, then resume with --from $s --item $ITEM."
      fi
      run_step "$s"
      expect_column "$s"
      ;;
  esac
done

wait_progress "(d.get('progress') or {}).get('archived') == 'main'" || true
case $(progress_field archived) in
  main) ;;
  branch) pause "the archive of the change is on a branch: merge it into main on the forge. Every step of the cycle has run; nothing remains to resume." ;;
  *) fail "after archive, the forge shows no archived change folder for $(item_field "d.get('change','')"). GET /api/items/$ITEM gives the progress." ;;
esac

echo
echo "PASSED: item $ITEM, change $(item_field "d.get('change','')") of $REPO went through ${STEPS[*]:$from_index} and is archived on main."
