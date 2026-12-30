package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/store"
)

func TestContainerMonitoringResolvesMissingServiceIDAndAggregatesReplicas(t *testing.T) {
	srv, st, mon, localID, token := setupNodeVisibilityServer(t, true)
	ctx := context.Background()

	proj := &store.Project{Name: "migrated", Slug: "migrated"}
	env, err := st.CreateProject(ctx, proj)
	if err != nil {
		t.Fatal(err)
	}
	svc := &store.Service{
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		NodeID:        localID,
		Name:          "portal",
		Type:          "app",
		SourceType:    "image",
		Image:         "nginx:alpine",
		Status:        "running",
	}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatal(err)
	}

	swarmName := docker.ContainerNameForService(svc)
	now := time.Now().Unix()

	// Simulate metrics arriving WITHOUT tinypass.service_id (e.g. legacy container / older Agent),
	// including an exited old task container and two active running replica containers at the same timestamp.
	mon.IngestNodeBatch(localID, hub.MetricsBatchPayload{
		Host: &store.HostMetric{NodeID: localID, Timestamp: now, CPUPct: 20, MemPct: 40},
		Containers: []store.ContainerMetric{
			{
				NodeID:        localID,
				ServiceID:     "", // intentionally blank to test automatic ServiceID resolution
				ContainerID:   "old-exited",
				ContainerName: swarmName + ".1.oldtask",
				Timestamp:     now,
				Status:        "exited",
				CPUPct:        0,
				MemBytes:      0,
			},
			{
				NodeID:        localID,
				ServiceID:     "",
				ContainerID:   "run-1",
				ContainerName: swarmName + ".1.newtask1",
				Timestamp:     now,
				Status:        "running",
				CPUPct:        12.5,
				MemBytes:      100 * 1024 * 1024,
				MemLimitBytes: 512 * 1024 * 1024,
				NetRxBps:      1000,
			},
			{
				NodeID:        localID,
				ServiceID:     svc.ID,
				ContainerID:   "run-2",
				ContainerName: swarmName + ".2.newtask2",
				Timestamp:     now,
				Status:        "running",
				CPUPct:        7.5,
				MemBytes:      156 * 1024 * 1024,
				MemLimitBytes: 512 * 1024 * 1024,
				NetRxBps:      2500,
			},
		},
	})

	// Query with range=24h (preferLive=false) immediately after migration before 1m/5m DB rollups exist;
	// endpoint must still fall back to live RAM metrics and aggregate running replicas cleanly.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/monitoring/containers?service_id="+svc.ID+"&range=24h", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/monitoring/containers status=%d body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Containers []store.ContainerMetric `json:"containers"`
		Series     []store.ContainerMetric `json:"series"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Containers) != 3 {
		t.Fatalf("expected all 3 containers resolved to service_id=%s, got %d (%+v)", svc.ID, len(resp.Containers), resp.Containers)
	}
	if resp.Containers[0].Status != "running" {
		t.Fatalf("expected running container ranked first, got %+v", resp.Containers[0])
	}
	if len(resp.Series) != 1 {
		t.Fatalf("expected 1 aggregated timestamp point in series, got %d (%+v)", len(resp.Series), resp.Series)
	}
	pt := resp.Series[0]
	if pt.CPUPct != 20.0 || pt.MemBytes != 256*1024*1024 || pt.NetRxBps != 3500 {
		t.Fatalf("expected aggregated CPU=20.0 Mem=256MB NetRx=3500, got %+v", pt)
	}
}

func TestContainerMonitoringResolvesLegacyComposePrefix(t *testing.T) {
	srv, st, mon, localID, token := setupNodeVisibilityServer(t, true)
	ctx := context.Background()

	proj := &store.Project{Name: "cmp", Slug: "cmp"}
	env, err := st.CreateProject(ctx, proj)
	if err != nil {
		t.Fatal(err)
	}
	composeSvc := &store.Service{
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		NodeID:        localID,
		Name:          "legacy-stack",
		Type:          "compose",
		SourceType:    "raw_compose",
		Status:        "running",
	}
	if err := st.CreateService(ctx, composeSvc); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Unix()
	composeProj := docker.ComposeProjectName(composeSvc)
	mon.IngestNodeBatch(localID, hub.MetricsBatchPayload{
		Containers: []store.ContainerMetric{
			{
				NodeID:        localID,
				ServiceID:     "", // legacy compose container has no tinypass.service_id label
				ContainerID:   "cmp-c1",
				ContainerName: composeProj + "-web-1",
				Timestamp:     now,
				Status:        "running",
				CPUPct:        5.2,
				MemBytes:      64 * 1024 * 1024,
			},
		},
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/monitoring/containers?service_id="+composeSvc.ID+"&range=1h", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Containers []store.ContainerMetric `json:"containers"`
		Series     []store.ContainerMetric `json:"series"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Containers) != 1 || resp.Containers[0].ServiceID != composeSvc.ID || len(resp.Series) != 1 {
		t.Fatalf("expected legacy compose container resolved to service %s, got containers=%+v series=%+v", composeSvc.ID, resp.Containers, resp.Series)
	}
}
