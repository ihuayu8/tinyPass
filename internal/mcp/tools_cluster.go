package mcp

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/netutil"
	"github.com/tinypass/tinypass/internal/store"
)

func (e *Engine) listClusterNodesData(ctx context.Context) ([]ClusterNodeSummary, error) {
	if e.bridge != nil {
		return e.bridge.ListClusterNodes(ctx)
	}
	nodes, err := e.store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	nodes = store.FilterVisibleNodes(nodes)
	var snapHosts map[string]store.HostMetric
	var snapContainers []store.ContainerMetric
	if e.monitor != nil {
		snap := e.monitor.Snapshot()
		snapHosts = snap.Hosts
		snapContainers = snap.Containers
	}
	allServices, _ := e.store.ListAllServices(ctx, "")
	svcTotals := map[string]int{}
	svcRunning := map[string]int{}
	for _, sv := range allServices {
		svcTotals[sv.NodeID]++
		if sv.Status == "running" {
			svcRunning[sv.NodeID]++
		}
	}

	out := make([]ClusterNodeSummary, 0, len(nodes))
	for _, n := range nodes {
		status := n.Status
		if e.hub != nil {
			if e.hub.IsNodeOnline(n.ID) {
				status = "online"
			} else if n.Mode == "remote" {
				status = "offline"
			}
		}
		var livePtr *store.HostMetric
		if hm, ok := snapHosts[n.ID]; ok {
			cp := hm
			livePtr = &cp
		}
		ctnTotal, ctnRunning := 0, 0
		for _, c := range snapContainers {
			if c.NodeID == n.ID {
				ctnTotal++
				if c.Status == "running" {
					ctnRunning++
				}
			}
		}
		swarmRole := "standalone"
		swarmActive := false
		if n.SystemInfo.SwarmRole != "" {
			swarmRole = n.SystemInfo.SwarmRole
			swarmActive = true
		}
		hostLabel := strings.TrimSpace(n.SystemInfo.Hostname)
		if hostLabel == "" {
			hostLabel = n.Name
		}
		member := ServerInventoryItem{
			ID:                n.ID,
			DisplayName:       n.Name,
			ClusterID:         n.ID,
			ClusterName:       n.Name,
			NodeName:          hostLabel,
			Mode:              n.Mode,
			SwarmNodeID:       n.SystemInfo.SwarmNodeID,
			SwarmRole:         n.SystemInfo.SwarmRole,
			Status:            status,
			AgentStatus:       status,
			AgentVersion:      n.AgentVersion,
			HostIP:            n.HostIP,
			PublicIP:          n.PublicIP(),
			PrivateIP:         n.SystemInfo.PrivateIP,
			SystemInfo:        n.SystemInfo,
			DockerAvailable:   n.DockerAvailable,
			LastSeenAt:        n.LastSeenAt,
			LiveMetrics:       livePtr,
			ContainerCount:    ctnTotal,
			RunningContainers: ctnRunning,
		}
		members := []ServerInventoryItem{member}
		if e.hub != nil {
			for _, sm := range e.hub.ListSwarmMembers(n.ID) {
				mStatus := "offline"
				if sm.Online {
					mStatus = "online"
				}
				var mLive *store.HostMetric
				if hm, ok := snapHosts[sm.MemberKey]; ok {
					cp := hm
					mLive = &cp
				}
				mCtn, mRun := 0, 0
				for _, c := range snapContainers {
					if c.NodeID == sm.MemberKey {
						mCtn++
						if c.Status == "running" {
							mRun++
						}
					}
				}
				hName := strings.TrimSpace(sm.Hostname)
				if hName == "" {
					hName = sm.SwarmNodeID
				}
				members = append(members, ServerInventoryItem{
					ID:                sm.MemberKey,
					DisplayName:       n.Name + "-" + hName,
					ClusterID:         n.ID,
					ClusterName:       n.Name,
					NodeName:          hName,
					Mode:              "swarm_member",
					IsSwarmCluster:    true,
					SwarmNodeID:       sm.SwarmNodeID,
					SwarmRole:         "worker",
					Status:            mStatus,
					AgentStatus:       mStatus,
					AgentVersion:      sm.AgentVersion,
					HostIP:            sm.HostIP,
					PublicIP:          sm.PublicIP,
					PrivateIP:         sm.SystemInfo.PrivateIP,
					SystemInfo:        sm.SystemInfo,
					DockerAvailable:   sm.DockerAvailable,
					LastSeenAt:        sm.LastSeenAt,
					LiveMetrics:       mLive,
					ContainerCount:    mCtn,
					RunningContainers: mRun,
				})
				ctnTotal += mCtn
				ctnRunning += mRun
			}
		}
		onlineMembers := 0
		totalCores := 0
		var totalMem uint64
		for _, m := range members {
			if m.Status == "online" {
				onlineMembers++
			}
			totalCores += m.SystemInfo.CPUCores
			totalMem += m.SystemInfo.MemTotalBytes
		}
		if totalCores == 0 {
			totalCores = n.SystemInfo.CPUCores
		}
		if totalMem == 0 {
			totalMem = n.SystemInfo.MemTotalBytes
		}
		out = append(out, ClusterNodeSummary{
			ID:                   n.ID,
			Name:                 n.Name,
			Mode:                 n.Mode,
			HostIP:               n.HostIP,
			PublicIP:             n.PublicIP(),
			PrivateIP:            n.SystemInfo.PrivateIP,
			Status:               status,
			DockerAvailable:      n.DockerAvailable,
			AgentVersion:         n.AgentVersion,
			TargetVersion:        e.version,
			Labels:               n.Labels,
			SystemInfo:           n.SystemInfo,
			LastSeenAt:           n.LastSeenAt,
			SwarmActive:          swarmActive || len(members) > 1,
			SwarmRole:            swarmRole,
			SwarmClusterID:       n.SystemInfo.SwarmClusterID,
			ClusterNodeCount:     len(members),
			ClusterOnlineNodes:   onlineMembers,
			ClusterCPUCores:      totalCores,
			ClusterMemTotalBytes: totalMem,
			ServiceCount:         svcTotals[n.ID],
			RunningServices:      svcRunning[n.ID],
			ContainerCount:       ctnTotal,
			RunningContainers:    ctnRunning,
			LiveMetrics:          livePtr,
			ClusterMembers:       members,
		})
	}
	return out, nil
}

