<div align="center">

<a href="https://github.com/ihuayu8/tinyPass">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./docs/images/logo-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="./docs/images/logo-light.svg" />
    <img alt="tinyPass" src="./docs/images/logo-dark.svg" width="240" />
  </picture>
</a>

<h3>极轻量级自托管 PaaS 与多服务器 Docker Swarm 容器管理平台</h3>

<p>
  单个约 <code>36 MB</code> 容器即可交付应用、托管数据库与跨地域 Docker Swarm 集群 —<br/>
  内置 Go 反向代理、一键 WireGuard 加密组网、三层全栈监控、ConfigMap 配置中心与 101 工具 MCP / AI 运维助手。<br/>
  <strong>零 Redis / Traefik / Caddy / Prometheus 额外组件依赖。</strong>
</p>

<p>
  <a href="./README.md">English</a> · <strong>简体中文</strong>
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
  <a href="#界面预览">界面预览</a> ·
  <a href="#为什么选择-tinypass">为什么选择 tinyPass？</a> ·
  <a href="#核心特性">核心特性</a> ·
  <a href="#系统架构">系统架构</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#mcp-server-与-ai-运维助手">MCP 与 AI</a> ·
  <a href="#相关文档">相关文档</a>
</p>

<br/>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./docs/images/overview-dark.png" />
  <source media="(prefers-color-scheme: light)" srcset="./docs/images/overview-light.png" />
  <img alt="tinyPass 集群总览控制台" src="./docs/images/overview-dark.png" width="100%" />
</picture>

<sub><em>实时集群总览控制台 — 自动跟随你的 GitHub 深色 / 浅色主题切换预览。</em></sub>

</div>

---

## 为什么选择 tinyPass？

传统自托管 PaaS 平台通常需要同时维护 Traefik、Redis、PostgreSQL、任务队列与 Prometheus 等一众外部组件，业务应用尚未部署便已占用 500 MB–2 GB 内存。

**tinyPass** 选择了一条极简高集成路线：单个静态编译的 Go 可执行文件内嵌 React 19 前端，打包为仅约 `36 MB` 的多架构 Docker 镜像（`linux/amd64`、`linux/arm64`）。同一份镜像即可同时运行**控制面**（空载约 `35–65 MB` 内存）与**远端工作节点 Agent**（空载约 `15–25 MB` 内存）——轻巧到可直接将控制面部署在 **Fly.io 256 MB 免费实例**上，统一纳管全球任意 VPS 集群。

| 对比维度 | tinyPass | 传统多容器 PaaS（如 Dokploy / Coolify） |
| :--- | :--- | :--- |
| **运行开销** | **单容器**（镜像约 `36 MB`，控制面空载约 `40 MB` 内存） | 多容器组合（主程序 + Traefik + DB + Redis/队列，常驻 `500 MB–1.5 GB+`） |
| **反代与自动 HTTPS** | **内置 Go 反向代理**（`certmagic` HTTP-01 + Cloudflare / 阿里云 / 腾讯云 DNS-01） | 依赖外部 Traefik / Caddy 容器 |
| **多节点与跨网组网** | 加密 **WSS 主动回连**（工作节点免开入站管理端口）+ **一键 WireGuard Swarm 加密组网** | SSH 轮询或手动维护 Swarm Overlay 网络 |
| **配置中心** | **K8s 风格 ConfigMap & Secret 中心**（三级作用域、版本 Diff、回滚、Swarm 原生挂载） | 按服务分散维护环境变量与配置文件 |
| **可观测性监控** | **三层内置监控**（主机 + 电信/联通/移动/BGP 四线延迟 + 流量计费配额 + 容器 + L7 反代 + 控制面自监控） | 基础主机/容器指标，或需外接 Prometheus/Grafana |
| **AI 与 MCP 自动化** | **101 个 MCP 工具 + 7 类实时资源**（RBAC 权限过滤与变更确认护栏）+ 站内 **AI 运维助手（`⌘J`）** | 能力有限或未原生内置 MCP Server |
| **仅控制面模式** | **原生支持**（无本地 Docker Socket 时自动适配，可直接跑在 Fly.io 256 MB） | 通常要求控制面宿主机具备本地 Docker 引擎 |
| **数据库依赖** | **零配置内嵌 SQLite（WAL）**，亦可无缝切换外部 **PostgreSQL** | 强依赖外部 PostgreSQL 与 Redis |
| **应用模板生态** | 内置 12 款精选零冗余模板 + 支持导入外部 JSON 模板源 | 庞大的官方内置模板库（300–700+ 款） |

