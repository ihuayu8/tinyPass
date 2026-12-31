package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/backup"
	"github.com/tinypass/tinypass/internal/config"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/monitor"
	"github.com/tinypass/tinypass/internal/queue"
	"github.com/tinypass/tinypass/internal/store"
	"github.com/tinypass/tinypass/internal/templates"
)

var mcpSlugCleanRe = regexp.MustCompile(`[^a-z0-9-]+`)

func makeMCPSlug(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = mcpSlugCleanRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		s = "project"
	}
	return s + "-" + strings.ToLower(store.NewID()[20:])
}

// ToolDef describes a single executable tinyPass tool exposed via both external MCP and internal AI Assistant.
type ToolDef struct {
	Name        string                                                                     `json:"name"`
	Description string                                                                     `json:"description"`
	InputSchema map[string]any                                                             `json:"inputSchema"`
	Mutating    bool                                                                       `json:"mutating"`
	AdminOnly   bool                                                                       `json:"admin_only,omitempty"`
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
	bridge  PlatformBridge
	logger  *slog.Logger

	tools     []ToolDef
	toolMap   map[string]ToolDef
	resources []ResourceDef
}

// SetBridge injects live cluster topology, diagnostics, and DNS/TLS handlers from the API server.
func (e *Engine) SetBridge(b PlatformBridge) {
	e.bridge = b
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
			Name:        "Managed Clusters & Nodes",
			Description: "All registered clusters/nodes enriched with Docker Swarm role, cluster aggregates, member server list, and live metrics.",
			MimeType:    "application/json",
		},
		{
			URI:         "tinypass://servers",
			Name:        "Cluster Server Inventory",
			Description: "Flat list of all physical/virtual servers including every individual Docker Swarm manager and worker node with IPs, agent status, and live metrics.",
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
		{
			URI:         "tinypass://configmaps",
			Name:        "ConfigMaps & Secrets Inventory",
			Description: "Accessible ConfigMaps and Secrets metadata across global, project, and environment scopes (secret values redacted).",
			MimeType:    "application/json",
		},
		{
			URI:         "tinypass://cron_jobs",
			Name:        "Scheduled Cron Jobs",
			Description: "Configured business cron jobs accessible to the user with latest status and next run timestamps.",
			MimeType:    "application/json",
		},
	}
	return e
}

func (e *Engine) Tools() []ToolDef {
	return e.tools
}

// ToolsForUser filters tools by global role so non-admin users do not see admin-only tools in the built-in AI Assistant.
func (e *Engine) ToolsForUser(u *store.User) []ToolDef {
	if auth.IsAdmin(u) {
		return e.tools
	}
	out := make([]ToolDef, 0, len(e.tools))
	for _, td := range e.tools {
		if td.AdminOnly {
			continue
		}
		out = append(out, td)
	}
	return out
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
	var res any
	err := e.authorizeScopedTool(ctx, u, name, args)
	if err == nil && td.Mutating {
		if confirmed, ok := args["confirm_change"].(bool); !ok || !confirmed {
			err = errors.New("explicit change confirmation required")
		}
	}
	if err == nil {
		res, err = td.Handler(ctx, u, args)
	}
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
			errMsg = "tool request failed or denied"
			if err.Error() == "explicit change confirmation required" {
				errMsg = err.Error()
			}
		}
		confirmed, _ := args["confirm_change"].(bool)
		auditDetail := map[string]any{"tool": name, "args": redactArgs(args), "confirmed": confirmed}
		if meta.TokenID != "" {
			auditDetail["token_id"] = meta.TokenID
			auditDetail["token_name"] = meta.TokenName
		}
		if result, ok := res.(map[string]any); ok {
			for _, k := range []string{"service_id", "deployment_id", "environment_id", "node_id", "configmap_id", "cron_job_id", "policy_id", "record_id", "rule_id", "template_revision", "template_source", "target_deployment_id", "status", "image", "image_tag", "commit_sha"} {
				if v, ok := result[k].(string); ok && v != "" {
					auditDetail[k] = v
				}
			}
			if keys, ok := result["changed_env_keys"]; ok {
				auditDetail["changed_env_keys"] = keys
			}
		}
		detail, _ := json.Marshal(auditDetail)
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
	if p, err := auth.ParseTokenScope(auth.AuditMetaFromContext(ctx).TokenScope); err != nil || p != nil {
		return "", errors.New("API token scope does not allow resource access; use permitted tools")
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
	case "tinypass://servers":
		data, err = e.toolListClusterServers(ctx, u, nil)
	case "tinypass://projects":
		projects, perr := e.store.ListProjectsForUser(ctx, u.ID, u.GlobalRole)
		if perr != nil {
			return "", perr
		}
		services, serr := e.store.ListAllServices(ctx, "")
		if serr != nil {
			return "", serr
		}
		allowed := make(map[string]bool, len(projects))
		for _, p := range projects {
			allowed[p.ID] = true
		}
		visible := make([]store.Service, 0, len(services))
		for _, svc := range services {
			if allowed[svc.ProjectID] {
				visible = append(visible, svc)
			}
		}
		data = map[string]any{"projects": projects, "services": summarizeServices(visible)}
	case "tinypass://alerts":
		data, err = e.toolListAlerts(ctx, u, nil)
	case "tinypass://configmaps":
		data, err = e.toolListConfigMaps(ctx, u, nil)
	case "tinypass://cron_jobs":
		data, err = e.toolListCronJobs(ctx, u, nil)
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
	if td.Mutating {
		props, _ := td.InputSchema["properties"].(map[string]any)
		props["confirm_change"] = map[string]any{"type": "boolean", "enum": []bool{true}, "description": "Set true only after reviewing and explicitly confirming the target and operation with the user"}
		required, _ := td.InputSchema["required"].([]string)
		td.InputSchema["required"] = append(required, "confirm_change")
	}

	e.tools = append(e.tools, td)
	e.toolMap[td.Name] = td
}

