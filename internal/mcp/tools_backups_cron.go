package mcp

import (
	"context"
	"errors"
	"strings"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/backup"
	"github.com/tinypass/tinypass/internal/store"
)

func (e *Engine) registerBackupAndCronTools() {
	// ---- Business Cron Jobs ----

	e.addTool(ToolDef{
		Name:        "list_cron_jobs",
		Description: "List configured business cron jobs across accessible projects, optionally filtered by project_id or service_id, including schedule, last run status, and next run time.",
		InputSchema: objSchema(map[string]any{
			"project_id": strProp("Optional project ID filter"),
			"service_id": strProp("Optional service ID filter"),
		}, nil),
		Handler: e.toolListCronJobs,
	})

	e.addTool(ToolDef{
		Name:        "list_cron_runs",
		Description: "List recent execution history (status, exit_code, duration_ms, error_msg, and truncated stdout/stderr output) for a specific cron job.",
		InputSchema: objSchema(map[string]any{
			"cron_job_id": strProp("Cron job ID (required)"),
			"limit":       intProp("Maximum run records to return (default 20, max 50)"),
		}, []string{"cron_job_id"}),
		Handler: e.toolListCronRuns,
	})

	e.addTool(ToolDef{
		Name:        "create_cron_job",
		Description: "Create a scheduled cron job in a project: either 'exec' mode (runs command inside a target service container) or 'container' mode (runs a one-shot container with specified image).",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"project_id":     strProp("Project ID (optional when service_id is provided)"),
			"service_id":     strProp("Target service ID (required for mode='exec')"),
			"node_id":        strProp("Optional target node ID (inferred from service_id or online default node)"),
			"name":           strProp("Cron job name (required)"),
			"mode":           enumProp("Execution mode (default 'exec')", []string{"exec", "container"}),
			"cron_expr":      strProp("Standard 5-field cron expression or macro e.g. '0 2 * * *', '@daily', '@every 15m' (required)"),
			"command":        strProp("Shell command to run (required)"),
			"image":          strProp("Docker image for mode='container' (defaults to service's image when service_id is set)"),
			"enabled":        boolProp("Enable schedule immediately (default true)"),
			"timeout_sec":    intProp("Execution timeout in seconds (default 300)"),
			"notify_on_fail": boolProp("Dispatch failure notification to configured channels (default true)"),
		}, []string{"name", "cron_expr", "command"}),
		Handler: e.toolCreateCronJob,
	})

	e.addTool(ToolDef{
		Name:        "update_cron_job",
		Description: "Update an existing cron job's name, schedule (cron_expr), command, mode, image, enabled state, timeout_sec, or notify_on_fail.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"cron_job_id":    strProp("Cron job ID to update (required)"),
			"name":           strProp("Optional new name"),
			"service_id":     strProp("Optional bound service ID"),
			"node_id":        strProp("Optional node ID"),
			"mode":           enumProp("Optional execution mode", []string{"exec", "container"}),
			"cron_expr":      strProp("Optional new cron expression"),
			"command":        strProp("Optional new command"),
			"image":          strProp("Optional container image"),
			"enabled":        boolProp("Optional enable/disable toggle"),
			"timeout_sec":    intProp("Optional execution timeout in seconds"),
			"notify_on_fail": boolProp("Optional fail notification toggle"),
		}, []string{"cron_job_id"}),
		Handler: e.toolUpdateCronJob,
	})

	e.addTool(ToolDef{
		Name:        "delete_cron_job",
		Description: "Delete a scheduled cron job by ID.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"cron_job_id": strProp("Cron job ID to delete (required)"),
		}, []string{"cron_job_id"}),
		Handler: e.toolDeleteCronJob,
	})

	e.addTool(ToolDef{
		Name:        "run_cron_job",
		Description: "Manually trigger an immediate asynchronous execution of a cron job and return its run_id.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"cron_job_id": strProp("Cron job ID to run now (required)"),
		}, []string{"cron_job_id"}),
		Handler: e.toolRunCronJob,
	})

	// ---- Database / Volume Backups & Platform Control-Plane Backups ----

	e.addTool(ToolDef{
		Name:        "list_backup_storages",
		Description: "List configured external backup storages (S3-compatible endpoints, regions, buckets, prefixes; secret keys are never returned).",
		InputSchema: objSchema(nil, nil),
		Handler:     e.toolListBackupStorages,
	})

	e.addTool(ToolDef{
		Name:        "test_backup_storage",
		Description: "Test live S3 connectivity and credentials for a saved backup storage by storage_id (admin only).",
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"storage_id": strProp("Saved backup storage ID from list_backup_storages (required)"),
		}, []string{"storage_id"}),
		Handler: e.toolTestBackupStorage,
	})

	e.addTool(ToolDef{
		Name:        "list_backup_policies",
		Description: "List scheduled backup policies for accessible services (optionally filtered by service_id).",
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Optional service ID filter"),
		}, nil),
		Handler: e.toolListBackupPolicies,
	})

	e.addTool(ToolDef{
		Name:        "create_backup_policy",
		Description: "Create a scheduled automated backup policy for a database or stateful service.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"service_id":      strProp("Target service ID (required)"),
			"storage_id":      strProp("Optional external S3 backup storage ID (empty = local control-plane disk)"),
			"interval_hours":  intProp("Backup interval in hours (e.g. 6, 12, 24, 168; default 24)"),
			"retention_count": intProp("Number of recent backup snapshots to retain (default 7)"),
		}, []string{"service_id"}),
		Handler: e.toolCreateBackupPolicy,
	})

	e.addTool(ToolDef{
		Name:        "toggle_backup_policy",
		Description: "Enable or disable a scheduled backup policy by ID (admin only).",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"policy_id": strProp("Backup policy ID (required)"),
			"enabled":   boolProp("Desired enabled state (required)"),
		}, []string{"policy_id", "enabled"}),
		Handler: e.toolToggleBackupPolicy,
	})

	e.addTool(ToolDef{
		Name:        "delete_backup_policy",
		Description: "Delete a scheduled backup policy by ID (admin only).",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"policy_id": strProp("Backup policy ID (required)"),
		}, []string{"policy_id"}),
		Handler: e.toolDeleteBackupPolicy,
	})

	e.addTool(ToolDef{
		Name:        "list_backup_records",
		Description: "List recent backup snapshot records for a service or across accessible services (filename, size, status, error, timestamps).",
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Optional service ID filter"),
			"limit":      intProp("Maximum records to return (default 30, max 100)"),
		}, nil),
		Handler: e.toolListBackupRecords,
	})

	e.addTool(ToolDef{
		Name:        "run_service_backup",
		Description: "Immediately execute a backup snapshot for a managed database (logical dump) or persistent-volume service (tar.gz archive), optionally uploading to an S3 storage_id.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"service_id": strProp("Service ID to back up (required)"),
			"storage_id": strProp("Optional external S3 backup storage ID (empty = local storage)"),
		}, []string{"service_id"}),
		Handler: e.toolRunServiceBackup,
	})

	e.addTool(ToolDef{
		Name:        "restore_service_backup",
		Description: "Restore a successful backup record into a separate empty target database (recommended: pass target_service_id) or explicitly in-place (allow_in_place=true). Redis requires offline recovery and is rejected.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"record_id":         strProp("Successful backup record ID from list_backup_records (required)"),
			"target_service_id": strProp("Recommended: target empty database service ID of the same engine in the same project"),
			"allow_in_place":    boolProp("Set true only when explicitly overwriting the source database in-place without target_service_id"),
		}, []string{"record_id"}),
		Handler: e.toolRestoreServiceBackup,
	})

	e.addTool(ToolDef{
		Name:        "delete_backup_record",
		Description: "Delete a backup snapshot record and its stored local/S3 archive.",
		Mutating:    true,
		InputSchema: objSchema(map[string]any{
			"record_id": strProp("Backup record ID to delete (required)"),
		}, []string{"record_id"}),
		Handler: e.toolDeleteBackupRecord,
	})

	e.addTool(ToolDef{
		Name:        "get_platform_backups",
		Description: "Inspect tinyPass control-plane backup policy, running state, next scheduled run, DB size, and recent platform backup snapshots (admin only).",
		AdminOnly:   true,
		InputSchema: objSchema(nil, nil),
		Handler:     e.toolGetPlatformBackups,
	})

	e.addTool(ToolDef{
		Name:        "run_platform_backup",
		Description: "Trigger an immediate control-plane metadata & optional TLS certificates backup snapshot (owner only).",
		Mutating:    true,
		AdminOnly:   true,
		InputSchema: objSchema(map[string]any{
			"storage_id":    strProp("Optional external S3 backup storage ID (defaults to configured policy storage)"),
			"include_certs": boolProp("Include ACME TLS certificate cache in the snapshot (defaults to configured policy)"),
			"note":          strProp("Optional snapshot note"),
		}, nil),
		Handler: e.toolRunPlatformBackup,
	})
}

