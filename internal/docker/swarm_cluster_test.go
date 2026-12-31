package docker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type rewriteHostTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (rt *rewriteHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = rt.target.Scheme
	clone.URL.Host = rt.target.Host
	clone.Host = rt.target.Host
	return rt.base.RoundTrip(clone)
}

func newMockDockerClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &Client{
		httpClient: &http.Client{
			Transport: &rewriteHostTransport{target: u, base: srv.Client().Transport},
		},
	}
}

func TestInspectSwarmCluster_ActiveManager(t *testing.T) {
	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + apiVersion + "/info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Swarm": map[string]any{
					"NodeID":           "mgr-1",
					"NodeAddr":         "10.0.0.10",
					"LocalNodeState":   "active",
					"ControlAvailable": true,
					"Managers":         1,
					"Nodes":            3,
					"RemoteManagers":   []map[string]any{{"NodeID": "mgr-1", "Addr": "10.0.0.10:2377"}},
					"Cluster":          map[string]any{"ID": "cluster-xyz"},
				},
			})
		case "/" + apiVersion + "/swarm":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ID": "cluster-xyz",
				"JoinTokens": map[string]any{
					"Worker":  "SWMTKN-1-worker",
					"Manager": "SWMTKN-1-manager",
				},
			})
		case "/" + apiVersion + "/nodes":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"ID":      "wrk-2",
					"Version": map[string]any{"Index": 12},
					"Spec": map[string]any{
						"Role":         "worker",
						"Availability": "active",
						"Labels":       map[string]string{"zone": "hk"},
					},
					"Description": map[string]any{
						"Hostname":  "worker-b",
						"Platform":  map[string]any{"Architecture": "x86_64", "OS": "linux"},
						"Resources": map[string]any{"NanoCPUs": int64(4_000_000_000), "MemoryBytes": int64(8 * 1024 * 1024 * 1024)},
						"Engine":    map[string]any{"EngineVersion": "27.3.1"},
					},
					"Status": map[string]any{"State": "ready", "Addr": "10.0.0.12"},
				},
				{
					"ID":      "mgr-1",
					"Version": map[string]any{"Index": 7},
					"Spec": map[string]any{
						"Role":         "manager",
						"Availability": "active",
					},
					"Description": map[string]any{
						"Hostname":  "manager-a",
						"Platform":  map[string]any{"Architecture": "x86_64", "OS": "linux"},
						"Resources": map[string]any{"NanoCPUs": int64(2_000_000_000), "MemoryBytes": int64(4 * 1024 * 1024 * 1024)},
						"Engine":    map[string]any{"EngineVersion": "27.3.1"},
					},
					"Status":        map[string]any{"State": "ready", "Addr": "10.0.0.10"},
					"ManagerStatus": map[string]any{"Leader": true, "Reachability": "reachable", "Addr": "10.0.0.10:2377"},
				},
				{
					"ID":      "mgr-2",
					"Version": map[string]any{"Index": 9},
					"Spec": map[string]any{
						"Role":         "manager",
						"Availability": "drain",
					},
					"Description": map[string]any{
						"Hostname": "manager-b",
					},
					"Status":        map[string]any{"State": "ready", "Addr": "10.0.0.11"},
					"ManagerStatus": map[string]any{"Leader": false, "Reachability": "reachable", "Addr": "10.0.0.11:2377"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	})

	info, err := c.InspectSwarmCluster(context.Background())
	if err != nil {
		t.Fatalf("InspectSwarmCluster failed: %v", err)
	}
	if info.LocalNodeState != "active" || !info.ControlAvailable {
		t.Fatalf("unexpected cluster state: %+v", info)
	}
	if info.ClusterID != "cluster-xyz" || info.WorkerToken != "SWMTKN-1-worker" || info.ManagerToken != "SWMTKN-1-manager" {
		t.Fatalf("unexpected cluster metadata: %+v", info)
	}
	if !strings.Contains(info.JoinWorkerCmd, "SWMTKN-1-worker 10.0.0.10:2377") {
		t.Fatalf("unexpected join worker cmd: %q", info.JoinWorkerCmd)
	}
	if info.Managers != 2 || info.NodesCount != 3 || len(info.SwarmNodes) != 3 {
		t.Fatalf("expected 2 managers and 3 nodes, got managers=%d total=%d", info.Managers, info.NodesCount)
	}
	// Verify ordering: leader first, then manager, then worker
	if info.SwarmNodes[0].ID != "mgr-1" || !info.SwarmNodes[0].Leader || !info.SwarmNodes[0].IsSelf {
		t.Fatalf("expected mgr-1 leader first with IsSelf=true, got %+v", info.SwarmNodes[0])
	}
	if info.SwarmNodes[1].ID != "mgr-2" || info.SwarmNodes[2].ID != "wrk-2" {
		t.Fatalf("unexpected node sort order: %+v", info.SwarmNodes)
	}
	if info.SwarmNodes[2].CPUCores != 4 || info.SwarmNodes[2].Labels["zone"] != "hk" {
		t.Fatalf("unexpected worker fields: %+v", info.SwarmNodes[2])
	}
}

