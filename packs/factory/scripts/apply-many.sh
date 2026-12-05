#!/usr/bin/env bash
# Phases de .awf/workflows/apply-many.yaml : apply-many.sh <init|create|run|verify|merge|e2e|report>
#
# Entrées (variables d'environnement) :
#   CHANGES  noms des changes séparés par des espaces, dans l'ordre de fusion
#   MAX_CHANGES  changes appliqués en même temps ; MAX en est l'ancien nom (MAX_CHANGES l'emporte)
#   MAX_TASKS    tâches appliquées en même temps dans un groupe (parallèle) d'un change
#   MAX_TOTAL    plafond global de tâches en cours sur la machine
#   Vides, les valeurs viennent de worktree.sh settings (option, config, environnement, défaut).
#   RUN_ID       identifiant de l'exécution (facultatif) ; WORKFLOW_ID l'identifiant du workflow awf qui la porte
#   FACTORY_REQUIRED  outils exigés en phase init (par défaut git jq node openspec)
#   AWF_PID      PID du lanceur de l'exécution, qui tient les changes (par défaut le premier ancêtre nommé « awf »)
#   WORKTREE_BIN   commande worktree.sh (par défaut celui du pack) ; E2E_CMD la commande de bout en bout (par défaut la clé « e2e » de .awf/factory.json)
#
# Plusieurs exécutions peuvent tourner en même temps (sessions différentes). Chacune a un identifiant (RUN_ID, sinon
# horodatage et suffixe aléatoire, retrouvé par WORKFLOW_ID aux phases suivantes) et son dossier
# .awf/status/apply-many/<identifiant>/ : suivi de chaque change (<change>.json), bout en bout (e2e) et rapport final
# (apply-many.json), copié aussi dans .awf/status/apply-many.json (le dernier rapport écrit). Un change n'est appliqué
# que par une exécution à la fois (worktree.sh claim, libéré par release à la fin ou à la mort du lanceur). Contrat avec worktree.sh : create <change> ; run-all [--max-changes N] [--max-tasks N] [--max-total N] <change>... ;
# verify <change> ; merge <change>. L'application d'un change laisse son rapport dans
# .worktrees/<change>/.awf/status/apply-change.json (écrit par apply-change dans le worktree).
set -u

phase=${1:-}
here=$(dirname "$(readlink -f "$0")")
worktree=${WORKTREE_BIN:-$here/worktree.sh}
# Bout en bout : E2E_CMD, sinon la clé « e2e » de .awf/factory.json ; vide, l'étape est sautée.
e2e=${E2E_CMD:-$(jq -r '.e2e // empty' .awf/factory.json 2>/dev/null)}
max_changes=${MAX_CHANGES:-${MAX:-}}
max_tasks=${MAX_TASKS:-}
max_total=${MAX_TOTAL:-}
read -r -a changes <<<"${CHANGES:-}"
base=.awf/status/apply-many

# Identifiant de l'exécution : donné, ou retrouvé par l'identifiant du workflow, ou créé (phase init seulement).
run_id=${RUN_ID:-}
if [[ -z $run_id && -n ${WORKFLOW_ID:-} && -f $base/.runs/$WORKFLOW_ID ]]; then run_id=$(cat "$base/.runs/$WORKFLOW_ID"); fi
if [[ -z $run_id && $phase == init ]]; then run_id="$(date +%Y%m%dT%H%M%S)-$(od -An -N3 -tx1 /dev/urandom | tr -d ' \n')"; fi
if [[ -z $run_id ]]; then
  echo "Cette exécution d'apply-many n'a pas d'identifiant : relancez le workflow depuis la phase init." >&2
  exit 2
fi
dir=$base/$run_id

# PID du lanceur de l'exécution (awf run apply-many), qui vit pendant toutes les phases.
awf_pid() {
  [[ -n ${AWF_PID:-} ]] && { echo "$AWF_PID"; return; }
  local p=$PPID
  while [[ $p -gt 1 ]]; do
    [[ $(cat "/proc/$p/comm" 2>/dev/null) == awf ]] && { echo "$p"; return; }
    p=$(awk '{print $4}' "/proc/$p/stat" 2>/dev/null || echo 1)
  done
  echo "$PPID"
}

state() { printf '%s/%s.json' "$dir" "$1"; }
upd() { # upd <change> <filtre jq> [--arg nom valeur]...
  local change=$1 filter=$2
  shift 2
  local tmp
  tmp=$(mktemp)
  jq "$@" "$filter" "$(state "$change")" >"$tmp" && mv "$tmp" "$(state "$change")"
}
get() { jq -r "$2" "$(state "$1")"; }