// ---- Cron Job Implementations ----

func (e *Engine) toolListCronJobs(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	projectID := strings.TrimSpace(strArg(args, "project_id"))
	serviceID := strings.TrimSpace(strArg(args, "service_id"))

	if serviceID != "" {
		sv, err := e.store.GetServiceByID(ctx, serviceID)
		if err != nil {
			return nil, err
		}
		if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
			return nil, err
		}
	} else if projectID != "" {
		if err := e.ensureProjectRead(ctx, u, projectID); err != nil {
			return nil, err
		}
	}

	jobs, err := e.store.ListCronJobs(ctx, projectID, serviceID)
	if err != nil {
		return nil, err
	}
	filtered := make([]store.CronJob, 0, len(jobs))
	for _, j := range jobs {
		if j.ProjectID == "" || e.ensureProjectRead(ctx, u, j.ProjectID) == nil {
			filtered = append(filtered, j)
		}
	}
	return map[string]any{
		"count":     len(filtered),
		"cron_jobs": filtered,
	}, nil
}

func (e *Engine) toolListCronRuns(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	jobID := strings.TrimSpace(strArg(args, "cron_job_id"))
	if jobID == "" {
		return nil, errors.New("cron_job_id is required")
	}
	job, err := e.store.GetCronJobByID(ctx, jobID)
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectRead(ctx, u, job.ProjectID); err != nil {
		return nil, err
	}
	limit := intArg(args, "limit", 20)
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	runs, err := e.store.ListCronRuns(ctx, jobID, limit)
	if err != nil {
		return nil, err
	}
	for i := range runs {
		if len(runs[i].Output) > 4000 {
			runs[i].Output = "...(truncated)...\n" + runs[i].Output[len(runs[i].Output)-4000:]
		}
	}
	return map[string]any{
		"cron_job_id": job.ID,
		"job_name":    job.Name,
		"cron_expr":   job.CronExpr,
		"count":       len(runs),
		"runs":        runs,
	}, nil
}

