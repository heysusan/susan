#!/bin/sh
# Essai avec un vrai awf : après SIGKILL d'awf, le plugin s'arrête dans les cinq secondes.
# Usage : e2e/kill.sh <binaire awf> <dossier de travail vide>
set -eu
AWF=$(realpath "$1"); T=$(realpath "$2")
HERE=$(cd "$(dirname "$0")/.." && pwd)
. "$HERE/e2e/lib.sh"
prepare
cp "$HERE"/e2e/workflows/long.yaml "$T/proj/.awf/workflows/"
recipient
cd "$T/proj"
"$AWF" run long >"$T/run.log" 2>&1 & AWFPID=$!

# Les enfants directs d'awf, lus dans /proc : l'image du run n'a pas pgrep. Le plugin se reconnaît à son nom de processus.
children() { awk -v parent="$AWFPID" '$4 == parent { print $1, $2 }' /proc/[0-9]*/stat 2>/dev/null; }
PLUGIN=""
for _ in 1 2 3 4 5 6 7 8 9 10; do
  PLUGIN=$(children | grep 'awf-plugin' | cut -d' ' -f1 | head -n1 || true)
  [ -n "$PLUGIN" ] && break
  sleep 0.5
done
[ -n "$PLUGIN" ] || { kill "$AWFPID" 2>/dev/null || true; fail "plugin non démarré"; }
SLEEPER=$(children | grep -v 'awf-plugin' | cut -d' ' -f1 | head -n1 || true)

kill -9 "$AWFPID"
START=$(date +%s)
while kill -0 "$PLUGIN" 2>/dev/null; do
  [ $(( $(date +%s) - START )) -lt 5 ] || { kill "$PLUGIN"; fail "le plugin tourne encore 5 s après SIGKILL d'awf"; }
  sleep 0.2
done
echo "ok : le plugin s'est arrêté $(( $(date +%s) - START )) s après SIGKILL d'awf"
# L'étape sleep d'awf reste orpheline (constat 53) : on la retire.
[ -z "$SLEEPER" ] || kill "$SLEEPER" 2>/dev/null || true
