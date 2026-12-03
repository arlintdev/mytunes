# myTunes backend.
#
# Two stages: a build stage with the Go toolchain, and a final image that is
# nothing but the static binary, a CA bundle and a non-root user. CGO is off
# throughout — the SQLite driver is modernc.org/sqlite, pure Go — so the binary
# is static and cross-compiles cleanly.

# --- build ------------------------------------------------------------------
# Built on the build machine's own platform and cross-compiled to the target
# (TARGETOS/TARGETARCH below), so a multi-arch build never runs the Go
# toolchain under emulation.
FROM --platform=$BUILDPLATFORM docker.io/library/golang:1.27 AS build

WORKDIR /src

# Dependencies first, so a source-only change does not re-download the module
# cache on every build.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=dev
ARG TARGETOS
ARG TARGETARCH

# -trimpath keeps build paths out of the binary; -s -w drop the symbol table
# and DWARF, which is most of the size.
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} \
    go build -trimpath -ldflags "-s -w -X github.com/austinarlint/mytunes/server/internal/config.Version=${VERSION}" -o /out/mytunes ./cmd/mytunes

# Verify the binary really is static: a dynamic link here would mean cgo crept
# back in, and the scratch image below would fail at runtime rather than now.
RUN ! ldd /out/mytunes 2>/dev/null | grep -q "=>" || \
    (echo "mytunes is dynamically linked; CGO_ENABLED=0 was not honoured" && exit 1)

# --- certificates and user --------------------------------------------------
# A scratch image has no /etc/passwd and no CA bundle. Both are built here and
# copied in, rather than pulling a whole distro into the final image.
FROM alpine:3.21 AS prep
RUN apk add --no-cache ca-certificates tzdata && \
    adduser -D -u 65532 -h /var/lib/mytunes mytunes

# --- final ------------------------------------------------------------------
FROM scratch

ARG VERSION=dev
LABEL org.opencontainers.image.title="mytunes" \
      org.opencontainers.image.description="myTunes: a self-hosted music server for the myTunes iPhone and Mac apps" \
      org.opencontainers.image.source="https://github.com/arlintdev/mytunes" \
      org.opencontainers.image.licenses="GPL-3.0-only" \
      org.opencontainers.image.version="${VERSION}"

COPY --from=prep /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=prep /usr/share/zoneinfo /usr/share/zoneinfo
COPY --from=prep /etc/passwd /etc/passwd
COPY --from=prep /etc/group /etc/group

COPY --from=build /out/mytunes /usr/local/bin/mytunes

# The data directory must be writable by the non-root user. The music root is
# mounted read-only and is never written to.
COPY --from=prep --chown=65532:65532 /var/lib/mytunes /var/lib/mytunes

USER 65532:65532

ENV MYTUNES_LISTEN_ADDR=:8080 \
    MYTUNES_MUSIC_ROOT=/music \
    MYTUNES_DATA_DIR=/var/lib/mytunes

EXPOSE 8080
VOLUME ["/var/lib/mytunes"]

# A scratch image has no shell and no curl, so the health check runs the
# binary's own probe subcommand.
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/usr/local/bin/mytunes", "-healthcheck"]

ENTRYPOINT ["/usr/local/bin/mytunes"]
