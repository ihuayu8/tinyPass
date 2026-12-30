package api

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/store"
)

type migrateImportItem struct {
	Key            string `json:"key"`
	Name           string `json:"name,omitempty"`
	SourceNodeID   string `json:"source_node_id,omitempty"`
	SourceMemberID string `json:"source_member_id,omitempty"`
}

type migrateImportResult struct {
	Key         string              `json:"key"`
	OK          bool                `json:"ok"`
	Error       string              `json:"error,omitempty"`
	Service     *store.Service      `json:"service,omitempty"`
	Deployment  *store.Deployment   `json:"deployment,omitempty"`
	Services    []*store.Service    `json:"services,omitempty"`
	Deployments []*store.Deployment `json:"deployments,omitempty"`
}

type scannedNodeSummary struct {
	ID          string `json:"id"`
	ClusterID   string `json:"cluster_id"`
	DisplayName string `json:"display_name"`
	Status      string `json:"status"` // ok | offline | error
	AppCount    int    `json:"app_count"`
	Error       string `json:"error,omitempty"`
}

type scanTarget struct {
	memberID     string // actual RPC target ID (cluster node ID or swarm__...)
	clusterID    string // owning cluster node ID in store.nodes
	clusterName  string
	displayName  string
	isPrimary    bool // true when memberID == requested primary nodeID (preserves legacy key format)
	online       bool
	skipSwarmSvc bool // true for non-manager Swarm member nodes to avoid duplicating cluster-wide Swarm services
}

// scanMigrateableApps returns host workloads across a cluster (manager + all connected Swarm member nodes)
// that are not managed by tinyPass.
func (s *Server) scanMigrateableApps(ctx context.Context, nodeID string) ([]docker.DiscoveredApp, error) {
	apps, _, err := s.scanClusterMigrateableApps(ctx, nodeID)
	return apps, err
}

func (s *Server) scanClusterMigrateableApps(ctx context.Context, nodeID string) ([]docker.DiscoveredApp, []scannedNodeSummary, error) {
	scanCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	node, err := s.store.GetNodeByID(scanCtx, nodeID)
	if err != nil {
		return nil, nil, err
	}
	allNodes, _ := s.store.ListNodes(scanCtx)
	allNodes = store.FilterVisibleNodes(allNodes)
	snap := s.monitor.Snapshot()

	agg := s.buildClusterAggregation(*node, allNodes, snap)
	targets := make([]scanTarget, 0, maxIntVal(len(agg.MemberServers), 1))
	seen := map[string]bool{}
	for _, ms := range agg.MemberServers {
		if seen[ms.ID] {
			continue
		}
		seen[ms.ID] = true
		targets = append(targets, scanTarget{
			memberID:     ms.ID,
			clusterID:    node.ID,
			clusterName:  node.Name,
			displayName:  ms.DisplayName,
			isPrimary:    ms.ID == node.ID,
			online:       s.hub.IsNodeOnline(ms.ID),
			skipSwarmSvc: ms.ID != node.ID,
		})
	}
	if !seen[node.ID] {
		targets = append([]scanTarget{{
			memberID:    node.ID,
			clusterID:   node.ID,
			clusterName: node.Name,
			displayName: node.Name,
			isPrimary:   true,
			online:      s.hub.IsNodeOnline(node.ID),
		}}, targets...)
	}

	apps, summaries, primaryErr := s.scanTargetsForMigration(scanCtx, targets, false)
	if primaryErr != nil {
		return nil, summaries, primaryErr
	}
	return apps, summaries, nil
}

// scanAllClusterMigrateableApps scans every online cluster and every connected Swarm member node
// across the entire tinyPass fleet, deduplicating shared Swarm clusters and Swarm services.
func (s *Server) scanAllClusterMigrateableApps(ctx context.Context) ([]docker.DiscoveredApp, []scannedNodeSummary, error) {
	scanCtx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()

	snap := s.monitor.Snapshot()
	servers := s.buildServerInventory(scanCtx, snap)
	if len(servers) == 0 {
		return []docker.DiscoveredApp{}, []scannedNodeSummary{}, nil
	}

	// Track which clusters have a manager server so Swarm services are scanned once per Swarm cluster.
	clusterHasManager := map[string]bool{}
	for _, sv := range servers {
		if sv.IsSwarmCluster && sv.SwarmRole == "manager" && s.hub.IsNodeOnline(sv.ID) {
			clusterHasManager[sv.ClusterID] = true
		}
	}

	targets := make([]scanTarget, 0, len(servers))
	for _, sv := range servers {
		skipSwarm := sv.IsSwarmCluster && sv.SwarmRole != "manager" && clusterHasManager[sv.ClusterID]
		targets = append(targets, scanTarget{
			memberID:     sv.ID,
			clusterID:    sv.ClusterID,
			clusterName:  sv.ClusterName,
			displayName:  sv.DisplayName,
			isPrimary:    false,
			online:       s.hub.IsNodeOnline(sv.ID),
			skipSwarmSvc: skipSwarm,
		})
	}

	apps, summaries, _ := s.scanTargetsForMigration(scanCtx, targets, true)
	return apps, summaries, nil
}

