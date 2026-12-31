<div align="center">

<a href="https://github.com/ihuayu8/tinyPass">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./docs/images/logo-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="./docs/images/logo-light.svg" />
    <img alt="tinyPass" src="./docs/images/logo-dark.svg" width="240" />
  </picture>
</a>

<h3>Ultra-lightweight self-hosted PaaS &amp; multi-server Docker Swarm platform</h3>

<p>
  Deploy apps, databases, and multi-region Docker Swarm clusters with a single <code>~36 MB</code> container —<br/>
  built-in Go reverse proxy, WireGuard mesh, 3-tier observability, ConfigMap center, and 101-tool MCP / AI Copilot.<br/>
  <strong>Zero Redis, Traefik, Caddy, or Prometheus sidecars required.</strong>
</p>

<p>
  <strong>English</strong> · <a href="./README.zh-CN.md">简体中文</a>
</p>

<p>
  <a href="https://github.com/ihuayu8/tinyPass/actions/workflows/ci.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/ihuayu8/tinyPass/ci.yml?branch=main&label=CI&style=flat-square" /></a>
  <img alt="Go 1.26" src="https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&logo=go&logoColor=white" />
  <img alt="React 19" src="https://img.shields.io/badge/React-19-61DAFB?style=flat-square&logo=react&logoColor=black" />
  <img alt="Docker Multi-Arch" src="https://img.shields.io/badge/Docker-amd64%20%7C%20arm64-2496ED?style=flat-square&logo=docker&logoColor=white" />
  <img alt="Image Size" src="https://img.shields.io/badge/Image-~36%20MB-10b981?style=flat-square" />
  <img alt="Database" src="https://img.shields.io/badge/DB-SQLite%20%7C%20PostgreSQL-336791?style=flat-square" />
  <img alt="MCP Tools" src="https://img.shields.io/badge/MCP-101%20Tools-8b5cf6?style=flat-square" />
  <img alt="License MIT" src="https://img.shields.io/badge/License-MIT-22c55e?style=flat-square" />
</p>

<p>
  <a href="#screenshots">Screenshots</a> ·
  <a href="#why-tinypass">Why tinyPass?</a> ·
  <a href="#key-features">Features</a> ·
  <a href="#architecture">Architecture</a> ·
  <a href="#quick-start">Quick Start</a> ·
  <a href="#mcp-server-and-ai-copilot">MCP &amp; AI</a> ·
  <a href="#documentation">Docs</a>
</p>

<br/>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./docs/images/overview-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="./docs/images/overview-light.png" />
  <img alt="tinyPass Cluster Overview Dashboard" src="./docs/images/overview-dark.png" width="100%" />
</picture>

<sub><em>Real-time Cluster Overview console — automatically adapts to your GitHub dark or light theme.</em></sub>

</div>

---

## Why tinyPass?

Most self-hosted PaaS platforms ship a full constellation of sidecar containers (Traefik, Redis, PostgreSQL, Soketi, Prometheus, worker queues) that consume 500 MB–2 GB of RAM before you deploy a single app.

**tinyPass** takes a different approach: a single statically compiled Go binary with an embedded React 19 SPA packaged into one `~36 MB` multi-arch Docker image (`linux/amd64`, `linux/arm64`). The exact same image runs both the **Control Plane** (`~35–65 MB` RAM idle) and **Remote Worker Agents** (`~15–25 MB` RAM idle) — light enough to host the control plane on a **256 MB Fly.io instance** while orchestrating unlimited VPS clusters worldwide.