func TestInspectSwarmCluster_InactiveSkipsManagerCalls(t *testing.T) {
	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+apiVersion+"/info" {
			t.Fatalf("unexpected call to %s for inactive swarm", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Swarm": map[string]any{
				"LocalNodeState":   "inactive",
				"ControlAvailable": false,
			},
		})
	})

	info, err := c.InspectSwarmCluster(context.Background())
	if err != nil {
		t.Fatalf("InspectSwarmCluster inactive failed: %v", err)
	}
	if info.LocalNodeState != "inactive" || info.ControlAvailable || len(info.SwarmNodes) != 0 {
		t.Fatalf("unexpected inactive swarm info: %+v", info)
	}
}

func TestSwarmActions_InitJoinLeaveUpdateRemove(t *testing.T) {
	var seen []string
	var lastUpdateBody map[string]any
	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/"+apiVersion+"/swarm/init":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["ListenAddr"] != "0.0.0.0:2377" || body["AdvertiseAddr"] != "10.0.0.10" {
				t.Fatalf("unexpected init payload: %+v", body)
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/"+apiVersion+"/swarm/join":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["JoinToken"] != "SWMTKN-1-worker" {
				t.Fatalf("unexpected join payload: %+v", body)
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/"+apiVersion+"/swarm/leave":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/"+apiVersion+"/nodes/node-abc":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ID":      "node-abc",
				"Version": map[string]any{"Index": 42},
				"Spec": map[string]any{
					"Role":         "worker",
					"Availability": "active",
					"Labels":       map[string]string{"old": "1"},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/"+apiVersion+"/nodes/node-abc/update":
			if r.URL.Query().Get("version") != "42" {
				t.Fatalf("expected version=42, got %q", r.URL.Query().Get("version"))
			}
			_ = json.NewDecoder(r.Body).Decode(&lastUpdateBody)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodDelete && r.URL.Path == "/"+apiVersion+"/nodes/node-abc":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	})
	exec := NewExecutor(c, t.TempDir(), "tinypass-net")
	ctx := context.Background()

	if err := exec.ExecuteSwarmAction(ctx, SwarmActionRequest{Action: "init", AdvertiseAddr: "10.0.0.10"}); err != nil {
		t.Fatalf("init failed: %v", err)
	}
	if err := exec.ExecuteSwarmAction(ctx, SwarmActionRequest{Action: "join", RemoteAddrs: []string{"10.0.0.10:2377"}, JoinToken: "SWMTKN-1-worker"}); err != nil {
		t.Fatalf("join failed: %v", err)
	}
	if err := exec.ExecuteSwarmAction(ctx, SwarmActionRequest{Action: "join"}); err == nil {
		t.Fatal("expected error when join missing token/addrs")
	}
	if err := exec.ExecuteSwarmAction(ctx, SwarmActionRequest{Action: "leave", Force: true}); err != nil {
		t.Fatalf("leave failed: %v", err)
	}
	if err := exec.ExecuteSwarmAction(ctx, SwarmActionRequest{
		Action:       "update_node",
		SwarmNodeID:  "node-abc",
		Role:         "manager",
		Availability: "drain",
		Labels:       map[string]string{"region": "sg", "  ": "ignored"},
		UpdateLabels: true,
	}); err != nil {
		t.Fatalf("update_node failed: %v", err)
	}
	if lastUpdateBody["Role"] != "manager" || lastUpdateBody["Availability"] != "drain" {
		t.Fatalf("unexpected updated spec: %+v", lastUpdateBody)
	}
	labels, _ := lastUpdateBody["Labels"].(map[string]any)
	if len(labels) != 1 || labels["region"] != "sg" {
		t.Fatalf("expected sanitized labels map, got %+v", labels)
	}
	if err := exec.ExecuteSwarmAction(ctx, SwarmActionRequest{Action: "update_node", SwarmNodeID: "node-abc", Role: "invalid"}); err == nil {
		t.Fatal("expected error on invalid role")
	}
	if err := exec.ExecuteSwarmAction(ctx, SwarmActionRequest{Action: "remove_node", SwarmNodeID: "node-abc", Force: true}); err != nil {
		t.Fatalf("remove_node failed: %v", err)
	}
	if err := exec.ExecuteSwarmAction(ctx, SwarmActionRequest{Action: "unknown"}); err == nil {
		t.Fatal("expected error on unsupported action")
	}

	joined := strings.Join(seen, "\n")
	for _, want := range []string{
		"POST /" + apiVersion + "/swarm/init",
		"POST /" + apiVersion + "/swarm/join",
		"POST /" + apiVersion + "/swarm/leave?force=true",
		"POST /" + apiVersion + "/nodes/node-abc/update?version=42",
		"DELETE /" + apiVersion + "/nodes/node-abc?force=true",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected request %q in:\n%s", want, joined)
		}
	}
}

