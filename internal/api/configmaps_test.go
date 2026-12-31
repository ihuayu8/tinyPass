package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/store"
)

func TestConfigMapsAPIs_EndToEnd(t *testing.T) {
	srv, st, _, localID, token := setupNodeVisibilityServer(t, true)
	router := srv.Router()
	ctx := context.Background()

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var rdr *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = bytes.NewReader(raw)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rdr)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Setup project, default env, and service
	proj := &store.Project{Name: "Shop", Slug: "shop"}
	prodEnv, err := st.CreateProject(ctx, proj)
	if err != nil {
		t.Fatal(err)
	}
	svc := &store.Service{
		ProjectID:     proj.ID,
		EnvironmentID: prodEnv.ID,
		NodeID:        localID,
		Name:          "gateway",
		Type:          "app",
		SourceType:    "image",
		Image:         "nginx:alpine",
	}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatal(err)
	}

	// 1. Create Global ConfigMap + Environment Secret
	rec := doReq(http.MethodPost, "/api/v1/configmaps", map[string]any{
		"scope":       "global",
		"name":        "global-nginx",
		"kind":        "config",
		"description": "Shared nginx config",
		"data": map[string]string{
			"nginx.conf": "events {}\nhttp { server { listen 80; } }",
		},
		"change_note": "Initial nginx",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create global configmap failed: %d %s", rec.Code, rec.Body.String())
	}
	var globalCM store.ConfigMap
	_ = json.Unmarshal(rec.Body.Bytes(), &globalCM)
	if globalCM.CurrentVersion != 1 || globalCM.Data["nginx.conf"] == "" {
		t.Fatalf("unexpected global configmap: %+v", globalCM)
	}

	rec = doReq(http.MethodPost, "/api/v1/configmaps", map[string]any{
		"scope":          "environment",
		"project_id":     proj.ID,
		"environment_id": prodEnv.ID,
		"name":           "prod-secrets",
		"kind":           "secret",
		"data": map[string]string{
			"API_KEY":   "sk-live-123456",
			"JWT_TOKEN": "jwt-secret-xyz",
		},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create secret failed: %d %s", rec.Code, rec.Body.String())
	}
	var envSecret store.ConfigMap
	_ = json.Unmarshal(rec.Body.Bytes(), &envSecret)
	// Secret values must be masked by default!
	if envSecret.Data["API_KEY"] != secretMaskPlaceholder || envSecret.Data["JWT_TOKEN"] != secretMaskPlaceholder {
		t.Fatalf("expected secret values masked, got %+v", envSecret.Data)
	}

	// 2. Reveal secret with ?reveal=1 (admin has write permission)
	rec = doReq(http.MethodGet, "/api/v1/configmaps/"+envSecret.ID+"?reveal=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reveal secret failed: %d %s", rec.Code, rec.Body.String())
	}
	var revealed store.ConfigMap
	_ = json.Unmarshal(rec.Body.Bytes(), &revealed)
	if revealed.Data["API_KEY"] != "sk-live-123456" {
		t.Fatalf("expected revealed API_KEY, got %+v", revealed.Data)
	}

	// 3. Patch secret preserving masked key while updating the other key + locking immutable
	rec = doReq(http.MethodPatch, "/api/v1/configmaps/"+envSecret.ID, map[string]any{
		"data": map[string]string{
			"API_KEY":   secretMaskPlaceholder, // should preserve sk-live-123456
			"JWT_TOKEN": "jwt-secret-v2",
		},
		"immutable":   true,
		"change_note": "Rotate JWT",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch secret failed: %d %s", rec.Code, rec.Body.String())
	}
	var patchResp struct {
		ConfigMap   store.ConfigMap `json:"configmap"`
		DataChanged bool            `json:"data_changed"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &patchResp)
	if !patchResp.DataChanged || patchResp.ConfigMap.CurrentVersion != 2 || !patchResp.ConfigMap.Immutable {
		t.Fatalf("unexpected patch response: %+v", patchResp)
	}
	// Verify API_KEY was preserved and JWT_TOKEN updated in DB
	loadedSecret, err := st.GetConfigMapByID(ctx, envSecret.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loadedSecret.Data["API_KEY"] != "sk-live-123456" || loadedSecret.Data["JWT_TOKEN"] != "jwt-secret-v2" {
		t.Fatalf("secret merge preservation failed: %+v", loadedSecret.Data)
	}

	// 4. Immutable lock prevents data modification and rollback (409 Conflict)
	rec = doReq(http.MethodPatch, "/api/v1/configmaps/"+envSecret.ID, map[string]any{
		"data": map[string]string{"API_KEY": "overwrite-attempt"},
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when mutating immutable secret, got %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodPost, "/api/v1/configmaps/"+envSecret.ID+"/rollback", map[string]any{"version": 1})
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when rolling back immutable secret, got %d %s", rec.Code, rec.Body.String())
	}

	// Unlock immutable, then rollback to v1 (produces v3)
	rec = doReq(http.MethodPatch, "/api/v1/configmaps/"+envSecret.ID, map[string]any{"immutable": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("unlock immutable failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodPost, "/api/v1/configmaps/"+envSecret.ID+"/rollback", map[string]any{"version": 1})
	if rec.Code != http.StatusOK {
		t.Fatalf("rollback failed: %d %s", rec.Code, rec.Body.String())
	}
	loadedSecret, _ = st.GetConfigMapByID(ctx, envSecret.ID)
	if loadedSecret.CurrentVersion != 3 || loadedSecret.Data["JWT_TOKEN"] != "jwt-secret-xyz" {
		t.Fatalf("expected rollback to v1 to create v3 with v1 data, got v%d %+v", loadedSecret.CurrentVersion, loadedSecret.Data)
	}

	// Check revisions endpoint returns 3 revisions and masks secrets by default
	rec = doReq(http.MethodGet, "/api/v1/configmaps/"+envSecret.ID+"/revisions", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list revisions failed: %d %s", rec.Code, rec.Body.String())
	}
	var revs []store.ConfigMapRevision
	_ = json.Unmarshal(rec.Body.Bytes(), &revs)
	if len(revs) != 3 || revs[0].Data["JWT_TOKEN"] != secretMaskPlaceholder {
		t.Fatalf("unexpected revisions: %+v", revs)
	}

	// 5. Bind ConfigMap & Secret to service
	rec = doReq(http.MethodPut, "/api/v1/services/"+svc.ID+"/configmaps", map[string]any{
		"refs": []map[string]any{
			{
				"config_map_id": globalCM.ID,
				"mount_type":    "file",
				"sub_key":       "nginx.conf",
				"mount_path":    "/etc/nginx/nginx.conf",
				"file_mode":     "0644",
			},
			{
				"config_map_id": envSecret.ID,
				"mount_type":    "env_from",
				"env_prefix":    "APP_",
			},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("bind service configmaps failed: %d %s", rec.Code, rec.Body.String())
	}

	// Delete-in-use guard must block deletion with 409 naming the bound service
	rec = doReq(http.MethodDelete, "/api/v1/configmaps/"+globalCM.ID, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "gateway") {
		t.Fatalf("expected 409 delete guard mentioning gateway, got %d %s", rec.Code, rec.Body.String())
	}

	// References endpoint shows needs_rollout = true
	rec = doReq(http.MethodGet, "/api/v1/configmaps/"+globalCM.ID+"/references", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"needs_rollout":true`) {
		t.Fatalf("expected reference with needs_rollout=true, got %d %s", rec.Code, rec.Body.String())
	}

	// Batch rollout enqueues deployment for referencing service
	rec = doReq(http.MethodPost, "/api/v1/configmaps/"+globalCM.ID+"/rollout", map[string]any{})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"service_name":"gateway"`) {
		t.Fatalf("expected rollout to trigger gateway deployment, got %d %s", rec.Code, rec.Body.String())
	}

	// 6. Environment Clone clones environment-scoped ConfigMaps and remaps cloned service refs!
	rec = doReq(http.MethodPost, "/api/v1/projects/"+proj.ID+"/environments", map[string]any{
		"name":              "staging",
		"clone_from_env_id": prodEnv.ID,
		"clone_services":    true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("clone environment failed: %d %s", rec.Code, rec.Body.String())
	}
	var cloneResp struct {
		Environment      store.Environment `json:"environment"`
		ClonedServices   int               `json:"cloned_services"`
		ClonedConfigMaps int               `json:"cloned_configmaps"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &cloneResp)
	if cloneResp.ClonedServices != 1 || cloneResp.ClonedConfigMaps != 1 {
		t.Fatalf("expected 1 cloned service and 1 cloned configmap, got %+v", cloneResp)
	}

	stagingCMs, err := st.ListConfigMaps(ctx, "environment", proj.ID, cloneResp.Environment.ID, "")
	if err != nil || len(stagingCMs) != 1 || stagingCMs[0].Name != "prod-secrets" {
		t.Fatalf("expected cloned env secret in staging, got %+v err=%v", stagingCMs, err)
	}
	if stagingCMs[0].ID == envSecret.ID {
		t.Fatal("cloned env secret must have a distinct ID")
	}

	// Verify cloned service points to staging's cloned secret (not prod's) and still references globalCM
	projSvcs, _ := st.ListServicesByProject(ctx, proj.ID)
	var stagingSvc *store.Service
	for i := range projSvcs {
		if projSvcs[i].EnvironmentID == cloneResp.Environment.ID {
			stagingSvc = &projSvcs[i]
			break
		}
	}
	if stagingSvc == nil {
		t.Fatal("expected cloned service in staging environment")
	}
	stagingRefs, err := st.ListServiceConfigRefs(ctx, stagingSvc.ID)
	if err != nil || len(stagingRefs) != 2 {
		t.Fatalf("expected 2 cloned service refs, got %+v err=%v", stagingRefs, err)
	}
	var foundGlobal, foundClonedSecret bool
	for _, r := range stagingRefs {
		if r.ConfigMapID == globalCM.ID {
			foundGlobal = true
		}
		if r.ConfigMapID == stagingCMs[0].ID {
			foundClonedSecret = true
		}
	}
	if !foundGlobal || !foundClonedSecret {
		t.Fatalf("expected cloned service refs remapped to staging secret and global CM, got %+v", stagingRefs)
	}

	// 7. MCP read-only tools redact secrets strictly!
	users, _ := st.ListUsers(ctx)
	adminUser := &users[0]
	listRes, err := srv.mcpEngine.CallTool(ctx, adminUser, "list_configmaps", map[string]any{"project_id": proj.ID})
	if err != nil {
		t.Fatalf("mcp list_configmaps failed: %v", err)
	}
	listRaw, _ := json.Marshal(listRes)
	if strings.Contains(string(listRaw), "sk-live-123456") {
		t.Fatalf("mcp list_configmaps must never leak secret values: %s", string(listRaw))
	}

	inspectRes, err := srv.mcpEngine.CallTool(ctx, adminUser, "inspect_configmap", map[string]any{"configmap_id": envSecret.ID})
	if err != nil {
		t.Fatalf("mcp inspect_configmap failed: %v", err)
	}
	inspectRaw, _ := json.Marshal(inspectRes)
	if strings.Contains(string(inspectRaw), "sk-live-123456") || !strings.Contains(string(inspectRaw), secretMaskPlaceholder) {
		t.Fatalf("mcp inspect_configmap must redact secret values: %s", string(inspectRaw))
	}
}
