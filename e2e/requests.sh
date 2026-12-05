#!/usr/bin/env bash
# This script does not run today: it applies deploy/operator/rbac.yaml, deploy/kueue/clusterqueue.yaml, deploy/pki.yaml and the
# deployments of deploy/operator/ and deploy/dashboard/, removed when the chart replaced them. Port it to the chart before using it.
# Essais de bout en bout des demandes, des pannes, des pertes et d'un item sur le MicroK8s local (tâches 10.1, 10.3, 10.4 et 10.5 du
# change agent-requests).
#
# Le script construit les images (opérateur, run avec les workflows d'essai, tableau de bord), les importe dans le runtime du
# cluster, installe l'opérateur, un Forgejo d'essai et le tableau de bord (CRD, Kueue, droits, PKI de cert-manager), prépare un
# projet, lance les essais de e2e/, puis supprime tout ce qu'il a créé. KEEP=1 laisse l'installation en place pour l'examiner.
#
# Ce qu'il crée, et seulement cela : les namespaces nexus-system, e2e-req et e2e-forgejo, la CRD workflowruns.nexus.dashboard, le ClusterQueue nexus-cq,
# le ClusterRole et le ClusterRoleBinding nexus-operator, les émetteurs nexus-ca et nexus-selfsigned, le certificat nexus-ca de cert-manager.
# Il ne touche ni à la configuration de MicroK8s, ni à ses certificats, ni à ses modules.
#
# Prérequis : docker, cert-manager et Kueue installés sur le cluster, l'accès au socket du runtime (groupe microk8s).
set -euo pipefail
cd "$(dirname "$0")/.."

K=${E2E_KUBECTL:-kubectl}
CTR=(/snap/microk8s/current/bin/ctr --address /var/snap/microk8s/common/run/containerd.sock --namespace k8s.io)
PROJECT=e2e-req
# Un poste saturé fait échouer ces essais sans rien dire du comportement testé : l'API de Kubernetes répond trop lentement, Kueue perd
# son bail de leader et s'arrête (plus aucun Job n'est admis), les redirections de port ne répondent plus. Le script s'arrête avant
# d'installer quoi que ce soit quand la charge dépasse deux fois le nombre de cœurs. E2E_SKIP_LOAD_CHECK=1 passe outre.
cores=$(nproc)
load=$(cut -d' ' -f1 /proc/loadavg)
if [ "${E2E_SKIP_LOAD_CHECK:-0}" != 1 ] && awk -v l="$load" -v c="$cores" 'BEGIN { exit !(l > 2 * c) }'; then
  echo "La charge du poste est de $load pour $cores cœurs : les essais y échoueraient pour des raisons étrangères à ce qu'ils testent." >&2
  echo "Attendez qu'elle retombe, ou arrêtez les travaux lourds en cours (tests de mutation, builds), puis relancez. E2E_SKIP_LOAD_CHECK=1 passe outre." >&2
  exit 5
fi

work=$(mktemp -d)
pids=()

kc() { $K "$@"; }

# Une redirection de port est liée à un pod : un redémarrage du plan de contrôle la coupe. La boucle la rétablit, ce qui permet
# à l'essai de redémarrer le tableau de bord et l'opérateur sans perdre l'accès (tâche 10.3).
forward() {
  local ns=$1 target=$2 ports=$3 log=$4
  ( while :; do kc -n "$ns" port-forward "$target" "$ports" >>"$log" 2>&1 || true; sleep 1; done ) &
  pids+=($!)
}