func TestContainerStatsUsesOneShotAndExposesCounters(t *testing.T) {
	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+apiVersion+"/containers/cid123/stats" ||
			r.URL.Query().Get("stream") != "false" ||
			r.URL.Query().Get("one-shot") != "true" {
			t.Fatalf("expected one-shot stats request, got %s", r.URL.RequestURI())
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"cpu_stats": map[string]any{
				"cpu_usage":        map[string]any{"total_usage": uint64(500_000_000)},
				"system_cpu_usage": uint64(20_000_000_000),
				"online_cpus":      uint64(4),
			},
			"memory_stats": map[string]any{
				"usage": uint64(150 * 1024 * 1024),
				"limit": uint64(512 * 1024 * 1024),
				"stats": map[string]uint64{"inactive_file": 22 * 1024 * 1024},
			},
			"networks": map[string]any{
				"eth0": map[string]uint64{"rx_bytes": 12345, "tx_bytes": 67890},
			},
			"pids_stats": map[string]uint64{"current": 14},
		})
	})

	snap, err := c.ContainerStats(context.Background(), "cid123")
	if err != nil {
		t.Fatalf("ContainerStats failed: %v", err)
	}
	if snap.TotalCPUUsage != 500_000_000 || snap.SystemCPUUsage != 20_000_000_000 || snap.OnlineCPUs != 4 {
		t.Fatalf("unexpected CPU counters: %+v", snap)
	}
	if snap.MemBytes != 128*1024*1024 || snap.NetRxBytes != 12345 || snap.NetTxBytes != 67890 || snap.PIDs != 14 {
		t.Fatalf("unexpected mem/net/pids: %+v", snap)
	}
}

