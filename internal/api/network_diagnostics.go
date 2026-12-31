package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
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

type diagnosticOptions struct {
	Members       []string `json:"members"`
	ServiceID     string   `json:"service_id"`
	PublishedPort int      `json:"published_port"`
}

type diagnosticNode struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Role           string `json:"role"`
	State          string `json:"state"`
	IP             string `json:"ip"`
	PublicIP       string `json:"public_ip"`
	PrivateIP      string `json:"private_ip,omitempty"`
	SwarmAddrLocal *bool  `json:"swarm_addr_local,omitempty"`
	WireGuardIP    string `json:"wireguard_ip,omitempty"`
	WireGuardReady bool   `json:"wireguard_ready,omitempty"`
	Agent          string `json:"agent"`
	Running        int    `json:"running"`
	Unhealthy      int    `json:"unhealthy"`

	rpcID       string
	managerAddr string
	task        *docker.SwarmTask
}

type diagnosticService struct {
	Name    string             `json:"name"`
	Mapping store.PortMapping  `json:"mapping"`
	Actual  *store.PortMapping `json:"actual,omitempty"`
	Status  string             `json:"status"`
	Running int                `json:"running"`
}

type connectionCheck struct {
	Source string `json:"source"`
	Target string `json:"target"`
	docker.DiagnosticTarget
	docker.TCPResult
}

// natVXLANAssessment summarizes whether this multi-node Swarm cluster suffers from 1:1 NAT VXLAN
// breakage (common on AWS Lightsail/EC2, GCP, Aliyun public-IP clusters where the public IP is not
// bound on any host NIC) and recommends one-click WireGuard mesh networking.
type natVXLANAssessment struct {
	Status               string   `json:"status"` // ok | warning | detected
	Detected             bool     `json:"detected"`
	ConfirmedByHostNAT   bool     `json:"confirmed_by_host_nat,omitempty"`
	ConfirmedByTraffic   bool     `json:"confirmed_by_traffic,omitempty"`
	AffectedNodes        []string `json:"affected_nodes,omitempty"`
	Evidence             []string `json:"evidence,omitempty"`
	WireGuardActive      bool     `json:"wireguard_active,omitempty"`
	WireGuardRecommended bool     `json:"wireguard_recommended,omitempty"`
	SummaryZH            string   `json:"summary_zh,omitempty"`
	SummaryEN            string   `json:"summary_en,omitempty"`
}

type networkReport struct {
	CheckedAt int64               `json:"checked_at"`
	Cached    bool                `json:"cached"`
	Nodes     []diagnosticNode    `json:"nodes"`
	Service   *diagnosticService  `json:"service,omitempty"`
	Checks    []connectionCheck   `json:"checks"`
	NATVXLAN  *natVXLANAssessment `json:"nat_vxlan,omitempty"`
}

type diagError struct {
	status int
	msg    string
}

func (e *diagError) Error() string { return e.msg }

