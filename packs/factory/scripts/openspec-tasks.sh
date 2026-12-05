#!/usr/bin/env bash
# Lanceur de openspec-tasks.mts (TypeScript exécuté par Node, comme la commande de bout en bout).
# Résout node même hors du PATH d'un shell interactif (nvm).
NODE=$(command -v node) || NODE=$(ls -v "$HOME"/.nvm/versions/node/*/bin/node 2>/dev/null | tail -1)
exec "$NODE" "$(dirname "$(readlink -f "$0")")/openspec-tasks.mts" "$@"
