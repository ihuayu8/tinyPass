package api

import (
	"context"
	"encoding/json"
	"fmt"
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

func TestDiagnosticPlanModes(t *testing.T) {
	r := networkReport{
		Nodes: []diagnosticNode{
			{ID: "a", Role: "manager", IP: "10.1.1.1", managerAddr: "10.1.1.1:3377", PublicIP: "203.0.113.11"},
			{ID: "b", Role: "worker", IP: "10.1.1.2", PublicIP: "203.0.113.12", Running: 1, task: &docker.SwarmTask{NetworkIPs: map[string]string{"tp": "10.8.0.7"}}},
		},
		Service: &diagnosticService{Mapping: store.PortMapping{HostPort: 3065, ContainerPort: 3065}},
	}
	count := func(kind string) int {
		n := 0
		for _, c := range planNetworkChecks(&r, "tp") {
			if c.Kind == kind {
				n++
			}
			if c.Kind == "manager" && (c.Port != 3377 || c.Source != "b" || c.Target != "a") {
				t.Fatalf("wrong manager probe %+v", c)
			}
			if c.Kind == "task" && (c.IP != "10.8.0.7" || c.Network != "tp" || c.Target != "b") {
				t.Fatalf("wrong overlay probe %+v", c)
			}
			if (c.Kind == "public" || c.Kind == "published") && r.Service.Actual.PublishMode == "host" && c.Target != "b" {
				t.Fatal("host port tested without a task")
			}
		}
		return n
	}
	if count("manager") != 1 || count("gossip") != 2 || count("published") != 0 || count("public") != 0 || count("task") != 2 {
		t.Fatal("incorrect plan for missing mapping")
	}
	r.Service.Actual = &store.PortMapping{HostPort: 3065, ContainerPort: 3065, PublishMode: "host"}
	if count("public") != 1 || count("published") != 2 {
		t.Fatal("incorrect host scope")
	}
	r.Service.Actual.PublishMode = "ingress"
	if count("public") != 2 || count("published") != 4 {
		t.Fatal("incorrect ingress scope")
	}
}

func TestNetworkDiagnosticsSwarmMembers(t *testing.T) {
	s, st, _, otherID, owner := setupNodeVisibilityServer(t, false)
	s.cfg.NetworkName = "tp"
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	node := &store.Node{Name: "cluster", Mode: "remote", TokenHash: crypto.HashToken("manager-token")}
	if err := st.CreateNode(ctx, node); err != nil {
		t.Fatal(err)
	}
	project := &store.Project{Name: "diagnostics", Slug: "diagnostics"}
	env, err := st.CreateProject(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	svc := &store.Service{ProjectID: project.ID, EnvironmentID: env.ID, NodeID: node.ID, Name: "demo", Type: "app", Image: "example",
		Ports: []store.PortMapping{{HostPort: 3065, ContainerPort: 3065, Protocol: "tcp", PublishMode: "ingress"}, {HostPort: 4000, ContainerPort: 4000, Protocol: "udp"}}}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatal(err)
	}
	workerToken, err := s.getOrCreateSwarmAgentToken(ctx, node.ID)
	if err != nil {
		t.Fatal(err)
	}
	router := s.Router()
	server := httptest.NewServer(router)
	defer server.Close()
	sw := docker.SwarmClusterInfo{LocalNodeState: "active", ControlAvailable: true, NodeID: "mgr", WorkerToken: "do-not-include", SwarmNodes: []docker.SwarmNodeInfo{
		{ID: "mgr", Role: "manager", State: "ready", IsSelf: true, Hostname: "m", Addr: "10.2.0.1"},
		{ID: "wrk", Role: "worker", State: "ready", Hostname: "w", Addr: "10.2.0.2"},
	}}
	var wg sync.WaitGroup
	agentCtx, stopAgents := context.WithCancel(ctx)
	defer wg.Wait()
	defer stopAgents()
	connect := func(worker bool) {
		headers := http.Header{}
		headers.Set(hub.HeaderAgentCapabilities, strings.Join(hub.AgentCapabilities(), ","))
		headers.Set("Authorization", "Bearer manager-token")
		id := node.ID
		if worker {
			headers.Set("Authorization", "Bearer "+workerToken)
			headers.Set(hub.HeaderAgentRole, "swarm-member")
			headers.Set(hub.HeaderClusterNodeID, node.ID)
			headers.Set(hub.HeaderSwarmNodeID, "wrk")
			id = hub.SwarmMemberKey(node.ID, "wrk")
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
				case hub.MsgListTasks:
					data = []docker.SwarmTask{{ID: "task", NodeID: "wrk", DesiredState: "running", State: "running", NetworkIPs: map[string]string{"tp": "10.8.0.7"}}}
				case hub.MsgNetworkDiagnostics:
					var req docker.DiagnosticRequest
					if err := json.Unmarshal(env.Payload, &req); err != nil {
						t.Error(err)
						return
					}
					result := docker.DiagnosticResult{}
					if req.ServiceName != "" {
						if worker || req.ServiceName != docker.ContainerNameForService(svc) {
							t.Error("service inspection sent to wrong Agent or service")
						}
						result.Ports = []docker.SwarmPortConfig{{PublishedPort: 3065, TargetPort: 9000, Protocol: "tcp", PublishMode: "ingress"}}
					}
					for _, target := range req.Targets {
						status := "ok"
						if target.Kind == "gossip" && worker {
							status = "timeout"
						}
						if target.Kind == "task" {
							status = "no_network"
						}
						result.Results = append(result.Results, docker.TCPResult{Status: status, LatencyMS: 5.2})
					}
					data = result
				default:
					continue
				}
				raw, _ := json.Marshal(data)
				response, _ := json.Marshal(hub.CommandResultPayload{OK: true, Data: raw})
				if wsjson.Write(ctx, ws, hub.Envelope{Type: hub.MsgCommandResult, RequestID: env.RequestID, Payload: response}) != nil {
					return
				}
			}
		})
		for !s.hub.IsNodeOnline(id) {
			select {
			case <-ctx.Done():
				t.Fatal("agent did not connect")
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	connect(false)
	connect(true)
	post := func(id, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/nodes/"+id+"/swarm/diagnostics", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+owner)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		return rr
	}
	body := fmt.Sprintf(`{"service_id":%q,"published_port":3065}`, svc.ID)
	for _, bad := range []string{`{"ip":"10.1.2.3"}`, `{"members":["other"]}`, `{"published_port":3065}`, strings.ReplaceAll(body, "3065", "4000"), strings.ReplaceAll(body, "3065", "1234")} {
		if rr := post(node.ID, bad); rr.Code < 400 {
			t.Errorf("accepted %s", bad)
		}
	}
	if rr := post(otherID, body); rr.Code != 404 {
		t.Fatalf("cross-cluster service returned %d", rr.Code)
	}
	rr := post(node.ID, body)
	var report networkReport
	if rr.Code != 200 || strings.Contains(rr.Body.String(), "do-not-include") || json.Unmarshal(rr.Body.Bytes(), &report) != nil || len(report.Nodes) != 2 || report.Service == nil || report.Service.Status != "changed" || report.Service.Actual.ContainerPort != 9000 || report.Service.Running != 1 {
		t.Fatalf("unexpected report %d %s", rr.Code, rr.Body.String())
	}
	status := map[string]string{}
	for _, c := range report.Checks {
		if c.Kind == "task" && c.Port != 9000 {
			t.Errorf("expected actual container port, got %+v", c)
		}
		status[c.Source+":"+c.Kind+":"+c.Target] = c.Status
	}
	if status["wrk:gossip:mgr"] != "timeout" || status["mgr:gossip:wrk"] != "ok" || status["mgr:task:wrk"] != "no_network" || status["wrk:manager:mgr"] != "ok" || status["mgr:published:mgr"] != "ok" {
		t.Fatalf("directional checks: %v", status)
	}
}

func TestNetworkDiagnosticsAccessAndOffline(t *testing.T) {
	s, st, _, _, owner := setupNodeVisibilityServer(t, false)
	ctx := t.Context()
	member := &store.User{Email: "viewer@tinypass.local", Name: "Viewer", PasswordHash: "x", GlobalRole: "member"}
	if err := st.CreateUser(ctx, member); err != nil {
		t.Fatal(err)
	}
	const viewer = "tp_viewer1234567890abcdef123456789"
	if err := st.CreateAPIToken(ctx, &store.APIToken{UserID: member.ID, Name: "viewer", Prefix: viewer[:10], TokenHash: crypto.HashToken(viewer)}); err != nil {
		t.Fatal(err)
	}
	node := &store.Node{Name: "offline-cluster", Mode: "remote", TokenHash: crypto.HashToken("offline")}
	if err := st.CreateNode(ctx, node); err != nil {
		t.Fatal(err)
	}
	s.cacheSwarmClusterInfo(node.ID, &docker.SwarmClusterInfo{LocalNodeState: "active", ControlAvailable: true, NodeID: "m", SwarmNodes: []docker.SwarmNodeInfo{
		{ID: "m", IsSelf: true, Addr: "10.2.3.4", Role: "manager"},
		{ID: "w", Addr: "10.2.3.5", Role: "worker"},
	}})
	router := s.Router()
	post := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/"+node.ID+"/swarm/diagnostics", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+token)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		return rr
	}
	if rr := post(viewer); rr.Code != http.StatusForbidden {
		t.Fatalf("member got %d", rr.Code)
	}
	rr := post(owner)
	var report networkReport
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &report) != nil || !report.Cached || len(report.Checks) != 3 {
		t.Fatalf("offline response %d %s", rr.Code, rr.Body.String())
	}
	for _, c := range report.Checks {
		if c.Status != "offline" {
			t.Errorf("unavailable Agent reported as a network result: %+v", c)
		}
	}
}
