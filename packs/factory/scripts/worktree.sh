#!/usr/bin/env bash
# Worktrees git d'un lot de changes : worktree.sh <create|settings|claim|release|run-all|run-tasks|verify|merge> ...
#
#   create <change>                   .worktrees/<change> sur la branche change/<change>, issu de la branche courante
#   settings [--max-changes N] [--max-tasks N] [--max-total N]
#                                     JSON des réglages : option, puis .awf/factory.json, puis FACTORY_MAX_*, puis 2/1/3
#   claim --run ID --pid PID <change>...   réserve les changes, tout ou rien ; release --run ID <change>... les rend
#   run-all [réglages] <change>...    applique chaque change (awf run apply-change dans son worktree), au plus max-changes à la fois
#   run-tasks <change> [réglages] <numéro>...   une tâche par sous-worktree .worktrees/<change>--<numéro>, fusionnée dans
#                                     le worktree du change ; rapport .awf/status/run-tasks.json du worktree du change
#   verify <change>                   le dépôt principal est resté tel que create l'a trouvé
#   merge <change>                    fusionne change/<change> dans la branche courante du dépôt principal ; au premier
#                                     conflit la fusion est annulée et les fichiers sont nommés
#
# Variables : AWF_BIN (lanceur, par défaut awf). Les worktrees ne sont créés que sous <dépôt>/.worktrees/.
# ponytail: plafond global max-total tenu par des dossiers verrous dans le dépôt, sans file d'attente équitable.
set -u

awf=${AWF_BIN:-awf}
cmd=${1:-}
shift 2>/dev/null || true

fail() { echo "$1" >&2; exit "${2:-1}"; }

common=$(git rev-parse --path-format=absolute --git-common-dir 2>/dev/null) || fail "Ce dossier n'est pas dans un dépôt git : lancez la commande depuis le projet."
main=$(dirname "$common")
state="$common/factory"
mkdir -p "$state/claims" "$state/slots"

valid_change() { [[ $1 =~ ^[a-z0-9][a-z0-9-]*$ ]] || fail "Le nom de change « $1 » n'est pas valide : lettres minuscules, chiffres et tirets seulement." 2; }
valid_task() { [[ $1 =~ ^[0-9]+\.[0-9]+$ ]] || fail "Le numéro de tâche « $1 » n'est pas valide : deux nombres séparés par un point (1.2)." 2; }
change_dir() { printf '%s/.worktrees/%s' "$main" "$1"; }
excluded=(':(exclude).awf/status')

# Fichiers que git voit modifiés dans le dépôt principal, hors worktrees et rapports.
main_status() { git -C "$main" status --porcelain --untracked-files=all | grep -v -E '^.. (\.worktrees/|\.awf/status/)' | sort; }

commit_all() { # commit_all <dossier> <message>
  git -C "$1" -c advice.addIgnoredFile=false add -A -- . "${excluded[@]}"
  git -C "$1" diff --cached --quiet || git -C "$1" commit -q -m "$2"
}

# Réglages ---------------------------------------------------------------------------------------------------------
resolve_settings() { # résout max_changes, max_tasks, max_total dans les variables globales ; consomme les options
  local opt_changes="" opt_tasks="" opt_total=""
  rest=()
  while [[ $# -gt 0 ]]; do
    case $1 in
      --max-changes) opt_changes=${2:-}; shift 2 ;;
      --max-tasks) opt_tasks=${2:-}; shift 2 ;;
      --max-total) opt_total=${2:-}; shift 2 ;;
      *) rest+=("$1"); shift ;;
    esac
  done
  local file="$main/.awf/factory.json"
  from_file() { [[ -f $file ]] && jq -r ".$1 // empty" "$file" 2>/dev/null; }
  max_changes=${opt_changes:-$(from_file max_changes)}; max_changes=${max_changes:-${FACTORY_MAX_CHANGES:-2}}
  max_tasks=${opt_tasks:-$(from_file max_tasks)}; max_tasks=${max_tasks:-${FACTORY_MAX_TASKS:-1}}
  max_total=${opt_total:-$(from_file max_total)}; max_total=${max_total:-${FACTORY_MAX_TOTAL:-3}}
  local v
  for v in "$max_changes" "$max_tasks" "$max_total"; do
    [[ $v =~ ^[1-9][0-9]*$ ]] || fail "Le réglage « $v » n'est pas valide : donnez un entier à partir de 1." 2
  done
}

