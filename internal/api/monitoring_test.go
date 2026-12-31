package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/monitor"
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

func TestServerMonitoringLatencyAndTrafficConfigAPI(t *testing.T) {
	srv, _, mon, localID, token := setupNodeVisibilityServer(t, true)
	now := time.Now().Unix()

	mon.IngestNodeBatch(localID, hub.MetricsBatchPayload{
		Host: &store.HostMetric{
			NodeID:         localID,
			Timestamp:      now - 10,
			CPUPct:         15,
			MemPct:         35,
			NetRxBps:       1024 * 1024,
			NetTxBps:       512 * 1024,
			NetRxBytes:     10 * 1024 * 1024,
			NetTxBytes:     5 * 1024 * 1024,
			NetRxPPS:       1200,
			NetTxPPS:       800,
			LatencyCTMs:    24.5,
			LatencyCUMs:    31.2,
			LatencyCMMs:    28.8,
			LatencyBGPMs:   19.4,
			LatencyCTLoss:  0,
			LatencyCULoss:  0,
			LatencyCMLoss:  5,
			LatencyBGPLoss: 0,
			NetInterfaces: []store.NetInterfaceMetric{
				{Name: "eth0", RxBps: 1024 * 1024, TxBps: 512 * 1024, RxBytes: 10 * 1024 * 1024, TxBytes: 5 * 1024 * 1024},
			},
		},
	})
	mon.IngestNodeBatch(localID, hub.MetricsBatchPayload{
		Host: &store.HostMetric{
			NodeID:         localID,
			Timestamp:      now - 5,
			CPUPct:         18,
			MemPct:         36,
			NetRxBps:       2 * 1024 * 1024,
			NetTxBps:       1 * 1024 * 1024,
			NetRxBytes:     20 * 1024 * 1024,
			NetTxBytes:     10 * 1024 * 1024,
			NetRxPPS:       2400,
			NetTxPPS:       1600,
			LatencyCTMs:    26.5,
			LatencyCUMs:    33.2,
			LatencyCMMs:    -1,
			LatencyBGPMs:   21.4,
			LatencyCTLoss:  0,
			LatencyCULoss:  0,
			LatencyCMLoss:  10,
			LatencyBGPLoss: 0,
			NetInterfaces: []store.NetInterfaceMetric{
				{Name: "eth0", RxBps: 2 * 1024 * 1024, TxBps: 1 * 1024 * 1024, RxBytes: 20 * 1024 * 1024, TxBytes: 10 * 1024 * 1024},
			},
		},
	})

	// 1. Update traffic quota config
	cfgBody := bytes.NewBufferString(`{"quota_bytes":107374182400,"reset_day":15,"direction":"both"}`)
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/monitoring/servers/"+localID+"/traffic-config", cfgBody)
	putReq.Header.Set("Authorization", "Bearer "+token)
	putReq.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()
	srv.Router().ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT traffic-config status=%d body=%s", putRec.Code, putRec.Body.String())
	}

	// 2. Fetch server detail with latency_targets, latency_stats & traffic overview
	detReq := httptest.NewRequest(http.MethodGet, "/api/v1/monitoring/servers/"+localID+"?range=1h", nil)
	detReq.Header.Set("Authorization", "Bearer "+token)
	detRec := httptest.NewRecorder()
	srv.Router().ServeHTTP(detRec, detReq)
	if detRec.Code != http.StatusOK {
		t.Fatalf("GET server detail status=%d body=%s", detRec.Code, detRec.Body.String())
	}

	var detail struct {
		LatencyTargets []monitor.LatencyTarget `json:"latency_targets"`
		LatencyStats   []monitor.LatencyLineStat `json:"latency_stats"`
		Traffic        HostTrafficOverview     `json:"traffic"`
	}
	if err := json.Unmarshal(detRec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.LatencyTargets) != 4 || len(detail.LatencyStats) != 4 {
		t.Fatalf("expected 4 latency targets and stats, got targets=%d stats=%d", len(detail.LatencyTargets), len(detail.LatencyStats))
	}
	if detail.Traffic.TodayRxBytes != 10*1024*1024 || detail.Traffic.TodayTxBytes != 5*1024*1024 {
		t.Fatalf("expected today rx=10MB tx=5MB, got rx=%d tx=%d", detail.Traffic.TodayRxBytes, detail.Traffic.TodayTxBytes)
	}
	if detail.Traffic.Config.ResetDay != 15 || detail.Traffic.Config.QuotaBytes != 107374182400 {
		t.Fatalf("unexpected persisted traffic config: %+v", detail.Traffic.Config)
	}
	if len(detail.Traffic.Hourly) != 24 || len(detail.Traffic.Daily) != 30 {
		t.Fatalf("expected 24 hourly & 30 daily slots, got hourly=%d daily=%d", len(detail.Traffic.Hourly), len(detail.Traffic.Daily))
	}
	if len(detail.Traffic.Interfaces) != 1 || detail.Traffic.Interfaces[0].Name != "eth0" {
		t.Fatalf("expected eth0 interface breakdown, got %+v", detail.Traffic.Interfaces)
	}

	// 3. Fetch server list and verify traffic_summary + summary totals
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/monitoring/servers", nil)
	listReq.Header.Set("Authorization", "Bearer "+token)
	listRec := httptest.NewRecorder()
	srv.Router().ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET monitoring/servers status=%d body=%s", listRec.Code, listRec.Body.String())
	}
	var listResp struct {
		Servers []ServerMonitorItem `json:"servers"`
		Summary struct {
			TodayRxBytes uint64 `json:"today_rx_bytes"`
			TodayTxBytes uint64 `json:"today_tx_bytes"`
		} `json:"summary"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Servers) != 1 || listResp.Servers[0].TrafficSummary == nil {
		t.Fatalf("expected 1 server with traffic_summary, got %+v", listResp.Servers)
	}
	if listResp.Summary.TodayRxBytes != 10*1024*1024 || listResp.Summary.TodayTxBytes != 5*1024*1024 {
		t.Fatalf("expected summary today rx=10MB tx=5MB, got %+v", listResp.Summary)
	}
}
