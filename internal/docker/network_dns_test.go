package docker

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/tinypass/tinypass/internal/store"
)

func TestEnsureOverlayNetwork_ReusesExistingFallbackOverlayNoSplitBrain(t *testing.T) {
	origInContainer := detectRunningInContainer
	t.Cleanup(func() { detectRunningInContainer = origInContainer })
	detectRunningInContainer = func() bool { return false }

	createdCount := 0
	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/"+apiVersion+"/networks":
			// Simulate historical state: tinypass-net is an empty legacy bridge while
			// existing Swarm services are already running on tinypass-net-overlay.
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": "bridge-id-1", "Name": "tinypass-net", "Driver": "bridge", "Scope": "local", "Attachable": false},
				{"Id": "overlay-id-2", "Name": "tinypass-net-overlay", "Driver": "overlay", "Scope": "swarm", "Attachable": true},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/"+apiVersion+"/networks/create":
			createdCount++
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "unexpected"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	netName, err := c.EnsureOverlayNetwork(context.Background(), "tinypass-net")
	if err != nil {
		t.Fatalf("EnsureOverlayNetwork failed: %v", err)
	}
	if netName != "tinypass-net-overlay" {
		t.Fatalf("expected existing tinypass-net-overlay to be reused (preventing split-brain), got %q", netName)
	}
	if createdCount != 0 {
		t.Fatalf("expected no duplicate overlay network creation, got %d create calls", createdCount)
	}
}

func TestEnsureOverlayNetwork_CleansEmptyBridgeAndResolvesAmbiguousTargetID(t *testing.T) {
	origInContainer := detectRunningInContainer
	t.Cleanup(func() { detectRunningInContainer = origInContainer })
	detectRunningInContainer = func() bool { return false }

	deletedID := ""
	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/"+apiVersion+"/networks":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": "bridge-stale-1", "Name": "tinypass-net", "Driver": "bridge", "Scope": "local", "Attachable": false},
				{"Id": "swarm-overlay-1", "Name": "tinypass-net", "Driver": "overlay", "Scope": "swarm", "Attachable": true},
				{"Id": "swarm-overlay-2", "Name": "tinypass-net-overlay", "Driver": "overlay", "Scope": "swarm", "Attachable": true},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/"+apiVersion+"/networks/bridge-stale-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "bridge-stale-1", "Containers": map[string]any{}})
		case r.Method == http.MethodDelete && r.URL.Path == "/"+apiVersion+"/networks/bridge-stale-1":
			deletedID = "bridge-stale-1"
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	netName, err := c.EnsureOverlayNetwork(context.Background(), "tinypass-net")
	if err != nil {
		t.Fatalf("EnsureOverlayNetwork failed: %v", err)
	}
	if netName != "tinypass-net" {
		t.Fatalf("expected tinypass-net, got %q", netName)
	}
	if deletedID != "bridge-stale-1" {
		t.Fatalf("expected stale empty bridge with conflicting name to be removed, deleted=%q", deletedID)
	}

	// When both a local bridge and swarm overlay share the same name, ResolveSwarmNetworkTarget must return the Swarm overlay ID.
	target := c.ResolveSwarmNetworkTarget(context.Background(), "tinypass-net")
	if target != "swarm-overlay-1" {
		t.Fatalf("expected unambiguous Swarm overlay ID swarm-overlay-1, got %q", target)
	}

	managed := c.ListManagedOverlayNetworks(context.Background(), "tinypass-net")
	if len(managed) != 2 || managed[0].Name != "tinypass-net" || managed[1].Name != "tinypass-net-overlay" {
		t.Fatalf("expected both managed overlays in order, got %+v", managed)
	}
}

