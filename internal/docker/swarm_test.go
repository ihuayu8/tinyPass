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

func TestBuildSwarmServicePayload(t *testing.T) {
	spec := SwarmDeploySpec{
		Name:    "tp-web-12345678",
		Image:   "nginx:alpine",
		Env:     []string{"PORT=80", "NODE_ENV=production"},
		Command: []string{"/bin/sh", "-c", "nginx -g 'daemon off;'"},
		Workdir: "/usr/share/nginx/html",
		Labels: map[string]string{
			"tinypass.managed":       "true",
			"tinypass.deployment_id": "dep-1",
		},
		Mounts: []SwarmServiceMount{
			{Type: "volume", Source: "nginx-data", Target: "/data"},
			{Type: "bind", Source: "/etc/custom.conf", Target: "/etc/nginx/conf.d/custom.conf", ReadOnly: true},
		},
		Ports: []SwarmPortConfig{
			{Protocol: "tcp", TargetPort: 80, PublishedPort: 8088, PublishMode: "ingress"},
		},
		Network:        "tinypass-net",
		NetworkAliases: []string{"web", "tp-web-12345678"},
		ExtraNetworks: []SwarmNetworkAttachment{
			{Target: "tp-stack-shop", Aliases: []string{"web", "shop-web"}},
		},
		Replicas:            3,
		UpdateOrder:         "start-first",
		CPULimit:            1.5,
		CPUReservation:      0.5,
		MemLimitBytes:       512 * 1024 * 1024,
		MemReservationBytes: 128 * 1024 * 1024,
		RestartCondition:    "unless-stopped",
		ForceUpdate:         2,
	}

	payload := buildSwarmServicePayload(spec)
	if payload["Name"] != "tp-web-12345678" {
		t.Fatalf("unexpected name: %v", payload["Name"])
	}

	mode := payload["Mode"].(map[string]any)["Replicated"].(map[string]any)
	if mode["Replicas"].(uint64) != 3 {
		t.Fatalf("expected 3 replicas, got %v", mode["Replicas"])
	}

	upd := payload["UpdateConfig"].(map[string]any)
	if upd["Order"] != "start-first" || upd["FailureAction"] != "rollback" {
		t.Fatalf("unexpected UpdateConfig: %+v", upd)
	}

	tt := payload["TaskTemplate"].(map[string]any)
	if tt["ForceUpdate"].(uint64) != 2 {
		t.Fatalf("unexpected ForceUpdate: %v", tt["ForceUpdate"])
	}
	rp := tt["RestartPolicy"].(map[string]any)
	if rp["Condition"] != "any" {
		t.Fatalf("expected unless-stopped to normalize to any, got %v", rp["Condition"])
	}
	res := tt["Resources"].(map[string]any)
	limits := res["Limits"].(map[string]any)
	if limits["NanoCPUs"].(int64) != 1_500_000_000 || limits["MemoryBytes"].(int64) != 512*1024*1024 {
		t.Fatalf("unexpected limits: %+v", limits)
	}
	reserv := res["Reservations"].(map[string]any)
	if reserv["NanoCPUs"].(int64) != 500_000_000 || reserv["MemoryBytes"].(int64) != 128*1024*1024 {
		t.Fatalf("unexpected reservations: %+v", reserv)
	}

	cs := tt["ContainerSpec"].(map[string]any)
	if cs["Dir"] != "/usr/share/nginx/html" {
		t.Fatalf("unexpected workdir: %v", cs["Dir"])
	}
	nets := tt["Networks"].([]map[string]any)
	if len(nets) != 2 || nets[0]["Target"] != "tinypass-net" || nets[1]["Target"] != "tp-stack-shop" {
		t.Fatalf("expected main + extra stack overlay networks, got %+v", nets)
	}
	mounts := cs["Mounts"].([]SwarmServiceMount)
	if len(mounts) != 2 || mounts[1].ReadOnly != true {
		t.Fatalf("unexpected mounts: %+v", mounts)
	}

	ep := payload["EndpointSpec"].(map[string]any)
	ports := ep["Ports"].([]SwarmPortConfig)
	if len(ports) != 1 || ports[0].PublishedPort != 8088 || ports[0].PublishMode != "ingress" {
		t.Fatalf("unexpected endpoint ports: %+v", ports)
	}

	// Clearing ports must still emit vip EndpointSpec so Swarm unpublishes old ports on update
	spec.Ports = nil
	cleared := buildSwarmServicePayload(spec)
	epCleared := cleared["EndpointSpec"].(map[string]any)
	if epCleared["Mode"] != "vip" {
		t.Fatalf("expected vip mode when clearing ports, got %+v", epCleared)
	}
	if _, hasPorts := epCleared["Ports"]; hasPorts {
		t.Fatalf("expected no Ports key when cleared")
	}
}