| Dimension | tinyPass | Typical Multi-Container PaaS (Dokploy / Coolify) |
| :--- | :--- | :--- |
| **Runtime Footprint** | **1 container** (`~36 MB` image, `~40 MB` idle RAM) | Multiple containers (App + Traefik + DB + Redis/Queue, `~500 MB–1.5 GB+`) |
| **Reverse Proxy & Auto HTTPS** | **Built-in Go reverse proxy** (`certmagic` HTTP-01 + Cloudflare / Aliyun / Tencent DNS-01) | External Traefik / Caddy container |
| **Multi-Server & NAT Traversal** | Outbound encrypted **WSS Agent** (zero inbound mgmt ports) + **One-Click WireGuard Swarm Mesh** | SSH polling or manual Swarm overlay networking |
| **Configuration Management** | **K8s-style ConfigMap & Secret Center** (scoped, versioned, Diff, rollback, Swarm native mounts) | Per-service env vars & manual files |
| **Observability Stack** | **3-tier built-in** (Host + 4-line carrier/BGP latency + Traffic quota + Container + L7 Proxy + Runtime) | Basic host/container stats or external Prometheus/Grafana |
| **AI & MCP Automation** | **101 MCP tools + 7 resources** (RBAC & safety guards) + in-page **AI DevOps Copilot (`⌘J`)** | Limited or no native MCP server |
| **Control-Plane-Only Mode** | **Native** (runs on 256 MB Fly.io without local Docker socket) | Typically requires local Docker daemon |
| **Database Backend** | **Zero-config SQLite (WAL)** or external **PostgreSQL** | Mandatory external PostgreSQL + Redis |
| **App Template Library** | 12 curated zero-bloat blueprints + external JSON feed import | Large built-in catalog (300–700+ templates) |

> **When to choose tinyPass:** You want production-grade multi-server Docker Swarm, WireGuard mesh, automatic HTTPS, full observability, ConfigMap/Secret governance, and deep AI/MCP automation in a tiny footprint that runs anywhere from a \$4 VPS to a multi-region fleet.

---

## Screenshots

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="./docs/images/nodes-swarm.png"><img src="./docs/images/nodes-swarm.png" alt="Multi-Server Docker Swarm and WireGuard Mesh" width="100%" /></a>
      <p align="center"><strong>Docker Swarm &amp; One-Click WireGuard Mesh</strong><br/><sub>Multi-node Swarm topology, encrypted <code>wg0</code> mesh across NAT/VPS providers, role promotion, Drain/Pause, and peer diagnostics.</sub></p>
    </td>
    <td width="50%" valign="top">
      <a href="./docs/images/service-detail.png"><img src="./docs/images/service-detail.png" alt="Swarm Service Lifecycle and Zero-Downtime Rollout" width="100%" /></a>
      <p align="center"><strong>Service Lifecycle &amp; Zero-Downtime Rollouts</strong><br/><sub>Live WebSocket status, <code>start-first</code> rolling updates, instant replica scaling, automatic HTTPS domains, tasks, logs, files &amp; web terminal.</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="./docs/images/monitoring-server.png"><img src="./docs/images/monitoring-server.png" alt="Server Deep Monitoring with 4-Line Latency" width="100%" /></a>
      <p align="center"><strong>Server Observability &amp; 4-Line Latency Probes</strong><br/><sub>Real-time 5s SSE host metrics, concurrent 4-line carrier/BGP TCP latency &amp; jitter charts, plus billing-cycle traffic quota tracking.</sub></p>
    </td>
    <td width="50%" valign="top">
      <a href="./docs/images/monitoring-l7.png"><img src="./docs/images/monitoring-l7.png" alt="3-Tier Observability Hub and Control Plane Runtime" width="100%" /></a>
      <p align="center"><strong>3-Tier Observability Hub &amp; Runtime Self-Metrics</strong><br/><sub>Unified Server, Service/Container, L7 Reverse Proxy (RPS/P95/5xx) and Control Plane Go runtime telemetry (<code>~43 MB</code> RSS).</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="./docs/images/configmaps.png"><img src="./docs/images/configmaps.png" alt="K8s-Style ConfigMap and Secret Center" width="100%" /></a>
      <p align="center"><strong>K8s-Style ConfigMap &amp; Secret Center</strong><br/><sub>Global / Project / Environment scopes, AES-256-GCM encryption, immutable locks, revision Diff/rollback, drift detection &amp; batch rollout.</sub></p>
    </td>
    <td width="50%" valign="top">
      <a href="./docs/images/ai-copilot.png"><img src="./docs/images/ai-copilot.png" alt="In-Page AI DevOps Copilot with MCP Tools" width="100%" /></a>
      <p align="center"><strong>AI DevOps Copilot (<code>⌘J</code>) &amp; 101-Tool MCP</strong><br/><sub>Chronological tool-calling timeline, image/file attachments, live cluster patrols, WireGuard verification &amp; guided remediation.</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="./docs/images/templates.png"><img src="./docs/images/templates.png" alt="One-Click Self-Hosted Template Store" width="100%" /></a>
      <p align="center"><strong>One-Click Self-Hosted Template Store</strong><br/><sub>12 curated zero-bloat blueprints (Uptime Kuma, Gitea, MinIO, Memos, n8n, Grafana, Umami...) plus external JSON template feeds.</sub></p>
    </td>
    <td width="50%" valign="top">
      <a href="./docs/images/overview-light.png"><img src="./docs/images/overview-light.png" alt="Light Mode Console UI" width="100%" /></a>
      <p align="center"><strong>Clean Light &amp; Dark Themes + Bilingual UI</strong><br/><sub>Instant Dark/Light toggle, English / 简体中文 switching, <code>⌘K</code> command palette, and responsive mobile-ready layout.</sub></p>
    </td>
  </tr>
