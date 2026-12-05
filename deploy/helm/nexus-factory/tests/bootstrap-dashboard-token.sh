#!/usr/bin/env bash
# Checks of the dashboard read token in files/bootstrap.sh, without a cluster or a Forgejo.
#
#   deploy/helm/nexus-factory/tests/bootstrap-dashboard-token.sh
#
# Run it from susan/, the root of the product. A stub of kubectl goes first in PATH: it keeps the Secrets as files, answers the
# token checks of Forgejo with the code a scenario sets per token, and logs the tokens it mints and the objects it patches
# or restarts. It checks that the Job mints a new dashboard token:
#   - when forgejo-forge has no annotation nexus.dashboard/token-scopes (a token minted before the annotation);
#   - when the annotation lists other scopes than the ones the dashboard needs;
#   - when the stored token answers 401;
# and keeps the stored token when the annotation matches and the token answers 200. A new token goes to
# nexus-dashboard-clone before forgejo-forge, whose annotation is written last, and never to the output of the Job.
# It stops at the first failed assertion, which it names.
set -euo pipefail

SCRIPT=deploy/helm/nexus-factory/files/bootstrap.sh
SCOPES=read:repository,read:issue,read:organization

fail() { echo "FAILED: $1" >&2; exit 1; }
[ -f "$SCRIPT" ] || fail "$SCRIPT not found: run this script from susan/, the root of the product"

stubs=$(mktemp -d)
trap 'rm -rf "$stubs"' EXIT

# State: $stubs/state/<secret>.<key> holds a value of the data of a Secret, <secret>.annotation the annotation of the
# scopes, $stubs/codes/<token> the HTTP code Forgejo answers to that token (200 by default).
cat >"$stubs/kubectl" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
dir=$(dirname "$0")
log() { echo "$*" >>"$dir/calls.log"; }
[ "$1" = -n ] && shift 2
case "$1 $2" in
  "rollout status") exit 0 ;;
  "rollout restart") log "restart ${3#deploy/}"; exit 0 ;;
  "get secret")
    name=$3; path=${5#jsonpath=}
    case "$path" in
      *annotations*) cat "$dir/state/$name.annotation" 2>/dev/null || true ;;
      *.data.*) key=${path#*.data.}; key=${key%\}}
        [ -e "$dir/state/$name.$key" ] && base64 -w0 <"$dir/state/$name.$key" ;;
    esac
    exit 0 ;;
  "patch secret")
    name=$3; log "patch $name"
    python3 -I - "$dir/state" "$name" "$7" <<'PY'
import json, os, sys
state, name, patch = sys.argv[1], sys.argv[2], json.loads(sys.argv[3])
for k, v in patch.get("stringData", {}).items():
    open(os.path.join(state, f"{name}.{k}"), "w").write(v)
ann = patch.get("metadata", {}).get("annotations", {})
if "nexus.dashboard/token-scopes" in ann:
    open(os.path.join(state, f"{name}.annotation"), "w").write(ann["nexus.dashboard/token-scopes"])
PY
    exit 0 ;;
esac
# exec [-i] deploy/forgejo -- <command>
shift; [ "$1" = -i ] && shift; shift 2
case " $* " in
  *" generate-access-token "*)
    while [ $# -gt 0 ]; do
      case "$1" in --token-name) name=${2%-*} ;; --scopes) scopes=$2 ;; esac
      shift
    done
    n=$(( $(cat "$dir/minted" 2>/dev/null || echo 0) + 1 )); echo "$n" >"$dir/minted"
    log "mint $name $scopes"
    printf 'minted-%s-%s\n' "$name" "$n" ;;
  *" curl "*)
    token=$(sed -n 's/^Authorization: token //p')
    case " $* " in *" -w "*) cat "$dir/codes/$token" 2>/dev/null || printf 200 ;; esac ;;
esac
exit 0
STUB
chmod +x "$stubs/kubectl"

