package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/monitor"
	"github.com/tinypass/tinypass/internal/netutil"
	"github.com/tinypass/tinypass/internal/store"
)

const wgMeshSettingPrefix = "wg_mesh:"

type wireGuardMeshPeerRecord struct {
	Key         string `json:"key"`
	Hostname    string `json:"hostname"`
	SwarmNodeID string `json:"swarm_node_id,omitempty"`
	MeshIP      string `json:"mesh_ip"`
	EndpointIP  string `json:"endpoint_ip"`
	PrivateKey  string `json:"private_key"`
	PublicKey   string `json:"public_key"`
	UpdatedAt   int64  `json:"updated_at"`
}

type wireGuardMeshState struct {
	InterfaceName string                              `json:"interface_name"`
	SubnetCIDR    string                              `json:"subnet_cidr"`
	ListenPort    int                                 `json:"listen_port"`
	MTU           int                                 `json:"mtu"`
	PresharedKey  string                              `json:"preshared_key"`
	Peers         map[string]*wireGuardMeshPeerRecord `json:"peers"`
	UpdatedAt     int64                               `json:"updated_at"`
}

// WireGuardMeshMemberPlan previews how each Swarm node will participate in the WireGuard mesh.
type WireGuardMeshMemberPlan struct {
	SwarmNodeID      string                       `json:"swarm_node_id"`
	Hostname         string                       `json:"hostname"`
	Role             string                       `json:"role"`
	IsSelf           bool                         `json:"is_self"`
	State            string                       `json:"state"`
	CurrentSwarmAddr string                       `json:"current_swarm_addr"`
	PublicIP         string                       `json:"public_ip,omitempty"`
	PrivateIP        string                       `json:"private_ip,omitempty"`
	EndpointIP       string                       `json:"endpoint_ip"`
	MeshIP           string                       `json:"mesh_ip"`
	PublicKey        string                       `json:"public_key,omitempty"`
	AgentRPCID       string                       `json:"agent_rpc_id,omitempty"`
	AgentOnline      bool                         `json:"agent_online"`
	CanAutoSetup     bool                         `json:"can_auto_setup"`
	CanAutoRejoin    bool                         `json:"can_auto_rejoin"`
	AgentVersion     string                       `json:"agent_version,omitempty"`
	UnavailableMsg   string                       `json:"unavailable_msg,omitempty"`
	LiveStatus       *docker.WireGuardNodeStatus  `json:"live_status,omitempty"`
}

// WireGuardSubnetWarning flags potential IP range overlaps between host LANs, Swarm ingress/overlay
// networks, Docker's DefaultAddrPool, and the WireGuard mesh CIDR.
type WireGuardSubnetWarning struct {
	Kind       string `json:"kind"`     // ingress_overlap | overlay_overlap | pool_overlap | wg_overlap
	Severity   string `json:"severity"` // error | warning
	Summary    string `json:"summary"`
	Detail     string `json:"detail"`
	Suggestion string `json:"suggestion,omitempty"`
}

// WireGuardMeshPlan is returned by GET /api/v1/nodes/{id}/swarm/wireguard/plan.
type WireGuardMeshPlan struct {
	ClusterNodeID    string                    `json:"cluster_node_id"`
	ClusterName      string                    `json:"cluster_name"`
	Configured       bool                      `json:"configured"`
	SwarmUsingWG     bool                      `json:"swarm_using_wg"`
	NeedsRepair      bool                      `json:"needs_repair,omitempty"`
	RepairReason     string                    `json:"repair_reason,omitempty"`
	ManagerRepair    *managerAddressRepair     `json:"manager_repair,omitempty"`
	CurrentSwarmMode string                    `json:"current_swarm_mode"`
	InterfaceName    string                    `json:"interface_name"`
	SubnetCIDR       string                    `json:"subnet_cidr"`
	ListenPort       int                       `json:"listen_port"`
	MTU              int                       `json:"mtu"`
	RecommendedMTU   int                       `json:"recommended_mtu,omitempty"`
	MTUWarning       string                    `json:"mtu_warning,omitempty"`
	IngressSubnets   []string                  `json:"ingress_subnets,omitempty"`
	IngressMTU       int                       `json:"ingress_mtu,omitempty"`
	DefaultAddrPool  []string                  `json:"default_addr_pool,omitempty"`
	OverlaySubnets   []string                  `json:"overlay_subnets,omitempty"`
	SubnetWarnings   []WireGuardSubnetWarning  `json:"subnet_warnings,omitempty"`
	NATVXLANWarning  bool                      `json:"nat_vxlan_warning"`
	NATVXLANReason   string                    `json:"nat_vxlan_reason,omitempty"`
	StatefulServices []string                  `json:"stateful_services,omitempty"`
	Members          []WireGuardMeshMemberPlan `json:"members"`
}

// WireGuardPeerCheckResult captures a single peer tunnel verification outcome on a node.
type WireGuardPeerCheckResult struct {
	PeerHostname      string  `json:"peer_hostname"`
	PeerMeshIP        string  `json:"peer_mesh_ip"`
	HandshakeRecent   bool    `json:"handshake_recent"`
	PingOK            bool    `json:"ping_ok"`
	PingLatencyMS     float64 `json:"ping_latency_ms,omitempty"`
	MTUProbeSupported bool    `json:"mtu_probe_supported,omitempty"`
	MTUProbeSize      int     `json:"mtu_probe_size,omitempty"`
	MTUProbeOK        bool    `json:"mtu_probe_ok,omitempty"`
	EffectiveMTU      int     `json:"effective_mtu,omitempty"`
	RxBytes           uint64  `json:"rx_bytes,omitempty"`
	TxBytes           uint64  `json:"tx_bytes,omitempty"`
}

// WireGuardMeshMemberStatus tracks per-node progress during WireGuard deployment & verification.
type WireGuardMeshMemberStatus struct {
	SwarmNodeID   string                     `json:"swarm_node_id"`
	Hostname      string                     `json:"hostname"`
	Role          string                     `json:"role"`
	IsSelf        bool                       `json:"is_self"`
	EndpointIP    string                     `json:"endpoint_ip"`
	MeshIP        string                     `json:"mesh_ip"`
	PublicKey     string                     `json:"public_key,omitempty"`
	Status        string                     `json:"status"` // pending | deploying | verifying | ready | switched | manual_required | failed
	Message       string                     `json:"message"`
	Error         string                     `json:"error,omitempty"`
	ManualCommand string                     `json:"manual_command,omitempty"`
	PeerChecks    []WireGuardPeerCheckResult `json:"peer_checks,omitempty"`
}

// WireGuardMeshJob represents an async one-click WireGuard mesh deployment, verification, and optional Swarm switch job.
type WireGuardMeshJob struct {
	ID              string                       `json:"id"`
	ClusterNodeID   string                       `json:"cluster_node_id"`
	ClusterName     string                       `json:"cluster_name"`
	InterfaceName   string                       `json:"interface_name"`
	SubnetCIDR      string                       `json:"subnet_cidr"`
	ListenPort      int                          `json:"listen_port"`
	MTU             int                          `json:"mtu"`
	AutoSwitchSwarm bool                         `json:"auto_switch_swarm"`
	Status          string                       `json:"status"` // running | completed | partial | failed
	Phase           string                       `json:"phase"`  // preparing | deploying | verifying | switching_swarm | done
	ProgressPct     int                          `json:"progress_pct"`
	Message         string                       `json:"message"`
	Error           string                       `json:"error,omitempty"`
	TunnelVerified  bool                         `json:"tunnel_verified"`
	SwarmSwitched   bool                         `json:"swarm_switched"`
	Logs            []string                     `json:"logs"`
	Members         []*WireGuardMeshMemberStatus `json:"members"`
	SwarmSwitchJob  *SwarmSwitchJob              `json:"swarm_switch_job,omitempty"`
	Swarm           *docker.SwarmClusterInfo     `json:"swarm,omitempty"`
	StartedAt       int64                        `json:"started_at"`
	FinishedAt      int64                        `json:"finished_at,omitempty"`
}

type wireGuardMeshTracker struct {
	mu         sync.RWMutex
	latestByCl map[string]string
	jobs       map[string]*WireGuardMeshJob
	teardown   map[string]bool
}

func newWireGuardMeshTracker() *wireGuardMeshTracker {
	return &wireGuardMeshTracker{
		latestByCl: make(map[string]string),
		jobs:       make(map[string]*WireGuardMeshJob),
		teardown:   make(map[string]bool),
	}
}

// Caller must hold at least a read lock until the competing operation is registered.
func (t *wireGuardMeshTracker) busyLocked(nodeID string) bool {
	job := t.jobs[t.latestByCl[nodeID]]
	return t.teardown[nodeID] || (job != nil && job.Status == "running")
}

func (t *wireGuardMeshTracker) cloneJob(j *WireGuardMeshJob) *WireGuardMeshJob {
	if j == nil {
		return nil
	}
	cp := *j
	if len(j.Logs) > 0 {
		cp.Logs = append([]string(nil), j.Logs...)
	}
	cp.Members = make([]*WireGuardMeshMemberStatus, len(j.Members))
	for i, m := range j.Members {
		mc := *m
		if len(m.PeerChecks) > 0 {
			mc.PeerChecks = append([]WireGuardPeerCheckResult(nil), m.PeerChecks...)
		}
		cp.Members[i] = &mc
	}
	if j.Swarm != nil {
		sw := *j.Swarm
		cp.Swarm = &sw
	}
	return &cp
}

func (t *wireGuardMeshTracker) getLatestForCluster(clusterNodeID string) *WireGuardMeshJob {
	t.mu.RLock()
	defer t.mu.RUnlock()
	id := t.latestByCl[clusterNodeID]
	if id == "" {
		return nil
	}
	return t.cloneJob(t.jobs[id])
}

func (t *wireGuardMeshTracker) getByID(id string) *WireGuardMeshJob {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.cloneJob(t.jobs[id])
}

func wgPeerIdentityKey(hostname, swarmNodeID string) string {
	if h := strings.ToLower(strings.TrimSpace(hostname)); h != "" {
		return "host:" + h
	}
	return "node:" + strings.TrimSpace(swarmNodeID)
}

func (s *Server) loadWireGuardMeshState(ctx context.Context, clusterNodeID string) *wireGuardMeshState {
	if s.store == nil || clusterNodeID == "" {
		return nil
	}
	raw := strings.TrimSpace(s.store.GetSetting(ctx, wgMeshSettingPrefix+clusterNodeID))
	if raw == "" {
		return nil
	}
	var st wireGuardMeshState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return nil
	}
	if st.Peers == nil {
		st.Peers = map[string]*wireGuardMeshPeerRecord{}
	}
	if st.InterfaceName == "" {
		st.InterfaceName = docker.DefaultWireGuardInterface
	}
	if st.SubnetCIDR == "" {
		st.SubnetCIDR = docker.DefaultWireGuardSubnet
	}
	if st.ListenPort == 0 {
		st.ListenPort = docker.DefaultWireGuardPort
	}
	if st.MTU == 0 {
		st.MTU = docker.DefaultWireGuardMTU
	}
	return &st
}

func (s *Server) saveWireGuardMeshState(ctx context.Context, clusterNodeID string, st *wireGuardMeshState) error {
	if s.store == nil || clusterNodeID == "" || st == nil {
		return nil
	}
	st.UpdatedAt = time.Now().Unix()
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return s.store.SetSetting(ctx, wgMeshSettingPrefix+clusterNodeID, string(raw))
}

func (s *Server) clearWireGuardMeshState(ctx context.Context, clusterNodeID string) error {
	if s.store == nil || clusterNodeID == "" {
		return nil
	}
	return s.store.SetSetting(ctx, wgMeshSettingPrefix+clusterNodeID, "")
}

