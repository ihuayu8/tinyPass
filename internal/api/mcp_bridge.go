package api

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/tinypass/tinypass/internal/backup"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/mcp"
	"github.com/tinypass/tinypass/internal/netutil"
	"github.com/tinypass/tinypass/internal/store"
)

// ensureSwarmCachesWarmed populates missing Swarm topology cache entries for online Docker-enabled nodes
// with a bounded timeout so AI/MCP tools always observe Swarm cluster members immediately.
func (s *Server) ensureSwarmCachesWarmed(ctx context.Context, nodes []store.Node) {
	if s.hub == nil || s.topology == nil {
		return
	}
	var wg sync.WaitGroup
	for _, n := range nodes {
		if !n.DockerAvailable || !s.hub.IsNodeOnline(n.ID) {
			continue
		}
		if s.getCachedSwarmInfo(n.ID) != nil {
			continue
		}
		wg.Add(1)
		go func(node store.Node) {
			defer wg.Done()
			iCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			if info, err := s.hub.InspectNodeSwarm(iCtx, node.ID); err == nil && info != nil {
				enrichSwarmClusterInfo(info, &node)
				s.cacheSwarmClusterInfo(node.ID, info)
			}
		}(n)
	}
	wg.Wait()
}

func toMCPServerItem(ms ServerMonitorItem) mcp.ServerInventoryItem {
	return mcp.ServerInventoryItem{
		ID:                ms.ID,
		DisplayName:       ms.DisplayName,
		ClusterID:         ms.ClusterID,
		ClusterName:       ms.ClusterName,
		NodeName:          ms.NodeName,
		Mode:              ms.Mode,
		IsSwarmCluster:    ms.IsSwarmCluster,
		SwarmNodeID:       ms.SwarmNodeID,
		SwarmRole:         ms.SwarmRole,
		SwarmLeader:       ms.SwarmLeader,
		SwarmAvailability: ms.SwarmAvailability,
		SwarmState:        ms.SwarmState,
		Status:            ms.Status,
		AgentStatus:       ms.AgentStatus,
		AgentError:        ms.AgentError,
		AgentVersion:      ms.AgentVersion,
		NeedsUpdate:       ms.NeedsUpdate,
		HostIP:            ms.HostIP,
		PublicIP:          ms.PublicIP,
		PrivateIP:         ms.PrivateIP,
		SystemInfo:        ms.SystemInfo,
		DockerAvailable:   ms.DockerAvailable,
		LastSeenAt:        ms.LastSeenAt,
		LiveMetrics:       ms.LiveMetrics,
		ContainerCount:    ms.ContainerCount,
		RunningContainers: ms.RunningContainers,
	}
}

type apiMCPBridge struct {
	s *Server
}

func (b *apiMCPBridge) ListClusterNodes(ctx context.Context) ([]mcp.ClusterNodeSummary, error) {
	nodes, err := b.s.store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	nodes = store.FilterVisibleNodes(nodes)
	b.s.ensureSwarmCachesWarmed(ctx, nodes)

	snap := b.s.monitor.Snapshot()
	allServices, _ := b.s.store.ListAllServices(ctx, "")
	svcTotals := map[string]int{}
	svcRunning := map[string]int{}
	for _, sv := range allServices {
		svcTotals[sv.NodeID]++
		if sv.Status == "running" {
			svcRunning[sv.NodeID]++
		}
	}

	out := make([]mcp.ClusterNodeSummary, 0, len(nodes))
	for _, n := range nodes {
		status := n.Status
		if b.s.hub != nil {
			if b.s.hub.IsNodeOnline(n.ID) {
				status = "online"
			} else if n.Mode == "remote" {
				status = "offline"
			}
		}
		nCopy := n
		nCopy.Status = status
		hostIP := n.HostIP
		if configured := netutil.PublicIP(n.HostIP); configured != "" {
			hostIP = configured
		}
		agg := b.s.buildClusterAggregation(nCopy, nodes, snap)
		members := make([]mcp.ServerInventoryItem, 0, len(agg.MemberServers))
		for _, ms := range agg.MemberServers {
			members = append(members, toMCPServerItem(ms))
		}
		var livePtr *store.HostMetric
		if agg.Metrics != nil {
			cp := *agg.Metrics
			livePtr = &cp
		}
		out = append(out, mcp.ClusterNodeSummary{
			ID:                   n.ID,
			Name:                 n.Name,
			Mode:                 n.Mode,
			HostIP:               hostIP,
			PublicIP:             n.PublicIP(),
			PrivateIP:            n.SystemInfo.PrivateIP,
			Status:               status,
			DockerAvailable:      n.DockerAvailable,
			AgentVersion:         n.AgentVersion,
			TargetVersion:        b.s.version,
			NeedsUpdate:          n.Mode != "local" && isAgentVersionOutdated(n.AgentVersion, b.s.version),
			Labels:               n.Labels,
			SystemInfo:           n.SystemInfo,
			LastSeenAt:           n.LastSeenAt,
			SwarmActive:          agg.SwarmActive,
			SwarmRole:            agg.SwarmRole,
			SwarmClusterID:       agg.SwarmClusterID,
			ClusterNodeCount:     agg.ClusterNodeCount,
			ClusterOnlineNodes:   agg.ClusterOnlineNodes,
			ClusterSampledNodes:  agg.ClusterSampledNodes,
			ClusterCPUCores:      agg.ClusterCPUCores,
			ClusterMemTotalBytes: agg.ClusterMemTotal,
			ServiceCount:         svcTotals[n.ID],
			RunningServices:      svcRunning[n.ID],
			ContainerCount:       agg.ContainerCount,
			RunningContainers:    agg.RunningContainers,
			LiveMetrics:          livePtr,
			ClusterMembers:       members,
		})
	}
	return out, nil
}