func TestBuildSwarmServicePayload_FullScheduling(t *testing.T) {
	zero := uint64(0)
	two := uint64(2)
	spec := SwarmDeploySpec{
		Name:                    "tp-sched-1",
		Image:                   "nginx:alpine",
		Mode:                    "replicated",
		Replicas:                3,
		PlacementNode:           "node-worker-2",
		PlacementConstraints:    []string{"node.id == node-worker-2", "node.labels.region == hk", "node.role == worker"},
		PlacementPreferences:    []string{"node.labels.zone", "engine.labels.rack"},
		MaxReplicasPerNode:      1,
		UpdateOrder:             "start-first",
		UpdateParallelism:       &zero,
		UpdateDelay:             0,
		UpdateDelaySet:          true,
		UpdateFailureAction:     "pause",
		UpdateMonitor:           15 * time.Second,
		UpdateMaxFailureRatio:   0.25,
		RollbackParallelism:     &two,
		RollbackDelay:           3 * time.Second,
		RollbackDelaySet:        true,
		RollbackFailureAction:   "continue",
		RollbackMonitor:         10 * time.Second,
		RollbackMaxFailureRatio: 0.1,
		RollbackOrder:           "start-first",
		RestartCondition:        "on-failure",
		RestartDelay:            5 * time.Second,
		RestartMaxAttempts:      4,
		RestartWindow:           60 * time.Second,
		StopGracePeriod:         25 * time.Second,
		EndpointMode:            "dnsrr",
		Hostname:                "{{.Service.Name}}-{{.Task.Slot}}",
	}

	p := buildSwarmServicePayload(spec)
	tt := p["TaskTemplate"].(map[string]any)
	cs := tt["ContainerSpec"].(map[string]any)
	if cs["Hostname"] != "{{.Service.Name}}-{{.Task.Slot}}" {
		t.Fatalf("unexpected hostname: %v", cs["Hostname"])
	}
	if cs["StopGracePeriod"].(int64) != int64(25*time.Second) {
		t.Fatalf("unexpected StopGracePeriod: %v", cs["StopGracePeriod"])
	}

	placement := tt["Placement"].(map[string]any)
	constraints := placement["Constraints"].([]string)
	if len(constraints) != 3 || constraints[0] != "node.id==node-worker-2" || constraints[1] != "node.labels.region == hk" {
		t.Fatalf("unexpected merged constraints: %#v", constraints)
	}
	if placement["MaxReplicas"].(uint64) != 1 {
		t.Fatalf("expected MaxReplicas=1, got %v", placement["MaxReplicas"])
	}
	prefs := placement["Preferences"].([]map[string]any)
	if len(prefs) != 2 || prefs[0]["Spread"].(map[string]any)["SpreadDescriptor"] != "node.labels.zone" {
		t.Fatalf("unexpected Preferences: %#v", prefs)
	}

	rp := tt["RestartPolicy"].(map[string]any)
	if rp["Condition"] != "on-failure" || rp["Delay"].(int64) != int64(5*time.Second) || rp["MaxAttempts"].(uint64) != 4 || rp["Window"].(int64) != int64(60*time.Second) {
		t.Fatalf("unexpected RestartPolicy: %#v", rp)
	}

	upd := p["UpdateConfig"].(map[string]any)
	if upd["Parallelism"].(uint64) != 0 || upd["Delay"].(int64) != 0 || upd["FailureAction"] != "pause" || upd["Monitor"].(int64) != int64(15*time.Second) {
		t.Fatalf("unexpected UpdateConfig: %#v", upd)
	}

	rb := p["RollbackConfig"].(map[string]any)
	if rb["Parallelism"].(uint64) != 2 || rb["Delay"].(int64) != int64(3*time.Second) || rb["FailureAction"] != "continue" || rb["Order"] != "start-first" {
		t.Fatalf("unexpected RollbackConfig: %#v", rb)
	}

	ep := p["EndpointSpec"].(map[string]any)
	if ep["Mode"] != "dnsrr" {
		t.Fatalf("expected dnsrr endpoint mode, got %#v", ep)
	}

	// Global mode omits Replicated and MaxReplicas
	spec.Mode = "global"
	pg := buildSwarmServicePayload(spec)
	if _, ok := pg["Mode"].(map[string]any)["Global"]; !ok {
		t.Fatalf("expected Global mode, got %#v", pg["Mode"])
	}
	if _, hasMax := pg["TaskTemplate"].(map[string]any)["Placement"].(map[string]any)["MaxReplicas"]; hasMax {
		t.Fatalf("Global mode must not emit MaxReplicas")
	}
}