// attachSwarmWireGuardAndNAT enriches SwarmClusterInfo with saved WireGuard mesh metadata
// and proactive 1:1 NAT VXLAN warnings for multi-node public-IP Swarm clusters.
func (s *Server) attachSwarmWireGuardAndNAT(ctx context.Context, node *store.Node, info *docker.SwarmClusterInfo) {
	if info == nil || node == nil {
		return
	}
	info.NATVXLANWarning = false
	info.NATVXLANReason = ""
	info.WireGuardMesh = nil

	readyNodes := make([]docker.SwarmNodeInfo, 0, len(info.SwarmNodes))
	readyHosts := map[string]bool{}
	readyAddrs := map[string]bool{}
	nonReadyNodes := make([]docker.SwarmNodeInfo, 0)
	readyRemoteCount := 0
	var selfNode *docker.SwarmNodeInfo
	for i := range info.SwarmNodes {
		sn := info.SwarmNodes[i]
		if sn.IsSelf {
			cp := sn
			selfNode = &cp
		}
		st := strings.ToLower(strings.TrimSpace(sn.State))
		if st == "" || st == "ready" {
			readyNodes = append(readyNodes, sn)
			if !sn.IsSelf {
				readyRemoteCount++
			}
			if h := strings.ToLower(strings.TrimSpace(sn.Hostname)); h != "" {
				readyHosts[h] = true
			}
			if ip := docker.SwarmNodeEffectiveIP(sn); ip != "" {
				readyAddrs[ip] = true
			}
		} else if !sn.IsSelf {
			nonReadyNodes = append(nonReadyNodes, sn)
		}
	}

	// Count Swarm nodes currently marked down/unknown/disconnected whose tinyPass Agent is actually online
	// (a hallmark of WireGuard / Swarm boot-order desync or public IP endpoint drift).
	downOnlineAgents := 0
	if len(nonReadyNodes) > 0 && s.hub != nil {
		var regBySwarmID map[string]store.Node
		seenDownHost := map[string]bool{}
		for _, sn := range nonReadyNodes {
			h := strings.ToLower(strings.TrimSpace(sn.Hostname))
			if h != "" && (readyHosts[h] || seenDownHost[h]) {
				continue
			}
			if ip := docker.SwarmNodeEffectiveIP(sn); ip != "" && readyAddrs[ip] {
				continue
			}
			online := s.hub.IsNodeOnline(hub.SwarmMemberKey(node.ID, sn.ID))
			if !online && s.store != nil {
				if regBySwarmID == nil {
					regBySwarmID = map[string]store.Node{}
					if allNodes, err := s.store.ListNodes(ctx); err == nil {
						for _, n := range store.FilterVisibleNodes(allNodes) {
							if sid := strings.TrimSpace(n.SystemInfo.SwarmNodeID); sid != "" {
								regBySwarmID[sid] = n
							}
						}
					}
				}
				if regNode, ok := regBySwarmID[sn.ID]; ok && regNode.ID != node.ID {
					rh := strings.ToLower(strings.TrimSpace(regNode.SystemInfo.Hostname))
					if rh != "" && readyHosts[rh] {
						continue
					}
					online = s.hub.IsNodeOnline(regNode.ID)
				}
			}
			if online {
				downOnlineAgents++
				if h != "" {
					seenDownHost[h] = true
				}
			}
		}
	}

	// Determine whether the Manager actually fell back to loopback/unspecified.
	// Docker Swarm leader managers can report Status.Addr as 0.0.0.0 or 127.0.0.1
	// (moby/moby#35437) even while ManagerStatus.Addr is a valid WireGuard IP and remote
	// cluster members are ready and healthy. Only treat this as loopback when Raft/ManagerAddr
	// itself is loopback, or when Status.Addr/NodeAddr is 127.0.0.1 with no ready remote
	// peers (or when online member Agents are currently down in Swarm).
	mgrAddr := info.SelfManagerAddr()
	mgrAdvIP := netutil.ReachableIP(stripPortFromIP(mgrAddr))
	if mgrAddr == "" {
		for _, rm := range info.RemoteManagers {
			if ip := netutil.ReachableIP(stripPortFromIP(rm)); ip != "" {
				mgrAdvIP = ip
				break
			}
		}
	}
	isUnspecified := func(raw string) bool {
		ip, err := netip.ParseAddr(strings.TrimSpace(stripPortFromIP(raw)))
		return err == nil && ip.IsUnspecified()
	}
	rawMgrLoopback := func(raw string) bool {
		raw = strings.TrimSpace(raw)
		if raw == "" || !netutil.IsLoopbackOrUnspecified(raw) {
			return false
		}
		if mgrAdvIP == "" {
			return true
		}
		if isUnspecified(raw) {
			return false
		}
		return readyRemoteCount == 0 || downOnlineAgents > 0
	}
	mgrLoopback := info.ManagerAdvertisesLoopback() ||
		rawMgrLoopback(info.NodeAddr) ||
		(selfNode != nil && rawMgrLoopback(selfNode.Addr))

	swarmUsingWG := false
	if saved := s.loadWireGuardMeshState(ctx, node.ID); saved != nil && len(saved.Peers) > 0 {
		pfx, pfxErr := netip.ParsePrefix(saved.SubnetCIDR)
		allInWG := pfxErr == nil && len(readyNodes) > 0 && !mgrLoopback && downOnlineAgents == 0
		if allInWG {
			for _, sn := range readyNodes {
				ip, err := netip.ParseAddr(docker.SwarmNodeEffectiveIP(sn))
				if err != nil || !pfx.Contains(ip) {
					allInWG = false
					break
				}
			}
		}

		needsRepair := false
		repairReason := ""
		switch {
		case mgrAddr != "" && netutil.IsLoopbackOrUnspecified(mgrAddr):
			needsRepair = true
			repairReason = fmt.Sprintf(
				"Docker 返回的 ManagerStatus.Addr 为 %s，其他节点无法使用该地址。请在 WireGuard 组网面板检查 %s 和 Manager 地址修复方案。",
				mgrAddr, saved.InterfaceName)
		case allInWG && selfNode != nil && mgrAddr != "" && mgrAdvIP != docker.SwarmNodeEffectiveIP(*selfNode):
			allInWG = false
			needsRepair = true
			repairReason = fmt.Sprintf("ManagerStatus.Addr 为 %s，与节点的 WireGuard 地址 %s 不一致。自动切换将重建 Manager 并重连成员，期间服务可能短暂中断。", mgrAddr, selfNode.Addr)
		case mgrLoopback && downOnlineAgents > 0:
			needsRepair = true
			repairReason = fmt.Sprintf(
				"检测到 Manager Swarm 地址异常回退为 127.0.0.1，且有 %d 台成员节点 Agent 在线但 Swarm 状态为 down（通常因宿主机重启导致 Docker 早于 WireGuard 网卡 %s 启动，或公网 IP 变动引起隧道断开）。点击「一键修复 WireGuard 与离线节点」可自动同步隧道、安装开机先于 Docker 启动的持久化服务并重连全部节点。",
				downOnlineAgents, saved.InterfaceName,
			)
		case mgrLoopback:
			needsRepair = true
			repairReason = fmt.Sprintf(
				"检测到 Manager Swarm 地址异常回退为 127.0.0.1（未绑定到 WireGuard 虚拟网卡 %s）。点击「一键修复 WireGuard 与离线节点」可重新绑定并安装开机先于 Docker 启动的持久化服务。",
				saved.InterfaceName,
			)
		case downOnlineAgents > 0:
			needsRepair = true
			repairReason = fmt.Sprintf(
				"检测到 %d 台成员节点 Agent 在线但 Swarm 状态离线 (down)，通常是宿主机重启导致 WireGuard 网卡 %s 晚于 Docker 启动，或节点公网 IP 变动导致 WireGuard 隧道中断。点击「一键修复 WireGuard 与离线节点」可自动恢复隧道并重连离线节点。",
				downOnlineAgents, saved.InterfaceName,
			)
		}

		swarmUsingWG = allInWG
		info.WireGuardMesh = &docker.WireGuardClusterSummary{
			Configured:       true,
			Active:           allInWG,
			InterfaceName:    saved.InterfaceName,
			SubnetCIDR:       saved.SubnetCIDR,
			ListenPort:       saved.ListenPort,
			MTU:              saved.MTU,
			PeerCount:        len(saved.Peers),
			SwarmUsingWG:     swarmUsingWG,
			NeedsRepair:      needsRepair,
			RepairReason:     repairReason,
			DownOnlineAgents: downOnlineAgents,
		}
	}

	if swarmUsingWG || info.LocalNodeState != "active" || len(readyNodes) < 2 {
		return
	}

	// Detect multi-node public/mixed Swarm running on 1:1 NAT cloud VMs (where Swarm advertises
	// a public IP while the host itself also has a distinct RFC1918 private LAN IP).
	hasPublicSwarm := info.NetworkMode == "public" || info.NetworkMode == "mixed"
	if !hasPublicSwarm {
		return
	}
	mgrPriv := netutil.PrivateIP(node.SystemInfo.PrivateIP)
	mgrPub := node.PublicIP()
	if mgrPriv != "" && mgrPriv != mgrPub {
		info.NATVXLANWarning = true
		info.NATVXLANReason = fmt.Sprintf(
			"检测到公网多节点集群疑似运行在云主机 1:1 NAT 环境下（宿主机网卡内网 IP 为 %s，公网 IP %s 位于云网关 NAT 上）。即使放通所有端口，Linux 内核 VXLAN (UDP 4789) 也可能无法建立跨节点容器 Overlay 网络与端口路由网格；推荐使用「一键 WireGuard 组网」自动建立加密虚拟内网。",
			mgrPriv, mgrPub,
		)
	}
}

func chooseDefaultWireGuardSubnet(avoidIPs []string, avoidCIDRs ...string) string {
	candidates := []string{
		"10.200.0.0/24",
		"10.201.0.0/24",
		"10.250.0.0/24",
		"172.30.200.0/24",
		"100.120.0.0/24",
	}
	parsedAvoid := make([]netip.Addr, 0, len(avoidIPs))
	for _, raw := range avoidIPs {
		if ip, err := netip.ParseAddr(strings.TrimSpace(raw)); err == nil && ip.Is4() {
			parsedAvoid = append(parsedAvoid, ip)
		}
	}
	parsedAvoidPfx := make([]netip.Prefix, 0, len(avoidCIDRs))
	for _, raw := range avoidCIDRs {
		if pfx, err := netip.ParsePrefix(strings.TrimSpace(raw)); err == nil && pfx.Addr().Is4() {
			parsedAvoidPfx = append(parsedAvoidPfx, pfx.Masked())
		}
	}
	for _, cand := range candidates {
		pfx, err := netip.ParsePrefix(cand)
		if err != nil {
			continue
		}
		conflict := false
		for _, ip := range parsedAvoid {
			if pfx.Contains(ip) {
				conflict = true
				break
			}
		}
		if !conflict {
			for _, ap := range parsedAvoidPfx {
				if pfx.Overlaps(ap) {
					conflict = true
					break
				}
			}
		}
		if !conflict {
			return cand
		}
	}
	return docker.DefaultWireGuardSubnet
}

