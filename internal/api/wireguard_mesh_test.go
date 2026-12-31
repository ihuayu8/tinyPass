package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/store"
)

func TestAssessNATVXLANDetectionScenarios(t *testing.T) {
	notLocal := false
	isLocal := true

	// Case 1: AWS 1:1 NAT confirmed both by host NIC check and live traffic (gossip OK, non-replica refused, task timeout).
	natReport := &networkReport{
		Nodes: []diagnosticNode{
			{ID: "m1", Name: "ip-172-26-5-22", Role: "manager", State: "ready", IP: "3.106.114.51", PublicIP: "3.106.114.51", PrivateIP: "172.26.5.22", SwarmAddrLocal: &notLocal, Running: 0},
			{ID: "w1", Name: "ip-172-26-5-187", Role: "worker", State: "ready", IP: "13.239.97.149", PublicIP: "13.239.97.149", PrivateIP: "172.26.5.187", SwarmAddrLocal: &notLocal, Running: 1},
		},
		Service: &diagnosticService{
			Name:   "agent2api",
			Actual: &store.PortMapping{HostPort: 3065, ContainerPort: 3065, Protocol: "tcp", PublishMode: "ingress"},
		},
		Checks: []connectionCheck{
			{Source: "m1", Target: "w1", DiagnosticTarget: docker.DiagnosticTarget{Kind: "gossip", IP: "13.239.97.149", Port: 7946}, TCPResult: docker.TCPResult{Status: "ok", LatencyMS: 0.3}},
			{Source: "w1", Target: "m1", DiagnosticTarget: docker.DiagnosticTarget{Kind: "gossip", IP: "3.106.114.51", Port: 7946}, TCPResult: docker.TCPResult{Status: "ok", LatencyMS: 0.3}},
			{Source: "m1", Target: "w1", DiagnosticTarget: docker.DiagnosticTarget{Kind: "published", IP: "13.239.97.149", Port: 3065}, TCPResult: docker.TCPResult{Status: "ok", LatencyMS: 0.4}},
			{Source: "w1", Target: "m1", DiagnosticTarget: docker.DiagnosticTarget{Kind: "published", IP: "3.106.114.51", Port: 3065}, TCPResult: docker.TCPResult{Status: "refused", LatencyMS: 0.4}},
			{Source: "m1", Target: "w1", DiagnosticTarget: docker.DiagnosticTarget{Kind: "task", IP: "10.0.1.8", Port: 3065, Network: "tinypass-net"}, TCPResult: docker.TCPResult{Status: "timeout", LatencyMS: 2000}},
		},
	}
	res := assessNATVXLAN(natReport)
	if res == nil || !res.Detected || res.Status != "detected" || !res.ConfirmedByHostNAT || !res.ConfirmedByTraffic || !res.WireGuardRecommended {
		t.Fatalf("expected confirmed NAT VXLAN detection, got %+v", res)
	}

	// Case 2: All nodes running Swarm on WireGuard virtual private interface (tpwg0).
	wgReport := &networkReport{
		Nodes: []diagnosticNode{
			{ID: "m1", Name: "m", Role: "manager", State: "ready", IP: "10.200.0.1", PublicIP: "3.106.114.51", SwarmAddrLocal: &isLocal, WireGuardIP: "10.200.0.1", WireGuardReady: true},
			{ID: "w1", Name: "w", Role: "worker", State: "ready", IP: "10.200.0.2", PublicIP: "13.239.97.149", SwarmAddrLocal: &isLocal, WireGuardIP: "10.200.0.2", WireGuardReady: true},
		},
	}
	wgRes := assessNATVXLAN(wgReport)
	if wgRes == nil || wgRes.Detected || !wgRes.WireGuardActive || wgRes.Status != "ok" {
		t.Fatalf("expected clean WireGuard ok assessment, got %+v", wgRes)
	}
}

