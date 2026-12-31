package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

const mcpSecretMask = "••••••••"

var mcpConfigMapNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

func (e *Engine) registerConfigMapTools() {
	e.addTool(ToolDef{
		Name:        "create_configmap",
		Description: "Create a new global (requires admin), project, or environment ConfigMap or encrypted Secret bundle. Secret values are stored encrypted and always redacted in responses.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"name":           strProp("ConfigMap name (alphanumeric, '.', '_', '-', max 64 chars) (required)"),
			"kind":           enumProp("Bundle kind (default 'config')", []string{"config", "secret"}),
			"scope":          enumProp("Visibility scope (default inferred from environment_id/project_id or 'global')", []string{"global", "project", "environment"}),
			"project_id":     strProp("Project ID (required when scope='project' or 'environment')"),
			"environment_id": strProp("Environment ID (required when scope='environment')"),
			"description":    strProp("Optional description"),
			"data": map[string]any{
				"type":                 "object",
				"description":          "Key-value map of config entries or file contents (each value <= 500KB)",
				"additionalProperties": map[string]any{"type": "string"},
			},
			"immutable": boolProp("Lock content as immutable after creation (default false)"),
			"labels": map[string]any{
				"type":                 "object",
				"description":          "Optional metadata labels map",
				"additionalProperties": map[string]any{"type": "string"},
			},
			"change_note": strProp("Optional revision change note"),
		}, []string{"name"}),
		Handler: e.toolCreateConfigMap,
	})

	e.addTool(ToolDef{
		Name:        "update_configmap",
		Description: "Update a ConfigMap or Secret's metadata or entries (supports safe incremental merge via set_data/unset_keys or full replace_data). Respects immutable locks, never leaks secret values, and automatically triggers rolling updates on auto_reload services.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"configmap_id": strProp("ConfigMap ID to update (required)"),
			"name":         strProp("Optional new name"),
			"description":  strProp("Optional new description"),
			"immutable":    boolProp("Optional immutable lock toggle"),
			"set_data": map[string]any{
				"type":                 "object",
				"description":          "Incremental key->value entries to add or update without wiping other existing keys",
				"additionalProperties": map[string]any{"type": "string"},
			},
			"unset_keys": map[string]any{
				"type":        "array",
				"description": "Keys to remove from the ConfigMap/Secret",
				"items":       map[string]any{"type": "string"},
			},
			"replace_data": map[string]any{
				"type":                 "object",
				"description":          "Full replacement data map (for Secrets, passing '••••••••' preserves an existing key's secret value)",
				"additionalProperties": map[string]any{"type": "string"},
			},
			"labels": map[string]any{
				"type":                 "object",
				"description":          "Optional full replacement labels map",
				"additionalProperties": map[string]any{"type": "string"},
			},
			"change_note": strProp("Optional revision change note"),
		}, []string{"configmap_id"}),
		Handler: e.toolUpdateConfigMap,
	})

	e.addTool(ToolDef{
		Name:        "delete_configmap",
		Description: "Delete a ConfigMap or Secret by ID. Rejected if any service still references it.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"configmap_id": strProp("ConfigMap ID to delete (required)"),
		}, []string{"configmap_id"}),
		Handler: e.toolDeleteConfigMap,
	})

	e.addTool(ToolDef{
		Name:        "rollback_configmap",
		Description: "Roll back a ConfigMap or Secret to a previous historical revision version and trigger auto_reload on bound services.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"configmap_id": strProp("ConfigMap ID (required)"),
			"version":      intProp("Target revision version number from inspect_configmap (required)"),
			"change_note":  strProp("Optional rollback reason"),
		}, []string{"configmap_id", "version"}),
		Handler: e.toolRollbackConfigMap,
	})

	e.addTool(ToolDef{
		Name:        "rollout_configmap",
		Description: "Trigger rolling redeployments for services referencing a ConfigMap/Secret that have configuration drift (or specific service_ids, or all referencing services).",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"configmap_id": strProp("ConfigMap ID (required)"),
			"service_ids": map[string]any{
				"type":        "array",
				"description": "Optional explicit subset of referencing service IDs to redeploy",
				"items":       map[string]any{"type": "string"},
			},
			"all": boolProp("If true, redeploy all referencing services even if already on the latest version (default false: only outdated)"),
		}, []string{"configmap_id"}),
		Handler: e.toolRolloutConfigMap,
	})

	e.addTool(ToolDef{
		Name:        "list_service_configmaps",
		Description: "List all ConfigMap/Secret/BuildKit-secret bindings attached to a service along with current vs applied versions and rollout drift status.",
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Service ID (required)"),
		}, []string{"service_id"}),
		Handler: e.toolListServiceConfigMaps,
	})

	e.addTool(ToolDef{
		Name:        "update_service_configmaps",
		Description: "Replace the list of ConfigMap/Secret/BuildKit-secret bindings attached to a service (mount_type: 'file', 'env_from', or 'build_secret'), validating scope visibility, mount paths, and pinned versions.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Service ID (required)"),
			"refs": map[string]any{
				"type":        "array",
				"description": "Full replacement list of service ConfigMap/Secret references",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"config_map_id":      strProp("ConfigMap/Secret ID (required)"),
						"mount_type":         enumProp("Binding type (default 'file')", []string{"file", "env_from", "build_secret"}),
						"sub_key":            strProp("Optional single key name (required for build_secret; empty mounts all keys as files under mount_path)"),
						"mount_path":         strProp("Absolute container path for file mounts, or BuildKit secret ID for build_secret"),
						"file_mode":          strProp("Optional octal file mode e.g. '0644' or '0600'"),
						"env_prefix":         strProp("Optional prefix for env_from injection"),
						"target_sub_service": strProp("Optional Compose sub-service name"),
						"pinned_version":     intProp("Optional pinned version (0 = follow latest)"),
						"auto_reload":        boolProp("Automatically redeploy service when ConfigMap changes"),
					},
					"required": []string{"config_map_id"},
				},
			},
			"deploy_now": boolProp("If true, trigger a rolling deployment right after updating bindings"),
		}, []string{"service_id", "refs"}),
		Handler: e.toolUpdateServiceConfigMaps,
	})
}