> **适用场景：** 如果你希望以极低资源开销，在小规格 VPS 或跨云多服务器集群上获得生产级的 Docker Swarm 编排、WireGuard 加密 Mesh、自动 HTTPS、三层监控、配置中心与 AI/MCP 自动化能力，tinyPass 正是为此而生。

---

## 界面预览

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="./docs/images/nodes-swarm.png"><img src="./docs/images/nodes-swarm.png" alt="多服务器 Docker Swarm 与 WireGuard 加密组网" width="100%" /></a>
      <p align="center"><strong>Docker Swarm 集群与一键 WireGuard 组网</strong><br/><sub>多节点 Swarm 拓扑管理、跨 NAT/跨云 <code>wg0</code> 加密 Mesh、节点角色升降级、Pause/Drain 维护与双向连通诊断。</sub></p>
    </td>
    <td width="50%" valign="top">
      <a href="./docs/images/service-detail.png"><img src="./docs/images/service-detail.png" alt="Swarm 服务全生命周期与零停机发布" width="100%" /></a>
      <p align="center"><strong>服务全生命周期与零停机发布</strong><br/><sub>WebSocket 实时状态推送、<code>start-first</code> 滚动更新、秒级副本扩缩容、自动 HTTPS 域名、任务日志、在线文件与终端。</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="./docs/images/monitoring-server.png"><img src="./docs/images/monitoring-server.png" alt="服务器深度监控与四线延迟探测" width="100%" /></a>
      <p align="center"><strong>服务器深度监控与四线 / BGP 延迟监测</strong><br/><sub>5 秒 SSE 实时主机指标、并发电信/联通/移动/BGP TCP 延迟与丢包抖动曲线，以及月度流量计费配额统计。</sub></p>
    </td>
    <td width="50%" valign="top">
      <a href="./docs/images/monitoring-l7.png"><img src="./docs/images/monitoring-l7.png" alt="三层可观测性中心与控制面自监控" width="100%" /></a>
      <p align="center"><strong>三层可观测性中心与控制面运行指标</strong><br/><sub>统一聚合服务器、服务容器、L7 边缘反代（RPS/P95/5xx）以及 Go 控制面自身内存与 GC 运行态（约 <code>43 MB</code> RSS）。</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="./docs/images/configmaps.png"><img src="./docs/images/configmaps.png" alt="K8s 风格 ConfigMap 与 Secret 配置中心" width="100%" /></a>
      <p align="center"><strong>K8s 风格 ConfigMap &amp; Secret 配置中心</strong><br/><sub>支持全局/项目/环境三级作用域、AES-256-GCM 密文存储、不可变锁、历史版本 Diff 回滚、漂移感知与一键批量滚动发布。</sub></p>
    </td>
    <td width="50%" valign="top">
      <a href="./docs/images/ai-copilot.png"><img src="./docs/images/ai-copilot.png" alt="站内 AI 运维助手与 101 工具 MCP" width="100%" /></a>
      <p align="center"><strong>站内 AI 运维助手（<code>⌘J</code>）与 101 工具 MCP</strong><br/><sub>按时间轴展示工具调用轨迹与耗时，支持图片/日志附件上传、全平台故障巡检、WireGuard 校验与结构化排障建议。</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="./docs/images/templates.png"><img src="./docs/images/templates.png" alt="一键自托管应用模板商店" width="100%" /></a>
      <p align="center"><strong>一键自托管应用模板商店</strong><br/><sub>内置 12 款常用零冗余自托管模板（Uptime Kuma、Gitea、MinIO、Memos、n8n、Grafana、Umami 等），支持导入外部 JSON 模板源。</sub></p>
    </td>
    <td width="50%" valign="top">
      <a href="./docs/images/overview-light.png"><img src="./docs/images/overview-light.png" alt="浅色模式控制台界面" width="100%" /></a>
      <p align="center"><strong>深浅双主题、中英双语与移动端适配</strong><br/><sub>支持一键切换 Dark/Light 主题、中/英文界面、<code>⌘K</code> 全局命令面板与响应式手机端操作体验。</sub></p>
    </td>
  </tr>
