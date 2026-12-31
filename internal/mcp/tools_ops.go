package mcp

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/notify"
	"github.com/tinypass/tinypass/internal/store"
)

func (e *Engine) registerOpsAndDiagnosticTools() {
	// ---- Alert Rules Write & Notification Channels ----

	e.addTool(ToolDef{
		Name:        "create_alert_rule",
		Description: "Create a monitoring alert rule for node, container, or app metrics (admin only).",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"name":         strProp("Alert rule name (required)"),
			"scope":        enumProp("Target scope (required)", []string{"node", "container", "app"}),
			"target_id":    strProp("Specific node_id / service_id or '*' for all targets (default '*')"),
			"metric_type":  enumProp("Metric to evaluate (required)", []string{"cpu_pct", "mem_pct", "disk_pct", "err_5xx_rate", "p99_ms", "node_offline", "container_down"}),
			"operator":     enumProp("Comparison operator (default 'gt')", []string{"gt", "gte", "lt", "lte", "eq"}),
			"threshold":    numProp("Numeric trigger threshold (e.g. 85)"),
			"duration_sec": intProp("Sustained breach duration in seconds (default 60)"),
			"cooldown_sec": intProp("Minimum cooldown seconds between alerts (default 300)"),
			"channel_id":   strProp("Optional saved notification channel ID from list_notification_channels"),
			"channel_type": strProp("Optional legacy channel type (webhook/telegram/feishu/dingtalk/wecom/slack/discord/email)"),
			"webhook_url":  strProp("Optional legacy webhook URL when channel_id is not used"),
		}, []string{"name", "scope", "metric_type"}),
		Handler: e.toolCreateAlertRule,
	})

	e.addTool(ToolDef{
		Name:        "update_alert_rule",
		Description: "Edit or enable/disable an existing monitoring alert rule by ID (admin only).",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"rule_id":      strProp("Alert rule ID (required)"),
			"name":         strProp("Optional new name"),
			"scope":        enumProp("Optional scope", []string{"node", "container", "app"}),
			"target_id":    strProp("Optional target ID or '*'"),
			"metric_type":  enumProp("Optional metric type", []string{"cpu_pct", "mem_pct", "disk_pct", "err_5xx_rate", "p99_ms", "node_offline", "container_down"}),
			"operator":     enumProp("Optional operator", []string{"gt", "gte", "lt", "lte", "eq"}),
			"threshold":    numProp("Optional numeric threshold"),
			"duration_sec": intProp("Optional breach duration in seconds"),
			"cooldown_sec": intProp("Optional cooldown in seconds"),
			"channel_id":   strProp("Optional notification channel ID"),
			"enabled":      boolProp("Optional enable/disable toggle"),
		}, []string{"rule_id"}),
		Handler: e.toolUpdateAlertRule,
	})

	e.addTool(ToolDef{
		Name:        "delete_alert_rule",
		Description: "Delete a monitoring alert rule by ID (admin only).",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"rule_id": strProp("Alert rule ID to delete (required)"),
		}, []string{"rule_id"}),
		Handler: e.toolDeleteAlertRule,
	})

	e.addTool(ToolDef{
		Name:        "list_notification_channels",
		Description: "List configured global notification channels (webhook, Feishu, DingTalk, WeCom, Telegram, Slack, Discord, Email) and subscribed event types. Sensitive config values are masked.",
		InputSchema: objSchema(nil, nil),
		Handler:     e.toolListNotificationChannels,
	})

	e.addTool(ToolDef{
		Name:        "test_notification_channel",
		Description: "Send a test notification message through an existing saved notification channel to verify delivery (admin only).",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"channel_id": strProp("Notification channel ID from list_notification_channels (required)"),
		}, []string{"channel_id"}),
		Handler: e.toolTestNotificationChannel,
	})

	// ---- Service Container Read-Only File Inspection ----

	e.addTool(ToolDef{
		Name:        "list_service_files",
		Description: "List directory entries inside a running service's container for troubleshooting (read-only).",
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Service ID (required)"),
			"path":       strProp("Absolute container directory path (defaults to service workdir or '/')"),
		}, []string{"service_id"}),
		Handler: e.toolListServiceFiles,
	})

	e.addTool(ToolDef{
		Name:        "read_service_file",
		Description: "Read a text file (such as config files or application logs) inside a running service's container for troubleshooting (read-only, rejects binary files, truncates large outputs).",
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Service ID (required)"),
			"path":       strProp("Absolute file path inside the container (required)"),
		}, []string{"service_id", "path"}),
		Handler: e.toolReadServiceFile,
	})

	// ---- Node Metadata, Swarm Member Removal, Docker Resources, Auto-Prune & Agent Updates ----

	e.addTool(ToolDef{
		Name:        "update_node",
		Description: "Update a registered node's display name, host_ip (public IP override), or labels (admin only).",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_id": strProp("Registered node ID (required)"),
			"name":    strProp("Optional new display name"),
			"host_ip": strProp("Optional host/public IP address"),
			"labels": map[string]any{
				"type":        "array",
				"description": "Optional full replacement list of node labels",
				"items":       map[string]any{"type": "string"},
			},
		}, []string{"node_id"}),
		Handler: e.toolUpdateNode,
	})

	e.addTool(ToolDef{
		Name:        "remove_swarm_node",
		Description: "Remove a down or drained member node from a Docker Swarm cluster (admin only). Automatically checks stateful service impact before removing.",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_id":       strProp("Cluster/Swarm manager node ID (required)"),
			"swarm_node_id": strProp("Target Swarm member node ID from inspect_swarm_cluster (required)"),
			"force":         boolProp("Force removal even if node is unreachable (default false)"),
		}, []string{"node_id", "swarm_node_id"}),
		Handler: e.toolRemoveSwarmNode,
	})

	e.addTool(ToolDef{
		Name:        "list_node_docker_resources",
		Description: "Inspect Docker images, volumes, and networks on a registered node with disk sizes and usage flags to diagnose disk usage (admin only).",
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_id": strProp("Registered node ID (required)"),
		}, []string{"node_id"}),
		Handler: e.toolListNodeDockerResources,
	})

	e.addTool(ToolDef{
		Name:        "remove_node_docker_resource",
		Description: "Remove a specific unused Docker image, volume, or network on a node by kind and resource_id (admin only).",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_id":     strProp("Registered node ID (required)"),
			"kind":        enumProp("Docker resource kind (required)", []string{"images", "volumes", "networks"}),
			"resource_id": strProp("Docker image ID, volume name, or network ID from list_node_docker_resources (required)"),
			"force":       boolProp("Force removal if supported by Docker (default false)"),
		}, []string{"node_id", "kind", "resource_id"}),
		Handler: e.toolRemoveNodeDockerResource,
	})

	e.addTool(ToolDef{
		Name:        "get_cluster_auto_prune",
		Description: "Get cluster-wide automated Docker prune schedule policy, running status, next run time, and last execution summary (admin only).",
		AdminOnly:   true,
		InputSchema: objSchema(nil, nil),
		Handler:     e.toolGetClusterAutoPrune,
	})

	e.addTool(ToolDef{
		Name:        "update_cluster_auto_prune",
		Description: "Configure the cluster-wide scheduled Docker auto-prune policy (admin only).",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"enabled":               boolProp("Enable/disable scheduled auto-prune"),
			"interval_hours":        intProp("Cleanup interval in hours (1-720)"),
			"prune_containers":      boolProp("Prune stopped containers"),
			"prune_images":          boolProp("Prune dangling images"),
			"include_unused_images": boolProp("Also prune all unused (not just dangling) images"),
			"prune_build_cache":     boolProp("Prune Docker BuildKit build cache"),
			"until_hours":           intProp("Only prune resources older than this many hours (0-720)"),
			"include_swarm_members": boolProp("Also prune connected Swarm member worker nodes"),
			"scope":                 enumProp("Target scope", []string{"all", "selected"}),
			"node_ids": map[string]any{
				"type":        "array",
				"description": "Target node IDs when scope='selected'",
				"items":       map[string]any{"type": "string"},
			},
		}, nil),
		Handler: e.toolUpdateClusterAutoPrune,
	})

	e.addTool(ToolDef{
		Name:        "run_cluster_auto_prune",
		Description: "Immediately execute a cluster-wide Docker prune across online nodes and Swarm members (admin only).",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"prune_containers":      boolProp("Optional override: prune stopped containers"),
			"prune_images":          boolProp("Optional override: prune dangling images"),
			"include_unused_images": boolProp("Optional override: prune all unused images"),
			"prune_build_cache":     boolProp("Optional override: prune build cache"),
			"until_hours":           intProp("Optional override: minimum age in hours"),
			"include_swarm_members": boolProp("Optional override: include Swarm worker nodes"),
		}, nil),
		Handler: e.toolRunClusterAutoPrune,
	})

	e.addTool(ToolDef{
		Name:        "start_agent_update",
		Description: "Start a rolling tinyPass Agent version update across all outdated online remote nodes & Swarm members, or a specific list of node_ids (admin only).",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_ids": map[string]any{
				"type":        "array",
				"description": "Optional list of specific node IDs or Swarm member IDs to update (empty = all outdated online nodes)",
				"items":       map[string]any{"type": "string"},
			},
			"force": boolProp("Force re-pull and restart even if version already matches control plane (default false)"),
		}, nil),
		Handler: e.toolStartAgentUpdate,
	})

	e.addTool(ToolDef{
		Name:        "get_agent_update_status",
		Description: "Check real-time progress, node states, and pull logs for the latest or a specific Agent update job (admin only).",
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"job_id": strProp("Optional Agent update job ID (defaults to latest job)"),
		}, nil),
		Handler: e.toolGetAgentUpdateStatus,
	})

	// ---- Registries, System Settings, Audit Stats, Service Monitoring, WireGuard, Swarm Switch & Migration Scan ----

	e.addTool(ToolDef{
		Name:        "list_registries",
		Description: "List configured private container registries (ID, name, server_url, username; passwords are never returned).",
		InputSchema: objSchema(nil, nil),
		Handler:     e.toolListRegistries,
	})

	e.addTool(ToolDef{
		Name:        "get_system_settings",
		Description: "Read non-secret tinyPass control-plane system settings and runtime state (admin only): version, DB dialect, reverse proxy enabled & HTTP/HTTPS listen addresses, ACME email, DNS-01 provider and credential-configured flags, retention days, and Go memory/goroutines.",
		AdminOnly:   true,
		InputSchema: objSchema(nil, nil),
		Handler:     e.toolGetSystemSettings,
	})

	e.addTool(ToolDef{
		Name:        "get_audit_stats",
		Description: "Get aggregated platform audit statistics (admin only): total logs, 24h volume, 24h failures, active actors, top actions, top actors, and breakdowns by status/source/resource_type.",
		AdminOnly:   true,
		InputSchema: objSchema(nil, nil),
		Handler:     e.toolGetAuditStats,
	})

	e.addTool(ToolDef{
		Name:        "list_service_monitoring",
		Description: "Get an aggregated real-time monitoring summary across all accessible managed (and unmanaged for admins) services with per-service CPU, memory, network I/O, restart counts, and container breakdown.",
		InputSchema: objSchema(map[string]any{
			"node_id": strProp("Optional cluster/node ID filter"),
		}, nil),
		Handler: e.toolListServiceMonitoring,
	})

	e.addTool(ToolDef{
		Name:        "get_wireguard_mesh_plan",
		Description: "Inspect a Swarm cluster's WireGuard encrypted mesh plan, NAT VXLAN warning, stateful services list, and optional live WireGuard status on each node (admin only, read-only).",
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_id":     strProp("Swarm manager cluster node ID (optional if only one Swarm cluster exists)"),
			"subnet_cidr": strProp("Optional preview subnet CIDR override (e.g. '10.99.0.0/24')"),
			"live":        boolProp("Probe live WireGuard interface status from member agents (default false)"),
		}, nil),
		Handler: e.toolGetWireGuardMeshPlan,
	})

	e.addTool(ToolDef{
		Name:        "get_wireguard_mesh_status",
		Description: "Get WireGuard mesh summary and latest apply/repair job progress for a Swarm cluster (admin only, read-only).",
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_id": strProp("Swarm manager cluster node ID (optional if only one Swarm cluster exists)"),
			"job_id":  strProp("Optional specific WireGuard job ID"),
		}, nil),
		Handler: e.toolGetWireGuardMeshStatus,
	})

	e.addTool(ToolDef{
		Name:        "verify_wireguard_mesh",
		Description: "Actively probe WireGuard peer handshakes, RX/TX bytes, and ICMP tunnel ping latency across all configured Swarm cluster peers (admin only, read-only).",
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_id": strProp("Swarm manager cluster node ID (optional if only one Swarm cluster exists)"),
		}, nil),
		Handler: e.toolVerifyWireGuardMesh,
	})

	e.addTool(ToolDef{
		Name:        "get_swarm_switch_plan",
		Description: "Preview a Swarm cluster's public/private network mode switch plan, target member advertise IPs, agent auto-rejoin readiness, and stateful service impact (admin only, read-only).",
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_id": strProp("Swarm manager cluster node ID (optional if only one Swarm cluster exists)"),
			"mode":    enumProp("Target Swarm network mode (default 'public')", []string{"public", "private"}),
		}, nil),
		Handler: e.toolGetSwarmSwitchPlan,
	})

	e.addTool(ToolDef{
		Name:        "get_swarm_switch_status",
		Description: "Get the latest or specific Swarm network mode switch job status and member progress for a cluster (admin only, read-only).",
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_id": strProp("Swarm manager cluster node ID (optional if only one Swarm cluster exists)"),
			"job_id":  strProp("Optional specific Swarm switch job ID"),
		}, nil),
		Handler: e.toolGetSwarmSwitchStatus,
	})

	e.addTool(ToolDef{
		Name:        "scan_migrate_apps",
		Description: "Scan a cluster node (including its Swarm workers) or the entire fleet to discover unmanaged Docker containers, Compose stacks, and Swarm services (admin only, read-only). Useful for port conflict analysis and migration inventory.",
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"node_id": strProp("Optional cluster node ID to scope scan (omit to scan all online clusters)"),
		}, nil),
		Handler: e.toolScanMigrateApps,
	})
}

