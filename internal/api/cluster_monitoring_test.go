package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/store"
)

func TestEnrichSwarmClusterInfoRewritesLoopbackToPublicAndPrivateIPs(t *testing.T) {
	info := &docker.SwarmClusterInfo{
		LocalNodeState:           "active",
		ControlAvailable:         true,
		AdvertiseAddr:            "127.0.0.1:2377",
		LoopbackAdvertiseWarning: true,
		WorkerToken:              "SWMTKN-1-worker",
		ManagerToken:             "SWMTKN-1-manager",
	}
	node := &store.Node{
		Name:   "prod",
		HostIP: "127.0.0.1",
		SystemInfo: store.NodeSystemInfo{
			PublicIP:  "203.0.113.42",
			PrivateIP: "10.0.1.15",
		},
	}
	enrichSwarmClusterInfo(info, node)

	if strings.Contains(info.AdvertiseAddr, "127.0.0.1") {
		t.Fatalf("AdvertiseAddr must not contain loopback, got %q", info.AdvertiseAddr)
	}
	if info.AdvertiseAddr != "203.0.113.42:2377" {
		t.Fatalf("expected AdvertiseAddr=203.0.113.42:2377, got %q", info.AdvertiseAddr)
	}
	if info.PublicAdvertiseAddr != "203.0.113.42:2377" || info.PrivateAdvertiseAddr != "10.0.1.15:2377" {
		t.Fatalf("expected both public and private advertise addrs, got pub=%q priv=%q", info.PublicAdvertiseAddr, info.PrivateAdvertiseAddr)
	}
	if !strings.Contains(info.JoinWorkerCmd, "203.0.113.42:2377") || strings.Contains(info.JoinWorkerCmd, "127.0.0.1") {
		t.Fatalf("unexpected join worker cmd: %q", info.JoinWorkerCmd)
	}

	// Private-only host (no public IP) must fall back cleanly to PrivateIP, never 127.0.0.1.
	privInfo := &docker.SwarmClusterInfo{
		LocalNodeState:   "active",
		ControlAvailable: true,
		AdvertiseAddr:    "127.0.0.1:2377",
		WorkerToken:      "SWMTKN-1-worker",
	}
	privNode := &store.Node{
		Name:       "lan-cluster",
		HostIP:     "127.0.0.1",
		SystemInfo: store.NodeSystemInfo{PrivateIP: "192.168.10.20"},
	}
	enrichSwarmClusterInfo(privInfo, privNode)
	if privInfo.AdvertiseAddr != "192.168.10.20:2377" {
		t.Fatalf("expected private LAN IP 192.168.10.20:2377, got %q", privInfo.AdvertiseAddr)
	}
}