func TestBuildComposeOverrideYAML_AttachesSharedOverlayNetworks(t *testing.T) {
	svc := &store.Service{
		ID:        "svc-id-12345678",
		ProjectID: "proj-1",
		Name:      "supercoding-app",
		ComposeYAML: `services:
  app:
    image: node:20-alpine
  worker:
    image: node:20-alpine
    networks:
      - custom_net
  metrics:
    image: prom/node-exporter
    network_mode: host
networks:
  custom_net: {}
`,
	}

	raw, ok := buildComposeOverrideYAML(svc, []string{"tinypass-net", "tinypass-net-overlay"})
	if !ok {
		t.Fatalf("expected override YAML to be generated")
	}

	var parsed struct {
		Services map[string]struct {
			Labels   map[string]string `yaml:"labels"`
			Networks any               `yaml:"networks"`
		} `yaml:"services"`
		Networks map[string]struct {
			External bool   `yaml:"external"`
			Name     string `yaml:"name"`
		} `yaml:"networks"`
	}
	if err := yaml.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal override YAML: %v\n%s", err, string(raw))
	}

	if parsed.Networks["tinypass_shared"].Name != "tinypass-net" || !parsed.Networks["tinypass_shared"].External {
		t.Fatalf("unexpected tinypass_shared network config: %+v", parsed.Networks["tinypass_shared"])
	}
	if parsed.Networks["tinypass_shared_2"].Name != "tinypass-net-overlay" || !parsed.Networks["tinypass_shared_2"].External {
		t.Fatalf("unexpected tinypass_shared_2 network config: %+v", parsed.Networks["tinypass_shared_2"])
	}

	// "app" had no networks key -> must keep "default" plus both shared overlays as mapping.
	appNets, ok := parsed.Services["app"].Networks.(map[string]any)
	if !ok {
		t.Fatalf("expected mapping networks for app, got %T (%v)", parsed.Services["app"].Networks, parsed.Services["app"].Networks)
	}
	if _, hasDefault := appNets["default"]; !hasDefault {
		t.Fatalf("expected app to retain default compose network: %+v", appNets)
	}
	if _, hasShared := appNets["tinypass_shared"]; !hasShared {
		t.Fatalf("expected app to attach tinypass_shared: %+v", appNets)
	}

	// "worker" had sequence networks -> must emit sequence to avoid Compose merge type conflict.
	workerNets, ok := parsed.Services["worker"].Networks.([]any)
	if !ok || len(workerNets) != 2 {
		t.Fatalf("expected sequence networks for worker, got %T (%v)", parsed.Services["worker"].Networks, parsed.Services["worker"].Networks)
	}

	// "metrics" uses network_mode: host -> must NOT attach networks.
	if parsed.Services["metrics"].Networks != nil {
		t.Fatalf("expected host-networked service to skip networks override, got %+v", parsed.Services["metrics"].Networks)
	}
}

func TestInternalDNSAliasesForService(t *testing.T) {
	svc := &store.Service{
		ID:   "019b1234567890w5n793qe",
		Name: "Super Coding Redis",
	}
	aliases := InternalDNSAliasesForService(svc)
	if !slices.Contains(aliases, "super-coding-redis") || !slices.Contains(aliases, "tp-super-coding-redis-w5n793qe") {
		t.Fatalf("unexpected internal DNS aliases: %v", aliases)
	}
}

