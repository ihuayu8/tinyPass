package mcp

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/store"
)

func (e *Engine) registerProjectEnvAndServiceTools() {
	// ---- Project CRUD completion ----

	e.addTool(ToolDef{
		Name:        "update_project",
		Description: "Update an existing project's name or description.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"project_id":  strProp("Project ID to update (required)"),
			"name":        strProp("Optional new project name"),
			"description": strProp("Optional new project description"),
		}, []string{"project_id"}),
		Handler: e.toolUpdateProject,
	})

	e.addTool(ToolDef{
		Name:        "delete_project",
		Description: "Delete a project and clean up all of its services (admin only). Fails safely if any service cleanup is incomplete.",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"project_id": strProp("Project ID to delete (required)"),
		}, []string{"project_id"}),
		Handler: e.toolDeleteProject,
	})

	// ---- Multi-Environment Management ----

	e.addTool(ToolDef{
		Name:        "list_environments",
		Description: "List all environments (e.g. production, staging, dev) in a project, returning environment IDs, names, service counts, shared_env_keys (values redacted), and cross-environment shared_service_ids.",
		InputSchema: objSchema(map[string]any{
			"project_id": strProp("Project ID (required)"),
		}, []string{"project_id"}),
		Handler: e.toolListEnvironments,
	})

	e.addTool(ToolDef{
		Name:        "create_environment",
		Description: "Create a new environment in a project, optionally cloning services and environment ConfigMaps from an existing environment with full isolation (regenerated DB credentials, isolated volumes, reset literal values).",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"project_id":            strProp("Project ID (required)"),
			"name":                  strProp("New environment name, e.g. 'staging' or 'preview' (required)"),
			"shared_env":            strProp("Optional initial newline-separated KEY=VALUE shared environment variables"),
			"clone_from_env_id":     strProp("Optional source environment ID to clone from"),
			"clone_services":        boolProp("When clone_from_env_id is set, also clone services with isolated volumes/ports/credentials"),
			"confirm_host_binds":    boolProp("Explicitly confirm retaining host bind mounts when cloning services that use bind mounts"),
			"confirm_shared_config": boolProp("Explicitly confirm retaining shared project/global ConfigMap references instead of cloning isolated copies"),
		}, []string{"project_id", "name"}),
		Handler: e.toolCreateEnvironment,
	})

	e.addTool(ToolDef{
		Name:        "update_environment",
		Description: "Update a project environment's name, incrementally set/unset shared environment variables (without overwriting existing vars), or update cross-environment shared_service_ids.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"project_id":     strProp("Project ID (required)"),
			"environment_id": strProp("Environment ID to update (required)"),
			"name":           strProp("Optional new environment name"),
			"set_shared_env": map[string]any{
				"type":                 "object",
				"description":          "Optional map of KEY->VALUE shared environment variables to add or update",
				"additionalProperties": map[string]any{"type": "string"},
			},
			"unset_shared_env": map[string]any{
				"type":        "array",
				"description": "Optional list of shared environment variable keys to remove",
				"items":       map[string]any{"type": "string"},
			},
			"shared_service_ids": map[string]any{
				"type":        "array",
				"description": "Optional full replacement list of same-project, same-node service IDs allowed for explicit ${{cross.SERVICE_ID.*}} references",
				"items":       map[string]any{"type": "string"},
			},
			"confirm_service_sharing": boolProp("Required true when setting a non-empty shared_service_ids list"),
		}, []string{"project_id", "environment_id"}),
		Handler: e.toolUpdateEnvironment,
	})

	e.addTool(ToolDef{
		Name:        "delete_environment",
		Description: "Delete an empty environment from a project. Rejects deletion if it is the project's last environment or still contains services.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"project_id":     strProp("Project ID (required)"),
			"environment_id": strProp("Environment ID to delete (required)"),
		}, []string{"project_id", "environment_id"}),
		Handler: e.toolDeleteEnvironment,
	})

	// ---- Service, Deployment & Domain Completeness ----

	e.addTool(ToolDef{
		Name:        "get_service_status",
		Description: "Get minimal least-privilege runtime and recent deployment status for a service (identifiers, status, replicas, current_deployment_id, and recent deployment history without exposing config or env keys).",
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Service ID (required)"),
		}, []string{"service_id"}),
		Handler: e.toolGetServiceStatus,
	})

	e.addTool(ToolDef{
		Name:        "patch_service_env",
		Description: "Safely add, update, or remove individual environment variables on a service without overwriting untouched variables. Never exposes plaintext values in responses.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Service ID (required)"),
			"set": map[string]any{
				"type":                 "object",
				"description":          "Map of KEY->VALUE environment variables to add or overwrite",
				"additionalProperties": map[string]any{"type": "string"},
			},
			"unset": map[string]any{
				"type":        "array",
				"description": "List of environment variable key names to remove",
				"items":       map[string]any{"type": "string"},
			},
			"deploy_now": boolProp("If true, trigger a rolling deployment right after saving (default false)"),
		}, []string{"service_id"}),
		Handler: e.toolPatchServiceEnv,
	})

	e.addTool(ToolDef{
		Name:        "delete_service",
		Description: "Delete a service and remove its remote Docker Swarm/Compose workload and proxy routes, or pass detach=true to unregister it from tinyPass while leaving remote containers intact.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Service ID to delete (required)"),
			"detach":     boolProp("If true, only detach from tinyPass without stopping/removing remote Docker workloads (default false)"),
		}, []string{"service_id"}),
		Handler: e.toolDeleteService,
	})

	e.addTool(ToolDef{
		Name:        "list_deployments",
		Description: "List deployment history for a specific service_id or recent deployments across accessible projects, optionally filtered by status.",
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Optional service ID to inspect a service's full deployment history"),
			"status":     enumProp("Optional status filter", []string{"queued", "building", "running", "success", "failed", "cancelled"}),
			"limit":      intProp("Maximum deployments to return (default 20, max 100)"),
		}, nil),
		Handler: e.toolListDeployments,
	})

	e.addTool(ToolDef{
		Name:        "cancel_deployment",
		Description: "Cancel a queued or currently running deployment job and restore prior service state if not yet applied.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"deployment_id": strProp("Deployment ID to cancel (required)"),
		}, []string{"deployment_id"}),
		Handler: e.toolCancelDeployment,
	})

	e.addTool(ToolDef{
		Name:        "preview_service_rollback",
		Description: "Preview which configuration fields and image tags would change if rolling back a service to a target deployment (or the previous successful deployment). Read-only; exposes changed field names without plaintext secrets.",
		InputSchema: objSchema(map[string]any{
			"service_id":    strProp("Service ID (required)"),
			"deployment_id": strProp("Optional target successful deployment ID (defaults to previous successful deployment)"),
		}, []string{"service_id"}),
		Handler: e.toolPreviewServiceRollback,
	})

	e.addTool(ToolDef{
		Name:        "update_domain",
		Description: "Update an existing domain binding's target port, Compose target_service, path_prefix, HTTPS/force_https, custom response headers, IP allowlist/denylist, rate limit RPS, or redirect rules, and hot-reload the reverse proxy.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"domain_id":        strProp("Domain ID to update (required)"),
			"target_port":      intProp("Optional new target container port"),
			"target_service":   strProp("Optional Compose sub-service name"),
			"path_prefix":      strProp("Optional URL path prefix (e.g. '/' or '/api')"),
			"https_enabled":    boolProp("Optional enable/disable HTTPS"),
			"force_https":      boolProp("Optional enable/disable HTTP->HTTPS redirect"),
			"custom_headers": map[string]any{
				"type":                 "object",
				"description":          "Optional full replacement map of custom response headers",
				"additionalProperties": map[string]any{"type": "string"},
			},
			"ip_allowlist":     strProp("Optional comma/newline-separated allowed client IPs or CIDRs (empty string clears)"),
			"ip_denylist":      strProp("Optional comma/newline-separated denied client IPs or CIDRs (empty string clears)"),
			"rate_limit_rps":   intProp("Optional per-IP request rate limit (0 disables rate limiting)"),
			"redirect_url":     strProp("Optional redirect destination URL (empty string clears)"),
			"redirect_code":    intProp("Optional HTTP redirect status code (e.g. 301 or 302)"),
			"clear_basic_auth": boolProp("If true, remove existing HTTP Basic Auth protection from this domain"),
			"clear_custom_cert": boolProp("If true, remove custom uploaded PEM certificate and revert to ACME"),
		}, []string{"domain_id"}),
		Handler: e.toolUpdateDomain,
	})
}