func (e *Engine) registerTools() {
	e.addTool(ToolDef{
		Name:        "get_overview",
		Description: "Get tinyPass platform overview: cluster & Swarm server online counts, projects, running/error services, unhealthy containers, TLS errors, outdated agents, firing alerts, and live host telemetry.",
		InputSchema: objSchema(nil, nil),
		Handler:     e.toolGetOverview,
	})

	e.addTool(ToolDef{
		Name:        "list_nodes",
		Description: "List all registered clusters/nodes with online status, public/private IP, Docker Swarm role/topology, aggregated cluster CPU/RAM/metrics, outdated-agent flags, AND full cluster_members list (every Swarm manager and worker server with its telemetry ID, IPs, agent status, and live metrics).",
		InputSchema: objSchema(nil, nil),
		Handler:     e.toolListNodes,
	})

	e.addTool(ToolDef{
		Name:        "list_cluster_servers",
		Description: "List all individual physical/virtual servers across every cluster, expanding multi-node Docker Swarm clusters into individual manager and worker servers (with server_id usable in get_monitoring_metrics, IPs, Swarm state/availability, agent status/errors, container counts, and live CPU/RAM/Disk/Net metrics).",
		InputSchema: objSchema(map[string]any{
			"cluster_id": strProp("Optional cluster/node ID to filter servers belonging to a single cluster"),
		}, nil),
		Handler: e.toolListClusterServers,
	})

	e.addTool(ToolDef{
		Name:        "inspect_swarm_cluster",
		Description: "Inspect live Docker Swarm cluster topology for a cluster node (admin only): Swarm state, managers/nodes count, advertise/public/private addresses, loopback advertise warnings, all Swarm member nodes (ID, hostname, role, leader, state, availability, addr, labels, resources), and connected Swarm member agents.",
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_id": strProp("Cluster/Swarm manager node ID (optional if only one active Swarm cluster exists)"),
		}, nil),
		Handler: e.toolInspectSwarmCluster,
	})

	e.addTool(ToolDef{
		Name:        "ping_node",
		Description: "Measure real-time connectivity and round-trip latency (ms) to a registered local or remote node (admin only).",
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_id": strProp("Registered node ID (required)"),
		}, []string{"node_id"}),
		Handler: e.toolPingNode,
	})

	e.addTool(ToolDef{
		Name:        "run_health_check",
		Description: "Run a comprehensive fault & health patrol across clusters, Swarm member servers, agents, resource pressure (CPU/RAM/Disk), services, containers, recent failed deployments, domain TLS certificates, failed cron jobs, failed backups, alerts, and control plane health. Returns prioritized critical/warning/info issues and remediation suggestions.",
		InputSchema: objSchema(map[string]any{
			"node_id":        strProp("Optional cluster/node ID to scope the health check"),
			"project_id":     strProp("Optional project ID to scope service and domain checks"),
			"cpu_threshold":  numProp("High CPU warning threshold percentage (default 85)"),
			"mem_threshold":  numProp("High memory warning threshold percentage (default 85)"),
			"disk_threshold": numProp("High disk warning threshold percentage (default 85)"),
		}, nil),
		Handler: e.toolRunHealthCheck,
	})

	e.addTool(ToolDef{
		Name:        "diagnose_cluster_network",
		Description: "Run bidirectional Docker Swarm node connectivity and service port diagnostics (admin only): probes Swarm manager port (TCP 2377), bidirectional gossip (TCP 7946), and optionally a Swarm service's saved vs live Docker published TCP port across public ingress, local/cross-node published routing mesh, and container overlay task IP. Returns structured root-cause advice (VXLAN UDP 4789, asymmetric 7946, loopback advertise IP, NAT/security group, host vs ingress mode, container bind address).",
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_id":        strProp("Swarm manager cluster node ID (optional if service_id is given or only one Swarm cluster exists)"),
			"service_id":     strProp("Optional Swarm service ID to run end-to-end published port and overlay diagnostics"),
			"published_port": intProp("Optional saved published TCP host port on service_id (auto-selects first saved TCP port if omitted)"),
			"members": map[string]any{
				"type":        "array",
				"description": "Optional subset of Swarm node IDs or hostnames to test (max 16)",
				"items":       map[string]any{"type": "string"},
			},
		}, nil),
		Handler: e.toolDiagnoseClusterNetwork,
	})

	e.addTool(ToolDef{
		Name:        "diagnose_service",
		Description: "Run a one-stop deep fault diagnosis for a single service: checks owning node online status, recent deployments, live Swarm tasks (with node hostnames and errors), container health/restarts, saved vs actual Docker published ports, active TCP probes (public port, node published port, and container overlay IP for both published ports and bound domain target_ports), live DNS resolution & HTTPS TLS status/errors, uptime checks, 5xx anomalies, and recent runtime logs.",
		InputSchema: objSchema(map[string]any{
			"service_id":   strProp("Service ID to diagnose (required)"),
			"include_logs": boolProp("Include trailing runtime log lines and latest failed deployment log excerpt (default true)"),
			"check_ports":  boolProp("Inspect live Docker published ports and run active TCP port/overlay probes (default true)"),
			"check_dns":    boolProp("Run live DNS resolution checks for all bound domains (default true)"),
		}, []string{"service_id"}),
		Handler: e.toolDiagnoseService,
	})

	e.addTool(ToolDef{
		Name:        "list_live_containers",
		Description: "List live running/stopped/unhealthy containers across all clusters and Swarm member servers with server display name, health status, restart count, CPU/RAM/network metrics, and service ownership.",
		InputSchema: objSchema(map[string]any{
			"node_id":        strProp("Optional cluster node ID or Swarm member server ID (e.g. swarm__...) to filter"),
			"service_id":     strProp("Optional service ID to filter"),
			"status":         enumProp("Optional status filter", []string{"running", "exited", "unhealthy"}),
			"unhealthy_only": boolProp("If true, only return unhealthy, non-running, or restarted containers"),
			"managed_only":   boolProp("If true, exclude unmanaged/system containers"),
			"limit":          intProp("Maximum containers to return (default 60, max 200)"),
		}, nil),
		Handler: e.toolListLiveContainers,
	})

	e.addTool(ToolDef{
		Name:        "update_swarm_node",
		Description: "Update a Docker Swarm member node's availability (active/pause/drain), role (manager/worker), or placement labels (admin only). Automatically checks stateful service impact before pausing or draining.",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_id":       strProp("Cluster/Swarm manager node ID (required)"),
			"swarm_node_id": strProp("Target Swarm member node ID from inspect_swarm_cluster or list_nodes (required)"),
			"availability":  enumProp("Swarm scheduling availability", []string{"active", "pause", "drain"}),
			"role":          enumProp("Swarm node role", []string{"manager", "worker"}),
			"labels": map[string]any{
				"type":                 "object",
				"description":          "Optional full replacement map of Swarm node labels",
				"additionalProperties": map[string]any{"type": "string"},
			},
			"update_labels": boolProp("Set true to apply the labels map (automatically true when labels is provided)"),
		}, []string{"node_id", "swarm_node_id"}),
		Handler: e.toolUpdateSwarmNode,
	})

	e.addTool(ToolDef{
		Name:        "sync_swarm_agents",
		Description: "Reconcile or force-redeploy the automatic Swarm global member agent service (tinypass-node-agent) and worker 80/443 edge ingress forwarding on a Swarm manager cluster (admin only).",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_id": strProp("Swarm manager cluster node ID (optional if only one Swarm cluster exists)"),
			"force":   boolProp("Force rolling update of member agent containers (default true)"),
		}, nil),
		Handler: e.toolSyncSwarmAgents,
	})

	e.addTool(ToolDef{
		Name:        "sync_node_routes",
		Description: "Force-sync reverse proxy routes and ACME configuration to a node and its Swarm cluster peers, optionally retrying pending HTTPS certificates (admin only).",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_id":           strProp("Registered node ID (required)"),
			"retry_pending_tls": boolProp("Also cancel ACME backoff and retry pending/failed HTTPS certificates on this node (default false)"),
		}, []string{"node_id"}),
		Handler: e.toolSyncNodeRoutes,
	})

	e.addTool(ToolDef{
		Name:        "prune_node",
		Description: "Prune unused Docker images, stopped containers, dangling networks, and build cache on a node to reclaim disk space (admin only).",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_id": strProp("Registered node ID (required)"),
		}, []string{"node_id"}),
		Handler: e.toolPruneNode,
	})

	e.addTool(ToolDef{
		Name:        "list_projects",
		Description: "List all projects accessible to the authenticated user, including each project's environments (with environment_id and name).",
		InputSchema: objSchema(nil, nil),
		Handler:     e.toolListProjects,
	})

	e.addTool(ToolDef{
		Name:        "create_project",
		Description: "Create a new tinyPass project (admin only) and its default 'production' environment.",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"name":        strProp("Project name (required)"),
			"description": strProp("Optional project description"),
		}, []string{"name"}),
		Handler: e.toolCreateProject,
	})

	e.addTool(ToolDef{
		Name:        "list_services",
		Description: "List services across all projects or filtered by project_id, environment_id, node_id, or status, including type, image, environment_id, Swarm replicas, status, domains with TLS statuses, and published ports.",
		InputSchema: objSchema(map[string]any{
			"project_id":     strProp("Optional project ID to filter services"),
			"environment_id": strProp("Optional environment ID to filter services"),
			"node_id":        strProp("Optional cluster/node ID to filter services"),
			"status":         enumProp("Optional runtime status filter", []string{"running", "stopped", "error", "deploying", "idle"}),
		}, nil),
		Handler: e.toolListServices,
	})

	e.addTool(ToolDef{
		Name:        "get_service_detail",
		Description: "Inspect detailed configuration of a service: environment_id, source/image/git/compose_yaml, registry_id, Swarm replicas, update order, CPU/memory quotas, mounts, published ports, domains, bound ConfigMap references, env variable keys (values redacted), live Swarm tasks, and recent deployments.",
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Service ID (required)"),
		}, []string{"service_id"}),
		Handler: e.toolGetServiceDetail,
	})

	e.addTool(ToolDef{
		Name:        "create_service",
		Description: "Create a new Docker Swarm application service (image or Git build), Compose stack (raw YAML or Git), or managed database (postgres, mysql, mariadb, redis, mongo) in a project/environment, with optional immediate deployment.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"project_id":          strProp("Target project ID (required)"),
			"environment_id":      strProp("Optional target environment ID (defaults to project's default environment)"),
			"name":                strProp("Service name, e.g. 'web-api' or 'app-redis' (required)"),
			"node_id":             strProp("Target server node ID (defaults to first Docker-enabled online node)"),
			"type":                enumProp("Service type", []string{"app", "database", "compose"}),
			"source_type":         enumProp("Deployment source type (defaults to 'image' for app/database or 'raw_compose' for compose)", []string{"image", "git", "raw_compose"}),
			"image":               strProp("Docker image for image-based app services, e.g. 'nginx:alpine'"),
			"registry_id":         strProp("Optional private container registry ID from list_registries"),
			"git_url":             strProp("Git repository URL when source_type='git'"),
			"git_branch":          strProp("Git branch (defaults to 'main' when source_type='git')"),
			"build_pack":          enumProp("Git build strategy", []string{"dockerfile", "auto", "nixpacks"}),
			"dockerfile_path":     strProp("Relative Dockerfile path when source_type='git' (e.g. Dockerfile)"),
			"build_context":       strProp("Relative build context directory (default '.')"),
			"build_args":          strProp("Newline-separated KEY=VALUE Docker build args"),
			"compose_yaml":        strProp("Raw docker-compose.yml content when type='compose' and source_type='raw_compose'"),
			"compose_path":        strProp("Relative compose file path when type='compose' and source_type='git'"),
			"db_engine":           enumProp("Database engine when type='database'", []string{"postgres", "mysql", "mariadb", "redis", "mongo"}),
			"db_name":             strProp("Optional database name override for managed database"),
			"db_user":             strProp("Optional database username override for managed database"),
			"expose_port":         intProp("Optional host port to expose for managed database"),
			"replicas":            intProp("Docker Swarm replica count (default 1)"),
			"update_order":        enumProp("Swarm rolling update order", []string{"start-first", "stop-first"}),
			"swarm_config": map[string]any{
				"type":        "object",
				"description": "Optional Docker Swarm scheduling & orchestration config (mode: replicated|global, constraints, preferences, max_replicas_per_node, update/rollback/restart settings, stop_grace_period_sec, endpoint_mode, hostname)",
			},
			"restart_policy":      strProp("Container restart policy (default 'unless-stopped')"),
			"cpu_limit":           numProp("Optional CPU core limit, e.g. 1.0"),
			"mem_limit_mb":        intProp("Optional memory limit in MB, e.g. 512"),
			"healthcheck_path":    strProp("Optional HTTP healthcheck path, e.g. /health"),
			"healthcheck_port":    intProp("Optional HTTP healthcheck port"),
			"env_vars":            strProp("Newline-separated KEY=VALUE environment variables"),
			"command":             strProp("Optional custom container command"),
			"workdir":             strProp("Optional working directory inside container"),
			"zero_downtime":       boolProp("Enable zero-downtime rolling update (default true for stateless apps)"),
			"auto_deploy_webhook": boolProp("Enable Git webhook auto-deploy on push"),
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
			"file_mounts": map[string]any{
				"type":        "array",
				"description": "Optional inline config file mounts",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"mount_path": strProp("Absolute container file path"),
						"content":    strProp("File content"),
					},
					"required": []string{"mount_path", "content"},
				},
			},
			"custom_labels": map[string]any{
				"type":                 "object",
				"description":          "Optional custom Docker labels map",
				"additionalProperties": map[string]any{"type": "string"},
			},
			"auto_deploy": boolProp("If true, immediately queue a deployment after creation (default true)"),
		}, []string{"project_id", "name"}),
		Handler: e.toolCreateService,
	})

	e.addTool(ToolDef{
		Name:        "update_service",
		Description: "Update an existing service's configuration (name, node_id, environment_id, registry_id, source/image/git/compose_yaml, replicas, command, workdir, CPU/memory limits & reservations, restart/update policies, ports, volumes, file_mounts, labels, or healthcheck). For safely modifying individual environment variables without overwriting existing ones, prefer patch_service_env instead of env_vars.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"service_id":           strProp("Service ID to update (required)"),
			"name":                 strProp("Optional new service name"),
			"node_id":              strProp("Optional target node ID (rejected for deployed stateful services with volumes)"),
			"environment_id":       strProp("Optional target environment ID within the same project"),
			"registry_id":          strProp("Optional private container registry ID (pass empty string to clear)"),
			"source_type":          enumProp("Optional source type override", []string{"image", "git", "raw_compose"}),
			"image":                strProp("New Docker image tag"),
			"git_url":              strProp("Git repository URL"),
			"git_branch":           strProp("Git branch"),
			"build_pack":           enumProp("Git build strategy", []string{"dockerfile", "auto", "nixpacks"}),
			"dockerfile_path":      strProp("Dockerfile path"),
			"build_context":        strProp("Build context directory"),
			"build_args":           strProp("Full newline-separated KEY=VALUE build args"),
			"compose_yaml":         strProp("Raw docker-compose.yml content"),
			"compose_path":         strProp("Relative compose file path"),
			"replicas":             intProp("Desired Swarm replica count"),
			"env_vars":             strProp("Full replacement newline-separated KEY=VALUE environment variables (WARNING: replaces all existing vars; use patch_service_env for incremental edits)"),
			"command":              strProp("Custom container startup command"),
			"workdir":              strProp("Working directory inside container"),
			"cpu_limit":            numProp("CPU core limit, e.g. 1.0"),
			"cpu_reservation":      numProp("CPU core reservation, e.g. 0.25"),
			"mem_limit_mb":         intProp("Memory limit in MB, e.g. 512"),
			"mem_reservation_mb":   intProp("Memory reservation in MB, e.g. 256"),
			"restart_policy":       strProp("Container restart policy"),
			"update_order":         enumProp("Swarm rolling update order", []string{"start-first", "stop-first"}),
			"swarm_config": map[string]any{
				"type":        "object",
				"description": "Optional Docker Swarm scheduling & orchestration config (mode: replicated|global, constraints, preferences, max_replicas_per_node, update/rollback/restart settings, stop_grace_period_sec, endpoint_mode, hostname)",
			},
			"healthcheck_path":     strProp("Optional HTTP healthcheck path, e.g. /health"),
			"healthcheck_port":     intProp("Optional HTTP healthcheck port"),
			"healthcheck_interval": intProp("Optional healthcheck interval in seconds"),
			"auto_deploy":          boolProp("Enable/disable Git webhook auto-deploy"),
			"zero_downtime":        boolProp("Enable/disable zero-downtime deployment"),
			"ports": map[string]any{
				"type":        "array",
				"description": "Optional full replacement list of published port mappings",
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
				"description": "Optional full replacement list of volume or bind mounts",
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
			"file_mounts": map[string]any{
				"type":        "array",
				"description": "Optional full replacement list of inline config file mounts",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"mount_path": strProp("Absolute container file path"),
						"content":    strProp("File content"),
					},
					"required": []string{"mount_path", "content"},
				},
			},
			"custom_labels": map[string]any{
				"type":                 "object",
				"description":          "Optional full replacement map of custom Docker labels",
				"additionalProperties": map[string]any{"type": "string"},
			},
			"deploy_now": boolProp("If true, trigger a rolling deployment right after saving"),
		}, []string{"service_id"}),
		Handler: e.toolUpdateService,
	})

	e.addTool(ToolDef{
		Name:        "deploy_service",
		Description: "Trigger a Docker Swarm rolling deployment (or Compose up) for a service, or promote a verified registry-digest release from another environment of the same project via promote_deployment_id.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"service_id":            strProp("Service ID to deploy (required)"),
			"promote_deployment_id": strProp("Optional source deployment ID from another environment of the same project to promote its verified registry digest"),
		}, []string{"service_id"}),
		Handler: e.toolDeployService,
	})

	e.addTool(ToolDef{
		Name:        "rollback_service",
		Description: "Roll back a service to a previous successful deployment using its historical configuration snapshot. Call preview_service_rollback first to review changed fields before confirming.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"service_id":    strProp("Service ID to roll back (required)"),
			"deployment_id": strProp("Optional target deployment ID (defaults to previous successful deployment)"),
		}, []string{"service_id"}),
		Handler: e.toolRollbackService,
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
		Description: "Fetch recent runtime stdout/stderr logs from a service's Docker Swarm tasks or containers for troubleshooting, optionally scoped to a specific task_id or filtered by keyword.",
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Service ID (required)"),
			"task_id":    strProp("Optional specific Swarm task ID from get_service_tasks to inspect a single replica's logs"),
			"tail":       intProp("Number of trailing log lines to return (default 80, max 300)"),
			"keyword":    strProp("Optional case-insensitive substring filter (e.g. 'error', 'panic', 'timeout', 'refused')"),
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
		Description: "Bind a custom domain name (with optional automatic Let's Encrypt HTTPS, headers, IP ACL, rate limit, or redirect) to a service and hot-reload the Go reverse proxy.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"service_id":     strProp("Service ID (required)"),
			"host":           strProp("Domain hostname, e.g. 'app.example.com' (required)"),
			"target_port":    intProp("Target container port (default 80)"),
			"target_service": strProp("Optional Compose sub-service name"),
			"path_prefix":    strProp("Optional URL path prefix (default '/')"),
			"https_enabled":  boolProp("Enable automatic HTTPS TLS certificate (default true)"),
			"force_https":    boolProp("Redirect HTTP to HTTPS (defaults to https_enabled)"),
			"custom_headers": map[string]any{
				"type":                 "object",
				"description":          "Optional custom response headers map",
				"additionalProperties": map[string]any{"type": "string"},
			},
			"ip_allowlist":   strProp("Optional comma/newline-separated allowed client IPs or CIDRs"),
			"ip_denylist":    strProp("Optional comma/newline-separated denied client IPs or CIDRs"),
			"rate_limit_rps": intProp("Optional per-IP request rate limit (requests/sec, 0=unlimited)"),
			"redirect_url":   strProp("Optional redirect destination URL"),
			"redirect_code":  intProp("Optional HTTP redirect status code (e.g. 301 or 302)"),
			"skip_dns_check": boolProp("Skip strict DNS preflight check before binding (default true; set false to reject unresolved/mismatched DNS)"),
		}, []string{"service_id", "host"}),
		Handler: e.toolAddDomain,
	})

	e.addTool(ToolDef{
		Name:        "delete_domain",
		Description: "Remove a domain binding by domain_id and hot-reload the reverse proxy.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"domain_id": strProp("Domain ID to remove (required)"),
		}, []string{"domain_id"}),
		Handler: e.toolDeleteDomain,
	})

	e.addTool(ToolDef{
		Name:        "check_domain_dns",
		Description: "Verify live DNS A/AAAA resolution for an existing domain_id or hostname against all cluster node public IPs, and report current TLS status/errors.",
		InputSchema: objSchema(map[string]any{
			"domain_id":  strProp("Optional existing domain ID"),
			"host":       strProp("Optional hostname to resolve if domain_id is omitted"),
			"service_id": strProp("Optional service ID to resolve against its cluster public IPs"),
			"node_id":    strProp("Optional node ID to resolve against its cluster public IPs"),
		}, nil),
		Handler: e.toolCheckDomainDNS,
	})

	e.addTool(ToolDef{
		Name:        "retry_domain_tls",
		Description: "Cancel ACME backoff and synchronously retry HTTPS TLS certificate issuance for a domain_id, reporting proxy enabled state, :80/:443 port bind errors, or legacy agent warnings.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"domain_id": strProp("Domain ID to retry HTTPS certificate issuance (required)"),
		}, []string{"domain_id"}),
		Handler: e.toolRetryDomainTLS,
	})

	e.addTool(ToolDef{
		Name:        "get_monitoring_metrics",
		Description: "Query live and historical monitoring metrics for a server host or Swarm member server (scope='host', supports cluster_aggregate), a service container (scope='container'), L7 app HTTP traffic/latency & uptime (scope='app'), or tinyPass control plane self-metrics (scope='control_plane').",
		InputSchema: objSchema(map[string]any{
			"scope":             enumProp("Metric scope", []string{"host", "container", "app", "control_plane"}),
			"target_id":         strProp("Node ID or Swarm member server ID (swarm__...) for scope='host', Service ID for scope='container'/'app', optional for scope='control_plane'"),
			"cluster_aggregate": boolProp("For scope='host', if true aggregate metrics across all Swarm member nodes of the cluster"),
			"range":             enumProp("Time window (default '1h')", []string{"15m", "1h", "6h", "24h", "7d"}),
		}, []string{"scope"}),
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
		Description: "Deploy a curated one-click application template into an explicit project environment on a target server node. Call list_environments (or list_projects) first to obtain environment_id.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"template_id":    strProp("Template ID from list_templates (required)"),
			"environment_id": strProp("Target environment ID from list_environments or list_projects (required)"),
			"project_id":     strProp("Target project ID (required)"),
			"node_id":        strProp("Target server node ID (required)"),
			"name":           strProp("Optional custom service name"),
			"domain":         strProp("Optional domain hostname to bind automatically"),
			"https_enabled":  boolProp("Enable automatic HTTPS when domain is provided (default true)"),
			"env_values": map[string]any{
				"type":                 "object",
				"description":          "Optional map of template env_fields key->value overrides",
				"additionalProperties": map[string]any{"type": "string"},
			},
		}, []string{"template_id", "project_id", "environment_id", "node_id"}),
		Handler: e.toolDeployTemplate,
	})

	e.addTool(ToolDef{
		Name:        "list_audit_logs",
		Description: "Query platform audit logs (admin/owner only) with optional filters for keyword, category, status, source, action, or resource.",
		AdminOnly:   true,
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

	e.addTool(ToolDef{
		Name:        "list_configmaps",
		Description: "List ConfigMaps and Secrets across global, project, or environment scopes (returns metadata, keys, version, reference count, and outdated service count; secret values are always redacted).",
		InputSchema: objSchema(map[string]any{
			"scope":          enumProp("Optional scope filter", []string{"global", "project", "environment"}),
			"project_id":     strProp("Optional project ID filter"),
			"environment_id": strProp("Optional environment ID filter"),
			"kind":           enumProp("Optional kind filter", []string{"config", "secret"}),
		}, nil),
		Handler: e.toolListConfigMaps,
	})

	e.addTool(ToolDef{
		Name:        "inspect_configmap",
		Description: "Inspect a ConfigMap or Secret by ID, including its data (Secret values are ALWAYS redacted for security), recent version history, and referencing services with rollout drift status.",
		InputSchema: objSchema(map[string]any{
			"configmap_id": strProp("ConfigMap ID (required)"),
		}, []string{"configmap_id"}),
		Handler: e.toolInspectConfigMap,
	})

	e.registerProjectEnvAndServiceTools()
	e.registerConfigMapTools()
	e.registerBackupAndCronTools()
	e.registerOpsAndDiagnosticTools()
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
	clusters, _ := e.listClusterNodesData(ctx)
	servers, _ := e.listServerInventoryData(ctx)
	visibleServerIDs := make(map[string]struct{}, len(servers)+len(clusters))
	for _, cl := range clusters {
		visibleServerIDs[cl.ID] = struct{}{}
	}
	for _, sv := range servers {
		visibleServerIDs[sv.ID] = struct{}{}
	}

	projects, _ := e.store.ListProjectsForUser(ctx, u.ID, u.GlobalRole)
	allowedProjects := make(map[string]bool, len(projects))
	for _, p := range projects {
		allowedProjects[p.ID] = true
	}
	allServices, _ := e.store.ListAllServices(ctx, "")
	var services []store.Service
	for _, sv := range allServices {
		if allowedProjects[sv.ProjectID] {
			services = append(services, sv)
		}
	}
	events, _ := e.store.ListAlertEvents(ctx, 30)

	filteredHosts := map[string]store.HostMetric{}
	liveContainersTotal, liveContainersRunning, unhealthyContainers := 0, 0, 0
	if e.monitor != nil {
		snap := e.monitor.Snapshot()
		for nid, hm := range snap.Hosts {
			if _, ok := visibleServerIDs[nid]; ok {
				filteredHosts[nid] = hm
			}
		}
		for _, c := range snap.Containers {
			liveContainersTotal++
			if c.Status == "running" {
				liveContainersRunning++
			}
			if c.Health == "unhealthy" {
				unhealthyContainers++
			}
		}
	}

	onlineNodes, dockerNodes, outdatedAgents := 0, 0, 0
	for _, cl := range clusters {
		if cl.Status == "online" {
			onlineNodes++
		}
		if cl.DockerAvailable {
			dockerNodes++
		}
		if cl.NeedsUpdate {
			outdatedAgents++
		}
	}
	serversOnline, swarmMembersOnline := 0, 0
	for _, sv := range servers {
		if sv.Status == "online" {
			serversOnline++
		}
		if sv.Mode == "swarm_member" && sv.AgentStatus == "online" {
			swarmMembersOnline++
		}
		if sv.Mode == "swarm_member" && sv.NeedsUpdate {
			outdatedAgents++
		}
	}
	runningServices, errorServices, tlsErrorDomains := 0, 0, 0
	for _, s := range services {
		switch s.Status {
		case "running":
			runningServices++
		case "error":
			errorServices++
		}
		for _, d := range s.Domains {
			if d.HTTPSEnabled && d.TLSStatus == "error" {
				tlsErrorDomains++
			}
		}
	}
	firingAlerts := 0
	for _, ev := range events {
		if ev.State == "firing" {
			firingAlerts++
		}
	}

	return map[string]any{
		"version":                e.version,
		"db_dialect":             e.store.Dialect(),
		"nodes_total":            len(clusters),
		"nodes_online":           onlineNodes,
		"nodes_docker":           dockerNodes,
		"cluster_servers_total":  len(servers),
		"cluster_servers_online": serversOnline,
		"swarm_members_online":   swarmMembersOnline,
		"outdated_agents":        outdatedAgents,
		"projects_total":         len(projects),
		"services_total":         len(services),
		"services_running":       runningServices,
		"services_error":         errorServices,
		"tls_error_domains":      tlsErrorDomains,
		"firing_alerts":          firingAlerts,
		"live_hosts":             filteredHosts,
		"live_containers":        liveContainersTotal,
		"containers_running":     liveContainersRunning,
		"containers_unhealthy":   unhealthyContainers,
	}, nil
}

func (e *Engine) toolListNodes(ctx context.Context, _ *store.User, _ map[string]any) (any, error) {
	return e.listClusterNodesData(ctx)
}

func (e *Engine) toolListProjects(ctx context.Context, u *store.User, _ map[string]any) (any, error) {
	projects, err := e.store.ListProjectsForUser(ctx, u.ID, u.GlobalRole)
	if err != nil {
		return nil, err
	}
	type envBrief struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	type projectWithEnvs struct {
		store.Project
		Environments []envBrief `json:"environments"`
	}
	out := make([]projectWithEnvs, 0, len(projects))
	for _, p := range projects {
		item := projectWithEnvs{
			Project:      p,
			Environments: []envBrief{},
		}
		if envs, eerr := e.store.ListEnvironments(ctx, p.ID); eerr == nil {
			for _, env := range envs {
				item.Environments = append(item.Environments, envBrief{ID: env.ID, Name: env.Name})
			}
		}
		out = append(out, item)
	}
	return out, nil
}

func (e *Engine) toolCreateProject(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to create projects")
	}
	name := strings.TrimSpace(strArg(args, "name"))
	if name == "" {
		return nil, errors.New("name is required")
	}
	p := &store.Project{
		Name:        name,
		Slug:        makeMCPSlug(name),
		Description: strings.TrimSpace(strArg(args, "description")),
		CreatedBy:   u.ID,
	}
	env, err := e.store.CreateProject(ctx, p)
	if err != nil {
		return nil, err
	}
	resp := map[string]any{
		"id":          p.ID,
		"name":        p.Name,
		"slug":        p.Slug,
		"description": p.Description,
		"project":     p,
	}
	if env != nil {
		resp["environment_id"] = env.ID
		resp["environment"] = map[string]any{"id": env.ID, "name": env.Name, "project_id": env.ProjectID}
	}
	return resp, nil
}

