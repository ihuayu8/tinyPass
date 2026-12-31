# Stage 1: Build embedded React + Tailwind + shadcn/ui frontend on native build host
FROM --platform=$BUILDPLATFORM node:22-alpine AS web-builder
WORKDIR /src/web
RUN corepack enable && corepack prepare pnpm@10 --activate
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm run build

# Stage 2: Cross-compile ultra-lightweight static Go binary with embedded SPA
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY web/embed.go ./web/embed.go
COPY --from=web-builder /src/web/dist ./web/dist
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=0.5.0
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/tinypass ./cmd/tinypass

# Stage 3: Minimal single-container runtime (~36MB) supporting server, agent & WireGuard mesh modes
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata git openssh-client docker-cli docker-cli-compose postgresql-client wireguard-tools-wg iproute2 iputils-ping && \
    mkdir -p /var/lib/tinypass

COPY --from=go-builder /out/tinypass /usr/local/bin/tinypass

LABEL org.opencontainers.image.title="tinyPass" \
      org.opencontainers.image.description="Ultra-lightweight self-hosted PaaS & multi-server Docker Swarm management platform" \
      org.opencontainers.image.licenses="MIT"

ENV TINYPASS_MODE=server \
    TINYPASS_DATA_DIR=/var/lib/tinypass \
    TINYPASS_PANEL_ADDR=:8080 \
    TINYPASS_HTTP_ADDR=:80 \
    TINYPASS_HTTPS_ADDR=:443 \
    TINYPASS_ENABLE_PROXY=true

EXPOSE 80 443 8080
VOLUME ["/var/lib/tinypass"]

ENTRYPOINT ["/usr/local/bin/tinypass"]
