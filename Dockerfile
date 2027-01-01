# syntax=docker/dockerfile:1
#
# Builds one exporter, named by EXPORTER after its folder under cmd/:
#   docker build --build-arg EXPORTER=pcloud-exporter -t pcloud-exporter .
# Bases are pinned by digest; bump the tag and the digest together, and keep
# the Go version equal to go.mod's.

# The build stage runs on the builder's own platform and cross-compiles, so a
# multi-platform build needs no emulation.
FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build
ARG EXPORTER
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
RUN test -n "$EXPORTER" && test -d "cmd/$EXPORTER" \
    && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
       go build -trimpath -ldflags='-s -w' -o /out/exporter "./cmd/$EXPORTER"

# Static, no shell, uid 65532.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /out/exporter /exporter
USER 65532:65532
ENTRYPOINT ["/exporter"]
