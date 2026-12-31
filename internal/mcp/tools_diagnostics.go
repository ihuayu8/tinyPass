package mcp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/netutil"
	"github.com/tinypass/tinypass/internal/store"
)

type diagnosticFinding struct {
	Severity     string `json:"severity"` // critical | warning | info
	Category     string `json:"category"` // node | swarm | agent | resource | replica | container | port | network | dns | tls | deployment | alert | control_plane
	ResourceType string `json:"resource_type,omitempty"`
	ResourceID   string `json:"resource_id,omitempty"`
	ResourceName string `json:"resource_name,omitempty"`
	Message      string `json:"message"`
	Suggestion   string `json:"suggestion,omitempty"`
}

func severityRank(sev string) int {
	switch sev {
	case "critical":
		return 0
	case "warning":
		return 1
	default:
		return 2
	}
}

func overallFromFindings(findings []diagnosticFinding) string {
	for _, f := range findings {
		if f.Severity == "critical" {
			return "critical"
		}
	}
	for _, f := range findings {
		if f.Severity == "warning" {
			return "warning"
		}
	}
	return "healthy"
}

// ---- 1. Platform / Cluster Health Check Patrol ----

func (e *Engine) toolRunHealthCheck(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	nodeFilter := strings.TrimSpace(strArg(args, "node_id"))
	projectFilter := strings.TrimSpace(strArg(args, "project_id"))
	cpuThresh := floatArg(args, "cpu_threshold", 85)
	memThresh := floatArg(args, "mem_threshold", 85)
	diskThresh := floatArg(args, "disk_threshold", 85)
	if cpuThresh <= 0 {
		cpuThresh = 85
	}
	if memThresh <= 0 {
		memThresh = 85
	}
	if diskThresh <= 0 {
		diskThresh = 85
	}

	if projectFilter != "" {
		if err := e.ensureProjectRead(ctx, u, projectFilter); err != nil {
			return nil, err
		}
	}

	clusters, err := e.listClusterNodesData(ctx)
	if err != nil {
		return nil, err
	}
	servers, _ := e.listServerInventoryData(ctx)

	var findings []diagnosticFinding
	addFinding := func(f diagnosticFinding) {
		findings = append(findings, f)
	}

	// Filter clusters & servers if nodeFilter is specified.
	filteredClusters := make([]ClusterNodeSummary, 0, len(clusters))
	for _, cl := range clusters {
		if nodeFilter != "" && cl.ID != nodeFilter {
			continue
		}
		filteredClusters = append(filteredClusters, cl)
	}
	filteredServers := make([]ServerInventoryItem, 0, len(servers))
	allowedServerIDs := map[string]bool{}
	for _, sv := range servers {
		if nodeFilter != "" && sv.ClusterID != nodeFilter && sv.ID != nodeFilter {
			continue
		}
		filteredServers = append(filteredServers, sv)
		allowedServerIDs[sv.ID] = true
	}

	// 1. Check registered clusters & Swarm topology anomalies.
	outdatedAgents := 0
	for _, cl := range filteredClusters {
		if cl.Status != "online" {
			addFinding(diagnosticFinding{
				Severity:     "critical",
				Category:     "node",
				ResourceType: "node",
				ResourceID:   cl.ID,
				ResourceName: cl.Name,
				Message:      fmt.Sprintf("集群节点 %s 当前离线 (mode=%s)", cl.Name, cl.Mode),
				Suggestion:   "检查目标服务器网络连通性与 tinypass-agent 容器运行状态，可使用 ping_node 复测。",
			})
		} else if !cl.DockerAvailable {
			addFinding(diagnosticFinding{
				Severity:     "critical",
				Category:     "node",
				ResourceType: "node",
				ResourceID:   cl.ID,
				ResourceName: cl.Name,
				Message:      fmt.Sprintf("节点 %s 的 Docker Engine 不可用", cl.Name),
				Suggestion:   "检查目标主机的 dockerd 服务状态与 /var/run/docker.sock 挂载权限。",
			})
		}
		if cl.NeedsUpdate {
			outdatedAgents++
			addFinding(diagnosticFinding{
				Severity:     "warning",
				Category:     "agent",
				ResourceType: "node",
				ResourceID:   cl.ID,
				ResourceName: cl.Name,
				Message:      fmt.Sprintf("节点 %s 的 Agent 版本过旧 (当前 v%s，控制面 v%s)", cl.Name, cl.AgentVersion, cl.TargetVersion),
				Suggestion:   "在「服务器集群」页面执行一键更新 Agent，避免缺失端口诊断、实时日志或 TLS 重试能力。",
			})
		}
		if e.bridge != nil && cl.Status == "online" && cl.DockerAvailable && cl.SwarmActive && cl.SwarmRole == "manager" {
			if sw, agentErr, ierr := e.bridge.InspectSwarmCluster(ctx, cl.ID, false); ierr == nil && sw != nil {
				if sw.LoopbackAdvertiseWarning {
					addFinding(diagnosticFinding{
						Severity:     "critical",
						Category:     "swarm",
						ResourceType: "node",
						ResourceID:   cl.ID,
						ResourceName: cl.Name,
						Message:      fmt.Sprintf("集群 %s 的 Swarm 通告地址包含回环/无效地址 (advertise=%s)", cl.Name, sw.AdvertiseAddr),
						Suggestion:   "多节点 Swarm 若使用 127.0.0.1/0.0.0.0 通告地址会导致 Overlay 与 Ingress 网格失效，请使用同 VPC 内网 IP 重新初始化或加入。",
					})
				}
				if agentErr != "" {
					addFinding(diagnosticFinding{
						Severity:     "warning",
						Category:     "agent",
						ResourceType: "node",
						ResourceID:   cl.ID,
						ResourceName: cl.Name,
						Message:      fmt.Sprintf("集群 %s 自动部署 Swarm 成员 Agent 异常: %s", cl.Name, agentErr),
						Suggestion:   "确认 TINYPASS_PUBLIC_URL 可从工作节点访问后，可调用 sync_swarm_agents 重试同步。",
					})
				}
			}
		}
	}

	// 2. Check EVERY physical/Swarm member server (readiness, agent, CPU/RAM/Disk).
	serversOnline := 0
	for _, sv := range filteredServers {
		if sv.Status == "online" {
			serversOnline++
		}
		if sv.Mode == "swarm_member" {
			if sv.SwarmState != "" && sv.SwarmState != "ready" {
				addFinding(diagnosticFinding{
					Severity:     "critical",
					Category:     "swarm",
					ResourceType: "server",
					ResourceID:   sv.ID,
					ResourceName: sv.DisplayName,
					Message:      fmt.Sprintf("Swarm 成员节点 %s 状态异常 (state=%s, role=%s)", sv.DisplayName, sv.SwarmState, sv.SwarmRole),
					Suggestion:   "检查该工作节点的 Docker 状态、与管理节点 TCP 2377 / 7946 连通性，可使用 diagnose_cluster_network 进一步排查。",
				})
			}
			if sv.SwarmAvailability == "drain" || sv.SwarmAvailability == "pause" {
				addFinding(diagnosticFinding{
					Severity:     "info",
					Category:     "swarm",
					ResourceType: "server",
					ResourceID:   sv.ID,
					ResourceName: sv.DisplayName,
					Message:      fmt.Sprintf("Swarm 成员节点 %s 当前处于 %s 模式，不会调度新副本", sv.DisplayName, sv.SwarmAvailability),
					Suggestion:   "若维护已完成，可通过 update_swarm_node 将其 availability 恢复为 active。",
				})
			}
			if sv.SwarmState == "ready" && sv.AgentStatus != "online" {
				addFinding(diagnosticFinding{
					Severity:     "warning",
					Category:     "agent",
					ResourceType: "server",
					ResourceID:   sv.ID,
					ResourceName: sv.DisplayName,
					Message:      fmt.Sprintf("Swarm 成员 %s 的监控/诊断 Agent 未在线 (agent_status=%s)", sv.DisplayName, sv.AgentStatus),
					Suggestion:   "可调用 sync_swarm_agents 同步全局 tinypass-node-agent 服务，并检查工作节点能否访问控制面地址。",
				})
			}
			if sv.NeedsUpdate {
				outdatedAgents++
				addFinding(diagnosticFinding{
					Severity:     "warning",
					Category:     "agent",
					ResourceType: "server",
					ResourceID:   sv.ID,
					ResourceName: sv.DisplayName,
					Message:      fmt.Sprintf("Swarm 成员 %s 的 Agent 版本过旧 (当前 v%s)", sv.DisplayName, sv.AgentVersion),
					Suggestion:   "在「服务器集群」页触发一键更新或调用 sync_swarm_agents 滚动升级成员 Agent。",
				})
			}
		}
		if sv.LiveMetrics != nil {
			hm := sv.LiveMetrics
			if hm.CPUPct >= cpuThresh {
				sev := "warning"
				if hm.CPUPct >= 95 {
					sev = "critical"
				}
				addFinding(diagnosticFinding{
					Severity:     sev,
					Category:     "resource",
					ResourceType: "server",
					ResourceID:   sv.ID,
					ResourceName: sv.DisplayName,
					Message:      fmt.Sprintf("服务器 %s CPU 使用率偏高: %.1f%% (load1=%.2f)", sv.DisplayName, hm.CPUPct, hm.Load1),
					Suggestion:   "调用 list_live_containers 按该 server_id 定位高 CPU 容器。",
				})
			}
			if hm.MemPct >= memThresh {
				sev := "warning"
				if hm.MemPct >= 95 {
					sev = "critical"
				}
				addFinding(diagnosticFinding{
					Severity:     sev,
					Category:     "resource",
					ResourceType: "server",
					ResourceID:   sv.ID,
					ResourceName: sv.DisplayName,
					Message:      fmt.Sprintf("服务器 %s 内存使用率偏高: %.1f%%", sv.DisplayName, hm.MemPct),
					Suggestion:   "调用 list_live_containers 排查高内存占用容器，必要时设置 mem_limit_mb 或扩容节点。",
				})
			}
			if hm.DiskPct >= diskThresh {
				sev := "warning"
				if hm.DiskPct >= 95 {
					sev = "critical"
				}
				addFinding(diagnosticFinding{
					Severity:     sev,
					Category:     "resource",
					ResourceType: "server",
					ResourceID:   sv.ID,
					ResourceName: sv.DisplayName,
					Message:      fmt.Sprintf("服务器 %s 磁盘使用率偏高: %.1f%%", sv.DisplayName, hm.DiskPct),
					Suggestion:   "可对对应集群节点执行 prune_node 清理闲置镜像与构建缓存，并检查宿主机日志与卷占用。",
				})
			}
		}
	}

	// 3. Check accessible services, containers, domains/TLS, and recent failed deployments.
	projects, _ := e.store.ListProjectsForUser(ctx, u.ID, u.GlobalRole)
	allowedProjects := make(map[string]bool, len(projects))
	for _, p := range projects {
		if projectFilter == "" || p.ID == projectFilter {
			allowedProjects[p.ID] = true
		}
	}
	allServices, _ := e.store.ListAllServices(ctx, nodeFilter)
	var visibleServices []store.Service
	svcByID := make(map[string]store.Service)
	for _, sv := range allServices {
		if !allowedProjects[sv.ProjectID] {
			continue
		}
		visibleServices = append(visibleServices, sv)
		svcByID[sv.ID] = sv
	}

	var containers []store.ContainerMetric
	if e.monitor != nil {
		containers = e.monitor.Snapshot().Containers
	}
	runningBySvc := map[string]int{}
	unhealthyContainers := 0
	for _, c := range containers {
		if nodeFilter != "" && !allowedServerIDs[c.NodeID] {
			continue
		}
		if c.ServiceID != "" {
			if _, ok := svcByID[c.ServiceID]; !ok {
				continue
			}
			if c.Status == "running" {
				runningBySvc[c.ServiceID]++
			}
		} else if !auth.IsAdmin(u) || projectFilter != "" {
			continue
		}
		if c.Health == "unhealthy" {
			unhealthyContainers++
			addFinding(diagnosticFinding{
				Severity:     "critical",
				Category:     "container",
				ResourceType: "service",
				ResourceID:   c.ServiceID,
				ResourceName: strings.TrimPrefix(c.ContainerName, "/"),
				Message:      fmt.Sprintf("容器 %s 健康检查失败 (health=unhealthy, restarts=%d)", strings.TrimPrefix(c.ContainerName, "/"), c.RestartCount),
				Suggestion:   "调用 diagnose_service 或 get_service_logs 排查容器启动或健康检查接口报错。",
			})
		} else if c.RestartCount >= 3 {
			addFinding(diagnosticFinding{
				Severity:     "warning",
				Category:     "container",
				ResourceType: "service",
				ResourceID:   c.ServiceID,
				ResourceName: strings.TrimPrefix(c.ContainerName, "/"),
				Message:      fmt.Sprintf("容器 %s 已发生 %d 次重启 (status=%s)", strings.TrimPrefix(c.ContainerName, "/"), c.RestartCount, c.Status),
				Suggestion:   "检查容器日志是否存在 OOM、依赖连接失败或未捕获异常。",
			})
		}
	}

	runningSvcs, errorSvcs, tlsErrorDomains := 0, 0, 0
	nowUnix := time.Now().Unix()
	for _, sv := range visibleServices {
		switch sv.Status {
		case "running":
			runningSvcs++
			if len(containers) > 0 && sv.Replicas > 0 {
				actualRun := runningBySvc[sv.ID]
				if actualRun == 0 {
					addFinding(diagnosticFinding{
						Severity:     "critical",
						Category:     "replica",
						ResourceType: "service",
						ResourceID:   sv.ID,
						ResourceName: sv.Name,
						Message:      fmt.Sprintf("服务 %s 标记为 running，但监控中未检测到运行中容器 (期望副本 %d)", sv.Name, sv.Replicas),
						Suggestion:   "调用 diagnose_service 检查 Swarm 任务状态、节点调度错误与容器日志。",
					})
				} else if sv.Type != "compose" && actualRun < sv.Replicas {
					addFinding(diagnosticFinding{
						Severity:     "warning",
						Category:     "replica",
						ResourceType: "service",
						ResourceID:   sv.ID,
						ResourceName: sv.Name,
						Message:      fmt.Sprintf("服务 %s 运行副本不足 (%d/%d)", sv.Name, actualRun, sv.Replicas),
						Suggestion:   "调用 get_service_tasks 查看缺失副本的调度报错与节点可用性。",
					})
				}
			}
		case "error":
			errorSvcs++
			addFinding(diagnosticFinding{
				Severity:     "critical",
				Category:     "replica",
				ResourceType: "service",
				ResourceID:   sv.ID,
				ResourceName: sv.Name,
				Message:      fmt.Sprintf("服务 %s 当前处于异常状态 (status=error)", sv.Name),
				Suggestion:   "调用 diagnose_service 查看最近部署日志、Swarm 任务错误与容器日志。",
			})
		}

		for _, d := range sv.Domains {
			if !d.HTTPSEnabled {
				continue
			}
			switch d.TLSStatus {
			case "error":
				tlsErrorDomains++
				detail := d.TLSLastError
				if detail == "" {
					detail = "证书签发失败"
				}
				addFinding(diagnosticFinding{
					Severity:     "critical",
					Category:     "tls",
					ResourceType: "domain",
					ResourceID:   d.ID,
					ResourceName: d.Host,
					Message:      fmt.Sprintf("域名 %s (服务 %s) HTTPS 证书异常: %s", d.Host, sv.Name, detail),
					Suggestion:   "先用 check_domain_dns 确认解析，再调用 retry_domain_tls 重试签发并检查 80/443 端口监听。",
				})
			case "expiring":
				addFinding(diagnosticFinding{
					Severity:     "warning",
					Category:     "tls",
					ResourceType: "domain",
					ResourceID:   d.ID,
					ResourceName: d.Host,
					Message:      fmt.Sprintf("域名 %s HTTPS 证书即将过期", d.Host),
					Suggestion:   "可调用 retry_domain_tls 触发续期并确认 80/443 端口或 DNS-01 配置正常。",
				})
			case "pending":
				if d.CreatedAt > 0 && nowUnix-d.CreatedAt > 600 {
					msg := fmt.Sprintf("域名 %s HTTPS 证书长时间处于 pending 状态", d.Host)
					if d.TLSLastError != "" {
						msg += ": " + d.TLSLastError
					}
					addFinding(diagnosticFinding{
						Severity:     "warning",
						Category:     "tls",
						ResourceType: "domain",
						ResourceID:   d.ID,
						ResourceName: d.Host,
						Message:      msg,
						Suggestion:   "调用 check_domain_dns 验证公网解析，并通过 retry_domain_tls 查看 80/443 监听或 ACME 报错。",
					})
				}
			}
		}
	}

	// 4. Firing alerts.
	firingAlerts := 0
	if events, aerr := e.store.ListAlertEvents(ctx, 50); aerr == nil {
		for _, ev := range events {
			if ev.State != "firing" {
				continue
			}
			firingAlerts++
			sev := "warning"
			if ev.Severity == "critical" {
				sev = "critical"
			}
			addFinding(diagnosticFinding{
				Severity:     sev,
				Category:     "alert",
				ResourceType: ev.Scope,
				ResourceID:   ev.TargetID,
				ResourceName: ev.RuleName,
				Message:      fmt.Sprintf("告警触发中 [%s]: %s (value=%.2f)", ev.RuleName, ev.Message, ev.Value),
			})
		}
	}

	// 5. Recent failed deployments (last 24h) for visible services.
	if deps, derr := e.store.ListDeployments(ctx, "", 20); derr == nil {
		seenSvc := map[string]bool{}
		cutoff := nowUnix - 24*3600
		for _, dep := range deps {
			if dep.Status != "failed" || dep.StartedAt < cutoff || seenSvc[dep.ServiceID] {
				continue
			}
			if _, ok := svcByID[dep.ServiceID]; !ok {
				continue
			}
			seenSvc[dep.ServiceID] = true
			addFinding(diagnosticFinding{
				Severity:     "warning",
				Category:     "deployment",
				ResourceType: "service",
				ResourceID:   dep.ServiceID,
				ResourceName: dep.ServiceName,
				Message:      fmt.Sprintf("服务 %s 最近 24 小时内有部署失败 (deployment=%s): %s", dep.ServiceName, dep.ID, dep.ErrorMsg),
				Suggestion:   "调用 get_deployment_logs 查看详细构建/部署日志。",
			})
		}
	}

	// 5b. Failed enabled cron jobs and recent failed backups (last 24h) for visible projects/services.
	failedCronJobs := 0
	if jobs, cerr := e.store.ListCronJobs(ctx, projectFilter, ""); cerr == nil {
		for _, j := range jobs {
			if !j.Enabled || j.LastStatus != "failed" {
				continue
			}
			if j.ProjectID != "" && !allowedProjects[j.ProjectID] {
				continue
			}
			if nodeFilter != "" && j.NodeID != nodeFilter {
				continue
			}
			failedCronJobs++
			addFinding(diagnosticFinding{
				Severity:     "warning",
				Category:     "cron",
				ResourceType: "cron_job",
				ResourceID:   j.ID,
				ResourceName: j.Name,
				Message:      fmt.Sprintf("定时任务 %s 最近一次执行失败 (cron=%s)", j.Name, j.CronExpr),
				Suggestion:   "调用 list_cron_runs 查看退出码与错误输出。",
			})
		}
	}
	failedBackups := 0
	if recs, berr := e.store.ListBackupRecords(ctx, "", 30); berr == nil {
		seenBkpSvc := map[string]bool{}
		cutoff := nowUnix - 24*3600
		for _, rec := range recs {
			if rec.Status != "failed" || rec.CreatedAt < cutoff || seenBkpSvc[rec.ServiceID] {
				continue
			}
			sv, ok := svcByID[rec.ServiceID]
			if !ok {
				continue
			}
			seenBkpSvc[rec.ServiceID] = true
			failedBackups++
			addFinding(diagnosticFinding{
				Severity:     "warning",
				Category:     "backup",
				ResourceType: "service",
				ResourceID:   rec.ServiceID,
				ResourceName: sv.Name,
				Message:      fmt.Sprintf("服务 %s 最近 24 小时内存在失败备份 (%s): %s", sv.Name, rec.Filename, rec.ErrorMsg),
				Suggestion:   "调用 list_backup_records 或 test_backup_storage 检查备份存储与服务状态。",
			})
		}
	}

	// 6. Control-plane self health.
	if e.monitor != nil && e.monitor.ControlPlane() != nil {
		if latest := e.monitor.ControlPlane().Latest(); latest != nil {
			if latest.DBPingMs > 200 {
				addFinding(diagnosticFinding{
					Severity:     "warning",
					Category:     "control_plane",
					ResourceType: "control_plane",
					ResourceName: "tinyPass Control Plane",
					Message:      fmt.Sprintf("控制面数据库延迟偏高: %.1fms (open=%d, wait=%d)", latest.DBPingMs, latest.DBOpenConns, latest.DBWaitCount),
				})
			}
			if latest.API5xx > 0 && latest.APIErrRatePct >= 5 {
				addFinding(diagnosticFinding{
					Severity:     "warning",
					Category:     "control_plane",
					ResourceType: "control_plane",
					ResourceName: "tinyPass Control Plane",
					Message:      fmt.Sprintf("控制面近期 API 5xx 错误率偏高: %.1f%% (%d 次)", latest.APIErrRatePct, latest.API5xx),
				})
			}
		}
	}

	sort.SliceStable(findings, func(i, j int) bool {
		return severityRank(findings[i].Severity) < severityRank(findings[j].Severity)
	})

	criticalCount, warningCount := 0, 0
	for _, f := range findings {
		if f.Severity == "critical" {
			criticalCount++
		} else if f.Severity == "warning" {
			warningCount++
		}
	}

	if findings == nil {
		findings = []diagnosticFinding{}
	}

	return map[string]any{
		"checked_at":     nowUnix,
		"overall_status": overallFromFindings(findings),
		"summary": map[string]any{
			"clusters_total":       len(filteredClusters),
			"servers_total":        len(filteredServers),
			"servers_online":       serversOnline,
			"services_total":       len(visibleServices),
			"services_running":     runningSvcs,
			"services_error":       errorSvcs,
			"unhealthy_containers": unhealthyContainers,
			"tls_error_domains":    tlsErrorDomains,
			"firing_alerts":        firingAlerts,
			"outdated_agents":      outdatedAgents,
			"failed_cron_jobs":     failedCronJobs,
			"failed_backups":       failedBackups,
			"critical_issues":      criticalCount,
			"warning_issues":       warningCount,
		},
		"issues": findings,
	}, nil
}