func (s *Server) handleNetworkDiagnostics(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var opts diagnosticOptions
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if dec.Decode(&opts) != nil || dec.Decode(new(any)) != io.EOF || len(opts.Members) > 16 {
		writeErr(w, http.StatusBadRequest, "invalid diagnostics request (maximum 16 nodes)")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 27*time.Second)
	defer cancel()
	nodeID := chi.URLParam(r, "id")
	report, node, derr := s.runClusterNetworkDiagnostics(ctx, nodeID, opts, false)
	if derr != nil {
		writeErr(w, derr.status, derr.msg)
		return
	}
	s.audit(r, "swarm.diagnostics", "node", node.ID, map[string]any{
		"name": node.Name, "members": len(report.Nodes), "service_id": opts.ServiceID, "published_port": opts.PublishedPort,
	})
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) runClusterNetworkDiagnostics(ctx context.Context, nodeID string, opts diagnosticOptions, allowHostnames bool) (networkReport, *store.Node, *diagError) {
	report := networkReport{CheckedAt: time.Now().Unix()}
	if len(opts.Members) > 16 {
		return report, nil, &diagError{status: http.StatusBadRequest, msg: "invalid diagnostics request (maximum 16 nodes)"}
	}
	node, err := s.store.GetNodeByID(ctx, nodeID)
	if err != nil {
		return report, nil, &diagError{status: http.StatusNotFound, msg: "node not found"}
	}
	var svc *store.Service
	if opts.ServiceID != "" || opts.PublishedPort != 0 {
		svc, err = s.store.GetServiceByID(ctx, opts.ServiceID)
		if err != nil || svc.NodeID != node.ID || svc.Type == "compose" {
			return report, nil, &diagError{status: http.StatusNotFound, msg: "Swarm service not found in this cluster"}
		}
		report.Service = savedDiagnosticPort(svc, opts.PublishedPort)
		if report.Service == nil {
			return report, nil, &diagError{status: http.StatusBadRequest, msg: "select a saved published TCP port"}
		}
	}

	s.topology.mu.Lock()
	if s.topology.diagnosing[node.ID] {
		s.topology.mu.Unlock()
		return report, nil, &diagError{status: http.StatusConflict, msg: "该集群正在检测，请稍后重试 / Diagnostics already running"}
	}
	s.topology.diagnosing[node.ID] = true
	s.topology.mu.Unlock()
	defer func() {
		s.topology.mu.Lock()
		delete(s.topology.diagnosing, node.ID)
		s.topology.mu.Unlock()
	}()

	inspectCtx, stop := context.WithTimeout(ctx, 6*time.Second)
	sw, err := s.hub.InspectNodeSwarm(inspectCtx, node.ID)
	stop()
	if err != nil {
		// A temporarily offline manager should not hide the other connected Agents.
		s.topology.mu.RLock()
		cached := s.topology.swarms[node.ID]
		if cached != nil && time.Since(cached.UpdatedAt) < 2*time.Minute {
			sw = cached.Info
			report.Cached = true
		}
		s.topology.mu.RUnlock()
		if sw == nil {
			return report, nil, &diagError{status: http.StatusBadGateway, msg: "无法读取集群，请检查管理节点 Agent / Swarm manager unavailable"}
		}
	} else if sw != nil {
		enrichSwarmClusterInfo(sw, node)
		s.cacheSwarmClusterInfo(node.ID, sw)
	}
	if sw.LocalNodeState != "active" || !sw.ControlAvailable || len(sw.SwarmNodes) == 0 {
		return report, nil, &diagError{status: http.StatusBadRequest, msg: "请从已启用 Swarm 的管理节点发起检测 / Select an active Swarm manager"}
	}

	allNodes, err := s.store.ListNodes(ctx)
	if err != nil {
		return report, nil, &diagError{status: http.StatusInternalServerError, msg: err.Error()}
	}
	members := s.aggregateSwarm(*node, allNodes, monitor.LiveSnapshot{}, sw).MemberServers
	selected := opts.Members
	if allowHostnames && len(selected) > 0 {
		resolved := make([]string, 0, len(selected))
		seen := make(map[string]bool, len(selected))
		for _, raw := range selected {
			token := strings.TrimSpace(raw)
			if token == "" {
				continue
			}
			matched := ""
			for _, sn := range sw.SwarmNodes {
				if sn.ID == token || strings.EqualFold(sn.Hostname, token) {
					matched = sn.ID
					break
				}
			}
			if matched == "" {
				// Preserve unmatched token so validation rejects unknown members.
				matched = token
			}
			if !seen[matched] {
				seen[matched] = true
				resolved = append(resolved, matched)
			}
		}
		selected = resolved
	}
	report.Nodes = diagnosticMembers(sw, members, selected)
	if len(report.Nodes) == 0 || len(report.Nodes) > 16 || (len(selected) > 0 && len(selected) != len(report.Nodes)) {
		return report, nil, &diagError{status: http.StatusBadRequest, msg: "请选择集群内的节点，单次最多 16 台 / Select up to 16 cluster members"}
	}
	if svc != nil {
		s.inspectDiagnosticService(ctx, svc, &report)
	}
	s.runNetworkChecks(ctx, node.ID, &report)
	report.NATVXLAN = assessNATVXLAN(&report)
	if report.NATVXLAN != nil && report.NATVXLAN.WireGuardActive {
		if saved := s.loadWireGuardMeshState(ctx, node.ID); saved != nil && saved.MTU > docker.DefaultWireGuardMTU {
			report.NATVXLAN.Status = "warning"
			report.NATVXLAN.Evidence = append(report.NATVXLAN.Evidence, fmt.Sprintf(
				"当前 WireGuard 网卡 %s 持久化 MTU 为 %d（高于推荐安全值 %d），在有效路径 MTU≈1392 的公网/云环境中可能导致 Swarm Gossip (1400B) 与 VXLAN 静默丢包",
				saved.InterfaceName, saved.MTU, docker.DefaultWireGuardMTU,
			))
			report.NATVXLAN.SummaryZH = fmt.Sprintf(
				"集群已通过 WireGuard 通信，但当前隧道 MTU=%d 偏高；如出现 Gossip 超时或跨节点大包丢包，请在「WireGuard 组网」中将 MTU 下调为 %d 并同步持久化。",
				saved.MTU, docker.DefaultWireGuardMTU,
			)
			report.NATVXLAN.SummaryEN = fmt.Sprintf(
				"Cluster uses WireGuard mesh, but MTU=%d exceeds the recommended %d. Lower and persist MTU to %d in WireGuard Mesh if Swarm gossip or large packets drop.",
				saved.MTU, docker.DefaultWireGuardMTU, docker.DefaultWireGuardMTU,
			)
		}
	}
	return report, node, nil
}