</table>

---

## Key Features

### Container Delivery, Multi-Environment & Docker Swarm Orchestration
- **Flexible Deployment Sources**: Deploy from **Git repositories** (Dockerfile or Nixpacks), **Container Images** (public or private registries), or **Docker Compose stacks** (raw YAML or Git Compose) as managed **Docker Swarm Services** (`docker service`) or Compose stacks.
- **Zero-Downtime Rollouts & Release Promotion**: `start-first` / `stop-first` rolling updates, structured trusted deployment phases (`prepare → build → deploy → healthcheck → route → completed`), automatic failure rollback, rollback diff preview, digest-backed **cross-environment release promotion**, and instant replica scaling (`0`–`50`).
- **Multi-Environment Isolation & Safe Cloning**: Manage `production`, `staging`, and `dev` environments per project; clone entire environments with regenerated database credentials, isolated volumes, reset literal secrets, and explicit opt-in cross-environment service sharing.
- **Complete Runtime Tooling**: Named volumes, host bind mounts, BuildKit secret mounts, published ports (`ingress` / `host`), CPU/memory limits & reservations, Swarm placement constraints/preferences, GitHub/GitLab/Gitea webhooks, **online container file manager**, **interactive `xterm.js` PTY web terminal**, and **scheduled business Cron Jobs** (`exec` or one-shot `container` mode).

### Multi-Server Cluster, Docker Swarm & One-Click WireGuard Mesh
- **Unified `server` / `agent` Architecture**: Connect unlimited remote servers over outbound encrypted WebSocket/WSS — works behind NAT and firewalls without opening inbound management ports on worker hosts.
- **One-Click WireGuard Encrypted Swarm Mesh**: Automatically detects 1:1 NAT VXLAN failures on cloud VPS providers, builds a full-mesh `wg0` WireGuard overlay with **MTU auto-tuning**, Swarm subnet overlap checks, **pre-Docker boot persistence**, live peer handshake/ICMP verification, and seamless Swarm advertise-IP cutover.
- **Full Cluster & Node Operations**: One-click **SSH remote Agent bootstrap**, Agent token rotation, WebSocket Ping RTT, bidirectional Swarm network & service port diagnostics (`2377` / `7946` / overlay / published ports), Swarm Manager/Worker management (`active` / `pause` / `drain`, promote/demote, node labels), rolling **batch Agent updates** with streamed pull logs, Docker resource browser, and cluster-wide scheduled **Auto-Prune**.
- **Control-Plane-Only Mode**: Automatically hides the unavailable local node when running without a local Docker socket (e.g., on Fly.io 256 MB).

### K8s-Style ConfigMap & Secret Center
- **Scoped Centralized Governance**: Manage `global`, `project`, and `environment` ConfigMaps and AES-256-GCM encrypted Secrets from one console.
- **Native Swarm Distribution**: Attach bundles to services as read-only mounted files (`file`), injected environment variables (`env_from`), or Dockerfile BuildKit secrets (`build_secret`).
- **Versioned & Drift-Aware**: Every edit creates an immutable revision with line-by-line Diff, one-click rollback, optional immutability locks, auto-reload triggers, outdated-service drift counters, and targeted batch rollouts.

