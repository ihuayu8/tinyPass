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

	allNodes, err := s.store.ListNodes(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	filterSet := map[string]bool{}
	for _, id := range req.NodeIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			filterSet[trimmed] = true
		}
	}

	if len(filterSet) == 0 && !req.Force {
		if active := s.agentUpdates.getLatest(); active != nil && active.Status == "running" {
			writeJSON(w, http.StatusOK, active)
			return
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

	now := time.Now().Unix()
	job := &AgentUpdateJob{
		ID:            store.NewID(),
		Status:        "running",
		TargetVersion: s.version,
		Image:         s.cfg.AgentImage,
		StartedAt:     now,
		Nodes:         make([]*AgentNodeUpdateState, 0, len(targets)),
	}

	var toRun []int
	for _, n := range targets {
		st := &AgentNodeUpdateState{
			NodeID:         n.ID,
			NodeName:       n.Name,
			CurrentVersion: n.AgentVersion,
			TargetVersion:  s.version,
			StartedAt:      now,
		}
		online := s.hub.IsNodeOnline(n.ID)
		outdated := isAgentVersionOutdated(n.AgentVersion, s.version)
		switch {
		case !req.Force && !outdated:
			st.Status = "up_to_date"
			st.ProgressPct = 100
			st.NewVersion = n.AgentVersion
			st.Message = "已是最新版本，无需更新"
			st.FinishedAt = now
		case !online:
			st.Status = "skipped"
			st.ProgressPct = 100
			st.Message = "节点当前离线，无法远程更新"
			st.FinishedAt = now
		default:
			st.Status = "queued"
			st.ProgressPct = 10
			st.Message = "等待下发更新指令..."
			toRun = append(toRun, len(job.Nodes))
		}
		job.Nodes = append(job.Nodes, st)
	}

	s.agentUpdates.mu.Lock()
	s.agentUpdates.recomputeLocked(job)
	s.agentUpdates.jobs[job.ID] = job
	s.agentUpdates.latestID = job.ID
	// Keep memory bounded to last 10 jobs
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

	if len(toRun) > 0 {
		s.audit(r, "node.batch_agent_update", "cluster", job.ID, map[string]any{
			"target_version": s.version,
			"image":          s.cfg.AgentImage,
			"updating_count": len(toRun),
			"force":          req.Force,
		})
		go s.runBatchAgentUpdate(job, toRun)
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

func (s *Server) runBatchAgentUpdate(job *AgentUpdateJob, indices []int) {
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for _, idx := range indices {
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
