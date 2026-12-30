package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/backup"
	"github.com/tinypass/tinypass/internal/config"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/monitor"
	"github.com/tinypass/tinypass/internal/queue"
	"github.com/tinypass/tinypass/internal/store"
	"github.com/tinypass/tinypass/internal/templates"
)

// ToolDef describes a single executable tinyPass tool exposed via both external MCP and internal AI Assistant.
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Mutating    bool           `json:"mutating"`
	Handler     func(ctx context.Context, u *store.User, args map[string]any) (any, error) `json:"-"`
}

// ResourceDef describes a read-only MCP resource URI.
type ResourceDef struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description"`
	MimeType    string `json:"mimeType"`
}

// Engine holds tinyPass dependencies and executes MCP tools/resources under authenticated RBAC context.
type Engine struct {
	cfg     *config.Config
	version string
	store   *store.Store
	hub     *hub.Hub
	queue   *queue.Manager
	monitor *monitor.Service
	logger  *slog.Logger

	tools     []ToolDef
	toolMap   map[string]ToolDef
	resources []ResourceDef
}

// NewEngine initializes the unified MCP + AI Tool Registry.
func NewEngine(
	cfg *config.Config,
	version string,
	st *store.Store,
	h *hub.Hub,
	q *queue.Manager,
	mon *monitor.Service,
	logger *slog.Logger,
) *Engine {
	e := &Engine{
		cfg:     cfg,
		version: version,
		store:   st,
		hub:     h,
		queue:   q,
		monitor: mon,
		logger:  logger,
		toolMap: make(map[string]ToolDef),
	}
	e.registerTools()
	e.resources = []ResourceDef{
		{
			URI:         "tinypass://overview",
			Name:        "Platform Overview",
			Description: "Live tinyPass control plane health, cluster counts, firing alerts, and host telemetry summary.",
			MimeType:    "application/json",
		},
		{
			URI:         "tinypass://nodes",
			Name:        "Managed Servers",
			Description: "All registered server nodes with Docker status and live CPU/Memory/Disk/Network metrics.",
			MimeType:    "application/json",
		},
		{
			URI:         "tinypass://projects",
			Name:        "Projects & Services Inventory",
			Description: "All projects and services managed by tinyPass.",
			MimeType:    "application/json",
		},
		{
			URI:         "tinypass://alerts",
			Name:        "Alerts & Incidents",
			Description: "Configured alert rules and recent alert events.",
			MimeType:    "application/json",
		},
	}
	return e
}

func (e *Engine) Tools() []ToolDef {
	return e.tools
}

func (e *Engine) Resources() []ResourceDef {
	return e.resources
}

