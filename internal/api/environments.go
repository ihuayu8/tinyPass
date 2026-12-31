package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/backup"
	"github.com/tinypass/tinypass/internal/docker"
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
		Name                string `json:"name"`
		SharedEnv           string `json:"shared_env"`
		CloneFromEnvID      string `json:"clone_from_env_id"`
		CloneServices       bool   `json:"clone_services"`
		ConfirmHostBinds    bool   `json:"confirm_host_binds"`
		ConfirmSharedConfig bool   `json:"confirm_shared_config"`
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
			req.SharedEnv = isolatedEnv(srcEnv.SharedEnv)
		}
	}

	type cloneSpec struct {
		sourceID string
		service  store.Service
	}
	var clonedServices []cloneSpec
	if srcEnv != nil && req.CloneServices {
		svcs, err := s.store.ListServicesByProject(r.Context(), projectID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		for _, sv := range svcs {
			if sv.EnvironmentID != srcEnv.ID {
				continue
			}

			for _, v := range sv.Volumes {
				if v.Type == "bind" && !req.ConfirmHostBinds {
					writeErr(w, http.StatusBadRequest, "host bind paths require explicit confirmation: "+sv.Name)
					return
				}
			}
			clone, err := isolateServiceClone(sv)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			if sv.Type == "compose" {
				if sv.SourceType == "git_compose" || strings.TrimSpace(sv.ComposeYAML) == "" {
					writeErr(w, http.StatusBadRequest, "Git Compose clone requires a reviewed raw Compose definition; import it explicitly in the target")
					return
				}
				clone.ComposeYAML, err = docker.CloneComposeYAML(sv.ComposeYAML, sv.ID, clone.ID, req.ConfirmHostBinds)
				if err != nil {
					writeErr(w, http.StatusBadRequest, "Compose "+sv.Name+": "+err.Error())
					return
				}
			}
			if req.ConfirmSharedConfig {
				clone.CustomLabels["tinypass.allow_shared_config"] = "true"
			}
			clonedServices = append(clonedServices, cloneSpec{sv.ID, clone})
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
	var cloneErrors []string
	if srcEnv != nil {
		if srcCMs, cmErr := s.store.ListConfigMaps(r.Context(), "environment", projectID, srcEnv.ID, ""); cmErr == nil {
			for _, srcCM := range srcCMs {
				dataCopy := make(map[string]string, len(srcCM.Data))
				for k := range srcCM.Data {
					dataCopy[k] = store.RequiredCloneValue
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
					Immutable:     false,
					Labels:        labelsCopy,
					CreatedBy:     u.Email,
				}
				if err := s.store.CreateConfigMap(r.Context(), clonedCM, "Cloned from environment "+srcEnv.Name); err == nil {
					cmIDMap[srcCM.ID] = clonedCM.ID
					clonedConfigMaps++
				} else {
					cloneErrors = append(cloneErrors, "configmap "+srcCM.Name+": "+err.Error())
				}
			}
		} else {
			cloneErrors = append(cloneErrors, "configmaps: "+cmErr.Error())
		}
	}

	clonedCount := 0
	if srcEnv != nil && req.CloneServices && len(cloneErrors) == 0 {
		for _, spec := range clonedServices {
			clone := spec.service
			clone.EnvironmentID = env.ID
			clone.CurrentDeploymentID = ""
			origRefs, rerr := s.store.ListServiceConfigRefs(r.Context(), spec.sourceID)
			if rerr != nil {
				cloneErrors = append(cloneErrors, "config refs for "+clone.Name+": "+rerr.Error())
				continue
			}
			available, err := s.store.ListAvailableConfigMapsForService(r.Context(), projectID, env.ID)
			if err != nil {
				cloneErrors = append(cloneErrors, err.Error())
				continue
			}
			ids := map[string]bool{}
			for _, cm := range available {
				ids[cm.ID] = true
			}
			refs := make([]store.ServiceConfigRef, 0, len(origRefs))
			valid := true
			for _, nr := range origRefs {
				nr.ID = ""
				nr.ServiceID = clone.ID
				nr.AppliedVersion = 0
				if mapped, ok := cmIDMap[nr.ConfigMapID]; ok {
					nr.ConfigMapID = mapped
					nr.PinnedVersion = 0
				}
				if !req.ConfirmSharedConfig && ids[nr.ConfigMapID] {
					cm, e := s.store.GetConfigMapByID(r.Context(), nr.ConfigMapID)
					if e != nil {
						valid = false
						break
					}
					if cm.Scope != "environment" {
						data := map[string]string{}
						for k := range cm.Data {
							data[k] = store.RequiredCloneValue
						}
						copyCM := &store.ConfigMap{Scope: "environment", ProjectID: projectID, EnvironmentID: env.ID, Name: cm.Name, Kind: cm.Kind, Data: data, CreatedBy: u.Email}
						if e = s.store.CreateConfigMap(r.Context(), copyCM, "Isolated clone of shared configuration"); e != nil {
							valid = false
							break
						}
						cmIDMap[cm.ID] = copyCM.ID
						nr.ConfigMapID = copyCM.ID
						nr.PinnedVersion = 0
						ids[copyCM.ID] = true
						clonedConfigMaps++
					}
				}
				if !ids[nr.ConfigMapID] {
					valid = false
					break
				}
				refs = append(refs, nr)
			}
			if !valid {
				cloneErrors = append(cloneErrors, "unavailable config reference for "+clone.Name)
				continue
			}
			if err = s.store.CreateService(r.Context(), &clone); err != nil {
				cloneErrors = append(cloneErrors, "service "+clone.Name+": "+err.Error())
				continue
			}
			if len(refs) > 0 {
				if err = s.store.ReplaceServiceConfigRefs(r.Context(), clone.ID, refs); err != nil {
					cloneErrors = append(cloneErrors, "config refs for "+clone.Name+": "+err.Error())
					_ = s.store.DeleteService(r.Context(), clone.ID)
					continue
				}
			}
			clonedCount++
		}
	}

	s.audit(r, "environment.create", "environment", env.ID, map[string]any{
		"project_id":              projectID,
		"name":                    env.Name,
		"clone_from":              req.CloneFromEnvID,
		"cloned_services":         clonedCount,
		"cloned_configmaps":       clonedConfigMaps,
		"shared_config_confirmed": req.ConfirmSharedConfig,
	})
	status := http.StatusCreated
	if len(cloneErrors) > 0 {
		status = http.StatusConflict
	}
	writeJSON(w, status, map[string]any{
		"clone_errors":      cloneErrors,
		"error":             strings.Join(cloneErrors, "; "),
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
		Name                  *string   `json:"name"`
		SharedEnv             *string   `json:"shared_env"`
		SharedServiceIDs      *[]string `json:"shared_service_ids"`
		ConfirmServiceSharing bool      `json:"confirm_service_sharing"`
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
	if req.SharedServiceIDs != nil {
		if len(*req.SharedServiceIDs) > 0 && !req.ConfirmServiceSharing {
			writeErr(w, http.StatusBadRequest, "explicit cross-environment sharing confirmation required")
			return
		}
		if err = s.store.ReplaceEnvironmentServiceShares(r.Context(), env, *req.SharedServiceIDs); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		env.SharedServiceIDs = *req.SharedServiceIDs
	}
	if err := s.store.UpdateEnvironment(r.Context(), env.ID, env.Name, env.SharedEnv); err != nil {
		writeErr(w, http.StatusConflict, "更新环境失败（名称可能重复）: "+err.Error())
		return
	}
	s.audit(r, "environment.update", "environment", env.ID, map[string]any{"project_id": projectID, "name": env.Name, "shared_service_ids": env.SharedServiceIDs})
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

// Literal data is not assumed safe across environments. Preserve whole dynamic references;
// require a fresh value for everything else, rather than silently copying production credentials.
func isolatedEnv(raw string) string {
	lines := strings.Split(raw, "\n")
	for i, line := range lines {
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(strings.TrimSpace(k), "#") {
			continue
		}
		v = strings.TrimSpace(v)
		if strings.HasPrefix(v, "${{") && strings.HasSuffix(v, "}}") && strings.Count(v, "${{") == 1 {
			continue
		}
		lines[i] = k + "=" + store.RequiredCloneValue
	}
	return strings.Join(lines, "\n")
}
func isolateServiceClone(sv store.Service) (store.Service, error) {
	clone := sv
	clone.ID = store.NewID()
	clone.Status = "idle"
	clone.ContainerID = ""
	clone.CurrentDeploymentID = ""
	clone.WebhookToken = ""
	clone.WebhookSecret = ""
	clone.AutoDeploy = false
	clone.Domains = nil
	clone.GitToken = ""
	clone.GitSSHKey = ""
	clone.GitSSHKeySet = false
	clone.RegistryID = ""
	clone.CustomLabels = map[string]string{}
	for k, v := range sv.CustomLabels {
		if !strings.HasPrefix(k, "tinypass.") {
			clone.CustomLabels[k] = v
		}
	}
	clone.CustomLabels["tinypass.isolated_clone"] = "true"
	clone.EnvVars = isolatedEnv(sv.EnvVars)
	clone.BuildArgs = isolatedEnv(sv.BuildArgs)
	clone.Volumes = append([]store.VolumeMount(nil), sv.Volumes...)
	for i := range clone.Volumes {
		if clone.Volumes[i].Type == "volume" {
			clone.Volumes[i].Source = fmt.Sprintf("tinypass-clone-%s-%d", strings.ToLower(clone.ID), i)
		}
	}
	clone.Ports = append([]store.PortMapping(nil), sv.Ports...)
	for i := range clone.Ports {
		clone.Ports[i].HostPort = 0
	}
	clone.FileMounts = append([]store.FileMount(nil), sv.FileMounts...)
	for i := range clone.FileMounts {
		clone.FileMounts[i].Content = store.RequiredCloneValue
	}
	if sv.Type == "database" {
		preset := clone
		preset.DBPassword = ""
		if err := backup.ApplyDatabasePreset(&preset, 0); err != nil {
			return clone, err
		}
		clone.DBPassword = preset.DBPassword
		clone.EnvVars = preset.EnvVars
		clone.ZeroDowntime = false
		clone.Replicas = 1
		if len(clone.Volumes) == 0 {
			clone.Volumes = preset.Volumes
		}
	}
	return clone, nil
}