// ---- Helpers ----

// patchEnvLines incrementally applies set/unset operations on KEY=VALUE lines while
// preserving comments, blank lines, and untouched entries without leaking values.
func patchEnvLines(raw string, set map[string]string, unset []string) (string, []string, []string, error) {
	unsetSet := make(map[string]bool, len(unset))
	for _, k := range unset {
		k = strings.TrimSpace(k)
		if k != "" {
			unsetSet[k] = true
		}
	}
	cleanSet := make(map[string]string, len(set))
	for k, v := range set {
		k = strings.TrimSpace(k)
		if k == "" || strings.ContainsAny(k, "=\r\n \t") {
			return "", nil, nil, fmt.Errorf("invalid environment variable key %q", k)
		}
		if strings.ContainsAny(v, "\r\n") {
			return "", nil, nil, fmt.Errorf("environment variable %q value cannot contain newlines", k)
		}
		cleanSet[k] = v
		delete(unsetSet, k) // explicit set wins over unset if both passed
	}

	var existingLines []string
	if raw != "" {
		existingLines = strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	}

	handled := make(map[string]bool, len(cleanSet))
	changedKeys := make([]string, 0, len(cleanSet))
	removedKeys := make([]string, 0, len(unsetSet))
	out := make([]string, 0, len(existingLines)+len(cleanSet))

	for _, line := range existingLines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			out = append(out, line)
			continue
		}
		idx := strings.Index(line, "=")
		if idx <= 0 {
			out = append(out, line)
			continue
		}
		key := strings.TrimSpace(line[:idx])
		if unsetSet[key] {
			removedKeys = append(removedKeys, key)
			continue
		}
		if newVal, ok := cleanSet[key]; ok {
			if !handled[key] {
				out = append(out, key+"="+newVal)
				handled[key] = true
				changedKeys = append(changedKeys, key)
			}
			continue
		}
		out = append(out, line)
	}

	var remaining []string
	for k := range cleanSet {
		if !handled[k] {
			remaining = append(remaining, k)
		}
	}
	sort.Strings(remaining)
	for _, k := range remaining {
		out = append(out, k+"="+cleanSet[k])
		changedKeys = append(changedKeys, k)
	}
	sort.Strings(changedKeys)
	sort.Strings(removedKeys)
	return strings.Join(out, "\n"), changedKeys, removedKeys, nil
}

