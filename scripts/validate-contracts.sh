#!/usr/bin/env bash
# Valide api/openapi.yaml et api/asyncapi.yaml. Caches npm dans le projet.
set -euo pipefail
cd "$(dirname "$0")/.."
export npm_config_cache="$PWD/.npm-cache"
npx --yes @redocly/cli@1.34.5 lint api/openapi.yaml
npx --yes @asyncapi/cli@3.4.2 validate api/asyncapi.yaml