// ---- Alerts & Notifications ----

func (e *Engine) toolCreateAlertRule(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to create alert rules")
	}
	name := strings.TrimSpace(strArg(args, "name"))
	scope := strings.TrimSpace(strArg(args, "scope"))
	metricType := strings.TrimSpace(strArg(args, "metric_type"))
	if name == "" || scope == "" || metricType == "" {
		return nil, errors.New("name, scope, and metric_type are required")
	}
	targetID := strings.TrimSpace(strArg(args, "target_id"))
	if targetID == "" {
		targetID = "*"
	}
	op := strings.TrimSpace(strArg(args, "operator"))
	if op == "" {
		op = "gt"
	}
	rule := &store.AlertRule{
		Name:        name,
		Scope:       scope,
		TargetID:    targetID,
		MetricType:  metricType,
		Operator:    op,
		Threshold:   floatArg(args, "threshold", 85),
		DurationSec: intArg(args, "duration_sec", 60),
		CooldownSec: intArg(args, "cooldown_sec", 300),
		ChannelID:   strings.TrimSpace(strArg(args, "channel_id")),
		ChannelType: strings.TrimSpace(strArg(args, "channel_type")),
		WebhookURL:  strings.TrimSpace(strArg(args, "webhook_url")),
		Enabled:     true,
	}
	if err := e.store.CreateAlertRule(ctx, rule); err != nil {
		return nil, err
	}
	return map[string]any{"rule_id": rule.ID, "rule": rule}, nil
}

