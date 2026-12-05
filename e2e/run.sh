#!/usr/bin/env bash
# Scénario de bout en bout de l'opérateur sur le MicroK8s local (tâche 7.1 du change workflow-operator).
#
# Le script compile le contrôleur et l'agent, construit leurs images, les importe dans le runtime du cluster, installe le
# contrôleur (CRD, Kueue, droits, PKI de cert-manager), prépare deux projets, lance e2e/e2e_test.go, puis supprime tout ce
# qu'il a créé. KEEP=1 laisse l'installation en place pour l'examiner.
#
# Prérequis : docker, cert-manager et Kueue installés sur le cluster, l'accès au socket du runtime (groupe microk8s).
set -euo pipefail
cd "$(dirname "$0")/.."

K=${E2E_KUBECTL:-microk8s kubectl}
CTR=(/snap/microk8s/current/bin/ctr --address /var/snap/microk8s/common/run/containerd.sock --namespace k8s.io)
work=$(mktemp -d)
pids=()

kc() { $K "$@"; }

cleanup() {
  for pid in "${pids[@]:-}"; do pkill -P "$pid" 2>/dev/null || true; kill "$pid" 2>/dev/null || true; done
  if [ "${KEEP:-0}" != 1 ]; then
    echo "== nettoyage"
    kc delete namespace e2e-a e2e-b nexus-system --ignore-not-found --wait=false || true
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

# Le scénario lit les journaux, ouvre des redirections de ports et supprime des Jobs : l'API doit joindre le kubelet.
# Après un changement de réseau, le certificat du kubelet ne couvre plus l'adresse du nœud et ces appels échouent.
if ! kc -n kube-system logs deploy/coredns --tail=1 >/dev/null 2>"$work/precheck.log"; then
  echo "Le cluster ne sert pas les journaux des pods :" >&2
  cat "$work/precheck.log" >&2
  echo "Si le certificat du kubelet ne couvre plus l'adresse du nœud, relancez MicroK8s : sudo snap restart microk8s" >&2
  exit 3
fi
kc -n kube-system get pods >/dev/null

echo "== compilation"
mkdir -p "$work/operator" "$work/agent"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$work/operator/nexus-operator" ./cmd/nexus-operator
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$work/agent/nexus-collector" ./cmd/nexus-collector
cp e2e/operator.Dockerfile "$work/operator/Dockerfile"
cp e2e/agent/Dockerfile "$work/agent/Dockerfile"
cp -r e2e/agent/workflows "$work/agent/workflows"

echo "== images"
docker build -q -t nexus-operator:0.1.0 "$work/operator"
docker build -q -t nexus-collector:0.1.0 "$work/agent"
for image in nexus-operator:0.1.0 nexus-collector:0.1.0; do
  docker save "$image" | "${CTR[@]}" images import --no-unpack - >/dev/null
done

echo "== installation"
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
  NEXUS_OPERATOR_LIMIT_GLOBAL=3 NEXUS_OPERATOR_LIMIT_PER_PROJECT=1 NEXUS_OPERATOR_LIMITS_PER_PROJECT=e2e-a=1,e2e-b=2 \
  NEXUS_OPERATOR_HEARTBEAT=3s NEXUS_OPERATOR_SWEEP=3s NEXUS_OPERATOR_RETRIES=1 \
  NEXUS_OPERATOR_COLLECTOR_CPU=100m NEXUS_OPERATOR_COLLECTOR_MEMORY=128Mi
kc -n nexus-system rollout status deploy/nexus-operator --timeout=180s

echo "== projets"
kubeconfig="$work/kubeconfig"
$K config view --raw >"$kubeconfig"
printf '%s' "$token_key" >"$work/token-key"
(
  export KUBECONFIG="$kubeconfig" NEXUS_OPERATOR_GRPC_ADDR=:7443
  CGO_ENABLED=0 go run ./cmd/nexus-operator provision e2e-a e2e-b
)
for project in e2e-a e2e-b; do
  kc apply -f - <<EOF
apiVersion: cert-manager.io/v1
kind: Certificate
metadata: { name: nexus-collector-tls, namespace: $project }
spec:
  secretName: nexus-collector-tls
  commonName: agent-$project
  usages: [client auth, digital signature]
  privateKey: { algorithm: ECDSA, size: 256 }
  issuerRef: { name: nexus-ca, kind: ClusterIssuer }
EOF
  kc -n "$project" wait --for=condition=Ready certificate/nexus-collector-tls --timeout=120s
done

echo "== scénario"
kc -n nexus-system port-forward svc/nexus-operator-api 18443:8443 >"$work/pf-api.log" 2>&1 &
pids+=($!)
# kubectl port-forward s'arrête quand une connexion échoue (ici, après la suppression d'un Job) : on la relance.
(while true; do kc -n nexus-system port-forward svc/nexus-control-plane 17443:7443 >>"$work/pf-plane.log" 2>&1; sleep 1; done) &
pids+=($!)
for _ in $(seq 30); do # l'API répond 401 sans jeton dès que la redirection et le serveur sont prêts
  [ "$(curl -sk -o /dev/null -w '%{http_code}' https://127.0.0.1:18443/v1/runs || true)" = 401 ] && break
  sleep 1
done

E2E_KUBECTL="$K" E2E_API=https://127.0.0.1:18443 E2E_TOKEN="$api_token" E2E_PLANE=127.0.0.1:17443 E2E_TOKEN_KEY="$token_key" \
  go test -tags e2e -count=1 -timeout 15m -v ./e2e/
