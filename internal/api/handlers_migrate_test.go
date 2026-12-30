package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/store"
)

// Exercise the HTTP import handler and the real Hub WebSocket protocol together.
// Discovery deliberately omits the private ContainerIDs field, as the Agent does.
func TestImportRemoteAppSource(t *testing.T) {
	for _, tc := range []struct {
		name, option, command string
		legacy                bool
	}{
		{"default keeps source", "", hub.MsgStopAppSource, false},
		{"explicit keep", `,"remove_original":false`, hub.MsgStopAppSource, false},
		{"explicit removal", `,"remove_original":true`, hub.MsgRemoveAppSource, false},
		{"old agent cannot silently remove", "", "", true},
		{"old agent allows explicit removal", `,"remove_original":true`, hub.MsgRemoveAppSource, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, st, _, _, token := setupNodeVisibilityServer(t, false)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			node := &store.Node{Name: "remote", Mode: "remote", TokenHash: crypto.HashToken("mock-agent")}
			if err := st.CreateNode(ctx, node); err != nil {
				t.Fatal(err)
			}
			project := &store.Project{Name: "test", Slug: "test"}
			if _, err := st.CreateProject(ctx, project); err != nil {
				t.Fatal(err)
			}
			router := s.Router()
			srv := httptest.NewServer(router)
			defer srv.Close()
			header := http.Header{}
			header.Set("Authorization", "Bearer mock-agent")
			if !tc.legacy {
				header.Set(hub.HeaderAgentCapabilities, strings.Join(hub.AgentCapabilities(), ","))
			}
			conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/v1/agent/ws", &websocket.DialOptions{HTTPHeader: header})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.CloseNow()
			read := func(want string) hub.Envelope {
				t.Helper()
				var msg hub.Envelope
				if err := wsjson.Read(ctx, conn, &msg); err != nil {
					t.Fatal(err)
				}
				if msg.Type != want {
					t.Fatalf("Agent received %q, want %q", msg.Type, want)
				}
				return msg
			}
			reply := func(msg hub.Envelope, data json.RawMessage) {
				t.Helper()
				payload, err := json.Marshal(hub.CommandResultPayload{OK: true, Data: data})
				if err != nil {
					t.Fatal(err)
				}
				if err := wsjson.Write(ctx, conn, hub.Envelope{Type: hub.MsgCommandResult, RequestID: msg.RequestID, Payload: payload}); err != nil {
					t.Fatal(err)
				}
			}

			read(hub.MsgSyncRoutes)
			body := `{"project_id":"` + project.ID + `","items":[{"key":"compose:shop","container_ids":["untrusted"]}]` + tc.option + `}`
			req := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/"+node.ID+"/migrate/import", strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				defer close(done)
				router.ServeHTTP(rec, req)
			}()

			reply(read(hub.MsgDiscoverApps), json.RawMessage(`[{"key":"compose:shop","name":"shop","kind":"compose","containers":[{"id":"web"},{"id":"db"}]}]`))
			if tc.command != "" {
				msg := read(tc.command)
				var source hub.AppSourcePayload
				if err := json.Unmarshal(msg.Payload, &source); err != nil {
					t.Fatal(err)
				}
				if source.Kind != "compose" || !slices.Equal(source.ContainerIDs, []string{"web", "db"}) {
					t.Fatalf("unexpected source sent to Agent: %+v", source)
				}
				reply(msg, nil)
			}
			select {
			case <-ctx.Done():
				t.Fatal("import did not finish")
			case <-done:
			}
			if tc.command == "" {
				if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "agent_outdated") {
					t.Fatalf("expected update prompt, got %d %s", rec.Code, rec.Body)
				}
				if services, err := st.ListServicesByProject(ctx, project.ID); err != nil || len(services) != 0 {
					t.Fatalf("unexpected services after rejection: %v, err=%v", services, err)
				}
				return
			}
			var result struct {
				Results []migrateImportResult `json:"results"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != http.StatusOK ||
				len(result.Results) != 1 || !result.Results[0].OK || result.Results[0].Deployment == nil {
				t.Fatalf("expected queued deployment, got %d %s", rec.Code, rec.Body)
			}
			if result.Results[0].Service == nil || result.Results[0].Service.Type != "app" {
				t.Fatalf("expected migrated service to be Docker Service (type=app), got %+v", result.Results[0].Service)
			}
		})
	}
}

func TestImportMultiServiceComposeCreatesMultipleDockerServices(t *testing.T) {
	s, st, _, _, token := setupNodeVisibilityServer(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	node := &store.Node{Name: "remote", Mode: "remote", TokenHash: crypto.HashToken("mock-agent-2")}
	if err := st.CreateNode(ctx, node); err != nil {
		t.Fatal(err)
	}
	project := &store.Project{Name: "shop", Slug: "shop"}
	if _, err := st.CreateProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	router := s.Router()
	srv := httptest.NewServer(router)
	defer srv.Close()

	header := http.Header{}
	header.Set("Authorization", "Bearer mock-agent-2")
	header.Set(hub.HeaderAgentCapabilities, strings.Join(hub.AgentCapabilities(), ","))
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/v1/agent/ws", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()

	read := func(want string) hub.Envelope {
		t.Helper()
		var msg hub.Envelope
		if err := wsjson.Read(ctx, conn, &msg); err != nil {
			t.Fatal(err)
		}
		if msg.Type != want {
			t.Fatalf("Agent received %q, want %q", msg.Type, want)
		}
		return msg
	}
	reply := func(msg hub.Envelope, data json.RawMessage) {
		t.Helper()
		payload, _ := json.Marshal(hub.CommandResultPayload{OK: true, Data: data})
		if err := wsjson.Write(ctx, conn, hub.Envelope{Type: hub.MsgCommandResult, RequestID: msg.RequestID, Payload: payload}); err != nil {
			t.Fatal(err)
		}
	}

	read(hub.MsgSyncRoutes)
	body := `{"project_id":"` + project.ID + `","items":[{"key":"compose:shop"}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/"+node.ID+"/migrate/import", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		router.ServeHTTP(rec, req)
	}()

	composeYAML := "services:\n  db:\n    image: postgres:16\n  web:\n    image: nginx:alpine\n    ports:\n      - \"8080:80\"\n"
	appsPayload, _ := json.Marshal([]map[string]any{{
		"key":           "compose:shop",
		"name":          "shop",
		"kind":          "compose",
		"service_count": 2,
		"compose_yaml":  composeYAML,
		"containers":    []map[string]any{{"id": "c1", "service": "db"}, {"id": "c2", "service": "web"}},
	}})
	reply(read(hub.MsgDiscoverApps), appsPayload)
	reply(read(hub.MsgStopAppSource), nil)

	select {
	case <-ctx.Done():
		t.Fatal("import did not finish")
	case <-done:
	}

	var resp struct {
		Results []migrateImportResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("unexpected response: %d %s", rec.Code, rec.Body.String())
	}
	if len(resp.Results) != 1 || !resp.Results[0].OK {
		t.Fatalf("unexpected result: %+v", resp.Results)
	}
	if len(resp.Results[0].Services) != 2 || len(resp.Results[0].Deployments) != 2 {
		t.Fatalf("expected 2 Docker Services & 2 deployments, got services=%d deps=%d", len(resp.Results[0].Services), len(resp.Results[0].Deployments))
	}
	for _, sv := range resp.Results[0].Services {
		if sv.Type != "app" || sv.SourceType != "image" {
			t.Fatalf("expected Docker Service (type=app), got %+v", sv)
		}
	}
}