// detectSwarmSubnetWarnings checks for IP range overlaps between host LANs, Swarm ingress/overlay
// subnets, Docker's DefaultAddrPool (default 10.0.0.0/8), and the planned WireGuard mesh CIDR.
func detectSwarmSubnetWarnings(sw *docker.SwarmClusterInfo, members []WireGuardMeshMemberPlan, wgSubnet string) []WireGuardSubnetWarning {
	if sw == nil {
		return nil
	}
	var out []WireGuardSubnetWarning
	seen := map[string]bool{}
	addWarn := func(key string, w WireGuardSubnetWarning) {
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, w)
	}

	var ingressPfxs []netip.Prefix
	for _, raw := range sw.IngressSubnets {
		if p, err := netip.ParsePrefix(strings.TrimSpace(raw)); err == nil && p.Addr().Is4() {
			ingressPfxs = append(ingressPfxs, p.Masked())
		}
	}
	var overlayPfxs []netip.Prefix
	for _, raw := range sw.OverlaySubnets {
		if p, err := netip.ParsePrefix(strings.TrimSpace(raw)); err == nil && p.Addr().Is4() {
			overlayPfxs = append(overlayPfxs, p.Masked())
		}
	}
	poolRaw := sw.DefaultAddrPool
	if len(poolRaw) == 0 {
		poolRaw = []string{"10.0.0.0/8"}
	}
	var poolPfxs []netip.Prefix
	for _, raw := range poolRaw {
		if p, err := netip.ParsePrefix(strings.TrimSpace(raw)); err == nil && p.Addr().Is4() {
			poolPfxs = append(poolPfxs, p.Masked())
		}
	}

	// 1. Check planned WireGuard subnet against Swarm ingress & existing overlay networks.
	if wgPfx, err := netip.ParsePrefix(strings.TrimSpace(wgSubnet)); err == nil && wgPfx.Addr().Is4() {
		wgPfx = wgPfx.Masked()
		for _, ipfx := range ingressPfxs {
			if wgPfx.Overlaps(ipfx) {
				addWarn("wg-ingress:"+ipfx.String(), WireGuardSubnetWarning{
					Kind:       "wg_overlap",
					Severity:   "error",
					Summary:    fmt.Sprintf("WireGuard 网段 %s 与 Swarm ingress 子网 %s 重叠", wgPfx.String(), ipfx.String()),
					Detail:     "WireGuard 虚拟内网不能与 Swarm ingress 路由网格子网重叠，否则会导致发布端口转发与内网路由异常。",
					Suggestion: "请将上方 WireGuard 虚拟内网网段更换为不冲突的私网段（如 172.30.200.0/24 或 100.120.0.0/24）。",
				})
			}
		}
		for _, opfx := range overlayPfxs {
			if wgPfx.Overlaps(opfx) {
				addWarn("wg-overlay:"+opfx.String(), WireGuardSubnetWarning{
					Kind:       "wg_overlap",
					Severity:   "error",
					Summary:    fmt.Sprintf("WireGuard 网段 %s 与现有 Overlay 子网 %s 重叠", wgPfx.String(), opfx.String()),
					Detail:     "WireGuard 虚拟网段与集群已有 Overlay 容器网络重叠，可能导致跨节点容器路由失效。",
					Suggestion: "请修改 WireGuard 虚拟内网网段以避开现有 Overlay 子网。",
				})
			}
		}
	}

	// 2. Check each member's host private LAN subnet (/24) against Swarm ingress, overlays, and low 10.0.x.0/24 default pool.
	lowTenPool := netip.MustParsePrefix("10.0.0.0/16")
	for _, m := range members {
		priv := netutil.PrivateIP(m.PrivateIP)
		if priv == "" {
			continue
		}
		ip, err := netip.ParseAddr(priv)
		if err != nil || !ip.Is4() {
			continue
		}
		hostLAN24 := netip.PrefixFrom(ip, 24).Masked()

		directConflict := false
		for _, ipfx := range ingressPfxs {
			if ipfx.Overlaps(hostLAN24) {
				directConflict = true
				addWarn("host-ingress:"+hostLAN24.String()+":"+ipfx.String(), WireGuardSubnetWarning{
					Kind:       "ingress_overlap",
					Severity:   "error",
					Summary:    fmt.Sprintf("节点 %s 宿主机内网 %s 与 Swarm ingress 子网 %s 直接重叠", m.Hostname, hostLAN24.String(), ipfx.String()),
					Detail:     "宿主机物理网卡网段与 Swarm ingress 路由网格子网直接冲突，可能导致跨节点端口转发或宿主机外联路由黑洞。",
					Suggestion: "建议在管理节点执行 docker network inspect ingress 确认子网；如冲突需按需重建 ingress（使用 --subnet 10.208.0.0/24，重建期间发布端口会短暂中断）。",
				})
			}
		}
		for _, opfx := range overlayPfxs {
			if opfx.Overlaps(hostLAN24) {
				directConflict = true
				addWarn("host-overlay:"+hostLAN24.String()+":"+opfx.String(), WireGuardSubnetWarning{
					Kind:       "overlay_overlap",
					Severity:   "error",
					Summary:    fmt.Sprintf("节点 %s 宿主机内网 %s 与 Swarm Overlay 子网 %s 重叠", m.Hostname, hostLAN24.String(), opfx.String()),
					Detail:     fmt.Sprintf("宿主机内网 %s（%s）已被现有 Docker Overlay 网络占用，易导致容器与宿主机或跨节点通信异常。", hostLAN24.String(), priv),
					Suggestion: "建议通过 docker network inspect 检查冲突的 Overlay 网络，并在新建集群或重创网络时避开 10.0.x.0/24。",
				})
			}
		}
		if directConflict {
			continue
		}
		// Flag 10.0.x.0/24 host LANs (such as 10.0.2.0/24) sitting in Swarm's default 10.0.0.0/8 pool
		// right next to default ingress (10.0.0.0/24): Docker allocates sequential /24s (10.0.0, 10.0.1, 10.0.2...).
		if lowTenPool.Contains(ip) {
			inDefaultPool := false
			for _, pp := range poolPfxs {
				if pp.Contains(ip) {
					inDefaultPool = true
					break
				}
			}
			if inDefaultPool {
				ingressNote := "10.0.0.0/24"
				if len(sw.IngressSubnets) > 0 {
					ingressNote = strings.Join(sw.IngressSubnets, ", ")
				}
				addWarn("host-pool:"+hostLAN24.String(), WireGuardSubnetWarning{
					Kind:       "pool_overlap",
					Severity:   "warning",
					Summary:    fmt.Sprintf("节点 %s 本机内网 %s 位于 Swarm 默认地址池 (%s) 高冲突区间", m.Hostname, hostLAN24.String(), strings.Join(poolRaw, ", ")),
					Detail:     fmt.Sprintf("当前 Swarm ingress 子网为 %s，默认地址池从 10.0.0.0/24、10.0.1.0/24、10.0.2.0/24 顺序分配，极易与宿主机 %s（或 10.0.0.0/16 VPC 路由）产生重叠冲突。", ingressNote, hostLAN24.String()),
					Suggestion: "建议在管理节点执行 docker network inspect ingress 确认当前子网；新建 Swarm 时 tinyPass 已自动避开 10.0.0.0/16，存量集群如出现路由冲突可按需更换 ingress/overlay 子网。",
				})
			}
		}
	}
	return out
}

func parseWireGuardSubnet(raw string) (netip.Prefix, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = docker.DefaultWireGuardSubnet
	}
	pfx, err := netip.ParsePrefix(raw)
	if err != nil || !pfx.Addr().Is4() {
		return netip.Prefix{}, fmt.Errorf("无效的 IPv4 网段 %q（示例：10.200.0.0/24）", raw)
	}
	if pfx.Bits() < 16 || pfx.Bits() > 29 {
		return netip.Prefix{}, fmt.Errorf("网段掩码长度需在 /16 到 /29 之间（当前 /%d）", pfx.Bits())
	}
	return pfx.Masked(), nil
}

func allocateNextMeshIP(pfx netip.Prefix, used map[string]bool) string {
	base := pfx.Addr().As4()
	hostBits := 32 - pfx.Bits()
	maxHosts := (1 << hostBits) - 2 // exclude network & broadcast
	if maxHosts > 250 {
		maxHosts = 250
	}
	baseU32 := uint32(base[0])<<24 | uint32(base[1])<<16 | uint32(base[2])<<8 | uint32(base[3])
	for offset := 1; offset <= maxHosts; offset++ {
		v := baseU32 + uint32(offset)
		ip := netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}).String()
		if !used[ip] {
			used[ip] = true
			return ip
		}
	}
	return ""
}

