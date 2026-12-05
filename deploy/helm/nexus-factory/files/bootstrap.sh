#!/usr/bin/env bash
# Bootstraps Forgejo after an install or upgrade of the chart. It creates what needs a running Forgejo and never recreates
# what exists: the admin account, the bootstrap API token, the dashboard read token, the repository. It can run again.
# Variables: NS_SYSTEM, NS_FORGE, FORGE_USER, FORGE_REPO, RUNNER_NAME (empty: no runner).
set -euo pipefail

K=kubectl
forge() { $K -n "$NS_FORGE" exec deploy/forgejo -- "$@"; }
# The token goes on standard input, not on the exec command line, which the API audit log records with the request URI.
forge_api_with() { printf 'Authorization: token %s\n' "$1" | $K -n "$NS_FORGE" exec -i deploy/forgejo -- curl -s -m 30 -H @- "${@:2}"; }
forge_api() { forge_api_with "$api_token" "$@"; }
secret_value() { $K -n "$1" get secret "$2" -o "jsonpath={.data.$3}" 2>/dev/null | base64 -d 2>/dev/null || true; }
fail() { echo "$1" >&2; exit 1; }

# token_valid <token> [URL]: succeeds when the token answers 200, returns 1 when it is empty or answers 401 (mint a new
# one), fails the Job otherwise. A read:repository token gets 403 from /user even when valid, so the default URL is
# repos/search.
token_valid() {
  [ -n "$1" ] || return 1
  local code
  code=$(forge_api_with "$1" -o /dev/null -w '%{http_code}' "${2:-http://localhost:3000/api/v1/repos/search?limit=1}") || code=000
  case "$code" in
    200) return 0 ;;
    401) return 1 ;;
    # 000: no answer within the 30 seconds of curl, or a failed exec.
    *) fail "Forgejo answered ${code} to the token check" ;;
  esac
}

echo "== waiting for Forgejo"
$K -n "$NS_FORGE" rollout status deploy/forgejo --timeout=600s

echo "== admin account $FORGE_USER"
pass=$(secret_value "$NS_FORGE" forgejo-admin password)
[ -n "$pass" ] || fail "The Secret forgejo-admin has no password: set its key password and run the upgrade again."
# When the account already exists, its password is reset: the Secret stays the reference.
forge su-exec 1000 forgejo admin user create --admin --username "$FORGE_USER" --password "$pass" \
  --email "$FORGE_USER@users.noreply.local" --must-change-password=false >/dev/null 2>&1 \
  || forge su-exec 1000 forgejo admin user change-password --username "$FORGE_USER" --password "$pass" --must-change-password=false >/dev/null

echo "== bootstrap API token"
api_token=$(secret_value "$NS_FORGE" forgejo-bootstrap token)
# The Job mints only when the stored token is empty or answers 401, and never deletes a token. Creating the repository
# (POST /user/repos) sits in the route group /user, so the token needs write:user next to write:repository.
if ! token_valid "$api_token"; then
  api_token=$(forge su-exec 1000 forgejo admin user generate-access-token --username "$FORGE_USER" \
    --token-name "nexus-bootstrap-$(date -u +%Y%m%d%H%M%S)" --scopes write:repository,write:user --raw | tr -d '[:space:]')
  [ -n "$api_token" ] || fail "Forgejo returned no bootstrap token: check the logs of the Forgejo pod."
  $K -n "$NS_FORGE" patch secret forgejo-bootstrap --type merge -p "{\"stringData\":{\"token\":\"$api_token\"}}"
fi

