package api

import (
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"github.com/tinypass/tinypass/internal/ai"
	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/backup"
	"github.com/tinypass/tinypass/internal/config"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/mcp"
	"github.com/tinypass/tinypass/internal/monitor"
	"github.com/tinypass/tinypass/internal/proxy"
	"github.com/tinypass/tinypass/internal/queue"
	"github.com/tinypass/tinypass/internal/store"
)

// Server serves the tinyPass REST API, SSE/WS streams, Agent endpoint, external MCP server, AI Assistant, and embedded React SPA.
type Server struct {
	cfg         *config.Config
	version     string
	store       *store.Store
	auth        *auth.Service
	hub         *hub.Hub
	queue       *queue.Manager
	monitor     *monitor.Service
	backup      *backup.Service
	proxyEngine *proxy.Engine
	mcpEngine   *mcp.Engine
	mcpHTTP     *mcp.HTTPServer
	aiSvc        *ai.Service
	agentUpdates *agentUpdateTracker
	webFS        fs.FS
	logger       *slog.Logger
	lookupIP     domainLookup
}

func NewServer(
	cfg *config.Config,
	version string,
	st *store.Store,
	authSvc *auth.Service,
	h *hub.Hub,
	q *queue.Manager,
	mon *monitor.Service,
	bkp *backup.Service,
	proxyEng *proxy.Engine,
	webFS fs.FS,
	logger *slog.Logger,
) *Server {
	mcpEng := mcp.NewEngine(cfg, version, st, h, q, mon, logger)
	return &Server{
		cfg:         cfg,
		version:     version,
		store:       st,
		auth:        authSvc,
		hub:         h,
		queue:       q,
		monitor:     mon,
		backup:      bkp,
		proxyEngine: proxyEng,
		mcpEngine:   mcpEng,
		mcpHTTP:     mcp.NewHTTPServer(mcpEng),
		aiSvc:        ai.NewService(st, mcpEng),
		agentUpdates: newAgentUpdateTracker(),
		webFS:        webFS,
		logger:       logger,
		lookupIP:     net.DefaultResolver.LookupNetIP,
	}
}

