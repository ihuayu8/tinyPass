# tinyPass

> Ultra-lightweight self-hosted PaaS & multi-server container management platform inspired by Dokploy.

## Highlights

- **Single Container, Ultra-Lightweight**: One static Go binary with embedded React + Tailwind CSS v4 + shadcn/ui SPA (`~35–65MB` RAM idle on control plane, `~15–25MB` RAM on remote agent nodes).
- **Dual Database Support**: Zero-config embedded **SQLite (WAL)** by default; seamlessly switch to **PostgreSQL** by setting `TINYPASS_DB_DSN=postgres://...`.
- **Multi-User RBAC & Audit**: `owner` / `admin` / `member` global roles, project-scoped `developer` / `viewer` access, personal API tokens (`tp_...`), AES-256-GCM encrypted secrets, and audit logging.
- **Multi-Server Architecture**: Unified image runs as `TINYPASS_MODE=server` (control plane) or `TINYPASS_MODE=agent` (remote worker connected over WSS with edge reverse proxy & local monitoring).
- **Built-in Go Reverse Proxy + Automatic HTTPS**: Zero external Traefik/Caddy containers; atomic hot-reloaded routing table with automatic Let's Encrypt TLS via `certmagic`, including **Cloudflare DNS-01 wildcard (`*.example.com`)** support.
- **Docker Swarm Orchestration & Zero-Downtime Rollouts**: Native Docker Swarm service scheduling (replicas, `start-first` / `stop-first` rolling updates, automatic rollback, volume/bind/inline-file mounts, port publishing), one-click image rollback, private container registries, and GitHub/GitLab/Gitea push webhooks.
- **Managed Databases, S3 Backups & One-Click Templates**: Provision PostgreSQL, MySQL, MariaDB, Redis, and MongoDB with automated local/S3-compatible (R2/MinIO/OSS/AWS) scheduled backups & one-click restore, plus 12 curated self-hosted app templates (and external JSON feed import).
- **Web Terminal, 2FA & Platform Self-Backup**: Interactive `xterm.js` PTY terminal over WebSocket (local & remote Agents), SSH one-click remote Agent bootstrap, RFC 6238 TOTP 2FA, and one-click hot platform snapshot export.
- **External MCP Server & In-Page AI Assistant**: Built-in Model Context Protocol server (Streamable HTTP `/mcp` + legacy SSE `/mcp/sse`, authenticated via Personal API Token) exposing 19 DevOps tools & 4 live resources for Cursor / Claude Desktop / Antigravity / Windsurf, plus a global `⌘J` in-page AI DevOps Copilot supporting OpenAI, DeepSeek, Gemini, Anthropic Claude, OpenRouter, and Ollama with real-time streaming & tool execution trace cards.
- **3-Tier Observability & Alerting**:
  - **Server Monitoring**: Real-time & historical (1m/5m/1h downsampled, default 7d retention configurable in Settings up to 90d) CPU (User/Sys/IOWait), Load, Memory/Swap, Disk & Disk I/O, Network Rx/Tx.
  - **Container Monitoring**: Dedicated CPU, Memory, Network Rx/Tx, and Disk Block I/O charts with time-range filtering (`15m`–`30d`), PIDs, Restarts, plus real-time Docker Events (OOM / Crash / Unhealthy) instant alerts.
  - **Application Monitoring (L7)**: Native reverse-proxy RPS, 2xx/3xx/4xx/5xx distribution, P50/P95/P99 latency percentiles, active HTTP uptime probing, SSL expiry tracking, and slow/5xx request anomaly sampling.

## Quick Start (Single Docker Container)

```bash
docker compose -f deploy/docker-compose.yml up -d --build
```

Open `http://localhost:8080` to create your root Owner account.

## Local Development

```bash
# Terminal 1: Go backend (non-privileged proxy ports)
make dev-api

# Terminal 2: Vite + React + shadcn/ui frontend
make dev-web

# Full production single binary (embeds web/dist)
make build
```

## Key Environment Variables

| Variable | Default | Description |
| :--- | :--- | :--- |
| `TINYPASS_MODE` | `server` | `server` (control plane) or `agent` (remote worker node) |
| `TINYPASS_DATA_DIR` | `/var/lib/tinypass` | Persistent storage for SQLite, certs, stacks, builds, logs |
| `TINYPASS_DB_DSN` | *(SQLite)* | Optional `postgres://...` DSN to use PostgreSQL |
| `TINYPASS_PANEL_ADDR` | `:8080` | Control plane Web UI & REST/SSE/WS listen address |
| `TINYPASS_HTTP_ADDR` | `:80` | Built-in Go reverse proxy HTTP listener |
| `TINYPASS_HTTPS_ADDR` | `:443` | Built-in Go reverse proxy HTTPS listener |
| `TINYPASS_ACME_EMAIL` | *(empty)* | Contact email for Let's Encrypt automatic certificates |
| `TINYPASS_SECRET_KEY` | *(auto-generated)* | Master key for JWT signing and AES-256-GCM secret encryption |
| `TINYPASS_PUBLIC_URL` | *(auto-detected)* | Public URL embedded in generated remote Agent install commands |
| `TINYPASS_PUBLIC_IP` | *(auto-detected)* | Public IPv4 or IPv6 for this Docker host. Set it when the inbound address differs from the outbound address. A public IP entered at node registration takes precedence. Without an override the node checks its network interface, then queries [ipify](https://www.ipify.org/) over HTTPS behind NAT. |
| `TINYPASS_SERVER_URL` | *(agent only)* | Control plane URL for `agent` mode |
| `TINYPASS_NODE_TOKEN` | *(agent only)* | Node registration token for `agent` mode |

See [docs/design.md](docs/design.md) for the complete architecture blueprint.

## GitHub Actions & Docker Hub CI/CD

This repository includes two workflows:
- [`.github/workflows/ci.yml`](.github/workflows/ci.yml): Builds the embedded frontend, runs `go vet` / `go test`, and compiles the static Linux binary on pushes and PRs.
- [`.github/workflows/docker-publish.yml`](.github/workflows/docker-publish.yml): Builds and pushes multi-architecture (`linux/amd64`, `linux/arm64`) Docker images to Docker Hub on pushes to `main`, Git version tags (`v*.*.*`), or manual `workflow_dispatch`, then automatically deploys the pre-built image to Fly.io (`--ha=false`, 1× 256MB machine + 1GB volume) when `FLY_API_TOKEN` is configured.

Configure these GitHub repository **Settings → Secrets and variables → Actions**:
- **Secret `DOCKERHUB_USERNAME`**: Your Docker Hub username.
- **Secret `DOCKERHUB_TOKEN`**: A Docker Hub Personal Access Token (with Read & Write permissions).
- **Secret `FLY_API_TOKEN`** *(optional)*: Scoped Fly.io deploy token (`flyctl tokens create deploy --app tinypass`) for automatic post-push Fly.io deployment.
- **Variable `DOCKERHUB_IMAGE`** *(optional)*: Custom target image name (defaults to `<DOCKERHUB_USERNAME>/tinypass`).
- **Variable `FLY_APP_NAME`** *(optional)*: Custom Fly.io app name (defaults to `tinypass`).
