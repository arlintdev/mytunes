# mytunes-ytdl: the YouTube download sidecar, and the loudness analyser.
#
# Two services, one image. They are opposites — the downloader writes the music
# library and holds the only read-write mount of it, the analyser reads it with
# a read-only mount — and that separation is enforced by running them as
# separate containers with different mounts and different commands
# (`server.mjs` and `loudness.mjs`). They share this image because both need
# ffmpeg, and building a second ~500 MB image to run one more script would be
# a cost with no benefit.
#
# This image is deliberately NOT the myTunes image. myTunes itself is FROM
# scratch — a static Go binary, non-root, read-only rootfs, all capabilities
# dropped — and yt-dlp needs Python, ffmpeg and a JavaScript runtime. Putting
# that toolchain into the myTunes image would throw away its whole hardening
# posture for the sake of one provider, so it lives here instead, behind a small
# HTTP API on an internal network with no Traefik route.
#
# Not a distroless or Chainguard base: the service shells out to ffmpeg and to
# yt-dlp (Python), so a slim Debian is the honest choice.
FROM node:22-bookworm-slim

ARG VERSION=dev
LABEL org.opencontainers.image.title="mytunes-ytdl" \
      org.opencontainers.image.description="myTunes acquisition sidecar and loudness analyser (yt-dlp, ffmpeg)" \
      org.opencontainers.image.source="https://github.com/arlintdev/mytunes" \
      org.opencontainers.image.licenses="GPL-3.0-only" \
      org.opencontainers.image.version="${VERSION}"

# yt-dlp[default] pulls in yt-dlp-ejs, which — with Node as the JS runtime —
# solves YouTube's player challenges. Rebuild this image to update yt-dlp when
# YouTube breaks it; that is the expected maintenance, not a bug.
RUN apt-get update && apt-get install -y --no-install-recommends \
      ffmpeg python3 python3-pip ca-certificates \
    && pip3 install --break-system-packages --no-cache-dir -U "yt-dlp[default]" \
    && apt-get purge -y python3-pip && apt-get autoremove -y \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /app

# No npm dependencies at all: the service is two files on Node's standard
# library, so there is no node_modules, no lockfile to audit and nothing to
# install at build time.
COPY package.json ./
COPY safety.mjs server.mjs loudness.mjs ./

ENV NODE_ENV=production \
    PORT=8098 \
    MUSIC_ROOT=/music \
    HOME=/tmp

EXPOSE 8098

# Runs as uid 1000 by default; compose overrides it with the uid that owns
# the music library on the host. The library mount is read-write here — this is the only
# service that writes to it — while myTunes keeps its read-only mount.
USER node

# No curl in the image; Node's own fetch is already here.
HEALTHCHECK --interval=30s --timeout=10s --start-period=20s --retries=3 \
    CMD ["node", "-e", "fetch('http://127.0.0.1:'+(process.env.PORT||8098)+'/healthz').then(r=>r.json()).then(b=>process.exit(b.status==='ok'?0:1)).catch(()=>process.exit(1))"]

CMD ["node", "server.mjs"]