func validateMCPConfigMapName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("configmap name is required")
	}
	if !mcpConfigMapNameRe.MatchString(name) {
		return errors.New("configmap name must start with alphanumeric and contain only letters, digits, '.', '_', '-' (max 64 chars)")
	}
	return nil
}

func validateMCPConfigMapData(data map[string]string) error {
	for k, v := range data {
		if k == "" || strings.TrimSpace(k) != k {
			return fmt.Errorf("config key %q cannot be empty or have leading/trailing spaces", k)
		}
		if len(k) > 255 {
			return fmt.Errorf("config key %q exceeds 255 chars", k)
		}
		if k == "." || k == ".." || strings.ContainsAny(k, "/\\\x00") || strings.Contains(k, "..") {
			return fmt.Errorf("config key %q contains invalid path characters", k)
		}
		if len(v) > docker.MaxSwarmConfigBytes {
			return fmt.Errorf("config key %q size (%d bytes) exceeds 500KB Docker Swarm limit", k, len(v))
		}
	}
	return nil
}

func validateMCPMountPath(p string) error {
	p = strings.TrimSpace(p)
	if p == "" {
		return errors.New("mount_path is required for file mounts")
	}
	if !strings.HasPrefix(p, "/") {
		return fmt.Errorf("mount_path %q must be an absolute path starting with '/'", p)
	}
	if strings.Contains(p, "..") || strings.ContainsAny(p, "\\\x00") {
		return fmt.Errorf("mount_path %q contains invalid characters", p)
	}
	return nil
}

func maskConfigMapCopy(cm store.ConfigMap) store.ConfigMap {
	cp := cm
	cp.Data = make(map[string]string, len(cm.Data))
	for k, v := range cm.Data {
		if cm.Kind == "secret" {
			cp.Data[k] = mcpSecretMask
		} else {
			cp.Data[k] = v
		}
	}
	if cp.Labels == nil {
		cp.Labels = map[string]string{}
	}
	if cp.Keys == nil {
		cp.Keys = []string{}
	}
	return cp
}

func (e *Engine) canWriteConfigMap(ctx context.Context, u *store.User, scope, projectID string) error {
	if scope == "global" {
		if !auth.IsAdmin(u) {
			return errors.New("admin permission required for global configmaps")
		}
		return nil
	}
	return e.ensureProjectWrite(ctx, u, projectID)
}

