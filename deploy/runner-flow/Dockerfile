# syntax=docker/dockerfile:1
# Image de travail de référence pour le pack openspec-tdd : l'image du run (nexus-runner : awf, nexus-agent, git, jq, les
# packs) avec node 24, Claude Code et le CLI openspec, que les workflows du pack appellent. Un projet la désigne par
# runtime.image ; l'outillage de test d'un projet (PHP, Go…) vient d'une image qu'il dérive de celle-ci.
#   docker buildx build -f deploy/runner-flow/Dockerfile --build-arg RUNNER_IMAGE=nexus-runner:<version> -t nexus-runner-flow:<version> .
# Versions épinglées : une nouvelle version d'un outil passe par ce fichier. openspec reste en 1.x : le pack ne dit pas s'il
# accepte la 2.0.
ARG RUNNER_IMAGE=nexus-runner:latest
ARG CLAUDE_CODE_VERSION=2.1.325
ARG OPENSPEC_VERSION=1.17.0

FROM node:24-slim AS tools
ARG CLAUDE_CODE_VERSION
ARG OPENSPEC_VERSION
RUN npm install -g --no-fund --no-audit "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" "@fission-ai/openspec@${OPENSPEC_VERSION}" \
 && npm cache clean --force

FROM ${RUNNER_IMAGE}
# node, npm et les deux outils installés globalement : /usr/local de l'image node, ajouté à celui de nexus-runner, dont
# les binaires (awf, nexus-agent…) et les plugins restent en place.
COPY --from=tools /usr/local/ /usr/local/
# Claude Code n'a pas de terminal dans un run, ni de mise à jour à chercher.
ENV DISABLE_AUTOUPDATER=1 CI=1
RUN node --version && claude --version && openspec --version && flock --version >/dev/null
