# tinyPass

<p align="center">
  <strong>极轻量级自托管 PaaS 与多服务器 Docker Swarm 容器管理平台</strong>
</p>

<p align="center">
  <a href="./README.md">English</a> · 简体中文
</p>

<p align="center">
  <img alt="Go 1.26" src="https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white" />
  <img alt="React 19" src="https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black" />
  <img alt="Docker Multi-Arch" src="https://img.shields.io/badge/Docker-amd64%20%7C%20arm64-2496ED?logo=docker&logoColor=white" />
  <img alt="Database" src="https://img.shields.io/badge/DB-SQLite%20%7C%20PostgreSQL-336791" />
  <img alt="License MIT" src="https://img.shields.io/badge/License-MIT-22c55e" />
</p>

**tinyPass** 是一款参考 Dokploy 核心体验、面向个人开发者与中小团队打造的**极轻量级自托管 PaaS 与多服务器容器管理平台**。单个约 `35 MB` 的多架构 Docker 镜像即可同时承担控制面（空载约 `35–65 MB` 内存）与远端工作节点 Agent（空载约 `15–25 MB` 内存）角色，**零 Redis / Traefik / Caddy / Prometheus 额外组件依赖**。

[MCP 能力清单](docs/mcp-capabilities.md) · [部署与恢复支持范围](docs/p0-p1-support.md)

---

## 目录

