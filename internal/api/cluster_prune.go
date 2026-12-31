package api

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

const (
	clusterAutoPruneConfigKey  = "cluster_auto_prune_config"
	clusterAutoPruneLastRunKey = "cluster_auto_prune_last_run"
)

// ClusterAutoPruneConfig defines automated cleanup policy for unused containers, images, and build cache.
type ClusterAutoPruneConfig struct {
	Enabled             bool     `json:"enabled"`
	IntervalHours       int      `json:"interval_hours"`
	PruneContainers     bool     `json:"prune_containers"`
	PruneImages         bool     `json:"prune_images"`
	IncludeUnusedImages bool     `json:"include_unused_images"`
	PruneBuildCache     bool     `json:"prune_build_cache"`
	UntilHours          int      `json:"until_hours"`
	IncludeSwarmMembers bool     `json:"include_swarm_members"`
	Scope               string   `json:"scope"` // all | selected
	NodeIDs             []string `json:"node_ids,omitempty"`
}

// ClusterAutoPruneNodeResult captures the prune outcome for a single host or Swarm member.
type ClusterAutoPruneNodeResult struct {
	NodeID            string `json:"node_id"`
	NodeName          string `json:"node_name"`
	ContainersDeleted int    `json:"containers_deleted"`
	ImagesDeleted     int    `json:"images_deleted"`
	BuildCacheReclaim uint64 `json:"build_cache_reclaimed,omitempty"`
	SpaceReclaimed    uint64 `json:"space_reclaimed"`
	Error             string `json:"error,omitempty"`
}

// ClusterAutoPruneRunResult summarizes one cluster-wide prune execution.
type ClusterAutoPruneRunResult struct {
	Trigger           string                       `json:"trigger"` // scheduled | manual
	StartedAt         int64                        `json:"started_at"`
	FinishedAt        int64                        `json:"finished_at"`
	NodesTotal        int                          `json:"nodes_total"`
	NodesSucceeded    int                          `json:"nodes_succeeded"`
	NodesFailed       int                          `json:"nodes_failed"`
	ContainersDeleted int                          `json:"containers_deleted"`
	ImagesDeleted     int                          `json:"images_deleted"`
	BuildCacheReclaim uint64                       `json:"build_cache_reclaimed,omitempty"`
	SpaceReclaimed    uint64                       `json:"space_reclaimed"`
	Nodes             []ClusterAutoPruneNodeResult `json:"nodes"`
}

type ClusterAutoPruneStatus struct {
	Config    ClusterAutoPruneConfig     `json:"config"`
	Running   bool                       `json:"running"`
	LastRun   *ClusterAutoPruneRunResult `json:"last_run,omitempty"`
	NextRunAt int64                      `json:"next_run_at,omitempty"`
}

type clusterAutoPruneState struct {
	mu      sync.Mutex
	running bool
}

func defaultClusterAutoPruneConfig() ClusterAutoPruneConfig {
	return ClusterAutoPruneConfig{
		Enabled:             false,
		IntervalHours:       24,
		PruneContainers:     true,
		PruneImages:         true,
		IncludeUnusedImages: false,
		PruneBuildCache:     false,
		UntilHours:          24,
		IncludeSwarmMembers: true,
		Scope:               "all",
		NodeIDs:             []string{},
	}
}

func normalizeClusterAutoPruneConfig(cfg ClusterAutoPruneConfig) ClusterAutoPruneConfig {
	if cfg.IntervalHours < 1 {
		cfg.IntervalHours = 24
	}
	if cfg.IntervalHours > 720 {
		cfg.IntervalHours = 720
	}
	if cfg.UntilHours < 0 {
		cfg.UntilHours = 0
	}
	if cfg.UntilHours > 720 {
		cfg.UntilHours = 720
	}
	if cfg.Scope != "selected" {
		cfg.Scope = "all"
	}
	if cfg.NodeIDs == nil {
		cfg.NodeIDs = []string{}
	} else {
		seen := make(map[string]bool, len(cfg.NodeIDs))
		clean := make([]string, 0, len(cfg.NodeIDs))
		for _, id := range cfg.NodeIDs {
			id = strings.TrimSpace(id)
			if id != "" && !seen[id] {
				seen[id] = true
				clean = append(clean, id)
			}
		}
		cfg.NodeIDs = clean
	}
	// Ensure at least one cleanup target is enabled when policy is enabled.
	if !cfg.PruneContainers && !cfg.PruneImages && !cfg.PruneBuildCache {
		cfg.PruneContainers = true
		cfg.PruneImages = true
	}
	return cfg
}

func (s *Server) loadClusterAutoPruneConfig(ctx context.Context) ClusterAutoPruneConfig {
	cfg := defaultClusterAutoPruneConfig()
	if s.store == nil {
		return cfg
	}
	raw := strings.TrimSpace(s.store.GetSetting(ctx, clusterAutoPruneConfigKey))
	if raw == "" {
		return cfg
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return defaultClusterAutoPruneConfig()
	}
	return normalizeClusterAutoPruneConfig(cfg)
}

