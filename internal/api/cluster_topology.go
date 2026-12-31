package api

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/monitor"
	"github.com/tinypass/tinypass/internal/netutil"
	"github.com/tinypass/tinypass/internal/store"
)

type cachedSwarmInfo struct {
	Info      *docker.SwarmClusterInfo
	UpdatedAt time.Time
}

type clusterTopologyState struct {
	mu           sync.RWMutex
	swarms       map[string]*cachedSwarmInfo
	lastPanelURL string
	reconciling  map[string]bool
	diagnosing   map[string]bool
	agentErrors  map[string]string
}

func newClusterTopologyState() *clusterTopologyState {
	return &clusterTopologyState{
		swarms:      make(map[string]*cachedSwarmInfo),
		reconciling: make(map[string]bool),
		diagnosing:  make(map[string]bool),
		agentErrors: make(map[string]string),
	}
}

// StartBackgroundTasks starts periodic Swarm cluster topology inspection,
// automatic Swarm member node Agent deployment, and stale service status reconciliation.
func (s *Server) StartBackgroundTasks(ctx context.Context) {
	if s.hub != nil {
		s.hub.SetOnSwarmMemberConnected(func(clusterNodeID, _ string) {
			pCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if clusterNode, err := s.store.GetNodeByID(pCtx, clusterNodeID); err == nil && clusterNode != nil {
				info := s.getCachedSwarmInfo(clusterNodeID)
				upstreams := resolveClusterEdgeUpstreams(clusterNode, info)
				httpPort, httpsPort := s.resolveClusterEdgePorts(clusterNode)
				if len(upstreams) > 0 {
					s.hub.SyncSwarmEdgeIngress(pCtx, clusterNodeID, upstreams, httpPort, httpsPort)
				}
			}
			// A Swarm worker edge forwarder just came online: cancel sleeping ACME backoff
			// and immediately retry pending HTTPS certificates for this cluster (local or remote).
			_ = s.hub.SyncNodeRoutesWithTLSRetry(pCtx, clusterNodeID, nil, true)
		})
	}
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
		s.refreshAllSwarmClusters(ctx)
		s.reconcileErrorServices(ctx)

		clusterTicker := time.NewTicker(30 * time.Second)
		svcTicker := time.NewTicker(15 * time.Second)
		cronTicker := time.NewTicker(30 * time.Second)
		pruneTicker := time.NewTicker(10 * time.Minute)
		defer clusterTicker.Stop()
		defer svcTicker.Stop()
		defer cronTicker.Stop()
		defer pruneTicker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-clusterTicker.C:
				s.refreshAllSwarmClusters(ctx)
			case <-svcTicker.C:
				s.reconcileErrorServices(ctx)
			case <-cronTicker.C:
				s.runDueCronJobs(ctx)
			case <-pruneTicker.C:
				s.maybeRunScheduledClusterPrune(ctx)
				s.maybeRunScheduledPlatformBackup(ctx)
			}
		}
	}()
}

// reconcileErrorServices inspects live Docker Swarm tasks for services currently marked "error"
// and automatically heals them back to "running" (plus route sync) once a replica is running.
// This covers multi-node Swarm workers even before a Swarm member telemetry agent connects.
func (s *Server) reconcileErrorServices(ctx context.Context) {
	svcs, err := s.store.ListAllServices(ctx, "")
	if err != nil || len(svcs) == 0 {
		return
	}
	healedNodes := make(map[string]bool)
	for i := range svcs {
		sv := &svcs[i]
		if sv.Status != "error" || sv.Type == "compose" {
			continue
		}
		if sv.CurrentDeploymentID != "" {
			if dep, err := s.store.GetDeploymentByID(ctx, sv.CurrentDeploymentID); err == nil && dep.Status != "success" {
				continue
			}
		}
		if !s.hub.IsNodeOnline(sv.NodeID) {
			continue
		}
		tCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		tasks, terr := s.hub.ListServiceTasks(tCtx, sv)
		cancel()
		if terr != nil || len(tasks) == 0 {
			continue
		}
		hasRunning := false
		for _, t := range tasks {
			if t.DesiredState == "running" && t.State == "running" && t.ContainerID != "" {
				hasRunning = true
				break
			}
		}
		if !hasRunning {
			continue
		}
		if err := s.store.UpdateServiceRuntime(ctx, sv.ID, "running", sv.ContainerID, ""); err == nil {
			healedNodes[sv.NodeID] = true
			s.logger.Info("reconciled error service back to running from live swarm task",
				"service_id", sv.ID, "service", sv.Name, "node_id", sv.NodeID)
		}
	}
	for nodeID := range healedNodes {
		rCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_ = s.hub.SyncNodeRoutes(rCtx, nodeID)
		cancel()
	}
}

