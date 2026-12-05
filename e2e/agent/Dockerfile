# Image d'agent du scénario de bout en bout : awf 0.11.0 (image awf-spike, voir spikes/workflow-operator/build-image.sh de heysusan/susan-dev),
# nexus-collector et un workflow qui tient le pod quelques secondes. Le binaire nexus-collector est compilé avant (e2e/run.sh).
ARG AWF_BASE=awf-spike:0.11.0
FROM ${AWF_BASE}
COPY nexus-collector /usr/local/bin/nexus-collector
COPY workflows /work/.awf/workflows
WORKDIR /work
ENV XDG_DATA_HOME=/tmp/xdg HOME=/tmp NEXUS_AGENT_WORKDIR=/work
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/nexus-collector"]
