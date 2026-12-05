#!/bin/sh
# Lance les trois essais avec l'awf de l'image nexus-runner. L'image n'a pas Go : le plugin et le faux destinataire sont
# construits sur le poste, puis montés dans le conteneur.
# Usage : e2e/in-image.sh <image nexus-runner>
set -eu
IMAGE=$1
HERE=$(cd "$(dirname "$0")/.." && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
WORK="$ROOT/.go/e2e-plugin"
mkdir -p "$WORK/bin" "$WORK/run" "$WORK/resume" "$WORK/kill"
# Les fichiers d'un essai précédent appartiennent à l'utilisateur de l'image : c'est elle qui les retire.
docker run --rm --entrypoint /bin/sh -v "$WORK:/w" "$IMAGE" -c 'rm -rf /w/run/* /w/resume/* /w/kill/*'
export GOCACHE="${GOCACHE:-$ROOT/.go/cache}" GOPATH="${GOPATH:-$ROOT/.go/path}" GOMODCACHE="${GOMODCACHE:-$ROOT/.go/mod}" GOFLAGS="${GOFLAGS:--modcacherw}"
(cd "$HERE" && CGO_ENABLED=0 go build -o "$WORK/bin/awf-plugin-nexus" . && CGO_ENABLED=0 go build -o "$WORK/bin/receiver" ./e2e/receiver)
chmod -R a+rwX "$WORK" # l'image tourne sous un autre utilisateur que le poste
for trial in run resume kill; do
  echo "== $trial"
  docker run --rm --entrypoint /bin/sh -e NEXUS_E2E_BIN=/e2e-bin -e HOME=/work -e TMPDIR=/work/tmp \
    -e NEXUS_E2E_PACK=/src/packs/factory/workflows -e NEXUS_E2E_DOCS=/src/docs \
    -v "$HERE:/src/cmd/nexus-plugin:ro" -v "$ROOT/packs/factory/workflows:/src/packs/factory/workflows:ro" -v "$ROOT/docs:/src/docs:ro" \
    -v "$WORK/bin:/e2e-bin:ro" -v "$WORK/$trial:/work" \
    "$IMAGE" -c "mkdir -p /work/tmp /work/t && /src/cmd/nexus-plugin/e2e/$trial.sh /usr/local/bin/awf /work/t"
done
echo "ok : les trois essais passent avec l'awf de $IMAGE"