func (b *apiMCPBridge) ListServerInventory(ctx context.Context) ([]mcp.ServerInventoryItem, error) {
	nodes, err := b.s.store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	nodes = store.FilterVisibleNodes(nodes)
	b.s.ensureSwarmCachesWarmed(ctx, nodes)

	snap := b.s.monitor.Snapshot()
	servers := b.s.buildServerInventory(ctx, snap)
	out := make([]mcp.ServerInventoryItem, 0, len(servers))
	for _, sv := range servers {
		out = append(out, toMCPServerItem(sv))
	}
	return out, nil
}

func (b *apiMCPBridge) InspectSwarmCluster(ctx context.Context, nodeID string, refresh bool) (*docker.SwarmClusterInfo, string, error) {
	node, err := b.s.store.GetNodeByID(ctx, nodeID)
	if err != nil {
		return nil, "", err
	}
	if !refresh {
		if cached := b.s.getCachedSwarmInfo(nodeID); cached != nil {
			cp := *cached
			if cached.SwarmNodes != nil {
				cp.SwarmNodes = append([]docker.SwarmNodeInfo(nil), cached.SwarmNodes...)
			}
			return &cp, b.s.getSwarmAgentError(nodeID), nil
		}
	}
	iCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	info, err := b.s.hub.InspectNodeSwarm(iCtx, nodeID)
	if err != nil {
		// Fall back to cached topology if manager temporarily unreachable.
		if cached := b.s.getCachedSwarmInfo(nodeID); cached != nil {
			cp := *cached
			if cached.SwarmNodes != nil {
				cp.SwarmNodes = append([]docker.SwarmNodeInfo(nil), cached.SwarmNodes...)
			}
			return &cp, b.s.getSwarmAgentError(nodeID), nil
		}
		return nil, b.s.getSwarmAgentError(nodeID), err
	}
	enrichSwarmClusterInfo(info, node)
	b.s.cacheSwarmClusterInfo(nodeID, info)
	return info, b.s.getSwarmAgentError(nodeID), nil
}

