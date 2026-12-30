package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/store"
)

func TestAuditLogEndpoints_RBACExportPruneAndAuthEvents(t *testing.T) {
	srv, st, _, localID, ownerToken := setupNodeVisibilityServer(t, true)
	router := srv.Router()
	ctx := context.Background()

	// Seed an admin user, a regular member, and a project+service where member is viewer.
	passHash, err := crypto.HashPassword("CorrectPass123!")
	if err != nil {
		t.Fatal(err)
	}
	adminUser := &store.User{Email: "ops@tinypass.local", Name: "Ops Admin", PasswordHash: passHash, GlobalRole: "admin"}
	if err := st.CreateUser(ctx, adminUser); err != nil {
		t.Fatal(err)
	}
	adminTok := "tp_admintoken1234567890abcdef123"
	if err := st.CreateAPIToken(ctx, &store.APIToken{
		UserID: adminUser.ID, Name: "ops-ci", Prefix: adminTok[:10], TokenHash: crypto.HashToken(adminTok),
	}); err != nil {
		t.Fatal(err)
	}

	memberUser := &store.User{Email: "dev@tinypass.local", Name: "Dev Member", PasswordHash: passHash, GlobalRole: "member"}
	if err := st.CreateUser(ctx, memberUser); err != nil {
		t.Fatal(err)
	}
	memberTok := "tp_membertok1234567890abcdef1234"
	if err := st.CreateAPIToken(ctx, &store.APIToken{
		UserID: memberUser.ID, Name: "dev-cli", Prefix: memberTok[:10], TokenHash: crypto.HashToken(memberTok),
	}); err != nil {
		t.Fatal(err)
	}

	proj := &store.Project{Name: "payments", Slug: "payments"}
	env, err := st.CreateProject(ctx, proj)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertProjectMember(ctx, proj.ID, memberUser.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	svc := &store.Service{
		ProjectID: proj.ID, EnvironmentID: env.ID, NodeID: localID,
		Name: "checkout-api", Type: "app", SourceType: "image", Image: "nginx:alpine",
	}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatal(err)
	}

	// Seed a service audit log and a CSV formula-injection candidate + an old log for pruning.
	st.RecordAudit(ctx, store.AuditLog{
		UserID: adminUser.ID, UserEmail: adminUser.Email, UserName: adminUser.Name,
		Action: "service.update", ResourceType: "service", ResourceID: svc.ID, ResourceName: "=SUM(A1:A2)",
		Status: "success", Source: "api_token", IP: "10.0.0.5", CreatedAt: time.Now().Unix() - 5,
	})
	st.RecordAudit(ctx, store.AuditLog{
		UserID: adminUser.ID, UserEmail: adminUser.Email, UserName: adminUser.Name,
		Action: "node.create", ResourceType: "node", ResourceID: "old-node", ResourceName: "old-vps",
		Status: "success", Source: "web", IP: "10.0.0.5", CreatedAt: time.Now().Unix() - 100*24*3600,
	})

	doReq := func(token, method, path string, body any) *httptest.ResponseRecorder {
		var rdr *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = bytes.NewReader(raw)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rdr)
		req.Header.Set("User-Agent", "AuditTestClient/1.0")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Failed login records failed audit event with error_msg and User-Agent.
	rec := doReq("", http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": "ops@tinypass.local", "password": "WrongPassword!",
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong password, got %d", rec.Code)
	}

	// 2. Successful login records success audit event.
	rec = doReq("", http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": "ops@tinypass.local", "password": "CorrectPass123!",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid login, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. API token action stamps source='api_token' and includes api_token name in detail_json.
	rec = doReq(adminTok, http.MethodPatch, "/api/v1/system/settings", map[string]any{
		"audit_retention_days": 60,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 updating settings, got %d: %s", rec.Code, rec.Body.String())
	}
	rec = doReq(adminTok, http.MethodGet, "/api/v1/system/settings", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"audit_retention_days":60`) {
		t.Fatalf("expected audit_retention_days=60 in settings response, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify API token audit entry was recorded with source=api_token & token name.
	rec = doReq(ownerToken, http.MethodGet, "/api/v1/audit?action=system.settings.update&source=api_token", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/audit failed: %d %s", rec.Code, rec.Body.String())
	}
	var settingsPage store.AuditLogPage
	if err := json.Unmarshal(rec.Body.Bytes(), &settingsPage); err != nil {
		t.Fatal(err)
	}
	if settingsPage.Total != 1 || settingsPage.Items[0].Source != "api_token" || !strings.Contains(settingsPage.Items[0].DetailJSON, "ops-ci") {
		t.Fatalf("unexpected api_token audit entry: %+v", settingsPage.Items)
	}

	// Verify failed login entry exists under status=issues.
	rec = doReq(ownerToken, http.MethodGet, "/api/v1/audit?category=auth&status=issues", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET failed auth audit: %d", rec.Code)
	}
	var authFailed store.AuditLogPage
	_ = json.Unmarshal(rec.Body.Bytes(), &authFailed)
	if authFailed.Total != 1 || authFailed.Items[0].Status != "failed" || authFailed.Items[0].UserAgent != "AuditTestClient/1.0" {
		t.Fatalf("unexpected failed login audit record: %+v", authFailed.Items)
	}

	// 4. Member RBAC: global audit forbidden (403), authorized service audit allowed (200).
	rec = doReq(memberTok, http.MethodGet, "/api/v1/audit", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member global audit query, got %d", rec.Code)
	}
	rec = doReq(memberTok, http.MethodGet, "/api/v1/audit?resource_type=service&resource_id="+svc.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for member authorized service audit query, got %d: %s", rec.Code, rec.Body.String())
	}
	var svcAudit store.AuditLogPage
	_ = json.Unmarshal(rec.Body.Bytes(), &svcAudit)
	if svcAudit.Total != 1 || svcAudit.Items[0].ResourceID != svc.ID {
		t.Fatalf("unexpected member service audit result: %+v", svcAudit)
	}

	// 5. Audit stats endpoint
	rec = doReq(adminTok, http.MethodGet, "/api/v1/audit/stats", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/audit/stats failed: %d %s", rec.Code, rec.Body.String())
	}
	var stats store.AuditStats
	if err := json.Unmarshal(rec.Body.Bytes(), &stats); err != nil {
		t.Fatal(err)
	}
	if stats.RetentionDays != 60 || stats.Failed24h < 1 || stats.Total < 5 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	// 6. Export CSV (verifies BOM + CSV formula injection protection + audit.export record)
	rec = doReq(adminTok, http.MethodGet, "/api/v1/audit/export?format=csv", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("export csv failed: %d %s", rec.Code, rec.Body.String())
	}
	csvBody := rec.Body.String()
	if !strings.HasPrefix(csvBody, "\xef\xbb\xbfID,Time (UTC)") {
		t.Fatalf("expected UTF-8 BOM + CSV header, got prefix %q", csvBody[:min(32, len(csvBody))])
	}
	if !strings.Contains(csvBody, "'=SUM(A1:A2)") {
		t.Fatalf("expected CSV formula cell to be escaped, body=%s", csvBody)
	}

	// Export JSON
	rec = doReq(adminTok, http.MethodGet, "/api/v1/audit/export?format=json", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items"`) {
		t.Fatalf("export json failed: %d %s", rec.Code, rec.Body.String())
	}

	// 7. Prune RBAC & minimum retention guard
	rec = doReq(adminTok, http.MethodDelete, "/api/v1/audit/prune?days=30", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-owner prune, got %d", rec.Code)
	}
	rec = doReq(ownerToken, http.MethodDelete, "/api/v1/audit/prune?days=3", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for prune days < 7, got %d", rec.Code)
	}
	rec = doReq(ownerToken, http.MethodDelete, "/api/v1/audit/prune?days=30", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for owner prune, got %d: %s", rec.Code, rec.Body.String())
	}
	var pruneRes struct {
		Deleted       int64 `json:"deleted"`
		RetentionDays int   `json:"retention_days"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &pruneRes)
	if pruneRes.Deleted != 1 || pruneRes.RetentionDays != 30 {
		t.Fatalf("unexpected prune response: %+v", pruneRes)
	}
}