# setup <annotation or -> <code of the stored dashboard token>
setup() {
  rm -rf "$stubs/state" "$stubs/codes" "$stubs/calls.log" "$stubs/minted"
  mkdir -p "$stubs/state" "$stubs/codes"
  printf pass >"$stubs/state/forgejo-admin.password"
  printf boot >"$stubs/state/forgejo-bootstrap.token"
  printf op >"$stubs/state/nexus-operator-forge.token"
  printf dash >"$stubs/state/forgejo-forge.FORGEJO_TOKEN"
  printf 'Authorization: token dash' >"$stubs/state/nexus-dashboard-clone.header"
  [ "$1" = - ] || printf %s "$1" >"$stubs/state/forgejo-forge.annotation"
  printf %s "$2" >"$stubs/codes/dash"
}
run() {
  PATH="$stubs:$PATH" NS_SYSTEM=nexus-system NS_FORGE=nexus-forge FORGE_USER=gplanchat FORGE_REPO=nexus-dashboard \
    RUNNER_NAME= bash "$SCRIPT" >"$stubs/out" 2>&1 || { cat "$stubs/out" >&2; fail "bootstrap.sh failed against the stubs ($1)"; }
}
calls() { cat "$stubs/calls.log" 2>/dev/null || true; }

# expect_reissue <scenario>: one dashboard token minted with $SCOPES, written to both Secrets, clone first, annotation set,
# dashboard restarted, token absent from the output.
expect_reissue() {
  calls | grep -qx "mint nexus-dashboard $SCOPES" || { calls >&2; fail "$1: no dashboard token minted with $SCOPES"; }
  [ "$(calls | grep -c '^mint nexus-dashboard')" = 1 ] || { calls >&2; fail "$1: more than one dashboard token minted"; }
  token=$(cat "$stubs/state/forgejo-forge.FORGEJO_TOKEN")
  case "$token" in minted-nexus-dashboard-*) ;; *) fail "$1: forgejo-forge does not hold the new token" ;; esac
  [ "$(cat "$stubs/state/nexus-dashboard-clone.header")" = "Authorization: token $token" ] \
    || fail "$1: nexus-dashboard-clone does not hold the new token"
  [ "$(cat "$stubs/state/forgejo-forge.annotation")" = "$SCOPES" ] \
    || fail "$1: forgejo-forge has no annotation nexus.dashboard/token-scopes=$SCOPES"
  [ "$(calls | grep -E '^patch (forgejo-forge|nexus-dashboard-clone)$' | tr '\n' ' ')" = "patch nexus-dashboard-clone patch forgejo-forge " ] \
    || { calls >&2; fail "$1: nexus-dashboard-clone must be patched before forgejo-forge, once each"; }
  calls | grep -qx 'restart nexus-dashboard' || fail "$1: the dashboard is not restarted after a new token"
  ! grep -q minted- "$stubs/out" || fail "$1: the new token appears in the output of the Job"
}

setup - 200; run "no annotation"
expect_reissue "no annotation"
echo "ok: a token without the annotation of its scopes is reissued"

setup read:repository 200; run "older scopes"
expect_reissue "older scopes"
echo "ok: a token with older scopes is reissued"

setup "$SCOPES" 401; run "401"
expect_reissue "401"
echo "ok: a token that answers 401 is reissued"

setup "$SCOPES" 200; run "same scopes"
! calls | grep -q '^mint nexus-dashboard' || { calls >&2; fail "same scopes: a dashboard token was minted"; }
! calls | grep -Eq '^patch (forgejo-forge|nexus-dashboard-clone)$' || { calls >&2; fail "same scopes: a dashboard Secret was patched"; }
! calls | grep -qx 'restart nexus-dashboard' || fail "same scopes: the dashboard was restarted"
[ "$(cat "$stubs/state/forgejo-forge.FORGEJO_TOKEN")" = dash ] || fail "same scopes: the stored token changed"
echo "ok: a valid token with the same scopes is kept"