func (e *Engine) toolCreateCronJob(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	name := strings.TrimSpace(strArg(args, "name"))
	cronExpr := strings.TrimSpace(strArg(args, "cron_expr"))
	command := strings.TrimSpace(strArg(args, "command"))
	if name == "" || cronExpr == "" || command == "" {
		return nil, errors.New("name, cron_expr, and command are required")
	}
	mode := strings.ToLower(strings.TrimSpace(strArg(args, "mode")))
	if mode == "" {
		mode = "exec"
	}
	if mode != "exec" && mode != "container" {
		return nil, errors.New("mode must be exec or container")
	}

	var nextRunAt int64
	if e.bridge != nil {
		nr, err := e.bridge.NextCronRunUnix(cronExpr)
		if err != nil {
			return nil, errors.New("invalid cron_expr: " + err.Error())
		}
		nextRunAt = nr
	}

	projectID := strings.TrimSpace(strArg(args, "project_id"))
	serviceID := strings.TrimSpace(strArg(args, "service_id"))
	nodeID := strings.TrimSpace(strArg(args, "node_id"))
	image := strings.TrimSpace(strArg(args, "image"))

	if serviceID != "" {
		sv, err := e.store.GetServiceByID(ctx, serviceID)
		if err != nil {
			return nil, err
		}
		projectID = sv.ProjectID
		if nodeID == "" {
			nodeID = sv.NodeID
		}
		if mode == "container" && image == "" {
			image = sv.Image
		}
	}
	if mode == "exec" && serviceID == "" {
		return nil, errors.New("service_id is required when mode='exec'")
	}
	if mode == "container" && image == "" {
		return nil, errors.New("image is required when mode='container'")
	}
	if projectID == "" {
		return nil, errors.New("project_id is required")
	}
	if err := e.ensureProjectWrite(ctx, u, projectID); err != nil {
		return nil, err
	}
	if nodeID == "" {
		if resolved, err := e.resolveDefaultNodeID(ctx, ""); err == nil {
			nodeID = resolved
		}
	}

	job := &store.CronJob{
		ProjectID:    projectID,
		ServiceID:    serviceID,
		NodeID:       nodeID,
		Name:         name,
		Mode:         mode,
		CronExpr:     cronExpr,
		Command:      command,
		Image:        image,
		Enabled:      boolArg(args, "enabled", true),
		TimeoutSec:   intArg(args, "timeout_sec", 300),
		NotifyOnFail: boolArg(args, "notify_on_fail", true),
		NextRunAt:    nextRunAt,
	}
	if err := e.store.CreateCronJob(ctx, job); err != nil {
		return nil, err
	}
	return map[string]any{
		"cron_job_id": job.ID,
		"cron_job":    job,
	}, nil
}