func savedDiagnosticPort(svc *store.Service, port int) *diagnosticService {
	for _, p := range svc.Ports {
		if port <= 0 || port > 65535 || p.HostPort != port || (p.Protocol != "" && !strings.EqualFold(p.Protocol, "tcp")) {
			continue
		}
		if p.PublishMode != "host" {
			p.PublishMode = "ingress"
		}
		return &diagnosticService{Name: svc.Name, Mapping: p, Status: "unknown", Running: -1}
	}
	return nil
}

func diagnosticMembers(sw *docker.SwarmClusterInfo, members []ServerMonitorItem, selected []string) []diagnosticNode {
	byID := make(map[string]ServerMonitorItem)
	for _, item := range members {
		byID[item.SwarmNodeID] = item
	}
	var nodes []diagnosticNode
	for _, sn := range sw.SwarmNodes {
		item, ok := byID[sn.ID]
		if !ok || sn.ID == "" || (len(selected) > 0 && !slices.Contains(selected, sn.ID)) {
			continue
		}
		privIP := netutil.PrivateIP(item.PrivateIP)
		if privIP == "" {
			privIP = netutil.PrivateIP(item.SystemInfo.PrivateIP)
		}
		nodeIP := netutil.ReachableIP(sn.Addr)
		if nodeIP == "" && sn.ManagerAddr != "" {
			if host, _, err := net.SplitHostPort(sn.ManagerAddr); err == nil {
				nodeIP = netutil.ReachableIP(host)
			}
		}
		nodes = append(nodes, diagnosticNode{
			ID: sn.ID, Name: item.NodeName, Role: sn.Role, State: sn.State, rpcID: item.ID,
			IP: nodeIP, PublicIP: netutil.PreferPublicIPv4(item.PublicIP), PrivateIP: privIP, managerAddr: sn.ManagerAddr,
		})
	}
	return nodes
}

