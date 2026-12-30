package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/store"
)

func TestCreateNodeSupportsSwarmModeAndPersistsAcrossTokenRotation(t *testing.T) {
	s, _, _, _, token := setupNodeVisibilityServer(t, true)
	router := s.Router()

	doReq := func(method, path, body string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return w.Body.Bytes()
	}

	// 1. Public cluster mode embeds TINYPASS_SWARM_MODE=public
	raw := doReq("POST", "/nodes", `{"name":"aws-pub","host_ip":"3.106.114.51","labels":["prod"],"swarm_mode":"public"}`, 201)
	var created struct {
		Node           store.Node `json:"node"`
		SwarmMode      string     `json:"swarm_mode"`
		InstallCommand string     `json:"install_command"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	if created.SwarmMode != "public" || !strings.Contains(created.InstallCommand, "TINYPASS_SWARM_MODE=public") {
		t.Fatalf("expected TINYPASS_SWARM_MODE=public in install_command, got mode=%q cmd=%s", created.SwarmMode, created.InstallCommand)
	}

	// Rotating token preserves the saved swarm_mode
	rawRot := doReq("POST", "/nodes/"+created.Node.ID+"/token/rotate", "", 200)
	if !strings.Contains(string(rawRot), "TINYPASS_SWARM_MODE=public") {
		t.Fatalf("expected rotated command to preserve TINYPASS_SWARM_MODE=public, got: %s", string(rawRot))
	}

	// 2. Private cluster mode embeds TINYPASS_SWARM_MODE=private
	rawPriv := doReq("POST", "/nodes", `{"name":"vpc-priv","host_ip":"","labels":[],"swarm_mode":"private"}`, 201)
	if !strings.Contains(string(rawPriv), "TINYPASS_SWARM_MODE=private") {
		t.Fatalf("expected TINYPASS_SWARM_MODE=private, got: %s", string(rawPriv))
	}

	// 3. Skip init mode omits TINYPASS_SWARM_MODE
	rawNone := doReq("POST", "/nodes", `{"name":"worker-only","host_ip":"","labels":[],"swarm_mode":"none"}`, 201)
	if strings.Contains(string(rawNone), "TINYPASS_SWARM_MODE") {
		t.Fatalf("expected no TINYPASS_SWARM_MODE for none, got: %s", string(rawNone))
	}
}

func TestSwarmNetworkModeDetectionAndAutomatedSwitch(t *testing.T) {
	// Verify DetectSwarmNetworkMode across all 4 states
	if got := docker.DetectSwarmNetworkMode(&docker.SwarmClusterInfo{
		LocalNodeState: "active", NodeAddr: "127.0.0.1",
	}); got != "loopback" {
		t.Fatalf("expected loopback, got %q", got)
	}
	if got := docker.DetectSwarmNetworkMode(&docker.SwarmClusterInfo{
		LocalNodeState: "active", NodeAddr: "3.106.114.51",
		SwarmNodes: []docker.SwarmNodeInfo{
			{ID: "m1", State: "ready", Addr: "3.106.114.51"},
			{ID: "w1", State: "ready", Addr: "13.239.97.149"},
		},
	}); got != "public" {
		t.Fatalf("expected public, got %q", got)
	}
	if got := docker.DetectSwarmNetworkMode(&docker.SwarmClusterInfo{
		LocalNodeState: "active", NodeAddr: "172.26.5.22",
		SwarmNodes: []docker.SwarmNodeInfo{
			{ID: "m1", State: "ready", Addr: "172.26.5.22"},
			{ID: "w1", State: "ready", Addr: "172.26.5.187"},
		},
	}); got != "private" {
		t.Fatalf("expected private, got %q", got)
	}
	if got := docker.DetectSwarmNetworkMode(&docker.SwarmClusterInfo{
		LocalNodeState: "active", NodeAddr: "172.26.5.22",
		SwarmNodes: []docker.SwarmNodeInfo{
			{ID: "m1", State: "ready", Addr: "172.26.5.22"},
			{ID: "w1", State: "ready", Addr: "13.239.97.149"},
		},
	}); got != "mixed" {
		t.Fatalf("expected mixed, got %q", got)
	}

	// End-to-end test of GET switch-mode/plan + POST switch-mode + GET switch-mode/status
	// against a mock Docker Swarm Engine starting from loopback 127.0.0.1 -> public 3.106.114.51.
	var mu sync.Mutex
	currentAddr := "127.0.0.1"
	sawForceNewCluster := false
	hasGhostUnknown := true
	removedGhostID := ""
	mockDocker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		addr := currentAddr
		ghost := hasGhostUnknown
		mu.Unlock()
		p := r.URL.Path
		switch {
		case strings.HasSuffix(p, "/info"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Swarm": map[string]any{
					"NodeID":           "mgr-node-1",
					"NodeAddr":         addr,
					"LocalNodeState":   "active",
					"ControlAvailable": true,
					"Managers":         1,
					"Nodes":            1,
					"Cluster":          map[string]any{"ID": "cluster-xyz"},
					"RemoteManagers":   []map[string]any{{"NodeID": "mgr-node-1", "Addr": addr + ":2377"}},
				},
			})
		case strings.HasSuffix(p, "/nodes"):
			nodes := []map[string]any{
				{
					"ID":      "mgr-node-1",
					"Version": map[string]any{"Index": 1},
					"Spec":    map[string]any{"Role": "manager", "Availability": "active"},
					"Description": map[string]any{
						"Hostname": "ip-172-26-5-22",
						"Platform": map[string]any{"OS": "linux", "Architecture": "amd64"},
					},
					"Status":        map[string]any{"State": "ready", "Addr": addr},
					"ManagerStatus": map[string]any{"Leader": true, "Reachability": "reachable", "Addr": addr + ":2377"},
				},
			}
			if ghost {
				nodes = append(nodes, map[string]any{
					"ID":      "old-worker-unknown",
					"Version": map[string]any{"Index": 1},
					"Spec":    map[string]any{"Role": "worker", "Availability": "active"},
					"Description": map[string]any{
						"Hostname": "ip-172-26-5-187",
						"Platform": map[string]any{"OS": "linux", "Architecture": "amd64"},
					},
					"Status": map[string]any{"State": "unknown", "Addr": "13.239.97.149"},
				})
			}
			_ = json.NewEncoder(w).Encode(nodes)
		case r.Method == http.MethodDelete && strings.Contains(p, "/nodes/old-worker-unknown"):
			mu.Lock()
			hasGhostUnknown = false
			removedGhostID = "old-worker-unknown"
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case strings.HasSuffix(p, "/swarm"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ID":         "cluster-xyz",
				"JoinTokens": map[string]any{"Worker": "SWMTKN-1-worker-new", "Manager": "SWMTKN-1-mgr-new"},
			})
		case strings.HasSuffix(p, "/swarm/init"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			if adv, _ := body["AdvertiseAddr"].(string); adv != "" {
				currentAddr = adv
			}
			if f, _ := body["ForceNewCluster"].(bool); f {
				sawForceNewCluster = true
			}
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`"mgr-node-1"`))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer mockDocker.Close()

	s, st, _, localID, token := setupNodeVisibilityServer(t, true)
	ctx := t.Context()
	if err := st.UpdateNodeHeartbeat(ctx, localID, "online", "3.106.114.51", "0.5.0", store.NodeSystemInfo{
		Hostname:  "ip-172-26-5-22",
		PublicIP:  "3.106.114.51",
		PrivateIP: "172.26.5.22",
	}, true); err != nil {
		t.Fatal(err)
	}

	// Point local hub Docker client at our mock HTTP Docker server
	dc := docker.NewHTTPClientForTest(mockDocker.URL)
	exec := docker.NewExecutor(dc, t.TempDir(), "tinypass-net")
	s.hub = hub.New(st, localID, exec, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	router := s.Router()
	doReq := func(method, path, body string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return w.Body.Bytes()
	}

	// 1. Pre-flight plan detects current loopback mode and recommends public IP 3.106.114.51
	planRaw := doReq("GET", "/nodes/"+localID+"/swarm/switch-mode/plan?mode=public", "", 200)
	var plan SwarmSwitchPlan
	if err := json.Unmarshal(planRaw, &plan); err != nil {
		t.Fatal(err)
	}
	if plan.CurrentMode != "loopback" || len(plan.Members) != 1 || plan.Members[0].TargetAddr != "3.106.114.51" {
		t.Fatalf("unexpected plan: %+v", plan)
	}

	// 2. Reject invalid private IP when requesting public mode
	doReq("POST", "/nodes/"+localID+"/swarm/switch-mode", `{"mode":"public","manager_advertise_addr":"172.26.5.22"}`, 400)

	// 3. Execute automated switch to public mode (3.106.114.51)
	jobRaw := doReq("POST", "/nodes/"+localID+"/swarm/switch-mode", `{"mode":"public"}`, 202)
	var job SwarmSwitchJob
	if err := json.Unmarshal(jobRaw, &job); err != nil {
		t.Fatal(err)
	}

	// Poll status until completed
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		stRaw := doReq("GET", "/nodes/"+localID+"/swarm/switch-mode/status?job_id="+job.ID, "", 200)
		var out struct {
			Job *SwarmSwitchJob `json:"job"`
		}
		if err := json.Unmarshal(stRaw, &out); err != nil || out.Job == nil {
			t.Fatalf("unexpected status response: %s", string(stRaw))
		}
		if out.Job.Status != "running" {
			if out.Job.Status != "completed" {
				t.Fatalf("expected completed switch job, got %+v", out.Job)
			}
			if !sawForceNewCluster {
				t.Fatal("expected ForceNewCluster=true on Manager /swarm/init")
			}
			mu.Lock()
			gotRemoved := removedGhostID
			mu.Unlock()
			if gotRemoved != "old-worker-unknown" {
				t.Fatalf("expected stale unknown worker node to be cleaned up, removed=%q cleaned=%v", gotRemoved, out.Job.CleanedOldIDs)
			}
			if out.Job.Swarm == nil || out.Job.Swarm.NetworkMode != "public" || out.Job.Swarm.NodeAddr != "3.106.114.51" {
				t.Fatalf("expected rebuilt swarm in public mode at 3.106.114.51, got %+v", out.Job.Swarm)
			}
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatal("timed out waiting for swarm switch job to complete")
}

func TestSelectActiveSwarmMembersIncludesDownNodesWithOnlineAgentsAndDeduplicates(t *testing.T) {
	nodes := []docker.SwarmNodeInfo{
		{ID: "mgr-1", Hostname: "ip-172-26-5-22", Role: "manager", State: "ready", Addr: "127.0.0.1", IsSelf: true},
		{ID: "wrk-down-online", Hostname: "ip-172-26-5-187", Role: "worker", State: "down", Addr: "10.200.0.2"},
		{ID: "wrk-down-offline", Hostname: "ghost-worker", Role: "worker", State: "down", Addr: "10.200.0.99"},
		{ID: "wrk-dup-down", Hostname: "ip-172-26-9-71", Role: "worker", State: "down", Addr: "10.200.0.3"},
		{ID: "wrk-dup-ready", Hostname: "ip-172-26-9-71", Role: "worker", State: "ready", Addr: "10.200.0.3"},
	}
	bySwarmID := map[string]ServerMonitorItem{
		"mgr-1":            {ID: "node-mgr", SwarmNodeID: "mgr-1"},
		"wrk-down-online":  {ID: "swarm__node-mgr__wrk-down-online", SwarmNodeID: "wrk-down-online"},
		"wrk-down-offline": {ID: "swarm__node-mgr__wrk-down-offline", SwarmNodeID: "wrk-down-offline"},
		"wrk-dup-down":     {ID: "swarm__node-mgr__wrk-dup-down", SwarmNodeID: "wrk-dup-down"},
		"wrk-dup-ready":    {ID: "swarm__node-mgr__wrk-dup-ready", SwarmNodeID: "wrk-dup-ready"},
	}
	online := map[string]bool{
		"node-mgr":                          true,
		"swarm__node-mgr__wrk-down-online":  true,
		"swarm__node-mgr__wrk-dup-down":     true,
		"swarm__node-mgr__wrk-dup-ready":    true,
		"swarm__node-mgr__wrk-down-offline": false,
	}

	got := selectActiveSwarmMembers(nodes, bySwarmID, func(id string) bool { return online[id] })
	if len(got) != 3 {
		t.Fatalf("expected 3 active/recoverable members, got %d: %+v", len(got), got)
	}
	wantIDs := []string{"mgr-1", "wrk-down-online", "wrk-dup-ready"}
	for i, want := range wantIDs {
		if got[i].ID != want {
			t.Fatalf("member[%d] = %q, want %q (all=%+v)", i, got[i].ID, want, got)
		}
	}
}
