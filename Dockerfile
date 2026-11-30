# syntax=docker/dockerfile:1

# The web UI and the Go binary build on the build machine's own platform; Go
# cross-compiles to the target, so multi-arch images need no emulation.

# ---- web UI ----
FROM --platform=$BUILDPLATFORM node:24-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# ---- Go binary ----
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS server
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=dev
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/clockwork ./cmd/clockwork

# ---- runtime ----
FROM alpine:3.22
LABEL org.opencontainers.image.title="Clockwork" \
      org.opencontainers.image.description="Self-hosted automation and task scheduling for developers" \
      org.opencontainers.image.source="https://github.com/farhan-hilmy/Clockwork" \
      org.opencontainers.image.licenses="Apache-2.0"
RUN apk add --no-cache ca-certificates \
 && adduser -D -H -u 10001 clockwork
COPY --from=server /out/clockwork /usr/local/bin/clockwork
COPY --from=web /web/dist /srv/web
ENV CLOCKWORK_HTTP_ADDR=:8080 \
    CLOCKWORK_WEB_DIR=/srv/web
# Never run as root: shell tasks (when enabled) inherit this user.
USER clockwork
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s --start-period=10s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null || exit 1
ENTRYPOINT ["clockwork"]