func (e *Engine) toolUpdateAlertRule(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to update alert rules")
	}
	ruleID := strings.TrimSpace(strArg(args, "rule_id"))
	if ruleID == "" {
		return nil, errors.New("rule_id is required")
	}
	rules, err := e.store.ListAlertRules(ctx)
	if err != nil {
		return nil, err
	}
	var existing *store.AlertRule
	for i := range rules {
		if rules[i].ID == ruleID {
			cp := rules[i]
			existing = &cp
			break
		}
	}
	if existing == nil {
		return nil, errors.New("alert rule not found")
	}
	if v, ok := args["name"].(string); ok && strings.TrimSpace(v) != "" {
		existing.Name = strings.TrimSpace(v)
	}
	if v, ok := args["scope"].(string); ok && strings.TrimSpace(v) != "" {
		existing.Scope = strings.TrimSpace(v)
	}
	if v, ok := args["target_id"].(string); ok {
		existing.TargetID = strings.TrimSpace(v)
		if existing.TargetID == "" {
			existing.TargetID = "*"
		}
	}
	if v, ok := args["metric_type"].(string); ok && strings.TrimSpace(v) != "" {
		existing.MetricType = strings.TrimSpace(v)
	}
	if v, ok := args["operator"].(string); ok && strings.TrimSpace(v) != "" {
		existing.Operator = strings.TrimSpace(v)
	}
	if _, ok := args["threshold"]; ok {
		existing.Threshold = floatArg(args, "threshold", existing.Threshold)
	}
	if _, ok := args["duration_sec"]; ok {
		existing.DurationSec = intArg(args, "duration_sec", existing.DurationSec)
	}
	if _, ok := args["cooldown_sec"]; ok {
		existing.CooldownSec = intArg(args, "cooldown_sec", existing.CooldownSec)
	}
	if v, ok := args["channel_id"].(string); ok {
		existing.ChannelID = strings.TrimSpace(v)
	}
	if v, ok := args["enabled"].(bool); ok {
		existing.Enabled = v
	}
	if err := e.store.UpdateAlertRule(ctx, existing); err != nil {
		return nil, err
	}
	return map[string]any{"status": "updated", "rule_id": existing.ID, "rule": existing}, nil
}

