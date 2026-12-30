package docker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestBuildContainerApp(t *testing.T) {
	var info ContainerFullInspect
	info.ID = "abcdef0123456789"
	info.Name = "/my-blog"
	info.State.Status = "running"
	info.State.Running = true
	info.Config.Image = "nginx:1.27"
	info.Config.Env = []string{"APP_ENV=prod", "SECRET=it's-ok"}
	info.Config.Cmd = []string{"nginx", "-g", "daemon off;"}
	info.Config.Entrypoint = []string{"/docker-entrypoint.sh"}
	info.Config.WorkingDir = "/app"
	info.Config.Labels = map[string]string{
		"com.example.owner":               "team-a",
		"org.opencontainers.image.source": "https://example.com/repo",
	}
	info.HostConfig.RestartPolicy.Name = "unless-stopped"
	info.HostConfig.NanoCpus = 500_000_000
	info.HostConfig.Memory = 256 * 1024 * 1024
	info.HostConfig.PortBindings = map[string][]struct {
		HostIP   string `json:"HostIp"`
		HostPort string `json:"HostPort"`
	}{
		"80/tcp": {{HostIP: "0.0.0.0", HostPort: "8088"}},
	}
	info.Mounts = append(info.Mounts,
		struct {
			Type        string `json:"Type"`
			Name        string `json:"Name"`
			Source      string `json:"Source"`
			Destination string `json:"Destination"`
			RW          bool   `json:"RW"`
		}{Type: "volume", Name: "blog-data", Destination: "/data", RW: true},
		struct {
			Type        string `json:"Type"`
			Name        string `json:"Name"`
			Source      string `json:"Source"`
			Destination string `json:"Destination"`
			RW          bool   `json:"RW"`
		}{Type: "bind", Source: "/etc/blog.conf", Destination: "/etc/blog.conf", RW: false},
	)

	app := buildContainerApp(ContainerSummary{ID: info.ID, Names: []string{"/my-blog"}}, &info)
	if app.Kind != "container" || app.Name != "my-blog" || app.Status != "running" {
		t.Fatalf("unexpected app: %+v", app)
	}
	if app.Key != "container:"+info.ID {
		t.Fatalf("unexpected key %q", app.Key)
	}
	if app.RestartPolicy != "any" || app.CPULimit != 0.5 || app.MemLimitMB != 256 {
		t.Fatalf("unexpected runtime settings: %+v", app)
	}
	if len(app.Ports) != 1 || app.Ports[0].HostPort != 8088 || app.Ports[0].ContainerPort != 80 {
		t.Fatalf("unexpected ports: %+v", app.Ports)
	}
	if len(app.Volumes) != 2 || app.Volumes[0].Source != "blog-data" || app.Volumes[1].ReadOnly != true {
		t.Fatalf("unexpected volumes: %+v", app.Volumes)
	}
	if !strings.Contains(app.Command, "exec'/docker-entrypoint.sh'") && !strings.Contains(app.Command, "'/docker-entrypoint.sh' 'nginx' '-g' 'daemon off;'") {
		t.Fatalf("unexpected command %q", app.Command)
	}
	if app.CustomLabels["com.example.owner"] != "team-a" {
		t.Fatalf("expected user label preserved, got %+v", app.CustomLabels)
	}
	if _, ok := app.CustomLabels["org.opencontainers.image.source"]; ok {
		t.Fatalf("image metadata label should be filtered")
	}
	if !strings.Contains(app.EnvVars, "SECRET=it's-ok") {
		t.Fatalf("env vars not preserved: %q", app.EnvVars)
	}

	svc := ServiceFromDiscoveredApp(app, "proj-1", "env-1", "node-1", "blog")
	if svc.Type != "app" || svc.Image != "nginx:1.27" || svc.ZeroDowntime {
		t.Fatalf("unexpected service: %+v", svc)
	}
	if svc.UpdateOrder != "stop-first" || svc.Replicas != 1 {
		t.Fatalf("unexpected deploy order: %+v", svc)
	}
}

