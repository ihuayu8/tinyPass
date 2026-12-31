package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/store"
)

func TestServiceLiveWS_InitialSnapshotRefreshAndPing(t *testing.T) {
	srv, st, _, localID, token := setupNodeVisibilityServer(t, true)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	proj := &store.Project{Name: "ws-proj", Slug: "ws-proj"}
	env, err := st.CreateProject(ctx, proj)
	if err != nil {
		t.Fatal(err)
	}
	svc := &store.Service{
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		NodeID:        localID,
		Name:          "realtime-api",
		Type:          "app",
		SourceType:    "image",
		Image:         "nginx:alpine",
		Status:        "running",
		Replicas:      2,
	}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(srv.Router())
	defer ts.Close()

	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+token)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/services/" + svc.ID + "/ws"
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatalf("dial service live ws failed: %v", err)
	}
	defer ws.CloseNow()

	var snap serviceWSMsg
	if err := wsjson.Read(ctx, ws, &snap); err != nil {
		t.Fatalf("read initial snapshot failed: %v", err)
	}
	if snap.Type != "snapshot" || snap.Service == nil || snap.Service.ID != svc.ID || snap.TasksData == nil {
		t.Fatalf("unexpected initial snapshot: %+v", snap)
	}

	// Send ping -> expect pong
	if err := wsjson.Write(ctx, ws, map[string]string{"type": "ping"}); err != nil {
		t.Fatal(err)
	}
	var pong serviceWSMsg
	if err := wsjson.Read(ctx, ws, &pong); err != nil {
		t.Fatalf("read pong failed: %v", err)
	}
	if pong.Type != "pong" {
		t.Fatalf("expected pong, got %+v", pong)
	}

	// Send refresh -> expect fresh snapshot
	if err := wsjson.Write(ctx, ws, map[string]string{"type": "refresh"}); err != nil {
		t.Fatal(err)
	}
	var snap2 serviceWSMsg
	if err := wsjson.Read(ctx, ws, &snap2); err != nil {
		t.Fatalf("read refreshed snapshot failed: %v", err)
	}
	if snap2.Type != "snapshot" || snap2.Service == nil || snap2.Service.Replicas != 2 {
		t.Fatalf("unexpected refreshed snapshot: %+v", snap2)
	}
}