func (s *Server) buildWireGuardMeshPlan(ctx context.Context, node *store.Node, sw *docker.SwarmClusterInfo, overrideSubnet string, inspectLive bool) (*WireGuardMeshPlan, error) {
	saved := s.loadWireGuardMeshState(ctx, node.ID)

	allNodes, _ := s.store.ListNodes(ctx)
	allNodes = store.FilterVisibleNodes(allNodes)
	agg := s.aggregateSwarm(*node, allNodes, monitor.LiveSnapshot{}, sw)
	bySwarmID := make(map[string]ServerMonitorItem, len(agg.MemberServers))
	for _, ms := range agg.MemberServers {
		if ms.SwarmNodeID != "" {
			bySwarmID[ms.SwarmNodeID] = ms
		}
	}

	selected := selectActiveSwarmMembers(sw.SwarmNodes, bySwarmID, s.hub.IsNodeOnline)

	var avoidIPs []string
	for _, sn := range selected {
		if item, ok := bySwarmID[sn.ID]; ok {
			avoidIPs = append(avoidIPs, item.PrivateIP, item.SystemInfo.PrivateIP)
		}
		avoidIPs = append(avoidIPs, sn.Addr)
	}
	avoidIPs = append(avoidIPs, node.SystemInfo.PrivateIP)

	var avoidCIDRs []string
	avoidCIDRs = append(avoidCIDRs, sw.IngressSubnets...)
	avoidCIDRs = append(avoidCIDRs, sw.OverlaySubnets...)

	ifaceName := docker.DefaultWireGuardInterface
	subnetCIDR := chooseDefaultWireGuardSubnet(avoidIPs, avoidCIDRs...)
	listenPort := docker.DefaultWireGuardPort
	mtu := docker.DefaultWireGuardMTU
	if saved != nil {
		ifaceName = saved.InterfaceName
		subnetCIDR = saved.SubnetCIDR
		listenPort = saved.ListenPort
		mtu = saved.MTU
	}
	if strings.TrimSpace(overrideSubnet) != "" {
		subnetCIDR = strings.TrimSpace(overrideSubnet)
	}
	subnetPfx, err := parseWireGuardSubnet(subnetCIDR)
	if err != nil {
		return nil, err
	}
	subnetCIDR = subnetPfx.String()

	plan := &WireGuardMeshPlan{
		ClusterNodeID:    node.ID,
		ClusterName:      node.Name,
		Configured:       saved != nil && len(saved.Peers) > 0,
		SwarmUsingWG:     sw.WireGuardMesh != nil && sw.WireGuardMesh.SwarmUsingWG,
		NeedsRepair:      sw.WireGuardMesh != nil && sw.WireGuardMesh.NeedsRepair,
		RepairReason:     "",
		CurrentSwarmMode: docker.DetectSwarmNetworkMode(sw),
		InterfaceName:    ifaceName,
		SubnetCIDR:       subnetCIDR,
		ListenPort:       listenPort,
		MTU:              mtu,
		IngressSubnets:   append([]string(nil), sw.IngressSubnets...),
		IngressMTU:       sw.IngressMTU,
		DefaultAddrPool:  append([]string(nil), sw.DefaultAddrPool...),
		OverlaySubnets:   append([]string(nil), sw.OverlaySubnets...),
		NATVXLANWarning:  sw.NATVXLANWarning,
		NATVXLANReason:   sw.NATVXLANReason,
		Members:          make([]WireGuardMeshMemberPlan, 0, len(selected)),
	}
	if sw.WireGuardMesh != nil {
		plan.RepairReason = sw.WireGuardMesh.RepairReason
	}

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

	// Reserve existing saved Mesh IPs inside this subnet so IP assignments never drift.
	usedIPs := map[string]bool{}
	if saved != nil {
		for _, rec := range saved.Peers {
			if ip, err := netip.ParseAddr(strings.TrimSpace(rec.MeshIP)); err == nil && subnetPfx.Contains(ip) {
				usedIPs[ip.String()] = true
			}
		}
	}

	// Order self (Manager) first so Manager reliably gets .1 on fresh setup.
	ordered := append([]docker.SwarmNodeInfo(nil), selected...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].IsSelf != ordered[j].IsSelf {
			return ordered[i].IsSelf
		}
		return ordered[i].Hostname < ordered[j].Hostname
	})

	for _, sn := range ordered {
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

		hostname := sn.Hostname
		if hostname == "" && hasItem {
			hostname = item.NodeName
		}

		var savedRec *wireGuardMeshPeerRecord
		if saved != nil {
			key := wgPeerIdentityKey(hostname, sn.ID)
			if r, ok := saved.Peers[key]; ok {
				savedRec = r
			} else {
				for _, r := range saved.Peers {
					if r.SwarmNodeID != "" && r.SwarmNodeID == sn.ID {
						savedRec = r
						break
					}
				}
			}
		}

		endpointIP := pubIP
		if endpointIP == "" && savedRec != nil {
			endpointIP = netutil.ReachableIP(savedRec.EndpointIP)
		}
		if endpointIP == "" {
			endpointIP = netutil.ReachableIP(sn.Addr)
		}

		meshIP := ""
		pubKey := ""
		if savedRec != nil {
			pubKey = savedRec.PublicKey
			if ip, err := netip.ParseAddr(strings.TrimSpace(savedRec.MeshIP)); err == nil && subnetPfx.Contains(ip) {
				meshIP = ip.String()
			}
		}
		if meshIP == "" {
			meshIP = allocateNextMeshIP(subnetPfx, usedIPs)
		}

		rpcID := ""
		agentOnline := false
		canAutoWG := false
		canAutoRejoin := false
		agentVer := ""
		unavailMsg := ""

		if sn.IsSelf {
			rpcID = node.ID
			agentOnline = s.hub.IsNodeOnline(node.ID)
			agentVer = node.AgentVersion
			canAutoRejoin = agentOnline
			if !agentOnline {
				unavailMsg = "管理节点 Agent 离线"
			} else if !s.hub.SupportsWireGuardMesh(node.ID) {
				unavailMsg = "管理节点 Agent 版本较旧，请先执行「一键更新版本」以支持自动 WireGuard 组网"
			} else {
				canAutoWG = true
			}
		} else if hasItem {
			rpcID = item.ID
			agentOnline = s.hub.IsNodeOnline(rpcID)
			agentVer = item.AgentVersion
			if !agentOnline {
				unavailMsg = "成员节点 Agent 未在线，将提供手动 docker run 组网命令"
			} else if !s.hub.SupportsWireGuardMesh(rpcID) {
				unavailMsg = "成员节点 Agent 版本较旧，请先执行「一键更新版本」（或使用手动组网命令）"
			} else {
				canAutoWG = true
				canAutoRejoin = s.hub.SupportsSwarmRejoin(rpcID)
			}
		} else {
			unavailMsg = "未检测到该节点的 Agent 连接，将提供手动 docker run 组网命令"
		}

		curSwarmAddr := sn.Addr
		if (!sn.IsSelf || sw.WireGuardMesh == nil || !sw.WireGuardMesh.NeedsRepair) && netutil.ReachableIP(curSwarmAddr) == "" {
			if eff := docker.SwarmNodeEffectiveIP(sn); eff != "" {
				curSwarmAddr = eff
			}
		}

		plan.Members = append(plan.Members, WireGuardMeshMemberPlan{
			SwarmNodeID:      sn.ID,
			Hostname:         hostname,
			Role:             sn.Role,
			IsSelf:           sn.IsSelf,
			State:            sn.State,
			CurrentSwarmAddr: curSwarmAddr,
			PublicIP:         pubIP,
			PrivateIP:        privIP,
			EndpointIP:       endpointIP,
			MeshIP:           meshIP,
			PublicKey:        pubKey,
			AgentRPCID:       rpcID,
			AgentOnline:      agentOnline,
			CanAutoSetup:     canAutoWG,
			CanAutoRejoin:    canAutoRejoin,
			AgentVersion:     agentVer,
			UnavailableMsg:   unavailMsg,
		})
	}

	if plan.Configured && saved.SubnetCIDR == plan.SubnetCIDR {
		plan.ManagerRepair = s.planManagerAddressRepair(sw, plan)
	}
	if inspectLive && plan.Configured {
		var wg sync.WaitGroup
		for i := range plan.Members {
			if !plan.Members[i].CanAutoSetup || plan.Members[i].AgentRPCID == "" {
				continue
			}
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				lCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				st, err := s.hub.ManageNodeWireGuard(lCtx, plan.Members[idx].AgentRPCID, s.cfg.AgentImage, docker.WireGuardSetupRequest{
					Action:        "status",
					InterfaceName: ifaceName,
				})
				if err == nil && st != nil {
					plan.Members[idx].LiveStatus = st
				}
			}(i)
		}
		wg.Wait()
	}

	plan.SubnetWarnings = detectSwarmSubnetWarnings(sw, plan.Members, plan.SubnetCIDR)

	// Evaluate persisted vs live MTU to proactively surface PMTUD / Swarm gossip (1400B) risks.
	liveMTUMismatch := false
	liveMTUHigh := false
	minLiveMTU := 0
	for _, m := range plan.Members {
		if m.LiveStatus != nil && m.LiveStatus.Active && m.LiveStatus.MTU > 0 {
			if m.LiveStatus.MTU != plan.MTU {
				liveMTUMismatch = true
			}
			if m.LiveStatus.MTU > docker.DefaultWireGuardMTU {
				liveMTUHigh = true
			}
			if minLiveMTU == 0 || m.LiveStatus.MTU < minLiveMTU {
				minLiveMTU = m.LiveStatus.MTU
			}
		}
	}
	if plan.MTU > docker.DefaultWireGuardMTU || liveMTUHigh {
		plan.RecommendedMTU = docker.DefaultWireGuardMTU
		if liveMTUMismatch && minLiveMTU > 0 && minLiveMTU <= docker.DefaultWireGuardMTU {
			plan.MTUWarning = fmt.Sprintf(
				"当前已持久化 MTU 为 %d，而部分节点运行中网卡 MTU 为 %d（手动 ip link 改动会在容器/宿主机重启后丢失）。建议将 MTU 调整为 %d 并点击同步以持久化到集群配置、容器守护与开机启动脚本（无需重建 Swarm）。",
				plan.MTU, minLiveMTU, docker.DefaultWireGuardMTU,
			)
		} else {
			plan.MTUWarning = fmt.Sprintf(
				"当前隧道 MTU 为 %d（高于推荐值 %d）。部分云主机/公网链路的真实路径有效 MTU 约为 1392，会导致 Docker Swarm Gossip（单包缓冲 1400B）及 VXLAN 报文被静默丢弃（典型报错：no acks received / Bulk sync timed out）。建议下调至 %d 并点击同步持久化（原地生效，不重建 Swarm）。",
				plan.MTU, docker.DefaultWireGuardMTU, docker.DefaultWireGuardMTU,
			)
		}
	} else if liveMTUMismatch && plan.Configured {
		plan.RecommendedMTU = plan.MTU
		plan.MTUWarning = fmt.Sprintf(
			"检测到部分节点实际网卡 MTU（%d）与已保存配置（%d）不一致，建议点击同步使所有节点统一并持久化。",
			minLiveMTU, plan.MTU,
		)
	}

	return plan, nil
}

func (s *Server) handleGetWireGuardMeshPlan(w http.ResponseWriter, r *http.Request) {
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
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	sw, err := s.hub.InspectNodeSwarm(ctx, nodeID)
	if err != nil {
		writeMigrateErr(w, err)
		return
	}
	if sw.LocalNodeState != "active" || !sw.ControlAvailable {
		writeErr(w, http.StatusBadRequest, "仅支持在活跃的 Swarm Manager 节点上规划 WireGuard 组网")
		return
	}
	enrichSwarmClusterInfo(sw, node)
	s.attachSwarmWireGuardAndNAT(ctx, node, sw)
	s.cacheSwarmClusterInfo(nodeID, sw)

	plan, err := s.buildWireGuardMeshPlan(ctx, node, sw, r.URL.Query().Get("subnet_cidr"), r.URL.Query().Get("live") == "true")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) handleGetWireGuardMeshStatus(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	nodeID := chi.URLParam(r, "id")
	jobID := strings.TrimSpace(r.URL.Query().Get("job_id"))
	var job *WireGuardMeshJob
	if jobID != "" {
		job = s.wgMeshes.getByID(jobID)
	} else {
		job = s.wgMeshes.getLatestForCluster(nodeID)
	}
	var summary *docker.WireGuardClusterSummary
	if cached := s.getCachedSwarmInfo(nodeID); cached != nil && cached.WireGuardMesh != nil {
		cp := *cached.WireGuardMesh
		summary = &cp
	} else if saved := s.loadWireGuardMeshState(r.Context(), nodeID); saved != nil && len(saved.Peers) > 0 {
		summary = &docker.WireGuardClusterSummary{
			Configured:    true,
			Active:        true,
			InterfaceName: saved.InterfaceName,
			SubnetCIDR:    saved.SubnetCIDR,
			ListenPort:    saved.ListenPort,
			MTU:           saved.MTU,
			PeerCount:     len(saved.Peers),
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"job":     job,
		"summary": summary,
	})
}

