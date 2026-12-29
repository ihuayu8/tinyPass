# tinyPass 极轻量级多容器/应用管理平台 — 设计方案（v2.0）

## 1. 项目定位与核心目标

**tinyPass** 是一款参考 Dokploy 核心体验、面向开发者与中小团队的**极轻量级自托管 PaaS 与多服务器容器管理平台**。

本方案在保持单容器极简交付与超低内存占用的前提下，原生支持**多用户权限协同**、**多服务器集群纳管**、**内置 Go 反向代理与自动 HTTPS**、**服务器/容器/应用三层全栈监控**，并坚持 **shadcn/ui + 现代开发者工具美学** 的顶级界面水准。

### 1.1 核心架构指标

| 指标项 | 设计目标 | 实现关键 |
| :--- | :--- | :--- |
| **交付形态** | **单个 Docker 镜像**（`< 35MB`） | 静态编译 Go 二进制 + 内嵌 React SPA + Docker Compose CLI |
| **控制面空载内存** | **35–65 MB RAM**（SQLite 模式） | 零 Node/Redis/Traefik/Prometheus 运行时依赖 |
| **远端节点内存** | **15–25 MB RAM**（Agent 模式） | 复用同一镜像以 `agent` 模式启动，零数据库依赖 |
| **数据库支持** | **SQLite（默认）+ PostgreSQL（可选）** | 统一 DAO/ORM 抽象 + 方言兼容迁移，单机零配置，多节点/高并发可无缝切 PG |
| **网关与证书** | **内置 Go 反向代理 + 自动 HTTPS** | `httputil.ReverseProxy` + `certmagic`（Let's Encrypt），路由毫秒级热更新 |
| **监控能力** | **服务器 + 容器 + 应用三层监控** | `/proc` 宿主机采集 + Docker Stats + 反代原生 L7 埋点 + 主动 Uptime 拨测 |
| **安全与协同** | **多用户 RBAC + 多服务器隔离** | 全局角色 + 项目级权限 + AES-256-GCM 密文存储 + 操作审计 |

---

## 2. 技术栈与双数据库架构

### 2.1 技术选型清单

| 层级 | 选型 | 说明 |
| :--- | :--- | :--- |
| **后端语言** | **Go 1.23+** | 原生对接 Docker Engine SDK，低内存高并发，天然契合反代、流式日志、PTY 终端与指标采集。 |
| **Web 与实时通信** | `chi`（或标准库 `net/http`）+ SSE + `coder/websocket` | 轻量无魔法，REST 管理接口 + SSE 单向日志/监控流 + WebSocket 双向终端与 Agent 通道。 |
| **数据访问与双库** | **`uptrace/bun`**（或 GORM）+ `modernc.org/sqlite` + `jackc/pgx/v5` | 纯 Go SQLite（`CGO_ENABLED=0`，开启 WAL）与高性能 PG 驱动共存；`goose` 管理版本化迁移。 |
| **内置反代与 TLS** | `net/http/httputil` + `caddyserver/certmagic` | 全自动 ACME（HTTP-01 / TLS-ALPN-01 / 可扩展 DNS-01）、HTTP/2、WebSocket、SSE 完整透传。 |
| **容器运行时** | Docker Engine SDK（`docker/client`）+ `docker compose` CLI | 单容器直走 Docker API，多容器编排原生兼容 `docker-compose.yml`。 |
| **前端框架** | **React 19 + TypeScript + Vite + Tailwind CSS v4 + shadcn/ui** | 编译产物通过 Go `//go:embed` 内嵌，零运行时开销；采用 TanStack Query + Zustand 管理状态。 |
| **前端专业组件** | **CodeMirror 6**（YAML/Env 编辑）、**xterm.js**（终端）、**Recharts / uPlot**（监控图表）、**cmdk**（全局命令面板） | 在保证顶级视觉与交互的前提下严控前端包体积。 |

### 2.2 SQLite 与 PostgreSQL 双库兼容设计

通过单一环境变量 `TINYPASS_DB_DSN` 自动识别驱动：
- 默认（未配置或 `sqlite:///var/lib/tinypass/tinypass.db`）：自动初始化 SQLite，开启 `PRAGMA journal_mode=WAL`、`synchronous=NORMAL`、`foreign_keys=ON`、`busy_timeout=5000`，同时在应用层对写操作做单写连接池收敛（`MaxOpenConns(1)` 用于写、`MaxOpenConns(4)` 用于读），彻底杜绝 `SQLITE_BUSY`。
- 生产/多团队高并发模式（`postgres://user:pass@host:5432/tinypass`）：直接切换至 `pgx/v5` 连接池。

