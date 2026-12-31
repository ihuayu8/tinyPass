package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/monitor"
	"github.com/tinypass/tinypass/internal/netutil"
	"github.com/tinypass/tinypass/internal/store"
)

// SwarmSwitchMemberPlan previews how a single Swarm member will be reconfigured when switching network modes.
type SwarmSwitchMemberPlan struct {
	SwarmNodeID    string `json:"swarm_node_id"`
	Hostname       string `json:"hostname"`
	Role           string `json:"role"` // manager | worker
	IsSelf         bool   `json:"is_self"`
	State          string `json:"state"`
	CurrentAddr    string `json:"current_addr"`
	PublicIP       string `json:"public_ip,omitempty"`
	PrivateIP      string `json:"private_ip,omitempty"`
	TargetAddr     string `json:"target_addr"`
	DataPathAddr   string `json:"data_path_addr,omitempty"`
	AgentRPCID     string `json:"agent_rpc_id,omitempty"`
	AgentOnline    bool   `json:"agent_online"`
	CanAutoRejoin  bool   `json:"can_auto_rejoin"`
	AgentVersion   string `json:"agent_version,omitempty"`
	UnavailableMsg string `json:"unavailable_msg,omitempty"`
}

// SwarmSwitchPlan is returned by GET /api/v1/nodes/{id}/swarm/switch-mode/plan so the user
// can inspect and optionally override target IPs before starting an automated mode switch.
type SwarmSwitchPlan struct {
	ClusterNodeID    string                  `json:"cluster_node_id"`
	ClusterName      string                  `json:"cluster_name"`
	CurrentMode      string                  `json:"current_mode"`
	TargetMode       string                  `json:"target_mode"`
	StatefulServices []string                `json:"stateful_services,omitempty"`
	Members          []SwarmSwitchMemberPlan `json:"members"`
}

// SwarmSwitchMemberStatus tracks real-time progress for a single node during a Swarm mode switch.
type SwarmSwitchMemberStatus struct {
	SwarmNodeID   string `json:"swarm_node_id"`
	NewNodeID     string `json:"new_node_id,omitempty"`
	Hostname      string `json:"hostname"`
	Role          string `json:"role"`
	IsSelf        bool   `json:"is_self"`
	PreviousAddr  string `json:"previous_addr"`
	TargetAddr    string `json:"target_addr"`
	ActualAddr    string `json:"actual_addr,omitempty"`
	Status        string `json:"status"` // pending | reinitializing | rejoining | verifying | succeeded | manual_required | failed
	Message       string `json:"message"`
	Error         string `json:"error,omitempty"`
	ManualCommand string `json:"manual_command,omitempty"`
}

// SwarmSwitchJob represents an automated Swarm public/private cluster re-initialization job.
type SwarmSwitchJob struct {
	ID             string                     `json:"id"`
	ClusterNodeID  string                     `json:"cluster_node_id"`
	ClusterName    string                     `json:"cluster_name"`
	TargetMode     string                     `json:"target_mode"` // public | private
	ManagerAddr    string                     `json:"manager_addr"`
	Status         string                     `json:"status"` // running | completed | partial | failed
	ProgressPct    int                        `json:"progress_pct"`
	Message        string                     `json:"message"`
	Error          string                     `json:"error,omitempty"`
	CleanedOldIDs  []string                   `json:"cleaned_old_ids,omitempty"`
	Logs           []string                   `json:"logs"`
	Members        []*SwarmSwitchMemberStatus `json:"members"`
	StartedAt      int64                      `json:"started_at"`
	FinishedAt     int64                      `json:"finished_at,omitempty"`
	Swarm          *docker.SwarmClusterInfo   `json:"swarm,omitempty"`
}

type swarmSwitchTracker struct {
	mu          sync.RWMutex
	latestByCl  map[string]string
	jobs        map[string]*SwarmSwitchJob
}

func newSwarmSwitchTracker() *swarmSwitchTracker {
	return &swarmSwitchTracker{
		latestByCl: make(map[string]string),
		jobs:       make(map[string]*SwarmSwitchJob),
	}
}

func (t *swarmSwitchTracker) cloneJob(j *SwarmSwitchJob) *SwarmSwitchJob {
	if j == nil {
		return nil
	}
	cp := *j
	if len(j.Logs) > 0 {
		cp.Logs = append([]string(nil), j.Logs...)
	}
	if len(j.CleanedOldIDs) > 0 {
		cp.CleanedOldIDs = append([]string(nil), j.CleanedOldIDs...)
	}
	cp.Members = make([]*SwarmSwitchMemberStatus, len(j.Members))
	for i, m := range j.Members {
		mc := *m
		cp.Members[i] = &mc
	}
	if j.Swarm != nil {
		sw := *j.Swarm
		cp.Swarm = &sw
	}
	return &cp
}

