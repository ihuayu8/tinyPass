package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/monitor"
	"github.com/tinypass/tinypass/internal/store"
)

func parseRangeQuery(rng string) (int64, string, bool) {
	switch rng {
	case "15m":
		return 15 * 60, "1m", true
	case "1h", "":
		return 3600, "1m", true
	case "6h":
		return 6 * 3600, "5m", false
	case "24h":
		return 24 * 3600, "5m", false
	case "7d":
		return 7 * 24 * 3600, "1h", false
	case "30d":
		return 30 * 24 * 3600, "1h", false
	default:
		return 3600, "1m", true
	}
}

// ---- Overview Dashboard ----

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := auth.UserFromContext(ctx)

	nodes, _ := s.store.ListNodes(ctx)
	nodes = store.FilterVisibleNodes(nodes)
	visibleNodeIDs := make(map[string]struct{}, len(nodes))
	for _, n := range nodes {
		visibleNodeIDs[n.ID] = struct{}{}
	}
	projects, _ := s.store.ListProjectsForUser(ctx, u.ID, u.GlobalRole)
	services, _ := s.store.ListAllServices(ctx, "")
	deployments, _ := s.store.ListDeployments(ctx, "", 8)
	alerts, _ := s.store.ListAlertEvents(ctx, 8)
	snap := s.monitor.Snapshot()

	filteredHosts := make(map[string]store.HostMetric, len(snap.Hosts))
	for nid, hm := range snap.Hosts {
		if _, ok := visibleNodeIDs[nid]; ok {
			filteredHosts[nid] = hm
			continue
		}
		if cid, _, ok := parseOverviewSwarmMemberKey(nid); ok {
			if _, vis := visibleNodeIDs[cid]; vis {
				filteredHosts[nid] = hm
			}
		}
	}
	snap.Hosts = filteredHosts

	var onlineNodes int
	for _, n := range nodes {
		if n.Status == "online" {
			onlineNodes++
		}
	}

	var runningServices, visibleServices int
	for _, sv := range services {
		if !s.auth.CanReadProject(ctx, u, sv.ProjectID) {
			continue
		}
		visibleServices++
		if sv.Status == "running" {
			runningServices++
		}
	}

	var totalContainers, runningContainers int
	for _, c := range snap.Containers {
		totalContainers++
		if c.Status == "running" {
			runningContainers++
		}
	}

	var avgCPU, avgMem, avgDisk float64
	if len(snap.Hosts) > 0 {
		for _, h := range snap.Hosts {
			avgCPU += h.CPUPct
			avgMem += h.MemPct
			avgDisk += h.DiskPct
		}
		n := float64(len(snap.Hosts))
		avgCPU /= n
		avgMem /= n
		avgDisk /= n
	}

	var totalRPS, p95Sum float64
	var totalReq, total5xx int64
	for _, a := range snap.Apps {
		totalRPS += a.RPS
		totalReq += a.ReqCount
		total5xx += a.Status5xx
		p95Sum += a.LatencyP95Ms
	}
	var errRate, avgP95 float64
	if totalReq > 0 {
		errRate = float64(total5xx) / float64(totalReq) * 100
	}
	if len(snap.Apps) > 0 {
		avgP95 = p95Sum / float64(len(snap.Apps))
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"nodes_total":        len(nodes),
		"nodes_online":       onlineNodes,
		"projects_total":     len(projects),
		"services_total":     visibleServices,
		"services_running":   runningServices,
		"containers_total":   totalContainers,
		"containers_running": runningContainers,
		"fleet_cpu_pct":      round1(avgCPU),
		"fleet_mem_pct":      round1(avgMem),
		"fleet_disk_pct":     round1(avgDisk),
		"global_rps":         round1(totalRPS),
		"global_err_rate":    round1(errRate),
		"global_p95_ms":      round1(avgP95),
		"recent_deployments": deployments,
		"recent_alerts":      alerts,
		"live":               snap,
	})
}

func round1(v float64) float64 {
	return float64(int64(v*10+0.5)) / 10
}