func (s *Server) handleApplyWireGuardMesh(w http.ResponseWriter, r *http.Request) {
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
		InterfaceName   string                `json:"interface_name"`
		SubnetCIDR      string                `json:"subnet_cidr"`
		ListenPort      int                   `json:"listen_port"`
		MTU             int                   `json:"mtu"`
		AutoSwitchSwarm *bool                 `json:"auto_switch_swarm"`
		ManagerRepair   *managerAddressRepair `json:"manager_repair"`
		EndpointIPs     map[string]string     `json:"endpoint_ips"` // swarm_node_id -> public endpoint IP
		MeshIPs         map[string]string     `json:"mesh_ips"`     // swarm_node_id -> mesh IP
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}

	if active := s.wgMeshes.getLatestForCluster(nodeID); active != nil && active.Status == "running" {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "该集群正在执行 WireGuard 组网任务，请等待完成",
			"job":   active,
		})
		return
	}
	if activeSw := s.swarmSwitches.getLatestForCluster(nodeID); activeSw != nil && activeSw.Status == "running" {
		writeErr(w, http.StatusConflict, "该集群正在执行 Swarm 网络切换，请等待完成后再操作")
		return
	}

	ifaceName, err := docker.NormalizeWireGuardInterface(req.InterfaceName)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	listenPort := req.ListenPort
	if listenPort == 0 {
		listenPort = docker.DefaultWireGuardPort
	}
	if listenPort < 1 || listenPort > 65535 {
		writeErr(w, http.StatusBadRequest, "UDP 监听端口必须在 1-65535 之间")
		return
	}
	mtu := req.MTU
	if mtu == 0 {
		mtu = docker.DefaultWireGuardMTU
	}
	if mtu < 1280 || mtu > 1500 {
		writeErr(w, http.StatusBadRequest, "MTU 必须在 1280-1500 之间")
		return
	}
	autoSwitch := true
	if req.AutoSwitchSwarm != nil {
		autoSwitch = *req.AutoSwitchSwarm
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	sw, err := s.hub.InspectNodeSwarm(ctx, nodeID)
	if err != nil {
		writeMigrateErr(w, err)
		return
	}
	if sw.LocalNodeState != "active" || !sw.ControlAvailable {
		writeErr(w, http.StatusBadRequest, "仅支持在活跃的 Swarm Manager 节点上配置 WireGuard 组网")
		return
	}
	enrichSwarmClusterInfo(sw, node)
	s.attachSwarmWireGuardAndNAT(ctx, node, sw)

	plan, err := s.buildWireGuardMeshPlan(ctx, node, sw, req.SubnetCIDR, false)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(plan.Members) < 2 {
		writeErr(w, http.StatusBadRequest, "集群至少需要 2 台就绪或 Agent 在线的节点才能组建/修复 WireGuard 内网")
		return
	}
	subnetPfx, err := parseWireGuardSubnet(plan.SubnetCIDR)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.ManagerRepair != nil {
		if !autoSwitch || req.SubnetCIDR != "" || req.InterfaceName != "" || req.ListenPort != 0 || req.MTU != 0 ||
			len(req.EndpointIPs)+len(req.MeshIPs) != 0 {
			writeErr(w, http.StatusBadRequest, "修复 Manager 地址时不能同时更改组网参数")
			return
		}
		if plan.ManagerRepair == nil || *req.ManagerRepair != *plan.ManagerRepair {
			writeErr(w, http.StatusConflict, "集群状态或修复目标已变化，请刷新组网规划")
			return
		}
		if plan.ManagerRepair.BlockedReason != "" {
			writeErr(w, http.StatusConflict, plan.ManagerRepair.BlockedReason)
			return
		}
		s.startWireGuardJob(w, r, node, sw, plan, subnetPfx, true, true)
		return
	}
	if autoSwitch && plan.ManagerRepair != nil {
		writeErr(w, http.StatusConflict, "检测到 Manager 管理地址异常，请使用「一键修复 Manager 地址」，避免重建集群")
		return
	}
	plan.InterfaceName = ifaceName
	plan.ListenPort = listenPort
	plan.MTU = mtu

	// Apply user overrides & validate uniqueness and reachability.
	seenMeshIPs := map[string]string{}
	for i := range plan.Members {
		m := &plan.Members[i]
		if ov := stripPortFromIP(req.EndpointIPs[m.SwarmNodeID]); ov != "" {
			m.EndpointIP = ov
		}
		if ov := stripPortFromIP(req.MeshIPs[m.SwarmNodeID]); ov != "" {
			m.MeshIP = ov
		}
		if ip := netutil.ReachableIP(m.EndpointIP); ip == "" {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("节点 %s 缺少有效的公网/互通 Endpoint IP", m.Hostname))
			return
		} else {
			m.EndpointIP = ip
		}
		mip, perr := netip.ParseAddr(strings.TrimSpace(m.MeshIP))
		if perr != nil || !mip.Is4() || !subnetPfx.Contains(mip) {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("节点 %s 的 WireGuard IP %q 不在网段 %s 内", m.Hostname, m.MeshIP, subnetPfx.String()))
			return
		}
		m.MeshIP = mip.String()
		if prev, dup := seenMeshIPs[m.MeshIP]; dup {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("节点 %s 与 %s 分配了重复的 WireGuard IP %s", prev, m.Hostname, m.MeshIP))
			return
		}
		seenMeshIPs[m.MeshIP] = m.Hostname
	}

	s.startWireGuardJob(w, r, node, sw, plan, subnetPfx, autoSwitch, false)
}

func (s *Server) startWireGuardJob(w http.ResponseWriter, r *http.Request, node *store.Node, sw *docker.SwarmClusterInfo, plan *WireGuardMeshPlan, subnetPfx netip.Prefix, autoSwitch, repairOnly bool) {
	now := time.Now().Unix()
	nodeID := node.ID
	ifaceName, listenPort, mtu := plan.InterfaceName, plan.ListenPort, plan.MTU
	job := &WireGuardMeshJob{
		ID:              store.NewID(),
		ClusterNodeID:   nodeID,
		ClusterName:     node.Name,
		InterfaceName:   ifaceName,
		SubnetCIDR:      subnetPfx.String(),
		ListenPort:      listenPort,
		MTU:             mtu,
		AutoSwitchSwarm: autoSwitch,
		Status:          "running",
		Phase:           "preparing",
		ProgressPct:     8,
		Message:         fmt.Sprintf("正在为 %d 台节点生成 WireGuard 密钥与组网配置...", len(plan.Members)),
		Logs:            []string{fmt.Sprintf("开始一键 WireGuard 组网：接口=%s，网段=%s，UDP 端口=%d，MTU=%d，自动切换 Swarm=%v", ifaceName, subnetPfx.String(), listenPort, mtu, autoSwitch)},
		Members:         make([]*WireGuardMeshMemberStatus, 0, len(plan.Members)),
		StartedAt:       now,
	}
	for _, m := range plan.Members {
		job.Members = append(job.Members, &WireGuardMeshMemberStatus{
			SwarmNodeID: m.SwarmNodeID,
			Hostname:    m.Hostname,
			Role:        m.Role,
			IsSelf:      m.IsSelf,
			EndpointIP:  m.EndpointIP,
			MeshIP:      m.MeshIP,
			Status:      "pending",
			Message:     "等待下发 WireGuard 配置...",
		})
	}

	if repairOnly {
		job.Message = "正在检查现有 WireGuard 隧道和 Manager 身份"
		job.Logs = []string{fmt.Sprintf("修复 ManagerStatus.Addr，当前 %s，目标 %s:2377", plan.ManagerRepair.From, plan.ManagerRepair.TargetIP)}
		for _, member := range job.Members {
			member.Message = "等待校验现有隧道"
		}
	}
	s.wgMeshes.mu.Lock()
	if s.wgMeshes.busyLocked(nodeID) {
		s.wgMeshes.mu.Unlock()
		writeErr(w, http.StatusConflict, "该集群已有组网任务在运行")
		return
	}
	if active := s.swarmSwitches.getLatestForCluster(nodeID); active != nil && active.Status == "running" {
		s.wgMeshes.mu.Unlock()
		writeErr(w, http.StatusConflict, "该集群正在切换 Swarm 网络")
		return
	}
	s.wgMeshes.jobs[job.ID] = job
	s.wgMeshes.latestByCl[nodeID] = job.ID
	if len(s.wgMeshes.jobs) > 16 {
		for k, v := range s.wgMeshes.jobs {
			if k != job.ID && v.Status != "running" {
				delete(s.wgMeshes.jobs, k)
				if len(s.wgMeshes.jobs) <= 16 {
					break
				}
			}
		}
	}
	snap := s.wgMeshes.cloneJob(job)
	s.wgMeshes.mu.Unlock()

	if repairOnly {
		s.audit(r, "swarm.repair_manager_addr", "node", nodeID, map[string]any{"job_id": job.ID, "repair": plan.ManagerRepair})
		go s.runManagerAddressRepair(job, node, plan)
		writeJSON(w, http.StatusAccepted, snap)
		return
	}
	s.audit(r, "swarm.wireguard_apply", "node", nodeID, map[string]any{
		"name":              node.Name,
		"interface_name":    ifaceName,
		"subnet_cidr":       subnetPfx.String(),
		"listen_port":       listenPort,
		"mtu":               mtu,
		"auto_switch_swarm": autoSwitch,
		"members":           len(plan.Members),
		"job_id":            job.ID,
	})

	go s.runWireGuardMeshJob(job, node, plan, sw, subnetPfx)
	writeJSON(w, http.StatusAccepted, snap)
}

// A rejoin can change node IDs. Verify each planned address against a live,
// ready member and check the manager's Raft endpoint independently.
func verifyWireGuardSwarm(sw *docker.SwarmClusterInfo, plan *WireGuardMeshPlan) error {
	if sw == nil {
		return errors.New("无法读取 Swarm 状态")
	}
	ready := make(map[string]docker.SwarmNodeInfo)
	for _, sn := range sw.SwarmNodes {
		if sn.State == "ready" {
			ready[docker.SwarmNodeEffectiveIP(sn)] = sn
		}
	}
	verifiedManager := false
	for _, m := range plan.Members {
		if m.IsSelf {
			if err := verifySwarmManager(sw, m.MeshIP); err != nil {
				return err
			}
			verifiedManager = true
		}
		sn, ok := ready[m.MeshIP]
		if !ok || sn.IsSelf != m.IsSelf || (sn.ID != m.SwarmNodeID && !strings.EqualFold(sn.Hostname, m.Hostname)) {
			return fmt.Errorf("Swarm 节点 %s 未在 %s 就绪", m.Hostname, m.MeshIP)
		}
	}
	if !verifiedManager {
		return errors.New("组网规划缺少本机 Manager")
	}
	if wg := sw.WireGuardMesh; wg != nil && (wg.NeedsRepair || !wg.SwarmUsingWG) {
		return errors.New("仍有 Swarm 节点未通过 WireGuard 地址校验")
	}
	return nil
}

