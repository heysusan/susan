#!/usr/bin/env bash
# Render checks of the model credential of the cluster: the Secret nexus-model-credential and the Role that lets the
# operator read and replace it, and nothing else.
#
#   deploy/helm/nexus-factory/tests/model-credential-render.sh
#
# Run it from susan/, the root of the product. It renders the chart with `nexushelm template`, without a cluster, and stops at
# the first failed assertion, which it names. Without a cluster, `lookup` finds nothing: the Secret renders empty, as on a
# first install. The first run downloads the subcharts of Chart.yaml into charts/ (see sso-render.sh).
set -euo pipefail

CHART=deploy/helm/nexus-factory

fail() { echo "FAILED: $1" >&2; exit 1; }

[ -f "$CHART/Chart.yaml" ] || fail "$CHART/Chart.yaml not found: run this script from susan/, the root of the product"
[ $# -eq 0 ] || { echo "Usage: $0" >&2; exit 2; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# render <name> [helm options...]: renders the chart into $tmp/<name>.yaml, and fails when nexushelm exits non-zero.
render() {
  local name=$1
  shift
  nexushelm template nexus "$CHART" -n nexus-system --set requirements.check=false "$@" \
    >"$tmp/$name.yaml" 2>"$tmp/$name.err" \
    || fail "nexushelm template $* exited non-zero: $(cat "$tmp/$name.err")"
}

# check <assertion> <render name> <python expression>: evaluates the expression on the parsed manifests of the render.
# The expression sees `docs` (every manifest), `find(kind, name)` (the manifests of that kind and name) and `rules(role)`
# (the rules of the Roles of that name).
check() {
  local what=$1 name=$2 expr=$3
  python3 -I -c '
import sys, yaml
docs = [d for d in yaml.safe_load_all(open(sys.argv[1])) if d]
def find(kind, name):
    return [d for d in docs if d.get("kind") == kind and d.get("metadata", {}).get("name") == name]
def rules(role):
    return [r for d in find("Role", role) for r in d.get("rules") or []]
sys.exit(0 if eval(sys.argv[2]) else 1)
' "$tmp/$name.yaml" "$expr" || fail "$what ($name render)"
  echo "ok: $what ($name render)"
}

if ! compgen -G "$CHART/charts/*.tgz" >/dev/null; then
  nexushelm dependency build "$CHART" || fail "nexushelm dependency build $CHART exited non-zero"
fi
render default
render nexus -f ../nexus/deploy/values-nexus.yaml
render no-cluster-objects --set rbac.createClusterObjects=false

secret='find("Secret", "nexus-model-credential")'
for r in default nexus no-cluster-objects; do
  check "Secret nexus-model-credential in nexus-system" "$r" \
    "len($secret) == 1 and $secret[0][\"metadata\"].get(\"namespace\") == \"nexus-system\""
  check "Secret nexus-model-credential is kept by Helm on uninstall" "$r" \
    "$secret[0][\"metadata\"].get(\"annotations\", {}).get(\"helm.sh/resource-policy\") == \"keep\""
  # nexushelm prints every value of a Secret as its reference SECRET:<namespace>/<name>#<key>, an empty one too.
  check "Secret nexus-model-credential renders its three keys, with no value of its own" "$r" \
    "all(not d.get(\"data\") and sorted(d.get(\"stringData\") or {}) == [\"anthropic-api-key\", \"claude-code-oauth-token\", \"updated-at\"] and all(v in (\"\", \"SECRET:nexus-system/nexus-model-credential#\" + k) for k, v in d[\"stringData\"].items()) for d in $secret)"
  check "Role nexus-operator-model-credential gets and updates that Secret only" "$r" \
    'rules("nexus-operator-model-credential") == [{"apiGroups": [""], "resources": ["secrets"], "resourceNames": ["nexus-model-credential"], "verbs": ["get", "update"]}]'
  check "RoleBinding nexus-operator-model-credential binds that Role to the ServiceAccount nexus-operator" "$r" \
    'any(d["metadata"].get("namespace") == "nexus-system" and d["roleRef"] == {"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": "nexus-operator-model-credential"} and d["subjects"] == [{"kind": "ServiceAccount", "name": "nexus-operator", "namespace": "nexus-system"}] for d in find("RoleBinding", "nexus-operator-model-credential"))'
done
echo "All checks passed"
