package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/store"
)

// AgentNodeUpdateState tracks the real-time update progress of a single remote node.
type AgentNodeUpdateState struct {
	NodeID         string   `json:"node_id"`
	NodeName       string   `json:"node_name"`
	Status         string   `json:"status"` // queued | checking | pulling | restarting | verifying | up_to_date | succeeded | skipped | failed
	ProgressPct    int      `json:"progress_pct"`
	CurrentVersion string   `json:"current_version"`
	NewVersion     string   `json:"new_version,omitempty"`
	TargetVersion  string   `json:"target_version"`
	Message        string   `json:"message"`
	Error          string   `json:"error,omitempty"`
	Logs           []string `json:"logs,omitempty"`
	StartedAt      int64    `json:"started_at,omitempty"`
	FinishedAt     int64    `json:"finished_at,omitempty"`
}

// AgentUpdateJob tracks a single-node or cluster-wide Agent version check & rollout.
type AgentUpdateJob struct {
	ID            string                  `json:"id"`
	Status        string                  `json:"status"` // running | completed | failed
	TargetVersion string                  `json:"target_version"`
	Image         string                  `json:"image"`
	ProgressPct   int                     `json:"progress_pct"`
	Total         int                     `json:"total"`
	UpToDate      int                     `json:"up_to_date"`
	Updating      int                     `json:"updating"`
	Succeeded     int                     `json:"succeeded"`
	Failed        int                     `json:"failed"`
	Skipped       int                     `json:"skipped"`
	StartedAt     int64                   `json:"started_at"`
	FinishedAt    int64                   `json:"finished_at,omitempty"`
	Nodes         []*AgentNodeUpdateState `json:"nodes"`
}

type agentUpdateTracker struct {
	mu       sync.RWMutex
	latestID string
	jobs     map[string]*AgentUpdateJob
}

func newAgentUpdateTracker() *agentUpdateTracker {
	return &agentUpdateTracker{
		jobs: make(map[string]*AgentUpdateJob),
	}
}

func normalizeVersion(v string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(v), "v"))
}

// isAgentVersionOutdated compares a remote node's reported Agent version against the control plane's version.
func isAgentVersionOutdated(agentVersion, targetVersion string) bool {
	target := normalizeVersion(targetVersion)
	if target == "" {
		return false
	}
	cur := normalizeVersion(agentVersion)
	if cur == "" {
		return true
	}
	return cur != target
}

func (t *agentUpdateTracker) cloneJob(job *AgentUpdateJob) *AgentUpdateJob {
	if job == nil {
		return nil
	}
	cp := *job
	cp.Nodes = make([]*AgentNodeUpdateState, len(job.Nodes))
	for i, n := range job.Nodes {
		nc := *n
		if len(n.Logs) > 0 {
			nc.Logs = append([]string(nil), n.Logs...)
		}
		cp.Nodes[i] = &nc
	}
	return &cp
}

func (t *agentUpdateTracker) getLatest() *AgentUpdateJob {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.latestID == "" {
		return nil
	}
	return t.cloneJob(t.jobs[t.latestID])
}

func (t *agentUpdateTracker) getByID(id string) *AgentUpdateJob {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.cloneJob(t.jobs[id])
}

func (t *agentUpdateTracker) recomputeLocked(job *AgentUpdateJob) {
	total := len(job.Nodes)
	job.Total = total
	if total == 0 {
		job.ProgressPct = 100
		job.Status = "completed"
		if job.FinishedAt == 0 {
			job.FinishedAt = time.Now().Unix()
		}
		return
	}
	var sum, upToDate, updating, succeeded, failed, skipped int
	for _, n := range job.Nodes {
		sum += n.ProgressPct
		switch n.Status {
		case "up_to_date":
			upToDate++
		case "succeeded":
			succeeded++
		case "failed":
			failed++
		case "skipped":
			skipped++
		default:
			updating++
		}
	}
	job.UpToDate = upToDate
	job.Updating = updating
	job.Succeeded = succeeded
	job.Failed = failed
	job.Skipped = skipped
	job.ProgressPct = sum / total
	if updating == 0 {
		job.ProgressPct = 100
		if failed > 0 && succeeded == 0 && upToDate == 0 {
			job.Status = "failed"
		} else {
			job.Status = "completed"
		}
		if job.FinishedAt == 0 {
			job.FinishedAt = time.Now().Unix()
		}
	} else {
		job.Status = "running"
	}
}