func (e *Engine) triggerAutoReloadConfigMap(ctx context.Context, u *store.User, cm *store.ConfigMap) []string {
	if e.queue == nil || cm == nil {
		return nil
	}
	refs, err := e.store.ListConfigMapReferences(ctx, cm.ID)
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
		sv, err := e.store.GetServiceByID(ctx, ref.ServiceID)
		if err != nil || sv == nil {
			continue
		}
		if e.ensureProjectWrite(ctx, u, sv.ProjectID) != nil {
			continue
		}
		if _, err := e.queue.Enqueue(ctx, sv, "configmap", u.Email); err == nil {
			reloaded = append(reloaded, sv.Name)
		}
	}
	return reloaded
}

func (e *Engine) toolCreateConfigMap(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	name := strings.TrimSpace(strArg(args, "name"))
	if err := validateMCPConfigMapName(name); err != nil {
		return nil, err
	}
	kind := strings.ToLower(strings.TrimSpace(strArg(args, "kind")))
	if kind == "" {
		kind = "config"
	}
	if kind != "config" && kind != "secret" {
		return nil, errors.New("kind must be config or secret")
	}

	projectID := strings.TrimSpace(strArg(args, "project_id"))
	envID := strings.TrimSpace(strArg(args, "environment_id"))
	scope := strings.ToLower(strings.TrimSpace(strArg(args, "scope")))
	if scope == "" {
		switch {
		case envID != "":
			scope = "environment"
		case projectID != "":
			scope = "project"
		default:
			scope = "global"
		}
	}
	if scope != "global" && scope != "project" && scope != "environment" {
		return nil, errors.New("scope must be global, project, or environment")
	}

	switch scope {
	case "global":
		if !auth.IsAdmin(u) {
			return nil, errors.New("admin permission required to create global configmaps")
		}
		projectID = ""
		envID = ""
	case "project":
		if projectID == "" {
			return nil, errors.New("project_id is required for project-scoped configmaps")
		}
		if err := e.ensureProjectWrite(ctx, u, projectID); err != nil {
			return nil, err
		}
		if _, err := e.store.GetProjectByID(ctx, projectID); err != nil {
			return nil, err
		}
		envID = ""
	case "environment":
		if projectID == "" || envID == "" {
			return nil, errors.New("project_id and environment_id are required for environment-scoped configmaps")
		}
		if err := e.ensureProjectWrite(ctx, u, projectID); err != nil {
			return nil, err
		}
		env, err := e.store.GetEnvironmentByID(ctx, envID)
		if err != nil || env.ProjectID != projectID {
			return nil, errors.New("target environment not found in project")
		}
	}

	data := stringMapArg(args, "data")
	if data == nil {
		data = map[string]string{}
	}
	if err := validateMCPConfigMapData(data); err != nil {
		return nil, err
	}

	cm := &store.ConfigMap{
		Scope:         scope,
		ProjectID:     projectID,
		EnvironmentID: envID,
		Name:          name,
		Kind:          kind,
		Description:   strings.TrimSpace(strArg(args, "description")),
		Data:          data,
		Immutable:     boolArg(args, "immutable", false),
		Labels:        stringMapArg(args, "labels"),
		CreatedBy:     u.Email,
	}
	if err := e.store.CreateConfigMap(ctx, cm, strings.TrimSpace(strArg(args, "change_note"))); err != nil {
		return nil, err
	}
	loaded, err := e.store.GetConfigMapByID(ctx, cm.ID)
	if err != nil {
		loaded = cm
	}
	return map[string]any{
		"configmap_id": loaded.ID,
		"configmap":    maskConfigMapCopy(*loaded),
	}, nil
}

