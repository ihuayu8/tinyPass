package docker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/tinypass/tinypass/internal/store"
)

// ---- Discovery models ----

// DiscoveredContainer is one container belonging to a discovered host application.
type DiscoveredContainer struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Image   string `json:"image"`
	State   string `json:"state"`
	Service string `json:"service,omitempty"`
}

// DiscoveredApp describes a workload running on a host that is not yet managed by tinyPass.
// Kind is one of: compose (docker compose project), container (docker run / standalone), swarm (docker service).
type DiscoveredApp struct {
	Key           string                `json:"key"`
	Kind          string                `json:"kind"`
	Name          string                `json:"name"`
	Status        string                `json:"status"` // running | stopped | partial
	Image         string                `json:"image,omitempty"`
	ServiceCount  int                   `json:"service_count"`
	Containers    []DiscoveredContainer `json:"containers,omitempty"`
	ComposeYAML   string                `json:"compose_yaml,omitempty"`
	EnvVars       string                `json:"env_vars,omitempty"`
	Volumes       []store.VolumeMount   `json:"volumes,omitempty"`
	Ports         []store.PortMapping   `json:"ports,omitempty"`
	Command       string                `json:"command,omitempty"`
	Workdir       string                `json:"workdir,omitempty"`
	Replicas      int                   `json:"replicas,omitempty"`
	CPULimit      float64               `json:"cpu_limit,omitempty"`
	MemLimitMB    int64                 `json:"mem_limit_mb,omitempty"`
	RestartPolicy string                `json:"restart_policy,omitempty"`
	CustomLabels  map[string]string     `json:"custom_labels,omitempty"`
	Warnings      []string              `json:"warnings,omitempty"`

	// Source identifiers used internally to stop / remove the original workload on import.
	// They are intentionally not serialized to API clients; the server re-discovers before import.
	ContainerIDs   []string `json:"-"`
	SwarmServiceID string   `json:"-"`
	SwarmName      string   `json:"-"`
	ComposeProject string   `json:"-"`
}

// SwarmServiceSummary is a raw Swarm service entry returned by GET /services.
type SwarmServiceSummary struct {
	ID      string `json:"ID"`
	Version struct {
		Index uint64 `json:"Index"`
	} `json:"Version"`
	Spec map[string]any `json:"Spec"`
}

// ListSwarmServices lists all Docker Swarm services on the daemon.
func (c *Client) ListSwarmServices(ctx context.Context) ([]SwarmServiceSummary, error) {
	var list []SwarmServiceSummary
	if err := c.doJSON(ctx, http.MethodGet, "/services", nil, &list); err != nil {
		return nil, err
	}
	return list, nil
}

// ImageConfig captures the subset of image metadata needed to rebuild the effective command line.
type ImageConfig struct {
	Config struct {
		Entrypoint []string          `json:"Entrypoint"`
		Cmd        []string          `json:"Cmd"`
		WorkingDir string            `json:"WorkingDir"`
		Env        []string          `json:"Env"`
		Labels     map[string]string `json:"Labels"`
	} `json:"Config"`
}

