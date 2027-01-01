package api

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"path"
	"strings"
	"time"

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
	"github.com/tinypass/tinypass/internal/notify"
	"github.com/tinypass/tinypass/internal/proxy"
	"github.com/tinypass/tinypass/internal/queue"
	"github.com/tinypass/tinypass/internal/store"
)

// Server serves the tinyPass REST API, SSE/WS streams, Agent endpoint, external MCP server, AI Assistant, and embedded React SPA.
type Server struct {
	cfg            *config.Config
	version        string
	store          *store.Store
	auth           *auth.Service
	hub            *hub.Hub
	queue          *queue.Manager
	monitor        *monitor.Service
	backup         *backup.Service
	notify         *notify.Service
	proxyEngine    *proxy.Engine
	mcpEngine      *mcp.Engine
	mcpHTTP        *mcp.HTTPServer
	aiSvc          *ai.Service
	agentUpdates   *agentUpdateTracker
	swarmSwitches  *swarmSwitchTracker
	wgMeshes       *wireGuardMeshTracker
	autoPrune      *clusterAutoPruneState
	platformBackup *platformBackupState
	cronSched      *cronSchedulerState
	topology       *clusterTopologyState
	webFS          fs.FS
	logger         *slog.Logger
	lookupIP       domainLookup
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
	srv := &Server{
		cfg:            cfg,
		version:        version,
		store:          st,
		auth:           authSvc,
		hub:            h,
		queue:          q,
		monitor:        mon,
		backup:         bkp,
		proxyEngine:    proxyEng,
		mcpEngine:      mcpEng,
		mcpHTTP:        mcp.NewHTTPServer(mcpEng),
		aiSvc:          ai.NewService(st, mcpEng),
		agentUpdates:   newAgentUpdateTracker(),
		swarmSwitches:  newSwarmSwitchTracker(),
		wgMeshes:       newWireGuardMeshTracker(),
		autoPrune:      &clusterAutoPruneState{},
		platformBackup: &platformBackupState{},
		cronSched:      newCronSchedulerState(),
		topology:       newClusterTopologyState(),
		webFS:          webFS,
		logger:         logger,
		lookupIP:       net.DefaultResolver.LookupNetIP,
	}
	mcpEng.SetBridge(&apiMCPBridge{s: srv})
	if mon != nil && mon.ControlPlane() != nil {
		mon.ControlPlane().SetStatsProvider(func() monitor.ControlPlaneSubsystemStats {
			var dbStats monitor.ControlPlaneSubsystemStats
			if st != nil {
				ds := st.DBStats()
				pCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				pingMs := st.PingLatencyMs(pCtx)
				cancel()
				dbStats.DBDialect = string(st.Dialect())
				dbStats.DBOpenConns = ds.OpenConnections
				dbStats.DBInUse = ds.InUse
				dbStats.DBIdle = ds.Idle
				dbStats.DBWaitCount = ds.WaitCount
				dbStats.DBWaitMs = float64(ds.WaitDuration.Microseconds()) / 1000.0
				dbStats.DBPingMs = pingMs
				dbStats.DBSizeBytes = st.DBFileSizeBytes()
			}
			if h != nil {
				dbStats.ClusterAgentsCount, dbStats.SwarmMembersCount = h.AgentCounts()
			}
			dbStats.SSESubscribers = mon.SubscriberCount()
			if cfg != nil {
				dbStats.ProxyEnabled = cfg.EnableProxy
				dbStats.DataDir = cfg.DataDir
			}
			return dbStats
		})
	}
	return srv
}

// SetNotifyService injects the global notification center service into the API server.
func (s *Server) SetNotifyService(n *notify.Service) {
	s.notify = n
}

type statusCaptureWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusCaptureWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusCaptureWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusCaptureWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (s *Server) controlPlaneTelemetryMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.observePanelURL(r)

		path := r.URL.Path
		isAPI := strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/mcp")
		if !isAPI || monitor.IsStreamingPath(path) || s.monitor == nil || s.monitor.ControlPlane() == nil {
			next.ServeHTTP(w, r)
			return
		}

		cp := s.monitor.ControlPlane()
		cp.TrackInflight(1)
		start := time.Now()
		cw := &statusCaptureWriter{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			cp.TrackInflight(-1)
			latencyMs := float64(time.Since(start).Microseconds()) / 1000.0
			cp.RecordAPIRequest(r.Method, path, cw.status, latencyMs)
		}()
		next.ServeHTTP(cw, r)
	})
}

