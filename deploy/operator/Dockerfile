# Image du contrôleur : docker build -f deploy/operator/Dockerfile -t nexus-operator:0.1.0 .
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/nexus-operator ./cmd/nexus-operator

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/nexus-operator /nexus-operator
USER 65532:65532
ENTRYPOINT ["/nexus-operator"]
