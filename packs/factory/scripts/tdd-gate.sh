#!/usr/bin/env bash
# Garde d'une phase du cycle TDD : tdd-gate.sh <red|green|review|final> <hexagone> [fichier-de-test...]
#
# La décision vient des outils, jamais d'une déclaration de l'agent.
#   0   la phase est franchie
#   2   mauvais usage, ou réglage manquant dans .awf/factory.json
#   10  RED : le test réussit sans code de production, il ne prouve rien
#   11  RED : aucun fichier de test nouveau ou modifié à exécuter
#   12  RED : le test n'a pas pu s'exécuter (pas de rapport : configuration, commande ou démarrage en échec)
#   20  GREEN : un test échoue, la phase REVIEW n'est pas lancée
#   30  REVIEW : la revue échoue (sortie brute de l'outil, sans résumé)
#
# La phase « final » est la revue qui suit la boucle de correction : elle ne relance la revue que si la dernière
# n'a pas réussi, car la boucle se termine aussi quand une revue passe.
#
# RED n'exécute que les tests de la tranche (arguments, TDD_RED_FILES, ou à défaut les fichiers de test nouveaux
# ou modifiés selon git) et lit le rapport JUnit : un échec compte seulement s'il vient d'un test.
# Le statut de chaque phase est écrit dans TDD_STATUS_FILE (par défaut .awf/status/tdd-slice.json), car le code
# de sortie d'awf ne reprend pas celui du workflow.
#
# Remplacements : TDD_RED_CMD (écrit son rapport dans $TDD_REPORT), TDD_TEST_CMD, TDD_REVIEW_CMD ;
# TDD_DRY_RUN=1 affiche les commandes sans les lancer.
#
# La sortie brute de la revue est aussi écrite dans TDD_REVIEW_OUTPUT (par défaut .awf/status/review-last.txt) :
# la boucle de correction du workflow la fait lire à l'agent sans passer par son prompt.
set -u

phase=${1:-}
hexagon=${2:-}
shift 2 2>/dev/null || true
files=("$@")
[[ ${#files[@]} -eq 0 && -n ${TDD_RED_FILES:-} ]] && read -r -a files <<<"$TDD_RED_FILES"

# Réglages de l'hexagone : .awf/factory.json du projet (FACTORY_CONFIG en tests). Clés : root, test, review, red,
# test_pattern, report. La commande « red » reçoit TDD_REPORT_REL et TDD_FILES_REL (chemins relatifs à root).
config=${FACTORY_CONFIG:-.awf/factory.json}
config_missing() { # config_missing <détail>
  echo "$1 Complétez .awf/factory.json (voir la documentation du pack factory)." >&2
  exit 2
}
[[ -f $config ]] || config_missing "Le fichier de réglages $config n'existe pas."
setting() { jq -r --arg h "$hexagon" --arg k "$1" '.hexagons[$h][$k] // empty' "$config"; }
jq -e --arg h "$hexagon" '.hexagons[$h]' "$config" >/dev/null 2>&1 || config_missing "L'hexagone « $hexagon » n'est pas décrit dans $config."
need() { # need <clé> : la valeur de la clé, ou arrêt avec le nom de la clé
  local v
  v=$(setting "$1")
  [[ -n $v ]] || config_missing "La clé « $1 » de l'hexagone « $hexagon » manque dans $config."
  printf '%s' "$v"
}
root=$(setting root)

# Les réglages ne sont exigés que pour la phase qui s'en sert.
case "$phase" in
  green) test_cmd=${TDD_TEST_CMD:-$(need test)} || exit 2 ;;
  review) review_cmd=${TDD_REVIEW_CMD:-$(need review)} || exit 2 ;;
  red) test_pattern=$(need test_pattern) && report_default=$(need report) || exit 2
       [[ -n ${TDD_RED_CMD:-} ]] || red_template=$(need red) || exit 2 ;;
esac
report=${TDD_REPORT:-${report_default:-}}
export TDD_REPORT="$report"
status_file=${TDD_STATUS_FILE:-.awf/status/tdd-slice.json}
review_output=${TDD_REVIEW_OUTPUT:-.awf/status/review-last.txt}

record() { # record <code> <message>
  [[ -n ${TDD_DRY_RUN:-} ]] && return 0
  mkdir -p "$(dirname "$status_file")"
  printf '{"phase":"%s","hexagon":"%s","code":%s,"message":"%s"}\n' "$phase" "$hexagon" "$1" "${2//\"/\'}" >"$status_file"
}
finish() { record "$1" "$2"; exit "$1"; }