**双库工程约束**（避免后期维护分裂）：
1. 主键统一采用应用层生成的 **ULID / UUIDv7**（有序、无自增序列差异、方便分布式与跨库迁移）。
2. 时间字段统一存储 **UTC 毫秒/秒级整型时间戳或标准 `TIMESTAMPTZ/TEXT(RFC3339)`**；JSON 结构统一经由封装类型序列化。
3. 迁移脚本分为通用标准 SQL 与极少量方言差异目录（`migrations/sqlite/`、`migrations/postgres/`），并在 CI 中双库同时跑集成测试。

---

## 3. 系统总体架构与多服务器模型

### 3.1 统一单镜像双模式架构（Server + Agent）

为了让**多服务器管理、分布式反向代理、低延迟日志/终端和高精度三层监控**同时做到极轻量，tinyPass 采用 **单镜像双模式设计**：

- **控制面模式（`TINYPASS_MODE=server`，默认）**：运行完整平台（Web UI、API、数据库、调度器、告警引擎），同时**进程内直接托管本地节点能力**（零额外网络跳数）。
- **工作节点模式（`TINYPASS_MODE=agent`）**：部署在远端服务器上的同一个轻量容器（仅占 **15–25MB RAM**），无需数据库、无需面板、无需 Traefik。它主动与主控端建立**加密双向长连接（WSS + Token/mTLS 鉴权）**，具备四大本地能力：
  1. **本地 Docker 操控与构建**：直连远端宿主机 `/var/run/docker.sock`，构建、部署、流式日志与 PTY 终端全部在远端本地完成，无跨网拉取卡顿。
  2. **边缘反向代理与自动 HTTPS**：接收主控端实时下发的路由表，直接在远端节点的 `80/443` 端口提供反向代理与自动 HTTPS（域名可直接解析到该远端服务器 IP）。
  3. **三层指标采集**：本地高效采集宿主机 `/proc`、Docker ContainerStats 与本节点反代 L7 应用指标，压缩批量推送给主控端。
  4. **穿透友好**：因为由 Agent 主动出站连向主控端，即使远端节点位于内网、NAT 后或未开放 SSH 端口也可稳定纳管；同时 UI 提供 **一键 SSH 引导安装** 或 **一行 Docker 命令接入** 两种添加节点方式。

```mermaid
flowchart TB
    User["多用户 Web UI / API / Git Webhook"]

    subgraph Master["主控节点 - tinyPass 单容器 (server 模式, 35-65MB)"]
        UI["内嵌 React + shadcn/ui SPA"]
        API["API 网关 (RBAC / Audit / SSE / WS)"]
        Hub["多节点调度中枢 (Agent Hub / WSS)"]
        LocalProxy["本地 Go 反代 + 自动 HTTPS + L7 埋点"]
        LocalDocker["本地节点执行器 (In-Process)"]
        MonEngine["三层监控聚合与告警引擎"]
        DB["SQLite WAL (默认) / PostgreSQL (可选)"]
    end

    subgraph LocalHost["主控宿主机 Docker Engine"]
        LApps["本地业务容器 / Compose 栈"]
    end

    subgraph RemoteNode["远端服务器 N - tinyPass 同镜像 (agent 模式, 15-25MB)"]
        AgentCore["Agent 守护核心 (Docker 执行 / 日志 / PTY)"]
        EdgeProxy["边缘 Go 反代 + 自动 HTTPS + L7 埋点"]
        EdgeCollector["本地采集器 (/proc + ContainerStats + Probe)"]
    end

    subgraph RemoteHost["远端宿主机 Docker Engine"]
        RApps["远端业务容器 / Compose 栈"]
    end

    User -->|"管理流量"| API
    User -->|"主控域名 80/443"| LocalProxy
    User -->|"远端域名 80/443"| EdgeProxy
    API --> UI
    API --> Hub
    API --> DB
    LocalProxy --> LApps
    LocalProxy -->|"L7 指标"| MonEngine
    LocalDocker --> LApps
    LocalDocker -->|"宿主/容器指标"| MonEngine
    Hub <-->|"WSS 加密长连接 (指令 / 路由下发 / 指标回传 / 日志与终端复用)"| AgentCore
    AgentCore --> EdgeProxy
    AgentCore --> EdgeCollector
    AgentCore --> RApps
    EdgeProxy --> RApps
    EdgeProxy -->|"L7 指标"| EdgeCollector
    EdgeCollector -->|"压缩指标批上报"| Hub
    Hub --> MonEngine
    MonEngine --> DB
```

