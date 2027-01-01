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

func TestResolveUnlabelledStatefulNodeFallbacks(t *testing.T) {
	twoNodes := []map[string]any{
		{"ID": "mgr-1", "Spec": map[string]any{"Role": "manager", "Availability": "active"}, "Description": map[string]any{"Hostname": "m1"}, "Status": map[string]any{"State": "ready"}},
		{"ID": "wrk-2", "Spec": map[string]any{"Role": "worker", "Availability": "active"}, "Description": map[string]any{"Hostname": "w2"}, "Status": map[string]any{"State": "ready"}},
	}
	oneNode := twoNodes[:1]

	t.Run("multi-node-zero-tasks-unconstrained-fails-closed", func(t *testing.T) {
		c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.Contains(r.URL.Path, "/services/"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ID":   "svc-1",
					"Spec": map[string]any{"TaskTemplate": map[string]any{"ContainerSpec": map[string]any{"Mounts": []map[string]any{{"Type": "volume", "Source": "data"}}}}},
				})
			case strings.HasSuffix(r.URL.Path, "/tasks"):
				_, _ = w.Write([]byte(`[]`))
			case strings.HasSuffix(r.URL.Path, "/nodes"):
				_ = json.NewEncoder(w).Encode(twoNodes)
			default:
				w.WriteHeader(404)
			}
		})
		if _, err := c.resolveStatefulNode(context.Background(), "tp-app", true); err == nil || !strings.Contains(err.Error(), "cannot determine original local volume node") {
			t.Fatalf("expected fail-closed error, got %v", err)
		}
	})

	t.Run("multi-node-two-observed-nodes-fails-closed", func(t *testing.T) {
		c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.Contains(r.URL.Path, "/services/"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ID": "svc-1",
					"Spec": map[string]any{
						"TaskTemplate": map[string]any{
							"Placement":     map[string]any{"Constraints": []string{"node.id==wrk-2"}},
							"ContainerSpec": map[string]any{"Mounts": []map[string]any{{"Type": "volume", "Source": "data"}}},
						},
					},
				})
			case strings.HasSuffix(r.URL.Path, "/tasks"):
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"ID": "t1", "NodeID": "mgr-1", "Status": map[string]any{"ContainerStatus": map[string]string{"ContainerID": "c1"}}},
					{"ID": "t2", "NodeID": "wrk-2", "Status": map[string]any{"ContainerStatus": map[string]string{"ContainerID": "c2"}}},
				})
			case strings.HasSuffix(r.URL.Path, "/nodes"):
				_ = json.NewEncoder(w).Encode(twoNodes)
			default:
				w.WriteHeader(404)
			}
		})
		if _, err := c.resolveStatefulNode(context.Background(), "tp-app", true); err == nil || !strings.Contains(err.Error(), "cannot determine original local volume node") {
			t.Fatalf("expected fail-closed error on multi-node history, got %v", err)
		}
	})

	t.Run("multi-node-zero-tasks-explicit-node-id-constraint-succeeds", func(t *testing.T) {
		c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.Contains(r.URL.Path, "/services/"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ID": "svc-1",
					"Spec": map[string]any{
						"TaskTemplate": map[string]any{
							"Placement":     map[string]any{"Constraints": []string{"node.id == wrk-2"}},
							"ContainerSpec": map[string]any{"Mounts": []map[string]any{{"Type": "volume", "Source": "data"}}},
						},
					},
				})
			case strings.HasSuffix(r.URL.Path, "/tasks"):
				_, _ = w.Write([]byte(`[]`))
			case strings.HasSuffix(r.URL.Path, "/nodes"):
				_ = json.NewEncoder(w).Encode(twoNodes)
			default:
				w.WriteHeader(404)
			}
		})
		owner, err := c.resolveStatefulNode(context.Background(), "tp-app", true)
		if err != nil || owner != "wrk-2" {
			t.Fatalf("expected wrk-2, got owner=%q err=%v", owner, err)
		}
	})

	t.Run("single-node-zero-tasks-succeeds", func(t *testing.T) {
		c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.Contains(r.URL.Path, "/services/"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ID":   "svc-1",
					"Spec": map[string]any{"TaskTemplate": map[string]any{"ContainerSpec": map[string]any{"Mounts": []map[string]any{{"Type": "volume", "Source": "data"}}}}},
				})
			case strings.HasSuffix(r.URL.Path, "/tasks"):
				_, _ = w.Write([]byte(`[]`))
			case strings.HasSuffix(r.URL.Path, "/nodes"):
				_ = json.NewEncoder(w).Encode(oneNode)
			default:
				w.WriteHeader(404)
			}
		})
		owner, err := c.resolveStatefulNode(context.Background(), "tp-app", true)
		if err != nil || owner != "mgr-1" {
			t.Fatalf("expected mgr-1 on single-node cluster, got owner=%q err=%v", owner, err)
		}
	})
}