func TestMultiNodeSwarmClusterAggregationServerListServiceMonitoringAndMigration(t *testing.T) {
	srv, st, mon, _, token := setupNodeVisibilityServer(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	// Create a remote cluster manager node "prod"
	clusterNode := &store.Node{
		Name:            "prod",
		Mode:            "remote",
		Status:          "online",
		DockerAvailable: true,
		TokenHash:       crypto.HashToken("mgr-agent-token"),
		SystemInfo: store.NodeSystemInfo{
			Hostname:      "mgr-1",
			CPUCores:      4,
			MemTotalBytes: 8 * 1024 * 1024 * 1024,
			SwarmNodeID:   "sw-mgr-1",
			SwarmRole:     "manager",
		},
	}
	if err := st.CreateNode(ctx, clusterNode); err != nil {
		t.Fatal(err)
	}

	// Cache a 2-node Swarm topology on clusterNode
	srv.cacheSwarmClusterInfo(clusterNode.ID, &docker.SwarmClusterInfo{
		LocalNodeState:   "active",
		ControlAvailable: true,
		NodeID:           "sw-mgr-1",
		ClusterID:        "swarm-cluster-1",
		Managers:         1,
		NodesCount:       2,
		SwarmNodes: []docker.SwarmNodeInfo{
			{
				ID:           "sw-mgr-1",
				Hostname:     "mgr-1",
				Role:         "manager",
				Availability: "active",
				State:        "ready",
				Addr:         "10.0.0.10",
				Leader:       true,
				CPUCores:     4,
				MemBytes:     8 * 1024 * 1024 * 1024,
				IsSelf:       true,
			},
			{
				ID:           "sw-wrk-1",
				Hostname:     "worker-1",
				Role:         "worker",
				Availability: "active",
				State:        "ready",
				Addr:         "10.0.0.11",
				CPUCores:     8,
				MemBytes:     16 * 1024 * 1024 * 1024,
				IsSelf:       false,
			},
		},
	})

	// Provision Swarm member token and connect BOTH manager agent and Swarm worker member agent over real WebSocket.
	swarmTok, err := srv.getOrCreateSwarmAgentToken(ctx, clusterNode.ID)
	if err != nil {
		t.Fatal(err)
	}
	router := srv.Router()
	ts := httptest.NewServer(router)
	defer ts.Close()
	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/agent/ws"

	// Connect manager agent
	mgrHeaders := http.Header{}
	mgrHeaders.Set("Authorization", "Bearer mgr-agent-token")
	mgrHeaders.Set(hub.HeaderAgentCapabilities, strings.Join(hub.AgentCapabilities(), ","))
	mgrConn, _, err := websocket.Dial(ctx, wsBase, &websocket.DialOptions{HTTPHeader: mgrHeaders})
	if err != nil {
		t.Fatal(err)
	}
	defer mgrConn.CloseNow()
	// Drain initial sync_routes
	var initMsg hub.Envelope
	if err := wsjson.Read(ctx, mgrConn, &initMsg); err != nil {
		t.Fatal(err)
	}

	// Connect Swarm member worker agent
	wrkHeaders := http.Header{}
	wrkHeaders.Set("Authorization", "Bearer "+swarmTok)
	wrkHeaders.Set(hub.HeaderAgentRole, "swarm-member")
	wrkHeaders.Set(hub.HeaderClusterNodeID, clusterNode.ID)
	wrkHeaders.Set(hub.HeaderSwarmNodeID, "sw-wrk-1")
	wrkHeaders.Set(hub.HeaderSwarmHostname, "worker-1")
	wrkHeaders.Set(hub.HeaderAgentCapabilities, strings.Join(hub.AgentCapabilities(), ","))
	wrkConn, _, err := websocket.Dial(ctx, wsBase, &websocket.DialOptions{HTTPHeader: wrkHeaders})
	if err != nil {
		t.Fatal(err)
	}
	defer wrkConn.CloseNow()

	// Create a managed service with 2 replicas (one running on manager, one on Swarm worker)
	proj := &store.Project{Name: "demo", Slug: "demo"}
	env, err := st.CreateProject(ctx, proj)
	if err != nil {
		t.Fatal(err)
	}
	svc := &store.Service{
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		NodeID:        clusterNode.ID,
		Name:          "api-gateway",
		Type:          "app",
		SourceType:    "image",
		Image:         "nginx:alpine",
		Replicas:      2,
		Status:        "running",
	}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Unix()
	workerKey := hub.SwarmMemberKey(clusterNode.ID, "sw-wrk-1")

	// Ingest metrics from BOTH manager (4 cores, 20% CPU, 2GB/8GB RAM) and worker (8 cores, 50% CPU, 8GB/16GB RAM)
	mon.IngestNodeBatch(clusterNode.ID, hub.MetricsBatchPayload{
		Host: &store.HostMetric{
			NodeID:         clusterNode.ID,
			Timestamp:      now,
			CPUPct:         20,
			MemUsedBytes:   2 * 1024 * 1024 * 1024,
			MemTotalBytes:  8 * 1024 * 1024 * 1024,
			MemPct:         25,
			DiskUsedBytes:  20 * 1024 * 1024 * 1024,
			DiskTotalBytes: 100 * 1024 * 1024 * 1024,
			DiskPct:        20,
			NetRxBps:       1000,
			NetTxBps:       500,
		},
		Containers: []store.ContainerMetric{
			{
				NodeID:        clusterNode.ID,
				ServiceID:     svc.ID,
				ContainerID:   "ctn-mgr-1",
				ContainerName: "api-gateway.1.aaa",
				Image:         "nginx:alpine",
				Timestamp:     now,
				Status:        "running",
				CPUPct:        10,
				MemBytes:      128 * 1024 * 1024,
				MemLimitBytes: 512 * 1024 * 1024,
				MemPct:        25,
			},
		},
	})
	mon.IngestNodeBatch(workerKey, hub.MetricsBatchPayload{
		Host: &store.HostMetric{
			NodeID:         workerKey,
			Timestamp:      now,
			CPUPct:         50,
			MemUsedBytes:   8 * 1024 * 1024 * 1024,
			MemTotalBytes:  16 * 1024 * 1024 * 1024,
			MemPct:         50,
			DiskUsedBytes:  60 * 1024 * 1024 * 1024,
			DiskTotalBytes: 100 * 1024 * 1024 * 1024,
			DiskPct:        60,
			NetRxBps:       3000,
			NetTxBps:       1500,
		},
		Containers: []store.ContainerMetric{
			{
				NodeID:        workerKey,
				ServiceID:     svc.ID,
				ContainerID:   "ctn-wrk-1",
				ContainerName: "api-gateway.2.bbb",
				Image:         "nginx:alpine",
				Timestamp:     now,
				Status:        "running",
				CPUPct:        22.5,
				MemBytes:      256 * 1024 * 1024,
				MemLimitBytes: 512 * 1024 * 1024,
				MemPct:        50,
			},
		},
	})

	doGet := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// ---- Verify Requirement 3: Server Cluster page gets WHOLE-CLUSTER aggregated metrics ----
	rec := doGet("/api/v1/nodes")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/nodes status=%d body=%s", rec.Code, rec.Body.String())
	}
	var nodeList []nodeWithMetrics
	if err := json.Unmarshal(rec.Body.Bytes(), &nodeList); err != nil {
		t.Fatal(err)
	}
	if len(nodeList) != 1 {
		t.Fatalf("expected 1 cluster entry, got %d", len(nodeList))
	}
	cn := nodeList[0]
	// Core-weighted CPU: (20*4 + 50*8) / 12 = 480 / 12 = 40.0%
	if cn.ClusterNodeCount != 2 || cn.ClusterCPUCores != 12 || cn.ContainerCount != 2 || cn.RunningCount != 2 {
		t.Fatalf("unexpected cluster summary: nodes=%d cores=%d ctns=%d/%d", cn.ClusterNodeCount, cn.ClusterCPUCores, cn.RunningCount, cn.ContainerCount)
	}
	if cn.ClusterMetrics == nil || cn.ClusterMetrics.CPUPct != 40.0 || cn.ClusterMetrics.NetRxBps != 4000 {
		t.Fatalf("expected cluster CPU=40.0 NetRx=4000, got %+v", cn.ClusterMetrics)
	}

	// ---- Verify Requirement 7: Server Monitoring lists BOTH Swarm nodes as "<cluster>-<node>" + Detail endpoint ----
	rec = doGet("/api/v1/monitoring/servers")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/monitoring/servers status=%d body=%s", rec.Code, rec.Body.String())
	}
	var srvResp struct {
		Servers []ServerMonitorItem `json:"servers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &srvResp); err != nil {
		t.Fatal(err)
	}
	if len(srvResp.Servers) != 2 {
		t.Fatalf("expected 2 individual servers for 2-node Swarm, got %d (%+v)", len(srvResp.Servers), srvResp.Servers)
	}
	if srvResp.Servers[0].DisplayName != "prod-mgr-1" || srvResp.Servers[1].DisplayName != "prod-worker-1" {
		t.Fatalf("expected display names prod-mgr-1 & prod-worker-1, got %q & %q", srvResp.Servers[0].DisplayName, srvResp.Servers[1].DisplayName)
	}
	if srvResp.Servers[1].AgentStatus != "online" || srvResp.Servers[1].LiveMetrics == nil || srvResp.Servers[1].LiveMetrics.CPUPct != 50 {
		t.Fatalf("expected online worker agent metrics, got %+v", srvResp.Servers[1])
	}

	// Detail endpoint for the Swarm worker node
	rec = doGet("/api/v1/monitoring/servers/" + workerKey + "?range=1h")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/monitoring/servers/{worker} status=%d body=%s", rec.Code, rec.Body.String())
	}
	var detailResp struct {
		Server     ServerMonitorItem       `json:"server"`
		Points     []store.HostMetric      `json:"points"`
		Containers []store.ContainerMetric `json:"containers"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &detailResp)
	if detailResp.Server.DisplayName != "prod-worker-1" || len(detailResp.Points) != 1 || len(detailResp.Containers) != 1 {
		t.Fatalf("unexpected worker detail response: %+v", detailResp)
	}

	// ---- Verify Requirement 4: Service Monitoring groups replicas across nodes with expandable containers ----
	rec = doGet("/api/v1/monitoring/services")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/monitoring/services status=%d body=%s", rec.Code, rec.Body.String())
	}
	var svcMonResp struct {
		Services []ServiceMonitorGroup `json:"services"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &svcMonResp); err != nil {
		t.Fatal(err)
	}
	if len(svcMonResp.Services) != 1 {
		t.Fatalf("expected 1 grouped service, got %d", len(svcMonResp.Services))
	}
	g := svcMonResp.Services[0]
	if g.ServiceName != "api-gateway" || g.RunningContainers != 2 || g.CPUPct != 32.5 || len(g.Containers) != 2 {
		t.Fatalf("unexpected service group: %+v", g)
	}
	names := g.Containers[0].ServerName + "," + g.Containers[1].ServerName
	if !strings.Contains(names, "prod-mgr-1") || !strings.Contains(names, "prod-worker-1") {
		t.Fatalf("expected expanded containers to identify prod-mgr-1 and prod-worker-1, got %q", names)
	}

	// ---- Verify Requirement 5: Control Plane Monitoring returns self-performance & connected agent counts ----
	rec = doGet("/api/v1/monitoring/control-plane?range=1h")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/monitoring/control-plane status=%d body=%s", rec.Code, rec.Body.String())
	}
	var cpResp struct {
		Info struct {
			Version   string `json:"version"`
			GoVersion string `json:"go_version"`
		} `json:"info"`
		Current struct {
			Goroutines         int `json:"goroutines"`
			ClusterAgentsCount int `json:"cluster_agents_online"`
			SwarmMembersCount  int `json:"swarm_members_online"`
		} `json:"current"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cpResp); err != nil {
		t.Fatal(err)
	}
	if cpResp.Info.Version != "0.5.0" || cpResp.Current.Goroutines <= 0 {
		t.Fatalf("unexpected control-plane info/current: %+v", cpResp)
	}
	if cpResp.Current.ClusterAgentsCount != 1 || cpResp.Current.SwarmMembersCount != 1 {
		t.Fatalf("expected 1 cluster agent + 1 swarm member agent, got %+v", cpResp.Current)
	}

	// ---- Verify Requirement 2: Cluster-wide migration scan queries BOTH Manager AND Swarm Worker ----
	go func() {
		var msg hub.Envelope
		if err := wsjson.Read(ctx, mgrConn, &msg); err == nil && msg.Type == hub.MsgDiscoverApps {
			data := json.RawMessage(`[{"key":"swarm:sw-svc-1","kind":"swarm","name":"legacy-web","status":"running","image":"nginx:1.25"}]`)
			payload, _ := json.Marshal(hub.CommandResultPayload{OK: true, Data: data})
			_ = wsjson.Write(ctx, mgrConn, hub.Envelope{Type: hub.MsgCommandResult, RequestID: msg.RequestID, Payload: payload})
		}
	}()
	go func() {
		var msg hub.Envelope
		if err := wsjson.Read(ctx, wrkConn, &msg); err == nil && msg.Type == hub.MsgDiscoverApps {
			// Worker reports both a standalone container AND a duplicate swarm service (which must be deduplicated).
			data := json.RawMessage(`[
				{"key":"container:wrk-c1","kind":"container","name":"worker-cron","status":"running","image":"alpine:3.20"},
				{"key":"swarm:sw-svc-1","kind":"swarm","name":"legacy-web","status":"running","image":"nginx:1.25"}
			]`)
			payload, _ := json.Marshal(hub.CommandResultPayload{OK: true, Data: data})
			_ = wsjson.Write(ctx, wrkConn, hub.Envelope{Type: hub.MsgCommandResult, RequestID: msg.RequestID, Payload: payload})
		}
	}()

	rec = doGet("/api/v1/migrate/scan")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/migrate/scan status=%d body=%s", rec.Code, rec.Body.String())
	}
	var scanResp struct {
		Apps         []docker.DiscoveredApp `json:"apps"`
		ScannedNodes []scannedNodeSummary   `json:"scanned_nodes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &scanResp); err != nil {
		t.Fatal(err)
	}
	if len(scanResp.ScannedNodes) != 2 {
		t.Fatalf("expected 2 scanned nodes, got %d (%+v)", len(scanResp.ScannedNodes), scanResp.ScannedNodes)
	}
	if len(scanResp.Apps) != 2 {
		t.Fatalf("expected 2 deduplicated apps across manager+worker, got %d (%+v)", len(scanResp.Apps), scanResp.Apps)
	}
	foundWorkerApp := false
	for _, a := range scanResp.Apps {
		if a.Name == "worker-cron" && a.SourceMemberName == "prod-worker-1" && a.SourceNodeID == clusterNode.ID {
			foundWorkerApp = true
		}
	}
	if !foundWorkerApp {
		t.Fatalf("expected worker-cron app tagged with prod-worker-1, got %+v", scanResp.Apps)
	}
}
