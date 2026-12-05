#!/usr/bin/env bash
# Essai de l'exécution d'une commande dans un autre conteneur du pod (prototype de nexus-exec), sur le MicroK8s local.
#
# Le script construit nexus-exec, crée un pod de trois conteneurs aux images différentes (un workspace et deux conteneurs
# d'outillage), un compte de service limité à ce pod, et une ValidatingAdmissionPolicy qui n'admet que les programmes déclarés
# pour le run. Il mesure ensuite le comportement (sortie, code, entrée, dossier, refus, durée), puis supprime tout.
# KEEP=1 laisse l'installation en place.
#
# Ce qu'il crée, et seulement cela : le namespace nexus-exec-test, la ValidatingAdmissionPolicy et son binding nexus-exec-allow.
# Il ne touche ni à la configuration de MicroK8s, ni à ses certificats, ni à ses modules.
set -euo pipefail
cd "$(dirname "$0")/.."

K=${E2E_KUBECTL:-kubectl}
NS=nexus-exec-test
work=$(mktemp -d)
failures=0

kc() { $K "$@"; }
cleanup() {
  if [ "${KEEP:-0}" != 1 ]; then
    echo "== nettoyage"
    kc delete validatingadmissionpolicybinding nexus-exec-allow --ignore-not-found || true
    kc delete validatingadmissionpolicy nexus-exec-allow --ignore-not-found || true
    kc delete namespace "$NS" --ignore-not-found --wait=false || true
  fi
  rm -rf "$work"
}
trap cleanup EXIT

check() { # check <description> <attendu> <obtenu>
  if [ "$2" = "$3" ]; then echo "ok   $1"; else echo "FAIL $1 (attendu '$2', obtenu '$3')"; failures=$((failures + 1)); fi
}
contains() { # contains <description> <extrait> <texte>
  if [[ "$3" == *"$2"* ]]; then echo "ok   $1"; else echo "FAIL $1 ('$2' absent de: $3)"; failures=$((failures + 1)); fi
}

echo "== binaire"
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$work/nexus-exec" ./cmd/nexus-exec

echo "== installation"
kc create namespace "$NS"
kc apply -f - <<'EOF'
apiVersion: v1
kind: ServiceAccount
metadata: { name: nexus-exec-run-1, namespace: nexus-exec-test }
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: { name: nexus-exec-run-1, namespace: nexus-exec-test }
rules:
  - { apiGroups: [""], resources: [pods], verbs: [get], resourceNames: [run-1] }
  - { apiGroups: [""], resources: [pods/exec], verbs: [create, get], resourceNames: [run-1] }
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: { name: nexus-exec-run-1, namespace: nexus-exec-test }
subjects: [{ kind: ServiceAccount, name: nexus-exec-run-1, namespace: nexus-exec-test }]
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: Role, name: nexus-exec-run-1 }
---
# Ce que le workflow de run-1 a déclaré : programme@conteneur.
apiVersion: v1
kind: ConfigMap
metadata: { name: allow-run-1, namespace: nexus-exec-test, labels: { nexus.exec/allow: "true" } }
data:
  pod: run-1
  allow: "python3@tool-py cat@tool-busy pwd@tool-busy true@tool-busy"
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicy
metadata: { name: nexus-exec-allow }
spec:
  failurePolicy: Fail
  paramKind: { apiVersion: v1, kind: ConfigMap }
  matchConstraints:
    resourceRules:
      - { apiGroups: [""], apiVersions: [v1], operations: [CONNECT], resources: [pods/exec] }
  matchConditions:
    - name: run-service-accounts
      expression: "request.userInfo.username.startsWith('system:serviceaccount:') && request.userInfo.username.contains(':nexus-exec-')"
  validations:
    # Le compte d'un run ne vaut que pour le pod du même nom, même si RBAC ne le dit pas.
    - messageExpression: "'nexus-exec: this account may only run commands in its own pod'"
      expression: "request.userInfo.username == 'system:serviceaccount:' + request.namespace + ':nexus-exec-' + request.name"
    - messageExpression: "'nexus-exec: ' + (size(object.command) > 5 ? object.command[5] : '?') + ' is not declared for container ' + object.container"
      expression: >-
        params.data.pod != request.name ||
        (size(object.command) > 5 && object.command[0] == 'sh' && object.command[1] == '-c' &&
         object.command[2] == 'cd "$1" && shift && exec "$@"' && object.command[3] == 'nexus-exec' &&
         (object.command[5] + '@' + object.container) in params.data.allow.split(' '))
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicyBinding
metadata: { name: nexus-exec-allow }
spec:
  policyName: nexus-exec-allow
  validationActions: [Deny]
  paramRef:
    parameterNotFoundAction: Deny
    selector: { matchLabels: { nexus.exec/allow: "true" } }
