package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/store"
)

type migrateImportItem struct {
	Key  string `json:"key"`
	Name string `json:"name,omitempty"`
}

type migrateImportResult struct {
	Key         string              `json:"key"`
	OK          bool                `json:"ok"`
	Error       string              `json:"error,omitempty"`
	Service     *store.Service      `json:"service,omitempty"`
	Deployment  *store.Deployment   `json:"deployment,omitempty"`
	Services    []*store.Service    `json:"services,omitempty"`
	Deployments []*store.Deployment `json:"deployments,omitempty"`
}

// scanMigrateableApps returns host workloads that are not managed by tinyPass.
func (s *Server) scanMigrateableApps(ctx context.Context, nodeID string) ([]docker.DiscoveredApp, error) {
	scanCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	apps, err := s.hub.DiscoverNodeApps(scanCtx, nodeID)
	if err != nil {
		return nil, err
	}

	// Compose stacks deployed by tinyPass do not carry per-container tinypass labels,
	// so filter them out by comparing deterministic compose project names.
	svcs, _ := s.store.ListAllServices(scanCtx, nodeID)
	managedCompose := map[string]bool{}
	for i := range svcs {
		if svcs[i].Type == "compose" {
			managedCompose[docker.ComposeProjectName(&svcs[i])] = true
		}
	}

	out := make([]docker.DiscoveredApp, 0, len(apps))
	for _, app := range apps {
		if app.Kind == "compose" && managedCompose[app.ComposeProject] {
			continue
		}
		out = append(out, app)
	}
	return out, nil
}

func writeMigrateErr(w http.ResponseWriter, err error) {
	var unsupported *hub.AgentUnsupportedCommandError
	if errors.As(err, &unsupported) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":           unsupported.Error(),
			"code":            "agent_outdated",
			"agent_version":   unsupported.AgentVersion,
			"can_self_update": unsupported.CanSelfUpdate,
		})
		return
	}
	writeErr(w, http.StatusBadGateway, err.Error())
}

func (s *Server) handleDiscoverMigrateApps(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	nodeID := chi.URLParam(r, "id")
	if _, err := s.store.GetNodeByID(r.Context(), nodeID); err != nil {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	apps, err := s.scanMigrateableApps(r.Context(), nodeID)
	if err != nil {
		writeMigrateErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id": nodeID,
		"apps":    apps,
	})
}