func (e *Engine) listServerInventoryData(ctx context.Context) ([]ServerInventoryItem, error) {
	if e.bridge != nil {
		return e.bridge.ListServerInventory(ctx)
	}
	clusters, err := e.listClusterNodesData(ctx)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	out := make([]ServerInventoryItem, 0, len(clusters))
	for _, cl := range clusters {
		for _, m := range cl.ClusterMembers {
			if seen[m.ID] {
				continue
			}
			seen[m.ID] = true
			out = append(out, m)
		}
	}
	return out, nil
}

func (e *Engine) populateTaskDetails(ctx context.Context, sv *store.Service, tasks []docker.SwarmTask) {
	if sv == nil || len(tasks) == 0 {
		return
	}
	if e.bridge != nil {
		e.bridge.PopulateServiceTaskDetails(ctx, sv, tasks)
		return
	}
	names := map[string]string{}
	if e.hub != nil {
		for _, m := range e.hub.ListSwarmMembers(sv.NodeID) {
			if m.SwarmNodeID != "" && m.Hostname != "" {
				names[m.SwarmNodeID] = m.Hostname
			}
		}
	}
	for i := range tasks {
		t := &tasks[i]
		if sv.Type == "compose" {
			t.NodeName = sv.NodeName
		} else if name := names[t.NodeID]; name != "" {
			t.NodeName = name
		}
		if e.monitor != nil && t.ContainerID != "" {
			if ts := e.monitor.ContainerStartTime(t.ContainerID); ts != "" {
				t.StartedAt = ts
			}
		}
	}
}

func sanitizeSwarmClusterInfo(info *docker.SwarmClusterInfo) map[string]any {
	if info == nil {
		return nil
	}
	return map[string]any{
		"local_node_state":           info.LocalNodeState,
		"control_available":          info.ControlAvailable,
		"node_id":                    info.NodeID,
		"node_addr":                  info.NodeAddr,
		"cluster_id":                 info.ClusterID,
		"error":                      info.Error,
		"managers":                   info.Managers,
		"nodes_count":                info.NodesCount,
		"remote_managers":            info.RemoteManagers,
		"advertise_addr":             info.AdvertiseAddr,
		"public_advertise_addr":      info.PublicAdvertiseAddr,
		"private_advertise_addr":     info.PrivateAdvertiseAddr,
		"loopback_advertise_warning": info.LoopbackAdvertiseWarning,
		"join_tokens_configured":     info.WorkerToken != "" || info.ManagerToken != "",
		"swarm_nodes":                info.SwarmNodes,
	}
}

