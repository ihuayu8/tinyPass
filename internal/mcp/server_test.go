package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/config"
	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/monitor"
	"github.com/tinypass/tinypass/internal/queue"
	"github.com/tinypass/tinypass/internal/store"
)

func TestMCPStreamableHTTPLifecycle(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.NewCipher("test-mcp-secret-key-32-chars-minimum!!")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open("", dir, cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	owner := &store.User{
		Email:        "owner@tinypass.local",
		Name:         "Owner",
		PasswordHash: "x",
		GlobalRole:   "owner",
	}
	if err := st.CreateUser(ctx, owner); err != nil {
		t.Fatal(err)
	}
	rawToken := "tp_mcptesttoken1234567890abcdef"
	tokenHash := crypto.HashToken(rawToken)
	prefix := rawToken[:10]
	if err := st.CreateAPIToken(ctx, &store.APIToken{
		UserID:    owner.ID,
		Name:      "mcp-test",
		Prefix:    prefix,
		TokenHash: tokenHash,
	}); err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := &config.Config{DataDir: dir}
	dc := docker.NewClient("/nonexistent.sock")
	exec := docker.NewExecutor(dc, dir, "tinypass-net")
	localNode, err := st.EnsureLocalNode(ctx, "test-node", "0.4.0", store.NodeSystemInfo{}, false)
	if err != nil {
		t.Fatal(err)
	}
	h := hub.New(st, localNode.ID, exec, nil, logger)
	q := queue.NewManager(st, h, dir, 1, logger)
	mon := monitor.NewService(st, localNode.ID, monitor.NewNodeCollector(dc), nil, "0.4.0", logger)
	authSvc := auth.NewService(st, "test-mcp-secret-key-32-chars-minimum!!")

	eng := NewEngine(cfg, "0.5.0", st, h, q, mon, logger)
	httpSrv := NewHTTPServer(eng)
	handler := authSvc.Middleware(http.HandlerFunc(httpSrv.HandleStreamableHTTP))

	callRPC := func(payload map[string]any) (*httptest.ResponseRecorder, map[string]any) {
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+rawToken)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec, out
	}

	// 1. initialize
	rec, out := callRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": "2025-03-26"},
	})
	if rec.Code != http.StatusOK || rec.Header().Get("Mcp-Session-Id") == "" {
		t.Fatalf("initialize failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	result := out["result"].(map[string]any)
	if result["protocolVersion"] != "2025-03-26" {
		t.Fatalf("unexpected protocol version: %v", result["protocolVersion"])
	}

	// 2. tools/list
	rec, out = callRPC(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	if rec.Code != http.StatusOK {
		t.Fatalf("tools/list failed: %d", rec.Code)
	}
	toolsList := out["result"].(map[string]any)["tools"].([]any)
	if len(toolsList) < 30 {
		t.Fatalf("expected >= 30 MCP tools, got %d", len(toolsList))
	}

	// 2b. run_health_check & control_plane metrics work cleanly even in standalone mode
	rec, out = callRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      21,
		"method":  "tools/call",
		"params":  map[string]any{"name": "run_health_check", "arguments": map[string]any{}},
	})
	if rec.Code != http.StatusOK || out["result"].(map[string]any)["isError"] != false {
		t.Fatalf("run_health_check failed: %s", rec.Body.String())
	}

	rec, out = callRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      22,
		"method":  "tools/call",
		"params":  map[string]any{"name": "get_monitoring_metrics", "arguments": map[string]any{"scope": "control_plane"}},
	})
	if rec.Code != http.StatusOK || out["result"].(map[string]any)["isError"] != false {
		t.Fatalf("get_monitoring_metrics control_plane failed: %s", rec.Body.String())
	}

	// 3. Deny an unconfirmed mutation before touching project state.
	rec, out = callRPC(map[string]any{
		"jsonrpc": "2.0", "id": 30, "method": "tools/call",
		"params": map[string]any{"name": "create_project", "arguments": map[string]any{"name": "must-not-create"}},
	})
	if rec.Code != http.StatusOK || out["result"].(map[string]any)["isError"] != true || !strings.Contains(rec.Body.String(), "explicit change confirmation required") {
		t.Fatalf("expected confirmation rejection: %s", rec.Body.String())
	}
	projects, err := st.ListProjectsForUser(ctx, owner.ID, owner.GlobalRole)
	if err != nil || len(projects) != 0 {
		t.Fatalf("unconfirmed call changed persisted state: projects=%v err=%v", projects, err)
	}
	// Confirmed create_project & list_projects
	rec, out = callRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "create_project",
			"arguments": map[string]any{"name": "ai-ops-demo", "description": "Created via MCP", "confirm_change": true},
		},
	})
	if rec.Code != http.StatusOK || out["result"].(map[string]any)["isError"] != false {
		t.Fatalf("create_project failed: %s", rec.Body.String())
	}

	// 3b. Failing mutating call also records a failed MCP audit entry, and list_audit_logs returns both
	rec, out = callRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      31,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "create_project",
			"arguments": map[string]any{"confirm_change": true},
		},
	})
	if rec.Code != http.StatusOK || out["result"].(map[string]any)["isError"] != true {
		t.Fatalf("expected error result for empty project name: %s", rec.Body.String())
	}

	rec, out = callRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      32,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "list_audit_logs",
			"arguments": map[string]any{"source": "mcp", "limit": 10},
		},
	})
	if rec.Code != http.StatusOK || out["result"].(map[string]any)["isError"] != false {
		t.Fatalf("list_audit_logs failed: %s", rec.Body.String())
	}
	auditPage, err := st.QueryAuditLogs(ctx, store.AuditLogFilter{Source: "mcp"})
	if err != nil || auditPage.Total != 3 {
		t.Fatalf("expected 3 mcp audit entries (1 success + 2 failed), got total=%d err=%v", auditPage.Total, err)
	}

	// 4. resources/read tinypass://overview
	rec, out = callRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "resources/read",
		"params":  map[string]any{"uri": "tinypass://overview"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("resources/read failed: %s", rec.Body.String())
	}
	contents := out["result"].(map[string]any)["contents"].([]any)
	if len(contents) != 1 {
		t.Fatalf("expected 1 resource content, got %d", len(contents))
	}

	// 5. Disable MCP and verify 403
	_ = st.SetSetting(ctx, "mcp_enabled", "false")
	rec, _ = callRPC(map[string]any{"jsonrpc": "2.0", "id": 5, "method": "ping"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when MCP disabled, got %d", rec.Code)
	}
}
