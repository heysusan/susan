#!/usr/bin/env bash
# Construit dist/caddy : Caddy avec le hub Mercure et le module nexus_dashboard de ce dépôt.
# Les caches Go restent dans le projet (.go/).
set -euo pipefail
cd "$(dirname "$0")/.."
export GOCACHE="$PWD/.go/cache" GOPATH="$PWD/.go/path" GOMODCACHE="$PWD/.go/mod" GOFLAGS=-modcacherw
go tool xcaddy build \
  --with github.com/dunglas/mercure/caddy \
  --with github.com/gplanchat/susan="$PWD" \
  --output dist/caddy
