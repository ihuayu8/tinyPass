package api

import (
	"context"
	"encoding/json"
	"errors"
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
	ID        string `json:"id"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	State     string `json:"state"`
	IP        string `json:"ip"`
	PublicIP  string `json:"public_ip"`
	Agent     string `json:"agent"`
	Running   int    `json:"running"`
	Unhealthy int    `json:"unhealthy"`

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

type networkReport struct {
	CheckedAt int64              `json:"checked_at"`
	Cached    bool               `json:"cached"`
	Nodes     []diagnosticNode   `json:"nodes"`
	Service   *diagnosticService `json:"service,omitempty"`
	Checks    []connectionCheck  `json:"checks"`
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
	s.runNetworkChecks(ctx, &report)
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
		nodes = append(nodes, diagnosticNode{
			ID: sn.ID, Name: item.NodeName, Role: sn.Role, State: sn.State, rpcID: item.ID,
			IP: netutil.ReachableIP(sn.Addr), PublicIP: netutil.PublicIP(item.PublicIP), managerAddr: sn.ManagerAddr,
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
						ip = netutil.ReachableIP(host)
						port, _ = strconv.Atoi(p)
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

func (s *Server) runNetworkChecks(ctx context.Context, report *networkReport) {
	report.Checks = planNetworkChecks(report, s.cfg.NetworkName)
	if report.Checks == nil {
		report.Checks = []connectionCheck{}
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
			req := docker.DiagnosticRequest{}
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
