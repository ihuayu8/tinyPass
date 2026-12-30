package docker

import (
	"testing"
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