func (s *Server) runWireGuardMeshJob(job *WireGuardMeshJob, clusterNode *store.Node, plan *WireGuardMeshPlan, preSwarm *docker.SwarmClusterInfo, subnetPfx netip.Prefix) {
	update := func(fn func(j *WireGuardMeshJob)) {
		s.wgMeshes.mu.Lock()
		fn(job)
		s.wgMeshes.mu.Unlock()
	}
	appendLog := func(line string) {
		update(func(j *WireGuardMeshJob) {
			j.Logs = append(j.Logs, line)
		})
	}

	// ---- Step 1: Load/generate Curve25519 keys + PSK & save encrypted mesh state ----
	bgCtx := context.Background()
	meshState := s.loadWireGuardMeshState(bgCtx, clusterNode.ID)
	if meshState == nil {
		meshState = &wireGuardMeshState{Peers: map[string]*wireGuardMeshPeerRecord{}}
	}
	meshState.InterfaceName = plan.InterfaceName
	meshState.SubnetCIDR = subnetPfx.String()
	meshState.ListenPort = plan.ListenPort
	meshState.MTU = plan.MTU
	if meshState.PresharedKey == "" || docker.ValidateWireGuardKey(meshState.PresharedKey) != nil {
		psk, err := docker.GenerateWireGuardPresharedKey()
		if err != nil {
			update(func(j *WireGuardMeshJob) {
				j.Status = "failed"
				j.Phase = "done"
				j.ProgressPct = 100
				j.Error = "生成 WireGuard 预共享密钥失败: " + err.Error()
				j.Message = "密钥生成失败"
				j.FinishedAt = time.Now().Unix()
			})
			return
		}
		meshState.PresharedKey = psk
	}

	memberRecords := make([]*wireGuardMeshPeerRecord, len(plan.Members))
	now := time.Now().Unix()
	for i, m := range plan.Members {
		key := wgPeerIdentityKey(m.Hostname, m.SwarmNodeID)
		rec := meshState.Peers[key]
		if rec == nil {
			for _, existing := range meshState.Peers {
				if existing.SwarmNodeID != "" && existing.SwarmNodeID == m.SwarmNodeID {
					rec = existing
					break
				}
			}
		}
		if rec == nil || docker.ValidateWireGuardKey(rec.PrivateKey) != nil || docker.ValidateWireGuardKey(rec.PublicKey) != nil {
			priv, pub, err := docker.GenerateWireGuardKeyPair()
			if err != nil {
				update(func(j *WireGuardMeshJob) {
					j.Status = "failed"
					j.Phase = "done"
					j.ProgressPct = 100
					j.Error = fmt.Sprintf("为节点 %s 生成密钥对失败: %v", m.Hostname, err)
					j.Message = "密钥生成失败"
					j.FinishedAt = time.Now().Unix()
				})
				return
			}
			rec = &wireGuardMeshPeerRecord{
				Key:        key,
				PrivateKey: priv,
				PublicKey:  pub,
			}
		}
		rec.Key = key
		rec.Hostname = m.Hostname
		rec.SwarmNodeID = m.SwarmNodeID
		rec.MeshIP = m.MeshIP
		rec.EndpointIP = m.EndpointIP
		rec.UpdatedAt = now
		meshState.Peers[key] = rec
		memberRecords[i] = rec
		update(func(j *WireGuardMeshJob) {
			j.Members[i].PublicKey = rec.PublicKey
		})
	}
	if err := s.saveWireGuardMeshState(bgCtx, clusterNode.ID, meshState); err != nil {
		appendLog("WARN: 持久化 WireGuard 组网配置失败: " + err.Error())
	} else {
		appendLog(fmt.Sprintf("[1/4] 已生成并加密保存 %d 台节点的 X25519 密钥与虚拟 IP 映射", len(plan.Members)))
	}

	// Build full-mesh WireGuardSetupRequest per node.
	agentImage := strings.TrimSpace(s.cfg.AgentImage)
	if agentImage == "" {
		agentImage = "huayu8/tinypass:latest"
	}
	prefixBits := subnetPfx.Bits()
	nodeRequests := make([]docker.WireGuardSetupRequest, len(plan.Members))
	for i, m := range plan.Members {
		peers := make([]docker.WireGuardPeerSpec, 0, len(plan.Members)-1)
		verifyIPs := make([]string, 0, len(plan.Members)-1)
		for j, other := range plan.Members {
			if i == j {
				continue
			}
			peers = append(peers, docker.WireGuardPeerSpec{
				Hostname:            other.Hostname,
				PublicKey:           memberRecords[j].PublicKey,
				PresharedKey:        meshState.PresharedKey,
				Endpoint:            net.JoinHostPort(other.EndpointIP, fmt.Sprintf("%d", plan.ListenPort)),
				AllowedIPs:          other.MeshIP + "/32",
				PersistentKeepalive: 25,
			})
			verifyIPs = append(verifyIPs, other.MeshIP)
		}
		nodeRequests[i] = docker.WireGuardSetupRequest{
			Action:        "up",
			InterfaceName: plan.InterfaceName,
			AddressCIDR:   fmt.Sprintf("%s/%d", m.MeshIP, prefixBits),
			ListenPort:    plan.ListenPort,
			MTU:           plan.MTU,
			PrivateKey:    memberRecords[i].PrivateKey,
			Peers:         peers,
			VerifyPeers:   verifyIPs,
		}
	}

	// ---- Step 2: Deploy/sync WireGuard container on all capable nodes in parallel ----
	update(func(j *WireGuardMeshJob) {
		j.Phase = "deploying"
		j.ProgressPct = 22
		j.Message = fmt.Sprintf("步骤 2/4：正在向 %d 台节点下发并启动 WireGuard 虚拟网卡 (%s)...", len(plan.Members), plan.InterfaceName)
	})

	deployedIndices := make([]int, 0, len(plan.Members))
	var depMu sync.Mutex
	var wg sync.WaitGroup
	for i := range plan.Members {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			m := plan.Members[idx]
			manualCmd, _ := docker.BuildManualWireGuardCommand(agentImage, nodeRequests[idx])

			if !m.CanAutoSetup || m.AgentRPCID == "" {
				reason := m.UnavailableMsg
				if reason == "" {
					reason = "节点 Agent 离线或版本较旧，不支持自动配置 WireGuard"
				}
				update(func(j *WireGuardMeshJob) {
					j.Members[idx].Status = "manual_required"
					j.Members[idx].Error = reason
					j.Members[idx].Message = "需升级 Agent 或手动执行组网命令"
					j.Members[idx].ManualCommand = manualCmd
					j.Logs = append(j.Logs, fmt.Sprintf("[2/4] %s 需手动组网：%s", m.Hostname, reason))
				})
				return
			}

			update(func(j *WireGuardMeshJob) {
				j.Members[idx].Status = "deploying"
				j.Members[idx].Message = fmt.Sprintf("正在启动 %s (%s/%d)...", plan.InterfaceName, m.MeshIP, prefixBits)
			})

			dCtx, dCancel := context.WithTimeout(bgCtx, 28*time.Second)
			st, err := s.hub.ManageNodeWireGuard(dCtx, m.AgentRPCID, agentImage, nodeRequests[idx])
			dCancel()
			if err != nil || st == nil || !st.Active {
				errMsg := "WireGuard 网卡未能进入 UP 状态"
				if err != nil {
					errMsg = err.Error()
				} else if st != nil && st.Error != "" {
					errMsg = st.Error
				}
				update(func(j *WireGuardMeshJob) {
					j.Members[idx].Status = "failed"
					j.Members[idx].Error = errMsg
					j.Members[idx].Message = "启动 WireGuard 失败"
					j.Members[idx].ManualCommand = manualCmd
					j.Logs = append(j.Logs, fmt.Sprintf("ERROR: %s 启动 WireGuard 失败: %s", m.Hostname, errMsg))
				})
				return
			}

			bootNote := ""
			if st.BootPersistent {
				bootNote = "，已安装开机先于 Docker 启动的 systemd 持久化服务"
			}
			update(func(j *WireGuardMeshJob) {
				j.Members[idx].Status = "verifying"
				j.Members[idx].Message = fmt.Sprintf("网卡 %s (%s) 已就绪，等待全节点握手校验...", plan.InterfaceName, m.MeshIP)
				j.Logs = append(j.Logs, fmt.Sprintf("[2/4] %s 已启动 WireGuard (%s, IP=%s, UDP:%d%s)", m.Hostname, plan.InterfaceName, m.MeshIP, plan.ListenPort, bootNote))
			})
			depMu.Lock()
			deployedIndices = append(deployedIndices, idx)
			depMu.Unlock()
		}(i)
	}
	wg.Wait()

	allDeployed := len(deployedIndices) == len(plan.Members)
	if len(deployedIndices) == 0 {
		update(func(j *WireGuardMeshJob) {
			j.Status = "failed"
			j.Phase = "done"
			j.ProgressPct = 100
			j.Error = "没有任何节点成功启动 WireGuard（请先执行「一键更新版本」升级各节点 Agent）"
			j.Message = "WireGuard 组网未启动"
			j.FinishedAt = time.Now().Unix()
		})
		return
	}

	// ---- Step 3: Active Tunnel Verification Gate (Handshake + ICMP Ping across ALL pairs) ----
	update(func(j *WireGuardMeshJob) {
		j.Phase = "verifying"
		j.ProgressPct = 50
		j.Message = fmt.Sprintf("步骤 3/4：正在实测 %d 台节点间的 WireGuard 加密握手与内网连通性 (UDP %d)...", len(deployedIndices), plan.ListenPort)
	})
	appendLog(fmt.Sprintf("[3/4] 开始双向握手与内网 Ping 连通性校验（安全闸门：全部连通后再改动 Swarm）..."))

	meshIPToHost := map[string]string{}
	for _, m := range plan.Members {
		meshIPToHost[m.MeshIP] = m.Hostname
	}

	allVerified := false
	minFailedEffectiveMTU := 0
	mtuProbeFailed := false
	runVerifyPass := func(attempts int) (bool, bool, int) {
		verified := false
		failedMTU := false
		minEff := 0
		for attempt := 1; attempt <= attempts; attempt++ {
			if attempt > 1 {
				time.Sleep(2500 * time.Millisecond)
			} else {
				time.Sleep(1200 * time.Millisecond)
			}

			passCount := 0
			passFailedMTU := false
			passMinEff := 0
			var verMu sync.Mutex
			var vwg sync.WaitGroup
			for _, idx := range deployedIndices {
				vwg.Add(1)
				go func(i int) {
					defer vwg.Done()
					m := plan.Members[i]
					vCtx, vCancel := context.WithTimeout(bgCtx, 12*time.Second)
					st, err := s.hub.ManageNodeWireGuard(vCtx, m.AgentRPCID, agentImage, docker.WireGuardSetupRequest{
						Action:        "status",
						InterfaceName: plan.InterfaceName,
						VerifyPeers:   nodeRequests[i].VerifyPeers,
					})
					vCancel()
					if err != nil || st == nil {
						return
					}
					checks := make([]WireGuardPeerCheckResult, 0, len(st.Peers))
					okPeers := 0
					localMTUFail := false
					localMinEff := 0
					for _, p := range st.Peers {
						checks = append(checks, WireGuardPeerCheckResult{
							PeerHostname:      meshIPToHost[p.PeerIP],
							PeerMeshIP:        p.PeerIP,
							HandshakeRecent:   p.HandshakeRecent,
							PingOK:            p.PingOK,
							PingLatencyMS:     p.PingLatencyMS,
							MTUProbeSupported: p.MTUProbeSupported,
							MTUProbeSize:      p.MTUProbeSize,
							MTUProbeOK:        p.MTUProbeOK,
							EffectiveMTU:      p.EffectiveMTU,
							RxBytes:           p.RxBytes,
							TxBytes:           p.TxBytes,
						})
						if p.PingOK || p.HandshakeRecent {
							okPeers++
						}
						if p.MTUProbeSupported && !p.MTUProbeOK {
							localMTUFail = true
							if p.EffectiveMTU > 0 && (localMinEff == 0 || p.EffectiveMTU < localMinEff) {
								localMinEff = p.EffectiveMTU
							}
						}
					}
					expectedPeers := len(deployedIndices) - 1
					nodeOK := expectedPeers > 0 && okPeers >= expectedPeers
					update(func(j *WireGuardMeshJob) {
						j.Members[i].PeerChecks = checks
						if nodeOK {
							j.Members[i].Status = "ready"
							if localMTUFail {
								j.Members[i].Message = fmt.Sprintf("隧道已连通，但 DF 大包 MTU=%d 不通（实测有效 %d）", plan.MTU, localMinEff)
							} else {
								j.Members[i].Message = fmt.Sprintf("隧道已打通 (%d/%d 对端可达)", okPeers, expectedPeers)
							}
						} else {
							j.Members[i].Message = fmt.Sprintf("握手校验中 (%d/%d 对端可达)...", okPeers, expectedPeers)
						}
					})
					if nodeOK {
						verMu.Lock()
						passCount++
						if localMTUFail {
							passFailedMTU = true
							if localMinEff > 0 && (passMinEff == 0 || localMinEff < passMinEff) {
								passMinEff = localMinEff
							}
						}
						verMu.Unlock()
					}
				}(idx)
			}
			vwg.Wait()

			update(func(j *WireGuardMeshJob) {
				j.ProgressPct = 50 + (attempt * 5)
			})
			if allDeployed && passCount == len(plan.Members) {
				verified = true
				failedMTU = passFailedMTU
				minEff = passMinEff
				break
			}
		}
		return verified, failedMTU, minEff
	}

	allVerified, mtuProbeFailed, minFailedEffectiveMTU = runVerifyPass(4)

	// Automatic PMTU down-tuning: if small ping/handshake passed but DF large-packet probe failed
	// (e.g. MTU=1420 over a 1392 real path MTU), automatically lower & persist MTU across DB,
	// tinypass-wg-mesh containers, and pre-Docker systemd boot scripts before touching Swarm.
	if allVerified && mtuProbeFailed {
		safeMTU := docker.RecommendSafeWireGuardMTU(plan.MTU, minFailedEffectiveMTU)
		if safeMTU < plan.MTU {
			appendLog(fmt.Sprintf(
				"[3/4] 检测到 DF 大包 MTU 探测失败（当前 MTU=%d，路径实测有效 MTU=%d），正在自动下调并持久化隧道 MTU 至 %d 以避免 Swarm Gossip/VXLAN 静默丢包...",
				plan.MTU, minFailedEffectiveMTU, safeMTU,
			))
			plan.MTU = safeMTU
			meshState.MTU = safeMTU
			_ = s.saveWireGuardMeshState(bgCtx, clusterNode.ID, meshState)
			update(func(j *WireGuardMeshJob) {
				j.MTU = safeMTU
				j.Message = fmt.Sprintf("步骤 3/4：检测到路径 MTU 受限，正在自动将隧道 MTU 下调并持久化为 %d...", safeMTU)
			})
			var rwg sync.WaitGroup
			for _, idx := range deployedIndices {
				nodeRequests[idx].MTU = safeMTU
				rwg.Add(1)
				go func(i int) {
					defer rwg.Done()
					m := plan.Members[i]
					dCtx, dCancel := context.WithTimeout(bgCtx, 25*time.Second)
					_, _ = s.hub.ManageNodeWireGuard(dCtx, m.AgentRPCID, agentImage, nodeRequests[i])
					dCancel()
				}(idx)
			}
			rwg.Wait()
			allVerified, mtuProbeFailed, minFailedEffectiveMTU = runVerifyPass(2)
			if allVerified && !mtuProbeFailed {
				appendLog(fmt.Sprintf("[3/4] 隧道 MTU 已成功下调并持久化为 %d，DF 大包校验全部通过！", safeMTU))
			} else {
				appendLog(fmt.Sprintf("WARN: 已将 MTU 下调并持久化为 %d，但部分链路 DF 大包仍未通过（实测有效 MTU=%d），可在面板中进一步调低至 1280", safeMTU, minFailedEffectiveMTU))
			}
		}
	}

	if !allVerified {
		for _, idx := range deployedIndices {
			update(func(j *WireGuardMeshJob) {
				if j.Members[idx].Status != "ready" {
					j.Members[idx].Status = "failed"
					j.Members[idx].Error = fmt.Sprintf("部分对端 WireGuard 握手或 Ping 失败，请检查云安全组是否已双向放行 UDP %d", plan.ListenPort)
					j.Members[idx].Message = fmt.Sprintf("隧道未全连通（请检查 UDP %d 防火墙）", plan.ListenPort)
				}
			})
		}
		reason := fmt.Sprintf(
			"WireGuard 网卡已部署，但节点间隧道握手未全部通过——为避免中断集群，已暂停切换 Docker Swarm。请确认各节点防火墙/安全组已双向放行 UDP %d（若存在离线/旧版 Agent 节点，请先更新或执行手动命令），然后点击「重试组网校验」。",
			plan.ListenPort,
		)
		update(func(j *WireGuardMeshJob) {
			j.Status = "partial"
			j.Phase = "done"
			j.ProgressPct = 100
			j.TunnelVerified = false
			j.Error = reason
			j.Message = reason
			j.Logs = append(j.Logs, "WARN: "+reason)
			j.FinishedAt = time.Now().Unix()
		})
		return
	}

	update(func(j *WireGuardMeshJob) {
		j.TunnelVerified = true
		j.ProgressPct = 72
		j.Logs = append(j.Logs, fmt.Sprintf("[3/4] 全部 %d 台节点 WireGuard 隧道握手与内网 Ping 校验通过！", len(plan.Members)))
	})

	// ---- Step 4: Optionally switch Docker Swarm onto the verified WireGuard IPs ----
	if !job.AutoSwitchSwarm {
		finalCtx, finalCancel := context.WithTimeout(bgCtx, 15*time.Second)
		finalSw, _ := s.hub.InspectNodeSwarm(finalCtx, clusterNode.ID)
		if finalSw != nil {
			enrichSwarmClusterInfo(finalSw, clusterNode)
			s.attachSwarmWireGuardAndNAT(finalCtx, clusterNode, finalSw)
			s.cacheSwarmClusterInfo(clusterNode.ID, finalSw)
		}
		finalCancel()
		update(func(j *WireGuardMeshJob) {
			j.Status = "completed"
			j.Phase = "done"
			j.ProgressPct = 100
			j.Swarm = finalSw
			j.Message = fmt.Sprintf("WireGuard 全互联加密内网 (%s) 已打通并校验通过（未切换 Swarm，可随时点击切换）", subnetPfx.String())
			j.Logs = append(j.Logs, "[完成] WireGuard 组网已完成，按选项保留当前 Docker Swarm 配置")
			j.FinishedAt = time.Now().Unix()
		})
		return
	}

	// Status.Addr can match the tunnel while ManagerStatus.Addr still points
	// at 127.0.0.1. Neither shortcut may bypass a broken Raft endpoint.
	alreadyOnWG := true
	allReady := true
	mgrOnWG := false
	for _, m := range plan.Members {
		onWG := m.State == "ready" && strings.TrimSpace(m.CurrentSwarmAddr) == m.MeshIP
		if m.IsSelf {
			if addr := preSwarm.SelfManagerAddr(); addr != "" && stripPortFromIP(addr) != m.MeshIP {
				appendLog(fmt.Sprintf("[4/4] ManagerStatus.Addr=%s 与目标 %s 不符，需要重新绑定 Manager", addr, m.MeshIP))
				onWG = false
			}
			mgrOnWG = onWG
		}
		if m.State != "ready" {
			allReady = false
		}
		if !onWG {
			alreadyOnWG = false
		}
	}

	// If Manager is already healthy on its WireGuard IP and only workers were down while the tunnel
	// was broken (e.g. due to prior MTU blackhole / gossip timeout), give Docker Swarm ~10s to reconnect naturally before rebuilding.
	if !alreadyOnWG && mgrOnWG && !allReady {
		appendLog("[4/4] WireGuard 隧道已恢复，等待离线 Worker 自动重连 Swarm（最多 10 秒）...")
		for waitAttempt := 0; waitAttempt < 5; waitAttempt++ {
			time.Sleep(2 * time.Second)
			rCtx, rCancel := context.WithTimeout(bgCtx, 10*time.Second)
			liveSw, rerr := s.hub.InspectNodeSwarm(rCtx, clusterNode.ID)
			rCancel()
			if rerr == nil && verifyWireGuardSwarm(liveSw, plan) == nil {
				alreadyOnWG = true
				appendLog("[4/4] 离线 Worker 已通过恢复的 WireGuard 隧道自动重新上线，无需重建 Swarm")
				break
			}
		}
	}

	if alreadyOnWG {
		finalCtx, finalCancel := context.WithTimeout(bgCtx, 15*time.Second)
		finalSw, verifyErr := s.hub.InspectNodeSwarm(finalCtx, clusterNode.ID)
		if finalSw != nil {
			enrichSwarmClusterInfo(finalSw, clusterNode)
			s.attachSwarmWireGuardAndNAT(finalCtx, clusterNode, finalSw)
			s.cacheSwarmClusterInfo(clusterNode.ID, finalSw)
		}
		finalCancel()
		if verifyErr == nil {
			verifyErr = verifyWireGuardSwarm(finalSw, plan)
		}
		update(func(j *WireGuardMeshJob) {
			j.Phase = "done"
			j.ProgressPct = 100
			j.Swarm = finalSw
			j.FinishedAt = time.Now().Unix()
			if verifyErr != nil {
				j.Status = "partial"
				j.Error = verifyErr.Error()
				j.Message = "WireGuard 隧道已打通，Swarm 最终校验未通过。"
				j.Logs = append(j.Logs, "ERROR: "+j.Error)
				return
			}
			j.Status = "completed"
			j.SwarmSwitched = true
			for _, m := range j.Members {
				m.Status = "switched"
				m.Message = fmt.Sprintf("WireGuard 隧道与 Swarm 地址 (%s) 均已就绪", m.MeshIP)
			}
			j.Message = fmt.Sprintf("WireGuard 加密内网已同步，全部 %d 台 Swarm 节点均已运行在 %s 上", len(plan.Members), subnetPfx.String())
			j.Logs = append(j.Logs, "[4/4] 所有 Swarm 节点已在使用 WireGuard 内网 IP 且全部就绪，无需重建集群")
		})
		return
	}

	update(func(j *WireGuardMeshJob) {
		j.Phase = "switching_swarm"
		j.ProgressPct = 76
		j.Message = "步骤 4/4：WireGuard 隧道已打通，正在自动将 Docker Swarm 切换/修复至 WireGuard 虚拟内网..."
		j.Logs = append(j.Logs, "[4/4] 启动 Docker Swarm 内网切换/修复（使用已验证的 WireGuard 虚拟 IP，并显式绑定 DataPathAddr）...")
	})

	// Build SwarmSwitchPlan with explicit WireGuard Mesh IPs (both AdvertiseAddr and DataPathAddr) and execute inline.
	swPlanCtx, swPlanCancel := context.WithTimeout(bgCtx, 15*time.Second)
	swPlan := s.buildSwarmSwitchPlan(swPlanCtx, clusterNode, preSwarm, "private")
	swPlanCancel()

	meshIPBySwarmID := map[string]string{}
	for _, m := range plan.Members {
		meshIPBySwarmID[m.SwarmNodeID] = m.MeshIP
	}
	var mgrWGIP string
	for i := range swPlan.Members {
		if wgIP := meshIPBySwarmID[swPlan.Members[i].SwarmNodeID]; wgIP != "" {
			swPlan.Members[i].TargetAddr = wgIP
			swPlan.Members[i].DataPathAddr = wgIP
		}
		if swPlan.Members[i].IsSelf {
			mgrWGIP = swPlan.Members[i].TargetAddr
		}
	}

	swJob := &SwarmSwitchJob{
		ID:            store.NewID(),
		ClusterNodeID: clusterNode.ID,
		ClusterName:   clusterNode.Name,
		TargetMode:    "private",
		ManagerAddr:   net.JoinHostPort(mgrWGIP, "2377"),
		Status:        "running",
		ProgressPct:   10,
		Message:       fmt.Sprintf("正在将 Swarm 切换至 WireGuard 内网 (%s)...", mgrWGIP),
		Logs:          []string{fmt.Sprintf("由 WireGuard 一键组网触发 Swarm 内网切换，Manager 目标地址：%s", mgrWGIP)},
		Members:       make([]*SwarmSwitchMemberStatus, 0, len(swPlan.Members)),
		StartedAt:     time.Now().Unix(),
	}
	for _, m := range swPlan.Members {
		swJob.Members = append(swJob.Members, &SwarmSwitchMemberStatus{
			SwarmNodeID:  m.SwarmNodeID,
			Hostname:     m.Hostname,
			Role:         m.Role,
			IsSelf:       m.IsSelf,
			PreviousAddr: m.CurrentAddr,
			TargetAddr:   m.TargetAddr,
			Status:       "pending",
			Message:      "等待切换至 WireGuard 内网...",
		})
	}
	s.swarmSwitches.mu.Lock()
	s.swarmSwitches.jobs[swJob.ID] = swJob
	s.swarmSwitches.latestByCl[clusterNode.ID] = swJob.ID
	s.swarmSwitches.mu.Unlock()

	// Run Swarm switch synchronously while mirroring live status onto wgJob.
	doneSwitch := make(chan struct{})
	go func() {
		defer close(doneSwitch)
		s.runSwarmSwitchJob(swJob, clusterNode, swPlan, preSwarm)
	}()

	ticker := time.NewTicker(800 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-doneSwitch:
			goto switchFinished
		case <-ticker.C:
			snapSw := s.swarmSwitches.getByID(swJob.ID)
			if snapSw != nil {
				update(func(j *WireGuardMeshJob) {
					j.SwarmSwitchJob = snapSw
					j.ProgressPct = 76 + (snapSw.ProgressPct*22)/100
					j.Message = "步骤 4/4：" + snapSw.Message
				})
			}
		}
	}