func parseOverviewSwarmMemberKey(id string) (string, string, bool) {
	if !strings.HasPrefix(id, "swarm__") {
		return "", "", false
	}
	rest := strings.TrimPrefix(id, "swarm__")
	parts := strings.SplitN(rest, "__", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// ---- 3-Tier Monitoring Endpoints ----

func (s *Server) handleMonitoringLive(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.monitor.Snapshot())
}

func (s *Server) handleMonitoringStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	sendSnap := func(snap any) {
		raw, _ := json.Marshal(snap)
		_, _ = fmt.Fprintf(w, "event: metrics\ndata: %s\n\n", raw)
		flusher.Flush()
	}

	sendSnap(s.monitor.Snapshot())
	ch, cancel := s.monitor.Subscribe()
	defer cancel()

	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case snap := <-ch:
			sendSnap(snap)
		case <-ping.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) querySingleHostSeries(ctx context.Context, nodeID string, durSec int64, gran string, preferLive bool, now int64) []store.HostMetric {
	from := now - durSec
	var points []store.HostMetric
	if preferLive {
		points = s.monitor.LiveHostSeries(nodeID, from)
	}
	if len(points) < 2 {
		dbPts, err := s.store.QueryHostMetrics(ctx, nodeID, gran, from, now)
		if err == nil && len(dbPts) > len(points) {
			points = dbPts
		}
		if len(points) < 2 && gran != "1m" {
			if fb, err := s.store.QueryHostMetrics(ctx, nodeID, "1m", from, now); err == nil && len(fb) > len(points) {
				points = fb
			}
		}
		if len(points) < 2 && !preferLive {
			if live := s.monitor.LiveHostSeries(nodeID, from); len(live) > len(points) {
				points = live
			}
		}
	}
	if points == nil {
		points = []store.HostMetric{}
	}
	return points
}

// aggregateClusterHostSeries merges host time-series across multiple nodes in the same cluster.
// Points within the same bucket window (5s for live, 60s/300s/3600s for persisted) are combined.
func aggregateClusterHostSeries(clusterNodeID string, memberSeries map[string][]store.HostMetric, weights map[string]float64, bucketSec int64) []store.HostMetric {
	if bucketSec <= 0 {
		bucketSec = 5
	}
	type bucketEntry struct {
		hm store.HostMetric
		w  float64
	}
	byBucket := make(map[int64]map[string]bucketEntry)
	for tid, pts := range memberSeries {
		w := weights[tid]
		if w <= 0 {
			w = 1
		}
		for _, pt := range pts {
			b := (pt.Timestamp / bucketSec) * bucketSec
			if byBucket[b] == nil {
				byBucket[b] = make(map[string]bucketEntry)
			}
			// Keep latest sample per member within the same bucket.
			byBucket[b][tid] = bucketEntry{hm: pt, w: w}
		}
	}
	if len(byBucket) == 0 {
		return []store.HostMetric{}
	}
	buckets := make([]int64, 0, len(byBucket))
	for b := range byBucket {
		buckets = append(buckets, b)
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i] < buckets[j] })

	out := make([]store.HostMetric, 0, len(buckets))
	for _, b := range buckets {
		m := byBucket[b]
		list := make([]store.HostMetric, 0, len(m))
		ws := make([]float64, 0, len(m))
		for _, entry := range m {
			list = append(list, entry.hm)
			ws = append(ws, entry.w)
		}
		merged := mergeHostMetricsPoint(clusterNodeID, list, ws)
		merged.Timestamp = b
		out = append(out, merged)
	}
	return out
}

func (s *Server) handleHostMetrics(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeId")
	scope := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("scope")))
	durSec, gran, preferLive := parseRangeQuery(r.URL.Query().Get("range"))
	now := time.Now().Unix()

	var points []store.HostMetric
	if scope == "cluster" {
		if node, err := s.store.GetNodeByID(r.Context(), nodeID); err == nil && node != nil {
			allNodes, _ := s.store.ListNodes(r.Context())
			allNodes = store.FilterVisibleNodes(allNodes)
			agg := s.buildClusterAggregation(*node, allNodes, s.monitor.Snapshot())
			if len(agg.TelemetryIDs) > 1 {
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
					pts := s.querySingleHostSeries(r.Context(), tid, durSec, gran, preferLive, now)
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
				points = aggregateClusterHostSeries(nodeID, seriesMap, weights, bucketSec)
			}
		}
	}
	if points == nil {
		points = s.querySingleHostSeries(r.Context(), nodeID, durSec, gran, preferLive, now)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id": nodeID,
		"scope":   scope,
		"points":  points,
	})
}

