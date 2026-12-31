# tinyPass

<p align="center">
  <strong>Ultra-lightweight self-hosted PaaS &amp; multi-server Docker Swarm management platform</strong>
</p>

<p align="center">
  English · <a href="./README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <img alt="Go 1.26" src="https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white" />
  <img alt="React 19" src="https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black" />
  <img alt="Docker Multi-Arch" src="https://img.shields.io/badge/Docker-amd64%20%7C%20arm64-2496ED?logo=docker&logoColor=white" />
  <img alt="Database" src="https://img.shields.io/badge/DB-SQLite%20%7C%20PostgreSQL-336791" />
  <img alt="License MIT" src="https://img.shields.io/badge/License-MIT-22c55e" />
</p>

**tinyPass** is a Dokploy-inspired, single-container PaaS built for solo developers and small teams who want full production capabilities without heavy runtime overhead. One `~35 MB` multi-arch Docker image runs both the Control Plane (`~35–65 MB` RAM idle) and Remote Worker Agents (`~15–25 MB` RAM idle) — with **zero** Redis, Traefik, Caddy, or Prometheus sidecars required.

---

## Table of Contents

- [Key Features](#key-features)
- [Architecture](#architecture)
- [Quick Start](#quick-start)
  - [1. Single-Server Deployment (Docker Compose)](#1-single-server-deployment-docker-compose)
  - [2. Quick Start with `docker run`](#2-quick-start-with-docker-run)
  - [3. Adding Remote Worker Nodes](#3-adding-remote-worker-nodes)
  - [4. Control-Plane-Only Deployment (Fly.io 256MB Free Tier)](#4-control-plane-only-deployment-flyio-256mb-free-tier)
  - [5. Switching to PostgreSQL](#5-switching-to-postgresql)
- [MCP Server Integration](#mcp-server-integration)
- [Environment Variables](#environment-variables)
- [Tech Stack & Project Structure](#tech-stack--project-structure)
- [Local Development](#local-development)
- [CI/CD (GitHub Actions, Docker Hub & Fly.io)](#cicd-github-actions-docker-hub--flyio)
- [Documentation & License](#documentation--license)

---

[MCP capability inventory](docs/mcp-capabilities.md) · [Deployment and recovery support matrix](docs/p0-p1-support.md)

## Key Features

### Container Delivery & Docker Swarm Orchestration
- **Native Docker Swarm Services**: Deploy from **Git repositories (Dockerfile)** or **Container Images** directly as managed Docker Swarm Services (`docker service`).
- **Zero-Downtime Rollouts & Instant Scaling**: Configurable `start-first` / `stop-first` rolling updates, automatic failure rollback, one-click historical image rollback, live replica scaling (`0`–`50`), and Swarm task inspection.
- **Complete Runtime Config**: Named volumes, host bind mounts, inline config file mounts, published ports (`ingress` / `host`), CPU & memory limits/reservations, restart policies, custom Docker labels, private container registries, and GitHub / GitLab / Gitea push webhooks.

### One-Click Host Workload Migration
- **Import Existing Docker Workloads**: Scan any managed host for unmanaged `docker run` containers, `docker compose` stacks, and standalone `docker service` workloads.
- **Unified Docker Service Management**: Every migrated workload — regardless of original form — is converted into tinyPass-managed **Docker Service(s)** preserving existing named volumes, bind mounts, port mappings, environment variables, startup commands (including distroless/scratch images without `/bin/sh`), resource limits, and replica counts.
- **Multi-Service Compose Support**: Multi-service Compose stacks are automatically converted into linked Docker Services attached to a stack-scoped Swarm overlay network (`tp-stack-<project>`) so original intra-stack DNS names (e.g. `db`, `redis`) keep resolving cleanly.
- **Safe Cutover**: Stops and preserves original workloads by default, with an explicit opt-in to remove originals on confirmation.

### Multi-Server Cluster, Docker Swarm & Live Agent Updates
- **Unified `server` / `agent` Image**: Connect unlimited remote worker servers over outbound WebSocket/WSS — works behind NAT and firewalls without opening inbound management ports on workers.
- **Control-Plane-Only Mode**: When the control plane runs without a local Docker daemon (e.g. on Fly.io), the unavailable local node is automatically hidden across dashboards, node selectors, and APIs.
- **Full Cluster & Node Management**:
  - One-click **SSH remote Agent bootstrap**, copyable install commands, node editing (name, public IP, tags), **Agent token rotation** with instant disconnect & reconnect command, WebSocket **Ping RTT** check, manual proxy route sync, Docker Prune, and service-count deletion protection.
  - Color-coded real-time server load indicators when creating or configuring services.
- **Docker Swarm Cluster Management**: Inspect Swarm status, Cluster ID, join tokens, and member nodes; initialize Swarm, **one-click join** via an existing managed Swarm Manager (or manual address/token), leave Swarm, toggle member availability (`active` / `pause` / `drain`), promote/demote managers, edit Swarm node labels, and remove member nodes.
- **One-Click Cluster Agent Updates**: Checks all remote Agents against the control plane version, skips up-to-date/offline nodes, and performs rolling updates with a live progress panel (`queued → pulling → restarting → verifying`), streamed Docker pull logs, and per-node retry.

### Built-in Go Reverse Proxy & Automatic HTTPS
- **Zero External Proxy Containers**: Embedded Go `httputil.ReverseProxy` with atomic hot-reloaded routes, HTTP/2, WebSocket, and SSE support on both control plane and remote agent nodes.
- **Automatic TLS via `certmagic`**: Let's Encrypt HTTP-01 certificates out of the box plus **Cloudflare DNS-01 wildcard (`*.example.com`)** support.
- **DNS Verification & Public IP Auto-Detection**: Pre-binding DNS A/AAAA checks with guided fix hints and automatic public IPv4/IPv6 detection (`TINYPASS_PUBLIC_IP` override supported).

### 3-Tier Observability & Alerting
- **Server Monitoring**: Real-time (5s SSE) & historical (`15m`–`30d`, `1m`/`5m`/`1h` downsampling, configurable 1–90 days retention) CPU breakdown (`User`/`Sys`/`IOWait`), Load average, Memory/Swap, Disk usage & Disk I/O, Network Rx/Tx.
- **Container Monitoring**: Fast non-blocking `one-shot` Docker stats collection, dedicated CPU, Memory, Network Rx/Tx, and Disk Block I/O charts, multi-replica service aggregation, PIDs & restart tracking, plus instant Docker Events alerts (`OOM`, crash `die`, `unhealthy`).
- **Application (L7) Monitoring**: Native reverse-proxy RPS, `2xx`/`3xx`/`4xx`/`5xx` status distribution, P50/P95/P99 latency percentiles, active HTTP uptime probing, TLS expiry tracking, slow/5xx request sampling, and Webhook alerts (Feishu, DingTalk, Discord, Telegram, generic HTTP).

### Managed Databases, S3 Backups & One-Click Templates
- **Managed Databases**: One-click provisioning for **PostgreSQL**, **MySQL**, **MariaDB**, **Redis**, and **MongoDB**.
- **Automated Backups & Restore**: Scheduled local and S3-compatible (**AWS S3**, **Cloudflare R2**, **MinIO**, **Aliyun OSS**) backups with retention policies and one-click restore/download.
- **Template Store**: 12 curated self-hosted app templates plus external JSON template catalog import.

### Security, Developer Experience & AI / MCP
- **Multi-User RBAC & Security**: Global roles (`owner`, `admin`, `member`), project-scoped roles (`developer`, `viewer`), RFC 6238 **TOTP 2FA**, Personal API Tokens (`tp_...`), AES-256-GCM secret encryption, full audit log, and one-click hot platform snapshot export.
- **Interactive Web Terminal**: Built-in `xterm.js` PTY terminal over WebSocket for both local and remote Agent containers.
- **External MCP Server**: Built-in Model Context Protocol server (Streamable HTTP `/mcp` and legacy SSE `/mcp/sse`) exposing **37 DevOps tools** and **5 live resources** for Cursor, Claude Desktop, Windsurf, and Antigravity.
- **In-Page AI DevOps Copilot**: Global `⌘J` / `Ctrl+J` assistant supporting OpenAI, DeepSeek, Gemini, Anthropic Claude, OpenRouter, and Ollama with persistent chat sessions, Markdown rendering, real-time streaming, and tool execution trace cards.
- **Bilingual & Mobile-Ready UI**: Embedded React 19 + Tailwind CSS v4 + shadcn/ui console with English / 简体中文 switching and responsive mobile adaptation.

---

## Architecture

```mermaid
flowchart LR
  User["Browser / Mobile UI<br/>(Embedded React SPA)"] -->|HTTP/SSE/WS| CP
  MCP["MCP Clients<br/>(Cursor / Claude / Antigravity)"] -->|/mcp · /mcp/sse| CP

  subgraph CP["Control Plane (TINYPASS_MODE=server)"]
    API["Chi REST + SSE + WS API"]
    Proxy1["Built-in Go Reverse Proxy<br/>(certmagic Auto HTTPS)"]
    DB[("SQLite WAL<br/>or PostgreSQL")]
    Hub["Agent WebSocket Hub<br/>& Deploy Queue"]
    Mon["3-Tier Telemetry<br/>& Alert Engine"]
    API --- DB
    API --- Hub
    API --- Mon
    API --- Proxy1
  end

  Hub <-->|"Encrypted WSS<br/>(Heartbeat, Metrics, Deploy, PTY, Swarm)"| Agent1["Remote Worker Node 1<br/>(TINYPASS_MODE=agent)<br/>Go Proxy + Docker Swarm"]
  Hub <-->|"Encrypted WSS"| Agent2["Remote Worker Node N<br/>(TINYPASS_MODE=agent)<br/>Go Proxy + Docker Swarm"]
```

---

## Quick Start

### 1. Single-Server Deployment (Docker Compose)

```bash
git clone https://github.com/ihuayu8/tinyPass.git
cd tinyPass
docker compose -f deploy/docker-compose.yml up -d
```

Open `http://<your-server-ip>:8080` to create the initial **Owner** account.

> To build directly from local source instead of pulling the pre-built image, run `docker compose -f deploy/docker-compose.yml up -d --build`.

### 2. Quick Start with `docker run`

```bash
docker run -d \
  --name tinypass \
  --restart unless-stopped \
  -p 80:80 \
  -p 443:443 \
  -p 8080:8080 \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v /var/lib/tinypass:/var/lib/tinypass \
  -e TINYPASS_MODE=server \
  -e TINYPASS_DATA_DIR=/var/lib/tinypass \
  -e TINYPASS_ACME_EMAIL=you@example.com \
  huayu8/tinypass:latest
```

### 3. Adding Remote Worker Nodes

In the tinyPass Web UI, go to **Servers (`/nodes`) → Add Server**:
- **SSH One-Click Bootstrap**: Enter SSH host/credentials and tinyPass installs and connects the remote Agent automatically.
- **Manual Command**: Copy the generated `docker run` command (with pre-filled `TINYPASS_SERVER_URL` and `TINYPASS_NODE_TOKEN`), or use [`deploy/docker-compose.agent.yml`](./deploy/docker-compose.agent.yml):

```bash
TINYPASS_SERVER_URL=https://panel.example.com \
TINYPASS_NODE_TOKEN=<generated-node-token> \
docker compose -f deploy/docker-compose.agent.yml up -d
```

### 4. Control-Plane-Only Deployment (Fly.io 256MB Free Tier)

The repository ships with a pre-tuned [`fly.toml`](./fly.toml) (`1 × shared-cpu-1x`, 256 MB RAM, 256 MB swap, 1 GB volume, `TINYPASS_ENABLE_PROXY=false`). Because Fly.io does not expose a local Docker socket, tinyPass automatically enters control-plane-only mode and hides the local node until you attach remote worker servers:

```bash
fly launch --copy-config --no-deploy
fly volumes create tinypass_data --size 1 --region nrt
fly deploy
```

### 5. Switching to PostgreSQL

SQLite (WAL mode) requires zero setup and is ideal for single-node and small clusters. To use PostgreSQL instead, set `TINYPASS_DB_DSN`:

```bash
TINYPASS_DB_DSN="postgres://user:password@postgres:5432/tinypass?sslmode=disable"
```

tinyPass detects the PostgreSQL dialect automatically and runs schema migrations idempotently on startup.

---

## MCP Server Integration

1. Generate a Personal API Token (`tp_...`) in **Settings → API Tokens** (or **Settings → MCP & AI**).
2. Point your MCP client to `https://<your-panel>/mcp` (Streamable HTTP) or `https://<your-panel>/mcp/sse` (legacy SSE):

```json
{
  "mcpServers": {
    "tinypass": {
      "url": "https://panel.example.com/mcp",
      "headers": {
        "Authorization": "Bearer tp_your_api_token_here"
      }
    }
  }
}
```

---

## Environment Variables

| Variable | Default | Scope | Description |
| :--- | :--- | :--- | :--- |
| `TINYPASS_MODE` | `server` | Both | Runtime mode: `server` (control plane) or `agent` (remote worker node) |
| `TINYPASS_DATA_DIR` | `/var/lib/tinypass` | Both | Persistent storage for SQLite DB, TLS certs, stacks, builds, file mounts, and logs |
| `TINYPASS_DB_DSN` | *(SQLite)* | Server | Optional `postgres://...` or `sqlite://...` DSN (defaults to embedded SQLite WAL) |
| `TINYPASS_PANEL_ADDR` | `:8080` | Server | Listen address for Web UI, REST API, SSE, WebSocket, and MCP endpoints |
| `TINYPASS_ENABLE_PROXY` | `true` | Both | Enable or disable the built-in Go reverse proxy |
| `TINYPASS_HTTP_ADDR` | `:80` | Both | Built-in reverse proxy HTTP listener (used for HTTP routing & ACME HTTP-01) |
| `TINYPASS_HTTPS_ADDR` | `:443` | Both | Built-in reverse proxy HTTPS listener (automatic Let's Encrypt TLS) |
| `TINYPASS_ACME_EMAIL` | *(empty)* | Both | Contact email for Let's Encrypt automatic certificates |
| `TINYPASS_ACME_STAGING` | `false` | Both | Use Let's Encrypt staging CA for certificate testing |
| `TINYPASS_SECRET_KEY` | *(auto-generated)* | Server | Master secret (≥32 chars) for JWT signing and AES-256-GCM encryption |
| `TINYPASS_DOCKER_SOCKET` | `/var/run/docker.sock` | Both | Path to the Docker Engine Unix socket |
| `TINYPASS_NETWORK` | `tinypass-net` | Both | Managed Docker Swarm overlay network name |
| `TINYPASS_BUILD_WORKERS` | `1` | Server | Concurrent deployment/build worker count |
| `TINYPASS_PUBLIC_URL` | *(auto-detected)* | Server | Public panel URL embedded into generated remote Agent install commands |
| `TINYPASS_PUBLIC_IP` | *(auto-detected)* | Both | Public IPv4/IPv6 override for this host (registration IP takes precedence; otherwise detects interface IP or queries [ipify](https://www.ipify.org/)) |
| `TINYPASS_AGENT_IMAGE` | `huayu8/tinypass:latest` | Server | Docker image used for remote Agent installation, SSH bootstrap, and one-click updates |
| `TINYPASS_NODE_NAME` | *(hostname)* | Both | Display name for the local node |
| `TINYPASS_SERVER_URL` | *(required)* | Agent | Control plane URL (e.g. `https://panel.example.com`) |
| `TINYPASS_NODE_TOKEN` | *(required)* | Agent | Node registration token generated in the tinyPass control plane |

---

## Tech Stack & Project Structure

- **Backend**: Go 1.26 (`CGO_ENABLED=0`), `chi/v5`, `coder/websocket`, `certmagic`, `modernc.org/sqlite`, `pgx/v5`, `gopsutil/v4`, direct Docker Engine REST API client (zero heavy SDK bloat).
- **Frontend**: React 19, TypeScript, Vite 6, Tailwind CSS v4, Radix UI / shadcn/ui, Recharts, `xterm.js`, `cmdk`, embedded into the Go binary via `//go:embed`.

```text
tinyPass/
├── cmd/tinypass/        # Unified server & agent entrypoint
├── internal/
│   ├── agent/           # Remote agent WSS client, self-update & command runner
│   ├── ai/              # In-page AI DevOps copilot & persistent sessions
│   ├── api/             # REST / SSE / WS HTTP handlers (nodes, swarm, migrate, monitoring, backups...)
│   ├── auth/            # JWT sessions, API tokens, RBAC & TOTP 2FA
│   ├── backup/          # Managed DB presets, scheduled local/S3 backup & restore
│   ├── config/          # Environment configuration loader
│   ├── crypto/          # Password hashing & AES-256-GCM secret encryption
│   ├── docker/          # Lightweight Docker Engine & Swarm REST client, migration & PTY exec
│   ├── hub/             # Control plane <-> Agent WebSocket hub & protocol
│   ├── mcp/             # Model Context Protocol server (37 tools, 5 resources)
│   ├── monitor/         # 3-tier telemetry collector, downsampling, uptime probes & alerting
│   ├── netutil/         # Public IP validation & helpers
│   ├── proxy/           # Built-in Go reverse proxy, certmagic TLS & Cloudflare DNS-01
│   ├── queue/           # Bounded deployment & rollback queue with live SSE log fan-out
│   ├── sshboot/         # SSH one-click remote Agent installer
│   ├── store/           # Dual SQLite (WAL) / PostgreSQL data access & migrations
│   └── templates/       # Built-in app template catalog & remote feed loader
├── web/                 # React 19 + Vite + Tailwind v4 SPA (embedded via web/embed.go)
├── deploy/              # Multi-stage Dockerfile & Docker Compose templates
├── docs/                # Architecture blueprint (docs/design.md)
└── fly.toml             # Fly.io control-plane-only deployment manifest
```

---

## Local Development

**Prerequisites**: Go 1.26+, Node.js 22+ & pnpm 10, Docker Engine.

```bash
# Terminal 1: Start Go backend (uses non-privileged proxy ports :18080 / :18443)
make dev-api

# Terminal 2: Start Vite frontend dev server with HMR
make dev-web

# Build production single binary (compiles web/dist and embeds it into bin/tinypass)
make build

# Run unit tests
go test -count=1 ./...

# Build local Docker image
make docker
```

---

## CI/CD (GitHub Actions, Docker Hub & Fly.io)

This repository includes two workflows:
- [`.github/workflows/ci.yml`](./.github/workflows/ci.yml): Builds the embedded frontend, runs `go vet` / `go test`, and compiles the static Linux binary on pushes and PRs.
- [`.github/workflows/docker-publish.yml`](./.github/workflows/docker-publish.yml): Builds and pushes multi-architecture (`linux/amd64`, `linux/arm64`) Docker images to Docker Hub on pushes to `main`, Git tags (`v*.*.*`), or manual `workflow_dispatch`, then deploys the pre-built image to Fly.io when `FLY_API_TOKEN` is configured.

Configure under GitHub **Settings → Secrets and variables → Actions**:

| Type | Name | Required | Description |
| :--- | :--- | :--- | :--- |
| Secret | `DOCKERHUB_USERNAME` | Yes (for push) | Docker Hub username |
| Secret | `DOCKERHUB_TOKEN` | Yes (for push) | Docker Hub Personal Access Token (Read & Write) |
| Secret | `FLY_API_TOKEN` | Optional | Fly.io deploy token (`flyctl tokens create deploy --app tinypass`) |
| Variable | `DOCKERHUB_IMAGE` | Optional | Custom image repository (defaults to `<DOCKERHUB_USERNAME>/tinypass`) |
| Variable | `FLY_APP_NAME` | Optional | Custom Fly.io app name (defaults to `tinypass`) |

---

## Documentation & License

- Full architecture & design specification: [docs/design.md](./docs/design.md)
- Licensed under the **MIT License**.