cleanup() {
  for pid in "${pids[@]:-}"; do pkill -P "$pid" 2>/dev/null || true; kill "$pid" 2>/dev/null || true; pkill -P "$pid" 2>/dev/null || true; done
  if [ "${KEEP:-0}" != 1 ]; then
    echo "== nettoyage"
    kc delete namespace "$PROJECT" nexus-system e2e-forgejo --ignore-not-found --wait=false || true
    kc delete clusterqueue.kueue.x-k8s.io nexus-cq --ignore-not-found || true
    kc delete crd workflowruns.nexus.dashboard --ignore-not-found || true
    kc delete clusterrole nexus-operator --ignore-not-found || true
    kc delete clusterrolebinding nexus-operator --ignore-not-found || true
    kc delete clusterissuer nexus-ca nexus-selfsigned --ignore-not-found || true
    kc -n cert-manager delete certificate nexus-ca --ignore-not-found 2>/dev/null || true
    kc -n cert-manager delete secret nexus-ca --ignore-not-found 2>/dev/null || true
  fi
  rm -rf "$work"
}
trap cleanup EXIT

# Le scénario lit les journaux des pods : l'API doit joindre le kubelet. Après un changement de réseau, son certificat peut ne plus
# couvrir l'adresse du nœud, et ces appels échouent. Le script s'arrête alors sans rien installer.
if ! kc -n kube-system logs deploy/coredns --tail=1 >/dev/null 2>"$work/precheck.log"; then
  echo "Le cluster ne sert pas les journaux des pods :" >&2
  cat "$work/precheck.log" >&2
  echo "Si le certificat du kubelet ne couvre plus l'adresse du nœud, relancez MicroK8s : sudo snap restart microk8s" >&2
  exit 3
fi

echo "== images"
docker build -q -f deploy/operator/Dockerfile -t nexus-operator:0.1.0 .
docker buildx build -q --load -f deploy/runner/Dockerfile -t nexus-runner:0.1.0 .
docker build -q -f e2e/requests/Dockerfile -t nexus-collector-req:0.1.0 e2e/requests
docker buildx build -q --load -f deploy/dashboard/Dockerfile -t nexus-dashboard:0.1.0 .
for image in nexus-operator:0.1.0 nexus-collector-req:0.1.0 nexus-dashboard:0.1.0; do
  # Un téléchargement raté du kubelet laisse un enregistrement de type text/html sous le nom de l'image, et l'import ne le
  # remplace pas toujours : le pod reste alors en ErrImagePull. On le supprime avant d'importer.
  "${CTR[@]}" images rm "docker.io/library/${image}" >/dev/null 2>&1 || true
  docker save "$image" | "${CTR[@]}" images import --no-unpack - >/dev/null
done
if "${CTR[@]}" images ls | grep -E 'nexus-(operator|collector-req|dashboard):0.1.0' | grep -q 'text/html'; then
  echo "Une image importée a un enregistrement text/html : le runtime du cluster ne peut pas la démarrer." >&2
  exit 4
fi

echo "== installation de l'opérateur"
kc apply -f deploy/crds/workflowruns.nexus.dashboard.yaml
kc apply -f deploy/kueue/clusterqueue.yaml
kc apply -f deploy/operator/rbac.yaml
kc apply -f deploy/pki.yaml
token_key=$(openssl rand -hex 32)
api_token=$(openssl rand -hex 24)
kc -n nexus-system create secret generic nexus-operator-token-key --from-literal=key="$token_key" --dry-run=client -o yaml | kc apply -f -
kc -n nexus-system wait --for=condition=Ready certificate/nexus-operator-grpc certificate/nexus-operator-api --timeout=180s
kc -n nexus-system patch secret nexus-operator-api --type merge -p "{\"stringData\":{\"token\":\"$api_token\"}}"
kc apply -f deploy/operator/deployment.yaml
kc -n nexus-system scale deploy/nexus-operator --replicas=1
kc -n nexus-system set env deploy/nexus-operator \
  NEXUS_OPERATOR_COLLECTOR_IMAGE=nexus-collector-req:0.1.0 NEXUS_OPERATOR_LIMIT_GLOBAL=3 NEXUS_OPERATOR_LIMIT_PER_PROJECT=2 \
  NEXUS_OPERATOR_HEARTBEAT=3s NEXUS_OPERATOR_SWEEP=3s NEXUS_OPERATOR_RETRIES=1 \
  NEXUS_OPERATOR_COLLECTOR_CPU=100m NEXUS_OPERATOR_COLLECTOR_MEMORY=128Mi