func TestBuildComposeAppGeneratesPortableYAML(t *testing.T) {
	infos := map[string]*ContainerFullInspect{}
	makeInfo := func(id, name, svc string, env []string) *ContainerFullInspect {
		var info ContainerFullInspect
		info.ID = id
		info.Name = "/" + name
		info.State.Status = "running"
		info.State.Running = true
		info.Config.Image = "postgres:16"
		info.Config.Env = env
		info.Config.Labels = map[string]string{
			"com.docker.compose.project": "shop",
			"com.docker.compose.service": svc,
			"app.tier":                   "backend",
		}
		info.HostConfig.RestartPolicy.Name = "unless-stopped"
		info.HostConfig.PortBindings = map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string `json:"HostPort"`
		}{
			"5432/tcp": {{HostPort: "15432"}},
		}
		info.Mounts = append(info.Mounts, struct {
			Type        string `json:"Type"`
			Name        string `json:"Name"`
			Source      string `json:"Source"`
			Destination string `json:"Destination"`
			RW          bool   `json:"RW"`
		}{Type: "volume", Name: "shop_pgdata", Destination: "/var/lib/postgresql/data", RW: true})
		info.NetworkSettings.Networks = map[string]struct {
			Aliases []string `json:"Aliases"`
		}{
			"shop_default": {Aliases: []string{svc}},
		}
		infos[id] = &info
		return &info
	}
	makeInfo("id-db", "shop-db-1", "db", []string{"POSTGRES_PASSWORD=s3cr3t"})
	makeInfo("id-web", "shop-web-1", "web", []string{"DATABASE_URL=postgres://db/shop"})

	containers := []ContainerSummary{
		{ID: "id-db", Names: []string{"/shop-db-1"}, Image: "postgres:16", Labels: infos["id-db"].Config.Labels},
		{ID: "id-web", Names: []string{"/shop-web-1"}, Image: "postgres:16", Labels: infos["id-web"].Config.Labels},
	}
	inspect := func(id string) (*ContainerFullInspect, error) { return infos[id], nil }
	app, err := buildComposeApp(context.Background(), nil, "shop", containers, inspect)
	if err != nil {
		t.Fatalf("buildComposeApp: %v", err)
	}
	if app.Kind != "compose" || app.Key != "compose:shop" || app.ServiceCount != 2 {
		t.Fatalf("unexpected compose app: %+v", app)
	}
	if len(app.ContainerIDs) != 2 || app.ComposeProject != "shop" {
		t.Fatalf("missing removal identifiers: %+v", app)
	}

	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(app.ComposeYAML), &parsed); err != nil {
		t.Fatalf("generated yaml invalid: %v\n%s", err, app.ComposeYAML)
	}
	services := parsed["services"].(map[string]any)
	if len(services) != 2 {
		t.Fatalf("expected 2 compose services, got %d\n%s", len(services), app.ComposeYAML)
	}
	db := services["db"].(map[string]any)
	if db["image"] != "postgres:16" || db["restart"] != "unless-stopped" {
		t.Fatalf("unexpected db service: %+v", db)
	}
	ports := db["ports"].([]any)
	if len(ports) != 1 || ports[0] != "15432:5432" {
		t.Fatalf("unexpected ports: %+v", ports)
	}
	volsTop := parsed["volumes"].(map[string]any)
	ext, ok := volsTop["shop_pgdata"].(map[string]any)
	if !ok || ext["external"] != true || ext["name"] != "shop_pgdata" {
		t.Fatalf("named volume must be referenced as external: %+v", volsTop)
	}
	dbVols := db["volumes"].([]any)
	if dbVols[0] != "shop_pgdata:/var/lib/postgresql/data" {
		t.Fatalf("unexpected volume mount: %+v", dbVols)
	}
	labels := db["labels"].(map[string]any)
	if labels["app.tier"] != "backend" {
		t.Fatalf("expected user label preserved: %+v", labels)
	}
	if _, hasDefault := parsed["networks"]; hasDefault {
		t.Fatalf("default compose network should not be declared external: %v", parsed["networks"])
	}
	if strings.Contains(app.ComposeYAML, "com.docker.compose.project: shop") {
		t.Fatalf("compose metadata labels leaked into yaml:\n%s", app.ComposeYAML)
	}
}