func (e *Engine) toolDeleteAlertRule(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to delete alert rules")
	}
	ruleID := strings.TrimSpace(strArg(args, "rule_id"))
	if ruleID == "" {
		return nil, errors.New("rule_id is required")
	}
	if err := e.store.DeleteAlertRule(ctx, ruleID); err != nil {
		return nil, err
	}
	return map[string]any{"status": "deleted", "rule_id": ruleID}, nil
}

func (e *Engine) toolListNotificationChannels(ctx context.Context, _ *store.User, _ map[string]any) (any, error) {
	channels, err := e.store.ListNotificationChannels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]store.NotificationChannel, 0, len(channels))
	for _, ch := range channels {
		masked := notify.MaskChannel(ch)
		for k, v := range masked.Config {
			if v == "" {
				continue
			}
			kl := strings.ToLower(k)
			if strings.Contains(kl, "secret") || strings.Contains(kl, "token") || strings.Contains(kl, "pass") || strings.Contains(kl, "key") || strings.Contains(kl, "webhook") {
				masked.Config[k] = mcpSecretMask
			}
		}
		out = append(out, masked)
	}
	return map[string]any{"count": len(out), "channels": out}, nil
}

func (e *Engine) toolTestNotificationChannel(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to test notification channels")
	}
	channelID := strings.TrimSpace(strArg(args, "channel_id"))
	if channelID == "" {
		return nil, errors.New("channel_id is required")
	}
	if e.bridge == nil {
		return nil, errors.New("notification testing requires full tinyPass server context")
	}
	if err := e.bridge.TestNotificationChannel(ctx, channelID); err != nil {
		return map[string]any{"ok": false, "channel_id": channelID, "error": err.Error()}, nil
	}
	return map[string]any{"ok": true, "channel_id": channelID, "message": "test notification sent"}, nil
}