kc -n nexus-system rollout status deploy/nexus-operator --timeout=180s

echo "== forgejo"
# Un Forgejo dans le cluster, sans accès depuis le réseau local. L'image vient du Docker local (docker pull si elle manque) ; on
# supprime l'enregistrement du runtime avant l'import, comme pour les autres images.
forgejo_image=codeberg.org/forgejo/forgejo:17
docker image inspect "$forgejo_image" >/dev/null 2>&1 || docker pull -q "$forgejo_image" >/dev/null
"${CTR[@]}" images rm "$forgejo_image" >/dev/null 2>&1 || true
docker save "$forgejo_image" | "${CTR[@]}" images import --no-unpack - >/dev/null
kc apply -f e2e/forgejo.yaml
kc -n e2e-forgejo rollout status deploy/forgejo --timeout=240s
# Le compte existe déjà quand le script est relancé sur un Forgejo encore là : la création du jeton, plus bas, échoue alors bruyamment
# s'il manque vraiment.
kc -n e2e-forgejo exec deploy/forgejo -- su-exec 1000 forgejo admin user create --admin --username tester --password 'Tester-pass-1' \
  --email tester@example.test --must-change-password=false >/dev/null 2>&1 || true
forward e2e-forgejo svc/forgejo 13000:3000 "$work/pf-forgejo.log"
for _ in $(seq 30); do
  [ "$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:13000/api/healthz || true)" = 200 ] && break
  sleep 1
done
forgejo_token=$(curl -sf -u tester:Tester-pass-1 -X POST http://127.0.0.1:13000/api/v1/users/tester/tokens -H 'Content-Type: application/json' \
  -d "{\"name\":\"e2e-$(date +%s)\",\"scopes\":[\"all\"]}" | sed -n 's/.*"sha1":"\([^"]*\)".*/\1/p')
[ -n "$forgejo_token" ] || { echo "Le jeton de Forgejo n'a pas pu être créé." >&2; exit 1; }

echo "== installation du tableau de bord"
# Le tableau de bord lit le dépôt tester/e2e-item de ce Forgejo, toutes les 3 secondes. Le dépôt est créé par l'essai de l'item.
kc -n nexus-system create secret generic forgejo-forge --from-literal=FORGEJO_URL=http://forgejo.e2e-forgejo.svc:3000 \
  --from-literal=FORGEJO_TOKEN="$forgejo_token" --from-literal=FORGEJO_WEBHOOK_SECRET=essai --dry-run=client -o yaml | kc apply -f -
kc -n nexus-system create secret generic nexus-dashboard-operator --from-literal=token="$api_token" --from-literal=key="$token_key" \
  --dry-run=client -o yaml | kc apply -f -
ca=$(kc -n nexus-system get secret nexus-operator-api -o jsonpath='{.data.ca\.crt}' | base64 -d)
kc -n nexus-system create secret generic nexus-dashboard-operator-ca --from-literal=ca.crt="$ca" --dry-run=client -o yaml | kc apply -f -
kc apply -f deploy/dashboard/deployment.yaml
# Pas de clone du dépôt : le dossier que lit la validation d'un change (openspec validate) reçoit le change factice de e2e/items,
# monté depuis un ConfigMap. L'essai de l'item le fait valider pour de bon par openspec, dans le pod.
change=e2e/items/openspec/changes/e2e-item
kc -n nexus-system create configmap e2e-item-change --from-file=proposal.md=$change/proposal.md \
  --from-file=spec.md=$change/specs/e2e-item/spec.md --from-file=tasks.md=$change/tasks.md --dry-run=client -o yaml | kc apply -f -