func (s *Server) handleContainerMetrics(w http.ResponseWriter, r *http.Request) {
	nodeID := r.URL.Query().Get("node_id")
	scope := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("scope")))
	serviceID := r.URL.Query().Get("service_id")
	containerID := r.URL.Query().Get("container_id")
	durSec, gran, preferLive := parseRangeQuery(r.URL.Query().Get("range"))
	now := time.Now().Unix()
	from := now - durSec

	snap := s.monitor.Snapshot()
	allowedNodes := map[string]bool{}
	if nodeID != "" {
		allowedNodes[nodeID] = true
		if scope == "cluster" {
			if node, err := s.store.GetNodeByID(r.Context(), nodeID); err == nil && node != nil {
				allNodes, _ := s.store.ListNodes(r.Context())
				allNodes = store.FilterVisibleNodes(allNodes)
				agg := s.buildClusterAggregation(*node, allNodes, snap)
				for _, tid := range agg.TelemetryIDs {
					allowedNodes[tid] = true
				}
			}
		}
	}

	containers := make([]store.ContainerMetric, 0)
	for _, c := range snap.Containers {
		if nodeID != "" && !allowedNodes[c.NodeID] {
			continue
		}
		if serviceID != "" && c.ServiceID != serviceID {
			continue
		}
		containers = append(containers, c)
	}
	// Ensure running containers are ranked ahead of stopped/exited historical task containers.
	sort.SliceStable(containers, func(i, j int) bool {
		ri := containers[i].Status == "running"
		rj := containers[j].Status == "running"
		if ri != rj {
			return ri
		}
		if containers[i].CPUPct != containers[j].CPUPct {
			return containers[i].CPUPct > containers[j].CPUPct
		}
		return containers[i].MemBytes > containers[j].MemBytes
	})

	var series []store.ContainerMetric
	if serviceID != "" || containerID != "" {
		if preferLive {
			series = s.monitor.LiveContainerSeries(serviceID, containerID, from)
		}
		if len(series) < 2 {
			if dbPts, err := s.store.QueryContainerMetrics(r.Context(), serviceID, containerID, gran, from, now); err == nil {
				if serviceID != "" && containerID == "" {
					dbPts = monitor.AggregateServiceContainerSeries(dbPts)
				}
				if len(dbPts) > len(series) {
					series = dbPts
				}
			}
			if len(series) < 2 && gran != "1m" {
				if fb, err := s.store.QueryContainerMetrics(r.Context(), serviceID, containerID, "1m", from, now); err == nil {
					if serviceID != "" && containerID == "" {
						fb = monitor.AggregateServiceContainerSeries(fb)
					}
					if len(fb) > len(series) {
						series = fb
					}
				}
			}
			if len(series) < 2 && !preferLive {
				if live := s.monitor.LiveContainerSeries(serviceID, containerID, from); len(live) > len(series) {
					series = live
				}
			}
		}
		if len(series) == 0 && len(containers) > 0 && serviceID != "" && containerID == "" {
			series = monitor.AggregateServiceContainerSeries(containers)
		}
	}
	if series == nil {
		series = []store.ContainerMetric{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"containers": containers,
		"series":     series,
		"server_names": s.serverDisplayNameMap(r.Context(), snap),
	})
}

// ---- Individual Server Monitoring (List + Detail, including Swarm member nodes) ----

func (s *Server) handleListMonitorServers(w http.ResponseWriter, r *http.Request) {
	snap := s.monitor.Snapshot()
	servers := s.buildServerInventory(r.Context(), snap)

	var (
		onlineCount int
		totalCores  int
		totalMem    uint64
		usedMem     uint64
		totalDisk   uint64
		usedDisk    uint64
		cpuWeighted float64
		cpuWeights  float64
		netRxSum    float64
		netTxSum    float64
		totalCtn    int
		runningCtn  int
	)
	for _, sv := range servers {
		if sv.Status == "online" {
			onlineCount++
		}
		totalCores += sv.SystemInfo.CPUCores
		totalMem += sv.SystemInfo.MemTotalBytes
		totalCtn += sv.ContainerCount
		runningCtn += sv.RunningContainers
		if sv.LiveMetrics != nil {
			w := float64(sv.SystemInfo.CPUCores)
			if w <= 0 {
				w = 1
			}
			cpuWeighted += sv.LiveMetrics.CPUPct * w
			cpuWeights += w
			usedMem += sv.LiveMetrics.MemUsedBytes
			if sv.LiveMetrics.MemTotalBytes > 0 && sv.SystemInfo.MemTotalBytes == 0 {
				totalMem += sv.LiveMetrics.MemTotalBytes
			}
			usedDisk += sv.LiveMetrics.DiskUsedBytes
			totalDisk += sv.LiveMetrics.DiskTotalBytes
			netRxSum += sv.LiveMetrics.NetRxBps
			netTxSum += sv.LiveMetrics.NetTxBps
		}
	}
	var avgCPU, avgMem, avgDisk float64
	if cpuWeights > 0 {
		avgCPU = round1(cpuWeighted / cpuWeights)
	}
	if totalMem > 0 {
		avgMem = round1(float64(usedMem) / float64(totalMem) * 100)
	}
	if totalDisk > 0 {
		avgDisk = round1(float64(usedDisk) / float64(totalDisk) * 100)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"servers": servers,
		"summary": map[string]any{
			"total":              len(servers),
			"online":             onlineCount,
			"total_cores":        totalCores,
			"total_mem_bytes":    totalMem,
			"used_mem_bytes":     usedMem,
			"total_disk_bytes":   totalDisk,
			"used_disk_bytes":    usedDisk,
			"avg_cpu_pct":        avgCPU,
			"avg_mem_pct":        avgMem,
			"avg_disk_pct":       avgDisk,
			"total_net_rx_bps":   round2Val(netRxSum),
			"total_net_tx_bps":   round2Val(netTxSum),
			"containers_total":   totalCtn,
			"containers_running": runningCtn,
		},
	})
}