// ---- Project CRUD ----

func (e *Engine) toolUpdateProject(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	projectID := strings.TrimSpace(strArg(args, "project_id"))
	if projectID == "" {
		return nil, errors.New("project_id is required")
	}
	if err := e.ensureProjectWrite(ctx, u, projectID); err != nil {
		return nil, err
	}
	existing, err := e.store.GetProjectByID(ctx, projectID)
	if err != nil {
		return nil, err
	}
	name := existing.Name
	if v, ok := args["name"].(string); ok && strings.TrimSpace(v) != "" {
		name = strings.TrimSpace(v)
	}
	desc := existing.Description
	if v, ok := args["description"].(string); ok {
		desc = strings.TrimSpace(v)
	}
	if err := e.store.UpdateProject(ctx, projectID, name, desc); err != nil {
		return nil, err
	}
	return map[string]any{
		"status":      "updated",
		"project_id":  projectID,
		"name":        name,
		"description": desc,
	}, nil
}

func (e *Engine) toolDeleteProject(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to delete projects")
	}
	projectID := strings.TrimSpace(strArg(args, "project_id"))
	if projectID == "" {
		return nil, errors.New("project_id is required")
	}
	proj, err := e.store.GetProjectByID(ctx, projectID)
	if err != nil {
		return nil, err
	}
	services, err := e.store.ListServicesByProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for i := range services {
		if e.queue != nil {
			if err := e.queue.CleanupService(ctx, &services[i], false); err != nil {
				return nil, fmt.Errorf("project deletion incomplete; service %s: %w", services[i].Name, err)
			}
		} else {
			if err := e.store.DeleteService(ctx, services[i].ID); err != nil {
				return nil, err
			}
		}
	}
	if err := e.store.DeleteProject(ctx, projectID); err != nil {
		return nil, err
	}
	return map[string]any{
		"status":           "deleted",
		"project_id":       projectID,
		"name":             proj.Name,
		"services_removed": len(services),
	}, nil
}

