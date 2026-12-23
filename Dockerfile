# ---- web UI ----
FROM --platform=$BUILDPLATFORM node:22-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

# ---- backend ----
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/tvhub ./cmd/tvhub

# ---- runtime ----
# The image is built on FlareSolverr's (Debian, Python, Chromium): the
# Scraper reads the pages protected against robots without a second
# container. docker/entrypoint.sh starts both.
FROM ghcr.io/flaresolverr/flaresolverr:v3.5.2
USER root
RUN apt-get update \
 && apt-get install -y --no-install-recommends ffmpeg ca-certificates tzdata \
 && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/tvhub /opt/tvhub/tvhub
COPY --from=web /web/dist /opt/tvhub/web
COPY --chmod=755 docker/entrypoint.sh /opt/tvhub/entrypoint.sh
WORKDIR /opt/tvhub
ENV PORT=8080 DATA_DIR=/data WEB_DIR=/opt/tvhub/web
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s \
  CMD curl -fsS -o /dev/null http://127.0.0.1:${PORT}/healthz || exit 1
ENTRYPOINT ["/usr/bin/dumb-init", "--", "/opt/tvhub/entrypoint.sh"]
CMD []