func TestInspectStatefulStorageStatusAndPin(t *testing.T) {
	nodes := []map[string]any{
		{"ID": "mgr-1", "Spec": map[string]any{"Role": "manager", "Availability": "active", "Labels": map[string]string{"zone": "a"}}, "Description": map[string]any{"Hostname": "m1"}, "Status": map[string]any{"State": "ready"}},
		{"ID": "wrk-2", "Spec": map[string]any{"Role": "worker", "Availability": "active", "Labels": map[string]string{"zone": "b"}}, "Description": map[string]any{"Hostname": "w2"}, "Status": map[string]any{"State": "ready"}},
	}

	t.Run("inspect-ambiguous-stopped-service", func(t *testing.T) {
		c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/info"):
				_ = json.NewEncoder(w).Encode(map[string]any{"Swarm": map[string]any{"NodeID": "mgr-1", "Cluster": map[string]string{"ID": "cls-1"}}})
			case strings.Contains(r.URL.Path, "/services/"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ID":      "svc-1",
					"Version": map[string]any{"Index": 12},
					"Spec": map[string]any{
						"Mode": map[string]any{"Replicated": map[string]any{"Replicas": 0}},
						"TaskTemplate": map[string]any{
							"ContainerSpec": map[string]any{
								"Mounts": []map[string]any{{"Type": "volume", "Source": "agent2api-data", "Target": "/data"}},
							},
						},
					},
				})
			case strings.HasSuffix(r.URL.Path, "/tasks"):
				_, _ = w.Write([]byte(`[]`))
			case strings.HasSuffix(r.URL.Path, "/nodes"):
				_ = json.NewEncoder(w).Encode(nodes)
			default:
				w.WriteHeader(404)
			}
		})
		st, err := c.InspectStatefulStorageStatus(context.Background(), "tp-agent2api", true, true)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if st.Status != "ambiguous" || !st.ServiceExists || len(st.Volumes) != 1 || st.Volumes[0] != "agent2api-data" {
			t.Fatalf("unexpected status: %+v", st)
		}
	})

	t.Run("inspect-missing-service", func(t *testing.T) {
		c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/info"):
				_ = json.NewEncoder(w).Encode(map[string]any{"Swarm": map[string]any{"NodeID": "mgr-1"}})
			default:
				w.WriteHeader(404)
			}
		})
		st, err := c.InspectStatefulStorageStatus(context.Background(), "tp-gone", true, true)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if st.Status != "missing_service" || st.ServiceExists {
			t.Fatalf("expected missing_service, got %+v", st)
		}
	})

	t.Run("pin-stopped-unlabelled-service", func(t *testing.T) {
		var updatedBody map[string]any
		var updatedQuery string
		c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/services/"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ID":      "svc-1",
					"Version": map[string]any{"Index": 7},
					"Spec": map[string]any{
						"Labels": map[string]any{"tinypass.managed": "true"},
						"Mode":   map[string]any{"Replicated": map[string]any{"Replicas": 0}},
						"TaskTemplate": map[string]any{
							"Placement": map[string]any{"Constraints": []string{"node.role == manager", "node.id == mgr-1"}},
							"ContainerSpec": map[string]any{
								"Mounts": []map[string]any{{"Type": "volume", "Source": "agent2api-data"}},
							},
						},
					},
				})
			case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/services/svc-1/update"):
				updatedQuery = r.URL.RawQuery
				_ = json.NewDecoder(r.Body).Decode(&updatedBody)
				w.WriteHeader(200)
			case strings.HasSuffix(r.URL.Path, "/tasks"):
				_, _ = w.Write([]byte(`[]`))
			case strings.HasSuffix(r.URL.Path, "/nodes"):
				_ = json.NewEncoder(w).Encode(nodes)
			default:
				w.WriteHeader(404)
			}
		})
		info, err := c.PinSwarmServiceStorageNode(context.Background(), "tp-agent2api", "wrk-2", false)
		if err != nil {
			t.Fatalf("pin failed: %v", err)
		}
		if info == nil || info.ID != "wrk-2" {
			t.Fatalf("unexpected owner info: %+v", info)
		}
		if !strings.Contains(updatedQuery, "version=7") || !strings.Contains(updatedQuery, "registryAuthFrom=spec") {
			t.Fatalf("unexpected update query: %s", updatedQuery)
		}
		labels := updatedBody["Labels"].(map[string]any)
		if labels["tinypass.storage_node"] != "wrk-2" {
			t.Fatalf("missing storage_node label: %+v", labels)
		}
		tt := updatedBody["TaskTemplate"].(map[string]any)
		constraints := tt["Placement"].(map[string]any)["Constraints"].([]any)
		if len(constraints) != 1 || constraints[0] != "node.id==wrk-2" {
			t.Fatalf("unexpected constraints: %+v", constraints)
		}
	})

	t.Run("pin-refuses-switching-running-service", func(t *testing.T) {
		c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.Contains(r.URL.Path, "/services/"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ID":      "svc-1",
					"Version": map[string]any{"Index": 8},
					"Spec": map[string]any{
						"Labels": map[string]any{"tinypass.storage_node": "mgr-1"},
						"Mode":   map[string]any{"Replicated": map[string]any{"Replicas": 1}},
					},
				})
			case strings.HasSuffix(r.URL.Path, "/tasks"):
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"ID": "t1", "NodeID": "mgr-1", "DesiredState": "running", "Status": map[string]any{"State": "running", "ContainerStatus": map[string]string{"ContainerID": "c1"}}},
				})
			case strings.HasSuffix(r.URL.Path, "/nodes"):
				_ = json.NewEncoder(w).Encode(nodes)
			default:
				w.WriteHeader(404)
			}
		})
		if _, err := c.PinSwarmServiceStorageNode(context.Background(), "tp-db", "wrk-2", false); err == nil || !strings.Contains(err.Error(), "stop the stateful service") {
			t.Fatalf("expected running switch refusal, got %v", err)
		}
	})
}