func (s *Server) inspectDiagnosticService(ctx context.Context, svc *store.Service, report *networkReport) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	info := report.Service
	var wg sync.WaitGroup
	wg.Go(func() {
		result, err := s.hub.NetworkDiagnostics(ctx, svc.NodeID, docker.DiagnosticRequest{ServiceName: docker.ContainerNameForService(svc)})
		if err != nil {
			return
		}
		info.Status = "missing"
		for _, p := range result.Ports {
			if p.PublishedPort != info.Mapping.HostPort || (p.Protocol != "" && !strings.EqualFold(p.Protocol, "tcp")) {
				continue
			}
			if p.PublishMode == "" {
				p.PublishMode = "ingress"
			}
			info.Actual = &store.PortMapping{HostPort: p.PublishedPort, ContainerPort: p.TargetPort, Protocol: "tcp", PublishMode: p.PublishMode}
			info.Status = "changed"
			if p.TargetPort == info.Mapping.ContainerPort && p.PublishMode == info.Mapping.PublishMode {
				info.Status = "matched"
			}
			break
		}
	})
	tasks, err := s.hub.ListServiceTasks(ctx, svc)
	wg.Wait()
	if err != nil {
		return
	}
	unhealthy := map[string]bool{}
	for _, c := range s.monitor.Snapshot().Containers {
		if c.ServiceID == svc.ID && c.Health == "unhealthy" {
			unhealthy[c.ContainerID] = true
		}
	}
	info.Running = 0
	for i := range tasks {
		t := &tasks[i]
		if t.State != "running" || t.DesiredState != "running" {
			continue
		}
		info.Running++
		for j := range report.Nodes {
			node := &report.Nodes[j]
			if t.NodeID == node.ID {
				node.Running++
				if unhealthy[t.ContainerID] {
					node.Unhealthy++
				}
				if node.task == nil {
					node.task = t
				}
				break
			}
		}
	}
}

// Probe the Swarm addresses Docker actually advertises. Public addresses are
// tested separately from the control plane, never substituted on a failed hop.
func planNetworkChecks(report *networkReport, network string) []connectionCheck {
	var plan []connectionCheck
	for _, dst := range report.Nodes {
		svc := report.Service
		published := svc != nil && svc.Actual != nil && (svc.Actual.PublishMode != "host" || dst.Running > 0)
		add := func(source, kind, ip string, port int, network string) {
			plan = append(plan, connectionCheck{Source: source, Target: dst.ID, DiagnosticTarget: docker.DiagnosticTarget{
				Kind: kind, IP: ip, Port: port, Network: network,
			}})
		}
		if published && dst.PublicIP != "" {
			add("panel", "public", dst.PublicIP, svc.Actual.HostPort, "")
		}
		for _, src := range report.Nodes {
			if src.ID != dst.ID {
				add(src.ID, "gossip", dst.IP, 7946, "")
				if dst.Role == "manager" {
					ip, port := dst.IP, 2377
					if host, p, err := net.SplitHostPort(dst.managerAddr); err == nil {
						if h := netutil.ReachableIP(host); h != "" {
							ip = h
						}
						if pn, perr := strconv.Atoi(p); perr == nil && pn > 0 {
							port = pn
						}
					}
					add(src.ID, "manager", ip, port, "")
				}
			}
			if published {
				add(src.ID, "published", dst.IP, svc.Actual.HostPort, "")
			}
			// Sample one live replica per node. Only an Agent with an existing
			// attachment to the managed overlay can check the task's IP.
			if svc != nil && dst.task != nil {
				targetPort := svc.Mapping.ContainerPort
				if svc.Actual != nil {
					targetPort = svc.Actual.ContainerPort
				}
				for _, name := range []string{network + "-overlay", network} {
					if ip := netutil.ReachableIP(dst.task.NetworkIPs[name]); ip != "" {
						add(src.ID, "task", ip, targetPort, name)
						break
					}
				}
			}
		}
	}
	return plan
}

