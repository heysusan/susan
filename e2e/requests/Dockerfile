# Image du run de l'essai des demandes : l'image du run (deploy/runner/Dockerfile) et le workflow type d'une demande, à
# l'endroit où nexus-collector le cherche. Construite par e2e/requests.sh.
ARG RUNNER=nexus-runner:0.1.0
FROM ${RUNNER}
USER root
COPY ask.yaml e2e-hold.yaml /work/.awf/workflows/
# e2e-many : 600 étapes instantanées puis une étape finale de 25 s. Le plugin n'a que 256 places pour les événements d'awf
# (constat 54 de docs/awf-gaps.md) et poste chacun au plan de contrôle : il en perd. Le fichier est généré, pas versionné.
RUN { echo 'name: e2e-many'; echo 'version: "1.0.0"'; echo 'states:'; echo '  initial: s1'; \
      i=1; while [ "$i" -le 600 ]; do \
        if [ "$i" -lt 600 ]; then next="s$((i+1))"; else next=last; fi; \
        printf '  s%d:\n    type: step\n    command: "true"\n    on_success: %s\n' "$i" "$next"; i=$((i+1)); \
      done; \
      printf '  last:\n    type: step\n    command: sleep 25\n    on_success: done\n  done:\n    type: terminal\n'; \
    } > /work/.awf/workflows/e2e-many.yaml
RUN chown -R 65532:65532 /work
WORKDIR /work
ENV NEXUS_AGENT_WORKDIR=/work
USER 65532:65532
