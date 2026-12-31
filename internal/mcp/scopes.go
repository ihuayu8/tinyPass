package mcp

import (
	"context"
	"errors"
	"strings"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/store"
)

func scopedToolPermission(name string) (perm string, write bool) {
	switch name {
	case "list_projects", "list_services", "get_service_status", "get_service_tasks", "list_deployments", "preview_service_rollback":
		return "inspect", false
	case "get_service_detail":
		return "secrets", false
	case "get_service_logs", "get_deployment_logs":
		return "logs", false
	case "deploy_service", "cancel_deployment":
		return "deploy", true
	case "rollback_service", "scale_service", "update_service", "patch_service_env", "service_action":
		return "change", true
	case "delete_service":
		return "delete", true
	default:
		return "", false
	}
}
func scopedToolVisible(ctx context.Context, name string) bool {
	p, err := auth.ParseTokenScope(auth.AuditMetaFromContext(ctx).TokenScope)
	if err != nil {
		return false
	}
	if p == nil {
		return true
	}
	perm, _ := scopedToolPermission(name)
	if perm == "" || !p.Has(perm) {
		return false
	}
	if name == "list_projects" || name == "list_services" {
		return p.ServiceID == ""
	}
	return true
}
func (e *Engine) authorizeScopedTool(ctx context.Context, u *store.User, name string, args map[string]any) error {
	p, err := auth.ParseTokenScope(auth.AuditMetaFromContext(ctx).TokenScope)
	if err != nil {
		return errors.New("invalid API token scope")
	}
	if p == nil {
		return nil
	}
	denied := errors.New("API token scope does not allow this tool or target")
	if !scopedToolVisible(ctx, name) {
		return denied
	}
	if name == "list_projects" || name == "list_services" {
		return nil
	}
	serviceID := strings.TrimSpace(strArg(args, "service_id"))
	if name == "list_deployments" && serviceID == "" {
		if p.ServiceID == "" {
			return nil
		}
		return denied
	}
	if (name == "get_deployment_logs" || name == "cancel_deployment") && strArg(args, "deployment_id") != "" {
		dep, err := e.store.GetDeploymentByID(ctx, strArg(args, "deployment_id"))
		if err != nil {
			return denied
		}
		if serviceID != "" && serviceID != dep.ServiceID {
			return denied
		}
		serviceID = dep.ServiceID
	}
	if name == "deploy_service" && strings.TrimSpace(strArg(args, "promote_deployment_id")) != "" {
		return denied
	}
	if (name == "update_service" || name == "patch_service_env") && boolArg(args, "deploy_now", false) && !p.Has("deploy") {
		return denied
	}
	if name == "get_service_logs" && strArg(args, "task_id") != "" {
		return denied
	}
	sv, err := e.store.GetServiceByID(ctx, serviceID)
	if err != nil || !p.Matches(sv) {
		return denied
	}
	if err := e.ensureProjectRead(ctx, u, sv.ProjectID); err != nil {
		return denied
	}
	perm, write := scopedToolPermission(name)
	if perm == "secrets" {
		if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
			return denied
		}
	}
	if write {
		if err := e.ensureProjectWrite(ctx, u, sv.ProjectID); err != nil {
			return denied
		}
		if p.RequireConfirmation {
			if confirmed, ok := args["confirm_change"].(bool); !ok || !confirmed {
				return errors.New("explicit change confirmation required")
			}
		}
	}
	return nil
}
