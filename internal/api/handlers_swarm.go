package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

func (s *Server) handleInspectNodeSwarm(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	nodeID := chi.URLParam(r, "id")
	if _, err := s.store.GetNodeByID(r.Context(), nodeID); errors.Is(err, store.ErrNotFound) {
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
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleSwarmInit(w http.ResponseWriter, r *http.Request) {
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
		AdvertiseAddr string `json:"advertise_addr"`
		ListenAddr    string `json:"listen_addr"`
	}
	_ = decodeJSON(r, &req)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.hub.ExecuteNodeSwarmAction(ctx, nodeID, docker.SwarmActionRequest{
		Action:        "init",
		AdvertiseAddr: strings.TrimSpace(req.AdvertiseAddr),
		ListenAddr:    strings.TrimSpace(req.ListenAddr),
	}); err != nil {
		writeMigrateErr(w, err)
		return
	}
	s.audit(r, "swarm.init", "node", nodeID, map[string]any{"advertise_addr": req.AdvertiseAddr})
	info, _ := s.hub.InspectNodeSwarm(ctx, nodeID)
	writeJSON(w, http.StatusOK, map[string]any{"status": "initialized", "swarm": info})
}

func (s *Server) handleSwarmJoin(w http.ResponseWriter, r *http.Request) {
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
	writeJSON(w, http.StatusOK, map[string]any{"status": "joined", "swarm": info})
}

func resolveReachableSwarmAddr(advertiseAddr string, mgrNode *store.Node) string {
	adv := strings.TrimSpace(advertiseAddr)
	if adv != "" {
		host, port, err := net.SplitHostPort(adv)
		if err != nil {
			host, port = adv, "2377"
		}
		if host != "" && host != "127.0.0.1" && host != "::1" && host != "0.0.0.0" {
			return net.JoinHostPort(host, port)
		}
	}
	if mgrNode != nil {
		if pub := strings.TrimSpace(mgrNode.PublicIP()); pub != "" {
			return net.JoinHostPort(pub, "2377")
		}
		if hip := strings.TrimSpace(mgrNode.HostIP); hip != "" && hip != "127.0.0.1" {
			return net.JoinHostPort(hip, "2377")
		}
	}
	return adv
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
	if _, err := s.store.GetNodeByID(r.Context(), nodeID); errors.Is(err, store.ErrNotFound) {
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
	writeJSON(w, http.StatusOK, map[string]any{"status": "updated", "swarm": info})
}

func (s *Server) handleSwarmRemoveNode(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	nodeID := chi.URLParam(r, "id")
	swarmNodeID := chi.URLParam(r, "swarmNodeId")
	if _, err := s.store.GetNodeByID(r.Context(), nodeID); errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "node not found")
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
	writeJSON(w, http.StatusOK, map[string]any{"status": "removed", "swarm": info})
}