func (e *Engine) toolListClusterServers(ctx context.Context, _ *store.User, args map[string]any) (any, error) {
	servers, err := e.listServerInventoryData(ctx)
	if err != nil {
		return nil, err
	}
	clusterFilter := strings.TrimSpace(strArg(args, "cluster_id"))
	if clusterFilter == "" {
		clusterFilter = strings.TrimSpace(strArg(args, "node_id"))
	}
	if clusterFilter != "" {
		filtered := make([]ServerInventoryItem, 0, len(servers))
		for _, sv := range servers {
			if sv.ClusterID == clusterFilter || sv.ID == clusterFilter {
				filtered = append(filtered, sv)
			}
		}
		servers = filtered
	}
	onlineCount, totalCores, totalCtn, runningCtn := 0, 0, 0, 0
	var totalMem uint64
	for _, sv := range servers {
		if sv.Status == "online" {
			onlineCount++
		}
		totalCores += sv.SystemInfo.CPUCores
		totalMem += sv.SystemInfo.MemTotalBytes
		totalCtn += sv.ContainerCount
		runningCtn += sv.RunningContainers
	}
	return map[string]any{
		"servers": servers,
		"summary": map[string]any{
			"total":              len(servers),
			"online":             onlineCount,
			"offline":            len(servers) - onlineCount,
			"total_cores":        totalCores,
			"total_mem_bytes":    totalMem,
			"containers_total":   totalCtn,
			"containers_running": runningCtn,
		},
	}, nil
}

func (e *Engine) toolInspectSwarmCluster(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to inspect Swarm cluster topology")
	}
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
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

	var (
		info     *docker.SwarmClusterInfo
		agentErr string
	)
	if e.bridge != nil {
		info, agentErr, err = e.bridge.InspectSwarmCluster(ctx, nodeID, true)
		if err != nil {
			return nil, err
		}
	} else {
		if e.hub == nil {
			return nil, errors.New("hub unavailable")
		}
		iCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		info, err = e.hub.InspectNodeSwarm(iCtx, nodeID)
		if err != nil {
			return nil, err
		}
	}

	var memberAgents any = []any{}
	if e.hub != nil {
		memberAgents = e.hub.ListSwarmMembers(nodeID)
	}
	resp := map[string]any{
		"node_id":       node.ID,
		"node_name":     node.Name,
		"node_online":   e.hub != nil && e.hub.IsNodeOnline(node.ID),
		"public_ip":     node.PublicIP(),
		"private_ip":    node.SystemInfo.PrivateIP,
		"swarm":         sanitizeSwarmClusterInfo(info),
		"member_agents": memberAgents,
	}
	if agentErr != "" {
		resp["swarm_agent_error"] = agentErr
	}
	return resp, nil
}

func (e *Engine) toolPingNode(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to ping nodes")
	}
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	if nodeID == "" {
		return nil, errors.New("node_id is required")
	}
	node, err := e.store.GetNodeByID(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	if e.hub == nil {
		return nil, errors.New("hub unavailable")
	}
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rtt, err := e.hub.PingNode(pingCtx, nodeID)
	if err != nil {
		return map[string]any{
			"node_id":          node.ID,
			"node_name":        node.Name,
			"mode":             node.Mode,
			"online":           false,
			"docker_available": node.DockerAvailable,
			"agent_version":    node.AgentVersion,
			"error":            err.Error(),
		}, nil
	}
	return map[string]any{
		"node_id":          node.ID,
		"node_name":        node.Name,
		"mode":             node.Mode,
		"online":           true,
		"latency_ms":       rtt,
		"docker_available": node.DockerAvailable,
		"agent_version":    node.AgentVersion,
		"public_ip":        node.PublicIP(),
		"private_ip":       node.SystemInfo.PrivateIP,
	}, nil
}