kc -n nexus-system patch deploy/nexus-dashboard --type json -p '[{"op":"remove","path":"/spec/template/spec/initContainers"}]'
repo_volume=$(kc -n nexus-system get deploy/nexus-dashboard -o json | python3 -c '
import json, sys
volumes = json.load(sys.stdin)["spec"]["template"]["spec"]["volumes"]
print(next(i for i, v in enumerate(volumes) if v["name"] == "repo"))')
kc -n nexus-system patch deploy/nexus-dashboard --type json -p "[{\"op\":\"replace\",\"path\":\"/spec/template/spec/volumes/$repo_volume\",\"value\":{\"name\":\"repo\",\"configMap\":{\"name\":\"e2e-item-change\",\"items\":[
  {\"key\":\"proposal.md\",\"path\":\"project/openspec/changes/e2e-item/proposal.md\"},
  {\"key\":\"spec.md\",\"path\":\"project/openspec/changes/e2e-item/specs/e2e-item/spec.md\"},
  {\"key\":\"tasks.md\",\"path\":\"project/openspec/changes/e2e-item/tasks.md\"}]}}}]"
kc -n nexus-system set env deploy/nexus-dashboard NEXUS_DASHBOARD_REFRESH=3s
kc -n nexus-system rollout status deploy/nexus-dashboard --timeout=240s

echo "== projet"
kubeconfig="$work/kubeconfig"
$K config view --raw >"$kubeconfig"
(
  export KUBECONFIG="$kubeconfig" NEXUS_OPERATOR_GRPC_ADDR=:7443
  CGO_ENABLED=0 go run ./cmd/nexus-operator provision "$PROJECT"
)
kc apply -f - <<EOF
apiVersion: cert-manager.io/v1
kind: Certificate
metadata: { name: nexus-collector-tls, namespace: $PROJECT }
spec:
  secretName: nexus-collector-tls
  commonName: agent-$PROJECT
  usages: [client auth, digital signature]
  privateKey: { algorithm: ECDSA, size: 256 }
  issuerRef: { name: nexus-ca, kind: ClusterIssuer }
EOF
kc -n "$PROJECT" wait --for=condition=Ready certificate/nexus-collector-tls --timeout=120s

echo "== scénario"
forward nexus-system svc/nexus-operator-api 18443:8443 "$work/pf-api.log"
forward nexus-system svc/nexus-dashboard 18090:8090 "$work/pf-dash.log"
ready=false
for _ in $(seq 60); do
  if [ "$(curl -sk -m 5 -o /dev/null -w '%{http_code}' https://127.0.0.1:18443/v1/runs || true)" = 401 ] \
    && [ "$(curl -s -m 5 -o /dev/null -w '%{http_code}' http://127.0.0.1:18090/healthz || true)" = 204 ] \
    && [ "$(curl -s -m 5 -o /dev/null -w '%{http_code}' http://127.0.0.1:13000/api/healthz || true)" = 200 ]; then
    ready=true
    break
  fi
  sleep 1
done
if [ "$ready" != true ]; then
  echo "Les redirections de port vers l'opérateur, le tableau de bord ou Forgejo ne répondent pas : les essais ne sont pas lancés." >&2
  exit 6
fi

export E2E_KUBECTL="$K" E2E_API=https://127.0.0.1:18443 E2E_TOKEN="$api_token" E2E_DASHBOARD=http://127.0.0.1:18090 E2E_REQUESTS_PROJECT="$PROJECT"
export E2E_FORGEJO=http://127.0.0.1:13000 E2E_FORGEJO_AUTH='tester:Tester-pass-1'
# Le redémarrage du plan de contrôle passe en dernier : il perturbe les autres essais.
go test -tags e2e -count=1 -timeout 15m -v -run 'TestRequestsScenario|TestAgentKilled|TestAgentLost|TestEventsCaughtUp|TestItemLifecycle' ./e2e/
go test -tags e2e -count=1 -timeout 15m -v -run 'TestControlPlaneRestart' ./e2e/