func (s *Server) observePanelURL(r *http.Request) {
	host := strings.TrimSpace(r.Host)
	if host == "" || netutil.IsLoopbackOrUnspecified(host) {
		return
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	candidate := fmt.Sprintf("%s://%s", scheme, host)
	s.topology.mu.Lock()
	s.topology.lastPanelURL = candidate
	s.topology.mu.Unlock()
}

func (s *Server) getObservedPanelURL() string {
	s.topology.mu.RLock()
	defer s.topology.mu.RUnlock()
	return s.topology.lastPanelURL
}

func (s *Server) cacheSwarmClusterInfo(nodeID string, info *docker.SwarmClusterInfo) {
	if nodeID == "" || info == nil {
		return
	}
	cp := *info
	if info.SwarmNodes != nil {
		cp.SwarmNodes = append([]docker.SwarmNodeInfo(nil), info.SwarmNodes...)
	}
	if info.RemoteManagers != nil {
		cp.RemoteManagers = append([]string(nil), info.RemoteManagers...)
	}
	s.topology.mu.Lock()
	s.topology.swarms[nodeID] = &cachedSwarmInfo{
		Info:      &cp,
		UpdatedAt: time.Now(),
	}
	s.topology.mu.Unlock()
}

func (s *Server) clearSwarmClusterCache(nodeID string) {
	s.topology.mu.Lock()
	delete(s.topology.swarms, nodeID)
	delete(s.topology.agentErrors, nodeID)
	s.topology.mu.Unlock()
}

func (s *Server) getCachedSwarmInfo(nodeID string) *docker.SwarmClusterInfo {
	s.topology.mu.RLock()
	entry, ok := s.topology.swarms[nodeID]
	s.topology.mu.RUnlock()
	if !ok || entry == nil || entry.Info == nil {
		return nil
	}
	return entry.Info
}

func (s *Server) getSwarmAgentError(nodeID string) string {
	s.topology.mu.RLock()
	defer s.topology.mu.RUnlock()
	return s.topology.agentErrors[nodeID]
}

func (s *Server) setSwarmAgentError(nodeID, msg string) {
	s.topology.mu.Lock()
	if msg == "" {
		delete(s.topology.agentErrors, nodeID)
	} else {
		s.topology.agentErrors[nodeID] = msg
	}
	s.topology.mu.Unlock()
}

func (s *Server) refreshAllSwarmClusters(ctx context.Context) {
	nodes, err := s.store.ListNodes(ctx)
	if err != nil {
		return
	}
	nodes = store.FilterVisibleNodes(nodes)
	var wg sync.WaitGroup
	for _, n := range nodes {
		if n.Status != "online" || !n.DockerAvailable || !s.hub.IsNodeOnline(n.ID) {
			continue
		}
		wg.Add(1)
		go func(node store.Node) {
			defer wg.Done()
			iCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()
			info, err := s.hub.InspectNodeSwarm(iCtx, node.ID)
			if err != nil || info == nil {
				return
			}
			enrichSwarmClusterInfo(info, &node)
			s.attachSwarmWireGuardAndNAT(iCtx, &node, info)
			s.cacheSwarmClusterInfo(node.ID, info)
			s.reconcileSwarmMemberAgentsForNode(node.ID, info)
		}(n)
	}
	wg.Wait()
}

func (s *Server) refreshSwarmClusterCacheForNode(nodeID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	node, err := s.store.GetNodeByID(ctx, nodeID)
	if err != nil || !s.hub.IsNodeOnline(nodeID) {
		return
	}
	info, err := s.hub.InspectNodeSwarm(ctx, nodeID)
	if err != nil || info == nil {
		return
	}
	enrichSwarmClusterInfo(info, node)
	s.attachSwarmWireGuardAndNAT(ctx, node, info)
	s.cacheSwarmClusterInfo(nodeID, info)
	s.reconcileSwarmMemberAgentsForNode(nodeID, info)
}

func (s *Server) getOrCreateSwarmAgentToken(ctx context.Context, clusterNodeID string) (string, error) {
	key := "swarm_agent_token:" + clusterNodeID
	if existing := strings.TrimSpace(s.store.GetSetting(ctx, key)); existing != "" {
		return existing, nil
	}
	tok, err := crypto.RandomToken(24)
	if err != nil {
		return "", err
	}
	if err := s.store.SetSetting(ctx, key, tok); err != nil {
		return "", err
	}
	return tok, nil
}

func (s *Server) resolveSwarmMemberServerURL(clusterNode *store.Node) string {
	// 1. For remote clusters, prefer the URL the remote cluster Agent itself uses.
	if clusterNode != nil && clusterNode.Mode != "local" {
		if u := strings.TrimSpace(s.hub.GetNodeServerURL(clusterNode.ID)); u != "" && !isLoopbackURL(u) {
			return u
		}
	}
	// 2. Explicit configured TINYPASS_PUBLIC_URL.
	if u := strings.TrimRight(strings.TrimSpace(s.cfg.PublicURL), "/"); u != "" && !isLoopbackURL(u) {
		return u
	}
	// 3. Last observed non-loopback panel URL from browser / API traffic.
	if u := strings.TrimRight(strings.TrimSpace(s.getObservedPanelURL()), "/"); u != "" && !isLoopbackURL(u) {
		return u
	}
	// 4. Local control plane fallback: <reachableIP>:<panelPort>.
	if clusterNode != nil && clusterNode.Mode == "local" {
		port := "8080"
		if _, p, err := net.SplitHostPort(s.cfg.PanelAddr); err == nil && p != "" {
			port = p
		} else if strings.HasPrefix(s.cfg.PanelAddr, ":") {
			port = strings.TrimPrefix(s.cfg.PanelAddr, ":")
		}
		if ip := netutil.ReachableIP(clusterNode.SystemInfo.PrivateIP); ip != "" {
			return fmt.Sprintf("http://%s", net.JoinHostPort(ip, port))
		}
		if ip := clusterNode.PublicIP(); ip != "" {
			return fmt.Sprintf("http://%s", net.JoinHostPort(ip, port))
		}
		if ip := netutil.DetectLocalIP(); ip != "" {
			return fmt.Sprintf("http://%s", net.JoinHostPort(ip, port))
		}
	}
	return ""
}

func isLoopbackURL(raw string) bool {
	u := strings.TrimSpace(raw)
	u = strings.TrimPrefix(u, "https://")
	u = strings.TrimPrefix(u, "http://")
	if idx := strings.Index(u, "/"); idx >= 0 {
		u = u[:idx]
	}
	return netutil.IsLoopbackOrUnspecified(u)
}

func parsePortFromListenAddr(addr string, fallback int) int {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return fallback
	}
	if strings.HasPrefix(addr, ":") {
		if p, err := strconv.Atoi(strings.TrimPrefix(addr, ":")); err == nil && p > 0 && p <= 65535 {
			return p
		}
		return fallback
	}
	if _, portStr, err := net.SplitHostPort(addr); err == nil {
		if p, err := strconv.Atoi(portStr); err == nil && p > 0 && p <= 65535 {
			return p
		}
	}
	return fallback
}