func TestResolveRoutableContainerIP_AutoConnectsSelfToOverlayNetwork(t *testing.T) {
	origInContainer := detectRunningInContainer
	origHostname := detectHostname
	t.Cleanup(func() {
		detectRunningInContainer = origInContainer
		detectHostname = origHostname
	})
	detectRunningInContainer = func() bool { return true }
	detectHostname = func() (string, error) { return "self-agent-12", nil }

	var connectedNet, connectedCID string
	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/"+apiVersion+"/containers/target-1/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id": "target-1",
				"NetworkSettings": map[string]any{
					"Networks": map[string]any{
						"ingress":              map[string]any{"IPAddress": "10.0.0.5"},
						"docker_gwbridge":      map[string]any{"IPAddress": "172.18.0.5"},
						"tinypass-net-overlay": map[string]any{"IPAddress": "10.0.1.10"},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/"+apiVersion+"/containers/self-agent-12/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":         "self-agent-full-id",
				"HostConfig": map[string]any{"NetworkMode": "bridge"},
				"NetworkSettings": map[string]any{
					"Networks": map[string]any{
						"bridge": map[string]any{"IPAddress": "172.17.0.2"},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/"+apiVersion+"/networks/tinypass-net-overlay/connect":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			connectedNet = "tinypass-net-overlay"
			connectedCID = body["Container"]
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	})

	ip, err := c.ResolveRoutableContainerIP(context.Background(), "target-1", "tinypass-net")
	if err != nil {
		t.Fatalf("ResolveRoutableContainerIP failed: %v", err)
	}
	if ip != "10.0.1.10" {
		t.Fatalf("expected overlay IP 10.0.1.10, got %q", ip)
	}
	if connectedNet != "tinypass-net-overlay" || connectedCID != "self-agent-full-id" {
		t.Fatalf("expected self container auto-connected to tinypass-net-overlay, got net=%q cid=%q", connectedNet, connectedCID)
	}
}

func TestResolveRoutableContainerIP_HostNetworkModePrefersGwBridge(t *testing.T) {
	origInContainer := detectRunningInContainer
	origHostname := detectHostname
	t.Cleanup(func() {
		detectRunningInContainer = origInContainer
		detectHostname = origHostname
	})
	detectRunningInContainer = func() bool { return true }
	detectHostname = func() (string, error) { return "host-agent", nil }

	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			t.Fatalf("should not call network connect in host network mode: %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/" + apiVersion + "/containers/target-2/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id": "target-2",
				"NetworkSettings": map[string]any{
					"Networks": map[string]any{
						"ingress":         map[string]any{"IPAddress": "10.0.0.5"},
						"docker_gwbridge": map[string]any{"IPAddress": "172.18.0.9"},
						"tinypass-net":    map[string]any{"IPAddress": "10.0.1.10"},
					},
				},
			})
		case "/" + apiVersion + "/containers/host-agent/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":         "host-agent-full",
				"HostConfig": map[string]any{"NetworkMode": "host"},
			})
		default:
			http.NotFound(w, r)
		}
	})

	ip, err := c.ResolveRoutableContainerIP(context.Background(), "target-2", "tinypass-net")
	if err != nil {
		t.Fatalf("ResolveRoutableContainerIP host mode failed: %v", err)
	}
	if ip != "172.18.0.9" {
		t.Fatalf("expected docker_gwbridge IP 172.18.0.9 in host mode, got %q", ip)
	}
}

func TestEnsureSwarmNodeAgentService_CreateNoopAndRemove(t *testing.T) {
	var createdPayload map[string]any
	createCalls := 0
	removeCalls := 0
	var storedLabels map[string]any

	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/"+apiVersion+"/services/"+DefaultSwarmNodeAgentServiceName:
			if createdPayload == nil {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ID":      "svc-agent-1",
				"Version": map[string]any{"Index": 3},
				"Spec": map[string]any{
					"Labels": storedLabels,
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/"+apiVersion+"/services/create":
			createCalls++
			_ = json.NewDecoder(r.Body).Decode(&createdPayload)
			storedLabels, _ = createdPayload["Labels"].(map[string]any)
			_ = json.NewEncoder(w).Encode(map[string]any{"ID": "svc-agent-1"})
		case r.Method == http.MethodDelete && r.URL.Path == "/"+apiVersion+"/services/"+DefaultSwarmNodeAgentServiceName:
			removeCalls++
			createdPayload = nil
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	})

	spec := SwarmNodeAgentSpec{
		Image:          "huayu8/tinypass:latest",
		ServerURL:      "https://panel.example.com",
		Token:          "secret-token",
		ClusterNodeID:  "cluster-1",
		ExcludeNodeIDs: []string{"mgr-self-id"},
	}

	changed, err := c.EnsureSwarmNodeAgentService(context.Background(), spec)
	if err != nil || !changed || createCalls != 1 {
		t.Fatalf("first EnsureSwarmNodeAgentService failed: changed=%v calls=%d err=%v", changed, createCalls, err)
	}
	mode, _ := createdPayload["Mode"].(map[string]any)
	if _, isGlobal := mode["Global"]; !isGlobal {
		t.Fatalf("expected Global Swarm mode, got %+v", mode)
	}
	tt, _ := createdPayload["TaskTemplate"].(map[string]any)
	pl, _ := tt["Placement"].(map[string]any)
	constraints, _ := pl["Constraints"].([]any)
	if len(constraints) != 1 || constraints[0] != "node.id != mgr-self-id" {
		t.Fatalf("expected manager exclusion constraint, got %+v", constraints)
	}

	// Second call with identical spec must be a no-op
	changed, err = c.EnsureSwarmNodeAgentService(context.Background(), spec)
	if err != nil || changed || createCalls != 1 {
		t.Fatalf("expected idempotent no-op on second call, got changed=%v calls=%d err=%v", changed, createCalls, err)
	}

	if err := c.RemoveSwarmNodeAgentService(context.Background(), ""); err != nil || removeCalls != 1 {
		t.Fatalf("RemoveSwarmNodeAgentService failed: calls=%d err=%v", removeCalls, err)
	}
}

