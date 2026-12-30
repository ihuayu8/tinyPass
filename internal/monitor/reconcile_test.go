package monitor

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/store"
)

func TestReconcileServiceStatusesHealsErrorServiceFromSwarmMemberTelemetry(t *testing.T) {
	ctx := context.Background()
	cipher, err := crypto.NewCipher("test-secret-key-32-chars-minimum!!")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open("", t.TempDir(), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	owner := &store.User{Email: "admin@test.local", Name: "Admin", PasswordHash: "x", GlobalRole: "owner"}
	if err := st.CreateUser(ctx, owner); err != nil {
		t.Fatal(err)
	}
	node, err := st.EnsureLocalNode(ctx, "cluster-a", "0.5.0", store.NodeSystemInfo{Hostname: "mgr-1"}, true)
	if err != nil {
		t.Fatal(err)
	}
	proj := &store.Project{Name: "web", Slug: "web-1", CreatedBy: owner.ID}
	env, err := st.CreateProject(ctx, proj)
	if err != nil {
		t.Fatal(err)
	}

	errSvc := &store.Service{
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		NodeID:        node.ID,
		Name:          "scode-landing",
		Type:          "app",
		SourceType:    "image",
		Image:         "docker.cnb.cool/org/scode-landing:latest",
	}
	if err := st.CreateService(ctx, errSvc); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateServiceRuntime(ctx, errSvc.ID, "error", "swarm-svc-1", "dep-1"); err != nil {
		t.Fatal(err)
	}

	deployingSvc := &store.Service{
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		NodeID:        node.ID,
		Name:          "in-flight-svc",
		Type:          "app",
		SourceType:    "image",
		Image:         "nginx:alpine",
	}
	if err := st.CreateService(ctx, deployingSvc); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateServiceRuntime(ctx, deployingSvc.ID, "deploying", "", "dep-2"); err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mon := NewService(st, node.ID, nil, nil, "0.5.0", logger)

	var healedNodes []string
	mon.SetServiceHealedHook(func(_ context.Context, nodeID string) {
		healedNodes = append(healedNodes, nodeID)
	})

	// Simulate telemetry reported by a Swarm worker member agent running containers for both services.
	workerMemberKey := hub.SwarmMemberKey(node.ID, "swarm-worker-2")
	mon.IngestNodeBatch(workerMemberKey, hub.MetricsBatchPayload{
		Containers: []store.ContainerMetric{
			{
				ContainerID:   "cont-running-1",
				ContainerName: "tp-scode-landing-" + errSvc.ID[len(errSvc.ID)-8:] + ".1.xyz",
				ServiceID:     errSvc.ID,
				Status:        "running",
			},
			{
				ContainerID:   "cont-running-2",
				ContainerName: "tp-in-flight-svc-" + deployingSvc.ID[len(deployingSvc.ID)-8:] + ".1.abc",
				ServiceID:     deployingSvc.ID,
				Status:        "running",
			},
		},
	})

	healed := mon.ReconcileServiceStatuses(ctx)
	if healed != 1 {
		t.Fatalf("expected 1 healed service, got %d", healed)
	}

	gotErrSvc, err := st.GetServiceByID(ctx, errSvc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotErrSvc.Status != "running" {
		t.Fatalf("expected error service to heal to running, got %q", gotErrSvc.Status)
	}

	gotDeployingSvc, err := st.GetServiceByID(ctx, deployingSvc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotDeployingSvc.Status != "deploying" {
		t.Fatalf("expected deploying service to stay deploying, got %q", gotDeployingSvc.Status)
	}

	if len(healedNodes) != 1 || healedNodes[0] != node.ID {
		t.Fatalf("expected route sync hook for node %q, got %v", node.ID, healedNodes)
	}
}