// CallTool invokes a named tool with RBAC checks and audit logging for mutating actions.
func (e *Engine) CallTool(ctx context.Context, u *store.User, name string, args map[string]any) (any, error) {
	if u == nil {
		return nil, errors.New("authentication required")
	}
	td, ok := e.toolMap[name]
	if !ok {
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
	if args == nil {
		args = map[string]any{}
	}
	res, err := td.Handler(ctx, u, args)
	if td.Mutating {
		meta := auth.AuditMetaFromContext(ctx)
		source := meta.Source
		if source == "" {
			source = "mcp"
		}
		status := "success"
		errMsg := ""
		if err != nil {
			status = "failed"
			errMsg = err.Error()
		}
		detail, _ := json.Marshal(map[string]any{"tool": name, "args": redactArgs(args)})
		resName := name
		if n := strings.TrimSpace(strArg(args, "name")); n != "" {
			resName = n
		} else if h := strings.TrimSpace(strArg(args, "host")); h != "" {
			resName = h
		}
		e.store.RecordAudit(ctx, store.AuditLog{
			UserID:       u.ID,
			UserEmail:    u.Email,
			UserName:     u.Name,
			Action:       "mcp.tool." + name,
			ResourceType: "mcp",
			ResourceID:   name,
			ResourceName: resName,
			Status:       status,
			Source:       source,
			DetailJSON:   string(detail),
			ErrorMsg:     errMsg,
			IP:           meta.IP,
			UserAgent:    meta.UserAgent,
		})
	}
	return res, err
}

// ReadResource reads a tinypass:// MCP resource URI as JSON text.
func (e *Engine) ReadResource(ctx context.Context, u *store.User, uri string) (string, error) {
	if u == nil {
		return "", errors.New("authentication required")
	}
	var (
		data any
		err  error
	)
	switch uri {
	case "tinypass://overview":
		data, err = e.toolGetOverview(ctx, u, nil)
	case "tinypass://nodes":
		data, err = e.toolListNodes(ctx, u, nil)
	case "tinypass://projects":
		projects, perr := e.store.ListProjectsForUser(ctx, u.ID, u.GlobalRole)
		if perr != nil {
			return "", perr
		}
		services, serr := e.store.ListAllServices(ctx, "")
		if serr != nil {
			return "", serr
		}
		data = map[string]any{"projects": projects, "services": summarizeServices(services)}
	case "tinypass://alerts":
		data, err = e.toolListAlerts(ctx, u, nil)
	default:
		return "", fmt.Errorf("resource not found: %s", uri)
	}
	if err != nil {
		return "", err
	}
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (e *Engine) addTool(td ToolDef) {
	e.tools = append(e.tools, td)
	e.toolMap[td.Name] = td
}

func (e *Engine) registerTools() {
	e.addTool(ToolDef{
		Name:        "get_overview",
		Description: "Get tinyPass platform overview: node online counts, projects, running/total services, firing alerts, and live resource snapshot.",
		InputSchema: objSchema(nil, nil),
		Handler:     e.toolGetOverview,
	})

	e.addTool(ToolDef{
		Name:        "list_nodes",
		Description: "List all managed servers/nodes with online status, host IP, Docker availability, OS/CPU/RAM info, and live CPU/Memory/Disk/Network metrics.",
		InputSchema: objSchema(nil, nil),
		Handler:     e.toolListNodes,
	})

	e.addTool(ToolDef{
		Name:        "list_projects",
		Description: "List all projects accessible to the authenticated user.",
		InputSchema: objSchema(nil, nil),
		Handler:     e.toolListProjects,
	})

	e.addTool(ToolDef{
		Name:        "create_project",
		Description: "Create a new tinyPass project to organize applications and databases.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"name":        strProp("Project name (required)"),
			"description": strProp("Optional project description"),
		}, []string{"name"}),
		Handler: e.toolCreateProject,
	})

	e.addTool(ToolDef{
		Name:        "list_services",
		Description: "List services across all projects or filtered by project_id, including type, image, Swarm replicas, status, domains, and published ports.",
		InputSchema: objSchema(map[string]any{
			"project_id": strProp("Optional project ID to filter services"),
		}, nil),
		Handler: e.toolListServices,
	})

	e.addTool(ToolDef{
		Name:        "get_service_detail",
		Description: "Inspect detailed configuration of a service: source/image, Swarm replicas, update order, CPU/memory quotas, mounts, published ports, domains, env variable keys (values redacted), live Swarm tasks, and recent deployments.",
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Service ID (required)"),
		}, []string{"service_id"}),
		Handler: e.toolGetServiceDetail,
	})

	e.addTool(ToolDef{
		Name:        "create_service",
		Description: "Create a new Docker Swarm application service or managed database (postgres, mysql, mariadb, redis, mongo) in a project, with optional immediate deployment.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"project_id":  strProp("Target project ID (required)"),
			"name":        strProp("Service name, e.g. 'web-api' or 'app-redis' (required)"),
			"node_id":     strProp("Target server node ID (defaults to first Docker-enabled online node)"),
			"type":        enumProp("Service type", []string{"app", "database", "compose"}),
			"image":       strProp("Docker image for app services, e.g. 'nginx:alpine'"),
			"db_engine":   enumProp("Database engine when type='database'", []string{"postgres", "mysql", "mariadb", "redis", "mongo"}),
			"replicas":    intProp("Docker Swarm replica count (default 1)"),
			"env_vars":    strProp("Newline-separated KEY=VALUE environment variables"),
			"command":     strProp("Optional custom container command"),
			"ports": map[string]any{
				"type":        "array",
				"description": "Optional published port mappings",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"host_port":      intProp("Published host port"),
						"container_port": intProp("Target container port"),
						"protocol":       enumProp("Protocol", []string{"tcp", "udp"}),
						"publish_mode":   enumProp("Swarm publish mode", []string{"ingress", "host"}),
					},
					"required": []string{"container_port"},
				},
			},
			"volumes": map[string]any{
				"type":        "array",
				"description": "Optional volume or host bind mounts",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"type":      enumProp("Mount type", []string{"volume", "bind"}),
						"source":    strProp("Volume name or absolute host path"),
						"target":    strProp("Container mount path"),
						"read_only": boolProp("Mount read-only"),
					},
					"required": []string{"source", "target"},
				},
			},
			"auto_deploy": boolProp("If true, immediately queue a deployment after creation (default true)"),
		}, []string{"project_id", "name"}),
		Handler: e.toolCreateService,
	})

	e.addTool(ToolDef{
		Name:        "update_service",
		Description: "Update an existing service's configuration (image, replicas, env_vars, command, workdir, CPU/memory limits, update_order, ports, or volumes). Only provided fields are modified.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"service_id":   strProp("Service ID to update (required)"),
			"image":        strProp("New Docker image tag"),
			"replicas":     intProp("Desired Swarm replica count"),
			"env_vars":     strProp("Full newline-separated KEY=VALUE environment variables"),
			"command":      strProp("Custom container startup command"),
			"workdir":      strProp("Working directory inside container"),
			"cpu_limit":    numProp("CPU core limit, e.g. 1.0"),
			"mem_limit_mb": intProp("Memory limit in MB, e.g. 512"),
			"update_order": enumProp("Swarm rolling update order", []string{"start-first", "stop-first"}),
			"deploy_now":   boolProp("If true, trigger a rolling deployment right after saving"),
		}, []string{"service_id"}),
		Handler: e.toolUpdateService,
	})

	e.addTool(ToolDef{
		Name:        "deploy_service",
		Description: "Trigger a Docker Swarm rolling deployment (or Compose up) for a service.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Service ID to deploy (required)"),
		}, []string{"service_id"}),
		Handler: e.toolDeployService,
	})

	e.addTool(ToolDef{
		Name:        "scale_service",
		Description: "Scale a Docker Swarm service's replica count immediately (0 to 50).",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Service ID (required)"),
			"replicas":   intProp("Target number of replicas (0-50)"),
		}, []string{"service_id", "replicas"}),
		Handler: e.toolScaleService,
	})

	e.addTool(ToolDef{
		Name:        "service_action",
		Description: "Control a service's runtime lifecycle: start, stop, or rolling restart.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Service ID (required)"),
			"action":     enumProp("Lifecycle action", []string{"start", "stop", "restart"}),
		}, []string{"service_id", "action"}),
		Handler: e.toolServiceAction,
	})

	e.addTool(ToolDef{
		Name:        "get_service_tasks",
		Description: "Inspect live Docker Swarm replica tasks (slot, state, desired state, node, container ID, error message) for a service.",
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Service ID (required)"),
		}, []string{"service_id"}),
		Handler: e.toolGetServiceTasks,
	})

	e.addTool(ToolDef{
		Name:        "get_service_logs",
		Description: "Fetch recent runtime stdout/stderr logs from a service's Docker Swarm tasks or containers for troubleshooting.",
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Service ID (required)"),
			"tail":       intProp("Number of trailing log lines to fetch (default 80, max 300)"),
		}, []string{"service_id"}),
		Handler: e.toolGetServiceLogs,
	})

	e.addTool(ToolDef{
		Name:        "get_deployment_logs",
		Description: "Read build and deployment logs for a specific deployment_id or the latest deployment of a service_id.",
		InputSchema: objSchema(map[string]any{
			"deployment_id": strProp("Optional specific deployment ID"),
			"service_id":    strProp("Optional service ID (reads latest deployment log when deployment_id is omitted)"),
		}, nil),
		Handler: e.toolGetDeploymentLogs,
	})

	e.addTool(ToolDef{
		Name:        "add_domain",
		Description: "Bind a custom domain name (with optional automatic Let's Encrypt HTTPS) to a service and hot-reload the Go reverse proxy.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"service_id":    strProp("Service ID (required)"),
			"host":          strProp("Domain hostname, e.g. 'app.example.com' (required)"),
			"target_port":   intProp("Target container port (default 80)"),
			"https_enabled": boolProp("Enable automatic HTTPS TLS certificate (default true)"),
		}, []string{"service_id", "host"}),
		Handler: e.toolAddDomain,
	})

	e.addTool(ToolDef{
		Name:        "get_monitoring_metrics",
		Description: "Query live and historical monitoring metrics for a server host (CPU, RAM, Disk, Net), a service container (CPU, RAM, Net Rx/Tx, Disk I/O), or L7 app HTTP traffic/latency.",
		InputSchema: objSchema(map[string]any{
			"scope":     enumProp("Metric scope", []string{"host", "container", "app"}),
			"target_id": strProp("Node ID for scope='host', or Service ID for scope='container'/'app'"),
			"range":     enumProp("Time window (default '1h')", []string{"15m", "1h", "6h", "24h", "7d"}),
		}, []string{"scope", "target_id"}),
		Handler: e.toolGetMonitoringMetrics,
	})

	e.addTool(ToolDef{
		Name:        "list_alerts",
		Description: "List configured monitoring alert rules and recent alert events (firing/resolved).",
		InputSchema: objSchema(nil, nil),
		Handler:     e.toolListAlerts,
	})

	e.addTool(ToolDef{
		Name:        "list_templates",
		Description: "List curated one-click self-hosted application templates available in tinyPass (e.g. Uptime Kuma, Gitea, MinIO, n8n, Memos, Vaultwarden).",
		InputSchema: objSchema(nil, nil),
		Handler:     e.toolListTemplates,
	})

	e.addTool(ToolDef{
		Name:        "deploy_template",
		Description: "Deploy a curated one-click application template into a project on a target server node.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"template_id": strProp("Template ID from list_templates (required)"),
			"project_id":  strProp("Target project ID (required)"),
			"node_id":     strProp("Target server node ID (optional, defaults to first Docker-enabled online node)"),
			"name":        strProp("Optional custom service name"),
			"domain":      strProp("Optional domain hostname to bind automatically"),
		}, []string{"template_id", "project_id"}),
		Handler: e.toolDeployTemplate,
	})

	e.addTool(ToolDef{
		Name:        "list_audit_logs",
		Description: "Query platform audit logs (admin/owner only) with optional filters for keyword, category, status, source, action, or resource.",
		InputSchema: objSchema(map[string]any{
			"query":         strProp("Free-text keyword matching user email, action, resource name/ID, IP, or detail"),
			"category":      enumProp("Optional audit category", []string{"auth", "user", "node", "project", "service", "domain", "backup", "alert", "registry", "mcp", "system"}),
			"status":        enumProp("Optional result status", []string{"success", "failed", "denied", "issues"}),
			"source":        enumProp("Optional origin source", []string{"web", "api_token", "mcp", "ai_assistant", "webhook", "system"}),
			"resource_type": strProp("Optional resource type filter"),
			"resource_id":   strProp("Optional resource ID filter"),
			"limit":         intProp("Maximum entries to return (default 20, max 100)"),
		}, nil),
		Handler: e.toolListAuditLogs,
	})
}