func (t *swarmSwitchTracker) getLatestForCluster(clusterNodeID string) *SwarmSwitchJob {
	t.mu.RLock()
	defer t.mu.RUnlock()
	id := t.latestByCl[clusterNodeID]
	if id == "" {
		return nil
	}
	return t.cloneJob(t.jobs[id])
}

func (t *swarmSwitchTracker) getByID(id string) *SwarmSwitchJob {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.cloneJob(t.jobs[id])
}

// selectActiveSwarmMembers returns the Swarm cluster members eligible for WireGuard setup or
// Swarm network reconfiguration: always includes self and ready nodes, plus any down/unknown/disconnected
// member whose tinyPass Agent is currently online (so broken WireGuard/Swarm links can be repaired
// automatically instead of skipping or deleting live hosts). Duplicate entries sharing the same
// hostname are deduplicated by preferring self > ready+online > ready > down+online.
func selectActiveSwarmMembers(nodes []docker.SwarmNodeInfo, bySwarmID map[string]ServerMonitorItem, isOnline func(string) bool) []docker.SwarmNodeInfo {
	rankOf := func(sn docker.SwarmNodeInfo) (include bool, rank int) {
		item, hasItem := bySwarmID[sn.ID]
		agentOnline := hasItem && item.ID != "" && isOnline != nil && isOnline(item.ID)
		if sn.IsSelf {
			return true, 4
		}
		if sn.State == "ready" {
			if agentOnline {
				return true, 3
			}
			return true, 2
		}
		if agentOnline {
			return true, 1
		}
		return false, 0
	}

	type candidate struct {
		node docker.SwarmNodeInfo
		rank int
		idx  int
	}
	chosenByKey := make(map[string]candidate, len(nodes))
	order := make([]string, 0, len(nodes))
	for i, sn := range nodes {
		ok, rank := rankOf(sn)
		if !ok {
			continue
		}
		key := "id:" + sn.ID
		if h := strings.ToLower(strings.TrimSpace(sn.Hostname)); h != "" {
			key = "host:" + h
		}
		if prev, exists := chosenByKey[key]; exists {
			if rank > prev.rank {
				chosenByKey[key] = candidate{node: sn, rank: rank, idx: prev.idx}
			}
		} else {
			chosenByKey[key] = candidate{node: sn, rank: rank, idx: i}
			order = append(order, key)
		}
	}

	out := make([]docker.SwarmNodeInfo, 0, len(order))
	for _, k := range order {
		out = append(out, chosenByKey[k].node)
	}
	return out
}

func (s *Server) buildSwarmSwitchPlan(ctx context.Context, node *store.Node, sw *docker.SwarmClusterInfo, mode string) *SwarmSwitchPlan {
	allNodes, _ := s.store.ListNodes(ctx)
	allNodes = store.FilterVisibleNodes(allNodes)
	agg := s.aggregateSwarm(*node, allNodes, monitor.LiveSnapshot{}, sw)
	bySwarmID := make(map[string]ServerMonitorItem, len(agg.MemberServers))
	for _, ms := range agg.MemberServers {
		if ms.SwarmNodeID != "" {
			bySwarmID[ms.SwarmNodeID] = ms
		}
	}

	plan := &SwarmSwitchPlan{
		ClusterNodeID: node.ID,
		ClusterName:   node.Name,
		CurrentMode:   docker.DetectSwarmNetworkMode(sw),
		TargetMode:    mode,
		Members:       make([]SwarmSwitchMemberPlan, 0, len(sw.SwarmNodes)),
	}

	// Identify stateful services (databases or services with volumes/file mounts) to warn the user.
	if svcs, err := s.store.ListAllServices(ctx, node.ID); err == nil {
		for _, sv := range svcs {
			if sv.Type == "compose" {
				continue
			}
			if sv.DBEngine != "" || len(sv.Volumes) > 0 {
				plan.StatefulServices = append(plan.StatefulServices, sv.Name)
			}
		}
	}

	selected := selectActiveSwarmMembers(sw.SwarmNodes, bySwarmID, s.hub.IsNodeOnline)
	for _, sn := range selected {
		item, hasItem := bySwarmID[sn.ID]
		pubIP := netutil.PreferPublicIPv4(item.PublicIP, sn.Addr)
		privIP := netutil.PrivateIP(item.PrivateIP)
		if privIP == "" {
			privIP = netutil.PrivateIP(item.SystemInfo.PrivateIP)
		}
		if privIP == "" {
			privIP = netutil.PrivateIP(sn.Addr)
		}
		if sn.IsSelf {
			pubIP = netutil.PreferPublicIPv4(node.PublicIP(), pubIP)
			if p := netutil.PrivateIP(node.SystemInfo.PrivateIP); p != "" {
				privIP = p
			}
		}

		target := pubIP
		if mode == "private" {
			target = privIP
		}

		rpcID := ""
		agentOnline := false
		canAuto := false
		agentVer := ""
		unavailMsg := ""

		if sn.IsSelf {
			rpcID = node.ID
			agentOnline = s.hub.IsNodeOnline(node.ID)
			canAuto = agentOnline
			agentVer = node.AgentVersion
			if !agentOnline {
				unavailMsg = "管理节点 Agent 离线"
			}
		} else if hasItem {
			rpcID = item.ID
			agentOnline = s.hub.IsNodeOnline(rpcID)
			agentVer = item.AgentVersion
			if !agentOnline {
				unavailMsg = "成员节点 Agent 未在线，切换后将提供手动重连命令"
			} else if !s.hub.SupportsSwarmRejoin(rpcID) {
				unavailMsg = "该成员 Agent 版本较旧，不支持自动重连；建议先执行「一键更新版本」或切换后手动执行命令"
			} else {
				canAuto = true
			}
		} else {
			unavailMsg = "未检测到该节点的 Agent 连接，切换后将提供手动重连命令"
		}

		if target == "" && unavailMsg == "" {
			if mode == "public" {
				unavailMsg = "未探测到公网 IP，请手动填写目标 IP"
			} else {
				unavailMsg = "未探测到内网 IP，请手动填写目标 IP"
			}
		}

		hostname := sn.Hostname
		if hostname == "" && hasItem {
			hostname = item.NodeName
		}

		plan.Members = append(plan.Members, SwarmSwitchMemberPlan{
			SwarmNodeID:    sn.ID,
			Hostname:       hostname,
			Role:           sn.Role,
			IsSelf:         sn.IsSelf,
			State:          sn.State,
			CurrentAddr:    sn.Addr,
			PublicIP:       pubIP,
			PrivateIP:      privIP,
			TargetAddr:     target,
			AgentRPCID:     rpcID,
			AgentOnline:    agentOnline,
			CanAutoRejoin:  canAuto,
			AgentVersion:   agentVer,
			UnavailableMsg: unavailMsg,
		})
	}
	return plan
}

