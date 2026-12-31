package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/store"
)

func TestScopedTokenHTTPAndMCP(t *testing.T) {
	srv, st, _, node, owner := setupNodeVisibilityServer(t, true)
	ctx := context.Background()
	p := &store.Project{Name: "scope", Slug: "scope"}
	env, err := st.CreateProject(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	other := &store.Project{Name: "other", Slug: "other"}
	e2, err := st.CreateProject(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	a := &store.Service{ProjectID: p.ID, EnvironmentID: env.ID, NodeID: node, Name: "scoped", Image: "nginx:alpine", EnvVars: "PASSWORD=secret-marker"}
	b := &store.Service{ProjectID: other.ID, EnvironmentID: e2.ID, NodeID: node, Name: "other", Image: "nginx:alpine"}
	for _, svc := range []*store.Service{a, b} {
		if err := st.CreateService(ctx, svc); err != nil {
			t.Fatal(err)
		}
	}
	router := srv.Router()
	req := func(token, method, path string, body any, confirmed bool) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(method, path, bytes.NewReader(raw))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		if confirmed {
			r.Header.Set("X-TinyPass-Confirm-Change", "true")
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	issue := func(body map[string]any) string {
		r := req(owner, "POST", "/api/v1/tokens", body, false)
		if r.Code != 201 {
			t.Fatalf("issue: %d %s", r.Code, r.Body)
		}
		var v struct{ Plaintext string }
		if err := json.Unmarshal(r.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v.Plaintext
	}
	token := issue(map[string]any{"name": "ci", "scope": "scoped", "service_id": a.ID, "permissions": []string{"inspect", "deploy"}, "require_confirmation": true})
	for _, tc := range []struct {
		m, p    string
		want    int
		confirm bool
	}{
		{"GET", "/api/v1/services/" + a.ID + "/status", 200, false},
		{"GET", "/api/v1/services/" + b.ID + "/status", 403, false},
		{"GET", "/api/v1/services/" + a.ID, 403, false},
		{"GET", "/api/v1/services/" + a.ID + "/configuration", 403, false},
		{"GET", "/api/v1/services/" + a.ID + "/terminal", 403, false},
		{"POST", "/api/v1/tokens", 403, false},
		{"POST", "/api/v1/services/" + a.ID + "/deploy", 403, false},
		{"POST", "/api/v1/services/" + b.ID + "/deploy", 403, true},
		{"POST", "/api/v1/services/" + a.ID + "/deploy", 202, true},
	} {
		r := req(token, tc.m, tc.p, nil, tc.confirm)
		if r.Code != tc.want {
			t.Fatalf("%s %s status=%d want=%d: %s", tc.m, tc.p, r.Code, tc.want, r.Body)
		}
		if strings.Contains(r.Body.String(), "secret-marker") {
			t.Fatal("unexpected secret leak")
		}
	}
	readonly := issue(map[string]any{"name": "readonly"})
	for _, tool := range []string{"deploy_service", "get_service_detail", "get_service_logs", "list_nodes"} {
		r := req(readonly, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": map[string]any{"service_id": a.ID}}}, false)
		if !strings.Contains(r.Body.String(), "scope does not allow") {
			t.Fatalf("tool %s was not denied: %s", tool, r.Body)
		}
	}
	r := req(token, http.MethodPost, "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "deploy_service", "arguments": map[string]any{"service_id": b.ID, "confirm_change": true}}}, false)
	if !strings.Contains(r.Body.String(), "scope does not allow") {
		t.Fatalf("cross-target MCP accepted: %s", r.Body)
	}
	// Legacy/full callers also need explicit MCP confirmation. A denial is audited
	// and cannot enqueue another service's deployment.
	call := func(confirmed bool) *httptest.ResponseRecorder {
		return req(owner, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": map[string]any{"name": "deploy_service", "arguments": map[string]any{"service_id": b.ID, "confirm_change": confirmed}}}, false)
	}
	if out := call(false); !strings.Contains(out.Body.String(), "explicit change confirmation required") {
		t.Fatalf("legacy full MCP did not require confirmation: %s", out.Body)
	}
	if deps, err := st.ListDeployments(ctx, b.ID, 10); err != nil || len(deps) != 0 {
		t.Fatalf("unconfirmed request queued a deployment: %v %v", deps, err)
	}
	if out := call(true); !strings.Contains(out.Body.String(), "deployment_id") {
		t.Fatalf("confirmed request failed: %s", out.Body)
	}
	logs, err := st.ListAuditLogs(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	var failed, accepted bool
	for _, log := range logs {
		if log.Action != "mcp.tool.deploy_service" || !strings.Contains(log.DetailJSON, b.ID) {
			continue
		}
		if log.Status == "failed" && strings.Contains(log.DetailJSON, `"confirmed":false`) {
			failed = true
		}
		if log.Status == "success" && strings.Contains(log.DetailJSON, `"confirmed":true`) && strings.Contains(log.DetailJSON, `"deployment_id"`) {
			accepted = true
		}
	}
	if !failed || !accepted {
		t.Fatalf("missing confirmation audit: failure=%t accepted=%t", failed, accepted)
	}
	r = req(readonly, "POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, false)
	if strings.Contains(r.Body.String(), "deploy_service") || !strings.Contains(r.Body.String(), "list_services") {
		t.Fatalf("wrong advertised tools: %s", r.Body)
	}
}

func TestTemplateExplicitEnvironmentAndProvenance(t *testing.T) {
	srv, st, _, node, owner := setupNodeVisibilityServer(t, true)
	ctx := context.Background()
	p := &store.Project{Name: "template-env", Slug: "template-env"}
	production, err := st.CreateProject(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	staging := &store.Environment{ProjectID: p.ID, Name: "staging"}
	if err := st.CreateEnvironment(ctx, staging); err != nil {
		t.Fatal(err)
	}
	router := srv.Router()
	deploy := func(env, name string) *store.Service {
		body, _ := json.Marshal(map[string]any{"template_id": "uptime-kuma", "project_id": p.ID, "environment_id": env, "node_id": node, "confirm_change": true, "service_name": name})
		r := httptest.NewRequest("POST", "/api/v1/templates/deploy", bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+owner)
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		if rec.Code != 201 {
			t.Fatalf("template: %d %s", rec.Code, rec.Body)
		}
		var res struct{ Service store.Service }
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if res.Service.EnvironmentID != env {
			t.Fatalf("expected %s, got %s", env, res.Service.EnvironmentID)
		}
		return &res.Service
	}
	for _, invalid := range []map[string]any{
		{"environment_id": "", "node_id": node, "confirm_change": true},
		{"environment_id": production.ID, "node_id": "", "confirm_change": true},
		{"environment_id": production.ID, "node_id": node, "confirm_change": false},
		{"environment_id": production.ID, "node_id": "missing", "confirm_change": true},
	} {
		invalid["template_id"] = "uptime-kuma"
		invalid["project_id"] = p.ID
		body, _ := json.Marshal(invalid)
		r := httptest.NewRequest("POST", "/api/v1/templates/deploy", bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+owner)
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		if rec.Code != 400 {
			t.Fatalf("unsafe template request returned %d: %s", rec.Code, rec.Body)
		}
	}
	if services, err := st.ListServicesByProject(ctx, p.ID); err != nil || len(services) != 0 {
		t.Fatalf("invalid templates created services: %v %v", services, err)
	}
	a := deploy(production.ID, "prod")
	b := deploy(staging.ID, "stage")
	if len(a.Volumes) != 1 || len(b.Volumes) != 1 || a.Volumes[0].Source == b.Volumes[0].Source {
		t.Fatalf("template volumes not isolated")
	}
	logs, err := st.ListAuditLogs(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, log := range logs {
		if log.Action == "template.deploy" && log.ResourceID == b.ID && strings.Contains(log.DetailJSON, "template_revision") && strings.Contains(log.DetailJSON, staging.ID) {
			found = true
		}
	}
	if !found {
		t.Fatal("missing template provenance audit")
	}
}