// ---- Tool Implementations ----

func (e *Engine) ensureProjectWrite(ctx context.Context, u *store.User, projectID string) error {
	if auth.IsAdmin(u) {
		return nil
	}
	role, err := e.store.GetUserProjectRole(ctx, projectID, u.ID)
	if err != nil {
		return errors.New("access denied to project")
	}
	if role != "developer" && role != "owner" && role != "admin" {
		return errors.New("developer or admin role required for write operations")
	}
	return nil
}

func (e *Engine) ensureProjectRead(ctx context.Context, u *store.User, projectID string) error {
	if auth.IsAdmin(u) {
		return nil
	}
	_, err := e.store.GetUserProjectRole(ctx, projectID, u.ID)
	if err != nil {
		return errors.New("access denied to project")
	}
	return nil
}

func (e *Engine) resolveDefaultNodeID(ctx context.Context, requested string) (string, error) {
	if strings.TrimSpace(requested) != "" {
		return strings.TrimSpace(requested), nil
	}
	nodes, err := e.store.ListNodes(ctx)
	if err != nil {
		return "", err
	}
	visible := store.FilterVisibleNodes(nodes)
	// Prefer online nodes with Docker available
	for _, n := range visible {
		if e.hub.IsNodeOnline(n.ID) && n.DockerAvailable {
			return n.ID, nil
		}
	}
	for _, n := range visible {
		if n.DockerAvailable {
			return n.ID, nil
		}
	}
	if len(visible) > 0 {
		return visible[0].ID, nil
	}
	return "", errors.New("no available server node: control plane has no local Docker engine, please connect a remote server first")
}