---

## 4. 核心功能模块详细设计

### 4.1 多用户与 RBAC 权限体系

采用**清晰且不繁琐的两级权限模型**（全局角色 + 项目级成员授权），兼顾安全隔离与中小团队易用性：

| 角色 | 作用域 | 核心权限 |
| :--- | :--- | :--- |
| **Owner** | 全局 | 全部权限，包含系统配置、删除集群节点、管理所有用户、查看全部审计日志。 |
| **Admin** | 全局 | 管理服务器节点、创建项目、管理普通用户、配置全局告警与镜像仓库。 |
| **Member（Developer）** | 项目级授权 | 仅可见被授权的项目与关联节点状态；可在授权项目内部署服务、修改配置、查看日志与监控、进入容器终端。 |
| **Viewer** | 项目级授权 | 只读权限：查看授权项目的运行状态、部署记录、监控仪表盘与只读日志，禁止修改配置与进入终端。 |

**安全基线**：
- 密码哈希采用 `Argon2id`；登录会话采用 `HttpOnly + Secure + SameSite=Lax` Cookie（Refresh/Access 双令牌机制），支持用户主动踢出其他活跃会话。
- 支持用户级 / 项目级 **API Token**（可设定过期时间与权限范围，供 CI/CD 使用）。
- 敏感字段（环境变量密文、Git Token、私有库密码、SSH 私钥、告警 Webhook URL）在落库前经主密钥（`TINYPASS_SECRET_KEY`）**AES-256-GCM** 加密。
- 关键操作（登录、建删节点、部署、修改密钥、打开终端、变更权限）自动写入 **Audit Log（审计日志）**。

### 4.2 多服务器管理（Node Lifecycle）

- **节点接入方式**：
  1. **Token 一键命令接入（推荐）**：在控制台点击“添加服务器”，生成一次性注册 Token 与安装命令（`docker run ... tinypass:latest`），在目标机器执行后 5 秒内自动上线。
  2. **SSH 自动部署接入**：在控制台输入目标服务器 IP 与 SSH 私钥，由主控端远程校验 Docker 环境并自动拉起 `tinypass-agent` 容器（私钥可选择仅用于引导而不持久化存储）。
- **节点状态与治理**：
  - 实时展示各节点在线状态（Online / Degraded / Offline）、Agent 版本、Docker 版本、网络延迟与资源水位。
  - 支持给节点打标签（如 `hk-edge`、`gpu`、`production`），创建服务时自由选择目标部署节点。
  - 支持控制面一键触发远端节点 `Docker System Prune`（清理悬空镜像与构建缓存）与 Agent 热升级。

### 4.3 应用部署、编排与零停机发布

沿用清晰的三层组织结构：**Project（项目） -> Environment（环境，默认 `production`） -> Service（服务）**。

- **Phase 1 聚焦核心服务类型**：
  1. **App（单容器应用）**：
     - **Image 模式**：直拉 Docker Hub / GHCR / 私有仓库镜像，低配机器零构建压力。
     - **Git + Dockerfile 模式**：绑定 GitHub / GitLab / Gitea 或通用 Git 仓库（支持 PAT / SSH Key），通过 BuildKit 构建镜像，支持自定义 Context、Dockerfile 路径与 `build-args`。
  2. **Compose（多容器编排栈）**：
     - 在线 CodeMirror YAML 编辑器（带语法高亮与 `.env` 注入）或绑定 Git 仓库中的 `docker-compose.yml`。
     - 自动解析栈内各子服务，支持在 UI 中分别查看子容器状态、监控、实时日志、并为指定子服务端口绑定域名。
- **零停机滚动发布（Phase 2 闭环强化，Phase 1 先提供标准重建与健康检查基础）**：

