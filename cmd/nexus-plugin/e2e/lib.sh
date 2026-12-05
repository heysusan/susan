# Commun aux essais : prépare le dossier de travail avec le plugin et le faux destinataire.
# NEXUS_E2E_BIN nomme un dossier qui contient déjà awf-plugin-nexus et receiver (l'image nexus-runner n'a pas Go) ; sans
# lui, les deux binaires sont construits avec le Go du poste, caches dans le dépôt (.go/), jamais dans le dossier personnel.
prepare() {
  [ -z "$(ls -A "$T")" ] || { echo "le dossier de travail doit être vide : $T" >&2; exit 2; }
  mkdir -p "$T/dist/awf-plugin-nexus" "$T/bin" "$T/proj/.awf/workflows" "$T/share" "$T/conf"
  if [ -n "${NEXUS_E2E_BIN:-}" ]; then
    cp "$NEXUS_E2E_BIN/awf-plugin-nexus" "$T/dist/awf-plugin-nexus/awf-plugin-nexus"
    cp "$NEXUS_E2E_BIN/receiver" "$T/bin/receiver"
  else
    export GOCACHE="${GOCACHE:-$HERE/../../.go/cache}" GOPATH="${GOPATH:-$HERE/../../.go/path}" GOMODCACHE="${GOMODCACHE:-$HERE/../../.go/mod}" GOFLAGS="${GOFLAGS:--modcacherw}"
    (cd "$HERE" && CGO_ENABLED=0 go build -o "$T/dist/awf-plugin-nexus/awf-plugin-nexus" . && CGO_ENABLED=0 go build -o "$T/bin/receiver" ./e2e/receiver)
  fi
  cp "$HERE/plugin.yaml" "$T/dist/awf-plugin-nexus/"
  # Les workflows de l'essai, pas ceux du pack que l'image nomme par AWF_WORKFLOWS_PATH.
  unset AWF_WORKFLOWS_PATH
  export XDG_DATA_HOME="$T/share" XDG_CONFIG_HOME="$T/conf" AWF_PLUGINS_PATH="$T/dist"
}

# Lance le faux destinataire sur une socket, comme nexus-collector dans un pod, et règle le plugin dessus.
recipient() {
  "$T/bin/receiver" "$T/collector.sock" "$T/received.txt" & RECEIVER=$!
  trap 'kill $RECEIVER 2>/dev/null || true' EXIT
  for _ in 1 2 3 4 5 6 7 8 9 10; do [ -S "$T/collector.sock" ] && break; sleep 0.2; done
  [ -S "$T/collector.sock" ] || { echo "le faux destinataire n'a pas ouvert sa socket" >&2; exit 1; }
  export NEXUS_AGENT_SOCKET="$T/collector.sock" NEXUS_AGENT_RUN_ID=op-run-1 NEXUS_AGENT_PLUGIN_MARKER="$T/plugin.started"
}

fail() { echo "$1" >&2; [ -f "$T/received.txt" ] && sed 's/^/  reçu : /' "$T/received.txt" >&2; exit 1; }