func (s *Server) handleGetMonitorServer(w http.ResponseWriter, r *http.Request) {
	serverID := chi.URLParam(r, "serverId")
	durSec, gran, preferLive := parseRangeQuery(r.URL.Query().Get("range"))
	now := time.Now().Unix()
	snap := s.monitor.Snapshot()

	servers := s.buildServerInventory(r.Context(), snap)
	var target *ServerMonitorItem
	for i := range servers {
		if servers[i].ID == serverID {
			cp := servers[i]
			target = &cp
			break
		}
	}
	if target == nil {
		writeErr(w, http.StatusNotFound, "server not found")
		return
	}

	points := s.querySingleHostSeries(r.Context(), serverID, durSec, gran, preferLive, now)
	containers := make([]store.ContainerMetric, 0)
	for _, c := range snap.Containers {
		if c.NodeID == serverID {
			containers = append(containers, c)
		}
	}
	sort.SliceStable(containers, func(i, j int) bool {
		ri := containers[i].Status == "running"
		rj := containers[j].Status == "running"
		if ri != rj {
			return ri
		}
		if containers[i].CPUPct != containers[j].CPUPct {
			return containers[i].CPUPct > containers[j].CPUPct
		}
		return containers[i].MemBytes > containers[j].MemBytes
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"server":     target,
		"points":     points,
		"containers": containers,
	})
}

// ---- Service Monitoring (grouped by Service with expandable per-container breakdown) ----

type ServiceContainerItem struct {
	store.ContainerMetric
	ServerID   string `json:"server_id"`
	ServerName string `json:"server_name"`
}

type ServiceMonitorGroup struct {
	Key               string                 `json:"key"`
	ServiceID         string                 `json:"service_id,omitempty"`
	ServiceName       string                 `json:"service_name"`
	ProjectID         string                 `json:"project_id,omitempty"`
	ProjectName       string                 `json:"project_name,omitempty"`
	NodeID            string                 `json:"node_id,omitempty"`
	NodeName          string                 `json:"node_name,omitempty"`
	Managed           bool                   `json:"managed"`
	ServiceType       string                 `json:"service_type"` // app | compose | database | swarm | system | standalone
	Image             string                 `json:"image,omitempty"`
	Status            string                 `json:"status"` // running | partial | stopped | error | idle
	DesiredReplicas   int                    `json:"desired_replicas"`
	RunningContainers int                    `json:"running_containers"`
	TotalContainers   int                    `json:"total_containers"`
	CPUPct            float64                `json:"cpu_pct"`
	MemBytes          uint64                 `json:"mem_bytes"`
	MemLimitBytes     uint64                 `json:"mem_limit_bytes"`
	MemPct            float64                `json:"mem_pct"`
	NetRxBps          float64                `json:"net_rx_bps"`
	NetTxBps          float64                `json:"net_tx_bps"`
	BlockReadBps      float64                `json:"block_read_bps"`
	BlockWriteBps     float64                `json:"block_write_bps"`
	PIDs              uint64                 `json:"pids"`
	RestartCount      int                    `json:"restart_count"`
	Containers        []ServiceContainerItem `json:"containers"`
}

func (s *Server) handleServiceMonitoring(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	clusterFilter := strings.TrimSpace(r.URL.Query().Get("node_id"))
	writeJSON(w, http.StatusOK, s.buildServiceMonitoringSummary(r.Context(), u, clusterFilter))
}