func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(middleware.RealIP)
	r.Use(s.controlPlaneTelemetryMiddleware)
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   []string{"http://localhost:5173", "http://127.0.0.1:5173", "http://localhost:8080"},
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "Mcp-Session-Id", "MCP-Protocol-Version", "X-TinyPass-Confirm-Change"},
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

			// System Settings (DNS-01 / ACME) & Control-Plane Data Backups
			r.Get("/system/settings", s.handleGetSystemSettings)
			r.Patch("/system/settings", s.handleUpdateSystemSettings)
			r.Get("/system/backup/download", s.handleDownloadPlatformSnapshot)
			r.Get("/system/backups", s.handleGetPlatformBackups)
			r.Put("/system/backups/policy", s.handleUpdatePlatformBackupPolicy)
			r.Post("/system/backups/run", s.handleRunPlatformBackupNow)
			r.Get("/system/backups/{id}/download", s.handleDownloadPlatformBackupRecord)
			r.Delete("/system/backups/{id}", s.handleDeletePlatformBackupRecord)
			r.Post("/system/backups/{id}/restore", s.handleRestorePlatformBackupRecord)
			r.Post("/system/backups/restore-upload", s.handleRestorePlatformBackupUpload)

			// One-Click Template Store
			r.Get("/templates", s.handleListTemplates)
			r.Post("/templates/deploy", s.handleDeployTemplate)

			// Backups & S3 Storages
			r.Get("/backups/storages", s.handleListBackupStorages)
			r.Post("/backups/storages", s.handleCreateBackupStorage)
			r.Post("/backups/storages/test", s.handleTestBackupStorage)
			r.Delete("/backups/storages/{id}", s.handleDeleteBackupStorage)
			r.Get("/backups/policies", s.handleListBackupPolicies)
			r.Post("/backups/policies", s.handleCreateBackupPolicy)
			r.Patch("/backups/policies/{id}", s.handleToggleBackupPolicy)
			r.Delete("/backups/policies/{id}", s.handleDeleteBackupPolicy)
			r.Get("/backups/records", s.handleListBackupRecords)
			r.Post("/backups/records/{id}/restore", s.handleRestoreBackup)
			r.Get("/backups/records/{id}/download", s.handleDownloadBackup)
			r.Delete("/backups/records/{id}", s.handleDeleteBackupRecord)

			// Users, Tokens & Audit
			r.Get("/users", s.handleListUsers)
			r.Post("/users", s.handleCreateUser)
			r.Patch("/users/{id}", s.handleUpdateUser)
			r.Delete("/users/{id}", s.handleDeleteUser)
			r.Get("/tokens", s.handleListTokens)
			r.Post("/tokens", s.handleCreateToken)
			r.Delete("/tokens/{id}", s.handleDeleteToken)
			r.Get("/audit", s.handleListAuditLogs)
			r.Get("/audit/stats", s.handleGetAuditStats)
			r.Get("/audit/export", s.handleExportAuditLogs)
			r.Delete("/audit/prune", s.handlePruneAuditLogs)

			// Private Container Registries
			r.Get("/registries", s.handleListRegistries)
			r.Post("/registries", s.handleCreateRegistry)
			r.Delete("/registries/{id}", s.handleDeleteRegistry)

			// ConfigMaps & Secrets (Configuration Center)
			r.Get("/configmaps", s.handleListConfigMaps)
			r.Post("/configmaps", s.handleCreateConfigMap)
			r.Get("/configmaps/{id}", s.handleGetConfigMap)
			r.Patch("/configmaps/{id}", s.handleUpdateConfigMap)
			r.Delete("/configmaps/{id}", s.handleDeleteConfigMap)
			r.Get("/configmaps/{id}/revisions", s.handleListConfigMapRevisions)
			r.Post("/configmaps/{id}/rollback", s.handleRollbackConfigMap)
			r.Get("/configmaps/{id}/references", s.handleListConfigMapReferences)
			r.Post("/configmaps/{id}/rollout", s.handleRolloutConfigMap)

			// Multi-Server Nodes
			r.Get("/nodes", s.handleListNodes)
			r.Post("/nodes", s.handleCreateNode)
			r.Post("/nodes/ssh-bootstrap", s.handleSSHBootstrapNode)
			r.Post("/nodes/update-agents", s.handleStartBatchAgentUpdate)
			r.Get("/nodes/update-agents/status", s.handleGetAgentUpdateStatus)
			r.Get("/nodes/update-agents/{jobId}", s.handleGetAgentUpdateStatus)
			r.Get("/nodes/auto-prune", s.handleGetClusterAutoPrune)
			r.Put("/nodes/auto-prune", s.handleUpdateClusterAutoPrune)
			r.Post("/nodes/auto-prune/run", s.handleRunClusterAutoPruneNow)
			r.Get("/nodes/{id}", s.handleGetNode)
			r.Patch("/nodes/{id}", s.handleUpdateNode)
			r.Delete("/nodes/{id}", s.handleDeleteNode)
			r.Post("/nodes/{id}/token/rotate", s.handleRotateNodeToken)
			r.Post("/nodes/{id}/ping", s.handlePingNode)
			r.Post("/nodes/{id}/sync-routes", s.handleSyncNodeRoutes)
			r.Post("/nodes/{id}/prune", s.handlePruneNode)
			r.Get("/nodes/{id}/docker/resources", s.handleListNodeDockerResources)
			r.Delete("/nodes/{id}/docker/{kind}", s.handleRemoveNodeDockerResource)
			r.Post("/nodes/{id}/update-agent", s.handleUpdateNodeAgent)

			// Docker Swarm cluster & node management
			r.Get("/nodes/{id}/swarm", s.handleInspectNodeSwarm)
			r.Post("/nodes/{id}/swarm/diagnostics", s.handleNetworkDiagnostics)
			r.Post("/nodes/{id}/swarm/init", s.handleSwarmInit)
			r.Post("/nodes/{id}/swarm/join", s.handleSwarmJoin)
			r.Post("/nodes/{id}/swarm/leave", s.handleSwarmLeave)
			r.Post("/nodes/{id}/swarm/sync-agents", s.handleSyncSwarmAgents)
			r.Get("/nodes/{id}/swarm/switch-mode/plan", s.handleGetSwarmSwitchPlan)
			r.Post("/nodes/{id}/swarm/switch-mode", s.handleSwitchSwarmNetworkMode)
			r.Get("/nodes/{id}/swarm/switch-mode/status", s.handleGetSwarmSwitchStatus)
			r.Get("/nodes/{id}/swarm/wireguard/plan", s.handleGetWireGuardMeshPlan)
			r.Post("/nodes/{id}/swarm/wireguard/apply", s.handleApplyWireGuardMesh)
			r.Get("/nodes/{id}/swarm/wireguard/status", s.handleGetWireGuardMeshStatus)
			r.Post("/nodes/{id}/swarm/wireguard/verify", s.handleVerifyWireGuardMesh)
			r.Post("/nodes/{id}/swarm/wireguard/teardown", s.handleTeardownWireGuardMesh)
			r.Patch("/nodes/{id}/swarm/nodes/{swarmNodeId}", s.handleSwarmUpdateNode)
			r.Delete("/nodes/{id}/swarm/nodes/{swarmNodeId}", s.handleSwarmRemoveNode)

			// Host & cluster-wide application migration (import docker run / compose / swarm workloads)
			r.Get("/migrate/scan", s.handleDiscoverAllMigrateApps)
			r.Post("/migrate/import", s.handleImportAllMigrateApps)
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
			r.Get("/projects/{id}/environments", s.handleListEnvironments)
			r.Post("/projects/{id}/environments", s.handleCreateEnvironment)
			r.Patch("/projects/{id}/environments/{envId}", s.handleUpdateEnvironment)
			r.Delete("/projects/{id}/environments/{envId}", s.handleDeleteEnvironment)

			// Services, Deployments, Rollback, Webhooks, Logs, Terminal & Domains
			r.Get("/services", s.handleListAllServices)
			r.Post("/projects/{id}/services", s.handleCreateService)
			r.Post("/projects/{id}/databases", s.handleCreateDatabase)
			r.Get("/services/{id}", s.handleGetService)
			r.Get("/services/{id}/status", s.handleScopedServiceStatus)
			r.Get("/services/{id}/configuration", s.handleScopedServiceConfiguration)
			r.Patch("/services/{id}", s.handleUpdateService)
			r.Delete("/services/{id}", s.handleDeleteService)
			r.Post("/services/{id}/deploy", s.handleDeployService)
			r.Post("/services/{id}/rollback", s.handleRollbackService)
			r.Post("/services/{id}/scale", s.handleScaleService)
			r.Get("/services/{id}/tasks", s.handleListServiceTasks)
			r.Get("/services/{id}/swarm-nodes", s.handleGetServiceSwarmNodes)
			r.Post("/services/{id}/storage-node", s.handlePinServiceStorageNode)
			r.Get("/services/{id}/ws", s.handleServiceLiveWS)
			r.Post("/services/{id}/backups/run", s.handleRunBackupNow)
			r.Post("/services/{id}/webhook/regenerate", s.handleRegenerateWebhook)
			r.Post("/services/{id}/actions/{action}", s.handleServiceAction)
			r.Get("/services/{id}/deployments", s.handleListServiceDeployments)
			r.Get("/services/{id}/logs/stream", s.handleStreamServiceLogs)
			r.Get("/services/{id}/terminal", s.handleServiceTerminalWS)
			r.Get("/services/{id}/files", s.handleListServiceFiles)
			r.Get("/services/{id}/files/content", s.handleReadServiceFile)
			r.Put("/services/{id}/files/content", s.handleWriteServiceFile)
			r.Post("/services/{id}/files/mkdir", s.handleMkdirServiceFile)
			r.Delete("/services/{id}/files", s.handleDeleteServiceFile)
			r.Get("/services/{id}/domains", s.handleListServiceDomains)
			r.Post("/services/{id}/domains", s.handleCreateDomain)
			r.Get("/services/{id}/configmaps", s.handleListServiceConfigRefs)
			r.Put("/services/{id}/configmaps", s.handleUpdateServiceConfigRefs)
			r.Get("/domains/{id}/dns", s.handleCheckDomainDNS)
			r.Patch("/domains/{id}", s.handleUpdateDomain)
			r.Post("/domains/{id}/tls/retry", s.handleRetryDomainTLS)
			r.Delete("/domains/{id}", s.handleDeleteDomain)

			r.Get("/deployments", s.handleListRecentDeployments)
			r.Post("/deployments/{id}/cancel", s.handleCancelDeployment)
			r.Get("/deployments/{id}/logs/stream", s.handleStreamDeploymentLogs)

			// 3-Tier Monitoring & Alerts
			r.Get("/monitoring/live", s.handleMonitoringLive)
			r.Get("/monitoring/stream", s.handleMonitoringStream)
			r.Get("/monitoring/servers", s.handleListMonitorServers)
			r.Get("/monitoring/servers/{serverId}", s.handleGetMonitorServer)
			r.Put("/monitoring/servers/{serverId}/traffic-config", s.handleUpdateServerTrafficConfig)
			r.Get("/monitoring/services", s.handleServiceMonitoring)
			r.Get("/monitoring/control-plane", s.handleControlPlaneMonitoring)
			r.Get("/monitoring/hosts/{nodeId}", s.handleHostMetrics)
			r.Get("/monitoring/containers", s.handleContainerMetrics)
			r.Get("/monitoring/apps", s.handleAppMetrics)

			r.Get("/alerts/rules", s.handleListAlertRules)
			r.Post("/alerts/rules", s.handleCreateAlertRule)
			r.Patch("/alerts/rules/{id}", s.handleToggleAlertRule)
			r.Delete("/alerts/rules/{id}", s.handleDeleteAlertRule)
			r.Get("/alerts/events", s.handleListAlertEvents)

			// Notification Channels
			r.Get("/notifications/channels", s.handleListNotificationChannels)
			r.Post("/notifications/channels", s.handleCreateNotificationChannel)
			r.Patch("/notifications/channels/{id}", s.handleUpdateNotificationChannel)
			r.Delete("/notifications/channels/{id}", s.handleDeleteNotificationChannel)
			r.Post("/notifications/channels/test", s.handleTestNotificationChannel)

			// Business Cron Jobs
			r.Get("/cron-jobs", s.handleListCronJobs)
			r.Post("/cron-jobs", s.handleCreateCronJob)
			r.Patch("/cron-jobs/{id}", s.handleUpdateCronJob)
			r.Delete("/cron-jobs/{id}", s.handleDeleteCronJob)
			r.Post("/cron-jobs/{id}/run", s.handleRunCronJobNow)
			r.Get("/cron-jobs/{id}/runs", s.handleListCronRuns)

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
	clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if clean == "" || clean == "." {
		clean = "index.html"
	}
	if f, err := s.webFS.Open(clean); err == nil {
		defer f.Close()
		if stat, err := f.Stat(); err == nil && !stat.IsDir() {
			if strings.HasPrefix(clean, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else if clean == "index.html" {
				w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
			} else {
				w.Header().Set("Cache-Control", "public, max-age=3600")
			}
			serveStaticAsset(w, r, clean, f)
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
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	serveStaticAsset(w, r, "index.html", indexFile)
}

func isCompressibleAsset(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".js", ".mjs", ".css", ".html", ".svg", ".json", ".txt", ".xml", ".map":
		return true
	default:
		return false
	}
}

func serveStaticAsset(w http.ResponseWriter, r *http.Request, name string, f fs.File) {
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if isCompressibleAsset(name) && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") && r.Method != http.MethodHead {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Add("Vary", "Accept-Encoding")
		gz, err := gzip.NewWriterLevel(w, gzip.DefaultCompression)
		if err == nil {
			defer gz.Close()
			_, _ = io.Copy(gz, f)
			return
		}
	}
	if rs, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(w, r, path.Base(name), time.Time{}, rs)
		return
	}
	_, _ = io.Copy(w, f)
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

