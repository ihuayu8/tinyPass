package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/sshboot"
	"github.com/tinypass/tinypass/internal/store"
)

// ---- Swarm Tasks & Instant Scaling ----

func (s *Server) handleListServiceTasks(w http.ResponseWriter, r *http.Request) {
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
	tasks, err := s.hub.ListServiceTasks(r.Context(), sv)
	if err != nil {
		// Return empty tasks gracefully when service hasn't been deployed to Swarm yet
		tasks = []docker.SwarmTask{}
	}
	if tasks == nil {
		tasks = []docker.SwarmTask{}
	}
	s.populateTaskDetails(sv, tasks)

	writeJSON(w, http.StatusOK, map[string]any{
		"swarm_service_name":   docker.ContainerNameForService(sv),
		"internal_dns_aliases": docker.InternalDNSAliasesForService(sv),
		"replicas":             sv.Replicas,
		"tasks":                tasks,
		"task_logs_supported":  s.hub.SupportsTaskLogs(sv.NodeID),
	})
}

func (s *Server) populateTaskDetails(svc *store.Service, tasks []docker.SwarmTask) {
	if len(tasks) == 0 {
		return
	}
	names := make(map[string]string)
	if sw := s.getCachedSwarmInfo(svc.NodeID); sw != nil {
		for _, node := range sw.SwarmNodes {
			names[node.ID] = node.Hostname
		}
	}
	for _, member := range s.hub.ListSwarmMembers(svc.NodeID) {
		if names[member.SwarmNodeID] == "" {
			names[member.SwarmNodeID] = member.Hostname
		}
	}
	for i := range tasks {
		t := &tasks[i]
		if svc.Type == "compose" {
			t.NodeName = svc.NodeName
		} else if name := names[t.NodeID]; name != "" && t.NodeID != "" {
			t.NodeName = name
		}
		if ts := s.monitor.ContainerStartTime(t.ContainerID); ts != "" {
			t.StartedAt = ts
		}
	}
}

