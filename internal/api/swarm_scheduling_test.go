package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

func TestServiceSwarmSchedulingAPIs(t *testing.T) {
	srv, st, _, localID, adminToken := setupNodeVisibilityServer(t, true)
	router := srv.Router()
	ctx := context.Background()

	// Seed cached Swarm cluster topology with 2 nodes + labels + secret join tokens (must NOT leak!)
	srv.cacheSwarmClusterInfo(localID, &docker.SwarmClusterInfo{
		LocalNodeState:   "active",
		ControlAvailable: true,
		ClusterID:        "cluster-xyz",
		NodeID:           "sw-mgr-1",
		WorkerToken:      "SWMTKN-1-SECRET-WORKER",
		ManagerToken:     "SWMTKN-1-SECRET-MANAGER",
		SwarmNodes: []docker.SwarmNodeInfo{
			{
				ID:           "sw-mgr-1",
				Hostname:     "mgr-hk",
				Role:         "manager",
				Availability: "active",
				State:        "ready",
				Addr:         "10.0.0.1",
				Labels:       map[string]string{"region": "hk", "tier": "core"},
				OS:           "linux",
				Arch:         "amd64",
				CPUCores:     4,
				MemBytes:     8 * 1024 * 1024 * 1024,
				IsSelf:       true,
				Leader:       true,
			},
			{
				ID:           "sw-wrk-2",
				Hostname:     "wrk-sg",
				Role:         "worker",
				Availability: "active",
				State:        "ready",
				Addr:         "10.0.0.2",
				Labels:       map[string]string{"region": "sg", "gpu": "true"},
				OS:           "linux",
				Arch:         "arm64",
				CPUCores:     8,
				MemBytes:     16 * 1024 * 1024 * 1024,
			},
		},
	})

	proj := &store.Project{Name: "sched-proj", Slug: "sched-proj"}
	env, err := st.CreateProject(ctx, proj)
	if err != nil {
		t.Fatal(err)
	}
	svc := &store.Service{
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		NodeID:        localID,
		Name:          "worker-api",
		Type:          "app",
		SourceType:    "image",
		Image:         "nginx:alpine",
		Replicas:      2,
	}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatal(err)
	}

	doReq := func(token, method, path string, body any) *httptest.ResponseRecorder {
		var rdr *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = bytes.NewReader(raw)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rdr)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. GET /api/v1/services/{id}/swarm-nodes returns nodes & labels without exposing join tokens
	rec := doReq(adminToken, http.MethodGet, "/api/v1/services/"+svc.ID+"/swarm-nodes", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET swarm-nodes failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "SWMTKN-") {
		t.Fatalf("swarm-nodes endpoint leaked join tokens: %s", rec.Body.String())
	}
	var swCtx ServiceSwarmContext
	if err := json.Unmarshal(rec.Body.Bytes(), &swCtx); err != nil {
		t.Fatal(err)
	}
	if !swCtx.SwarmActive || len(swCtx.Nodes) != 2 || len(swCtx.LabelKeys) != 3 {
		t.Fatalf("unexpected ServiceSwarmContext: %+v", swCtx)
	}

	// 2. Non-admin project member can inspect service swarm-nodes; outsider gets 403
	devUser := &store.User{Email: "dev@example.com", Name: "Dev", GlobalRole: "member", PasswordHash: "x"}
	if err := st.CreateUser(ctx, devUser); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertProjectMember(ctx, proj.ID, devUser.ID, "developer"); err != nil {
		t.Fatal(err)
	}
	devTok := "tp_devtoken1234567890abcdef12345"
	if err := st.CreateAPIToken(ctx, &store.APIToken{
		UserID:    devUser.ID,
		Name:      "dev",
		Prefix:    devTok[:10],
		TokenHash: crypto.HashToken(devTok),
	}); err != nil {
		t.Fatal(err)
	}
	if r2 := doReq(devTok, http.MethodGet, "/api/v1/services/"+svc.ID+"/swarm-nodes", nil); r2.Code != http.StatusOK {
		t.Fatalf("expected project developer to read swarm-nodes, got %d %s", r2.Code, r2.Body.String())
	}

	outsider := &store.User{Email: "out@example.com", Name: "Out", GlobalRole: "member", PasswordHash: "x"}
	if err := st.CreateUser(ctx, outsider); err != nil {
		t.Fatal(err)
	}
	outTok := "tp_outtoken1234567890abcdef12345"
	if err := st.CreateAPIToken(ctx, &store.APIToken{
		UserID:    outsider.ID,
		Name:      "out",
		Prefix:    outTok[:10],
		TokenHash: crypto.HashToken(outTok),
	}); err != nil {
		t.Fatal(err)
	}
	if r3 := doReq(outTok, http.MethodGet, "/api/v1/services/"+svc.ID+"/swarm-nodes", nil); r3.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for outsider, got %d", r3.Code)
	}

	// 3. PATCH /api/v1/services/{id} persists full swarm_config
	upd := doReq(devTok, http.MethodPatch, "/api/v1/services/"+svc.ID, map[string]any{
		"swarm_config": map[string]any{
			"mode":                  "replicated",
			"constraints":           []string{"node.id == sw-wrk-2", "node.labels.region == sg"},
			"preferences":           []map[string]string{{"spread": "node.labels.region"}},
			"max_replicas_per_node": 1,
			"update_parallelism":    2,
			"update_delay_sec":      4,
			"update_failure_action": "pause",
			"stop_grace_period_sec": 20,
			"endpoint_mode":         "dnsrr",
		},
	})
	if upd.Code != http.StatusOK {
		t.Fatalf("PATCH swarm_config failed: %d %s", upd.Code, upd.Body.String())
	}
	var updatedSvc store.Service
	_ = json.Unmarshal(upd.Body.Bytes(), &updatedSvc)
	if len(updatedSvc.SwarmConfig.Constraints) != 2 || updatedSvc.SwarmConfig.MaxReplicasPerNode != 1 || updatedSvc.SwarmConfig.EndpointMode != "dnsrr" {
		t.Fatalf("unexpected updated swarm_config: %+v", updatedSvc.SwarmConfig)
	}

	// 4. Reject invalid constraint syntax and dnsrr + published ports
	badConstraint := doReq(devTok, http.MethodPatch, "/api/v1/services/"+svc.ID, map[string]any{
		"swarm_config": map[string]any{
			"constraints": []string{"invalid_expr"},
		},
	})
	if badConstraint.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid constraint, got %d %s", badConstraint.Code, badConstraint.Body.String())
	}
	badDNSRR := doReq(devTok, http.MethodPatch, "/api/v1/services/"+svc.ID, map[string]any{
		"ports": []map[string]any{{"host_port": 8080, "container_port": 80, "protocol": "tcp"}},
		"swarm_config": map[string]any{
			"endpoint_mode": "dnsrr",
		},
	})
	if badDNSRR.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for dnsrr with published ports, got %d %s", badDNSRR.Code, badDNSRR.Body.String())
	}

	// 5. Switching to global mode succeeds on stateless service and blocks manual scaling
	toGlobal := doReq(devTok, http.MethodPatch, "/api/v1/services/"+svc.ID, map[string]any{
		"swarm_config": map[string]any{
			"mode": "global",
		},
	})
	if toGlobal.Code != http.StatusOK {
		t.Fatalf("expected global mode update OK, got %d %s", toGlobal.Code, toGlobal.Body.String())
	}
	scaleGlobal := doReq(devTok, http.MethodPost, "/api/v1/services/"+svc.ID+"/scale", map[string]any{"replicas": 3})
	if scaleGlobal.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when scaling global service, got %d %s", scaleGlobal.Code, scaleGlobal.Body.String())
	}
}