func (s *Server) buildServiceMonitoringSummary(ctx context.Context, u *store.User, clusterFilter string) map[string]any {
	snap := s.monitor.Snapshot()
	serverNames := s.serverDisplayNameMap(ctx, snap)

	nodes, _ := s.store.ListNodes(ctx)
	nodes = store.FilterVisibleNodes(nodes)
	nodeNameByID := make(map[string]string, len(nodes))
	for _, n := range nodes {
		nodeNameByID[n.ID] = n.Name
	}

	// Build allowed telemetry IDs when filtering by cluster node_id.
	var allowedTel map[string]bool
	if clusterFilter != "" && clusterFilter != "all" && clusterFilter != "__all__" {
		allowedTel = map[string]bool{clusterFilter: true}
		for _, n := range nodes {
			if n.ID == clusterFilter {
				agg := s.buildClusterAggregation(n, nodes, snap)
				for _, tid := range agg.TelemetryIDs {
					allowedTel[tid] = true
				}
				break
			}
		}
	}

	projects, _ := s.store.ListProjectsForUser(ctx, u.ID, u.GlobalRole)
	projNameByID := make(map[string]string, len(projects))
	for _, p := range projects {
		projNameByID[p.ID] = p.Name
	}

	allServices, _ := s.store.ListAllServices(ctx, "")
	groups := make(map[string]*ServiceMonitorGroup, len(allServices))
	svcByID := make(map[string]store.Service, len(allServices))

	for _, sv := range allServices {
		if !s.auth.CanReadProject(ctx, u, sv.ProjectID) {
			continue
		}
		if allowedTel != nil && !allowedTel[sv.NodeID] {
			continue
		}
		svcByID[sv.ID] = sv
		svcType := sv.Type
		if sv.DBEngine != "" {
			svcType = "database"
		}
		desired := sv.Replicas
		if desired <= 0 {
			desired = 1
		}
		groups[sv.ID] = &ServiceMonitorGroup{
			Key:             sv.ID,
			ServiceID:       sv.ID,
			ServiceName:     sv.Name,
			ProjectID:       sv.ProjectID,
			ProjectName:     projNameByID[sv.ProjectID],
			NodeID:          sv.NodeID,
			NodeName:        nodeNameByID[sv.NodeID],
			Managed:         true,
			ServiceType:     svcType,
			Image:           sv.Image,
			Status:          sv.Status,
			DesiredReplicas: desired,
			Containers:      []ServiceContainerItem{},
		}
	}

	// Attach all live containers into their owning managed service or unmanaged group.
	for _, c := range snap.Containers {
		if allowedTel != nil && !allowedTel[c.NodeID] {
			continue
		}
		srvName := serverNames[c.NodeID]
		if srvName == "" {
			srvName = nodeNameByID[c.NodeID]
			if srvName == "" {
				srvName = c.NodeID
			}
		}
		item := ServiceContainerItem{
			ContainerMetric: c,
			ServerID:        c.NodeID,
			ServerName:      srvName,
		}

		var grp *ServiceMonitorGroup
		if c.ServiceID != "" {
			if existing, ok := groups[c.ServiceID]; ok {
				grp = existing
			} else if _, known := svcByID[c.ServiceID]; !known && !auth.IsAdmin(u) {
				// Hide containers of managed services the non-admin user cannot access.
				continue
			}
		}
		if grp == nil {
			// Group unmanaged/system containers cleanly by Swarm service, Compose project, or standalone container.
			var key, name, typ string
			switch {
			case c.SwarmService != "":
				key = "unmanaged:swarm:" + c.SwarmService
				name = c.SwarmService
				typ = "swarm"
			case c.ComposeProject != "":
				key = "unmanaged:compose:" + c.NodeID + ":" + c.ComposeProject
				name = c.ComposeProject
				typ = "compose"
			default:
				clean := strings.TrimPrefix(strings.TrimSpace(c.ContainerName), "/")
				if clean == "" && len(c.ContainerID) >= 12 {
					clean = c.ContainerID[:12]
				}
				key = "unmanaged:container:" + c.NodeID + ":" + c.ContainerID
				name = clean
				typ = "standalone"
				if clean == "tinypass" || clean == "tinypass-agent" || strings.HasPrefix(clean, "tinypass-node-agent") {
					typ = "system"
				}
			}
			if existing, ok := groups[key]; ok {
				grp = existing
			} else {
				grp = &ServiceMonitorGroup{
					Key:         key,
					ServiceName: name,
					NodeID:      c.NodeID,
					NodeName:    srvName,
					Managed:     false,
					ServiceType: typ,
					Image:       c.Image,
					Status:      c.Status,
					Containers:  []ServiceContainerItem{},
				}
				groups[key] = grp
			}
		}

		grp.Containers = append(grp.Containers, item)
		grp.TotalContainers++
		if c.Status == "running" {
			grp.RunningContainers++
			grp.CPUPct += c.CPUPct
			grp.MemBytes += c.MemBytes
			grp.MemLimitBytes += c.MemLimitBytes
			grp.NetRxBps += c.NetRxBps
			grp.NetTxBps += c.NetTxBps
			grp.BlockReadBps += c.BlockReadBps
			grp.BlockWriteBps += c.BlockWriteBps
			grp.PIDs += c.PIDs
		}
		grp.RestartCount += c.RestartCount
		if grp.Image == "" {
			grp.Image = c.Image
		}
	}

	out := make([]ServiceMonitorGroup, 0, len(groups))
	var (
		runningServices int
		totalContainers int
		runningCtns     int
		totalCPU        float64
		totalMem        uint64
		totalNetRx      float64
		totalNetTx      float64
	)

	for _, g := range groups {
		g.CPUPct = round2Val(g.CPUPct)
		g.NetRxBps = round2Val(g.NetRxBps)
		g.NetTxBps = round2Val(g.NetTxBps)
		g.BlockReadBps = round2Val(g.BlockReadBps)
		g.BlockWriteBps = round2Val(g.BlockWriteBps)
		if g.MemLimitBytes > 0 {
			g.MemPct = round2Val(float64(g.MemBytes) / float64(g.MemLimitBytes) * 100.0)
		}
		if g.RunningContainers > 0 {
			if g.TotalContainers > g.RunningContainers && g.Managed && g.RunningContainers < g.DesiredReplicas {
				g.Status = "partial"
			} else {
				g.Status = "running"
			}
		} else if !g.Managed {
			g.Status = "stopped"
		}

		sort.SliceStable(g.Containers, func(i, j int) bool {
			ri := g.Containers[i].Status == "running"
			rj := g.Containers[j].Status == "running"
			if ri != rj {
				return ri
			}
			if g.Containers[i].CPUPct != g.Containers[j].CPUPct {
				return g.Containers[i].CPUPct > g.Containers[j].CPUPct
			}
			return g.Containers[i].MemBytes > g.Containers[j].MemBytes
		})

		if g.Status == "running" || g.Status == "partial" {
			runningServices++
		}
		totalContainers += g.TotalContainers
		runningCtns += g.RunningContainers
		totalCPU += g.CPUPct
		totalMem += g.MemBytes
		totalNetRx += g.NetRxBps
		totalNetTx += g.NetTxBps

		out = append(out, *g)
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Managed != out[j].Managed {
			return out[i].Managed
		}
		ri := out[i].RunningContainers > 0
		rj := out[j].RunningContainers > 0
		if ri != rj {
			return ri
		}
		if out[i].CPUPct != out[j].CPUPct {
			return out[i].CPUPct > out[j].CPUPct
		}
		if out[i].MemBytes != out[j].MemBytes {
			return out[i].MemBytes > out[j].MemBytes
		}
		return out[i].ServiceName < out[j].ServiceName
	})

	return map[string]any{
		"services": out,
		"summary": map[string]any{
			"services_total":     len(out),
			"services_running":   runningServices,
			"containers_total":   totalContainers,
			"containers_running": runningCtns,
			"total_cpu_pct":      round2Val(totalCPU),
			"total_mem_bytes":    totalMem,
			"total_net_rx_bps":   round2Val(totalNetRx),
			"total_net_tx_bps":   round2Val(totalNetTx),
		},
	}
}