```mermaid
sequenceDiagram
    participant User as "用户 / Webhook"
    participant Master as "主控节点队列"
    participant Node as "目标节点 (Local / Agent)"
    participant Docker as "Docker Engine"
    participant Proxy as "节点 Go 反代"

    User->>Master: 触发部署 (记录 Deployment)
    Master->>Node: 下发构建与发布任务 (带构建并发锁)
    Node->>Docker: 拉取镜像或 BuildKit 构建新版本 tag:vN
    Node-->>Master: 实时流式回传构建日志 (落盘 + SSE 推送)
    Node->>Docker: 启动新容器 (加入 tinypass-net)
    loop 健康探活
        Node->>Docker: 执行 HTTP / TCP Healthcheck
        Docker-->>Node: 返回健康结果
    end
    alt 健康检查通过
        Node->>Proxy: 原子更新内存路由表指向新容器
        Node->>Docker: 优雅停止旧容器 (SIGTERM) 并清理
        Node-->>Master: 上报成功 (保存可回滚版本镜像)
    else 健康检查失败
        Node->>Docker: 清理失败的新容器 (旧容器流量无损)
        Node-->>Master: 上报失败并触发部署告警
    end
```

### 4.4 内置 Go 反向代理与自动 HTTPS

- **路由引擎**：
  - 每个节点（主控本地与各远端 Agent）内置高性能 Go Reverse Proxy，监听 `:80` 与 `:443`。
  - 使用 `atomic.Pointer[RouteTable]` 存储编译后的路由快照（支持精确域名、路径前缀、端口目标、强制 HTTPS、Basic Auth、自定义请求头、请求体大小限制），主控端变更域名配置后通过长连接秒级同步到对应节点并原子生效，**不中断正在进行的请求与 WebSocket**。
  - 完整支持 HTTP/2、gRPC、WebSocket（Upgrade）与 SSE（禁用响应缓冲 `FlushInterval: -1`）。
- **自动 HTTPS（CertMagic）**：
  - 绑定域名并开启 HTTPS 后自动通过 Let's Encrypt（HTTP-01 / TLS-ALPN-01）申请证书，并在到期前 30 天自动静默续期。
  - 支持用户上传自定义证书（BYOC）与 Phase 3 扩展 DNS-01（Cloudflare / 阿里云 DNS 等实现泛域名证书）。
- **L7 应用监控原生集成**：
  - 反代请求链路中嵌入极轻量的零分配中间件，直接采集每个域名/服务的实时 QPS、状态码、耗时直方图与带宽，无需在业务代码里接入任何 SDK。

---

## 5. 三层全栈监控与告警体系（核心特色）

tinyPass 将**服务器监控、容器监控、应用监控**深度打通，在一套极轻量存储中实现从“机器 -> 容器 -> HTTP 接口”的端到端排障闭环。

### 5.1 三层监控指标矩阵

| 监控层级 | 采集来源 | 核心监控指标 | 典型排障价值 |
| :--- | :--- | :--- | :--- |
| **1. 服务器监控（Host）** | 宿主机 `/proc`、`sysfs`、`statfs`（轻量 Go 原生读取，如 `gopsutil`） | CPU 总量与分项（User / Sys / IOWait）、Load（1/5/15m）；内存（Used / Available / Cache / Swap）；各挂载盘空间与 Inode、磁盘吞吐（MB/s）与 IOPS；网卡实时上下行速率（Rx/Tx）与 TCP 状态；系统 Uptime、Docker 镜像/卷/缓存占用 | 定位宿主机负载瓶颈、磁盘将满、网络打满、OOM 风险与僵尸缓存清理 |
| **2. 容器监控（Container）** | Docker `ContainerStats` + `Docker Events`（覆盖托管服务与可选查看宿主机其他容器） | CPU 使用率（归一化 & 相对 Limit 占比）；内存用量 vs Memory Limit（Working Set 与 Cache 分离）；容器网络 Rx/Tx 速率；Block I/O；PID 进程数；重启次数、OOMKilled 标记、Healthcheck 状态变化轨迹 | 快速识别单容器内存泄漏、CPU 跑满、反复 CrashLoop 与资源配额不合理 |
| **3. 应用监控（Application）** | **内置 Go 反代实时统计** + **主动 Uptime 拨测器** | **流量黄金指标**：实时 RPS/QPS、状态码分布（2xx/3xx/4xx/5xx）、错误率（%）、响应延迟分位（Avg / P50 / P95 / P99）、实时活跃连接数、进出口带宽；**可用性**：HTTP/TCP 定时探活、24h/7d/30d SLA 可用率与状态条、TLS 证书剩余有效天数；**异常诊断**：最近 N 条 5xx 错误与慢请求（如 `> 1s`）轻量采样（Method/Path/Status/Latency/Time） | 零代码侵入看清业务 QPS、接口变慢、5xx 突发与证书过期风险 |