// InspectImage fetches the image configuration (used to resolve entrypoint defaults for Swarm services).
func (c *Client) InspectImage(ctx context.Context, ref string) (*ImageConfig, error) {
	var out ImageConfig
	if err := c.doJSON(ctx, http.MethodGet, "/images/"+strings.ReplaceAll(ref, "/", "%2F")+"/json", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ---- Discovery ----

// DiscoverHostApps scans the Docker daemon for containers, Compose stacks and Swarm services
// that are not managed by tinyPass. The returned slice is sorted by kind and name.
func (e *Executor) DiscoverHostApps(ctx context.Context) ([]DiscoveredApp, error) {
	if err := e.client.Ping(ctx); err != nil {
		return nil, fmt.Errorf("docker engine unreachable: %w", err)
	}
	list, err := e.client.ListContainers(ctx, true)
	if err != nil {
		return nil, err
	}

	hostname, _ := os.Hostname()
	composeGroups := map[string][]ContainerSummary{}
	var standalone []ContainerSummary

	for _, c := range list {
		labels := c.Labels
		if labels["tinypass.managed"] == "true" || labels["tinypass.service_id"] != "" {
			continue
		}
		if labels["com.docker.swarm.service.id"] != "" || labels["com.docker.swarm.task.id"] != "" {
			continue
		}
		if strings.EqualFold(labels["com.docker.compose.oneoff"], "True") {
			continue
		}
		if isSelfContainer(c, hostname) {
			continue
		}
		if proj := strings.TrimSpace(labels["com.docker.compose.project"]); proj != "" {
			composeGroups[proj] = append(composeGroups[proj], c)
			continue
		}
		standalone = append(standalone, c)
	}

	inspected := make(map[string]*ContainerFullInspect, len(list))
	inspect := func(id string) (*ContainerFullInspect, error) {
		if info, ok := inspected[id]; ok {
			return info, nil
		}
		info, err := e.client.InspectContainerFull(ctx, id)
		if err != nil {
			return nil, err
		}
		inspected[id] = info
		return info, nil
	}

	apps := make([]DiscoveredApp, 0, len(composeGroups)+len(standalone)+4)

	// Compose projects grouped by label com.docker.compose.project.
	projNames := make([]string, 0, len(composeGroups))
	for name := range composeGroups {
		projNames = append(projNames, name)
	}
	sort.Strings(projNames)
	for _, proj := range projNames {
		app, err := buildComposeApp(ctx, e.client, proj, composeGroups[proj], inspect)
		if err != nil {
			continue
		}
		apps = append(apps, *app)
	}

	// Standalone containers created via docker run.
	sort.Slice(standalone, func(i, j int) bool { return standalone[i].Created > standalone[j].Created })
	for _, c := range standalone {
		info, err := inspect(c.ID)
		if err != nil {
			continue
		}
		app := buildContainerApp(c, info)
		apps = append(apps, *app)
	}

	// Docker Swarm services created via docker service create / docker stack deploy.
	if svcList, err := e.client.ListSwarmServices(ctx); err == nil {
		for _, ss := range svcList {
			if isManagedSwarmService(ss.Spec) {
				continue
			}
			app := buildSwarmApp(ctx, e.client, ss)
			if app != nil {
				apps = append(apps, *app)
			}
		}
	}

	return apps, nil
}

func isSelfContainer(c ContainerSummary, hostname string) bool {
	id := strings.ToLower(c.ID)
	hn := strings.ToLower(strings.TrimSpace(hostname))
	if len(hn) >= 12 && strings.HasPrefix(id, hn) {
		return true
	}
	for _, rawName := range c.Names {
		name := strings.TrimPrefix(strings.ToLower(rawName), "/")
		if name == "tinypass" || name == "tinypass-agent" {
			return true
		}
	}
	return imageRepoBase(c.Image) == "tinypass"
}

func imageRepoBase(ref string) string {
	ref = strings.TrimSpace(ref)
	if i := strings.Index(ref, "@"); i >= 0 {
		ref = ref[:i]
	}
	lastSlash := strings.LastIndex(ref, "/")
	if i := strings.LastIndex(ref, ":"); i > lastSlash {
		ref = ref[:i]
	}
	if lastSlash >= 0 {
		ref = ref[lastSlash+1:]
	}
	return strings.ToLower(ref)
}

func isManagedSwarmService(spec map[string]any) bool {
	labels, _ := spec["Labels"].(map[string]any)
	if labels == nil {
		return false
	}
	if asString(labels["tinypass.managed"]) == "true" || asString(labels["tinypass.service_id"]) != "" {
		return true
	}
	return false
}

// ---- Compose project reconstruction ----

type composeServiceYAML struct {
	Image       string             `yaml:"image,omitempty"`
	Restart     string             `yaml:"restart,omitempty"`
	Command     []string           `yaml:"command,omitempty"`
	Entrypoint  []string           `yaml:"entrypoint,omitempty"`
	Environment []string           `yaml:"environment,omitempty"`
	Ports       []string           `yaml:"ports,omitempty"`
	Volumes     []string           `yaml:"volumes,omitempty"`
	WorkingDir  string             `yaml:"working_dir,omitempty"`
	User        string             `yaml:"user,omitempty"`
	Tty         bool               `yaml:"tty,omitempty"`
	StdinOpen   bool               `yaml:"stdin_open,omitempty"`
	Privileged  bool               `yaml:"privileged,omitempty"`
	CapAdd      []string           `yaml:"cap_add,omitempty"`
	SecurityOpt []string           `yaml:"security_opt,omitempty"`
	ExtraHosts  []string           `yaml:"extra_hosts,omitempty"`
	Labels      map[string]string  `yaml:"labels,omitempty"`
	MemLimit    string             `yaml:"mem_limit,omitempty"`
	CPUs        float64            `yaml:"cpus,omitempty"`
	Networks    []string           `yaml:"networks,omitempty"`
	Deploy      *composeDeployYAML `yaml:"deploy,omitempty"`
}

type composeDeployYAML struct {
	Replicas int `yaml:"replicas,omitempty"`
}

type composeExternalResource struct {
	External bool   `yaml:"external,omitempty"`
	Name     string `yaml:"name,omitempty"`
}

type composeFileYAML struct {
	Services map[string]composeServiceYAML      `yaml:"services"`
	Volumes  map[string]composeExternalResource `yaml:"volumes,omitempty"`
	Networks map[string]composeExternalResource `yaml:"networks,omitempty"`
}

func buildComposeApp(
	_ context.Context,
	_ *Client,
	project string,
	containers []ContainerSummary,
	inspect func(string) (*ContainerFullInspect, error),
) (*DiscoveredApp, error) {
	if len(containers) == 0 {
		return nil, errors.New("empty compose project")
	}

	type inspectedEntry struct {
		summary ContainerSummary
		info    *ContainerFullInspect
		service string
	}
	entries := make([]inspectedEntry, 0, len(containers))
	networkNames := map[string]struct{}{}
	volumeAliases := map[string]string{}
	volumes := map[string]composeExternalResource{}
	networks := map[string]composeExternalResource{}
	serviceCounts := map[string]int{}
	var warnings []string
	warned := map[string]bool{}
	addWarn := func(msg string) {
		if msg != "" && !warned[msg] {
			warned[msg] = true
			warnings = append(warnings, msg)
		}
	}

	for _, c := range containers {
		info, err := inspect(c.ID)
		if err != nil {
			continue
		}
		svcName := strings.TrimSpace(c.Labels["com.docker.compose.service"])
		if svcName == "" {
			svcName = strings.TrimPrefix(info.Name, "/")
		}
		entries = append(entries, inspectedEntry{summary: c, info: info, service: svcName})
		serviceCounts[svcName]++
		for n := range info.NetworkSettings.Networks {
			if n == project+"_default" || n == "bridge" || n == "host" || n == "none" || n == "default" {
				continue
			}
			networkNames[n] = struct{}{}
		}
		for _, m := range info.Mounts {
			if m.Type == "volume" && m.Name != "" && volumeAliases[m.Name] == "" {
				alias := sanitizeName(m.Name)
				for i := 2; ; i++ {
					if _, taken := volumes[alias]; !taken {
						break
					}
					alias = fmt.Sprintf("%s-%d", sanitizeName(m.Name), i)
				}
				volumeAliases[m.Name] = alias
				volumes[alias] = composeExternalResource{External: true, Name: m.Name}
			}
		}
	}
	if len(entries) == 0 {
		return nil, errors.New("no inspectable containers")
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].service < entries[j].service })

	netList := make([]string, 0, len(networkNames))
	for n := range networkNames {
		netList = append(netList, n)
	}
	sort.Strings(netList)
	for _, n := range netList {
		networks[n] = composeExternalResource{External: true}
	}

	composeServices := map[string]composeServiceYAML{}
	var allContainers []DiscoveredContainer
	var aggPorts []store.PortMapping
	var aggVolumes []store.VolumeMount
	portSeen := map[string]bool{}
	volumeSeen := map[string]bool{}
	statuses := map[string]int{}
	appImage := ""

	for _, ent := range entries {
		info := ent.info
		svc := composeServiceYAML{
			Image:       info.Config.Image,
			Environment: info.Config.Env,
			WorkingDir:  info.Config.WorkingDir,
			User:        info.Config.User,
			Tty:         info.Config.Tty,
			StdinOpen:   info.Config.OpenStdin,
			Privileged:  info.HostConfig.Privileged,
			CapAdd:      info.HostConfig.CapAdd,
			SecurityOpt: info.HostConfig.SecurityOpt,
			ExtraHosts:  info.HostConfig.ExtraHosts,
			Entrypoint:  info.Config.Entrypoint,
			Command:     info.Config.Cmd,
			Labels:      userLabels(info.Config.Labels),
		}
		svc.Restart = composeRestartPolicy(info.HostConfig.RestartPolicy.Name, info.HostConfig.RestartPolicy.MaximumRetryCount)
		if info.HostConfig.Memory > 0 {
			svc.MemLimit = fmt.Sprintf("%dm", info.HostConfig.Memory/(1024*1024))
		}
		if info.HostConfig.NanoCpus > 0 {
			svc.CPUs = float64(info.HostConfig.NanoCpus) / 1e9
		}
		if len(svc.Labels) == 0 {
			svc.Labels = nil
		}

		svc.Ports = composePorts(info.HostConfig.PortBindings)

		for _, m := range info.Mounts {
			switch m.Type {
			case "volume":
				if alias := volumeAliases[m.Name]; alias != "" {
					vol := alias + ":" + m.Destination
					if !m.RW {
						vol += ":ro"
					}
					svc.Volumes = append(svc.Volumes, vol)
				}
			case "bind":
				vol := m.Source + ":" + m.Destination
				if !m.RW {
					vol += ":ro"
				}
				svc.Volumes = append(svc.Volumes, vol)
			case "tmpfs":
				addWarn(fmt.Sprintf("tmpfs 挂载 %s 不会被保留", m.Destination))
			}
		}

		for n := range info.NetworkSettings.Networks {
			if _, ok := networks[n]; ok {
				svc.Networks = append(svc.Networks, n)
			}
		}
		sort.Strings(svc.Networks)
		if len(svc.Networks) > 0 {
			// A service with an explicit networks list loses the implicit default network;
			// attach the new stack's default network as well so intra-stack DNS keeps working.
			svc.Networks = append([]string{"default"}, svc.Networks...)
			networks["default"] = composeExternalResource{}
		}

		if count := serviceCounts[ent.service]; count > 1 {
			svc.Deploy = &composeDeployYAML{Replicas: count}
		}

		composeServices[ent.service] = svc
		allContainers = append(allContainers, DiscoveredContainer{
			ID:      info.ID,
			Name:    strings.TrimPrefix(info.Name, "/"),
			Image:   info.Config.Image,
			State:   info.State.Status,
			Service: ent.service,
		})
		statuses[strings.ToLower(info.State.Status)]++
		if appImage == "" {
			appImage = info.Config.Image
		}
		if info.HostConfig.NetworkMode == "host" || strings.HasPrefix(info.HostConfig.NetworkMode, "container:") {
			addWarn(fmt.Sprintf("容器 %s 使用了 %s 网络模式，迁移后将使用 tinyPass 默认网络", ent.service, info.HostConfig.NetworkMode))
		}
		if ps, pws := appPorts(info.HostConfig.PortBindings); true {
			for _, w := range pws {
				addWarn(w)
			}
			for _, pm := range ps {
				key := fmt.Sprintf("%d:%d/%s", pm.HostPort, pm.ContainerPort, pm.Protocol)
				if !portSeen[key] {
					portSeen[key] = true
					aggPorts = append(aggPorts, pm)
				}
			}
		}
		for _, vm := range volumeMountsFrom(info.Mounts, nil) {
			key := fmt.Sprintf("%s|%s|%s|%t", vm.Type, vm.Source, vm.Target, vm.ReadOnly)
			if !volumeSeen[key] {
				volumeSeen[key] = true
				aggVolumes = append(aggVolumes, vm)
			}
		}
	}
	sort.Slice(allContainers, func(i, j int) bool { return allContainers[i].Name < allContainers[j].Name })

	doc := composeFileYAML{Services: composeServices}
	if len(volumes) > 0 {
		doc.Volumes = volumes
	}
	if len(networks) > 0 {
		doc.Networks = networks
	}
	raw, err := yaml.Marshal(&doc)
	if err != nil {
		return nil, err
	}

	var ids []string
	for _, ent := range entries {
		ids = append(ids, ent.info.ID)
	}

	runningCount := statuses["running"]
	totalCount := len(entries)
	status := "stopped"
	switch {
	case runningCount == totalCount:
		status = "running"
	case runningCount > 0:
		status = "partial"
	}

	return &DiscoveredApp{
		Key:            "compose:" + project,
		Kind:           "compose",
		Name:           project,
		Status:         status,
		Image:          appImage,
		ServiceCount:   len(composeServices),
		Containers:     allContainers,
		ComposeYAML:    string(raw),
		Ports:          aggPorts,
		Volumes:        aggVolumes,
		Warnings:       warnings,
		ContainerIDs:   ids,
		ComposeProject: project,
	}, nil
}

