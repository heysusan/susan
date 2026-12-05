#!/bin/sh
# Essai avec un vrai awf : le plugin se charge, remet les changements d'étape et la demande à son destinataire par le
# protocole du run, et le run s'arrête sur `waiting`.
# Usage : e2e/run.sh <binaire awf> <dossier de travail vide>
set -eu
AWF=$(realpath "$1"); T=$(realpath "$2")
HERE=$(cd "$(dirname "$0")/.." && pwd)
. "$HERE/e2e/lib.sh"
prepare
cp "$HERE"/e2e/workflows/*.yaml "$T/proj/.awf/workflows/"
recipient
"$AWF" plugin list | grep -q 'nexus.*loaded' || fail "plugin non chargé"
cd "$T/proj"
set +e; "$AWF" run ask >"$T/run.log" 2>&1; CODE=$?; set -e
[ "$CODE" = 3 ] || { cat "$T/run.log" >&2; fail "code de sortie $CODE au lieu de 3"; }
sleep 1 # le plugin vide sa file à l'arrêt d'awf
R="$T/received.txt"
grep -q '"CurrentStep": *"waiting"' "$T"/share/awf/states/*.json || fail "le run ne s'est pas arrêté sur waiting"
grep -q '^hello emitter=EMITTER_PLUGIN run=op-run-1 ' "$R" || fail "le plugin ne s'est pas annoncé pour le run de l'opérateur"
[ "$(grep -c '^request ' "$R")" = 1 ] || fail "attendu une demande, une seule"
grep -q '^request seq=[0-9]* question_id=use kind=decision resume_step=use options=2 recommended=A$' "$R" || fail "la demande n'a pas son contenu"
grep -q '^event seq=[0-9]* step=first status=STEP_STATUS_COMPLETED$' "$R" || fail "le changement de l'étape first manque"
grep -q '^lost ' "$R" && fail "une perte est déclarée"
# Les numéros se suivent sans trou, à partir de 1.
grep -o 'seq=[0-9]*' "$R" | cut -d= -f2 | awk '$1 != NR { exit 1 }' || fail "les numéros de séquence ont un trou"
[ -f "$T/plugin.started" ] || fail "le plugin n'a pas laissé son témoin de démarrage"
echo "ok : $(grep -c '^event ' "$R") changements d'étape, 1 demande acquittée, état waiting"