switchFinished:
	finalSwJob := s.swarmSwitches.getByID(swJob.ID)
	finalSw := finalSwJob.Swarm
	if finalSw != nil {
		fCtx, fCancel := context.WithTimeout(bgCtx, 10*time.Second)
		s.attachSwarmWireGuardAndNAT(fCtx, clusterNode, finalSw)
		s.cacheSwarmClusterInfo(clusterNode.ID, finalSw)
		fCancel()
	}

	// Map final Swarm switch outcomes back to member statuses.
	swMemberByHost := map[string]*SwarmSwitchMemberStatus{}
	for _, sm := range finalSwJob.Members {
		swMemberByHost[strings.ToLower(sm.Hostname)] = sm
	}
	update(func(j *WireGuardMeshJob) {
		j.SwarmSwitchJob = finalSwJob
		j.Swarm = finalSw
		j.Phase = "done"
		j.ProgressPct = 100
		j.FinishedAt = time.Now().Unix()
		for _, line := range finalSwJob.Logs {
			j.Logs = append(j.Logs, "[Swarm] "+line)
		}
		for _, m := range j.Members {
			if sm := swMemberByHost[strings.ToLower(m.Hostname)]; sm != nil {
				if sm.Status == "pending" && finalSwJob.Status == "failed" {
					m.Message = "已验证隧道，Manager 切换未成功，未执行重连"
				} else if sm.Status == "succeeded" {
					m.Status = "switched"
					m.Message = fmt.Sprintf("WireGuard 与 Swarm (%s) 均已就绪", m.MeshIP)
				} else {
					m.Status = sm.Status
					m.Message = sm.Message
					m.Error = sm.Error
					if sm.ManualCommand != "" {
						m.ManualCommand = sm.ManualCommand
					}
				}
			}
		}
		if finalSwJob.Status == "completed" {
			if err := verifyWireGuardSwarm(finalSw, plan); err != nil {
				j.Status = "partial"
				j.Error = err.Error()
				j.Message = "WireGuard 隧道已打通，Swarm 最终校验未通过。"
				j.Logs = append(j.Logs, "ERROR: "+j.Error)
				return
			}
			j.Status = "completed"
			j.SwarmSwitched = true
			j.Message = fmt.Sprintf("已验证 Manager 管理地址和各节点的 WireGuard 地址 (%s)。可在服务的端口诊断中验证跨节点转发。", subnetPfx.String())
		} else {
			j.Status = "partial"
			j.Error = finalSwJob.Error
			j.Message = "WireGuard 隧道已打通。" + finalSwJob.Message
		}
	})
}

