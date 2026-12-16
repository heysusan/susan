#!/usr/bin/env bash
# Render checks of the single sign-on of the nexus-factory chart (change forgejo-sso).
#
#   deploy/helm/nexus-factory/tests/sso-render.sh [disabled|oauth2-proxy|forgejo|bootstrap]
#
# Run it from susan/, the root of the product. With no argument it runs every section. It renders the chart with
# `nexushelm template`, without a cluster, and stops at the first failed assertion, which it names.
# The first run downloads the subcharts of Chart.yaml into charts/: Helm needs every dependency there, even one whose
# condition is false, so that run needs access to prometheus-community.github.io and grafana.github.io.
set -euo pipefail

CHART=deploy/helm/nexus-factory
SECTIONS=(disabled oauth2-proxy forgejo bootstrap)

fail() { echo "FAILED: $1" >&2; exit 1; }
usage() { echo "Usage: $0 [${SECTIONS[*]}]" >&2; exit 2; }

[ -f "$CHART/Chart.yaml" ] || fail "$CHART/Chart.yaml not found: run this script from susan/, the root of the product"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# render <name> [helm options...]: renders the chart into $tmp/<name>.yaml, its error output into $tmp/<name>.err,
# and fails when nexushelm exits non-zero.
render() {
  local name=$1
  shift
  nexushelm template nexus "$CHART" -n nexus-system --set requirements.check=false "$@" \
    >"$tmp/$name.yaml" 2>"$tmp/$name.err" \
    || fail "nexushelm template $* exited non-zero: $(cat "$tmp/$name.err")"
}

# check <assertion> <render name> <python expression>: evaluates the expression on the parsed manifests of the render.
# The expression sees `docs` (every manifest), `find(kind, name)` (the manifests of that kind and name) and
# `args(deployment)` and `env(deployment, var)` (container args and env values of a Deployment), and `in_forge(manifests)`
# and `in_system(manifests)` (those of them in the namespace nexus-forge, nexus-system).
check() {
  local what=$1 name=$2 expr=$3
  python3 -I -c '
import sys, yaml
docs = [d for d in yaml.safe_load_all(open(sys.argv[1])) if d]
def find(kind, name):
    return [d for d in docs if d.get("kind") == kind and d.get("metadata", {}).get("name") == name]
def env(deployment, var):
    return [e.get("value") for d in find("Deployment", deployment)
            for c in d["spec"]["template"]["spec"]["containers"] for e in c.get("env") or [] if e["name"] == var]
def args(deployment):
    return [a for d in find("Deployment", deployment) for c in d["spec"]["template"]["spec"]["containers"] for a in c.get("args") or []]
def in_forge(objs):
    return [d for d in objs if d["metadata"].get("namespace") == "nexus-forge"]
def in_system(objs):
    return [d for d in objs if d["metadata"].get("namespace") == "nexus-system"]
sys.exit(0 if eval(sys.argv[2]) else 1)
' "$tmp/$name.yaml" "$expr" || fail "$what ($name render)"
  echo "ok: $what ($name render)"
}

renders_done=
# renders: the two renders every section starts from, done once.
renders() {
  [ -n "$renders_done" ] && return
  if ! compgen -G "$CHART/charts/*.tgz" >/dev/null; then
    nexushelm dependency build "$CHART" || fail "nexushelm dependency build $CHART exited non-zero"
  fi
  render default
  render nexus -f ../nexus/deploy/values-nexus.yaml
  renders_done=1
}

section_disabled() {
  renders
  check "no oauth2-proxy Deployment, Service or Ingress" default \
    'not any(find(k, "oauth2-proxy") for k in ("Deployment", "Service", "Ingress"))'
  check "no Middleware" default 'not any(d.get("kind") == "Middleware" for d in docs)'
  check "dashboard Ingress has no router.middlewares annotation" default \
    'find("Ingress", "nexus-dashboard") and not any("traefik.ingress.kubernetes.io/router.middlewares" in (d["metadata"].get("annotations") or {}) for d in find("Ingress", "nexus-dashboard"))'
  render nexus-no-sso -f ../nexus/deploy/values-nexus.yaml --set sso.enabled=false
  local r
  for r in default nexus-no-sso; do
    check "dashboard does not set NEXUS_DASHBOARD_SSO" "$r" \
      'find("Deployment", "nexus-dashboard") and env("nexus-dashboard", "NEXUS_DASHBOARD_SSO") == []'
  done
  for r in default nexus; do
    check "no Secret oauth2-proxy" "$r" 'not find("Secret", "oauth2-proxy")'
    check "operator NEXUS_OPERATOR_DASHBOARD_URL is the dashboard Service" "$r" \
      'env("nexus-operator", "NEXUS_OPERATOR_DASHBOARD_URL") == ["http://nexus-dashboard.nexus-system.svc:8090"]'
    check "dashboard NEXUS_DASHBOARD_FORGE_PUBLIC_URL is the ROOT_URL of Forgejo" "$r" \
      'env("nexus-dashboard", "NEXUS_DASHBOARD_FORGE_PUBLIC_URL") == [u.rstrip("/") for u in env("forgejo", "FORGEJO__server__ROOT_URL")] != []'
  done
}