### 5.2 极轻量采集、传输与三级降采样架构

为了确保完善监控不会反噬机器内存和磁盘，采用 **内存环形缓冲 + 三级降采样** 机制：

```mermaid
flowchart LR
    subgraph Collectors["节点本地轻量采集 (5s 周期)"]
        C1["Host /proc 采集"]
        C2["Docker Stats & Events"]
        C3["Go 反代 L7 原子计数器与延迟直方图"]
        C4["HTTP/TCP Uptime 主动探针"]
    end

    subgraph Mem["控制面实时层 (内存零落盘)"]
        Ring["内存 Ring Buffer (保留最近 1 小时 5s 级点位)"]
        SSE["SSE 实时推送至浏览器仪表盘"]
        Alert["实时告警评估器 (阈值 / 突发 / 事件)"]
    end

    subgraph Persist["持久化降采样层 (SQLite / PostgreSQL)"]
        M1["1 分钟聚合表 (保留 24 小时)"]
        M5["5 分钟聚合表 (保留 7 天)"]
        H1["1 小时聚合表 (保留 30-90 天)"]
    end

    Collectors -->|"本地直送 / 远端压缩批量上报"| Ring
    Ring --> SSE
    Ring --> Alert
    Ring -->|"每分钟聚合写入"| M1
    M1 -->|"定时 Rollup + 过期清理"| M5
    M5 -->|"定时 Rollup + 过期清理"| H1
```

**存储与性能预算**：
- 每个聚合点仅记录紧凑数值（`avg / max / p95 / p99 / count`），单台服务器（含 30 个容器 + 20 个应用域名）运行 30 天，监控历史总存储约 **20–40 MB**。
- 当没有前端打开实时监控面板时，容器明细采集自动保持低频安全采样（如 15s），前端查看某节点/服务详情时动态提频至 3–5s，进一步压低 CPU 开销。
- 慢请求与 5xx 采样仅保留每个服务最近 200 条在内存环形队列（或定时快照），绝不写海量 Access Log 拖垮 SQLite。

### 5.3 统一告警引擎

支持三级告警规则与全局/项目级通知路由：
- **规则类型**：
  - 节点规则：节点失联（Heartbeat 超时 > 30s）、CPU / 内存 / 磁盘使用率持续 N 分钟超阈值。
  - 容器规则：容器意外退出（`die` 非 0 退出码）、发生 `OOMKilled`、10 分钟内重启超过 N 次、健康检查变更为 `unhealthy`。
  - 应用规则：主动拨测连续 N 次失败、5xx 错误率超过阈值、P99 延迟超标、SSL 证书剩余有效期 `< 7` 天。
- **告警防抖与通知通道**：内置静默冷却期（Cooldown）与故障恢复通知（Resolved）；支持 **Webhook（通用 JSON）、Telegram、飞书、钉钉、Discord、Email（SMTP）**。

---

## 6. 顶级 UI/UX 设计规范（shadcn/ui 视觉与交互蓝图）

为避免常见开源运维面板“简陋表格拼凑、信息杂乱、暗黑模式发灰”的通病，tinyPass 的前端严格按照 **Linear / Vercel / Raycast** 级别的现代工程工具标准构建。

### 6.1 视觉系统与设计语言

- **色彩与层次（Dark-First，兼顾清爽亮色主题）**：
  - 采用高克制中性灰度体系（Zinc/Slate 基底：`#09090B` 画布、`#111216` 卡片面、`1px` 低对比度细边框 `border-white/8`），依靠明度微差与留白构建层次，**拒绝廉价霓虹渐变与重阴影**。
  - 语义状态色严格克制且统一：`Emerald`（健康/在线/2xx）、`Amber`（告警/构建中/4xx）、`Rose`（失败/离线/OOM/5xx）、`Sky/Indigo`（主操作/信息态）。
- **字体与数据排版**：
  - 正文采用 `Inter` / `Geist Sans`；所有数值指标、IP、端口、容器 ID、Commit SHA、日志与 YAML 代码强制使用 `JetBrains Mono` / `Geist Mono` + `tabular-nums`（等宽数字对齐，实时刷新时页面数字绝不左右抖动！）。