func TestDetectSwarmNetworkMode_ManagerStatusAddrQuirk(t *testing.T) {
	// A usable node address and another reachable manager cannot fix this
	// manager's own Raft endpoint.
	for _, endpoint := range []string{"127.0.0.1:2377", "0.0.0.0:2377", "[::1]:2377", "[::]:2377"} {
		info := &SwarmClusterInfo{
			LocalNodeState: "active", ControlAvailable: true, NodeID: "mgr-1", NodeAddr: "10.200.0.1",
			RemoteManagers: []string{"10.200.0.2:2377"},
			SwarmNodes: []SwarmNodeInfo{
				{ID: "mgr-1", Role: "manager", State: "ready", IsSelf: true, Addr: "10.200.0.1", ManagerAddr: endpoint},
				{ID: "mgr-2", Role: "manager", State: "ready", Addr: "10.200.0.2", ManagerAddr: "10.200.0.2:2377"},
			},
		}
		if got := DetectSwarmNetworkMode(info); got != "loopback" {
			t.Errorf("ManagerStatus.Addr=%q: expected loopback, got %q", endpoint, got)
		}
	}

	// Leader reports Status.Addr=0.0.0.0 or 127.0.0.1 while ManagerAddr is 10.200.0.1:2377
	// and remote workers are ready on WireGuard IPs -> must classify as "private", not "loopback".
	for _, rawAddr := range []string{"0.0.0.0", "127.0.0.1"} {
		info := &SwarmClusterInfo{
			LocalNodeState:   "active",
			ControlAvailable: true,
			NodeID:           "mgr-1",
			NodeAddr:         rawAddr,
			RemoteManagers:   []string{"10.200.0.1:2377"},
			SwarmNodes: []SwarmNodeInfo{
				{ID: "mgr-1", Hostname: "mgr", Role: "manager", State: "ready", IsSelf: true, Leader: true, Addr: rawAddr, ManagerAddr: "10.200.0.1:2377"},
				{ID: "wrk-1", Hostname: "wrk", Role: "worker", State: "ready", Addr: "10.200.0.2"},
			},
		}
		if got := DetectSwarmNetworkMode(info); got != "private" {
			t.Fatalf("rawAddr=%q: expected private when ManagerAddr=10.200.0.1:2377 and remote worker ready, got %q", rawAddr, got)
		}
	}

	// Genuine post-reboot loopback fallback: Manager Status.Addr=127.0.0.1 and NO remote nodes are ready.
	broken := &SwarmClusterInfo{
		LocalNodeState:   "active",
		ControlAvailable: true,
		NodeID:           "mgr-1",
		NodeAddr:         "127.0.0.1",
		RemoteManagers:   []string{"10.200.0.1:2377"},
		SwarmNodes: []SwarmNodeInfo{
			{ID: "mgr-1", Hostname: "mgr", Role: "manager", State: "ready", IsSelf: true, Leader: true, Addr: "127.0.0.1", ManagerAddr: "10.200.0.1:2377"},
			{ID: "wrk-1", Hostname: "wrk", Role: "worker", State: "down", Addr: "10.200.0.2"},
		},
	}
	if got := DetectSwarmNetworkMode(broken); got != "loopback" {
		t.Fatalf("expected loopback when Manager NodeAddr=127.0.0.1 and remote workers are down, got %q", got)
	}
}