section_oauth2_proxy() {
  renders
  local forgejo=http://forgejo.nexus-forge.svc:3000
  check "oauth2-proxy args reach Forgejo by its public issuer and its in-cluster Service" nexus \
    'all(a in args("oauth2-proxy") for a in [
       "--oidc-issuer-url=https://forgejo.nexus.kube.home", "--skip-oidc-discovery=true",
       "--login-url=https://forgejo.nexus.kube.home/login/oauth/authorize",
       "--redeem-url='"$forgejo"'/login/oauth/access_token", "--oidc-jwks-url='"$forgejo"'/login/oauth/keys",
       "--profile-url='"$forgejo"'/login/oauth/userinfo", "--cookie-refresh=1h"])'
  check "oauth2-proxy args skip neither TLS nor JWT checks and pass no Forgejo token" nexus \
    'args("oauth2-proxy") and not any(a.split("=")[0] in ("--skip-jwt-bearer-tokens", "--ssl-insecure-skip-verify", "--pass-access-token", "--pass-authorization-header") for a in args("oauth2-proxy"))'
  check "oauth2-proxy reads its client ID, client secret and cookie secret from the Secret oauth2-proxy" nexus \
    'all(any(e["name"] == v and e.get("valueFrom", {}).get("secretKeyRef", {}).get("name") == "oauth2-proxy"
             for d in find("Deployment", "oauth2-proxy") for c in d["spec"]["template"]["spec"]["containers"] for e in c.get("env") or [])
         for v in ("OAUTH2_PROXY_CLIENT_ID", "OAUTH2_PROXY_CLIENT_SECRET", "OAUTH2_PROXY_COOKIE_SECRET"))'
  check "Middleware dashboard-auth returns the four session cookies" nexus \
    'find("Middleware", "dashboard-auth") and all(d["spec"]["forwardAuth"].get("addAuthCookiesToResponse") == ["_oauth2_proxy", "_oauth2_proxy_0", "_oauth2_proxy_1", "_oauth2_proxy_2"] for d in find("Middleware", "dashboard-auth"))'
  check "oauth2-proxy sets X-Auth-Request-User and -Email, which the Middleware copies over the request" nexus \
    '"--set-xauthrequest=true" in args("oauth2-proxy") and all(d["spec"]["forwardAuth"].get("authResponseHeaders") == ["X-Auth-Request-User", "X-Auth-Request-Email"] for d in find("Middleware", "dashboard-auth"))'
  check "dashboard and operator get the same runner-flow image of the release" nexus \
    'env("nexus-dashboard", "NEXUS_DASHBOARD_RUNNER_IMAGE") == env("nexus-operator", "NEXUS_OPERATOR_RUNNER_IMAGE") and env("nexus-operator", "NEXUS_OPERATOR_RUNNER_IMAGE")[0].startswith("localhost:32000/nexus/nexus-runner-flow:")'
  check "oauth2-proxy skips the sign-in for the client token routes only" nexus \
    '[a for a in args("oauth2-proxy") if a.startswith("--skip-auth-route")] == ["--skip-auth-route=POST=^/api/runs$", "--skip-auth-route=^/api/operator/v1/[A-Za-z0-9/_-]+$"]'
  check "Middleware dashboard-auth forwards the method of the request" nexus \
    'find("Middleware", "dashboard-auth") and all(d["spec"]["forwardAuth"].get("preserveRequestMethod") is True for d in find("Middleware", "dashboard-auth"))'
  check "dashboard sets NEXUS_DASHBOARD_SSO to true" nexus 'env("nexus-dashboard", "NEXUS_DASHBOARD_SSO") == ["true"]'
  check "dashboard Ingress carries the dashboard-auth Middleware" nexus \
    'find("Ingress", "nexus-dashboard") and all((d["metadata"].get("annotations") or {}).get("traefik.ingress.kubernetes.io/router.middlewares") == "nexus-system-dashboard-auth@kubernetescrd" for d in find("Ingress", "nexus-dashboard"))'
  check "Ingress oauth2-proxy routes /oauth2/ of the dashboard host to oauth2-proxy, without annotation" nexus \
    'find("Ingress", "oauth2-proxy") and all("annotations" not in d["metadata"] and any(r.get("host") == "dashboard.nexus.kube.home" and any(p["path"] == "/oauth2/" and p["backend"]["service"]["name"] == "oauth2-proxy" for p in r["http"]["paths"]) for r in d["spec"]["rules"]) for d in find("Ingress", "oauth2-proxy"))'
  local what="render fails under a non-Traefik ingress class"
  if nexushelm template nexus "$CHART" -n nexus-system --set requirements.check=false -f ../nexus/deploy/values-nexus.yaml \
    --set ingress.className=nginx >/dev/null 2>"$tmp/nginx.err"; then
    fail "$what (nginx render exited zero)"
  fi
  grep -qF 'sso.enabled needs a Traefik ingress class: set ingress.className to public or traefik' "$tmp/nginx.err" \
    || fail "$what (nginx render error output lacks the message)"
  echo "ok: $what (nginx render)"
}

