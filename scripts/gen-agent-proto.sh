#!/usr/bin/env bash
# Génère le code Go du protocole de nexus-collector depuis api/agent/agent.proto (outils dans tools/proto) et contrôle le format.
# Usage : scripts/gen-agent-proto.sh [--check]   (--check échoue si le code généré diffère du dépôt)
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root/tools/proto"
go tool buf lint "$root/api/agent"
if [[ ${1:-} == --check ]]; then
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  go tool buf generate "$root/api/agent" --template "$root/api/agent/buf.gen.yaml" -o "$tmp"
  diff -r "$tmp/internal/agentproto/nexus" "$root/internal/agentproto/nexus" >/dev/null || { echo "Le code généré de internal/agentproto est périmé : lancez scripts/gen-agent-proto.sh." >&2; exit 1; }
else
  go tool buf generate "$root/api/agent" --template "$root/api/agent/buf.gen.yaml" -o "$root"
fi