func (e *Engine) toolUpdateCronJob(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	jobID := strings.TrimSpace(strArg(args, "cron_job_id"))
	if jobID == "" {
		return nil, errors.New("cron_job_id is required")
	}
	job, err := e.store.GetCronJobByID(ctx, jobID)
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectWrite(ctx, u, job.ProjectID); err != nil {
		return nil, err
	}

	if v, ok := args["name"].(string); ok && strings.TrimSpace(v) != "" {
		job.Name = strings.TrimSpace(v)
	}
	if v, ok := args["mode"].(string); ok && strings.TrimSpace(v) != "" {
		m := strings.ToLower(strings.TrimSpace(v))
		if m != "exec" && m != "container" {
			return nil, errors.New("mode must be exec or container")
		}
		job.Mode = m
	}
	if v, ok := args["service_id"].(string); ok {
		job.ServiceID = strings.TrimSpace(v)
		if job.ServiceID != "" {
			if sv, serr := e.store.GetServiceByID(ctx, job.ServiceID); serr == nil && sv != nil {
				if sv.ProjectID != job.ProjectID {
					return nil, errors.New("service_id does not belong to cron job's project")
				}
				job.NodeID = sv.NodeID
			}
		}
	}
	if v, ok := args["node_id"].(string); ok && strings.TrimSpace(v) != "" {
		job.NodeID = strings.TrimSpace(v)
	}
	if v, ok := args["command"].(string); ok && strings.TrimSpace(v) != "" {
		job.Command = strings.TrimSpace(v)
	}
	if v, ok := args["image"].(string); ok {
		job.Image = strings.TrimSpace(v)
	}
	if _, ok := args["timeout_sec"]; ok {
		job.TimeoutSec = intArg(args, "timeout_sec", job.TimeoutSec)
	}
	if v, ok := args["notify_on_fail"].(bool); ok {
		job.NotifyOnFail = v
	}
	if v, ok := args["enabled"].(bool); ok {
		job.Enabled = v
	}
	if v, ok := args["cron_expr"].(string); ok {
		expr := strings.TrimSpace(v)
		if expr == "" {
			return nil, errors.New("cron_expr cannot be empty")
		}
		if e.bridge != nil {
			nr, err := e.bridge.NextCronRunUnix(expr)
			if err != nil {
				return nil, errors.New("invalid cron_expr: " + err.Error())
			}
			job.NextRunAt = nr
		}
		job.CronExpr = expr
	} else if job.Enabled && job.NextRunAt == 0 && e.bridge != nil {
		if nr, err := e.bridge.NextCronRunUnix(job.CronExpr); err == nil {
			job.NextRunAt = nr
		}
	}
	if err := e.store.UpdateCronJob(ctx, job); err != nil {
		return nil, err
	}
	return map[string]any{
		"status":      "updated",
		"cron_job_id": job.ID,
		"cron_job":    job,
	}, nil
}

