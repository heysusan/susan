# syntax=docker/dockerfile:1
# Image du plan de contrôle des demandes : docker buildx build -f deploy/dashboard/Dockerfile -t nexus-dashboard:0.1.0 .
#
# The binary alone is not enough: `openspec validate` checks the change of an item before you confirm it (backlog to ready),
# and it needs Node. It runs on the working copy in NEXUS_DASHBOARD_REPO_DIR (Solo), or on the files of the change read from
# the repository of the item on the forge (NEXUS_DASHBOARD_CHANGE_SOURCE=forge, the chart). Le bundle du web est celui qui est versionné (scripts/build-web.sh), copié tel quel.
# Les packs (openspec-tdd…) viennent de l'image du run de la même version, où leur version est épinglée une seule fois.
ARG RUNNER_IMAGE=nexus-runner:local
FROM ${RUNNER_IMAGE} AS runner

FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/nexus-dashboard ./cmd/nexus-dashboard

FROM node:24-slim
ARG OPENSPEC_VERSION=1.14.3
RUN apt-get update && apt-get install -y --no-install-recommends git ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && npm install -g "@fission-ai/openspec@${OPENSPEC_VERSION}" \
    && npm cache clean --force
COPY --from=build /out/nexus-dashboard /usr/local/bin/nexus-dashboard
COPY internal/runs/ui/webui/dist /usr/share/nexus-dashboard/web
# Les workflows du pack factory, pour un tableau de bord lancé sans le dépôt (script d'installation) ; le chart et compose.yaml
# remplacent NEXUS_DASHBOARD_WORKFLOW_DIRS par ceux du dépôt monté.
COPY packs/factory/workflows /usr/share/nexus-dashboard/workflows
# Les workflows des packs, que le détail d'un run lit sous le nom « <pack>/<workflow> ».
COPY --from=runner /usr/share/awf/packs /usr/share/nexus-dashboard/packs
# Les dossiers inscriptibles sont montés : /var/lib/nexus-dashboard (SQLite), /repo (le clone du projet), /tmp.
ENV NEXUS_DASHBOARD_WEB_DIR=/usr/share/nexus-dashboard/web NEXUS_DASHBOARD_REPO_DIR=/repo HOME=/tmp \
    NEXUS_DASHBOARD_WORKFLOW_DIRS=/usr/share/nexus-dashboard/workflows,/usr/share/nexus-dashboard/packs
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/nexus-dashboard"]