// ---- Service Container Read-Only File Inspection ----

func (e *Engine) toolListServiceFiles(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	svcID := strings.TrimSpace(strArg(args, "service_id"))
	if svcID == "" {
		return nil, errors.New("service_id is required")
	}
	sv, err := e.store.GetServiceByID(ctx, svcID)
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	if e.hub == nil {
		return nil, errors.New("hub unavailable")
	}
	reqPath := strings.TrimSpace(strArg(args, "path"))
	if reqPath == "" {
		reqPath = strings.TrimSpace(sv.Workdir)
		if reqPath == "" {
			reqPath = "/"
		}
	}
	fCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return e.hub.ManageServiceFiles(fCtx, sv, docker.ServiceFileRequest{
		Action: "list",
		Path:   reqPath,
	})
}

func (e *Engine) toolReadServiceFile(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	svcID := strings.TrimSpace(strArg(args, "service_id"))
	reqPath := strings.TrimSpace(strArg(args, "path"))
	if svcID == "" || reqPath == "" {
		return nil, errors.New("service_id and path are required")
	}
	sv, err := e.store.GetServiceByID(ctx, svcID)
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	if e.hub == nil {
		return nil, errors.New("hub unavailable")
	}
	fCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := e.hub.ManageServiceFiles(fCtx, sv, docker.ServiceFileRequest{
		Action: "read",
		Path:   reqPath,
	})
	if err != nil {
		return nil, err
	}
	if res.IsBinary {
		return map[string]any{
			"path":      res.Path,
			"size":      res.Size,
			"is_binary": true,
			"message":   "binary file content omitted for safety",
		}, nil
	}
	text := ""
	if raw, derr := base64.StdEncoding.DecodeString(res.ContentBase64); derr == nil {
		text = string(raw)
		if len(text) > 16000 {
			text = text[:16000] + "\n...(truncated)..."
		}
	}
	return map[string]any{
		"path":      res.Path,
		"size":      res.Size,
		"is_binary": false,
		"content":   text,
	}, nil
}