func buildContainerApp(c ContainerSummary, info *ContainerFullInspect) *DiscoveredApp {
	name := strings.TrimPrefix(info.Name, "/")
	if name == "" && len(c.Names) > 0 {
		name = strings.TrimPrefix(c.Names[0], "/")
	}
	if name == "" {
		name = "container-" + shortID(c.ID)
	}
	var warnings []string
	ports, portWarnings := appPorts(info.HostConfig.PortBindings)
	warnings = append(warnings, portWarnings...)

	volumes := volumeMountsFrom(info.Mounts, &warnings)

	var cmd string
	if len(info.Config.Entrypoint) > 0 || len(info.Config.Cmd) > 0 {
		argv := append(append([]string{}, info.Config.Entrypoint...), info.Config.Cmd...)
		cmd = "exec " + shellJoin(argv)
	}
	if info.HostConfig.NetworkMode == "host" || strings.HasPrefix(info.HostConfig.NetworkMode, "container:") {
		warnings = append(warnings, fmt.Sprintf("容器使用了 %s 网络模式，迁移后将使用 tinyPass 默认网络", info.HostConfig.NetworkMode))
	}
	if info.HostConfig.Privileged {
		warnings = append(warnings, "特权模式 (privileged) 不会被保留")
	}
	if len(info.HostConfig.CapAdd) > 0 || len(info.HostConfig.SecurityOpt) > 0 {
		warnings = append(warnings, "CapAdd / SecurityOpt 安全选项不会被保留")
	}

	status := "stopped"
	if info.State.Running || strings.EqualFold(info.State.Status, "running") {
		status = "running"
	}
	return &DiscoveredApp{
		Key:           "container:" + info.ID,
		Kind:          "container",
		Name:          name,
		Status:        status,
		Image:         info.Config.Image,
		ServiceCount:  1,
		Containers:    []DiscoveredContainer{{ID: info.ID, Name: name, Image: info.Config.Image, State: status}},
		EnvVars:       strings.Join(info.Config.Env, "\n"),
		Volumes:       volumes,
		Ports:         ports,
		Command:       cmd,
		Workdir:       info.Config.WorkingDir,
		Replicas:      1,
		CPULimit:      float64(info.HostConfig.NanoCpus) / 1e9,
		MemLimitMB:    info.HostConfig.Memory / (1024 * 1024),
		RestartPolicy: mapRestartPolicy(info.HostConfig.RestartPolicy.Name),
		CustomLabels:  userLabels(info.Config.Labels),
		Warnings:      warnings,
		ContainerIDs:  []string{info.ID},
	}
}