</table>

---

## 核心特性

### 容器交付、多环境隔离与 Docker Swarm 编排
- **多种部署来源**：支持从 **Git 仓库**（Dockerfile 或 Nixpacks）、**容器镜像**（公有/私有仓库）以及 **Docker Compose 栈**（在线 YAML 或 Git Compose）部署为受管 **Docker Swarm Service**（`docker service`）或 Compose 服务。
- **零停机发布与跨环境晋级**：支持 `start-first` / `stop-first` 滚动更新、结构化可信发布阶段追踪（`prepare → build → deploy → healthcheck → route → completed`）、失败自动回滚、回滚变更字段预览、基于不可变镜像 Digest 的**跨环境发布晋级**以及 `0`–`50` 实时副本扩缩容。
- **多环境管理与安全克隆**：每个项目支持 `production` / `staging` / `dev` 等多环境；克隆环境时自动重新生成托管数据库凭据、隔离命名卷、重置敏感字面量，并支持显式授权跨环境服务共享引用。
- **完整运行时能力**：支持命名卷、宿主机绑定挂载、BuildKit 构建密钥挂载、端口发布（`ingress` / `host`）、CPU/内存限额与预留、Swarm 调度约束与偏好、GitHub/GitLab/Gitea Webhook 自动触发、**容器在线文件管理器**、**`xterm.js` Web 交互终端**及**业务定时任务 Cron Jobs**（容器内 `exec` 或一次性独立容器模式）。

### 多服务器集群、Docker Swarm 与一键 WireGuard 加密组网
- **统一镜像双模式**：通过 `TINYPASS_MODE=server|agent` 运行控制面与远端节点，远端节点通过加密 WSS 主动回连控制面，无需在工作节点暴露管理入站端口，天然穿透 NAT 与防火墙。
- **一键 WireGuard 加密 Mesh 组网**：自动检测云厂商 1:1 NAT 环境下的 VXLAN 跨节点通信故障，一键在集群节点间拉起全互联 `wg0` WireGuard 隧道，内置 **MTU 自动探测调优**、Swarm 网段重叠检查、**开机先于 Docker 启动的持久化单元**、Peer 握手/ICMP 延迟校验以及 Swarm 通告 IP 无缝切换。
- **全生命周期节点与集群运维**：支持 **SSH 一键自动安装 Agent**（凭据仅用于当次引导绝不落盘）、Agent 令牌轮换、WebSocket Ping 延迟探测、Swarm 双向连通与服务端口故障诊断（`2377` / `7946` / Overlay / 发布端口）、Swarm 成员调度管理（`active` / `pause` / `drain`、角色升降级、节点标签）、集群 **Agent 批量滚动升级**（含流式拉取日志）、Docker 镜像/卷/网络资源浏览以及**全集群定时自动 Prune 清理**。
- **仅控制面模式自动适配**：控制面无本地 Docker Socket 时（如部署在 Fly.io 256 MB）自动隐藏不可用的本机主控，专注纳管远端 VPS 集群。

### K8s 风格 ConfigMap & Secret 配置中心
- **三级作用域集中管控**：统一管理全局（`global`）、项目级（`project`）与环境级（`environment`）配置文件及 AES-256-GCM 加密 Secret。
- **Swarm 原生安全分发**：支持以只读文件（`file`）、环境变量批量注入（`env_from`）或 BuildKit 构建密钥（`build_secret`）三种方式绑定至服务。
- **版本化、Diff 与漂移治理**：每次修改均生成历史修订版本，支持逐行 Diff 对比、一键版本回滚、不可变锁定（Immutable）、变更自动触发重载、陈旧服务漂移标记与一键批量滚动发布。

### 内置 Go 反向代理与自动 HTTPS
- **零外部网关依赖**：控制面与远端工作节点均内置高性能 Go `httputil.ReverseProxy`，支持路由毫秒级原子热更新、HTTP/2、WebSocket 与 SSE 完整透传。
- **自动签发与多厂商通配符证书（`certmagic`）**：开箱支持 Let's Encrypt HTTP-01 自动证书，以及基于 **Cloudflare**、**阿里云 DNS**、**腾讯云 DNSPod** 的 DNS-01 通配符证书（`*.example.com`），亦支持上传自定义 PEM 证书。
- **边缘防护与流量治理**：绑定域名时支持前置 DNS A/AAAA 校验、公网 IPv4/IPv6 自动探测、Basic Auth 鉴权、自定义响应头、IP 黑白名单、单域名限流（RPS）与 HTTP 重定向规则。