// ---- Control Plane Self-Performance + Built-in Proxy L7 Monitoring ----

func (s *Server) handleControlPlaneMonitoring(w http.ResponseWriter, r *http.Request) {
	durSec, gran, preferLive := parseRangeQuery(r.URL.Query().Get("range"))
	now := time.Now().Unix()
	from := now - durSec

	cp := s.monitor.ControlPlane()
	var (
		info       monitor.ControlPlaneInfo
		current    *monitor.ControlPlaneMetric
		cpSeries   []monitor.ControlPlaneMetric
		apiSamples []monitor.ControlPlaneSample
	)
	if cp != nil {
		info = cp.Info()
		current = cp.Latest()
		if current == nil {
			pt := cp.Collect(time.Now())
			current = &pt
		}
		cpSeries = cp.Series(from)
		apiSamples = cp.RecentSamples(30)
	}
	if cpSeries == nil {
		cpSeries = []monitor.ControlPlaneMetric{}
	}
	if apiSamples == nil {
		apiSamples = []monitor.ControlPlaneSample{}
	}

	// Include built-in Go reverse proxy L7 metrics alongside tinyPass control-plane self-metrics.
	var appSeries []store.AppMetric
	if preferLive {
		appSeries = s.monitor.LiveAppSeries("", from)
	}
	if len(appSeries) < 2 {
		if dbPts, err := s.store.QueryAppMetrics(r.Context(), "", gran, from, now); err == nil && len(dbPts) > len(appSeries) {
			appSeries = dbPts
		}
		if len(appSeries) < 2 && gran != "1m" {
			if fb, err := s.store.QueryAppMetrics(r.Context(), "", "1m", from, now); err == nil && len(fb) > len(appSeries) {
				appSeries = fb
			}
		}
		if len(appSeries) < 2 && !preferLive {
			if live := s.monitor.LiveAppSeries("", from); len(live) > len(appSeries) {
				appSeries = live
			}
		}
	}
	if appSeries == nil {
		appSeries = []store.AppMetric{}
	}
	uptime, _ := s.store.QueryUptimeChecks(r.Context(), "", 60)
	if uptime == nil {
		uptime = []store.UptimeCheck{}
	}
	samples := s.monitor.RecentSamples("", 50)
	if samples == nil {
		samples = []store.RequestSample{}
	}
	domains, _ := s.store.ListDomainsByNode(r.Context(), "")
	if domains == nil {
		domains = []store.Domain{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"info":        info,
		"current":     current,
		"series":      cpSeries,
		"api_samples": apiSamples,
		"proxy": map[string]any{
			"series":  appSeries,
			"uptime":  uptime,
			"samples": samples,
			"domains": domains,
		},
	})
}

