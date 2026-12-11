# Build the extension binary
ARG BUILD_IMAGE=docker.io/golang:1.26.12@sha256:805f66418d40714e1e2d270cf9f67d6e5e058bb059f0a39d3e51e924b27e33a8
ARG BASE_IMAGE=gcr.io/distroless/static:nonroot@sha256:9ecc53c269509f63c69a266168e4a687c7eb8c0cfd753bd8bfcaa4f58a90876f

FROM $BUILD_IMAGE AS builder

ARG TARGETOS
ARG TARGETARCH

WORKDIR /workspace

# Copy the Go Modules manifests
COPY go.mod go.mod
COPY go.sum go.sum
COPY api/ api/
COPY test/go.mod test/go.mod
COPY test/go.sum test/go.sum

# Cache deps before building and copying source so that we don't need to re-download as much
# and so that source changes don't invalidate our downloaded layer
RUN go mod download
RUN cd test && go mod download

# Copy the go source
COPY test/extension/ test/extension/
COPY test/metal3util/ test/metal3util/

# Build
RUN cd test/extension && \
    CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} \
    go build -a -o /workspace/extension \
    -ldflags '-extldflags "-static"' \
    .


FROM $BASE_IMAGE
WORKDIR /
COPY --from=builder /workspace/extension .
USER 65532:65532

ENTRYPOINT ["/extension"]