func buildSwarmApp(ctx context.Context, c *Client, ss SwarmServiceSummary) *DiscoveredApp {
	spec := ss.Spec
	if spec == nil {
		return nil
	}
	name := asString(spec["Name"])
	if name == "" {
		name = "service-" + shortID(ss.ID)
	}
	taskTemplate := asMap(spec["TaskTemplate"])
	containerSpec := asMap(taskTemplate["ContainerSpec"])
	image := asString(containerSpec["Image"])
	if image == "" {
		return nil
	}

	var warnings []string
	var command string
	csCommand := asStringSlice(containerSpec["Command"])
	csArgs := asStringSlice(containerSpec["Args"])

	switch {
	case len(csCommand) > 0:
		command = "exec " + shellJoin(append(append([]string{}, csCommand...), csArgs...))
	case len(csArgs) > 0:
		// Swarm keeps the image entrypoint when only Args are set; resolve it so the
		// resulting tinyPass command preserves the exact effective argv.
		entry := []string(nil)
		if imgCfg, err := c.InspectImage(ctx, image); err == nil && imgCfg != nil {
			entry = imgCfg.Config.Entrypoint
		} else {
			warnings = append(warnings, "无法读取镜像默认 Entrypoint，迁移后启动命令可能缺少 Entrypoint")
		}
		command = "exec " + shellJoin(append(append([]string{}, entry...), csArgs...))
	}

	// Mounts
	volumes := make([]store.VolumeMount, 0)
	if mounts, ok := containerSpec["Mounts"].([]any); ok {
		for _, raw := range mounts {
			m := asMap(raw)
			if m == nil {
				continue
			}
			typ := strings.ToLower(asString(m["Type"]))
			if typ != "bind" {
				typ = "volume"
			}
			src := asString(m["Source"])
			tgt := asString(m["Target"])
			if src == "" || tgt == "" {
				continue
			}
			volumes = append(volumes, store.VolumeMount{
				Type:     typ,
				Source:   src,
				Target:   tgt,
				ReadOnly: asBool(m["ReadOnly"]),
			})
		}
	}

	// Ports
	var ports []store.PortMapping
	if ep := asMap(spec["EndpointSpec"]); ep != nil {
		if rawPorts, ok := ep["Ports"].([]any); ok {
			for _, raw := range rawPorts {
				pm := asMap(raw)
				if pm == nil {
					continue
				}
				proto := strings.ToLower(asString(pm["Protocol"]))
				if proto != "udp" {
					proto = "tcp"
				}
				publish := strings.ToLower(asString(pm["PublishMode"]))
				if publish != "host" {
					publish = "ingress"
				}
				ports = append(ports, store.PortMapping{
					HostPort:      int(asFloat(pm["PublishedPort"])),
					ContainerPort: int(asFloat(pm["TargetPort"])),
					Protocol:      proto,
					PublishMode:   publish,
				})
			}
		}
	}
	sort.Slice(ports, func(i, j int) bool {
		if ports[i].HostPort != ports[j].HostPort {
			return ports[i].HostPort < ports[j].HostPort
		}
		return ports[i].ContainerPort < ports[j].ContainerPort
	})

	// Resources
	var cpuLimit float64
	var memLimitMB int64
	if resources := asMap(taskTemplate["Resources"]); resources != nil {
		if limits := asMap(resources["Limits"]); limits != nil {
			cpuLimit = asFloat(limits["NanoCPUs"]) / 1e9
			memLimitMB = int64(asFloat(limits["MemoryBytes"])) / (1024 * 1024)
		}
	}
	// Restart policy
	restart := "any"
	if rp := asMap(taskTemplate["RestartPolicy"]); rp != nil {
		restart = mapRestartPolicy(asString(rp["Condition"]))
	}
	// Replicas
	replicas := 1
	if mode := asMap(spec["Mode"]); mode != nil {
		if rep := asMap(mode["Replicated"]); rep != nil {
			if n := int(asFloat(rep["Replicas"])); n > 0 {
				replicas = n
			}
		}
	}
	// User labels: merge service labels and container labels, dropping daemon internals.
	labels := map[string]string{}
	for k, v := range asStringMap(spec["Labels"]) {
		if !isInternalLabel(k) {
			labels[k] = v
		}
	}
	for k, v := range asStringMap(containerSpec["Labels"]) {
		if !isInternalLabel(k) {
			labels[k] = v
		}
	}

	status := "running"
	if replicas == 0 {
		status = "stopped"
	}

	return &DiscoveredApp{
		Key:            "swarm:" + ss.ID,
		Kind:           "swarm",
		Name:           name,
		Status:         status,
		Image:          image,
		ServiceCount:   1,
		Containers:     []DiscoveredContainer{},
		EnvVars:        strings.Join(asStringSlice(containerSpec["Env"]), "\n"),
		Volumes:        volumes,
		Ports:          ports,
		Command:        command,
		Workdir:        asString(containerSpec["Dir"]),
		Replicas:       replicas,
		CPULimit:       cpuLimit,
		MemLimitMB:     memLimitMB,
		RestartPolicy:  restart,
		CustomLabels:   emptyToNil(labels),
		Warnings:       warnings,
		SwarmServiceID: ss.ID,
		SwarmName:      name,
	}
}

