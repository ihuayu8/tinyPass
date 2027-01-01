package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/netutil"
	"github.com/tinypass/tinypass/internal/store"
)

func (s *Server) handleInspectNodeSwarm(w http.ResponseWriter, r *http.Request) {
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
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	info, err := s.hub.InspectNodeSwarm(ctx, nodeID)
	if err != nil {
		writeMigrateErr(w, err)
		return
	}
	enrichSwarmClusterInfo(info, node)
	s.attachSwarmWireGuardAndNAT(ctx, node, info)
	s.cacheSwarmClusterInfo(nodeID, info)
	go s.reconcileSwarmMemberAgentsForNode(nodeID, info)
	writeJSON(w, http.StatusOK, info)
}

func normalizeSwarmNetworkMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "public":
		return "public"
	case "private":
		return "private"
	default:
		return ""
	}
}

func (s *Server) handleSwarmInit(w http.ResponseWriter, r *http.Request) {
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
		AdvertiseAddr   string `json:"advertise_addr"`
		ListenAddr      string `json:"listen_addr"`
		NetworkMode     string `json:"network_mode"` // public | private
		ForceNewCluster bool   `json:"force_new_cluster"`
	}
	_ = decodeJSON(r, &req)
	mode := normalizeSwarmNetworkMode(req.NetworkMode)
	adv := strings.TrimSpace(req.AdvertiseAddr)
	if adv == "" && node != nil {
		switch mode {
		case "public":
			adv = strings.TrimSpace(node.PublicIP())
			if adv == "" {
				writeErr(w, http.StatusBadRequest, "未探测到该节点的公网 IP，请手动填写 AdvertiseAddr")
				return
			}
		case "private":
			adv = netutil.PrivateIP(node.SystemInfo.PrivateIP)
			if adv == "" {
				adv = netutil.PrivateIP(node.HostIP)
			}
			if adv == "" {
				writeErr(w, http.StatusBadRequest, "未探测到该节点的内网 IP，请手动填写 AdvertiseAddr")
				return
			}
		default:
			if pub := strings.TrimSpace(node.PublicIP()); pub != "" {
				adv = pub
			} else if priv := netutil.ReachableIP(node.SystemInfo.PrivateIP); priv != "" {
				adv = priv
			} else if hip := netutil.ReachableIP(node.HostIP); hip != "" {
				adv = hip
			}
		}
	}
	if mode == "" && adv != "" {
		if netutil.PublicIP(adv) != "" {
			mode = "public"
		} else if netutil.PrivateIP(adv) != "" {
			mode = "private"
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.hub.ExecuteNodeSwarmAction(ctx, nodeID, docker.SwarmActionRequest{
		Action:          "init",
		AdvertiseAddr:   adv,
		ListenAddr:      strings.TrimSpace(req.ListenAddr),
		ForceNewCluster: req.ForceNewCluster,
	}); err != nil {
		writeMigrateErr(w, err)
		return
	}
	if mode != "" {
		_ = s.store.SetSetting(r.Context(), "node_swarm_mode:"+nodeID, mode)
	}
	s.audit(r, "swarm.init", "node", nodeID, map[string]any{"advertise_addr": adv, "network_mode": mode, "force_new_cluster": req.ForceNewCluster})
	info, _ := s.hub.InspectNodeSwarm(ctx, nodeID)
	if info != nil {
		enrichSwarmClusterInfo(info, node)
		s.attachSwarmWireGuardAndNAT(ctx, node, info)
		s.cacheSwarmClusterInfo(nodeID, info)
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "initialized", "network_mode": mode, "swarm": info})
}

