#!/usr/bin/env bash
# Construit les images de ce dépôt et les pousse dans le registre du cluster nexus (addon registry de MicroK8s), d'où les
# nœuds les tirent par localhost:32000. Le registre s'atteint du poste par un port-forward, sous un accès que le script
# demande et révoque lui-même : une fenêtre de confirmation s'ouvre.
#
#   TAG=0.1.0 deploy/helm/nexus-factory/push-images.sh        release 0.1.0 (tout déploiement sur nexus est une release)
#   deploy/helm/nexus-factory/push-images.sh                  essai, sous une étiquette datée AAAAMMJJ-HHMM-commit
#
# Le script refuse de pousser quand des fichiers suivis par git sont modifiés : l'image ne correspondrait à aucun commit.
# ALLOW_DIRTY=1 pousse quand même, sous une étiquette qui finit par -dirty.
# Il refuse aussi une étiquette que le registre contient déjà, avant tout push : les nœuds tirent les images en IfNotPresent,
# et un nœud qui a déjà l'image sous cette étiquette garderait l'ancienne.
#
# Accès demandé : registry-push, 30 minutes, port-forward dans le namespace du registre. Aucun Secret n'est lu.
# Variables : NEXUS_IMAGE_OWNER (par défaut nexus), NEXUS_REGISTRY_NAMESPACE (par défaut container-registry),
# NEXUS_PUSH_PORT (port local du port-forward, par défaut 5000), NEXUS_ACCESS (un accès déjà accordé, à employer tel quel),
# NEXUS_PUSH_TRIES (essais de push par image, par défaut 3 : le port-forward redémarre entre deux essais).
# Après le push, déployez cette version, puis publiez la release : « Mettre à jour » de docs/installer-et-mettre-a-jour.md de heysusan/susan-dev.
set -euo pipefail
cd "$(dirname "$0")/../../.."
. deploy/lib/nexus.sh

OWNER=${NEXUS_IMAGE_OWNER:-nexus}
REGISTRY_NS=${NEXUS_REGISTRY_NAMESPACE:-container-registry}
PORT=${NEXUS_PUSH_PORT:-5000}
REGISTRY=localhost:$PORT

dirty=
if [ -n "$(git status --porcelain --untracked-files=no -- .)" ]; then
  [ "${ALLOW_DIRTY:-}" = 1 ] || fail "Des fichiers suivis par git sont modifiés : l'image ne correspondrait à aucun commit. Commitez-les, ou lancez le script depuis un worktree propre. ALLOW_DIRTY=1 pousse quand même, sous une étiquette -dirty."
  dirty=-dirty
fi
tag=${TAG:-"$(date +%Y%m%d-%H%M)-$(git rev-parse --short HEAD)$dirty"}