// ---- Conversion to a tinyPass Service ----

// ServiceFromDiscoveredApp builds a store.Service definition from a discovered workload.
func ServiceFromDiscoveredApp(app *DiscoveredApp, projectID, environmentID, nodeID, name string) *store.Service {
	svc := &store.Service{
		ProjectID:     projectID,
		EnvironmentID: environmentID,
		NodeID:        nodeID,
		Name:          name,
		ZeroDowntime:  false,
		UpdateOrder:   "stop-first",
	}
	if app.Kind == "compose" {
		svc.Type = "compose"
		svc.SourceType = "raw_compose"
		svc.ComposeYAML = app.ComposeYAML
		return svc
	}
	svc.Type = "app"
	svc.SourceType = "image"
	svc.Image = app.Image
	svc.EnvVars = app.EnvVars
	svc.Volumes = app.Volumes
	svc.Ports = app.Ports
	svc.Command = app.Command
	svc.Workdir = app.Workdir
	svc.Replicas = app.Replicas
	if svc.Replicas <= 0 {
		svc.Replicas = 1
	}
	svc.CPULimit = app.CPULimit
	svc.MemLimitMB = app.MemLimitMB
	svc.RestartPolicy = app.RestartPolicy
	if svc.RestartPolicy == "" {
		svc.RestartPolicy = "any"
	}
	if len(app.CustomLabels) > 0 {
		svc.CustomLabels = app.CustomLabels
	}
	return svc
}