func (e *Engine) toolUpdateSwarmNode(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to manage Swarm nodes")
	}
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	swarmNodeID := strings.TrimSpace(strArg(args, "swarm_node_id"))
	if nodeID == "" || swarmNodeID == "" {
		return nil, errors.New("node_id and swarm_node_id are required")
	}
	if _, err := e.store.GetNodeByID(ctx, nodeID); err != nil {
		return nil, err
	}
	if e.hub == nil {
		return nil, errors.New("hub unavailable")
	}

	role := strings.TrimSpace(strArg(args, "role"))
	availability := strings.TrimSpace(strArg(args, "availability"))
	updateLabels := boolArg(args, "update_labels", false)
	var labels map[string]string
	if rawLabels, ok := args["labels"].(map[string]any); ok {
		labels = make(map[string]string, len(rawLabels))
		for k, v := range rawLabels {
			if s, ok := v.(string); ok {
				labels[k] = s
			}
		}
		updateLabels = true
	}
	if role == "" && availability == "" && !updateLabels {
		return nil, errors.New("provide at least one of role, availability, or labels")
	}
	if (availability == "drain" || availability == "pause") && e.bridge != nil {
		affected, err := e.bridge.CheckStatefulNodeImpact(ctx, nodeID, swarmNodeID)
		if err != nil {
			return nil, err
		}
		if len(affected) > 0 {
			return nil, fmt.Errorf("stateful services require migration or recovery before maintenance: %s", strings.Join(affected, ", "))
		}
	}

	opCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	if err := e.hub.ExecuteNodeSwarmAction(opCtx, nodeID, docker.SwarmActionRequest{
		Action:       "update_node",
		SwarmNodeID:  swarmNodeID,
		Role:         role,
		Availability: availability,
		Labels:       labels,
		UpdateLabels: updateLabels,
	}); err != nil {
		return nil, err
	}

	var updatedSwarm any
	if e.bridge != nil {
		if info, _, ierr := e.bridge.InspectSwarmCluster(opCtx, nodeID, true); ierr == nil {
			updatedSwarm = sanitizeSwarmClusterInfo(info)
		}
	}
	return map[string]any{
		"status":        "updated",
		"node_id":       nodeID,
		"swarm_node_id": swarmNodeID,
		"role":          role,
		"availability":  availability,
		"swarm":         updatedSwarm,
	}, nil
}

func (e *Engine) toolRemoveSwarmNode(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to remove Swarm nodes")
	}
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	swarmNodeID := strings.TrimSpace(strArg(args, "swarm_node_id"))
	if nodeID == "" || swarmNodeID == "" {
		return nil, errors.New("node_id and swarm_node_id are required")
	}
	if _, err := e.store.GetNodeByID(ctx, nodeID); err != nil {
		return nil, err
	}
	if e.hub == nil {
		return nil, errors.New("hub unavailable")
	}
	if e.bridge != nil {
		affected, err := e.bridge.CheckStatefulNodeImpact(ctx, nodeID, swarmNodeID)
		if err != nil {
			return nil, err
		}
		if len(affected) > 0 {
			return nil, fmt.Errorf("stateful services require migration or recovery before node removal: %s", strings.Join(affected, ", "))
		}
	}
	force := boolArg(args, "force", false)
	opCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	if err := e.hub.ExecuteNodeSwarmAction(opCtx, nodeID, docker.SwarmActionRequest{
		Action:      "remove_node",
		SwarmNodeID: swarmNodeID,
		Force:       force,
	}); err != nil {
		return nil, err
	}
	var updatedSwarm any
	if e.bridge != nil {
		if info, _, ierr := e.bridge.InspectSwarmCluster(opCtx, nodeID, true); ierr == nil {
			updatedSwarm = sanitizeSwarmClusterInfo(info)
		}
	}
	return map[string]any{
		"status":        "removed",
		"node_id":       nodeID,
		"swarm_node_id": swarmNodeID,
		"force":         force,
		"swarm":         updatedSwarm,
	}, nil
}

func (e *Engine) toolUpdateNode(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to update nodes")
	}
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	if nodeID == "" {
		return nil, errors.New("node_id is required")
	}
	existing, err := e.store.GetNodeByID(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	name := existing.Name
	if v, ok := args["name"].(string); ok && strings.TrimSpace(v) != "" {
		name = strings.TrimSpace(v)
	}
	hostIP := existing.HostIP
	if v, ok := args["host_ip"].(string); ok {
		hostIP = strings.TrimSpace(v)
	}
	labels := existing.Labels
	if rawLabels, ok := args["labels"].([]any); ok {
		seen := map[string]bool{}
		clean := make([]string, 0, len(rawLabels))
		for _, item := range rawLabels {
			if s, ok := item.(string); ok {
				trimmed := strings.TrimSpace(s)
				if trimmed != "" && !seen[trimmed] {
					seen[trimmed] = true
					clean = append(clean, trimmed)
				}
			}
		}
		labels = clean
	}
	if err := e.store.UpdateNode(ctx, existing.ID, name, hostIP, labels); err != nil {
		return nil, err
	}
	updated, err := e.store.GetNodeByID(ctx, existing.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"status":  "updated",
		"node_id": updated.ID,
		"name":    updated.Name,
		"host_ip": updated.HostIP,
		"labels":  updated.Labels,
	}, nil
}