func TestClusterAutoPruneConfigAndExecution(t *testing.T) {
	mockDocker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/prune"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ContainersDeleted": []string{"c1"}, "SpaceReclaimed": uint64(2048)})
		case strings.HasSuffix(r.URL.Path, "/images/prune"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ImagesDeleted": []any{"i1", "i2"}, "SpaceReclaimed": uint64(4096)})
		case strings.HasSuffix(r.URL.Path, "/build/prune"):
			_ = json.NewEncoder(w).Encode(map[string]any{"SpaceReclaimed": uint64(1024)})
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer mockDocker.Close()

	srv, st, _, localID, token := setupNodeVisibilityServer(t, true)
	dc := docker.NewHTTPClientForTest(mockDocker.URL)
	exec := docker.NewExecutor(dc, t.TempDir(), "tinypass-net")
	srv.hub = hub.New(st, localID, exec, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	router := srv.Router()

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var rdr io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, rdr)
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Default config
	rec := doReq(http.MethodGet, "/api/v1/nodes/auto-prune", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET auto-prune failed (%d): %s", rec.Code, rec.Body.String())
	}
	var stResp ClusterAutoPruneStatus
	_ = json.Unmarshal(rec.Body.Bytes(), &stResp)
	if stResp.Config.Enabled || stResp.Config.IntervalHours != 24 || !stResp.Config.PruneContainers {
		t.Fatalf("unexpected default auto-prune config: %+v", stResp)
	}

	// 2. Save enabled policy
	rec = doReq(http.MethodPut, "/api/v1/nodes/auto-prune", ClusterAutoPruneConfig{
		Enabled:             true,
		IntervalHours:       12,
		PruneContainers:     true,
		PruneImages:         true,
		IncludeUnusedImages: true,
		PruneBuildCache:     true,
		UntilHours:          24,
		IncludeSwarmMembers: true,
		Scope:               "all",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT auto-prune failed (%d): %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &stResp)
	if !stResp.Config.Enabled || stResp.Config.IntervalHours != 12 || !stResp.Config.PruneBuildCache || stResp.NextRunAt == 0 {
		t.Fatalf("unexpected saved auto-prune status: %+v", stResp)
	}

	// 3. Run immediately
	rec = doReq(http.MethodPost, "/api/v1/nodes/auto-prune/run", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST auto-prune/run failed (%d): %s", rec.Code, rec.Body.String())
	}
	var runResp struct {
		Result ClusterAutoPruneRunResult `json:"result"`
		Status ClusterAutoPruneStatus    `json:"status"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &runResp)
	if runResp.Result.NodesSucceeded != 1 || runResp.Result.ContainersDeleted != 1 || runResp.Result.ImagesDeleted != 2 || runResp.Result.SpaceReclaimed != 7168 {
		t.Fatalf("unexpected prune run result: %+v", runResp.Result)
	}
	if runResp.Status.LastRun == nil || runResp.Status.LastRun.SpaceReclaimed != 7168 {
		t.Fatalf("expected persisted last_run in status, got %+v", runResp.Status)
	}
}

func TestListProjectsReturnsEnrichedMetadata(t *testing.T) {
	srv, st, _, localID, token := setupNodeVisibilityServer(t, true)
	ctx := t.Context()

	proj := &store.Project{Name: "commerce", Slug: "commerce", Description: "Core store"}
	env, err := st.CreateProject(ctx, proj)
	if err != nil {
		t.Fatal(err)
	}
	appSvc := &store.Service{
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		NodeID:        localID,
		Name:          "shop-api",
		Type:          "app",
		SourceType:    "image",
		Image:         "nginx:alpine",
		Status:        "running",
	}
	dbSvc := &store.Service{
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		NodeID:        localID,
		Name:          "shop-db",
		Type:          "database",
		DBEngine:      "postgres",
		SourceType:    "image",
		Image:         "postgres:16-alpine",
		Status:        "error",
	}
	if err := st.CreateService(ctx, appSvc); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateService(ctx, dbSvc); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateDomain(ctx, &store.Domain{
		ServiceID:    appSvc.ID,
		NodeID:       localID,
		Host:         "shop.example.com",
		TargetPort:   80,
		HTTPSEnabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	dep := &store.Deployment{
		ServiceID:   appSvc.ID,
		NodeID:      localID,
		Status:      "success",
		TriggerType: "manual",
		TriggeredBy: "admin",
		StartedAt:   time.Now().Unix(),
	}
	if err := st.CreateDeployment(ctx, dep); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/projects status=%d body=%s", rec.Code, rec.Body.String())
	}

	var items []projectListItem
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 project, got %d", len(items))
	}
	got := items[0]
	if got.AppCount != 1 || got.DatabaseCount != 1 || got.ErrorCount != 1 || got.DomainCount != 1 {
		t.Fatalf("unexpected enriched project counts: %+v", got)
	}
	if len(got.PrimaryDomains) != 1 || got.PrimaryDomains[0].Host != "shop.example.com" {
		t.Fatalf("unexpected primary_domains: %+v", got.PrimaryDomains)
	}
	if len(got.ServicesPreview) != 2 || got.ServicesPreview[0].Name != "shop-db" {
		t.Fatalf("expected error service prioritized in services_preview, got %+v", got.ServicesPreview)
	}
	if got.LatestDeployment == nil || got.LatestDeployment.ServiceName != "shop-api" || got.LatestDeployment.Status != "success" {
		t.Fatalf("unexpected latest_deployment: %+v", got.LatestDeployment)
	}
}
