package store

import (
	"context"
	"testing"

	"github.com/tinypass/tinypass/internal/crypto"
)

func intPtr(v int) *int { return &v }

func TestSwarmConfigNormalizeAndValidate(t *testing.T) {
	cfg := SwarmConfig{
		Mode: "Replicated",
		Constraints: []string{
			" node.role==WORKER ",
			"node.role == worker",
			"node.labels.region == hk",
			"node.hostname != old-box",
		},
		Preferences: []SwarmPlacementPreference{
			{Spread: " node.labels.zone "},
			{Spread: "node.labels.zone"},
			{Spread: "engine.labels.rack"},
		},
		MaxReplicasPerNode:      1,
		UpdateParallelism:       intPtr(2),
		UpdateDelaySec:          intPtr(5),
		UpdateFailureAction:     "PAUSE",
		UpdateMonitorSec:        15,
		UpdateMaxFailureRatio:   0.25,
		RollbackParallelism:     intPtr(0),
		RollbackDelaySec:        intPtr(1),
		RollbackFailureAction:   "continue",
		RollbackMonitorSec:      10,
		RollbackMaxFailureRatio: 0.1,
		RollbackOrder:           "start-first",
		RestartDelaySec:         5,
		RestartMaxAttempts:      3,
		RestartWindowSec:        60,
		StopGracePeriodSec:      30,
		EndpointMode:            "dnsrr",
		Hostname:                "{{.Service.Name}}-{{.Task.Slot}}",
	}

	if err := cfg.NormalizeAndValidate(false, false); err != nil {
		t.Fatalf("expected valid SwarmConfig, got error: %v", err)
	}
	if cfg.Mode != "replicated" {
		t.Fatalf("expected mode replicated, got %q", cfg.Mode)
	}
	if len(cfg.Constraints) != 3 || cfg.Constraints[0] != "node.role == worker" {
		t.Fatalf("unexpected normalized constraints: %#v", cfg.Constraints)
	}
	if len(cfg.Preferences) != 2 || cfg.Preferences[0].Spread != "node.labels.zone" {
		t.Fatalf("unexpected normalized preferences: %#v", cfg.Preferences)
	}
	if cfg.UpdateFailureAction != "pause" {
		t.Fatalf("expected normalized update_failure_action pause, got %q", cfg.UpdateFailureAction)
	}

	badCases := []struct {
		name       string
		cfg        SwarmConfig
		isStateful bool
		hasPorts   bool
	}{
		{"invalid mode", SwarmConfig{Mode: "daemonset"}, false, false},
		{"global on stateful", SwarmConfig{Mode: "global"}, true, false},
		{"constraint missing op", SwarmConfig{Constraints: []string{"node.role worker"}}, false, false},
		{"constraint bad field", SwarmConfig{Constraints: []string{"foo.bar == baz"}}, false, false},
		{"constraint bad role", SwarmConfig{Constraints: []string{"node.role == admin"}}, false, false},
		{"bad spread prefix", SwarmConfig{Preferences: []SwarmPlacementPreference{{Spread: "zone"}}}, false, false},
		{"negative max replicas", SwarmConfig{MaxReplicasPerNode: -1}, false, false},
		{"ratio > 1", SwarmConfig{UpdateMaxFailureRatio: 1.5}, false, false},
		{"dnsrr with ports", SwarmConfig{EndpointMode: "dnsrr"}, false, true},
		{"hostname whitespace", SwarmConfig{Hostname: "bad host"}, false, false},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			cp := tc.cfg
			if err := cp.NormalizeAndValidate(tc.isStateful, tc.hasPorts); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestServiceSwarmConfigPersistence(t *testing.T) {
	ctx := context.Background()
	cipher, err := crypto.NewCipher("test-master-secret-key-32-chars-ok")
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open("", t.TempDir(), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	node := &Node{Name: "mgr", Mode: "local", HostIP: "127.0.0.1", Status: "online", DockerAvailable: true}
	if err := st.CreateNode(ctx, node); err != nil {
		t.Fatal(err)
	}
	proj := &Project{Name: "demo", Slug: "demo"}
	env, err := st.CreateProject(ctx, proj)
	if err != nil {
		t.Fatal(err)
	}

	svc := &Service{
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		NodeID:        node.ID,
		Name:          "api",
		Type:          "app",
		SourceType:    "image",
		Image:         "nginx:alpine",
		Replicas:      2,
		SwarmConfig: SwarmConfig{
			Mode:               "replicated",
			Constraints:        []string{"node.id == worker-abc", "node.labels.tier == edge"},
			Preferences:        []SwarmPlacementPreference{{Spread: "node.labels.zone"}},
			MaxReplicasPerNode: 1,
			UpdateParallelism:  intPtr(2),
			UpdateDelaySec:     intPtr(0),
			StopGracePeriodSec: 25,
		},
	}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatal(err)
	}

	loaded, err := st.GetServiceByID(ctx, svc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.SwarmConfig.Constraints) != 2 || loaded.SwarmConfig.Constraints[0] != "node.id == worker-abc" {
		t.Fatalf("unexpected loaded constraints: %#v", loaded.SwarmConfig.Constraints)
	}
	if loaded.SwarmConfig.MaxReplicasPerNode != 1 || loaded.SwarmConfig.StopGracePeriodSec != 25 {
		t.Fatalf("unexpected loaded SwarmConfig: %#v", loaded.SwarmConfig)
	}
	if loaded.SwarmConfig.UpdateDelaySec == nil || *loaded.SwarmConfig.UpdateDelaySec != 0 {
		t.Fatalf("expected explicit 0 update_delay_sec preserved, got %#v", loaded.SwarmConfig.UpdateDelaySec)
	}

	loaded.SwarmConfig.Mode = "global"
	loaded.SwarmConfig.MaxReplicasPerNode = 0
	if err := st.UpdateService(ctx, loaded); err != nil {
		t.Fatal(err)
	}
	updated, err := st.GetServiceByID(ctx, svc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.SwarmConfig.Mode != "global" {
		t.Fatalf("expected global mode after update, got %q", updated.SwarmConfig.Mode)
	}
}
