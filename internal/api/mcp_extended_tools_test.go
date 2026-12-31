package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/notify"
	"github.com/tinypass/tinypass/internal/store"
)

func TestMCPExtendedToolsEndToEnd(t *testing.T) {
	s, st, _, localID, ownerToken := setupNodeVisibilityServer(t, true)
	s.SetNotifyService(notify.NewService(st, s.logger))

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	// Create a non-admin member user.
	member := &store.User{Email: "dev@tinypass.local", Name: "Dev", PasswordHash: "x", GlobalRole: "member"}
	if err := st.CreateUser(ctx, member); err != nil {
		t.Fatal(err)
	}
	const memberToken = "tp_mcpextmember1234567890abcdef12"
	if err := st.CreateAPIToken(ctx, &store.APIToken{
		UserID:    member.ID,
		Name:      "dev",
		Prefix:    memberToken[:10],
		TokenHash: crypto.HashToken(memberToken),
		Scope:     "full",
	}); err != nil {
		t.Fatal(err)
	}

	router := s.Router()

	callMCP := func(token, method string, params map[string]any) (int, map[string]any, string) {
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  method,
			"params":  params,
		})
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/mcp", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out, rr.Body.String()
	}

	callTool := func(token, name string, args map[string]any) (bool, map[string]any, string) {
		code, out, rawBody := callMCP(token, "tools/call", map[string]any{"name": name, "arguments": args})
		if code != http.StatusOK {
			t.Fatalf("tool %s HTTP %d: %s", name, code, rawBody)
		}
		res := out["result"].(map[string]any)
		isErr, _ := res["isError"].(bool)
		content := res["content"].([]any)
		text := content[0].(map[string]any)["text"].(string)
		var parsed map[string]any
		_ = json.Unmarshal([]byte(text), &parsed)
		return isErr, parsed, text
	}

	// 1. Role filtering on tools/list & create_project admin RBAC parity.
	_, listOut, _ := callMCP(memberToken, "tools/list", nil)
	memberTools := listOut["result"].(map[string]any)["tools"].([]any)
	for _, rawT := range memberTools {
		nm := rawT.(map[string]any)["name"].(string)
		if nm == "create_project" || nm == "get_system_settings" || nm == "scan_migrate_apps" {
			t.Fatalf("non-admin tools/list should hide admin-only tool %s", nm)
		}
	}
	isErr, _, text := callTool(memberToken, "create_project", map[string]any{"name": "member-forbidden", "confirm_change": true})
	if !isErr || !strings.Contains(strings.ToLower(text), "admin") {
		t.Fatalf("expected create_project to require admin permission, got isErr=%v text=%s", isErr, text)
	}

	// 2. Project + Multi-Environment lifecycle + Template deployment closure.
	isErr, projOut, text := callTool(ownerToken, "create_project", map[string]any{"name": "ext-proj", "description": "desc", "confirm_change": true})
	if isErr {
		t.Fatalf("create_project failed: %s", text)
	}
	projectID := projOut["id"].(string)
	prodEnvID := projOut["environment_id"].(string)
	if projectID == "" || prodEnvID == "" {
		t.Fatalf("create_project must return id and environment_id: %s", text)
	}

	// list_projects must expose environments with IDs.
	isErr, _, text = callTool(ownerToken, "list_projects", nil)
	if isErr || !strings.Contains(text, prodEnvID) {
		t.Fatalf("list_projects missing environment_id %s: %s", prodEnvID, text)
	}

	// update_project
	isErr, _, text = callTool(ownerToken, "update_project", map[string]any{"project_id": projectID, "name": "ext-proj-v2", "confirm_change": true})
	if isErr {
		t.Fatalf("update_project failed: %s", text)
	}

	// list_environments & update_environment (incremental shared_env without leaking values)
	isErr, envListOut, text := callTool(ownerToken, "list_environments", map[string]any{"project_id": projectID})
	if isErr || envListOut["count"].(float64) != 1 {
		t.Fatalf("list_environments failed: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "update_environment", map[string]any{
		"project_id":     projectID,
		"environment_id": prodEnvID,
		"set_shared_env": map[string]any{"SHARED_SECRET": "super-hidden-val", "APP_ENV": "prod"},
		"confirm_change": true,
	})
	if isErr || strings.Contains(text, "super-hidden-val") || !strings.Contains(text, "SHARED_SECRET") {
		t.Fatalf("update_environment failed or leaked secret: %s", text)
	}

	// create_environment (isolated clone) + delete_environment
	isErr, stgOut, text := callTool(ownerToken, "create_environment", map[string]any{
		"project_id":        projectID,
		"name":              "staging",
		"clone_from_env_id": prodEnvID,
		"clone_services":    false,
		"confirm_change":    true,
	})
	if isErr {
		t.Fatalf("create_environment clone failed: %s", text)
	}
	stagingEnvID := stgOut["environment_id"].(string)
	if strings.Contains(text, "super-hidden-val") {
		t.Fatalf("create_environment leaked shared_env value: %s", text)
	}

	// list_templates includes env_fields; deploy_template works end-to-end using environment_id from list_environments!
	isErr, _, text = callTool(ownerToken, "list_templates", nil)
	if isErr || !strings.Contains(text, "env_fields") {
		t.Fatalf("list_templates missing env_fields: %s", text)
	}
	isErr, tplOut, text := callTool(ownerToken, "deploy_template", map[string]any{
		"template_id":    "uptime-kuma",
		"project_id":     projectID,
		"environment_id": stagingEnvID,
		"node_id":        localID,
		"name":           "kuma-stg",
		"https_enabled":  false,
		"confirm_change": true,
	})
	if isErr || tplOut["environment_id"] != stagingEnvID {
		t.Fatalf("deploy_template failed: %s", text)
	}
	tplSvcID := tplOut["service_id"].(string)

	// Deleting non-empty staging env must fail cleanly.
	isErr, _, _ = callTool(ownerToken, "delete_environment", map[string]any{
		"project_id":     projectID,
		"environment_id": stagingEnvID,
		"confirm_change": true,
	})
	if !isErr {
		t.Fatal("expected deleting non-empty environment to be rejected")
	}

	// 3. Create Compose service + Database service + patch_service_env + safety guards.
	isErr, compOut, text := callTool(ownerToken, "create_service", map[string]any{
		"project_id":     projectID,
		"environment_id": prodEnvID,
		"node_id":        localID,
		"name":           "my-stack",
		"type":           "compose",
		"compose_yaml":   "services:\n  web:\n    image: nginx:alpine\n",
		"env_vars":       "KEEP_ME=do-not-wipe\nCHANGE_ME=old",
		"auto_deploy":    false,
		"confirm_change": true,
	})
	if isErr {
		t.Fatalf("create_service(compose) failed: %s", text)
	}
	compSvcID := compOut["service_id"].(string)

	// get_service_detail returns environment_id, compose_yaml, configmap_refs.
	isErr, detailOut, text := callTool(ownerToken, "get_service_detail", map[string]any{"service_id": compSvcID})
	if isErr || detailOut["environment_id"] != prodEnvID || !strings.Contains(detailOut["compose_yaml"].(string), "nginx:alpine") {
		t.Fatalf("get_service_detail missing expected fields: %s", text)
	}

	// patch_service_env preserves KEEP_ME, updates CHANGE_ME, adds NEW_KEY, never leaks values.
	isErr, _, text = callTool(ownerToken, "patch_service_env", map[string]any{
		"service_id":     compSvcID,
		"set":            map[string]any{"CHANGE_ME": "brand-new-secret", "NEW_KEY": "v2"},
		"confirm_change": true,
	})
	if isErr || strings.Contains(text, "brand-new-secret") || strings.Contains(text, "do-not-wipe") {
		t.Fatalf("patch_service_env failed or leaked secrets: %s", text)
	}
	reloadedSvc, _ := st.GetServiceByID(ctx, compSvcID)
	if !strings.Contains(reloadedSvc.EnvVars, "KEEP_ME=do-not-wipe") ||
		!strings.Contains(reloadedSvc.EnvVars, "CHANGE_ME=brand-new-secret") ||
		!strings.Contains(reloadedSvc.EnvVars, "NEW_KEY=v2") {
		t.Fatalf("patch_service_env did not preserve/update properly: %q", reloadedSvc.EnvVars)
	}

	// scale_service guard: reject scaling compose service and reject scaling database > 1.
	isErr, _, text = callTool(ownerToken, "scale_service", map[string]any{"service_id": compSvcID, "replicas": 2, "confirm_change": true})
	if !isErr || !strings.Contains(text, "Swarm") {
		t.Fatalf("expected scale_service to reject compose service, got isErr=%v text=%s", isErr, text)
	}
	isErr, dbOut, text := callTool(ownerToken, "create_service", map[string]any{
		"project_id":     projectID,
		"environment_id": prodEnvID,
		"node_id":        localID,
		"name":           "app-pg",
		"type":           "database",
		"db_engine":      "postgres",
		"auto_deploy":    false,
		"confirm_change": true,
	})
	if isErr {
		t.Fatalf("create_service(database) failed: %s", text)
	}
	dbSvcID := dbOut["service_id"].(string)
	isErr, _, text = callTool(ownerToken, "scale_service", map[string]any{"service_id": dbSvcID, "replicas": 2, "confirm_change": true})
	if !isErr || !strings.Contains(text, "single writer") {
		t.Fatalf("expected scale_service to reject stateful DB >1 replica, got isErr=%v text=%s", isErr, text)
	}

	// 4. Deployments list, get_service_status, cancel_deployment, domain add+update.
	isErr, statusOut, text := callTool(ownerToken, "get_service_status", map[string]any{"service_id": tplSvcID})
	if isErr || statusOut["environment_id"] != stagingEnvID {
		t.Fatalf("get_service_status failed: %s", text)
	}
	isErr, depListOut, text := callTool(ownerToken, "list_deployments", map[string]any{"service_id": tplSvcID})
	if isErr || depListOut["count"].(float64) < 1 {
		t.Fatalf("list_deployments failed: %s", text)
	}

	queuedDep := &store.Deployment{
		ID:          store.NewID(),
		ServiceID:   dbSvcID,
		ServiceName: "app-pg",
		NodeID:      localID,
		Status:      "queued",
		TriggerType: "manual",
		StartedAt:   time.Now().Unix(),
	}
	if err := st.CreateDeployment(ctx, queuedDep); err != nil {
		t.Fatal(err)
	}
	isErr, _, text = callTool(ownerToken, "cancel_deployment", map[string]any{"deployment_id": queuedDep.ID, "confirm_change": true})
	if isErr {
		t.Fatalf("cancel_deployment failed: %s", text)
	}

	isErr, domAddOut, text := callTool(ownerToken, "add_domain", map[string]any{
		"service_id":     compSvcID,
		"host":           "api.ext.local",
		"target_port":    8080,
		"https_enabled":  false,
		"rate_limit_rps": 10,
		"confirm_change": true,
	})
	if isErr {
		t.Fatalf("add_domain failed: %s", text)
	}
	domID := domAddOut["domain"].(map[string]any)["id"].(string)
	isErr, domUpdOut, text := callTool(ownerToken, "update_domain", map[string]any{
		"domain_id":      domID,
		"target_port":    9090,
		"ip_allowlist":   "10.0.0.0/8",
		"rate_limit_rps": 25,
		"confirm_change": true,
	})
	if isErr || domUpdOut["domain"].(map[string]any)["target_port"].(float64) != 9090 {
		t.Fatalf("update_domain failed: %s", text)
	}

	// 5. ConfigMaps write lifecycle: create secret (redacted!), update incremental, bind to service, rollback, rollout, unbind, delete.
	isErr, cmOut, text := callTool(ownerToken, "create_configmap", map[string]any{
		"name":           "app-secrets",
		"kind":           "secret",
		"scope":          "environment",
		"project_id":     projectID,
		"environment_id": prodEnvID,
		"data":           map[string]any{"API_KEY": "top-secret-123", "DB_DSN": "postgres://x"},
		"confirm_change": true,
	})
	if isErr || strings.Contains(text, "top-secret-123") {
		t.Fatalf("create_configmap failed or leaked secret: %s", text)
	}
	cmID := cmOut["configmap_id"].(string)

	isErr, _, text = callTool(ownerToken, "update_configmap", map[string]any{
		"configmap_id":   cmID,
		"set_data":       map[string]any{"EXTRA": "v2-secret"},
		"confirm_change": true,
	})
	if isErr || strings.Contains(text, "v2-secret") || strings.Contains(text, "top-secret-123") {
		t.Fatalf("update_configmap failed or leaked secret: %s", text)
	}

	isErr, _, text = callTool(ownerToken, "update_service_configmaps", map[string]any{
		"service_id": compSvcID,
		"refs": []map[string]any{
			{"config_map_id": cmID, "mount_type": "env_from", "env_prefix": "CFG_"},
		},
		"confirm_change": true,
	})
	if isErr {
		t.Fatalf("update_service_configmaps failed: %s", text)
	}

	isErr, svcCMsOut, text := callTool(ownerToken, "list_service_configmaps", map[string]any{"service_id": compSvcID})
	if isErr || svcCMsOut["count"].(float64) != 1 {
		t.Fatalf("list_service_configmaps failed: %s", text)
	}

	// Deleting referenced configmap must fail.
	isErr, _, _ = callTool(ownerToken, "delete_configmap", map[string]any{"configmap_id": cmID, "confirm_change": true})
	if !isErr {
		t.Fatal("expected deleting referenced configmap to fail")
	}

	isErr, _, text = callTool(ownerToken, "rollback_configmap", map[string]any{"configmap_id": cmID, "version": 1, "confirm_change": true})
	if isErr || strings.Contains(text, "top-secret-123") {
		t.Fatalf("rollback_configmap failed or leaked secret: %s", text)
	}

	// Unbind then delete configmap.
	isErr, _, text = callTool(ownerToken, "update_service_configmaps", map[string]any{
		"service_id":     compSvcID,
		"refs":           []any{},
		"confirm_change": true,
	})
	if isErr {
		t.Fatalf("unbind configmap failed: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "delete_configmap", map[string]any{"configmap_id": cmID, "confirm_change": true})
	if isErr {
		t.Fatalf("delete_configmap failed: %s", text)
	}

	// 6. Cron Jobs lifecycle + tinypass://cron_jobs resource.
	isErr, _, _ = callTool(ownerToken, "create_cron_job", map[string]any{
		"service_id":     compSvcID,
		"name":           "bad-cron",
		"cron_expr":      "not-a-cron",
		"command":        "echo hi",
		"confirm_change": true,
	})
	if !isErr {
		t.Fatal("expected invalid cron_expr to be rejected")
	}
	isErr, cronOut, text := callTool(ownerToken, "create_cron_job", map[string]any{
		"service_id":     compSvcID,
		"name":           "nightly-job",
		"cron_expr":      "0 3 * * *",
		"command":        "echo ok",
		"confirm_change": true,
	})
	if isErr {
		t.Fatalf("create_cron_job failed: %s", text)
	}
	cronID := cronOut["cron_job_id"].(string)
	isErr, cronListOut, text := callTool(ownerToken, "list_cron_jobs", map[string]any{"project_id": projectID})
	if isErr || cronListOut["count"].(float64) != 1 {
		t.Fatalf("list_cron_jobs failed: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "update_cron_job", map[string]any{"cron_job_id": cronID, "enabled": false, "confirm_change": true})
	if isErr {
		t.Fatalf("update_cron_job failed: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "list_cron_runs", map[string]any{"cron_job_id": cronID})
	if isErr {
		t.Fatalf("list_cron_runs failed: %s", text)
	}
	code, _, rawRes := callMCP(ownerToken, "resources/read", map[string]any{"uri": "tinypass://cron_jobs"})
	if code != 200 || !strings.Contains(rawRes, "nightly-job") {
		t.Fatalf("tinypass://cron_jobs resource failed: %d %s", code, rawRes)
	}
	isErr, _, text = callTool(ownerToken, "delete_cron_job", map[string]any{"cron_job_id": cronID, "confirm_change": true})
	if isErr {
		t.Fatalf("delete_cron_job failed: %s", text)
	}

	// 7. Backup policies, storages, records, platform backups.
	isErr, polOut, text := callTool(ownerToken, "create_backup_policy", map[string]any{
		"service_id":      dbSvcID,
		"interval_hours":  12,
		"retention_count": 5,
		"confirm_change":  true,
	})
	if isErr {
		t.Fatalf("create_backup_policy failed: %s", text)
	}
	polID := polOut["policy_id"].(string)
	isErr, _, text = callTool(ownerToken, "list_backup_policies", map[string]any{"service_id": dbSvcID})
	if isErr || !strings.Contains(text, polID) {
		t.Fatalf("list_backup_policies failed: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "toggle_backup_policy", map[string]any{"policy_id": polID, "enabled": false, "confirm_change": true})
	if isErr {
		t.Fatalf("toggle_backup_policy failed: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "delete_backup_policy", map[string]any{"policy_id": polID, "confirm_change": true})
	if isErr {
		t.Fatalf("delete_backup_policy failed: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "list_backup_storages", nil)
	if isErr {
		t.Fatalf("list_backup_storages failed: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "list_backup_records", map[string]any{"service_id": dbSvcID})
	if isErr {
		t.Fatalf("list_backup_records failed: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "get_platform_backups", nil)
	if isErr {
		t.Fatalf("get_platform_backups failed: %s", text)
	}

	// 8. Alert rules CRUD & notification channel list + test.
	mockHook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer mockHook.Close()
	ch := &store.NotificationChannel{
		Name:    "Ops Hook",
		Type:    "webhook",
		Config:  map[string]string{"webhook_url": mockHook.URL, "secret": "ch-secret-token"},
		Events:  []string{"alert_fired"},
		Enabled: true,
	}
	if err := st.CreateNotificationChannel(ctx, ch); err != nil {
		t.Fatal(err)
	}
	isErr, _, text = callTool(ownerToken, "list_notification_channels", nil)
	if isErr || strings.Contains(text, "ch-secret-token") || !strings.Contains(text, "Ops Hook") {
		t.Fatalf("list_notification_channels failed or leaked secret: %s", text)
	}
	isErr, testChOut, text := callTool(ownerToken, "test_notification_channel", map[string]any{"channel_id": ch.ID, "confirm_change": true})
	if isErr || testChOut["ok"] != true {
		t.Fatalf("test_notification_channel failed: %s", text)
	}
	isErr, ruleOut, text := callTool(ownerToken, "create_alert_rule", map[string]any{
		"name":           "High RAM",
		"scope":          "node",
		"metric_type":    "mem_pct",
		"threshold":      90,
		"channel_id":     ch.ID,
		"confirm_change": true,
	})
	if isErr {
		t.Fatalf("create_alert_rule failed: %s", text)
	}
	ruleID := ruleOut["rule_id"].(string)
	isErr, _, text = callTool(ownerToken, "update_alert_rule", map[string]any{"rule_id": ruleID, "threshold": 95, "enabled": false, "confirm_change": true})
	if isErr {
		t.Fatalf("update_alert_rule failed: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "delete_alert_rule", map[string]any{"rule_id": ruleID, "confirm_change": true})
	if isErr {
		t.Fatalf("delete_alert_rule failed: %s", text)
	}

	// 9. Registries, system settings (no plaintext secrets!), audit stats, service monitoring, auto-prune, agent update status, node update.
	if err := st.CreateRegistry(ctx, &store.Registry{Name: "ghcr", ServerURL: "ghcr.io", Username: "bot", Password: "reg-password-secret"}); err != nil {
		t.Fatal(err)
	}
	isErr, _, text = callTool(ownerToken, "list_registries", nil)
	if isErr || strings.Contains(text, "reg-password-secret") || !strings.Contains(text, "ghcr.io") {
		t.Fatalf("list_registries failed or leaked password: %s", text)
	}
	_ = st.SetSetting(ctx, "cf_api_token", "cf-secret-must-not-leak")
	isErr, sysOut, text := callTool(ownerToken, "get_system_settings", nil)
	if isErr || strings.Contains(text, "cf-secret-must-not-leak") || sysOut["cf_token_set"] != true {
		t.Fatalf("get_system_settings failed or leaked token: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "get_audit_stats", nil)
	if isErr || !strings.Contains(text, "total") {
		t.Fatalf("get_audit_stats failed: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "list_service_monitoring", nil)
	if isErr || !strings.Contains(text, "summary") {
		t.Fatalf("list_service_monitoring failed: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "get_cluster_auto_prune", nil)
	if isErr {
		t.Fatalf("get_cluster_auto_prune failed: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "update_cluster_auto_prune", map[string]any{"enabled": true, "interval_hours": 12, "confirm_change": true})
	if isErr {
		t.Fatalf("update_cluster_auto_prune failed: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "get_agent_update_status", nil)
	if isErr {
		t.Fatalf("get_agent_update_status failed: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "update_node", map[string]any{"node_id": localID, "name": "local-renamed", "labels": []string{"edge"}, "confirm_change": true})
	if isErr {
		t.Fatalf("update_node failed: %s", text)
	}

	// 10. Cancel active template deployment, detach service, then delete now-empty environment.
	tplDepID := tplOut["deployment_id"].(string)
	isErr, _, text = callTool(ownerToken, "cancel_deployment", map[string]any{"deployment_id": tplDepID, "confirm_change": true})
	if isErr {
		t.Fatalf("cancel_deployment(template) failed: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "delete_service", map[string]any{"service_id": tplSvcID, "detach": true, "confirm_change": true})
	if isErr {
		t.Fatalf("delete_service(detach) failed: %s", text)
	}
	isErr, _, text = callTool(ownerToken, "delete_environment", map[string]any{
		"project_id":     projectID,
		"environment_id": stagingEnvID,
		"confirm_change": true,
	})
	if isErr {
		t.Fatalf("delete_environment(empty) failed: %s", text)
	}
}

func TestMCPRemoteAgentFilesResourcesAndStatefulDrainGuard(t *testing.T) {
	s, st, _, _, ownerToken := setupNodeVisibilityServer(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()

	node := &store.Node{
		Name:            "swarm-guard-node",
		Mode:            "remote",
		HostIP:          "203.0.113.55",
		TokenHash:       crypto.HashToken("guard-agent-token"),
		DockerAvailable: true,
		Status:          "online",
		AgentVersion:    s.version,
		SystemInfo: store.NodeSystemInfo{
			PublicIP:       "203.0.113.55",
			PrivateIP:      "10.5.0.1",
			Hostname:       "mgr-1",
			SwarmClusterID: "cl-guard",
			SwarmNodeID:    "sw-mgr-1",
			SwarmRole:      "manager",
		},
	}
	if err := st.CreateNode(ctx, node); err != nil {
		t.Fatal(err)
	}
	proj := &store.Project{Name: "stateful-proj", Slug: "stateful-proj"}
	env, err := st.CreateProject(ctx, proj)
	if err != nil {
		t.Fatal(err)
	}
	dbSvc := &store.Service{
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		NodeID:        node.ID,
		Name:          "prod-postgres",
		Type:          "database",
		DBEngine:      "postgres",
		Image:         "postgres:16",
		Replicas:      1,
		Status:        "running",
		ContainerID:   "sw-service-id-1",
		Volumes:       []store.VolumeMount{{Type: "volume", Source: "pg-data", Target: "/var/lib/postgresql/data"}},
	}
	if err := st.CreateService(ctx, dbSvc); err != nil {
		t.Fatal(err)
	}

	router := s.Router()
	httpSrv := httptest.NewServer(router)
	defer httpSrv.Close()

	sw := docker.SwarmClusterInfo{
		LocalNodeState:   "active",
		ControlAvailable: true,
		ClusterID:        "cl-guard",
		NodeID:           "sw-mgr-1",
		SwarmNodes: []docker.SwarmNodeInfo{
			{ID: "sw-mgr-1", Role: "manager", Leader: true, State: "ready", Availability: "active", IsSelf: true, Hostname: "mgr-1", Addr: "10.5.0.1", ManagerAddr: "10.5.0.1:2377"},
			{ID: "sw-wrk-1", Role: "worker", State: "ready", Availability: "active", Hostname: "wrk-1", Addr: "10.5.0.2"},
		},
	}

	var wg sync.WaitGroup
	agentCtx, stopAgent := context.WithCancel(ctx)
	defer wg.Wait()
	defer stopAgent()

	headers := http.Header{}
	headers.Set("Authorization", "Bearer guard-agent-token")
	headers.Set(hub.HeaderAgentVersion, s.version)
	headers.Set(hub.HeaderAgentCapabilities, strings.Join(hub.AgentCapabilities(), ","))
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(httpSrv.URL, "http")+"/api/v1/agent/ws", &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatal(err)
	}
	wg.Go(func() {
		defer ws.CloseNow()
		for {
			var envMsg hub.Envelope
			if wsjson.Read(agentCtx, ws, &envMsg) != nil {
				return
			}
			var data any
			switch envMsg.Type {
			case hub.MsgSwarmInspect:
				data = sw
			case hub.MsgListTasks:
				data = []docker.SwarmTask{{ID: "t1", NodeID: "sw-wrk-1", DesiredState: "running", State: "running"}}
			case hub.MsgDockerResources:
				data = docker.DockerResourcesSnapshot{
					Images: []docker.DockerImageItem{{ID: "img1", RepoTags: []string{"postgres:16"}, Size: 123456, InUse: true}},
				}
			case hub.MsgServiceFiles:
				var payload hub.ServiceFilesPayload
				_ = json.Unmarshal(envMsg.Payload, &payload)
				req := payload.Request
				if req.Action == "list" {
					data = docker.ServiceFileResponse{
						Path:    req.Path,
						Entries: []docker.ServiceFileEntry{{Name: "postgresql.conf", Path: "/etc/postgresql.conf", Size: 16}},
					}
				} else {
					data = docker.ServiceFileResponse{
						Path:          req.Path,
						Size:          16,
						IsBinary:      false,
						ContentBase64: base64.StdEncoding.EncodeToString([]byte("listen_addresses")),
					}
				}
			case hub.MsgDiscoverApps:
				data = []docker.DiscoveredApp{{Key: "container:unmanaged-1", Kind: "container", Name: "legacy-nginx", Image: "nginx:latest"}}
			default:
				continue
			}
			raw, _ := json.Marshal(data)
			resp, _ := json.Marshal(hub.CommandResultPayload{OK: true, Data: raw})
			if wsjson.Write(ctx, ws, hub.Envelope{Type: hub.MsgCommandResult, RequestID: envMsg.RequestID, Payload: resp}) != nil {
				return
			}
		}
	})
	for !s.hub.IsNodeOnline(node.ID) {
		select {
		case <-ctx.Done():
			t.Fatal("agent did not connect")
		case <-time.After(5 * time.Millisecond):
		}
	}

	callTool := func(name string, args map[string]any) (bool, map[string]any, string) {
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params":  map[string]any{"name": name, "arguments": args},
		})
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/mcp", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+ownerToken)
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		res := out["result"].(map[string]any)
		isErr, _ := res["isError"].(bool)
		text := res["content"].([]any)[0].(map[string]any)["text"].(string)
		var parsed map[string]any
		_ = json.Unmarshal([]byte(text), &parsed)
		return isErr, parsed, text
	}

	// 1. Stateful Swarm node drain guard MUST block draining sw-wrk-1 where prod-postgres runs!
	isErr, _, text := callTool("update_swarm_node", map[string]any{
		"node_id":        node.ID,
		"swarm_node_id":  "sw-wrk-1",
		"availability":   "drain",
		"confirm_change": true,
	})
	if !isErr || !strings.Contains(text, "prod-postgres") {
		t.Fatalf("expected stateful drain guard to reject draining sw-wrk-1, got isErr=%v text=%s", isErr, text)
	}

	// 2. list_node_docker_resources returns image list.
	isErr, _, text = callTool("list_node_docker_resources", map[string]any{"node_id": node.ID})
	if isErr || !strings.Contains(text, "postgres:16") {
		t.Fatalf("list_node_docker_resources failed: %s", text)
	}

	// 3. list_service_files & read_service_file return container directory/file content.
	isErr, _, text = callTool("list_service_files", map[string]any{"service_id": dbSvc.ID, "path": "/etc"})
	if isErr || !strings.Contains(text, "postgresql.conf") {
		t.Fatalf("list_service_files failed: %s", text)
	}
	isErr, readOut, text := callTool("read_service_file", map[string]any{"service_id": dbSvc.ID, "path": "/etc/postgresql.conf"})
	if isErr || readOut["content"] != "listen_addresses" {
		t.Fatalf("read_service_file failed: %s", text)
	}

	// 4. get_swarm_switch_plan, get_wireguard_mesh_plan, scan_migrate_apps work read-only.
	isErr, _, text = callTool("get_swarm_switch_plan", map[string]any{"node_id": node.ID, "mode": "private"})
	if isErr || !strings.Contains(text, "prod-postgres") {
		t.Fatalf("get_swarm_switch_plan failed: %s", text)
	}
	isErr, _, text = callTool("get_wireguard_mesh_plan", map[string]any{"node_id": node.ID})
	if isErr || !strings.Contains(text, "members") {
		t.Fatalf("get_wireguard_mesh_plan failed: %s", text)
	}
	isErr, _, text = callTool("scan_migrate_apps", map[string]any{"node_id": node.ID})
	if isErr || !strings.Contains(text, "legacy-nginx") {
		t.Fatalf("scan_migrate_apps failed: %s", text)
	}
}