func (s *Server) runNetworkChecks(ctx context.Context, clusterNodeID string, report *networkReport) {
	report.Checks = planNetworkChecks(report, s.cfg.NetworkName)
	if report.Checks == nil {
		report.Checks = []connectionCheck{}
	}
	wgIface := docker.DefaultWireGuardInterface
	if s.store != nil && clusterNodeID != "" {
		if saved := s.loadWireGuardMeshState(ctx, clusterNodeID); saved != nil && saved.InterfaceName != "" {
			wgIface = saved.InterfaceName
		}
	}
	bySource := map[string][]*connectionCheck{}
	for i := range report.Checks {
		check := &report.Checks[i]
		bySource[check.Source] = append(bySource[check.Source], check)
	}
	var wg sync.WaitGroup
	for _, check := range bySource["panel"] {
		wg.Go(func() {
			check.TCPResult = docker.CheckTCP(ctx, check.DiagnosticTarget)
		})
	}
	for i := range report.Nodes {
		node := &report.Nodes[i]
		checks := bySource[node.ID]
		wg.Go(func() {
			req := docker.DiagnosticRequest{
				CheckHostNAT: true,
				SwarmAddr:    node.IP,
				WGInterface:  wgIface,
			}
			for _, check := range checks {
				req.Targets = append(req.Targets, check.DiagnosticTarget)
			}
			node.Agent = "offline"
			if s.hub.IsNodeOnline(node.rpcID) {
				result, err := s.hub.NetworkDiagnostics(ctx, node.rpcID, req)
				var unsupported *hub.AgentUnsupportedCommandError
				switch {
				case err == nil:
					node.Agent = "ok"
					node.SwarmAddrLocal = result.SwarmAddrLocal
					node.WireGuardIP = result.WireGuardIP
					node.WireGuardReady = result.WireGuardReady
					for i, check := range checks {
						check.TCPResult = result.Results[i]
					}
					return
				case errors.As(err, &unsupported):
					node.Agent = "upgrade"
				default:
					node.Agent = "unavailable"
				}
			}
			for _, check := range checks {
				check.Status = node.Agent
			}
		})
	}
	wg.Wait()
}