func (s *Server) handleImportMigrateApps(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	if !auth.IsAdmin(u) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	nodeID := chi.URLParam(r, "id")
	if _, err := s.store.GetNodeByID(r.Context(), nodeID); err != nil {
		writeErr(w, http.StatusNotFound, "node not found")
		return
	}
	var req struct {
		ProjectID      string              `json:"project_id"`
		Items          []migrateImportItem `json:"items"`
		RemoveOriginal bool                `json:"remove_original"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	req.ProjectID = strings.TrimSpace(req.ProjectID)
	if req.ProjectID == "" {
		writeErr(w, http.StatusBadRequest, "project_id is required")
		return
	}
	if len(req.Items) == 0 {
		writeErr(w, http.StatusBadRequest, "at least one app must be selected")
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, req.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	env, err := s.store.GetDefaultEnvironment(r.Context(), req.ProjectID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "project environment not found")
		return
	}

	// Detach from the request context so closing the browser mid-migration never leaves
	// the original workload stopped while the tinyPass service fails to be queued.
	opCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	apps, err := s.scanMigrateableApps(opCtx, nodeID)
	if err != nil {
		writeMigrateErr(w, err)
		return
	}
	appByKey := make(map[string]docker.DiscoveredApp, len(apps))
	for _, app := range apps {
		appByKey[app.Key] = app
	}

	existingServices, _ := s.store.ListServicesByProject(opCtx, req.ProjectID)
	usedNames := map[string]bool{}
	for _, sv := range existingServices {
		usedNames[strings.ToLower(strings.TrimSpace(sv.Name))] = true
	}
	uniqueName := func(base string) string {
		base = strings.TrimSpace(base)
		if base == "" {
			base = "migrated-app"
		}
		name := base
		for i := 2; usedNames[strings.ToLower(name)]; i++ {
			name = base + "-" + itoa(i)
		}
		usedNames[strings.ToLower(name)] = true
		return name
	}

	results := make([]migrateImportResult, 0, len(req.Items))
	succeededKeys := make([]string, 0, len(req.Items))
	for _, item := range req.Items {
		item.Key = strings.TrimSpace(item.Key)
		res := migrateImportResult{Key: item.Key}
		app, ok := appByKey[item.Key]
		if !ok {
			res.Error = "应用已不存在或已被迁移，请重新扫描宿主机"
			results = append(results, res)
			continue
		}

		baseName := strings.TrimSpace(item.Name)
		if baseName == "" {
			baseName = app.Name
		}
		svcs := docker.ServicesFromDiscoveredApp(&app, req.ProjectID, env.ID, nodeID, baseName)
		for _, sv := range svcs {
			sv.Name = uniqueName(sv.Name)
		}

		created := make([]*store.Service, 0, len(svcs))
		var createErr error
		for _, sv := range svcs {
			if err := s.store.CreateService(opCtx, sv); err != nil {
				createErr = err
				break
			}
			created = append(created, sv)
		}
		if createErr != nil {
			for _, sv := range created {
				_ = s.store.DeleteService(opCtx, sv.ID)
			}
			res.Error = "创建服务配置失败: " + createErr.Error()
			results = append(results, res)
			continue
		}

		stopCtx, cancel := context.WithTimeout(opCtx, 60*time.Second)
		stopErr := s.hub.StopNodeAppSource(stopCtx, nodeID, &app, req.RemoveOriginal)
		cancel()
		if stopErr != nil {
			for _, sv := range created {
				_ = s.store.DeleteService(opCtx, sv.ID)
			}
			var unsupported *hub.AgentUnsupportedCommandError
			if len(results) == 0 && errors.As(stopErr, &unsupported) {
				writeMigrateErr(w, stopErr)
				return
			}
			res.Error = "停止原应用失败: " + stopErr.Error()
			if req.RemoveOriginal {
				res.Error = "停止并移除原应用失败: " + stopErr.Error()
			}
			results = append(results, res)
			continue
		}

		deps := make([]*store.Deployment, 0, len(created))
		var enqueueErrs []string
		for _, sv := range created {
			dep, enqueueErr := s.queue.Enqueue(opCtx, sv, "migrate", u.Email)
			if enqueueErr != nil {
				_ = s.store.UpdateServiceRuntime(opCtx, sv.ID, "error", "", "")
				enqueueErrs = append(enqueueErrs, sv.Name+": "+enqueueErr.Error())
				continue
			}
			deps = append(deps, dep)
		}

		res.Services = created
		res.Deployments = deps
		if len(created) > 0 {
			res.Service = created[0]
		}
		if len(deps) > 0 {
			res.Deployment = deps[0]
		}

		if len(enqueueErrs) > 0 {
			prefix := "原应用已停止，部分/全部创建部署任务失败: "
			if req.RemoveOriginal {
				prefix = "原应用已移除，部分/全部创建部署任务失败: "
			}
			res.Error = prefix + strings.Join(enqueueErrs, "; ")
			results = append(results, res)
			continue
		}

		res.OK = true
		succeededKeys = append(succeededKeys, item.Key)
		results = append(results, res)
	}

	if len(succeededKeys) > 0 {
		s.audit(r, "app.migrate", "project", req.ProjectID, map[string]any{
			"node_id":         nodeID,
			"apps":            succeededKeys,
			"remove_original": req.RemoveOriginal,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project_id": req.ProjectID,
		"node_id":    nodeID,
		"results":    results,
	})
}

func itoa(n int) string {
	return strconv.Itoa(n)
}