func (e *Engine) toolDeleteCronJob(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	jobID := strings.TrimSpace(strArg(args, "cron_job_id"))
	if jobID == "" {
		return nil, errors.New("cron_job_id is required")
	}
	job, err := e.store.GetCronJobByID(ctx, jobID)
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectWrite(ctx, u, job.ProjectID); err != nil {
		return nil, err
	}
	if err := e.store.DeleteCronJob(ctx, jobID); err != nil {
		return nil, err
	}
	return map[string]any{"status": "deleted", "cron_job_id": jobID, "name": job.Name}, nil
}

func (e *Engine) toolRunCronJob(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	jobID := strings.TrimSpace(strArg(args, "cron_job_id"))
	if jobID == "" {
		return nil, errors.New("cron_job_id is required")
	}
	job, err := e.store.GetCronJobByID(ctx, jobID)
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectWrite(ctx, u, job.ProjectID); err != nil {
		return nil, err
	}
	if e.bridge == nil {
		return nil, errors.New("cron execution requires full tinyPass server context")
	}
	run, err := e.bridge.TriggerCronJobNow(ctx, job)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"status":      "accepted",
		"cron_job_id": job.ID,
		"run":         run,
	}, nil
}

// ---- Backup Implementations ----

func (e *Engine) accessibleServiceSet(ctx context.Context, u *store.User) map[string]bool {
	if auth.IsAdmin(u) {
		return nil // nil means unrestricted
	}
	projects, _ := e.store.ListProjectsForUser(ctx, u.ID, u.GlobalRole)
	projSet := make(map[string]bool, len(projects))
	for _, p := range projects {
		projSet[p.ID] = true
	}
	svcs, _ := e.store.ListAllServices(ctx, "")
	allowed := make(map[string]bool, len(svcs))
	for _, sv := range svcs {
		if projSet[sv.ProjectID] {
			allowed[sv.ID] = true
		}
	}
	return allowed
}

func (e *Engine) toolListBackupStorages(ctx context.Context, _ *store.User, _ map[string]any) (any, error) {
	list, err := e.store.ListBackupStorages(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		list[i].SecretKey = ""
	}
	return map[string]any{"count": len(list), "storages": list}, nil
}

func (e *Engine) toolTestBackupStorage(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to test backup storages")
	}
	storageID := strings.TrimSpace(strArg(args, "storage_id"))
	if storageID == "" {
		return nil, errors.New("storage_id is required")
	}
	if e.bridge == nil {
		return nil, errors.New("backup storage test requires full tinyPass server context")
	}
	bucket, err := e.bridge.TestBackupStorage(ctx, storageID)
	if err != nil {
		return map[string]any{"ok": false, "storage_id": storageID, "bucket": bucket, "error": err.Error()}, nil
	}
	return map[string]any{"ok": true, "storage_id": storageID, "bucket": bucket}, nil
}