// ---- 2. Bidirectional Cluster Network & Service Port Diagnostics ----

func isDiagCheckSkipped(status string) bool {
	switch status {
	case "offline", "upgrade", "unavailable", "no_network", "invalid", "cancelled":
		return true
	default:
		return false
	}
}

type networkAdviceItem struct {
	Severity string `json:"severity"` // critical | warning | info
	Code     string `json:"code"`
	Message  string `json:"message"`
}

// buildNetworkDiagnosticAdvice mirrors web/src/lib/networkDiagnostics.ts so MCP clients and
// the AI Assistant get exact, structured root-cause analysis alongside raw TCP probe results.
func buildNetworkDiagnosticAdvice(report *NetworkDiagnosticReport) []networkAdviceItem {
	if report == nil {
		return nil
	}
	var advice []networkAdviceItem
	add := func(sev, code, msg string) {
		advice = append(advice, networkAdviceItem{Severity: sev, Code: code, Message: msg})
	}
	nameOf := func(id string) string {
		if id == "panel" {
			return "控制面 (panel)"
		}
		for _, n := range report.Nodes {
			if n.ID == id {
				if n.Name != "" {
					return n.Name
				}
				return n.ID
			}
		}
		return id
	}
	failed := func(c NetworkDiagnosticCheck) bool {
		return c.Status != "ok" && !isDiagCheckSkipped(c.Status)
	}

	if report.Cached {
		add("info", "cached_topology", "管理节点暂时无法响应，本次使用 2 分钟内的集群拓扑缓存。")
	}
	for _, n := range report.Nodes {
		if n.Agent == "upgrade" {
			add("warning", "agent_upgrade_required", "存在旧版 Agent 无法发起主动检测，请先在「服务器集群」页更新对应节点 Agent。")
			break
		}
	}
	for _, n := range report.Nodes {
		if n.Agent == "offline" || n.Agent == "unavailable" {
			add("warning", "agent_offline", "部分节点 Agent 未响应，请检查节点在线状态及 Agent 到控制面的连接。")
			break
		}
	}
	for _, n := range report.Nodes {
		if n.State != "ready" {
			add("critical", "node_not_ready", fmt.Sprintf("节点 %s 尚未就绪 (state=%s)，请检查 Docker 状态和 Swarm 成员状态。", nameOf(n.ID), n.State))
		}
	}

	var invalidTargets []string
	for _, c := range report.Checks {
		if c.Status == "invalid" {
			nm := nameOf(c.Target)
			if !slices.Contains(invalidTargets, nm) {
				invalidTargets = append(invalidTargets, nm)
			}
		}
	}
	if len(invalidTargets) > 0 {
		add("critical", "invalid_advertise_addr",
			fmt.Sprintf("节点 %s 的 Swarm 通告地址无效（通常因初始化时使用了 127.0.0.1 或 0.0.0.0），会导致跨节点 Overlay 网络与 Ingress 端口网格全部失效；请使用同 VPC 内网 IP 重新初始化或加入 Swarm。", strings.Join(invalidTargets, "、")))
	}

	if len(report.Nodes) < 2 && report.Service == nil {
		add("info", "single_node_only", "当前集群只有一个节点，无法执行跨节点双向互测。")
	}

	for _, c := range report.Checks {
		if c.Kind == "manager" && failed(c) {
			add("critical", "manager_port_failed", fmt.Sprintf("管理端口连接失败 (%s -> %s %s:%d, %s)。请核对管理节点通告地址和节点间 TCP %d 入站规则。", nameOf(c.Source), nameOf(c.Target), c.IP, c.Port, c.Status, c.Port))
			break
		}
	}

	var gossip []NetworkDiagnosticCheck
	for _, c := range report.Checks {
		if c.Kind == "gossip" {
			gossip = append(gossip, c)
		}
	}
	asymmetricFound := false
	for _, c := range gossip {
		if !failed(c) {
			continue
		}
		for _, rev := range gossip {
			if rev.Source == c.Target && rev.Target == c.Source && rev.Status == "ok" {
				add("critical", "gossip_asymmetric",
					fmt.Sprintf("%s → %s TCP 7946 节点发现单向失败 (%s)，反向正常。请检查源节点出站、目标节点入站安全组及回程路由。", nameOf(c.Source), nameOf(c.Target), c.Status))
				asymmetricFound = true
				break
			}
		}
		if asymmetricFound {
			break
		}
	}
	if !asymmetricFound {
		for _, c := range gossip {
			if failed(c) {
				add("critical", "gossip_failed", "节点发现端口 TCP 7946 连通失败。请检查节点间路由及 TCP/UDP 7946 双向安全组规则。")
				break
			}
		}
	}

	if report.Service == nil {
		return advice
	}

	svc := report.Service
	switch svc.Status {
	case "missing":
		add("critical", "port_not_published", fmt.Sprintf("Docker Swarm 当前未发布 TCP %d 端口。请核对最近部署记录和已保存的端口映射。", svc.Mapping.HostPort))
	case "changed":
		add("warning", "port_mapping_changed", fmt.Sprintf("Docker 实际发布配置与数据库保存值不一致（实际目标端口 %d / %s 模式），本次按实际配置检测，请核对是否需要重新部署。", svc.Actual.ContainerPort, svc.Actual.PublishMode))
	case "unknown":
		add("warning", "live_ports_unavailable", "无法读取 Docker 实际发布端口，已跳过发布端口与公网检测。请检查管理节点 Agent 版本及服务状态。")
	}
	if svc.Running < 0 {
		add("warning", "tasks_unavailable", "无法获取服务运行副本，请检查 Swarm 任务列表。")
	} else if svc.Running == 0 {
		add("critical", "no_running_replicas", "当前服务没有运行中的副本，请先排查 Swarm 任务错误和容器启动日志。")
	}
	for _, n := range report.Nodes {
		if n.Unhealthy > 0 {
			add("critical", "container_unhealthy", fmt.Sprintf("节点 %s 上检测到 %d 个不健康容器，请优先排查应用日志与健康检查配置。", nameOf(n.ID), n.Unhealthy))
		}
	}
	if svc.Actual != nil && svc.Actual.PublishMode == "host" {
		add("info", "host_publish_mode", "当前端口为 host 发布模式，仅在运行副本的节点监听端口，外部访问必须指向对应副本节点 IP。")
	}
	if svc.Actual != nil {
		for _, n := range report.Nodes {
			if (svc.Actual.PublishMode != "host" || n.Running > 0) && n.PublicIP == "" {
				add("info", "missing_public_ip", fmt.Sprintf("节点 %s 缺少公网 IP，已跳过该节点的公网入口检测。", nameOf(n.ID)))
			}
		}
	}

	var localPublished, externalFailed []NetworkDiagnosticCheck
	localFailed := false
	crossFailed := false
	taskFailed := false
	hasValidTaskCheck := false
	for _, c := range report.Checks {
		switch c.Kind {
		case "published":
			if c.Source == c.Target {
				localPublished = append(localPublished, c)
				if failed(c) {
					localFailed = true
				}
			} else if failed(c) {
				crossFailed = true
			}
		case "public":
			if failed(c) {
				externalFailed = append(externalFailed, c)
			}
		case "task":
			if !isDiagCheckSkipped(c.Status) {
				hasValidTaskCheck = true
			}
			if failed(c) {
				taskFailed = true
			}
		}
	}

	outsideOnlyFound := false
	for _, ext := range externalFailed {
		for _, loc := range localPublished {
			if loc.Target == ext.Target && loc.Status == "ok" {
				add("critical", "public_only_blocked",
					fmt.Sprintf("节点 %s 本地发布端口可达，但控制面经公网 %s:%d 访问失败 (%s)。请检查云安全组入站规则、宿主机防火墙、公网 IP/NAT 及来源限制。", nameOf(ext.Target), ext.IP, ext.Port, ext.Status))
				outsideOnlyFound = true
				break
			}
		}
		if outsideOnlyFound {
			break
		}
	}
	if localFailed {
		add("critical", "local_published_failed", "节点自身访问发布端口失败。请检查容器内应用是否监听目标端口且绑定在 0.0.0.0（非 127.0.0.1），以及宿主机 Docker 转发规则。")
	}
	if crossFailed {
		add("critical", "cross_node_published_failed", "跨节点访问 Swarm 发布端口失败。请对比目标节点自测结果，排查节点间防火墙规则与 Swarm Ingress 路由网格。")
	}
	if taskFailed {
		add("critical", "task_overlay_failed", "副本 Overlay IP 直连失败/超时。请检查节点间 UDP 4789 (VXLAN Overlay) 与 TCP/UDP 7946 是否在云安全组/防火墙放行；同 VPC 云服务器请使用内网 IP 作为 Swarm --advertise-addr，避免 NAT 公网 IP 导致 VXLAN 丢包。")
	}
	if svc.Running > 0 && !hasValidTaskCheck {
		add("info", "task_probe_unavailable", "缺少已接入业务 Overlay 网络的 Agent 或副本 Overlay 地址，未完成容器直连测试。")
	}
	if len(externalFailed) > 0 && !outsideOnlyFound && !localFailed {
		add("warning", "public_failed", "控制面访问公网入口失败。请核对公网 IP、云安全组与允许来源，并结合节点自测结果定位。")
	}
	return advice
}

