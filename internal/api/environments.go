package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/store"
)

func (s *Server) resolveProjectEnvironment(ctx context.Context, projectID, envID string) (*store.Environment, error) {
	envID = strings.TrimSpace(envID)
	if envID != "" {
		env, err := s.store.GetEnvironmentByID(ctx, envID)
		if err != nil {
			return nil, err
		}
		if env.ProjectID != projectID {
			return nil, store.ErrNotFound
		}
		return env, nil
	}
	return s.store.GetDefaultEnvironment(ctx, projectID)
}

func (s *Server) handleListEnvironments(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	projectID := chi.URLParam(r, "id")
	if !s.auth.CanReadProject(r.Context(), u, projectID) {
		writeErr(w, http.StatusForbidden, "no access to this project")
		return
	}
	envs, err := s.store.ListEnvironments(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if envs == nil {
		envs = []store.Environment{}
	}
	writeJSON(w, http.StatusOK, envs)
}

func (s *Server) handleCreateEnvironment(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	projectID := chi.URLParam(r, "id")
	if !s.auth.CanWriteProject(r.Context(), u, projectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	var req struct {
		Name           string `json:"name"`
		SharedEnv      string `json:"shared_env"`
		CloneFromEnvID string `json:"clone_from_env_id"`
		CloneServices  bool   `json:"clone_services"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeErr(w, http.StatusBadRequest, "environment name is required")
		return
	}

	var srcEnv *store.Environment
	if strings.TrimSpace(req.CloneFromEnvID) != "" {
		loaded, err := s.store.GetEnvironmentByID(r.Context(), strings.TrimSpace(req.CloneFromEnvID))
		if err != nil || loaded.ProjectID != projectID {
			writeErr(w, http.StatusBadRequest, "源环境不存在或不属于当前项目")
			return
		}
		srcEnv = loaded
		if strings.TrimSpace(req.SharedEnv) == "" {
			req.SharedEnv = srcEnv.SharedEnv
		}
	}

	env := &store.Environment{
		ProjectID: projectID,
		Name:      req.Name,
		SharedEnv: req.SharedEnv,
	}
	if err := s.store.CreateEnvironment(r.Context(), env); err != nil {
		writeErr(w, http.StatusConflict, "环境名称已存在或创建失败: "+err.Error())
		return
	}

	clonedConfigMaps := 0
	cmIDMap := map[string]string{}
	if srcEnv != nil {
		if srcCMs, cmErr := s.store.ListConfigMaps(r.Context(), "environment", projectID, srcEnv.ID, ""); cmErr == nil {
			for _, srcCM := range srcCMs {
				dataCopy := make(map[string]string, len(srcCM.Data))
				for k, v := range srcCM.Data {
					dataCopy[k] = v
				}
				labelsCopy := make(map[string]string, len(srcCM.Labels))
				for k, v := range srcCM.Labels {
					labelsCopy[k] = v
				}
				clonedCM := &store.ConfigMap{
					Scope:         "environment",
					ProjectID:     projectID,
					EnvironmentID: env.ID,
					Name:          srcCM.Name,
					Kind:          srcCM.Kind,
					Description:   srcCM.Description,
					Data:          dataCopy,
					Immutable:     srcCM.Immutable,
					Labels:        labelsCopy,
					CreatedBy:     u.Email,
				}
				if err := s.store.CreateConfigMap(r.Context(), clonedCM, "Cloned from environment "+srcEnv.Name); err == nil {
					cmIDMap[srcCM.ID] = clonedCM.ID
					clonedConfigMaps++
				}
			}
		}
	}

	clonedCount := 0
	if srcEnv != nil && req.CloneServices {
		svcs, err := s.store.ListServicesByProject(r.Context(), projectID)
		if err == nil {
			for _, sv := range svcs {
				if sv.EnvironmentID != srcEnv.ID {
					continue
				}
				clone := sv
				clone.ID = store.NewID()
				clone.EnvironmentID = env.ID
				clone.Status = "idle"
				clone.ContainerID = ""
				clone.CurrentDeploymentID = ""
				clone.WebhookToken = ""
				clone.Domains = nil
				if err := s.store.CreateService(r.Context(), &clone); err == nil {
					clonedCount++
					if origRefs, rerr := s.store.ListServiceConfigRefs(r.Context(), sv.ID); rerr == nil && len(origRefs) > 0 {
						clonedRefs := make([]store.ServiceConfigRef, 0, len(origRefs))
						for _, ref := range origRefs {
							nr := ref
							nr.ID = ""
							nr.ServiceID = clone.ID
							nr.AppliedVersion = 0
							if mappedCMID, ok := cmIDMap[ref.ConfigMapID]; ok {
								nr.ConfigMapID = mappedCMID
								nr.PinnedVersion = 0
							}
							clonedRefs = append(clonedRefs, nr)
						}
						_ = s.store.ReplaceServiceConfigRefs(r.Context(), clone.ID, clonedRefs)
					}
				}
			}
		}
	}

	s.audit(r, "environment.create", "environment", env.ID, map[string]any{
		"project_id":        projectID,
		"name":              env.Name,
		"clone_from":        req.CloneFromEnvID,
		"cloned_services":   clonedCount,
		"cloned_configmaps": clonedConfigMaps,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"environment":       env,
		"cloned_services":   clonedCount,
		"cloned_configmaps": clonedConfigMaps,
	})
}

func (s *Server) handleUpdateEnvironment(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	projectID := chi.URLParam(r, "id")
	envID := chi.URLParam(r, "envId")
	if !s.auth.CanWriteProject(r.Context(), u, projectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	env, err := s.store.GetEnvironmentByID(r.Context(), envID)
	if errors.Is(err, store.ErrNotFound) || (env != nil && env.ProjectID != projectID) {
		writeErr(w, http.StatusNotFound, "environment not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	var req struct {
		Name      *string `json:"name"`
		SharedEnv *string `json:"shared_env"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		env.Name = strings.TrimSpace(*req.Name)
	}
	if req.SharedEnv != nil {
		env.SharedEnv = *req.SharedEnv
	}
	if err := s.store.UpdateEnvironment(r.Context(), env.ID, env.Name, env.SharedEnv); err != nil {
		writeErr(w, http.StatusConflict, "更新环境失败（名称可能重复）: "+err.Error())
		return
	}
	s.audit(r, "environment.update", "environment", env.ID, map[string]any{"project_id": projectID, "name": env.Name})
	writeJSON(w, http.StatusOK, env)
}

func (s *Server) handleDeleteEnvironment(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	projectID := chi.URLParam(r, "id")
	envID := chi.URLParam(r, "envId")
	if !s.auth.CanWriteProject(r.Context(), u, projectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	envs, err := s.store.ListEnvironments(r.Context(), projectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(envs) <= 1 {
		writeErr(w, http.StatusBadRequest, "项目至少需要保留一个环境")
		return
	}
	var target *store.Environment
	for i := range envs {
		if envs[i].ID == envID {
			cp := envs[i]
			target = &cp
			break
		}
	}
	if target == nil {
		writeErr(w, http.StatusNotFound, "environment not found")
		return
	}

	svcs, _ := s.store.ListServicesByProject(r.Context(), projectID)
	activeCount := 0
	for _, sv := range svcs {
		if sv.EnvironmentID == envID {
			activeCount++
		}
	}
	if activeCount > 0 {
		writeErr(w, http.StatusConflict, fmt.Sprintf("该环境下仍有 %d 个服务，请先迁移或删除后再移除环境", activeCount))
		return
	}

	if err := s.store.DeleteEnvironment(r.Context(), envID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "environment.delete", "environment", envID, map[string]any{"project_id": projectID, "name": target.Name})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
