package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

// The client echoes this preview. Never use a client-supplied address, node
// or interface to construct the actual manager operation.
type managerAddressRepair struct {
	ClusterID     string `json:"cluster_id"`
	NodeID        string `json:"node_id"`
	From          string `json:"from"`
	TargetIP      string `json:"target_ip"`
	BlockedReason string `json:"blocked_reason,omitempty"`
}

func (s *Server) planManagerAddressRepair(sw *docker.SwarmClusterInfo, plan *WireGuardMeshPlan) *managerAddressRepair {
	if !sw.ManagerAdvertisesLoopback() || sw.SelfManagerAddr() == "" || len(plan.Members) < 2 {
		return nil
	}
	p := &managerAddressRepair{ClusterID: sw.ClusterID, NodeID: sw.NodeID, From: sw.SelfManagerAddr()}
	seen := make(map[string]bool)
	for _, m := range plan.Members {
		if m.MeshIP != m.CurrentSwarmAddr {
			return nil // This cluster still needs a network migration.
		}
		if seen[m.MeshIP] || m.PublicKey == "" {
			p.BlockedReason = "请先同步 WireGuard，确认已保存所有节点的唯一地址和公钥"
		}
		seen[m.MeshIP] = true
		if m.IsSelf {
			p.TargetIP = m.MeshIP
		}
	}
	if err := sw.CheckManagerRepair(p.ClusterID, p.NodeID, p.TargetIP); err != nil {
		p.BlockedReason = err.Error()
	} else if !s.hub.SupportsManagerRepair(plan.ClusterNodeID) {
		p.BlockedReason = "请先一键更新 Manager 上的 tinyPass Agent，再刷新组网规划"
	}
	return p
}

// Check the same members by ID before and after the repair. Rejoining a worker
// or replacing a node under the same hostname is not part of this operation.
func checkRepairMembers(sw *docker.SwarmClusterInfo, plan *WireGuardMeshPlan) error {
	p := plan.ManagerRepair
	if sw == nil || sw.ClusterID != p.ClusterID || sw.NodeID != p.NodeID || sw.Managers != 1 ||
		sw.NodeAddr != p.TargetIP || !sw.ControlAvailable || sw.LocalNodeState != "active" {
		return errors.New("集群身份、Manager 数量或本机地址已变化")
	}
	members := make(map[string]docker.SwarmNodeInfo, len(sw.SwarmNodes))
	for _, n := range sw.SwarmNodes {
		members[n.ID] = n
	}
	for _, m := range plan.Members {
		n, ok := members[m.SwarmNodeID]
		// An online agent can still check its tunnel when its worker has lost
		// the loopback leader. Permit recovery, never a new loss of readiness.
		if !ok || (n.State != "ready" && n.State != m.State) || n.Addr != m.MeshIP || n.Role != m.Role || n.IsSelf != m.IsSelf ||
			(n.IsSelf && (!n.Leader || n.Reachability != "reachable")) {
			return fmt.Errorf("节点 %s 的身份、角色、地址或就绪状态已变化", m.Hostname)
		}
	}
	return nil
}

func (s *Server) runManagerAddressRepair(job *WireGuardMeshJob, node *store.Node, plan *WireGuardMeshPlan) {
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Second)
	defer cancel()
	p := plan.ManagerRepair
	target := net.JoinHostPort(p.TargetIP, "2377")
	results, verified := s.probeWireGuardMesh(ctx, plan)
	s.wgMeshes.mu.Lock()
	job.Members, job.TunnelVerified = results, verified
	job.ProgressPct = 40
	job.Phase = "switching_swarm"
	job.Message = "正在复核单 Manager 身份和节点地址"
	s.wgMeshes.mu.Unlock()

	var final *docker.SwarmClusterInfo
	finish := func(err error) {
		s.wgMeshes.mu.Lock()
		defer s.wgMeshes.mu.Unlock()
		job.Swarm, job.FinishedAt, job.Phase, job.ProgressPct = final, time.Now().Unix(), "done", 100
		if err != nil {
			job.Status, job.Error = "partial", err.Error()
			job.Message = "Manager 地址修复未通过，未重建集群或重连 Worker"
			job.Logs = append(job.Logs, job.Error)
			return
		}
		job.Status, job.SwarmSwitched = "completed", true
		job.Message = fmt.Sprintf("已验证 ManagerStatus.Addr 为 %s，原节点均已就绪。请在服务端口诊断中单独验证跨节点访问。", target)
		job.Logs = append(job.Logs, job.Message)
		for _, m := range job.Members {
			m.Status = "switched"
			m.Message = "已验证原 Swarm 节点和 WireGuard 地址"
		}
	}
	if !verified {
		finish(errors.New("现有 WireGuard 网卡或隧道未全部通过校验，未修改 Swarm。请先同步 WireGuard 并重新检测"))
		return
	}
	live, err := s.hub.InspectNodeSwarm(ctx, node.ID)
	if err == nil {
		err = checkRepairMembers(live, plan)
	}
	if err == nil {
		err = live.CheckManagerRepair(p.ClusterID, p.NodeID, p.TargetIP)
	}
	if err != nil {
		finish(err)
		return
	}
	if live.SelfManagerAddr() != p.From || !s.hub.SupportsManagerRepair(node.ID) {
		finish(errors.New("Manager 地址或 Agent 能力已变化，请重新加载组网规划"))
		return
	}
	s.wgMeshes.mu.Lock()
	job.ProgressPct = 65
	job.Message = "正在本机更新 Raft 成员地址并触发快照"
	job.Logs = append(job.Logs, "现有隧道和单 Manager 身份已验证", job.Message)
	s.wgMeshes.mu.Unlock()
	actionCtx, stop := context.WithTimeout(ctx, 40*time.Second)
	actionErr := s.hub.ExecuteNodeSwarmAction(actionCtx, node.ID, docker.SwarmActionRequest{
		Action: docker.RepairManagerAction, SwarmClusterID: p.ClusterID, SwarmNodeID: p.NodeID,
		AdvertiseAddr: p.TargetIP, WireGuardInterface: plan.InterfaceName,
	})
	stop()
	// A lost reply or snapshot failure can follow a successful mutation. Show
	// live state even on error, but never retry via force-new-cluster.
	for attempt := 0; ; attempt++ {
		final, err = s.hub.InspectNodeSwarm(ctx, node.ID)
		if err != nil {
			break
		}
		if err = verifySwarmManager(final, target); err != nil {
			break
		}
		if err = checkRepairMembers(final, plan); err != nil {
			break
		}
		// Allow workers which lost the old address to reconnect on their own.
		if err = verifyWireGuardSwarm(final, plan); err == nil || actionErr != nil || attempt >= 3 {
			break
		}
		select {
		case <-ctx.Done():
			finish(ctx.Err())
			return
		case <-time.After(2 * time.Second):
		}
	}
	if final != nil {
		enrichSwarmClusterInfo(final, node)
		s.attachSwarmWireGuardAndNAT(ctx, node, final)
		s.cacheSwarmClusterInfo(node.ID, final)
	}
	if err == nil {
		err = verifyWireGuardSwarm(final, plan)
	}
	finish(errors.Join(actionErr, err))
}