- [核心特性](#核心特性)
- [系统架构](#系统架构)
- [快速开始](#快速开始)
  - [1. 单机快速部署（Docker Compose）](#1-单机快速部署docker-compose)
  - [2. 使用 `docker run` 启动](#2-使用-docker-run-启动)
  - [3. 接入远端服务器节点](#3-接入远端服务器节点)
  - [4. 仅控制面模式部署（Fly.io 256MB 免费规格）](#4-仅控制面模式部署flyio-256mb-免费规格)
  - [5. 切换至 PostgreSQL 数据库](#5-切换至-postgresql-数据库)
- [MCP Server 接入配置](#mcp-server-接入配置)
- [环境变量说明](#环境变量说明)
- [技术栈与目录结构](#技术栈与目录结构)
- [本地开发](#本地开发)
- [CI/CD（GitHub Actions、Docker Hub 与 Fly.io）](#cicdgithub-actionsdocker-hub-与-flyio)
- [设计文档与开源协议](#设计文档与开源协议)

---

## 核心特性

### 容器交付与 Docker Swarm 编排
- **原生 Docker Swarm Service 调度**：支持从 **Git 仓库（Dockerfile 构建）** 或 **容器镜像** 直接部署为 Docker Swarm Service（`docker service`）。
- **零停机发布与秒级扩缩容**：支持 `start-first` / `stop-first` 滚动更新策略、失败自动回滚、历史镜像一键回滚、实时副本扩缩容（`0`–`50`）与 Swarm Tasks 任务状态查看。
- **完整运行时配置**：支持命名卷、宿主机绑定挂载、在线配置文件挂载、端口发布（`ingress` / `host`）、CPU/内存限制与预留、重启策略、自定义 Docker Labels、私有镜像仓库凭证管理以及 GitHub / GitLab / Gitea Webhook 自动部署。

### 一键宿主机应用迁移
- **扫描并导入既有容器应用**：支持扫描任意受管宿主机上尚未纳管的 `docker run` 单容器、`docker compose` 项目以及原生 `docker service` 服务。
- **统一迁移为 Docker Service 纳管**：无论原应用形态如何，均统一迁移为 tinyPass 托管的 **Docker Service**，完整保留既有命名卷、绑定目录、端口映射、环境变量、启动命令（兼容无 `/bin/sh` 的 distroless / scratch 镜像）、资源限制与副本数。
- **多服务 Compose 自动拆分互通**：多服务 Compose 栈会自动拆分为多个 Docker Service，并创建栈级独立 Overlay 网络（`tp-stack-<project>`）保留原有子服务内网 DNS 别名（如 `db`、`redis`），避免跨栈命名冲突。
- **安全切换**：默认仅停止并保留原应用，避免误删数据；也可在确认弹窗中显式勾选「停止后移除原应用」。

### 多服务器集群、Docker Swarm 与一键版本更新
- **统一镜像双模式**：同一镜像通过 `TINYPASS_MODE=server|agent` 分别运行控制面与远端节点，远端节点通过加密 WSS 主动回连控制面，无需在工作节点开放管理入站端口。
- **仅控制面模式自动适配**：当控制面宿主机无本地 Docker 引擎（例如部署在 Fly.io）时，自动隐藏不可用的本机主控节点，聚焦远端工作节点。
- **完善的节点管理**：
  - 支持 **SSH 一键安装 Agent**、一键复制接入命令、节点编辑（名称/公网 IP/标签）、**重置 Agent 令牌**（立即断开旧连接并生成重连命令）、WebSocket **Ping 延迟探测**、手动同步代理路由、Docker Prune 清理以及含托管服务的安全删除保护。
  - 新建或配置服务时，目标服务器下拉框通过颜色实时标识各节点当前负载状态。
- **Docker Swarm 集群与节点管理**：查看节点 Swarm 状态、Cluster ID、Worker/Manager 加入命令及成员列表；支持初始化 Swarm、**选择已有受管 Manager 一键加入集群**（或手动输入地址与 Token）、退出集群、调整成员调度可用性（`Active` / `Pause` / `Drain`）、角色升降级（`Promote` / `Demote`）、编辑 Swarm 节点标签及移除成员节点。
- **集群一键校验与实时更新版本**：一键比对全集群 Agent 版本与控制面版本，自动跳过已最新和离线节点，对过期节点并发滚动更新，并实时展示总体与逐节点进度（`queued → pulling → restarting → verifying`）、流式镜像拉取日志与失败单点重试。

### 内置 Go 反向代理与自动 HTTPS
- **零外部网关依赖**：内置高性能 Go `httputil.ReverseProxy`，支持路由毫秒级热更新、HTTP/2、WebSocket 与 SSE 完整透传，控制面与远端节点均自带边缘反代。
- **自动 TLS 证书**：基于 `certmagic` 自动签发与续期 Let's Encrypt 证书，支持 HTTP-01 及 **Cloudflare DNS-01 通配符证书（`*.example.com`）**。
- **域名 DNS 校验与公网 IP 自动探测**：绑定域名时支持前置 DNS 解析检查与配置指引，支持自动探测节点公网 IPv4/IPv6（亦可通过 `TINYPASS_PUBLIC_IP` 手动覆写）。

### 三层全栈监控与告警
- **服务器监控**：实时 5 秒 SSE 推送 + 历史多粒度聚合（`15m`–`30d`，`1m`/`5m`/`1h` 下采样，支持在设置中配置 1–90 天数据保留），覆盖 CPU 细分（`User`/`Sys`/`IOWait`）、Load 负载、内存/Swap、磁盘空间与磁盘 I/O、网络吞吐 Rx/Tx。
- **容器监控**：采用非阻塞毫秒级 `one-shot` 容器统计采集，提供服务级独立的 CPU、内存、网络 Rx/Tx、磁盘块 I/O 四张实时与历史图表，自动聚合多副本指标并过滤已退出旧任务，内置 Docker Events 实时监听（`OOM` / 异常退出 `die` / `unhealthy` 即时告警）。
- **应用层（L7）监控**：反代原生采集 RPS 吞吐、2xx/3xx/4xx/5xx 状态码分布、P50/P95/P99 延迟分位、主动 HTTP Uptime 拨测、SSL 证书到期监测、慢请求/5xx 采样，支持飞书、钉钉、Discord、Telegram 与通用 Webhook 告警推送。

### 托管数据库、S3 备份与一键模板商店
- **托管数据库**：一键部署 **PostgreSQL**、**MySQL**、**MariaDB**、**Redis**、**MongoDB**。
- **定时备份与恢复**：支持本地及 S3 兼容存储（**AWS S3**、**Cloudflare R2**、**MinIO**、**阿里云 OSS**）定时自动备份、保留份数管理、一键恢复与下载。
- **应用模板商店**：内置 12 款常用自托管应用模板，并支持导入外部 JSON 模板源。

### 安全权限、开发体验与 AI / MCP
- **多用户 RBAC 与安全**：全局角色（`owner` / `admin` / `member`）与项目级权限（`developer` / `viewer`）、RFC 6238 **TOTP 二步验证（2FA）**、个人 API Token（`tp_...`）、AES-256-GCM 密文存储、完整操作审计日志与一键平台热备份快照导出。
- **Web Terminal 交互终端**：内置 `xterm.js` PTY 容器终端，同时支持本机与远端 Agent 节点容器。
- **外部 MCP Server**：内置 Model Context Protocol 服务端（Streamable HTTP `/mcp` 与兼容 SSE `/mcp/sse`），暴露 **37 个 DevOps 工具**与 **5 类实时资源**，可直接接入 Cursor、Claude Desktop、Windsurf、Antigravity 等 AI 客户端。
- **站内 AI 运维助手**：全局 `⌘J` / `Ctrl+J` 唤起，支持 OpenAI、DeepSeek、Gemini、Anthropic Claude、OpenRouter、Ollama，提供持久化多会话、Markdown 渲染、流式输出与工具调用轨迹卡片。
- **中英双语与移动端适配**：内嵌 React 19 + Tailwind CSS v4 + shadcn/ui 控制台，原生支持中文 / English 切换及手机端响应式交互。

---

## 系统架构

```mermaid
flowchart LR
  User["浏览器 / 移动端控制台<br/>(内嵌 React SPA)"] -->|HTTP/SSE/WS| CP
  MCP["外部 MCP 客户端<br/>(Cursor / Claude / Antigravity)"] -->|/mcp · /mcp/sse| CP

  subgraph CP["控制面 Control Plane (TINYPASS_MODE=server)"]
    API["Chi REST + SSE + WS API"]
    Proxy1["内置 Go 反向代理<br/>(certmagic 自动 HTTPS)"]
    DB[("SQLite WAL<br/>或 PostgreSQL")]
    Hub["Agent WebSocket Hub<br/>& 部署任务队列"]
    Mon["三层全栈监控<br/>& 告警引擎"]
    API --- DB
    API --- Hub
    API --- Mon
    API --- Proxy1
  end

  Hub <-->|"加密 WSS 通道<br/>(心跳、监控、部署、终端、Swarm)"| Agent1["远端工作节点 1<br/>(TINYPASS_MODE=agent)<br/>Go 边缘反代 + Docker Swarm"]
  Hub <-->|"加密 WSS 通道"| Agent2["远端工作节点 N<br/>(TINYPASS_MODE=agent)<br/>Go 边缘反代 + Docker Swarm"]
```

---

## 快速开始

### 1. 单机快速部署（Docker Compose）

```bash
git clone https://github.com/ihuayu8/tinyPass.git
cd tinyPass
docker compose -f deploy/docker-compose.yml up -d
```

浏览器访问 `http://<服务器IP>:8080`，按引导创建首个 **Owner** 管理员账号即可开始使用。

> 如需从本地源码构建镜像，可执行 `docker compose -f deploy/docker-compose.yml up -d --build`。

### 2. 使用 `docker run` 启动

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

### 3. 接入远端服务器节点

登录 tinyPass 控制台，进入 **服务器集群（`/nodes`）→ 添加远端服务器**：
- **SSH 一键自动部署**：填写目标主机 SSH 信息，控制面将自动安装并拉起远端 Agent。
- **手动命令部署**：复制界面生成的 `docker run` 命令在目标机执行，或使用 [`deploy/docker-compose.agent.yml`](./deploy/docker-compose.agent.yml)：

```bash
TINYPASS_SERVER_URL=https://panel.example.com \
TINYPASS_NODE_TOKEN=<控制台生成的节点令牌> \
docker compose -f deploy/docker-compose.agent.yml up -d
```

### 4. 仅控制面模式部署（Fly.io 256MB 免费规格）

仓库内置已调优的 [`fly.toml`](./fly.toml)（`1 × shared-cpu-1x`、256MB 内存 + 256MB Swap + 1GB 持久化卷，`TINYPASS_ENABLE_PROXY=false`）。在无本地 Docker 的托管环境下，tinyPass 会自动运行于仅控制面模式并隐藏本机主控，随后接入你的任意远端 VPS 即可统一管理：

```bash
fly launch --copy-config --no-deploy
fly volumes create tinypass_data --size 1 --region nrt
fly deploy
```

### 5. 切换至 PostgreSQL 数据库

默认使用内嵌 SQLite（WAL 模式），零配置即可运行；如需切换为外部 PostgreSQL，只需设置 `TINYPASS_DB_DSN`：

```bash
TINYPASS_DB_DSN="postgres://user:password@postgres:5432/tinypass?sslmode=disable"
```

启动时将自动识别 PostgreSQL 方言并幂等执行表结构迁移。

---

## MCP Server 接入配置

1. 在控制台 **系统设置 → API 令牌**（或 **MCP 与 AI 助手**）创建个人 API Token（`tp_...`）。
2. 在支持 MCP 的客户端中配置 `/mcp`（Streamable HTTP）或 `/mcp/sse`（兼容 SSE）：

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

## 环境变量说明

| 环境变量 | 默认值 | 适用模式 | 说明 |
| :--- | :--- | :--- | :--- |
| `TINYPASS_MODE` | `server` | 通用 | 运行模式：`server`（控制面）或 `agent`（远端工作节点） |
| `TINYPASS_DATA_DIR` | `/var/lib/tinypass` | 通用 | 持久化目录，存放 SQLite 数据库、证书、构建上下文、挂载文件与日志 |
| `TINYPASS_DB_DSN` | *(SQLite)* | Server | 可选 `postgres://...` 或 `sqlite://...` 连接串，默认使用内嵌 SQLite WAL |
| `TINYPASS_PANEL_ADDR` | `:8080` | Server | 控制台 Web UI、REST/SSE/WS 及 MCP 接口监听地址 |
| `TINYPASS_ENABLE_PROXY` | `true` | 通用 | 是否启用内置 Go 反向代理 |
| `TINYPASS_HTTP_ADDR` | `:80` | 通用 | 内置反向代理 HTTP 监听地址（含 ACME HTTP-01 验证） |
| `TINYPASS_HTTPS_ADDR` | `:443` | 通用 | 内置反向代理 HTTPS 监听地址（自动 Let's Encrypt TLS） |
| `TINYPASS_ACME_EMAIL` | *(空)* | 通用 | Let's Encrypt 自动证书联系邮箱 |
| `TINYPASS_ACME_STAGING` | `false` | 通用 | 是否使用 Let's Encrypt Staging 测试环境签发证书 |
| `TINYPASS_SECRET_KEY` | *(自动生成)* | Server | JWT 签名与 AES-256-GCM 加密主密钥（至少 32 字符） |
| `TINYPASS_DOCKER_SOCKET` | `/var/run/docker.sock` | 通用 | Docker Engine Unix Socket 路径 |
| `TINYPASS_NETWORK` | `tinypass-net` | 通用 | 托管 Docker Swarm Overlay 网络名称 |
| `TINYPASS_BUILD_WORKERS` | `1` | Server | 并发部署/构建工作协程数 |
| `TINYPASS_PUBLIC_URL` | *(自动识别)* | Server | 生成远端 Agent 安装命令时使用的控制面公网地址 |
| `TINYPASS_PUBLIC_IP` | *(自动探测)* | 通用 | 覆写当前宿主机公网 IPv4/IPv6（节点手动填写的公网 IP 优先；未设置时自动检查网卡或通过 [ipify](https://www.ipify.org/) 探测） |
| `TINYPASS_AGENT_IMAGE` | `huayu8/tinypass:latest` | Server | 安装、SSH 引导与一键升级远端 Agent 使用的镜像地址 |
| `TINYPASS_NODE_NAME` | *(主机名)* | 通用 | 本机节点显示名称 |
| `TINYPASS_SERVER_URL` | *(必填)* | Agent | 控制面访问地址（如 `https://panel.example.com`） |
| `TINYPASS_NODE_TOKEN` | *(必填)* | Agent | 在控制面生成的节点注册令牌 |

---

## 技术栈与目录结构

- **后端**：Go 1.26（`CGO_ENABLED=0` 静态编译）、`chi/v5`、`coder/websocket`、`certmagic`、`modernc.org/sqlite`、`pgx/v5`、`gopsutil/v4`，自研轻量 Docker Engine / Swarm REST 客户端。
- **前端**：React 19、TypeScript、Vite 6、Tailwind CSS v4、Radix UI / shadcn/ui、Recharts、`xterm.js`、`cmdk`，通过 `//go:embed` 内嵌进单个 Go 可执行文件。

```text
tinyPass/
├── cmd/tinypass/        # 控制面与 Agent 统一启动入口
├── internal/
│   ├── agent/           # 远端 Agent WSS 通道、自更新与指令执行器
│   ├── ai/              # 站内 AI 运维助手与持久化多会话引擎
│   ├── api/             # REST / SSE / WS 接口（节点、Swarm、迁移、监控、备份等）
│   ├── auth/            # JWT 会话、API Token、RBAC 与 TOTP 2FA
│   ├── backup/          # 托管数据库预设、本地/S3 定时备份与恢复
│   ├── config/          # 环境变量配置加载
│   ├── crypto/          # 密码哈希与 AES-256-GCM 密文加解密
│   ├── docker/          # 轻量 Docker Engine / Swarm 客户端、应用迁移与 PTY 终端
│   ├── hub/             # 控制面 <-> 远端 Agent WebSocket 通信中枢
│   ├── mcp/             # Model Context Protocol 服务端（37 工具 + 5 资源）
│   ├── monitor/         # 三层指标采集、多粒度聚合、Uptime 拨测与告警引擎
│   ├── netutil/         # 公网 IP 识别与校验工具
│   ├── proxy/           # 内置 Go 反向代理、certmagic 自动 HTTPS 与 Cloudflare DNS-01
│   ├── queue/           # 有界部署与回滚队列（含 SSE 实时日志广播）
│   ├── sshboot/         # SSH 一键远端 Agent 安装器
│   ├── store/           # SQLite（WAL）/ PostgreSQL 双库持久化与迁移
│   └── templates/       # 内置应用模板商店与外部源解析
├── web/                 # React 19 + Vite + Tailwind v4 前端工程（web/embed.go 内嵌）
├── deploy/              # 多阶段 Dockerfile 与 Docker Compose 部署清单
├── docs/                # 完整架构设计文档（docs/design.md）
└── fly.toml             # Fly.io 仅控制面部署配置
```

---

## 本地开发

**环境要求**：Go 1.26+、Node.js 22+ & pnpm 10、Docker Engine。

```bash
# 终端 1：启动 Go 后端（开发模式使用非特权反代端口 :18080 / :18443）
make dev-api

# 终端 2：启动 Vite 前端热更新开发服务器
make dev-web

# 编译单文件生产二进制（自动构建 web/dist 并内嵌至 bin/tinypass）
make build

# 运行全量单元测试
go test -count=1 ./...

# 本地构建 Docker 镜像
make docker
```

---

## CI/CD（GitHub Actions、Docker Hub 与 Fly.io）

仓库包含两条自动化流水线：
- [`.github/workflows/ci.yml`](./.github/workflows/ci.yml)：在 Push 与 PR 时构建内嵌前端、执行 `go vet` / `go test` 并验证静态 Linux 二进制编译。
- [`.github/workflows/docker-publish.yml`](./.github/workflows/docker-publish.yml)：在推送 `main` 分支、创建版本 Tag（`v*.*.*`）或手动触发时，构建并推送 `linux/amd64` 与 `linux/arm64` 多架构镜像至 Docker Hub；若配置了 `FLY_API_TOKEN`，则随后自动将新镜像部署至 Fly.io。

在 GitHub 仓库 **Settings → Secrets and variables → Actions** 中配置：

| 类型 | 名称 | 是否必填 | 说明 |
| :--- | :--- | :--- | :--- |
| Secret | `DOCKERHUB_USERNAME` | 推送镜像必填 | Docker Hub 用户名 |
| Secret | `DOCKERHUB_TOKEN` | 推送镜像必填 | Docker Hub Personal Access Token（需具备读写权限） |
| Secret | `FLY_API_TOKEN` | 可选 | Fly.io 部署令牌（`flyctl tokens create deploy --app tinypass`） |
| Variable | `DOCKERHUB_IMAGE` | 可选 | 自定义目标镜像仓库名（默认 `<DOCKERHUB_USERNAME>/tinypass`） |
| Variable | `FLY_APP_NAME` | 可选 | 自定义 Fly.io 应用名（默认 `tinypass`） |

---

## 设计文档与开源协议

- 完整架构与设计蓝图见：[docs/design.md](./docs/design.md)
- 本项目基于 **MIT License** 开源。