func TestBuildComposeAppPreservesExternalNetworksAndReplicas(t *testing.T) {
	mk := func(id, name, svc string) *ContainerFullInspect {
		var info ContainerFullInspect
		info.ID = id
		info.Name = "/" + name
		info.State.Status = "running"
		info.Config.Image = "nginx"
		info.Config.Labels = map[string]string{
			"com.docker.compose.project": "web",
			"com.docker.compose.service": svc,
		}
		info.NetworkSettings.Networks = map[string]struct {
			Aliases []string `json:"Aliases"`
		}{
			"web_default": {},
			"shared-net":  {},
		}
		return &info
	}
	infos := map[string]*ContainerFullInspect{
		"a": mk("a", "web-1", "front"),
		"b": mk("b", "web-2", "front"),
	}
	var cs []ContainerSummary
	for id, info := range infos {
		cs = append(cs, ContainerSummary{ID: id, Labels: info.Config.Labels})
	}
	app, err := buildComposeApp(context.Background(), nil, "web", cs, func(id string) (*ContainerFullInspect, error) {
		return infos[id], nil
	})
	if err != nil {
		t.Fatalf("buildComposeApp: %v", err)
	}
	if app.ServiceCount != 1 || len(app.Containers) != 2 {
		t.Fatalf("expected one replicated service: %+v", app)
	}
	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(app.ComposeYAML), &parsed); err != nil {
		t.Fatalf("invalid yaml: %v", err)
	}
	front := parsed["services"].(map[string]any)["front"].(map[string]any)
	deploy := front["deploy"].(map[string]any)
	if deploy["replicas"] != 2 {
		t.Fatalf("expected replicas preserved, got %+v", deploy)
	}
	nets := parsed["networks"].(map[string]any)
	if _, ok := nets["shared-net"]; !ok {
		t.Fatalf("expected external shared-net preserved: %+v", nets)
	}
	if _, ok := nets["web_default"]; ok {
		t.Fatalf("default network should not be external: %+v", nets)
	}
	if _, ok := nets["default"]; !ok {
		t.Fatalf("expected new default network declared alongside external networks: %+v", nets)
	}
	svcNets := front["networks"].([]any)
	if len(svcNets) != 2 || svcNets[0] != "default" || svcNets[1] != "shared-net" {
		t.Fatalf("service must attach default + external networks: %+v", svcNets)
	}
}

