package api

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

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