func (s *Server) handleAppMetrics(w http.ResponseWriter, r *http.Request) {
	serviceID := r.URL.Query().Get("service_id")
	durSec, gran, preferLive := parseRangeQuery(r.URL.Query().Get("range"))
	now := time.Now().Unix()
	from := now - durSec

	var series []store.AppMetric
	if preferLive {
		series = s.monitor.LiveAppSeries(serviceID, from)
	}
	if len(series) < 2 {
		if dbPts, err := s.store.QueryAppMetrics(r.Context(), serviceID, gran, from, now); err == nil && len(dbPts) > len(series) {
			series = dbPts
		}
		if len(series) < 2 && gran != "1m" {
			if fb, err := s.store.QueryAppMetrics(r.Context(), serviceID, "1m", from, now); err == nil && len(fb) > len(series) {
				series = fb
			}
		}
		if len(series) < 2 && !preferLive {
			if live := s.monitor.LiveAppSeries(serviceID, from); len(live) > len(series) {
				series = live
			}
		}
	}
	if series == nil {
		series = []store.AppMetric{}
	}

	uptime, _ := s.store.QueryUptimeChecks(r.Context(), serviceID, 60)
	if uptime == nil {
		uptime = []store.UptimeCheck{}
	}
	samples := s.monitor.RecentSamples(serviceID, 50)
	if samples == nil {
		samples = []store.RequestSample{}
	}
	domains, _ := s.store.ListDomainsByNode(r.Context(), "")
	if serviceID != "" {
		domains, _ = s.store.ListDomainsByService(r.Context(), serviceID)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"series":  series,
		"uptime":  uptime,
		"samples": samples,
		"domains": domains,
	})
}

// ---- Live Logs (SSE) ----

func (s *Server) handleStreamDeploymentLogs(w http.ResponseWriter, r *http.Request) {
	depID := chi.URLParam(r, "id")
	dep, err := s.store.GetDeploymentByID(r.Context(), depID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "deployment not found")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	history, ch, cancel := s.queue.SubscribeLogs(depID)
	defer cancel()

	for _, line := range history {
		raw, _ := json.Marshal(map[string]string{"line": line})
		_, _ = fmt.Fprintf(w, "event: log\ndata: %s\n\n", raw)
	}
	flusher.Flush()

	if dep.Status == "success" || dep.Status == "failed" || dep.Status == "cancelled" {
		raw, _ := json.Marshal(map[string]string{"status": dep.Status})
		_, _ = fmt.Fprintf(w, "event: done\ndata: %s\n\n", raw)
		flusher.Flush()
		return
	}

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case line := <-ch:
			raw, _ := json.Marshal(map[string]string{"line": line})
			_, _ = fmt.Fprintf(w, "event: log\ndata: %s\n\n", raw)
			flusher.Flush()
		case <-ticker.C:
			cur, err := s.store.GetDeploymentByID(r.Context(), depID)
			if err == nil && (cur.Status == "success" || cur.Status == "failed" || cur.Status == "cancelled") {
				raw, _ := json.Marshal(map[string]string{"status": cur.Status})
				_, _ = fmt.Fprintf(w, "event: done\ndata: %s\n\n", raw)
				flusher.Flush()
				return
			}
		}
	}
}