func (e *Engine) toolUpdateConfigMap(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	id := strings.TrimSpace(strArg(args, "configmap_id"))
	if id == "" {
		return nil, errors.New("configmap_id is required")
	}
	existing, err := e.store.GetConfigMapByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := e.canWriteConfigMap(ctx, u, existing.Scope, existing.ProjectID); err != nil {
		return nil, err
	}

	updated := *existing
	if v, ok := args["name"].(string); ok {
		if err := validateMCPConfigMapName(v); err != nil {
			return nil, err
		}
		updated.Name = strings.TrimSpace(v)
	}
	if v, ok := args["description"].(string); ok {
		updated.Description = strings.TrimSpace(v)
	}
	if rawLabels := stringMapArg(args, "labels"); rawLabels != nil {
		updated.Labels = rawLabels
	}

	dataChanged := false
	nextImm := existing.Immutable
	if v, ok := args["immutable"].(bool); ok {
		nextImm = v
	}

	_, hasReplace := args["replace_data"]
	setData := stringMapArg(args, "set_data")
	unsetKeys := stringSliceArg(args, "unset_keys")
	if hasReplace || len(setData) > 0 || len(unsetKeys) > 0 {
		nextData := make(map[string]string, len(existing.Data))
		if hasReplace {
			rep := stringMapArg(args, "replace_data")
			for k, v := range rep {
				if existing.Kind == "secret" && v == mcpSecretMask {
					if oldVal, ok := existing.Data[k]; ok {
						nextData[k] = oldVal
						continue
					}
				}
				nextData[k] = v
			}
		} else {
			for k, v := range existing.Data {
				nextData[k] = v
			}
			for _, k := range unsetKeys {
				delete(nextData, k)
			}
			for k, v := range setData {
				if existing.Kind == "secret" && v == mcpSecretMask {
					if oldVal, ok := existing.Data[k]; ok {
						nextData[k] = oldVal
						continue
					}
				}
				nextData[k] = v
			}
		}
		if err := validateMCPConfigMapData(nextData); err != nil {
			return nil, err
		}
		dataChanged = !store.ConfigMapDataEqual(existing.Data, nextData)
		if dataChanged && existing.Immutable && nextImm {
			return nil, errors.New("configmap is immutable; set immutable=false first before modifying data")
		}
		updated.Data = nextData
	}
	updated.Immutable = nextImm

	if err := e.store.UpdateConfigMap(ctx, &updated, dataChanged, strings.TrimSpace(strArg(args, "change_note")), u.Email); err != nil {
		return nil, err
	}
	var autoReloaded []string
	if dataChanged {
		autoReloaded = e.triggerAutoReloadConfigMap(ctx, u, &updated)
	}
	loaded, err := e.store.GetConfigMapByID(ctx, updated.ID)
	if err != nil {
		loaded = &updated
	}
	return map[string]any{
		"configmap_id":           loaded.ID,
		"configmap":              maskConfigMapCopy(*loaded),
		"data_changed":           dataChanged,
		"auto_reloaded_services": autoReloaded,
	}, nil
}