func TestEnsureSwarmNodeAgentService_IncludesEdgeUpstreamsEnv(t *testing.T) {
	var createdPayload map[string]any
	var updateQuery string
	var storedLabels map[string]any
	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/"+apiVersion+"/services/"+DefaultSwarmNodeAgentServiceName:
			if createdPayload == nil {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ID":      "svc-agent-edge",
				"Version": map[string]any{"Index": 129},
				"Spec":    map[string]any{"Labels": storedLabels},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/"+apiVersion+"/services/create":
			_ = json.NewDecoder(r.Body).Decode(&createdPayload)
			storedLabels, _ = createdPayload["Labels"].(map[string]any)
			_ = json.NewEncoder(w).Encode(map[string]any{"ID": "svc-agent-edge"})
		case r.Method == http.MethodPost && r.URL.Path == "/"+apiVersion+"/services/svc-agent-edge/update":
			updateQuery = r.URL.RawQuery
			_ = json.NewDecoder(r.Body).Decode(&createdPayload)
			storedLabels, _ = createdPayload["Labels"].(map[string]any)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	})

	changed, err := c.EnsureSwarmNodeAgentService(context.Background(), SwarmNodeAgentSpec{
		Image:         "huayu8/tinypass:latest",
		ServerURL:     "https://panel.example.com",
		Token:         "tok",
		ClusterNodeID: "cluster-1",
		EdgeUpstreams: []string{"172.31.10.5", "3.106.114.51"},
		EdgeHTTPPort:  80,
		EdgeHTTPSPort: 443,
	})
	if err != nil || !changed {
		t.Fatalf("EnsureSwarmNodeAgentService failed: changed=%v err=%v", changed, err)
	}
	tt := createdPayload["TaskTemplate"].(map[string]any)
	cs := tt["ContainerSpec"].(map[string]any)
	rawEnv := cs["Env"].([]any)
	var envJoined []string
	for _, item := range rawEnv {
		envJoined = append(envJoined, item.(string))
	}
	joined := strings.Join(envJoined, "\n")
	if !strings.Contains(joined, "TINYPASS_EDGE_UPSTREAMS=172.31.10.5,3.106.114.51") {
		t.Fatalf("expected TINYPASS_EDGE_UPSTREAMS in agent env, got:\n%s", joined)
	}
	if !strings.Contains(joined, "TINYPASS_HTTP_ADDR=:80") || !strings.Contains(joined, "TINYPASS_HTTPS_ADDR=:443") {
		t.Fatalf("expected HTTP/HTTPS listen ports in agent env, got:\n%s", joined)
	}

	// Updating an existing freshly-created service must use registryAuthFrom=spec (never previous-spec)
	// and roll out automatically when TargetVersion changes (incrementing ForceUpdate).
	changed, err = c.EnsureSwarmNodeAgentService(context.Background(), SwarmNodeAgentSpec{
		Image:         "huayu8/tinypass:latest",
		TargetVersion: "0.5.1",
		ServerURL:     "https://panel.example.com",
		Token:         "tok",
		ClusterNodeID: "cluster-1",
		EdgeUpstreams: []string{"172.31.10.5", "3.106.114.51"},
		EdgeHTTPPort:  80,
		EdgeHTTPSPort: 443,
	})
	if err != nil || !changed {
		t.Fatalf("EnsureSwarmNodeAgentService version update failed: changed=%v err=%v", changed, err)
	}
	if !strings.Contains(updateQuery, "registryAuthFrom=spec") || strings.Contains(updateQuery, "previous-spec") {
		t.Fatalf("expected registryAuthFrom=spec on service update, got query=%q", updateQuery)
	}
	updatedTT := createdPayload["TaskTemplate"].(map[string]any)
	if f, _ := updatedTT["ForceUpdate"].(float64); f < 1 {
		t.Fatalf("expected ForceUpdate incremented on rollout, got %v", updatedTT["ForceUpdate"])
	}

	// Same TargetVersion with ForceUpdate=true must still trigger a rolling update.
	changed, err = c.EnsureSwarmNodeAgentService(context.Background(), SwarmNodeAgentSpec{
		Image:         "huayu8/tinypass:latest",
		TargetVersion: "0.5.1",
		ForceUpdate:   true,
		ServerURL:     "https://panel.example.com",
		Token:         "tok",
		ClusterNodeID: "cluster-1",
		EdgeUpstreams: []string{"172.31.10.5", "3.106.114.51"},
		EdgeHTTPPort:  80,
		EdgeHTTPSPort: 443,
	})
	if err != nil || !changed {
		t.Fatalf("expected ForceUpdate=true to trigger rollout, changed=%v err=%v", changed, err)
	}
}