func (e *Engine) toolListServices(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	projectID := strings.TrimSpace(strArg(args, "project_id"))
	environmentID := strings.TrimSpace(strArg(args, "environment_id"))
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	statusFilter := strings.ToLower(strings.TrimSpace(strArg(args, "status")))

	var list []store.Service
	var err error
	if projectID != "" {
		if err := e.ensureProjectRead(ctx, u, projectID); err != nil {
			return nil, err
		}
		list, err = e.store.ListServicesByProject(ctx, projectID)
		if err != nil {
			return nil, err
		}
	} else {
		projects, perr := e.store.ListProjectsForUser(ctx, u.ID, u.GlobalRole)
		if perr != nil {
			return nil, perr
		}
		allowed := make(map[string]bool, len(projects))
		for _, p := range projects {
			allowed[p.ID] = true
		}
		all, aerr := e.store.ListAllServices(ctx, nodeID)
		if aerr != nil {
			return nil, aerr
		}
		list = make([]store.Service, 0, len(all))
		for _, sv := range all {
			if allowed[sv.ProjectID] {
				list = append(list, sv)
			}
		}
	}

	if nodeID != "" || statusFilter != "" || environmentID != "" {
		filtered := make([]store.Service, 0, len(list))
		for _, sv := range list {
			if nodeID != "" && sv.NodeID != nodeID {
				continue
			}
			if environmentID != "" && sv.EnvironmentID != environmentID {
				continue
			}
			if statusFilter != "" && !strings.EqualFold(sv.Status, statusFilter) {
				continue
			}
			filtered = append(filtered, sv)
		}
		list = filtered
	}
	return summarizeServices(list), nil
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
	var tasks []docker.SwarmTask
	if e.hub != nil {
		tasks, _ = e.hub.ListServiceTasks(ctx, sv)
		e.populateTaskDetails(ctx, sv, tasks)
	}

	var liveContainers []map[string]any
	if e.monitor != nil {
		for _, c := range e.monitor.Snapshot().Containers {
			if c.ServiceID != sv.ID {
				continue
			}
			shortID := c.ContainerID
			if len(shortID) > 12 {
				shortID = shortID[:12]
			}
			liveContainers = append(liveContainers, map[string]any{
				"container_id":   shortID,
				"container_name": strings.TrimPrefix(c.ContainerName, "/"),
				"server_id":      c.NodeID,
				"status":         c.Status,
				"health":         c.Health,
				"restart_count":  c.RestartCount,
				"cpu_pct":        c.CPUPct,
				"mem_mb":         round2(float64(c.MemBytes) / 1024 / 1024),
				"mem_pct":        c.MemPct,
			})
		}
	}

	envKeys := extractEnvKeys(sv.EnvVars)
	fileMountPaths := make([]string, 0, len(sv.FileMounts))
	for _, fm := range sv.FileMounts {
		fileMountPaths = append(fileMountPaths, fm.MountPath)
	}
	configRefs := make([]map[string]any, 0)
	if refs, rerr := e.store.ListServiceConfigRefs(ctx, sv.ID); rerr == nil {
		for _, ref := range refs {
			needsRollout := ref.AppliedVersion < ref.CurrentVersion
			if ref.PinnedVersion > 0 {
				needsRollout = ref.AppliedVersion != ref.PinnedVersion
			}
			configRefs = append(configRefs, map[string]any{
				"id":                 ref.ID,
				"config_map_id":      ref.ConfigMapID,
				"config_map_name":    ref.ConfigMapName,
				"config_map_kind":    ref.ConfigMapKind,
				"config_map_scope":   ref.ConfigMapScope,
				"mount_type":         ref.MountType,
				"sub_key":            ref.SubKey,
				"mount_path":         ref.MountPath,
				"env_prefix":         ref.EnvPrefix,
				"target_sub_service": ref.TargetSubService,
				"current_version":    ref.CurrentVersion,
				"pinned_version":     ref.PinnedVersion,
				"applied_version":    ref.AppliedVersion,
				"auto_reload":        ref.AutoReload,
				"needs_rollout":      needsRollout,
			})
		}
	}

	resp := map[string]any{
		"id":                    sv.ID,
		"project_id":            sv.ProjectID,
		"environment_id":        sv.EnvironmentID,
		"node_id":               sv.NodeID,
		"node_name":             sv.NodeName,
		"registry_id":           sv.RegistryID,
		"name":                  sv.Name,
		"type":                  sv.Type,
		"db_engine":             sv.DBEngine,
		"source_type":           sv.SourceType,
		"image":                 sv.Image,
		"git_url":               sv.GitURL,
		"git_branch":            sv.GitBranch,
		"build_pack":            sv.BuildPack,
		"dockerfile_path":       sv.DockerfilePath,
		"build_context":         sv.BuildContext,
		"compose_path":          sv.ComposePath,
		"status":                sv.Status,
		"current_deployment_id": sv.CurrentDeploymentID,
		"replicas":              sv.Replicas,
		"update_order":          sv.UpdateOrder,
		"swarm_config":          sv.SwarmConfig,
		"auto_deploy":           sv.AutoDeploy,
		"zero_downtime":         sv.ZeroDowntime,
		"swarm_service_name":    docker.ContainerNameForService(sv),
		"internal_dns_aliases":  docker.InternalDNSAliasesForService(sv),
		"command":               sv.Command,
		"workdir":               sv.Workdir,
		"cpu_limit":             sv.CPULimit,
		"cpu_reservation":       sv.CPUReservation,
		"mem_limit_mb":          sv.MemLimitMB,
		"mem_reservation_mb":    sv.MemReservationMB,
		"restart_policy":        sv.RestartPolicy,
		"healthcheck_path":      sv.HealthcheckPath,
		"healthcheck_port":      sv.HealthcheckPort,
		"healthcheck_interval":  sv.HealthcheckInterval,
		"domains":               sv.Domains,
		"ports":                 sv.Ports,
		"volumes":               sv.Volumes,
		"file_mount_paths":      fileMountPaths,
		"configmap_refs":        configRefs,
		"env_keys":              envKeys,
		"custom_labels":         sv.CustomLabels,
		"swarm_tasks":           tasks,
		"live_containers":       liveContainers,
		"recent_deployments":    deps,
	}
	if sv.Type == "compose" && sv.ComposeYAML != "" {
		resp["compose_yaml"] = sv.ComposeYAML
	}
	return resp, nil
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

	envID := strings.TrimSpace(strArg(args, "environment_id"))
	if envID != "" {
		env, eerr := e.store.GetEnvironmentByID(ctx, envID)
		if eerr != nil || env == nil || env.ProjectID != projectID {
			return nil, errors.New("project environment not found")
		}
		envID = env.ID
	} else if env, eerr := e.store.GetDefaultEnvironment(ctx, projectID); eerr == nil && env != nil {
		envID = env.ID
	}

	svcType := strings.ToLower(strings.TrimSpace(strArg(args, "type")))
	if svcType == "" {
		if strArg(args, "db_engine") != "" {
			svcType = "database"
		} else if strings.TrimSpace(strArg(args, "compose_yaml")) != "" {
			svcType = "compose"
		} else {
			svcType = "app"
		}
	}
	sourceType := strings.ToLower(strings.TrimSpace(strArg(args, "source_type")))
	if sourceType == "" {
		switch {
		case svcType == "compose" && strings.TrimSpace(strArg(args, "git_url")) != "" && strings.TrimSpace(strArg(args, "compose_yaml")) == "":
			sourceType = "git"
		case svcType == "compose":
			sourceType = "raw_compose"
		case strings.TrimSpace(strArg(args, "git_url")) != "" && strings.TrimSpace(strArg(args, "image")) == "":
			sourceType = "git"
		default:
			sourceType = "image"
		}
	}

	replicas := intArg(args, "replicas", 1)
	if replicas < 1 {
		replicas = 1
	}
	if replicas > 50 {
		return nil, errors.New("replicas must be between 1 and 50")
	}

	updateOrder := strings.TrimSpace(strArg(args, "update_order"))
	if updateOrder != "stop-first" {
		updateOrder = "start-first"
	}
	restartPolicy := strings.TrimSpace(strArg(args, "restart_policy"))
	if restartPolicy == "" {
		restartPolicy = "unless-stopped"
	}

	sv := &store.Service{
		ProjectID:       projectID,
		EnvironmentID:   envID,
		NodeID:          nodeID,
		RegistryID:      strings.TrimSpace(strArg(args, "registry_id")),
		Name:            name,
		Type:            svcType,
		DBEngine:        strings.TrimSpace(strArg(args, "db_engine")),
		DBName:          strings.TrimSpace(strArg(args, "db_name")),
		DBUser:          strings.TrimSpace(strArg(args, "db_user")),
		SourceType:      sourceType,
		Image:           strings.TrimSpace(strArg(args, "image")),
		GitURL:          strings.TrimSpace(strArg(args, "git_url")),
		GitBranch:       strings.TrimSpace(strArg(args, "git_branch")),
		BuildPack:       strings.TrimSpace(strArg(args, "build_pack")),
		DockerfilePath:  strings.TrimSpace(strArg(args, "dockerfile_path")),
		BuildContext:    strings.TrimSpace(strArg(args, "build_context")),
		BuildArgs:       strArg(args, "build_args"),
		ComposeYAML:     strArg(args, "compose_yaml"),
		ComposePath:     strings.TrimSpace(strArg(args, "compose_path")),
		EnvVars:         strArg(args, "env_vars"),
		Command:         strings.TrimSpace(strArg(args, "command")),
		Workdir:         strings.TrimSpace(strArg(args, "workdir")),
		CPULimit:        floatArg(args, "cpu_limit", 0),
		MemLimitMB:      int64(intArg(args, "mem_limit_mb", 0)),
		HealthcheckPath: strings.TrimSpace(strArg(args, "healthcheck_path")),
		HealthcheckPort: intArg(args, "healthcheck_port", 0),
		Replicas:        replicas,
		UpdateOrder:     updateOrder,
		RestartPolicy:   restartPolicy,
		AutoDeploy:      boolArg(args, "auto_deploy_webhook", false),
		ZeroDowntime:    boolArg(args, "zero_downtime", svcType == "app"),
		Status:          "stopped",
	}

	if rawPorts, ok := args["ports"]; ok && rawPorts != nil {
		b, _ := json.Marshal(rawPorts)
		_ = json.Unmarshal(b, &sv.Ports)
	}
	if rawVols, ok := args["volumes"]; ok && rawVols != nil {
		b, _ := json.Marshal(rawVols)
		_ = json.Unmarshal(b, &sv.Volumes)
	}
	if rawSwarm, ok := args["swarm_config"]; ok && rawSwarm != nil {
		b, merr := json.Marshal(rawSwarm)
		if merr != nil || json.Unmarshal(b, &sv.SwarmConfig) != nil {
			return nil, errors.New("invalid swarm_config object")
		}
	}
	if sv.Type != "compose" {
		if err := sv.SwarmConfig.NormalizeAndValidate(sv.Type == "database" || len(sv.Volumes) > 0, len(sv.Ports) > 0); err != nil {
			return nil, err
		}
	}
	if rawFiles, ok := args["file_mounts"]; ok && rawFiles != nil {
		b, _ := json.Marshal(rawFiles)
		_ = json.Unmarshal(b, &sv.FileMounts)
	}
	if rawLabels, ok := args["custom_labels"].(map[string]any); ok {
		sv.CustomLabels = make(map[string]string, len(rawLabels))
		for k, v := range rawLabels {
			if s, ok := v.(string); ok {
				sv.CustomLabels[k] = s
			}
		}
	}

	switch sv.Type {
	case "database":
		if sv.DBEngine == "" {
			return nil, errors.New("db_engine is required for database services")
		}
		sv.ID = store.NewID()
		if err := backup.ApplyDatabasePreset(sv, intArg(args, "expose_port", 0)); err != nil {
			return nil, err
		}
	case "compose":
		if sv.SourceType == "raw_compose" && strings.TrimSpace(sv.ComposeYAML) == "" {
			return nil, errors.New("compose_yaml is required when type='compose' and source_type='raw_compose'")
		}
		if sv.SourceType == "git" && sv.GitURL == "" {
			return nil, errors.New("git_url is required when type='compose' and source_type='git'")
		}
	default:
		if sv.SourceType == "git" {
			if sv.GitURL == "" {
				return nil, errors.New("git_url is required when source_type='git'")
			}
			if sv.GitBranch == "" {
				sv.GitBranch = "main"
			}
		} else if sv.Image == "" {
			return nil, errors.New("image is required for image-based app services")
		}
	}

	if (sv.Type == "database" || len(sv.Volumes) > 0) && sv.Replicas > 1 {
		return nil, errors.New("stateful services must use a single replica (replicas=1)")
	}

	if err := e.store.CreateService(ctx, sv); err != nil {
		return nil, err
	}

	autoDeploy := boolArg(args, "auto_deploy", true)
	var dep *store.Deployment
	if autoDeploy && e.queue != nil {
		dep, _ = e.queue.Enqueue(ctx, sv, "mcp", u.Email)
	}

	return map[string]any{
		"service_id":     sv.ID,
		"environment_id": sv.EnvironmentID,
		"name":           sv.Name,
		"type":           sv.Type,
		"source_type":    sv.SourceType,
		"image":          sv.Image,
		"node_id":        sv.NodeID,
		"replicas":       sv.Replicas,
		"deployment_id":  deploymentIDOrEmpty(dep),
		"status":         sv.Status,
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
	if sv.Status == "pending_cleanup" || sv.Status == "reconciling" || sv.Status == "deploying" {
		return nil, errors.New("service operation pending; wait for active deployment or reconciliation to finish")
	}

	prevNodeID := sv.NodeID
	if v, ok := args["name"].(string); ok && strings.TrimSpace(v) != "" {
		sv.Name = strings.TrimSpace(v)
	}
	if v, ok := args["node_id"].(string); ok && strings.TrimSpace(v) != "" && strings.TrimSpace(v) != sv.NodeID {
		targetNodeID := strings.TrimSpace(v)
		if len(sv.Volumes) > 0 && sv.ContainerID != "" {
			return nil, errors.New("stateful service is bound to its original node; migrate or restore its data first")
		}
		if _, nerr := e.store.GetNodeByID(ctx, targetNodeID); nerr != nil {
			return nil, errors.New("target node not found")
		}
		sv.NodeID = targetNodeID
	}
	if v, ok := args["environment_id"].(string); ok && strings.TrimSpace(v) != "" && strings.TrimSpace(v) != sv.EnvironmentID {
		env, eerr := e.store.GetEnvironmentByID(ctx, strings.TrimSpace(v))
		if eerr != nil || env == nil || env.ProjectID != sv.ProjectID {
			return nil, errors.New("target environment not found in project")
		}
		sv.EnvironmentID = env.ID
	}
	if v, ok := args["registry_id"].(string); ok {
		sv.RegistryID = strings.TrimSpace(v)
	}
	if v, ok := args["source_type"].(string); ok && strings.TrimSpace(v) != "" {
		sv.SourceType = strings.TrimSpace(v)
	}
	if v, ok := args["image"].(string); ok && strings.TrimSpace(v) != "" {
		sv.Image = strings.TrimSpace(v)
	}
	if v, ok := args["git_url"].(string); ok {
		sv.GitURL = strings.TrimSpace(v)
	}
	if v, ok := args["git_branch"].(string); ok {
		sv.GitBranch = strings.TrimSpace(v)
	}
	if v, ok := args["build_pack"].(string); ok {
		sv.BuildPack = strings.TrimSpace(v)
	}
	if v, ok := args["dockerfile_path"].(string); ok {
		sv.DockerfilePath = strings.TrimSpace(v)
	}
	if v, ok := args["build_context"].(string); ok {
		sv.BuildContext = strings.TrimSpace(v)
	}
	if v, ok := args["build_args"].(string); ok {
		sv.BuildArgs = v
	}
	if v, ok := args["compose_yaml"].(string); ok {
		sv.ComposeYAML = v
	}
	if v, ok := args["compose_path"].(string); ok {
		sv.ComposePath = strings.TrimSpace(v)
	}
	if _, ok := args["replicas"]; ok {
		r := intArg(args, "replicas", sv.Replicas)
		if r < 0 || r > 50 {
			return nil, errors.New("replicas must be between 0 and 50")
		}
		if (sv.Type == "database" || len(sv.Volumes) > 0) && r > 1 {
			return nil, errors.New("stateful services must use a single writer unless migrated to a supported shared storage design")
		}
		sv.Replicas = r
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
	if _, ok := args["cpu_reservation"]; ok {
		sv.CPUReservation = floatArg(args, "cpu_reservation", sv.CPUReservation)
	}
	if _, ok := args["mem_limit_mb"]; ok {
		sv.MemLimitMB = int64(intArg(args, "mem_limit_mb", int(sv.MemLimitMB)))
	}
	if _, ok := args["mem_reservation_mb"]; ok {
		sv.MemReservationMB = int64(intArg(args, "mem_reservation_mb", int(sv.MemReservationMB)))
	}
	if v, ok := args["restart_policy"].(string); ok && strings.TrimSpace(v) != "" {
		sv.RestartPolicy = strings.TrimSpace(v)
	}
	if v, ok := args["update_order"].(string); ok && (v == "start-first" || v == "stop-first") {
		sv.UpdateOrder = v
	}
	if v, ok := args["healthcheck_path"].(string); ok {
		sv.HealthcheckPath = strings.TrimSpace(v)
	}
	if _, ok := args["healthcheck_port"]; ok {
		sv.HealthcheckPort = intArg(args, "healthcheck_port", sv.HealthcheckPort)
	}
	if _, ok := args["healthcheck_interval"]; ok {
		sv.HealthcheckInterval = intArg(args, "healthcheck_interval", sv.HealthcheckInterval)
	}
	if v, ok := args["auto_deploy"].(bool); ok {
		sv.AutoDeploy = v
	}
	if v, ok := args["zero_downtime"].(bool); ok {
		sv.ZeroDowntime = v
	}
	if rawPorts, ok := args["ports"]; ok && rawPorts != nil {
		var ports []store.PortMapping
		if b, merr := json.Marshal(rawPorts); merr == nil && json.Unmarshal(b, &ports) == nil {
			sv.Ports = ports
		}
	}
	if rawVols, ok := args["volumes"]; ok && rawVols != nil {
		var vols []store.VolumeMount
		if b, merr := json.Marshal(rawVols); merr == nil && json.Unmarshal(b, &vols) == nil {
			sv.Volumes = vols
		}
	}
	if rawSwarm, ok := args["swarm_config"]; ok && rawSwarm != nil {
		var nextCfg store.SwarmConfig
		b, merr := json.Marshal(rawSwarm)
		if merr != nil || json.Unmarshal(b, &nextCfg) != nil {
			return nil, errors.New("invalid swarm_config object")
		}
		sv.SwarmConfig = nextCfg
	}
	if sv.Type != "compose" {
		if err := sv.SwarmConfig.NormalizeAndValidate(sv.Type == "database" || len(sv.Volumes) > 0, len(sv.Ports) > 0); err != nil {
			return nil, err
		}
	}
	if rawFiles, ok := args["file_mounts"]; ok && rawFiles != nil {
		var mounts []store.FileMount
		if b, merr := json.Marshal(rawFiles); merr == nil && json.Unmarshal(b, &mounts) == nil {
			sv.FileMounts = mounts
		}
	}
	if rawLabels, ok := args["custom_labels"].(map[string]any); ok {
		labels := make(map[string]string, len(rawLabels))
		for k, v := range rawLabels {
			if s, ok := v.(string); ok {
				labels[k] = s
			}
		}
		sv.CustomLabels = labels
	}

	if err := e.store.UpdateService(ctx, sv); err != nil {
		return nil, err
	}
	if sv.NodeID != prevNodeID {
		_ = e.store.UpdateDomainsNodeByService(ctx, sv.ID, sv.NodeID)
		if e.hub != nil {
			_ = e.hub.SyncNodeRoutes(ctx, prevNodeID)
			_ = e.hub.SyncNodeRoutes(ctx, sv.NodeID)
		}
	}

	var dep *store.Deployment
	if boolArg(args, "deploy_now", false) && e.queue != nil {
		dep, _ = e.queue.Enqueue(ctx, sv, "mcp", u.Email)
	}

	return map[string]any{
		"service_id":     sv.ID,
		"environment_id": sv.EnvironmentID,
		"node_id":        sv.NodeID,
		"updated":        true,
		"image":          sv.Image,
		"replicas":       sv.Replicas,
		"ports":          sv.Ports,
		"deployment_id":  deploymentIDOrEmpty(dep),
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
	var dep *store.Deployment
	if promoID := strings.TrimSpace(strArg(args, "promote_deployment_id")); promoID != "" {
		dep, err = e.queue.EnqueuePromotion(ctx, sv, promoID, u.Email)
	} else {
		dep, err = e.queue.Enqueue(ctx, sv, "mcp", u.Email)
	}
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

func (e *Engine) toolRollbackService(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	sv, err := e.store.GetServiceByID(ctx, strArg(args, "service_id"))
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	if e.queue == nil {
		return nil, errors.New("deployment queue unavailable")
	}
	depID := strings.TrimSpace(strArg(args, "deployment_id"))
	var target *store.Deployment
	if depID != "" {
		d, derr := e.store.GetDeploymentByID(ctx, depID)
		if derr != nil || d.ServiceID != sv.ID || d.Status != "success" || d.ImageTag == "" {
			return nil, errors.New("invalid rollback target deployment_id")
		}
		target = d
	} else {
		d, derr := e.store.FindPreviousSuccessfulDeployment(ctx, sv.ID, sv.CurrentDeploymentID)
		if derr != nil {
			return nil, errors.New("no previous successful deployment image available for rollback")
		}
		target = d
	}
	dep, err := e.queue.EnqueueReleaseRollback(ctx, sv, target.ID, u.Email)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"deployment_id":        dep.ID,
		"service_id":           sv.ID,
		"service_name":         sv.Name,
		"target_deployment_id": target.ID,
		"image_tag":            target.ImageTag,
		"status":               dep.Status,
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
	if sv.Type == "compose" {
		return nil, errors.New("replica scaling applies to Docker Swarm services")
	}
	if sv.SwarmConfig.EffectiveMode() == "global" {
		return nil, errors.New("global-mode Swarm services automatically run one task per matching node and cannot be scaled manually")
	}
	if sv.Status == "pending_cleanup" || sv.Status == "reconciling" || sv.Status == "deploying" {
		return nil, errors.New("service operation pending")
	}
	replicas := intArg(args, "replicas", 1)
	if replicas < 0 || replicas > 50 {
		return nil, errors.New("replicas must be between 0 and 50")
	}
	if (sv.Type == "database" || len(sv.Volumes) > 0) && replicas > 1 {
		return nil, errors.New("stateful services must use a single writer unless migrated to a supported shared storage design")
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
	if sv.Status == "pending_cleanup" || sv.Status == "reconciling" || sv.Status == "deploying" {
		return nil, errors.New("service operation pending")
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
	if e.hub != nil {
		_ = e.hub.SyncNodeRoutes(ctx, sv.NodeID)
	}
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
	if e.hub == nil {
		return nil, errors.New("hub unavailable")
	}
	tasks, err := e.hub.ListServiceTasks(ctx, sv)
	if err != nil {
		return nil, err
	}
	e.populateTaskDetails(ctx, sv, tasks)

	var healthByContainer map[string]map[string]any
	if e.monitor != nil {
		for _, c := range e.monitor.Snapshot().Containers {
			if c.ServiceID != sv.ID {
				continue
			}
			if healthByContainer == nil {
				healthByContainer = map[string]map[string]any{}
			}
			healthByContainer[c.ContainerID] = map[string]any{
				"status":        c.Status,
				"health":        c.Health,
				"restart_count": c.RestartCount,
				"cpu_pct":       c.CPUPct,
				"mem_mb":        round2(float64(c.MemBytes) / 1024 / 1024),
			}
		}
	}

	return map[string]any{
		"service_id":           sv.ID,
		"service_name":         sv.Name,
		"swarm_service_name":   docker.ContainerNameForService(sv),
		"internal_dns_aliases": docker.InternalDNSAliasesForService(sv),
		"desired_replicas":     sv.Replicas,
		"task_logs_supported":  e.hub.SupportsTaskLogs(sv.NodeID),
		"tasks":                tasks,
		"container_health":     healthByContainer,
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
	if e.hub == nil {
		return nil, errors.New("hub unavailable")
	}
	tail := intArg(args, "tail", 80)
	if tail <= 0 {
		tail = 80
	}
	if tail > 300 {
		tail = 300
	}
	taskID := strings.TrimSpace(strArg(args, "task_id"))
	keyword := strings.TrimSpace(strArg(args, "keyword"))
	fetchTail := tail
	if keyword != "" && fetchTail < 300 {
		fetchTail = 300
	}

	var lines []string
	if taskID != "" {
		logCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		var (
			mu       sync.Mutex
			lastRecv = time.Now()
			gotAny   bool
		)
		done := make(chan error, 1)
		go func() {
			done <- e.hub.FollowServiceLogs(logCtx, sv, taskID, fetchTail, func(entry docker.LogEntry) {
				mu.Lock()
				lines = append(lines, entry.Line)
				gotAny = true
				lastRecv = time.Now()
				reachedCap := len(lines) >= fetchTail*2
				mu.Unlock()
				if reachedCap {
					cancel()
				}
			})
		}()
		tick := time.NewTicker(150 * time.Millisecond)
		defer tick.Stop()
		var streamErr error
		waitLoop := true
		for waitLoop {
			select {
			case streamErr = <-done:
				waitLoop = false
			case <-tick.C:
				mu.Lock()
				idle := time.Since(lastRecv)
				has := gotAny
				mu.Unlock()
				if (has && idle >= 600*time.Millisecond) || (!has && idle >= 2500*time.Millisecond) {
					cancel()
				}
			}
		}
		if streamErr != nil && !errors.Is(streamErr, context.Canceled) && !errors.Is(streamErr, context.DeadlineExceeded) && len(lines) == 0 {
			return nil, streamErr
		}
	} else {
		logCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		err = e.hub.StreamServiceLogs(logCtx, sv, fetchTail, false, func(line string) {
			lines = append(lines, line)
		})
		if err != nil && len(lines) == 0 {
			return nil, err
		}
	}

	docker.SortLogLines(lines)
	scanned := len(lines)
	if keyword != "" {
		kw := strings.ToLower(keyword)
		matched := make([]string, 0, len(lines))
		for _, l := range lines {
			if strings.Contains(strings.ToLower(l), kw) {
				matched = append(matched, l)
			}
		}
		lines = matched
	}
	if len(lines) > tail {
		lines = lines[len(lines)-tail:]
	}

	resp := map[string]any{
		"service_id": sv.ID,
		"line_count": len(lines),
		"logs":       strings.Join(lines, "\n"),
	}
	if taskID != "" {
		resp["task_id"] = taskID
	}
	if keyword != "" {
		resp["keyword"] = keyword
		resp["scanned_lines"] = scanned
	}
	return resp, nil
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
	rawHost := strings.TrimSpace(strArg(args, "host"))
	host := strings.ToLower(strings.TrimSuffix(rawHost, "."))
	if e.bridge != nil {
		host = e.bridge.NormalizeDomainHost(rawHost)
	}
	if host == "" {
		return nil, errors.New("valid host is required (omit scheme, port, and path)")
	}
	skipDNS := boolArg(args, "skip_dns_check", true)
	dnsRes, dnsErr := e.checkDomainDNSData(ctx, sv.NodeID, host)
	if !skipDNS && (dnsErr != nil || dnsRes.Status != "matched") {
		return nil, fmt.Errorf("domain DNS check failed (status=%s, addresses=%v, expected_ips=%v); set skip_dns_check=true if behind CDN/proxy", dnsRes.Status, dnsRes.Addresses, dnsRes.ExpectedIPs)
	}
	port := intArg(args, "target_port", 80)
	if port <= 0 {
		port = 80
	}
	pathPrefix := strings.TrimSpace(strArg(args, "path_prefix"))
	if pathPrefix == "" {
		pathPrefix = "/"
	}
	httpsEnabled := boolArg(args, "https_enabled", true)
	forceHTTPS := boolArg(args, "force_https", httpsEnabled)
	var customHeaders map[string]string
	if rawH, ok := args["custom_headers"].(map[string]any); ok {
		customHeaders = make(map[string]string, len(rawH))
		for k, v := range rawH {
			if s, ok := v.(string); ok {
				customHeaders[k] = s
			}
		}
	}
	d := &store.Domain{
		ServiceID:     sv.ID,
		NodeID:        sv.NodeID,
		Host:          host,
		PathPrefix:    pathPrefix,
		TargetService: strings.TrimSpace(strArg(args, "target_service")),
		TargetPort:    port,
		HTTPSEnabled:  httpsEnabled,
		ForceHTTPS:    forceHTTPS,
		CustomHeaders: customHeaders,
		IPAllowlist:   strings.TrimSpace(strArg(args, "ip_allowlist")),
		IPDenylist:    strings.TrimSpace(strArg(args, "ip_denylist")),
		RateLimitRPS:  max(intArg(args, "rate_limit_rps", 0), 0),
		RedirectURL:   strings.TrimSpace(strArg(args, "redirect_url")),
		RedirectCode:  intArg(args, "redirect_code", 0),
	}
	if err := e.store.CreateDomain(ctx, d); err != nil {
		return nil, err
	}
	if e.hub != nil {
		_ = e.hub.SyncNodeRoutes(ctx, sv.NodeID)
	}
	resp := map[string]any{"domain": d}
	if dnsErr == nil {
		resp["dns_check"] = dnsRes
	}
	return resp, nil
}

func (e *Engine) toolDeleteDomain(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	domainID := strings.TrimSpace(strArg(args, "domain_id"))
	if domainID == "" {
		return nil, errors.New("domain_id is required")
	}
	dom, err := e.store.GetDomainByID(ctx, domainID)
	if err != nil {
		return nil, err
	}
	if sv, serr := e.store.GetServiceByID(ctx, dom.ServiceID); serr == nil {
		if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
			return nil, err
		}
	} else if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required")
	}
	if err := e.store.DeleteDomain(ctx, dom.ID); err != nil {
		return nil, err
	}
	if e.hub != nil {
		_ = e.hub.SyncNodeRoutes(ctx, dom.NodeID)
	}
	return map[string]any{"status": "deleted", "domain_id": dom.ID, "host": dom.Host}, nil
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
		if targetID == "" {
			return nil, errors.New("target_id is required for scope='host'")
		}
		if boolArg(args, "cluster_aggregate", false) && e.bridge != nil {
			pts, err := e.bridge.ClusterHostSeries(ctx, targetID, rangeStr)
			if err != nil {
				return nil, err
			}
			return map[string]any{"scope": "host", "cluster_aggregate": true, "node_id": targetID, "range": rangeStr, "points": compactHostMetrics(pts)}, nil
		}
		if gran == "5s" && e.monitor != nil {
			pts := e.monitor.LiveHostSeries(targetID, from)
			return map[string]any{"scope": "host", "node_id": targetID, "range": rangeStr, "points": compactHostMetrics(pts)}, nil
		}
		pts, err := e.store.QueryHostMetrics(ctx, targetID, gran, from, now)
		if err != nil {
			return nil, err
		}
		if len(pts) == 0 && e.monitor != nil {
			pts = e.monitor.LiveHostSeries(targetID, from)
		}
		return map[string]any{"scope": "host", "node_id": targetID, "range": rangeStr, "points": compactHostMetrics(pts)}, nil

	case "container":
		if targetID == "" {
			return nil, errors.New("target_id is required for scope='container'")
		}
		sv, err := e.store.GetServiceByID(ctx, targetID)
		if err == nil {
			if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
				return nil, err
			}
		}
		if gran == "5s" && e.monitor != nil {
			pts := e.monitor.LiveContainerSeries(targetID, "", from)
			return map[string]any{"scope": "container", "service_id": targetID, "range": rangeStr, "points": compactContainerMetrics(pts)}, nil
		}
		pts, err := e.store.QueryContainerMetrics(ctx, targetID, "", gran, from, now)
		if err != nil {
			return nil, err
		}
		if len(pts) == 0 && e.monitor != nil {
			pts = e.monitor.LiveContainerSeries(targetID, "", from)
		}
		return map[string]any{"scope": "container", "service_id": targetID, "range": rangeStr, "points": compactContainerMetrics(pts)}, nil

	case "app":
		if targetID != "" {
			if sv, err := e.store.GetServiceByID(ctx, targetID); err == nil {
				if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
					return nil, err
				}
			}
		}
		var pts []store.AppMetric
		var samples []store.RequestSample
		if e.monitor != nil {
			pts = e.monitor.LiveAppSeries(targetID, from)
			samples = e.monitor.RecentSamples(targetID, 15)
		}
		if len(pts) < 2 {
			if dbPts, err := e.store.QueryAppMetrics(ctx, targetID, gran, from, now); err == nil && len(dbPts) > len(pts) {
				pts = dbPts
			}
		}
		uptime, _ := e.store.QueryUptimeChecks(ctx, targetID, 20)
		return map[string]any{
			"scope":            "app",
			"service_id":       targetID,
			"range":            rangeStr,
			"points":           pts,
			"uptime_checks":    uptime,
			"recent_anomalies": samples,
		}, nil

	case "control_plane":
		if e.monitor == nil || e.monitor.ControlPlane() == nil {
			return nil, errors.New("control plane telemetry is unavailable")
		}
		cp := e.monitor.ControlPlane()
		current := cp.Latest()
		if current == nil {
			pt := cp.Collect(time.Now())
			current = &pt
		}
		series := cp.Series(from)
		if len(series) > 24 {
			series = series[len(series)-24:]
		}
		return map[string]any{
			"scope":       "control_plane",
			"range":       rangeStr,
			"info":        cp.Info(),
			"current":     current,
			"series":      series,
			"api_samples": cp.RecentSamples(20),
		}, nil

	default:
		return nil, errors.New("scope must be host, container, app, or control_plane")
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
		envFields := make([]map[string]any, 0, len(tpl.EnvFields))
		for _, f := range tpl.EnvFields {
			defVal := f.Default
			if f.Secret && defVal != "" {
				defVal = "••••••••"
			}
			envFields = append(envFields, map[string]any{
				"key":         f.Key,
				"label":       f.Label,
				"label_zh":    f.LabelZH,
				"default":     defVal,
				"placeholder": f.Placeholder,
				"secret":      f.Secret,
			})
		}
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
			"volumes":        tpl.Volumes,
			"env_fields":     envFields,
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

	envID := strings.TrimSpace(strArg(args, "environment_id"))
	if envID == "" || strings.TrimSpace(strArg(args, "node_id")) == "" {
		return nil, errors.New("explicit template environment and node required")
	}
	env, err := e.store.GetEnvironmentByID(ctx, envID)
	if err != nil || env.ProjectID != projectID {
		return nil, errors.New("project environment not found")
	}
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	node, err := e.store.GetNodeByID(ctx, nodeID)
	if err != nil || !node.DockerAvailable || node.IsHiddenControlPlane() {
		return nil, errors.New("target node is not available for deployment")
	}

	svcName := strings.TrimSpace(strArg(args, "name"))
	if svcName == "" {
		svcName = matched.ID
	}

	envValues := map[string]string{}
	if rawVals, ok := args["env_values"].(map[string]any); ok {
		for k, v := range rawVals {
			if s, ok := v.(string); ok {
				envValues[strings.TrimSpace(k)] = s
			}
		}
	}
	var envLines []string
	for _, f := range matched.EnvFields {
		val := envValues[f.Key]
		if val == "" {
			val = f.Default
		}
		if val != "" {
			envLines = append(envLines, f.Key+"="+val)
		}
	}

	var vols []store.VolumeMount
	for _, v := range matched.Volumes {
		parts := strings.SplitN(v, ":", 2)
		if len(parts) == 2 {
			vols = append(vols, store.VolumeMount{Type: "volume", Source: parts[0], Target: parts[1]})
		}
	}

	svcID := store.NewID()
	for i := range vols {
		vols[i].Source = "tp-" + strings.ToLower(svcID) + "-" + vols[i].Source
	}

	sv := &store.Service{
		ID:            svcID,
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
		ZeroDowntime:  matched.ServiceType == "app" && len(vols) == 0,
		Status:        "stopped",
	}
	if sv.Type == "compose" {
		sv.SourceType = "raw_compose"
	}
	if err := e.store.CreateService(ctx, sv); err != nil {
		return nil, err
	}

	domainHost := strings.ToLower(strings.TrimSpace(strArg(args, "domain")))
	httpsEnabled := boolArg(args, "https_enabled", true)
	if domainHost != "" {
		port := matched.DefaultPort
		if port <= 0 {
			port = 80
		}
		_ = e.store.CreateDomain(ctx, &store.Domain{
			ServiceID:     sv.ID,
			NodeID:        nodeID,
			Host:          domainHost,
			PathPrefix:    "/",
			TargetPort:    port,
			TargetService: matched.TargetService,
			HTTPSEnabled:  httpsEnabled,
			ForceHTTPS:    httpsEnabled,
		})
	}

	dep, err := e.queue.Enqueue(ctx, sv, "mcp-template", u.Email)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"service_id":        sv.ID,
		"name":              sv.Name,
		"template":          matched.Name,
		"template_revision": templates.Revision(*matched),
		"template_source":   "builtin",
		"environment_id":    envID,
		"node_id":           nodeID,
		"deployment_id":     dep.ID,
		"domain":            domainHost,
		"changed_env_keys":  templates.ChangedEnvKeys(*matched, envValues),
	}, nil
}

// ---- Helpers ----

func summarizeServices(list []store.Service) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, sv := range list {
		var hosts []string
		domainsDetail := make([]map[string]any, 0, len(sv.Domains))
		for _, d := range sv.Domains {
			hosts = append(hosts, d.Host)
			dd := map[string]any{
				"id":            d.ID,
				"host":          d.Host,
				"target_port":   d.TargetPort,
				"https_enabled": d.HTTPSEnabled,
				"tls_status":    d.TLSStatus,
			}
			if d.TLSLastError != "" {
				dd["tls_error"] = d.TLSLastError
			}
			domainsDetail = append(domainsDetail, dd)
		}
		item := map[string]any{
			"id":             sv.ID,
			"project_id":     sv.ProjectID,
			"environment_id": sv.EnvironmentID,
			"node_id":        sv.NodeID,
			"node_name":      sv.NodeName,
			"name":           sv.Name,
			"type":           sv.Type,
			"db_engine":      sv.DBEngine,
			"image":          sv.Image,
			"replicas":       sv.Replicas,
			"status":         sv.Status,
			"domains":        hosts,
			"ports":          sv.Ports,
		}
		if len(domainsDetail) > 0 {
			item["domains_detail"] = domainsDetail
		}
		out = append(out, item)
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
		switch kl {
		case "service_id", "project_id", "environment_id", "deployment_id", "promote_deployment_id",
			"node_id", "swarm_node_id", "domain_id", "template_id", "cluster_id",
			"configmap_id", "cron_job_id", "policy_id", "record_id", "storage_id",
			"target_service_id", "rule_id", "channel_id", "resource_id", "kind",
			"action", "availability", "role", "replicas", "deploy_now", "detach",
			"confirm_change", "dry_run", "force", "enabled", "version", "all",
			"allow_in_place", "skip_dns_check", "clone_from_env_id", "clone_services":
			switch v.(type) {
			case string, bool, float64, int:
				out[k] = v
			default:
				out[k] = "[REDACTED]"
			}
		default:
			out[k] = "[REDACTED]"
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

func (e *Engine) toolListConfigMaps(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	scope := strings.ToLower(strings.TrimSpace(strArg(args, "scope")))
	projectID := strings.TrimSpace(strArg(args, "project_id"))
	envID := strings.TrimSpace(strArg(args, "environment_id"))
	kind := strings.ToLower(strings.TrimSpace(strArg(args, "kind")))

	if projectID != "" {
		if err := e.ensureProjectRead(ctx, u, projectID); err != nil {
			return nil, err
		}
	}
	list, err := e.store.ListConfigMaps(ctx, scope, projectID, envID, kind)
	if err != nil {
		return nil, err
	}
	type cmSummary struct {
		ID              string            `json:"id"`
		Name            string            `json:"name"`
		Kind            string            `json:"kind"`
		Scope           string            `json:"scope"`
		ProjectID       string            `json:"project_id,omitempty"`
		ProjectName     string            `json:"project_name,omitempty"`
		EnvironmentID   string            `json:"environment_id,omitempty"`
		EnvironmentName string            `json:"environment_name,omitempty"`
		Description     string            `json:"description,omitempty"`
		Keys            []string          `json:"keys"`
		CurrentVersion  int               `json:"current_version"`
		Immutable       bool              `json:"immutable"`
		Labels          map[string]string `json:"labels,omitempty"`
		RefCount        int               `json:"ref_count"`
		OutdatedCount   int               `json:"outdated_count"`
		UpdatedAt       int64             `json:"updated_at"`
	}
	out := make([]cmSummary, 0, len(list))
	for _, cm := range list {
		if cm.Scope != "global" {
			if err := e.ensureProjectRead(ctx, u, cm.ProjectID); err != nil {
				continue
			}
		}
		out = append(out, cmSummary{
			ID:              cm.ID,
			Name:            cm.Name,
			Kind:            cm.Kind,
			Scope:           cm.Scope,
			ProjectID:       cm.ProjectID,
			ProjectName:     cm.ProjectName,
			EnvironmentID:   cm.EnvironmentID,
			EnvironmentName: cm.EnvironmentName,
			Description:     cm.Description,
			Keys:            cm.Keys,
			CurrentVersion:  cm.CurrentVersion,
			Immutable:       cm.Immutable,
			Labels:          cm.Labels,
			RefCount:        cm.RefCount,
			OutdatedCount:   cm.OutdatedCount,
			UpdatedAt:       cm.UpdatedAt,
		})
	}
	return map[string]any{"count": len(out), "configmaps": out}, nil
}

func (e *Engine) toolInspectConfigMap(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	id := strings.TrimSpace(strArg(args, "configmap_id"))
	if id == "" {
		return nil, errors.New("configmap_id is required")
	}
	cm, err := e.store.GetConfigMapByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if cm.Scope != "global" {
		if err := e.ensureProjectRead(ctx, u, cm.ProjectID); err != nil {
			return nil, err
		}
	}

	safeData := make(map[string]string, len(cm.Data))
	for k, v := range cm.Data {
		if cm.Kind == "secret" {
			safeData[k] = "••••••••"
		} else {
			safeData[k] = v
		}
	}
	cmCopy := *cm
	cmCopy.Data = safeData

	revs, _ := e.store.ListConfigMapRevisions(ctx, id, 10)
	revMeta := make([]map[string]any, 0, len(revs))
	for _, r := range revs {
		revMeta = append(revMeta, map[string]any{
			"version":     r.Version,
			"change_note": r.ChangeNote,
			"created_by":  r.CreatedBy,
			"created_at":  r.CreatedAt,
			"key_count":   len(r.Data),
		})
	}

	refs, _ := e.store.ListConfigMapReferences(ctx, id)
	visibleRefs := make([]store.ServiceConfigRef, 0, len(refs))
	for _, ref := range refs {
		if ref.ProjectID != "" && e.ensureProjectRead(ctx, u, ref.ProjectID) != nil {
			continue
		}
		visibleRefs = append(visibleRefs, ref)
	}

	return map[string]any{
		"configmap":  cmCopy,
		"revisions":  revMeta,
		"references": visibleRefs,
	}, nil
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