func (e *Engine) toolDiagnoseClusterNetwork(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to run cluster network & port diagnostics")
	}
	if e.bridge == nil {
		return nil, errors.New("cluster network diagnostics require full tinyPass server context")
	}

	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	serviceID := strings.TrimSpace(strArg(args, "service_id"))
	publishedPort := intArg(args, "published_port", 0)
	var members []string
	if rawMembers, ok := args["members"].([]any); ok {
		for _, item := range rawMembers {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				members = append(members, strings.TrimSpace(s))
			}
		}
	}

	var availableTCPPorts []int
	if serviceID != "" {
		sv, err := e.store.GetServiceByID(ctx, serviceID)
		if err != nil {
			return nil, fmt.Errorf("service not found: %w", err)
		}
		if sv.Type == "compose" {
			return nil, errors.New("diagnose_cluster_network applies to Docker Swarm services; use diagnose_service for Compose services")
		}
		if nodeID == "" {
			nodeID = sv.NodeID
		}
		for _, p := range sv.Ports {
			if p.HostPort > 0 && (p.Protocol == "" || strings.EqualFold(p.Protocol, "tcp")) {
				availableTCPPorts = append(availableTCPPorts, p.HostPort)
			}
		}
		if publishedPort == 0 {
			if len(availableTCPPorts) == 0 {
				return nil, fmt.Errorf("service %q has no saved published TCP ports; omit service_id to test Swarm cluster node connectivity, or use diagnose_service to probe internal container overlay ports and bound domains", sv.Name)
			}
			publishedPort = availableTCPPorts[0]
		}
	}
	if nodeID == "" {
		resolved, err := e.resolveDefaultSwarmNodeID(ctx)
		if err != nil {
			return nil, err
		}
		nodeID = resolved
	}
	node, err := e.store.GetNodeByID(ctx, nodeID)
	if err != nil {
		return nil, err
	}

	report, err := e.bridge.RunNetworkDiagnostics(ctx, NetworkDiagnosticsInput{
		NodeID:        nodeID,
		Members:       members,
		ServiceID:     serviceID,
		PublishedPort: publishedPort,
	})
	if err != nil {
		return nil, err
	}

	nameByID := map[string]string{"panel": "panel"}
	for _, n := range report.Nodes {
		nameByID[n.ID] = n.Name
	}

	type kindSummary struct {
		Total   int `json:"total"`
		OK      int `json:"ok"`
		Failed  int `json:"failed"`
		Skipped int `json:"skipped"`
	}
	byKind := map[string]*kindSummary{}
	var failedChecks []map[string]any
	enrichedChecks := make([]map[string]any, 0, len(report.Checks))
	for _, c := range report.Checks {
		ks, ok := byKind[c.Kind]
		if !ok {
			ks = &kindSummary{}
			byKind[c.Kind] = ks
		}
		ks.Total++
		switch {
		case c.Status == "ok":
			ks.OK++
		case isDiagCheckSkipped(c.Status):
			ks.Skipped++
		default:
			ks.Failed++
		}
		entry := map[string]any{
			"source":      c.Source,
			"source_name": nameByID[c.Source],
			"target":      c.Target,
			"target_name": nameByID[c.Target],
			"kind":        c.Kind,
			"ip":          c.IP,
			"port":        c.Port,
			"status":      c.Status,
			"latency_ms":  round2(c.LatencyMS),
		}
		if c.Network != "" {
			entry["network"] = c.Network
		}
		enrichedChecks = append(enrichedChecks, entry)
		if c.Status != "ok" && (c.Status == "invalid" || !isDiagCheckSkipped(c.Status)) {
			failedChecks = append(failedChecks, entry)
		}
	}

	advice := buildNetworkDiagnosticAdvice(report)
	overall := "healthy"
	for _, a := range advice {
		if a.Severity == "critical" {
			overall = "failed"
			break
		}
		if a.Severity == "warning" {
			overall = "degraded"
		}
	}
	if len(failedChecks) > 0 && overall == "healthy" {
		overall = "failed"
	}

	resp := map[string]any{
		"cluster_node_id":   node.ID,
		"cluster_node_name": node.Name,
		"checked_at":        report.CheckedAt,
		"cached":            report.Cached,
		"overall_status":    overall,
		"nodes":             report.Nodes,
		"service":           report.Service,
		"summary": map[string]any{
			"by_kind":       byKind,
			"failed_count":  len(failedChecks),
			"failed_checks": failedChecks,
		},
		"advice": advice,
		"checks": enrichedChecks,
	}
	if len(availableTCPPorts) > 1 {
		resp["available_tcp_ports"] = availableTCPPorts
	}
	return resp, nil
}