### 三层全栈可观测性与多渠道告警
- **服务器层监控**：5 秒实时 SSE 推送 + 多粒度历史聚合（`15m`–`30d`，`1m`/`5m`/`1h` 下采样，支持配置 1–90 天保留），覆盖 CPU 细分（`User`/`Sys`/`IOWait`）、Load 负载、内存/Swap、磁盘 I/O、网络吞吐，以及**电信/联通/移动/BGP 四线并发延迟与丢包抖动监控**、**月度计费周期流量配额与按小时/按天流量统计**。
- **容器与服务层监控**：非阻塞 `one-shot` 毫秒级采集，自动聚合多副本 Swarm 服务指标，内置 Docker Events 实时监听（`OOM` / 异常退出 `die` / `unhealthy` 即时触发告警）。
- **应用层（L7）与控制面自监控**：反代原生采集 RPS、2xx/3xx/4xx/5xx 状态码分布、P50/P95/P99 延迟分位、主动 HTTP Uptime 拨测、TLS 证书到期监测、慢请求/5xx 采样，并提供控制面 Go 运行时自监控（RSS、Heap、GC、Goroutines、连接池）。
- **8 大告警通知渠道**：支持推送至 **飞书、钉钉、企业微信、Slack、Discord、Telegram、邮件（SMTP）** 与通用 **Webhook**。

### 一键宿主机应用迁移
- **存量容器一键纳管**：扫描任意受管宿主机或整个 Swarm 集群中尚未纳管的 `docker run` 单容器、`docker compose` 项目与原生 `docker service`。
- **统一迁移与安全切换**：完整保留既有命名卷、绑定目录、端口映射、环境变量与启动命令（兼容无 `/bin/sh` 的 distroless/scratch 镜像），多服务 Compose 自动创建独立栈级 Overlay 网络（`tp-stack-<project>`）维持原有服务内网 DNS 互通。默认仅停止并保留原容器，避免误删数据。

### 托管数据库、S3 备份与灾备恢复
- **托管数据库**：一键部署 **PostgreSQL**、**MySQL**、**MariaDB**、**Redis** 与 **MongoDB**。
- **定时备份与验证恢复**：支持本地及 S3 兼容存储（**AWS S3**、**Cloudflare R2**、**MinIO**、**阿里云 OSS**）定时逻辑备份与持久化卷 `tar.gz` 备份（含 SigV4 分片重试与保留策略），支持安全恢复到全新隔离空实例。
- **控制面全量灾备**：支持控制面定时/手动全量快照（SQLite 快照或 `pg_dump`、主加密密钥、Compose 栈、可选证书），并提供离线校验与恢复命令（`tinypass inspect-platform` / `tinypass restore-platform`）。详见 [docs/backup-recovery.md](./docs/backup-recovery.md)。

### 安全权限、101 工具 MCP 与站内 AI 运维助手
- **多用户 RBAC 与细粒度权限**：全局角色（`owner` / `admin` / `member`）与项目角色（`developer` / `viewer`）、RFC 6238 **TOTP 二步验证（2FA）**、AES-256-GCM 密文存储、可筛选导出的全量**操作审计日志**，以及**服务级细粒度 Scoped CI/API 令牌**（独立控制 `inspect`、`deploy`、`logs`、`secrets`、`terminal`、`change`、`delete` 权限）。
- **外部 MCP Server（101 工具 · 7 类资源）**：内置 Model Context Protocol 服务端（Streamable HTTP `/mcp` 与兼容 SSE `/mcp/sse`），按角色与令牌范围过滤工具，并对所有变更类操作强制执行 `confirm_change: true` 护栏，可直接接入 Cursor、Claude Desktop、Windsurf、Antigravity 等 AI 客户端。
- **站内 AI 运维助手（`⌘J` / `Ctrl+J`）**：全局上下文感知流式助手，支持 **OpenAI、DeepSeek、Gemini、Anthropic Claude、OpenRouter、Ollama**，提供持久化多会话、按时间轴呈现的工具调用轨迹卡片及图片/日志附件解析。