- **微交互与动效**：
  - 运行态服务配备细腻呼吸光点；数据切换平滑过渡；全量采用结构化 Skeleton 骨架屏；操作反馈清晰（Sonner Toast 配合“查看日志”快捷跳转）。

### 6.2 信息架构与核心页面设计

```text
┌─────────────────────────────────────────────────────────────────────────┐
│ [tinyPass]  [全局节点切换 ▾]            [⌘K 搜索服务器/项目/服务/操作]  [👤]│
├──────────────┬──────────────────────────────────────────────────────────┤
│ 概览总览      │  面包屑 / 页面标题                          [+ 新建部署]  │
│ 服务器集群    ├──────────────────────────────────────────────────────────┤
│ 项目与服务    │  ┌──────────────┐ ┌──────────────┐ ┌──────────────────┐ │
│ 监控中心      │  │ 集群健康总览  │ │ 实时流量 RPS  │ │ 告警与事件时间轴  │ │
│ 告警与通知    │  │ + 内联微折线  │ │ + 错误率/P99 │ │                  │ │
│ 镜像与 Git    │  └──────────────┘ └──────────────┘ └──────────────────┘ │
│ 用户与权限    │                                                          │
│ 系统设置      │  [服务列表 / 节点 Bento 卡片 / 多维交互监控曲线图]          │
└──────────────┴──────────────────────────────────────────────────────────┘
```

**四大标杆体验页面**：
1. **全局命令面板（`Cmd/Ctrl + K`）**：任意页面呼出，毫秒级直达任意服务器、项目、服务、重启操作、打开日志或终端。
2. **监控中心（Observability Hub）**：
   - 顶部支持按时间窗口（`15m / 1h / 6h / 24h / 7d / 30d` + `Live 实时模式`）与节点/项目筛选。
   - **三视图联动**：服务器资源 Bento 卡片（CPU/内存/磁盘/网络面积图 + Top 耗资源容器排行） -> 单容器明细抽屉 -> 应用黄金指标视图（RPS + 状态码堆叠柱图 + P50/P95/P99 延迟曲线 + Uptime 可用性色块条 + 最近慢请求/5xx 检查列表）。
3. **服务详情工作台**：顶部状态摘要（运行态、所属节点、绑定域名直达链接、一键部署/重启/回滚），下方 Tab 清晰分区：`Overview（含内嵌实时监控）`、`Deployments（分步时间轴 + ANSI 彩色构建日志）`、`Logs（虚拟滚动实时日志 + 关键字高亮）`、`Domains（域名与证书状态可视化）`、`Env & Volumes`、`Settings`。
4. **多节点集群视图**：以紧凑高信息密度卡片展示每台服务器的在线心跳、实时负载微图（Sparkline）、运行容器数、磁盘余量与延迟，一点即进入单机详情或一键添加节点向导。

---

## 7. 核心数据模型（SQLite / PostgreSQL 通用）