func (e *Engine) toolSyncSwarmAgents(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to sync Swarm member agents")
	}
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	if nodeID == "" {
		resolved, err := e.resolveDefaultSwarmNodeID(ctx)
		if err != nil {
			return nil, err
		}
		nodeID = resolved
	}
	if e.bridge == nil {
		return nil, errors.New("Swarm agent reconciliation is unavailable in standalone MCP mode")
	}
	force := boolArg(args, "force", true)
	info, err := e.bridge.SyncSwarmAgents(ctx, nodeID, force)
	if err != nil {
		return nil, err
	}
	var members any = []any{}
	if e.hub != nil {
		members = e.hub.ListSwarmMembers(nodeID)
	}
	return map[string]any{
		"status":        "synced",
		"node_id":       nodeID,
		"swarm":         sanitizeSwarmClusterInfo(info),
		"member_agents": members,
	}, nil
}

func (e *Engine) toolSyncNodeRoutes(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to sync node routes")
	}
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	if nodeID == "" {
		return nil, errors.New("node_id is required")
	}
	node, err := e.store.GetNodeByID(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	if e.hub == nil || !e.hub.IsNodeOnline(nodeID) {
		return nil, errors.New("node is offline")
	}
	retryPending := boolArg(args, "retry_pending_tls", false)
	syncCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := e.hub.SyncNodeRoutesWithTLSRetry(syncCtx, nodeID, nil, retryPending); err != nil {
		return nil, err
	}
	return map[string]any{
		"status":            "synced",
		"node_id":           node.ID,
		"node_name":         node.Name,
		"retry_pending_tls": retryPending,
	}, nil
}

func (e *Engine) toolPruneNode(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to prune Docker resources on a node")
	}
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	if nodeID == "" {
		return nil, errors.New("node_id is required")
	}
	node, err := e.store.GetNodeByID(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	if e.hub == nil || !e.hub.IsNodeOnline(nodeID) {
		return nil, errors.New("node is offline")
	}
	pruneCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	res, err := e.hub.PruneNode(pruneCtx, nodeID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"node_id":   node.ID,
		"node_name": node.Name,
		"result":    res,
	}, nil
}