func (s *Server) scanTargetsForMigration(ctx context.Context, targets []scanTarget, multiCluster bool) ([]docker.DiscoveredApp, []scannedNodeSummary, error) {
	// Compose stacks deployed by tinyPass do not carry per-container tinypass labels,
	// so filter them out by comparing deterministic compose project names.
	svcs, _ := s.store.ListAllServices(ctx, "")
	managedComposeByNode := map[string]map[string]bool{}
	for i := range svcs {
		if svcs[i].Type == "compose" {
			if managedComposeByNode[svcs[i].NodeID] == nil {
				managedComposeByNode[svcs[i].NodeID] = map[string]bool{}
			}
			managedComposeByNode[svcs[i].NodeID][docker.ComposeProjectName(&svcs[i])] = true
		}
	}

	type targetResult struct {
		target  scanTarget
		apps    []docker.DiscoveredApp
		summary scannedNodeSummary
		err     error
	}

	results := make([]targetResult, len(targets))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i, tgt := range targets {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, t scanTarget) {
			defer wg.Done()
			defer func() { <-sem }()

			sum := scannedNodeSummary{
				ID:          t.memberID,
				ClusterID:   t.clusterID,
				DisplayName: t.displayName,
			}
			if !t.online {
				sum.Status = "offline"
				sum.Error = "节点离线或 Agent 尚未连接"
				results[idx] = targetResult{target: t, summary: sum}
				return
			}
			apps, err := s.hub.DiscoverNodeApps(ctx, t.memberID)
			if err != nil {
				sum.Status = "error"
				sum.Error = err.Error()
				results[idx] = targetResult{target: t, summary: sum, err: err}
				return
			}
			sum.Status = "ok"
			results[idx] = targetResult{target: t, apps: apps, summary: sum}
		}(i, tgt)
	}
	wg.Wait()

	// If scanning a single cluster and its primary node failed, propagate the primary error.
	if !multiCluster {
		for _, r := range results {
			if r.target.isPrimary && r.err != nil {
				return nil, nil, r.err
			}
		}
	}

	out := make([]docker.DiscoveredApp, 0)
	summaries := make([]scannedNodeSummary, 0, len(results))
	seenSwarmSvc := map[string]bool{}
	seenKeys := map[string]bool{}

	for _, r := range results {
		managedCompose := managedComposeByNode[r.target.clusterID]
		count := 0
		for _, app := range r.apps {
			app.HydrateSourceMeta()
			if app.Kind == "compose" && managedCompose != nil && managedCompose[app.ComposeProject] {
				continue
			}
			if app.Kind == "swarm" {
				if r.target.skipSwarmSvc {
					continue
				}
				swKey := r.target.clusterID + ":" + app.SwarmServiceID
				if app.SwarmServiceID != "" && seenSwarmSvc[swKey] {
					continue
				}
				if app.SwarmServiceID != "" {
					seenSwarmSvc[swKey] = true
				}
			}

			app.SourceNodeID = r.target.clusterID
			app.SourceNodeName = r.target.clusterName
			app.SourceMemberID = r.target.memberID
			app.SourceMemberName = r.target.displayName

			// Keep legacy unprefixed keys for single-node primary scan to preserve full API compatibility;
			// namespace keys when scanning additional Swarm members or multiple clusters to prevent collisions.
			if (!r.target.isPrimary && (multiCluster || seenKeys[app.Key] || app.SourceMemberID != app.SourceNodeID)) &&
				!strings.HasPrefix(app.Key, "node:") {
				app.Key = "node:" + r.target.memberID + "|" + app.Key
			}
			if seenKeys[app.Key] {
				continue
			}
			seenKeys[app.Key] = true
			out = append(out, app)
			count++
		}
		r.summary.AppCount = count
		summaries = append(summaries, r.summary)
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SourceMemberName != out[j].SourceMemberName {
			return out[i].SourceMemberName < out[j].SourceMemberName
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	return out, summaries, nil
}

func writeMigrateErr(w http.ResponseWriter, err error) {
	var unsupported *hub.AgentUnsupportedCommandError
	if errors.As(err, &unsupported) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":           unsupported.Error(),
			"code":            "agent_outdated",
			"agent_version":   unsupported.AgentVersion,
			"can_self_update": unsupported.CanSelfUpdate,
		})
		return
	}
	writeErr(w, http.StatusBadGateway, err.Error())
}