// ---- Environments ----

func (e *Engine) toolListEnvironments(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	projectID := strings.TrimSpace(strArg(args, "project_id"))
	if projectID == "" {
		return nil, errors.New("project_id is required")
	}
	if err := e.ensureProjectRead(ctx, u, projectID); err != nil {
		return nil, err
	}
	envs, err := e.store.ListEnvironments(ctx, projectID)
	if err != nil {
		return nil, err
	}
	svcs, _ := e.store.ListServicesByProject(ctx, projectID)
	svcCountByEnv := map[string]int{}
	for _, sv := range svcs {
		svcCountByEnv[sv.EnvironmentID]++
	}
	out := make([]map[string]any, 0, len(envs))
	for _, env := range envs {
		sharedKeys := extractEnvKeys(env.SharedEnv)
		if sharedKeys == nil {
			sharedKeys = []string{}
		}
		sharedSvcs := env.SharedServiceIDs
		if sharedSvcs == nil {
			sharedSvcs = []string{}
		}
		out = append(out, map[string]any{
			"id":                 env.ID,
			"project_id":         env.ProjectID,
			"name":               env.Name,
			"service_count":      svcCountByEnv[env.ID],
			"shared_env_keys":    sharedKeys,
			"shared_service_ids": sharedSvcs,
			"created_at":         env.CreatedAt,
		})
	}
	return map[string]any{
		"project_id":   projectID,
		"count":        len(out),
		"environments": out,
	}, nil
}

func (e *Engine) toolCreateEnvironment(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	projectID := strings.TrimSpace(strArg(args, "project_id"))
	name := strings.TrimSpace(strArg(args, "name"))
	if projectID == "" || name == "" {
		return nil, errors.New("project_id and name are required")
	}
	if err := e.ensureProjectWrite(ctx, u, projectID); err != nil {
		return nil, err
	}
	if _, err := e.store.GetProjectByID(ctx, projectID); err != nil {
		return nil, err
	}

	req := CreateEnvironmentInput{
		Name:                name,
		SharedEnv:           strArg(args, "shared_env"),
		CloneFromEnvID:      strings.TrimSpace(strArg(args, "clone_from_env_id")),
		CloneServices:       boolArg(args, "clone_services", false),
		ConfirmHostBinds:    boolArg(args, "confirm_host_binds", false),
		ConfirmSharedConfig: boolArg(args, "confirm_shared_config", false),
	}

	if e.bridge != nil {
		payload, err := e.bridge.CreateProjectEnvironment(ctx, u, projectID, req)
		if err != nil {
			return nil, err
		}
		if env, ok := payload["environment"].(*store.Environment); ok && env != nil {
			payload["environment_id"] = env.ID
		}
		return payload, nil
	}

	if req.CloneFromEnvID != "" {
		return nil, errors.New("environment cloning requires full tinyPass server context")
	}
	env := &store.Environment{
		ProjectID: projectID,
		Name:      name,
		SharedEnv: req.SharedEnv,
	}
	if err := e.store.CreateEnvironment(ctx, env); err != nil {
		return nil, err
	}
	return map[string]any{
		"environment_id": env.ID,
		"environment": map[string]any{
			"id":         env.ID,
			"project_id": env.ProjectID,
			"name":       env.Name,
			"created_at": env.CreatedAt,
		},
	}, nil
}

