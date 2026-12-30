package store

import (
	"context"
	"testing"
	"time"

	"github.com/tinypass/tinypass/internal/crypto"
)

func openTestAuditStore(t *testing.T) *Store {
	t.Helper()
	cipher, err := crypto.NewCipher("test-master-secret-key-32-chars-ok")
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	st, err := Open("", t.TempDir(), cipher)
	if err != nil {
		t.Fatalf("open sqlite store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestAuditLogsQueryStatsAndPrune(t *testing.T) {
	st := openTestAuditStore(t)
	ctx := context.Background()
	now := time.Now().Unix()

	entries := []AuditLog{
		{
			UserID: "u1", UserEmail: "alice@example.com", UserName: "Alice",
			Action: "auth.login", ResourceType: "user", ResourceID: "u1", ResourceName: "alice@example.com",
			Status: "failed", Source: "web", ErrorMsg: "invalid email or password",
			IP: "203.0.113.10", UserAgent: "Mozilla/5.0", CreatedAt: now - 120,
		},
		{
			UserID: "u1", UserEmail: "alice@example.com", UserName: "Alice",
			Action: "service.deploy", ResourceType: "service", ResourceID: "svc-1", ResourceName: "billing-api",
			Status: "success", Source: "api_token", DetailJSON: `{"deployment_id":"dep-1"}`,
			IP: "203.0.113.10", UserAgent: "curl/8.5", CreatedAt: now - 60,
		},
		{
			UserID: "u2", UserEmail: "bob@example.com", UserName: "Bob",
			Action: "mcp.tool.scale_service", ResourceType: "mcp", ResourceID: "scale_service", ResourceName: "billing-api",
			Status: "denied", Source: "mcp", ErrorMsg: "developer role required",
			IP: "198.51.100.7", UserAgent: "Cursor-MCP", CreatedAt: now - 30,
		},
		{
			UserID: "u1", UserEmail: "alice@example.com", UserName: "Alice",
			Action: "node.create", ResourceType: "node", ResourceID: "node-old", ResourceName: "legacy-vps",
			Status: "success", Source: "web",
			IP: "203.0.113.10", CreatedAt: now - 120*24*3600,
		},
	}
	for _, e := range entries {
		st.RecordAudit(ctx, e)
	}

	// 1. Pagination & total
	page1, err := st.QueryAuditLogs(ctx, AuditLogFilter{Page: 1, PageSize: 2})
	if err != nil {
		t.Fatalf("query page 1: %v", err)
	}
	if page1.Total != 4 || page1.TotalPages != 2 || len(page1.Items) != 2 {
		t.Fatalf("unexpected pagination: total=%d pages=%d items=%d", page1.Total, page1.TotalPages, len(page1.Items))
	}
	if page1.Items[0].Action != "mcp.tool.scale_service" {
		t.Fatalf("expected newest entry first, got %s", page1.Items[0].Action)
	}

	// 2. Case-insensitive keyword search across resource_name & error_msg
	searchRes, err := st.QueryAuditLogs(ctx, AuditLogFilter{Query: "BILLING-API"})
	if err != nil {
		t.Fatalf("keyword search: %v", err)
	}
	if searchRes.Total != 2 {
		t.Fatalf("expected 2 results matching BILLING-API, got %d", searchRes.Total)
	}

	// 3. Status='issues' matches failed + denied
	issuesRes, err := st.QueryAuditLogs(ctx, AuditLogFilter{Status: "issues"})
	if err != nil {
		t.Fatalf("issues filter: %v", err)
	}
	if issuesRes.Total != 2 {
		t.Fatalf("expected 2 failed/denied entries, got %d", issuesRes.Total)
	}

	// 4. Category + source filter
	catRes, err := st.QueryAuditLogs(ctx, AuditLogFilter{Category: "service", Source: "api_token"})
	if err != nil {
		t.Fatalf("category+source filter: %v", err)
	}
	if catRes.Total != 1 || catRes.Items[0].ResourceID != "svc-1" {
		t.Fatalf("unexpected category+source result: %+v", catRes)
	}

	// 5. Action prefix filter
	prefixRes, err := st.QueryAuditLogs(ctx, AuditLogFilter{Action: "mcp."})
	if err != nil {
		t.Fatalf("action prefix filter: %v", err)
	}
	if prefixRes.Total != 1 {
		t.Fatalf("expected 1 mcp.* entry, got %d", prefixRes.Total)
	}

	// 6. Stats summary
	stats, err := st.GetAuditStats(ctx)
	if err != nil {
		t.Fatalf("get audit stats: %v", err)
	}
	if stats.Total != 4 || stats.Last24h != 3 || stats.Failed24h != 2 || stats.ActiveActors24h != 2 {
		t.Fatalf("unexpected audit stats: %+v", stats)
	}
	if stats.RetentionDays != DefaultAuditRetentionDays {
		t.Fatalf("expected default retention %d, got %d", DefaultAuditRetentionDays, stats.RetentionDays)
	}

	// 7. Prune: retention=0 keeps all; retention=90 deletes only the 120-day-old record
	deleted0, err := st.PruneOldAuditLogs(ctx, 0)
	if err != nil || deleted0 != 0 {
		t.Fatalf("expected 0 deleted when retention=0, got %d err=%v", deleted0, err)
	}
	deleted90, err := st.PruneOldAuditLogs(ctx, 90)
	if err != nil || deleted90 != 1 {
		t.Fatalf("expected 1 deleted when retention=90, got %d err=%v", deleted90, err)
	}
	afterPrune, err := st.QueryAuditLogs(ctx, AuditLogFilter{})
	if err != nil || afterPrune.Total != 3 {
		t.Fatalf("expected 3 remaining entries after prune, got %d err=%v", afterPrune.Total, err)
	}
}