func TestOneClickWireGuardMeshAndAutoSwarmSwitch(t *testing.T) {
	s, st, _, _, owner := setupNodeVisibilityServer(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	mgrNode := &store.Node{
		Name:            "aws-cluster",
		Mode:            "remote",
		HostIP:          "3.106.114.51",
		TokenHash:       crypto.HashToken("wg-mgr-token"),
		Status:          "online",
		DockerAvailable: true,
		SystemInfo: store.NodeSystemInfo{
			PublicIP:  "3.106.114.51",
			PrivateIP: "172.26.5.22",
			Hostname:  "ip-172-26-5-22",
		},
	}
	if err := st.CreateNode(ctx, mgrNode); err != nil {
		t.Fatal(err)
	}
	workerToken, err := s.getOrCreateSwarmAgentToken(ctx, mgrNode.ID)
	if err != nil {
		t.Fatal(err)
	}

	router := s.Router()
	server := httptest.NewServer(router)
	defer server.Close()

	var mu sync.Mutex
	sw := docker.SwarmClusterInfo{
		LocalNodeState:   "active",
		ControlAvailable: true,
		NodeID:           "mgr-1",
		NodeAddr:         "3.106.114.51",
		ClusterID:        "cluster-wg",
		Managers:         1,
		NodesCount:       2,
		WorkerToken:      "SWMTKN-1-worker-wg",
		ManagerToken:     "SWMTKN-1-mgr-wg",
		SwarmNodes: []docker.SwarmNodeInfo{
			{ID: "mgr-1", Hostname: "ip-172-26-5-22", Role: "manager", State: "ready", Availability: "active", Addr: "3.106.114.51", ManagerAddr: "3.106.114.51:2377", IsSelf: true, Leader: true},
			{ID: "wrk-old", Hostname: "ip-172-26-5-187", Role: "worker", State: "ready", Availability: "active", Addr: "13.239.97.149"},
		},
	}

	wgApplied := map[string]docker.WireGuardSetupRequest{}
	var wg sync.WaitGroup
	agentCtx, stopAgents := context.WithCancel(ctx)
	defer wg.Wait()
	defer stopAgents()

	connect := func(worker bool) {
		headers := http.Header{}
		headers.Set(hub.HeaderAgentCapabilities, strings.Join(hub.AgentCapabilities(), ","))
		headers.Set(hub.HeaderAgentVersion, "0.5.0")
		id := mgrNode.ID
		hostKey := "mgr"
		if worker {
			headers.Set("Authorization", "Bearer "+workerToken)
			headers.Set(hub.HeaderAgentRole, "swarm-member")
			headers.Set(hub.HeaderClusterNodeID, mgrNode.ID)
			headers.Set(hub.HeaderSwarmNodeID, "wrk-old")
			headers.Set(hub.HeaderSwarmHostname, "ip-172-26-5-187")
			id = hub.SwarmMemberKey(mgrNode.ID, "wrk-old")
			hostKey = "wrk"
		} else {
			headers.Set("Authorization", "Bearer wg-mgr-token")
		}
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/v1/agent/ws", &websocket.DialOptions{HTTPHeader: headers})
		if err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			defer ws.CloseNow()
			for {
				var env hub.Envelope
				if wsjson.Read(agentCtx, ws, &env) != nil {
					return
				}
				var data any
				switch env.Type {
				case hub.MsgSwarmInspect:
					mu.Lock()
					cp := sw
					cp.SwarmNodes = append([]docker.SwarmNodeInfo(nil), sw.SwarmNodes...)
					mu.Unlock()
					data = cp
				case hub.MsgWireGuardMesh:
					var req docker.WireGuardSetupRequest
					_ = json.Unmarshal(env.Payload, &req)
					mu.Lock()
					if req.Action == "up" {
						wgApplied[hostKey] = req
					}
					savedReq := wgApplied[hostKey]
					mu.Unlock()
					var peers []docker.WireGuardPeerStatus
					for _, p := range savedReq.Peers {
						pip := strings.TrimSuffix(p.AllowedIPs, "/32")
						peers = append(peers, docker.WireGuardPeerStatus{
							PublicKey:       p.PublicKey,
							Endpoint:        p.Endpoint,
							AllowedIPs:      p.AllowedIPs,
							PeerIP:          pip,
							LatestHandshake: time.Now().Unix(),
							HandshakeRecent: true,
							PingOK:          true,
							PingLatencyMS:   0.45,
						})
					}
					ipOnly := strings.Split(savedReq.AddressCIDR, "/")[0]
					data = docker.WireGuardNodeStatus{
						Active:           req.Action != "down",
						ContainerRunning: req.Action != "down",
						InterfaceName:    "tpwg0",
						AddressCIDR:      savedReq.AddressCIDR,
						IP:               ipOnly,
						ListenPort:       savedReq.ListenPort,
						MTU:              savedReq.MTU,
						Peers:            peers,
					}
				case hub.MsgSwarmAction:
					var req docker.SwarmActionRequest
					_ = json.Unmarshal(env.Payload, &req)
					mu.Lock()
					switch req.Action {
					case "init":
						sw.NodeAddr = req.AdvertiseAddr
						sw.SwarmNodes[0].Addr = req.AdvertiseAddr
						sw.SwarmNodes[0].ManagerAddr = req.AdvertiseAddr + ":2377"
						sw.SwarmNodes[1].State = "unknown"
					case "rejoin":
						sw.SwarmNodes = append(sw.SwarmNodes, docker.SwarmNodeInfo{
							ID: "wrk-new", Hostname: "ip-172-26-5-187", Role: "worker", State: "ready", Availability: "active", Addr: req.AdvertiseAddr,
						})
					case "remove_node":
						var kept []docker.SwarmNodeInfo
						for _, sn := range sw.SwarmNodes {
							if sn.ID != req.SwarmNodeID {
								kept = append(kept, sn)
							}
						}
						sw.SwarmNodes = kept
					}
					mu.Unlock()
					data = map[string]any{"ok": true}
				case hub.MsgEnsureSwarmAgent:
					data = map[string]any{"changed": false}
				default:
					continue
				}
				raw, _ := json.Marshal(data)
				resp, _ := json.Marshal(hub.CommandResultPayload{OK: true, Data: raw})
				if wsjson.Write(ctx, ws, hub.Envelope{Type: hub.MsgCommandResult, RequestID: env.RequestID, Payload: resp}) != nil {
					return
				}
			}
		})
		for !s.hub.IsNodeOnline(id) {
			time.Sleep(15 * time.Millisecond)
		}
		if worker {
			// Report worker public IP via heartbeat so plan auto-detects its endpoint.
			hbRaw, _ := json.Marshal(hub.HeartbeatPayload{
				AgentVersion:    "0.5.0",
				HostIP:          "13.239.97.149",
				DockerAvailable: true,
				SystemInfo:      store.NodeSystemInfo{PublicIP: "13.239.97.149", PrivateIP: "172.26.5.187", Hostname: "ip-172-26-5-187"},
				Capabilities:    hub.AgentCapabilities(),
			})
			_ = wsjson.Write(ctx, ws, hub.Envelope{Type: hub.MsgHeartbeat, Payload: hbRaw})
		}
	}

	connect(false)
	connect(true)
	time.Sleep(80 * time.Millisecond)

	// 1. Inspect plan: should detect NAT VXLAN risk and assign 10.200.0.1 / 10.200.0.2.
	planReq := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/"+mgrNode.ID+"/swarm/wireguard/plan", nil)
	planReq.Header.Set("Authorization", "Bearer "+owner)
	planRec := httptest.NewRecorder()
	router.ServeHTTP(planRec, planReq)
	if planRec.Code != http.StatusOK {
		t.Fatalf("plan failed (%d): %s", planRec.Code, planRec.Body.String())
	}
	var plan WireGuardMeshPlan
	if err := json.Unmarshal(planRec.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if !plan.NATVXLANWarning || plan.SubnetCIDR != "10.200.0.0/24" || len(plan.Members) != 2 {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if plan.Members[0].MeshIP != "10.200.0.1" || plan.Members[1].MeshIP != "10.200.0.2" {
		t.Fatalf("unexpected mesh IPs: %+v", plan.Members)
	}

	// 2. Apply one-click WireGuard mesh with auto_switch_swarm=true.
	autoSwitch := true
	body, _ := json.Marshal(map[string]any{
		"interface_name":    "tpwg0",
		"subnet_cidr":       "10.200.0.0/24",
		"listen_port":       51820,
		"mtu":               1420,
		"auto_switch_swarm": autoSwitch,
	})
	applyReq := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/"+mgrNode.ID+"/swarm/wireguard/apply", bytes.NewReader(body))
	applyReq.Header.Set("Authorization", "Bearer "+owner)
	applyRec := httptest.NewRecorder()
	router.ServeHTTP(applyRec, applyReq)
	if applyRec.Code != http.StatusAccepted {
		t.Fatalf("apply failed (%d): %s", applyRec.Code, applyRec.Body.String())
	}
	var job WireGuardMeshJob
	_ = json.Unmarshal(applyRec.Body.Bytes(), &job)

	// Poll until finished.
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		stReq := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/"+mgrNode.ID+"/swarm/wireguard/status?job_id="+job.ID, nil)
		stReq.Header.Set("Authorization", "Bearer "+owner)
		stRec := httptest.NewRecorder()
		router.ServeHTTP(stRec, stReq)
		var resp struct {
			Job *WireGuardMeshJob `json:"job"`
		}
		_ = json.Unmarshal(stRec.Body.Bytes(), &resp)
		if resp.Job != nil && resp.Job.Status != "running" {
			job = *resp.Job
			break
		}
		time.Sleep(150 * time.Millisecond)
	}

	if job.Status != "completed" || !job.TunnelVerified || !job.SwarmSwitched {
		t.Fatalf("expected completed WireGuard + Swarm switch job, got status=%s verified=%v switched=%v err=%q logs=%v", job.Status, job.TunnelVerified, job.SwarmSwitched, job.Error, job.Logs)
	}
	if job.Swarm == nil || job.Swarm.WireGuardMesh == nil || !job.Swarm.WireGuardMesh.SwarmUsingWG || job.Swarm.NATVXLANWarning {
		t.Fatalf("expected final Swarm info to reflect active WireGuard mesh with NAT warning cleared, got %+v", job.Swarm)
	}
}