func (e *Engine) toolDeleteConfigMap(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	id := strings.TrimSpace(strArg(args, "configmap_id"))
	if id == "" {
		return nil, errors.New("configmap_id is required")
	}
	existing, err := e.store.GetConfigMapByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := e.canWriteConfigMap(ctx, u, existing.Scope, existing.ProjectID); err != nil {
		return nil, err
	}
	refs, err := e.store.ListConfigMapReferences(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(refs) > 0 {
		seen := map[string]bool{}
		var names []string
		for _, ref := range refs {
			lbl := ref.ServiceName
			if lbl == "" {
				lbl = ref.ServiceID
			}
			if !seen[lbl] {
				seen[lbl] = true
				names = append(names, lbl)
			}
		}
		sort.Strings(names)
		return nil, fmt.Errorf("configmap is still referenced by services (unbind first): %s", strings.Join(names, ", "))
	}
	if err := e.store.DeleteConfigMap(ctx, id); err != nil {
		return nil, err
	}
	return map[string]any{"status": "deleted", "configmap_id": id, "name": existing.Name}, nil
}

func (e *Engine) toolRollbackConfigMap(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	id := strings.TrimSpace(strArg(args, "configmap_id"))
	ver := intArg(args, "version", 0)
	if id == "" || ver <= 0 {
		return nil, errors.New("configmap_id and positive version are required")
	}
	existing, err := e.store.GetConfigMapByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := e.canWriteConfigMap(ctx, u, existing.Scope, existing.ProjectID); err != nil {
		return nil, err
	}
	if existing.Immutable {
		return nil, errors.New("configmap is immutable; unlock immutable before rolling back")
	}
	rev, err := e.store.GetConfigMapRevision(ctx, id, ver)
	if err != nil {
		return nil, fmt.Errorf("version v%d not found: %w", ver, err)
	}
	note := strings.TrimSpace(strArg(args, "change_note"))
	if note == "" {
		note = fmt.Sprintf("Rollback to v%d", ver)
	}
	updated := *existing
	updated.Data = rev.Data
	if err := e.store.UpdateConfigMap(ctx, &updated, true, note, u.Email); err != nil {
		return nil, err
	}
	autoReloaded := e.triggerAutoReloadConfigMap(ctx, u, &updated)
	loaded, err := e.store.GetConfigMapByID(ctx, updated.ID)
	if err != nil {
		loaded = &updated
	}
	return map[string]any{
		"configmap_id":           loaded.ID,
		"from_version":           existing.CurrentVersion,
		"target_version":         ver,
		"new_version":            loaded.CurrentVersion,
		"configmap":              maskConfigMapCopy(*loaded),
		"auto_reloaded_services": autoReloaded,
	}, nil
}

func (e *Engine) toolRolloutConfigMap(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	id := strings.TrimSpace(strArg(args, "configmap_id"))
	if id == "" {
		return nil, errors.New("configmap_id is required")
	}
	cm, err := e.store.GetConfigMapByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if cm.Scope != "global" {
		if err := e.ensureProjectRead(ctx, u, cm.ProjectID); err != nil {
			return nil, err
		}
	}
	if e.queue == nil {
		return nil, errors.New("deployment queue unavailable")
	}

	refs, err := e.store.ListConfigMapReferences(ctx, id)
	if err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	for _, sid := range stringSliceArg(args, "service_ids") {
		wanted[sid] = true
	}
	all := boolArg(args, "all", false)

	seen := map[string]bool{}
	triggered := make([]map[string]any, 0)
	for _, ref := range refs {
		if seen[ref.ServiceID] {
			continue
		}
		needsRollout := ref.AppliedVersion < ref.CurrentVersion
		if ref.PinnedVersion > 0 {
			needsRollout = ref.AppliedVersion != ref.PinnedVersion
		}
		if len(wanted) > 0 {
			if !wanted[ref.ServiceID] {
				continue
			}
		} else if !all && !needsRollout {
			continue
		}
		seen[ref.ServiceID] = true

		sv, serr := e.store.GetServiceByID(ctx, ref.ServiceID)
		if serr != nil || sv == nil {
			continue
		}
		if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
			triggered = append(triggered, map[string]any{
				"service_id":   sv.ID,
				"service_name": sv.Name,
				"error":        "no write permission for project",
			})
			continue
		}
		dep, qerr := e.queue.Enqueue(ctx, sv, "configmap", u.Email)
		if qerr != nil {
			triggered = append(triggered, map[string]any{
				"service_id":   sv.ID,
				"service_name": sv.Name,
				"error":        qerr.Error(),
			})
			continue
		}
		triggered = append(triggered, map[string]any{
			"service_id":    sv.ID,
			"service_name":  sv.Name,
			"deployment_id": dep.ID,
		})
	}
	return map[string]any{
		"configmap_id": cm.ID,
		"version":      cm.CurrentVersion,
		"triggered":    triggered,
	}, nil
}

func (e *Engine) toolListServiceConfigMaps(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	svcID := strings.TrimSpace(strArg(args, "service_id"))
	if svcID == "" {
		return nil, errors.New("service_id is required")
	}
	sv, err := e.store.GetServiceByID(ctx, svcID)
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	refs, err := e.store.ListServiceConfigRefs(ctx, sv.ID)
	if err != nil {
		return nil, err
	}
	type refView struct {
		store.ServiceConfigRef
		NeedsRollout bool `json:"needs_rollout"`
	}
	out := make([]refView, 0, len(refs))
	for _, ref := range refs {
		needs := ref.AppliedVersion < ref.CurrentVersion
		if ref.PinnedVersion > 0 {
			needs = ref.AppliedVersion != ref.PinnedVersion
		}
		out = append(out, refView{ServiceConfigRef: ref, NeedsRollout: needs})
	}
	return map[string]any{
		"service_id": sv.ID,
		"count":      len(out),
		"refs":       out,
	}, nil
}