func (s *Server) saveClusterAutoPruneConfig(ctx context.Context, cfg ClusterAutoPruneConfig) error {
	cfg = normalizeClusterAutoPruneConfig(cfg)
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return s.store.SetSetting(ctx, clusterAutoPruneConfigKey, string(raw))
}

func (s *Server) loadClusterAutoPruneLastRun(ctx context.Context) *ClusterAutoPruneRunResult {
	if s.store == nil {
		return nil
	}
	raw := strings.TrimSpace(s.store.GetSetting(ctx, clusterAutoPruneLastRunKey))
	if raw == "" {
		return nil
	}
	var res ClusterAutoPruneRunResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return nil
	}
	return &res
}

func (s *Server) saveClusterAutoPruneLastRun(ctx context.Context, res *ClusterAutoPruneRunResult) {
	if s.store == nil || res == nil {
		return
	}
	if raw, err := json.Marshal(res); err == nil {
		_ = s.store.SetSetting(ctx, clusterAutoPruneLastRunKey, string(raw))
	}
}

func (s *Server) buildClusterAutoPruneStatus(ctx context.Context) ClusterAutoPruneStatus {
	cfg := s.loadClusterAutoPruneConfig(ctx)
	last := s.loadClusterAutoPruneLastRun(ctx)
	var nextRun int64
	if cfg.Enabled {
		intervalSec := int64(cfg.IntervalHours) * 3600
		if last != nil && last.StartedAt > 0 {
			nextRun = last.StartedAt + intervalSec
		} else {
			nextRun = time.Now().Unix() + intervalSec
		}
	}
	s.autoPrune.mu.Lock()
	running := s.autoPrune.running
	s.autoPrune.mu.Unlock()
	return ClusterAutoPruneStatus{
		Config:    cfg,
		Running:   running,
		LastRun:   last,
		NextRunAt: nextRun,
	}
}

func (s *Server) handleGetClusterAutoPrune(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	writeJSON(w, http.StatusOK, s.buildClusterAutoPruneStatus(r.Context()))
}

func (s *Server) handleUpdateClusterAutoPrune(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req ClusterAutoPruneConfig
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	cfg := normalizeClusterAutoPruneConfig(req)
	if err := s.saveClusterAutoPruneConfig(r.Context(), cfg); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "cluster.auto_prune.update", "cluster", "auto-prune", map[string]any{
		"enabled":               cfg.Enabled,
		"interval_hours":        cfg.IntervalHours,
		"prune_containers":      cfg.PruneContainers,
		"prune_images":          cfg.PruneImages,
		"include_unused_images": cfg.IncludeUnusedImages,
		"prune_build_cache":     cfg.PruneBuildCache,
		"until_hours":           cfg.UntilHours,
		"scope":                 cfg.Scope,
	})
	writeJSON(w, http.StatusOK, s.buildClusterAutoPruneStatus(r.Context()))
}

func (s *Server) handleRunClusterAutoPruneNow(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	cfg := s.loadClusterAutoPruneConfig(r.Context())
	// Allow optional inline config override in request body when running immediately from the dialog.
	var override *ClusterAutoPruneConfig
	_ = decodeJSON(r, &override)
	if override != nil {
		cfg = normalizeClusterAutoPruneConfig(*override)
	}

	res, busy := s.executeClusterAutoPrune(r.Context(), cfg, "manual")
	if busy {
		writeErr(w, http.StatusConflict, "集群清理任务正在执行中，请稍候")
		return
	}
	s.audit(r, "cluster.auto_prune.run", "cluster", "auto-prune", map[string]any{
		"nodes_total":        res.NodesTotal,
		"nodes_succeeded":    res.NodesSucceeded,
		"nodes_failed":       res.NodesFailed,
		"containers_deleted": res.ContainersDeleted,
		"images_deleted":     res.ImagesDeleted,
		"space_reclaimed":    res.SpaceReclaimed,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"result": res,
		"status": s.buildClusterAutoPruneStatus(r.Context()),
	})
}

func (s *Server) maybeRunScheduledClusterPrune(ctx context.Context) {
	cfg := s.loadClusterAutoPruneConfig(ctx)
	if !cfg.Enabled {
		return
	}
	last := s.loadClusterAutoPruneLastRun(ctx)
	now := time.Now().Unix()
	intervalSec := int64(cfg.IntervalHours) * 3600
	if last != nil && last.StartedAt > 0 && now-last.StartedAt < intervalSec {
		return
	}
	res, busy := s.executeClusterAutoPrune(ctx, cfg, "scheduled")
	if busy || res == nil {
		return
	}
	s.logger.Info("scheduled cluster auto-prune completed",
		"nodes_ok", res.NodesSucceeded,
		"nodes_failed", res.NodesFailed,
		"containers_deleted", res.ContainersDeleted,
		"images_deleted", res.ImagesDeleted,
		"space_reclaimed", res.SpaceReclaimed,
	)
	if s.store != nil {
		detail, _ := json.Marshal(map[string]any{
			"trigger":            "scheduled",
			"nodes_total":        res.NodesTotal,
			"nodes_succeeded":    res.NodesSucceeded,
			"nodes_failed":       res.NodesFailed,
			"containers_deleted": res.ContainersDeleted,
			"images_deleted":     res.ImagesDeleted,
			"space_reclaimed":    res.SpaceReclaimed,
		})
		s.store.RecordAudit(ctx, store.AuditLog{
			UserID:       "system",
			UserEmail:    "system@tinypass",
			UserName:     "Auto Prune Scheduler",
			Action:       "cluster.auto_prune.run",
			ResourceType: "cluster",
			ResourceID:   "auto-prune",
			ResourceName: "Cluster Auto Prune",
			Status:       "success",
			Source:       "system",
			DetailJSON:   string(detail),
		})
	}
}