func (s *Server) startBatchAgentUpdate(ctx context.Context, nodeIDs []string, force bool) (*AgentUpdateJob, int, error) {
	allNodes, err := s.store.ListNodes(ctx)
	if err != nil {
		return nil, 0, err
	}
	filterSet := map[string]bool{}
	for _, id := range nodeIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			filterSet[trimmed] = true
		}
	}

	if len(filterSet) == 0 && !force {
		if active := s.agentUpdates.getLatest(); active != nil && active.Status == "running" {
			return active, 0, nil
		}
	}

	targets := make([]store.Node, 0, len(allNodes))
	for _, n := range allNodes {
		if n.Mode == "local" {
			continue
		}
		if len(filterSet) > 0 && !filterSet[n.ID] {
			continue
		}
		targets = append(targets, n)
	}

	// Also discover Swarm member agents (tinypass-node-agent global service) across all visible clusters
	// so "一键更新版本" updates both standalone remote agents AND Swarm cluster worker agents.
	visibleNodes := store.FilterVisibleNodes(allNodes)
	snap := s.monitor.Snapshot()
	type swarmMemberTarget struct {
		item ServerMonitorItem
	}
	swarmMembers := make([]swarmMemberTarget, 0)
	seenSwarmMember := map[string]bool{}
	for _, n := range visibleNodes {
		agg := s.buildClusterAggregation(n, visibleNodes, snap)
		for _, ms := range agg.MemberServers {
			if ms.Mode != "swarm_member" || seenSwarmMember[ms.ID] {
				continue
			}
			if len(filterSet) > 0 && !filterSet[ms.ID] && !filterSet[ms.ClusterID] {
				continue
			}
			seenSwarmMember[ms.ID] = true
			swarmMembers = append(swarmMembers, swarmMemberTarget{item: ms})
		}
	}
	isBatchAll := len(filterSet) == 0

	// Fallback: also include any connected Swarm member agents even before Swarm inspect cache populates.
	for _, m := range s.hub.ListSwarmMembers("") {
		if seenSwarmMember[m.MemberKey] {
			continue
		}
		if len(filterSet) > 0 && !filterSet[m.MemberKey] && !filterSet[m.ClusterNodeID] {
			continue
		}
		if isBatchAll && (!m.Online || !s.hub.IsNodeOnline(m.ClusterNodeID)) {
			continue
		}
		seenSwarmMember[m.MemberKey] = true
		clusterName := m.ClusterNodeID
		for _, n := range visibleNodes {
			if n.ID == m.ClusterNodeID {
				clusterName = n.Name
				break
			}
		}
		display := clusterName + "-" + m.Hostname
		if strings.TrimSpace(m.Hostname) == "" {
			display = clusterName + "-" + m.SwarmNodeID
		}
		status := "offline"
		agentStatus := "offline"
		if m.Online {
			status = "online"
			agentStatus = "online"
		}
		swarmMembers = append(swarmMembers, swarmMemberTarget{
			item: ServerMonitorItem{
				ID:           m.MemberKey,
				DisplayName:  display,
				ClusterID:    m.ClusterNodeID,
				NodeName:     m.Hostname,
				Mode:         "swarm_member",
				SwarmNodeID:  m.SwarmNodeID,
				Status:       status,
				AgentStatus:  agentStatus,
				AgentVersion: m.AgentVersion,
			},
		})
	}

	now := time.Now().Unix()
	job := &AgentUpdateJob{
		ID:            store.NewID(),
		Status:        "running",
		TargetVersion: s.version,
		Image:         s.cfg.AgentImage,
		StartedAt:     now,
		Nodes:         make([]*AgentNodeUpdateState, 0, len(targets)+len(swarmMembers)),
	}

	var toRunRemote []int
	for _, n := range targets {
		online := s.hub.IsNodeOnline(n.ID)
		if isBatchAll && !online {
			continue
		}
		st := &AgentNodeUpdateState{
			NodeID:         n.ID,
			NodeName:       n.Name,
			CurrentVersion: n.AgentVersion,
			TargetVersion:  s.version,
			StartedAt:      now,
		}
		outdated := isAgentVersionOutdated(n.AgentVersion, s.version)
		switch {
		case !online:
			st.Status = "skipped"
			st.ProgressPct = 100
			st.Message = "节点当前离线，无法远程更新"
			st.FinishedAt = now
		case !force && !outdated:
			st.Status = "up_to_date"
			st.ProgressPct = 100
			st.NewVersion = n.AgentVersion
			st.Message = "已是最新版本，无需更新"
			st.FinishedAt = now
		default:
			st.Status = "queued"
			st.ProgressPct = 10
			st.Message = "等待下发更新指令..."
			toRunRemote = append(toRunRemote, len(job.Nodes))
		}
		job.Nodes = append(job.Nodes, st)
	}

	swarmByCluster := map[string][]int{}
	for _, sm := range swarmMembers {
		ms := sm.item
		managerOnline := s.hub.IsNodeOnline(ms.ClusterID)
		memberOnline := ms.AgentStatus == "online"
		if isBatchAll && (!managerOnline || (ms.Status != "online" && !memberOnline)) {
			continue
		}
		st := &AgentNodeUpdateState{
			NodeID:         ms.ID,
			NodeName:       ms.DisplayName,
			CurrentVersion: ms.AgentVersion,
			TargetVersion:  s.version,
			StartedAt:      now,
		}
		outdated := isAgentVersionOutdated(ms.AgentVersion, s.version)
		switch {
		case !managerOnline:
			st.Status = "skipped"
			st.ProgressPct = 100
			st.Message = "所属 Swarm 管理节点离线，无法滚动更新成员 Agent"
			st.FinishedAt = now
		case ms.Status != "online" && !memberOnline:
			st.Status = "skipped"
			st.ProgressPct = 100
			st.Message = "Swarm 节点当前不可用，已跳过"
			st.FinishedAt = now
		case !force && memberOnline && !outdated:
			st.Status = "up_to_date"
			st.ProgressPct = 100
			st.NewVersion = ms.AgentVersion
			st.Message = "Swarm 节点 Agent 已是最新版本，无需更新"
			st.FinishedAt = now
		default:
			st.Status = "queued"
			st.ProgressPct = 10
			st.Message = "等待触发 Swarm 全局节点 Agent 滚动更新..."
			swarmByCluster[ms.ClusterID] = append(swarmByCluster[ms.ClusterID], len(job.Nodes))
		}
		job.Nodes = append(job.Nodes, st)
	}

	s.agentUpdates.mu.Lock()
	s.agentUpdates.recomputeLocked(job)
	s.agentUpdates.jobs[job.ID] = job
	s.agentUpdates.latestID = job.ID
	if len(s.agentUpdates.jobs) > 10 {
		for k, v := range s.agentUpdates.jobs {
			if k != job.ID && v.Status != "running" {
				delete(s.agentUpdates.jobs, k)
				if len(s.agentUpdates.jobs) <= 10 {
					break
				}
			}
		}
	}
	snapshot := s.agentUpdates.cloneJob(job)
	s.agentUpdates.mu.Unlock()

	totalToRun := len(toRunRemote)
	for _, idxs := range swarmByCluster {
		totalToRun += len(idxs)
	}
	if totalToRun > 0 {
		go s.runBatchAgentUpdate(job, toRunRemote, swarmByCluster)
	}
	return snapshot, totalToRun, nil
}