// ---- 3. Deep Single-Service Fault, Port, Overlay, DNS, TLS & Log Diagnostics ----

func (e *Engine) toolDiagnoseService(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	serviceID := strings.TrimSpace(strArg(args, "service_id"))
	if serviceID == "" {
		return nil, errors.New("service_id is required")
	}
	sv, err := e.store.GetServiceByID(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}

	includeLogs := boolArg(args, "include_logs", true)
	checkPorts := boolArg(args, "check_ports", true)
	checkDNS := boolArg(args, "check_dns", true)

	var findings []diagnosticFinding
	addFinding := func(sev, cat, msg, sugg string) {
		findings = append(findings, diagnosticFinding{
			Severity:     sev,
			Category:     cat,
			ResourceType: "service",
			ResourceID:   sv.ID,
			ResourceName: sv.Name,
			Message:      msg,
			Suggestion:   sugg,
		})
	}

	// 1. Inspect owning cluster node.
	node, _ := e.store.GetNodeByID(ctx, sv.NodeID)
	nodeOnline := e.hub != nil && e.hub.IsNodeOnline(sv.NodeID)
	nodeSummary := map[string]any{
		"id":     sv.NodeID,
		"name":   sv.NodeName,
		"online": nodeOnline,
	}
	if node != nil {
		nodeSummary["name"] = node.Name
		nodeSummary["mode"] = node.Mode
		nodeSummary["docker_available"] = node.DockerAvailable
		nodeSummary["agent_version"] = node.AgentVersion
		nodeSummary["public_ip"] = node.PublicIP()
		nodeSummary["private_ip"] = node.SystemInfo.PrivateIP
		if !nodeOnline {
			addFinding("critical", "node",
				fmt.Sprintf("服务所属集群节点 %s 当前离线", node.Name),
				"请先检查节点网络与 Agent 状态，可调用 ping_node 或在「服务器集群」页查看节点连接。")
		} else if !node.DockerAvailable {
			addFinding("critical", "node",
				fmt.Sprintf("服务所属节点 %s 的 Docker Engine 不可用", node.Name),
				"检查目标主机 dockerd 服务和 /var/run/docker.sock 挂载。")
		}
	}

	// 2. Recent deployments.
	deps, _ := e.store.ListDeployments(ctx, sv.ID, 5)
	var latestDepErrorLog string
	if len(deps) > 0 && deps[0].Status == "failed" {
		addFinding("critical", "deployment",
			fmt.Sprintf("最近一次部署 (%s) 失败: %s", deps[0].ID, deps[0].ErrorMsg),
			"查看下方 latest_failed_deployment_log 或调用 get_deployment_logs，修复后重新部署或使用 rollback_service 回滚。")
		if includeLogs && deps[0].LogPath != "" {
			if raw, rerr := os.ReadFile(deps[0].LogPath); rerr == nil {
				s := string(raw)
				if len(s) > 2500 {
					s = "...(truncated)...\n" + s[len(s)-2500:]
				}
				latestDepErrorLog = s
			}
		}
	}

	// 3. Live Swarm tasks & container telemetry.
	var (
		tasks    []docker.SwarmTask
		tasksErr string
	)
	if nodeOnline && e.hub != nil {
		tCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		tList, terr := e.hub.ListServiceTasks(tCtx, sv)
		cancel()
		if terr != nil {
			tasksErr = terr.Error()
			addFinding("warning", "replica",
				fmt.Sprintf("获取服务运行任务失败: %s", terr.Error()),
				"确认服务已部署且目标节点 Docker 正常响应。")
		} else {
			e.populateTaskDetails(ctx, sv, tList)
			tasks = tList
		}
	}

	var liveContainers []map[string]any
	unhealthyByContainer := map[string]bool{}
	totalRestarts := 0
	if e.monitor != nil {
		for _, c := range e.monitor.Snapshot().Containers {
			if c.ServiceID != sv.ID {
				continue
			}
			totalRestarts += c.RestartCount
			if c.Health == "unhealthy" {
				unhealthyByContainer[c.ContainerID] = true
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
			if c.Health == "unhealthy" {
				addFinding("critical", "container",
					fmt.Sprintf("容器 %s 健康检查失败 (restarts=%d)", strings.TrimPrefix(c.ContainerName, "/"), c.RestartCount),
					"检查应用健康检查接口路径/端口配置及容器日志。")
			} else if c.RestartCount >= 3 {
				addFinding("warning", "container",
					fmt.Sprintf("容器 %s 重启次数较多 (%d 次)", strings.TrimPrefix(c.ContainerName, "/"), c.RestartCount),
					"检查容器日志排查崩溃或 OOM 原因。")
			}
			if c.MemPct >= 90 {
				addFinding("warning", "resource",
					fmt.Sprintf("容器 %s 内存接近配额上限 (%.1f%%)", strings.TrimPrefix(c.ContainerName, "/"), c.MemPct),
					"考虑调高 mem_limit_mb 配额，避免触发 OOMKilled。")
			}
		}
	}

	runningTasks := 0
	failedTasks := 0
	var primaryRunningTask *docker.SwarmTask
	for i := range tasks {
		t := &tasks[i]
		if t.State == "running" && t.DesiredState == "running" {
			runningTasks++
			if primaryRunningTask == nil {
				primaryRunningTask = t
			}
		} else if t.Err != "" || t.State == "failed" || t.State == "rejected" {
			failedTasks++
		}
	}
	if sv.Status == "stopped" {
		addFinding("info", "replica", "服务当前处于已停止状态 (status=stopped)", "如需恢复运行，可调用 service_action(action='start')。")
	} else if nodeOnline && tasksErr == "" {
		if runningTasks == 0 {
			msg := fmt.Sprintf("服务当前没有运行中的副本 (期望 %d 个)", sv.Replicas)
			for _, t := range tasks {
				if t.Err != "" {
					msg += "；最近任务报错: " + t.Err
					break
				}
			}
			addFinding("critical", "replica", msg, "排查最近任务错误信息、镜像拉取权限、端口冲突或容器启动日志。")
		} else if sv.Type != "compose" && runningTasks < sv.Replicas {
			addFinding("warning", "replica",
				fmt.Sprintf("运行副本数低于期望值 (%d/%d)", runningTasks, sv.Replicas),
				"检查集群节点可用资源、节点 availability 状态或最近失败任务报错。")
		}
	}

	// 4. Port inspection & active TCP probes (published TCP ports + container overlay target ports).
	portDiag := map[string]any{
		"saved_ports": sv.Ports,
	}
	if checkPorts && sv.Type != "compose" && nodeOnline && e.hub != nil {
		swarmName := docker.ContainerNameForService(sv)
		netName := "tinypass-net"
		if e.cfg != nil && strings.TrimSpace(e.cfg.NetworkName) != "" {
			netName = strings.TrimSpace(e.cfg.NetworkName)
		}

		pCtx, pCancel := context.WithTimeout(ctx, 10*time.Second)
		res, perr := e.hub.NetworkDiagnostics(pCtx, sv.NodeID, docker.DiagnosticRequest{ServiceName: swarmName})
		pCancel()

		var actualPorts []docker.SwarmPortConfig
		livePortsKnown := false
		if perr != nil {
			var unsupported *hub.AgentUnsupportedCommandError
			if errors.As(perr, &unsupported) {
				portDiag["live_ports_status"] = "agent_upgrade_required"
				addFinding("warning", "agent",
					"所属节点 Agent 版本过旧，无法读取实时发布端口并执行 TCP 探测。",
					"请在「服务器集群」页升级该节点 Agent。")
			} else {
				portDiag["live_ports_status"] = "unavailable"
				portDiag["live_ports_error"] = perr.Error()
			}
		} else {
			livePortsKnown = true
			actualPorts = res.Ports
			portDiag["live_ports_status"] = "ok"
			portDiag["actual_docker_ports"] = actualPorts
		}

		// Compare saved ports vs live Docker Endpoint.Ports.
		type portComparison struct {
			Saved  store.PortMapping  `json:"saved"`
			Actual *store.PortMapping `json:"actual,omitempty"`
			Status string             `json:"status"` // matched | changed | missing | unknown
		}
		var comparisons []portComparison
		for _, sp := range sv.Ports {
			proto := strings.ToLower(sp.Protocol)
			if proto == "" {
				proto = "tcp"
			}
			mode := sp.PublishMode
			if mode != "host" {
				mode = "ingress"
			}
			spNorm := store.PortMapping{HostPort: sp.HostPort, ContainerPort: sp.ContainerPort, Protocol: proto, PublishMode: mode}
			cmp := portComparison{Saved: spNorm, Status: "unknown"}
			if livePortsKnown {
				cmp.Status = "missing"
				for _, ap := range actualPorts {
					apProto := strings.ToLower(ap.Protocol)
					if apProto == "" {
						apProto = "tcp"
					}
					if ap.PublishedPort == sp.HostPort && apProto == proto {
						apMode := ap.PublishMode
						if apMode == "" {
							apMode = "ingress"
						}
						cmp.Actual = &store.PortMapping{
							HostPort:      ap.PublishedPort,
							ContainerPort: ap.TargetPort,
							Protocol:      apProto,
							PublishMode:   apMode,
						}
						if ap.TargetPort == sp.ContainerPort && apMode == mode {
							cmp.Status = "matched"
						} else {
							cmp.Status = "changed"
						}
						break
					}
				}
				switch cmp.Status {
				case "missing":
					addFinding("critical", "port",
						fmt.Sprintf("已保存的端口映射 %d->%d/%s 当前未在 Docker Swarm 中生效", sp.HostPort, sp.ContainerPort, proto),
						"请检查是否修改配置后未重新部署，或该端口已被宿主机其他进程占用。")
				case "changed":
					addFinding("warning", "port",
						fmt.Sprintf("端口 %d/%s 的 Docker 实际映射 (%d, %s) 与保存配置 (%d, %s) 不一致", sp.HostPort, proto, cmp.Actual.ContainerPort, cmp.Actual.PublishMode, sp.ContainerPort, mode),
						"如需应用最新保存的端口映射，请重新部署该服务。")
				}
			}
			comparisons = append(comparisons, cmp)
		}
		if len(comparisons) > 0 {
			portDiag["comparisons"] = comparisons
		}

		// Plan bounded active TCP probes (public + node-local published + container overlay target ports).
		type probeSpec struct {
			Purpose string
			Target  docker.DiagnosticTarget
			From    string // panel | node
		}
		var publicProbes []probeSpec
		var nodeProbes []probeSpec

		pubIP := ""
		if node != nil {
			pubIP = node.PublicIP()
		}
		nodeIP := nodeReachableIP(node)

		// Published TCP ports to test: prefer actual live ports when known, else saved TCP ports if running.
		seenPublished := map[int]bool{}
		var publishedTCPs []store.PortMapping
		if livePortsKnown {
			for _, ap := range actualPorts {
				if ap.PublishedPort > 0 && (ap.Protocol == "" || strings.EqualFold(ap.Protocol, "tcp")) && !seenPublished[ap.PublishedPort] {
					seenPublished[ap.PublishedPort] = true
					publishedTCPs = append(publishedTCPs, store.PortMapping{
						HostPort:      ap.PublishedPort,
						ContainerPort: ap.TargetPort,
						Protocol:      "tcp",
						PublishMode:   ap.PublishMode,
					})
				}
			}
		} else if runningTasks > 0 {
			for _, sp := range sv.Ports {
				if sp.HostPort > 0 && (sp.Protocol == "" || strings.EqualFold(sp.Protocol, "tcp")) && !seenPublished[sp.HostPort] {
					seenPublished[sp.HostPort] = true
					publishedTCPs = append(publishedTCPs, sp)
				}
			}
		}

		for _, pm := range publishedTCPs {
			if len(publicProbes)+len(nodeProbes) >= 12 {
				break
			}
			if pubIP != "" {
				publicProbes = append(publicProbes, probeSpec{
					Purpose: fmt.Sprintf("public_port(%d)", pm.HostPort),
					From:    "panel",
					Target:  docker.DiagnosticTarget{Kind: "public", IP: pubIP, Port: pm.HostPort},
				})
			}
			if nodeIP != "" {
				nodeProbes = append(nodeProbes, probeSpec{
					Purpose: fmt.Sprintf("node_published_port(%d)", pm.HostPort),
					From:    "node",
					Target:  docker.DiagnosticTarget{Kind: "published", IP: nodeIP, Port: pm.HostPort},
				})
			}
		}

		// Container overlay target ports (published container ports + bound domain target_ports + healthcheck port).
		if primaryRunningTask != nil {
			var overlayNet, overlayIP string
			for _, cand := range []string{netName + "-overlay", netName} {
				if ip := netutil.ReachableIP(primaryRunningTask.NetworkIPs[cand]); ip != "" {
					overlayNet = cand
					overlayIP = ip
					break
				}
			}
			if overlayIP != "" {
				portPurpose := map[int][]string{}
				addTargetPort := func(port int, label string) {
					if port <= 0 || port > 65535 {
						return
					}
					if !slices.Contains(portPurpose[port], label) {
						portPurpose[port] = append(portPurpose[port], label)
					}
				}
				for _, pm := range publishedTCPs {
					addTargetPort(pm.ContainerPort, fmt.Sprintf("published:%d", pm.HostPort))
				}
				for _, d := range sv.Domains {
					addTargetPort(d.TargetPort, "domain:"+d.Host)
				}
				if sv.HealthcheckPort > 0 {
					addTargetPort(sv.HealthcheckPort, "healthcheck")
				}
				var targetPorts []int
				for p := range portPurpose {
					targetPorts = append(targetPorts, p)
				}
				sort.Ints(targetPorts)
				for _, tp := range targetPorts {
					if len(nodeProbes) >= 12 {
						break
					}
					nodeProbes = append(nodeProbes, probeSpec{
						Purpose: "container_overlay(" + strings.Join(portPurpose[tp], ",") + ")",
						From:    "node",
						Target:  docker.DiagnosticTarget{Kind: "task", IP: overlayIP, Port: tp, Network: overlayNet},
					})
				}
			}
		}

		// Execute public and owning-node probes in parallel.
		probeCtx, probeCancel := context.WithTimeout(ctx, 10*time.Second)
		publicRes := make([]docker.TCPResult, len(publicProbes))
		nodeRes := make([]docker.TCPResult, len(nodeProbes))
		var nodeProbeErr error
		var pwg sync.WaitGroup
		for i, ps := range publicProbes {
			pwg.Add(1)
			go func(idx int, tgt docker.DiagnosticTarget) {
				defer pwg.Done()
				publicRes[idx] = docker.CheckTCP(probeCtx, tgt)
			}(i, ps.Target)
		}
		if len(nodeProbes) > 0 {
			pwg.Add(1)
			go func() {
				defer pwg.Done()
				req := docker.DiagnosticRequest{Targets: make([]docker.DiagnosticTarget, len(nodeProbes))}
				for i, ps := range nodeProbes {
					req.Targets[i] = ps.Target
				}
				r, err := e.hub.NetworkDiagnostics(probeCtx, sv.NodeID, req)
				if err != nil {
					nodeProbeErr = err
					return
				}
				for i := range nodeProbes {
					if i < len(r.Results) {
						nodeRes[i] = r.Results[i]
					}
				}
			}()
		}
		pwg.Wait()
		probeCancel()

		var probesOut []map[string]any
		localOKByPort := map[int]bool{}
		for i, ps := range nodeProbes {
			st := nodeRes[i].Status
			if nodeProbeErr != nil {
				st = "unavailable"
			}
			if ps.Target.Kind == "published" && st == "ok" {
				localOKByPort[ps.Target.Port] = true
			}
			probesOut = append(probesOut, map[string]any{
				"from":       sv.NodeName,
				"kind":       ps.Target.Kind,
				"purpose":    ps.Purpose,
				"ip":         ps.Target.IP,
				"port":       ps.Target.Port,
				"network":    ps.Target.Network,
				"status":     st,
				"latency_ms": round2(nodeRes[i].LatencyMS),
			})
			if st != "ok" && !isDiagCheckSkipped(st) {
				if ps.Target.Kind == "task" {
					addFinding("critical", "port",
						fmt.Sprintf("容器 Overlay 直连 %s:%d (%s) 失败: %s", ps.Target.IP, ps.Target.Port, ps.Purpose, st),
						"检查容器内服务是否真正监听该端口且绑定 0.0.0.0（而非 127.0.0.1）；若副本在跨节点运行，需检查节点间 UDP 4789 (VXLAN) 与 TCP/UDP 7946 安全组。")
				} else if ps.Target.Kind == "published" {
					addFinding("critical", "port",
						fmt.Sprintf("节点本地访问发布端口 %s:%d 失败: %s", ps.Target.IP, ps.Target.Port, st),
						"检查容器监听地址、目标端口映射以及宿主机防火墙/Docker 转发规则；多节点集群建议运行 diagnose_cluster_network 做双向全节点排查。")
				}
			}
		}
		for i, ps := range publicProbes {
			st := publicRes[i].Status
			probesOut = append(probesOut, map[string]any{
				"from":       "panel",
				"kind":       ps.Target.Kind,
				"purpose":    ps.Purpose,
				"ip":         ps.Target.IP,
				"port":       ps.Target.Port,
				"status":     st,
				"latency_ms": round2(publicRes[i].LatencyMS),
			})
			if st != "ok" && !isDiagCheckSkipped(st) {
				if localOKByPort[ps.Target.Port] {
					addFinding("critical", "network",
						fmt.Sprintf("发布端口 %d 节点本地可达，但控制面公网探测 %s:%d 失败 (%s)", ps.Target.Port, ps.Target.IP, ps.Target.Port, st),
						"优先检查云安全组入站放行、宿主机防火墙(ufw/firewalld/iptables)以及公网 IP/NAT 规则。")
				} else {
					addFinding("warning", "network",
						fmt.Sprintf("控制面公网探测 %s:%d 失败 (%s)", ps.Target.IP, ps.Target.Port, st),
						"结合容器直连与节点本地测试结果排查应用监听端口与云安全组。")
				}
			}
		}
		portDiag["tcp_probes"] = probesOut
	}

	// 5. Domain DNS, TLS & L7 traffic checks.
	domainDiags := make([]map[string]any, 0, len(sv.Domains))
	for i, d := range sv.Domains {
		item := map[string]any{
			"domain_id":      d.ID,
			"host":           d.Host,
			"path_prefix":    d.PathPrefix,
			"target_port":    d.TargetPort,
			"target_service": d.TargetService,
			"https_enabled":  d.HTTPSEnabled,
			"force_https":    d.ForceHTTPS,
			"tls_status":     d.TLSStatus,
			"tls_error":      d.TLSLastError,
			"tls_expires_at": d.TLSExpiresAt,
		}
		if checkDNS && i < 10 {
			if dnsRes, derr := e.checkDomainDNSData(ctx, sv.NodeID, d.Host); derr == nil {
				item["dns"] = dnsRes
				switch dnsRes.Status {
				case "unresolved":
					addFinding("critical", "dns",
						fmt.Sprintf("域名 %s 尚未解析到任何 IP (unresolved)", d.Host),
						fmt.Sprintf("请添加 A/AAAA 记录指向集群公网 IP (%s)。", strings.Join(dnsRes.ExpectedIPs, ", ")))
				case "mismatch":
					addFinding("warning", "dns",
						fmt.Sprintf("域名 %s 当前解析为 %s，与集群公网 IP (%s) 不一致", d.Host, strings.Join(dnsRes.Addresses, ", "), strings.Join(dnsRes.ExpectedIPs, ", ")),
						"如未经过 CDN/代理，请将 DNS 解析修改为集群节点公网 IP。")
				case "lookup_failed":
					addFinding("warning", "dns",
						fmt.Sprintf("域名 %s DNS 查询超时或失败", d.Host),
						"检查域名权威 DNS 配置及控制面出站 DNS 连通性。")
				}
			}
		}
		if d.HTTPSEnabled {
			if d.TLSStatus == "error" {
				addFinding("critical", "tls",
					fmt.Sprintf("域名 %s HTTPS 证书异常: %s", d.Host, d.TLSLastError),
					"确认 80/443 端口未被占用且公网放行（通配符需配 Cloudflare DNS-01），随后调用 retry_domain_tls 重试。")
			} else if d.TLSStatus == "pending" && d.TLSLastError != "" {
				addFinding("warning", "tls",
					fmt.Sprintf("域名 %s HTTPS 证书签发中存在告警: %s", d.Host, d.TLSLastError),
					"可调用 retry_domain_tls 检查代理端口监听状态并触发重试。")
			}
		}
		domainDiags = append(domainDiags, item)
	}

	var recentUptime []store.UptimeCheck
	var recentSamples []store.RequestSample
	if up, uerr := e.store.QueryUptimeChecks(ctx, sv.ID, 10); uerr == nil {
		recentUptime = up
		if len(up) > 0 && !up[0].OK {
			addFinding("warning", "network",
				fmt.Sprintf("最近一次域名健康探测失败 (host=%s, status=%d): %s", up[0].Host, up[0].StatusCode, up[0].ErrorMsg),
				"检查反代路由同步 (sync_node_routes)、容器端口监听与证书状态。")
		}
	}
	if e.monitor != nil {
		recentSamples = e.monitor.RecentSamples(sv.ID, 10)
		err5xx := 0
		for _, smp := range recentSamples {
			if smp.Status >= 500 {
				err5xx++
			}
		}
		if err5xx > 0 {
			addFinding("warning", "network",
				fmt.Sprintf("近期 HTTP 代理采样中捕获到 %d 次 5xx 错误", err5xx),
				"检查服务容器是否正常响应上游请求，查看 recent_logs 与 recent_anomalies。")
		}
	}

	// 6. Recent runtime logs snippet.
	var recentLogs string
	if includeLogs && nodeOnline && e.hub != nil {
		logCtx, lCancel := context.WithTimeout(ctx, 6*time.Second)
		var lines []string
		_ = e.hub.StreamServiceLogs(logCtx, sv, 40, false, func(line string) {
			lines = append(lines, line)
		})
		lCancel()
		recentLogs = strings.Join(lines, "\n")
		if len(recentLogs) > 6000 {
			recentLogs = "...(truncated)...\n" + recentLogs[len(recentLogs)-6000:]
		}
	}

	sort.SliceStable(findings, func(i, j int) bool {
		return severityRank(findings[i].Severity) < severityRank(findings[j].Severity)
	})
	if findings == nil {
		findings = []diagnosticFinding{}
	}

	resp := map[string]any{
		"overall_status": overallFromFindings(findings),
		"service": map[string]any{
			"id":                   sv.ID,
			"name":                 sv.Name,
			"project_id":           sv.ProjectID,
			"type":                 sv.Type,
			"db_engine":            sv.DBEngine,
			"image":                sv.Image,
			"status":               sv.Status,
			"desired_replicas":     sv.Replicas,
			"running_tasks":        runningTasks,
			"failed_tasks":         failedTasks,
			"total_restarts":       totalRestarts,
			"swarm_service_name":   docker.ContainerNameForService(sv),
			"internal_dns_aliases": docker.InternalDNSAliasesForService(sv),
			"healthcheck_path":     sv.HealthcheckPath,
			"healthcheck_port":     sv.HealthcheckPort,
		},
		"node":               nodeSummary,
		"findings":           findings,
		"port_diagnostics":   portDiag,
		"domain_diagnostics": domainDiags,
		"tasks":              tasks,
		"live_containers":    liveContainers,
		"recent_deployments": deps,
		"uptime_checks":      recentUptime,
		"recent_anomalies":   recentSamples,
	}
	if recentLogs != "" {
		resp["recent_logs"] = recentLogs
	}
	if latestDepErrorLog != "" {
		resp["latest_failed_deployment_log"] = latestDepErrorLog
	}
	return resp, nil
}

// ---- 4. Domain DNS Verification & Synchronous TLS Retry ----

func (e *Engine) checkDomainDNSData(ctx context.Context, nodeID, rawHost string) (DomainDNSResult, error) {
	if e.bridge != nil {
		return e.bridge.CheckDomainDNS(ctx, nodeID, rawHost)
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rawHost), "."))
	if host == "" {
		return DomainDNSResult{}, errors.New("host is required")
	}
	var expectedIPs []string
	seen := map[string]bool{}
	addIP := func(raw string) {
		if pub := netutil.PublicIP(raw); pub != "" && !seen[pub] {
			seen[pub] = true
			expectedIPs = append(expectedIPs, pub)
		}
	}
	if nodeID != "" {
		if n, err := e.store.GetNodeByID(ctx, nodeID); err == nil && n != nil {
			addIP(n.PublicIP())
			addIP(n.HostIP)
		}
	}
	if nodes, err := e.store.ListNodes(ctx); err == nil {
		for _, n := range store.FilterVisibleNodes(nodes) {
			addIP(n.PublicIP())
		}
	}

	dCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	query := strings.TrimPrefix(host, "*.")
	addrs, err := net.DefaultResolver.LookupNetIP(dCtx, "ip", query+".")
	resolved := make([]string, 0, len(addrs))
	for _, ip := range addrs {
		if ip.IsValid() {
			resolved = append(resolved, ip.Unmap().String())
		}
	}
	slices.Sort(resolved)
	resolved = slices.Compact(resolved)

	matched := ""
	for _, exp := range expectedIPs {
		if slices.Contains(resolved, exp) {
			matched = exp
			break
		}
	}
	primary := ""
	if len(expectedIPs) > 0 {
		primary = expectedIPs[0]
	}
	res := DomainDNSResult{
		Host:        host,
		ExpectedIP:  primary,
		ExpectedIPs: expectedIPs,
		MatchedIP:   matched,
		Addresses:   resolved,
	}
	var dnsErr *net.DNSError
	switch {
	case err != nil && !(errors.As(err, &dnsErr) && dnsErr.IsNotFound):
		res.Status = "lookup_failed"
	case len(resolved) == 0:
		res.Status = "unresolved"
	case len(expectedIPs) == 0:
		res.Status = "no_public_ip"
	case matched != "":
		res.Status = "matched"
	default:
		res.Status = "mismatch"
	}
	return res, nil
}