func (s *Server) handleDiscoverMigrateApps(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	nodeID := chi.URLParam(r, "id")
	if _, err := s.store.GetNodeByID(r.Context(), nodeID); err != nil {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	apps, summaries, err := s.scanClusterMigrateableApps(r.Context(), nodeID)
	if err != nil {
		writeMigrateErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id":       nodeID,
		"apps":          apps,
		"scanned_nodes": summaries,
	})
}

func (s *Server) handleDiscoverAllMigrateApps(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	nodeID := strings.TrimSpace(r.URL.Query().Get("node_id"))
	if nodeID != "" && nodeID != "all" && nodeID != "__all__" {
		if _, err := s.store.GetNodeByID(r.Context(), nodeID); err != nil {
			writeErr(w, http.StatusNotFound, "node not found")
			return
		}
		apps, summaries, err := s.scanClusterMigrateableApps(r.Context(), nodeID)
		if err != nil {
			writeMigrateErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"scope":         "cluster",
			"node_id":       nodeID,
			"apps":          apps,
			"scanned_nodes": summaries,
		})
		return
	}

	apps, summaries, err := s.scanAllClusterMigrateableApps(r.Context())
	if err != nil {
		writeMigrateErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"scope":         "all",
		"apps":          apps,
		"scanned_nodes": summaries,
	})
}