case "$phase" in
  init)
    # Outils requis : l'absence de l'un d'eux arrête tout avant la moindre création.
    for tool in ${FACTORY_REQUIRED:-git jq node openspec}; do
      command -v "$tool" >/dev/null || { echo "L'outil « $tool » est introuvable : installez-le avant de lancer le lot." >&2; exit 2; }
    done
    if [[ ${#changes[@]} -eq 0 ]]; then
      echo "Aucun change donné. Indiquez les noms des changes, séparés par des espaces." >&2
      exit 2
    fi
    for change in "${changes[@]}"; do
      if [[ ! $change =~ ^[a-z0-9][a-z0-9-]*$ ]]; then
        echo "Le nom de change « $change » n'est pas valide : lettres minuscules, chiffres et tirets seulement." >&2
        exit 2
      fi
    done
    for setting in "changes simultanés:$max_changes" "tâches simultanées par change:$max_tasks" "tâches en cours au total:$max_total"; do
      value=${setting#*:}
      if [[ -n $value ]] && ! [[ $value =~ ^[1-9][0-9]*$ ]]; then
        echo "Le nombre de ${setting%%:*} « $value » n'est pas valide : donnez un entier à partir de 1." >&2
        exit 2
      fi
    done
    # Un change n'est appliqué que par une exécution à la fois : la réservation échoue avant toute création.
    if ! out=$($worktree claim --run "$run_id" --pid "$(awf_pid)" "${changes[@]}" 2>&1); then
      echo "$out"
      exit 2
    fi
    rm -rf "$dir"
    mkdir -p "$dir" "$base/.runs"
    [[ -n ${WORKFLOW_ID:-} ]] && echo "$run_id" >"$base/.runs/$WORKFLOW_ID"
    echo "Exécution $run_id"
    for change in "${changes[@]}"; do
      printf '{"change":"%s","created":false,"applied":false,"tasks_done":[],"failed":null,"verified":false,"merged":false,"conflict":[],"error":null}\n' "$change" >"$(state "$change")"
    done
    ;;

  create)
    for change in "${changes[@]}"; do
      if out=$($worktree create "$change" 2>&1); then
        upd "$change" '.created=true'
      else
        upd "$change" '.error=$e' --arg e "création du worktree : $(tail -n 5 <<<"$out" | tr '\n' ' ')"
      fi
    done
    ;;

  run)
    created=()
    for change in "${changes[@]}"; do [[ $(get "$change" .created) == true ]] && created+=("$change"); done
    if [[ ${#created[@]} -eq 0 ]]; then
      echo "Aucun worktree créé : rien à appliquer."
    else
      flags=()
      [[ -n $max_changes ]] && flags+=(--max-changes "$max_changes")
      [[ -n $max_tasks ]] && flags+=(--max-tasks "$max_tasks")
      [[ -n $max_total ]] && flags+=(--max-total "$max_total")
      $worktree run-all "${flags[@]}" "${created[@]}" || true
    fi
    # Le rapport d'apply-change dit seul ce qui s'est passé ; le code de sortie de run-all ne sert pas.
    for change in "${created[@]}"; do
      report=.worktrees/$change/.awf/status/apply-change.json
      if [[ -f $report ]]; then
        upd "$change" '.applied=($r.status=="done") | .tasks_done=$r.done | .failed=$r.failed' --argjson r "$(cat "$report")"
      else
        upd "$change" '.error=$e' --arg e "apply-change n'a laissé aucun rapport"
      fi
    done
    ;;

  verify)
    for change in "${changes[@]}"; do
      [[ $(get "$change" .applied) == true ]] || continue
      if out=$($worktree verify "$change" 2>&1); then
        upd "$change" '.verified=true'
      else
        upd "$change" '.error=$e' --arg e "isolation : $(tail -n 5 <<<"$out" | tr '\n' ' ')"
      fi
    done
    ;;

  merge)
    # Un à un, dans l'ordre donné ; au premier conflit, la fusion est annulée par worktree.sh et les suivants ne sont pas tentés.
    stopped=false
    for change in "${changes[@]}"; do
      [[ $(get "$change" .verified) == true ]] || continue
      if [[ $stopped == true ]]; then
        upd "$change" '.error="fusion non tentée : un change précédent est en conflit"'
        continue
      fi
      if out=$($worktree merge "$change" 2>&1); then
        upd "$change" '.merged=true'
      else
        stopped=true
        files=$(grep -oE '[A-Za-z0-9_./-]+\.[A-Za-z0-9]+' <<<"$(grep -i 'conflit\|conflict' <<<"$out")" | sort -u | jq -R . | jq -s .)
        upd "$change" '.conflict=$f | .error=$e' --argjson f "${files:-[]}" --arg e "fusion : $(tail -n 5 <<<"$out" | tr '\n' ' ')"
      fi
    done
    ;;

  e2e)
    merged=false
    for change in "${changes[@]}"; do [[ $(get "$change" .merged) == true ]] && merged=true; done
    if [[ $merged == false ]]; then
      echo "Aucun change fusionné : le bout en bout n'est pas lancé."
      echo skipped >"$dir/e2e"
    elif [[ -z $e2e ]]; then
      echo "Aucune commande de bout en bout (clé « e2e » de .awf/factory.json) : l'étape est sautée."
      echo skipped >"$dir/e2e"
    elif bash -c "$e2e"; then
      echo passed >"$dir/e2e"
    else
      echo failed >"$dir/e2e"
      exit 1
    fi
    ;;

  report)
    e2e_state=$(cat "$dir/e2e" 2>/dev/null || echo skipped)
    note="Le bout en bout teste la branche principale avec les fusions de cette exécution et celles que d'autres exécutions y ont déjà faites."
    jq -s --arg run "$run_id" --arg e2e "$e2e_state" --arg note "$note" \
      '{run_id: $run, changes: ., e2e: $e2e, e2e_note: $note, status: (if ($e2e != "failed") and all(.[]; .merged) then "done" else "failed" end)}' \
      $(for change in "${changes[@]}"; do state "$change"; printf ' '; done) >"$dir/apply-many.json"
    cp "$dir/apply-many.json" .awf/status/apply-many.json
    $worktree release --run "$run_id" "${changes[@]}" || true
    cat "$dir/apply-many.json"
    [[ $(jq -r .status "$dir/apply-many.json") == done ]] || exit 1
    ;;

  *)
    echo "Phase inconnue « $phase » : choisissez init, create, run, verify, merge, e2e ou report." >&2
    exit 2
    ;;
esac