func (e *Engine) toolCheckDomainDNS(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	domainID := strings.TrimSpace(strArg(args, "domain_id"))
	host := strings.TrimSpace(strArg(args, "host"))
	serviceID := strings.TrimSpace(strArg(args, "service_id"))
	nodeID := strings.TrimSpace(strArg(args, "node_id"))

	var dom *store.Domain
	if domainID != "" {
		d, err := e.store.GetDomainByID(ctx, domainID)
		if err != nil {
			return nil, err
		}
		sv, err := e.store.GetServiceByID(ctx, d.ServiceID)
		if err != nil {
			return nil, err
		}
		if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
			return nil, err
		}
		dom = d
		host = d.Host
		nodeID = sv.NodeID
	} else if serviceID != "" {
		sv, err := e.store.GetServiceByID(ctx, serviceID)
		if err != nil {
			return nil, err
		}
		if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
			return nil, err
		}
		nodeID = sv.NodeID
		if host == "" && len(sv.Domains) > 0 {
			dom = &sv.Domains[0]
			host = dom.Host
		}
	}
	if host == "" {
		return nil, errors.New("provide domain_id or host")
	}

	dnsRes, err := e.checkDomainDNSData(ctx, nodeID, host)
	if err != nil {
		return nil, err
	}
	resp := map[string]any{
		"host":         dnsRes.Host,
		"status":       dnsRes.Status,
		"addresses":    dnsRes.Addresses,
		"expected_ip":  dnsRes.ExpectedIP,
		"expected_ips": dnsRes.ExpectedIPs,
		"matched_ip":   dnsRes.MatchedIP,
	}
	if dom != nil {
		resp["domain_id"] = dom.ID
		resp["service_id"] = dom.ServiceID
		resp["https_enabled"] = dom.HTTPSEnabled
		resp["tls_status"] = dom.TLSStatus
		resp["tls_error"] = dom.TLSLastError
		resp["tls_expires_at"] = dom.TLSExpiresAt
	}
	return resp, nil
}

