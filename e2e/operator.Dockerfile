# Image du contrôleur à partir d'un binaire compilé avant (e2e/run.sh).
FROM gcr.io/distroless/static-debian12:nonroot
COPY nexus-operator /nexus-operator
USER 65532:65532
ENTRYPOINT ["/nexus-operator"]
