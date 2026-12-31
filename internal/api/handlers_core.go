package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/netutil"
	"github.com/tinypass/tinypass/internal/store"
)

var slugCleanRe = regexp.MustCompile(`[^a-z0-9-]+`)

func makeSlug(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = slugCleanRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		s = "project"
	}
	return s
}

// ---- Health & Auth ----

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	localNode, _ := s.store.GetLocalNode(r.Context())
	dockerOK := false
	if localNode != nil {
		dockerOK = localNode.DockerAvailable
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":           "ok",
		"version":          s.version,
		"db_dialect":       s.store.Dialect(),
		"docker_available": dockerOK,
		"proxy_enabled":    s.cfg.EnableProxy,
	})
}

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.CountUsers(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"needs_setup": n == 0,
		"db_dialect":  s.store.Dialect(),
		"version":     s.version,
	})
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.CountUsers(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n > 0 {
		writeErr(w, http.StatusConflict, "setup already completed")
		return
	}
	var req struct {
		Email    string `json:"email"`
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	req.Name = strings.TrimSpace(req.Name)
	if req.Email == "" || len(req.Password) < 8 {
		writeErr(w, http.StatusBadRequest, "valid email and password (min 8 chars) required")
		return
	}
	if req.Name == "" {
		req.Name = strings.Split(req.Email, "@")[0]
	}
	hash, err := crypto.HashPassword(req.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to hash password")
		return
	}
	u := &store.User{
		Email:        req.Email,
		Name:         req.Name,
		PasswordHash: hash,
		GlobalRole:   "owner",
	}
	if err := s.store.CreateUser(r.Context(), u); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	tok, err := s.auth.IssueSession(w, u, r.TLS != nil)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to issue session")
		return
	}
	s.auditEvent(r, store.AuditLog{
		UserID: u.ID, UserEmail: u.Email, UserName: u.Name,
		Action: "auth.setup", ResourceType: "user", ResourceID: u.ID, ResourceName: u.Email,
		Status: "success", Source: "web",
	}, map[string]any{"email": u.Email, "role": u.GlobalRole})
	writeJSON(w, http.StatusCreated, map[string]any{"user": u, "token": tok})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		TOTPCode string `json:"totp_code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	u, err := s.store.GetUserByEmail(r.Context(), email)
	if err != nil || !crypto.VerifyPassword(req.Password, u.PasswordHash) {
		uid, uname := "anonymous", ""
		if u != nil {
			uid, uname = u.ID, u.Name
		}
		s.auditEvent(r, store.AuditLog{
			UserID: uid, UserEmail: email, UserName: uname,
			Action: "auth.login", ResourceType: "user", ResourceID: uid, ResourceName: email,
			Status: "failed", Source: "web", ErrorMsg: "invalid email or password",
		}, map[string]any{"email": email})
		writeErr(w, http.StatusUnauthorized, "invalid email or password")
		return
	}
	if u.Disabled {
		s.auditEvent(r, store.AuditLog{
			UserID: u.ID, UserEmail: u.Email, UserName: u.Name,
			Action: "auth.login", ResourceType: "user", ResourceID: u.ID, ResourceName: u.Email,
			Status: "denied", Source: "web", ErrorMsg: "account is disabled",
		}, map[string]any{"email": u.Email})
		writeErr(w, http.StatusForbidden, "account is disabled")
		return
	}
	if u.TOTPEnabled {
		if strings.TrimSpace(req.TOTPCode) == "" {
			writeJSON(w, http.StatusOK, map[string]any{"requires_2fa": true})
			return
		}
		if !auth.VerifyTOTP(u.TOTPSecret, req.TOTPCode) {
			s.auditEvent(r, store.AuditLog{
				UserID: u.ID, UserEmail: u.Email, UserName: u.Name,
				Action: "auth.login", ResourceType: "user", ResourceID: u.ID, ResourceName: u.Email,
				Status: "failed", Source: "web", ErrorMsg: "invalid 2FA code",
			}, map[string]any{"email": u.Email, "totp_required": true})
			writeErr(w, http.StatusUnauthorized, "invalid 2FA code")
			return
		}
	}
	tok, err := s.auth.IssueSession(w, u, r.TLS != nil)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to issue session")
		return
	}
	s.auditEvent(r, store.AuditLog{
		UserID: u.ID, UserEmail: u.Email, UserName: u.Name,
		Action: "auth.login", ResourceType: "user", ResourceID: u.ID, ResourceName: u.Email,
		Status: "success", Source: "web",
	}, map[string]any{"email": u.Email, "totp_used": u.TOTPEnabled})
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "token": tok})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if u, err := s.auth.AuthenticateRequest(r); err == nil && u != nil {
		s.auditEvent(r, store.AuditLog{
			UserID: u.ID, UserEmail: u.Email, UserName: u.Name,
			Action: "auth.logout", ResourceType: "user", ResourceID: u.ID, ResourceName: u.Email,
			Status: "success", Source: "web",
		}, nil)
	}
	s.auth.ClearSession(w)
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"user":       u,
		"db_dialect": s.store.Dialect(),
		"version":    s.version,
	})
}

// ---- Users, API Tokens & Audit ----

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	users, err := s.store.ListUsers(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, users)
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	if !auth.IsAdmin(actor) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req struct {
		Email      string `json:"email"`
		Name       string `json:"name"`
		Password   string `json:"password"`
		GlobalRole string `json:"global_role"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	if req.Email == "" || len(req.Password) < 8 {
		writeErr(w, http.StatusBadRequest, "email and password (min 8 chars) required")
		return
	}
	if req.GlobalRole == "" {
		req.GlobalRole = "member"
	}
	if req.GlobalRole == "owner" && !auth.IsOwner(actor) {
		writeErr(w, http.StatusForbidden, "only owner can create another owner")
		return
	}
	hash, err := crypto.HashPassword(req.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "hash error")
		return
	}
	u := &store.User{
		Email:        req.Email,
		Name:         strings.TrimSpace(req.Name),
		PasswordHash: hash,
		GlobalRole:   req.GlobalRole,
	}
	if u.Name == "" {
		u.Name = strings.Split(u.Email, "@")[0]
	}
	if err := s.store.CreateUser(r.Context(), u); err != nil {
		writeErr(w, http.StatusConflict, "user already exists or invalid")
		return
	}
	s.audit(r, "user.create", "user", u.ID, map[string]any{"email": u.Email, "role": u.GlobalRole})
	writeJSON(w, http.StatusCreated, u)
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	if !auth.IsAdmin(actor) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	id := chi.URLParam(r, "id")
	var req struct {
		GlobalRole string `json:"global_role"`
		Disabled   bool   `json:"disabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if id == actor.ID && req.Disabled {
		writeErr(w, http.StatusBadRequest, "cannot disable your own account")
		return
	}
	targetUser, _ := s.store.GetUserByID(r.Context(), id)
	if err := s.store.UpdateUserRoleAndStatus(r.Context(), id, req.GlobalRole, req.Disabled); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	detail := map[string]any{"role": req.GlobalRole, "disabled": req.Disabled}
	if targetUser != nil {
		detail["email"] = targetUser.Email
	}
	s.audit(r, "user.update", "user", id, detail)
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	if !auth.IsOwner(actor) {
		writeErr(w, http.StatusForbidden, "owner permission required")
		return
	}
	id := chi.URLParam(r, "id")
	if id == actor.ID {
		writeErr(w, http.StatusBadRequest, "cannot delete yourself")
		return
	}
	targetUser, _ := s.store.GetUserByID(r.Context(), id)
	if err := s.store.DeleteUser(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	var detail map[string]any
	if targetUser != nil {
		detail = map[string]any{"email": targetUser.Email, "role": targetUser.GlobalRole}
	}
	s.audit(r, "user.delete", "user", id, detail)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	list, err := s.store.ListAPITokens(r.Context(), u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	var req struct {
		Name                string   `json:"name"`
		ExpiresInDays       int      `json:"expires_in_days"`
		Scope               string   `json:"scope"`
		ServiceID           string   `json:"service_id"`
		Permissions         []string `json:"permissions"`
		RequireConfirmation bool     `json:"require_confirmation"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	policy, err := s.createTokenPolicy(r.Context(), u, req.Scope, req.ServiceID, req.Permissions, req.RequireConfirmation)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rawHex, err := crypto.RandomToken(24)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	plain := "tp_" + rawHex
	var exp int64
	if req.ExpiresInDays > 0 {
		exp = time.Now().Add(time.Duration(req.ExpiresInDays) * 24 * time.Hour).Unix()
	}
	tok := &store.APIToken{
		UserID:    u.ID,
		Name:      strings.TrimSpace(req.Name),
		TokenHash: crypto.HashToken(plain),
		Prefix:    plain[:10],
		Scope:     policy,
		ExpiresAt: exp,
	}
	if tok.Name == "" {
		tok.Name = "CLI / CI Token"
	}
	if err := s.store.CreateAPIToken(r.Context(), tok); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "token.create", "api_token", tok.ID, map[string]any{"name": tok.Name, "scope": tok.Scope})
	writeJSON(w, http.StatusCreated, map[string]any{"token": tok, "plaintext": plain})
}