func TestBuildSwarmAppAndServiceConversion(t *testing.T) {
	spec := map[string]any{
		"Name": "legacy-api",
		"Labels": map[string]any{
			"com.example.team": "core",
		},
		"TaskTemplate": map[string]any{
			"ContainerSpec": map[string]any{
				"Image":   "ghcr.io/acme/api:1.2.3",
				"Env":     []any{"NODE_ENV=production", "TOKEN=abc"},
				"Command": []any{"/bin/sh", "-c"},
				"Args":    []any{"run --port 9000"},
				"Dir":     "/srv",
				"Mounts": []any{
					map[string]any{"Type": "volume", "Source": "api-data", "Target": "/data"},
					map[string]any{"Type": "bind", "Source": "/host/config.yml", "Target": "/app/config.yml", "ReadOnly": true},
				},
			},
			"RestartPolicy": map[string]any{"Condition": "on-failure"},
			"Resources": map[string]any{
				"Limits": map[string]any{"NanoCPUs": float64(2e9), "MemoryBytes": float64(512 * 1024 * 1024)},
			},
		},
		"Mode": map[string]any{"Replicated": map[string]any{"Replicas": float64(3)}},
		"EndpointSpec": map[string]any{
			"Ports": []any{
				map[string]any{"Protocol": "tcp", "TargetPort": float64(9000), "PublishedPort": float64(19000), "PublishMode": "ingress"},
			},
		},
	}
	app := buildSwarmApp(context.Background(), &Client{}, SwarmServiceSummary{ID: "svc123", Spec: spec})
	if app == nil {
		t.Fatal("expected app")
	}
	if app.Kind != "swarm" || app.Name != "legacy-api" || app.Replicas != 3 || app.CPULimit != 2 || app.MemLimitMB != 512 {
		t.Fatalf("unexpected swarm app: %+v", app)
	}
	if app.RestartPolicy != "on-failure" || app.Workdir != "/srv" {
		t.Fatalf("unexpected runtime settings: %+v", app)
	}
	if len(app.Ports) != 1 || app.Ports[0].HostPort != 19000 {
		t.Fatalf("unexpected ports: %+v", app.Ports)
	}
	if len(app.Volumes) != 2 || app.Volumes[0].Source != "api-data" || !app.Volumes[1].ReadOnly {
		t.Fatalf("unexpected volumes: %+v", app.Volumes)
	}
	if !strings.Contains(app.Command, "exec '/bin/sh' '-c' 'run --port 9000'") {
		t.Fatalf("unexpected command: %q", app.Command)
	}
	if app.CustomLabels["com.example.team"] != "core" {
		t.Fatalf("unexpected labels: %+v", app.CustomLabels)
	}
	svc := ServiceFromDiscoveredApp(app, "p", "e", "n", "legacy-api")
	if svc.Replicas != 3 || svc.Image != "ghcr.io/acme/api:1.2.3" || len(svc.Ports) != 1 {
		t.Fatalf("unexpected service: %+v", svc)
	}
}

func TestShellJoinQuotesSingleQuotes(t *testing.T) {
	got := shellJoin([]string{"echo", "it's ok"})
	want := "'echo' 'it'\\''s ok'"
	if got != want {
		t.Fatalf("shellJoin = %q, want %q", got, want)
	}
}

func TestDiscoveredAppHydrateSourceMetaAfterJSONRoundTrip(t *testing.T) {
	orig := []DiscoveredApp{
		{
			Key:            "compose:demo",
			Kind:           "compose",
			Name:           "demo",
			ComposeProject: "demo",
			ContainerIDs:   []string{"c1", "c2"},
			Containers:     []DiscoveredContainer{{ID: "c1"}, {ID: "c2"}},
		},
		{
			Key:          "container:abc123",
			Kind:         "container",
			Name:         "web",
			ContainerIDs: []string{"abc123"},
			Containers:   []DiscoveredContainer{{ID: "abc123"}},
		},
		{
			Key:            "swarm:svc456",
			Kind:           "swarm",
			Name:           "worker",
			SwarmServiceID: "svc456",
			SwarmName:      "worker",
		},
	}

	raw, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var decoded []DiscoveredApp
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	for i := range decoded {
		decoded[i].HydrateSourceMeta()
	}

	if decoded[0].ComposeProject != "demo" || len(decoded[0].ContainerIDs) != 2 || decoded[0].ContainerIDs[0] != "c1" {
		t.Fatalf("compose hydration failed: %+v", decoded[0])
	}
	if len(decoded[1].ContainerIDs) != 1 || decoded[1].ContainerIDs[0] != "abc123" {
		t.Fatalf("container hydration failed: %+v", decoded[1])
	}
	if decoded[2].SwarmServiceID != "svc456" || decoded[2].SwarmName != "worker" {
		t.Fatalf("swarm hydration failed: %+v", decoded[2])
	}
}