func TestWireGuardSafetyGateBlocksSwarmSwitchWhenTunnelFails(t *testing.T) {
	s, st, _, _, owner := setupNodeVisibilityServer(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	mgrNode := &store.Node{
		Name:            "blocked-udp-cluster",
		Mode:            "remote",
		HostIP:          "3.106.114.51",
		TokenHash:       crypto.HashToken("wg-blocked-mgr"),
		Status:          "online",
		DockerAvailable: true,
		SystemInfo: store.NodeSystemInfo{
			PublicIP:  "3.106.114.51",
			PrivateIP: "172.26.5.22",
			Hostname:  "mgr-node",
		},
	}
	if err := st.CreateNode(ctx, mgrNode); err != nil {
		t.Fatal(err)
	}
	workerToken, err := s.getOrCreateSwarmAgentToken(ctx, mgrNode.ID)
	if err != nil {
		t.Fatal(err)
	}

	router := s.Router()
	server := httptest.NewServer(router)
	defer server.Close()

	sw := docker.SwarmClusterInfo{
		LocalNodeState:   "active",
		ControlAvailable: true,
		NodeID:           "mgr-1",
		NodeAddr:         "3.106.114.51",
		ClusterID:        "cluster-blocked",
		Managers:         1,
		NodesCount:       2,
		WorkerToken:      "SWMTKN-1-worker",
		SwarmNodes: []docker.SwarmNodeInfo{
			{ID: "mgr-1", Hostname: "mgr-node", Role: "manager", State: "ready", Availability: "active", Addr: "3.106.114.51", IsSelf: true, Leader: true},
			{ID: "wrk-1", Hostname: "wrk-node", Role: "worker", State: "ready", Availability: "active", Addr: "13.239.97.149"},
		},
	}

	swarmTouched := false
	var mu sync.Mutex
	var wg sync.WaitGroup
	agentCtx, stopAgents := context.WithCancel(ctx)
	defer wg.Wait()
	defer stopAgents()

	connect := func(worker bool) {
		headers := http.Header{}
		headers.Set(hub.HeaderAgentCapabilities, strings.Join(hub.AgentCapabilities(), ","))
		id := mgrNode.ID
		if worker {
			headers.Set("Authorization", "Bearer "+workerToken)
			headers.Set(hub.HeaderAgentRole, "swarm-member")
			headers.Set(hub.HeaderClusterNodeID, mgrNode.ID)
			headers.Set(hub.HeaderSwarmNodeID, "wrk-1")
			headers.Set(hub.HeaderSwarmHostname, "wrk-node")
			id = hub.SwarmMemberKey(mgrNode.ID, "wrk-1")
		} else {
			headers.Set("Authorization", "Bearer wg-blocked-mgr")
		}
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/v1/agent/ws", &websocket.DialOptions{HTTPHeader: headers})
		if err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			defer ws.CloseNow()
			for {
				var env hub.Envelope
				if wsjson.Read(agentCtx, ws, &env) != nil {
					return
				}
				var data any
				switch env.Type {
				case hub.MsgSwarmInspect:
					data = sw
				case hub.MsgWireGuardMesh:
					var req docker.WireGuardSetupRequest
					_ = json.Unmarshal(env.Payload, &req)
					// Interface starts up, but UDP 51820 is blocked so peer handshake & ping fail.
					data = docker.WireGuardNodeStatus{
						Active:           true,
						ContainerRunning: true,
						InterfaceName:    "tpwg0",
						Peers: []docker.WireGuardPeerStatus{
							{PeerIP: "10.200.0.2", HandshakeRecent: false, PingOK: false},
						},
					}
				case hub.MsgSwarmAction:
					mu.Lock()
					swarmTouched = true
					mu.Unlock()
					data = map[string]any{"ok": true}
				default:
					continue
				}
				raw, _ := json.Marshal(data)
				resp, _ := json.Marshal(hub.CommandResultPayload{OK: true, Data: raw})
				if wsjson.Write(ctx, ws, hub.Envelope{Type: hub.MsgCommandResult, RequestID: env.RequestID, Payload: resp}) != nil {
					return
				}
			}
		})
		for !s.hub.IsNodeOnline(id) {
			time.Sleep(15 * time.Millisecond)
		}
	}

	connect(false)
	connect(true)
	time.Sleep(60 * time.Millisecond)

	body := `{"interface_name":"tpwg0","subnet_cidr":"10.200.0.0/24","listen_port":51820,"mtu":1420,"auto_switch_swarm":true}`
	applyReq := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/"+mgrNode.ID+"/swarm/wireguard/apply", strings.NewReader(body))
	applyReq.Header.Set("Authorization", "Bearer "+owner)
	applyRec := httptest.NewRecorder()
	router.ServeHTTP(applyRec, applyReq)
	if applyRec.Code != http.StatusAccepted {
		t.Fatalf("apply failed (%d): %s", applyRec.Code, applyRec.Body.String())
	}
	var job WireGuardMeshJob
	_ = json.Unmarshal(applyRec.Body.Bytes(), &job)

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		stReq := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/"+mgrNode.ID+"/swarm/wireguard/status?job_id="+job.ID, nil)
		stReq.Header.Set("Authorization", "Bearer "+owner)
		stRec := httptest.NewRecorder()
		router.ServeHTTP(stRec, stReq)
		var resp struct {
			Job *WireGuardMeshJob `json:"job"`
		}
		_ = json.Unmarshal(stRec.Body.Bytes(), &resp)
		if resp.Job != nil && resp.Job.Status != "running" {
			job = *resp.Job
			break
		}
		time.Sleep(200 * time.Millisecond)
	}

	mu.Lock()
	touched := swarmTouched
	mu.Unlock()
	if touched {
		t.Fatalf("safety gate failed: Docker Swarm was modified even though WireGuard tunnel verification failed")
	}
	if job.Status != "partial" || job.TunnelVerified || job.SwarmSwitched {
		t.Fatalf("expected partial unverified job without Swarm switch, got status=%s verified=%v switched=%v", job.Status, job.TunnelVerified, job.SwarmSwitched)
	}
}

func TestWireGuardRepairRecoversLoopbackManagerAndDownOnlineWorkers(t *testing.T) {
	testWireGuardManagerRepair(t, managerRepairScenario{workerState: "down"})
}

func TestWireGuardRepairLoopbackManagerWithReadyWorkers(t *testing.T) {
	testWireGuardManagerRepair(t, managerRepairScenario{workerState: "ready"})
}

func TestWireGuardRepairManagerAfterPreviousRebuild(t *testing.T) {
	testWireGuardManagerRepair(t, managerRepairScenario{workerState: "down", previousRebuild: true})
}

func TestWireGuardRepairStopsIfManagerStillAdvertisesLoopback(t *testing.T) {
	testWireGuardManagerRepair(t, managerRepairScenario{workerState: "ready", keepLoopback: true})
}

func TestWireGuardManagerRepairStopsBeforeActionOnMissingPeer(t *testing.T) {
	testWireGuardManagerRepair(t, managerRepairScenario{workerState: "ready", missingPeer: true})
}

func TestWireGuardManagerRepairRequiresCapableAgent(t *testing.T) {
	testWireGuardManagerRepair(t, managerRepairScenario{workerState: "ready", oldAgent: true})
}

func TestWireGuardRebuildStopsIfManagerStillAdvertisesLoopback(t *testing.T) {
	testWireGuardManagerRepair(t, managerRepairScenario{workerState: "down", keepLoopback: true})
}

func TestWireGuardRepairSkipsHealthyManagerDespiteOldAgentWarning(t *testing.T) {
	testWireGuardManagerRepair(t, managerRepairScenario{workerState: "ready", healthy: true})
}

func TestWireGuardRepairRechecksManagerAfterWorkersRejoin(t *testing.T) {
	testWireGuardManagerRepair(t, managerRepairScenario{workerState: "down", revertAfterRejoin: true})
}

type managerRepairScenario struct {
	workerState       string
	keepLoopback      bool
	healthy           bool
	revertAfterRejoin bool
	missingPeer       bool
	oldAgent          bool
	previousRebuild   bool
}