// ---- Docker Resources, Auto-Prune & Agent Updates ----

func (e *Engine) toolListNodeDockerResources(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to inspect node Docker resources")
	}
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	if nodeID == "" {
		return nil, errors.New("node_id is required")
	}
	if _, err := e.store.GetNodeByID(ctx, nodeID); err != nil {
		return nil, err
	}
	if e.hub == nil {
		return nil, errors.New("hub unavailable")
	}
	rCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return e.hub.ListDockerResources(rCtx, nodeID)
}

func (e *Engine) toolRemoveNodeDockerResource(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to remove node Docker resources")
	}
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	kind := strings.TrimSpace(strArg(args, "kind"))
	resID := strings.TrimSpace(strArg(args, "resource_id"))
	if nodeID == "" || kind == "" || resID == "" {
		return nil, errors.New("node_id, kind, and resource_id are required")
	}
	if _, err := e.store.GetNodeByID(ctx, nodeID); err != nil {
		return nil, err
	}
	if e.hub == nil {
		return nil, errors.New("hub unavailable")
	}
	force := boolArg(args, "force", false)
	rCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := e.hub.RemoveDockerResource(rCtx, nodeID, kind, resID, force); err != nil {
		return nil, err
	}
	return map[string]any{
		"status":      "deleted",
		"node_id":     nodeID,
		"kind":        kind,
		"resource_id": resID,
		"force":       force,
	}, nil
}

