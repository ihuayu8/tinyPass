package store

import (
	"context"
	"testing"
	"time"

	"github.com/tinypass/tinypass/internal/crypto"
)

func TestStoreSQLiteLifecycleAndRebind(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.NewCipher("test-master-secret-key-32-chars-ok")
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	st, err := Open("", dir, cipher)
	if err != nil {
		t.Fatalf("open sqlite store: %v", err)
	}
	defer st.Close()

	if st.Dialect() != DialectSQLite {
		t.Fatalf("expected sqlite dialect, got %s", st.Dialect())
	}

	// Verify PostgreSQL placeholder rebinding helper
	pgProbe := &Store{dialect: DialectPostgres}
	got := pgProbe.rebind("SELECT * FROM users WHERE email = ? AND disabled = ?")
	want := "SELECT * FROM users WHERE email = $1 AND disabled = $2"
	if got != want {
		t.Fatalf("rebind mismatch: got %q, want %q", got, want)
	}

	ctx := context.Background()

	// Users & Argon2id
	hash, err := crypto.HashPassword("supersecret123")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	if !crypto.VerifyPassword("supersecret123", hash) {
		t.Fatalf("password verification failed")
	}
	u := &User{Email: "owner@tinypass.dev", Name: "Owner", PasswordHash: hash, GlobalRole: "owner"}
	if err := st.CreateUser(ctx, u); err != nil {
		t.Fatalf("create user: %v", err)
	}

	// Local node
	node, err := st.EnsureLocalNode(ctx, "ctrl-01", "0.1.0", NodeSystemInfo{OS: "linux", CPUCores: 4}, true)
	if err != nil {
		t.Fatalf("ensure local node: %v", err)
	}

	// Project & Service with encrypted secrets
	proj := &Project{Name: "Demo", Slug: "demo-1", CreatedBy: u.ID}
	env, err := st.CreateProject(ctx, proj)
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	svc := &Service{
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		NodeID:        node.ID,
		Name:          "api",
		Type:          "app",
		SourceType:    "image",
		Image:         "nginx:alpine",
		EnvVars:       "DB_PASS=secret_value_123",
		GitToken:      "ghp_secret_token",
	}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatalf("create service: %v", err)
	}

	fetched, err := st.GetServiceByID(ctx, svc.ID)
	if err != nil {
		t.Fatalf("get service: %v", err)
	}
	if fetched.EnvVars != "DB_PASS=secret_value_123" || fetched.GitToken != "ghp_secret_token" {
		t.Fatalf("secret decryption mismatch: env=%q token=%q", fetched.EnvVars, fetched.GitToken)
	}

	// 3-Tier Metrics persistence & queries
	now := time.Now().Unix()
	if err := st.InsertHostMetric(ctx, HostMetric{NodeID: node.ID, Timestamp: now, Granularity: "1m", CPUPct: 42.5, MemPct: 55.2}); err != nil {
		t.Fatalf("insert host metric: %v", err)
	}
	hms, err := st.QueryHostMetrics(ctx, node.ID, "1m", now-60, now+60)
	if err != nil || len(hms) != 1 || hms[0].CPUPct != 42.5 {
		t.Fatalf("query host metrics failed: err=%v len=%d", err, len(hms))
	}

	dom := &Domain{ServiceID: svc.ID, NodeID: node.ID, Host: "api.example.com", TargetPort: 8080, HTTPSEnabled: true}
	if err := st.CreateDomain(ctx, dom); err != nil {
		t.Fatalf("create domain: %v", err)
	}
	if err := st.InsertAppMetric(ctx, AppMetric{
		ServiceID: svc.ID, DomainID: dom.ID, NodeID: node.ID, Host: dom.Host,
		Timestamp: now, Granularity: "1m", ReqCount: 120, RPS: 2.0, Status2xx: 118, Status5xx: 2, LatencyP95Ms: 45.2,
	}); err != nil {
		t.Fatalf("insert app metric: %v", err)
	}
	ams, err := st.QueryAppMetrics(ctx, svc.ID, "1m", now-60, now+60)
	if err != nil || len(ams) != 1 || ams[0].Status5xx != 2 {
		t.Fatalf("query app metrics failed: err=%v len=%d", err, len(ams))
	}

	// Phase 2: Private Registry encryption + Webhook lookup + Rollup
	reg := &Registry{Name: "GHCR", ServerURL: "ghcr.io", Username: "bot", Password: "ghp_registry_secret", CreatedBy: u.ID}
	if err := st.CreateRegistry(ctx, reg); err != nil {
		t.Fatalf("create registry: %v", err)
	}
	fetchedReg, err := st.GetRegistryByID(ctx, reg.ID)
	if err != nil || fetchedReg.Password != "ghp_registry_secret" {
		t.Fatalf("registry decrypt mismatch: err=%v pass=%q", err, fetchedReg.Password)
	}
	byWebhook, err := st.GetServiceByWebhookToken(ctx, fetched.WebhookToken)
	if err != nil || byWebhook.ID != svc.ID {
		t.Fatalf("webhook lookup failed: err=%v", err)
	}
	st.RollupMetrics(ctx, "1m", "5m", 300, 600)
	rolled, err := st.QueryHostMetrics(ctx, node.ID, "5m", now-600, now+600)
	if err != nil || len(rolled) != 1 {
		t.Fatalf("expected 1 rolled-up 5m host metric, got %d (err=%v)", len(rolled), err)
	}
}

func TestFilterVisibleNodesHidesUnavailableLocalControlPlane(t *testing.T) {
	nodes := []Node{
		{ID: "local-1", Name: "fly-control-plane", Mode: "local", DockerAvailable: false},
		{ID: "remote-1", Name: "vps-1", Mode: "remote", DockerAvailable: true},
		{ID: "remote-2", Name: "vps-2", Mode: "remote", DockerAvailable: false},
	}

	visible := FilterVisibleNodes(nodes)
	if len(visible) != 2 {
		t.Fatalf("expected 2 visible remote nodes, got %d: %+v", len(visible), visible)
	}
	if visible[0].ID != "remote-1" || visible[1].ID != "remote-2" {
		t.Fatalf("unexpected visible nodes: %+v", visible)
	}

	// When local node has Docker available, it remains visible.
	nodes[0].DockerAvailable = true
	visibleWithDocker := FilterVisibleNodes(nodes)
	if len(visibleWithDocker) != 3 || visibleWithDocker[0].ID != "local-1" {
		t.Fatalf("expected local node visible when docker is available, got %+v", visibleWithDocker)
	}
}
