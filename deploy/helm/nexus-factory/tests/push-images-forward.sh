#!/usr/bin/env bash
# Checks of the port-forward of push-images.sh, without a cluster, a registry or Docker.
#
#   deploy/helm/nexus-factory/tests/push-images-forward.sh
#
# Run it from susan/, the root of the product. Stubs of nexusctl, nexusadm and docker go first in PATH. The nexusctl stub runs
# a fake registry as its child, as nexusctl runs kubectl: the script must stop it on exit. It checks that:
#   - a run leaves no process on the port of the forward;
#   - a forward that drops during a push is restarted, and the push goes through on the next attempt;
#   - a port that answers before the forward stops the script before it requests an access;
#   - a tag the registry already holds stops the script before any push: a node that cached the image under that tag
#     would keep running the old one.
# It uses port 5099 unless NEXUS_PUSH_PORT says otherwise, and stops at the first failed assertion, which it names.
set -euo pipefail

SCRIPT=deploy/helm/nexus-factory/push-images.sh
export NEXUS_PUSH_PORT=${NEXUS_PUSH_PORT:-5099}

fail() { echo "FAILED: $1" >&2; exit 1; }
[ -x "$SCRIPT" ] || fail "$SCRIPT not found: run this script from susan/, the root of the product"

stubs=$(mktemp -d)
held=
trap 'rm -rf "$stubs"; [ -z "$held" ] || kill "$held" 2>/dev/null || true' EXIT

cat >"$stubs/registry.py" <<'EOF'
import http.server, json, pathlib, sys
# The tags are those the docker stub pushed, one per line of the file in argv[2].
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        tags = pathlib.Path(sys.argv[2]).read_text().split() if pathlib.Path(sys.argv[2]).exists() else []
        body = json.dumps({"tags": tags}).encode() if self.path.endswith('/tags/list') else b'{}'
        self.send_response(200); self.end_headers(); self.wfile.write(body)
    def log_message(self, *a): pass
http.server.HTTPServer(('127.0.0.1', int(sys.argv[1])), H).serve_forever()
EOF
# The registry is a child, not an exec, and a command follows it: killing the stub's parent alone leaves it running.
printf '#!/usr/bin/env bash\npython3 %q "$NEXUS_PUSH_PORT" %q\ntrue\n' "$stubs/registry.py" "$stubs/tags" >"$stubs/nexusctl"
printf '#!/bin/sh\necho "$*" >>%q\n' "$stubs/nexusadm.log" >"$stubs/nexusadm"
# With the file drop present, the first push stops the fake registry, as a dropped forward does, and fails.
cat >"$stubs/docker" <<STUB
#!/usr/bin/env bash
if [ "\$1" = push ] && [ -e "$stubs/drop" ]; then
  rm -f "$stubs/drop"
  pkill -f "registry[.]py \$NEXUS_PUSH_PORT"
  echo "dial tcp 127.0.0.1:\$NEXUS_PUSH_PORT: connect: connection refused" >&2
  exit 1
fi
if [ "\$1" = push ]; then
  echo "\$3" >>"$stubs/pushes"
  echo "\${3##*:}" >>"$stubs/tags"
fi
STUB
chmod +x "$stubs/nexusctl" "$stubs/nexusadm" "$stubs/docker"

answers() { [ "$(curl -s -o /dev/null -w '%{http_code}' "http://localhost:$NEXUS_PUSH_PORT/v2/" || true)" != 000 ]; }
run() { rm -f "$stubs/tags" "$stubs/pushes"; PATH="$stubs:$PATH" ALLOW_DIRTY=1 TAG=9.9.9 "$SCRIPT" >"$stubs/out" 2>&1; }

answers && fail "port $NEXUS_PUSH_PORT answers before the checks: free it or set NEXUS_PUSH_PORT"

run || { cat "$stubs/out" >&2; fail "push-images.sh failed against the stubs"; }
sleep 1
answers && fail "port $NEXUS_PUSH_PORT still answers after push-images.sh: the port-forward outlived the script"
echo "ok: the port-forward stops with the script"

touch "$stubs/drop"
run || { cat "$stubs/out" >&2; fail "push-images.sh failed after a dropped port-forward instead of restarting it"; }
grep -q "essai 2 sur 3" "$stubs/out" || { cat "$stubs/out" >&2; fail "push-images.sh did not report the restart of the port-forward"; }
[ "$(grep -c ':9[.]9[.]9$' "$stubs/out")" = 5 ] || { cat "$stubs/out" >&2; fail "push-images.sh did not report the 5 images after the restart"; }
sleep 1
answers && fail "port $NEXUS_PUSH_PORT still answers after push-images.sh: the restarted port-forward outlived the script"
echo "ok: a dropped port-forward restarts, and the push goes through"

rm -f "$stubs/nexusadm.log"
python3 "$stubs/registry.py" "$NEXUS_PUSH_PORT" "$stubs/tags" & held=$!
for _ in $(seq 20); do answers && break; sleep 0.2; done
run && fail "push-images.sh pushed through a port that answered before its own port-forward"
[ ! -e "$stubs/nexusadm.log" ] || fail "push-images.sh requested an access before refusing the busy port"
echo "ok: a busy port stops the script before any access"
kill "$held"; held=
for _ in $(seq 20); do answers || break; sleep 0.2; done

# The registry already holds 9.9.9: the script runs without run(), which would clear the tags.
rm -f "$stubs/pushes"; echo 9.9.9 >"$stubs/tags"
PATH="$stubs:$PATH" ALLOW_DIRTY=1 TAG=9.9.9 "$SCRIPT" >"$stubs/out" 2>&1 && { cat "$stubs/out" >&2; fail "push-images.sh pushed under a tag the registry already holds"; }
[ ! -e "$stubs/pushes" ] || { cat "$stubs/out" >&2; fail "push-images.sh pushed an image before refusing the tag"; }
grep -q "9.9.9 est déjà dans le registre" "$stubs/out" || { cat "$stubs/out" >&2; fail "the refusal does not name the tag already held"; }
sleep 1
answers && fail "port $NEXUS_PUSH_PORT still answers after the refusal: the port-forward outlived the script"
echo "ok: a tag already held stops the script before any push"