```mermaid
erDiagram
    USERS ||--o{ PROJECT_MEMBERS : "joins"
    USERS ||--o{ API_TOKENS : "owns"
    USERS ||--o{ AUDIT_LOGS : "triggers"
    PROJECTS ||--o{ PROJECT_MEMBERS : "authorizes"
    PROJECTS ||--o{ ENVIRONMENTS : "contains"
    ENVIRONMENTS ||--o{ SERVICES : "contains"
    NODES ||--o{ SERVICES : "hosts"
    SERVICES ||--o{ DEPLOYMENTS : "tracks"
    SERVICES ||--o{ DOMAINS : "exposes"
    SERVICES ||--o{ ENV_VARS : "configures"
    SERVICES ||--o{ VOLUMES : "mounts"
    NODES ||--o{ HOST_METRICS : "reports"
    SERVICES ||--o{ CONTAINER_METRICS : "reports"
    SERVICES ||--o{ APP_METRICS : "reports"
    ALERT_RULES ||--o{ ALERT_EVENTS : "fires"

    USERS {
        string id PK
        string email UK
        string name
        string password_hash
        string global_role "owner | admin | member"
        bool disabled
        datetime created_at
    }

    PROJECT_MEMBERS {
        string id PK
        string project_id FK
        string user_id FK
        string role "developer | viewer"
    }

    NODES {
        string id PK
        string name
        string mode "local | remote"
        string host_ip
        string agent_token_hash
        string labels_json
        string status "online | offline | degraded"
        string agent_version
        string system_info_json
        datetime last_seen_at
    }

    SERVICES {
        string id PK
        string environment_id FK
        string node_id FK
        string name
        string type "app | compose | database"
        string source_type "image | git | raw_compose"
        text source_config_json
        text runtime_config_json
        string status
        string current_deployment_id
        datetime updated_at
    }

    DOMAINS {
        string id PK
        string service_id FK
        string target_service
        int target_port
        string host UK
        string path_prefix
        bool https_enabled
        string tls_status
        datetime tls_expires_at
        text middleware_json
    }

    HOST_METRICS {
        string node_id FK
        int64 ts_sec
        string granularity "1m | 5m | 1h"
        float cpu_avg
        float cpu_max
        float mem_used_pct
        float disk_used_pct
        float net_rx_bps
        float net_tx_bps
        float load1
    }

    CONTAINER_METRICS {
        string node_id FK
        string service_id FK
        string container_name
        int64 ts_sec
        string granularity "1m | 5m | 1h"
        float cpu_pct
        int64 mem_bytes
        int64 mem_limit_bytes
        float net_rx_bps
        float net_tx_bps
        int restart_count
    }

    APP_METRICS {
        string service_id FK
        string domain_id FK
        int64 ts_sec
        string granularity "1m | 5m | 1h"
        int64 req_count
        int64 err_4xx
        int64 err_5xx
        float latency_p50_ms
        float latency_p95_ms
        float latency_p99_ms
        int64 bytes_out
        float uptime_pct
    }

    ALERT_RULES {
        string id PK
        string scope "node | container | app"
        string target_id
        string metric_type
        string condition_json
        int cooldown_sec
        string channel_ids_json
        bool enabled
    }
```

---

## 8. 工程目录结构与单容器部署规范

### 8.1 推荐代码仓库结构

```text
tinyPass/
├── cmd/
│   └── tinypass/
│       └── main.go                  # 单入口：按 TINYPASS_MODE=server|agent 启动对应角色
├── internal/
│   ├── config/                      # 环境变量配置、密钥初始化、DB DSN 解析
│   ├── store/                       # 双库抽象（SQLite WAL + PostgreSQL）、迁移脚本、AES-GCM 加密
│   ├── auth/                        # 多用户认证（Argon2id / JWT Cookie）、RBAC 鉴权、API Token、审计
│   ├── agent/                       # 远端 Agent 客户端（重连/心跳/指令执行/本地代理联动）
│   ├── hub/                         # 主控端节点注册中心（WSS 双向通道、路由同步、流复用）
│   ├── docker/                      # Docker Engine SDK、Compose 编排执行、Events 监听、PTY Exec
│   ├── builder/                     # Image 拉取、Git + Dockerfile BuildKit 构建器
│   ├── proxy/                       # Go 反向代理核心、CertMagic 自动 HTTPS、原子路由表、L7 埋点中间件
│   ├── monitor/                     # 三层监控：Host /proc 采集、ContainerStats、Uptime 拨测、RingBuffer 与降采样
│   ├── alert/                       # 告警规则评估、静默去重、多通道通知器（Webhook/飞书/TG/Email）
│   ├── queue/                       # 进程内并发部署队列、构建锁、启动僵尸任务回收
│   └── api/                         # REST API、SSE 日志/监控推送、WebSocket 终端与 Agent 接入端点
├── web/                             # React + TypeScript + Tailwind v4 + shadcn/ui（内嵌构建产物）
│   ├── src/
│   │   ├── components/ui/           # shadcn/ui 基础组件库（定制统一高质视觉）
│   │   ├── features/                # auth / nodes / projects / services / monitoring / alerts / settings
│   │   └── lib/                     # API Client、SSE/WS Hooks、格式化工具
│   └── dist/                        # //go:embed 打包目录
├── deploy/
│   ├── Dockerfile                   # 多阶段构建（Node 前端 + Go 静态编译 + Alpine 精简运行层 < 35MB）
│   └── docker-compose.yml           # 单容器启动模板（含可选外部 PG 示例）
└── Makefile                         # dev / build-web / build-bin / docker-build / test
```

### 8.2 单容器部署与工程避坑要点

