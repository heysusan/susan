#!/usr/bin/env bash
# Prépare un projet sur l'installation du chart nexus-factory, par l'API de l'opérateur : son namespace, sa file Kueue, sa
# politique réseau, les droits de l'opérateur, le certificat client des agents, le compte de service Forgejo et le Secret
# nexus-agent-credentials. La commande peut se relancer : elle reprend à l'étape en échec.
#
#   deploy/new-project.sh <projet> [--repository <propriétaire/nom>] [--api-key]
#
# --api-key ouvre une fenêtre où saisir la clé du modèle. Une fenêtre de confirmation accorde d'abord l'accès de la commande
# (10 minutes, révoqué à la fin).
set -euo pipefail
exec nexusadm project create "$@"