func (e *Engine) toolGetOverview(ctx context.Context, u *store.User, _ map[string]any) (any, error) {
	nodes, _ := e.store.ListNodes(ctx)
	nodes = store.FilterVisibleNodes(nodes)
	visibleNodeIDs := make(map[string]struct{}, len(nodes))
	for _, n := range nodes {
		visibleNodeIDs[n.ID] = struct{}{}
	}
	projects, _ := e.store.ListProjectsForUser(ctx, u.ID, u.GlobalRole)
	services, _ := e.store.ListAllServices(ctx, "")
	events, _ := e.store.ListAlertEvents(ctx, 20)
	snap := e.monitor.Snapshot()
	filteredHosts := make(map[string]store.HostMetric, len(snap.Hosts))
	for nid, hm := range snap.Hosts {
		if _, ok := visibleNodeIDs[nid]; ok {
			filteredHosts[nid] = hm
		}
	}
	snap.Hosts = filteredHosts

	onlineNodes, dockerNodes := 0, 0
	for _, n := range nodes {
		if e.hub.IsNodeOnline(n.ID) {
			onlineNodes++
		}
		if n.DockerAvailable {
			dockerNodes++
		}
	}
	runningServices := 0
	for _, s := range services {
		if s.Status == "running" {
			runningServices++
		}
	}
	firingAlerts := 0
	for _, ev := range events {
		if ev.State == "firing" {
			firingAlerts++
		}
	}

	return map[string]any{
		"version":          e.version,
		"db_dialect":       e.store.Dialect(),
		"nodes_total":      len(nodes),
		"nodes_online":     onlineNodes,
		"nodes_docker":     dockerNodes,
		"projects_total":   len(projects),
		"services_total":   len(services),
		"services_running": runningServices,
		"firing_alerts":    firingAlerts,
		"live_hosts":       snap.Hosts,
		"live_containers":  len(snap.Containers),
	}, nil
}

func (e *Engine) toolListNodes(ctx context.Context, _ *store.User, _ map[string]any) (any, error) {
	nodes, err := e.store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	nodes = store.FilterVisibleNodes(nodes)
	snap := e.monitor.Snapshot()
	out := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		status := n.Status
		if e.hub.IsNodeOnline(n.ID) {
			status = "online"
		} else if n.Mode == "remote" {
			status = "offline"
		}
		item := map[string]any{
			"id":               n.ID,
			"name":             n.Name,
			"mode":             n.Mode,
			"host_ip":          n.HostIP,
			"public_ip":        n.PublicIP(),
			"status":           status,
			"docker_available": n.DockerAvailable,
			"agent_version":    n.AgentVersion,
			"labels":           n.Labels,
			"system_info":      n.SystemInfo,
		}
		if hm, ok := snap.Hosts[n.ID]; ok {
			item["live_metrics"] = map[string]any{
				"cpu_pct":        hm.CPUPct,
				"mem_pct":        hm.MemPct,
				"disk_pct":       hm.DiskPct,
				"load1":          hm.Load1,
				"net_rx_bps":     hm.NetRxBps,
				"net_tx_bps":     hm.NetTxBps,
				"disk_read_bps":  hm.DiskReadBps,
				"disk_write_bps": hm.DiskWriteBps,
			}
		}
		out = append(out, item)
	}
	return out, nil
}

func (e *Engine) toolListProjects(ctx context.Context, u *store.User, _ map[string]any) (any, error) {
	return e.store.ListProjectsForUser(ctx, u.ID, u.GlobalRole)
}

func (e *Engine) toolCreateProject(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	name := strings.TrimSpace(strArg(args, "name"))
	if name == "" {
		return nil, errors.New("name is required")
	}
	p := &store.Project{
		Name:        name,
		Description: strings.TrimSpace(strArg(args, "description")),
		CreatedBy:   u.ID,
	}
	if _, err := e.store.CreateProject(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

func (e *Engine) toolListServices(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	projectID := strings.TrimSpace(strArg(args, "project_id"))
	if projectID != "" {
		if err := e.ensureProjectRead(ctx, u, projectID); err != nil {
			return nil, err
		}
		list, err := e.store.ListServicesByProject(ctx, projectID)
		if err != nil {
			return nil, err
		}
		return summarizeServices(list), nil
	}
	projects, err := e.store.ListProjectsForUser(ctx, u.ID, u.GlobalRole)
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]bool, len(projects))
	for _, p := range projects {
		allowed[p.ID] = true
	}
	all, err := e.store.ListAllServices(ctx, "")
	if err != nil {
		return nil, err
	}
	filtered := make([]store.Service, 0, len(all))
	for _, sv := range all {
		if allowed[sv.ProjectID] {
			filtered = append(filtered, sv)
		}
	}
	return summarizeServices(filtered), nil
}