func (s *Server) handleStartBatchAgentUpdate(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req struct {
		NodeIDs []string `json:"node_ids"`
		Force   bool     `json:"force"`
	}
	_ = decodeJSON(r, &req)

	snapshot, totalToRun, err := s.startBatchAgentUpdate(r.Context(), req.NodeIDs, req.Force)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if totalToRun > 0 {
		s.audit(r, "node.batch_agent_update", "cluster", snapshot.ID, map[string]any{
			"target_version": s.version,
			"image":          s.cfg.AgentImage,
			"updating_count": totalToRun,
			"force":          req.Force,
		})
	}
	writeJSON(w, http.StatusOK, snapshot)
}

func (s *Server) handleGetAgentUpdateStatus(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	jobID := strings.TrimSpace(chi.URLParam(r, "jobId"))
	var job *AgentUpdateJob
	if jobID != "" {
		job = s.agentUpdates.getByID(jobID)
	} else {
		job = s.agentUpdates.getLatest()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"target_version": s.version,
		"agent_image":    s.cfg.AgentImage,
		"job":            job,
	})
}

func (s *Server) runBatchAgentUpdate(job *AgentUpdateJob, remoteIndices []int, swarmByCluster map[string][]int) {
	// Phase 1: Update standalone remote nodes first so any remote Swarm Manager finishes upgrading
	// before we trigger Swarm global member agent rollouts on that cluster.
	if len(remoteIndices) > 0 {
		sem := make(chan struct{}, 3)
		var wg sync.WaitGroup
		for _, idx := range remoteIndices {
			wg.Add(1)
			sem <- struct{}{}
			go func(i int) {
				defer wg.Done()
				defer func() { <-sem }()
				s.updateSingleAgentInJob(job, i)
			}(idx)
		}
		wg.Wait()
	}

	// Phase 2: Roll-update Swarm global tinypass-node-agent services across all targeted clusters.
	if len(swarmByCluster) > 0 {
		var wg sync.WaitGroup
		for clusterID, idxs := range swarmByCluster {
			wg.Add(1)
			go func(cid string, indices []int) {
				defer wg.Done()
				s.updateSwarmClusterAgentsInJob(job, cid, indices)
			}(clusterID, idxs)
		}
		wg.Wait()
	}
}