---
apiVersion: v1
kind: Pod
metadata: { name: run-1, namespace: nexus-exec-test }
spec:
  serviceAccountName: nexus-exec-run-1
  terminationGracePeriodSeconds: 0
  volumes: [{ name: repo, emptyDir: {} }]
  containers:
    - name: workspace
      image: alpine:3.20
      command: [sleep, "3600"]
      workingDir: /work
      volumeMounts: [{ name: repo, mountPath: /work }]
      env:
        - { name: NEXUS_POD_NAME, valueFrom: { fieldRef: { fieldPath: metadata.name } } }
        - { name: NEXUS_POD_NAMESPACE, valueFrom: { fieldRef: { fieldPath: metadata.namespace } } }
    - name: tool-py
      image: python:3.13-alpine
      command: [sleep, "3600"]
      volumeMounts: [{ name: repo, mountPath: /work }]
      env: [{ name: ONLY_IN_TOOL_PY, value: secret-of-the-service }]
    - name: tool-busy
      image: busybox:1.36
      command: [sleep, "3600"]
      volumeMounts: [{ name: repo, mountPath: /work }]
---
apiVersion: v1
kind: Pod
metadata: { name: run-2, namespace: nexus-exec-test }
spec:
  terminationGracePeriodSeconds: 0
  containers: [{ name: tool, image: busybox:1.36, command: [sleep, "3600"] }]
EOF
kc -n "$NS" wait --for=condition=Ready pod/run-1 pod/run-2 --timeout=300s
kc -n "$NS" cp -c workspace "$work/nexus-exec" run-1:/work/nexus-exec
kc -n "$NS" exec run-1 -c workspace -- chmod +x /work/nexus-exec
sleep 3 # laisse la politique d'admission se compiler

ws() { kc -n "$NS" exec run-1 -c workspace -- "$@"; }

echo "== scénario"
out=$(ws /work/nexus-exec tool-py -- python3 -c 'print(1+1)' 2>&1) || true
check "sortie du programme d'un autre conteneur" "2" "$out"

out=$(ws sh -c '/work/nexus-exec tool-py -- python3 -c "import sys; sys.exit(42)"; echo $?' 2>&1)
check "code de sortie du programme" "42" "$(echo "$out" | tail -1)"

out=$(ws sh -c 'echo hello | /work/nexus-exec tool-busy -- cat' 2>&1) || true
check "entrée standard" "hello" "$out"

ws mkdir -p /work/sub
out=$(ws sh -c 'cd /work/sub && /work/nexus-exec tool-busy -- pwd' 2>&1) || true
check "dossier courant du client" "/work/sub" "$out"

out=$(ws sh -c '/work/nexus-exec tool-py -- python3 -c "import os; print(os.environ.get(\"ONLY_IN_TOOL_PY\"))"' 2>&1) || true
check "environnement du conteneur d'outillage (le workspace ne le voit pas)" "secret-of-the-service" "$out"
check "le workspace n'a pas cette variable" "" "$(ws sh -c 'echo $ONLY_IN_TOOL_PY')"

out=$(ws sh -c '/work/nexus-exec tool-py -- id; echo code=$?' 2>&1)
contains "programme non déclaré refusé" "is not declared" "$out"
contains "refus : code 70" "code=70" "$out"

out=$(ws sh -c '/work/nexus-exec tool-busy -- python3 --version; echo code=$?' 2>&1)
contains "programme déclaré pour un autre conteneur refusé" "is not declared" "$out"

out=$(kc -n "$NS" exec run-2 --as="system:serviceaccount:$NS:nexus-exec-run-1" -c tool -- true 2>&1) || true
contains "autre pod refusé (politique d'admission)" "its own pod" "$out"

out=$(kc -n "$NS" exec run-1 -c tool-py --as="system:serviceaccount:$NS:nexus-exec-run-1" -- id 2>&1) || true
contains "exec direct hors de la forme attendue refusé" "is not declared" "$out"

# Sans RBAC (MicroK8s l'active par un module), seule la politique d'admission limite le compte.
if [ "$(kc auth can-i get secrets -n kube-system --as="system:serviceaccount:$NS:nexus-exec-run-1")" = yes ]; then
  echo "SKIP droits RBAC du compte : l'autorisation du cluster accorde tout (module rbac absent)"
else
  out=$(kc -n "$NS" get pods --as="system:serviceaccount:$NS:nexus-exec-run-1" 2>&1) || true
  contains "RBAC : lister les pods refusé" "forbidden" "$out"
fi

echo "== durée de 20 appels"
start=$(date +%s%N)
ws sh -c 'for i in $(seq 20); do /work/nexus-exec tool-busy -- true || exit 1; done'
end=$(date +%s%N)
echo "moyenne : $(((end - start) / 20000000)) ms par appel (démarrage de l'exec du workspace compris)"

if [ "$failures" -gt 0 ]; then echo "$failures vérification(s) en échec"; exit 1; fi
echo "tout est passé"
