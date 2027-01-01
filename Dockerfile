# SPDX-License-Identifier: AGPL-3.0-only
# Copyright (C) 2026 TECBURST and contributors
#
# Firestorm RCON Commander: one static Go binary with the UI embedded, on
# distroless. Both builders run on the build platform and cross-compile, so the
# final stage has no RUN and a multi-arch build needs no emulation.
#   docker buildx build --platform linux/amd64,linux/arm64 --build-arg VERSION=v1.2.3 .

# UI, built once for every target architecture (the output is plain files).
# node:26.15.0-trixie-slim (matches web/.nvmrc)
FROM --platform=$BUILDPLATFORM public.ecr.aws/docker/library/node:26.15.0-trixie-slim@sha256:d1bc497dd8ceb2b022365a924f667bca16d1cfe64079911ede70f426a8346818 AS ui
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY web/ ./
RUN npm run build

# Binary. Same flags as `make build` (Makefile): keep the two in step.
# golang:1.27.5-trixie (go.mod says 1.27.5)
FROM --platform=$BUILDPLATFORM public.ecr.aws/docker/library/golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download && go mod verify
COPY cmd/ cmd/
COPY internal/ internal/
COPY web/web.go web/web.go
COPY --from=ui /src/web/dist web/dist
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/rcon-commander ./cmd/rcon-commander \
 && mkdir -m 700 /out/data

# gcr.io/distroless/static-debian13:nonroot (Debian 13 "trixie"; CA certificates, tzdata, no shell)
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
ARG VERSION=dev
ARG REVISION=unknown
LABEL org.opencontainers.image.title="Firestorm RCON Commander" \
      org.opencontainers.image.description="Web panel for Firestorm dedicated servers over RCON" \
      org.opencontainers.image.source="https://github.com/TECBURST-FOUNDRY/firestorm-rcon-commander" \
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.version="$VERSION" \
      org.opencontainers.image.revision="$REVISION"
COPY --from=build /out/rcon-commander /rcon-commander
# The licences travel with the program (AGPL; third-party notices).
COPY LICENSE THIRD_PARTY_LICENSES.md /
# Owned by the runtime user and closed to others, so a new named volume is writable without root and private.
COPY --from=build --chown=65532:65532 --chmod=700 /out/data /data
ENV PANEL_LISTEN=0.0.0.0:8780 \
    PANEL_DATA=/data
# SQLite falls back to the working directory for temporary files.
WORKDIR /data
USER 65532:65532
VOLUME /data
EXPOSE 8780
# The image has no shell, curl or wget: the program asks its own /api/health. It reads PANEL_LISTEN, not the
# arguments of the container. Kubernetes ignores this and probes over HTTP. The same values are in deploy/.
HEALTHCHECK --interval=10s --timeout=5s --start-period=60s --retries=3 CMD ["/rcon-commander", "-healthcheck"]
ENTRYPOINT ["/rcon-commander"]