func (e *Engine) toolGetServiceDetail(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	sv, err := e.store.GetServiceByID(ctx, strArg(args, "service_id"))
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	deps, _ := e.store.ListDeployments(ctx, sv.ID, 5)
	tasks, _ := e.hub.ListServiceTasks(ctx, sv)

	envKeys := extractEnvKeys(sv.EnvVars)
	fileMountPaths := make([]string, 0, len(sv.FileMounts))
	for _, fm := range sv.FileMounts {
		fileMountPaths = append(fileMountPaths, fm.MountPath)
	}

	return map[string]any{
		"id":                 sv.ID,
		"project_id":         sv.ProjectID,
		"node_id":            sv.NodeID,
		"name":               sv.Name,
		"type":               sv.Type,
		"db_engine":          sv.DBEngine,
		"source_type":        sv.SourceType,
		"image":              sv.Image,
		"git_url":            sv.GitURL,
		"git_branch":         sv.GitBranch,
		"status":             sv.Status,
		"replicas":           sv.Replicas,
		"update_order":       sv.UpdateOrder,
		"command":            sv.Command,
		"workdir":            sv.Workdir,
		"cpu_limit":          sv.CPULimit,
		"cpu_reservation":    sv.CPUReservation,
		"mem_limit_mb":       sv.MemLimitMB,
		"mem_reservation_mb": sv.MemReservationMB,
		"restart_policy":     sv.RestartPolicy,
		"healthcheck_path":   sv.HealthcheckPath,
		"healthcheck_port":   sv.HealthcheckPort,
		"domains":            sv.Domains,
		"ports":              sv.Ports,
		"volumes":            sv.Volumes,
		"file_mount_paths":   fileMountPaths,
		"env_keys":           envKeys,
		"custom_labels":      sv.CustomLabels,
		"swarm_tasks":        tasks,
		"recent_deployments": deps,
	}, nil
}

func (e *Engine) toolCreateService(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	projectID := strings.TrimSpace(strArg(args, "project_id"))
	name := strings.TrimSpace(strArg(args, "name"))
	if projectID == "" || name == "" {
		return nil, errors.New("project_id and name are required")
	}
	if err := e.ensureProjectWrite(ctx, u, projectID); err != nil {
		return nil, err
	}
	nodeID, err := e.resolveDefaultNodeID(ctx, strArg(args, "node_id"))
	if err != nil {
		return nil, err
	}

	svcType := strArg(args, "type")
	if svcType == "" {
		if strArg(args, "db_engine") != "" {
			svcType = "database"
		} else {
			svcType = "app"
		}
	}
	replicas := intArg(args, "replicas", 1)
	if replicas < 1 {
		replicas = 1
	}

	envID := ""
	if env, eerr := e.store.GetDefaultEnvironment(ctx, projectID); eerr == nil && env != nil {
		envID = env.ID
	}

	sv := &store.Service{
		ProjectID:     projectID,
		EnvironmentID: envID,
		NodeID:        nodeID,
		Name:          name,
		Type:          svcType,
		DBEngine:      strArg(args, "db_engine"),
		SourceType:    "image",
		Image:         strings.TrimSpace(strArg(args, "image")),
		EnvVars:       strArg(args, "env_vars"),
		Command:       strings.TrimSpace(strArg(args, "command")),
		Replicas:      replicas,
		UpdateOrder:   "start-first",
		RestartPolicy: "unless-stopped",
		ZeroDowntime:  true,
		Status:        "stopped",
	}

	if rawPorts, ok := args["ports"]; ok && rawPorts != nil {
		b, _ := json.Marshal(rawPorts)
		_ = json.Unmarshal(b, &sv.Ports)
	}
	if rawVols, ok := args["volumes"]; ok && rawVols != nil {
		b, _ := json.Marshal(rawVols)
		_ = json.Unmarshal(b, &sv.Volumes)
	}

	if sv.Type == "database" {
		if sv.DBEngine == "" {
			return nil, errors.New("db_engine is required for database services")
		}
		if err := backup.ApplyDatabasePreset(sv, 0); err != nil {
			return nil, err
		}
	} else if sv.Type == "app" && sv.Image == "" {
		return nil, errors.New("image is required for app services")
	}

	if err := e.store.CreateService(ctx, sv); err != nil {
		return nil, err
	}

	autoDeploy := boolArg(args, "auto_deploy", true)
	var dep *store.Deployment
	if autoDeploy {
		dep, _ = e.queue.Enqueue(ctx, sv, "mcp", u.Email)
	}

	return map[string]any{
		"service_id":    sv.ID,
		"name":          sv.Name,
		"type":          sv.Type,
		"image":         sv.Image,
		"node_id":       sv.NodeID,
		"replicas":      sv.Replicas,
		"deployment_id": deploymentIDOrEmpty(dep),
		"status":        sv.Status,
	}, nil
}

func (e *Engine) toolUpdateService(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	sv, err := e.store.GetServiceByID(ctx, strArg(args, "service_id"))
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}

	if v, ok := args["image"].(string); ok && strings.TrimSpace(v) != "" {
		sv.Image = strings.TrimSpace(v)
	}
	if _, ok := args["replicas"]; ok {
		r := intArg(args, "replicas", sv.Replicas)
		if r >= 0 && r <= 50 {
			sv.Replicas = r
		}
	}
	if v, ok := args["env_vars"].(string); ok {
		sv.EnvVars = v
	}
	if v, ok := args["command"].(string); ok {
		sv.Command = strings.TrimSpace(v)
	}
	if v, ok := args["workdir"].(string); ok {
		sv.Workdir = strings.TrimSpace(v)
	}
	if _, ok := args["cpu_limit"]; ok {
		sv.CPULimit = floatArg(args, "cpu_limit", sv.CPULimit)
	}
	if _, ok := args["mem_limit_mb"]; ok {
		sv.MemLimitMB = int64(intArg(args, "mem_limit_mb", int(sv.MemLimitMB)))
	}
	if v, ok := args["update_order"].(string); ok && (v == "start-first" || v == "stop-first") {
		sv.UpdateOrder = v
	}

	if err := e.store.UpdateService(ctx, sv); err != nil {
		return nil, err
	}

	var dep *store.Deployment
	if boolArg(args, "deploy_now", false) {
		dep, _ = e.queue.Enqueue(ctx, sv, "mcp", u.Email)
	}

	return map[string]any{
		"service_id":    sv.ID,
		"updated":       true,
		"image":         sv.Image,
		"replicas":      sv.Replicas,
		"deployment_id": deploymentIDOrEmpty(dep),
	}, nil
}

