package docker

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tinypass/tinypass/internal/store"
)

func TestReleaseReadinessCountsNewSlots(t *testing.T) {
	oldTimeout, oldPoll := swarmTaskReadyTimeout, swarmTaskPollInterval
	swarmTaskReadyTimeout = 100 * time.Millisecond
	swarmTaskPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { swarmTaskReadyTimeout, swarmTaskPollInterval = oldTimeout, oldPoll })
	task := func(id, dep string, slot int) map[string]any {
		return map[string]any{
			"ID": id, "Slot": slot, "DesiredState": "running", "Spec": map[string]any{"ContainerSpec": map[string]any{"Labels": map[string]string{"tinypass.deployment_id": dep}}},
			"Status": map[string]any{"State": "running", "ContainerStatus": map[string]string{"ContainerID": id}},
		}
	}
	for _, tc := range []struct {
		name    string
		tasks   []map[string]any
		update  string
		success bool
	}{
		{"only-one", []map[string]any{task("n1", "new", 1)}, "", false},
		{"old-and-unlabelled", []map[string]any{task("n1", "new", 1), task("old2", "old", 2), task("unknown", "", 3)}, "", false},
		{"duplicate-slot", []map[string]any{task("n1", "new", 1), task("n2", "new", 1), task("n3", "new", 2)}, "", false},
		{"rollback", []map[string]any{task("n1", "new", 1), task("n2", "new", 2), task("n3", "new", 3)}, "rollback_completed", false},
		{"all-three", []map[string]any{task("n1", "new", 1), task("n2", "new", 2), task("n3", "new", 3)}, "completed", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/tasks"):
					_ = json.NewEncoder(w).Encode(tc.tasks)
				case strings.Contains(r.URL.Path, "/services/"):
					_ = json.NewEncoder(w).Encode(map[string]any{"UpdateStatus": map[string]string{"State": tc.update}})
				default:
					w.WriteHeader(404)
				}
			})
			e := NewExecutor(c, t.TempDir(), "network")
			_, err := e.waitForSwarmTaskReady(context.Background(), &store.Service{Replicas: 3}, "svc", "network", "new", func(string) {})
			if (err == nil) != tc.success {
				t.Fatalf("success=%v; err=%v", tc.success, err)
			}
		})
	}
}

func TestExplicitHealthRequires2xx(t *testing.T) {
	oldTimeout, oldPoll := swarmTaskReadyTimeout, swarmTaskPollInterval
	swarmTaskReadyTimeout = 120 * time.Millisecond
	swarmTaskPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { swarmTaskReadyTimeout, swarmTaskPollInterval = oldTimeout, oldPoll })
	for _, status := range []int{200, 404, 302} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
			defer probe.Close()
			port := probe.Listener.Addr().(*net.TCPAddr).Port
			c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/tasks") {
					_, _ = w.Write([]byte(`[{"ID":"a","Slot":1,"Spec":{"ContainerSpec":{"Labels":{"tinypass.deployment_id":"d"}}},"DesiredState":"running","Status":{"State":"running","ContainerStatus":{"ContainerID":"abc"}},"NetworksAttachments":[{"Network":{"ID":"net","Spec":{"Name":"network"}},"Addresses":["127.0.0.1/24"]}]}]`))
				} else {
					w.WriteHeader(404)
				}
			})
			e := NewExecutor(c, t.TempDir(), "network")
			_, err := e.waitForSwarmTaskReady(context.Background(), &store.Service{Replicas: 1, HealthcheckPort: port, HealthcheckPath: "/health"}, "service", "network", "d", func(string) {})
			if (err == nil) != (status == 200) {
				t.Fatalf("status %d, err %v", status, err)
			}
		})
	}
}

func TestDeployedComposeManifestKeepsAppliedPath(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "sub")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"custom.yaml", "docker-compose.tinypass.yml"} {
		if err := os.WriteFile(filepath.Join(nested, f), []byte("services: {}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".tinypass-deployed.json"), []byte(`{"Path":"sub/custom.yaml","Override":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	f, over, err := deployedComposeFiles(root, &store.Service{ComposePath: "new.yaml", SourceType: "git_compose"})
	if err != nil || f != filepath.Join(nested, "custom.yaml") || over != filepath.Join(nested, "docker-compose.tinypass.yml") {
		t.Fatalf("%s %s %v", f, over, err)
	}
	if _, err := composePathWithinStack(root, "../outside.yaml"); err == nil {
		t.Fatal("accepted escape")
	}
}

func TestPublicBuildArgs(t *testing.T) {
	args, err := publicBuildArgs("VERSION=1\nMODE=release")
	if err != nil || len(args) != 2 {
		t.Fatalf("%v %v", args, err)
	}
	for _, raw := range []string{"TOKEN=redacted", "PASSWORD=redacted", "ARG=${{secret.API_KEY}}"} {
		if _, err := publicBuildArgs(raw); err == nil {
			t.Fatal("secret accepted")
		}
	}
}
func TestStatefulPlacementPayload(t *testing.T) {
	p := buildSwarmServicePayload(SwarmDeploySpec{Name: "stateful", PlacementNode: "node-123", Replicas: 1, UpdateOrder: "stop-first"})
	tt := p["TaskTemplate"].(map[string]any)
	placement := tt["Placement"].(map[string]any)["Constraints"].([]string)
	if len(placement) != 1 || placement[0] != "node.id==node-123" {
		t.Fatalf("%v", placement)
	}
}
func TestComposeWritableBindMoveRejected(t *testing.T) {
	var old, next composeResolved
	if err := json.Unmarshal([]byte(`{"services":{"db":{"volumes":[{"type":"bind","source":"/old/data","target":"/var/lib/db"}]}}}`), &old); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"services":{"db":{"volumes":[{"type":"bind","source":"/new/data","target":"/var/lib/db"}]}}}`), &next); err != nil {
		t.Fatal(err)
	}
	if err := verifyComposeWritableBinds(old, next); err == nil {
		t.Fatal("accepted moved data")
	}
	if err := verifyComposeWritableBinds(old, old); err != nil {
		t.Fatal(err)
	}
}
func TestRegistryDigestOnlySameRepository(t *testing.T) {
	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"RepoDigests":["registry.example/other@sha256:bad","nginx@sha256:good"]}`))
	})
	if got := c.repositoryDigest(context.Background(), "docker.io/library/nginx:latest"); got != "nginx@sha256:good" {
		t.Fatalf("got %s", got)
	}
	if got := c.repositoryDigest(context.Background(), "registry.example/missing:latest"); got != "" {
		t.Fatalf("unexpected digest %s", got)
	}
}
func TestHealthcheckStatusMatcher(t *testing.T) {
	check, err := healthcheckStatusMatcher("200-299,302")
	if err != nil || !check(204) || !check(302) || check(404) {
		t.Fatalf("bad matcher %v", err)
	}
	if _, err := healthcheckStatusMatcher("500-200"); err == nil {
		t.Fatal("accepted invalid range")
	}
}
func TestIsolatedCloneDoesNotPublishSharedAlias(t *testing.T) {
	svc := &store.Service{ID: "clone-id", Name: "db", CustomLabels: map[string]string{"tinypass.isolated_clone": "true", "tinypass.stack_alias": "prod-db"}}
	aliases := InternalDNSAliasesForService(svc)
	if len(aliases) != 1 || aliases[0] != ContainerNameForService(svc) {
		t.Fatalf("unsafe aliases: %v", aliases)
	}
}