func (e *Engine) toolRetryDomainTLS(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	domainID := strings.TrimSpace(strArg(args, "domain_id"))
	if domainID == "" {
		return nil, errors.New("domain_id is required")
	}
	dom, err := e.store.GetDomainByID(ctx, domainID)
	if err != nil {
		return nil, err
	}
	sv, err := e.store.GetServiceByID(ctx, dom.ServiceID)
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	if e.bridge != nil {
		res, rerr := e.bridge.RetryDomainTLS(ctx, domainID)
		if rerr != nil {
			if res != nil {
				return res, rerr
			}
			return nil, rerr
		}
		return res, nil
	}
	if !dom.HTTPSEnabled {
		return nil, errors.New("HTTPS is not enabled on this domain")
	}
	if e.hub == nil {
		return nil, errors.New("hub unavailable")
	}
	rCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, rerr := e.hub.RetryDomainTLS(rCtx, sv.NodeID, dom.Host)
	if rerr != nil {
		_ = e.store.UpdateDomainTLSWithError(ctx, dom.ID, "error", 0, rerr.Error())
		return nil, rerr
	}
	out := &DomainTLSRetryResult{Host: dom.Host, Status: "retrying"}
	if res != nil {
		out.HTTPListenError = res.HTTPListenError
		out.HTTPSListenError = res.HTTPSListenError
		out.LegacyAgent = res.LegacyAgent
		out.AgentVersion = res.AgentVersion
	}
	_ = e.store.UpdateDomainTLSWithError(ctx, dom.ID, "pending", 0, "")
	return out, nil
}
