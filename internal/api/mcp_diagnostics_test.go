package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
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

func TestMCPClusterNodesAndDiagnosticsIntegration(t *testing.T) {
	s, st, _, _, ownerToken := setupNodeVisibilityServer(t, false)
	s.cfg.NetworkName = "tp"
	s.lookupIP = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if strings.HasPrefix(host, "ok.example.com") {
			return []netip.Addr{netip.MustParseAddr("203.0.113.11")}, nil
		}
		if strings.HasPrefix(host, "bad.example.com") {
			return []netip.Addr{netip.MustParseAddr("198.51.100.99")}, nil
		}
		return nil, nil
	}

	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()

	// Create a non-admin member user for RBAC checks.
	member := &store.User{Email: "member@tinypass.local", Name: "Member", PasswordHash: "x", GlobalRole: "member"}
	if err := st.CreateUser(ctx, member); err != nil {
		t.Fatal(err)
	}
	const memberToken = "tp_mcpmember1234567890abcdef123456"
	if err := st.CreateAPIToken(ctx, &store.APIToken{
		UserID:    member.ID,
		Name:      "member",
		Prefix:    memberToken[:10],
		TokenHash: crypto.HashToken(memberToken),
	}); err != nil {
		t.Fatal(err)
	}

	// Create remote Swarm cluster manager node + project + service + domain with TLS error.
	node := &store.Node{
		Name:            "prod-swarm",
		Mode:            "remote",
		HostIP:          "203.0.113.11",
		TokenHash:       crypto.HashToken("mgr-agent-token"),
		DockerAvailable: true,
		Status:          "online",
		AgentVersion:    s.version,
		SystemInfo: store.NodeSystemInfo{
			PublicIP:  "203.0.113.11",
			PrivateIP: "10.2.0.1",
			Hostname:  "mgr-host",
			CPUCores:  4,
		},
	}
	if err := st.CreateNode(ctx, node); err != nil {
		t.Fatal(err)
	}
	project := &store.Project{Name: "ops", Slug: "ops"}
	env, err := st.CreateProject(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	svc := &store.Service{
		ProjectID:     project.ID,
		EnvironmentID: env.ID,
		NodeID:        node.ID,
		Name:          "web-api",
		Type:          "app",
		Image:         "nginx:alpine",
		Replicas:      2,
		Status:        "running",
		Ports: []store.PortMapping{
			{HostPort: 3065, ContainerPort: 3065, Protocol: "tcp", PublishMode: "ingress"},
		},
	}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatal(err)
	}
	dom := &store.Domain{
		ServiceID:    svc.ID,
		NodeID:       node.ID,
		Host:         "bad.example.com",
		TargetPort:   8080,
		HTTPSEnabled: true,
		ForceHTTPS:   true,
		TLSStatus:    "error",
		TLSLastError: "ACME HTTP-01 challenge failed on port 80",
	}
	if err := st.CreateDomain(ctx, dom); err != nil {
		t.Fatal(err)
	}

	workerToken, err := s.getOrCreateSwarmAgentToken(ctx, node.ID)
	if err != nil {
		t.Fatal(err)
	}

	router := s.Router()
	httpSrv := httptest.NewServer(router)
	defer httpSrv.Close()

	sw := docker.SwarmClusterInfo{
		LocalNodeState:   "active",
		ControlAvailable: true,
		ClusterID:        "cluster-xyz",
		NodeID:           "mgr-sw-id",
		WorkerToken:      "secret-worker-token-do-not-leak",
		ManagerToken:     "secret-manager-token-do-not-leak",
		SwarmNodes: []docker.SwarmNodeInfo{
			{ID: "mgr-sw-id", Role: "manager", Leader: true, State: "ready", Availability: "active", IsSelf: true, Hostname: "mgr-host", Addr: "10.2.0.1", ManagerAddr: "10.2.0.1:2377", CPUCores: 4, MemBytes: 8 << 30},
			{ID: "wrk-sw-id", Role: "worker", State: "ready", Availability: "active", Hostname: "wrk-host", Addr: "10.2.0.2", CPUCores: 4, MemBytes: 8 << 30},
		},
	}

	var wg sync.WaitGroup
	agentCtx, stopAgents := context.WithCancel(ctx)
	defer wg.Wait()
	defer stopAgents()

	connectAgent := func(worker bool) {
		headers := http.Header{}
		headers.Set(hub.HeaderAgentCapabilities, strings.Join(hub.AgentCapabilities(), ","))
		headers.Set(hub.HeaderAgentVersion, s.version)
		headers.Set("Authorization", "Bearer mgr-agent-token")
		expectedID := node.ID
		if worker {
			headers.Set("Authorization", "Bearer "+workerToken)
			headers.Set(hub.HeaderAgentRole, "swarm-member")
			headers.Set(hub.HeaderClusterNodeID, node.ID)
			headers.Set(hub.HeaderSwarmNodeID, "wrk-sw-id")
			headers.Set(hub.HeaderSwarmHostname, "wrk-host")
			expectedID = hub.SwarmMemberKey(node.ID, "wrk-sw-id")
		}
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(httpSrv.URL, "http")+"/api/v1/agent/ws", &websocket.DialOptions{HTTPHeader: headers})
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
				case hub.MsgListTasks:
					data = []docker.SwarmTask{
						{ID: "task-1", Slot: 1, NodeID: "wrk-sw-id", ContainerID: "cont-1", DesiredState: "running", State: "running", NetworkIPs: map[string]string{"tp": "10.8.0.7"}},
					}
				case hub.MsgFetchLogs:
					resp, _ := json.Marshal(hub.CommandResultPayload{OK: true, Lines: []string{"listening on :8080", "ERROR upstream timeout"}})
					_ = wsjson.Write(ctx, ws, hub.Envelope{Type: hub.MsgCommandResult, RequestID: env.RequestID, Payload: resp})
					continue
				case hub.MsgRetryTLS:
					data = hub.RetryTLSResult{
						ProxyEnabled:    true,
						HTTPListenError: "bind :80: address already in use",
						AgentVersion:    s.version,
					}
				case hub.MsgNetworkDiagnostics:
					var req docker.DiagnosticRequest
					_ = json.Unmarshal(env.Payload, &req)
					result := docker.DiagnosticResult{}
					if req.ServiceName != "" {
						result.Ports = []docker.SwarmPortConfig{
							{PublishedPort: 3065, TargetPort: 9000, Protocol: "tcp", PublishMode: "ingress"},
						}
					}
					for _, target := range req.Targets {
						status := "ok"
						if target.Kind == "gossip" && worker {
							status = "timeout"
						}
						if target.Kind == "task" && target.Port == 8080 {
							status = "refused"
						}
						result.Results = append(result.Results, docker.TCPResult{Status: status, LatencyMS: 3.4})
					}
					data = result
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
		for !s.hub.IsNodeOnline(expectedID) {
			select {
			case <-ctx.Done():
				t.Fatal("agent did not connect")
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	connectAgent(false)
	connectAgent(true)

	callMCP := func(token, method string, params map[string]any) (int, map[string]any, string) {
		body, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  method,
			"params":  params,
		})
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/mcp", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out, rr.Body.String()
	}

	callTool := func(token, name string, args map[string]any) (bool, map[string]any, string) {
		code, out, rawBody := callMCP(token, "tools/call", map[string]any{"name": name, "arguments": args})
		if code != http.StatusOK {
			t.Fatalf("tool %s HTTP %d: %s", name, code, rawBody)
		}
		res := out["result"].(map[string]any)
		isErr, _ := res["isError"].(bool)
		content := res["content"].([]any)
		text := content[0].(map[string]any)["text"].(string)
		var parsed map[string]any
		_ = json.Unmarshal([]byte(text), &parsed)
		return isErr, parsed, text
	}

	// 1. list_nodes must expose cluster Swarm metadata AND all cluster_members (manager + worker)!
	isErr, _, text := callTool(ownerToken, "list_nodes", nil)
	if isErr {
		t.Fatalf("list_nodes failed: %s", text)
	}
	var listedNodes []map[string]any
	if err := json.Unmarshal([]byte(text), &listedNodes); err != nil {
		t.Fatalf("decode list_nodes: %v", err)
	}
	foundCluster := false
	for _, n := range listedNodes {
		if n["id"] != node.ID {
			continue
		}
		foundCluster = true
		if n["swarm_active"] != true || n["cluster_node_count"].(float64) != 2 {
			t.Fatalf("expected active 2-node Swarm cluster in list_nodes, got %v", n)
		}
		members := n["cluster_members"].([]any)
		if len(members) != 2 {
			t.Fatalf("expected 2 cluster_members, got %d", len(members))
		}
	}
	if !foundCluster {
		t.Fatalf("cluster node %s missing from list_nodes", node.ID)
	}

	// 2. list_cluster_servers & tinypass://servers resource expose both Swarm servers.
	isErr, srvOut, text := callTool(ownerToken, "list_cluster_servers", map[string]any{"cluster_id": node.ID})
	if isErr || len(srvOut["servers"].([]any)) != 2 {
		t.Fatalf("list_cluster_servers failed: %s", text)
	}
	code, resOut, rawRes := callMCP(ownerToken, "resources/read", map[string]any{"uri": "tinypass://servers"})
	if code != 200 || !strings.Contains(rawRes, "wrk-host") || !strings.Contains(rawRes, "mgr-host") {
		t.Fatalf("tinypass://servers failed: %d %s (%v)", code, rawRes, resOut)
	}

	// 3. inspect_swarm_cluster returns full Swarm nodes WITHOUT leaking join tokens.
	isErr, swOut, text := callTool(ownerToken, "inspect_swarm_cluster", map[string]any{"node_id": node.ID})
	if isErr {
		t.Fatalf("inspect_swarm_cluster failed: %s", text)
	}
	if strings.Contains(text, "do-not-leak") {
		t.Fatalf("inspect_swarm_cluster leaked join token: %s", text)
	}
	swarmObj := swOut["swarm"].(map[string]any)
	if len(swarmObj["swarm_nodes"].([]any)) != 2 {
		t.Fatalf("expected 2 swarm_nodes, got %v", swarmObj)
	}

	// 4. get_service_tasks populates Swarm worker hostname ("wrk-host").
	isErr, taskOut, text := callTool(ownerToken, "get_service_tasks", map[string]any{"service_id": svc.ID})
	if isErr {
		t.Fatalf("get_service_tasks failed: %s", text)
	}
	tasks := taskOut["tasks"].([]any)
	if len(tasks) != 1 || tasks[0].(map[string]any)["node_name"] != "wrk-host" {
		t.Fatalf("expected task node_name=wrk-host, got %s", text)
	}

	// 5. diagnose_cluster_network auto-selects saved TCP port & produces asymmetric gossip + changed port advice.
	isErr, netOut, text := callTool(ownerToken, "diagnose_cluster_network", map[string]any{"service_id": svc.ID})
	if isErr {
		t.Fatalf("diagnose_cluster_network failed: %s", text)
	}
	if strings.Contains(text, "do-not-leak") {
		t.Fatalf("diagnose_cluster_network leaked join token")
	}
	if netOut["overall_status"] != "failed" {
		t.Fatalf("expected overall_status=failed due to asymmetric gossip, got %v (%s)", netOut["overall_status"], text)
	}
	if !strings.Contains(text, "gossip_asymmetric") || !strings.Contains(text, "port_mapping_changed") {
		t.Fatalf("expected gossip_asymmetric and port_mapping_changed advice, got %s", text)
	}

	// 6. diagnose_service checks port mismatch, container overlay port 8080 refused, DNS mismatch, TLS error & logs!
	isErr, svcDiag, text := callTool(ownerToken, "diagnose_service", map[string]any{"service_id": svc.ID})
	if isErr {
		t.Fatalf("diagnose_service failed: %s", text)
	}
	if svcDiag["overall_status"] != "critical" {
		t.Fatalf("expected critical service diagnosis, got %v (%s)", svcDiag["overall_status"], text)
	}
	if !strings.Contains(text, "refused") || !strings.Contains(text, "mismatch") || !strings.Contains(text, "ACME HTTP-01") || !strings.Contains(text, "ERROR upstream timeout") {
		t.Fatalf("diagnose_service missing expected port/DNS/TLS/log diagnostics: %s", text)
	}

	// 7. get_service_logs with keyword filter returns only matching lines.
	isErr, logOut, text := callTool(ownerToken, "get_service_logs", map[string]any{"service_id": svc.ID, "keyword": "ERROR"})
	if isErr || logOut["line_count"].(float64) != 1 || !strings.Contains(logOut["logs"].(string), "ERROR upstream timeout") {
		t.Fatalf("keyword-filtered get_service_logs failed: %s", text)
	}

	// 8. check_domain_dns & retry_domain_tls surface DNS mismatch and port 80 listen error warning.
	isErr, dnsOut, text := callTool(ownerToken, "check_domain_dns", map[string]any{"domain_id": dom.ID})
	if isErr || dnsOut["status"] != "mismatch" {
		t.Fatalf("check_domain_dns expected mismatch, got %s", text)
	}
	isErr, tlsOut, text := callTool(ownerToken, "retry_domain_tls", map[string]any{"domain_id": dom.ID, "confirm_change": true})
	if isErr || !strings.Contains(tlsOut["warning"].(string), "80") {
		t.Fatalf("retry_domain_tls expected port 80 warning, got %s", text)
	}

	// 9. run_health_check detects TLS error & returns structured summary.
	isErr, hcOut, text := callTool(ownerToken, "run_health_check", nil)
	if isErr {
		t.Fatalf("run_health_check failed: %s", text)
	}
	summary := hcOut["summary"].(map[string]any)
	if summary["servers_total"].(float64) < 2 {
		t.Fatalf("expected >= 2 servers in health check summary, got %s", text)
	}

	// 10. RBAC: non-admin member cannot call admin-only cluster/diagnostics tools.
	for _, adminTool := range []string{"inspect_swarm_cluster", "diagnose_cluster_network", "ping_node", "update_swarm_node", "sync_swarm_agents", "sync_node_routes", "prune_node"} {
		isErr, _, text := callTool(memberToken, adminTool, map[string]any{"node_id": node.ID, "swarm_node_id": "wrk-sw-id", "availability": "drain", "confirm_change": true})
		if !isErr || !strings.Contains(strings.ToLower(text), "admin") {
			t.Fatalf("expected admin permission error for member calling %s, got isErr=%v text=%s", adminTool, isErr, text)
		}
	}
}
