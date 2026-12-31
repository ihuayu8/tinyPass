package docker

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tinypass/tinypass/internal/store"
)

func TestStorageProofScopeFreshness(t *testing.T) {
	now := time.Now()
	req := StorageRequirement{ServiceID: "service", Version: 42, OwnerNode: "node", ManagerNode: "manager", ClusterID: "cluster", Volumes: []string{"volume"}}
	good := StorageProof{Requirement: req, VerifiedAt: now.Unix()}
	if err := validateStorageProof(&req, &good, now); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*StorageProof){
		func(p *StorageProof) { p.Requirement.OwnerNode = "other" },
		func(p *StorageProof) { p.Requirement.Version = 43 },
		func(p *StorageProof) { p.Requirement.Volumes = []string{"other"} },
		func(p *StorageProof) { p.VerifiedAt = now.Add(-11 * time.Minute).Unix() },
	} {
		proof := good
		change(&proof)
		if err := validateStorageProof(&req, &proof, now); err == nil {
			t.Fatal("accepted invalid proof")
		}
	}
}

func TestVerifyStorageRejectsWrongNodeAndMissingVolume(t *testing.T) {
	for _, tc := range []struct {
		name, node, volume string
		valid              bool
	}{
		{"otherNode", "wrong", "data", false}, {"missing", "owner", "", false}, {"present", "owner", "data", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/info") {
					_ = json.NewEncoder(w).Encode(map[string]any{"Swarm": map[string]string{"NodeID": tc.node}})
				} else if strings.HasSuffix(r.URL.Path, "/volumes/data") && tc.volume != "" {
					_ = json.NewEncoder(w).Encode(map[string]string{"Name": tc.volume})
				} else {
					w.WriteHeader(404)
				}
			})
			err := c.VerifyStorageRequirement(context.Background(), StorageRequirement{OwnerNode: "owner", Volumes: []string{"data"}})
			if (err == nil) != tc.valid {
				t.Fatalf("%v", err)
			}
		})
	}
}
func TestDeploymentVerificationRequiresExactSpec(t *testing.T) {
	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/services/") {
			_, _ = w.Write([]byte(`{"Spec":{"Mode":{"Replicated":{"Replicas":1}},"TaskTemplate":{"ContainerSpec":{"Labels":{"tinypass.deployment_id":"old"}}}}}`))
		} else {
			w.WriteHeader(404)
		}
	})
	e := NewExecutor(c, t.TempDir(), "net")
	if err := e.VerifyDeploymentReadiness(context.Background(), &store.Service{ID: "id", Name: "app", Replicas: 1}, "new"); err == nil {
		t.Fatal("accepted a different revision")
	}
}