func (s *Server) updateSwarmClusterAgentsInJob(job *AgentUpdateJob, clusterNodeID string, indices []int) {
	updateAll := func(fn func(st *AgentNodeUpdateState)) {
		s.agentUpdates.mu.Lock()
		for _, idx := range indices {
			fn(job.Nodes[idx])
		}
		s.agentUpdates.recomputeLocked(job)
		s.agentUpdates.mu.Unlock()
	}
	updateOne := func(idx int, fn func(st *AgentNodeUpdateState)) {
		s.agentUpdates.mu.Lock()
		fn(job.Nodes[idx])
		s.agentUpdates.recomputeLocked(job)
		s.agentUpdates.mu.Unlock()
	}

	s.agentUpdates.mu.RLock()
	targetVersion := job.TargetVersion
	image := job.Image
	prevVersions := make(map[int]string, len(indices))
	memberKeys := make(map[int]string, len(indices))
	for _, idx := range indices {
		prevVersions[idx] = job.Nodes[idx].CurrentVersion
		memberKeys[idx] = job.Nodes[idx].NodeID
	}
	s.agentUpdates.mu.RUnlock()

	updateAll(func(st *AgentNodeUpdateState) {
		st.Status = "pulling"
		st.ProgressPct = 30
		st.Message = "正在触发 Swarm 全局节点 Agent 滚动更新 (" + image + ") ..."
	})

	opCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	node, nerr := s.store.GetNodeByID(opCtx, clusterNodeID)
	var swarmErr error
	if nerr != nil {
		swarmErr = nerr
	} else {
		info, ierr := s.hub.InspectNodeSwarm(opCtx, clusterNodeID)
		if ierr != nil {
			swarmErr = ierr
		} else {
			enrichSwarmClusterInfo(info, node)
			s.cacheSwarmClusterInfo(clusterNodeID, info)
			_, swarmErr = s.reconcileSwarmMemberAgentsForNodeOpts(opCtx, clusterNodeID, info, true)
		}
	}
	cancel()

	if swarmErr != nil {
		updateAll(func(st *AgentNodeUpdateState) {
			st.Status = "failed"
			st.ProgressPct = 100
			st.Error = swarmErr.Error()
			st.Message = "触发 Swarm 节点 Agent 滚动更新失败"
			st.FinishedAt = time.Now().Unix()
		})
		return
	}

	updateAll(func(st *AgentNodeUpdateState) {
		st.Status = "restarting"
		st.ProgressPct = 65
		st.Message = "Swarm 滚动更新已下发，等待各工作节点拉取镜像并重连..."
	})

	// Wait concurrently for every targeted Swarm member node to restart and report its updated version.
	var wg sync.WaitGroup
	for _, idx := range indices {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			mKey := memberKeys[i]
			prevVer := prevVersions[i]
			prevMatched := !isAgentVersionOutdated(prevVer, targetVersion)
			start := time.Now()
			sawOffline := false
			deadline := start.Add(90 * time.Second)
			for time.Now().Before(deadline) {
				time.Sleep(1500 * time.Millisecond)
				snap, ok := s.hub.GetSwarmMember(mKey)
				if !ok || !snap.Online {
					sawOffline = true
					updateOne(i, func(st *AgentNodeUpdateState) {
						st.Status = "verifying"
						st.ProgressPct = 82
						st.Message = "Swarm 节点 Agent 正在重建重启，等待重连..."
					})
					continue
				}
				curVer := snap.AgentVersion
				if !isAgentVersionOutdated(curVer, targetVersion) && (!prevMatched || sawOffline || time.Since(start) >= 12*time.Second) {
					updateOne(i, func(st *AgentNodeUpdateState) {
						st.Status = "succeeded"
						st.ProgressPct = 100
						st.NewVersion = curVer
						st.Message = fmt.Sprintf("Swarm 节点 Agent 更新成功，已上线 v%s", curVer)
						st.FinishedAt = time.Now().Unix()
					})
					return
				}
				if sawOffline && curVer != "" {
					updateOne(i, func(st *AgentNodeUpdateState) {
						st.Status = "succeeded"
						st.ProgressPct = 100
						st.NewVersion = curVer
						st.Message = fmt.Sprintf("Swarm 节点 Agent 已重启上线 (v%s)", curVer)
						st.FinishedAt = time.Now().Unix()
					})
					return
				}
				updateOne(i, func(st *AgentNodeUpdateState) {
					if st.ProgressPct < 90 {
						st.ProgressPct += 2
					}
					st.Status = "verifying"
					st.Message = "等待 Swarm 工作节点新版本 Agent 上线校验..."
				})
			}

			snap, ok := s.hub.GetSwarmMember(mKey)
			finalVer := prevVer
			online := false
			if ok && snap != nil {
				online = snap.Online
				if snap.AgentVersion != "" {
					finalVer = snap.AgentVersion
				}
			}
			if online && !isAgentVersionOutdated(finalVer, targetVersion) {
				updateOne(i, func(st *AgentNodeUpdateState) {
					st.Status = "succeeded"
					st.ProgressPct = 100
					st.NewVersion = finalVer
					st.Message = fmt.Sprintf("Swarm 节点 Agent 更新成功，已上线 v%s", finalVer)
					st.FinishedAt = time.Now().Unix()
				})
				return
			}
			updateOne(i, func(st *AgentNodeUpdateState) {
				st.Status = "failed"
				st.ProgressPct = 100
				st.NewVersion = finalVer
				st.Error = fmt.Sprintf("等待 Swarm 节点 Agent 重连超时（当前在线=%v，版本 v%s，期望 v%s）", online, finalVer, targetVersion)
				st.Message = "等待 Swarm 节点 Agent 上线校验超时"
				st.FinishedAt = time.Now().Unix()
			})
		}(idx)
	}
	wg.Wait()
}