// ---- Removal of original workload ----

// RemoveDiscoveredApp stops and removes the original workload so tinyPass can take over.
// Named volumes and bind mounts are deliberately preserved so no application data is lost.
func (e *Executor) RemoveDiscoveredApp(ctx context.Context, app *DiscoveredApp) error {
	if app == nil {
		return errors.New("missing app")
	}
	switch app.Kind {
	case "swarm":
		id := app.SwarmServiceID
		if id == "" {
			id = app.SwarmName
		}
		if id == "" {
			return errors.New("missing swarm service id")
		}
		if err := e.client.RemoveSwarmService(ctx, id); err != nil {
			return err
		}
		// Wait for replica tasks to disappear so published ports are released before redeploy.
		for i := 0; i < 20; i++ {
			tasks, err := e.client.ListSwarmServiceTasks(ctx, id)
			if err != nil || len(tasks) == 0 {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-sleepCtx(ctx, 500):
			}
		}
		return nil
	case "container", "compose":
		ids := app.ContainerIDs
		if len(ids) == 0 {
			return errors.New("missing container ids")
		}
		var errs []string
		for _, id := range ids {
			_ = e.client.StopContainer(ctx, id, 10)
			if err := e.client.RemoveContainer(ctx, id, true); err != nil {
				if !isDockerNotFound(err) {
					errs = append(errs, err.Error())
				}
			}
		}
		if len(errs) > 0 {
			return errors.New(strings.Join(errs, "; "))
		}
		return nil
	default:
		return fmt.Errorf("unsupported app kind %q", app.Kind)
	}
}