func (s *Server) handleGetSwarmSwitchPlan(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	nodeID := chi.URLParam(r, "id")
	node, err := s.store.GetNodeByID(r.Context(), nodeID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	mode := normalizeSwarmNetworkMode(r.URL.Query().Get("mode"))
	if mode == "" {
		mode = "public"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	sw, err := s.hub.InspectNodeSwarm(ctx, nodeID)
	if err != nil {
		writeMigrateErr(w, err)
		return
	}
	if sw.LocalNodeState != "active" || !sw.ControlAvailable {
		writeErr(w, http.StatusBadRequest, "仅支持在活跃的 Swarm Manager 节点上规划集群网络切换")
		return
	}
	enrichSwarmClusterInfo(sw, node)
	s.cacheSwarmClusterInfo(nodeID, sw)
	plan := s.buildSwarmSwitchPlan(ctx, node, sw, mode)
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) handleGetSwarmSwitchStatus(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	nodeID := chi.URLParam(r, "id")
	jobID := strings.TrimSpace(r.URL.Query().Get("job_id"))
	var job *SwarmSwitchJob
	if jobID != "" {
		job = s.swarmSwitches.getByID(jobID)
	} else {
		job = s.swarmSwitches.getLatestForCluster(nodeID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job})
}

func (s *Server) handleSwitchSwarmNetworkMode(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	nodeID := chi.URLParam(r, "id")
	node, err := s.store.GetNodeByID(r.Context(), nodeID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	var req struct {
		Mode                 string            `json:"mode"` // public | private
		ManagerAdvertiseAddr string            `json:"manager_advertise_addr"`
		MemberAdvertiseAddrs map[string]string `json:"member_advertise_addrs"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	mode := normalizeSwarmNetworkMode(req.Mode)
	if mode == "" {
		writeErr(w, http.StatusBadRequest, "mode 必须为 public（公网集群）或 private（内网集群）")
		return
	}

	if active := s.swarmSwitches.getLatestForCluster(nodeID); active != nil && active.Status == "running" {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "该集群正在执行网络模式切换，请等待当前任务完成",
			"job":   active,
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	sw, err := s.hub.InspectNodeSwarm(ctx, nodeID)
	if err != nil {
		writeMigrateErr(w, err)
		return
	}
	if sw.LocalNodeState != "active" || !sw.ControlAvailable {
		writeErr(w, http.StatusBadRequest, "仅支持在活跃的 Swarm Manager 节点上切换公网/内网集群模式")
		return
	}
	enrichSwarmClusterInfo(sw, node)
	plan := s.buildSwarmSwitchPlan(ctx, node, sw, mode)

	// Apply explicit IP overrides and validate Manager target IP before touching Swarm.
	var mgrIP string
	for i := range plan.Members {
		m := &plan.Members[i]
		if m.IsSelf {
			if ov := strings.TrimSpace(req.ManagerAdvertiseAddr); ov != "" {
				m.TargetAddr = stripPortFromIP(ov)
			} else if ov := strings.TrimSpace(req.MemberAdvertiseAddrs[m.SwarmNodeID]); ov != "" {
				m.TargetAddr = stripPortFromIP(ov)
			}
			mgrIP = m.TargetAddr
		} else if ov := strings.TrimSpace(req.MemberAdvertiseAddrs[m.SwarmNodeID]); ov != "" {
			m.TargetAddr = stripPortFromIP(ov)
		}
	}
	if mgrIP == "" || netutil.IsLoopbackOrUnspecified(mgrIP) {
		writeErr(w, http.StatusBadRequest, "管理节点目标通告 IP 无效或为空，请手动指定可互通的公网或内网 IP")
		return
	}
	if mode == "public" && netutil.PublicIP(mgrIP) == "" {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("公网集群模式下管理节点地址 %s 不是有效公网 IP", mgrIP))
		return
	}
	if mode == "private" && netutil.PrivateIP(mgrIP) == "" {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("内网集群模式下管理节点地址 %s 不是有效内网 IP", mgrIP))
		return
	}

	now := time.Now().Unix()
	job := &SwarmSwitchJob{
		ID:            store.NewID(),
		ClusterNodeID: nodeID,
		ClusterName:   node.Name,
		TargetMode:    mode,
		ManagerAddr:   net.JoinHostPort(mgrIP, "2377"),
		Status:        "running",
		ProgressPct:   10,
		Message:       fmt.Sprintf("正在启动 %s 集群切换（Manager 目标地址 %s）...", modeLabelZh(mode), mgrIP),
		Logs:          []string{fmt.Sprintf("开始将集群 %s 切换为%s，Manager 目标通告地址：%s", node.Name, modeLabelZh(mode), mgrIP)},
		Members:       make([]*SwarmSwitchMemberStatus, 0, len(plan.Members)),
		StartedAt:     now,
	}
	for _, m := range plan.Members {
		msg := "等待 Manager 完成原地重建..."
		if m.IsSelf {
			msg = "准备执行 --force-new-cluster 原地重建..."
		}
		job.Members = append(job.Members, &SwarmSwitchMemberStatus{
			SwarmNodeID:  m.SwarmNodeID,
			Hostname:     m.Hostname,
			Role:         m.Role,
			IsSelf:       m.IsSelf,
			PreviousAddr: m.CurrentAddr,
			TargetAddr:   m.TargetAddr,
			Status:       "pending",
			Message:      msg,
		})
	}

	// Serialize registration with WireGuard jobs. Always take the mesh lock first.
	s.wgMeshes.mu.RLock()
	if s.wgMeshes.busyLocked(nodeID) {
		s.wgMeshes.mu.RUnlock()
		writeErr(w, http.StatusConflict, "该集群正在组网或修复 Manager，暂时无法切换 Swarm 网络")
		return
	}
	s.swarmSwitches.mu.Lock()
	if active := s.swarmSwitches.jobs[s.swarmSwitches.latestByCl[nodeID]]; active != nil && active.Status == "running" {
		s.swarmSwitches.mu.Unlock()
		s.wgMeshes.mu.RUnlock()
		writeErr(w, http.StatusConflict, "该集群已有 Swarm 网络切换任务在运行")
		return
	}
	s.swarmSwitches.jobs[job.ID] = job
	s.swarmSwitches.latestByCl[nodeID] = job.ID
	if len(s.swarmSwitches.jobs) > 16 {
		for k, v := range s.swarmSwitches.jobs {
			if k != job.ID && v.Status != "running" {
				delete(s.swarmSwitches.jobs, k)
				if len(s.swarmSwitches.jobs) <= 16 {
					break
				}
			}
		}
	}
	snap := s.swarmSwitches.cloneJob(job)
	s.swarmSwitches.mu.Unlock()
	s.wgMeshes.mu.RUnlock()

	s.audit(r, "swarm.switch_mode", "node", nodeID, map[string]any{
		"name":         node.Name,
		"mode":         mode,
		"manager_addr": mgrIP,
		"members":      len(plan.Members),
		"job_id":       job.ID,
	})

	go s.runSwarmSwitchJob(job, node, plan, sw)
	writeJSON(w, http.StatusAccepted, snap)
}

func stripPortFromIP(raw string) string {
	raw = strings.TrimSpace(raw)
	if host, _, err := net.SplitHostPort(raw); err == nil {
		raw = host
	}
	return strings.Trim(raw, "[]")
}

func modeLabelZh(mode string) string {
	if mode == "private" {
		return "内网集群"
	}
	return "公网集群"
}

func buildManualRejoinCommand(token, memberAddr, dataPathAddr, managerAddr string) string {
	parts := []string{
		"docker swarm leave --force && docker swarm join",
		"--token", token,
		"--listen-addr 0.0.0.0:2377",
	}
	if memberAddr != "" {
		parts = append(parts, "--advertise-addr", memberAddr)
	}
	if dp := strings.TrimSpace(dataPathAddr); dp != "" {
		parts = append(parts, "--data-path-addr", dp)
	}
	parts = append(parts, managerAddr)
	return strings.Join(parts, " ")
}

// verifySwarmManager checks Docker's own Raft endpoint. The node IP and a
// usable join token can both look correct while Raft still has an old address.
// Require a specific port only when we set one during a switch.
func verifySwarmManager(info *docker.SwarmClusterInfo, target string) error {
	if info == nil || info.LocalNodeState != "active" || !info.ControlAvailable {
		return errors.New("未能确认 Swarm Manager 已就绪")
	}
	addr := info.SelfManagerAddr()
	if addr == "" {
		return fmt.Errorf("Docker 未返回本机 ManagerStatus.Addr，无法验证目标地址 %s", target)
	}
	endpoint, err := netip.ParseAddrPort(addr)
	if err != nil || endpoint.Port() == 0 || netutil.IsLoopbackOrUnspecified(addr) ||
		(endpoint.String() != target && endpoint.Addr().String() != target) {
		return fmt.Errorf("Docker 返回的 ManagerStatus.Addr 为 %s，期望 %s", addr, target)
	}
	return nil
}

func (s *Server) runSwarmSwitchJob(job *SwarmSwitchJob, clusterNode *store.Node, plan *SwarmSwitchPlan, preSwarm *docker.SwarmClusterInfo) {
	update := func(fn func(j *SwarmSwitchJob)) {
		s.swarmSwitches.mu.Lock()
		fn(job)
		s.swarmSwitches.mu.Unlock()
	}
	appendLog := func(line string) {
		update(func(j *SwarmSwitchJob) {
			j.Logs = append(j.Logs, line)
		})
	}

	// Collect all non-self pre-switch Swarm node IDs so we can distinguish newly rejoined members
	// and cleanly remove leftover Down records at the end.
	preOldIDs := map[string]bool{}
	for _, sn := range preSwarm.SwarmNodes {
		if !sn.IsSelf && sn.ID != "" {
			preOldIDs[sn.ID] = true
		}
	}

	var mgrPlan *SwarmSwitchMemberPlan
	mgrIdx := -1
	for i := range plan.Members {
		if plan.Members[i].IsSelf {
			mgrPlan = &plan.Members[i]
			mgrIdx = i
			break
		}
	}
	if mgrPlan == nil {
		update(func(j *SwarmSwitchJob) {
			j.Status = "failed"
			j.ProgressPct = 100
			j.Error = "未在集群成员中找到当前 Manager 节点"
			j.Message = "切换失败"
			j.FinishedAt = time.Now().Unix()
		})
		return
	}
	mgrIP := mgrPlan.TargetAddr
	mgrEndpoint := net.JoinHostPort(mgrIP, "2377")

	// ---- Step 1: Rebuild Manager Raft quorum in-place with ForceNewCluster ----
	update(func(j *SwarmSwitchJob) {
		j.ProgressPct = 20
		j.Message = fmt.Sprintf("步骤 1/4：正在 Manager (%s) 执行 --force-new-cluster 重建...", mgrPlan.Hostname)
		j.Members[mgrIdx].Status = "reinitializing"
		j.Members[mgrIdx].Message = fmt.Sprintf("正在使用 %s 原地重建 Swarm Manager...", mgrIP)
	})
	appendLog(fmt.Sprintf("[1/4] Manager %s 执行 force-new-cluster (--advertise-addr %s)...", mgrPlan.Hostname, mgrIP))

	initCtx, initCancel := context.WithTimeout(context.Background(), 40*time.Second)
	initErr := s.hub.ExecuteNodeSwarmAction(initCtx, clusterNode.ID, docker.SwarmActionRequest{
		Action:          "init",
		ListenAddr:      "0.0.0.0:2377",
		AdvertiseAddr:   mgrIP,
		DataPathAddr:    mgrPlan.DataPathAddr,
		ForceNewCluster: true,
	})
	initCancel()
	if initErr != nil {
		update(func(j *SwarmSwitchJob) {
			j.Status = "failed"
			j.ProgressPct = 100
			j.Error = "Manager 重建失败: " + initErr.Error()
			j.Message = "Manager 原地重建失败，所有 Worker 未被改动"
			j.Members[mgrIdx].Status = "failed"
			j.Members[mgrIdx].Error = initErr.Error()
			j.Members[mgrIdx].Message = "重建失败"
			j.Logs = append(j.Logs, "ERROR: Manager 重建失败: "+initErr.Error())
			j.FinishedAt = time.Now().Unix()
		})
		return
	}

	// Let Raft settle before telling workers to leave their current cluster.
	var rebuilt *docker.SwarmClusterInfo
	var inspectErr error
	for attempt := 0; attempt < 6; attempt++ {
		time.Sleep(1500 * time.Millisecond)
		iCtx, iCancel := context.WithTimeout(context.Background(), 12*time.Second)
		rebuilt, inspectErr = s.hub.InspectNodeSwarm(iCtx, clusterNode.ID)
		iCancel()
		if inspectErr != nil {
			continue
		}
		if inspectErr = verifySwarmManager(rebuilt, mgrEndpoint); inspectErr != nil {
			continue
		}
		if rebuilt.WorkerToken == "" {
			inspectErr = errors.New("Manager 重建后未能读取新的 Join Token")
			continue
		}
		break
	}
	if inspectErr != nil {
		msg := "Manager 重建后校验失败，未执行成员重连或清理。"
		if rebuilt != nil {
			enrichSwarmClusterInfo(rebuilt, clusterNode)
			s.attachSwarmWireGuardAndNAT(context.Background(), clusterNode, rebuilt)
			s.cacheSwarmClusterInfo(clusterNode.ID, rebuilt)
		}
		update(func(j *SwarmSwitchJob) {
			j.Status = "failed"
			j.ProgressPct = 100
			j.Error = inspectErr.Error()
			j.Message = msg
			j.Swarm = rebuilt
			j.Members[mgrIdx].Status = "failed"
			j.Members[mgrIdx].Error = j.Error
			j.Members[mgrIdx].Message = "Manager 地址或加入令牌校验失败"
			if rebuilt != nil {
				j.Members[mgrIdx].ActualAddr = stripPortFromIP(rebuilt.SelfManagerAddr())
			}
			j.Logs = append(j.Logs, "ERROR: "+msg+j.Error)
			j.FinishedAt = time.Now().Unix()
		})
		return
	}

	enrichSwarmClusterInfo(rebuilt, clusterNode)
	s.cacheSwarmClusterInfo(clusterNode.ID, rebuilt)
	_ = s.store.SetSetting(context.Background(), "node_swarm_mode:"+clusterNode.ID, plan.TargetMode)

	update(func(j *SwarmSwitchJob) {
		j.ProgressPct = 40
		j.Members[mgrIdx].Status = "succeeded"
		j.Members[mgrIdx].NewNodeID = rebuilt.NodeID
		j.Members[mgrIdx].ActualAddr = mgrIP
		j.Members[mgrIdx].Message = fmt.Sprintf("Manager 已切换至 %s", rebuilt.SelfManagerAddr())
		j.Logs = append(j.Logs, fmt.Sprintf("[1/4] Manager 重建完成，已验证 ManagerStatus.Addr=%s 并获取新加入令牌", rebuilt.SelfManagerAddr()))
	})

	// ---- Step 2: Rejoin all other cluster members via their Agents in parallel ----
	otherIndices := make([]int, 0, len(plan.Members))
	for i := range plan.Members {
		if !plan.Members[i].IsSelf {
			otherIndices = append(otherIndices, i)
		}
	}

	verifyingIndices := make([]int, 0, len(otherIndices))
	var verifyMu sync.Mutex

	if len(otherIndices) > 0 {
		update(func(j *SwarmSwitchJob) {
			j.ProgressPct = 50
			j.Message = fmt.Sprintf("步骤 2/4：正在通过 Agent 自动重连 %d 台成员节点...", len(otherIndices))
		})
		var wg sync.WaitGroup
		for _, idx := range otherIndices {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				m := plan.Members[i]
				tok := rebuilt.WorkerToken
				if strings.EqualFold(m.Role, "manager") && rebuilt.ManagerToken != "" {
					tok = rebuilt.ManagerToken
				}
				manualCmd := buildManualRejoinCommand(tok, m.TargetAddr, m.DataPathAddr, mgrEndpoint)

				if m.TargetAddr == "" || netutil.IsLoopbackOrUnspecified(m.TargetAddr) {
					update(func(j *SwarmSwitchJob) {
						j.Members[i].Status = "manual_required"
						j.Members[i].Error = "缺少有效的目标通告 IP"
						j.Members[i].Message = "请手动执行重连命令"
						j.Members[i].ManualCommand = manualCmd
						j.Logs = append(j.Logs, fmt.Sprintf("[2/4] 跳过 %s：缺少有效的目标 IP", m.Hostname))
					})
					return
				}
				if !m.CanAutoRejoin || m.AgentRPCID == "" {
					reason := m.UnavailableMsg
					if reason == "" {
						reason = "成员节点 Agent 离线或不支持自动重连"
					}
					update(func(j *SwarmSwitchJob) {
						j.Members[i].Status = "manual_required"
						j.Members[i].Error = reason
						j.Members[i].Message = "需手动执行重连命令"
						j.Members[i].ManualCommand = manualCmd
						j.Logs = append(j.Logs, fmt.Sprintf("[2/4] %s 需手动重连：%s", m.Hostname, reason))
					})
					return
				}

				update(func(j *SwarmSwitchJob) {
					j.Members[i].Status = "rejoining"
					j.Members[i].Message = fmt.Sprintf("正在下发原子重连指令 (--advertise-addr %s)...", m.TargetAddr)
				})

				rCtx, rCancel := context.WithTimeout(context.Background(), 35*time.Second)
				rerr := s.hub.ExecuteNodeSwarmAction(rCtx, m.AgentRPCID, docker.SwarmActionRequest{
					Action:        "rejoin",
					RemoteAddrs:   []string{mgrEndpoint},
					JoinToken:     tok,
					ListenAddr:    "0.0.0.0:2377",
					AdvertiseAddr: m.TargetAddr,
					DataPathAddr:  m.DataPathAddr,
				})
				rCancel()
				if rerr != nil {
					update(func(j *SwarmSwitchJob) {
						j.Members[i].Status = "failed"
						j.Members[i].Error = rerr.Error()
						j.Members[i].Message = "Agent 执行重连失败，可使用手动命令补救"
						j.Members[i].ManualCommand = manualCmd
						j.Logs = append(j.Logs, fmt.Sprintf("ERROR: %s 自动重连失败: %v", m.Hostname, rerr))
					})
					return
				}

				update(func(j *SwarmSwitchJob) {
					j.Members[i].Status = "verifying"
					j.Members[i].Message = "重连指令已下发，等待节点以新地址加入集群..."
					j.Members[i].ManualCommand = manualCmd
					j.Logs = append(j.Logs, fmt.Sprintf("[2/4] 已向 %s 下发原子重连指令 -> %s", m.Hostname, mgrEndpoint))
				})
				verifyMu.Lock()
				verifyingIndices = append(verifyingIndices, i)
				verifyMu.Unlock()
			}(idx)
		}
		wg.Wait()
	}

	// ---- Step 3: Poll Manager until all rejoined members appear as ready ----
	latestSwarm := rebuilt
	if len(verifyingIndices) > 0 {
		update(func(j *SwarmSwitchJob) {
			j.ProgressPct = 65
			j.Message = fmt.Sprintf("步骤 3/4：等待 %d 台成员节点加入新集群并就绪...", len(verifyingIndices))
		})
		pending := make(map[int]bool, len(verifyingIndices))
		for _, idx := range verifyingIndices {
			pending[idx] = true
		}

		deadline := time.Now().Add(45 * time.Second)
		for len(pending) > 0 && time.Now().Before(deadline) {
			time.Sleep(2 * time.Second)
			pCtx, pCancel := context.WithTimeout(context.Background(), 12*time.Second)
			cur, cerr := s.hub.InspectNodeSwarm(pCtx, clusterNode.ID)
			pCancel()
			if cerr != nil || cur == nil {
				continue
			}
			latestSwarm = cur
			for idx := range pending {
				m := plan.Members[idx]
				for _, sn := range cur.SwarmNodes {
					if sn.IsSelf || sn.State != "ready" || preOldIDs[sn.ID] {
						continue
					}
					hostMatch := m.Hostname != "" && strings.EqualFold(sn.Hostname, m.Hostname)
					addrMatch := m.TargetAddr != "" && sn.Addr == m.TargetAddr
					if hostMatch || addrMatch {
						delete(pending, idx)
						update(func(j *SwarmSwitchJob) {
							j.Members[idx].Status = "succeeded"
							j.Members[idx].NewNodeID = sn.ID
							j.Members[idx].ActualAddr = sn.Addr
							j.Members[idx].ManualCommand = ""
							j.Members[idx].Message = fmt.Sprintf("已成功重新加入集群 (%s)", sn.Addr)
							j.Logs = append(j.Logs, fmt.Sprintf("[3/4] 成员 %s 已重新加入并就绪 (ID=%s, Addr=%s)", m.Hostname, sn.ID[:min(12, len(sn.ID))], sn.Addr))
						})
						break
					}
				}
			}
			update(func(j *SwarmSwitchJob) {
				doneCount := len(verifyingIndices) - len(pending)
				if len(verifyingIndices) > 0 {
					j.ProgressPct = 65 + (doneCount*18)/len(verifyingIndices)
				}
			})
		}

		for idx := range pending {
			m := plan.Members[idx]
			update(func(j *SwarmSwitchJob) {
				j.Members[idx].Status = "failed"
				j.Members[idx].Error = fmt.Sprintf("等待节点加入 %s 超时，请检查云安全组是否已放行 TCP 2377、TCP/UDP 7946、UDP 4789", mgrEndpoint)
				j.Members[idx].Message = "等待节点上线超时，请检查安全组或手动执行下方命令"
				j.Logs = append(j.Logs, fmt.Sprintf("WARN: 等待 %s 加入新集群超时", m.Hostname))
			})
		}
	}

	// ---- Step 4: Clean up old pre-switch ghost Swarm node entries (down / unknown / disconnected) & reconcile agents/routes ----
	update(func(j *SwarmSwitchJob) {
		j.ProgressPct = 88
		j.Message = "步骤 4/4：正在清理旧节点记录、同步成员 Agent 边缘转发地址与反代路由..."
	})

	// Refresh live node list so we see every stale pre-switch record (Docker often marks
	// pre-force-new-cluster workers as "unknown" or "disconnected" rather than "down").
	refreshCtx, refreshCancel := context.WithTimeout(context.Background(), 10*time.Second)
	cur, refreshErr := s.hub.InspectNodeSwarm(refreshCtx, clusterNode.ID)
	refreshCancel()
	if refreshErr == nil && cur != nil {
		latestSwarm = cur
	}

	var cleaned []string
	if latestSwarm != nil {
		for _, sn := range latestSwarm.SwarmNodes {
			if sn.IsSelf || sn.State == "ready" || !preOldIDs[sn.ID] {
				continue
			}
			rmCtx, rmCancel := context.WithTimeout(context.Background(), 12*time.Second)
			if strings.EqualFold(sn.Role, "manager") {
				_ = s.hub.ExecuteNodeSwarmAction(rmCtx, clusterNode.ID, docker.SwarmActionRequest{
					Action:      "update_node",
					SwarmNodeID: sn.ID,
					Role:        "worker",
				})
			}
			if err := s.hub.ExecuteNodeSwarmAction(rmCtx, clusterNode.ID, docker.SwarmActionRequest{
				Action:      "remove_node",
				SwarmNodeID: sn.ID,
				Force:       true,
			}); err == nil {
				cleaned = append(cleaned, sn.ID)
			} else {
				appendLog(fmt.Sprintf("WARN: 清理旧节点 %s (%s, state=%s) 失败: %v", sn.Hostname, sn.ID[:min(12, len(sn.ID))], sn.State, err))
			}
			rmCancel()
		}
	}
	if len(cleaned) > 0 {
		appendLog(fmt.Sprintf("[4/4] 已自动清理 %d 条重建前的旧节点残留记录", len(cleaned)))
	}

	finalCtx, finalCancel := context.WithTimeout(context.Background(), 25*time.Second)
	finalInfo, finalErr := s.hub.InspectNodeSwarm(finalCtx, clusterNode.ID)
	if finalErr == nil {
		finalErr = verifySwarmManager(finalInfo, mgrEndpoint)
	}
	if finalInfo != nil {
		enrichSwarmClusterInfo(finalInfo, clusterNode)
		s.attachSwarmWireGuardAndNAT(finalCtx, clusterNode, finalInfo)
		s.cacheSwarmClusterInfo(clusterNode.ID, finalInfo)
		if finalErr == nil {
			_, _ = s.reconcileSwarmMemberAgentsForNodeOpts(finalCtx, clusterNode.ID, finalInfo, true)
		}
	}
	_ = s.hub.SyncNodeRoutesWithTLSRetry(finalCtx, clusterNode.ID, nil, true)
	finalCancel()

	// Determine final job status.
	hasIncomplete := false
	for _, m := range job.Members {
		if m.Status != "succeeded" {
			hasIncomplete = true
			break
		}
	}

	update(func(j *SwarmSwitchJob) {
		j.ProgressPct = 100
		j.CleanedOldIDs = cleaned
		j.Swarm = finalInfo
		j.FinishedAt = time.Now().Unix()
		if finalErr != nil {
			j.Status = "partial"
			j.Error = finalErr.Error()
			j.Message = "Swarm 最终校验失败，请检查 Manager 管理地址。"
			m := j.Members[mgrIdx]
			m.Status, m.Message, m.Error = "failed", "Manager 最终校验失败", j.Error
			m.ActualAddr = ""
			if finalInfo != nil {
				m.ActualAddr = stripPortFromIP(finalInfo.SelfManagerAddr())
			}
			j.Logs = append(j.Logs, "ERROR: "+j.Error)
		} else if hasIncomplete {
			j.Status = "partial"
			j.Message = fmt.Sprintf("Manager 已切换为%s (%s)，部分成员节点需按提示手动执行重连命令", modeLabelZh(plan.TargetMode), mgrIP)
			j.Logs = append(j.Logs, "[完成] Manager 切换成功，部分成员节点待手动补齐")
		} else {
			j.Status = "completed"
			j.Message = fmt.Sprintf("集群已全部切换为%s（Manager: %s），成员 Agent 与路由已同步", modeLabelZh(plan.TargetMode), mgrIP)
			j.Logs = append(j.Logs, fmt.Sprintf("[完成] 全部 %d 个节点已切换为%s并恢复就绪", len(j.Members), modeLabelZh(plan.TargetMode)))
		}
	})
}