func (e *Engine) toolUpdateEnvironment(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	projectID := strings.TrimSpace(strArg(args, "project_id"))
	envID := strings.TrimSpace(strArg(args, "environment_id"))
	if projectID == "" || envID == "" {
		return nil, errors.New("project_id and environment_id are required")
	}
	if err := e.ensureProjectWrite(ctx, u, projectID); err != nil {
		return nil, err
	}
	env, err := e.store.GetEnvironmentByID(ctx, envID)
	if err != nil || env.ProjectID != projectID {
		return nil, errors.New("environment not found in project")
	}

	if v, ok := args["name"].(string); ok && strings.TrimSpace(v) != "" {
		env.Name = strings.TrimSpace(v)
	}

	var changedEnvKeys, removedEnvKeys []string
	setMap := stringMapArg(args, "set_shared_env")
	unsetList := stringSliceArg(args, "unset_shared_env")
	if len(setMap) > 0 || len(unsetList) > 0 {
		updatedEnv, changed, removed, perr := patchEnvLines(env.SharedEnv, setMap, unsetList)
		if perr != nil {
			return nil, perr
		}
		env.SharedEnv = updatedEnv
		changedEnvKeys = changed
		removedEnvKeys = removed
	}

	if _, hasShared := args["shared_service_ids"]; hasShared {
		ids := stringSliceArg(args, "shared_service_ids")
		if len(ids) > 0 && !boolArg(args, "confirm_service_sharing", false) {
			return nil, errors.New("explicit cross-environment sharing confirmation (confirm_service_sharing=true) required")
		}
		if err := e.store.ReplaceEnvironmentServiceShares(ctx, env, ids); err != nil {
			return nil, err
		}
		env.SharedServiceIDs = ids
	}

	if err := e.store.UpdateEnvironment(ctx, env.ID, env.Name, env.SharedEnv); err != nil {
		return nil, err
	}
	return map[string]any{
		"status":             "updated",
		"project_id":         projectID,
		"environment_id":     env.ID,
		"name":               env.Name,
		"shared_env_keys":    extractEnvKeys(env.SharedEnv),
		"changed_env_keys":   changedEnvKeys,
		"removed_env_keys":   removedEnvKeys,
		"shared_service_ids": env.SharedServiceIDs,
	}, nil
}

func (e *Engine) toolDeleteEnvironment(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	projectID := strings.TrimSpace(strArg(args, "project_id"))
	envID := strings.TrimSpace(strArg(args, "environment_id"))
	if projectID == "" || envID == "" {
		return nil, errors.New("project_id and environment_id are required")
	}
	if err := e.ensureProjectWrite(ctx, u, projectID); err != nil {
		return nil, err
	}
	envs, err := e.store.ListEnvironments(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if len(envs) <= 1 {
		return nil, errors.New("project must retain at least one environment")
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
		return nil, errors.New("environment not found in project")
	}
	svcs, _ := e.store.ListServicesByProject(ctx, projectID)
	active := 0
	for _, sv := range svcs {
		if sv.EnvironmentID == envID {
			active++
		}
	}
	if active > 0 {
		return nil, fmt.Errorf("environment still has %d services; migrate or delete them before deleting environment", active)
	}
	if err := e.store.DeleteEnvironment(ctx, envID); err != nil {
		return nil, err
	}
	return map[string]any{
		"status":         "deleted",
		"project_id":     projectID,
		"environment_id": envID,
		"name":           target.Name,
	}, nil
}

// ---- Service Status, Incremental Env Patch, Delete, Deployments, Rollback Preview, Domain Update ----

func (e *Engine) toolGetServiceStatus(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	sv, err := e.store.GetServiceByID(ctx, strings.TrimSpace(strArg(args, "service_id")))
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	deps, err := e.store.ListDeployments(ctx, sv.ID, 10)
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(deps))
	for _, dep := range deps {
		rows = append(rows, map[string]any{
			"id":          dep.ID,
			"status":      dep.Status,
			"phase":       dep.Phase,
			"commit_sha":  dep.CommitSHA,
			"image_tag":   dep.ImageTag,
			"started_at":  dep.StartedAt,
			"finished_at": dep.FinishedAt,
		})
	}
	return map[string]any{
		"id":                    sv.ID,
		"project_id":            sv.ProjectID,
		"environment_id":        sv.EnvironmentID,
		"node_id":               sv.NodeID,
		"name":                  sv.Name,
		"type":                  sv.Type,
		"status":                sv.Status,
		"replicas":              sv.Replicas,
		"current_deployment_id": sv.CurrentDeploymentID,
		"deployments":           rows,
	}, nil
}