---

## 系统架构

```mermaid
flowchart LR
  User["浏览器 / 移动端控制台<br/>(内嵌 React 19 SPA)"] -->|HTTP · SSE · WS| CP
  MCP["外部 MCP 客户端<br/>(Cursor / Claude / Antigravity)"] -->|/mcp · /mcp/sse<br/>101 工具 · 7 资源| CP

  subgraph CP["控制面 Control Plane (TINYPASS_MODE=server · ~40 MB 内存)"]
    API["Chi REST + SSE + WS API<br/>RBAC · Scoped 令牌 · 审计"]
    AI["AI 运维助手 &amp;<br/>MCP 引擎"]
    Proxy1["内置 Go 反向代理<br/>(certmagic 自动 HTTPS / DNS-01)"]
    DB[("SQLite WAL<br/>或 PostgreSQL")]
    Hub["Agent WSS 中枢 &amp;<br/>串行部署队列"]
    Mon["三层监控、四线延迟<br/>与多渠道告警引擎"]
    API --- DB
    API --- AI
    API --- Hub
    API --- Mon
    API --- Proxy1
  end

  Hub <-->|"加密出站 WSS 通道<br/>(心跳、监控、部署、终端、Swarm、WireGuard)"| Agent1["远端工作 / 管理节点 1<br/>(TINYPASS_MODE=agent · ~20 MB 内存)<br/>Go 边缘反代 + Docker Swarm"]
  Hub <-->|"加密出站 WSS 通道"| Agent2["远端工作节点 N<br/>(TINYPASS_MODE=agent · ~20 MB 内存)<br/>Go 边缘反代 + Docker Swarm"]
  Agent1 <-.->|"可选一键<br/>WireGuard 加密 Mesh (wg0)"| Agent2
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

### 2. 使用 `docker run` 一键启动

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
- **SSH 一键自动部署**：填写目标主机 SSH 信息（凭据仅用于本次引导，绝不落盘存储），控制面自动安装并连接 Agent，可选自动初始化 Swarm（公网 / 内网 / 跳过）。
- **手动命令部署**：复制界面生成的 `docker run` 命令在目标机执行，或使用 [`deploy/docker-compose.agent.yml`](./deploy/docker-compose.agent.yml)：

```bash
TINYPASS_SERVER_URL=https://panel.example.com \
TINYPASS_NODE_TOKEN=<控制台生成的节点令牌> \
docker compose -f deploy/docker-compose.agent.yml up -d
```

### 4. 仅控制面模式部署（Fly.io 256 MB 免费规格）

仓库内置已调优的 [`fly.toml`](./fly.toml)（`1 × shared-cpu-1x`、256 MB 内存 + 256 MB Swap + 1 GB 持久化卷，`TINYPASS_ENABLE_PROXY=false`）。在无本地 Docker 的云托管环境下，tinyPass 会自动运行于仅控制面模式并隐藏本机主控，随后接入你的任意远端 VPS 集群即可统一管理：

```bash
fly launch --copy-config --no-deploy
fly volumes create tinypass_data --size 1 --region nrt
fly deploy
```

### 5. 切换至 PostgreSQL 数据库

默认使用内嵌 SQLite（WAL 模式），零配置即可稳定运行；如需切换为外部 PostgreSQL，只需设置 `TINYPASS_DB_DSN`：

```bash
TINYPASS_DB_DSN="postgres://user:password@postgres:5432/tinypass?sslmode=disable"
```

启动时将自动识别 PostgreSQL 方言并幂等执行表结构迁移。

---

## MCP Server 与 AI 运维助手

tinyPass 内置生产级 **Model Context Protocol（MCP）** 服务端，完整暴露 **[101 个 DevOps 工具与 7 类实时资源](./docs/mcp-capabilities.md)**，涵盖全平台巡检、Swarm 与 WireGuard 网络诊断、应用发布与回滚、ConfigMap/Secret 管理、Cron 定时任务、备份恢复、监控告警与审计查询。

1. 在控制台 **系统设置 → API 令牌**（或 **MCP 与 AI 助手**）创建个人 API Token（`tp_...`；支持细粒度 Scoped 令牌限制服务与权限，且所有变更类 MCP 工具均强制校验 `confirm_change: true`）。
2. 在 Cursor、Claude Desktop、Windsurf 或 Antigravity 中配置 `/mcp`（Streamable HTTP）或 `/mcp/sse`（兼容 SSE）：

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

> 也可以直接在控制台任意页面按下 **`⌘J` / `Ctrl+J`** 唤起**站内 AI 运维助手**，与外部 MCP 共享同一套基于 RBAC 过滤的工具引擎。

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
| `TINYPASS_SWARM_MODE` | *(空)* | Agent | 可选 `public` 或 `private`，控制 Agent 首次启动时是否自动初始化 Swarm |

---

## 本地开发与目录结构

**环境要求**：Go 1.26+、Node.js 22+ & pnpm 10+、Docker Engine。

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

<details>
<summary><strong>技术栈与目录结构</strong></summary>

- **后端**：Go 1.26（`CGO_ENABLED=0` 静态编译）、`chi/v5`、`coder/websocket`、`certmagic`、`modernc.org/sqlite`、`pgx/v5`、`gopsutil/v4`，自研轻量 Docker Engine / Swarm REST 客户端。
- **前端**：React 19、TypeScript、Vite 6、Tailwind CSS v4、Radix UI / shadcn/ui、Recharts、`xterm.js`、`cmdk`，通过 `//go:embed` 内嵌进单个 Go 可执行文件。