func isDockerNotFound(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such container") || strings.Contains(msg, "(404)")
}

func sleepCtx(ctx context.Context, ms int) <-chan struct{} {
	ch := make(chan struct{})
	go func() {
		timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
		close(ch)
	}()
	return ch
}

// ---- Helpers ----

func shellJoin(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func mapRestartPolicy(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "always", "unless-stopped":
		return "any"
	case "on-failure":
		return "on-failure"
	case "", "no", "none":
		return "none"
	default:
		return "any"
	}
}

func composeRestartPolicy(name string, maxRetry int) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "always":
		return "always"
	case "unless-stopped":
		return "unless-stopped"
	case "on-failure":
		if maxRetry > 0 {
			return fmt.Sprintf("on-failure:%d", maxRetry)
		}
		return "on-failure"
	default:
		return ""
	}
}

func appPorts(bindings map[string][]struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}) ([]store.PortMapping, []string) {
	var ports []store.PortMapping
	var warnings []string
	if len(bindings) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(bindings))
	for k := range bindings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		cport, proto := splitPortProto(key)
		if cport <= 0 {
			continue
		}
		for _, b := range bindings[key] {
			hport, _ := strconv.Atoi(strings.TrimSpace(b.HostPort))
			if hport <= 0 {
				warnings = append(warnings, fmt.Sprintf("容器端口 %d 使用随机宿主机端口，迁移后不会保留随机映射", cport))
				continue
			}
			ports = append(ports, store.PortMapping{
				HostPort:      hport,
				ContainerPort: cport,
				Protocol:      proto,
				PublishMode:   "ingress",
			})
		}
	}
	return ports, warnings
}