### Built-in Go Reverse Proxy & Automatic HTTPS
- **Zero External Proxy Containers**: Embedded Go `httputil.ReverseProxy` on both control plane and remote agent/Swarm edge nodes with atomic hot-reloaded routes, HTTP/2, WebSocket, and SSE passthrough.
- **Automatic & Wildcard TLS (`certmagic`)**: Out-of-the-box Let's Encrypt HTTP-01 plus wildcard (`*.example.com`) **DNS-01** via **Cloudflare**, **Aliyun DNS**, and **Tencent Cloud DNSPod**, as well as custom PEM certificate upload.
- **Edge Security & Traffic Controls**: Pre-binding DNS A/AAAA checks, automatic public IPv4/IPv6 detection, Basic Auth, custom response headers, IP allowlist/denylist, per-domain rate limiting (RPS), and HTTP redirects.

### 3-Tier Observability & Multi-Channel Alerting
- **Server Telemetry**: 5-second live SSE + multi-granularity history (`15m`–`30d`, `1m`/`5m`/`1h` downsampling, configurable 1–90d retention) covering CPU (`User`/`Sys`/`IOWait`), Load, Memory/Swap, Disk I/O, Network Rx/Tx, **concurrent 4-line carrier/BGP latency & packet-loss monitoring**, and **billing-cycle traffic quota & hourly/daily bandwidth charts**.
- **Container & Service Telemetry**: Non-blocking `one-shot` stats aggregated across multi-replica Swarm services with instant Docker Events alerts (`OOM`, `die`, `unhealthy`).
- **Application (L7) & Control-Plane Telemetry**: Native reverse-proxy RPS, `2xx`/`3xx`/`4xx`/`5xx` status breakdown, P50/P95/P99 latency percentiles, active HTTP uptime checks, TLS expiry tracking, slow/5xx request sampling, plus Go control-plane self-metrics (RSS, Heap, GC, Goroutines, SQLite/PG pool).
- **8 Notification Channels**: Threshold & event alerts pushed to **Feishu, DingTalk, WeCom, Slack, Discord, Telegram, Email (SMTP)**, and generic **Webhooks**.

### One-Click Host Workload Migration
- **Import Existing Docker Workloads**: Scan any managed host or Swarm fleet for unmanaged `docker run` containers, `docker compose` stacks, and standalone `docker service` workloads.
- **Unified Migration & Safe Cutover**: Converts workloads into tinyPass-managed Docker Services preserving volumes, binds, ports, env vars, commands (including distroless/scratch images), and multi-service stack DNS via isolated overlay networks (`tp-stack-<project>`). Preserves original workloads by default unless removal is explicitly confirmed.

### Managed Databases, S3 Backups & Disaster Recovery
- **Managed Databases**: One-click provisioning for **PostgreSQL**, **MySQL**, **MariaDB**, **Redis**, and **MongoDB**.
- **Automated Backups & Verified Restore**: Scheduled local and S3-compatible (**AWS S3**, **Cloudflare R2**, **MinIO**, **Aliyun OSS**) logical database dumps and persistent-volume `tar.gz` backups with SigV4 multipart retry, retention policies, and isolated empty-instance restore.
- **Full Control-Plane Backup & Recovery**: Scheduled or on-demand full platform snapshots (SQLite snapshot or `pg_dump`, master secret key, Compose stacks, optional TLS certs) with CLI offline inspection and recovery (`tinypass inspect-platform` / `tinypass restore-platform`). See [docs/backup-recovery.md](./docs/backup-recovery.md).

### Security, RBAC, 101-Tool MCP & AI DevOps Copilot
- **Multi-User RBAC & Hardened Auth**: Global roles (`owner`, `admin`, `member`), project roles (`developer`, `viewer`), RFC 6238 **TOTP 2FA**, AES-256-GCM secret encryption, filterable & CSV/JSON-exportable **Audit Logs**, and **fine-grained scoped CI/API tokens** (`inspect`, `deploy`, `logs`, `secrets`, `terminal`, `change`, `delete`).
- **External MCP Server (101 Tools · 7 Resources)**: Built-in Model Context Protocol server (Streamable HTTP `/mcp` and SSE `/mcp/sse`) with RBAC tool filtering and explicit `confirm_change: true` guards for Cursor, Claude Desktop, Windsurf, and Antigravity.
- **In-Page AI DevOps Copilot (`⌘J` / `Ctrl+J`)**: Context-aware streaming assistant supporting **OpenAI, DeepSeek, Gemini, Anthropic Claude, OpenRouter, and Ollama** with persistent sessions, chronological tool execution trace cards, and image/log file attachments.