func (s *Server) resolveClusterEdgePorts(clusterNode *store.Node) (httpPort int, httpsPort int) {
	httpPort, httpsPort = 80, 443
	if clusterNode != nil && s.hub != nil && clusterNode.ID == s.hub.LocalNodeID() && s.cfg != nil {
		httpPort = parsePortFromListenAddr(s.cfg.HTTPAddr, 80)
		httpsPort = parsePortFromListenAddr(s.cfg.HTTPSAddr, 443)
	}
	return httpPort, httpsPort
}

// resolveClusterEdgeUpstreams returns the ordered list of reachable host IPs for the Swarm Manager's
// reverse proxy (private/LAN IP first for low-latency VPC forwarding, public IP as fallback).
func resolveClusterEdgeUpstreams(clusterNode *store.Node, info *docker.SwarmClusterInfo) []string {
	var out []string
	seen := map[string]bool{}
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if host, _, err := net.SplitHostPort(raw); err == nil {
			raw = host
		}
		raw = strings.Trim(raw, "[]")
		ip := netutil.ReachableIP(raw)
		if ip == "" || seen[ip] {
			return
		}
		seen[ip] = true
		out = append(out, ip)
	}

	// Detect whether Swarm members communicate over public IPs (isolated private networks).
	// When Swarm nodes advertise public IPs, prefer the Manager's public IP first so worker
	// EdgeForwarders do not stall waiting on an unreachable private/RFC1918 address.
	swarmUsesPublicIP := false
	if info != nil {
		for _, sn := range info.SwarmNodes {
			if netutil.PublicIP(sn.Addr) != "" {
				swarmUsesPublicIP = true
				break
			}
			if host, _, err := net.SplitHostPort(sn.ManagerAddr); err == nil && netutil.PublicIP(host) != "" {
				swarmUsesPublicIP = true
				break
			}
		}
	}

	addPrivate := func() {
		if info != nil {
			for _, sn := range info.SwarmNodes {
				if sn.IsSelf || (info.NodeID != "" && sn.ID == info.NodeID) {
					if priv := netutil.PrivateIP(sn.Addr); priv != "" {
						add(priv)
					}
					if priv := netutil.PrivateIP(sn.ManagerAddr); priv != "" {
						add(priv)
					}
				}
			}
			if priv := netutil.PrivateIP(info.PrivateAdvertiseAddr); priv != "" {
				add(priv)
			}
		}
		if clusterNode != nil {
			if priv := netutil.PrivateIP(clusterNode.SystemInfo.PrivateIP); priv != "" {
				add(priv)
			}
		}
	}

	addPublic := func() {
		if clusterNode != nil {
			add(clusterNode.PublicIP())
			if netutil.PublicIP(clusterNode.HostIP) != "" {
				add(clusterNode.HostIP)
			}
		}
		if info != nil {
			add(info.PublicAdvertiseAddr)
			if host, _, err := net.SplitHostPort(info.AdvertiseAddr); err == nil && netutil.PublicIP(host) != "" {
				add(host)
			}
			for _, sn := range info.SwarmNodes {
				if sn.IsSelf || (info.NodeID != "" && sn.ID == info.NodeID) {
					if netutil.PublicIP(sn.Addr) != "" {
						add(sn.Addr)
					}
					if host, _, err := net.SplitHostPort(sn.ManagerAddr); err == nil && netutil.PublicIP(host) != "" {
						add(host)
					}
				}
			}
		}
	}

	if swarmUsesPublicIP {
		addPublic()
		addPrivate()
	} else {
		addPrivate()
		addPublic()
	}
	if clusterNode != nil {
		add(clusterNode.HostIP)
	}
	if info != nil {
		add(info.AdvertiseAddr)
	}
	return out
}

// reconcileSwarmMemberAgentsForNode ensures a lightweight Swarm global-mode agent service runs
// on every Swarm member node that does not already have a registered standalone tinyPass agent.
func (s *Server) reconcileSwarmMemberAgentsForNode(clusterNodeID string, info *docker.SwarmClusterInfo) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	_, _ = s.reconcileSwarmMemberAgentsForNodeOpts(ctx, clusterNodeID, info, false)
}

