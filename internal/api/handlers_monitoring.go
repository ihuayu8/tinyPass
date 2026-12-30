package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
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

func (s *Server) handleHostMetrics(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "nodeId")
	durSec, gran, preferLive := parseRangeQuery(r.URL.Query().Get("range"))
	now := time.Now().Unix()
	from := now - durSec

	var points []store.HostMetric
	if preferLive {
		points = s.monitor.LiveHostSeries(nodeID, from)
	}
	if len(points) < 2 {
		dbPts, err := s.store.QueryHostMetrics(r.Context(), nodeID, gran, from, now)
		if err == nil && len(dbPts) > len(points) {
			points = dbPts
		}
		if len(points) < 2 && gran != "1m" {
			if fb, err := s.store.QueryHostMetrics(r.Context(), nodeID, "1m", from, now); err == nil && len(fb) > len(points) {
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
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id": nodeID,
		"points":  points,
	})
}

func (s *Server) handleContainerMetrics(w http.ResponseWriter, r *http.Request) {
	nodeID := r.URL.Query().Get("node_id")
	serviceID := r.URL.Query().Get("service_id")
	containerID := r.URL.Query().Get("container_id")
	durSec, gran, preferLive := parseRangeQuery(r.URL.Query().Get("range"))
	now := time.Now().Unix()
	from := now - durSec

	snap := s.monitor.Snapshot()
	containers := make([]store.ContainerMetric, 0)
	for _, c := range snap.Containers {
		if nodeID != "" && c.NodeID != nodeID {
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

func (s *Server) handleStreamServiceLogs(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	sv, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if !s.auth.CanReadProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	tail, _ := strconv.Atoi(r.URL.Query().Get("tail"))
	if tail <= 0 {
		tail = 200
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

	err = s.hub.StreamServiceLogs(r.Context(), sv, tail, true, func(line string) {
		raw, _ := json.Marshal(map[string]string{"line": line})
		_, _ = fmt.Fprintf(w, "event: log\ndata: %s\n\n", raw)
		flusher.Flush()
	})
	if err != nil && r.Context().Err() == nil {
		raw, _ := json.Marshal(map[string]string{"error": err.Error()})
		_, _ = fmt.Fprintf(w, "event: error\ndata: %s\n\n", raw)
		flusher.Flush()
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
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := s.store.UpdateAlertRuleEnabled(r.Context(), chi.URLParam(r, "id"), req.Enabled); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": req.Enabled})
}

func (s *Server) handleDeleteAlertRule(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	if err := s.store.DeleteAlertRule(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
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
