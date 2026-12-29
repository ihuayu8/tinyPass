package templates

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// EnvField describes a configurable parameter shown in the one-click deploy wizard.
type EnvField struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	LabelZH     string `json:"label_zh"`
	Default     string `json:"default"`
	Placeholder string `json:"placeholder"`
	Secret      bool   `json:"secret,omitempty"`
}

// Template defines an ultra-lightweight one-click deployable application blueprint.
type Template struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	Category      string     `json:"category"` // monitoring | dev | storage | automation | cms | database-ui
	Tag           string     `json:"tag"`
	Description   string     `json:"description"`
	DescriptionZH string     `json:"description_zh"`
	ServiceType   string     `json:"service_type"` // app | compose
	Image         string     `json:"image,omitempty"`
	ComposeYAML   string     `json:"compose_yaml,omitempty"`
	DefaultPort   int        `json:"default_port"`
	TargetService string     `json:"target_service,omitempty"`
	Volumes       []string   `json:"volumes,omitempty"` // "volname:/target"
	EnvFields     []EnvField `json:"env_fields,omitempty"`
}

// BuiltinCatalog returns the curated zero-bloat catalog of popular self-hosted apps.
func BuiltinCatalog() []Template {
	return []Template{
		{
			ID:            "uptime-kuma",
			Name:          "Uptime Kuma",
			Category:      "monitoring",
			Tag:           "Status Page",
			Description:   "Fancy self-hosted monitoring & public status page tool.",
			DescriptionZH: "高颜值自托管服务可用性监控与公开状态页工具。",
			ServiceType:   "app",
			Image:         "louislam/uptime-kuma:1",
			DefaultPort:   3001,
			Volumes:       []string{"uptime-kuma-data:/app/data"},
		},
		{
			ID:            "gitea",
			Name:          "Gitea",
			Category:      "dev",
			Tag:           "Git Hosting",
			Description:   "Lightweight self-hosted Git service written in Go.",
			DescriptionZH: "基于 Go 编写的极轻量级自托管 Git 代码托管与 CI 平台。",
			ServiceType:   "app",
			Image:         "gitea/gitea:1.22-rootless",
			DefaultPort:   3000,
			Volumes:       []string{"gitea-data:/var/lib/gitea"},
			EnvFields: []EnvField{
				{Key: "GITEA__security__INSTALL_LOCK", Label: "Install Lock", LabelZH: "安装锁定", Default: "false"},
			},
		},
		{
			ID:            "minio",
			Name:          "MinIO",
			Category:      "storage",
			Tag:           "S3 Object Storage",
			Description:   "High-performance S3-compatible object storage (pairs with tinyPass backups).",
			DescriptionZH: "高性能 S3 兼容对象存储，可直接作为 tinyPass 备份目标存储。",
			ServiceType:   "compose",
			DefaultPort:   9001,
			TargetService: "minio",
			ComposeYAML: `services:
  minio:
    image: minio/minio:latest
    command: server /data --console-address ":9001"
    restart: unless-stopped
    environment:
      MINIO_ROOT_USER: ${MINIO_ROOT_USER}
      MINIO_ROOT_PASSWORD: ${MINIO_ROOT_PASSWORD}
    volumes:
      - minio_data:/data
volumes:
  minio_data:
`,
			EnvFields: []EnvField{
				{Key: "MINIO_ROOT_USER", Label: "Root User", LabelZH: "管理员账号", Default: "minioadmin"},
				{Key: "MINIO_ROOT_PASSWORD", Label: "Root Password", LabelZH: "管理员密码 (≥8位)", Default: "minioadmin123", Secret: true},
			},
		},
		{
			ID:            "memos",
			Name:          "Memos",
			Category:      "cms",
			Tag:           "Notes & Knowledge",
			Description:   "Privacy-first, ultra-lightweight note-taking & micro-blogging service.",
			DescriptionZH: "隐私优先、极轻量级的个人笔记与灵感卡片服务。",
			ServiceType:   "app",
			Image:         "neosmemo/memos:stable",
			DefaultPort:   5230,
			Volumes:       []string{"memos-data:/var/opt/memos"},
		},
		{
			ID:            "n8n",
			Name:          "n8n",
			Category:      "automation",
			Tag:           "Workflow & AI",
			Description:   "Fair-code workflow automation and AI agent orchestration platform.",
			DescriptionZH: "强大的可视化工作流自动化与 AI Agent 编排引擎。",
			ServiceType:   "app",
			Image:         "n8nio/n8n:latest",
			DefaultPort:   5678,
			Volumes:       []string{"n8n-data:/home/node/.n8n"},
			EnvFields: []EnvField{
				{Key: "GENERIC_TIMEZONE", Label: "Timezone", LabelZH: "时区", Default: "Asia/Shanghai"},
			},
		},
		{
			ID:            "grafana",
			Name:          "Grafana",
			Category:      "monitoring",
			Tag:           "BI & Dashboards",
			Description:   "Open observability & analytics dashboard platform.",
			DescriptionZH: "业界标准的开源可观测性与可视化数据大盘平台。",
			ServiceType:   "app",
			Image:         "grafana/grafana-oss:latest",
			DefaultPort:   3000,
			Volumes:       []string{"grafana-data:/var/lib/grafana"},
			EnvFields: []EnvField{
				{Key: "GF_SECURITY_ADMIN_USER", Label: "Admin User", LabelZH: "管理员账号", Default: "admin"},
				{Key: "GF_SECURITY_ADMIN_PASSWORD", Label: "Admin Password", LabelZH: "管理员密码", Default: "admin123", Secret: true},
			},
		},
		{
			ID:            "ghost",
			Name:          "Ghost",
			Category:      "cms",
			Tag:           "Blog & Publishing",
			Description:   "Modern publishing platform for blogs, newsletters, and memberships.",
			DescriptionZH: "现代化的开源博客、专栏与会员内容发布平台。",
			ServiceType:   "app",
			Image:         "ghost:5-alpine",
			DefaultPort:   2368,
			Volumes:       []string{"ghost-content:/var/lib/ghost/content"},
			EnvFields: []EnvField{
				{Key: "NODE_ENV", Label: "Environment", LabelZH: "运行模式", Default: "development"},
				{Key: "url", Label: "Site URL", LabelZH: "站点访问地址", Default: "http://localhost:2368"},
			},
		},
		{
			ID:            "meilisearch",
			Name:          "Meilisearch",
			Category:      "dev",
			Tag:           "Search Engine",
			Description:   "Lightning-fast, typo-tolerant full-text search engine in Rust.",
			DescriptionZH: "Rust 编写的毫秒级全文搜索引擎，开箱支持容错与中文分词。",
			ServiceType:   "app",
			Image:         "getmeili/meilisearch:v1.11",
			DefaultPort:   7700,
			Volumes:       []string{"meili-data:/meili_data"},
			EnvFields: []EnvField{
				{Key: "MEILI_MASTER_KEY", Label: "Master Key", LabelZH: "访问主密钥 (≥16位)", Default: "masterKeyChangeMe123456", Secret: true},
			},
		},
		{
			ID:            "adminer",
			Name:          "Adminer",
			Category:      "database-ui",
			Tag:           "Database GUI",
			Description:   "Ultra-lightweight Web GUI for PostgreSQL, MySQL, MariaDB, MongoDB & SQLite.",
			DescriptionZH: "极简数据库 Web 管理客户端，支持 PG / MySQL / MariaDB / MongoDB。",
			ServiceType:   "app",
			Image:         "adminer:4-standalone",
			DefaultPort:   8080,
		},
		{
			ID:            "redis-commander",
			Name:          "Redis Commander",
			Category:      "database-ui",
			Tag:           "Redis GUI",
			Description:   "Lightweight web management tool for inspecting Redis keys and queues.",
			DescriptionZH: "轻量级 Redis Web 可视化管理工具，实时浏览键值与内存。",
			ServiceType:   "app",
			Image:         "rediscommander/redis-commander:latest",
			DefaultPort:   8081,
			EnvFields: []EnvField{
				{Key: "REDIS_HOSTS", Label: "Redis Hosts", LabelZH: "连接配置 (alias:host:port)", Default: "local:redis:6379"},
			},
		},
		{
			ID:            "umami",
			Name:          "Umami Analytics",
			Category:      "monitoring",
			Tag:           "Web Analytics",
			Description:   "Privacy-focused, cookie-free Google Analytics alternative (with PostgreSQL).",
			DescriptionZH: "隐私友好、轻量免 Cookie 的自托管网站流量统计分析（含 PostgreSQL）。",
			ServiceType:   "compose",
			DefaultPort:   3000,
			TargetService: "umami",
			ComposeYAML: `services:
  umami:
    image: ghcr.io/umami-software/umami:postgresql-latest
    restart: unless-stopped
    environment:
      DATABASE_URL: postgresql://umami:${DB_PASSWORD}@umami-db:5432/umami
      APP_SECRET: ${APP_SECRET}
    depends_on:
      - umami-db
  umami-db:
    image: postgres:16-alpine
    restart: unless-stopped
    environment:
      POSTGRES_DB: umami
      POSTGRES_USER: umami
      POSTGRES_PASSWORD: ${DB_PASSWORD}
    volumes:
      - umami_pg:/var/lib/postgresql/data
volumes:
  umami_pg:
`,
			EnvFields: []EnvField{
				{Key: "DB_PASSWORD", Label: "Database Password", LabelZH: "数据库密码", Default: "umami_secret_123", Secret: true},
				{Key: "APP_SECRET", Label: "App Secret", LabelZH: "应用签名密钥", Default: "change-me-random-secret-key", Secret: true},
			},
		},
		{
			ID:            "nginx-static",
			Name:          "Nginx Static",
			Category:      "cms",
			Tag:           "Web Server",
			Description:   "Ultra-tiny Alpine Nginx static site & reverse-proxy container.",
			DescriptionZH: "极简 Alpine Nginx 静态网站与快速验证测试容器（仅 ~15MB）。",
			ServiceType:   "app",
			Image:         "nginx:alpine",
			DefaultPort:   80,
		},
	}
}

// FetchRemoteCatalog loads an external JSON template feed URL (for custom/community template libraries).
func FetchRemoteCatalog(ctx context.Context, feedURL string) ([]Template, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("remote template feed returned HTTP %d", resp.StatusCode)
	}
	var list []Template
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4*1024*1024)).Decode(&list); err != nil {
		return nil, fmt.Errorf("parse template feed json: %w", err)
	}
	return list, nil
}