func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(middleware.RealIP)
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   []string{"http://localhost:5173", "http://127.0.0.1:5173", "http://localhost:8080"},
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "Mcp-Session-Id", "MCP-Protocol-Version"},
		ExposedHeaders:   []string{"Mcp-Session-Id"},
		AllowCredentials: true,
		MaxAge:           300,
	}))

	// External MCP Server endpoints (Streamable HTTP + Legacy SSE) authenticated via Personal API Token (Bearer tp_...) or JWT
	r.Group(func(r chi.Router) {
		r.Use(s.auth.Middleware)
		r.HandleFunc("/mcp", s.mcpHTTP.HandleStreamableHTTP)
		r.Get("/mcp/sse", s.mcpHTTP.HandleLegacySSE)
		r.Post("/mcp/messages", s.mcpHTTP.HandleLegacyMessages)
	})

	// Public & Agent endpoints
	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/health", s.handleHealth)
		r.Get("/auth/setup-status", s.handleSetupStatus)
		r.Post("/auth/setup", s.handleSetup)
		r.Post("/auth/login", s.handleLogin)
		r.Post("/auth/logout", s.handleLogout)
		r.Get("/agent/ws", s.hub.HandleAgentWS)
		r.Post("/webhooks/git/{token}", s.handleGitWebhook)

		// Protected endpoints
		r.Group(func(r chi.Router) {
			r.Use(s.auth.Middleware)

			r.Get("/auth/me", s.handleMe)
			r.Post("/auth/2fa/setup", s.handle2FASetup)
			r.Post("/auth/2fa/enable", s.handle2FAEnable)
			r.Post("/auth/2fa/disable", s.handle2FADisable)
			r.Get("/overview", s.handleOverview)

			// System Settings (DNS-01 / ACME) & Platform Self-Backup
			r.Get("/system/settings", s.handleGetSystemSettings)
			r.Patch("/system/settings", s.handleUpdateSystemSettings)
			r.Get("/system/backup/download", s.handleDownloadPlatformSnapshot)

			// One-Click Template Store
			r.Get("/templates", s.handleListTemplates)
			r.Post("/templates/deploy", s.handleDeployTemplate)

			// Backups & S3 Storages
			r.Get("/backups/storages", s.handleListBackupStorages)
			r.Post("/backups/storages", s.handleCreateBackupStorage)
			r.Delete("/backups/storages/{id}", s.handleDeleteBackupStorage)
			r.Get("/backups/policies", s.handleListBackupPolicies)
			r.Post("/backups/policies", s.handleCreateBackupPolicy)
			r.Patch("/backups/policies/{id}", s.handleToggleBackupPolicy)
			r.Delete("/backups/policies/{id}", s.handleDeleteBackupPolicy)
			r.Get("/backups/records", s.handleListBackupRecords)
			r.Post("/backups/records/{id}/restore", s.handleRestoreBackup)
			r.Get("/backups/records/{id}/download", s.handleDownloadBackup)

			// Users, Tokens & Audit
			r.Get("/users", s.handleListUsers)
			r.Post("/users", s.handleCreateUser)
			r.Patch("/users/{id}", s.handleUpdateUser)
			r.Delete("/users/{id}", s.handleDeleteUser)
			r.Get("/tokens", s.handleListTokens)
			r.Post("/tokens", s.handleCreateToken)
			r.Delete("/tokens/{id}", s.handleDeleteToken)
			r.Get("/audit", s.handleListAuditLogs)

			// Private Container Registries
			r.Get("/registries", s.handleListRegistries)
			r.Post("/registries", s.handleCreateRegistry)
			r.Delete("/registries/{id}", s.handleDeleteRegistry)

			// Multi-Server Nodes
			r.Get("/nodes", s.handleListNodes)
			r.Post("/nodes", s.handleCreateNode)
			r.Post("/nodes/ssh-bootstrap", s.handleSSHBootstrapNode)
			r.Post("/nodes/update-agents", s.handleStartBatchAgentUpdate)
			r.Get("/nodes/update-agents/status", s.handleGetAgentUpdateStatus)
			r.Get("/nodes/update-agents/{jobId}", s.handleGetAgentUpdateStatus)
			r.Get("/nodes/{id}", s.handleGetNode)
			r.Patch("/nodes/{id}", s.handleUpdateNode)
			r.Delete("/nodes/{id}", s.handleDeleteNode)
			r.Post("/nodes/{id}/token/rotate", s.handleRotateNodeToken)
			r.Post("/nodes/{id}/ping", s.handlePingNode)
			r.Post("/nodes/{id}/sync-routes", s.handleSyncNodeRoutes)
			r.Post("/nodes/{id}/prune", s.handlePruneNode)
			r.Post("/nodes/{id}/update-agent", s.handleUpdateNodeAgent)

			// Docker Swarm cluster & node management
			r.Get("/nodes/{id}/swarm", s.handleInspectNodeSwarm)
			r.Post("/nodes/{id}/swarm/init", s.handleSwarmInit)
			r.Post("/nodes/{id}/swarm/join", s.handleSwarmJoin)
			r.Post("/nodes/{id}/swarm/leave", s.handleSwarmLeave)
			r.Patch("/nodes/{id}/swarm/nodes/{swarmNodeId}", s.handleSwarmUpdateNode)
			r.Delete("/nodes/{id}/swarm/nodes/{swarmNodeId}", s.handleSwarmRemoveNode)

			// Host application migration (import docker run / compose / swarm workloads)
			r.Get("/nodes/{id}/migrate/scan", s.handleDiscoverMigrateApps)
			r.Post("/nodes/{id}/migrate/import", s.handleImportMigrateApps)

			// Projects & Members
			r.Get("/projects", s.handleListProjects)
			r.Post("/projects", s.handleCreateProject)
			r.Get("/projects/{id}", s.handleGetProject)
			r.Patch("/projects/{id}", s.handleUpdateProject)
			r.Delete("/projects/{id}", s.handleDeleteProject)
			r.Get("/projects/{id}/members", s.handleListProjectMembers)
			r.Post("/projects/{id}/members", s.handleUpsertProjectMember)
			r.Delete("/projects/{id}/members/{userId}", s.handleRemoveProjectMember)

			// Services, Deployments, Rollback, Webhooks, Logs, Terminal & Domains
			r.Get("/services", s.handleListAllServices)
			r.Post("/projects/{id}/services", s.handleCreateService)
			r.Post("/projects/{id}/databases", s.handleCreateDatabase)
			r.Get("/services/{id}", s.handleGetService)
			r.Patch("/services/{id}", s.handleUpdateService)
			r.Delete("/services/{id}", s.handleDeleteService)
			r.Post("/services/{id}/deploy", s.handleDeployService)
			r.Post("/services/{id}/rollback", s.handleRollbackService)
			r.Post("/services/{id}/scale", s.handleScaleService)
			r.Get("/services/{id}/tasks", s.handleListServiceTasks)
			r.Post("/services/{id}/backups/run", s.handleRunBackupNow)
			r.Post("/services/{id}/webhook/regenerate", s.handleRegenerateWebhook)
			r.Post("/services/{id}/actions/{action}", s.handleServiceAction)
			r.Get("/services/{id}/deployments", s.handleListServiceDeployments)
			r.Get("/services/{id}/logs/stream", s.handleStreamServiceLogs)
			r.Get("/services/{id}/terminal", s.handleServiceTerminalWS)
			r.Get("/services/{id}/domains", s.handleListServiceDomains)
			r.Post("/services/{id}/domains", s.handleCreateDomain)
			r.Get("/domains/{id}/dns", s.handleCheckDomainDNS)
			r.Delete("/domains/{id}", s.handleDeleteDomain)

			r.Get("/deployments", s.handleListRecentDeployments)
			r.Get("/deployments/{id}/logs/stream", s.handleStreamDeploymentLogs)

			// 3-Tier Monitoring & Alerts
			r.Get("/monitoring/live", s.handleMonitoringLive)
			r.Get("/monitoring/stream", s.handleMonitoringStream)
			r.Get("/monitoring/hosts/{nodeId}", s.handleHostMetrics)
			r.Get("/monitoring/containers", s.handleContainerMetrics)
			r.Get("/monitoring/apps", s.handleAppMetrics)

			r.Get("/alerts/rules", s.handleListAlertRules)
			r.Post("/alerts/rules", s.handleCreateAlertRule)
			r.Patch("/alerts/rules/{id}", s.handleToggleAlertRule)
			r.Delete("/alerts/rules/{id}", s.handleDeleteAlertRule)
			r.Get("/alerts/events", s.handleListAlertEvents)

			// External MCP metadata & In-page AI Assistant
			r.Get("/mcp/info", s.handleGetMCPInfo)
			r.Patch("/mcp/settings", s.handleUpdateMCPSettings)
			r.Get("/ai/config", s.handleGetAIConfig)
			r.Patch("/ai/config", s.handleUpdateAIConfig)
			r.Post("/ai/test", s.handleTestAIConfig)
			r.Post("/ai/chat", s.handleAIChat)
			r.Get("/ai/sessions", s.handleListAISessions)
			r.Post("/ai/sessions", s.handleCreateAISession)
			r.Get("/ai/sessions/{id}", s.handleGetAISession)
			r.Delete("/ai/sessions/{id}", s.handleDeleteAISession)
			r.Post("/ai/sessions/{id}/messages", s.handleSendAISessionMessage)
			r.Post("/ai/sessions/{id}/stop", s.handleStopAISession)
			r.Get("/ai/sessions/{id}/stream", s.handleStreamAISession)
		})
	})

	// Embedded React SPA with client-side router fallback
	if s.webFS != nil {
		r.NotFound(s.serveSPA)
	}
	return r
}

