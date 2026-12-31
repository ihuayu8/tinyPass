package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

const secretMaskPlaceholder = "••••••••"

var configMapNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

func validateConfigMapName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("配置名称不能为空")
	}
	if !configMapNameRe.MatchString(name) {
		return errors.New("配置名称仅允许字母、数字、点(.)、下划线(_)和短横线(-)，需以字母或数字开头且不超过 64 位")
	}
	return nil
}

func validateConfigMapData(data map[string]string) error {
	for k, v := range data {
		if k == "" || strings.TrimSpace(k) != k {
			return fmt.Errorf("配置项 Key %q 不能为空或包含首尾空白", k)
		}
		if len(k) > 255 {
			return fmt.Errorf("配置项 Key %q 长度不能超过 255 个字符", k)
		}
		if k == "." || k == ".." || strings.ContainsAny(k, "/\\\x00") || strings.Contains(k, "..") {
			return fmt.Errorf("配置项 Key %q 包含非法路径字符", k)
		}
		if len(v) > docker.MaxSwarmConfigBytes {
			return fmt.Errorf("配置项 %q 大小 (%d bytes) 超过 Docker Swarm 500KB 单文件上限", k, len(v))
		}
	}
	return nil
}

func validateConfigMapMountPath(p string) error {
	p = strings.TrimSpace(p)
	if p == "" {
		return errors.New("文件挂载路径不能为空")
	}
	if !strings.HasPrefix(p, "/") {
		return fmt.Errorf("挂载路径 %q 必须为绝对路径（以 / 开头）", p)
	}
	if strings.Contains(p, "..") || strings.ContainsAny(p, "\\\x00") {
		return fmt.Errorf("挂载路径 %q 包含非法字符", p)
	}
	return nil
}

func maskConfigMapData(data map[string]string, isSecret, reveal bool) map[string]string {
	out := make(map[string]string, len(data))
	for k, v := range data {
		if isSecret && !reveal {
			out[k] = secretMaskPlaceholder
		} else {
			out[k] = v
		}
	}
	return out
}

func maskConfigMapForAPI(cm store.ConfigMap, reveal bool) store.ConfigMap {
	cp := cm
	cp.Data = maskConfigMapData(cm.Data, cm.Kind == "secret", reveal)
	if cp.Labels == nil {
		cp.Labels = map[string]string{}
	}
	if cp.Keys == nil {
		cp.Keys = []string{}
	}
	return cp
}

func mergeSecretConfigMapData(existing, incoming map[string]string) map[string]string {
	out := make(map[string]string, len(incoming))
	for k, v := range incoming {
		if v == secretMaskPlaceholder {
			if oldVal, ok := existing[k]; ok {
				out[k] = oldVal
				continue
			}
		}
		out[k] = v
	}
	return out
}

func (s *Server) canReadConfigMap(ctx context.Context, u *store.User, cm *store.ConfigMap) bool {
	if u == nil || cm == nil {
		return false
	}
	if cm.Scope == "global" {
		return true
	}
	return s.auth.CanReadProject(ctx, u, cm.ProjectID)
}

func (s *Server) canWriteConfigMap(ctx context.Context, u *store.User, scope, projectID string) bool {
	if u == nil {
		return false
	}
	if scope == "global" {
		return auth.IsAdmin(u)
	}
	return s.auth.CanWriteProject(ctx, u, projectID)
}

func (s *Server) isConfigMapVisibleToService(cm *store.ConfigMap, svc *store.Service) bool {
	if cm == nil || svc == nil {
		return false
	}
	switch cm.Scope {
	case "global":
		return true
	case "project":
		return cm.ProjectID == svc.ProjectID
	case "environment":
		return cm.ProjectID == svc.ProjectID && cm.EnvironmentID == svc.EnvironmentID
	default:
		return false
	}
}

