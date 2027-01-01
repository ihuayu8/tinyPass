package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/store"
)

func TestPinServiceStorageNodeGuards(t *testing.T) {
	srv, st, _, localID, fullToken := setupNodeVisibilityServer(t, true)
	router := srv.Router()
	ctx := context.Background()

	users, err := st.ListUsers(ctx)
	if err != nil || len(users) == 0 {
		t.Fatalf("list users: %v", err)
	}
	owner := users[0]

	proj := &store.Project{Name: "p1", Slug: "p1", CreatedBy: owner.ID}
	env, err := st.CreateProject(ctx, proj)
	if err != nil {
		t.Fatal(err)
	}

	svc := &store.Service{
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		NodeID:        localID,
		Name:          "agent2api",
		Type:          "app",
		SourceType:    "image",
		Image:         "aimodcc/agent2api:latest",
		Status:        "stopped",
		Replicas:      1,
		Volumes:       []store.VolumeMount{{Type: "volume", Source: "agent2api-data", Target: "/data"}},
	}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatal(err)
	}

	composeSvc := &store.Service{
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		NodeID:        localID,
		Name:          "stack",
		Type:          "compose",
		SourceType:    "compose",
		ComposeYAML:   "services:\n  web:\n    image: nginx:alpine\n",
		Status:        "stopped",
	}
	if err := st.CreateService(ctx, composeSvc); err != nil {
		t.Fatal(err)
	}

	// Create a scoped token for svc with deploy+change permissions; storage-node pin must remain denied.
	scopedRaw := "tp_scopedpin1234567890abcdef1234"
	scopeJSON, _ := json.Marshal(map[string]any{
		"service_id":     svc.ID,
		"project_id":     svc.ProjectID,
		"environment_id": svc.EnvironmentID,
		"permissions":    []string{"inspect", "deploy", "change"},
	})
	if err := st.CreateAPIToken(ctx, &store.APIToken{
		UserID:    owner.ID,
		Name:      "scoped",
		Prefix:    scopedRaw[:10],
		TokenHash: crypto.HashToken(scopedRaw),
		Scope:     string(scopeJSON),
	}); err != nil {
		t.Fatal(err)
	}

	postPin := func(token, serviceID string, body map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/services/"+serviceID+"/storage-node", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	if rec := postPin(scopedRaw, svc.ID, map[string]any{"storage_node_id": "wrk-2"}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected scoped token 403, got %d: %s", rec.Code, rec.Body.String())
	}

	if rec := postPin(fullToken, svc.ID, map[string]any{"storage_node_id": ""}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected empty storage_node_id 400, got %d: %s", rec.Code, rec.Body.String())
	}

	if rec := postPin(fullToken, composeSvc.ID, map[string]any{"storage_node_id": "wrk-2"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected compose service 400, got %d: %s", rec.Code, rec.Body.String())
	}

	if err := st.UpdateServiceRuntime(ctx, svc.ID, "deploying", "cid-1", "dep-1"); err != nil {
		t.Fatal(err)
	}
	if rec := postPin(fullToken, svc.ID, map[string]any{"storage_node_id": "wrk-2"}); rec.Code != http.StatusConflict {
		t.Fatalf("expected deploying service 409, got %d: %s", rec.Code, rec.Body.String())
	}
}