func (e *Engine) toolDeployService(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	sv, err := e.store.GetServiceByID(ctx, strArg(args, "service_id"))
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	dep, err := e.queue.Enqueue(ctx, sv, "mcp", u.Email)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"deployment_id": dep.ID,
		"service_id":    sv.ID,
		"service_name":  sv.Name,
		"node_id":       sv.NodeID,
		"status":        dep.Status,
	}, nil
}

func (e *Engine) toolScaleService(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	sv, err := e.store.GetServiceByID(ctx, strArg(args, "service_id"))
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	replicas := intArg(args, "replicas", 1)
	if replicas < 0 || replicas > 50 {
		return nil, errors.New("replicas must be between 0 and 50")
	}
	sv.Replicas = replicas
	if err := e.store.UpdateService(ctx, sv); err != nil {
		return nil, err
	}
	if err := e.hub.ServiceAction(ctx, sv, "scale"); err != nil {
		return nil, err
	}
	status := "running"
	if replicas == 0 {
		status = "stopped"
	}
	_ = e.store.UpdateServiceRuntime(ctx, sv.ID, status, sv.ContainerID, sv.CurrentDeploymentID)
	return map[string]any{"service_id": sv.ID, "replicas": replicas, "status": status}, nil
}

func (e *Engine) toolServiceAction(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	sv, err := e.store.GetServiceByID(ctx, strArg(args, "service_id"))
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	action := strArg(args, "action")
	switch action {
	case "start", "stop", "restart":
	default:
		return nil, errors.New("action must be start, stop, or restart")
	}
	if err := e.hub.ServiceAction(ctx, sv, action); err != nil {
		return nil, err
	}
	newStatus := "running"
	if action == "stop" {
		newStatus = "stopped"
	}
	_ = e.store.UpdateServiceRuntime(ctx, sv.ID, newStatus, sv.ContainerID, sv.CurrentDeploymentID)
	return map[string]any{"service_id": sv.ID, "action": action, "status": newStatus}, nil
}

func (e *Engine) toolGetServiceTasks(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	sv, err := e.store.GetServiceByID(ctx, strArg(args, "service_id"))
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	tasks, err := e.hub.ListServiceTasks(ctx, sv)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"service_id":       sv.ID,
		"service_name":     sv.Name,
		"desired_replicas": sv.Replicas,
		"tasks":            tasks,
	}, nil
}

func (e *Engine) toolGetServiceLogs(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	sv, err := e.store.GetServiceByID(ctx, strArg(args, "service_id"))
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	tail := intArg(args, "tail", 80)
	if tail <= 0 {
		tail = 80
	}
	if tail > 300 {
		tail = 300
	}
	logCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	var lines []string
	err = e.hub.StreamServiceLogs(logCtx, sv, tail, false, func(line string) {
		lines = append(lines, line)
	})
	if err != nil && len(lines) == 0 {
		return nil, err
	}
	return map[string]any{
		"service_id": sv.ID,
		"line_count": len(lines),
		"logs":       strings.Join(lines, "\n"),
	}, nil
}

func (e *Engine) toolGetDeploymentLogs(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	depID := strings.TrimSpace(strArg(args, "deployment_id"))
	serviceID := strings.TrimSpace(strArg(args, "service_id"))

	var (
		dep *store.Deployment
		err error
	)
	if depID != "" {
		dep, err = e.store.GetDeploymentByID(ctx, depID)
		if err != nil {
			return nil, err
		}
	} else if serviceID != "" {
		deps, derr := e.store.ListDeployments(ctx, serviceID, 1)
		if derr != nil || len(deps) == 0 {
			return nil, errors.New("no deployments found for service")
		}
		dep = &deps[0]
	} else {
		return nil, errors.New("provide either deployment_id or service_id")
	}

	sv, err := e.store.GetServiceByID(ctx, dep.ServiceID)
	if err == nil {
		if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
			return nil, err
		}
	}

	raw, err := os.ReadFile(dep.LogPath)
	logText := ""
	if err == nil {
		logText = string(raw)
		if len(logText) > 12000 {
			logText = "...(truncated)...\n" + logText[len(logText)-12000:]
		}
	}
	return map[string]any{
		"deployment_id": dep.ID,
		"service_id":    dep.ServiceID,
		"status":        dep.Status,
		"error_msg":     dep.ErrorMsg,
		"image_tag":     dep.ImageTag,
		"started_at":    dep.StartedAt,
		"finished_at":   dep.FinishedAt,
		"logs":          logText,
	}, nil
}

func (e *Engine) toolAddDomain(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	sv, err := e.store.GetServiceByID(ctx, strArg(args, "service_id"))
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	host := strings.ToLower(strings.TrimSpace(strArg(args, "host")))
	if host == "" {
		return nil, errors.New("host is required")
	}
	port := intArg(args, "target_port", 80)
	if port <= 0 {
		port = 80
	}
	d := &store.Domain{
		ServiceID:    sv.ID,
		Host:         host,
		PathPrefix:   "/",
		TargetPort:   port,
		HTTPSEnabled: boolArg(args, "https_enabled", true),
	}
	if err := e.store.CreateDomain(ctx, d); err != nil {
		return nil, err
	}
	_ = e.hub.SyncNodeRoutes(ctx, sv.NodeID)
	return d, nil
}

