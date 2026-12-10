# Build the manager binary
FROM --platform=$BUILDPLATFORM europe-docker.pkg.dev/kyma-project/prod/external/library/golang:1.27.5-alpine3.25 AS builder
ARG TARGETOS
ARG TARGETARCH

WORKDIR /app

# Copy the Go Modules manifests
COPY go.mod go.sum ./

# cache deps before building and copying source so that we don't need to re-download as much
# and so that source changes don't invalidate our downloaded layer
RUN go mod download

# Copy the go source
COPY . ./

# Build
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} GOFIPS140=v1.0.0 go build -a -o manager main.go

# Use distroless as minimal base image to package the manager binary
# Refer to https://github.com/GoogleContainerTools/distroless for more details
# FROM gcr.io/distroless/static:nonroot
FROM scratch

ENV GODEBUG=fips140=only,tlsmlkem=0

WORKDIR /
COPY --chown=65532:65532 --from=builder /app/manager .
COPY --chown=65532:65532 --from=builder /app/keda.yaml .
COPY --chown=65532:65532 --from=builder /app/keda-networkpolicies.yaml .
COPY --chown=65532:65532 --from=builder /app/keda-addon-networkpolicies.yaml .
# Copy the CA bundle from the builder so the manager can verify TLS certificates
# on outbound connections (Kubernetes API server, webhooks, client-go auth
# plugins). On the scratch base this is the only trust store. The HTTP add-on
# manifests are no longer fetched over the network — they are vendored under
# pkg/addon/manifests and compiled into the binary via go:embed (issue #1010).
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
USER 65532:65532

ENTRYPOINT ["/manager"]