// assessNATVXLAN evaluates both host-level 1:1 NAT interface mismatch and live Swarm traffic
// patterns (gossip TCP 7946 reachable while cross-node VXLAN overlay or non-replica ingress fails).
func assessNATVXLAN(report *networkReport) *natVXLANAssessment {
	if report == nil || len(report.Nodes) < 2 {
		return nil
	}

	out := &natVXLANAssessment{Status: "ok"}
	allOnWG := true
	anyPublicSwarm := false
	inferredNAT := false
	affectedSet := map[string]bool{}
	addAffected := func(name string) {
		if name != "" && !affectedSet[name] {
			affectedSet[name] = true
			out.AffectedNodes = append(out.AffectedNodes, name)
		}
	}

	for _, n := range report.Nodes {
		if !n.WireGuardReady || n.WireGuardIP == "" || n.IP != n.WireGuardIP {
			allOnWG = false
		}
		if netutil.PublicIP(n.IP) == "" {
			continue
		}
		anyPublicSwarm = true
		if n.SwarmAddrLocal != nil && !*n.SwarmAddrLocal {
			out.ConfirmedByHostNAT = true
			addAffected(n.Name)
			out.Evidence = append(out.Evidence, fmt.Sprintf("%s 通告公网 IP %s 未绑定在宿主机本地网卡上（1:1 NAT 云主机）", n.Name, n.IP))
		} else if n.SwarmAddrLocal == nil && n.PrivateIP != "" && n.PrivateIP != n.IP {
			inferredNAT = true
			addAffected(n.Name)
			out.Evidence = append(out.Evidence, fmt.Sprintf("%s 使用公网 IP %s 加入集群，同时宿主机网卡为私有 IP %s（疑似 1:1 NAT）", n.Name, n.IP, n.PrivateIP))
		}
	}

	if allOnWG {
		out.WireGuardActive = true
		out.SummaryZH = "集群全部节点已通过 WireGuard 加密虚拟内网通信，不存在公网 1:1 NAT VXLAN 风险。"
		out.SummaryEN = "All cluster nodes communicate over the WireGuard virtual private mesh with no 1:1 NAT VXLAN risk."
		return out
	}

	// Inspect live check results for the hallmark VXLAN-broken signature:
	// control-plane gossip (TCP 7946) succeeds across peers, yet overlay task checks fail/timeout
	// OR ingress published ports work on replica nodes while returning refused/timeout on non-replica nodes.
	nodeByID := make(map[string]diagnosticNode, len(report.Nodes))
	for _, n := range report.Nodes {
		nodeByID[n.ID] = n
	}

	isFailure := func(status string) bool {
		switch status {
		case "refused", "timeout", "unreachable", "error":
			return true
		default:
			return false
		}
	}

	gossipOK := false
	taskFailed := false
	replicaPublishedOK := false
	nonReplicaPublishedFailed := false
	for _, c := range report.Checks {
		switch c.Kind {
		case "gossip":
			if c.Status == "ok" {
				gossipOK = true
			}
		case "task":
			if isFailure(c.Status) {
				taskFailed = true
			}
		case "published":
			dst, ok := nodeByID[c.Target]
			if !ok {
				continue
			}
			if dst.Running > 0 && c.Status == "ok" {
				replicaPublishedOK = true
			}
			if dst.Running == 0 && isFailure(c.Status) && (report.Service == nil || report.Service.Actual == nil || report.Service.Actual.PublishMode != "host") {
				nonReplicaPublishedFailed = true
				addAffected(dst.Name)
			}
		}
	}

	ingressDiverged := replicaPublishedOK && nonReplicaPublishedFailed
	if gossipOK && (taskFailed || ingressDiverged) && (anyPublicSwarm || out.ConfirmedByHostNAT || inferredNAT) {
		out.ConfirmedByTraffic = true
		if ingressDiverged {
			out.Evidence = append(out.Evidence, "节点发现 (TCP 7946) 互通，且副本所在节点发布端口可达，但无副本节点发布端口被拒绝/超时（Swarm Ingress 路由网格未生效）")
		}
		if taskFailed {
			out.Evidence = append(out.Evidence, "节点发现 (TCP 7946) 互通，但跨节点容器副本直连 (Overlay VXLAN) 超时或失败")
		}
	}

	switch {
	case out.ConfirmedByHostNAT || out.ConfirmedByTraffic:
		out.Status = "detected"
		out.Detected = true
		out.WireGuardRecommended = true
		out.SummaryZH = "检测到公网 1:1 NAT 导致的 Docker Swarm VXLAN 失效：云主机公网 IP 位于云网关 NAT 上而非本机网卡，即使安全组全开，Linux 内核 VXLAN (UDP 4789) 也无法建立跨节点 Overlay 网络与端口路由网格。建议使用「一键 WireGuard 组网」自动建立全节点加密虚拟内网并将 Swarm 切入该内网。"
		out.SummaryEN = "Detected Docker Swarm VXLAN failure caused by 1:1 NAT: cloud public IPs are not bound to host NICs, so Linux kernel VXLAN (UDP 4789) cannot establish cross-node overlay or ingress routing mesh even with all firewall ports open. Use One-Click WireGuard Mesh to connect nodes over a local virtual private interface and switch Swarm onto it."
	case inferredNAT:
		out.Status = "warning"
		out.Detected = true
		out.WireGuardRecommended = true
		out.SummaryZH = "检测到多节点公网集群可能处于云厂商 1:1 NAT 环境，公网直连可能导致 Swarm Overlay 容器互访与跨节点端口转发失效。推荐使用「一键 WireGuard 组网」彻底打通节点间私有虚拟内网。"
		out.SummaryEN = "Public-IP multi-node Swarm may be behind cloud 1:1 NAT, which breaks Swarm VXLAN overlay and cross-node ingress routing. One-Click WireGuard Mesh is recommended."
	default:
		out.Status = "ok"
		out.Detected = false
	}

	return out
}