// ---- Alerts ----

func (s *Server) handleListAlertRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.store.ListAlertRules(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rules)
}

func (s *Server) handleCreateAlertRule(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req store.AlertRule
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Name == "" || req.Scope == "" || req.MetricType == "" {
		writeErr(w, http.StatusBadRequest, "name, scope, and metric_type are required")
		return
	}
	if req.TargetID == "" {
		req.TargetID = "*"
	}
	req.Enabled = true
	if err := s.store.CreateAlertRule(r.Context(), &req); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "alert_rule.create", "alert_rule", req.ID, map[string]any{"name": req.Name, "scope": req.Scope})
	writeJSON(w, http.StatusCreated, req)
}

func (s *Server) handleToggleAlertRule(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req struct {
		Name        *string  `json:"name"`
		Scope       *string  `json:"scope"`
		TargetID    *string  `json:"target_id"`
		MetricType  *string  `json:"metric_type"`
		Operator    *string  `json:"operator"`
		Threshold   *float64 `json:"threshold"`
		DurationSec *int     `json:"duration_sec"`
		CooldownSec *int     `json:"cooldown_sec"`
		ChannelID   *string  `json:"channel_id"`
		ChannelType *string  `json:"channel_type"`
		WebhookURL  *string  `json:"webhook_url"`
		Enabled     *bool    `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	id := chi.URLParam(r, "id")
	hasFieldEdits := req.Name != nil || req.Scope != nil || req.TargetID != nil || req.MetricType != nil ||
		req.Operator != nil || req.Threshold != nil || req.DurationSec != nil || req.CooldownSec != nil ||
		req.ChannelID != nil || req.ChannelType != nil || req.WebhookURL != nil
	if !hasFieldEdits {
		enabled := false
		if req.Enabled != nil {
			enabled = *req.Enabled
		}
		if err := s.store.UpdateAlertRuleEnabled(r.Context(), id, enabled); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.audit(r, "alert_rule.toggle", "alert_rule", id, map[string]any{"enabled": enabled})
		writeJSON(w, http.StatusOK, map[string]any{"enabled": enabled})
		return
	}

	rules, err := s.store.ListAlertRules(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	var existing *store.AlertRule
	for i := range rules {
		if rules[i].ID == id {
			cp := rules[i]
			existing = &cp
			break
		}
	}
	if existing == nil {
		writeErr(w, http.StatusNotFound, "alert rule not found")
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		existing.Name = strings.TrimSpace(*req.Name)
	}
	if req.Scope != nil && strings.TrimSpace(*req.Scope) != "" {
		existing.Scope = strings.TrimSpace(*req.Scope)
	}
	if req.TargetID != nil {
		existing.TargetID = strings.TrimSpace(*req.TargetID)
		if existing.TargetID == "" {
			existing.TargetID = "*"
		}
	}
	if req.MetricType != nil && strings.TrimSpace(*req.MetricType) != "" {
		existing.MetricType = strings.TrimSpace(*req.MetricType)
	}
	if req.Operator != nil && strings.TrimSpace(*req.Operator) != "" {
		existing.Operator = strings.TrimSpace(*req.Operator)
	}
	if req.Threshold != nil {
		existing.Threshold = *req.Threshold
	}
	if req.DurationSec != nil {
		existing.DurationSec = *req.DurationSec
	}
	if req.CooldownSec != nil {
		existing.CooldownSec = *req.CooldownSec
	}
	if req.ChannelID != nil {
		existing.ChannelID = strings.TrimSpace(*req.ChannelID)
	}
	if req.ChannelType != nil {
		existing.ChannelType = strings.TrimSpace(*req.ChannelType)
	}
	if req.WebhookURL != nil {
		existing.WebhookURL = strings.TrimSpace(*req.WebhookURL)
	}
	if req.Enabled != nil {
		existing.Enabled = *req.Enabled
	}
	if err := s.store.UpdateAlertRule(r.Context(), existing); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "alert_rule.update", "alert_rule", existing.ID, map[string]any{"name": existing.Name, "scope": existing.Scope, "target_id": existing.TargetID})
	writeJSON(w, http.StatusOK, existing)
}

func (s *Server) handleDeleteAlertRule(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	id := chi.URLParam(r, "id")
	if err := s.store.DeleteAlertRule(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "alert_rule.delete", "alert_rule", id, nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleListAlertEvents(w http.ResponseWriter, r *http.Request) {
	events, err := s.store.ListAlertEvents(r.Context(), 100)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, events)
}