func (s *Server) serveSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/mcp") {
		writeErr(w, http.StatusNotFound, "endpoint not found")
		return
	}
	clean := strings.TrimPrefix(r.URL.Path, "/")
	if clean == "" {
		clean = "index.html"
	}
	if f, err := s.webFS.Open(clean); err == nil {
		defer f.Close()
		if stat, err := f.Stat(); err == nil && !stat.IsDir() {
			http.FileServer(http.FS(s.webFS)).ServeHTTP(w, r)
			return
		}
	}
	// Fallback to index.html for SPA routes
	indexFile, err := s.webFS.Open("index.html")
	if err != nil {
		http.Error(w, "frontend assets not built", http.StatusNotFound)
		return
	}
	defer indexFile.Close()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.Copy(w, indexFile)
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	return json.NewDecoder(io.LimitReader(r.Body, 2*1024*1024)).Decode(dst)
}

func clientIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func (s *Server) audit(r *http.Request, action, resourceType, resourceID string, detail map[string]any) {
	u := auth.UserFromContext(r.Context())
	uid, email := "system", "system"
	if u != nil {
		uid, email = u.ID, u.Email
	}
	raw, _ := json.Marshal(detail)
	s.store.RecordAudit(r.Context(), store.AuditLog{
		UserID:       uid,
		UserEmail:    email,
		Action:       action,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		DetailJSON:   string(raw),
		IP:           clientIP(r),
	})
}