func (s *Server) handleImportMigrateApps(w http.ResponseWriter, r *http.Request) {
	nodeID := chi.URLParam(r, "id")
	if _, err := s.store.GetNodeByID(r.Context(), nodeID); err != nil {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	s.handleImportMigrateAppsCommon(w, r, nodeID)
}

func (s *Server) handleImportAllMigrateApps(w http.ResponseWriter, r *http.Request) {
	s.handleImportMigrateAppsCommon(w, r, "")
}

func (s *Server) handleImportMigrateAppsCommon(w http.ResponseWriter, r *http.Request, scopedNodeID string) {
	u := auth.UserFromContext(r.Context())
	if !auth.IsAdmin(u) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req struct {
		ProjectID      string              `json:"project_id"`
		TargetNodeID   string              `json:"target_node_id"`
		Items          []migrateImportItem `json:"items"`
		RemoveOriginal bool                `json:"remove_original"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	req.ProjectID = strings.TrimSpace(req.ProjectID)
	req.TargetNodeID = strings.TrimSpace(req.TargetNodeID)
	if req.ProjectID == "" {
		writeErr(w, http.StatusBadRequest, "project_id is required")
		return
	}
	if len(req.Items) == 0 {
		writeErr(w, http.StatusBadRequest, "at least one app must be selected")
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, req.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	env, err := s.store.GetDefaultEnvironment(r.Context(), req.ProjectID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "project environment not found")
		return
	}

	// Detach from the request context so closing the browser mid-migration never leaves
	// the original workload stopped while the tinyPass service fails to be queued.
	opCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	var apps []docker.DiscoveredApp
	if scopedNodeID != "" {
		apps, _, err = s.scanClusterMigrateableApps(opCtx, scopedNodeID)
	} else {
		apps, _, err = s.scanAllClusterMigrateableApps(opCtx)
	}
	if err != nil {
		writeMigrateErr(w, err)
		return
	}
	appByKey := make(map[string]docker.DiscoveredApp, len(apps))
	for _, app := range apps {
		appByKey[app.Key] = app
	}

	existingServices, _ := s.store.ListServicesByProject(opCtx, req.ProjectID)
	usedNames := map[string]bool{}
	for _, sv := range existingServices {
		usedNames[strings.ToLower(strings.TrimSpace(sv.Name))] = true
	}
	uniqueName := func(base string) string {
		base = strings.TrimSpace(base)
		if base == "" {
			base = "migrated-app"
		}
		name := base
		for i := 2; usedNames[strings.ToLower(name)]; i++ {
			name = base + "-" + itoa(i)
		}
		usedNames[strings.ToLower(name)] = true
		return name
	}

	results := make([]migrateImportResult, 0, len(req.Items))
	succeededKeys := make([]string, 0, len(req.Items))
	for _, item := range req.Items {
		item.Key = strings.TrimSpace(item.Key)
		res := migrateImportResult{Key: item.Key}
		app, ok := appByKey[item.Key]
		if !ok {
			res.Error = "应用已不存在或已被迁移，请重新扫描集群"
			results = append(results, res)
			continue
		}

		// Deploy the new managed Docker Service onto the target cluster (defaulting to the app's owning cluster).
		deployNodeID := req.TargetNodeID
		if deployNodeID == "" {
			deployNodeID = scopedNodeID
		}
		if deployNodeID == "" {
			deployNodeID = app.SourceNodeID
		}
		// Stop the original container/stack on the exact physical node where it lives (manager or Swarm worker).
		stopTargetID := app.SourceMemberID
		if stopTargetID == "" {
			stopTargetID = deployNodeID
		}

		baseName := strings.TrimSpace(item.Name)
		if baseName == "" {
			baseName = app.Name
		}
		svcs := docker.ServicesFromDiscoveredApp(&app, req.ProjectID, env.ID, deployNodeID, baseName)
		for _, sv := range svcs {
			sv.Name = uniqueName(sv.Name)
		}

		created := make([]*store.Service, 0, len(svcs))
		var createErr error
		for _, sv := range svcs {
			if err := s.store.CreateService(opCtx, sv); err != nil {
				createErr = err
				break
			}
			created = append(created, sv)
		}
		if createErr != nil {
			for _, sv := range created {
				_ = s.store.DeleteService(opCtx, sv.ID)
			}
			res.Error = "创建服务配置失败: " + createErr.Error()
			results = append(results, res)
			continue
		}

		stopCtx, cancel := context.WithTimeout(opCtx, 60*time.Second)
		stopErr := s.hub.StopNodeAppSource(stopCtx, stopTargetID, &app, req.RemoveOriginal)
		cancel()
		if stopErr != nil {
			for _, sv := range created {
				_ = s.store.DeleteService(opCtx, sv.ID)
			}
			var unsupported *hub.AgentUnsupportedCommandError
			if len(results) == 0 && errors.As(stopErr, &unsupported) {
				writeMigrateErr(w, stopErr)
				return
			}
			res.Error = "停止原应用失败: " + stopErr.Error()
			if req.RemoveOriginal {
				res.Error = "停止并移除原应用失败: " + stopErr.Error()
			}
			results = append(results, res)
			continue
		}

		deps := make([]*store.Deployment, 0, len(created))
		var enqueueErrs []string
		for _, sv := range created {
			dep, enqueueErr := s.queue.Enqueue(opCtx, sv, "migrate", u.Email)
			if enqueueErr != nil {
				_ = s.store.UpdateServiceRuntime(opCtx, sv.ID, "error", "", "")
				enqueueErrs = append(enqueueErrs, sv.Name+": "+enqueueErr.Error())
				continue
			}
			deps = append(deps, dep)
		}

		res.Services = created
		res.Deployments = deps
		if len(created) > 0 {
			res.Service = created[0]
		}
		if len(deps) > 0 {
			res.Deployment = deps[0]
		}

		if len(enqueueErrs) > 0 {
			prefix := "原应用已停止，部分/全部创建部署任务失败: "
			if req.RemoveOriginal {
				prefix = "原应用已移除，部分/全部创建部署任务失败: "
			}
			res.Error = prefix + strings.Join(enqueueErrs, "; ")
			results = append(results, res)
			continue
		}

		res.OK = true
		succeededKeys = append(succeededKeys, item.Key)
		results = append(results, res)
	}

	if len(succeededKeys) > 0 {
		s.audit(r, "app.migrate", "project", req.ProjectID, map[string]any{
			"node_id":         scopedNodeID,
			"apps":            succeededKeys,
			"remove_original": req.RemoveOriginal,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project_id": req.ProjectID,
		"node_id":    scopedNodeID,
		"results":    results,
	})
}

func itoa(n int) string {
	return strconv.Itoa(n)
}

func maxIntVal(a, b int) int {
	if a > b {
		return a
	}
	return b
}
