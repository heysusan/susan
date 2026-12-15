#!/usr/bin/env bash
# Construit le frontend (dashboard/) dans internal/runs/ui/webui/dist : le module Caddy l'embarque (go:embed).
# Le bundle est versionné, comme le code généré d'internal/agentproto : `xcaddy build --with <ce dépôt>` n'a pas npm.
# Usage : scripts/build-web.sh [--check]   (--check échoue si le bundle versionné diffère de ce que les sources produisent)
# Prérequis : npm --prefix dashboard install. Le cache npm reste dans le projet (.npm-cache).
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
dest="$root/internal/runs/ui/webui/dist"
export npm_config_cache="$root/.npm-cache"

build() { # $1 : dossier de sortie, vidé avant
  rm -rf "$1" && mkdir -p "$1"
  cd "$root/dashboard"
  npx esbuild nexus-dashboard=src/ui/index.ts nexus-workflow-editor=src/ui/editor-index.ts \
    --bundle --format=esm --minify --legal-comments=none --outdir="$1"
  cp index.html editor.html servers.html requests.html backlog.html budget.html board.html change.html clients.html client.html costs.html run.html positronic.css prefs.js "$1/"
}

if [[ ${1:-} == --check ]]; then
  mkdir -p "$root/.go"
  tmp=$(mktemp -d "$root/.go/web-check.XXXXXX")
  trap 'rm -rf "$tmp"' EXIT
  build "$tmp/dist"
  diff -r "$tmp/dist" "$dest" >/dev/null || { echo "Le bundle de internal/runs/ui/webui/dist est périmé : lancez scripts/build-web.sh." >&2; exit 1; }
else
  build "$dest"
fi