func parseClusterAutoPruneInput(args map[string]any) (ClusterAutoPruneInput, bool) {
	var in ClusterAutoPruneInput
	anySet := false
	if v, ok := args["enabled"].(bool); ok {
		in.Enabled = &v
		anySet = true
	}
	if _, ok := args["interval_hours"]; ok {
		v := intArg(args, "interval_hours", 24)
		in.IntervalHours = &v
		anySet = true
	}
	if v, ok := args["prune_containers"].(bool); ok {
		in.PruneContainers = &v
		anySet = true
	}
	if v, ok := args["prune_images"].(bool); ok {
		in.PruneImages = &v
		anySet = true
	}
	if v, ok := args["include_unused_images"].(bool); ok {
		in.IncludeUnusedImages = &v
		anySet = true
	}
	if v, ok := args["prune_build_cache"].(bool); ok {
		in.PruneBuildCache = &v
		anySet = true
	}
	if _, ok := args["until_hours"]; ok {
		v := intArg(args, "until_hours", 24)
		in.UntilHours = &v
		anySet = true
	}
	if v, ok := args["include_swarm_members"].(bool); ok {
		in.IncludeSwarmMembers = &v
		anySet = true
	}
	if v, ok := args["scope"].(string); ok && strings.TrimSpace(v) != "" {
		s := strings.TrimSpace(v)
		in.Scope = &s
		anySet = true
	}
	if _, ok := args["node_ids"]; ok {
		in.NodeIDs = stringSliceArg(args, "node_ids")
		in.HasNodeIDs = true
		anySet = true
	}
	return in, anySet
}

func (e *Engine) toolGetClusterAutoPrune(ctx context.Context, u *store.User, _ map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required")
	}
	if e.bridge == nil {
		return nil, errors.New("cluster auto-prune requires full tinyPass server context")
	}
	return e.bridge.GetClusterAutoPrune(ctx)
}

func (e *Engine) toolUpdateClusterAutoPrune(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required")
	}
	if e.bridge == nil {
		return nil, errors.New("cluster auto-prune requires full tinyPass server context")
	}
	in, _ := parseClusterAutoPruneInput(args)
	return e.bridge.UpdateClusterAutoPrune(ctx, in)
}

func (e *Engine) toolRunClusterAutoPrune(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required")
	}
	if e.bridge == nil {
		return nil, errors.New("cluster auto-prune requires full tinyPass server context")
	}
	in, hasOverride := parseClusterAutoPruneInput(args)
	var overridePtr *ClusterAutoPruneInput
	if hasOverride {
		overridePtr = &in
	}
	return e.bridge.RunClusterAutoPruneNow(ctx, overridePtr)
}

func (e *Engine) toolStartAgentUpdate(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to update node agents")
	}
	if e.bridge == nil {
		return nil, errors.New("agent updates require full tinyPass server context")
	}
	nodeIDs := stringSliceArg(args, "node_ids")
	force := boolArg(args, "force", false)
	return e.bridge.StartBatchAgentUpdate(ctx, nodeIDs, force)
}

func (e *Engine) toolGetAgentUpdateStatus(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to view agent update status")
	}
	if e.bridge == nil {
		return nil, errors.New("agent update status requires full tinyPass server context")
	}
	return e.bridge.GetAgentUpdateStatus(ctx, strArg(args, "job_id"))
}

// ---- Registries, System Settings, Audit Stats, Monitoring, WireGuard, Swarm Switch & Migration ----

func (e *Engine) toolListRegistries(ctx context.Context, _ *store.User, _ map[string]any) (any, error) {
	list, err := e.store.ListRegistries(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		list[i].Password = ""
	}
	return map[string]any{"count": len(list), "registries": list}, nil
}