func (e *Engine) toolGetMonitoringMetrics(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	scope := strArg(args, "scope")
	targetID := strings.TrimSpace(strArg(args, "target_id"))
	rangeStr := strArg(args, "range")
	if rangeStr == "" {
		rangeStr = "1h"
	}

	now := time.Now().Unix()
	var durSec int64 = 3600
	gran := "1m"
	switch rangeStr {
	case "15m":
		durSec, gran = 900, "5s"
	case "1h":
		durSec, gran = 3600, "1m"
	case "6h":
		durSec, gran = 6*3600, "5m"
	case "24h":
		durSec, gran = 24*3600, "5m"
	case "7d":
		durSec, gran = 7*24*3600, "1h"
	}
	from := now - durSec

	switch scope {
	case "host":
		if gran == "5s" {
			pts := e.monitor.LiveHostSeries(targetID, from)
			return map[string]any{"scope": "host", "node_id": targetID, "range": rangeStr, "points": compactHostMetrics(pts)}, nil
		}
		pts, err := e.store.QueryHostMetrics(ctx, targetID, gran, from, now)
		if err != nil {
			return nil, err
		}
		if len(pts) == 0 {
			pts = e.monitor.LiveHostSeries(targetID, from)
		}
		return map[string]any{"scope": "host", "node_id": targetID, "range": rangeStr, "points": compactHostMetrics(pts)}, nil

	case "container":
		sv, err := e.store.GetServiceByID(ctx, targetID)
		if err == nil {
			if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
				return nil, err
			}
		}
		if gran == "5s" {
			pts := e.monitor.LiveContainerSeries(targetID, "", from)
			return map[string]any{"scope": "container", "service_id": targetID, "range": rangeStr, "points": compactContainerMetrics(pts)}, nil
		}
		pts, err := e.store.QueryContainerMetrics(ctx, targetID, "", gran, from, now)
		if err != nil {
			return nil, err
		}
		if len(pts) == 0 {
			pts = e.monitor.LiveContainerSeries(targetID, "", from)
		}
		return map[string]any{"scope": "container", "service_id": targetID, "range": rangeStr, "points": compactContainerMetrics(pts)}, nil

	case "app":
		pts := e.monitor.LiveAppSeries(targetID, from)
		samples := e.monitor.RecentSamples(targetID, 15)
		return map[string]any{"scope": "app", "service_id": targetID, "range": rangeStr, "points": pts, "recent_anomalies": samples}, nil

	default:
		return nil, errors.New("scope must be host, container, or app")
	}
}

func (e *Engine) toolListAlerts(ctx context.Context, _ *store.User, _ map[string]any) (any, error) {
	rules, err := e.store.ListAlertRules(ctx)
	if err != nil {
		return nil, err
	}
	events, err := e.store.ListAlertEvents(ctx, 30)
	if err != nil {
		return nil, err
	}
	return map[string]any{"rules": rules, "recent_events": events}, nil
}

func (e *Engine) toolListTemplates(_ context.Context, _ *store.User, _ map[string]any) (any, error) {
	cat := templates.BuiltinCatalog()
	out := make([]map[string]any, 0, len(cat))
	for _, tpl := range cat {
		out = append(out, map[string]any{
			"id":             tpl.ID,
			"name":           tpl.Name,
			"category":       tpl.Category,
			"tag":            tpl.Tag,
			"description":    tpl.Description,
			"description_zh": tpl.DescriptionZH,
			"service_type":   tpl.ServiceType,
			"image":          tpl.Image,
			"default_port":   tpl.DefaultPort,
		})
	}
	return out, nil
}

func (e *Engine) toolDeployTemplate(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	tplID := strings.TrimSpace(strArg(args, "template_id"))
	projectID := strings.TrimSpace(strArg(args, "project_id"))
	if tplID == "" || projectID == "" {
		return nil, errors.New("template_id and project_id are required")
	}
	if err := e.ensureProjectWrite(ctx, u, projectID); err != nil {
		return nil, err
	}

	var matched *templates.Template
	for _, tpl := range templates.BuiltinCatalog() {
		if tpl.ID == tplID {
			tCopy := tpl
			matched = &tCopy
			break
		}
	}
	if matched == nil {
		return nil, fmt.Errorf("template %q not found", tplID)
	}

	nodeID, err := e.resolveDefaultNodeID(ctx, strArg(args, "node_id"))
	if err != nil {
		return nil, err
	}

	svcName := strings.TrimSpace(strArg(args, "name"))
	if svcName == "" {
		svcName = matched.ID
	}

	var envLines []string
	for _, f := range matched.EnvFields {
		if f.Default != "" {
			envLines = append(envLines, f.Key+"="+f.Default)
		}
	}

	var vols []store.VolumeMount
	for _, v := range matched.Volumes {
		parts := strings.SplitN(v, ":", 2)
		if len(parts) == 2 {
			vols = append(vols, store.VolumeMount{Type: "volume", Source: parts[0], Target: parts[1]})
		}
	}

	envID := ""
	if env, eerr := e.store.GetDefaultEnvironment(ctx, projectID); eerr == nil && env != nil {
		envID = env.ID
	}

	sv := &store.Service{
		ProjectID:     projectID,
		EnvironmentID: envID,
		NodeID:        nodeID,
		Name:          svcName,
		Type:          matched.ServiceType,
		SourceType:    "image",
		Image:         matched.Image,
		ComposeYAML:   matched.ComposeYAML,
		EnvVars:       strings.Join(envLines, "\n"),
		Volumes:       vols,
		Replicas:      1,
		UpdateOrder:   "start-first",
		RestartPolicy: "unless-stopped",
		ZeroDowntime:  true,
		Status:        "stopped",
	}
	if err := e.store.CreateService(ctx, sv); err != nil {
		return nil, err
	}

	domainHost := strings.ToLower(strings.TrimSpace(strArg(args, "domain")))
	if domainHost != "" {
		port := matched.DefaultPort
		if port <= 0 {
			port = 80
		}
		_ = e.store.CreateDomain(ctx, &store.Domain{
			ServiceID:     sv.ID,
			Host:          domainHost,
			PathPrefix:    "/",
			TargetPort:    port,
			TargetService: matched.TargetService,
			HTTPSEnabled:  true,
		})
	}

	dep, err := e.queue.Enqueue(ctx, sv, "mcp-template", u.Email)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"service_id":    sv.ID,
		"name":          sv.Name,
		"template":      matched.Name,
		"node_id":       nodeID,
		"deployment_id": dep.ID,
		"domain":        domainHost,
	}, nil
}