run() {
  if [[ -n ${TDD_DRY_RUN:-} ]]; then echo "$1"; return 0; fi
  bash -c "$1" 2>&1
}

# Fichiers de test de la tranche : ceux que git voit nouveaux ou modifiés, hexagone par hexagone.
changed_tests() {
  git status --porcelain --untracked-files=all 2>/dev/null | sed -E 's/^.{3}//; s/.* -> //' | grep -E "$test_pattern"
}

# Compte les échecs et les erreurs de test du rapport JUnit (tests exécutés, échecs, erreurs).
junit_counts() {
  local head tests failures errors
  head=$(grep -m1 -oE '<testsuites?[^>]* (failures|errors)="[0-9]+"[^>]*>' "$1" 2>/dev/null) || return 1
  tests=$(grep -oE ' tests="[0-9]+"' <<<"$head" | head -1 | grep -oE '[0-9]+'); failures=$(grep -oE ' failures="[0-9]+"' <<<"$head" | head -1 | grep -oE '[0-9]+')
  errors=$(grep -oE ' errors="[0-9]+"' <<<"$head" | head -1 | grep -oE '[0-9]+')
  echo "${tests:-0} ${failures:-0} ${errors:-0}"
}

red_command() { # commande RED qui n'exécute que les fichiers de la tranche
  local f list=""
  for f in "${files[@]}"; do list+=" ${f#"$root"/}"; done
  TDD_REPORT_REL=${report#"$root"/} TDD_FILES_REL=${list# } envsubst '$TDD_REPORT_REL $TDD_FILES_REL' <<<"$red_template"
}

case "$phase" in
  red)
    if [[ ${#files[@]} -eq 0 ]]; then
      mapfile -t files < <(changed_tests)
    fi
    if [[ ${#files[@]} -eq 0 && -z ${TDD_RED_CMD:-} ]]; then
      echo "Aucun fichier de test nouveau ou modifié pour l'hexagone $hexagon : la phase RED doit écrire au moins un test."
      finish 11 "aucun fichier de test"
    fi
    cmd=${TDD_RED_CMD:-$(red_command)}
    [[ -n ${TDD_DRY_RUN:-} ]] || mkdir -p "$(dirname "$report")"
    rm -f "$report"
    run "$cmd"
    [[ -n ${TDD_DRY_RUN:-} ]] && exit 0
    if ! counts=$(junit_counts "$report"); then
      echo
      echo "Le test n'a pas pu s'exécuter : aucun rapport de test dans $report. Corrigez la commande ou la configuration, puis relancez RED."
      finish 12 "pas de rapport"
    fi
    read -r tests failures errors <<<"$counts"
    if [[ $((failures + errors)) -eq 0 ]]; then
      echo
      echo "Le test écrit en RED réussit sans code de production ($tests test(s) exécuté(s)) : il ne prouve rien. Écrivez un test qui échoue pour la bonne raison."
      finish 10 "le test réussit"
    fi
    echo
    echo "RED : $((failures + errors)) échec(s) de test sur $tests, causés par les tests de la tranche."
    finish 0 "red ok"
    ;;
  green)
    if ! run "$test_cmd"; then
      echo
      echo "Un test échoue à la fin de la phase GREEN : la phase REVIEW n'est pas lancée."
      finish 20 "test en échec"
    fi
    finish 0 "green ok"
    ;;
  review)
    rc=0
    if [[ -n ${TDD_DRY_RUN:-} ]]; then
      run "$review_cmd"
    else
      mkdir -p "$(dirname "$review_output")"
      bash -c "$review_cmd" 2>&1 | tee "$review_output"
      rc=${PIPESTATUS[0]}
    fi
    if [[ $rc -ne 0 ]]; then
      echo
      echo "La phase REVIEW échoue : corrigez ce que l'outil signale ci-dessus."
      finish 30 "revue en échec"
    fi
    finish 0 "review ok"
    ;;
  final)
    if [[ -z ${TDD_DRY_RUN:-} && -f $status_file ]] && grep -q '"phase":"review","hexagon":"'"$hexagon"'","code":0' "$status_file"; then
      echo "La revue a déjà réussi : elle n'est pas relancée."
      exit 0
    fi
    phase=review
    exec bash "$0" review "$hexagon"
    ;;
  *)
    echo "Phase inconnue « $phase » : choisissez red, green, review ou final." >&2
    exit 2
    ;;
esac