# Exécutions concurrentes --------------------------------------------------------------------------------------------
wait_below() { # wait_below <n> : attend que moins de n tâches de fond tournent
  while [[ $(jobs -rp | wc -l) -ge $1 ]]; do wait -n 2>/dev/null || true; done
}

slot_acquire() { # slot_acquire <total> : prend une place globale ; rend son numéro dans $slot
  local total=$1 i holder
  while true; do
    for ((i = 1; i <= total; i++)); do
      if mkdir "$state/slots/$i" 2>/dev/null; then echo "$BASHPID" >"$state/slots/$i/pid"; slot=$i; return; fi
      holder=$(cat "$state/slots/$i/pid" 2>/dev/null || echo 0)
      if [[ $holder -gt 0 ]] && ! kill -0 "$holder" 2>/dev/null; then rm -rf "$state/slots/$i"; fi
    done
    sleep 0.2
  done
}
slot_release() { rm -rf "$state/slots/$1"; }

with_lock() { # with_lock <nom> <commande...> : sérialise les fusions dans un même worktree
  local lock="$state/lock-$1"
  shift
  until mkdir "$lock" 2>/dev/null; do sleep 0.1; done
  "$@"
  local rc=$?
  rmdir "$lock"
  return $rc
}

case "$cmd" in
  create)
    change=${1:-}; valid_change "$change"
    dir=$(change_dir "$change")
    if [[ -e $dir ]]; then
      # Reprise : le worktree d'un change conservé après un échec garde son travail ; l'état de départ est renouvelé.
      if [[ $(git -C "$dir" rev-parse --abbrev-ref HEAD 2>/dev/null) == "change/$change" ]]; then
        main_status >"$state/base-$change"
        echo "Worktree .worktrees/$change repris sur change/$change."
        exit 0
      fi
      fail "Le dossier .worktrees/$change existe déjà et n'est pas le worktree de ce change : supprimez-le ou choisissez un autre nom."
    fi
    branch=$(git -C "$main" symbolic-ref --short HEAD 2>/dev/null) || fail "Le dépôt principal n'est sur aucune branche : placez-vous sur la branche de base."
    git -C "$main" worktree add -q -b "change/$change" "$dir" HEAD || fail "git n'a pas pu créer le worktree .worktrees/$change."
    main_status >"$state/base-$change"
    echo "$branch" >"$state/branch-$change"
    echo "Worktree .worktrees/$change créé sur change/$change."
    ;;

  settings)
    resolve_settings "$@"
    printf '{"max_changes":%s,"max_tasks":%s,"max_total":%s}\n' "$max_changes" "$max_tasks" "$max_total"
    ;;

  claim)
    run="" pid=""
    while [[ ${1:-} == --* ]]; do case $1 in --run) run=${2:-}; shift 2 ;; --pid) pid=${2:-}; shift 2 ;; *) shift ;; esac; done
    [[ -n $run && -n $pid ]] || fail "Indiquez --run et --pid pour réserver des changes." 2
    conflicts=()
    for change in "$@"; do
      valid_change "$change"
      if [[ -f $state/claims/$change ]]; then
        read -r holder_run holder_pid <"$state/claims/$change"
        if [[ $holder_run != "$run" ]] && kill -0 "$holder_pid" 2>/dev/null; then conflicts+=("$change (exécution $holder_run)"); fi
      fi
    done
    if [[ ${#conflicts[@]} -gt 0 ]]; then
      fail "Ces changes sont déjà appliqués par une autre exécution : ${conflicts[*]}. Attendez sa fin ou retirez-les du lot."
    fi
    for change in "$@"; do echo "$run $pid" >"$state/claims/$change"; done
    ;;

  release)
    run=""
    while [[ ${1:-} == --* ]]; do case $1 in --run) run=${2:-}; shift 2 ;; *) shift ;; esac; done
    for change in "$@"; do
      [[ -f $state/claims/$change ]] || continue
      read -r holder_run _ <"$state/claims/$change"
      [[ $holder_run == "$run" ]] && rm -f "$state/claims/$change"
    done
    ;;

  run-all)
    resolve_settings "$@"
    for change in "${rest[@]}"; do
      valid_change "$change"
      [[ -d $(change_dir "$change") ]] || fail "Le worktree .worktrees/$change n'existe pas : créez-le d'abord."
    done
    for change in "${rest[@]}"; do
      wait_below "$max_changes"
      (
        cd "$(change_dir "$change")" || exit 1
        mkdir -p .awf/status
        "$awf" run apply-change --output buffered --input "change=$change" --input "max_tasks=$max_tasks" --input "max_total=$max_total" >.awf/status/run-all.log 2>&1
      ) &
    done
    wait
    ;;

  run-tasks)
    change=${1:-}; shift; valid_change "$change"
    resolve_settings "$@"
    cw=$(change_dir "$change")
    [[ -d $cw ]] || fail "Le worktree .worktrees/$change n'existe pas : créez-le d'abord."
    for id in "${rest[@]}"; do valid_task "$id"; done
    commit_all "$cw" "Avancement du change $change avant les tâches parallèles"
    results=$(mktemp -d)
    for id in "${rest[@]}"; do
      wait_below "$max_tasks"
      (
        sub="$main/.worktrees/$change--$id"
        branch="task/$change/$id"
        slot_acquire "$max_total"
        trap 'slot_release "$slot"' EXIT
        outcome='{"status":"failed","merged":false}'
        if git -C "$main" worktree add -q -b "$branch" "$sub" "change/$change" 2>/dev/null; then
          mkdir -p "$sub/.awf/status"
          if (cd "$sub" && "$awf" run apply-task --output buffered --input "change=$change" --input "task=$id" >.awf/status/apply-task.log 2>&1); then
            commit_all "$sub" "Tâche $id du change $change"
            merge_task() { git -C "$cw" merge -q --no-ff -m "Tâche $id du change $change" "$branch" >/dev/null 2>&1 || { git -C "$cw" merge --abort >/dev/null 2>&1; return 1; }; }
            if with_lock "$change" merge_task; then
              outcome='{"status":"done","merged":true}'
              git -C "$main" worktree remove --force "$sub" && git -C "$main" branch -q -D "$branch"
            fi
          fi
        fi
        echo "$outcome" >"$results/$id.json"
      ) &
    done
    wait
    mkdir -p "$cw/.awf/status"
    for id in "${rest[@]}"; do printf '%s ' "$id"; cat "$results/$id.json"; done | jq -s -R '
      [split("\n")[] | select(. != "") | capture("^(?<id>[^ ]+) (?<o>.*)$") | {key: .id, value: (.o | fromjson)}] | from_entries as $t
      | {tasks: $t, status: (if all($t[]; .status == "done") then "done" else "failed" end)}' >"$cw/.awf/status/run-tasks.json"
    rm -rf "$results"
    [[ $(jq -r .status "$cw/.awf/status/run-tasks.json") == done ]]
    ;;

  verify)
    change=${1:-}; valid_change "$change"
    [[ -f $state/base-$change ]] || fail "Aucun état de départ pour « $change » : le worktree n'a pas été créé par ce script."
    changed=$(diff <(cat "$state/base-$change") <(main_status) | grep '^[<>]' | sed 's/^[<>] ...//' | sort -u)
    [[ -z $changed ]] || fail "Le dépôt principal a changé pendant l'application de « $change » : $(tr '\n' ' ' <<<"$changed")"
    ;;

  merge)
    change=${1:-}; valid_change "$change"
    cw=$(change_dir "$change")
    [[ -d $cw ]] || fail "Le worktree .worktrees/$change n'existe pas."
    commit_all "$cw" "Change $change"
    if ! git -C "$main" merge -q --no-ff -m "Fusion du change $change" "change/$change" >/dev/null 2>&1; then
      files=$(git -C "$main" diff --name-only --diff-filter=U | tr '\n' ' ')
      git -C "$main" merge --abort >/dev/null 2>&1
      fail "Conflit de fusion pour « $change » dans : ${files:-fichiers non déterminés}. La fusion est annulée ; le worktree est conservé."
    fi
    git -C "$main" worktree remove --force "$cw" && git -C "$main" branch -q -d "change/$change"
    echo "Change $change fusionné."
    ;;

  *)
    fail "Commande inconnue « $cmd » : choisissez create, settings, claim, release, run-all, run-tasks, verify ou merge." 2
    ;;
esac
