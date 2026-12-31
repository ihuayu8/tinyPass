package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/backup"
	"github.com/tinypass/tinypass/internal/config"
	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/monitor"
	"github.com/tinypass/tinypass/internal/queue"
	"github.com/tinypass/tinypass/internal/store"
)

func setupNodeVisibilityServer(t *testing.T, localDockerAvail bool) (*Server, *store.Store, *monitor.Service, string, string) {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.NewCipher("test-secret-key-32-chars-minimum!!")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open("", dir, cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	owner := &store.User{
		Email:        "admin@tinypass.local",
		Name:         "Admin",
		PasswordHash: "x",
		GlobalRole:   "owner",
	}
	if err := st.CreateUser(ctx, owner); err != nil {
		t.Fatal(err)
	}
	rawToken := "tp_testtoken1234567890abcdef1234"
	if err := st.CreateAPIToken(ctx, &store.APIToken{
		UserID:    owner.ID,
		Name:      "test",
		Prefix:    rawToken[:10],
		TokenHash: crypto.HashToken(rawToken),
	}); err != nil {
		t.Fatal(err)
	}

	localNode, err := st.EnsureLocalNode(ctx, "fly-control-plane", "0.5.0", store.NodeSystemInfo{}, localDockerAvail)
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := &config.Config{DataDir: dir}
	dc := docker.NewClient("/nonexistent.sock")
	exec := docker.NewExecutor(dc, dir, "tinypass-net")
	h := hub.New(st, localNode.ID, exec, nil, logger)
	q := queue.NewManager(st, h, dir, 1, logger)
	mon := monitor.NewService(st, localNode.ID, monitor.NewNodeCollector(dc), nil, "0.5.0", logger)
	bkp := backup.NewService(st, exec, dir, logger)
	bkp.SetPlatformSecretKey("test-secret-key-32-chars-minimum!!")
	authSvc := auth.NewService(st, "test-secret-key-32-chars-minimum!!")
	srv := NewServer(cfg, "0.5.0", st, authSvc, h, q, mon, bkp, nil, nil, logger)
	return srv, st, mon, localNode.ID, rawToken
}

func TestControlPlaneOnlyHidesLocalNodeFromNodesAndOverview(t *testing.T) {
	srv, st, mon, localID, token := setupNodeVisibilityServer(t, false)
	router := srv.Router()

	// Seed telemetry for the hidden local node to verify overview filters it out.
	mon.IngestNodeBatch(localID, hub.MetricsBatchPayload{
		Host: &store.HostMetric{NodeID: localID, CPUPct: 80, MemPct: 90, DiskPct: 50},
	})

	doGet := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. With no remote nodes, /api/v1/nodes is empty and default node resolution fails cleanly.
	rec := doGet("/api/v1/nodes")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/nodes status=%d body=%s", rec.Code, rec.Body.String())
	}
	var list []store.Node
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("expected local control-plane node hidden, got %+v", list)
	}
	if _, err := srv.resolveDefaultNodeID(context.Background()); err == nil {
		t.Fatal("expected resolveDefaultNodeID error when only hidden local node exists")
	}

	// 2. Add a remote node and verify only the remote node appears in /api/v1/nodes and /api/v1/overview.
	remote := &store.Node{
		Name:            "hk-worker-01",
		Mode:            "remote",
		Status:          "online",
		DockerAvailable: true,
	}
	if err := st.CreateNode(context.Background(), remote); err != nil {
		t.Fatal(err)
	}
	mon.IngestNodeBatch(remote.ID, hub.MetricsBatchPayload{
		Host: &store.HostMetric{NodeID: remote.ID, CPUPct: 20, MemPct: 30, DiskPct: 40},
	})

	rec = doGet("/api/v1/nodes")
	list = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list) != 1 || list[0].ID != remote.ID {
		t.Fatalf("expected only remote node visible, got %+v", list)
	}

	rec = doGet("/api/v1/overview")
	var ov struct {
		NodesTotal  int     `json:"nodes_total"`
		NodesOnline int     `json:"nodes_online"`
		FleetCPU    float64 `json:"fleet_cpu_pct"`
		Live        struct {
			Hosts map[string]store.HostMetric `json:"hosts"`
		} `json:"live"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	if ov.NodesTotal != 1 || ov.NodesOnline != 1 {
		t.Fatalf("unexpected overview node counts: total=%d online=%d", ov.NodesTotal, ov.NodesOnline)
	}
	if _, hasLocal := ov.Live.Hosts[localID]; hasLocal {
		t.Fatalf("hidden local node should not be present in overview live hosts: %+v", ov.Live.Hosts)
	}
	if ov.FleetCPU != 20 {
		t.Fatalf("expected fleet_cpu_pct=20 (excluding hidden local node), got %v", ov.FleetCPU)
	}

	defID, err := srv.resolveDefaultNodeID(context.Background())
	if err != nil || defID != remote.ID {
		t.Fatalf("expected resolveDefaultNodeID=%q, got %q (err=%v)", remote.ID, defID, err)
	}
}

func TestLocalNodeVisibleWhenDockerAvailable(t *testing.T) {
	srv, _, _, localID, token := setupNodeVisibilityServer(t, true)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/nodes", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.Router().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/nodes status=%d", rec.Code)
	}
	var list []store.Node
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != localID {
		t.Fatalf("expected local node visible when Docker is available, got %+v", list)
	}
}
