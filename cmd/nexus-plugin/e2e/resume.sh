#!/bin/sh
# Essai avec un vrai awf du workflow type `ask` du pack factory, qui appelle l'opération nexus.ask du plugin : il se
# valide, s'arrête sur `waiting`, se reprend par la commande que donne docs/demander-a-une-personne.md, et finit en
# erreur quand le dépôt échoue. Awf 0.11.7 refusait de valider et de reprendre un tel workflow ; la 0.11.8 les accepte.
# Usage : e2e/resume.sh <binaire awf> <dossier de travail vide>
# NEXUS_E2E_PACK et NEXUS_E2E_DOCS nomment le dossier des workflows du pack et celui de la documentation ; par défaut,
# ceux du dépôt.
set -eu
AWF=$(realpath "$1"); T=$(realpath "$2")
HERE=$(cd "$(dirname "$0")/.." && pwd)
PACK=${NEXUS_E2E_PACK:-$HERE/../../packs/factory/workflows}
DOCS=${NEXUS_E2E_DOCS:-$HERE/../../docs}
. "$HERE/e2e/lib.sh"
prepare
cp "$PACK/ask.yaml" "$T/proj/.awf/workflows/"
recipient
cd "$T/proj"
"$AWF" validate ask >"$T/validate.log" 2>&1 || { grep -m1 operation "$T/validate.log" >&2; fail "awf validate refuse un workflow qui appelle une opération de plugin"; }
set +e; "$AWF" run ask >"$T/run.log" 2>&1; CODE=$?; set -e
[ "$CODE" = 3 ] || { cat "$T/run.log" >&2; fail "le run sort en code $CODE au lieu de 3 (waiting)"; }
grep -q '"CurrentStep": *"waiting"' "$T"/share/awf/states/*.json || fail "le run ne s'est pas arrêté sur waiting"
[ "$(grep -c '^request ' "$T/received.txt")" = 1 ] || fail "attendu une demande, une seule"
grep -q '^request seq=[0-9]* question_id=check kind=decision resume_step=check options=2 recommended=A$' "$T/received.txt" || fail "la demande n'a pas son contenu"

# La commande de reprise est lue dans la page de documentation : elle doit tourner telle qu'écrite.
ID=$(basename "$(ls "$T"/share/awf/states/*.json)" .json)
DOCUMENTED=$(grep -m1 '^awf resume <run> ' "$DOCS/demander-a-une-personne.md") || fail "la page ne contient pas la commande awf resume"
ARGS=$(printf '%s' "$DOCUMENTED" | sed -e 's/^awf //' -e "s/<run>/$ID/" -e 's/<réponse>/B/')
# shellcheck disable=SC2086 # la commande documentée se découpe sur ses espaces
set +e; "$AWF" $ARGS >"$T/resume.log" 2>&1; CODE=$?; set -e
[ "$CODE" = 0 ] || { cat "$T/resume.log" >&2; fail "« $DOCUMENTED » sort en code $CODE"; }
grep -q 'ANSWER=B' "$T"/share/awf/states/*.json || fail "la réponse n'est pas arrivée à l'étape use"
[ "$(wc -l < trace.txt)" = 1 ] || fail "l'étape before a été rejouée"
[ "$(grep -c '^request ' "$T/received.txt")" = 1 ] || fail "la reprise a posé la question une seconde fois"

# Dépôt en échec : le destinataire ne répond pas, le run finit sur err et non sur waiting.
mkdir -p "$T/failing/.awf/workflows" "$T/share-failing"
cp "$PACK/ask.yaml" "$T/failing/.awf/workflows/"
cd "$T/failing"
set +e; XDG_DATA_HOME="$T/share-failing" NEXUS_AGENT_SOCKET="$T/absente.sock" "$AWF" run ask >"$T/failing.log" 2>&1; CODE=$?; set -e
[ "$CODE" = 3 ] || { cat "$T/failing.log" >&2; fail "le run sans destinataire sort en code $CODE au lieu de 3"; }
grep -q '"CurrentStep": *"err"' "$T"/share-failing/awf/states/*.json || fail "un dépôt non confirmé a laissé le run ailleurs que sur err"
echo "ok : le workflow ask du pack se valide, attend, se reprend par la commande documentée, et finit en erreur sans destinataire"
