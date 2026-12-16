# syntax=docker/dockerfile:1
# Image d'un run : awf, nexus-agent, nexus-collector, nexus-exec, git et le plugin nexus. Les conteneurs du pod l'utilisent,
# chacun avec sa commande : nexus-agent, le point d'entrée, lance awf ; nexus-collector, le sidecar, relaie vers l'opérateur ;
# workspace-clone et workspace-push, avec git, prennent et remettent le dépôt d'un run avec stack.
#   docker buildx build -f deploy/runner/Dockerfile -t nexus-runner:0.1.0 .
#
# awf est construit depuis l'étiquette amont (AWF_REF), sans correctif : depuis la v0.11.8, `awf resume` et `awf validate` chargent
# les plugins (awf-project/cli#401). Avant, ils refusaient tout workflow qui appelle une opération de plugin
# (`operation "nexus.ask" not found`). Voir docs/awf-gaps.md, constat 64.
# Version affichée : celle de l'étiquette, pour que awf_version du plugin (>=0.11.2) se vérifie.
# v0.11.9 exécute les sous-workflows d'un pack (`call_workflow`, awf-project/cli#427) : avant, un workflow d'un pack qui en
# appelait un autre du même pack échouait (`workflow not found`).
# Depuis le 2026-12-15, awf vient du fork gplanchat/cli : l'étiquette v0.13.2-susan.1 est le main amont (47d6f17, coût des
# étapes d'agent #449 et #515) plus l'enregistrement du modèle d'une étape (StepState.Model, branche feat/step-model, proposée
# en amont). Revenir à awf-project/cli quand une version amont porte le modèle.
ARG AWF_REPO=https://github.com/gplanchat/cli.git
ARG AWF_REF=v0.13.2-susan.1
# Pack openspec-tdd, version épinglée : sa somme SHA-256 est celle du checksums.txt de la release, recopiée ici, si bien
# qu'une archive republiée sous la même étiquette fait échouer la construction.
ARG OPENSPEC_TDD_VERSION=0.13.0
ARG OPENSPEC_TDD_SHA256=8d8ad17f11020fd02df808bbfc9c48f8010b3cacc2f60a6f6d3e3ad3a46697db
# EGM (elephant-goldfish-model) : les relecteurs que lance flow-review du pack openspec-tdd. Le pack lit ses agents et ses
# standards de document sous EGM_ROOT. Épinglé par étiquette : le pack lit les fichiers que l'étiquette fixe (design D1 du change
# dashboard-review, contrat 2).
ARG EGM_REF=v0.1.1

FROM golang:1.27 AS awf
ARG AWF_REPO
ARG AWF_REF
WORKDIR /src
RUN git clone --depth 1 --branch "${AWF_REF}" "${AWF_REPO}" .
RUN CGO_ENABLED=0 go build -trimpath \
      -ldflags="-s -w -X github.com/awf-project/cli/internal/interfaces/cli.Version=${AWF_REF#v}" \
      -o /out/awf ./cmd/awf

FROM golang:1.27 AS packs
ARG OPENSPEC_TDD_VERSION
ARG OPENSPEC_TDD_SHA256
WORKDIR /dl
RUN curl -fsSLo pack.tar.gz "https://github.com/gplanchat/awf-workflow-openspec-tdd/releases/download/v${OPENSPEC_TDD_VERSION}/awf-workflow-openspec-tdd_${OPENSPEC_TDD_VERSION}.tar.gz" \
 && echo "${OPENSPEC_TDD_SHA256}  pack.tar.gz" | sha256sum -c - \
 && mkdir -p /out/packs/openspec-tdd && tar -xzf pack.tar.gz -C /out/packs/openspec-tdd

FROM golang:1.27 AS egm
ARG EGM_REF
RUN git clone --depth 1 --branch "${EGM_REF}" https://github.com/google/elephant-goldfish-model /out/egm && rm -rf /out/egm/.git

FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/nexus-collector ./cmd/nexus-collector
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/nexus-agent ./cmd/nexus-agent
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/awf-plugin-nexus ./cmd/nexus-plugin
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/nexus-exec ./cmd/nexus-exec

FROM debian:stable-slim
# git pour le clone et la remise du dépôt, jq pour les scripts du pack ; ca-certificates pour un dépôt en HTTPS ; procps pour
# `ps`, que Stryker lance pour arrêter ses processus de test (sans lui, `spawn ps ENOENT` fait échouer la revue) ; wget pour
# les tests de internal/deploychart, qui lancent la sonde de vie du runner Forgejo (files/runner-liveness.sh) comme sur dind.
RUN apt-get update && apt-get install -y --no-install-recommends git jq ca-certificates procps wget && rm -rf /var/lib/apt/lists/*
COPY --from=awf /out/awf /usr/local/bin/awf
COPY --from=build /out/nexus-collector /usr/local/bin/nexus-collector
COPY --from=build /out/nexus-agent /usr/local/bin/nexus-agent
COPY --from=build /out/nexus-exec /usr/local/bin/nexus-exec
# awf cherche le binaire d'un plugin sous le nom awf-plugin-<dossier>, sans redoubler le préfixe : le dossier et le binaire
# gardent donc ce préfixe. Avec un autre nom, `awf plugin list` affiche « loaded » mais les opérations restent introuvables.
COPY --from=build /out/awf-plugin-nexus /usr/local/lib/awf-plugins/awf-plugin-nexus/awf-plugin-nexus
COPY cmd/nexus-plugin/plugin.yaml /usr/local/lib/awf-plugins/awf-plugin-nexus/plugin.yaml
# Le pack factory dans le dossier de configuration global d'awf ($XDG_CONFIG_HOME/awf) : awf y trouve les workflows par leur nom,
# `call_workflow` aussi, et `{{.awf.scripts_dir}}` et `{{.awf.prompts_dir}}` pointent les dossiers voisins (docs/awf-gaps.md,
# constat 38). Hors de /state, que le volume du run recouvre.
# Les scripts en TypeScript (openspec-tasks) demandent node, qui vient avec l'image de travail du pack (nexus-runner-flow).
ENV XDG_CONFIG_HOME=/usr/share/nexus
COPY packs/factory/workflows /usr/share/nexus/awf/workflows
COPY packs/factory/prompts /usr/share/nexus/awf/prompts
COPY packs/factory/scripts /usr/share/nexus/awf/scripts
# Les packs, lancés par `awf run <pack>/<workflow>`. awf les cherche dans $XDG_DATA_HOME/awf/workflow-packs, sous le volume du
# run : nexus-agent y pose au démarrage un lien vers NEXUS_AGENT_PACKS_DIR.
COPY --from=packs /out/packs /usr/share/awf/packs
ENV NEXUS_AGENT_PACKS_DIR=/usr/share/awf/packs
COPY --from=egm /out/egm /usr/local/share/egm
ENV EGM_ROOT=/usr/local/share/egm
# /state est le volume du run (états d'AWF) : racine en lecture seule, TMPDIR inscriptible (sans lui le plugin ne démarre pas, constat 55).
ENV AWF_PLUGINS_PATH=/usr/local/lib/awf-plugins XDG_DATA_HOME=/state HOME=/state TMPDIR=/state/tmp
RUN mkdir -p /state/tmp && chown -R 65532:65532 /state
# Le répertoire de travail d'un run est /state, le seul dossier inscriptible par l'utilisateur du pod : un workflow qui écrit un fichier relatif
# (le workflow `ask` écrit trace.txt) échoue sinon, la racine appartenant à root. L'essai de bout en bout l'a révélé : l'image de l'essai fixait
# elle-même un répertoire de travail inscriptible.
WORKDIR /state
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/nexus-agent"]
