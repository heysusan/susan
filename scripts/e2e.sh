#!/usr/bin/env bash
# Scénario de bout en bout : vrai Caddy (dist/caddy), dossier d'états synthétique, éléments exécutés sous jsdom.
# Seconde partie (change extra-sources), avec le vrai awf : deux projets, un awf serve par projet, un awf run tracé vers
# otlp_listen. Le stockage, les données et la configuration d'AWF sont dans un dossier jetable : le stockage réel n'est
# ni lu ni écrit. Elle est ignorée si awf n'est pas dans le PATH.
# Prérequis : scripts/build-caddy.sh et npm --prefix dashboard install.
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD
work=$(mktemp -d)
pids=()
trap 'for pid in "${pids[@]:-}"; do kill "$pid" 2>/dev/null || true; done; rm -rf "$work"' EXIT
export AWF_STATES_DIR="$work/states" AWF_SERVERS_FILE="$work/servers.json" MERCURE_PUBLISHER_JWT_KEY=0123456789abcdef0123456789abcdef
mkdir -p "$AWF_STATES_DIR"
dist/caddy run --config Caddyfile >"$work/caddy.log" 2>&1 &
caddy=$!
pids+=("$caddy")
for _ in $(seq 50); do curl -sf localhost:8080/api/source >/dev/null && break; sleep 0.2; done
(cd dashboard && E2E_URL=http://localhost:8080 E2E_STATES_DIR="$AWF_STATES_DIR" NODE_OPTIONS=--experimental-eventsource \
  npx vitest run --config vitest.e2e.config.ts)
kill "$caddy" 2>/dev/null || true

# --- Sources : un awf serve par projet et les traces OTLP -------------------------------------------------------------
command -v awf >/dev/null || { echo "awf absent du PATH : scénario des sources ignoré"; exit 0; }
echo "== sources : deux projets, un awf serve par projet, un awf run tracé"
data="$work/data" otlp=127.0.0.1:14317 api=http://localhost:18080/api
projects=(alpha beta) ports=(12511 12512)
export XDG_DATA_HOME="$work/xdg-data" XDG_CONFIG_HOME="$work/xdg-config"
mkdir -p "$data" "$XDG_DATA_HOME" "$XDG_CONFIG_HOME"
for i in 0 1; do
  mkdir -p "$work/${projects[$i]}/.awf/workflows"
  cp "$root/e2e/sources/demo.yaml" "$work/${projects[$i]}/.awf/workflows/demo.yaml"
  (cd "$work/${projects[$i]}" && exec awf serve --port "${ports[$i]}" --storage "$data" >"$work/serve-${projects[$i]}.log" 2>&1) &
  pids+=($!)
done

# Le Caddyfile du dépôt, sur un autre port, avec les directives des sources.
sed -e 's/8080/18080/g' -e "/mercure_publisher_secret/a\\
				otlp_listen $otlp\\
				awf_serve http://127.0.0.1:${ports[0]} ${projects[0]}\\
				awf_serve http://127.0.0.1:${ports[1]} ${projects[1]}" Caddyfile >"$work/Caddyfile.sources"
AWF_STATES_DIR="$data/states" AWF_SERVERS_FILE="$work/servers-sources.json" \
  dist/caddy run --config "$work/Caddyfile.sources" >"$work/caddy-sources.log" 2>&1 &
pids+=($!)

fail() {
  echo "ECHEC : $1" >&2
  for f in "$work"/*.log; do echo "--- $f" >&2; tail -5 "$f" >&2; done
  exit 1
}
until_json() { # until_json <description> <url> <filtre jq vrai> : attend 40 s que le filtre soit vrai
  for _ in $(seq 80); do curl -sf "$2" | jq -e "$3" >/dev/null 2>&1 && return 0; sleep 0.5; done
  fail "$1"
}
until_json "le récepteur OTLP ne démarre pas" "$api/source" '.sources[] | select(.name=="otlp" and .state=="available")'

# Un run lancé par le serveur du projet alpha, un run de la CLI tracé pour le projet beta.
for _ in $(seq 40); do
  curl -sf -X POST "http://127.0.0.1:${ports[0]}/api/workflows/local/demo/run" -H 'Content-Type: application/json' -d '{"inputs":{}}' >/dev/null && started=1 && break
  sleep 0.5
done
[ "${started:-0}" = 1 ] || fail "alpha : le serveur n'a pas démarré le workflow"
(cd "$work/beta" && awf run demo --storage "$data" --otel-exporter "$otlp" --otel-service-name beta >"$work/run-beta.log" 2>&1) \
  || fail "beta : awf run a échoué"

# Les traces arrivent par lots de 5 s : le run de beta prend le statut du stockage et le projet de la trace.
until_json "alpha : le run du serveur n'a pas le projet alpha et le statut terminé" "$api/runs" \
  '[.items[] | select(.project=="alpha" and .status=="completed")] | length == 1'
until_json "beta : le run de la CLI n'a pas le projet beta (trace) et le statut terminé (stockage)" "$api/runs" \
  '[.items[] | select(.project=="beta" and .status=="completed")] | length == 1'
beta=$(curl -sf "$api/runs" | jq -r '.items[] | select(.project=="beta") | .id')
curl -sf "$api/runs/$beta" | jq -e '[.steps[].name] == ["build","ship"] and all(.steps[]; .startedAt != null and .finishedAt != null)' >/dev/null \
  || fail "beta : les étapes ou leurs horodatages manquent"
curl -sf "$api/source" | jq -e 'all(.sources[]; if .name == "operator" then .state == "disabled" else .state == "available" end)' >/dev/null \
  || fail "l'état des sources n'est pas celui attendu"
[ "$(curl -sf "$api/runs" | jq '[.items[] | select(.status=="unknown")] | length')" = 0 ] || fail "un run est resté à l'issue inconnue"
echo "sources : OK (alpha via awf serve, beta via la trace OTLP)"
