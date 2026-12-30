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

func TestBuildContainerAppDeduplicatesDualStackPortsAndPreservesLiveAndBindFallbacks(t *testing.T) {
	var info ContainerFullInspect
	info.ID = "dualstack001"
	info.Name = "/web-app"
	info.State.Status = "running"
	info.State.Running = true
	info.Config.Image = "nginx:alpine"
	// Dual-stack IPv4 + IPv6 binding for the same port 8080->80/tcp, plus an ephemeral port 443->"" resolved via NetworkSettings.Ports,
	// plus a PublishAllPorts (-P) port 9090 only present in NetworkSettings.Ports.
	info.HostConfig.PortBindings = map[string][]struct {
		HostIP   string `json:"HostIp"`
		HostPort string `json:"HostPort"`
	}{
		"80/tcp": {
			{HostIP: "0.0.0.0", HostPort: "8080"},
			{HostIP: "::", HostPort: "8080"},
		},
		"443/tcp": {
			{HostIP: "", HostPort: ""},
		},
	}
	info.NetworkSettings.Ports = map[string][]struct {
		HostIP   string `json:"HostIp"`
		HostPort string `json:"HostPort"`
	}{
		"80/tcp": {
			{HostIP: "0.0.0.0", HostPort: "8080"},
			{HostIP: "::", HostPort: "8080"},
		},
		"443/tcp": {
			{HostIP: "0.0.0.0", HostPort: "32443"},
			{HostIP: "::", HostPort: "32443"},
		},
		"9090/tcp": {
			{HostIP: "0.0.0.0", HostPort: "39090"},
		},
	}
	// Volumes provided via HostConfig.Binds and HostConfig.Mounts (when info.Mounts is empty)
	info.HostConfig.Binds = []string{
		"app-data:/var/lib/app",
		"/opt/app/config.yml:/etc/app/config.yml:ro",
	}
	info.HostConfig.Mounts = append(info.HostConfig.Mounts, struct {
		Type     string `json:"Type"`
		Source   string `json:"Source"`
		Target   string `json:"Target"`
		ReadOnly bool   `json:"ReadOnly"`
	}{Type: "bind", Source: "/opt/app/logs", Target: "/var/log/app", ReadOnly: false})

	app := buildContainerApp(ContainerSummary{ID: info.ID, Names: []string{"/web-app"}}, &info)
	if len(app.Ports) != 3 {
		t.Fatalf("expected 3 deduplicated ports (8080, 32443, 39090), got %+v", app.Ports)
	}
	portMap := map[int]int{}
	for _, p := range app.Ports {
		portMap[p.ContainerPort] = p.HostPort
	}
	if portMap[80] != 8080 || portMap[443] != 32443 || portMap[9090] != 39090 {
		t.Fatalf("unexpected resolved ports: %+v", app.Ports)
	}

	if len(app.Volumes) != 3 {
		t.Fatalf("expected 3 mounts from HostConfig.Mounts + HostConfig.Binds, got %+v", app.Volumes)
	}
	volByTarget := map[string]struct {
		typ string
		src string
		ro  bool
	}{}
	for _, v := range app.Volumes {
		volByTarget[v.Target] = struct {
			typ string
			src string
			ro  bool
		}{v.Type, v.Source, v.ReadOnly}
	}
	if got := volByTarget["/var/lib/app"]; got.typ != "volume" || got.src != "app-data" || got.ro {
		t.Fatalf("unexpected named volume from Binds: %+v", got)
	}
	if got := volByTarget["/etc/app/config.yml"]; got.typ != "bind" || got.src != "/opt/app/config.yml" || !got.ro {
		t.Fatalf("unexpected ro bind from Binds: %+v", got)
	}
	if got := volByTarget["/var/log/app"]; got.typ != "bind" || got.src != "/opt/app/logs" || got.ro {
		t.Fatalf("unexpected bind from HostConfig.Mounts: %+v", got)
	}

	svc := ServiceFromDiscoveredApp(app, "p1", "e1", "n1", "web-app")
	if len(svc.Ports) != 3 || len(svc.Volumes) != 3 {
		t.Fatalf("ServiceFromDiscoveredApp must keep all ports and volumes: ports=%+v volumes=%+v", svc.Ports, svc.Volumes)
	}
}