```text
tinyPass/
├── cmd/tinypass/        # 控制面、Agent 与平台备份恢复统一入口
├── internal/
│   ├── agent/           # 远端 Agent WSS 通道、自更新、WireGuard 与指令执行器
│   ├── ai/              # 站内 AI 运维助手与持久化时间轴多会话引擎
│   ├── api/             # REST / SSE / WS 接口（节点、Swarm、配置中心、迁移、监控等）
│   ├── auth/            # JWT 会话、Scoped API 令牌、RBAC 与 TOTP 2FA
│   ├── backup/          # 托管数据库预设、数据卷备份、S3 SigV4 与控制面全量快照
│   ├── config/          # 环境变量配置加载
│   ├── crypto/          # 密码哈希与 AES-256-GCM 密文加解密
│   ├── docker/          # 轻量 Docker Engine / Swarm 客户端、应用迁移与 PTY 终端
│   ├── hub/             # 控制面 <-> 远端 Agent WebSocket 通信中枢与 RPC 协议
│   ├── mcp/             # Model Context Protocol 服务端（101 工具 + 7 资源）
│   ├── monitor/         # 三层指标采集、四线延迟探测、流量配额与告警引擎
│   ├── netutil/         # 公网 IP 识别与网络工具
│   ├── notify/          # 多渠道告警分发（飞书、钉钉、企业微信、Slack、Telegram 等）
│   ├── proxy/           # 内置 Go 反向代理、certmagic 自动 HTTPS 与多云 DNS-01
│   ├── queue/           # 串行化部署与回滚队列（含 SSE 实时日志广播）
│   ├── sshboot/         # SSH 一键远端 Agent 安装器
│   ├── store/           # SQLite（WAL）/ PostgreSQL 双库持久化、安全护栏与迁移
│   └── templates/       # 精选应用模板商店与外部 JSON 源加载器
├── web/                 # React 19 + Vite + Tailwind v4 前端工程（web/embed.go 内嵌）
├── deploy/              # 多阶段 Dockerfile（约 36 MB）与 Docker Compose 部署清单
├── docs/                # 架构设计、MCP 能力清单、备份恢复与支持边界文档及展示图
└── fly.toml             # Fly.io 256 MB 仅控制面部署配置
```

</details>

<details>
<summary><strong>CI/CD（GitHub Actions、Docker Hub 与 Fly.io）</strong></summary>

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

</details>

---

## 相关文档

- [系统架构与设计蓝图](./docs/design.md)
- [MCP 能力清单（101 工具 · 7 资源）](./docs/mcp-capabilities.md)
- [部署安全、Scoped 令牌与支持边界](./docs/p0-p1-support.md)
- [控制面与业务数据库备份恢复指南](./docs/backup-recovery.md)

---

## 参与贡献与开源协议

欢迎提交 Issue、功能建议与 Pull Request！如果 tinyPass 对你有帮助，欢迎在 GitHub 点一个 ⭐ Star 支持。

本项目基于 **MIT License** 开源。