func (s *Server) triggerAutoReloadForConfigMap(ctx context.Context, u *store.User, cm *store.ConfigMap) []string {
	if s.queue == nil || cm == nil {
		return nil
	}
	refs, err := s.store.ListConfigMapReferences(ctx, cm.ID)
	if err != nil || len(refs) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	var reloaded []string
	for _, ref := range refs {
		if !ref.AutoReload || ref.PinnedVersion > 0 || seen[ref.ServiceID] {
			continue
		}
		seen[ref.ServiceID] = true
		sv, err := s.store.GetServiceByID(ctx, ref.ServiceID)
		if err != nil || sv == nil {
			continue
		}
		if !s.auth.CanWriteProject(ctx, u, sv.ProjectID) {
			continue
		}
		if _, err := s.queue.Enqueue(ctx, sv, "configmap", u.Email); err == nil {
			reloaded = append(reloaded, sv.Name)
		}
	}
	return reloaded
}

func (s *Server) handleListConfigMaps(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	q := r.URL.Query()
	serviceID := strings.TrimSpace(q.Get("service_id"))
	scope := strings.ToLower(strings.TrimSpace(q.Get("scope")))
	projectID := strings.TrimSpace(q.Get("project_id"))
	envID := strings.TrimSpace(q.Get("environment_id"))
	kind := strings.ToLower(strings.TrimSpace(q.Get("kind")))

	var list []store.ConfigMap
	var err error

	if serviceID != "" {
		sv, serr := s.store.GetServiceByID(r.Context(), serviceID)
		if errors.Is(serr, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "service not found")
			return
		}
		if serr != nil {
			writeErr(w, http.StatusInternalServerError, serr.Error())
			return
		}
		if !s.auth.CanReadProject(r.Context(), u, sv.ProjectID) {
			writeErr(w, http.StatusForbidden, "no access to this service")
			return
		}
		list, err = s.store.ListAvailableConfigMapsForService(r.Context(), sv.ProjectID, sv.EnvironmentID)
	} else {
		if projectID != "" && !s.auth.CanReadProject(r.Context(), u, projectID) {
			writeErr(w, http.StatusForbidden, "no access to this project")
			return
		}
		list, err = s.store.ListConfigMaps(r.Context(), scope, projectID, envID, kind)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	out := make([]store.ConfigMap, 0, len(list))
	for _, cm := range list {
		if kind != "" && cm.Kind != kind {
			continue
		}
		if !s.canReadConfigMap(r.Context(), u, &cm) {
			continue
		}
		out = append(out, maskConfigMapForAPI(cm, false))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateConfigMap(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	var req struct {
		Scope         string            `json:"scope"`
		ProjectID     string            `json:"project_id"`
		EnvironmentID string            `json:"environment_id"`
		Name          string            `json:"name"`
		Kind          string            `json:"kind"`
		Description   string            `json:"description"`
		Data          map[string]string `json:"data"`
		Immutable     bool              `json:"immutable"`
		Labels        map[string]string `json:"labels"`
		ChangeNote    string            `json:"change_note"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}

	scope := strings.ToLower(strings.TrimSpace(req.Scope))
	if scope == "" {
		if strings.TrimSpace(req.EnvironmentID) != "" {
			scope = "environment"
		} else if strings.TrimSpace(req.ProjectID) != "" {
			scope = "project"
		} else {
			scope = "global"
		}
	}
	if scope != "global" && scope != "project" && scope != "environment" {
		writeErr(w, http.StatusBadRequest, "scope must be global, project, or environment")
		return
	}

	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = "config"
	}
	if kind != "config" && kind != "secret" {
		writeErr(w, http.StatusBadRequest, "kind must be config or secret")
		return
	}

	if err := validateConfigMapName(req.Name); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Data == nil {
		req.Data = map[string]string{}
	}
	if err := validateConfigMapData(req.Data); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	projectID := strings.TrimSpace(req.ProjectID)
	envID := strings.TrimSpace(req.EnvironmentID)
	switch scope {
	case "global":
		if !auth.IsAdmin(u) {
			writeErr(w, http.StatusForbidden, "仅管理员可创建全局配置")
			return
		}
		projectID = ""
		envID = ""
	case "project":
		if projectID == "" {
			writeErr(w, http.StatusBadRequest, "项目级配置必须指定 project_id")
			return
		}
		if !s.auth.CanWriteProject(r.Context(), u, projectID) {
			writeErr(w, http.StatusForbidden, "write permission required")
			return
		}
		if _, err := s.store.GetProjectByID(r.Context(), projectID); err != nil {
			writeErr(w, http.StatusNotFound, "project not found")
			return
		}
		envID = ""
	case "environment":
		if projectID == "" || envID == "" {
			writeErr(w, http.StatusBadRequest, "环境级配置必须指定 project_id 和 environment_id")
			return
		}
		if !s.auth.CanWriteProject(r.Context(), u, projectID) {
			writeErr(w, http.StatusForbidden, "write permission required")
			return
		}
		env, err := s.store.GetEnvironmentByID(r.Context(), envID)
		if err != nil || env.ProjectID != projectID {
			writeErr(w, http.StatusBadRequest, "目标环境不存在或不属于当前项目")
			return
		}
	}

	cm := &store.ConfigMap{
		Scope:         scope,
		ProjectID:     projectID,
		EnvironmentID: envID,
		Name:          strings.TrimSpace(req.Name),
		Kind:          kind,
		Description:   strings.TrimSpace(req.Description),
		Data:          req.Data,
		Immutable:     req.Immutable,
		Labels:        req.Labels,
		CreatedBy:     u.Email,
	}
	if err := s.store.CreateConfigMap(r.Context(), cm, strings.TrimSpace(req.ChangeNote)); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			writeErr(w, http.StatusConflict, fmt.Sprintf("同一作用域下已存在名为 %q 的配置", cm.Name))
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	loaded, err := s.store.GetConfigMapByID(r.Context(), cm.ID)
	if err != nil {
		loaded = cm
	}
	s.audit(r, "configmap.create", "configmap", cm.ID, map[string]any{
		"name":           cm.Name,
		"kind":           cm.Kind,
		"scope":          cm.Scope,
		"project_id":     cm.ProjectID,
		"environment_id": cm.EnvironmentID,
		"keys":           cm.Keys,
	})
	writeJSON(w, http.StatusCreated, maskConfigMapForAPI(*loaded, false))
}

func (s *Server) handleGetConfigMap(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	cm, err := s.store.GetConfigMapByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "configmap not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.canReadConfigMap(r.Context(), u, cm) {
		writeErr(w, http.StatusForbidden, "no access to this configmap")
		return
	}

	reveal := r.URL.Query().Get("reveal") == "1" || strings.EqualFold(r.URL.Query().Get("reveal"), "true")
	if reveal && cm.Kind == "secret" && !s.canWriteConfigMap(r.Context(), u, cm.Scope, cm.ProjectID) {
		writeErr(w, http.StatusForbidden, "仅具备编辑权限的用户可查看加密配置明文")
		return
	}
	writeJSON(w, http.StatusOK, maskConfigMapForAPI(*cm, reveal))
}

func (s *Server) handleUpdateConfigMap(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	existing, err := s.store.GetConfigMapByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "configmap not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.canWriteConfigMap(r.Context(), u, existing.Scope, existing.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}

	var req struct {
		Name        *string            `json:"name"`
		Description *string            `json:"description"`
		Data        *map[string]string `json:"data"`
		Immutable   *bool              `json:"immutable"`
		Labels      *map[string]string `json:"labels"`
		ChangeNote  string             `json:"change_note"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}

	updated := *existing
	if req.Name != nil {
		if err := validateConfigMapName(*req.Name); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		updated.Name = strings.TrimSpace(*req.Name)
	}
	if req.Description != nil {
		updated.Description = strings.TrimSpace(*req.Description)
	}
	if req.Labels != nil {
		updated.Labels = *req.Labels
	}

	dataChanged := false
	if req.Data != nil {
		nextData := *req.Data
		if nextData == nil {
			nextData = map[string]string{}
		}
		if existing.Kind == "secret" {
			nextData = mergeSecretConfigMapData(existing.Data, nextData)
		}
		if err := validateConfigMapData(nextData); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		dataChanged = !store.ConfigMapDataEqual(existing.Data, nextData)
		if dataChanged && existing.Immutable && (req.Immutable == nil || *req.Immutable) {
			writeErr(w, http.StatusConflict, "该配置已设为不可变锁定 (Immutable)，请先解除不可变锁定后再修改配置内容")
			return
		}
		updated.Data = nextData
	}
	if req.Immutable != nil {
		updated.Immutable = *req.Immutable
	}

	if err := s.store.UpdateConfigMap(r.Context(), &updated, dataChanged, strings.TrimSpace(req.ChangeNote), u.Email); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			writeErr(w, http.StatusConflict, fmt.Sprintf("同一作用域下已存在名为 %q 的配置", updated.Name))
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	var autoReloaded []string
	if dataChanged {
		autoReloaded = s.triggerAutoReloadForConfigMap(r.Context(), u, &updated)
	}
	loaded, err := s.store.GetConfigMapByID(r.Context(), updated.ID)
	if err != nil {
		loaded = &updated
	}

	s.audit(r, "configmap.update", "configmap", updated.ID, map[string]any{
		"name":                  updated.Name,
		"kind":                  updated.Kind,
		"scope":                 updated.Scope,
		"data_changed":          dataChanged,
		"version":               loaded.CurrentVersion,
		"change_note":           strings.TrimSpace(req.ChangeNote),
		"auto_reloaded_service": autoReloaded,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"configmap":              maskConfigMapForAPI(*loaded, false),
		"data_changed":           dataChanged,
		"auto_reloaded_services": autoReloaded,
	})
}

func (s *Server) handleDeleteConfigMap(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	existing, err := s.store.GetConfigMapByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "configmap not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.canWriteConfigMap(r.Context(), u, existing.Scope, existing.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}

	refs, err := s.store.ListConfigMapReferences(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(refs) > 0 {
		seen := map[string]bool{}
		var names []string
		for _, ref := range refs {
			label := ref.ServiceName
			if label == "" {
				label = ref.ServiceID
			}
			if !seen[label] {
				seen[label] = true
				names = append(names, label)
			}
		}
		sort.Strings(names)
		writeErr(w, http.StatusConflict, "该配置正被以下服务引用，请先解绑后再删除: "+strings.Join(names, ", "))
		return
	}

	if err := s.store.DeleteConfigMap(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "configmap.delete", "configmap", id, map[string]any{
		"name":  existing.Name,
		"kind":  existing.Kind,
		"scope": existing.Scope,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleListConfigMapRevisions(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	cm, err := s.store.GetConfigMapByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "configmap not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.canReadConfigMap(r.Context(), u, cm) {
		writeErr(w, http.StatusForbidden, "no access to this configmap")
		return
	}

	reveal := r.URL.Query().Get("reveal") == "1" || strings.EqualFold(r.URL.Query().Get("reveal"), "true")
	if reveal && cm.Kind == "secret" && !s.canWriteConfigMap(r.Context(), u, cm.Scope, cm.ProjectID) {
		writeErr(w, http.StatusForbidden, "仅具备编辑权限的用户可查看加密历史版本明文")
		return
	}

	revs, err := s.store.ListConfigMapRevisions(r.Context(), id, 50)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range revs {
		revs[i].Data = maskConfigMapData(revs[i].Data, cm.Kind == "secret", reveal)
	}
	writeJSON(w, http.StatusOK, revs)
}

func (s *Server) handleRollbackConfigMap(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	existing, err := s.store.GetConfigMapByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "configmap not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.canWriteConfigMap(r.Context(), u, existing.Scope, existing.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	if existing.Immutable {
		writeErr(w, http.StatusConflict, "该配置已设为不可变锁定 (Immutable)，请先解除锁定后再回滚")
		return
	}

	var req struct {
		Version    int    `json:"version"`
		ChangeNote string `json:"change_note"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Version <= 0 {
		writeErr(w, http.StatusBadRequest, "version must be positive")
		return
	}

	rev, err := s.store.GetConfigMapRevision(r.Context(), id, req.Version)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("version v%d not found", req.Version))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	note := strings.TrimSpace(req.ChangeNote)
	if note == "" {
		note = fmt.Sprintf("Rollback to v%d", req.Version)
	}

	updated := *existing
	updated.Data = rev.Data
	if err := s.store.UpdateConfigMap(r.Context(), &updated, true, note, u.Email); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	autoReloaded := s.triggerAutoReloadForConfigMap(r.Context(), u, &updated)
	loaded, err := s.store.GetConfigMapByID(r.Context(), updated.ID)
	if err != nil {
		loaded = &updated
	}

	s.audit(r, "configmap.rollback", "configmap", updated.ID, map[string]any{
		"name":                  updated.Name,
		"from_version":          existing.CurrentVersion,
		"target_version":        req.Version,
		"new_version":           loaded.CurrentVersion,
		"auto_reloaded_service": autoReloaded,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"configmap":              maskConfigMapForAPI(*loaded, false),
		"auto_reloaded_services": autoReloaded,
	})
}

type configMapReferenceView struct {
	store.ServiceConfigRef
	NeedsRollout bool `json:"needs_rollout"`
}

func computeRefNeedsRollout(ref store.ServiceConfigRef) bool {
	if ref.PinnedVersion > 0 {
		return ref.AppliedVersion != ref.PinnedVersion
	}
	return ref.AppliedVersion < ref.CurrentVersion
}

func (s *Server) handleListConfigMapReferences(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	cm, err := s.store.GetConfigMapByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "configmap not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.canReadConfigMap(r.Context(), u, cm) {
		writeErr(w, http.StatusForbidden, "no access to this configmap")
		return
	}

	refs, err := s.store.ListConfigMapReferences(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]configMapReferenceView, 0, len(refs))
	for _, ref := range refs {
		if ref.ProjectID != "" && !s.auth.CanReadProject(r.Context(), u, ref.ProjectID) {
			continue
		}
		out = append(out, configMapReferenceView{
			ServiceConfigRef: ref,
			NeedsRollout:     computeRefNeedsRollout(ref),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleRolloutConfigMap(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	cm, err := s.store.GetConfigMapByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "configmap not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.canReadConfigMap(r.Context(), u, cm) {
		writeErr(w, http.StatusForbidden, "no access to this configmap")
		return
	}

	var req struct {
		ServiceIDs []string `json:"service_ids"`
		All        bool     `json:"all"`
	}
	_ = decodeJSON(r, &req)

	refs, err := s.store.ListConfigMapReferences(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	wanted := make(map[string]bool, len(req.ServiceIDs))
	for _, sid := range req.ServiceIDs {
		if s := strings.TrimSpace(sid); s != "" {
			wanted[s] = true
		}
	}

	seen := make(map[string]bool)
	type rolloutItem struct {
		ServiceID    string `json:"service_id"`
		ServiceName  string `json:"service_name"`
		DeploymentID string `json:"deployment_id,omitempty"`
		Error        string `json:"error,omitempty"`
	}
	triggered := make([]rolloutItem, 0)

	for _, ref := range refs {
		if seen[ref.ServiceID] {
			continue
		}
		if len(wanted) > 0 {
			if !wanted[ref.ServiceID] {
				continue
			}
		} else if !req.All && !computeRefNeedsRollout(ref) {
			continue
		}
		seen[ref.ServiceID] = true

		sv, serr := s.store.GetServiceByID(r.Context(), ref.ServiceID)
		if serr != nil || sv == nil {
			continue
		}
		if !s.auth.CanWriteProject(r.Context(), u, sv.ProjectID) {
			triggered = append(triggered, rolloutItem{
				ServiceID:   sv.ID,
				ServiceName: sv.Name,
				Error:       "no write permission for project",
			})
			continue
		}
		dep, qerr := s.queue.Enqueue(r.Context(), sv, "configmap", u.Email)
		if qerr != nil {
			triggered = append(triggered, rolloutItem{
				ServiceID:   sv.ID,
				ServiceName: sv.Name,
				Error:       qerr.Error(),
			})
			continue
		}
		triggered = append(triggered, rolloutItem{
			ServiceID:    sv.ID,
			ServiceName:  sv.Name,
			DeploymentID: dep.ID,
		})
	}

	s.audit(r, "configmap.rollout", "configmap", cm.ID, map[string]any{
		"name":      cm.Name,
		"version":   cm.CurrentVersion,
		"triggered": len(triggered),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"configmap_id": cm.ID,
		"version":      cm.CurrentVersion,
		"triggered":    triggered,
	})
}

func (s *Server) handleListServiceConfigRefs(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	svcID := chi.URLParam(r, "id")
	svc, err := s.store.GetServiceByID(r.Context(), svcID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.auth.CanReadProject(r.Context(), u, svc.ProjectID) {
		writeErr(w, http.StatusForbidden, "no access to this service")
		return
	}
	refs, err := s.store.ListServiceConfigRefs(r.Context(), svc.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]configMapReferenceView, 0, len(refs))
	for _, ref := range refs {
		out = append(out, configMapReferenceView{
			ServiceConfigRef: ref,
			NeedsRollout:     computeRefNeedsRollout(ref),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleUpdateServiceConfigRefs(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	svcID := chi.URLParam(r, "id")
	svc, err := s.store.GetServiceByID(r.Context(), svcID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, svc.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}

	var req struct {
		Refs []store.ServiceConfigRef `json:"refs"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}

	seenMountTarget := map[string]bool{}
	validated := make([]store.ServiceConfigRef, 0, len(req.Refs))
	for _, ref := range req.Refs {
		cmID := strings.TrimSpace(ref.ConfigMapID)
		if cmID == "" {
			writeErr(w, http.StatusBadRequest, "config_map_id is required")
			return
		}
		cm, cerr := s.store.GetConfigMapByID(r.Context(), cmID)
		if errors.Is(cerr, store.ErrNotFound) {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("配置 %q 不存在", cmID))
			return
		}
		if cerr != nil {
			writeErr(w, http.StatusInternalServerError, cerr.Error())
			return
		}
		if !s.isConfigMapVisibleToService(cm, svc) {
			writeErr(w, http.StatusForbidden, fmt.Sprintf("配置 %q 不属于当前服务的可见作用域", cm.Name))
			return
		}

		data := cm.Data
		if ref.PinnedVersion > 0 {
			rev, rerr := s.store.GetConfigMapRevision(r.Context(), cm.ID, ref.PinnedVersion)
			if rerr != nil {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("配置 %q 不存在历史版本 v%d", cm.Name, ref.PinnedVersion))
				return
			}
			data = rev.Data
		}

		mt := strings.ToLower(strings.TrimSpace(ref.MountType))
		if mt == "" {
			mt = "file"
		}
		if mt != "file" && mt != "env_from" && mt != "build_secret" {
			writeErr(w, http.StatusBadRequest, "mount_type must be file, env_from or build_secret")
			return
		}
		ref.MountType = mt

		if mt == "build_secret" {
			if cm.Kind != "secret" || svc.Type == "compose" || svc.SourceType != "git" || !docker.ValidBuildSecretID(strings.TrimSpace(ref.MountPath)) || strings.TrimSpace(ref.SubKey) == "" {
				writeErr(w, http.StatusBadRequest, "build_secret requires a Git app, Secret key, and valid BuildKit secret ID")
				return
			}
			if _, ok := data[ref.SubKey]; !ok {
				writeErr(w, http.StatusBadRequest, "build secret key not found")
				return
			}
			key := "build_secret:" + ref.MountPath
			if seenMountTarget[key] {
				writeErr(w, http.StatusBadRequest, "duplicate BuildKit secret ID")
				return
			}
			seenMountTarget[key] = true
			ref.EnvPrefix = ""
			ref.TargetSubService = ""
		} else if mt == "file" {
			if err := validateConfigMapMountPath(ref.MountPath); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			subKey := strings.TrimSpace(ref.SubKey)
			if subKey != "" {
				if _, ok := data[subKey]; !ok {
					writeErr(w, http.StatusBadRequest, fmt.Sprintf("配置 %q 中不存在 Key %q", cm.Name, subKey))
					return
				}
			}
			targetKey := strings.TrimSpace(ref.TargetSubService) + ":" + strings.TrimSpace(ref.MountPath)
			if seenMountTarget[targetKey] {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("存在重复的挂载路径 %q", ref.MountPath))
				return
			}
			seenMountTarget[targetKey] = true
		} else {
			ref.MountPath = ""
			ref.SubKey = ""
		}

		validated = append(validated, ref)
	}

	if err := s.store.ReplaceServiceConfigRefs(r.Context(), svc.ID, validated); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	refs, err := s.store.ListServiceConfigRefs(r.Context(), svc.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]configMapReferenceView, 0, len(refs))
	for _, ref := range refs {
		out = append(out, configMapReferenceView{
			ServiceConfigRef: ref,
			NeedsRollout:     computeRefNeedsRollout(ref),
		})
	}
	s.audit(r, "service.configmaps.update", "service", svc.ID, map[string]any{
		"name":  svc.Name,
		"count": len(out),
	})
	writeJSON(w, http.StatusOK, out)
}