func TestComposeMigrationPreservesVolumesAndDeduplicatesDualStackPortsOnService(t *testing.T) {
	var info ContainerFullInspect
	info.ID = "cmp-web-1"
	info.Name = "/portal-web-1"
	info.State.Status = "running"
	info.Config.Image = "nginx:1.27"
	info.Config.Labels = map[string]string{
		"com.docker.compose.project": "portal",
		"com.docker.compose.service": "web",
	}
	info.HostConfig.PortBindings = map[string][]struct {
		HostIP   string `json:"HostIp"`
		HostPort string `json:"HostPort"`
	}{
		"80/tcp": {
			{HostIP: "0.0.0.0", HostPort: "8080"},
			{HostIP: "::", HostPort: "8080"},
		},
		"8443/tcp": {
			{HostIP: "::1", HostPort: "8443"},
		},
	}
	info.HostConfig.Binds = []string{
		"portal_uploads:/uploads",
		"/srv/portal/nginx.conf:/etc/nginx/nginx.conf:ro",
	}

	cs := []ContainerSummary{{ID: info.ID, Names: []string{info.Name}, Image: info.Config.Image, Labels: info.Config.Labels}}
	app, err := buildComposeApp(context.Background(), nil, "portal", cs, func(string) (*ContainerFullInspect, error) {
		return &info, nil
	})
	if err != nil {
		t.Fatalf("buildComposeApp: %v", err)
	}

	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(app.ComposeYAML), &parsed); err != nil {
		t.Fatalf("invalid compose yaml: %v\n%s", err, app.ComposeYAML)
	}
	web := parsed["services"].(map[string]any)["web"].(map[string]any)
	yamlPorts := web["ports"].([]any)
	if len(yamlPorts) != 2 || yamlPorts[0] != "8080:80" || yamlPorts[1] != "[::1]:8443:8443" {
		t.Fatalf("expected deduplicated dual-stack ports + bracketed IPv6 in YAML, got %+v", yamlPorts)
	}
	yamlVols := web["volumes"].([]any)
	if len(yamlVols) != 2 {
		t.Fatalf("expected 2 volumes in compose YAML, got %+v", yamlVols)
	}

	svc := ServiceFromDiscoveredApp(app, "p1", "e1", "n1", "portal")
	if svc.Type != "app" || svc.SourceType != "image" {
		t.Fatalf("expected compose app migrated as Docker Service (type=app, source=image), got type=%q source=%q", svc.Type, svc.SourceType)
	}
	if svc.Image != "nginx:1.27" {
		t.Fatalf("expected image nginx:1.27, got %q", svc.Image)
	}
	if len(svc.Ports) != 2 {
		t.Fatalf("expected migrated service.Ports preserved (2), got %+v", svc.Ports)
	}
	if len(svc.Volumes) != 2 {
		t.Fatalf("expected migrated service.Volumes preserved (2), got %+v", svc.Volumes)
	}
}

func TestServicesFromMultiServiceComposeConvertsAllToDockerServices(t *testing.T) {
	mkInfo := func(id, name, subSvc, img string, env []string, hostPort string, cPort string, volName, volDst string) *ContainerFullInspect {
		var info ContainerFullInspect
		info.ID = id
		info.Name = "/" + name
		info.State.Status = "running"
		info.State.Running = true
		info.Config.Image = img
		info.Config.Env = env
		info.Config.WorkingDir = "/app"
		info.Config.Labels = map[string]string{
			"com.docker.compose.project": "shop",
			"com.docker.compose.service": subSvc,
			"app.tier":                   subSvc,
		}
		info.HostConfig.RestartPolicy.Name = "unless-stopped"
		info.HostConfig.Memory = 512 * 1024 * 1024
		info.HostConfig.NanoCpus = 1_500_000_000
		if hostPort != "" && cPort != "" {
			info.HostConfig.PortBindings = map[string][]struct {
				HostIP   string `json:"HostIp"`
				HostPort string `json:"HostPort"`
			}{
				cPort + "/tcp": {{HostPort: hostPort}},
			}
		}
		if volName != "" {
			info.Mounts = append(info.Mounts, struct {
				Type        string `json:"Type"`
				Name        string `json:"Name"`
				Source      string `json:"Source"`
				Destination string `json:"Destination"`
				RW          bool   `json:"RW"`
			}{Type: "volume", Name: volName, Destination: volDst, RW: true})
		}
		return &info
	}
	infos := map[string]*ContainerFullInspect{
		"c-db":  mkInfo("c-db", "shop-db-1", "db", "postgres:16", []string{"POSTGRES_PASSWORD=secret"}, "15432", "5432", "shop_pgdata", "/var/lib/postgresql/data"),
		"c-web": mkInfo("c-web", "shop-web-1", "web", "ghcr.io/shop/web:1.0", []string{"DATABASE_URL=postgres://db:5432/shop"}, "8080", "80", "", ""),
	}
	cs := []ContainerSummary{
		{ID: "c-db", Names: []string{"/shop-db-1"}, Image: "postgres:16", Labels: infos["c-db"].Config.Labels},
		{ID: "c-web", Names: []string{"/shop-web-1"}, Image: "ghcr.io/shop/web:1.0", Labels: infos["c-web"].Config.Labels},
	}
	app, err := buildComposeApp(context.Background(), nil, "shop", cs, func(id string) (*ContainerFullInspect, error) {
		return infos[id], nil
	})
	if err != nil {
		t.Fatalf("buildComposeApp: %v", err)
	}

	svcs := ServicesFromDiscoveredApp(app, "proj-1", "env-1", "node-1", "shop")
	if len(svcs) != 2 {
		t.Fatalf("expected 2 Docker Services from 2-service compose stack, got %d", len(svcs))
	}
	dbSvc, webSvc := svcs[0], svcs[1]
	if dbSvc.Name != "shop-db" || webSvc.Name != "shop-web" {
		t.Fatalf("unexpected service names: %q, %q", dbSvc.Name, webSvc.Name)
	}
	for _, sv := range svcs {
		if sv.Type != "app" || sv.SourceType != "image" {
			t.Fatalf("every migrated service must be a Docker Service (type=app), got %+v", sv)
		}
		if sv.CustomLabels["tinypass.stack_network"] != "tp-stack-shop" {
			t.Fatalf("expected shared stack overlay network tp-stack-shop, got %+v", sv.CustomLabels)
		}
	}
	if dbSvc.CustomLabels["tinypass.stack_alias"] != "db" || webSvc.CustomLabels["tinypass.stack_alias"] != "web" {
		t.Fatalf("expected original compose service DNS aliases preserved: db=%+v web=%+v", dbSvc.CustomLabels, webSvc.CustomLabels)
	}
	if dbSvc.Image != "postgres:16" || dbSvc.MemLimitMB != 512 || dbSvc.CPULimit != 1.5 {
		t.Fatalf("unexpected db runtime config: %+v", dbSvc)
	}
	if len(dbSvc.Volumes) != 1 || dbSvc.Volumes[0].Source != "shop_pgdata" || dbSvc.Volumes[0].Target != "/var/lib/postgresql/data" {
		t.Fatalf("expected external volume name restored on db service, got %+v", dbSvc.Volumes)
	}
	if len(dbSvc.Ports) != 1 || dbSvc.Ports[0].HostPort != 15432 || dbSvc.Ports[0].ContainerPort != 5432 {
		t.Fatalf("expected db ports restored, got %+v", dbSvc.Ports)
	}
	if len(webSvc.Ports) != 1 || webSvc.Ports[0].HostPort != 8080 || webSvc.Ports[0].ContainerPort != 80 {
		t.Fatalf("expected web ports restored, got %+v", webSvc.Ports)
	}
}