func (s *Server) handleDeleteToken(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	tokenID := chi.URLParam(r, "id")
	var tokenName string
	if list, err := s.store.ListAPITokens(r.Context(), u.ID); err == nil {
		for _, tok := range list {
			if tok.ID == tokenID {
				tokenName = tok.Name
				break
			}
		}
	}
	if err := s.store.DeleteAPIToken(r.Context(), tokenID, u.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	var detail map[string]any
	if tokenName != "" {
		detail = map[string]any{"name": tokenName}
	}
	s.audit(r, "token.delete", "api_token", tokenID, detail)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// ---- Multi-Server Nodes ----

type nodeWithMetrics struct {
	store.Node
	PublicIP             string              `json:"public_ip"`
	TargetVersion        string              `json:"target_version"`
	NeedsUpdate          bool                `json:"needs_update"`
	LiveMetrics          *store.HostMetric   `json:"live_metrics,omitempty"`
	ClusterMetrics       *store.HostMetric   `json:"cluster_metrics,omitempty"`
	ClusterNodeCount     int                 `json:"cluster_node_count"`
	ClusterOnlineNodes   int                 `json:"cluster_online_nodes"`
	ClusterSampledNodes  int                 `json:"cluster_sampled_nodes"`
	ClusterCPUCores      int                 `json:"cluster_cpu_cores"`
	ClusterMemTotalBytes uint64              `json:"cluster_mem_total_bytes"`
	SwarmActive          bool                `json:"swarm_active"`
	SwarmRole            string              `json:"swarm_role"`
	SwarmClusterID       string              `json:"swarm_cluster_id,omitempty"`
	ClusterMembers       []ServerMonitorItem `json:"cluster_members,omitempty"`
	ContainerCount       int                 `json:"container_count"`
	RunningCount         int                 `json:"running_containers"`
	ServiceCount         int                 `json:"service_count"`
	RunningServices      int                 `json:"running_services"`
}

func (s *Server) nodeView(n store.Node) nodeWithMetrics {
	// Keep manual IPv6 addresses in the same canonical form as public_ip.
	if configured := netutil.PublicIP(n.HostIP); configured != "" {
		n.HostIP = configured
	}
	return nodeWithMetrics{
		Node:                 n,
		PublicIP:             n.PublicIP(),
		TargetVersion:        s.version,
		NeedsUpdate:          n.Mode != "local" && isAgentVersionOutdated(n.AgentVersion, s.version),
		ClusterNodeCount:     1,
		ClusterCPUCores:      n.SystemInfo.CPUCores,
		ClusterMemTotalBytes: n.SystemInfo.MemTotalBytes,
		SwarmRole:            "standalone",
	}
}

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.store.ListNodes(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	nodes = store.FilterVisibleNodes(nodes)
	snap := s.monitor.Snapshot()
	allServices, _ := s.store.ListAllServices(r.Context(), "")
	svcTotals := map[string]int{}
	svcRunning := map[string]int{}
	for _, sv := range allServices {
		svcTotals[sv.NodeID]++
		if sv.Status == "running" {
			svcRunning[sv.NodeID]++
		}
	}
	out := make([]nodeWithMetrics, 0, len(nodes))
	for _, n := range nodes {
		item := s.nodeView(n)
		item.ServiceCount = svcTotals[n.ID]
		item.RunningServices = svcRunning[n.ID]
		agg := s.buildClusterAggregation(n, nodes, snap)
		item.ClusterNodeCount = agg.ClusterNodeCount
		item.ClusterOnlineNodes = agg.ClusterOnlineNodes
		item.ClusterSampledNodes = agg.ClusterSampledNodes
		item.ClusterCPUCores = agg.ClusterCPUCores
		item.ClusterMemTotalBytes = agg.ClusterMemTotal
		item.SwarmActive = agg.SwarmActive
		item.SwarmRole = agg.SwarmRole
		item.SwarmClusterID = agg.SwarmClusterID
		item.ClusterMembers = agg.MemberServers
		item.ContainerCount = agg.ContainerCount
		item.RunningCount = agg.RunningContainers
		if agg.Metrics != nil {
			hmCopy := *agg.Metrics
			item.LiveMetrics = &hmCopy
			hmCopy2 := *agg.Metrics
			item.ClusterMetrics = &hmCopy2
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) resolveAgentServerURL(r *http.Request) string {
	serverURL := s.cfg.PublicURL
	if serverURL == "" {
		scheme := "http"
		if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
			scheme = "https"
		}
		serverURL = fmt.Sprintf("%s://%s", scheme, r.Host)
	}
	return serverURL
}

func (s *Server) buildAgentInstallCommand(r *http.Request, plainToken string, swarmMode string) string {
	serverURL := s.resolveAgentServerURL(r)
	swarmEnv := ""
	if m := normalizeSwarmNetworkMode(swarmMode); m != "" {
		swarmEnv = fmt.Sprintf("  -e TINYPASS_SWARM_MODE=%s \\\n", m)
	}
	return fmt.Sprintf(
		"docker run -d --name tinypass-agent --restart unless-stopped \\\n  -p 80:80 -p 443:443 \\\n  -v /var/run/docker.sock:/var/run/docker.sock \\\n  -v /var/lib/tinypass:/var/lib/tinypass \\\n  -e TINYPASS_MODE=agent \\\n  -e TINYPASS_SERVER_URL=%s \\\n  -e TINYPASS_NODE_TOKEN=%s \\\n%s  %s",
		serverURL, plainToken, swarmEnv, s.cfg.AgentImage,
	)
}

func sanitizeNodeLabels(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, item := range raw {
		l := strings.TrimSpace(item)
		if l == "" || seen[l] {
			continue
		}
		seen[l] = true
		out = append(out, l)
	}
	return out
}

func (s *Server) resolveDefaultNodeID(ctx context.Context) (string, error) {
	nodes, err := s.store.ListNodes(ctx)
	if err != nil {
		return "", err
	}
	visible := store.FilterVisibleNodes(nodes)
	for _, n := range visible {
		if s.hub.IsNodeOnline(n.ID) && n.DockerAvailable {
			return n.ID, nil
		}
	}
	for _, n := range visible {
		if n.DockerAvailable {
			return n.ID, nil
		}
	}
	if len(visible) > 0 {
		return visible[0].ID, nil
	}
	return "", errors.New("当前为仅控制面模式且尚未接入远端服务器，请先在「服务器集群」中添加节点")
}

func (s *Server) handleCreateNode(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req struct {
		Name      string   `json:"name"`
		HostIP    string   `json:"host_ip"`
		Labels    []string `json:"labels"`
		SwarmMode string   `json:"swarm_mode"` // public | private | none | ""
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeErr(w, http.StatusBadRequest, "node name is required")
		return
	}
	swarmMode := normalizeSwarmNetworkMode(req.SwarmMode)
	plainToken, err := crypto.RandomToken(24)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	node := &store.Node{
		Name:      req.Name,
		Mode:      "remote",
		HostIP:    strings.TrimSpace(req.HostIP),
		TokenHash: crypto.HashToken(plainToken),
		Labels:    sanitizeNodeLabels(req.Labels),
		Status:    "offline",
	}
	if err := s.store.CreateNode(r.Context(), node); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if swarmMode != "" {
		_ = s.store.SetSetting(r.Context(), "node_swarm_mode:"+node.ID, swarmMode)
	}

	installCmd := s.buildAgentInstallCommand(r, plainToken, swarmMode)

	s.audit(r, "node.create", "node", node.ID, map[string]any{"name": node.Name, "host_ip": node.HostIP, "swarm_mode": swarmMode})
	writeJSON(w, http.StatusCreated, map[string]any{
		"node":            s.nodeView(*node),
		"agent_token":     plainToken,
		"swarm_mode":      swarmMode,
		"install_command": installCmd,
	})
}

func (s *Server) handleGetNode(w http.ResponseWriter, r *http.Request) {
	node, err := s.store.GetNodeByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	snap := s.monitor.Snapshot()
	allNodes, _ := s.store.ListNodes(r.Context())
	allNodes = store.FilterVisibleNodes(allNodes)
	svcs, _ := s.store.ListAllServices(r.Context(), node.ID)
	runningSvcs := 0
	for _, sv := range svcs {
		if sv.Status == "running" {
			runningSvcs++
		}
	}
	item := s.nodeView(*node)
	item.ServiceCount = len(svcs)
	item.RunningServices = runningSvcs
	agg := s.buildClusterAggregation(*node, allNodes, snap)
	item.ClusterNodeCount = agg.ClusterNodeCount
	item.ClusterOnlineNodes = agg.ClusterOnlineNodes
	item.ClusterSampledNodes = agg.ClusterSampledNodes
	item.ClusterCPUCores = agg.ClusterCPUCores
	item.ClusterMemTotalBytes = agg.ClusterMemTotal
	item.SwarmActive = agg.SwarmActive
	item.SwarmRole = agg.SwarmRole
	item.SwarmClusterID = agg.SwarmClusterID
	item.ClusterMembers = agg.MemberServers
	item.ContainerCount = agg.ContainerCount
	item.RunningCount = agg.RunningContainers
	if agg.Metrics != nil {
		hmCopy := *agg.Metrics
		item.LiveMetrics = &hmCopy
		hmCopy2 := *agg.Metrics
		item.ClusterMetrics = &hmCopy2
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleUpdateNode(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	id := chi.URLParam(r, "id")
	existing, err := s.store.GetNodeByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	var req struct {
		Name   string   `json:"name"`
		HostIP string   `json:"host_ip"`
		Labels []string `json:"labels"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeErr(w, http.StatusBadRequest, "node name is required")
		return
	}
	hostIP := strings.TrimSpace(req.HostIP)
	labels := sanitizeNodeLabels(req.Labels)
	if err := s.store.UpdateNode(r.Context(), existing.ID, name, hostIP, labels); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	updated, err := s.store.GetNodeByID(r.Context(), existing.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "node.update", "node", existing.ID, map[string]any{"name": name, "host_ip": hostIP, "labels": labels})
	writeJSON(w, http.StatusOK, s.nodeView(*updated))
}

func (s *Server) handleRotateNodeToken(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	id := chi.URLParam(r, "id")
	if id == s.hub.LocalNodeID() {
		writeErr(w, http.StatusBadRequest, "local control-plane node does not use an agent token")
		return
	}
	node, err := s.store.GetNodeByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	plainToken, err := crypto.RandomToken(24)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.store.UpdateNodeTokenHash(r.Context(), node.ID, crypto.HashToken(plainToken)); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.hub.DisconnectNode(node.ID, "agent token rotated")

	savedSwarmMode := normalizeSwarmNetworkMode(s.store.GetSetting(r.Context(), "node_swarm_mode:"+node.ID))
	installCmd := s.buildAgentInstallCommand(r, plainToken, savedSwarmMode)
	reinstallCmd := "docker rm -f tinypass-agent >/dev/null 2>&1 || true\n" + installCmd
	s.audit(r, "node.token_rotate", "node", node.ID, map[string]any{"name": node.Name})
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id":           node.ID,
		"agent_token":       plainToken,
		"install_command":   installCmd,
		"reinstall_command": reinstallCmd,
	})
}

func (s *Server) handlePingNode(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	id := chi.URLParam(r, "id")
	if _, err := s.store.GetNodeByID(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	pingCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	rtt, err := s.hub.PingNode(pingCtx, id)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id":    id,
		"online":     true,
		"latency_ms": rtt,
	})
}

func (s *Server) handleSyncNodeRoutes(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	id := chi.URLParam(r, "id")
	node, err := s.store.GetNodeByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	if !s.hub.IsNodeOnline(id) {
		writeErr(w, http.StatusBadGateway, "node is offline")
		return
	}
	syncCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := s.hub.SyncNodeRoutes(syncCtx, id); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	var detail map[string]any
	if node != nil {
		detail = map[string]any{"name": node.Name}
	}
	s.audit(r, "node.sync_routes", "node", id, detail)
	writeJSON(w, http.StatusOK, map[string]any{"status": "synced", "node_id": id})
}

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	id := chi.URLParam(r, "id")
	if id == s.hub.LocalNodeID() {
		writeErr(w, http.StatusBadRequest, "cannot delete local control-plane node")
		return
	}
	node, _ := s.store.GetNodeByID(r.Context(), id)
	if svcs, err := s.store.ListAllServices(r.Context(), id); err == nil && len(svcs) > 0 {
		writeErr(w, http.StatusConflict, fmt.Sprintf("该节点上仍有 %d 个托管服务，请先迁移或删除服务后再移除节点", len(svcs)))
		return
	}
	if err := s.store.DeleteNode(r.Context(), id); err != nil {
		writeErr(w, http.StatusConflict, "cannot delete node while services are still assigned to it")
		return
	}
	s.hub.DisconnectNode(id, "node deleted")
	var detail map[string]any
	if node != nil {
		detail = map[string]any{"name": node.Name, "host_ip": node.HostIP}
	}
	s.audit(r, "node.delete", "node", id, detail)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleUpdateNodeAgent(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	id := chi.URLParam(r, "id")
	node, _ := s.store.GetNodeByID(r.Context(), id)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	lines, err := s.hub.UpdateNodeAgent(ctx, id, s.cfg.AgentImage)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	detail := map[string]any{"image": s.cfg.AgentImage}
	if node != nil {
		detail["name"] = node.Name
	}
	s.audit(r, "node.agent_update", "node", id, detail)
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "updating",
		"image":  s.cfg.AgentImage,
		"lines":  lines,
	})
}

func (s *Server) handlePruneNode(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	id := chi.URLParam(r, "id")
	node, _ := s.store.GetNodeByID(r.Context(), id)
	res, err := s.hub.PruneNode(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	detail := map[string]any{"reclaimed": res.SpaceReclaimed}
	if node != nil {
		detail["name"] = node.Name
	}
	s.audit(r, "node.prune", "node", id, detail)
	writeJSON(w, http.StatusOK, res)
}

// ---- Projects & Project Members ----

type projectServicePreview struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	DBEngine string `json:"db_engine,omitempty"`
	Status   string `json:"status"`
}

type projectDomainPreview struct {
	Host         string `json:"host"`
	HTTPSEnabled bool   `json:"https_enabled"`
}

type projectDeploymentPreview struct {
	ID          string `json:"id"`
	ServiceID   string `json:"service_id"`
	ServiceName string `json:"service_name"`
	Status      string `json:"status"`
	TriggerType string `json:"trigger_type"`
	StartedAt   int64  `json:"started_at"`
}

type projectListItem struct {
	store.Project
	StoppedCount     int                       `json:"stopped_count"`
	ErrorCount       int                       `json:"error_count"`
	DeployingCount   int                       `json:"deploying_count"`
	AppCount         int                       `json:"app_count"`
	DatabaseCount    int                       `json:"database_count"`
	ComposeCount     int                       `json:"compose_count"`
	MemberCount      int                       `json:"member_count"`
	DomainCount      int                       `json:"domain_count"`
	EnvironmentNames []string                  `json:"environment_names,omitempty"`
	Nodes            []string                  `json:"nodes,omitempty"`
	PrimaryDomains   []projectDomainPreview    `json:"primary_domains,omitempty"`
	ServicesPreview  []projectServicePreview   `json:"services_preview,omitempty"`
	LatestDeployment *projectDeploymentPreview `json:"latest_deployment,omitempty"`
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := auth.UserFromContext(ctx)
	list, err := s.store.ListProjectsForUser(ctx, u.ID, u.GlobalRole)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(list) == 0 {
		writeJSON(w, http.StatusOK, []projectListItem{})
		return
	}

	allServices, _ := s.store.ListAllServices(ctx, "")
	allDomains, _ := s.store.ListDomainsByNode(ctx, "")
	recentDeps, _ := s.store.ListDeployments(ctx, "", 200)

	svcProject := make(map[string]string, len(allServices))
	svcsByProject := make(map[string][]store.Service, len(list))
	for _, sv := range allServices {
		svcProject[sv.ID] = sv.ProjectID
		svcsByProject[sv.ProjectID] = append(svcsByProject[sv.ProjectID], sv)
	}

	domainsByProject := make(map[string][]projectDomainPreview, len(list))
	domainCountByProject := make(map[string]int, len(list))
	seenDomainByProject := make(map[string]map[string]bool, len(list))
	for _, d := range allDomains {
		pid := svcProject[d.ServiceID]
		if pid == "" {
			continue
		}
		if seenDomainByProject[pid] == nil {
			seenDomainByProject[pid] = map[string]bool{}
		}
		if seenDomainByProject[pid][d.Host] {
			continue
		}
		seenDomainByProject[pid][d.Host] = true
		domainCountByProject[pid]++
		if len(domainsByProject[pid]) < 3 {
			domainsByProject[pid] = append(domainsByProject[pid], projectDomainPreview{
				Host:         d.Host,
				HTTPSEnabled: d.HTTPSEnabled,
			})
		}
	}

	latestDepByProject := make(map[string]*projectDeploymentPreview, len(list))
	for _, dep := range recentDeps {
		pid := svcProject[dep.ServiceID]
		if pid == "" || latestDepByProject[pid] != nil {
			continue
		}
		latestDepByProject[pid] = &projectDeploymentPreview{
			ID:          dep.ID,
			ServiceID:   dep.ServiceID,
			ServiceName: dep.ServiceName,
			Status:      dep.Status,
			TriggerType: dep.TriggerType,
			StartedAt:   dep.StartedAt,
		}
	}

	statusRank := func(st string) int {
		switch st {
		case "error", "failed":
			return 0
		case "building", "deploying", "queued":
			return 1
		case "running":
			return 2
		default:
			return 3
		}
	}

	out := make([]projectListItem, 0, len(list))
	for _, p := range list {
		item := projectListItem{
			Project:          p,
			DomainCount:      domainCountByProject[p.ID],
			PrimaryDomains:   domainsByProject[p.ID],
			LatestDeployment: latestDepByProject[p.ID],
		}
		if envs, err := s.store.ListEnvironments(ctx, p.ID); err == nil && len(envs) > 0 {
			for _, e := range envs {
				if e.Name != "" {
					item.EnvironmentNames = append(item.EnvironmentNames, e.Name)
				}
			}
		}
		if members, err := s.store.ListProjectMembers(ctx, p.ID); err == nil {
			item.MemberCount = len(members)
		}

		svcs := svcsByProject[p.ID]
		if len(svcs) > 0 {
			nodeSet := map[string]bool{}
			previews := make([]projectServicePreview, 0, len(svcs))
			for _, sv := range svcs {
				switch sv.Status {
				case "running":
					// already reflected in RunningCount
				case "error", "failed":
					item.ErrorCount++
				case "building", "deploying", "queued":
					item.DeployingCount++
				default:
					item.StoppedCount++
				}
				switch sv.Type {
				case "database":
					item.DatabaseCount++
				case "compose":
					item.ComposeCount++
				default:
					item.AppCount++
				}
				nodeLabel := strings.TrimSpace(sv.NodeName)
				if nodeLabel == "" {
					nodeLabel = strings.TrimSpace(sv.NodeID)
				}
				if nodeLabel != "" && !nodeSet[nodeLabel] {
					nodeSet[nodeLabel] = true
					item.Nodes = append(item.Nodes, nodeLabel)
				}
				previews = append(previews, projectServicePreview{
					ID:       sv.ID,
					Name:     sv.Name,
					Type:     sv.Type,
					DBEngine: sv.DBEngine,
					Status:   sv.Status,
				})
			}
			sort.Strings(item.Nodes)
			sort.SliceStable(previews, func(i, j int) bool {
				ri, rj := statusRank(previews[i].Status), statusRank(previews[j].Status)
				if ri != rj {
					return ri < rj
				}
				return previews[i].Name < previews[j].Name
			})
			if len(previews) > 5 {
				previews = previews[:5]
			}
			item.ServicesPreview = previews
		}
		out = append(out, item)
	}

	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	if !auth.IsAdmin(u) {
		writeErr(w, http.StatusForbidden, "admin permission required to create projects")
		return
	}
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeErr(w, http.StatusBadRequest, "project name is required")
		return
	}
	p := &store.Project{
		Name:        req.Name,
		Slug:        makeSlug(req.Name) + "-" + strings.ToLower(store.NewID()[20:]),
		Description: strings.TrimSpace(req.Description),
		CreatedBy:   u.ID,
	}
	env, err := s.store.CreateProject(r.Context(), p)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "project.create", "project", p.ID, map[string]any{"name": p.Name})
	writeJSON(w, http.StatusCreated, map[string]any{"project": p, "environment": env})
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	if !s.auth.CanReadProject(r.Context(), u, id) {
		writeErr(w, http.StatusForbidden, "no access to this project")
		return
	}
	p, err := s.store.GetProjectByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "project not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	envs, _ := s.store.ListEnvironments(r.Context(), id)
	services, _ := s.store.ListServicesByProject(r.Context(), id)
	members, _ := s.store.ListProjectMembers(r.Context(), id)
	writeJSON(w, http.StatusOK, map[string]any{
		"project":      p,
		"environments": envs,
		"services":     services,
		"members":      members,
	})
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	if !s.auth.CanWriteProject(r.Context(), u, id) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	name := strings.TrimSpace(req.Name)
	desc := strings.TrimSpace(req.Description)
	if err := s.store.UpdateProject(r.Context(), id, name, desc); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "project.update", "project", id, map[string]any{"name": name, "description": desc})
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	id := chi.URLParam(r, "id")
	proj, _ := s.store.GetProjectByID(r.Context(), id)
	services, err := s.store.ListServicesByProject(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, sv := range services {
		if err := s.queue.CleanupService(r.Context(), &sv, false); err != nil {
			writeErr(w, http.StatusConflict, "project deletion incomplete; service "+sv.Name+": "+err.Error())
			return
		}
	}
	if err := s.store.DeleteProject(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	var detail map[string]any
	if proj != nil {
		detail = map[string]any{"name": proj.Name, "services_removed": len(services)}
	}
	s.audit(r, "project.delete", "project", id, detail)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleListProjectMembers(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	if !s.auth.CanReadProject(r.Context(), u, id) {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	list, err := s.store.ListProjectMembers(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleUpsertProjectMember(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	projectID := chi.URLParam(r, "id")
	var req struct {
		UserID string `json:"user_id"`
		Role   string `json:"role"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Role != "developer" && req.Role != "viewer" {
		req.Role = "developer"
	}
	if err := s.store.UpsertProjectMember(r.Context(), projectID, req.UserID, req.Role); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	detail := map[string]any{"user_id": req.UserID, "role": req.Role}
	if proj, err := s.store.GetProjectByID(r.Context(), projectID); err == nil && proj != nil {
		detail["name"] = proj.Name
	}
	if targetUser, err := s.store.GetUserByID(r.Context(), req.UserID); err == nil && targetUser != nil {
		detail["user_email"] = targetUser.Email
	}
	s.audit(r, "project.member.upsert", "project", projectID, detail)
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

func (s *Server) handleRemoveProjectMember(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	projectID := chi.URLParam(r, "id")
	userID := chi.URLParam(r, "userId")
	if err := s.store.RemoveProjectMember(r.Context(), projectID, userID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	detail := map[string]any{"user_id": userID}
	if proj, err := s.store.GetProjectByID(r.Context(), projectID); err == nil && proj != nil {
		detail["name"] = proj.Name
	}
	if targetUser, err := s.store.GetUserByID(r.Context(), userID); err == nil && targetUser != nil {
		detail["user_email"] = targetUser.Email
	}
	s.audit(r, "project.member.remove", "project", projectID, detail)
	writeJSON(w, http.StatusOK, map[string]string{"status": "removed"})
}

// ---- Services, Deployments & Domains ----

func (s *Server) handleListAllServices(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	nodeID := r.URL.Query().Get("node_id")
	projectID := r.URL.Query().Get("project_id")

	var (
		list []store.Service
		err  error
	)
	if projectID != "" {
		if !s.auth.CanReadProject(r.Context(), u, projectID) {
			writeErr(w, http.StatusForbidden, "forbidden")
			return
		}
		list, err = s.store.ListServicesByProject(r.Context(), projectID)
	} else {
		all, aerr := s.store.ListAllServices(r.Context(), nodeID)
		err = aerr
		for _, sv := range all {
			if s.auth.CanReadProject(r.Context(), u, sv.ProjectID) {
				list = append(list, sv)
			}
		}
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []store.Service{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateService(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	projectID := chi.URLParam(r, "id")
	if !s.auth.CanWriteProject(r.Context(), u, projectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	var req store.Service
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeErr(w, http.StatusBadRequest, "service name is required")
		return
	}
	env, err := s.resolveProjectEnvironment(r.Context(), projectID, req.EnvironmentID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "project environment not found")
		return
	}
	req.ProjectID = projectID
	req.EnvironmentID = env.ID
	if req.Type != "compose" {
		isStateful := req.Type == "database" || len(req.Volumes) > 0
		if err := req.SwarmConfig.NormalizeAndValidate(isStateful, len(req.Ports) > 0); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if req.NodeID == "" {
		nid, err := s.resolveDefaultNodeID(r.Context())
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		req.NodeID = nid
	}
	if err := s.store.CreateService(r.Context(), &req); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "service.create", "service", req.ID, map[string]any{"name": req.Name, "type": req.Type, "node_id": req.NodeID})
	writeJSON(w, http.StatusCreated, req)
}

func (s *Server) handleGetService(w http.ResponseWriter, r *http.Request) {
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
	if sv.WebhookToken == "" {
		if tok, err := s.store.EnsureWebhookToken(r.Context(), sv.ID); err == nil {
			sv.WebhookToken = tok
		}
	}
	sv.GitToken = ""
	sv.GitSSHKey = ""
	writeJSON(w, http.StatusOK, sv)
}

func (s *Server) handleUpdateService(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	existing, err := s.store.GetServiceByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, existing.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	req := *existing
	prevGitToken := existing.GitToken
	prevGitSSHKey := existing.GitSSHKey
	prevWebhookSecret := existing.WebhookSecret
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.ID = existing.ID
	req.ProjectID = existing.ProjectID
	if existing.Status == "pending_cleanup" || existing.Status == "reconciling" || existing.Status == "deploying" {
		writeErr(w, http.StatusConflict, "service operation pending")
		return
	}
	if req.NodeID != "" && req.NodeID != existing.NodeID && len(existing.Volumes) > 0 && existing.ContainerID != "" {
		writeErr(w, http.StatusConflict, "stateful service is bound to its original node; migrate or restore its data first")
		return
	}

	if req.EnvironmentID != "" && req.EnvironmentID != existing.EnvironmentID {
		if env, err := s.resolveProjectEnvironment(r.Context(), existing.ProjectID, req.EnvironmentID); err == nil && env != nil {
			req.EnvironmentID = env.ID
		} else {
			req.EnvironmentID = existing.EnvironmentID
		}
	} else {
		req.EnvironmentID = existing.EnvironmentID
	}
	if req.NodeID == "" {
		req.NodeID = existing.NodeID
	}
	if req.Name == "" {
		req.Name = existing.Name
	}
	if req.GitToken == "" {
		req.GitToken = prevGitToken
	}
	if req.GitSSHKey == "" {
		req.GitSSHKey = prevGitSSHKey
	}
	if req.WebhookSecret == "" {
		req.WebhookSecret = prevWebhookSecret
	}
	if req.Replicas <= 0 {
		req.Replicas = existing.Replicas
		if req.Replicas <= 0 {
			req.Replicas = 1
		}
	}
	if req.Type != "compose" {
		isStateful := req.Type == "database" || len(req.Volumes) > 0
		if err := req.SwarmConfig.NormalizeAndValidate(isStateful, len(req.Ports) > 0); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if isStateful && req.SwarmConfig.EffectiveMode() == "replicated" && req.Replicas > 1 {
			writeErr(w, http.StatusConflict, "stateful services must use a single writer unless migrated to a supported shared storage design")
			return
		}
	}
	if err := s.store.UpdateService(r.Context(), &req); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if req.NodeID != "" && req.NodeID != existing.NodeID {
		_ = s.store.UpdateDomainsNodeByService(r.Context(), id, req.NodeID)
		if s.hub != nil {
			_ = s.hub.SyncNodeRoutes(r.Context(), existing.NodeID)
			_ = s.hub.SyncNodeRoutes(r.Context(), req.NodeID)
		}
	}
	s.audit(r, "service.update", "service", id, map[string]any{"name": req.Name})
	updated, _ := s.store.GetServiceByID(r.Context(), id)
	if updated != nil {
		updated.GitToken = ""
		updated.GitSSHKey = ""
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteService(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	sv, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	detach := r.URL.Query().Get("mode") == "detach"
	if err := s.queue.CleanupService(r.Context(), sv, detach); err != nil {
		s.audit(r, "service.cleanup_pending", "service", sv.ID, map[string]any{"name": sv.Name})
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if detach {
		s.audit(r, "service.detach", "service", sv.ID, map[string]any{"name": sv.Name})
		writeJSON(w, http.StatusOK, map[string]string{"status": "detached"})
		return
	}
	_ = s.hub.SyncNodeRoutes(r.Context(), sv.NodeID)
	s.audit(r, "service.delete", "service", sv.ID, map[string]any{"name": sv.Name})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleDeployService(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	sv, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	var dep *store.Deployment
	if source := strings.TrimSpace(r.URL.Query().Get("promote_deployment_id")); source != "" {
		dep, err = s.queue.EnqueuePromotion(r.Context(), sv, source, u.Email)
	} else {
		dep, err = s.queue.Enqueue(r.Context(), sv, "manual", u.Email)
	}
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	s.audit(r, "service.deploy", "service", sv.ID, map[string]any{"name": sv.Name, "deployment_id": dep.ID})
	writeJSON(w, http.StatusAccepted, dep)
}

func (s *Server) handleServiceAction(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	sv, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	action := chi.URLParam(r, "action")
	if sv.Status == "pending_cleanup" || sv.Status == "reconciling" || sv.Status == "deploying" {
		writeErr(w, http.StatusConflict, "service operation pending")
		return
	}
	if err := s.hub.ServiceAction(r.Context(), sv, action); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	nextStatus := sv.Status
	switch action {
	case "start", "restart":
		nextStatus = "running"
	case "stop":
		nextStatus = "stopped"
	}
	_ = s.store.UpdateServiceRuntime(r.Context(), sv.ID, nextStatus, sv.ContainerID, "")
	_ = s.hub.SyncNodeRoutes(r.Context(), sv.NodeID)
	s.audit(r, "service."+action, "service", sv.ID, map[string]any{"name": sv.Name, "status": nextStatus})
	writeJSON(w, http.StatusOK, map[string]string{"status": nextStatus})
}

func (s *Server) handleListServiceDeployments(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	sv, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if !s.auth.CanReadProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	list, err := s.store.ListDeployments(r.Context(), sv.ID, 30)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleListRecentDeployments(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListDeployments(r.Context(), "", 20)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleListServiceDomains(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	sv, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if !s.auth.CanReadProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	domains, err := s.store.ListDomainsByService(r.Context(), sv.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, domains)
}

func (s *Server) handleCreateDomain(w http.ResponseWriter, r *http.Request) {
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
	var req struct {
		store.Domain
		SkipDNSCheck bool `json:"skip_dns_check"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.Host = s.validateDomainBinding(w, r, sv.NodeID, req.Host, req.SkipDNSCheck)
	if req.Host == "" {
		return
	}
	req.ServiceID = sv.ID
	req.NodeID = sv.NodeID
	if err := s.store.CreateDomain(r.Context(), &req.Domain); err != nil {
		writeErr(w, http.StatusConflict, "domain already exists or invalid")
		return
	}
	_ = s.hub.SyncNodeRoutes(r.Context(), sv.NodeID)
	if req.Domain.HTTPSEnabled && s.monitor != nil {
		go func() {
			for _, delay := range []time.Duration{5 * time.Second, 15 * time.Second} {
				time.Sleep(delay)
				cCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				s.monitor.RefreshDomainCertificates(cCtx)
				cancel()
			}
		}()
	}
	s.audit(r, "domain.create", "domain", req.ID, map[string]any{"host": req.Host, "service_id": sv.ID, "skip_dns_check": req.SkipDNSCheck})
	writeJSON(w, http.StatusCreated, req.Domain)
}

func (s *Server) handleUpdateDomain(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	dom, err := s.store.GetDomainByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "domain not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	sv, err := s.store.GetServiceByID(r.Context(), dom.ServiceID)
	if err == nil && !s.auth.CanWriteProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}

	var req struct {
		TargetService   *string           `json:"target_service"`
		TargetPort      *int              `json:"target_port"`
		PathPrefix      *string           `json:"path_prefix"`
		HTTPSEnabled    *bool             `json:"https_enabled"`
		ForceHTTPS      *bool             `json:"force_https"`
		CustomHeaders   map[string]string `json:"custom_headers"`
		CustomCertPEM   *string           `json:"custom_cert_pem"`
		CustomKeyPEM    *string           `json:"custom_key_pem"`
		ClearCustomCert bool              `json:"clear_custom_cert"`
		BasicAuthUser   *string           `json:"basic_auth_user"`
		BasicAuthPass   *string           `json:"basic_auth_pass"`
		ClearBasicAuth  bool              `json:"clear_basic_auth"`
		IPAllowlist     *string           `json:"ip_allowlist"`
		IPDenylist      *string           `json:"ip_denylist"`
		RateLimitRPS    *int              `json:"rate_limit_rps"`
		RedirectURL     *string           `json:"redirect_url"`
		RedirectCode    *int              `json:"redirect_code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.TargetService != nil {
		dom.TargetService = strings.TrimSpace(*req.TargetService)
	}
	if req.TargetPort != nil && *req.TargetPort > 0 {
		dom.TargetPort = *req.TargetPort
	}
	if req.PathPrefix != nil {
		p := strings.TrimSpace(*req.PathPrefix)
		if p == "" {
			p = "/"
		}
		dom.PathPrefix = p
	}
	if req.HTTPSEnabled != nil {
		dom.HTTPSEnabled = *req.HTTPSEnabled
	}
	if req.ForceHTTPS != nil {
		dom.ForceHTTPS = *req.ForceHTTPS
	}
	if req.CustomHeaders != nil {
		dom.CustomHeaders = req.CustomHeaders
	}
	if req.ClearCustomCert {
		dom.CustomCertPEM = ""
		dom.CustomKeyPEM = ""
		dom.HasCustomCert = false
	} else {
		if req.CustomCertPEM != nil && strings.TrimSpace(*req.CustomCertPEM) != "" {
			dom.CustomCertPEM = strings.TrimSpace(*req.CustomCertPEM)
		}
		if req.CustomKeyPEM != nil && strings.TrimSpace(*req.CustomKeyPEM) != "" {
			dom.CustomKeyPEM = strings.TrimSpace(*req.CustomKeyPEM)
		}
	}

	var customCertExp int64
	var customCertStatus string
	if dom.CustomCertPEM != "" || dom.CustomKeyPEM != "" {
		if dom.CustomCertPEM == "" || dom.CustomKeyPEM == "" {
			writeErr(w, http.StatusBadRequest, "自定义证书必须同时提供 PEM 证书与私钥")
			return
		}
		pair, perr := tls.X509KeyPair([]byte(dom.CustomCertPEM), []byte(dom.CustomKeyPEM))
		if perr != nil {
			writeErr(w, http.StatusBadRequest, "证书与私钥不匹配或 PEM 格式无效: "+perr.Error())
			return
		}
		dom.HasCustomCert = true
		dom.HTTPSEnabled = true
		if len(pair.Certificate) > 0 {
			if leaf, xerr := x509.ParseCertificate(pair.Certificate[0]); xerr == nil {
				customCertExp = leaf.NotAfter.Unix()
				if time.Until(leaf.NotAfter) < 7*24*time.Hour {
					customCertStatus = "expiring"
				} else {
					customCertStatus = "active"
				}
			}
		}
	}

	if req.ClearBasicAuth {
		dom.BasicAuthUser = ""
		dom.BasicAuthPass = ""
		dom.HasBasicAuth = false
	} else {
		if req.BasicAuthUser != nil {
			dom.BasicAuthUser = strings.TrimSpace(*req.BasicAuthUser)
		}
		if req.BasicAuthPass != nil && *req.BasicAuthPass != "" {
			dom.BasicAuthPass = *req.BasicAuthPass
		}
		dom.HasBasicAuth = dom.BasicAuthUser != "" && dom.BasicAuthPass != ""
	}
	if req.IPAllowlist != nil {
		dom.IPAllowlist = strings.TrimSpace(*req.IPAllowlist)
	}
	if req.IPDenylist != nil {
		dom.IPDenylist = strings.TrimSpace(*req.IPDenylist)
	}
	if req.RateLimitRPS != nil && *req.RateLimitRPS >= 0 {
		dom.RateLimitRPS = *req.RateLimitRPS
	}
	if req.RedirectURL != nil {
		dom.RedirectURL = strings.TrimSpace(*req.RedirectURL)
	}
	if req.RedirectCode != nil {
		dom.RedirectCode = *req.RedirectCode
	}

	if err := s.store.UpdateDomain(r.Context(), dom); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if customCertStatus != "" {
		_ = s.store.UpdateDomainTLSWithError(r.Context(), dom.ID, customCertStatus, customCertExp, "")
		dom.TLSStatus = customCertStatus
		dom.TLSExpiresAt = customCertExp
		dom.TLSLastError = ""
	}
	_ = s.hub.SyncNodeRoutes(r.Context(), dom.NodeID)
	s.audit(r, "domain.update", "domain", dom.ID, map[string]any{
		"host":            dom.Host,
		"has_custom_cert": dom.HasCustomCert,
		"has_basic_auth":  dom.HasBasicAuth,
		"rate_limit_rps":  dom.RateLimitRPS,
		"redirect_url":    dom.RedirectURL,
	})
	writeJSON(w, http.StatusOK, dom)
}

func (s *Server) handleDeleteDomain(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	dom, err := s.store.GetDomainByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "domain not found")
		return
	}
	sv, err := s.store.GetServiceByID(r.Context(), dom.ServiceID)
	if err == nil && !s.auth.CanWriteProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	if err := s.store.DeleteDomain(r.Context(), dom.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.hub.SyncNodeRoutes(r.Context(), dom.NodeID)
	s.audit(r, "domain.delete", "domain", dom.ID, map[string]any{"host": dom.Host})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