if [ -n "${RUNNER_NAME:-}" ]; then
  echo "== Forgejo Actions runner $RUNNER_NAME"
  runner_secret=$(secret_value "$NS_FORGE" forgejo-runner secret)
  [ ${#runner_secret} = 40 ] || fail "The Secret forgejo-runner has no key secret of 40 characters."
  # Idempotent: the same secret updates the existing runner. The UUID printed must match the one the chart wrote in the
  # runner configuration (hex of the first 16 characters).
  uuid=$(forge su-exec 1000 forgejo forgejo-cli actions register --name "$RUNNER_NAME" --secret "$runner_secret" | tr -d '\r')
  expected=$(printf %s "${runner_secret:0:16}" | od -An -tx1 | tr -d ' \n')
  expected="${expected:0:8}-${expected:8:4}-${expected:12:4}-${expected:16:4}-${expected:20:12}"
  [ "$uuid" = "$expected" ] || fail "forgejo-cli returned the UUID $uuid, the runner configuration holds $expected."
fi

echo "== dashboard read token"
# The dashboard reads the repositories (/repos/search, files, pull requests, commit statuses: read:repository), their
# milestones (read:issue) and the organisations (/orgs: read:organization). It calls neither /user nor /admin.
# The annotation of forgejo-forge records the scopes of the stored token: a token minted with other scopes, or before the
# annotation existed, is replaced like a token that answers 401. The previous token is not deleted, as for the others.
dashboard_scopes=read:repository,read:issue,read:organization
token=$(secret_value "$NS_SYSTEM" forgejo-forge FORGEJO_TOKEN)
stored_scopes=$($K -n "$NS_SYSTEM" get secret forgejo-forge -o 'jsonpath={.metadata.annotations.nexus\.dashboard/token-scopes}')
if [ "$stored_scopes" != "$dashboard_scopes" ] || ! token_valid "$token"; then
  token=$(forge su-exec 1000 forgejo admin user generate-access-token --username "$FORGE_USER" \
    --token-name "nexus-dashboard-$(date -u +%Y%m%d%H%M%S)" --scopes "$dashboard_scopes" --raw | tr -d '[:space:]')
  [ -n "$token" ] || fail "Forgejo returned no dashboard token: check the logs of the Forgejo pod."
  # The clone header first: forgejo-forge and its annotation, written last, mark the new token as in place. A Job that
  # stops between the two patches mints again on its next attempt.
  $K -n "$NS_SYSTEM" patch secret nexus-dashboard-clone --type merge -p "{\"stringData\":{\"header\":\"Authorization: token $token\"}}"
  $K -n "$NS_SYSTEM" patch secret forgejo-forge --type merge \
    -p "{\"metadata\":{\"annotations\":{\"nexus.dashboard/token-scopes\":\"$dashboard_scopes\"}},\"stringData\":{\"FORGEJO_TOKEN\":\"$token\"}}"
  restart=true
fi

echo "== operator admin token for Forgejo"
# The operator prepares the projects with it: service accounts (write:admin), collaborators of the repositories
# (write:repository), reading the accounts (read:user). Minted like the other tokens, without the password.
token=$(secret_value "$NS_SYSTEM" nexus-operator-forge token)
if ! token_valid "$token" 'http://localhost:3000/api/v1/admin/users?limit=1'; then
  token=$(forge su-exec 1000 forgejo admin user generate-access-token --username "$FORGE_USER" \
    --token-name "nexus-operator-$(date -u +%Y%m%d%H%M%S)" --scopes write:admin,write:repository,read:user --raw | tr -d '[:space:]')
  [ -n "$token" ] || fail "Forgejo returned no operator token: check the logs of the Forgejo pod."
  $K -n "$NS_SYSTEM" patch secret nexus-operator-forge --type merge -p "{\"stringData\":{\"token\":\"$token\"}}"
  # The operator reads the token at its start.
  $K -n "$NS_SYSTEM" rollout restart deploy/nexus-operator
fi

echo "== repository $FORGE_USER/$FORGE_REPO"
status=$(forge_api -o /dev/null -w '%{http_code}' "http://localhost:3000/api/v1/repos/$FORGE_USER/$FORGE_REPO")
case $status in
  200) ;;
  404)
    forge_api -f -X POST http://localhost:3000/api/v1/user/repos -H 'Content-Type: application/json' \
      -d "{\"name\":\"$FORGE_REPO\",\"private\":true,\"default_branch\":\"main\"}" >/dev/null \
      || fail "Forgejo did not create the repository $FORGE_USER/$FORGE_REPO."
    ;;
  *) fail "Forgejo answered $status to the read of the repository $FORGE_USER/$FORGE_REPO." ;;
esac

# The dashboard reads its token at start: a new token needs a restart of its pod.
if [ "${restart:-false}" = true ]; then
  $K -n "$NS_SYSTEM" rollout restart deploy/nexus-dashboard
fi
echo "== done"