- **标准单容器启动示例（主控模式，默认 SQLite）**：
  - 挂载 `/var/run/docker.sock:/var/run/docker.sock`
  - **强制同路径挂载数据卷** `/var/lib/tinypass:/var/lib/tinypass`（确保 DooD 模式下 `docker compose` 相对路径在宿主机与容器内 100% 一致，杜绝挂载错位）
  - 映射端口 `80:80`、`443:443`（内置反代）与 `8080:8080`（面板端口），启动时自动加入/创建 `tinypass-net` 网络。
  - 若使用 PostgreSQL，仅需传入 `-e TINYPASS_DB_DSN=postgres://...`，容器形态不变。
- **远端节点单容器启动示例（Agent 模式）**：
  - 同一个 `tinypass:latest` 镜像，传入 `-e TINYPASS_MODE=agent -e TINYPASS_SERVER_URL=wss://panel.example.com -e TINYPASS_NODE_TOKEN=xxx`，同样挂载 `docker.sock` 与 `/var/lib/tinypass` 并映射 `80/443`。
- **安全与稳定红线**：
  - 严禁通过 `sh -c` 拼接用户输入执行 Git/Docker 命令，全部使用 `exec.Command` 参数列表传参防注入。
  - 主控端/Agent 异常重启时自动清理残留构建容器，并将中断任务置为可诊断状态；同时启动时立即从数据库/本地缓存恢复反代路由表，将控制面重启时的代理中断压到 `< 1s`。

---

## 9. 分阶段实施路线图（先跑通闭环 + 监控打底）

### Phase 1 — 核心闭环 + 三层基础监控（MVP，优先落地）
目标：**单容器跑通“多用户登录 -> 纳管本地/远端服务器 -> 部署 App/Compose -> 自动 HTTPS 访问 -> 看日志与三层实时监控”完整闭环**。
- [ ] **基础底座**：Go 工程骨架、SQLite（默认）+ PostgreSQL（可选）双库存储与迁移、内嵌 React + Tailwind + shadcn/ui 视觉框架（含暗/亮双主题、侧边栏布局、`Cmd+K` 命令面板）。
- [ ] **多用户 RBAC**：Owner/Admin/Member/Viewer 角色与项目级授权、登录/用户管理/基础审计日志。
- [ ] **多服务器协同**：统一单镜像 `server` / `agent` 模式、WSS 加密心跳通道、Token 一键接入远端节点。
- [ ] **核心部署闭环**：Project / Environment / Service 管理；支持 **Docker Image 部署**、**Git + Dockerfile 构建**、**Compose Stack 在线编排**；容器基础操控（启停、重启、环境变量、数据卷、资源限额）；实时构建日志与容器日志（SSE）。
- [ ] **内置 Go 反代 + 自动 HTTPS**：多节点动态路由同步、CertMagic 自动签发/续期证书、WebSocket/SSE 透传。
- [ ] **三层监控一期**：
  - 服务器监控：CPU / 内存 / 磁盘 / 网络 / Load 实时曲线与 24h 历史。
  - 容器监控：托管容器实时 CPU / 内存 / 网络 / I/O / 状态与 Top-N 排行。
  - 应用监控：内置反代自动统计实时 RPS、状态码分布（2xx/4xx/5xx）、P50/P95/P99 延迟与带宽图表。

### Phase 2 — 发布高可用 + 完整监控告警 + 高效运维
- [ ] **零停机滚动更新**（Healthcheck 探活 + 路由原子切流）与 **历史版本一键回滚**。
- [ ] **Git Webhook 自动部署**（GitHub / GitLab / Gitea 签名校验）与私有镜像仓库管理。
- [ ] **三层监控二期与告警中心**：
  - 三级降采样（1m / 5m / 1h，支持 7d/30d 趋势查看）。
  - 主动 HTTP/TCP Uptime 拨测与 SLA 状态条、SSL 证书到期监控、最近慢请求与 5xx 采样检查。
  - 节点/容器（Docker Events OOM/Crash）/应用三层告警规则与多通道通知（Webhook / 飞书 / 钉钉 / Telegram / Email）。
- [ ] **Web Terminal**（支持本地与经由 Agent 代理的远端容器 PTY 终端）与 **SSH 一键安装远端 Agent**。

### Phase 3 — 生态与进阶能力
- [ ] **托管数据库一键部署**（PostgreSQL / MySQL / Redis / MongoDB）与定时 **S3 备份 / 一键恢复**。
- [ ] **轻量化模板商店**（动态加载外部 Compose 模板源）。
- [ ] **高级网关与安全增强**：DNS-01 泛域名证书、多节点证书共享存储（PG/S3 模式）、2FA（TOTP）、平台自身配置一键备份迁移。