func (e *Engine) toolPatchServiceEnv(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	sv, err := e.store.GetServiceByID(ctx, strings.TrimSpace(strArg(args, "service_id")))
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	if sv.Status == "pending_cleanup" || sv.Status == "reconciling" || sv.Status == "deploying" {
		return nil, errors.New("service operation pending")
	}
	setMap := stringMapArg(args, "set")
	unsetList := stringSliceArg(args, "unset")
	if len(setMap) == 0 && len(unsetList) == 0 {
		return nil, errors.New("provide at least one entry in set or unset")
	}
	updated, changedKeys, removedKeys, err := patchEnvLines(sv.EnvVars, setMap, unsetList)
	if err != nil {
		return nil, err
	}
	sv.EnvVars = updated
	if err := e.store.UpdateService(ctx, sv); err != nil {
		return nil, err
	}

	var dep *store.Deployment
	if boolArg(args, "deploy_now", false) && e.queue != nil {
		dep, _ = e.queue.Enqueue(ctx, sv, "mcp", u.Email)
	}
	return map[string]any{
		"service_id":       sv.ID,
		"updated":          true,
		"changed_env_keys": changedKeys,
		"removed_env_keys": removedKeys,
		"total_env_keys":   len(extractEnvKeys(sv.EnvVars)),
		"deployment_id":    deploymentIDOrEmpty(dep),
	}, nil
}

func (e *Engine) toolDeleteService(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	sv, err := e.store.GetServiceByID(ctx, strings.TrimSpace(strArg(args, "service_id")))
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	detach := boolArg(args, "detach", false)
	if e.queue != nil {
		if err := e.queue.CleanupService(ctx, sv, detach); err != nil {
			return nil, err
		}
	} else {
		if err := e.store.DeleteService(ctx, sv.ID); err != nil {
			return nil, err
		}
	}
	if detach {
		return map[string]any{"status": "detached", "service_id": sv.ID, "name": sv.Name}, nil
	}
	if e.hub != nil {
		_ = e.hub.SyncNodeRoutes(ctx, sv.NodeID)
	}
	return map[string]any{"status": "deleted", "service_id": sv.ID, "name": sv.Name}, nil
}

func (e *Engine) toolListDeployments(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	serviceID := strings.TrimSpace(strArg(args, "service_id"))
	statusFilter := strings.ToLower(strings.TrimSpace(strArg(args, "status")))
	limit := intArg(args, "limit", 20)
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	var allowedServices map[string]bool
	if serviceID != "" {
		sv, err := e.store.GetServiceByID(ctx, serviceID)
		if err != nil {
			return nil, err
		}
		if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
			return nil, err
		}
	} else if !auth.IsAdmin(u) {
		projects, _ := e.store.ListProjectsForUser(ctx, u.ID, u.GlobalRole)
		projSet := make(map[string]bool, len(projects))
		for _, p := range projects {
			projSet[p.ID] = true
		}
		svcs, _ := e.store.ListAllServices(ctx, "")
		allowedServices = make(map[string]bool, len(svcs))
		for _, sv := range svcs {
			if projSet[sv.ProjectID] {
				allowedServices[sv.ID] = true
			}
		}
	}

	fetchLimit := limit
	if statusFilter != "" || allowedServices != nil {
		fetchLimit = min(limit*3, 200)
	}
	deps, err := e.store.ListDeployments(ctx, serviceID, fetchLimit)
	if err != nil {
		return nil, err
	}
	out := make([]store.Deployment, 0, len(deps))
	for _, d := range deps {
		if allowedServices != nil && !allowedServices[d.ServiceID] {
			continue
		}
		if statusFilter != "" && !strings.EqualFold(d.Status, statusFilter) {
			continue
		}
		out = append(out, d)
		if len(out) >= limit {
			break
		}
	}
	return map[string]any{
		"count":       len(out),
		"deployments": out,
	}, nil
}

func (e *Engine) toolCancelDeployment(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	depID := strings.TrimSpace(strArg(args, "deployment_id"))
	if depID == "" {
		return nil, errors.New("deployment_id is required")
	}
	dep, err := e.store.GetDeploymentByID(ctx, depID)
	if err != nil {
		return nil, err
	}
	if sv, serr := e.store.GetServiceByID(ctx, dep.ServiceID); serr == nil && sv != nil {
		if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
			return nil, err
		}
	} else if !auth.IsAdmin(u) {
		return nil, errors.New("write permission required")
	}
	if e.queue == nil {
		return nil, errors.New("deployment queue unavailable")
	}
	if err := e.queue.Cancel(ctx, depID); err != nil {
		return nil, err
	}
	return map[string]any{
		"status":        "cancelled",
		"deployment_id": depID,
		"service_id":    dep.ServiceID,
	}, nil
}