func (e *Engine) toolListBackupPolicies(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	serviceID := strings.TrimSpace(strArg(args, "service_id"))
	if serviceID != "" {
		sv, err := e.store.GetServiceByID(ctx, serviceID)
		if err != nil {
			return nil, err
		}
		if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
			return nil, err
		}
	}
	list, err := e.store.ListBackupPolicies(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	allowed := e.accessibleServiceSet(ctx, u)
	out := make([]store.BackupPolicy, 0, len(list))
	for _, p := range list {
		if allowed != nil && !allowed[p.ServiceID] {
			continue
		}
		out = append(out, p)
	}
	return map[string]any{"count": len(out), "policies": out}, nil
}

func (e *Engine) toolCreateBackupPolicy(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	serviceID := strings.TrimSpace(strArg(args, "service_id"))
	if serviceID == "" {
		return nil, errors.New("service_id is required")
	}
	sv, err := e.store.GetServiceByID(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	storageID := strings.TrimSpace(strArg(args, "storage_id"))
	if storageID != "" {
		if _, err := e.store.GetBackupStorageByID(ctx, storageID); err != nil {
			return nil, errors.New("backup storage not found")
		}
	}
	pol := &store.BackupPolicy{
		ServiceID:      sv.ID,
		StorageID:      storageID,
		IntervalHours:  intArg(args, "interval_hours", 24),
		RetentionCount: intArg(args, "retention_count", 7),
		Enabled:        true,
	}
	if err := e.store.CreateBackupPolicy(ctx, pol); err != nil {
		return nil, err
	}
	return map[string]any{"policy_id": pol.ID, "service_id": sv.ID, "policy": pol}, nil
}

func (e *Engine) toolToggleBackupPolicy(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to toggle backup policies")
	}
	id := strings.TrimSpace(strArg(args, "policy_id"))
	if id == "" {
		return nil, errors.New("policy_id is required")
	}
	enabled, ok := args["enabled"].(bool)
	if !ok {
		return nil, errors.New("enabled boolean is required")
	}
	if err := e.store.ToggleBackupPolicy(ctx, id, enabled); err != nil {
		return nil, err
	}
	return map[string]any{"policy_id": id, "enabled": enabled}, nil
}

func (e *Engine) toolDeleteBackupPolicy(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to delete backup policies")
	}
	id := strings.TrimSpace(strArg(args, "policy_id"))
	if id == "" {
		return nil, errors.New("policy_id is required")
	}
	if err := e.store.DeleteBackupPolicy(ctx, id); err != nil {
		return nil, err
	}
	return map[string]any{"status": "deleted", "policy_id": id}, nil
}

func (e *Engine) toolListBackupRecords(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	serviceID := strings.TrimSpace(strArg(args, "service_id"))
	if serviceID != "" {
		sv, err := e.store.GetServiceByID(ctx, serviceID)
		if err != nil {
			return nil, err
		}
		if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
			return nil, err
		}
	}
	limit := intArg(args, "limit", 30)
	if limit <= 0 {
		limit = 30
	}
	if limit > 100 {
		limit = 100
	}
	list, err := e.store.ListBackupRecords(ctx, serviceID, limit)
	if err != nil {
		return nil, err
	}
	allowed := e.accessibleServiceSet(ctx, u)
	out := make([]store.BackupRecord, 0, len(list))
	for _, rec := range list {
		if allowed != nil && !allowed[rec.ServiceID] {
			continue
		}
		out = append(out, rec)
	}
	return map[string]any{"count": len(out), "records": out}, nil
}

