package api

import (
	"context"
	"encoding/json"
	"io"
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

func TestTaskDetailsUseActualWorkerAndContainerClock(t *testing.T) {
	s, _, mon, id, _ := setupNodeVisibilityServer(t, true)
	s.cacheSwarmClusterInfo(id, &docker.SwarmClusterInfo{SwarmNodes: []docker.SwarmNodeInfo{
		{ID: "node-a", Hostname: "manager"}, {ID: "node-b", Hostname: "worker"},
	}})
	const start = "2026-12-29T17:50:00Z"
	mon.IngestNodeBatch(id, hub.MetricsBatchPayload{Containers: []store.ContainerMetric{
		{ContainerID: "c1", ServiceID: "svc", StartedAt: start},
	}})
	mon.IngestNodeBatch(id, hub.MetricsBatchPayload{Containers: []store.ContainerMetric{
		{ContainerID: "c1", ServiceID: "svc", Status: "exited"},
	}})
	tasks := []docker.SwarmTask{
		{NodeID: "node-b", ContainerID: "c1", State: "shutdown"},
		{NodeID: "node-a", State: "running", StartedAt: "2026-12-30T00:00:00Z"},
		{State: "pending"},
	}
	s.populateTaskDetails(&store.Service{ID: "svc", NodeID: id, NodeName: "manager"}, tasks)
	if tasks[0].NodeName != "worker" || tasks[0].StartedAt != start || tasks[1].NodeName != "manager" || tasks[1].StartedAt != "2026-12-30T00:00:00Z" || tasks[2].NodeName != "" || tasks[2].StartedAt != "" {
		t.Fatalf("unexpected tasks %+v", tasks)
	}
}

func TestServiceLogEventsFromRemote(t *testing.T) {
	s, st, _, _, token := setupNodeVisibilityServer(t, true)
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	const agentToken = "agent-log-test"
	node := &store.Node{Name: "remote-logs", Mode: "remote", TokenHash: crypto.HashToken(agentToken)}
	if err := st.CreateNode(ctx, node); err != nil {
		t.Fatal(err)
	}
	project := &store.Project{Name: "logs", Slug: "logs"}
	env, err := st.CreateProject(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	svc := &store.Service{ProjectID: project.ID, EnvironmentID: env.ID, NodeID: node.ID, Name: "web", Image: "nginx"}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(s.Router())
	defer server.Close()
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+agentToken)
	headers.Set(hub.HeaderAgentCapabilities, hub.MsgFollowLogs)
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/api/v1/agent/ws", &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	// Wait for the connection's initial route sync before requesting logs.
	var msg hub.Envelope
	if err := wsjson.Read(ctx, ws, &msg); err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/v1/services/"+svc.ID+"/logs/stream?tail=99999&task_id=worker-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("unexpected response %v", res.Status)
	}
	for msg.Type != hub.MsgFollowLogs {
		if err := wsjson.Read(ctx, ws, &msg); err != nil {
			t.Fatal(err)
		}
	}
	var p hub.FetchLogsPayload
	if json.Unmarshal(msg.Payload, &p) != nil || p.Tail != 2000 || p.TaskID != "worker-1" || p.Service.ID != svc.ID {
		t.Fatal("unexpected log request")
	}
	data, _ := json.Marshal(hub.LogBatchPayload{Entries: []docker.LogEntry{{Line: "first", Stream: "stdout"}, {Line: "next", Stream: "stderr"}}, Done: true})
	if err := wsjson.Write(ctx, ws, hub.Envelope{RequestID: msg.RequestID, Type: hub.MsgLogBatch, Payload: data}); err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	if !strings.HasPrefix(body, "event: ready\n") || strings.Count(body, "event: log\n") != 2 || !strings.Contains(body, `"stream":"stderr"`) || !strings.Contains(body, "event: end\n") {
		t.Fatalf("unexpected SSE body %s", body)
	}
}