func (s *Server) handleScaleService(w http.ResponseWriter, r *http.Request) {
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
	if sv.Type == "compose" {
		writeErr(w, http.StatusBadRequest, "replica scaling applies to Docker Swarm services")
		return
	}
	if sv.SwarmConfig.EffectiveMode() == "global" {
		writeErr(w, http.StatusBadRequest, "global-mode Swarm services automatically run one task per matching node and cannot be scaled manually")
		return
	}
	var req struct {
		Replicas int `json:"replicas"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Replicas < 0 || req.Replicas > 50 {
		writeErr(w, http.StatusBadRequest, "replicas must be between 0 and 50")
		return
	}
	if sv.Status == "pending_cleanup" || sv.Status == "reconciling" || sv.Status == "deploying" {
		writeErr(w, http.StatusConflict, "service operation pending")
		return
	}
	if (sv.Type == "database" || len(sv.Volumes) > 0) && req.Replicas > 1 {
		writeErr(w, http.StatusConflict, "stateful services must use a single writer unless migrated to a supported shared storage design")
		return
	}
	sv.Replicas = req.Replicas
	if err := s.store.UpdateService(r.Context(), sv); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.hub.ServiceAction(r.Context(), sv, "scale"); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	nextStatus := "running"
	if req.Replicas == 0 {
		nextStatus = "stopped"
	}
	_ = s.store.UpdateServiceRuntime(r.Context(), sv.ID, nextStatus, sv.ContainerID, "")
	s.audit(r, "service.scale", "service", sv.ID, map[string]any{"name": sv.Name, "replicas": req.Replicas})
	writeJSON(w, http.StatusOK, map[string]any{"replicas": req.Replicas, "status": nextStatus})
}

// ---- One-Click Rollback ----

func (s *Server) handleRollbackService(w http.ResponseWriter, r *http.Request) {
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

	var req struct {
		DeploymentID string `json:"deployment_id"`
		Preview      bool   `json:"preview"`
	}
	_ = decodeJSON(r, &req)

	var target *store.Deployment
	if req.DeploymentID != "" {
		d, derr := s.store.GetDeploymentByID(r.Context(), req.DeploymentID)
		if derr != nil || d.ServiceID != sv.ID || d.ImageTag == "" || d.Status != "success" {
			writeErr(w, http.StatusBadRequest, "invalid rollback target deployment")
			return
		}
		target = d
	} else {
		d, derr := s.store.FindPreviousSuccessfulDeployment(r.Context(), sv.ID, sv.CurrentDeploymentID)
		if derr != nil {
			writeErr(w, http.StatusBadRequest, "no previous successful deployment image available for rollback")
			return
		}
		target = d
	}

	if req.Preview {
		preview, err := s.queue.PreviewRollback(r.Context(), sv, target.ID)
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, preview)
		return
	}
	dep, err := s.queue.EnqueueReleaseRollback(r.Context(), sv, target.ID, u.Email)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	s.audit(r, "service.rollback", "service", sv.ID, map[string]any{"name": sv.Name, "target_deployment": target.ID, "image_tag": target.ImageTag})
	writeJSON(w, http.StatusAccepted, dep)
}

// ---- Cancel Queued / Running Deployment ----

func (s *Server) handleCancelDeployment(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	depID := chi.URLParam(r, "id")
	dep, err := s.store.GetDeploymentByID(r.Context(), depID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "deployment not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if sv, serr := s.store.GetServiceByID(r.Context(), dep.ServiceID); serr == nil && sv != nil {
		if !s.auth.CanWriteProject(r.Context(), u, sv.ProjectID) {
			writeErr(w, http.StatusForbidden, "write permission required")
			return
		}
	}
	if err := s.queue.Cancel(r.Context(), depID); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	s.audit(r, "deployment.cancel", "deployment", depID, map[string]any{"service_id": dep.ServiceID, "service_name": dep.ServiceName})
	writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
}

func verifyWebhookSignature(secret string, body []byte, r *http.Request) bool {
	if secret == "" {
		return true
	}
	// GitLab X-Gitlab-Token direct shared secret comparison
	if glTok := strings.TrimSpace(r.Header.Get("X-Gitlab-Token")); glTok != "" {
		return subtle.ConstantTimeCompare([]byte(glTok), []byte(secret)) == 1
	}
	// GitHub / Gitea / CNB HMAC-SHA256 signature header
	sigHeader := strings.TrimSpace(r.Header.Get("X-Hub-Signature-256"))
	if sigHeader == "" {
		sigHeader = strings.TrimSpace(r.Header.Get("X-Gitea-Signature"))
	}
	if sigHeader == "" {
		return false
	}
	sigHex := strings.TrimPrefix(sigHeader, "sha256=")
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	return subtle.ConstantTimeCompare([]byte(strings.ToLower(sigHex)), []byte(expected)) == 1
}

// ---- Git Webhook Auto-Deploy ----

func (s *Server) handleRegenerateWebhook(w http.ResponseWriter, r *http.Request) {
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
	tok, err := s.store.EnsureWebhookToken(r.Context(), sv.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "service.webhook.rotate", "service", sv.ID, map[string]any{"name": sv.Name})
	writeJSON(w, http.StatusOK, map[string]string{"webhook_token": tok})
}

func (s *Server) handleGitWebhook(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	sv, err := s.store.GetServiceByWebhookToken(r.Context(), token)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "invalid webhook token")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !sv.AutoDeploy {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored", "reason": "auto_deploy disabled"})
		return
	}

	// Inspect GitHub / GitLab / Gitea push payload for signature and branch match if present
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1024*1024))
	if sv.WebhookSecret != "" && !verifyWebhookSignature(sv.WebhookSecret, body, r) {
		writeErr(w, http.StatusUnauthorized, "invalid webhook signature")
		return
	}
	if len(body) > 0 {
		var payload struct {
			Ref string `json:"ref"`
		}
		if json.Unmarshal(body, &payload) == nil && payload.Ref != "" && sv.GitBranch != "" {
			branch := strings.TrimPrefix(payload.Ref, "refs/heads/")
			if branch != sv.GitBranch {
				writeJSON(w, http.StatusOK, map[string]string{
					"status": "ignored",
					"reason": fmt.Sprintf("push to branch %q did not match configured branch %q", branch, sv.GitBranch),
				})
				return
			}
		}
	}

	dep, err := s.queue.Enqueue(r.Context(), sv, "webhook", "git-webhook")
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	s.auditEvent(r, store.AuditLog{
		UserID: "webhook", UserEmail: "git-webhook", UserName: "Git Webhook",
		Action: "service.webhook.deploy", ResourceType: "service", ResourceID: sv.ID, ResourceName: sv.Name,
		Status: "success", Source: "webhook",
	}, map[string]any{"name": sv.Name, "deployment_id": dep.ID, "branch": sv.GitBranch})
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "queued", "deployment_id": dep.ID})
}

// ---- Private Container Registries ----

func (s *Server) handleListRegistries(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListRegistries(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateRegistry(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	if !auth.IsAdmin(u) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req store.Registry
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.ServerURL = strings.TrimSpace(req.ServerURL)
	req.Username = strings.TrimSpace(req.Username)
	req.Password = strings.Trim(req.Password, "\r\n")
	if req.Name == "" || req.ServerURL == "" {
		writeErr(w, http.StatusBadRequest, "name and server_url are required")
		return
	}
	req.CreatedBy = u.ID
	if err := s.store.CreateRegistry(r.Context(), &req); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	req.Password = ""
	s.audit(r, "registry.create", "registry", req.ID, map[string]any{"name": req.Name, "server_url": req.ServerURL})
	writeJSON(w, http.StatusCreated, req)
}

func (s *Server) handleDeleteRegistry(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	id := chi.URLParam(r, "id")
	reg, _ := s.store.GetRegistryByID(r.Context(), id)
	if err := s.store.DeleteRegistry(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	var detail map[string]any
	if reg != nil {
		detail = map[string]any{"name": reg.Name, "server_url": reg.ServerURL}
	}
	s.audit(r, "registry.delete", "registry", id, detail)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// ---- Web Terminal (WebSocket <-> Docker PTY Exec, Local & Remote Agent) ----

func (s *Server) handleServiceTerminalWS(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	sv, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "developer permission required for interactive terminal")
		return
	}

	shell := r.URL.Query().Get("shell")
	subService := r.URL.Query().Get("sub_service")

	wsConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer wsConn.Close(websocket.StatusNormalClosure, "")

	bridge, err := s.hub.OpenTerminal(r.Context(), sv, subService, shell)
	if err != nil {
		_ = wsConn.Write(r.Context(), websocket.MessageText, []byte("\r\n\x1b[31m[tinyPass] Failed to attach container terminal: "+err.Error()+"\x1b[0m\r\n"))
		return
	}
	defer bridge.Close()

	s.audit(r, "service.terminal.open", "service", sv.ID, map[string]any{"name": sv.Name, "shell": shell, "node_id": sv.NodeID})

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Container stdout -> Browser xterm.js
	go func() {
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case <-bridge.Done():
				_ = wsConn.Write(ctx, websocket.MessageText, []byte("\r\n\x1b[33m[tinyPass] Terminal session closed.\x1b[0m\r\n"))
				return
			case chunk := <-bridge.Output():
				if err := wsConn.Write(ctx, websocket.MessageBinary, chunk); err != nil {
					return
				}
			}
		}
	}()

	// Browser xterm.js -> Container stdin / resize JSON control frame
	for {
		msgType, data, err := wsConn.Read(ctx)
		if err != nil {
			return
		}
		if msgType == websocket.MessageText && len(data) > 0 && data[0] == '{' {
			var ctrl struct {
				Type string `json:"type"`
				Rows int    `json:"rows"`
				Cols int    `json:"cols"`
				Data string `json:"data"`
			}
			if json.Unmarshal(data, &ctrl) == nil {
				switch ctrl.Type {
				case "resize":
					_ = bridge.Resize(ctx, ctrl.Rows, ctrl.Cols)
					continue
				case "input":
					if err := bridge.WriteInput([]byte(ctrl.Data)); err != nil {
						return
					}
					continue
				}
			}
		}
		if err := bridge.WriteInput(data); err != nil {
			return
		}
	}
}

// ---- SSH One-Click Remote Agent Bootstrap ----

func (s *Server) handleSSHBootstrapNode(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req struct {
		Name       string   `json:"name"`
		Host       string   `json:"host"`
		Port       int      `json:"port"`
		Username   string   `json:"username"`
		Password   string   `json:"password"`
		PrivateKey string   `json:"private_key"`
		Image      string   `json:"image"`
		Labels     []string `json:"labels"`
		SwarmMode  string   `json:"swarm_mode"` // public | private | none | ""
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Host = strings.TrimSpace(req.Host)
	if req.Name == "" || req.Host == "" {
		writeErr(w, http.StatusBadRequest, "name and host are required")
		return
	}

	plainToken, err := crypto.RandomToken(24)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	serverURL := s.cfg.PublicURL
	if serverURL == "" {
		scheme := "http"
		if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
			scheme = "https"
		}
		serverURL = fmt.Sprintf("%s://%s", scheme, r.Host)
	}

	node := &store.Node{
		Name:      req.Name,
		Mode:      "remote",
		HostIP:    req.Host,
		TokenHash: crypto.HashToken(plainToken),
		Labels:    req.Labels,
		Status:    "offline",
	}
	if err := s.store.CreateNode(r.Context(), node); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	sshCtx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()

	agentImg := strings.TrimSpace(req.Image)
	if agentImg == "" {
		agentImg = s.cfg.AgentImage
	}

	swarmMode := normalizeSwarmNetworkMode(req.SwarmMode)
	res, err := sshboot.InstallAgent(sshCtx, sshboot.Request{
		Host:       req.Host,
		Port:       req.Port,
		Username:   req.Username,
		Password:   req.Password,
		PrivateKey: req.PrivateKey,
		Image:      agentImg,
		SwarmMode:  swarmMode,
		ServerURL:  serverURL,
		NodeToken:  plainToken,
	})
	if err != nil {
		// Clean up failed node registration so user can retry cleanly
		_ = s.store.DeleteNode(r.Context(), node.ID)
		transcript := ""
		if res != nil {
			transcript = res.Output
		}
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":  err.Error(),
			"output": transcript,
		})
		return
	}
	if swarmMode != "" {
		_ = s.store.SetSetting(r.Context(), "node_swarm_mode:"+node.ID, swarmMode)
	}

	s.audit(r, "node.ssh_bootstrap", "node", node.ID, map[string]any{"name": node.Name, "host": req.Host, "swarm_mode": swarmMode})
	writeJSON(w, http.StatusCreated, map[string]any{
		"node":   s.nodeView(*node),
		"output": res.Output,
	})
}