func (s *Server) reconcileSwarmMemberAgentsForNodeOpts(ctx context.Context, clusterNodeID string, info *docker.SwarmClusterInfo, forceUpdate bool) (bool, error) {
	if info == nil || info.LocalNodeState != "active" || !info.ControlAvailable {
		return false, nil
	}
	// Single-node Swarm: manager already reports full local metrics & discovery.
	if len(info.SwarmNodes) <= 1 {
		return false, nil
	}

	s.topology.mu.Lock()
	if s.topology.reconciling[clusterNodeID] {
		s.topology.mu.Unlock()
		return false, nil
	}
	s.topology.reconciling[clusterNodeID] = true
	s.topology.mu.Unlock()
	defer func() {
		s.topology.mu.Lock()
		delete(s.topology.reconciling, clusterNodeID)
		s.topology.mu.Unlock()
	}()

	clusterNode, err := s.store.GetNodeByID(ctx, clusterNodeID)
	if err != nil {
		return false, err
	}
	allNodes, _ := s.store.ListNodes(ctx)
	allNodes = store.FilterVisibleNodes(allNodes)

	// Exclude the manager itself and any Swarm member that is already registered as a managed tinyPass node.
	excluded := map[string]bool{}
	if info.NodeID != "" {
		excluded[info.NodeID] = true
	}
	for _, n := range allNodes {
		if swID := strings.TrimSpace(n.SystemInfo.SwarmNodeID); swID != "" {
			if info.ClusterID == "" || n.SystemInfo.SwarmClusterID == "" || n.SystemInfo.SwarmClusterID == info.ClusterID {
				excluded[swID] = true
			}
		}
	}

	uncovered := 0
	for _, sn := range info.SwarmNodes {
		if !excluded[sn.ID] {
			uncovered++
		}
	}
	if uncovered == 0 {
		s.setSwarmAgentError(clusterNodeID, "")
		return false, nil
	}

	serverURL := s.resolveSwarmMemberServerURL(clusterNode)
	if serverURL == "" {
		msg := "无法确定控制面访问地址，请设置 TINYPASS_PUBLIC_URL 或通过非 127.0.0.1 地址访问面板以自动部署 Swarm 节点 Agent"
		s.setSwarmAgentError(clusterNodeID, msg)
		return false, fmt.Errorf("%s", msg)
	}
	agentImage := strings.TrimSpace(s.cfg.AgentImage)
	if agentImage == "" {
		agentImage = "huayu8/tinypass:latest"
	}
	token, err := s.getOrCreateSwarmAgentToken(ctx, clusterNodeID)
	if err != nil {
		s.setSwarmAgentError(clusterNodeID, err.Error())
		return false, err
	}

	excludeList := make([]string, 0, len(excluded))
	for id := range excluded {
		excludeList = append(excludeList, id)
	}
	sort.Strings(excludeList)

	var agentRegAuth *docker.RegistryAuth
	if regs, rerr := s.store.ListRegistriesWithSecrets(ctx); rerr == nil && len(regs) > 0 {
		if matched := docker.MatchRegistryForImage(agentImage, regs); matched != nil {
			agentRegAuth = (&docker.RegistryAuth{
				Username:      matched.Username,
				Password:      matched.Password,
				ServerAddress: matched.ServerURL,
			}).Normalized(agentImage)
		}
	}

	edgeUpstreams := resolveClusterEdgeUpstreams(clusterNode, info)
	edgeHTTPPort, edgeHTTPSPort := s.resolveClusterEdgePorts(clusterNode)

	changed, err := s.hub.EnsureSwarmNodeAgent(ctx, clusterNodeID, docker.SwarmNodeAgentSpec{
		ServiceName:    docker.DefaultSwarmNodeAgentServiceName,
		Image:          agentImage,
		TargetVersion:  s.version,
		ForceUpdate:    forceUpdate,
		ServerURL:      serverURL,
		Token:          token,
		ClusterNodeID:  clusterNodeID,
		ExcludeNodeIDs: excludeList,
		EdgeUpstreams:  edgeUpstreams,
		EdgeHTTPPort:   edgeHTTPPort,
		EdgeHTTPSPort:  edgeHTTPSPort,
		RegistryAuth:   agentRegAuth,
	}, false)
	if err != nil {
		s.setSwarmAgentError(clusterNodeID, err.Error())
		s.logger.Warn("auto-deploy swarm member agent failed", "cluster_node_id", clusterNodeID, "err", err)
		return false, err
	}
	s.setSwarmAgentError(clusterNodeID, "")
	if len(edgeUpstreams) > 0 {
		s.hub.SyncSwarmEdgeIngress(ctx, clusterNodeID, edgeUpstreams, edgeHTTPPort, edgeHTTPSPort)
	}
	if changed {
		s.logger.Info("reconciled swarm global member agent service",
			"cluster_node_id", clusterNodeID, "target_version", s.version, "force", forceUpdate,
			"uncovered_nodes", uncovered, "server_url", serverURL, "edge_upstreams", edgeUpstreams)
	}
	return changed, nil
}