func (e *Engine) toolUpdateServiceConfigMaps(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	svcID := strings.TrimSpace(strArg(args, "service_id"))
	if svcID == "" {
		return nil, errors.New("service_id is required")
	}
	sv, err := e.store.GetServiceByID(ctx, svcID)
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	rawRefs, ok := args["refs"]
	if !ok || rawRefs == nil {
		return nil, errors.New("refs array is required")
	}
	var refs []store.ServiceConfigRef
	b, err := json.Marshal(rawRefs)
	if err != nil || json.Unmarshal(b, &refs) != nil {
		return nil, errors.New("invalid refs payload")
	}

	seenTarget := map[string]bool{}
	validated := make([]store.ServiceConfigRef, 0, len(refs))
	for _, ref := range refs {
		cmID := strings.TrimSpace(ref.ConfigMapID)
		if cmID == "" {
			return nil, errors.New("config_map_id is required for every reference")
		}
		cm, cerr := e.store.GetConfigMapByID(ctx, cmID)
		if cerr != nil {
			return nil, fmt.Errorf("configmap %q not found", cmID)
		}
		visible := cm.Scope == "global" ||
			(cm.Scope == "project" && cm.ProjectID == sv.ProjectID) ||
			(cm.Scope == "environment" && cm.ProjectID == sv.ProjectID && cm.EnvironmentID == sv.EnvironmentID)
		if !visible {
			return nil, fmt.Errorf("configmap %q is not visible in this service's project/environment scope", cm.Name)
		}

		data := cm.Data
		if ref.PinnedVersion > 0 {
			rev, rerr := e.store.GetConfigMapRevision(ctx, cm.ID, ref.PinnedVersion)
			if rerr != nil {
				return nil, fmt.Errorf("configmap %q version v%d not found", cm.Name, ref.PinnedVersion)
			}
			data = rev.Data
		}

		mt := strings.ToLower(strings.TrimSpace(ref.MountType))
		if mt == "" {
			mt = "file"
		}
		if mt != "file" && mt != "env_from" && mt != "build_secret" {
			return nil, errors.New("mount_type must be file, env_from, or build_secret")
		}
		ref.MountType = mt

		switch mt {
		case "build_secret":
			if cm.Kind != "secret" || sv.Type == "compose" || sv.SourceType != "git" ||
				!docker.ValidBuildSecretID(strings.TrimSpace(ref.MountPath)) || strings.TrimSpace(ref.SubKey) == "" {
				return nil, errors.New("build_secret requires a Git app, Secret key, and valid BuildKit secret ID")
			}
			if _, ok := data[ref.SubKey]; !ok {
				return nil, fmt.Errorf("build secret key %q not found in %q", ref.SubKey, cm.Name)
			}
			key := "build_secret:" + ref.MountPath
			if seenTarget[key] {
				return nil, fmt.Errorf("duplicate BuildKit secret ID %q", ref.MountPath)
			}
			seenTarget[key] = true
			ref.EnvPrefix = ""
			ref.TargetSubService = ""
		case "file":
			if err := validateMCPMountPath(ref.MountPath); err != nil {
				return nil, err
			}
			subKey := strings.TrimSpace(ref.SubKey)
			if subKey != "" {
				if _, ok := data[subKey]; !ok {
					return nil, fmt.Errorf("key %q not found in configmap %q", subKey, cm.Name)
				}
			}
			key := strings.TrimSpace(ref.TargetSubService) + ":" + strings.TrimSpace(ref.MountPath)
			if seenTarget[key] {
				return nil, fmt.Errorf("duplicate mount_path %q", ref.MountPath)
			}
			seenTarget[key] = true
		default:
			ref.MountPath = ""
			ref.SubKey = ""
		}
		validated = append(validated, ref)
	}

	if err := e.store.ReplaceServiceConfigRefs(ctx, sv.ID, validated); err != nil {
		return nil, err
	}
	saved, _ := e.store.ListServiceConfigRefs(ctx, sv.ID)
	var dep *store.Deployment
	if boolArg(args, "deploy_now", false) && e.queue != nil {
		dep, _ = e.queue.Enqueue(ctx, sv, "configmap", u.Email)
	}
	return map[string]any{
		"service_id":    sv.ID,
		"count":         len(saved),
		"refs":          saved,
		"deployment_id": deploymentIDOrEmpty(dep),
	}, nil
}