func composePorts(bindings map[string][]struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}) []string {
	var out []string
	if len(bindings) == 0 {
		return nil
	}
	keys := make([]string, 0, len(bindings))
	for k := range bindings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		cport, proto := splitPortProto(key)
		if cport <= 0 {
			continue
		}
		suffix := fmt.Sprintf("%d", cport)
		if proto != "tcp" {
			suffix += "/" + proto
		}
		for _, b := range bindings[key] {
			hostPort := strings.TrimSpace(b.HostPort)
			hostIP := strings.TrimSpace(b.HostIP)
			switch {
			case hostPort == "" || hostPort == "0":
				out = append(out, suffix)
			case hostIP != "" && hostIP != "0.0.0.0" && hostIP != "::":
				out = append(out, fmt.Sprintf("%s:%s:%s", hostIP, hostPort, suffix))
			default:
				out = append(out, fmt.Sprintf("%s:%s", hostPort, suffix))
			}
		}
	}
	return out
}

func splitPortProto(key string) (int, string) {
	proto := "tcp"
	portPart := key
	if i := strings.Index(key, "/"); i >= 0 {
		portPart = key[:i]
		proto = strings.ToLower(key[i+1:])
	}
	if proto != "udp" {
		proto = "tcp"
	}
	p, _ := strconv.Atoi(portPart)
	return p, proto
}

func volumeMountsFrom(mounts []struct {
	Type        string `json:"Type"`
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	RW          bool   `json:"RW"`
}, warnings *[]string) []store.VolumeMount {
	out := make([]store.VolumeMount, 0, len(mounts))
	for _, m := range mounts {
		switch m.Type {
		case "volume":
			src := m.Name
			if src == "" {
				src = m.Source
			}
			if src == "" || m.Destination == "" {
				continue
			}
			out = append(out, store.VolumeMount{Type: "volume", Source: src, Target: m.Destination, ReadOnly: !m.RW})
		case "bind":
			if m.Source == "" || m.Destination == "" {
				continue
			}
			out = append(out, store.VolumeMount{Type: "bind", Source: m.Source, Target: m.Destination, ReadOnly: !m.RW})
		case "tmpfs":
			if warnings != nil {
				*warnings = append(*warnings, fmt.Sprintf("tmpfs 挂载 %s 不会被保留", m.Destination))
			}
		}
	}
	return out
}

func isInternalLabel(k string) bool {
	lower := strings.ToLower(k)
	if lower == "tinypass.managed" || strings.HasPrefix(lower, "tinypass.") {
		return true
	}
	for _, prefix := range []string{"com.docker.", "org.opencontainers.", "io.docker.", "io.buildkit.", "org.label-schema."} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func userLabels(labels map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range labels {
		if isInternalLabel(k) {
			continue
		}
		out[k] = v
	}
	return emptyToNil(out)
}

func emptyToNil(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	return m
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}

func asFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case uint64:
		return float64(n)
	case string:
		f, _ := strconv.ParseFloat(n, 64)
		return f
	}
	return 0
}

func asStringMap(v any) map[string]string {
	out := map[string]string{}
	if m, ok := v.(map[string]any); ok {
		for k, val := range m {
			if s, ok := val.(string); ok {
				out[k] = s
			}
		}
	}
	return out
}

func asStringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		if ss, ok2 := v.([]string); ok2 {
			return append([]string{}, ss...)
		}
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}