func (e *Engine) toolListLiveContainers(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if e.monitor == nil {
		return map[string]any{"containers": []any{}, "total": 0}, nil
	}
	nodeFilter := strings.TrimSpace(strArg(args, "node_id"))
	serviceFilter := strings.TrimSpace(strArg(args, "service_id"))
	statusFilter := strings.ToLower(strings.TrimSpace(strArg(args, "status")))
	unhealthyOnly := boolArg(args, "unhealthy_only", false)
	managedOnly := boolArg(args, "managed_only", false)
	limit := intArg(args, "limit", 60)
	if limit <= 0 {
		limit = 60
	}
	if limit > 200 {
		limit = 200
	}

	snap := e.monitor.Snapshot()
	servers, _ := e.listServerInventoryData(ctx)
	serverNames := make(map[string]string, len(servers))
	allowedNodes := map[string]bool{}
	for _, sv := range servers {
		serverNames[sv.ID] = sv.DisplayName
		if nodeFilter != "" && (sv.ID == nodeFilter || sv.ClusterID == nodeFilter || sv.SwarmNodeID == nodeFilter) {
			allowedNodes[sv.ID] = true
		}
	}
	if nodeFilter != "" {
		allowedNodes[nodeFilter] = true
	}

	// Enforce project RBAC for non-admin users.
	allowedServices := map[string]bool{}
	serviceNames := map[string]string{}
	if !auth.IsAdmin(u) {
		projects, _ := e.store.ListProjectsForUser(ctx, u.ID, u.GlobalRole)
		projSet := map[string]bool{}
		for _, p := range projects {
			projSet[p.ID] = true
		}
		allSvcs, _ := e.store.ListAllServices(ctx, "")
		for _, sv := range allSvcs {
			if projSet[sv.ProjectID] {
				allowedServices[sv.ID] = true
				serviceNames[sv.ID] = sv.Name
			}
		}
	} else {
		allSvcs, _ := e.store.ListAllServices(ctx, "")
		for _, sv := range allSvcs {
			serviceNames[sv.ID] = sv.Name
		}
	}

	items := make([]map[string]any, 0, len(snap.Containers))
	for _, c := range snap.Containers {
		if nodeFilter != "" && !allowedNodes[c.NodeID] {
			continue
		}
		if serviceFilter != "" && c.ServiceID != serviceFilter {
			continue
		}
		if managedOnly && c.ServiceID == "" {
			continue
		}
		if !auth.IsAdmin(u) {
			if c.ServiceID == "" || !allowedServices[c.ServiceID] {
				continue
			}
		}
		if unhealthyOnly && c.Health != "unhealthy" && c.Status == "running" && c.RestartCount == 0 {
			continue
		}
		if statusFilter != "" {
			if statusFilter == "unhealthy" {
				if c.Health != "unhealthy" {
					continue
				}
			} else if !strings.EqualFold(c.Status, statusFilter) {
				continue
			}
		}
		srvName := serverNames[c.NodeID]
		if srvName == "" {
			srvName = c.NodeID
		}
		shortID := c.ContainerID
		if len(shortID) > 12 {
			shortID = shortID[:12]
		}
		items = append(items, map[string]any{
			"container_id":    shortID,
			"container_name":  strings.TrimPrefix(c.ContainerName, "/"),
			"server_id":       c.NodeID,
			"server_name":     srvName,
			"service_id":      c.ServiceID,
			"service_name":    serviceNames[c.ServiceID],
			"swarm_service":   c.SwarmService,
			"compose_project": c.ComposeProject,
			"image":           c.Image,
			"status":          c.Status,
			"health":          c.Health,
			"restart_count":   c.RestartCount,
			"cpu_pct":         c.CPUPct,
			"mem_mb":          round2(float64(c.MemBytes) / 1024 / 1024),
			"mem_limit_mb":    round2(float64(c.MemLimitBytes) / 1024 / 1024),
			"mem_pct":         c.MemPct,
			"net_rx_bps":      c.NetRxBps,
			"net_tx_bps":      c.NetTxBps,
			"pids":            c.PIDs,
			"started_at":      c.StartedAt,
		})
	}

	sort.SliceStable(items, func(i, j int) bool {
		// Prioritize unhealthy / non-running / high-restart containers when diagnosing, then CPU/RAM.
		ui := items[i]["health"] == "unhealthy"
		uj := items[j]["health"] == "unhealthy"
		if ui != uj {
			return ui
		}
		ri := items[i]["status"] == "running"
		rj := items[j]["status"] == "running"
		if ri != rj {
			return ri
		}
		ci, _ := items[i]["cpu_pct"].(float64)
		cj, _ := items[j]["cpu_pct"].(float64)
		if ci != cj {
			return ci > cj
		}
		mi, _ := items[i]["mem_mb"].(float64)
		mj, _ := items[j]["mem_mb"].(float64)
		return mi > mj
	})
	total := len(items)
	if len(items) > limit {
		items = items[:limit]
	}
	return map[string]any{
		"total":      total,
		"returned":   len(items),
		"containers": items,
	}, nil
}

func (e *Engine) resolveDefaultSwarmNodeID(ctx context.Context) (string, error) {
	clusters, err := e.listClusterNodesData(ctx)
	if err != nil {
		return "", err
	}
	var managers []ClusterNodeSummary
	for _, cl := range clusters {
		if cl.SwarmActive && cl.SwarmRole == "manager" {
			managers = append(managers, cl)
		}
	}
	if len(managers) == 1 {
		return managers[0].ID, nil
	}
	if len(managers) > 1 {
		names := make([]string, 0, len(managers))
		for _, m := range managers {
			names = append(names, fmt.Sprintf("%s (%s)", m.Name, m.ID))
		}
		return "", fmt.Errorf("multiple Swarm clusters found; please specify node_id: %s", strings.Join(names, ", "))
	}
	if len(clusters) == 1 {
		return clusters[0].ID, nil
	}
	return "", errors.New("node_id is required (no active Swarm manager node could be inferred)")
}

func nodeReachableIP(node *store.Node) string {
	if node == nil {
		return ""
	}
	if ip := netutil.ReachableIP(node.SystemInfo.PrivateIP); ip != "" {
		return ip
	}
	if ip := node.PublicIP(); ip != "" {
		return ip
	}
	return netutil.ReachableIP(node.HostIP)
}

func round2(v float64) float64 {
	if v >= 0 {
		return float64(int64(v*100+0.5)) / 100
	}
	return float64(int64(v*100-0.5)) / 100
}