func TestMatchSwarmNodeConstraints(t *testing.T) {
	worker := SwarmNodeInfo{
		ID:       "n-worker-2",
		Hostname: "worker-hk-02",
		Role:     "worker",
		OS:       "linux",
		Arch:     "arm64",
		Labels:   map[string]string{"region": "hk", "gpu": "true"},
	}
	if !MatchSwarmNodeConstraints(worker, []string{
		"node.id == n-worker-2",
		"node.hostname == worker-hk-02",
		"node.role == worker",
		"node.platform.os == linux",
		"node.platform.arch == arm64",
		"node.labels.region == hk",
		"node.labels.missing != yes",
		"engine.labels.storage == nvme",
	}) {
		t.Fatal("expected worker node to match all constraints")
	}
	if MatchSwarmNodeConstraints(worker, []string{"node.role == manager"}) {
		t.Fatal("expected worker not to match manager role")
	}
	if MatchSwarmNodeConstraints(worker, []string{"node.id != n-worker-2"}) {
		t.Fatal("expected excluded node not to match")
	}
	if MatchSwarmNodeConstraints(worker, []string{"node.labels.region == sg"}) {
		t.Fatal("expected mismatched label not to match")
	}
}

func TestCreateOrUpdateSwarmService_ModeSwitchRecreates(t *testing.T) {
	var deleted, created bool
	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/services/tp-mode"):
			if deleted {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ID":      "old-svc-id",
				"Version": map[string]any{"Index": 7},
				"Spec": map[string]any{
					"Mode": map[string]any{"Replicated": map[string]any{"Replicas": 1}},
				},
			})
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/services/old-svc-id"):
			deleted = true
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/services/create"):
			created = true
			_ = json.NewEncoder(w).Encode(map[string]any{"ID": "new-global-id"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	id, updated, err := c.CreateOrUpdateSwarmService(context.Background(), SwarmDeploySpec{
		Name:  "tp-mode",
		Image: "nginx:alpine",
		Mode:  "global",
	}, nil)
	if err != nil {
		t.Fatalf("mode switch failed: %v", err)
	}
	if !deleted || !created || updated || id != "new-global-id" {
		t.Fatalf("expected recreate on mode switch: deleted=%v created=%v updated=%v id=%s", deleted, created, updated, id)
	}
}

func TestResolveStatefulNodeWithConstraints(t *testing.T) {
	nodesResp := []map[string]any{
		{
			"ID":          "mgr-1",
			"Spec":        map[string]any{"Role": "manager", "Availability": "active", "Labels": map[string]string{"zone": "a"}},
			"Description": map[string]any{"Hostname": "manager-1"},
			"Status":      map[string]any{"State": "ready", "Addr": "10.0.0.1"},
		},
		{
			"ID":          "wrk-2",
			"Spec":        map[string]any{"Role": "worker", "Availability": "active", "Labels": map[string]string{"zone": "b"}},
			"Description": map[string]any{"Hostname": "worker-2"},
			"Status":      map[string]any{"State": "ready", "Addr": "10.0.0.2"},
		},
	}

	// 1. Brand-new stateful service pinned to worker-2 must pin storage to wrk-2 (not mgr-1)
	cNew := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/services/"):
			w.WriteHeader(http.StatusNotFound)
		case strings.HasSuffix(r.URL.Path, "/info"):
			_ = json.NewEncoder(w).Encode(map[string]any{"Swarm": map[string]any{"NodeID": "mgr-1"}})
		case strings.HasSuffix(r.URL.Path, "/nodes"):
			_ = json.NewEncoder(w).Encode(nodesResp)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	owner, err := cNew.resolveStatefulNodeWithConstraints(context.Background(), "tp-db-new", false, []string{"node.id == wrk-2"})
	if err != nil || owner != "wrk-2" {
		t.Fatalf("expected new stateful service pinned to wrk-2, got owner=%q err=%v", owner, err)
	}

	// 2. Existing stateful service pinned to mgr-1 must reject conflicting constraint node.id == wrk-2
	cExisting := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/services/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ID": "svc-1",
				"Spec": map[string]any{
					"Labels": map[string]any{"tinypass.storage_node": "mgr-1"},
				},
			})
		case strings.HasSuffix(r.URL.Path, "/nodes"):
			_ = json.NewEncoder(w).Encode(nodesResp)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	if _, err := cExisting.resolveStatefulNodeWithConstraints(context.Background(), "tp-db-old", true, []string{"node.id == wrk-2"}); err == nil {
		t.Fatal("expected conflicting placement constraint on existing stateful service to fail")
	}
}

