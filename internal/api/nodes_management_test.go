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

	"github.com/coder/websocket"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/store"
)

func TestNodeManagementLifecycle_EditRotateDeleteProtection(t *testing.T) {
	srv, st, _, _, token := setupNodeVisibilityServer(t, true)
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
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Create remote node
	rec := doReq(http.MethodPost, "/api/v1/nodes", map[string]any{
		"name":    "edge-sg-01",
		"host_ip": "198.51.100.10",
		"labels":  []string{"edge", "sg", "edge"},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create node status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		Node struct {
			ID            string   `json:"id"`
			Name          string   `json:"name"`
			HostIP        string   `json:"host_ip"`
			Labels        []string `json:"labels"`
			TargetVersion string   `json:"target_version"`
		} `json:"node"`
		AgentToken string `json:"agent_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	nodeID := created.Node.ID
	if created.Node.TargetVersion != "0.5.0" {
		t.Fatalf("expected target_version=0.5.0, got %q", created.Node.TargetVersion)
	}

	// 2. Edit node name, IP and labels
	rec = doReq(http.MethodPatch, "/api/v1/nodes/"+nodeID, map[string]any{
		"name":    "edge-sg-prod",
		"host_ip": "198.51.100.20",
		"labels":  []string{"prod", "ap-southeast", "prod"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH node status=%d body=%s", rec.Code, rec.Body.String())
	}
	var updated struct {
		Name   string   `json:"name"`
		HostIP string   `json:"host_ip"`
		Labels []string `json:"labels"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &updated)
	if updated.Name != "edge-sg-prod" || updated.HostIP != "198.51.100.20" || len(updated.Labels) != 2 {
		t.Fatalf("unexpected updated node: %+v", updated)
	}

	// 3. Rotate node token and verify DB token hash actually changed
	beforeNode, err := st.GetNodeByID(ctx, nodeID)
	if err != nil {
		t.Fatal(err)
	}
	rec = doReq(http.MethodPost, "/api/v1/nodes/"+nodeID+"/token/rotate", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate token status=%d body=%s", rec.Code, rec.Body.String())
	}
	var rotated struct {
		AgentToken       string `json:"agent_token"`
		InstallCommand   string `json:"install_command"`
		ReinstallCommand string `json:"reinstall_command"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &rotated)
	if rotated.AgentToken == "" || rotated.AgentToken == created.AgentToken {
		t.Fatalf("expected a new rotated token")
	}
	if !strings.Contains(rotated.ReinstallCommand, "docker rm -f tinypass-agent") || !strings.Contains(rotated.ReinstallCommand, rotated.AgentToken) {
		t.Fatalf("unexpected reinstall command: %q", rotated.ReinstallCommand)
	}
	afterNode, err := st.GetNodeByID(ctx, nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if afterNode.TokenHash == beforeNode.TokenHash || afterNode.TokenHash != crypto.HashToken(rotated.AgentToken) {
		t.Fatalf("expected DB token hash updated to match rotated token")
	}

	// 4. Attach a service to the node and verify DELETE is blocked with 409 and service count
	proj := &store.Project{Name: "demo", Slug: "demo"}
	env, err := st.CreateProject(ctx, proj)
	if err != nil {
		t.Fatal(err)
	}
	svc := &store.Service{
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		NodeID:        nodeID,
		Name:          "web",
		Type:          "image",
		Image:         "nginx:alpine",
		Status:        "running",
	}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatal(err)
	}

	// Check GET /api/v1/nodes reports service_count & running_services
	rec = doReq(http.MethodGet, "/api/v1/nodes/"+nodeID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET node status=%d body=%s", rec.Code, rec.Body.String())
	}
	var detail struct {
		ServiceCount    int  `json:"service_count"`
		RunningServices int  `json:"running_services"`
		NeedsUpdate     bool `json:"needs_update"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &detail)
	if detail.ServiceCount != 1 || detail.RunningServices != 1 || !detail.NeedsUpdate {
		t.Fatalf("unexpected node detail counters: %+v", detail)
	}

	rec = doReq(http.MethodDelete, "/api/v1/nodes/"+nodeID, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when node still has services, got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "1") {
		t.Fatalf("expected conflict message to mention service count, got %s", rec.Body.String())
	}

	// 5. Delete service, then DELETE node succeeds
	if err := st.DeleteService(ctx, svc.ID); err != nil {
		t.Fatal(err)
	}
	rec = doReq(http.MethodDelete, "/api/v1/nodes/"+nodeID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting empty node, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestBatchAgentUpdate_VersionCheckAndStatusTracking(t *testing.T) {
	srv, st, _, _, token := setupNodeVisibilityServer(t, true)
	srv.cfg.AgentImage = "ghcr.io/tinypass/agent:latest"
	router := srv.Router()
	server := httptest.NewServer(router)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	// Seed two remote nodes:
	// - upToDateNode matches control-plane version "0.5.0" and is online via agent WebSocket
	// - outdatedOfflineNode has older version "0.4.2" and is offline
	upToDateNode := &store.Node{
		Name:         "node-latest",
		Mode:         "remote",
		Status:       "online",
		TokenHash:    crypto.HashToken("latest-node-token"),
		AgentVersion: "v0.5.0",
	}
	outdatedOfflineNode := &store.Node{
		Name:         "node-old-offline",
		Mode:         "remote",
		Status:       "offline",
		AgentVersion: "0.4.2",
	}
	if err := st.CreateNode(ctx, upToDateNode); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateNode(ctx, outdatedOfflineNode); err != nil {
		t.Fatal(err)
	}

	headers := http.Header{}
	headers.Set("Authorization", "Bearer latest-node-token")
	headers.Set(hub.HeaderAgentVersion, "v0.5.0")
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/v1/agent/ws", &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	for !srv.hub.IsNodeOnline(upToDateNode.ID) {
		time.Sleep(15 * time.Millisecond)
	}

	if isAgentVersionOutdated("v0.5.0", "0.5.0") {
		t.Fatal("v0.5.0 should match 0.5.0")
	}
	if !isAgentVersionOutdated("0.4.2", "0.5.0") {
		t.Fatal("0.4.2 should be outdated compared to 0.5.0")
	}
	if !isAgentVersionOutdated("", "0.5.0") {
		t.Fatal("empty agent version should be considered outdated")
	}

	// Start batch update across cluster: offline nodes must be hidden/excluded from the batch job.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/update-agents", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/nodes/update-agents status=%d body=%s", rec.Code, rec.Body.String())
	}

	var job AgentUpdateJob
	if err := json.Unmarshal(rec.Body.Bytes(), &job); err != nil {
		t.Fatal(err)
	}
	if job.Total != 1 || job.UpToDate != 1 || job.Skipped != 0 || job.Updating != 0 {
		t.Fatalf("expected only online node in batch update job, got: %+v", job)
	}
	if len(job.Nodes) != 1 || job.Nodes[0].NodeID != upToDateNode.ID {
		t.Fatalf("expected offline node excluded from job.Nodes, got: %+v", job.Nodes)
	}
	if job.Status != "completed" || job.ProgressPct != 100 {
		t.Fatalf("expected completed 100%% job, got status=%s pct=%d", job.Status, job.ProgressPct)
	}

	// Explicit single-node update targeting an offline node still reports skipped with explanation.
	singleBody, _ := json.Marshal(map[string]any{"node_ids": []string{outdatedOfflineNode.ID}, "force": true})
	reqSingle := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/update-agents", bytes.NewReader(singleBody))
	reqSingle.Header.Set("Authorization", "Bearer "+token)
	reqSingle.Header.Set("Content-Type", "application/json")
	recSingle := httptest.NewRecorder()
	router.ServeHTTP(recSingle, reqSingle)
	if recSingle.Code != http.StatusOK {
		t.Fatalf("single-node POST /api/v1/nodes/update-agents status=%d body=%s", recSingle.Code, recSingle.Body.String())
	}
	var singleJob AgentUpdateJob
	if err := json.Unmarshal(recSingle.Body.Bytes(), &singleJob); err != nil {
		t.Fatal(err)
	}
	if singleJob.Total != 1 || singleJob.Skipped != 1 || singleJob.Nodes[0].NodeID != outdatedOfflineNode.ID {
		t.Fatalf("expected explicit single-node update to report skipped offline node, got: %+v", singleJob)
	}

	// Query status endpoint and verify latest job is returned
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/update-agents/status", nil)
	req2.Header.Set("Authorization", "Bearer "+token)
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/nodes/update-agents/status status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	var statusResp struct {
		TargetVersion string          `json:"target_version"`
		AgentImage    string          `json:"agent_image"`
		Job           *AgentUpdateJob `json:"job"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &statusResp); err != nil {
		t.Fatal(err)
	}
	if statusResp.TargetVersion != "0.5.0" || statusResp.Job == nil || statusResp.Job.ID != singleJob.ID {
		t.Fatalf("unexpected status response: %+v", statusResp)
	}
}

func TestResolveReachableSwarmAddr(t *testing.T) {
	n := &store.Node{HostIP: "203.0.113.5", SystemInfo: store.NodeSystemInfo{PublicIP: "198.51.100.8"}}
	if got := resolveReachableSwarmAddr("10.0.0.2:2377", n); got != "10.0.0.2:2377" {
		t.Fatalf("expected explicit advertise addr preserved, got %q", got)
	}
	if got := resolveReachableSwarmAddr("127.0.0.1:2377", n); got != "203.0.113.5:2377" {
		t.Fatalf("expected loopback advertise addr to fall back to configured public HostIP, got %q", got)
	}
	nPrivate := &store.Node{HostIP: "192.168.1.5", SystemInfo: store.NodeSystemInfo{PublicIP: "198.51.100.8"}}
	if got := resolveReachableSwarmAddr("127.0.0.1:2377", nPrivate); got != "198.51.100.8:2377" {
		t.Fatalf("expected private HostIP to fall back to detected PublicIP, got %q", got)
	}
	n2 := &store.Node{HostIP: "192.168.1.9"}
	if got := resolveReachableSwarmAddr("", n2); got != "192.168.1.9:2377" {
		t.Fatalf("expected fallback to host IP, got %q", got)
	}
}

func TestBatchAgentUpdate_IncludesSwarmMemberAgents(t *testing.T) {
	srv, _, _, localID, token := setupNodeVisibilityServer(t, true)
	srv.cfg.AgentImage = "huayu8/tinypass:latest"
	router := srv.Router()

	// Seed cached multi-node Swarm topology on the local manager with one ready worker and one offline (down) worker.
	srv.cacheSwarmClusterInfo(localID, &docker.SwarmClusterInfo{
		LocalNodeState:   "active",
		ControlAvailable: true,
		NodeID:           "sw-mgr-1",
		ClusterID:        "sw-cluster-1",
		SwarmNodes: []docker.SwarmNodeInfo{
			{ID: "sw-mgr-1", Hostname: "mgr-1", Role: "manager", State: "ready", IsSelf: true},
			{ID: "sw-wrk-1", Hostname: "wrk-1", Role: "worker", State: "ready"},
			{ID: "sw-wrk-down", Hostname: "wrk-down", Role: "worker", State: "down"},
		},
	})

	// Check GET /api/v1/nodes marks the uncovered Swarm member as needs_update=true.
	nodesReq := httptest.NewRequest(http.MethodGet, "/api/v1/nodes", nil)
	nodesReq.Header.Set("Authorization", "Bearer "+token)
	nodesRec := httptest.NewRecorder()
	router.ServeHTTP(nodesRec, nodesReq)
	if nodesRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/nodes status=%d body=%s", nodesRec.Code, nodesRec.Body.String())
	}
	var nodeList []nodeWithMetrics
	if err := json.Unmarshal(nodesRec.Body.Bytes(), &nodeList); err != nil {
		t.Fatal(err)
	}
	foundWorker := false
	for _, n := range nodeList {
		for _, m := range n.ClusterMembers {
			if m.Mode == "swarm_member" && m.SwarmNodeID == "sw-wrk-1" {
				foundWorker = true
				if !m.NeedsUpdate {
					t.Fatalf("expected outdated swarm member to have needs_update=true, got %+v", m)
				}
			}
		}
	}
	if !foundWorker {
		t.Fatalf("expected swarm member sw-wrk-1 in cluster_members")
	}

	// Trigger POST /api/v1/nodes/update-agents and verify the Swarm worker member is included in the job!
	req := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/update-agents", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/nodes/update-agents status=%d body=%s", rec.Code, rec.Body.String())
	}
	var job AgentUpdateJob
	if err := json.Unmarshal(rec.Body.Bytes(), &job); err != nil {
		t.Fatal(err)
	}
	if job.Total != 1 || len(job.Nodes) != 1 || !strings.HasPrefix(job.Nodes[0].NodeID, "swarm__") {
		t.Fatalf("expected swarm member included in batch update job, got %+v", job)
	}
}
