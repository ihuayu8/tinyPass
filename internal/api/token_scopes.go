package api

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/go-chi/chi/v5"
	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/store"
	"net/http"
)

func (s *Server) createTokenPolicy(ctx context.Context, u *store.User, mode, serviceID string, permissions []string, confirm bool) (string, error) {
	if mode == "full" {
		if serviceID != "" || len(permissions) != 0 || confirm {
			return "", errors.New("full token cannot include scoped fields")
		}
		return "full", nil
	}
	if mode != "" && mode != "scoped" {
		return "", errors.New("unknown token scope")
	}
	p := auth.TokenScope{Permissions: permissions, RequireConfirmation: confirm}
	if len(permissions) == 0 {
		p.Permissions = []string{"inspect"}
	}
	if serviceID != "" {
		sv, err := s.store.GetServiceByID(ctx, serviceID)
		if err != nil || !s.auth.CanReadProject(ctx, u, sv.ProjectID) {
			return "", errors.New("service not found or inaccessible")
		}
		p.ServiceID = sv.ID
		p.ProjectID = sv.ProjectID
		p.EnvironmentID = sv.EnvironmentID
		for _, perm := range p.Permissions {
			if perm != "inspect" && perm != "logs" && !s.auth.CanWriteProject(ctx, u, sv.ProjectID) {
				return "", errors.New("developer role required for privileged token permissions")
			}
		}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	if _, err := auth.ParseTokenScope(string(raw)); err != nil {
		return "", err
	}
	return string(raw), nil
}

// A least-privilege status endpoint: deliberately excludes runtime configuration,
// credential values, log paths, and arbitrary error strings.
func (s *Server) handleScopedServiceStatus(w http.ResponseWriter, r *http.Request) {
	sv, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if !s.auth.CanReadProject(r.Context(), auth.UserFromContext(r.Context()), sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	deps, err := s.store.ListDeployments(r.Context(), sv.ID, 10)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "cannot load deployment history")
		return
	}
	rows := make([]map[string]any, 0, len(deps))
	for _, dep := range deps {
		rows = append(rows, map[string]any{"id": dep.ID, "status": dep.Status, "commit_sha": dep.CommitSHA, "image_tag": dep.ImageTag, "started_at": dep.StartedAt, "finished_at": dep.FinishedAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": sv.ID, "project_id": sv.ProjectID, "environment_id": sv.EnvironmentID, "name": sv.Name, "status": sv.Status, "replicas": sv.Replicas, "current_deployment_id": sv.CurrentDeploymentID, "deployments": rows})
}

// Configuration is intentionally separate from status. Do not return Git/webhook
// credentials that independently grant actions outside a token's declared scope.
func (s *Server) handleScopedServiceConfiguration(w http.ResponseWriter, r *http.Request) {
	sv, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if !s.auth.CanWriteProject(r.Context(), auth.UserFromContext(r.Context()), sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "developer permission required")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.audit(r, "service.configuration.read", "service", sv.ID, map[string]any{"name": sv.Name})
	writeJSON(w, http.StatusOK, map[string]any{"id": sv.ID, "env_vars": sv.EnvVars, "db_user": sv.DBUser, "db_password": sv.DBPassword, "file_mounts": sv.FileMounts})
}