func (s *Server) handleSwarmJoin(w http.ResponseWriter, r *http.Request) {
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
		ManagerNodeID string   `json:"manager_node_id"`
		Role          string   `json:"role"` // worker | manager (used with manager_node_id)
		RemoteAddr    string   `json:"remote_addr"`
		RemoteAddrs   []string `json:"remote_addrs"`
		JoinToken     string   `json:"join_token"`
		AdvertiseAddr string   `json:"advertise_addr"`
		ListenAddr    string   `json:"listen_addr"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()

	remoteAddrs := req.RemoteAddrs
	if a := strings.TrimSpace(req.RemoteAddr); a != "" {
		remoteAddrs = append(remoteAddrs, a)
	}
	joinToken := strings.TrimSpace(req.JoinToken)

	// One-click join: resolve token & manager advertise address directly from an existing managed Swarm manager node.
	if mgrID := strings.TrimSpace(req.ManagerNodeID); mgrID != "" {
		if mgrID == nodeID {
			writeErr(w, http.StatusBadRequest, "不能加入自身，请选择其他 Swarm Manager 节点")
			return
		}
		mgrNode, err := s.store.GetNodeByID(ctx, mgrID)
		if err != nil {
			writeErr(w, http.StatusNotFound, "所选 Manager 节点不存在")
			return
		}
		mgrSwarm, err := s.hub.InspectNodeSwarm(ctx, mgrID)
		if err != nil {
			writeMigrateErr(w, err)
			return
		}
		if mgrSwarm.LocalNodeState != "active" || !mgrSwarm.ControlAvailable {
			writeErr(w, http.StatusBadRequest, "所选节点不是活跃的 Swarm Manager")
			return
		}
		enrichSwarmClusterInfo(mgrSwarm, mgrNode)
		if strings.EqualFold(strings.TrimSpace(req.Role), "manager") {
			joinToken = mgrSwarm.ManagerToken
		} else {
			joinToken = mgrSwarm.WorkerToken
		}
		if len(remoteAddrs) == 0 {
			addr := resolveReachableSwarmAddr(mgrSwarm.AdvertiseAddr, mgrNode)
			if addr != "" {
				remoteAddrs = []string{addr}
			}
		}
	}

	if len(remoteAddrs) == 0 || joinToken == "" {
		writeErr(w, http.StatusBadRequest, "remote_addr 与 join_token 不能为空")
		return
	}

	if err := s.hub.ExecuteNodeSwarmAction(ctx, nodeID, docker.SwarmActionRequest{
		Action:        "join",
		RemoteAddrs:   remoteAddrs,
		JoinToken:     joinToken,
		AdvertiseAddr: strings.TrimSpace(req.AdvertiseAddr),
		ListenAddr:    strings.TrimSpace(req.ListenAddr),
	}); err != nil {
		writeMigrateErr(w, err)
		return
	}
	s.audit(r, "swarm.join", "node", nodeID, map[string]any{"remote_addrs": remoteAddrs, "manager_node_id": req.ManagerNodeID, "role": req.Role})
	info, _ := s.hub.InspectNodeSwarm(ctx, nodeID)
	if info != nil {
		enrichSwarmClusterInfo(info, node)
		s.attachSwarmWireGuardAndNAT(ctx, node, info)
		s.cacheSwarmClusterInfo(nodeID, info)
	}
	if mgrID := strings.TrimSpace(req.ManagerNodeID); mgrID != "" {
		go s.refreshSwarmClusterCacheForNode(mgrID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "joined", "swarm": info})
}

func resolveReachableSwarmAddr(advertiseAddr string, mgrNode *store.Node) string {
	adv := strings.TrimSpace(advertiseAddr)
	if adv != "" {
		host, port, err := net.SplitHostPort(adv)
		if err != nil {
			host, port = adv, "2377"
		}
		if host != "" && !netutil.IsLoopbackOrUnspecified(host) {
			return net.JoinHostPort(host, port)
		}
	}
	if mgrNode != nil {
		if pub := strings.TrimSpace(mgrNode.PublicIP()); pub != "" {
			return net.JoinHostPort(pub, "2377")
		}
		if hip := netutil.ReachableIP(mgrNode.HostIP); hip != "" {
			return net.JoinHostPort(hip, "2377")
		}
		if priv := netutil.ReachableIP(mgrNode.SystemInfo.PrivateIP); priv != "" {
			return net.JoinHostPort(priv, "2377")
		}
	}
	if adv != "" && !netutil.IsLoopbackOrUnspecified(adv) {
		return adv
	}
	return ""
}

// enrichSwarmClusterInfo guarantees Swarm advertise addresses and join commands never emit
// loopback (127.0.0.1:2377), populating both public and private IP candidates when available.
func enrichSwarmClusterInfo(info *docker.SwarmClusterInfo, node *store.Node) {
	if info == nil {
		return
	}
	if node != nil {
		if pub := strings.TrimSpace(node.PublicIP()); pub != "" && info.PublicAdvertiseAddr == "" {
			info.PublicAdvertiseAddr = net.JoinHostPort(pub, "2377")
		}
		if priv := netutil.PrivateIP(node.HostIP); priv != "" && info.PrivateAdvertiseAddr == "" {
			info.PrivateAdvertiseAddr = net.JoinHostPort(priv, "2377")
		}
		if priv := netutil.PrivateIP(node.SystemInfo.PrivateIP); priv != "" && info.PrivateAdvertiseAddr == "" {
			info.PrivateAdvertiseAddr = net.JoinHostPort(priv, "2377")
		}
	}

	// Scan member manager addresses for any non-loopback public/private candidate.
	for _, sn := range info.SwarmNodes {
		if sn.Role != "manager" {
			continue
		}
		for _, raw := range []string{sn.ManagerAddr, sn.Addr} {
			raw = strings.TrimSpace(raw)
			if raw == "" {
				continue
			}
			host, port, err := net.SplitHostPort(raw)
			if err != nil {
				host, port = raw, "2377"
			}
			if netutil.IsLoopbackOrUnspecified(host) {
				continue
			}
			joined := net.JoinHostPort(host, port)
			if netutil.PublicIP(host) != "" && info.PublicAdvertiseAddr == "" {
				info.PublicAdvertiseAddr = joined
			} else if netutil.PrivateIP(host) != "" && info.PrivateAdvertiseAddr == "" {
				info.PrivateAdvertiseAddr = joined
			}
		}
	}

	// Ensure primary AdvertiseAddr is reachable (never loopback/0.0.0.0).
	if info.AdvertiseAddr == "" || netutil.IsLoopbackOrUnspecified(info.AdvertiseAddr) {
		if info.PublicAdvertiseAddr != "" {
			info.AdvertiseAddr = info.PublicAdvertiseAddr
		} else if info.PrivateAdvertiseAddr != "" {
			info.AdvertiseAddr = info.PrivateAdvertiseAddr
		} else {
			info.AdvertiseAddr = resolveReachableSwarmAddr(info.AdvertiseAddr, node)
		}
	} else {
		// If Swarm's own advertise address was a private IP and we also know the node's public IP,
		// keep AdvertiseAddr reachable and surface both public/private options.
		if host, port, err := net.SplitHostPort(info.AdvertiseAddr); err == nil {
			if netutil.PublicIP(host) != "" && info.PublicAdvertiseAddr == "" {
				info.PublicAdvertiseAddr = net.JoinHostPort(host, port)
			} else if netutil.PrivateIP(host) != "" && info.PrivateAdvertiseAddr == "" {
				info.PrivateAdvertiseAddr = net.JoinHostPort(host, port)
			}
		}
	}

	info.RebuildJoinCommands()
	// Older agents can miss a loopback ManagerStatus.Addr when NodeAddr is valid.
	info.LoopbackAdvertiseWarning = info.ManagerAdvertisesLoopback()
	info.NetworkMode = docker.DetectSwarmNetworkMode(info)
}

func (s *Server) handleSwarmLeave(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	nodeID := chi.URLParam(r, "id")
	if _, err := s.store.GetNodeByID(r.Context(), nodeID); errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	var req struct {
		Force bool `json:"force"`
	}
	_ = decodeJSON(r, &req)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.hub.ExecuteNodeSwarmAction(ctx, nodeID, docker.SwarmActionRequest{
		Action: "leave",
		Force:  req.Force,
	}); err != nil {
		writeMigrateErr(w, err)
		return
	}
	s.clearSwarmClusterCache(nodeID)
	s.audit(r, "swarm.leave", "node", nodeID, map[string]any{"force": req.Force})
	writeJSON(w, http.StatusOK, map[string]any{"status": "left"})
}

func (s *Server) handleSwarmUpdateNode(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	nodeID := chi.URLParam(r, "id")
	swarmNodeID := chi.URLParam(r, "swarmNodeId")
	node, err := s.store.GetNodeByID(r.Context(), nodeID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	var req struct {
		Role         string            `json:"role"`
		Availability string            `json:"availability"`
		Labels       map[string]string `json:"labels"`
		UpdateLabels bool              `json:"update_labels"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Availability == "drain" || req.Availability == "pause" {
		affected, err := s.statefulNodeImpact(r.Context(), nodeID, swarmNodeID)
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		if r.URL.Query().Get("preview") == "true" {
			writeJSON(w, http.StatusOK, map[string]any{"affected_services": affected})
			return
		}
		if len(affected) > 0 {
			writeErr(w, http.StatusConflict, "stateful services require migration or recovery before maintenance: "+strings.Join(affected, ", "))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	if err := s.hub.ExecuteNodeSwarmAction(ctx, nodeID, docker.SwarmActionRequest{
		Action:       "update_node",
		SwarmNodeID:  swarmNodeID,
		Role:         req.Role,
		Availability: req.Availability,
		Labels:       req.Labels,
		UpdateLabels: req.UpdateLabels,
	}); err != nil {
		writeMigrateErr(w, err)
		return
	}
	s.audit(r, "swarm.node_update", "node", nodeID, map[string]any{
		"swarm_node_id": swarmNodeID,
		"role":          req.Role,
		"availability":  req.Availability,
		"update_labels": req.UpdateLabels,
	})
	info, _ := s.hub.InspectNodeSwarm(ctx, nodeID)
	if info != nil {
		enrichSwarmClusterInfo(info, node)
		s.attachSwarmWireGuardAndNAT(ctx, node, info)
		s.cacheSwarmClusterInfo(nodeID, info)
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "updated", "swarm": info})
}

func (s *Server) handleSwarmRemoveNode(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	nodeID := chi.URLParam(r, "id")
	swarmNodeID := chi.URLParam(r, "swarmNodeId")
	node, err := s.store.GetNodeByID(r.Context(), nodeID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	affected, err := s.statefulNodeImpact(r.Context(), nodeID, swarmNodeID)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if r.URL.Query().Get("preview") == "true" {
		writeJSON(w, http.StatusOK, map[string]any{"affected_services": affected})
		return
	}
	if len(affected) > 0 {
		writeErr(w, http.StatusConflict, "stateful services require migration or recovery before node removal: "+strings.Join(affected, ", "))
		return
	}
	force := r.URL.Query().Get("force") == "true"
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	if err := s.hub.ExecuteNodeSwarmAction(ctx, nodeID, docker.SwarmActionRequest{
		Action:      "remove_node",
		SwarmNodeID: swarmNodeID,
		Force:       force,
	}); err != nil {
		writeMigrateErr(w, err)
		return
	}
	s.audit(r, "swarm.node_remove", "node", nodeID, map[string]any{"swarm_node_id": swarmNodeID, "force": force})
	info, _ := s.hub.InspectNodeSwarm(ctx, nodeID)
	if info != nil {
		enrichSwarmClusterInfo(info, node)
		s.attachSwarmWireGuardAndNAT(ctx, node, info)
		s.cacheSwarmClusterInfo(nodeID, info)
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "removed", "swarm": info})
}

func (s *Server) statefulNodeImpact(ctx context.Context, managerID, swarmNodeID string) ([]string, error) {
	nodes, err := s.store.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	svcs, err := s.store.ListAllServices(ctx, "")
	if err != nil {
		return nil, err
	}
	var targetIDs = map[string]bool{}
	var clusterIDs = map[string]bool{managerID: true}
	var managerCluster string
	for _, n := range nodes {
		if n.ID == managerID {
			managerCluster = n.SystemInfo.SwarmClusterID
		}
		if n.SystemInfo.SwarmNodeID == swarmNodeID {
			targetIDs[n.ID] = true
		}
	}
	if managerCluster != "" {
		for _, n := range nodes {
			if n.SystemInfo.SwarmClusterID == managerCluster {
				clusterIDs[n.ID] = true
			}
		}
	}
	affected := []string{}
	for i := range svcs {
		sv := &svcs[i]
		if len(sv.Volumes) == 0 && sv.Type != "database" {
			continue
		}
		if sv.ContainerID == "" {
			continue
		}
		if targetIDs[sv.NodeID] {
			affected = append(affected, sv.Name)
			continue
		}
		if !clusterIDs[sv.NodeID] {
			continue
		}
		tasks, e := s.hub.ListServiceTasks(ctx, sv)
		if e != nil {
			return nil, fmt.Errorf("cannot verify stateful service %s tasks: %w", sv.Name, e)
		}
		for _, t := range tasks {
			if t.NodeID == swarmNodeID && t.DesiredState == "running" {
				affected = append(affected, sv.Name)
				break
			}
		}
	}
	return affected, nil
}

// ServiceSwarmNodeSummary is a sanitized view of a Swarm cluster member node for
// service scheduling configuration (never exposes Swarm join tokens).
type ServiceSwarmNodeSummary struct {
	ID           string            `json:"id"`
	Hostname     string            `json:"hostname"`
	Role         string            `json:"role"`         // manager | worker
	Availability string            `json:"availability"` // active | pause | drain
	State        string            `json:"state"`        // ready | down | disconnected | unknown
	Addr         string            `json:"addr"`
	Labels       map[string]string `json:"labels"`
	OS           string            `json:"os,omitempty"`
	Arch         string            `json:"arch,omitempty"`
	CPUCores     float64           `json:"cpu_cores"`
	MemBytes     int64             `json:"mem_bytes"`
	IsSelf       bool              `json:"is_self"`
	Leader       bool              `json:"leader"`
	RunningTasks int               `json:"running_tasks"`
}

// ServiceSwarmContext returns live Swarm cluster member nodes, discovered node labels,
// task distribution, and stateful storage pinning state for a specific service.
type ServiceSwarmContext struct {
	SwarmActive      bool                      `json:"swarm_active"`
	ControlAvailable bool                      `json:"control_available"`
	ClusterID        string                    `json:"cluster_id,omitempty"`
	ManagerNodeID    string                    `json:"manager_node_id,omitempty"`
	NodeID           string                    `json:"node_id"`
	NodeName         string                    `json:"node_name"`
	IsStateful       bool                         `json:"is_stateful"`
	Deployed         bool                         `json:"deployed"`
	StorageNodeID    string                       `json:"storage_node_id,omitempty"`
	StorageStatus    *docker.ServiceStorageStatus `json:"storage_status,omitempty"`
	Nodes            []ServiceSwarmNodeSummary    `json:"nodes"`
	LabelKeys        []string                  `json:"label_keys"`
	LabelValues      map[string][]string       `json:"label_values"`
	Error            string                    `json:"error,omitempty"`
}

func (s *Server) handleGetServiceSwarmNodes(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	sv, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.auth.CanReadProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}

	targetNodeID := strings.TrimSpace(r.URL.Query().Get("node_id"))
	if targetNodeID == "" {
		targetNodeID = sv.NodeID
	}
	node, _ := s.store.GetNodeByID(r.Context(), targetNodeID)
	nodeName := sv.NodeName
	if node != nil && node.Name != "" {
		nodeName = node.Name
	}

	out := ServiceSwarmContext{
		NodeID:      targetNodeID,
		NodeName:    nodeName,
		IsStateful:  sv.Type == "database" || len(sv.Volumes) > 0,
		Deployed:    sv.ContainerID != "",
		Nodes:       []ServiceSwarmNodeSummary{},
		LabelKeys:   []string{},
		LabelValues: map[string][]string{},
	}

	if targetNodeID == "" {
		writeJSON(w, http.StatusOK, out)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()

	var info *docker.SwarmClusterInfo
	if s.hub != nil && s.hub.IsNodeOnline(targetNodeID) {
		if live, ierr := s.hub.InspectNodeSwarm(ctx, targetNodeID); ierr == nil && live != nil {
			enrichSwarmClusterInfo(live, node)
			s.cacheSwarmClusterInfo(targetNodeID, live)
			info = live
		} else if ierr != nil {
			out.Error = ierr.Error()
		}
	}
	if info == nil {
		info = s.getCachedSwarmInfo(targetNodeID)
	}
	if info == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}

	out.SwarmActive = info.LocalNodeState == "active"
	out.ControlAvailable = info.ControlAvailable
	out.ClusterID = info.ClusterID
	out.ManagerNodeID = info.NodeID
	if info.Error != "" && out.Error == "" {
		out.Error = info.Error
	}

	// Best-effort task distribution & authoritative stateful storage ownership detection
	// (only when querying the service's current cluster node)
	runningByNode := map[string]int{}
	if sv.Type != "compose" && targetNodeID == sv.NodeID && s.hub != nil && s.hub.IsNodeOnline(sv.NodeID) {
		if st, serr := s.hub.InspectServiceStorageStatus(ctx, sv); serr == nil && st != nil {
			out.StorageStatus = st
			if st.Stateful {
				out.IsStateful = true
			}
			if st.StorageNodeID != "" {
				out.StorageNodeID = st.StorageNodeID
			}
		}
		if tasks, terr := s.hub.ListServiceTasks(ctx, sv); terr == nil {
			observedStateful := map[string]bool{}
			for _, t := range tasks {
				if t.NodeID == "" {
					continue
				}
				if t.DesiredState == "running" && t.State == "running" {
					runningByNode[t.NodeID]++
				}
				if t.ContainerID != "" {
					observedStateful[t.NodeID] = true
				}
			}
			if out.StorageNodeID == "" && out.StorageStatus == nil && out.IsStateful && out.Deployed && len(observedStateful) == 1 {
				for nid := range observedStateful {
					out.StorageNodeID = nid
				}
			}
		}
	}

	labelSet := map[string]map[string]bool{}
	for _, sn := range info.SwarmNodes {
		labels := sn.Labels
		if labels == nil {
			labels = map[string]string{}
		}
		for k, v := range labels {
			tk := strings.TrimSpace(k)
			if tk == "" {
				continue
			}
			if labelSet[tk] == nil {
				labelSet[tk] = map[string]bool{}
			}
			if tv := strings.TrimSpace(v); tv != "" {
				labelSet[tk][tv] = true
			}
		}
		out.Nodes = append(out.Nodes, ServiceSwarmNodeSummary{
			ID:           sn.ID,
			Hostname:     sn.Hostname,
			Role:         sn.Role,
			Availability: sn.Availability,
			State:        sn.State,
			Addr:         docker.SwarmNodeEffectiveIP(sn),
			Labels:       labels,
			OS:           sn.OS,
			Arch:         sn.Arch,
			CPUCores:     sn.CPUCores,
			MemBytes:     sn.MemBytes,
			IsSelf:       sn.IsSelf,
			Leader:       sn.Leader,
			RunningTasks: runningByNode[sn.ID],
		})
	}

	for k, vals := range labelSet {
		out.LabelKeys = append(out.LabelKeys, k)
		vList := make([]string, 0, len(vals))
		for v := range vals {
			vList = append(vList, v)
		}
		sort.Strings(vList)
		out.LabelValues[k] = vList
	}
	sort.Strings(out.LabelKeys)

	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePinServiceStorageNode(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	sv, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	if sv.Type == "compose" {
		writeErr(w, http.StatusBadRequest, "storage node pinning only applies to Docker Swarm services")
		return
	}
	if sv.Status == "pending_cleanup" || sv.Status == "reconciling" || sv.Status == "deploying" {
		writeErr(w, http.StatusConflict, "service operation pending")
		return
	}

	var req struct {
		StorageNodeID    string `json:"storage_node_id"`
		AllowUnverified  bool   `json:"allow_unverified"`
		ConfirmMigration bool   `json:"confirm_migration"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.StorageNodeID = strings.TrimSpace(req.StorageNodeID)
	if req.StorageNodeID == "" {
		writeErr(w, http.StatusBadRequest, "storage_node_id is required")
		return
	}
	if s.hub == nil {
		writeErr(w, http.StatusServiceUnavailable, "hub unavailable")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()

	res, err := s.hub.PinServiceStorageNode(ctx, sv, req.StorageNodeID, req.AllowUnverified, req.ConfirmMigration)
	if err != nil {
		statusCode := http.StatusBadRequest
		if errors.Is(err, hub.ErrStorageRecoveryUnsupported) {
			statusCode = http.StatusConflict
		}
		writeErr(w, statusCode, err.Error())
		return
	}

	var updatedConstraints []string
	if res.ServiceMissing {
		info, ierr := s.hub.InspectNodeSwarm(ctx, sv.NodeID)
		if ierr != nil || info == nil {
			writeErr(w, http.StatusBadGateway, "failed to verify target Swarm node: "+fmt.Sprint(ierr))
			return
		}
		var targetNode *docker.SwarmNodeInfo
		for i := range info.SwarmNodes {
			n := info.SwarmNodes[i]
			if n.ID == req.StorageNodeID && n.State == "ready" && n.Availability == "active" {
				targetNode = &n
				break
			}
		}
		if targetNode == nil {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("target Swarm node %s is not active/ready", req.StorageNodeID))
			return
		}
		sv.SwarmConfig.Constraints = docker.ReconcileConstraintsForStorageNode(sv.SwarmConfig.Constraints, *targetNode, "node.id == "+req.StorageNodeID)
		if !docker.MatchSwarmNodeConstraints(*targetNode, sv.SwarmConfig.Constraints) {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("target Swarm node %s (%s) does not satisfy existing placement constraints; clear conflicting constraints first", targetNode.Hostname, req.StorageNodeID))
			return
		}
		if err := sv.SwarmConfig.NormalizeAndValidate(true, len(sv.Ports) > 0); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := s.store.UpdateService(r.Context(), sv); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := s.store.UpdateServiceRuntime(r.Context(), sv.ID, "idle", "", ""); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		updatedConstraints = sv.SwarmConfig.Constraints
		s.audit(r, "service.storage_node.recover_missing", "service", sv.ID, map[string]any{
			"name":             sv.Name,
			"storage_node_id":  req.StorageNodeID,
			"confirm_migration": req.ConfirmMigration,
		})
	} else {
		if len(sv.SwarmConfig.Constraints) > 0 && res.OwnerNode != nil && !docker.MatchSwarmNodeConstraints(*res.OwnerNode, sv.SwarmConfig.Constraints) {
			sv.SwarmConfig.Constraints = docker.ReconcileConstraintsForStorageNode(sv.SwarmConfig.Constraints, *res.OwnerNode, "node.id == "+req.StorageNodeID)
			if err := sv.SwarmConfig.NormalizeAndValidate(true, len(sv.Ports) > 0); err == nil {
				if uerr := s.store.UpdateService(r.Context(), sv); uerr == nil {
					updatedConstraints = sv.SwarmConfig.Constraints
				}
			}
		}
		s.audit(r, "service.storage_node.pin", "service", sv.ID, map[string]any{
			"name":                     sv.Name,
			"storage_node_id":          res.StorageNodeID,
			"previous_storage_node_id": res.PreviousStorageNodeID,
			"verified":                 res.Verified,
			"allow_unverified":         req.AllowUnverified,
			"confirm_migration":        req.ConfirmMigration,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":                   "ok",
		"storage_node_id":          res.StorageNodeID,
		"previous_storage_node_id": res.PreviousStorageNodeID,
		"verified":                 res.Verified,
		"service_missing":          res.ServiceMissing,
		"storage_status":           res.StorageStatus,
		"updated_constraints":      updatedConstraints,
	})
}