func TestWaitForSwarmTaskReady_GlobalMode(t *testing.T) {
	oldTimeout, oldPoll := swarmTaskReadyTimeout, swarmTaskPollInterval
	swarmTaskReadyTimeout = 200 * time.Millisecond
	swarmTaskPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { swarmTaskReadyTimeout, swarmTaskPollInterval = oldTimeout, oldPoll })

	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/nodes"):
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"ID": "n1", "Spec": map[string]any{"Role": "manager", "Availability": "active"}, "Description": map[string]any{"Hostname": "m1"}, "Status": map[string]any{"State": "ready"}},
				{"ID": "n2", "Spec": map[string]any{"Role": "worker", "Availability": "active"}, "Description": map[string]any{"Hostname": "w2"}, "Status": map[string]any{"State": "ready"}},
			})
		case strings.HasSuffix(r.URL.Path, "/tasks"):
			// Global tasks in Docker Swarm have Slot == 0!
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"ID": "t1", "Slot": 0, "NodeID": "n1", "DesiredState": "running", "Spec": map[string]any{"ContainerSpec": map[string]any{"Labels": map[string]string{"tinypass.deployment_id": "dep-g"}}}, "Status": map[string]any{"State": "running", "ContainerStatus": map[string]string{"ContainerID": "c1"}}},
				{"ID": "t2", "Slot": 0, "NodeID": "n2", "DesiredState": "running", "Spec": map[string]any{"ContainerSpec": map[string]any{"Labels": map[string]string{"tinypass.deployment_id": "dep-g"}}}, "Status": map[string]any{"State": "running", "ContainerStatus": map[string]string{"ContainerID": "c2"}}},
			})
		case strings.Contains(r.URL.Path, "/services/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"UpdateStatus": map[string]string{"State": "completed"}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	e := NewExecutor(c, t.TempDir(), "network")
	cid, err := e.waitForSwarmTaskReady(context.Background(), &store.Service{
		Replicas:    1,
		SwarmConfig: store.SwarmConfig{Mode: "global"},
	}, "svc-global", "network", "dep-g", func(string) {})
	if err != nil || cid != "c1" {
		t.Fatalf("expected global readiness success (cid=c1), got cid=%q err=%v", cid, err)
	}
}