func TestVerifyStoppedHostBindInContainerizedAgent(t *testing.T) {
	orig := isRunningInContainer
	isRunningInContainer = func() bool { return true }
	t.Cleanup(func() { isRunningInContainer = orig })

	t.Run("existing-host-bind-passes-and-cleans-up-probe", func(t *testing.T) {
		deleted := false
		var probedSource string
		c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/info"):
				_ = json.NewEncoder(w).Encode(map[string]any{"Swarm": map[string]string{"NodeID": "wrk-2"}})
			case strings.HasSuffix(r.URL.Path, "/images/json"):
				_ = json.NewEncoder(w).Encode([]map[string]string{{"Id": "sha256:localimg"}})
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/create"):
				var body struct {
					HostConfig struct {
						Mounts []struct {
							Type     string `json:"Type"`
							Source   string `json:"Source"`
							ReadOnly bool   `json:"ReadOnly"`
						} `json:"Mounts"`
					} `json:"HostConfig"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				if len(body.HostConfig.Mounts) != 1 || body.HostConfig.Mounts[0].Type != "bind" || !body.HostConfig.Mounts[0].ReadOnly {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				probedSource = body.HostConfig.Mounts[0].Source
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]string{"Id": "probe-ctr-1"})
			case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/containers/probe-ctr-1"):
				deleted = true
				w.WriteHeader(http.StatusNoContent)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
		err := c.VerifyStorageRequirement(context.Background(), StorageRequirement{
			OwnerNode: "wrk-2",
			Binds:     []string{"/root/agent2api/data"},
		})
		if err != nil {
			t.Fatalf("expected stopped host bind probe to succeed, got %v", err)
		}
		if probedSource != "/root/agent2api/data" || !deleted {
			t.Fatalf("unexpected probe state: source=%q deleted=%v", probedSource, deleted)
		}
	})

	t.Run("missing-host-bind-rejected", func(t *testing.T) {
		c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/info"):
				_ = json.NewEncoder(w).Encode(map[string]any{"Swarm": map[string]string{"NodeID": "wrk-2"}})
			case strings.HasSuffix(r.URL.Path, "/images/json"):
				_ = json.NewEncoder(w).Encode([]map[string]string{{"Id": "sha256:localimg"}})
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/create"):
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"message":"invalid mount config for type \"bind\": bind source path does not exist: /missing"}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
		err := c.VerifyStorageRequirement(context.Background(), StorageRequirement{
			OwnerNode: "wrk-2",
			Binds:     []string{"/missing"},
		})
		if err == nil || !strings.Contains(err.Error(), "original host bind") {
			t.Fatalf("expected missing host bind failure, got %v", err)
		}
	})
}