section_forgejo() {
  renders
  render nexus-no-sso -f ../nexus/deploy/values-nexus.yaml --set sso.enabled=false
  local var=FORGEJO__security__GLOBAL_TWO_FACTOR_REQUIREMENT
  check "Forgejo requires no second factor" default 'env("forgejo", "'"$var"'") == ["none"]'
  local r
  for r in nexus nexus-no-sso; do
    check "Forgejo requires a second factor on every administrator account" "$r" 'env("forgejo", "'"$var"'") == ["admin"]'
  done
  for r in default nexus; do
    check "Forgejo sets no FORGEJO__service__ variable other than DISABLE_REGISTRATION" "$r" \
      'find("Deployment", "forgejo") and not any(e["name"].startswith("FORGEJO__service__") and e["name"] != "FORGEJO__service__DISABLE_REGISTRATION"
             for d in find("Deployment", "forgejo") for c in d["spec"]["template"]["spec"]["containers"] for e in c.get("env") or [])'
    check "Forgejo access and ID tokens live 2 hours" "$r" 'env("forgejo", "FORGEJO__oauth2__ACCESS_TOKEN_EXPIRATION_TIME") == ["7200"]'
    check "Forgejo keeps refresh tokens valid after their use" "$r" 'env("forgejo", "FORGEJO__oauth2__INVALIDATE_REFRESH_TOKENS") == ["false"]'
  done
}

section_bootstrap() {
  renders
  check "Secret forgejo-admin of nexus-forge rendered" default 'in_forge(find("Secret", "forgejo-admin"))'
  check "Secret forgejo-admin of nexus-forge not rendered" nexus 'not in_forge(find("Secret", "forgejo-admin"))'
  local r
  for r in default nexus; do
    check "Secret forgejo-bootstrap of nexus-forge rendered" "$r" 'in_forge(find("Secret", "forgejo-bootstrap"))'
    check "Role nexus-bootstrap of nexus-forge reads forgejo-admin and forgejo-runner" "$r" \
      'any(r.get("resourceNames") == ["forgejo-admin", "forgejo-runner"] and r.get("verbs") == ["get"] for d in in_forge(find("Role", "nexus-bootstrap")) for r in d["rules"])'
    check "Role nexus-bootstrap of nexus-forge reads and patches forgejo-bootstrap" "$r" \
      'any(r.get("resourceNames") == ["forgejo-bootstrap"] and sorted(r.get("verbs") or []) == ["get", "patch"] for d in in_forge(find("Role", "nexus-bootstrap")) for r in d["rules"])'
    check "Role nexus-bootstrap of nexus-system reads and patches the dashboard and operator Secrets" "$r" \
      'any(r.get("resources") == ["secrets"] and r.get("resourceNames") == ["forgejo-forge", "nexus-dashboard-clone", "nexus-operator-forge"] and sorted(r.get("verbs") or []) == ["get", "patch"] for d in in_system(find("Role", "nexus-bootstrap")) for r in d["rules"])'
    check "Role nexus-bootstrap of nexus-system reads and patches the dashboard and operator Deployments" "$r" \
      'any(r.get("apiGroups") == ["apps"] and r.get("resources") == ["deployments"] and r.get("resourceNames") == ["nexus-dashboard", "nexus-operator"] and sorted(r.get("verbs") or []) == ["get", "patch"] for d in in_system(find("Role", "nexus-bootstrap")) for r in d["rules"])'
  done
}

if [ $# -eq 0 ]; then
  set -- "${SECTIONS[@]}"
fi
for s in "$@"; do
  case " ${SECTIONS[*]} " in *" $s "*) ;; *) usage ;; esac
done
for s in "$@"; do
  "section_${s//-/_}"
done
echo "All checks passed: $*"