func inferAuditResourceName(detail map[string]any) string {
	for _, key := range []string{"resource_name", "name", "host", "email", "filename", "template", "tool"} {
		if raw, ok := detail[key]; ok {
			if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func (s *Server) audit(r *http.Request, action, resourceType, resourceID string, detail map[string]any) {
	s.auditEvent(r, store.AuditLog{
		Action:       action,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Status:       "success",
	}, detail)
}

func (s *Server) auditEvent(r *http.Request, entry store.AuditLog, detail map[string]any) {
	u := auth.UserFromContext(r.Context())
	meta := auth.AuditMetaFromContext(r.Context())

	if entry.UserID == "" {
		if u != nil {
			entry.UserID = u.ID
			if entry.UserEmail == "" {
				entry.UserEmail = u.Email
			}
			if entry.UserName == "" {
				entry.UserName = u.Name
			}
		} else {
			entry.UserID = "system"
			if entry.UserEmail == "" {
				entry.UserEmail = "system"
			}
		}
	}
	if entry.Status == "" {
		entry.Status = "success"
	}
	if entry.Source == "" {
		if meta.Source != "" {
			entry.Source = meta.Source
		} else {
			entry.Source = "web"
		}
	}
	if entry.IP == "" {
		entry.IP = clientIP(r)
	}
	if entry.UserAgent == "" {
		entry.UserAgent = r.UserAgent()
	}

	var payload map[string]any
	if len(detail) > 0 {
		payload = make(map[string]any, len(detail)+1)
		for k, v := range detail {
			payload[k] = v
		}
	}
	if meta.TokenName != "" {
		if payload == nil {
			payload = map[string]any{}
		}
		if _, exists := payload["api_token"]; !exists {
			payload["api_token"] = meta.TokenName
		}
	}
	if meta.TokenID != "" {
		if payload == nil {
			payload = map[string]any{}
		}
		payload["api_token_id"] = meta.TokenID
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if _, exists := payload["confirmed"]; !exists {
				payload["confirmed"] = r.Header.Get("X-TinyPass-Confirm-Change") == "true"
			}
		}
	}
	if entry.ResourceName == "" && payload != nil {
		entry.ResourceName = inferAuditResourceName(payload)
	}
	if entry.DetailJSON == "" {
		if len(payload) > 0 {
			raw, _ := json.Marshal(payload)
			entry.DetailJSON = string(raw)
		} else {
			entry.DetailJSON = "{}"
		}
	}

	s.store.RecordAudit(r.Context(), entry)
}
