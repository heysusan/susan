# syntax=docker/dockerfile:1
# Image de travail d'un projet en Go : nexus-runner-flow avec la chaîne Go, pour que les portes du pack openspec-tdd
# (.awf/languages.yaml : go test, go vet) passent dans l'agent. Un projet la désigne par runtime.image. Image à part,
# comme le prévoit nexus-runner-flow : un projet sans Go ne porte pas la chaîne.
#   docker buildx build -f deploy/runner-flow-go/Dockerfile --build-arg RUNNER_FLOW_IMAGE=nexus-runner-flow:<version> -t nexus-runner-flow-go:<version> .
# Version épinglée, celle de go.mod ; la somme SHA-256 est celle de go.dev/dl, recopiée ici, si bien qu'une archive
# différente sous le même nom fait échouer la construction.
ARG RUNNER_FLOW_IMAGE=nexus-runner-flow:latest
ARG GO_VERSION=1.27.1
ARG GO_SHA256=63d339f0da5ab53635a56f2490a7984dfe12dfcff22ad749f63edaf590168445

FROM debian:stable-slim AS go
ARG GO_VERSION
ARG GO_SHA256
RUN apt-get update && apt-get install -y --no-install-recommends curl ca-certificates && rm -rf /var/lib/apt/lists/*
WORKDIR /dl
# ponytail: amd64 seulement, l'architecture des nœuds ; une autre demande son archive et sa somme.
RUN curl -fsSLo go.tar.gz "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz" \
 && echo "${GO_SHA256}  go.tar.gz" | sha256sum -c - \
 && tar -xzf go.tar.gz -C /usr/local

FROM ${RUNNER_FLOW_IMAGE}
COPY --from=go /usr/local/go /usr/local/go
# GOTOOLCHAIN=local : go test ne télécharge pas une autre chaîne dans le pod. Le cache et les modules vont sous HOME (/state),
# le volume du run.
ENV PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=local
RUN go version