---

## Architecture

```mermaid
flowchart LR
  User["Browser / Mobile UI<br/>(Embedded React 19 SPA)"] -->|HTTP · SSE · WS| CP
  MCP["MCP Clients<br/>(Cursor / Claude / Antigravity)"] -->|/mcp · /mcp/sse<br/>101 Tools · 7 Resources| CP

  subgraph CP["Control Plane (TINYPASS_MODE=server · ~40 MB RAM)"]
    API["Chi REST + SSE + WS API<br/>RBAC · Scoped Tokens · Audit"]
    AI["AI DevOps Copilot &amp;<br/>MCP Engine"]
    Proxy1["Built-in Go Reverse Proxy<br/>(certmagic Auto HTTPS / DNS-01)"]
    DB[("SQLite WAL<br/>or PostgreSQL")]
    Hub["Agent WSS Hub &amp;<br/>Serialized Deploy Queue"]
    Mon["3-Tier Telemetry,<br/>4-Line Probes &amp; Alerts"]
    API --- DB
    API --- AI
    API --- Hub
    API --- Mon
    API --- Proxy1
  end

  Hub <-->|"Encrypted Outbound WSS<br/>(Heartbeat, Metrics, Deploy, PTY, Swarm, WireGuard)"| Agent1["Remote Worker / Manager 1<br/>(TINYPASS_MODE=agent · ~20 MB RAM)<br/>Go Edge Proxy + Docker Swarm"]
  Hub <-->|"Encrypted Outbound WSS"| Agent2["Remote Worker N<br/>(TINYPASS_MODE=agent · ~20 MB RAM)<br/>Go Edge Proxy + Docker Swarm"]
  Agent1 <-.->|"Optional One-Click<br/>WireGuard Mesh (wg0)"| Agent2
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
- **SSH One-Click Bootstrap**: Enter SSH host and ephemeral credentials (never persisted); tinyPass installs and connects the remote Agent automatically, with optional Swarm initialization (`public` / `private` / `none`).
- **Manual Command**: Copy the pre-filled `docker run` command, or use [`deploy/docker-compose.agent.yml`](./deploy/docker-compose.agent.yml):

```bash
TINYPASS_SERVER_URL=https://panel.example.com \
TINYPASS_NODE_TOKEN=<generated-node-token> \
docker compose -f deploy/docker-compose.agent.yml up -d
```

### 4. Control-Plane-Only Deployment (Fly.io 256 MB Free Tier)

The repository ships with a pre-tuned [`fly.toml`](./fly.toml) (`1 × shared-cpu-1x`, 256 MB RAM, 256 MB swap, 1 GB volume, `TINYPASS_ENABLE_PROXY=false`). Without a local Docker socket, tinyPass automatically runs in control-plane-only mode so you can manage remote VPS clusters from a minimal cloud control plane:

```bash
fly launch --copy-config --no-deploy
fly volumes create tinypass_data --size 1 --region nrt
fly deploy
```

### 5. Switching to PostgreSQL

SQLite (WAL mode) works out of the box with zero setup. To use external PostgreSQL instead, set `TINYPASS_DB_DSN`:

```bash
TINYPASS_DB_DSN="postgres://user:password@postgres:5432/tinypass?sslmode=disable"
```

tinyPass auto-detects the PostgreSQL dialect and runs schema migrations idempotently on startup.

---

## MCP Server and AI Copilot

tinyPass includes a production-grade **Model Context Protocol (MCP)** server exposing **[101 DevOps tools and 7 live resources](./docs/mcp-capabilities.md)** — covering cluster health patrols, Swarm & WireGuard diagnostics, deployments, rollbacks, ConfigMaps/Secrets, Cron jobs, backups, alerts, and audit logs.

1. Generate a Personal API Token (`tp_...`) in **Settings → API Tokens** (scoped tokens limit access to specific services and permissions; mutating MCP tools enforce explicit `confirm_change: true`).
2. Add tinyPass to Cursor, Claude Desktop, Windsurf, or Antigravity via Streamable HTTP (`/mcp`) or SSE (`/mcp/sse`):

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

> Prefer working directly inside the dashboard? Press **`⌘J` / `Ctrl+J`** anywhere in the Web UI to open the **In-Page AI DevOps Copilot** backed by the exact same RBAC-filtered tool registry.

---

## Environment Variables

| Variable | Default | Scope | Description |
| :--- | :--- | :--- | :--- |
| `TINYPASS_MODE` | `server` | Both | Runtime mode: `server` (control plane) or `agent` (remote worker node) |
| `TINYPASS_DATA_DIR` | `/var/lib/tinypass` | Both | Persistent storage for SQLite DB, TLS certs, stacks, builds, file mounts, and logs |
| `TINYPASS_DB_DSN` | *(SQLite)* | Server | Optional `postgres://...` or `sqlite://...` DSN (defaults to embedded SQLite WAL) |
| `TINYPASS_PANEL_ADDR` | `:8080` | Server | Listen address for Web UI, REST API, SSE, WebSocket, and MCP endpoints |
| `TINYPASS_ENABLE_PROXY` | `true` | Both | Enable or disable the built-in Go reverse proxy |
| `TINYPASS_HTTP_ADDR` | `:80` | Both | Built-in reverse proxy HTTP listener (HTTP routing & ACME HTTP-01) |
| `TINYPASS_HTTPS_ADDR` | `:443` | Both | Built-in reverse proxy HTTPS listener (automatic Let's Encrypt TLS) |
| `TINYPASS_ACME_EMAIL` | *(empty)* | Both | Contact email for Let's Encrypt automatic certificates |
| `TINYPASS_ACME_STAGING` | `false` | Both | Use Let's Encrypt staging CA for certificate testing |
| `TINYPASS_SECRET_KEY` | *(auto-generated)* | Server | Master secret (≥32 chars) for JWT signing and AES-256-GCM encryption |
| `TINYPASS_DOCKER_SOCKET` | `/var/run/docker.sock` | Both | Path to the Docker Engine Unix socket |
| `TINYPASS_NETWORK` | `tinypass-net` | Both | Managed Docker Swarm overlay network name |
| `TINYPASS_BUILD_WORKERS` | `1` | Server | Concurrent deployment/build worker count |
| `TINYPASS_PUBLIC_URL` | *(auto-detected)* | Server | Public panel URL embedded into generated remote Agent install commands |
| `TINYPASS_PUBLIC_IP` | *(auto-detected)* | Both | Public IPv4/IPv6 override (node registration IP takes precedence; otherwise detects interface IP or queries [ipify](https://www.ipify.org/)) |
| `TINYPASS_AGENT_IMAGE` | `huayu8/tinypass:latest` | Server | Docker image used for remote Agent installation, SSH bootstrap, and batch updates |
| `TINYPASS_NODE_NAME` | *(hostname)* | Both | Display name for the local node |
| `TINYPASS_SERVER_URL` | *(required)* | Agent | Control plane URL (e.g. `https://panel.example.com`) |
| `TINYPASS_NODE_TOKEN` | *(required)* | Agent | Node registration token generated in the tinyPass control plane |
| `TINYPASS_SWARM_MODE` | *(empty)* | Agent | Optional `public` or `private` Swarm auto-initialization on first Agent startup |

---

## Local Development & Project Structure

**Prerequisites**: Go 1.26+, Node.js 22+ & pnpm 10+, Docker Engine.

```bash
# Terminal 1: Start Go backend (uses non-privileged proxy ports :18080 / :18443)
make dev-api

# Terminal 2: Start Vite frontend dev server with HMR
make dev-web

# Build production single binary (builds web/dist and embeds it into bin/tinypass)
make build

# Run full unit test suite
go test -count=1 ./...

# Build local Docker image
make docker
```

<details>
<summary><strong>Tech Stack &amp; Directory Structure</strong></summary>

- **Backend**: Go 1.26 (`CGO_ENABLED=0`), `chi/v5`, `coder/websocket`, `certmagic`, `modernc.org/sqlite`, `pgx/v5`, `gopsutil/v4`, lightweight direct Docker Engine & Swarm REST client.
- **Frontend**: React 19, TypeScript, Vite 6, Tailwind CSS v4, Radix UI / shadcn/ui, Recharts, `xterm.js`, `cmdk`, embedded into the Go binary via `//go:embed`.

```text
tinyPass/
├── cmd/tinypass/        # Unified server, agent & platform backup/restore CLI entrypoint
├── internal/
│   ├── agent/           # Remote agent WSS client, self-update, WireGuard & command runner
│   ├── ai/              # In-page AI DevOps copilot & persistent chronological sessions
│   ├── api/             # REST / SSE / WS HTTP handlers (nodes, swarm, configmaps, migrate, monitoring...)
│   ├── auth/            # JWT sessions, scoped API tokens, RBAC & TOTP 2FA
│   ├── backup/          # Managed DB presets, volume backups, S3 SigV4 & control-plane snapshots
│   ├── config/          # Environment configuration loader
│   ├── crypto/          # Password hashing & AES-256-GCM secret encryption
│   ├── docker/          # Lightweight Docker Engine / Swarm REST client, migration & PTY exec
│   ├── hub/             # Control plane <-> Agent WebSocket hub & RPC protocol
│   ├── mcp/             # Model Context Protocol server (101 tools, 7 resources)
│   ├── monitor/         # 3-tier telemetry, 4-line latency probes, traffic quotas & alerting
│   ├── netutil/         # Public IP validation & network helpers
│   ├── notify/          # Multi-channel alert dispatcher (Feishu, DingTalk, WeCom, Slack, Telegram...)
│   ├── proxy/           # Built-in Go reverse proxy, certmagic TLS & multi-provider DNS-01
│   ├── queue/           # Serialized deployment & rollback queue with live SSE log fan-out
│   ├── sshboot/         # SSH one-click remote Agent installer
│   ├── store/           # Dual SQLite (WAL) / PostgreSQL persistence, guards & migrations
│   └── templates/       # Curated app template catalog & external JSON feed loader
├── web/                 # React 19 + Vite + Tailwind v4 SPA (embedded via web/embed.go)
├── deploy/              # Multi-stage Dockerfile (~36 MB) & Docker Compose templates
├── docs/                # Architecture, MCP inventory, recovery & support docs + screenshots
└── fly.toml             # Fly.io 256 MB control-plane-only deployment manifest
```

</details>

<details>
<summary><strong>CI/CD (GitHub Actions, Docker Hub &amp; Fly.io)</strong></summary>

This repository includes two workflows:
- [`.github/workflows/ci.yml`](./.github/workflows/ci.yml): Builds the embedded frontend, runs `go vet` / `go test`, and compiles the static Linux binary on pushes and PRs.
- [`.github/workflows/docker-publish.yml`](./.github/workflows/docker-publish.yml): Builds and pushes multi-architecture (`linux/amd64`, `linux/arm64`) Docker images to Docker Hub on pushes to `main`, Git tags (`v*.*.*`), or manual `workflow_dispatch`, then deploys to Fly.io when `FLY_API_TOKEN` is set.

Configure under GitHub **Settings → Secrets and variables → Actions**:

| Type | Name | Required | Description |
| :--- | :--- | :--- | :--- |
| Secret | `DOCKERHUB_USERNAME` | Yes (for push) | Docker Hub username |
| Secret | `DOCKERHUB_TOKEN` | Yes (for push) | Docker Hub Personal Access Token (Read & Write) |
| Secret | `FLY_API_TOKEN` | Optional | Fly.io deploy token (`flyctl tokens create deploy --app tinypass`) |
| Variable | `DOCKERHUB_IMAGE` | Optional | Custom image repository (defaults to `<DOCKERHUB_USERNAME>/tinypass`) |
| Variable | `FLY_APP_NAME` | Optional | Custom Fly.io app name (defaults to `tinypass`) |

</details>

---

## Documentation

- [Architecture & Design Specification](./docs/design.md)
- [MCP Capability Inventory (101 Tools · 7 Resources)](./docs/mcp-capabilities.md)
- [Deployment Safety, Scoped Tokens & Support Boundaries](./docs/p0-p1-support.md)
- [Control-Plane & Database Backup / Recovery Guide](./docs/backup-recovery.md)

---

## Contributing & License

Issues, feature proposals, and pull requests are welcome! If you find tinyPass useful, consider giving the repository a ⭐ on GitHub.

Licensed under the **MIT License**.