func testWireGuardManagerRepair(t *testing.T, scenario managerRepairScenario) {
	t.Helper()
	workerState := scenario.workerState
	s, st, _, _, owner := setupNodeVisibilityServer(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	mgrNode := &store.Node{
		Name:            "aws-rebooted",
		Mode:            "remote",
		HostIP:          "3.106.114.51",
		TokenHash:       crypto.HashToken("wg-repair-mgr"),
		Status:          "online",
		DockerAvailable: true,
		SystemInfo: store.NodeSystemInfo{
			PublicIP:  "3.106.114.51",
			PrivateIP: "172.26.5.22",
			Hostname:  "ip-172-26-5-22",
		},
	}
	if err := st.CreateNode(ctx, mgrNode); err != nil {
		t.Fatal(err)
	}
	workerToken, err := s.getOrCreateSwarmAgentToken(ctx, mgrNode.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Pre-seed an existing WireGuard mesh configuration with stale endpoints from before reboot.
	privM, pubM, _ := docker.GenerateWireGuardKeyPair()
	privW1, pubW1, _ := docker.GenerateWireGuardKeyPair()
	privW2, pubW2, _ := docker.GenerateWireGuardKeyPair()
	psk, _ := docker.GenerateWireGuardPresharedKey()
	if err := s.saveWireGuardMeshState(ctx, mgrNode.ID, &wireGuardMeshState{
		InterfaceName: "tpwg0",
		SubnetCIDR:    "10.200.0.0/24",
		ListenPort:    51820,
		MTU:           1420,
		PresharedKey:  psk,
		Peers: map[string]*wireGuardMeshPeerRecord{
			"host:ip-172-26-5-22":  {Key: "host:ip-172-26-5-22", Hostname: "ip-172-26-5-22", SwarmNodeID: "q1qex68wgmbc", MeshIP: "10.200.0.1", EndpointIP: "3.106.114.51", PrivateKey: privM, PublicKey: pubM},
			"host:ip-172-26-5-187": {Key: "host:ip-172-26-5-187", Hostname: "ip-172-26-5-187", SwarmNodeID: "cleuaozytflv", MeshIP: "10.200.0.2", EndpointIP: "13.239.97.100", PrivateKey: privW1, PublicKey: pubW1},
			"host:ip-172-26-9-71":  {Key: "host:ip-172-26-9-71", Hostname: "ip-172-26-9-71", SwarmNodeID: "w73omnqqx4hr", MeshIP: "10.200.0.3", EndpointIP: "54.252.10.10", PrivateKey: privW2, PublicKey: pubW2},
		},
	}); err != nil {
		t.Fatal(err)
	}

	router := s.Router()
	server := httptest.NewServer(router)
	defer server.Close()

	// Simulate exact post-reboot broken cluster: Manager fell back to 127.0.0.1 and both workers are down in Swarm
	// even though their Agents are online (and Worker 1's public IP changed to 13.239.97.149).
	var mu sync.Mutex
	sw := docker.SwarmClusterInfo{
		LocalNodeState:   "active",
		ControlAvailable: true,
		NodeID:           "q1qex68wgmbc",
		NodeAddr:         "127.0.0.1",
		ClusterID:        "cluster-reboot",
		Managers:         1,
		NodesCount:       4,
		WorkerToken:      "SWMTKN-1-worker-repair",
		ManagerToken:     "SWMTKN-1-mgr-repair",
		RemoteManagers:   []string{"127.0.0.1:2377"},
		SwarmNodes: []docker.SwarmNodeInfo{
			{ID: "q1qex68wgmbc", Hostname: "ip-172-26-5-22", Role: "manager", State: "ready", Availability: "active", Addr: "127.0.0.1", ManagerAddr: "127.0.0.1:2377", IsSelf: true, Leader: true, Reachability: "reachable"},
			{ID: "cleuaozytflv", Hostname: "ip-172-26-5-187", Role: "worker", State: "down", Availability: "active", Addr: "10.200.0.2"},
			{ID: "w73omnqqx4hr", Hostname: "ip-172-26-9-71", Role: "worker", State: "down", Availability: "active", Addr: "10.200.0.3"},
			{ID: "dead-ghost-1", Hostname: "old-decommissioned", Role: "worker", State: "down", Availability: "active", Addr: "10.200.0.9"},
		},
	}

	wantDown := 2
	if workerState == "ready" || scenario.previousRebuild {
		// Only ManagerStatus.Addr is broken. Even /info and the other
		// Swarm addresses look correct, and all tunnels are working.
		sw.NodeAddr = "10.200.0.1"
		sw.RemoteManagers = []string{"10.200.0.1:2377"}
		sw.SwarmNodes[0].Addr = sw.NodeAddr
		sw.SwarmNodes[1].State = workerState
		sw.SwarmNodes[2].State = workerState
		if workerState == "ready" {
			wantDown = 0
		}
	}
	if scenario.healthy {
		// An older agent can flag NodeAddr even with a valid Raft endpoint.
		sw.NodeAddr = "127.0.0.1"
		sw.SwarmNodes[0].Addr = sw.NodeAddr
		sw.SwarmNodes[0].ManagerAddr = "10.200.0.1:2377"
		sw.LoopbackAdvertiseWarning = true
	}

	wgApplied := map[string]docker.WireGuardSetupRequest{}
	dataPathSeen := map[string]string{}
	var initRequest docker.SwarmActionRequest
	var initCount, removed int
	repairOnly := (workerState == "ready" || scenario.previousRebuild) && !scenario.healthy
	repairIssued := false
	var actions []docker.SwarmActionRequest
	var wg sync.WaitGroup
	agentCtx, stopAgents := context.WithCancel(ctx)
	defer wg.Wait()
	defer stopAgents()

	connectNode := func(swarmID, hostname, pubIP, privIP string, isMgr bool) {
		headers := http.Header{}
		headers.Set(hub.HeaderAgentCapabilities, strings.Join(hub.AgentCapabilities(), ","))
		if scenario.oldAgent && isMgr {
			headers.Set(hub.HeaderAgentCapabilities, strings.Join([]string{hub.MsgSwarmAction, hub.MsgSwarmInspect, hub.MsgWireGuardMesh}, ","))
		}
		headers.Set(hub.HeaderAgentVersion, "0.5.0")
		id := mgrNode.ID
		if !isMgr {
			headers.Set("Authorization", "Bearer "+workerToken)
			headers.Set(hub.HeaderAgentRole, "swarm-member")
			headers.Set(hub.HeaderClusterNodeID, mgrNode.ID)
			headers.Set(hub.HeaderSwarmNodeID, swarmID)
			headers.Set(hub.HeaderSwarmHostname, hostname)
			id = hub.SwarmMemberKey(mgrNode.ID, swarmID)
		} else {
			headers.Set("Authorization", "Bearer wg-repair-mgr")
		}
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/v1/agent/ws", &websocket.DialOptions{HTTPHeader: headers})
		if err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			defer ws.CloseNow()
			for {
				var env hub.Envelope
				if wsjson.Read(agentCtx, ws, &env) != nil {
					return
				}
				var data any
				switch env.Type {
				case hub.MsgSwarmInspect:
					mu.Lock()
					cp := sw
					cp.SwarmNodes = append([]docker.SwarmNodeInfo(nil), sw.SwarmNodes...)
					if repairIssued && scenario.previousRebuild {
						// The first inspect still reports both workers as down.
						sw.SwarmNodes[1].State, sw.SwarmNodes[2].State = "ready", "ready"
					}
					mu.Unlock()
					data = cp
				case hub.MsgWireGuardMesh:
					var req docker.WireGuardSetupRequest
					_ = json.Unmarshal(env.Payload, &req)
					mu.Lock()
					if req.Action == "up" {
						wgApplied[hostname] = req
					}
					savedReq := wgApplied[hostname]
					mu.Unlock()
					var peers []docker.WireGuardPeerStatus
					if repairOnly && req.Action == "status" {
						ips := map[string]string{"q1qex68wgmbc": "10.200.0.1", "cleuaozytflv": "10.200.0.2", "w73omnqqx4hr": "10.200.0.3"}
						savedReq.AddressCIDR = ips[swarmID] + "/24"
						for _, ip := range req.VerifyPeers {
							if scenario.missingPeer && isMgr {
								ip = "10.200.0.2" // Duplicate replies must not count for the missing .3 peer.
							}
							peers = append(peers, docker.WireGuardPeerStatus{PeerIP: ip, PingOK: true})
						}
					}
					for _, p := range savedReq.Peers {
						pip := strings.TrimSuffix(p.AllowedIPs, "/32")
						peers = append(peers, docker.WireGuardPeerStatus{
							PublicKey:       p.PublicKey,
							Endpoint:        p.Endpoint,
							AllowedIPs:      p.AllowedIPs,
							PeerIP:          pip,
							LatestHandshake: time.Now().Unix(),
							HandshakeRecent: true,
							PingOK:          true,
							PingLatencyMS:   0.6,
						})
					}
					ipOnly := strings.Split(savedReq.AddressCIDR, "/")[0]
					data = docker.WireGuardNodeStatus{
						Active:           req.Action != "down",
						ContainerRunning: req.Action != "down",
						BootPersistent:   true,
						InterfaceName:    "tpwg0",
						AddressCIDR:      savedReq.AddressCIDR,
						IP:               ipOnly,
						ListenPort:       savedReq.ListenPort,
						MTU:              savedReq.MTU,
						Peers:            peers,
					}
				case hub.MsgSwarmAction:
					var req docker.SwarmActionRequest
					_ = json.Unmarshal(env.Payload, &req)
					mu.Lock()
					actions = append(actions, req)
					switch req.Action {
					case docker.RepairManagerAction:
						if isMgr && !scenario.keepLoopback {
							sw.SwarmNodes[0].ManagerAddr = req.AdvertiseAddr + ":2377"
							repairIssued = true
						}
					case "init":
						initRequest = req
						initCount++
						dataPathSeen[hostname] = req.DataPathAddr
						sw.NodeAddr = req.AdvertiseAddr
						sw.RemoteManagers = []string{req.AdvertiseAddr + ":2377"}
						sw.SwarmNodes[0].Addr = req.AdvertiseAddr
						if !scenario.keepLoopback {
							sw.SwarmNodes[0].ManagerAddr = req.AdvertiseAddr + ":2377"
							if workerState == "ready" {
								sw.SwarmNodes[1].State = "unknown"
								sw.SwarmNodes[2].State = "unknown"
							}
						}
					case "rejoin":
						dataPathSeen[hostname] = req.DataPathAddr
						sw.SwarmNodes = append(sw.SwarmNodes, docker.SwarmNodeInfo{
							ID: "new-" + swarmID, Hostname: hostname, Role: "worker", State: "ready", Availability: "active", Addr: req.AdvertiseAddr,
						})
					case "remove_node":
						removed++
						if scenario.revertAfterRejoin {
							sw.SwarmNodes[0].ManagerAddr = "127.0.0.1:2377"
						}
						var kept []docker.SwarmNodeInfo
						for _, sn := range sw.SwarmNodes {
							if sn.ID != req.SwarmNodeID {
								kept = append(kept, sn)
							}
						}
						sw.SwarmNodes = kept
					}
					mu.Unlock()
					data = map[string]any{"ok": true}
				case hub.MsgEnsureSwarmAgent:
					data = map[string]any{"changed": false}
				default:
					continue
				}
				raw, _ := json.Marshal(data)
				resp, _ := json.Marshal(hub.CommandResultPayload{OK: true, Data: raw})
				if wsjson.Write(ctx, ws, hub.Envelope{Type: hub.MsgCommandResult, RequestID: env.RequestID, Payload: resp}) != nil {
					return
				}
			}
		})
		for !s.hub.IsNodeOnline(id) {
			time.Sleep(15 * time.Millisecond)
		}
		if !isMgr {
			hbRaw, _ := json.Marshal(hub.HeartbeatPayload{
				AgentVersion:    "0.5.0",
				HostIP:          pubIP,
				DockerAvailable: true,
				SystemInfo:      store.NodeSystemInfo{PublicIP: pubIP, PrivateIP: privIP, Hostname: hostname},
				Capabilities:    hub.AgentCapabilities(),
			})
			_ = wsjson.Write(ctx, ws, hub.Envelope{Type: hub.MsgHeartbeat, Payload: hbRaw})
		}
	}

	connectNode("q1qex68wgmbc", "ip-172-26-5-22", "3.106.114.51", "172.26.5.22", true)
	connectNode("cleuaozytflv", "ip-172-26-5-187", "13.239.97.149", "172.26.5.187", false)
	connectNode("w73omnqqx4hr", "ip-172-26-9-71", "54.252.10.20", "172.26.9.71", false)
	time.Sleep(100 * time.Millisecond)

	// 1. Inspect Swarm: a loopback Raft endpoint always requires repair.
	swReq := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/"+mgrNode.ID+"/swarm", nil)
	swReq.Header.Set("Authorization", "Bearer "+owner)
	swRec := httptest.NewRecorder()
	router.ServeHTTP(swRec, swReq)
	if swRec.Code != http.StatusOK {
		t.Fatalf("inspect swarm failed (%d): %s", swRec.Code, swRec.Body.String())
	}
	var swInfo docker.SwarmClusterInfo
	if err := json.Unmarshal(swRec.Body.Bytes(), &swInfo); err != nil {
		t.Fatal(err)
	}
	wantMode := "loopback"
	if scenario.healthy {
		wantMode = "private"
	}
	wantRepair := !scenario.healthy
	if swInfo.NetworkMode != wantMode || swInfo.LoopbackAdvertiseWarning != wantRepair || swInfo.WireGuardMesh == nil ||
		swInfo.WireGuardMesh.NeedsRepair != wantRepair || swInfo.WireGuardMesh.Active != scenario.healthy || swInfo.WireGuardMesh.DownOnlineAgents != wantDown {
		t.Fatalf("expected %s manager and %d down workers, got mode=%s summary=%+v", wantMode, wantDown, swInfo.NetworkMode, swInfo.WireGuardMesh)
	}

	// 2. WireGuard plan must include Manager + both online workers (3 members, excluding dead-ghost-1)
	// and automatically pick up Worker 1's new live public IP 13.239.97.149.
	planReq := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/"+mgrNode.ID+"/swarm/wireguard/plan", nil)
	planReq.Header.Set("Authorization", "Bearer "+owner)
	planRec := httptest.NewRecorder()
	router.ServeHTTP(planRec, planReq)
	if planRec.Code != http.StatusOK {
		t.Fatalf("plan failed (%d): %s", planRec.Code, planRec.Body.String())
	}
	var plan WireGuardMeshPlan
	if err := json.Unmarshal(planRec.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.NeedsRepair != wantRepair || len(plan.Members) != 3 {
		t.Fatalf("unexpected repair plan: needs_repair=%v len=%d members=%+v", plan.NeedsRepair, len(plan.Members), plan.Members)
	}
	if !scenario.healthy && !strings.Contains(plan.RepairReason, "127.0.0.1:2377") {
		t.Fatalf("missing actual ManagerStatus.Addr in repair plan: %q", plan.RepairReason)
	}
	byHost := map[string]WireGuardMeshMemberPlan{}
	for _, m := range plan.Members {
		byHost[m.Hostname] = m
	}
	if byHost["ip-172-26-5-187"].EndpointIP != "13.239.97.149" || byHost["ip-172-26-5-187"].MeshIP != "10.200.0.2" || byHost["ip-172-26-5-187"].State != workerState {
		t.Fatalf("unexpected worker1 plan: %+v", byHost["ip-172-26-5-187"])
	}
	if byHost["ip-172-26-9-71"].EndpointIP != "54.252.10.20" || byHost["ip-172-26-9-71"].MeshIP != "10.200.0.3" || byHost["ip-172-26-9-71"].State != workerState {
		t.Fatalf("unexpected worker2 plan: %+v", byHost["ip-172-26-9-71"])
	}

	// 3. Apply WireGuard repair and verify the manager before rejoining any workers.
	body := `{"interface_name":"tpwg0","subnet_cidr":"10.200.0.0/24","listen_port":51820,"mtu":1420,"auto_switch_swarm":true}`
	if repairOnly {
		if plan.ManagerRepair == nil || plan.ManagerRepair.TargetIP != "10.200.0.1" || plan.ManagerRepair.From != "127.0.0.1:2377" ||
			(plan.ManagerRepair.BlockedReason != "") != scenario.oldAgent {
			t.Fatalf("unexpected address repair preview: %+v", plan.ManagerRepair)
		}
		raw, _ := json.Marshal(map[string]any{"manager_repair": plan.ManagerRepair})
		for _, invalid := range []string{body, strings.Replace(string(raw), "10.200.0.1", "10.200.0.3", 1)} {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/"+mgrNode.ID+"/swarm/wireguard/apply", strings.NewReader(invalid))
			req.Header.Set("Authorization", "Bearer "+owner)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusConflict {
				t.Fatalf("stale or unconfirmed plan should be blocked, got %d %s", rec.Code, rec.Body.String())
			}
		}
		body = string(raw)
	} else if plan.ManagerRepair != nil {
		t.Fatalf("unexpected address-only repair: %+v", plan.ManagerRepair)
	}
	applyReq := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/"+mgrNode.ID+"/swarm/wireguard/apply", strings.NewReader(body))
	applyReq.Header.Set("Authorization", "Bearer "+owner)
	applyRec := httptest.NewRecorder()
	router.ServeHTTP(applyRec, applyReq)
	if scenario.oldAgent {
		if applyRec.Code != http.StatusConflict || !strings.Contains(applyRec.Body.String(), "Agent") {
			t.Fatalf("old manager must be blocked: %s", applyRec.Body.String())
		}
		return
	}
	if applyRec.Code != http.StatusAccepted {
		t.Fatalf("apply repair failed (%d): %s", applyRec.Code, applyRec.Body.String())
	}
	var job WireGuardMeshJob
	_ = json.Unmarshal(applyRec.Body.Bytes(), &job)

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		stReq := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/"+mgrNode.ID+"/swarm/wireguard/status?job_id="+job.ID, nil)
		stReq.Header.Set("Authorization", "Bearer "+owner)
		stRec := httptest.NewRecorder()
		router.ServeHTTP(stRec, stReq)
		var resp struct {
			Job *WireGuardMeshJob `json:"job"`
		}
		_ = json.Unmarshal(stRec.Body.Bytes(), &resp)
		if resp.Job != nil && resp.Job.Status != "running" {
			job = *resp.Job
			break
		}
		time.Sleep(150 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	if repairOnly {
		if len(wgApplied) != 0 || job.SwarmSwitchJob != nil || initCount != 0 || removed != 0 {
			t.Fatalf("address-only repair must not redeploy, rebuild, or remove nodes: %+v", actions)
		}
		if scenario.missingPeer {
			if job.Status != "partial" || job.TunnelVerified || len(actions) != 0 {
				t.Fatalf("missing mesh peer must block repair: %+v", job)
			}
			return
		}
		want := docker.SwarmActionRequest{Action: docker.RepairManagerAction, SwarmNodeID: "q1qex68wgmbc",
			SwarmClusterID: "cluster-reboot", AdvertiseAddr: "10.200.0.1", WireGuardInterface: "tpwg0"}
		actual, _ := json.Marshal(actions)
		expected, _ := json.Marshal([]docker.SwarmActionRequest{want})
		if !bytes.Equal(expected, actual) || !job.TunnelVerified || job.Swarm == nil {
			t.Fatalf("unexpected repair actions: %s, error %q", actual, job.Error)
		}
		if scenario.keepLoopback {
			if job.Status != "partial" || job.SwarmSwitched || !strings.Contains(job.Error, "127.0.0.1:2377") || !strings.Contains(job.Error, "10.200.0.1:2377") {
				t.Fatalf("stale Raft endpoint after successful RPC: %+v", job)
			}
			return
		}
		if job.Status != "completed" || !job.SwarmSwitched || job.Swarm.SelfManagerAddr() != "10.200.0.1:2377" ||
			job.Swarm.WireGuardMesh.NeedsRepair || !job.Swarm.WireGuardMesh.SwarmUsingWG || job.Swarm.SwarmNodes[1].ID != "cleuaozytflv" {
			t.Fatalf("expected restored manager and unchanged workers: %+v", job)
		}
		return
	}
	if scenario.healthy {
		if initCount != 0 || len(dataPathSeen) != 0 || removed != 0 || job.Status != "completed" || !job.SwarmSwitched || job.SwarmSwitchJob != nil {
			t.Fatalf("healthy cluster should skip rebuild and rejoin, got job=%+v", job)
		}
		return
	}
	if initCount != 1 || !initRequest.ForceNewCluster || initRequest.AdvertiseAddr != "10.200.0.1" || initRequest.DataPathAddr != "10.200.0.1" {
		t.Fatalf("expected one manager rebuild on 10.200.0.1, got count=%d request=%+v logs=%v", initCount, initRequest, job.Logs)
	}
	if scenario.keepLoopback || scenario.revertAfterRejoin {
		if job.Status != "partial" || !job.TunnelVerified || job.SwarmSwitched || !strings.Contains(job.Error, "127.0.0.1:2377") || !strings.Contains(job.Error, "10.200.0.1:2377") {
			t.Fatalf("stale Raft address must fail verification: status=%s switched=%t err=%q logs=%v", job.Status, job.SwarmSwitched, job.Error, job.Logs)
		}
		if job.SwarmSwitchJob == nil || job.Swarm == nil || job.Swarm.WireGuardMesh == nil || !job.Swarm.WireGuardMesh.NeedsRepair {
			t.Fatalf("missing failed Manager status: %+v", job)
		}
		if scenario.keepLoopback && (len(dataPathSeen) != 1 || removed != 0 || job.SwarmSwitchJob.Status != "failed") {
			t.Fatalf("must keep workers intact, actions=%v removed=%d status=%s", dataPathSeen, removed, job.SwarmSwitchJob.Status)
		}
		if scenario.revertAfterRejoin && (len(dataPathSeen) != 3 || removed == 0 || job.SwarmSwitchJob.Status != "partial") {
			t.Fatalf("expected failed final verification, actions=%v removed=%d status=%s", dataPathSeen, removed, job.SwarmSwitchJob.Status)
		}
		return
	}
	if job.Status != "completed" || !job.TunnelVerified || !job.SwarmSwitched {
		t.Fatalf("expected completed repair job, got status=%s verified=%v switched=%v err=%q logs=%v", job.Status, job.TunnelVerified, job.SwarmSwitched, job.Error, job.Logs)
	}
	dpMgr := dataPathSeen["ip-172-26-5-22"]
	dpW1 := dataPathSeen["ip-172-26-5-187"]
	dpW2 := dataPathSeen["ip-172-26-9-71"]
	if dpMgr != "10.200.0.1" || dpW1 != "10.200.0.2" || dpW2 != "10.200.0.3" {
		t.Fatalf("expected explicit DataPathAddr for all nodes, got mgr=%q w1=%q w2=%q", dpMgr, dpW1, dpW2)
	}
	if job.Swarm == nil || job.Swarm.WireGuardMesh == nil || !job.Swarm.WireGuardMesh.SwarmUsingWG || job.Swarm.WireGuardMesh.NeedsRepair {
		t.Fatalf("expected healed Swarm WireGuard status with needs_repair=false, got %+v", job.Swarm)
	}
	if len(job.Swarm.SwarmNodes) != 3 || job.Swarm.SwarmNodes[0].ManagerAddr != "10.200.0.1:2377" {
		t.Fatalf("expected 3 healthy nodes after cleanup of old down/ghost entries, got %+v", job.Swarm.SwarmNodes)
	}
}

func TestAttachSwarmWireGuardAndNAT_HealthyClusterAvoidsFalseRepair(t *testing.T) {
	s, st, _, _, _ := setupNodeVisibilityServer(t, false)
	ctx := t.Context()

	mgrNode := &store.Node{
		Name:            "aws-wg-healthy",
		Mode:            "remote",
		HostIP:          "3.106.114.51",
		TokenHash:       crypto.HashToken("wg-healthy-mgr"),
		Status:          "online",
		DockerAvailable: true,
		SystemInfo: store.NodeSystemInfo{
			PublicIP:  "3.106.114.51",
			PrivateIP: "172.26.5.22",
			Hostname:  "ip-172-26-5-22",
		},
	}
	if err := st.CreateNode(ctx, mgrNode); err != nil {
		t.Fatal(err)
	}

	privM, pubM, _ := docker.GenerateWireGuardKeyPair()
	privW, pubW, _ := docker.GenerateWireGuardKeyPair()
	psk, _ := docker.GenerateWireGuardPresharedKey()
	if err := s.saveWireGuardMeshState(ctx, mgrNode.ID, &wireGuardMeshState{
		InterfaceName: "tpwg0",
		SubnetCIDR:    "10.200.0.0/24",
		ListenPort:    51820,
		MTU:           1420,
		PresharedKey:  psk,
		Peers: map[string]*wireGuardMeshPeerRecord{
			"host:ip-172-26-5-22":  {Key: "host:ip-172-26-5-22", Hostname: "ip-172-26-5-22", SwarmNodeID: "mgr-1", MeshIP: "10.200.0.1", EndpointIP: "3.106.114.51", PrivateKey: privM, PublicKey: pubM},
			"host:ip-172-26-5-187": {Key: "host:ip-172-26-5-187", Hostname: "ip-172-26-5-187", SwarmNodeID: "wrk-1", MeshIP: "10.200.0.2", EndpointIP: "13.239.97.149", PrivateKey: privW, PublicKey: pubW},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Case 1: Moby #35437 quirk where leader reports Status.Addr=0.0.0.0 or 127.0.0.1 while
	// ManagerAddr is 10.200.0.1:2377 and all workers are ready on WireGuard IPs.
	for _, rawAddr := range []string{"0.0.0.0", "127.0.0.1"} {
		info := &docker.SwarmClusterInfo{
			LocalNodeState:   "active",
			ControlAvailable: true,
			NodeID:           "mgr-1",
			NodeAddr:         rawAddr,
			RemoteManagers:   []string{"10.200.0.1:2377"},
			SwarmNodes: []docker.SwarmNodeInfo{
				{ID: "mgr-1", Hostname: "ip-172-26-5-22", Role: "manager", State: "ready", Availability: "active", Addr: rawAddr, ManagerAddr: "10.200.0.1:2377", IsSelf: true, Leader: true},
				{ID: "wrk-1", Hostname: "ip-172-26-5-187", Role: "worker", State: "ready", Availability: "active", Addr: "10.200.0.2"},
			},
		}
		enrichSwarmClusterInfo(info, mgrNode)
		s.attachSwarmWireGuardAndNAT(ctx, mgrNode, info)
		if info.WireGuardMesh == nil || !info.WireGuardMesh.SwarmUsingWG || !info.WireGuardMesh.Active || info.WireGuardMesh.NeedsRepair {
			t.Fatalf("rawAddr=%q: expected healthy WG summary without needs_repair, got %+v", rawAddr, info.WireGuardMesh)
		}
		if info.NetworkMode != "private" || info.NATVXLANWarning {
			t.Fatalf("rawAddr=%q: expected private mode and no NAT warning, got mode=%q nat=%v", rawAddr, info.NetworkMode, info.NATVXLANWarning)
		}
	}

	// Case 2: All active nodes are healthy on WireGuard, plus one genuinely offline/decommissioned
	// Swarm node (down, Agent also offline) with an old WireGuard IP -> must NOT trigger false WG repair alert.
	withOfflineNode := &docker.SwarmClusterInfo{
		LocalNodeState:   "active",
		ControlAvailable: true,
		NodeID:           "mgr-1",
		NodeAddr:         "10.200.0.1",
		RemoteManagers:   []string{"10.200.0.1:2377"},
		SwarmNodes: []docker.SwarmNodeInfo{
			{ID: "mgr-1", Hostname: "ip-172-26-5-22", Role: "manager", State: "ready", Availability: "active", Addr: "10.200.0.1", ManagerAddr: "10.200.0.1:2377", IsSelf: true, Leader: true},
			{ID: "wrk-1", Hostname: "ip-172-26-5-187", Role: "worker", State: "ready", Availability: "active", Addr: "10.200.0.2"},
			{ID: "wrk-off", Hostname: "powered-off-node", Role: "worker", State: "down", Availability: "active", Addr: "10.200.0.9"},
		},
	}
	enrichSwarmClusterInfo(withOfflineNode, mgrNode)
	s.attachSwarmWireGuardAndNAT(ctx, mgrNode, withOfflineNode)
	if withOfflineNode.WireGuardMesh == nil || !withOfflineNode.WireGuardMesh.SwarmUsingWG || withOfflineNode.WireGuardMesh.NeedsRepair {
		t.Fatalf("expected genuinely offline node (offline agent) not to trigger WG repair alert, got %+v", withOfflineNode.WireGuardMesh)
	}

	// Case 3: Genuine failure where Manager fell back to 127.0.0.1 and NO remote workers are ready.
	brokenMgr := &docker.SwarmClusterInfo{
		LocalNodeState:   "active",
		ControlAvailable: true,
		NodeID:           "mgr-1",
		NodeAddr:         "127.0.0.1",
		RemoteManagers:   []string{"10.200.0.1:2377"},
		SwarmNodes: []docker.SwarmNodeInfo{
			{ID: "mgr-1", Hostname: "ip-172-26-5-22", Role: "manager", State: "ready", Availability: "active", Addr: "127.0.0.1", ManagerAddr: "10.200.0.1:2377", IsSelf: true, Leader: true},
			{ID: "wrk-1", Hostname: "ip-172-26-5-187", Role: "worker", State: "down", Availability: "active", Addr: "10.200.0.2"},
		},
	}
	enrichSwarmClusterInfo(brokenMgr, mgrNode)
	s.attachSwarmWireGuardAndNAT(ctx, mgrNode, brokenMgr)
	if brokenMgr.WireGuardMesh == nil || !brokenMgr.WireGuardMesh.NeedsRepair || brokenMgr.WireGuardMesh.SwarmUsingWG {
		t.Fatalf("expected broken loopback manager with down worker to require repair, got %+v", brokenMgr.WireGuardMesh)
	}
}

func TestDetectSwarmSubnetWarningsAndAutoPMTUAdjustment(t *testing.T) {
	// 1. Verify subnet overlap detection flags host 10.0.2.0/24 vs default Swarm ingress 10.0.0.0/24 & 10.0.0.0/8 pool
	sw := &docker.SwarmClusterInfo{
		LocalNodeState:  "active",
		IngressSubnets:  []string{"10.0.0.0/24"},
		OverlaySubnets:  []string{"10.0.1.0/24"},
		DefaultAddrPool: []string{"10.0.0.0/8"},
	}
	members := []WireGuardMeshMemberPlan{
		{Hostname: "node-a", PrivateIP: "10.0.2.15"},
		{Hostname: "node-b", PrivateIP: "10.0.0.8"},
	}
	warnings := detectSwarmSubnetWarnings(sw, members, "10.200.0.0/24")
	var hasDirectIngress, hasPoolOverlap bool
	for _, w := range warnings {
		if w.Kind == "ingress_overlap" && w.Severity == "error" {
			hasDirectIngress = true
		}
		if w.Kind == "pool_overlap" && w.Severity == "warning" {
			hasPoolOverlap = true
		}
	}
	if !hasDirectIngress || !hasPoolOverlap {
		t.Fatalf("expected both direct ingress_overlap (10.0.0.8) and pool_overlap (10.0.2.15), got %+v", warnings)
	}

	// Verify chooseDefaultWireGuardSubnet skips subnets overlapping ingress/overlay
	if sub := chooseDefaultWireGuardSubnet(nil, "10.200.0.0/24"); sub == "10.200.0.0/24" {
		t.Fatalf("expected chooseDefaultWireGuardSubnet to avoid overlapping 10.200.0.0/24, got %q", sub)
	}

	// 2. Verify Step 3 auto-PMTU down-tuning when DF large-packet probe fails at 1420 (effective 1392)
	s, st, _, _, owner := setupNodeVisibilityServer(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	mgrNode := &store.Node{
		Name:            "pmtu-cluster",
		Mode:            "remote",
		HostIP:          "3.106.114.51",
		TokenHash:       crypto.HashToken("wg-pmtu-mgr"),
		Status:          "online",
		DockerAvailable: true,
		SystemInfo: store.NodeSystemInfo{
			PublicIP:  "3.106.114.51",
			PrivateIP: "10.0.2.15",
			Hostname:  "pmtu-mgr",
		},
	}
	if err := st.CreateNode(ctx, mgrNode); err != nil {
		t.Fatal(err)
	}
	workerToken, err := s.getOrCreateSwarmAgentToken(ctx, mgrNode.ID)
	if err != nil {
		t.Fatal(err)
	}

	router := s.Router()
	server := httptest.NewServer(router)
	defer server.Close()

	var mu sync.Mutex
	swInfo := docker.SwarmClusterInfo{
		LocalNodeState:   "active",
		ControlAvailable: true,
		NodeID:           "mgr-1",
		NodeAddr:         "10.200.0.1",
		ClusterID:        "cluster-pmtu",
		Managers:         1,
		NodesCount:       2,
		IngressSubnets:   []string{"10.0.0.0/24"},
		DefaultAddrPool:  []string{"10.0.0.0/8"},
		SwarmNodes: []docker.SwarmNodeInfo{
			{ID: "mgr-1", Hostname: "pmtu-mgr", Role: "manager", State: "ready", Availability: "active", Addr: "10.200.0.1", ManagerAddr: "10.200.0.1:2377", IsSelf: true, Leader: true},
			{ID: "wrk-1", Hostname: "pmtu-wrk", Role: "worker", State: "ready", Availability: "active", Addr: "10.200.0.2"},
		},
	}
	appliedMTUs := map[string][]int{}
	currentReq := map[string]docker.WireGuardSetupRequest{}

	var wg sync.WaitGroup
	agentCtx, stopAgents := context.WithCancel(ctx)
	defer wg.Wait()
	defer stopAgents()

	connect := func(worker bool) {
		headers := http.Header{}
		headers.Set(hub.HeaderAgentCapabilities, strings.Join(hub.AgentCapabilities(), ","))
		headers.Set(hub.HeaderAgentVersion, "0.5.0")
		id := mgrNode.ID
		key := "mgr"
		if worker {
			headers.Set("Authorization", "Bearer "+workerToken)
			headers.Set(hub.HeaderAgentRole, "swarm-member")
			headers.Set(hub.HeaderClusterNodeID, mgrNode.ID)
			headers.Set(hub.HeaderSwarmNodeID, "wrk-1")
			headers.Set(hub.HeaderSwarmHostname, "pmtu-wrk")
			id = hub.SwarmMemberKey(mgrNode.ID, "wrk-1")
			key = "wrk"
		} else {
			headers.Set("Authorization", "Bearer wg-pmtu-mgr")
		}
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/v1/agent/ws", &websocket.DialOptions{HTTPHeader: headers})
		if err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			defer ws.CloseNow()
			for {
				var env hub.Envelope
				if wsjson.Read(agentCtx, ws, &env) != nil {
					return
				}
				var data any
				switch env.Type {
				case hub.MsgSwarmInspect:
					data = swInfo
				case hub.MsgWireGuardMesh:
					var req docker.WireGuardSetupRequest
					_ = json.Unmarshal(env.Payload, &req)
					mu.Lock()
					if req.Action == "up" {
						currentReq[key] = req
						appliedMTUs[key] = append(appliedMTUs[key], req.MTU)
					}
					saved := currentReq[key]
					mu.Unlock()
					var peers []docker.WireGuardPeerStatus
					for _, p := range saved.Peers {
						pip := strings.TrimSuffix(p.AllowedIPs, "/32")
						// Simulate path PMTU=1392: DF probe fails when MTU > 1392 and passes when MTU <= 1392.
						mtuOK := saved.MTU <= 1392
						eff := saved.MTU
						if !mtuOK {
							eff = 1392
						}
						peers = append(peers, docker.WireGuardPeerStatus{
							PublicKey:         p.PublicKey,
							Endpoint:          p.Endpoint,
							AllowedIPs:        p.AllowedIPs,
							PeerIP:            pip,
							LatestHandshake:   time.Now().Unix(),
							HandshakeRecent:   true,
							PingOK:            true,
							PingLatencyMS:     0.6,
							MTUProbeSupported: true,
							MTUProbeSize:      saved.MTU,
							MTUProbeOK:        mtuOK,
							EffectiveMTU:      eff,
						})
					}
					ipOnly := strings.Split(saved.AddressCIDR, "/")[0]
					data = docker.WireGuardNodeStatus{
						Active:           true,
						ContainerRunning: true,
						BootPersistent:   true,
						InterfaceName:    "tpwg0",
						AddressCIDR:      saved.AddressCIDR,
						IP:               ipOnly,
						ListenPort:       saved.ListenPort,
						MTU:              saved.MTU,
						Peers:            peers,
					}
				default:
					continue
				}
				raw, _ := json.Marshal(data)
				resp, _ := json.Marshal(hub.CommandResultPayload{OK: true, Data: raw})
				if wsjson.Write(ctx, ws, hub.Envelope{Type: hub.MsgCommandResult, RequestID: env.RequestID, Payload: resp}) != nil {
					return
				}
			}
		})
		for !s.hub.IsNodeOnline(id) {
			time.Sleep(15 * time.Millisecond)
		}
		if worker {
			hbRaw, _ := json.Marshal(hub.HeartbeatPayload{
				AgentVersion:    "0.5.0",
				HostIP:          "13.239.97.149",
				DockerAvailable: true,
				SystemInfo:      store.NodeSystemInfo{PublicIP: "13.239.97.149", PrivateIP: "10.0.2.16", Hostname: "pmtu-wrk"},
				Capabilities:    hub.AgentCapabilities(),
			})
			_ = wsjson.Write(ctx, ws, hub.Envelope{Type: hub.MsgHeartbeat, Payload: hbRaw})
		}
	}

	connect(false)
	connect(true)
	time.Sleep(80 * time.Millisecond)

	// Apply explicitly with MTU=1420 -> Step 3 DF probe detects 1392 effective PMTU -> auto-lowers & persists MTU=1360!
	body := `{"interface_name":"tpwg0","subnet_cidr":"10.200.0.0/24","listen_port":51820,"mtu":1420,"auto_switch_swarm":false}`
	applyReq := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/"+mgrNode.ID+"/swarm/wireguard/apply", strings.NewReader(body))
	applyReq.Header.Set("Authorization", "Bearer "+owner)
	applyRec := httptest.NewRecorder()
	router.ServeHTTP(applyRec, applyReq)
	if applyRec.Code != http.StatusAccepted {
		t.Fatalf("apply failed (%d): %s", applyRec.Code, applyRec.Body.String())
	}
	var job WireGuardMeshJob
	_ = json.Unmarshal(applyRec.Body.Bytes(), &job)

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		stReq := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/"+mgrNode.ID+"/swarm/wireguard/status?job_id="+job.ID, nil)
		stReq.Header.Set("Authorization", "Bearer "+owner)
		stRec := httptest.NewRecorder()
		router.ServeHTTP(stRec, stReq)
		var resp struct {
			Job *WireGuardMeshJob `json:"job"`
		}
		_ = json.Unmarshal(stRec.Body.Bytes(), &resp)
		if resp.Job != nil && resp.Job.Status != "running" {
			job = *resp.Job
			break
		}
		time.Sleep(150 * time.Millisecond)
	}

	if job.Status != "completed" || job.MTU != 1360 {
		t.Fatalf("expected auto-tuned completed job with MTU=1360, got status=%s mtu=%d err=%q logs=%v", job.Status, job.MTU, job.Error, job.Logs)
	}
	persisted := s.loadWireGuardMeshState(ctx, mgrNode.ID)
	if persisted == nil || persisted.MTU != 1360 {
		t.Fatalf("expected persisted mesh state MTU=1360, got %+v", persisted)
	}
	mu.Lock()
	mgrMTUs := append([]int(nil), appliedMTUs["mgr"]...)
	wrkMTUs := append([]int(nil), appliedMTUs["wrk"]...)
	mu.Unlock()
	if len(mgrMTUs) < 2 || mgrMTUs[0] != 1420 || mgrMTUs[len(mgrMTUs)-1] != 1360 {
		t.Fatalf("expected mgr MTU sequence [1420 -> 1360], got %v", mgrMTUs)
	}
	if len(wrkMTUs) < 2 || wrkMTUs[0] != 1420 || wrkMTUs[len(wrkMTUs)-1] != 1360 {
		t.Fatalf("expected wrk MTU sequence [1420 -> 1360], got %v", wrkMTUs)
	}
}