func (s *Server) executeClusterAutoPrune(ctx context.Context, cfg ClusterAutoPruneConfig, trigger string) (*ClusterAutoPruneRunResult, bool) {
	s.autoPrune.mu.Lock()
	if s.autoPrune.running {
		s.autoPrune.mu.Unlock()
		return nil, true
	}
	s.autoPrune.running = true
	s.autoPrune.mu.Unlock()
	defer func() {
		s.autoPrune.mu.Lock()
		s.autoPrune.running = false
		s.autoPrune.mu.Unlock()
	}()

	startedAt := time.Now().Unix()
	allNodes, _ := s.store.ListNodes(ctx)
	visibleNodes := store.FilterVisibleNodes(allNodes)

	selectedSet := map[string]bool{}
	for _, id := range cfg.NodeIDs {
		selectedSet[id] = true
	}

	type pruneTarget struct {
		rpcID string
		name  string
	}
	targets := make([]pruneTarget, 0, len(visibleNodes))
	seenRPC := map[string]bool{}
	includedClusters := map[string]string{}

	for _, n := range visibleNodes {
		if cfg.Scope == "selected" && !selectedSet[n.ID] {
			continue
		}
		if !s.hub.IsNodeOnline(n.ID) || !n.DockerAvailable {
			continue
		}
		if !seenRPC[n.ID] {
			seenRPC[n.ID] = true
			targets = append(targets, pruneTarget{rpcID: n.ID, name: n.Name})
		}
		includedClusters[n.ID] = n.Name
	}

	if cfg.IncludeSwarmMembers && s.hub != nil {
		for _, m := range s.hub.ListSwarmMembers("") {
			if !m.Online || seenRPC[m.MemberKey] {
				continue
			}
			clusterName, ok := includedClusters[m.ClusterNodeID]
			if !ok {
				continue
			}
			seenRPC[m.MemberKey] = true
			label := clusterName + "-" + m.Hostname
			if strings.TrimSpace(m.Hostname) == "" {
				label = clusterName + "-" + m.SwarmNodeID
			}
			targets = append(targets, pruneTarget{rpcID: m.MemberKey, name: label})
		}
	}

	opts := docker.PruneOptions{
		PruneContainers:     cfg.PruneContainers,
		PruneImages:         cfg.PruneImages,
		IncludeUnusedImages: cfg.IncludeUnusedImages,
		PruneBuildCache:     cfg.PruneBuildCache,
		UntilHours:          cfg.UntilHours,
	}

	results := make([]ClusterAutoPruneNodeResult, len(targets))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, tgt := range targets {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, t pruneTarget) {
			defer wg.Done()
			defer func() { <-sem }()
			pCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			pr, err := s.hub.PruneNodeWithOptions(pCtx, t.rpcID, opts)
			item := ClusterAutoPruneNodeResult{
				NodeID:   t.rpcID,
				NodeName: t.name,
			}
			if err != nil {
				item.Error = err.Error()
			} else if pr != nil {
				item.ContainersDeleted = pr.ContainersDeleted
				item.ImagesDeleted = pr.ImagesDeleted
				item.BuildCacheReclaim = pr.BuildCacheReclaim
				item.SpaceReclaimed = pr.SpaceReclaimed
			}
			results[idx] = item
		}(i, tgt)
	}
	wg.Wait()

	sort.Slice(results, func(i, j int) bool {
		return results[i].NodeName < results[j].NodeName
	})

	summary := &ClusterAutoPruneRunResult{
		Trigger:    trigger,
		StartedAt:  startedAt,
		FinishedAt: time.Now().Unix(),
		NodesTotal: len(results),
		Nodes:      results,
	}
	for _, r := range results {
		if r.Error != "" {
			summary.NodesFailed++
		} else {
			summary.NodesSucceeded++
			summary.ContainersDeleted += r.ContainersDeleted
			summary.ImagesDeleted += r.ImagesDeleted
			summary.BuildCacheReclaim += r.BuildCacheReclaim
			summary.SpaceReclaimed += r.SpaceReclaimed
		}
	}
	s.saveClusterAutoPruneLastRun(ctx, summary)
	return summary, false
}