func (s *Server) handleSyncSwarmAgents(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	nodeID := chi.URLParam(r, "id")
	node, err := s.store.GetNodeByID(r.Context(), nodeID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	info, err := s.hub.InspectNodeSwarm(ctx, nodeID)
	if err != nil {
		writeMigrateErr(w, err)
		return
	}
	enrichSwarmClusterInfo(info, node)
	s.attachSwarmWireGuardAndNAT(ctx, node, info)
	s.cacheSwarmClusterInfo(nodeID, info)
	if _, rerr := s.reconcileSwarmMemberAgentsForNodeOpts(ctx, nodeID, info, true); rerr != nil {
		writeErr(w, http.StatusBadGateway, rerr.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "synced",
		"swarm":         info,
		"member_agents": s.hub.ListSwarmMembers(nodeID),
	})
}

// ---- Cluster Member Resolution & Cluster-Wide Metrics Aggregation ----

// ServerTrafficSummary provides compact per-server today and billing-cycle traffic totals for the server list.
type ServerTrafficSummary struct {
	TodayRxBytes  uint64  `json:"today_rx_bytes"`
	TodayTxBytes  uint64  `json:"today_tx_bytes"`
	CycleRxBytes  uint64  `json:"cycle_rx_bytes"`
	CycleTxBytes  uint64  `json:"cycle_tx_bytes"`
	CycleUsed     uint64  `json:"cycle_used_bytes"`
	QuotaBytes    uint64  `json:"quota_bytes"`
	UsedPct       float64 `json:"used_pct"`
	ResetDay      int     `json:"reset_day"`
	Direction     string  `json:"direction"`
	DaysRemaining int     `json:"days_remaining"`
}

// ServerMonitorItem represents a single physical/virtual host in the Server Monitoring list.
// For a multi-node Swarm cluster, each Swarm node appears as "<clusterName>-<nodeHostname>".
type ServerMonitorItem struct {
	ID                string                `json:"id"` // nodeID or "swarm__<clusterID>__<swarmNodeID>"
	DisplayName       string                `json:"display_name"`
	ClusterID         string                `json:"cluster_id"`
	ClusterName       string                `json:"cluster_name"`
	NodeName          string                `json:"node_name"`
	Mode              string                `json:"mode"` // local | remote | swarm_member
	IsSwarmCluster    bool                  `json:"is_swarm_cluster"`
	SwarmNodeID       string                `json:"swarm_node_id,omitempty"`
	SwarmRole         string                `json:"swarm_role,omitempty"` // manager | worker
	SwarmLeader       bool                  `json:"swarm_leader,omitempty"`
	SwarmAvailability string                `json:"swarm_availability,omitempty"`
	SwarmState        string                `json:"swarm_state,omitempty"`
	Status            string                `json:"status"`       // online | offline | degraded
	AgentStatus       string                `json:"agent_status"` // online | deploying | offline
	AgentError        string                `json:"agent_error,omitempty"`
	AgentVersion      string                `json:"agent_version,omitempty"`
	NeedsUpdate       bool                  `json:"needs_update,omitempty"`
	HostIP            string                `json:"host_ip,omitempty"`
	PublicIP          string                `json:"public_ip,omitempty"`
	PrivateIP         string                `json:"private_ip,omitempty"`
	SystemInfo        store.NodeSystemInfo  `json:"system_info"`
	DockerAvailable   bool                  `json:"docker_available"`
	LastSeenAt        int64                 `json:"last_seen_at"`
	LiveMetrics       *store.HostMetric     `json:"live_metrics,omitempty"`
	TrafficSummary    *ServerTrafficSummary `json:"traffic_summary,omitempty"`
	ContainerCount    int                   `json:"container_count"`
	RunningContainers int                   `json:"running_containers"`
}

type clusterAggregation struct {
	ClusterNodeCount    int
	ClusterOnlineNodes  int
	ClusterSampledNodes int
	ClusterCPUCores     int
	ClusterMemTotal     uint64
	SwarmActive         bool
	SwarmRole           string
	SwarmClusterID      string
	TelemetryIDs        []string
	Metrics             *store.HostMetric
	ContainerCount      int
	RunningContainers   int
	MemberServers       []ServerMonitorItem
}

func (s *Server) buildClusterAggregation(node store.Node, allNodes []store.Node, snap monitor.LiveSnapshot) clusterAggregation {
	return s.aggregateSwarm(node, allNodes, snap, s.getCachedSwarmInfo(node.ID))
}

func (s *Server) aggregateSwarm(node store.Node, allNodes []store.Node, snap monitor.LiveSnapshot, sw *docker.SwarmClusterInfo) clusterAggregation {
	agg := clusterAggregation{
		ClusterNodeCount: 1,
		ClusterCPUCores:  node.SystemInfo.CPUCores,
		ClusterMemTotal:  node.SystemInfo.MemTotalBytes,
		SwarmRole:        "standalone",
		TelemetryIDs:     []string{node.ID},
	}
	if node.Status == "online" {
		agg.ClusterOnlineNodes = 1
	}

	bySwarmID := make(map[string]store.Node, len(allNodes))
	for _, n := range allNodes {
		if sid := strings.TrimSpace(n.SystemInfo.SwarmNodeID); sid != "" {
			bySwarmID[sid] = n
		}
	}

	if sw != nil && sw.LocalNodeState == "active" {
		agg.SwarmActive = true
		agg.SwarmClusterID = sw.ClusterID
		if sw.ControlAvailable {
			agg.SwarmRole = "manager"
		} else {
			agg.SwarmRole = "worker"
		}
	} else if node.SystemInfo.SwarmRole != "" {
		agg.SwarmActive = true
		agg.SwarmRole = node.SystemInfo.SwarmRole
		agg.SwarmClusterID = node.SystemInfo.SwarmClusterID
	}

	// Build member list when this node is an active Swarm Manager with member nodes.
	if sw != nil && sw.LocalNodeState == "active" && sw.ControlAvailable && len(sw.SwarmNodes) > 0 {
		multiNode := len(sw.SwarmNodes) > 1
		agg.ClusterNodeCount = len(sw.SwarmNodes)
		agg.ClusterOnlineNodes = 0
		agg.ClusterCPUCores = 0
		agg.ClusterMemTotal = 0
		seenTel := map[string]bool{}
		agg.TelemetryIDs = nil

		for _, sn := range sw.SwarmNodes {
			if sn.State == "ready" {
				agg.ClusterOnlineNodes++
			}
			cores := int(math.Round(sn.CPUCores))
			if cores > 0 {
				agg.ClusterCPUCores += cores
			}
			if sn.MemBytes > 0 {
				agg.ClusterMemTotal += uint64(sn.MemBytes)
			}

			var telID string
			var item ServerMonitorItem
			hostLabel := strings.TrimSpace(sn.Hostname)
			if hostLabel == "" {
				hostLabel = sn.ID
				if len(hostLabel) > 12 {
					hostLabel = hostLabel[:12]
				}
			}
			displayName := node.Name
			if multiNode {
				displayName = node.Name + "-" + hostLabel
			}

			if sn.IsSelf || (sw.NodeID != "" && sn.ID == sw.NodeID) {
				telID = node.ID
				sysInfo := node.SystemInfo
				if sysInfo.CPUCores == 0 && cores > 0 {
					sysInfo.CPUCores = cores
				}
				if sysInfo.MemTotalBytes == 0 && sn.MemBytes > 0 {
					sysInfo.MemTotalBytes = uint64(sn.MemBytes)
				}
				if sysInfo.DockerVersion == "" {
					sysInfo.DockerVersion = sn.EngineVersion
				}
				item = ServerMonitorItem{
					ID:                telID,
					DisplayName:       displayName,
					ClusterID:         node.ID,
					ClusterName:       node.Name,
					NodeName:          hostLabel,
					Mode:              node.Mode,
					IsSwarmCluster:    multiNode,
					SwarmNodeID:       sn.ID,
					SwarmRole:         sn.Role,
					SwarmLeader:       sn.Leader,
					SwarmAvailability: sn.Availability,
					SwarmState:        sn.State,
					Status:            node.Status,
					AgentStatus:       agentStatusFromNode(node.Status),
					AgentVersion:      node.AgentVersion,
					HostIP:            pickFirstNonEmpty(node.PublicIP(), sn.Addr, node.HostIP),
					PublicIP:          node.PublicIP(),
					PrivateIP:         pickFirstNonEmpty(netutil.PrivateIP(sn.Addr), node.SystemInfo.PrivateIP),
					SystemInfo:        sysInfo,
					DockerAvailable:   node.DockerAvailable,
					LastSeenAt:        node.LastSeenAt,
				}
			} else if regNode, ok := bySwarmID[sn.ID]; ok && regNode.ID != node.ID {
				telID = regNode.ID
				sysInfo := regNode.SystemInfo
				if sysInfo.CPUCores == 0 && cores > 0 {
					sysInfo.CPUCores = cores
				}
				if sysInfo.MemTotalBytes == 0 && sn.MemBytes > 0 {
					sysInfo.MemTotalBytes = uint64(sn.MemBytes)
				}
				item = ServerMonitorItem{
					ID:                telID,
					DisplayName:       displayName,
					ClusterID:         node.ID,
					ClusterName:       node.Name,
					NodeName:          hostLabel,
					Mode:              regNode.Mode,
					IsSwarmCluster:    multiNode,
					SwarmNodeID:       sn.ID,
					SwarmRole:         sn.Role,
					SwarmLeader:       sn.Leader,
					SwarmAvailability: sn.Availability,
					SwarmState:        sn.State,
					Status:            regNode.Status,
					AgentStatus:       agentStatusFromNode(regNode.Status),
					AgentVersion:      regNode.AgentVersion,
					NeedsUpdate:       regNode.Mode != "local" && isAgentVersionOutdated(regNode.AgentVersion, s.version),
					HostIP:            pickFirstNonEmpty(regNode.PublicIP(), sn.Addr, regNode.HostIP),
					PublicIP:          regNode.PublicIP(),
					PrivateIP:         pickFirstNonEmpty(netutil.PrivateIP(sn.Addr), regNode.SystemInfo.PrivateIP),
					SystemInfo:        sysInfo,
					DockerAvailable:   regNode.DockerAvailable,
					LastSeenAt:        regNode.LastSeenAt,
				}
			} else {
				telID = hub.SwarmMemberKey(node.ID, sn.ID)
				memSnap, hasMem := s.hub.GetSwarmMember(telID)
				sysInfo := store.NodeSystemInfo{
					Hostname:      hostLabel,
					OS:            sn.OS,
					Arch:          sn.Arch,
					CPUCores:      cores,
					MemTotalBytes: uint64(maxInt64Val(sn.MemBytes, 0)),
					DockerVersion: sn.EngineVersion,
					PrivateIP:     netutil.PrivateIP(sn.Addr),
				}
				status := "offline"
				agentStatus := "deploying"
				agentVer := ""
				lastSeen := int64(0)
				pubIP := netutil.PublicIP(sn.Addr)
				privIP := netutil.PrivateIP(sn.Addr)
				if sn.State == "ready" {
					status = "online"
				}
				if hasMem {
					if memSnap.SystemInfo.CPUCores > 0 {
						sysInfo = memSnap.SystemInfo
					}
					if sysInfo.CPUCores == 0 && cores > 0 {
						sysInfo.CPUCores = cores
					}
					if sysInfo.MemTotalBytes == 0 && sn.MemBytes > 0 {
						sysInfo.MemTotalBytes = uint64(sn.MemBytes)
					}
					agentVer = memSnap.AgentVersion
					lastSeen = memSnap.LastSeenAt
					if preferred := netutil.PreferPublicIPv4(memSnap.PublicIP, pubIP); preferred != "" {
						pubIP = preferred
					}
					if memSnap.SystemInfo.PrivateIP != "" {
						privIP = memSnap.SystemInfo.PrivateIP
					}
					if memSnap.Online {
						agentStatus = "online"
						status = "online"
					} else {
						agentStatus = "offline"
					}
				} else if sn.State != "ready" {
					agentStatus = "offline"
				}
				item = ServerMonitorItem{
					ID:                telID,
					DisplayName:       displayName,
					ClusterID:         node.ID,
					ClusterName:       node.Name,
					NodeName:          hostLabel,
					Mode:              "swarm_member",
					IsSwarmCluster:    multiNode,
					SwarmNodeID:       sn.ID,
					SwarmRole:         sn.Role,
					SwarmLeader:       sn.Leader,
					SwarmAvailability: sn.Availability,
					SwarmState:        sn.State,
					Status:            status,
					AgentStatus:       agentStatus,
					AgentError:        s.getSwarmAgentError(node.ID),
					AgentVersion:      agentVer,
					NeedsUpdate:       status == "online" && isAgentVersionOutdated(agentVer, s.version),
					HostIP:            pickFirstNonEmpty(pubIP, sn.Addr, privIP),
					PublicIP:          pubIP,
					PrivateIP:         privIP,
					SystemInfo:        sysInfo,
					DockerAvailable:   sn.State == "ready" || (hasMem && memSnap.Online && memSnap.DockerAvailable),
					LastSeenAt:        lastSeen,
				}
			}

			if hm, ok := snap.Hosts[telID]; ok {
				hmCopy := hm
				item.LiveMetrics = &hmCopy
			}
			for _, c := range snap.Containers {
				if c.NodeID == telID {
					item.ContainerCount++
					if c.Status == "running" {
						item.RunningContainers++
					}
				}
			}
			agg.MemberServers = append(agg.MemberServers, item)
			if !seenTel[telID] {
				seenTel[telID] = true
				agg.TelemetryIDs = append(agg.TelemetryIDs, telID)
			}
		}

		// Fallback if Swarm API reported 0 cores/mem for any node
		if agg.ClusterCPUCores == 0 {
			agg.ClusterCPUCores = node.SystemInfo.CPUCores
		}
		if agg.ClusterMemTotal == 0 {
			agg.ClusterMemTotal = node.SystemInfo.MemTotalBytes
		}
	} else {
		// Standalone or Worker node (or Swarm cache not yet populated): include self + any connected swarm members for this cluster
		seenTel := map[string]bool{node.ID: true}
		agg.TelemetryIDs = []string{node.ID}
		for _, m := range s.hub.ListSwarmMembers(node.ID) {
			if !seenTel[m.MemberKey] {
				seenTel[m.MemberKey] = true
				agg.TelemetryIDs = append(agg.TelemetryIDs, m.MemberKey)
			}
		}
		hostLabel := pickFirstNonEmpty(node.SystemInfo.Hostname, node.Name)
		item := ServerMonitorItem{
			ID:              node.ID,
			DisplayName:     node.Name,
			ClusterID:       node.ID,
			ClusterName:     node.Name,
			NodeName:        hostLabel,
			Mode:            node.Mode,
			IsSwarmCluster:  false,
			SwarmNodeID:     node.SystemInfo.SwarmNodeID,
			SwarmRole:       node.SystemInfo.SwarmRole,
			Status:          node.Status,
			AgentStatus:     agentStatusFromNode(node.Status),
			AgentVersion:    node.AgentVersion,
			HostIP:          pickFirstNonEmpty(node.PublicIP(), node.HostIP),
			PublicIP:        node.PublicIP(),
			PrivateIP:       node.SystemInfo.PrivateIP,
			SystemInfo:      node.SystemInfo,
			DockerAvailable: node.DockerAvailable,
			LastSeenAt:      node.LastSeenAt,
		}
		if hm, ok := snap.Hosts[node.ID]; ok {
			hmCopy := hm
			item.LiveMetrics = &hmCopy
		}
		for _, c := range snap.Containers {
			if c.NodeID == node.ID {
				item.ContainerCount++
				if c.Status == "running" {
					item.RunningContainers++
				}
			}
		}
		agg.MemberServers = []ServerMonitorItem{item}
	}

	// Aggregate live host metrics and container counts across ALL member nodes of this cluster.
	telSet := make(map[string]bool, len(agg.TelemetryIDs))
	for _, id := range agg.TelemetryIDs {
		telSet[id] = true
	}
	for _, c := range snap.Containers {
		if telSet[c.NodeID] {
			agg.ContainerCount++
			if c.Status == "running" {
				agg.RunningContainers++
			}
		}
	}

	// Build core weight map per telemetry ID for accurate cluster-wide CPU utilization.
	coreWeights := make(map[string]float64, len(agg.MemberServers))
	for _, ms := range agg.MemberServers {
		w := float64(ms.SystemInfo.CPUCores)
		if w <= 0 {
			w = 1
		}
		coreWeights[ms.ID] = w
	}

	var sampled []store.HostMetric
	var weights []float64
	for _, tid := range agg.TelemetryIDs {
		if hm, ok := snap.Hosts[tid]; ok {
			sampled = append(sampled, hm)
			w := coreWeights[tid]
			if w <= 0 {
				w = 1
			}
			weights = append(weights, w)
		}
	}
	agg.ClusterSampledNodes = len(sampled)
	if len(sampled) > 0 {
		merged := mergeHostMetricsPoint(node.ID, sampled, weights)
		agg.Metrics = &merged
	}

	return agg
}

func mergeHostMetricsPoint(clusterNodeID string, list []store.HostMetric, weights []float64) store.HostMetric {
	if len(list) == 1 {
		out := list[0]
		out.NodeID = clusterNodeID
		return out
	}
	var (
		totalW               float64
		cpuWeighted          float64
		userWeighted         float64
		sysWeighted          float64
		iowaitWeighted       float64
		swapSum              float64
		load1, load5, load15 float64
		memUsed, memTotal    uint64
		diskUsed, diskTotal  uint64
		netRx, netTx         float64
		netRxBytes, netTxB   uint64
		netRxPPS, netTxPPS   float64
		diskR, diskW         float64
		maxTS                int64
		gran                 string
	)
	type latAgg struct {
		sum      float64
		cnt      int
		hasFail  bool
		lossSum  float64
		lossCnt  int
	}
	var latCT, latCU, latCM, latBGP latAgg
	addLat := func(a *latAgg, ms, loss float64) {
		if ms > 0 {
			a.sum += ms
			a.cnt++
		} else if ms < 0 {
			a.hasFail = true
		}
		if ms != 0 || loss > 0 {
			a.lossSum += loss
			a.lossCnt++
		}
	}
	resolveLat := func(a latAgg) (float64, float64) {
		var ms, loss float64
		if a.cnt > 0 {
			ms = round2Val(a.sum / float64(a.cnt))
		} else if a.hasFail {
			ms = -1
		}
		if a.lossCnt > 0 {
			loss = round2Val(a.lossSum / float64(a.lossCnt))
		}
		return ms, loss
	}
	for i, hm := range list {
		w := 1.0
		if i < len(weights) && weights[i] > 0 {
			w = weights[i]
		}
		totalW += w
		cpuWeighted += hm.CPUPct * w
		userWeighted += hm.CPUUser * w
		sysWeighted += hm.CPUSys * w
		iowaitWeighted += hm.CPUIOWait * w
		swapSum += hm.SwapPct
		load1 += hm.Load1
		load5 += hm.Load5
		load15 += hm.Load15
		memUsed += hm.MemUsedBytes
		memTotal += hm.MemTotalBytes
		diskUsed += hm.DiskUsedBytes
		diskTotal += hm.DiskTotalBytes
		netRx += hm.NetRxBps
		netTx += hm.NetTxBps
		netRxBytes += hm.NetRxBytes
		netTxB += hm.NetTxBytes
		netRxPPS += hm.NetRxPPS
		netTxPPS += hm.NetTxPPS
		addLat(&latCT, hm.LatencyCTMs, hm.LatencyCTLoss)
		addLat(&latCU, hm.LatencyCUMs, hm.LatencyCULoss)
		addLat(&latCM, hm.LatencyCMMs, hm.LatencyCMLoss)
		addLat(&latBGP, hm.LatencyBGPMs, hm.LatencyBGPLoss)
		diskR += hm.DiskReadBps
		diskW += hm.DiskWriteBps
		if hm.Timestamp > maxTS {
			maxTS = hm.Timestamp
		}
		if gran == "" {
			gran = hm.Granularity
		}
	}
	if totalW <= 0 {
		totalW = float64(len(list))
	}
	ctMs, ctLoss := resolveLat(latCT)
	cuMs, cuLoss := resolveLat(latCU)
	cmMs, cmLoss := resolveLat(latCM)
	bgpMs, bgpLoss := resolveLat(latBGP)
	out := store.HostMetric{
		NodeID:         clusterNodeID,
		Timestamp:      maxTS,
		Granularity:    gran,
		CPUPct:         round2Val(cpuWeighted / totalW),
		CPUUser:        round2Val(userWeighted / totalW),
		CPUSys:         round2Val(sysWeighted / totalW),
		CPUIOWait:      round2Val(iowaitWeighted / totalW),
		Load1:          round2Val(load1),
		Load5:          round2Val(load5),
		Load15:         round2Val(load15),
		MemUsedBytes:   memUsed,
		MemTotalBytes:  memTotal,
		SwapPct:        round2Val(swapSum / float64(len(list))),
		DiskUsedBytes:  diskUsed,
		DiskTotalBytes: diskTotal,
		NetRxBps:       round2Val(netRx),
		NetTxBps:       round2Val(netTx),
		NetRxBytes:     netRxBytes,
		NetTxBytes:     netTxB,
		NetRxPPS:       round2Val(netRxPPS),
		NetTxPPS:       round2Val(netTxPPS),
		LatencyCTMs:    ctMs,
		LatencyCUMs:    cuMs,
		LatencyCMMs:    cmMs,
		LatencyBGPMs:   bgpMs,
		LatencyCTLoss:  ctLoss,
		LatencyCULoss:  cuLoss,
		LatencyCMLoss:  cmLoss,
		LatencyBGPLoss: bgpLoss,
		DiskReadBps:    round2Val(diskR),
		DiskWriteBps:   round2Val(diskW),
	}
	if memTotal > 0 {
		out.MemPct = round2Val(float64(memUsed) / float64(memTotal) * 100.0)
	} else {
		var msum float64
		for _, hm := range list {
			msum += hm.MemPct
		}
		out.MemPct = round2Val(msum / float64(len(list)))
	}
	if diskTotal > 0 {
		out.DiskPct = round2Val(float64(diskUsed) / float64(diskTotal) * 100.0)
	} else {
		var dsum float64
		for _, hm := range list {
			dsum += hm.DiskPct
		}
		out.DiskPct = round2Val(dsum / float64(len(list)))
	}
	return out
}

// buildServerInventory builds the flat list of all physical/virtual servers across all visible clusters.
// Multi-node Swarm clusters expand into one server entry per Swarm node named "<clusterName>-<nodeHostname>".
func (s *Server) buildServerInventory(ctx context.Context, snap monitor.LiveSnapshot) []ServerMonitorItem {
	nodes, _ := s.store.ListNodes(ctx)
	nodes = store.FilterVisibleNodes(nodes)

	out := make([]ServerMonitorItem, 0, len(nodes))
	seenServerID := map[string]bool{}
	seenSwarmCluster := map[string]bool{}

	// First pass: emit all multi-node Swarm manager clusters (so each member gets "<clusterName>-<nodeName>").
	for _, n := range nodes {
		sw := s.getCachedSwarmInfo(n.ID)
		if sw == nil || sw.LocalNodeState != "active" || !sw.ControlAvailable || len(sw.SwarmNodes) <= 1 {
			continue
		}
		if sw.ClusterID != "" && seenSwarmCluster[sw.ClusterID] {
			continue
		}
		if sw.ClusterID != "" {
			seenSwarmCluster[sw.ClusterID] = true
		}
		agg := s.buildClusterAggregation(n, nodes, snap)
		for _, ms := range agg.MemberServers {
			if seenServerID[ms.ID] {
				continue
			}
			seenServerID[ms.ID] = true
			out = append(out, ms)
		}
	}

	// Second pass: emit remaining standalone or single-node servers not already covered by a Swarm cluster above.
	for _, n := range nodes {
		if seenServerID[n.ID] {
			continue
		}
		agg := s.buildClusterAggregation(n, nodes, snap)
		for _, ms := range agg.MemberServers {
			if seenServerID[ms.ID] {
				continue
			}
			seenServerID[ms.ID] = true
			out = append(out, ms)
		}
	}

	return out
}

// serverDisplayNameMap builds a map from telemetry nodeID (cluster nodeID or swarm__...) to display name.
func (s *Server) serverDisplayNameMap(ctx context.Context, snap monitor.LiveSnapshot) map[string]string {
	servers := s.buildServerInventory(ctx, snap)
	m := make(map[string]string, len(servers))
	for _, sv := range servers {
		m[sv.ID] = sv.DisplayName
	}
	return m
}

func agentStatusFromNode(status string) string {
	if status == "online" {
		return "online"
	}
	return "offline"
}

func pickFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func maxInt64Val(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func round2Val(v float64) float64 {
	return math.Round(v*100) / 100
}