# A registry that answers before the forward is another forward, left by an earlier run or another session: pushing
# through it would hide that this run reaches nothing by itself. Checked before the access, so no window opens for nothing.
if [ "$(curl -s -o /dev/null -w '%{http_code}' "http://$REGISTRY/v2/" || true)" != 000 ]; then
  fail "Le port $PORT répond déjà, avant tout port-forward de ce script : un autre port-forward l'occupe (ss -ltnp | grep :$PORT le nomme). Arrêtez-le, ou choisissez un autre port avec NEXUS_PUSH_PORT. Aucun accès n'a été demandé."
fi

# The images are built before the access is requested: a build reaches Docker Hub for its base images, and a failed
# name lookup there must neither waste the access nor leave half the images pushed. Each build is tried NEXUS_BUILD_TRIES
# times (3 by default); the layers already built stay in the cache.
BUILD_TRIES=${NEXUS_BUILD_TRIES:-3}
IMAGES=()
build() { # <nom> <Dockerfile> [options de docker buildx build]
  local ref=$REGISTRY/$OWNER/$1:$tag try
  # The tag names the commit: an image already built under it holds the same code. Reusing it spares a build that reaches
  # Docker Hub for nothing. NEXUS_REBUILD=1 builds it again.
  if [ "${NEXUS_REBUILD:-}" != 1 ] && [ -z "$dirty" ] && docker image inspect "$ref" >/dev/null 2>&1; then
    echo "  $1:$tag : image déjà construite, reprise telle quelle."
    IMAGES+=("$1")
    return 0
  fi
  for try in $(seq "$BUILD_TRIES"); do
    if docker buildx build -q --load -f "$2" "${@:3}" -t "$ref" . >/dev/null; then
      IMAGES+=("$1")
      return 0
    fi
    [ "$try" -lt "$BUILD_TRIES" ] || break
    echo "  $1:$tag : la construction a échoué, nouvel essai ($((try + 1)) sur $BUILD_TRIES)." >&2
    sleep 5
  done
  fail "L'image $1:$tag ne se construit pas après $BUILD_TRIES essais. Lisez l'erreur de docker ci-dessus : une résolution DNS qui expire vient du réseau du poste. Aucun accès n'a été demandé."
}
echo "Construction des images $tag :"
build nexus-operator deploy/operator/Dockerfile
build nexus-runner deploy/runner/Dockerfile
# L'image de travail du pack openspec-tdd part de l'image du run de cette même version.
build nexus-runner-flow deploy/runner-flow/Dockerfile --build-arg "RUNNER_IMAGE=$REGISTRY/$OWNER/nexus-runner:$tag"
# Celle d'un projet en Go part de l'image de travail du pack de cette même version.
build nexus-runner-flow-go deploy/runner-flow-go/Dockerfile --build-arg "RUNNER_FLOW_IMAGE=$REGISTRY/$OWNER/nexus-runner-flow:$tag"
build nexus-dashboard deploy/dashboard/Dockerfile --build-arg "RUNNER_IMAGE=$REGISTRY/$OWNER/nexus-runner:$tag"

need_access registry-push 30m "Pousser les images nexus-operator, nexus-runner, nexus-runner-flow et nexus-dashboard $tag dans le registre du cluster" \
  --port-forward "$REGISTRY_NS"

# kc is a function, so $! is the pid of a subshell, with nexusctl and kubectl below it. set -m gives the forward its own
# process group, and stop_forward stops the whole group: killing the subshell alone left kubectl holding the port.
forward=
stop_forward() {
  [ -z "$forward" ] || kill -- "-$forward" 2>/dev/null || true
  forward=
}
# start_forward (re)starts the forward and waits for the registry. A forward can drop during a long push (the nodes are on
# Wi-Fi): push_image calls it again before its next attempt.
start_forward() {
  stop_forward
  set -m
  kc -n "$REGISTRY_NS" port-forward svc/registry "$PORT:5000" >/dev/null 2>&1 &
  forward=$!
  set +m
  for _ in $(seq 40); do
    [ "$(curl -s -o /dev/null -w '%{http_code}' "http://$REGISTRY/v2/" || true)" != 200 ] || return 0
    kill -0 "$forward" 2>/dev/null || break
    sleep 0.5
  done
  return 1
}
trap 'stop_forward; release_access' EXIT

start_forward || fail "Le registre ne répond pas sur $REGISTRY : le port-forward vers svc/registry du namespace $REGISTRY_NS n'a pas abouti. Vérifiez que le port $PORT est libre et que l'addon registry tourne (nexusctl -n $REGISTRY_NS get pods)."

# A tag is pushed once. The pods pull with IfNotPresent: a node that already holds an image under this tag keeps running
# it, whatever the registry holds after a second push. Checked before any push, so the registry keeps one image per tag.
for name in "${IMAGES[@]}"; do
  if curl -s "http://$REGISTRY/v2/$OWNER/$name/tags/list" | grep -q "\"$tag\""; then
    fail "L'étiquette $tag est déjà dans le registre pour $OWNER/$name : un nœud qui a déjà tiré cette image sous $tag garderait l'ancienne. Aucune image n'a été poussée. Relancez avec une version suivante, par exemple TAG=<x.y.z+1>."
  fi
done

# push_image <nom> pushes the image, then checks its tag in the registry: an interrupted push does not pass for a
# delivery. On failure it restarts the forward and pushes again, NEXUS_PUSH_TRIES times in all (3 by default). The layers
# the registry already holds are not sent again.
TRIES=${NEXUS_PUSH_TRIES:-3}
push_image() {
  local ref=$REGISTRY/$OWNER/$1:$tag try
  for try in $(seq "$TRIES"); do
    if docker push -q "$ref" >/dev/null && curl -s "http://$REGISTRY/v2/$OWNER/$1/tags/list" | grep -q "\"$tag\""; then
      return 0
    fi
    [ "$try" -lt "$TRIES" ] || break
    echo "  $1:$tag : le push a échoué, le port-forward redémarre (essai $((try + 1)) sur $TRIES)." >&2
    start_forward || fail "Le port-forward vers svc/registry n'a pas redémarré après l'échec du push de $1:$tag. Vérifiez les nœuds (nexusadm node list), puis relancez le script : les couches déjà envoyées ne repartent pas."
  done
  fail "L'image $1:$tag n'est pas dans le registre après $TRIES essais de push. Vérifiez les nœuds (nexusadm node list) et le registre (nexusctl -n $REGISTRY_NS get pods), puis relancez le script."
}

echo "Images poussées sous $OWNER :"
for name in "${IMAGES[@]}"; do
  push_image "$name"
  echo "  $name:$tag"
done

echo "Déploiement de $tag, puis publication de la release : section « Mettre à jour » de docs/installer-et-mettre-a-jour.md de heysusan/susan-dev."