func (e *Engine) toolPreviewServiceRollback(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	sv, err := e.store.GetServiceByID(ctx, strings.TrimSpace(strArg(args, "service_id")))
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	if e.queue == nil {
		return nil, errors.New("deployment queue unavailable")
	}
	depID := strings.TrimSpace(strArg(args, "deployment_id"))
	var target *store.Deployment
	if depID != "" {
		d, derr := e.store.GetDeploymentByID(ctx, depID)
		if derr != nil || d.ServiceID != sv.ID || d.Status != "success" || d.ImageTag == "" {
			return nil, errors.New("invalid rollback target deployment_id")
		}
		target = d
	} else {
		d, derr := e.store.FindPreviousSuccessfulDeployment(ctx, sv.ID, sv.CurrentDeploymentID)
		if derr != nil {
			return nil, errors.New("no previous successful deployment image available for rollback")
		}
		target = d
	}
	preview, err := e.queue.PreviewRollback(ctx, sv, target.ID)
	if err != nil {
		return nil, err
	}
	preview["service_id"] = sv.ID
	preview["service_name"] = sv.Name
	preview["target_deployment_id"] = target.ID
	return preview, nil
}

func (e *Engine) toolUpdateDomain(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	domID := strings.TrimSpace(strArg(args, "domain_id"))
	if domID == "" {
		return nil, errors.New("domain_id is required")
	}
	dom, err := e.store.GetDomainByID(ctx, domID)
	if err != nil {
		return nil, err
	}
	if sv, serr := e.store.GetServiceByID(ctx, dom.ServiceID); serr == nil {
		if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
			return nil, err
		}
	} else if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required")
	}

	if v, ok := args["target_service"].(string); ok {
		dom.TargetService = strings.TrimSpace(v)
	}
	if _, ok := args["target_port"]; ok {
		p := intArg(args, "target_port", dom.TargetPort)
		if p <= 0 || p > 65535 {
			return nil, errors.New("target_port must be between 1 and 65535")
		}
		dom.TargetPort = p
	}
	if v, ok := args["path_prefix"].(string); ok {
		p := strings.TrimSpace(v)
		if p == "" {
			p = "/"
		}
		dom.PathPrefix = p
	}
	if v, ok := args["https_enabled"].(bool); ok {
		dom.HTTPSEnabled = v
	}
	if v, ok := args["force_https"].(bool); ok {
		dom.ForceHTTPS = v
	}
	if rawH, ok := args["custom_headers"].(map[string]any); ok {
		hdrs := make(map[string]string, len(rawH))
		for k, v := range rawH {
			if s, ok := v.(string); ok {
				hdrs[k] = s
			}
		}
		dom.CustomHeaders = hdrs
	}
	if v, ok := args["ip_allowlist"].(string); ok {
		dom.IPAllowlist = strings.TrimSpace(v)
	}
	if v, ok := args["ip_denylist"].(string); ok {
		dom.IPDenylist = strings.TrimSpace(v)
	}
	if _, ok := args["rate_limit_rps"]; ok {
		r := intArg(args, "rate_limit_rps", dom.RateLimitRPS)
		if r < 0 {
			r = 0
		}
		dom.RateLimitRPS = r
	}
	if v, ok := args["redirect_url"].(string); ok {
		dom.RedirectURL = strings.TrimSpace(v)
	}
	if _, ok := args["redirect_code"]; ok {
		dom.RedirectCode = intArg(args, "redirect_code", dom.RedirectCode)
	}
	if boolArg(args, "clear_basic_auth", false) {
		dom.BasicAuthUser = ""
		dom.BasicAuthPass = ""
		dom.HasBasicAuth = false
	}
	if boolArg(args, "clear_custom_cert", false) {
		dom.CustomCertPEM = ""
		dom.CustomKeyPEM = ""
		dom.HasCustomCert = false
	}

	if err := e.store.UpdateDomain(ctx, dom); err != nil {
		return nil, err
	}
	if e.hub != nil {
		_ = e.hub.SyncNodeRoutes(ctx, dom.NodeID)
	}
	return map[string]any{"status": "updated", "domain": dom}, nil
}

// ---- Common Map/Slice Arg Helpers ----

func stringMapArg(m map[string]any, k string) map[string]string {
	raw, ok := m[k].(map[string]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make(map[string]string, len(raw))
	for key, val := range raw {
		if s, ok := val.(string); ok {
			out[key] = s
		}
	}
	return out
}

func stringSliceArg(m map[string]any, k string) []string {
	raw, ok := m[k].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}