func (e *Engine) toolGetSystemSettings(ctx context.Context, u *store.User, _ map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to read system settings")
	}
	if e.bridge != nil {
		return e.bridge.GetSystemSettingsSummary(ctx), nil
	}
	all := e.store.GetAllSettings(ctx)
	return map[string]any{
		"version":                e.version,
		"db_dialect":             e.store.Dialect(),
		"acme_email":             all["acme_email"],
		"dns01_provider":         all["dns01_provider"],
		"cf_token_set":           all["cf_api_token"] != "",
		"aliyun_ak_set":          all["aliyun_access_key_id"] != "" && all["aliyun_access_key_secret"] != "",
		"tencent_ak_set":         all["tencent_secret_id"] != "" && all["tencent_secret_key"] != "",
		"audit_retention_days":   e.store.GetAuditRetentionDays(ctx),
	}, nil
}

func (e *Engine) toolGetAuditStats(ctx context.Context, u *store.User, _ map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to view audit statistics")
	}
	return e.store.GetAuditStats(ctx)
}

func (e *Engine) toolListServiceMonitoring(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if e.bridge == nil {
		return nil, errors.New("service monitoring summary requires full tinyPass server context")
	}
	return e.bridge.GetServiceMonitoringSummary(ctx, u, strArg(args, "node_id")), nil
}

func (e *Engine) toolGetWireGuardMeshPlan(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to inspect WireGuard mesh plan")
	}
	if e.bridge == nil {
		return nil, errors.New("WireGuard mesh inspection requires full tinyPass server context")
	}
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	if nodeID == "" {
		resolved, err := e.resolveDefaultSwarmNodeID(ctx)
		if err != nil {
			return nil, err
		}
		nodeID = resolved
	}
	return e.bridge.GetWireGuardMeshPlan(ctx, nodeID, strArg(args, "subnet_cidr"), boolArg(args, "live", false))
}

func (e *Engine) toolGetWireGuardMeshStatus(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to inspect WireGuard mesh status")
	}
	if e.bridge == nil {
		return nil, errors.New("WireGuard mesh status requires full tinyPass server context")
	}
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	if nodeID == "" {
		resolved, err := e.resolveDefaultSwarmNodeID(ctx)
		if err != nil {
			return nil, err
		}
		nodeID = resolved
	}
	return e.bridge.GetWireGuardMeshStatus(ctx, nodeID, strArg(args, "job_id"))
}

func (e *Engine) toolVerifyWireGuardMesh(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to verify WireGuard mesh")
	}
	if e.bridge == nil {
		return nil, errors.New("WireGuard mesh verification requires full tinyPass server context")
	}
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	if nodeID == "" {
		resolved, err := e.resolveDefaultSwarmNodeID(ctx)
		if err != nil {
			return nil, err
		}
		nodeID = resolved
	}
	return e.bridge.VerifyWireGuardMesh(ctx, nodeID)
}

func (e *Engine) toolGetSwarmSwitchPlan(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to inspect Swarm switch plan")
	}
	if e.bridge == nil {
		return nil, errors.New("Swarm switch planning requires full tinyPass server context")
	}
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	if nodeID == "" {
		resolved, err := e.resolveDefaultSwarmNodeID(ctx)
		if err != nil {
			return nil, err
		}
		nodeID = resolved
	}
	mode := strArg(args, "mode")
	if mode == "" {
		mode = "public"
	}
	return e.bridge.GetSwarmSwitchPlan(ctx, nodeID, mode)
}

func (e *Engine) toolGetSwarmSwitchStatus(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to inspect Swarm switch status")
	}
	if e.bridge == nil {
		return nil, errors.New("Swarm switch status requires full tinyPass server context")
	}
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	if nodeID == "" {
		resolved, err := e.resolveDefaultSwarmNodeID(ctx)
		if err != nil {
			return nil, err
		}
		nodeID = resolved
	}
	return e.bridge.GetSwarmSwitchStatus(ctx, nodeID, strArg(args, "job_id"))
}

func (e *Engine) toolScanMigrateApps(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to scan unmanaged host applications")
	}
	if e.bridge == nil {
		return nil, errors.New("migration discovery requires full tinyPass server context")
	}
	return e.bridge.ScanMigrateApps(ctx, strArg(args, "node_id"))
}
