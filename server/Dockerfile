# myTunes backend.
#
# Two stages: a build stage with the Go toolchain, and a final image that is
# the static binary on Chainguard's static base, which already carries a CA
# bundle, tzdata and the non-root user 65532. CGO is off throughout — the
# SQLite driver is modernc.org/sqlite, pure Go — so the binary is static.

# --- build ------------------------------------------------------------------
# The full Debian golang image, not the alpine variant: it tracks the newest
# patched toolchain, which the image scan requires.
FROM docker.io/library/golang:1.27 AS build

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
# back in, and the static base below would fail at runtime rather than now.
RUN ! ldd /out/mytunes 2>/dev/null | grep -q "=>" || \
    (echo "mytunes is dynamically linked; CGO_ENABLED=0 was not honoured" && exit 1)

# The data directory, made here because the final image has no shell to make
# it with. It is copied in owned by the non-root user.
RUN mkdir -p /out/data

# --- final ------------------------------------------------------------------
FROM cgr.dev/chainguard/static:latest

ARG VERSION=dev
LABEL org.opencontainers.image.title="mytunes" \
      org.opencontainers.image.description="myTunes: a self-hosted music server for the myTunes iPhone and Mac apps" \
      org.opencontainers.image.source="https://github.com/arlintdev/mytunes" \
      org.opencontainers.image.licenses="GPL-3.0-only" \
      org.opencontainers.image.version="${VERSION}"

COPY --from=build /out/mytunes /usr/local/bin/mytunes

# The data directory must be writable by the non-root user. The music root is
# mounted read-only and is never written to.
COPY --from=build --chown=65532:65532 /out/data /var/lib/mytunes

USER 65532:65532

ENV MYTUNES_LISTEN_ADDR=:8080 \
    MYTUNES_MUSIC_ROOT=/music \
    MYTUNES_DATA_DIR=/var/lib/mytunes

EXPOSE 8080
VOLUME ["/var/lib/mytunes"]

# The base has no shell and no curl, so the health check runs the binary's
# own probe subcommand.
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/usr/local/bin/mytunes", "-healthcheck"]

ENTRYPOINT ["/usr/local/bin/mytunes"]