func (b *apiMCPBridge) SyncSwarmAgents(ctx context.Context, nodeID string, force bool) (*docker.SwarmClusterInfo, error) {
	node, err := b.s.store.GetNodeByID(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	sCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	info, err := b.s.hub.InspectNodeSwarm(sCtx, nodeID)
	if err != nil {
		return nil, err
	}
	enrichSwarmClusterInfo(info, node)
	b.s.cacheSwarmClusterInfo(nodeID, info)
	if _, rerr := b.s.reconcileSwarmMemberAgentsForNodeOpts(sCtx, nodeID, info, force); rerr != nil {
		return info, rerr
	}
	return info, nil
}

func (b *apiMCPBridge) RunNetworkDiagnostics(ctx context.Context, input mcp.NetworkDiagnosticsInput) (*mcp.NetworkDiagnosticReport, error) {
	dCtx, cancel := context.WithTimeout(ctx, 27*time.Second)
	defer cancel()
	report, _, derr := b.s.runClusterNetworkDiagnostics(dCtx, input.NodeID, diagnosticOptions{
		Members:       input.Members,
		ServiceID:     input.ServiceID,
		PublishedPort: input.PublishedPort,
	}, true)
	if derr != nil {
		return nil, derr
	}
	out := &mcp.NetworkDiagnosticReport{
		CheckedAt: report.CheckedAt,
		Cached:    report.Cached,
		Nodes:     make([]mcp.NetworkDiagnosticNode, 0, len(report.Nodes)),
		Checks:    make([]mcp.NetworkDiagnosticCheck, 0, len(report.Checks)),
	}
	for _, n := range report.Nodes {
		out.Nodes = append(out.Nodes, mcp.NetworkDiagnosticNode{
			ID:        n.ID,
			Name:      n.Name,
			Role:      n.Role,
			State:     n.State,
			IP:        n.IP,
			PublicIP:  n.PublicIP,
			Agent:     n.Agent,
			Running:   n.Running,
			Unhealthy: n.Unhealthy,
		})
	}
	if report.Service != nil {
		svcCopy := &mcp.NetworkDiagnosticService{
			Name:    report.Service.Name,
			Mapping: report.Service.Mapping,
			Status:  report.Service.Status,
			Running: report.Service.Running,
		}
		if report.Service.Actual != nil {
			act := *report.Service.Actual
			svcCopy.Actual = &act
		}
		out.Service = svcCopy
	}
	for _, c := range report.Checks {
		out.Checks = append(out.Checks, mcp.NetworkDiagnosticCheck{
			Source:    c.Source,
			Target:    c.Target,
			Kind:      c.Kind,
			IP:        c.IP,
			Port:      c.Port,
			Network:   c.Network,
			Status:    c.Status,
			LatencyMS: c.LatencyMS,
		})
	}
	return out, nil
}

func (b *apiMCPBridge) CheckDomainDNS(ctx context.Context, nodeID, rawHost string) (mcp.DomainDNSResult, error) {
	host := normalizeDomainHost(rawHost)
	if host == "" {
		return mcp.DomainDNSResult{}, errors.New("invalid domain hostname (omit scheme, port, and path)")
	}
	var node *store.Node
	if strings.TrimSpace(nodeID) != "" {
		n, err := b.s.store.GetNodeByID(ctx, nodeID)
		if err != nil {
			return mcp.DomainDNSResult{}, err
		}
		node = n
	}
	expectedIPs := b.s.resolveClusterPublicIPs(ctx, node)
	chk := b.s.checkDomainDNSAgainstIPs(ctx, host, expectedIPs)
	return mcp.DomainDNSResult{
		Host:        chk.Host,
		ExpectedIP:  chk.ExpectedIP,
		ExpectedIPs: chk.ExpectedIPs,
		MatchedIP:   chk.MatchedIP,
		Addresses:   chk.Addresses,
		Status:      chk.Status,
	}, nil
}

func (b *apiMCPBridge) RetryDomainTLS(ctx context.Context, domainID string) (*mcp.DomainTLSRetryResult, error) {
	domain, err := b.s.store.GetDomainByID(ctx, domainID)
	if err != nil {
		return nil, err
	}
	svc, _ := b.s.store.GetServiceByID(ctx, domain.ServiceID)
	res, _, rerr := b.s.executeDomainTLSRetry(ctx, domain, svc)
	if rerr != nil {
		if res != nil {
			return &mcp.DomainTLSRetryResult{
				Host:             res.Host,
				Status:           "error",
				Warning:          res.Warning,
				HTTPListenError:  res.HTTPListenError,
				HTTPSListenError: res.HTTPSListenError,
				LegacyAgent:      res.LegacyAgent,
				AgentVersion:     res.AgentVersion,
			}, rerr
		}
		return nil, rerr
	}
	return &mcp.DomainTLSRetryResult{
		Host:             res.Host,
		Status:           res.Status,
		Warning:          res.Warning,
		HTTPListenError:  res.HTTPListenError,
		HTTPSListenError: res.HTTPSListenError,
		LegacyAgent:      res.LegacyAgent,
		AgentVersion:     res.AgentVersion,
	}, nil
}

func (b *apiMCPBridge) ClusterHostSeries(ctx context.Context, nodeID, rangeStr string) ([]store.HostMetric, error) {
	durSec, gran, preferLive := parseRangeQuery(rangeStr)
	now := time.Now().Unix()
	node, err := b.s.store.GetNodeByID(ctx, nodeID)
	if err != nil || node == nil {
		return b.s.querySingleHostSeries(ctx, nodeID, durSec, gran, preferLive, now), nil
	}
	allNodes, _ := b.s.store.ListNodes(ctx)
	allNodes = store.FilterVisibleNodes(allNodes)
	b.s.ensureSwarmCachesWarmed(ctx, allNodes)
	agg := b.s.buildClusterAggregation(*node, allNodes, b.s.monitor.Snapshot())
	if len(agg.TelemetryIDs) <= 1 {
		return b.s.querySingleHostSeries(ctx, nodeID, durSec, gran, preferLive, now), nil
	}
	weights := make(map[string]float64, len(agg.MemberServers))
	for _, ms := range agg.MemberServers {
		w := float64(ms.SystemInfo.CPUCores)
		if w <= 0 {
			w = 1
		}
		weights[ms.ID] = w
	}
	seriesMap := make(map[string][]store.HostMetric, len(agg.TelemetryIDs))
	for _, tid := range agg.TelemetryIDs {
		pts := b.s.querySingleHostSeries(ctx, tid, durSec, gran, preferLive, now)
		if len(pts) > 0 {
			seriesMap[tid] = pts
		}
	}
	bucketSec := int64(5)
	if !preferLive {
		switch gran {
		case "5m":
			bucketSec = 300
		case "1h":
			bucketSec = 3600
		default:
			bucketSec = 60
		}
	}
	return aggregateClusterHostSeries(nodeID, seriesMap, weights, bucketSec), nil
}

func (b *apiMCPBridge) PopulateServiceTaskDetails(ctx context.Context, svc *store.Service, tasks []docker.SwarmTask) {
	if svc == nil || len(tasks) == 0 {
		return
	}
	if b.s.getCachedSwarmInfo(svc.NodeID) == nil {
		if node, err := b.s.store.GetNodeByID(ctx, svc.NodeID); err == nil && node != nil {
			b.s.ensureSwarmCachesWarmed(ctx, []store.Node{*node})
		}
	}
	b.s.populateTaskDetails(svc, tasks)
}

func (b *apiMCPBridge) CheckStatefulNodeImpact(ctx context.Context, managerNodeID, swarmNodeID string) ([]string, error) {
	return b.s.statefulNodeImpact(ctx, managerNodeID, swarmNodeID)
}

func (b *apiMCPBridge) NormalizeDomainHost(raw string) string {
	return normalizeDomainHost(raw)
}

func (b *apiMCPBridge) CreateProjectEnvironment(ctx context.Context, u *store.User, projectID string, req mcp.CreateEnvironmentInput) (map[string]any, error) {
	_, payload, err := b.s.createProjectEnvironment(ctx, u, projectID, createEnvironmentParams{
		Name:                req.Name,
		SharedEnv:           req.SharedEnv,
		CloneFromEnvID:      req.CloneFromEnvID,
		CloneServices:       req.CloneServices,
		ConfirmHostBinds:    req.ConfirmHostBinds,
		ConfirmSharedConfig: req.ConfirmSharedConfig,
	})
	if err != nil {
		return nil, err
	}
	// Redact literal shared_env values from the returned environment object so secrets are never leaked to LLMs.
	if env, ok := payload["environment"].(*store.Environment); ok && env != nil {
		cp := *env
		cp.SharedEnv = ""
		payload["environment"] = &cp
	}
	return payload, nil
}

func (b *apiMCPBridge) NextCronRunUnix(expr string) (int64, error) {
	next, err := NextCronRun(expr, time.Now())
	if err != nil {
		return 0, err
	}
	return next.Unix(), nil
}

func (b *apiMCPBridge) TriggerCronJobNow(ctx context.Context, job *store.CronJob) (*store.CronRun, error) {
	return b.s.triggerCronJobNow(ctx, job)
}

func (b *apiMCPBridge) RunServiceBackup(ctx context.Context, svc *store.Service, storageID string) (*store.BackupRecord, error) {
	if b.s.backup == nil {
		return nil, errors.New("backup service unavailable")
	}
	bCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	return b.s.backup.RunBackup(bCtx, svc, strings.TrimSpace(storageID), "", 20)
}

func (b *apiMCPBridge) RestoreServiceBackup(ctx context.Context, recordID, targetServiceID string) error {
	if b.s.backup == nil {
		return errors.New("backup service unavailable")
	}
	rCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	return b.s.backup.RestoreBackupTo(rCtx, recordID, strings.TrimSpace(targetServiceID))
}

func (b *apiMCPBridge) DeleteBackupRecord(ctx context.Context, recordID string) error {
	if b.s.backup == nil {
		return b.s.store.DeleteBackupRecord(ctx, recordID)
	}
	return b.s.backup.DeleteBackupRecord(ctx, recordID)
}

func (b *apiMCPBridge) TestBackupStorage(ctx context.Context, storageID string) (string, error) {
	saved, err := b.s.store.GetBackupStorageByID(ctx, strings.TrimSpace(storageID))
	if err != nil {
		return "", err
	}
	tCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := backup.NewS3Client(*saved).TestConnection(tCtx); err != nil {
		return saved.Bucket, err
	}
	return saved.Bucket, nil
}

func (b *apiMCPBridge) GetPlatformBackups(ctx context.Context) (map[string]any, error) {
	pol := b.s.loadPlatformBackupPolicy(ctx)
	records, err := b.s.store.ListPlatformBackups(ctx, 50)
	if err != nil {
		return nil, err
	}
	var nextRunAt int64
	if pol.Enabled {
		intervalSec := int64(pol.IntervalHours) * 3600
		if pol.LastRunAt > 0 {
			nextRunAt = pol.LastRunAt + intervalSec
		} else {
			nextRunAt = time.Now().Unix() + intervalSec
		}
	}
	return map[string]any{
		"policy":        pol,
		"records":       records,
		"running":       b.s.platformBackup.isRunning(),
		"next_run_at":   nextRunAt,
		"db_dialect":    b.s.store.Dialect(),
		"db_size_bytes": b.s.store.DBFileSizeBytes(),
	}, nil
}

func (b *apiMCPBridge) RunPlatformBackupNow(ctx context.Context, storageID *string, includeCerts *bool, note string) (*store.PlatformBackupRecord, error) {
	if b.s.backup == nil {
		return nil, errors.New("backup service unavailable")
	}
	if !b.s.platformBackup.tryStart() {
		return nil, errors.New("控制面备份任务正在执行中，请稍候")
	}
	defer b.s.platformBackup.finish()

	pol := b.s.loadPlatformBackupPolicy(ctx)
	stID := pol.StorageID
	if storageID != nil {
		stID = strings.TrimSpace(*storageID)
	}
	incCerts := pol.IncludeCerts
	if includeCerts != nil {
		incCerts = *includeCerts
	}

	bCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	rec, err := b.s.backup.RunPlatformBackup(bCtx, b.s.version, b.s.cfg.DBDSN, "manual", stID, strings.TrimSpace(note), incCerts, pol.RetentionCount)
	pol.LastRunAt = time.Now().Unix()
	if err != nil {
		pol.LastStatus = "failed"
		pol.LastError = err.Error()
		_ = b.s.savePlatformBackupPolicy(context.Background(), pol)
		return nil, err
	}
	pol.LastStatus = "success"
	pol.LastError = ""
	_ = b.s.savePlatformBackupPolicy(ctx, pol)
	return rec, nil
}

func (b *apiMCPBridge) TestNotificationChannel(ctx context.Context, channelID string) error {
	ch, err := b.s.store.GetNotificationChannelByID(ctx, strings.TrimSpace(channelID))
	if err != nil {
		return err
	}
	tCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	return b.s.notifyService().TestChannel(tCtx, *ch)
}

func (b *apiMCPBridge) StartBatchAgentUpdate(ctx context.Context, nodeIDs []string, force bool) (any, error) {
	job, _, err := b.s.startBatchAgentUpdate(ctx, nodeIDs, force)
	return job, err
}

func (b *apiMCPBridge) GetAgentUpdateStatus(_ context.Context, jobID string) (map[string]any, error) {
	jobID = strings.TrimSpace(jobID)
	var job *AgentUpdateJob
	if jobID != "" {
		job = b.s.agentUpdates.getByID(jobID)
	} else {
		job = b.s.agentUpdates.getLatest()
	}
	agentImg := ""
	if b.s.cfg != nil {
		agentImg = b.s.cfg.AgentImage
	}
	return map[string]any{
		"target_version": b.s.version,
		"agent_image":    agentImg,
		"job":            job,
	}, nil
}

func (b *apiMCPBridge) GetClusterAutoPrune(ctx context.Context) (any, error) {
	return b.s.buildClusterAutoPruneStatus(ctx), nil
}

func applyClusterAutoPruneInput(base ClusterAutoPruneConfig, in mcp.ClusterAutoPruneInput) ClusterAutoPruneConfig {
	cfg := base
	if in.Enabled != nil {
		cfg.Enabled = *in.Enabled
	}
	if in.IntervalHours != nil {
		cfg.IntervalHours = *in.IntervalHours
	}
	if in.PruneContainers != nil {
		cfg.PruneContainers = *in.PruneContainers
	}
	if in.PruneImages != nil {
		cfg.PruneImages = *in.PruneImages
	}
	if in.IncludeUnusedImages != nil {
		cfg.IncludeUnusedImages = *in.IncludeUnusedImages
	}
	if in.PruneBuildCache != nil {
		cfg.PruneBuildCache = *in.PruneBuildCache
	}
	if in.UntilHours != nil {
		cfg.UntilHours = *in.UntilHours
	}
	if in.IncludeSwarmMembers != nil {
		cfg.IncludeSwarmMembers = *in.IncludeSwarmMembers
	}
	if in.Scope != nil {
		cfg.Scope = *in.Scope
	}
	if in.HasNodeIDs {
		cfg.NodeIDs = in.NodeIDs
	}
	return normalizeClusterAutoPruneConfig(cfg)
}

func (b *apiMCPBridge) UpdateClusterAutoPrune(ctx context.Context, input mcp.ClusterAutoPruneInput) (any, error) {
	cfg := applyClusterAutoPruneInput(b.s.loadClusterAutoPruneConfig(ctx), input)
	if err := b.s.saveClusterAutoPruneConfig(ctx, cfg); err != nil {
		return nil, err
	}
	return b.s.buildClusterAutoPruneStatus(ctx), nil
}

func (b *apiMCPBridge) RunClusterAutoPruneNow(ctx context.Context, override *mcp.ClusterAutoPruneInput) (map[string]any, error) {
	cfg := b.s.loadClusterAutoPruneConfig(ctx)
	if override != nil {
		cfg = applyClusterAutoPruneInput(cfg, *override)
	}
	res, busy := b.s.executeClusterAutoPrune(ctx, cfg, "manual")
	if busy {
		return nil, errors.New("集群清理任务正在执行中，请稍候")
	}
	return map[string]any{
		"result": res,
		"status": b.s.buildClusterAutoPruneStatus(ctx),
	}, nil
}

func (b *apiMCPBridge) GetSystemSettingsSummary(ctx context.Context) map[string]any {
	return b.s.buildSystemSettingsSummary(ctx)
}

func (b *apiMCPBridge) GetServiceMonitoringSummary(ctx context.Context, u *store.User, nodeID string) map[string]any {
	return b.s.buildServiceMonitoringSummary(ctx, u, strings.TrimSpace(nodeID))
}

func (b *apiMCPBridge) GetWireGuardMeshPlan(ctx context.Context, nodeID, subnetCIDR string, inspectLive bool) (any, error) {
	node, err := b.s.store.GetNodeByID(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	iCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	sw, err := b.s.hub.InspectNodeSwarm(iCtx, nodeID)
	if err != nil {
		return nil, err
	}
	if sw.LocalNodeState != "active" || !sw.ControlAvailable {
		return nil, errors.New("仅支持在活跃的 Swarm Manager 节点上规划 WireGuard 组网")
	}
	enrichSwarmClusterInfo(sw, node)
	b.s.attachSwarmWireGuardAndNAT(iCtx, node, sw)
	b.s.cacheSwarmClusterInfo(nodeID, sw)
	return b.s.buildWireGuardMeshPlan(iCtx, node, sw, strings.TrimSpace(subnetCIDR), inspectLive)
}

func (b *apiMCPBridge) GetWireGuardMeshStatus(ctx context.Context, nodeID, jobID string) (map[string]any, error) {
	if _, err := b.s.store.GetNodeByID(ctx, nodeID); err != nil {
		return nil, err
	}
	jobID = strings.TrimSpace(jobID)
	var job *WireGuardMeshJob
	if jobID != "" {
		job = b.s.wgMeshes.getByID(jobID)
	} else {
		job = b.s.wgMeshes.getLatestForCluster(nodeID)
	}
	var summary *docker.WireGuardClusterSummary
	if cached := b.s.getCachedSwarmInfo(nodeID); cached != nil && cached.WireGuardMesh != nil {
		cp := *cached.WireGuardMesh
		summary = &cp
	} else if saved := b.s.loadWireGuardMeshState(ctx, nodeID); saved != nil && len(saved.Peers) > 0 {
		summary = &docker.WireGuardClusterSummary{
			Configured:    true,
			Active:        true,
			InterfaceName: saved.InterfaceName,
			SubnetCIDR:    saved.SubnetCIDR,
			ListenPort:    saved.ListenPort,
			PeerCount:     len(saved.Peers),
		}
	}
	return map[string]any{
		"node_id": nodeID,
		"job":     job,
		"summary": summary,
	}, nil
}

func (b *apiMCPBridge) VerifyWireGuardMesh(ctx context.Context, nodeID string) (map[string]any, error) {
	node, err := b.s.store.GetNodeByID(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	saved := b.s.loadWireGuardMeshState(ctx, nodeID)
	if saved == nil || len(saved.Peers) == 0 {
		return nil, errors.New("该集群尚未配置 WireGuard 组网")
	}
	vCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	sw, err := b.s.hub.InspectNodeSwarm(vCtx, nodeID)
	if err != nil {
		return nil, err
	}
	enrichSwarmClusterInfo(sw, node)
	b.s.attachSwarmWireGuardAndNAT(vCtx, node, sw)
	plan, err := b.s.buildWireGuardMeshPlan(vCtx, node, sw, saved.SubnetCIDR, false)
	if err != nil {
		return nil, err
	}
	results, allOK := b.s.probeWireGuardMesh(vCtx, plan)
	return map[string]any{
		"ok":             allOK,
		"interface_name": saved.InterfaceName,
		"subnet_cidr":    saved.SubnetCIDR,
		"listen_port":    saved.ListenPort,
		"swarm_using_wg": sw.WireGuardMesh != nil && sw.WireGuardMesh.SwarmUsingWG,
		"members":        results,
	}, nil
}

func (b *apiMCPBridge) GetSwarmSwitchPlan(ctx context.Context, nodeID, targetMode string) (any, error) {
	node, err := b.s.store.GetNodeByID(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	mode := normalizeSwarmNetworkMode(targetMode)
	if mode == "" {
		mode = "public"
	}
	pCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	sw, err := b.s.hub.InspectNodeSwarm(pCtx, nodeID)
	if err != nil {
		return nil, err
	}
	if sw.LocalNodeState != "active" || !sw.ControlAvailable {
		return nil, errors.New("仅支持在活跃的 Swarm Manager 节点上规划集群网络切换")
	}
	enrichSwarmClusterInfo(sw, node)
	b.s.cacheSwarmClusterInfo(nodeID, sw)
	return b.s.buildSwarmSwitchPlan(pCtx, node, sw, mode), nil
}

func (b *apiMCPBridge) GetSwarmSwitchStatus(ctx context.Context, nodeID, jobID string) (map[string]any, error) {
	if _, err := b.s.store.GetNodeByID(ctx, nodeID); err != nil {
		return nil, err
	}
	jobID = strings.TrimSpace(jobID)
	var job *SwarmSwitchJob
	if jobID != "" {
		job = b.s.swarmSwitches.getByID(jobID)
	} else {
		job = b.s.swarmSwitches.getLatestForCluster(nodeID)
	}
	return map[string]any{"node_id": nodeID, "job": job}, nil
}

func (b *apiMCPBridge) ScanMigrateApps(ctx context.Context, nodeID string) (map[string]any, error) {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID != "" && nodeID != "all" && nodeID != "__all__" {
		if _, err := b.s.store.GetNodeByID(ctx, nodeID); err != nil {
			return nil, err
		}
		apps, summaries, err := b.s.scanClusterMigrateableApps(ctx, nodeID)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"scope":         "cluster",
			"node_id":       nodeID,
			"apps":          apps,
			"scanned_nodes": summaries,
		}, nil
	}
	apps, summaries, err := b.s.scanAllClusterMigrateableApps(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"scope":         "all",
		"apps":          apps,
		"scanned_nodes": summaries,
	}, nil
}