func (e *Engine) toolRunServiceBackup(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	serviceID := strings.TrimSpace(strArg(args, "service_id"))
	if serviceID == "" {
		return nil, errors.New("service_id is required")
	}
	sv, err := e.store.GetServiceByID(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	if e.bridge == nil {
		return nil, errors.New("service backup requires full tinyPass server context")
	}
	storageID := strings.TrimSpace(strArg(args, "storage_id"))
	rec, err := e.bridge.RunServiceBackup(ctx, sv, storageID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"record_id":  rec.ID,
		"service_id": sv.ID,
		"status":     rec.Status,
		"record":     rec,
	}, nil
}

func (e *Engine) toolRestoreServiceBackup(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	recordID := strings.TrimSpace(strArg(args, "record_id"))
	if recordID == "" {
		return nil, errors.New("record_id is required")
	}
	rec, err := e.store.GetBackupRecordByID(ctx, recordID)
	if err != nil {
		return nil, err
	}
	sv, err := e.store.GetServiceByID(ctx, rec.ServiceID)
	if err != nil {
		return nil, err
	}
	if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
		return nil, err
	}
	targetServiceID := strings.TrimSpace(strArg(args, "target_service_id"))
	allowInPlace := boolArg(args, "allow_in_place", false)
	if sv.Type == "database" {
		if !backup.SupportsDatabaseRestore(sv.DBEngine) {
			return nil, errors.New("online restore is not supported for this database engine; download for offline recovery")
		}
		if targetServiceID == "" && !allowInPlace {
			return nil, errors.New("specify target_service_id (recommended empty database) or explicitly set allow_in_place=true")
		}
	}
	if targetServiceID != "" {
		target, err := e.store.GetServiceByID(ctx, targetServiceID)
		if err != nil || target.ProjectID != sv.ProjectID || e.ensureProjectWrite(ctx, u, target.ProjectID) != nil {
			return nil, errors.New("target_service_id is not available in the same project")
		}
	}
	if e.bridge == nil {
		return nil, errors.New("backup restore requires full tinyPass server context")
	}
	if err := e.bridge.RestoreServiceBackup(ctx, rec.ID, targetServiceID); err != nil {
		return nil, err
	}
	return map[string]any{
		"status":            "restored",
		"record_id":         rec.ID,
		"service_id":        sv.ID,
		"target_service_id": targetServiceID,
	}, nil
}

func (e *Engine) toolDeleteBackupRecord(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	recordID := strings.TrimSpace(strArg(args, "record_id"))
	if recordID == "" {
		return nil, errors.New("record_id is required")
	}
	rec, err := e.store.GetBackupRecordByID(ctx, recordID)
	if err != nil {
		return nil, err
	}
	if sv, serr := e.store.GetServiceByID(ctx, rec.ServiceID); serr == nil {
		if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
			return nil, err
		}
	} else if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required")
	}
	if e.bridge != nil {
		if err := e.bridge.DeleteBackupRecord(ctx, rec.ID); err != nil {
			return nil, err
		}
	} else if err := e.store.DeleteBackupRecord(ctx, rec.ID); err != nil {
		return nil, err
	}
	return map[string]any{"status": "deleted", "record_id": rec.ID, "filename": rec.Filename}, nil
}

func (e *Engine) toolGetPlatformBackups(ctx context.Context, u *store.User, _ map[string]any) (any, error) {
	if !auth.IsAdmin(u) {
		return nil, errors.New("admin permission required to view platform backups")
	}
	if e.bridge == nil {
		records, err := e.store.ListPlatformBackups(ctx, 50)
		if err != nil {
			return nil, err
		}
		return map[string]any{"records": records}, nil
	}
	return e.bridge.GetPlatformBackups(ctx)
}

func (e *Engine) toolRunPlatformBackup(ctx context.Context, u *store.User, args map[string]any) (any, error) {
	if !auth.IsOwner(u) {
		return nil, errors.New("owner permission required to trigger platform control-plane backups")
	}
	if e.bridge == nil {
		return nil, errors.New("platform backup requires full tinyPass server context")
	}
	var storageID *string
	if v, ok := args["storage_id"].(string); ok {
		s := strings.TrimSpace(v)
		storageID = &s
	}
	var incCerts *bool
	if v, ok := args["include_certs"].(bool); ok {
		b := v
		incCerts = &b
	}
	rec, err := e.bridge.RunPlatformBackupNow(ctx, storageID, incCerts, strArg(args, "note"))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"record_id": rec.ID,
		"status":    rec.Status,
		"record":    rec,
	}, nil
}