// ---- Helpers ----

func summarizeServices(list []store.Service) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, sv := range list {
		var hosts []string
		for _, d := range sv.Domains {
			hosts = append(hosts, d.Host)
		}
		out = append(out, map[string]any{
			"id":         sv.ID,
			"project_id": sv.ProjectID,
			"node_id":    sv.NodeID,
			"name":       sv.Name,
			"type":       sv.Type,
			"db_engine":  sv.DBEngine,
			"image":      sv.Image,
			"replicas":   sv.Replicas,
			"status":     sv.Status,
			"domains":    hosts,
			"ports":      sv.Ports,
		})
	}
	return out
}

func extractEnvKeys(raw string) []string {
	var keys []string
	for _, line := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if idx := strings.Index(t, "="); idx > 0 {
			keys = append(keys, strings.TrimSpace(t[:idx]))
		}
	}
	return keys
}

func redactArgs(args map[string]any) map[string]any {
	out := make(map[string]any, len(args))
	for k, v := range args {
		kl := strings.ToLower(k)
		if strings.Contains(kl, "env") || strings.Contains(kl, "secret") || strings.Contains(kl, "password") || strings.Contains(kl, "token") {
			out[k] = "[REDACTED]"
		} else {
			out[k] = v
		}
	}
	return out
}

func compactHostMetrics(pts []store.HostMetric) []map[string]any {
	// Cap to latest 24 points to keep LLM context compact
	if len(pts) > 24 {
		pts = pts[len(pts)-24:]
	}
	out := make([]map[string]any, 0, len(pts))
	for _, p := range pts {
		out = append(out, map[string]any{
			"ts":             p.Timestamp,
			"cpu_pct":        p.CPUPct,
			"mem_pct":        p.MemPct,
			"disk_pct":       p.DiskPct,
			"load1":          p.Load1,
			"net_rx_bps":     p.NetRxBps,
			"net_tx_bps":     p.NetTxBps,
			"disk_read_bps":  p.DiskReadBps,
			"disk_write_bps": p.DiskWriteBps,
		})
	}
	return out
}

func compactContainerMetrics(pts []store.ContainerMetric) []map[string]any {
	if len(pts) > 24 {
		pts = pts[len(pts)-24:]
	}
	out := make([]map[string]any, 0, len(pts))
	for _, p := range pts {
		out = append(out, map[string]any{
			"ts":              p.Timestamp,
			"container":       p.ContainerName,
			"cpu_pct":         p.CPUPct,
			"mem_mb":          float64(p.MemBytes) / 1024 / 1024,
			"mem_pct":         p.MemPct,
			"net_rx_bps":      p.NetRxBps,
			"net_tx_bps":      p.NetTxBps,
			"block_read_bps":  p.BlockReadBps,
			"block_write_bps": p.BlockWriteBps,
			"status":          p.Status,
			"restarts":        p.RestartCount,
		})
	}
	return out
}

func deploymentIDOrEmpty(d *store.Deployment) string {
	if d == nil {
		return ""
	}
	return d.ID
}

func (e *Engine) toolListAuditLogs(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to query audit logs")
	}
	limit := intArg(args, "limit", 20)
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	return e.store.QueryAuditLogs(ctx, store.AuditLogFilter{
		Query:        strArg(args, "query"),
		Category:     strArg(args, "category"),
		Status:       strArg(args, "status"),
		Source:       strArg(args, "source"),
		ResourceType: strArg(args, "resource_type"),
		ResourceID:   strArg(args, "resource_id"),
		Page:         1,
		PageSize:     limit,
	})
}

func objSchema(props map[string]any, required []string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	schema := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func numProp(desc string) map[string]any {
	return map[string]any{"type": "number", "description": desc}
}

func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func enumProp(desc string, values []string) map[string]any {
	return map[string]any{"type": "string", "description": desc, "enum": values}
}

func strArg(m map[string]any, k string) string {
	if v, ok := m[k].(string); ok {
		return v
	}
	return ""
}

func intArg(m map[string]any, k string, def int) int {
	switch v := m[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return int(n)
		}
	}
	return def
}

func floatArg(m map[string]any, k string, def float64) float64 {
	if v, ok := m[k].(float64); ok {
		return v
	}
	return def
}

func boolArg(m map[string]any, k string, def bool) bool {
	if v, ok := m[k].(bool); ok {
		return v
	}
	return def
}