func TestParseSwarmCommand(t *testing.T) {
	direct := parseSwarmCommand("exec '/docker-entrypoint.sh' 'nginx' '-g' 'daemon off;'")
	wantDirect := []string{"/docker-entrypoint.sh", "nginx", "-g", "daemon off;"}
	if len(direct) != len(wantDirect) {
		t.Fatalf("parseSwarmCommand direct = %#v, want %#v", direct, wantDirect)
	}
	for i := range wantDirect {
		if direct[i] != wantDirect[i] {
			t.Fatalf("direct[%d] = %q, want %q", i, direct[i], wantDirect[i])
		}
	}

	escaped := parseSwarmCommand("exec '/bin/echo' 'it'\\''s ok'")
	if len(escaped) != 2 || escaped[0] != "/bin/echo" || escaped[1] != "it's ok" {
		t.Fatalf("parseSwarmCommand escaped = %#v", escaped)
	}

	shell := parseSwarmCommand("npm start && echo done")
	if len(shell) != 3 || shell[0] != "/bin/sh" || shell[1] != "-c" || shell[2] != "npm start && echo done" {
		t.Fatalf("parseSwarmCommand shell = %#v", shell)
	}
}

func TestBuildSwarmAppResolvesEndpointPortsAndSkipsTmpfs(t *testing.T) {
	spec := map[string]any{
		"Name": "edge-proxy",
		"TaskTemplate": map[string]any{
			"ContainerSpec": map[string]any{
				"Image": "caddy:2",
				"Mounts": []any{
					map[string]any{"Type": "volume", "Source": "caddy-data", "Target": "/data"},
					map[string]any{"Type": "tmpfs", "Target": "/tmp/cache"},
				},
			},
		},
		"EndpointSpec": map[string]any{
			"Ports": []any{
				map[string]any{"Protocol": "tcp", "TargetPort": float64(80), "PublishMode": "ingress"},
			},
		},
	}
	endpoint := map[string]any{
		"Ports": []any{
			map[string]any{"Protocol": "tcp", "TargetPort": float64(80), "PublishedPort": float64(30080), "PublishMode": "ingress"},
		},
	}
	app := buildSwarmApp(context.Background(), &Client{}, SwarmServiceSummary{ID: "sw1", Spec: spec, Endpoint: endpoint})
	if app == nil {
		t.Fatal("expected app")
	}
	if len(app.Ports) != 1 || app.Ports[0].HostPort != 30080 || app.Ports[0].ContainerPort != 80 {
		t.Fatalf("expected live Endpoint.Ports resolved to 30080->80, got %+v", app.Ports)
	}
	if len(app.Volumes) != 1 || app.Volumes[0].Type != "volume" || app.Volumes[0].Source != "caddy-data" {
		t.Fatalf("expected tmpfs skipped and volume kept, got %+v", app.Volumes)
	}
	if len(app.Warnings) == 0 {
		t.Fatalf("expected warning for skipped tmpfs mount")
	}
}