func (s *Server) updateSingleAgentInJob(job *AgentUpdateJob, idx int) {
	updateState := func(fn func(st *AgentNodeUpdateState)) {
		s.agentUpdates.mu.Lock()
		fn(job.Nodes[idx])
		s.agentUpdates.recomputeLocked(job)
		s.agentUpdates.mu.Unlock()
	}

	s.agentUpdates.mu.RLock()
	nodeID := job.Nodes[idx].NodeID
	prevVersion := job.Nodes[idx].CurrentVersion
	targetVersion := job.TargetVersion
	image := job.Image
	s.agentUpdates.mu.RUnlock()

	updateState(func(st *AgentNodeUpdateState) {
		st.Status = "pulling"
		st.ProgressPct = 25
		st.Message = "正在拉取最新镜像 " + image + " ..."
	})

	pullCtx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	var streamedLines int
	lines, err := s.hub.UpdateNodeAgentWithLogs(pullCtx, nodeID, image, func(line string) {
		updateState(func(st *AgentNodeUpdateState) {
			streamedLines++
			if len(st.Logs) < 80 {
				st.Logs = append(st.Logs, line)
			}
			// Advance progress smoothly from 25% -> 65% as pull lines stream in
			if st.ProgressPct < 65 {
				next := 25 + streamedLines*2
				if next > 65 {
					next = 65
				}
				st.ProgressPct = next
			}
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				st.Message = trimmed
			}
		})
	})
	cancel()

	if err != nil {
		updateState(func(st *AgentNodeUpdateState) {
			st.Status = "failed"
			st.ProgressPct = 100
			st.Error = err.Error()
			st.Message = "更新指令执行失败"
			if len(st.Logs) == 0 && len(lines) > 0 {
				st.Logs = append(st.Logs, lines...)
			}
			st.FinishedAt = time.Now().Unix()
		})
		return
	}

	updateState(func(st *AgentNodeUpdateState) {
		st.Status = "restarting"
		st.ProgressPct = 75
		st.Message = "镜像拉取完成，正在重建并重启 Agent 容器..."
		if len(st.Logs) == 0 && len(lines) > 0 {
			st.Logs = append(st.Logs, lines...)
		}
	})

	// Wait for the helper updater container to recreate tinypass-agent (it sleeps 3s before replacing)
	// and verify the agent reconnects with the updated version.
	prevMatchedTarget := !isAgentVersionOutdated(prevVersion, targetVersion)
	restartStart := time.Now()
	sawOffline := false
	deadline := restartStart.Add(75 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(1500 * time.Millisecond)
		online := s.hub.IsNodeOnline(nodeID)
		if !online {
			sawOffline = true
			updateState(func(st *AgentNodeUpdateState) {
				st.Status = "verifying"
				st.ProgressPct = 85
				st.Message = "Agent 正在重启，等待重新上线..."
			})
			continue
		}
		node, nerr := s.store.GetNodeByID(context.Background(), nodeID)
		if nerr != nil {
			continue
		}
		// Match target version (for forced same-version refresh, wait until agent restarts or settle window passes)
		if !isAgentVersionOutdated(node.AgentVersion, targetVersion) && (!prevMatchedTarget || sawOffline || time.Since(restartStart) >= 12*time.Second) {
			updateState(func(st *AgentNodeUpdateState) {
				st.Status = "succeeded"
				st.ProgressPct = 100
				st.NewVersion = node.AgentVersion
				st.Message = fmt.Sprintf("更新成功，已上线 v%s", node.AgentVersion)
				st.FinishedAt = time.Now().Unix()
			})
			return
		}
		if sawOffline && node.AgentVersion != "" {
			if normalizeVersion(node.AgentVersion) != normalizeVersion(prevVersion) {
				updateState(func(st *AgentNodeUpdateState) {
					st.Status = "succeeded"
					st.ProgressPct = 100
					st.NewVersion = node.AgentVersion
					st.Message = fmt.Sprintf("Agent 已重启并更新至 v%s", node.AgentVersion)
					st.FinishedAt = time.Now().Unix()
				})
				return
			}
			// Reconnected after restart with the same image/version (e.g. image tag already matched)
			updateState(func(st *AgentNodeUpdateState) {
				st.Status = "succeeded"
				st.ProgressPct = 100
				st.NewVersion = node.AgentVersion
				st.Message = fmt.Sprintf("Agent 已重启上线 (v%s)", node.AgentVersion)
				st.FinishedAt = time.Now().Unix()
			})
			return
		}
		updateState(func(st *AgentNodeUpdateState) {
			if st.ProgressPct < 90 {
				st.ProgressPct += 2
			}
			st.Status = "verifying"
			st.Message = "等待新版本 Agent 重建并上线校验..."
		})
	}

	// Timed out waiting for version verification
	node, _ := s.store.GetNodeByID(context.Background(), nodeID)
	finalVer := prevVersion
	if node != nil && node.AgentVersion != "" {
		finalVer = node.AgentVersion
	}
	if s.hub.IsNodeOnline(nodeID) && !isAgentVersionOutdated(finalVer, targetVersion) {
		updateState(func(st *AgentNodeUpdateState) {
			st.Status = "succeeded"
			st.ProgressPct = 100
			st.NewVersion = finalVer
			st.Message = fmt.Sprintf("更新成功，已上线 v%s", finalVer)
			st.FinishedAt = time.Now().Unix()
		})
		return
	}
	updateState(func(st *AgentNodeUpdateState) {
		st.Status = "failed"
		st.ProgressPct = 100
		st.NewVersion = finalVer
		st.Error = fmt.Sprintf("等待新版本上线超时（当前在线=%v，版本 v%s，期望 v%s）", s.hub.IsNodeOnline(nodeID), finalVer, targetVersion)
		st.Message = "等待节点重连校验超时"
		st.FinishedAt = time.Now().Unix()
	})
}