func (s *Server) handleVerifyWireGuardMesh(w http.ResponseWriter, r *http.Request) {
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
	saved := s.loadWireGuardMeshState(r.Context(), nodeID)
	if saved == nil || len(saved.Peers) == 0 {
		writeErr(w, http.StatusBadRequest, "该集群尚未配置 WireGuard 组网")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	sw, err := s.hub.InspectNodeSwarm(ctx, nodeID)
	if err != nil {
		writeMigrateErr(w, err)
		return
	}
	enrichSwarmClusterInfo(sw, node)
	s.attachSwarmWireGuardAndNAT(ctx, node, sw)
	plan, err := s.buildWireGuardMeshPlan(ctx, node, sw, saved.SubnetCIDR, false)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	results, allOK := s.probeWireGuardMesh(ctx, plan)
	minEffMTU := 0
	mtuFail := false
	for _, m := range results {
		for _, pc := range m.PeerChecks {
			if pc.MTUProbeSupported && !pc.MTUProbeOK {
				mtuFail = true
				if pc.EffectiveMTU > 0 && (minEffMTU == 0 || pc.EffectiveMTU < minEffMTU) {
					minEffMTU = pc.EffectiveMTU
				}
			}
		}
	}
	recMTU := 0
	mtuWarn := ""
	if mtuFail {
		recMTU = docker.RecommendSafeWireGuardMTU(saved.MTU, minEffMTU)
		mtuWarn = fmt.Sprintf(
			"DF 大包探测失败：当前配置 MTU=%d 超过路径实测有效 MTU=%d，会导致 Swarm Gossip/VXLAN 静默丢包。建议将 MTU 下调至 %d 并点击同步持久化。",
			saved.MTU, minEffMTU, recMTU,
		)
	} else if saved.MTU > docker.DefaultWireGuardMTU {
		recMTU = docker.DefaultWireGuardMTU
		mtuWarn = fmt.Sprintf("当前 MTU=%d 高于推荐安全值 %d，建议在公网/跨云场景下调整为 %d 并同步持久化。", saved.MTU, docker.DefaultWireGuardMTU, docker.DefaultWireGuardMTU)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              allOK && !mtuFail,
		"interface_name":  saved.InterfaceName,
		"subnet_cidr":     saved.SubnetCIDR,
		"listen_port":     saved.ListenPort,
		"mtu":             saved.MTU,
		"effective_mtu":   minEffMTU,
		"recommended_mtu": recMTU,
		"mtu_warning":     mtuWarn,
		"swarm_using_wg":  sw.WireGuardMesh != nil && sw.WireGuardMesh.SwarmUsingWG,
		"members":         results,
	})
}

func (s *Server) probeWireGuardMesh(ctx context.Context, plan *WireGuardMeshPlan) ([]*WireGuardMeshMemberStatus, bool) {
	meshIPToHost := map[string]string{}
	allMeshIPs := make([]string, 0, len(plan.Members))
	for _, m := range plan.Members {
		meshIPToHost[m.MeshIP] = m.Hostname
		allMeshIPs = append(allMeshIPs, m.MeshIP)
	}

	results := make([]*WireGuardMeshMemberStatus, len(plan.Members))
	var wg sync.WaitGroup
	for i, m := range plan.Members {
		results[i] = &WireGuardMeshMemberStatus{
			SwarmNodeID: m.SwarmNodeID,
			Hostname:    m.Hostname,
			Role:        m.Role,
			IsSelf:      m.IsSelf,
			EndpointIP:  m.EndpointIP,
			MeshIP:      m.MeshIP,
			PublicKey:   m.PublicKey,
			Status:      "failed",
		}
		if !m.CanAutoSetup || m.AgentRPCID == "" {
			results[i].Status = "manual_required"
			results[i].Message = m.UnavailableMsg
			continue
		}
		wg.Add(1)
		go func(idx int, mem WireGuardMeshMemberPlan) {
			defer wg.Done()
			verifyIPs := make([]string, 0, len(allMeshIPs)-1)
			for _, ip := range allMeshIPs {
				if ip != mem.MeshIP {
					verifyIPs = append(verifyIPs, ip)
				}
			}
			vCtx, vCancel := context.WithTimeout(ctx, 10*time.Second)
			st, err := s.hub.ManageNodeWireGuard(vCtx, mem.AgentRPCID, s.cfg.AgentImage, docker.WireGuardSetupRequest{
				Action:        "status",
				InterfaceName: plan.InterfaceName,
				VerifyPeers:   verifyIPs,
			})
			vCancel()
			if err != nil {
				results[idx].Error = err.Error()
				results[idx].Message = "查询 WireGuard 状态失败"
				return
			}
			if st == nil || !st.Active {
				results[idx].Message = fmt.Sprintf("网卡 %s 未运行", plan.InterfaceName)
				return
			}
			if st.IP != mem.MeshIP || st.InterfaceName != plan.InterfaceName {
				results[idx].Message = fmt.Sprintf("网卡地址 %s 与规划 %s 不一致", st.IP, mem.MeshIP)
				return
			}
			reached := make(map[string]bool, len(verifyIPs))
			for _, p := range st.Peers {
				results[idx].PeerChecks = append(results[idx].PeerChecks, WireGuardPeerCheckResult{
					PeerHostname:      meshIPToHost[p.PeerIP],
					PeerMeshIP:        p.PeerIP,
					HandshakeRecent:   p.HandshakeRecent,
					PingOK:            p.PingOK,
					PingLatencyMS:     p.PingLatencyMS,
					MTUProbeSupported: p.MTUProbeSupported,
					MTUProbeSize:      p.MTUProbeSize,
					MTUProbeOK:        p.MTUProbeOK,
					EffectiveMTU:      p.EffectiveMTU,
					RxBytes:           p.RxBytes,
					TxBytes:           p.TxBytes,
				})
				if _, planned := meshIPToHost[p.PeerIP]; planned && p.PeerIP != mem.MeshIP && (p.PingOK || p.HandshakeRecent) {
					reached[p.PeerIP] = true
				}
			}
			okPeers := len(reached)
			if okPeers == len(verifyIPs) {
				results[idx].Status = "ready"
				results[idx].Message = fmt.Sprintf("全部 %d 个对端互通", okPeers)
			} else {
				results[idx].Status = "failed"
				results[idx].Message = fmt.Sprintf("仅 %d/%d 个对端互通（请检查 UDP %d）", okPeers, len(verifyIPs), plan.ListenPort)
			}
		}(i, m)
	}
	wg.Wait()

	allOK := len(results) > 0
	for _, r := range results {
		if r.Status != "ready" {
			allOK = false
			break
		}
	}
	return results, allOK
}

func (s *Server) handleTeardownWireGuardMesh(w http.ResponseWriter, r *http.Request) {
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
		Force bool `json:"force"`
	}
	_ = decodeJSON(r, &req)
	s.wgMeshes.mu.Lock()
	if s.wgMeshes.busyLocked(nodeID) {
		s.wgMeshes.mu.Unlock()
		writeErr(w, http.StatusConflict, "该集群正在组网或修复 Manager，暂时无法移除 WireGuard")
		return
	}
	s.wgMeshes.teardown[nodeID] = true
	s.wgMeshes.mu.Unlock()
	defer func() {
		s.wgMeshes.mu.Lock()
		delete(s.wgMeshes.teardown, nodeID)
		s.wgMeshes.mu.Unlock()
	}()

	saved := s.loadWireGuardMeshState(r.Context(), nodeID)
	ifaceName := docker.DefaultWireGuardInterface
	if saved != nil && saved.InterfaceName != "" {
		ifaceName = saved.InterfaceName
	}

	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	sw, _ := s.hub.InspectNodeSwarm(ctx, nodeID)
	if sw != nil {
		enrichSwarmClusterInfo(sw, node)
		s.attachSwarmWireGuardAndNAT(ctx, node, sw)
		if sw.WireGuardMesh != nil && sw.WireGuardMesh.SwarmUsingWG && !req.Force {
			writeErr(w, http.StatusConflict, "当前 Docker Swarm 正在使用 WireGuard 内网 IP 运行。请先切换 Swarm 到其他网络，或勾选强制移除后再卸载 WireGuard。")
			return
		}
	}

	// Teardown across Manager + all connected cluster members in parallel.
	rpcIDs := map[string]bool{nodeID: true}
	if sw != nil {
		allNodes, _ := s.store.ListNodes(ctx)
		agg := s.aggregateSwarm(*node, store.FilterVisibleNodes(allNodes), monitor.LiveSnapshot{}, sw)
		for _, ms := range agg.MemberServers {
			if ms.ID != "" {
				rpcIDs[ms.ID] = true
			}
		}
	}

	var errs []string
	var errMu sync.Mutex
	var wg sync.WaitGroup
	for rpcID := range rpcIDs {
		if !s.hub.IsNodeOnline(rpcID) || !s.hub.SupportsWireGuardMesh(rpcID) {
			continue
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			tCtx, tCancel := context.WithTimeout(ctx, 15*time.Second)
			defer tCancel()
			if _, err := s.hub.ManageNodeWireGuard(tCtx, id, s.cfg.AgentImage, docker.WireGuardSetupRequest{
				Action:        "down",
				InterfaceName: ifaceName,
			}); err != nil {
				errMu.Lock()
				errs = append(errs, fmt.Sprintf("%s: %v", id, err))
				errMu.Unlock()
			}
		}(rpcID)
	}
	wg.Wait()

	_ = s.clearWireGuardMeshState(ctx, nodeID)
	if sw != nil {
		s.attachSwarmWireGuardAndNAT(ctx, node, sw)
		s.cacheSwarmClusterInfo(nodeID, sw)
	}
	s.audit(r, "swarm.wireguard_teardown", "node", nodeID, map[string]any{"interface_name": ifaceName, "force": req.Force, "errors": errs})
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "removed",
		"errors": errs,
		"swarm":  sw,
	})
}
