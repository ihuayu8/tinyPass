package docker

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/tinypass/tinypass/internal/store"
)

var safeSlugRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func sanitizeName(s string) string {
	out := strings.ToLower(safeSlugRe.ReplaceAllString(strings.TrimSpace(s), "-"))
	out = strings.Trim(out, "-.")
	if out == "" {
		return "svc"
	}
	return out
}

// ParseEnvLines parses KEY=VALUE lines into a clean slice of "KEY=VALUE" entries.
func ParseEnvLines(raw string) []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.Contains(trimmed, "=") {
			out = append(out, trimmed)
		}
	}
	return out
}

// DeployOptions customizes a deployment (private registry auth, rollback image override, config mounts, ready callback).
type DeployOptions struct {
	RegistryAuth      *RegistryAuth
	ComposeRegistries []RegistryAuth
	OverrideImageTag  string
	ConfigMounts      []ResolvedConfigMount
	OnContainerReady  func(newContainerID string) error
}

var (
	swarmTaskReadyTimeout      = 120 * time.Second
	swarmTaskRunningProbeGrace = 20 * time.Second
	swarmTaskPollInterval      = 1500 * time.Millisecond
	swarmTaskAuthFailMinWait   = 15 * time.Second
)

// Executor orchestrates Docker Swarm services (for App & Database workloads) and Docker Compose stacks.
type Executor struct {
	client      *Client
	dataDir     string
	networkName string
}

func NewExecutor(client *Client, dataDir, networkName string) *Executor {
	return &Executor{
		client:      client,
		dataDir:     dataDir,
		networkName: networkName,
	}
}

func (e *Executor) Client() *Client {
	return e.client
}

// SanitizeServiceDNSName normalizes a service name into a valid internal Docker DNS alias.
func SanitizeServiceDNSName(name string) string {
	return sanitizeName(name)
}

// ContainerNameForService returns the deterministic Docker Swarm Service name for an App/Database service.
func ContainerNameForService(svc *store.Service) string {
	shortID := svc.ID
	if len(shortID) > 8 {
		shortID = strings.ToLower(shortID[len(shortID)-8:])
	}
	return fmt.Sprintf("tp-%s-%s", sanitizeName(svc.Name), shortID)
}

// InternalDNSAliasesForService returns the deduplicated list of internal DNS hostnames
// registered for a tinyPass service on the shared Swarm overlay network.
func InternalDNSAliasesForService(svc *store.Service) []string {
	if svc == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	add(sanitizeName(svc.Name))
	add(ContainerNameForService(svc))
	if svc.CustomLabels != nil {
		add(svc.CustomLabels["tinypass.stack_alias"])
	}
	return out
}

// ComposeProjectName returns the deterministic Docker Compose project name for a service.
func ComposeProjectName(svc *store.Service) string {
	return composeProjectName(svc)
}

func composeProjectName(svc *store.Service) string {
	shortID := svc.ID
	if len(shortID) > 8 {
		shortID = strings.ToLower(shortID[len(shortID)-8:])
	}
	return fmt.Sprintf("tp-%s-%s", sanitizeName(svc.Name), shortID)
}

// Deploy deploys an App/Database as a native Docker Swarm Service, or a Compose stack via docker compose.
func (e *Executor) Deploy(ctx context.Context, svc *store.Service, deploymentID string, opts DeployOptions, logFn func(string)) (string, string, string, error) {
	if err := e.client.Ping(ctx); err != nil {
		return "", "", "", fmt.Errorf("docker engine unreachable: %w", err)
	}
	if svc.Type == "compose" {
		return e.deployCompose(ctx, svc, opts, logFn)
	}
	return e.deploySwarmService(ctx, svc, deploymentID, opts, logFn)
}

func (e *Executor) deploySwarmService(ctx context.Context, svc *store.Service, deploymentID string, opts DeployOptions, logFn func(string)) (string, string, string, error) {
	logFn("==> Ensuring Docker Swarm mode is active ...")
	if err := e.client.EnsureSwarm(ctx); err != nil {
		return "", "", "", err
	}
	overlayNet, err := e.client.EnsureOverlayNetwork(ctx, e.networkName)
	if err != nil {
		return "", "", "", err
	}

	imageTag := strings.TrimSpace(svc.Image)
	commitSHA := ""

	var regAuth *RegistryAuth
	if opts.OverrideImageTag != "" {
		imageTag = opts.OverrideImageTag
		regAuth = opts.RegistryAuth.Normalized(imageTag)
		logFn(fmt.Sprintf("==> Swarm rollback: re-deploying historical image %s ...", imageTag))
	} else {
		switch svc.SourceType {
		case "git":
			if strings.TrimSpace(svc.GitURL) == "" {
				return "", "", "", fmt.Errorf("git_url is required for git deployments")
			}
			shortDep := deploymentID
			if len(shortDep) > 8 {
				shortDep = strings.ToLower(shortDep[len(shortDep)-8:])
			}
			imageTag = fmt.Sprintf("tinypass/%s:%s", sanitizeName(svc.Name), shortDep)
			sha, err := e.buildFromGit(ctx, svc, imageTag, logFn)
			if err != nil {
				return "", "", "", err
			}
			commitSHA = sha
		default:
			if imageTag == "" {
				return "", "", "", fmt.Errorf("image is required for image deployments")
			}
			regAuth = opts.RegistryAuth.Normalized(imageTag)
			if regAuth != nil {
				logFn(fmt.Sprintf("==> Pulling private image %s (registry: %s, user: %s) ...", imageTag, regAuth.ServerAddress, regAuth.Username))
			} else {
				logFn(fmt.Sprintf("==> Pulling image %s ...", imageTag))
			}
			if err := e.client.PullImageWithAuth(ctx, imageTag, regAuth, logFn); err != nil {
				// Locally built images (common for migrated docker run / compose workloads) are not
				// available in any registry. Fall back to the local image if the daemon already has it.
				if e.client.ImageExists(ctx, imageTag) {
					logFn(fmt.Sprintf("[warn] Image pull failed (%v), using local image %s", err, imageTag))
					if isRegistryAuthError(err.Error()) {
						logFn("[warn] Registry authentication failed; Swarm worker nodes without this local image may fail to pull it")
					}
				} else {
					return "", "", "", err
				}
			}
		}
	}

	swarmSvcName := ContainerNameForService(svc)

	// Clean up any legacy standalone non-Swarm container with the same name so Swarm owns it cleanly
	if oldC, err := e.client.InspectContainer(ctx, swarmSvcName); err == nil && oldC != nil {
		if oldC.Config.Labels["com.docker.swarm.service.id"] == "" {
			logFn(fmt.Sprintf("==> Migrating legacy standalone container %s to Docker Swarm ...", swarmSvcName))
			_ = e.client.StopContainer(ctx, oldC.ID, 5)
			_ = e.client.RemoveContainer(ctx, oldC.ID, true)
		}
	}

	// Build Swarm Mounts (Named Volumes + Host Bind Mounts + File Mounts)
	_, inDockerErr := os.Stat("/.dockerenv")
	runningInContainer := inDockerErr == nil
	absDataDir, _ := filepath.Abs(e.dataDir)

	var mounts []SwarmServiceMount
	mountTargetSeen := map[string]bool{}
	for _, v := range svc.Volumes {
		src := strings.TrimSpace(v.Source)
		tgt := strings.TrimSpace(v.Target)
		if src == "" || tgt == "" || mountTargetSeen[tgt] {
			continue
		}
		mType := v.Type
		if mType != "bind" {
			mType = "volume"
		} else {
			if absSrc, err := filepath.Abs(src); err == nil {
				src = absSrc
			}
			// Only auto-create missing host directories when running directly on the host
			// or inside the shared dataDir mount; avoid creating dummy paths inside the container
			// rootfs or clobbering existing host file bind mounts.
			if !runningInContainer || (absDataDir != "" && strings.HasPrefix(src, absDataDir)) {
				if _, err := os.Stat(src); os.IsNotExist(err) {
					_ = os.MkdirAll(src, 0o755)
				}
			}
		}
		mountTargetSeen[tgt] = true
		mounts = append(mounts, SwarmServiceMount{
			Type:     mType,
			Source:   src,
			Target:   tgt,
			ReadOnly: v.ReadOnly,
		})
	}

	var swarmConfigs []SwarmConfigMount
	var swarmSecrets []SwarmSecretMount
	activeConfigIDs := map[string]bool{}
	activeSecretIDs := map[string]bool{}
	seenTargetPaths := map[string]bool{}

	// 1. Mount referenced ConfigMaps & Secrets via Docker Swarm native Config/Secret objects
	//    (automatically replicated via Swarm Raft across ALL Manager & Worker nodes).
	for _, cm := range opts.ConfigMounts {
		targetPath := strings.TrimSpace(cm.TargetPath)
		if targetPath == "" || seenTargetPaths[targetPath] {
			continue
		}
		seenTargetPaths[targetPath] = true
		objLabels := map[string]string{
			"tinypass.managed":           "true",
			"tinypass.service_id":        svc.ID,
			"tinypass.configmap_id":      cm.ConfigMapID,
			"tinypass.configmap_version": fmt.Sprintf("%d", cm.Version),
		}
		if cm.Kind == "secret" {
			objName := swarmConfigObjectName("sec", svc.ID, fmt.Sprintf("%s-%s-v%d", cm.ConfigMapName, cm.Key, cm.Version), cm.Content)
			secID, serr := e.client.EnsureSwarmSecret(ctx, objName, cm.Content, objLabels)
			if serr != nil {
				return "", imageTag, commitSHA, fmt.Errorf("mount secret %s/%s: %w", cm.ConfigMapName, cm.Key, serr)
			}
			activeSecretIDs[secID] = true
			swarmSecrets = append(swarmSecrets, SwarmSecretMount{
				SecretID:   secID,
				SecretName: objName,
				File: SwarmConfigFileTarget{
					Name: targetPath,
					UID:  "0",
					GID:  "0",
					Mode: ParseFileMode(cm.FileMode, 0o600),
				},
			})
		} else {
			objName := swarmConfigObjectName("cm", svc.ID, fmt.Sprintf("%s-%s-v%d", cm.ConfigMapName, cm.Key, cm.Version), cm.Content)
			cfgID, cerr := e.client.EnsureSwarmConfig(ctx, objName, cm.Content, objLabels)
			if cerr != nil {
				return "", imageTag, commitSHA, fmt.Errorf("mount configmap %s/%s: %w", cm.ConfigMapName, cm.Key, cerr)
			}
			activeConfigIDs[cfgID] = true
			swarmConfigs = append(swarmConfigs, SwarmConfigMount{
				ConfigID:   cfgID,
				ConfigName: objName,
				File: SwarmConfigFileTarget{
					Name: targetPath,
					UID:  "0",
					GID:  "0",
					Mode: ParseFileMode(cm.FileMode, 0o644),
				},
			})
		}
	}
	if len(opts.ConfigMounts) > 0 {
		logFn(fmt.Sprintf("==> Synced %d ConfigMap/Secret file mount(s) to Docker Swarm Raft", len(swarmConfigs)+len(swarmSecrets)))
	}

	// 2. Upgrade legacy inline File Mounts to Swarm native Configs so multi-node Swarm workers
	//    never fail with missing local host bind paths (falling back to local bind only if Swarm config fails).
	if len(svc.FileMounts) > 0 {
		for idx, fm := range svc.FileMounts {
			targetPath := strings.TrimSpace(fm.MountPath)
			if targetPath == "" || seenTargetPaths[targetPath] {
				continue
			}
			seenTargetPaths[targetPath] = true
			objName := swarmConfigObjectName("fm", svc.ID, fmt.Sprintf("%d-%s", idx, filepath.Base(targetPath)), fm.Content)
			objLabels := map[string]string{
				"tinypass.managed":    "true",
				"tinypass.service_id": svc.ID,
				"tinypass.file_mount": "true",
			}
			if cfgID, cerr := e.client.EnsureSwarmConfig(ctx, objName, fm.Content, objLabels); cerr == nil && cfgID != "" {
				activeConfigIDs[cfgID] = true
				swarmConfigs = append(swarmConfigs, SwarmConfigMount{
					ConfigID:   cfgID,
					ConfigName: objName,
					File: SwarmConfigFileTarget{
						Name: targetPath,
						UID:  "0",
						GID:  "0",
						Mode: 0o644,
					},
				})
				continue
			}
			// Fallback to local bind mount if Swarm config creation is unavailable
			filesDir := filepath.Join(e.dataDir, "files", svc.ID)
			if absDir, err := filepath.Abs(filesDir); err == nil {
				filesDir = absDir
			}
			_ = os.MkdirAll(filesDir, 0o755)
			base := sanitizeName(filepath.Base(targetPath))
			hostFile := filepath.Join(filesDir, fmt.Sprintf("%d-%s", idx, base))
			if err := os.WriteFile(hostFile, []byte(fm.Content), 0o644); err != nil {
				return "", imageTag, commitSHA, fmt.Errorf("write file mount %s: %w", targetPath, err)
			}
			mounts = append(mounts, SwarmServiceMount{
				Type:     "bind",
				Source:   hostFile,
				Target:   targetPath,
				ReadOnly: true,
			})
		}
	}

	// Build Swarm EndpointSpec Published Ports (deduplicated so Swarm never rejects duplicate published ports)
	var ports []SwarmPortConfig
	portSeen := map[string]bool{}
	hostPortSeen := map[string]bool{}
	for _, p := range svc.Ports {
		if p.ContainerPort <= 0 {
			continue
		}
		proto := p.Protocol
		if proto != "udp" {
			proto = "tcp"
		}
		pubMode := p.PublishMode
		if pubMode != "host" {
			pubMode = "ingress"
		}
		pairKey := fmt.Sprintf("%d:%d/%s", p.HostPort, p.ContainerPort, proto)
		if portSeen[pairKey] {
			continue
		}
		if p.HostPort > 0 {
			hpKey := fmt.Sprintf("%d/%s", p.HostPort, proto)
			if hostPortSeen[hpKey] {
				continue
			}
			hostPortSeen[hpKey] = true
		}
		portSeen[pairKey] = true
		ports = append(ports, SwarmPortConfig{
			Protocol:      proto,
			TargetPort:    p.ContainerPort,
			PublishedPort: p.HostPort,
			PublishMode:   pubMode,
		})
	}

	labels := map[string]string{}
	for k, v := range svc.CustomLabels {
		if strings.TrimSpace(k) != "" {
			labels[strings.TrimSpace(k)] = v
		}
	}
	// Always stamp authoritative tinyPass management labels last so user labels cannot override them.
	labels["tinypass.managed"] = "true"
	labels["tinypass.service_id"] = svc.ID
	labels["tinypass.project_id"] = svc.ProjectID
	labels["tinypass.service"] = svc.Name
	labels["tinypass.deployment_id"] = deploymentID

	primaryAliases := InternalDNSAliasesForService(svc)
	primaryNetTarget := e.client.ResolveSwarmNetworkTarget(ctx, overlayNet)

	var extraNetworks []SwarmNetworkAttachment
	attachedNetNames := []string{overlayNet}
	seenExtraTarget := map[string]bool{
		overlayNet:       true,
		primaryNetTarget: true,
	}

	// If both "<network>" and "<network>-overlay" exist from an earlier bridge->overlay migration,
	// attach to all existing managed Swarm overlay networks so every service can resolve peers by DNS
	// without requiring unrelated existing services (like databases) to be restarted.
	for _, mn := range e.client.ListManagedOverlayNetworks(ctx, e.networkName) {
		if mn.Name == overlayNet {
			continue
		}
		tgt := e.client.ResolveSwarmNetworkTarget(ctx, mn.Name)
		if tgt == "" || seenExtraTarget[tgt] || seenExtraTarget[mn.Name] {
			continue
		}
		seenExtraTarget[tgt] = true
		seenExtraTarget[mn.Name] = true
		attachedNetNames = append(attachedNetNames, mn.Name)
		extraNetworks = append(extraNetworks, SwarmNetworkAttachment{
			Target:  tgt,
			Aliases: primaryAliases,
		})
	}

	if stackNetName := strings.TrimSpace(svc.CustomLabels["tinypass.stack_network"]); stackNetName != "" && stackNetName != overlayNet {
		if stackOverlay, sErr := e.client.EnsureOverlayNetwork(ctx, stackNetName); sErr == nil && stackOverlay != "" {
			stackTarget := e.client.ResolveSwarmNetworkTarget(ctx, stackOverlay)
			if !seenExtraTarget[stackTarget] && !seenExtraTarget[stackOverlay] {
				seenExtraTarget[stackTarget] = true
				seenExtraTarget[stackOverlay] = true
				attachedNetNames = append(attachedNetNames, stackOverlay)
				extraNetworks = append(extraNetworks, SwarmNetworkAttachment{
					Target:  stackTarget,
					Aliases: primaryAliases,
				})
			}
		} else if sErr != nil {
			logFn("[warn] stack overlay network " + stackNetName + ": " + sErr.Error())
		}
	}

	replicas := svc.Replicas
	if replicas <= 0 {
		replicas = 1
	}

	order := svc.UpdateOrder
	if svc.Type == "database" || !svc.ZeroDowntime {
		order = "stop-first"
	} else if order == "" {
		order = "start-first"
	}

	cmdSlice := parseSwarmCommand(svc.Command)

	spec := SwarmDeploySpec{
		Name:                swarmSvcName,
		Image:               imageTag,
		Env:                 ParseEnvLines(svc.EnvVars),
		Command:             cmdSlice,
		Workdir:             strings.TrimSpace(svc.Workdir),
		Labels:              labels,
		Mounts:              mounts,
		Configs:             swarmConfigs,
		Secrets:             swarmSecrets,
		Ports:               ports,
		Network:             primaryNetTarget,
		NetworkAliases:      primaryAliases,
		ExtraNetworks:       extraNetworks,
		Replicas:            replicas,
		UpdateOrder:         order,
		CPULimit:            svc.CPULimit,
		CPUReservation:      svc.CPUReservation,
		MemLimitBytes:       svc.MemLimitMB * 1024 * 1024,
		MemReservationBytes: svc.MemReservationMB * 1024 * 1024,
		RestartCondition:    svc.RestartPolicy,
	}

	authNote := ""
	if regAuth != nil {
		authNote = fmt.Sprintf(", registry_auth: %s", regAuth.ServerAddress)
	}
	logFn(fmt.Sprintf("==> Deploying Docker Swarm Service %s (replicas: %d, order: %s, network: %s, dns: %s%s) ...",
		swarmSvcName, replicas, order, strings.Join(attachedNetNames, "+"), strings.Join(primaryAliases, ","), authNote))
	swarmID, updated, err := e.client.CreateOrUpdateSwarmService(ctx, spec, regAuth)
	if err != nil {
		return "", imageTag, commitSHA, err
	}
	if updated {
		logFn(fmt.Sprintf("==> Swarm rolling update initiated (service id: %.12s)", swarmID))
	} else {
		logFn(fmt.Sprintf("==> Swarm service created (service id: %.12s)", swarmID))
	}

	// Wait for at least one replica task of this deployment to enter running state (and pass optional healthcheck)
	runningCID, err := e.waitForSwarmTaskReady(ctx, svc, swarmSvcName, overlayNet, deploymentID, logFn)
	if err != nil {
		return swarmID, imageTag, commitSHA, err
	}

	if opts.OnContainerReady != nil {
		if err := opts.OnContainerReady(swarmID); err != nil {
			logFn("[warn] route sync callback: " + err.Error())
		}
	}
	// Clean up orphaned old versioned Swarm Configs/Secrets once the new deployment has converged.
	if len(activeConfigIDs) > 0 || len(activeSecretIDs) > 0 || len(svc.FileMounts) > 0 {
		e.client.PruneUnusedServiceSwarmConfigs(ctx, svc.ID, activeConfigIDs, activeSecretIDs)
	}
	logFn(fmt.Sprintf("==> Swarm service %s converged (active task container %.12s)", swarmSvcName, runningCID))
	return swarmID, imageTag, commitSHA, nil
}

func isRegistryAuthError(msg string) bool {
	m := strings.ToLower(msg)
	return strings.Contains(m, "unauthorized") ||
		strings.Contains(m, "authentication required") ||
		strings.Contains(m, "pull access denied") ||
		strings.Contains(m, "no basic auth credentials") ||
		strings.Contains(m, "invalid username/password") ||
		strings.Contains(m, "denied: requested access")
}

func isFatalImagePullError(msg string) bool {
	if isRegistryAuthError(msg) {
		return true
	}
	m := strings.ToLower(msg)
	return strings.Contains(m, "no such image") ||
		strings.Contains(m, "manifest unknown") ||
		strings.Contains(m, "manifest for ")
}

func findPublishedTCPPort(svc *store.Service, targetPort int) int {
	if svc == nil || targetPort <= 0 {
		return 0
	}
	for _, p := range svc.Ports {
		if p.ContainerPort == targetPort && p.HostPort > 0 && strings.ToLower(strings.TrimSpace(p.Protocol)) != "udp" {
			return p.HostPort
		}
	}
	return 0
}

func buildProbeTargets(ip string, probePort, publishedPort int) []string {
	var targets []string
	if ip != "" && probePort > 0 {
		targets = append(targets, net.JoinHostPort(ip, fmt.Sprintf("%d", probePort)))
	}
	if publishedPort > 0 {
		targets = append(targets, net.JoinHostPort("127.0.0.1", fmt.Sprintf("%d", publishedPort)))
	}
	return targets
}

func (e *Executor) resolveSwarmTaskIP(ctx context.Context, t SwarmTask, overlayNet string) string {
	if t.ContainerID != "" {
		if ip, err := e.client.ResolveRoutableContainerIP(ctx, t.ContainerID, overlayNet); err == nil && ip != "" {
			return ip
		}
	}
	if len(t.NetworkIPs) == 0 {
		return ""
	}
	seen := map[string]bool{}
	preferred := make([]string, 0, 3)
	for _, name := range []string{overlayNet, e.networkName, e.networkName + "-overlay"} {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		preferred = append(preferred, name)
	}
	for _, netName := range preferred {
		if ip := strings.TrimSpace(t.NetworkIPs[netName]); ip != "" {
			if e.client.EnsureSelfConnectedToNetwork(ctx, netName) == nil {
				return ip
			}
		}
	}
	remaining := make([]string, 0, len(t.NetworkIPs))
	for netName := range t.NetworkIPs {
		if seen[netName] || isNonAttachableDockerNetwork(netName) {
			continue
		}
		remaining = append(remaining, netName)
	}
	sort.Strings(remaining)
	for _, netName := range remaining {
		if ip := strings.TrimSpace(t.NetworkIPs[netName]); ip != "" {
			if e.client.EnsureSelfConnectedToNetwork(ctx, netName) == nil {
				return ip
			}
		}
	}
	return ""
}

func (e *Executor) waitForSwarmTaskReady(ctx context.Context, svc *store.Service, swarmSvcName, overlayNet, deploymentID string, logFn func(string)) (string, error) {
	timeout := swarmTaskReadyTimeout
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	deadline := time.Now().Add(timeout)
	httpClient := &http.Client{Timeout: 3 * time.Second}
	probePort := svc.HealthcheckPort
	if probePort <= 0 && len(svc.Domains) > 0 {
		probePort = svc.Domains[0].TargetPort
	}
	probePath := strings.TrimSpace(svc.HealthcheckPath)
	publishedPort := findPublishedTCPPort(svc, probePort)

	taskLogState := map[string]string{}
	rejectedPullTasks := map[string]bool{}
	var firstPullErrAt time.Time
	var lastPullErr string
	var runningSince time.Time
	var lastRunningCID string
	var lastObservedState string
	var lastObservedErr string

	logFn("==> Waiting for Docker Swarm replica task to start ...")
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		tasks, err := e.client.ListSwarmServiceTasks(ctx, swarmSvcName)
		if err == nil {
			hasRunningTask := false
			for _, t := range tasks {
				if deploymentID != "" && t.DeploymentID != "" && t.DeploymentID != deploymentID {
					continue
				}
				stateSig := t.State + "|" + t.Message + "|" + t.Err
				if taskLogState[t.ID] != stateSig {
					taskLogState[t.ID] = stateSig
					if t.Err != "" {
						logFn(fmt.Sprintf("[swarm task] slot=%d state=%s err=%s", t.Slot, t.State, t.Err))
					} else if t.State != "" && t.State != "new" && t.State != "pending" {
						msg := t.Message
						if msg != "" && !strings.EqualFold(msg, t.State) {
							logFn(fmt.Sprintf("[swarm task] slot=%d state=%s (%s)", t.Slot, t.State, msg))
						} else {
							logFn(fmt.Sprintf("[swarm task] slot=%d state=%s", t.Slot, t.State))
						}
					}
				}
				if t.State != "" {
					lastObservedState = t.State
				}
				if t.Err != "" {
					lastObservedErr = t.Err
					if (t.State == "rejected" || t.State == "failed") && isFatalImagePullError(t.Err) {
						rejectedPullTasks[t.ID] = true
						lastPullErr = t.Err
						if firstPullErrAt.IsZero() {
							firstPullErrAt = time.Now()
						}
					}
				}

				if t.DesiredState == "running" && t.State == "running" && t.ContainerID != "" {
					hasRunningTask = true
					lastRunningCID = t.ContainerID
					if runningSince.IsZero() {
						runningSince = time.Now()
					}
					// If HTTP healthcheck configured, verify readiness
					if probePath != "" && probePort > 0 {
						ip := e.resolveSwarmTaskIP(ctx, t, overlayNet)
						p := probePath
						if !strings.HasPrefix(p, "/") {
							p = "/" + p
						}
						for _, target := range buildProbeTargets(ip, probePort, publishedPort) {
							req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://%s%s", target, p), nil)
							if resp, rerr := httpClient.Do(req); rerr == nil {
								_ = resp.Body.Close()
								if resp.StatusCode < 500 {
									logFn(fmt.Sprintf("==> Swarm task HTTP healthcheck passed (%s -> %d)", p, resp.StatusCode))
									return t.ContainerID, nil
								}
							}
						}
					} else if probePort > 0 && svc.Type == "app" {
						ip := e.resolveSwarmTaskIP(ctx, t, overlayNet)
						for _, target := range buildProbeTargets(ip, probePort, publishedPort) {
							if conn, derr := net.DialTimeout("tcp", target, 2*time.Second); derr == nil {
								_ = conn.Close()
								return t.ContainerID, nil
							}
						}
						if swarmTaskRunningProbeGrace > 0 && time.Since(runningSince) >= swarmTaskRunningProbeGrace {
							logFn(fmt.Sprintf("[warn] Swarm task %.12s is running, but TCP probe on port %d did not respond within %s (continuing as running)", t.ContainerID, probePort, swarmTaskRunningProbeGrace.Round(time.Second)))
							return t.ContainerID, nil
						}
					} else {
						return t.ContainerID, nil
					}
				}
			}

			// Fail fast with actionable guidance when Swarm workers repeatedly reject the task due to image pull auth/not-found errors.
			if !hasRunningTask && len(rejectedPullTasks) > 0 &&
				(len(rejectedPullTasks) >= 2 || (!firstPullErrAt.IsZero() && time.Since(firstPullErrAt) >= swarmTaskAuthFailMinWait)) {
				return "", fmt.Errorf("swarm task image pull failed: %s (请检查「镜像仓库」中对应域名的凭证配置，确认集群节点有权限拉取该镜像)", lastPullErr)
			}
		}

		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(swarmTaskPollInterval):
		}
	}

	// If a replica container is already running at deadline and no explicit HTTP healthcheck failed,
	// do not mark a healthy running service as error solely due to an unroutable/unmatched TCP probe port.
	if lastRunningCID != "" && probePath == "" {
		logFn(fmt.Sprintf("[warn] Swarm task %.12s is running at timeout; marking service ready", lastRunningCID))
		return lastRunningCID, nil
	}

	detail := ""
	if lastObservedErr != "" {
		detail = fmt.Sprintf(" (last state: %s, err: %s)", lastObservedState, lastObservedErr)
	} else if lastObservedState != "" {
		detail = fmt.Sprintf(" (last state: %s)", lastObservedState)
	}
	return "", fmt.Errorf("swarm service task did not become ready within %s%s", timeout.Round(time.Second), detail)
}

// ListServiceTasks returns Swarm replica tasks for an App/Database service.
func (e *Executor) ListServiceTasks(ctx context.Context, svc *store.Service) ([]SwarmTask, error) {
	if svc.Type == "compose" {
		proj := composeProjectName(svc)
		list, err := e.client.ListContainers(ctx, true)
		if err != nil {
			return nil, err
		}
		var out []SwarmTask
		slot := 1
		for _, c := range list {
			if c.Labels["com.docker.compose.project"] != proj {
				continue
			}
			out = append(out, SwarmTask{
				ID:           c.ID[:min(12, len(c.ID))],
				Slot:         slot,
				ContainerID:  c.ID,
				Image:        c.Image,
				DesiredState: "running",
				State:        c.State,
				Message:      c.Status,
			})
			slot++
		}
		return out, nil
	}
	return e.client.ListSwarmServiceTasks(ctx, ContainerNameForService(svc))
}

func (e *Executor) cloneGitRepo(ctx context.Context, svc *store.Service, workDir string, logFn func(string)) (string, error) {
	_ = os.RemoveAll(workDir)
	if err := os.MkdirAll(filepath.Dir(workDir), 0o755); err != nil {
		return "", err
	}

	cloneURL := strings.TrimSpace(svc.GitURL)
	if cloneURL == "" {
		return "", fmt.Errorf("git_url is required")
	}
	var gitEnv []string
	if strings.TrimSpace(svc.GitSSHKey) != "" {
		sshEnv, cleanup, err := prepareGitSSHKey(svc.GitSSHKey)
		if err != nil {
			return "", fmt.Errorf("prepare git ssh key: %w", err)
		}
		defer cleanup()
		if sshEnv != "" {
			gitEnv = append(gitEnv, sshEnv)
			logFn("==> Using configured Git SSH Deploy Key")
		}
	} else if svc.GitToken != "" {
		if u, err := url.Parse(cloneURL); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
			u.User = url.UserPassword("oauth2", svc.GitToken)
			cloneURL = u.String()
		}
	}

	branch := strings.TrimSpace(svc.GitBranch)
	if branch == "" {
		branch = "main"
	}

	logFn(fmt.Sprintf("==> Cloning %s (branch: %s) ...", svc.GitURL, branch))
	if err := runStreamedCommand(ctx, "", gitEnv, logFn, "git", "clone", "--depth", "1", "--branch", branch, cloneURL, workDir); err != nil {
		return "", fmt.Errorf("git clone failed: %w", err)
	}

	shaOut, _ := exec.CommandContext(ctx, "git", "-C", workDir, "rev-parse", "--short", "HEAD").Output()
	commitSHA := strings.TrimSpace(string(shaOut))
	if commitSHA != "" {
		logFn("==> Checked out commit " + commitSHA)
	}
	return commitSHA, nil
}

func (e *Executor) buildFromGit(ctx context.Context, svc *store.Service, imageTag string, logFn func(string)) (string, error) {
	workDir := filepath.Join(e.dataDir, "builds", svc.ID)
	commitSHA, err := e.cloneGitRepo(ctx, svc, workDir, logFn)
	if err != nil {
		return "", err
	}

	buildCtx := filepath.Join(workDir, filepath.Clean(svc.BuildContext))
	dockerfileName := strings.TrimSpace(svc.DockerfilePath)
	if dockerfileName == "" {
		dockerfileName = "Dockerfile"
	}
	dockerfile := filepath.Join(workDir, filepath.Clean(dockerfileName))
	if !strings.HasPrefix(buildCtx, workDir) || !strings.HasPrefix(dockerfile, workDir) {
		return commitSHA, fmt.Errorf("invalid build context or dockerfile path")
	}

	// Choose build arguments: dedicated BuildArgs prevent leaking runtime secrets into image layers;
	// fallback to EnvVars only when BuildArgs is blank for backward compatibility.
	buildArgsSource := svc.BuildArgs
	if strings.TrimSpace(buildArgsSource) == "" {
		buildArgsSource = svc.EnvVars
	}
	buildArgs := ParseEnvLines(buildArgsSource)

	pack := strings.ToLower(strings.TrimSpace(svc.BuildPack))
	_, dfStatErr := os.Stat(dockerfile)
	needAutoBuild := pack == "nixpacks" || (dfStatErr != nil && (pack == "" || pack == "auto"))

	if needAutoBuild {
		if nixpacksBin, lookErr := exec.LookPath("nixpacks"); lookErr == nil && nixpacksBin != "" {
			logFn(fmt.Sprintf("==> Building with Nixpacks (%s) ...", imageTag))
			nArgs := []string{"build", buildCtx, "--name", imageTag}
			for _, kv := range buildArgs {
				nArgs = append(nArgs, "--env", kv)
			}
			if err := runStreamedCommand(ctx, workDir, []string{"DOCKER_BUILDKIT=1"}, logFn, nixpacksBin, nArgs...); err != nil {
				return commitSHA, fmt.Errorf("nixpacks build failed: %w", err)
			}
			return commitSHA, nil
		}

		fw, generatedDF, detErr := DetectAndGenerateDockerfile(buildCtx)
		if detErr != nil {
			return commitSHA, detErr
		}
		dockerfile = filepath.Join(buildCtx, ".tinypass.auto.Dockerfile")
		if werr := os.WriteFile(dockerfile, []byte(generatedDF), 0o644); werr != nil {
			return commitSHA, fmt.Errorf("write auto-generated Dockerfile: %w", werr)
		}
		logFn(fmt.Sprintf("==> No Dockerfile found — auto-detected %s project and generated production Dockerfile", fw))
	} else if dfStatErr != nil {
		return commitSHA, fmt.Errorf("Dockerfile not found at %q (切换构建方式为 auto/nixpacks 可自动识别框架)", dockerfileName)
	}

	logFn(fmt.Sprintf("==> Building Docker image %s ...", imageTag))
	args := []string{"build", "-f", dockerfile, "-t", imageTag}
	for _, kv := range buildArgs {
		args = append(args, "--build-arg", kv)
	}
	args = append(args, buildCtx)
	if err := runStreamedCommand(ctx, workDir, []string{"DOCKER_BUILDKIT=1"}, logFn, "docker", args...); err != nil {
		return commitSHA, fmt.Errorf("docker build failed: %w", err)
	}
	return commitSHA, nil
}

func (e *Executor) deployCompose(ctx context.Context, svc *store.Service, opts DeployOptions, logFn func(string)) (string, string, string, error) {
	stackDir := filepath.Join(e.dataDir, "stacks", svc.ID)
	isGitCompose := svc.SourceType == "git_compose" || (strings.TrimSpace(svc.GitURL) != "" && strings.TrimSpace(svc.ComposeYAML) == "")

	var composeFile string
	var composeContent string
	var commitSHA string

	if isGitCompose {
		sha, err := e.cloneGitRepo(ctx, svc, stackDir, logFn)
		if err != nil {
			return "", "", "", err
		}
		commitSHA = sha
		relPath := strings.TrimSpace(svc.ComposePath)
		if relPath == "" {
			relPath = "docker-compose.yml"
		}
		composeFile = filepath.Join(stackDir, filepath.Clean(relPath))
		if !strings.HasPrefix(composeFile, stackDir) {
			return "", "", commitSHA, fmt.Errorf("invalid compose_path %q", relPath)
		}
		rawBytes, err := os.ReadFile(composeFile)
		if err != nil {
			return "", "", commitSHA, fmt.Errorf("读取仓库内 Compose 文件 %q 失败: %w", relPath, err)
		}
		composeContent = string(rawBytes)
		logFn(fmt.Sprintf("==> Loaded Compose file from Git repository: %s", relPath))
	} else {
		if strings.TrimSpace(svc.ComposeYAML) == "" {
			return "", "", "", fmt.Errorf("compose_yaml is required for compose services")
		}
		if err := os.MkdirAll(stackDir, 0o755); err != nil {
			return "", "", "", err
		}
		composeFile = filepath.Join(stackDir, "docker-compose.yml")
		if err := os.WriteFile(composeFile, []byte(svc.ComposeYAML), 0o644); err != nil {
			return "", "", "", err
		}
		composeContent = svc.ComposeYAML
	}

	composeWorkDir := filepath.Dir(composeFile)
	envFile := filepath.Join(composeWorkDir, ".env")
	if err := os.WriteFile(envFile, []byte(svc.EnvVars), 0o600); err != nil {
		return "", "", commitSHA, err
	}

	// Attach Compose services to tinyPass's shared attachable Swarm overlay network(s) so
	// Compose workloads can resolve Swarm services (apps & managed databases) by service name/alias.
	var sharedNets []string
	seenNet := map[string]bool{}
	addShared := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || seenNet[name] {
			return
		}
		seenNet[name] = true
		sharedNets = append(sharedNets, name)
	}
	if err := e.client.EnsureSwarm(ctx); err == nil {
		if overlayNet, oerr := e.client.EnsureOverlayNetwork(ctx, e.networkName); oerr == nil && overlayNet != "" {
			addShared(overlayNet)
			for _, mn := range e.client.ListManagedOverlayNetworks(ctx, e.networkName) {
				addShared(mn.Name)
			}
		}
	}
	if len(sharedNets) == 0 {
		_ = e.client.EnsureNetwork(ctx, e.networkName)
		addShared(e.networkName)
	}

	var extraEnv []string
	allAuths := make([]RegistryAuth, 0, len(opts.ComposeRegistries)+1)
	allAuths = append(allAuths, opts.ComposeRegistries...)
	if opts.RegistryAuth.HasCredentials() {
		allAuths = append(allAuths, *opts.RegistryAuth)
	}
	if cfgJSON, err := BuildDockerConfigJSON(allAuths); err == nil && len(cfgJSON) > 0 {
		if cfgDir, err := os.MkdirTemp("", "tinypass-docker-cfg-*"); err == nil {
			defer os.RemoveAll(cfgDir)
			if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), cfgJSON, 0o600); err == nil {
				extraEnv = append(extraEnv, "DOCKER_CONFIG="+cfgDir)
				logFn(fmt.Sprintf("==> Loaded %d private registry credential(s) for Compose pull", len(allAuths)))
			}
		}
	}

	// Materialize ConfigMap/Secret file mounts for Compose stacks into .configmaps/
	var composeConfigMounts []composeFileBindMount
	if len(opts.ConfigMounts) > 0 {
		cmBaseDir := filepath.Join(composeWorkDir, ".configmaps")
		_ = os.RemoveAll(cmBaseDir)
		if err := os.MkdirAll(cmBaseDir, 0o755); err != nil {
			return "", "", commitSHA, fmt.Errorf("prepare compose configmaps dir: %w", err)
		}
		for idx, cm := range opts.ConfigMounts {
			if strings.TrimSpace(cm.TargetPath) == "" {
				continue
			}
			perm := os.FileMode(ParseFileMode(cm.FileMode, 0o644))
			if cm.Kind == "secret" && strings.TrimSpace(cm.FileMode) == "" {
				perm = 0o600
			}
			fname := fmt.Sprintf("%d-%s-%s", idx, sanitizeName(cm.ConfigMapName), sanitizeName(cm.Key))
			hostPath := filepath.Join(cmBaseDir, fname)
			if absPath, aerr := filepath.Abs(hostPath); aerr == nil {
				hostPath = absPath
			}
			if err := os.WriteFile(hostPath, []byte(cm.Content), perm); err != nil {
				return "", "", commitSHA, fmt.Errorf("write compose configmap %s/%s: %w", cm.ConfigMapName, cm.Key, err)
			}
			composeConfigMounts = append(composeConfigMounts, composeFileBindMount{
				HostPath:         hostPath,
				TargetPath:       cm.TargetPath,
				TargetSubService: strings.TrimSpace(cm.TargetSubService),
			})
		}
		logFn(fmt.Sprintf("==> Materialized %d ConfigMap/Secret file mount(s) for Compose stack", len(composeConfigMounts)))
	}

	proj := composeProjectName(svc)
	args := []string{"compose", "-p", proj, "-f", composeFile}
	svcForOverride := *svc
	svcForOverride.ComposeYAML = composeContent
	if overrideYAML, ok := buildComposeOverrideYAMLWithMounts(&svcForOverride, sharedNets, composeConfigMounts); ok {
		overrideFile := filepath.Join(composeWorkDir, "docker-compose.tinypass.yml")
		if err := os.WriteFile(overrideFile, overrideYAML, 0o644); err == nil {
			args = append(args, "-f", overrideFile)
		}
	}
	args = append(args, "up", "-d", "--remove-orphans", "--build")

	logFn(fmt.Sprintf("==> Deploying Compose stack %s (shared network: %s) ...", proj, strings.Join(sharedNets, "+")))
	if err := runStreamedCommand(ctx, composeWorkDir, extraEnv, logFn, "docker", args...); err != nil {
		return "", "", commitSHA, fmt.Errorf("docker compose up failed: %w", err)
	}
	logFn("==> Compose stack is up")
	return proj, "compose:" + proj, commitSHA, nil
}

// buildComposeLabelsOverrideYAML keeps backward compatibility for callers/tests without explicit shared networks.
func buildComposeLabelsOverrideYAML(svc *store.Service) ([]byte, bool) {
	return buildComposeOverrideYAML(svc, nil)
}

type composeFileBindMount struct {
	HostPath         string
	TargetPath       string
	TargetSubService string
}

// buildComposeOverrideYAML builds a docker-compose override file that stamps tinyPass management
// labels and attaches non-host-networked Compose services to tinyPass's shared overlay network(s)
// so Compose stacks and Swarm services can discover each other via Docker DNS.
func buildComposeOverrideYAML(svc *store.Service, sharedNets []string) ([]byte, bool) {
	return buildComposeOverrideYAMLWithMounts(svc, sharedNets, nil)
}

func buildComposeOverrideYAMLWithMounts(svc *store.Service, sharedNets []string, configMounts []composeFileBindMount) ([]byte, bool) {
	var parsed struct {
		Services map[string]map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(svc.ComposeYAML), &parsed); err != nil || len(parsed.Services) == 0 {
		return nil, false
	}

	cleanShared := make([]string, 0, len(sharedNets))
	seenShared := map[string]bool{}
	for _, n := range sharedNets {
		n = strings.TrimSpace(n)
		if n == "" || seenShared[n] {
			continue
		}
		seenShared[n] = true
		cleanShared = append(cleanShared, n)
	}

	override := map[string]any{
		"services": map[string]any{},
	}
	svcsMap := override["services"].(map[string]any)
	sharedKeyNames := make([]string, len(cleanShared))
	for i := range cleanShared {
		if i == 0 {
			sharedKeyNames[i] = "tinypass_shared"
		} else {
			sharedKeyNames[i] = fmt.Sprintf("tinypass_shared_%d", i+1)
		}
	}

	singleSvc := len(parsed.Services) == 1
	anyAttached := false
	for name, rawDef := range parsed.Services {
		svcOverride := map[string]any{
			"labels": map[string]string{
				"tinypass.managed":    "true",
				"tinypass.service_id": svc.ID,
				"tinypass.project_id": svc.ProjectID,
				"tinypass.service":    svc.Name,
			},
		}

		// Respect services with explicit network_mode (e.g. host, none, service:xxx, container:xxx).
		netMode, _ := rawDef["network_mode"].(string)
		if strings.TrimSpace(netMode) == "" && len(cleanShared) > 0 {
			anyAttached = true
			aliases := []string{sanitizeName(name)}
			if singleSvc {
				for _, a := range []string{sanitizeName(svc.Name), composeProjectName(svc)} {
					if a != "" && a != aliases[0] {
						aliases = append(aliases, a)
					}
				}
			}

			rawNets, hasNets := rawDef["networks"]
			switch rawNets.(type) {
			case []any:
				// Match sequence YAML type so Compose v2 merges cleanly without sequence/mapping conflict.
				svcOverride["networks"] = append([]string(nil), sharedKeyNames...)
			default:
				netsMap := map[string]any{}
				if !hasNets {
					// Keep the Compose stack's implicit default network so intra-stack DNS stays intact.
					netsMap["default"] = map[string]any{}
				}
				for _, key := range sharedKeyNames {
					netsMap[key] = map[string]any{
						"aliases": aliases,
					}
				}
				svcOverride["networks"] = netsMap
			}
		}

		// Attach matching read-only ConfigMap/Secret file mounts for this Compose sub-service.
		if len(configMounts) > 0 {
			var volSpecs []string
			for _, cm := range configMounts {
				if cm.TargetSubService != "" && cm.TargetSubService != name {
					continue
				}
				volSpecs = append(volSpecs, fmt.Sprintf("%s:%s:ro", cm.HostPath, cm.TargetPath))
			}
			if len(volSpecs) > 0 {
				svcOverride["volumes"] = volSpecs
			}
		}

		svcsMap[name] = svcOverride
	}

	if anyAttached && len(cleanShared) > 0 {
		topNets := map[string]any{}
		for i, netName := range cleanShared {
			topNets[sharedKeyNames[i]] = map[string]any{
				"external": true,
				"name":     netName,
			}
		}
		override["networks"] = topNets
	}

	raw, err := yaml.Marshal(override)
	if err != nil {
		return nil, false
	}
	return raw, true
}

// parseSwarmCommand converts svc.Command into ContainerSpec.Command argv.
// Direct "exec '...' '...'" commands generated during migration are unwrapped into raw argv
// so distroless/scratch images without /bin/sh also run cleanly in Docker Swarm.
func parseSwarmCommand(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if rest, ok := strings.CutPrefix(trimmed, "exec "); ok {
		if argv, ok := parseSingleQuotedArgv(strings.TrimSpace(rest)); ok && len(argv) > 0 {
			return argv
		}
	}
	return []string{"/bin/sh", "-c", trimmed}
}

func parseSingleQuotedArgv(s string) ([]string, bool) {
	var args []string
	i := 0
	n := len(s)
	for i < n {
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		if s[i] != '\'' {
			return nil, false
		}
		var b strings.Builder
		for i < n && s[i] == '\'' {
			i++ // opening quote
			for i < n && s[i] != '\'' {
				b.WriteByte(s[i])
				i++
			}
			if i >= n {
				return nil, false
			}
			i++ // closing quote
			// Support '\'' escaped single-quote sequences produced by shellJoin
			if i+1 < n && s[i] == '\\' && s[i+1] == '\'' {
				b.WriteByte('\'')
				i += 2
			}
		}
		if i < n && s[i] != ' ' && s[i] != '\t' {
			return nil, false
		}
		args = append(args, b.String())
	}
	return args, len(args) > 0
}

// ServiceAction executes start / stop / restart / scale / remove on Swarm Services or Compose stacks.
func (e *Executor) ServiceAction(ctx context.Context, svc *store.Service, action string) error {
	return e.ServiceActionWithAuth(ctx, svc, action, nil)
}

// ServiceActionWithAuth executes start / stop / restart / scale / remove, optionally refreshing
// Swarm distributed registry credentials on start / restart / scale.
func (e *Executor) ServiceActionWithAuth(ctx context.Context, svc *store.Service, action string, auth *RegistryAuth) error {
	if svc.Type == "compose" {
		stackDir := filepath.Join(e.dataDir, "stacks", svc.ID)
		composeFile := filepath.Join(stackDir, "docker-compose.yml")
		proj := composeProjectName(svc)
		noop := func(string) {}
		switch action {
		case "start":
			return runStreamedCommand(ctx, stackDir, nil, noop, "docker", "compose", "-p", proj, "-f", composeFile, "start")
		case "stop":
			return runStreamedCommand(ctx, stackDir, nil, noop, "docker", "compose", "-p", proj, "-f", composeFile, "stop")
		case "restart":
			return runStreamedCommand(ctx, stackDir, nil, noop, "docker", "compose", "-p", proj, "-f", composeFile, "restart")
		case "remove":
			_ = runStreamedCommand(ctx, stackDir, nil, noop, "docker", "compose", "-p", proj, "-f", composeFile, "down", "--remove-orphans")
			_ = os.RemoveAll(stackDir)
			return nil
		default:
			return fmt.Errorf("unsupported action %q", action)
		}
	}

	swarmName := ContainerNameForService(svc)
	switch action {
	case "start":
		reps := svc.Replicas
		if reps <= 0 {
			reps = 1
		}
		return e.client.ScaleSwarmServiceWithAuth(ctx, swarmName, reps, auth)
	case "stop":
		return e.client.ScaleSwarmService(ctx, swarmName, 0)
	case "restart":
		return e.client.ForceRestartSwarmServiceWithAuth(ctx, swarmName, auth)
	case "scale":
		return e.client.ScaleSwarmServiceWithAuth(ctx, swarmName, svc.Replicas, auth)
	case "remove":
		err := e.client.RemoveSwarmService(ctx, swarmName)
		// Also clean up any legacy standalone container if present
		_ = e.client.RemoveContainer(ctx, swarmName, true)
		_ = os.RemoveAll(filepath.Join(e.dataDir, "files", svc.ID))
		return err
	default:
		return fmt.Errorf("unsupported action %q", action)
	}
}

// ResolveServiceUpstream finds a routable upstream http://ip:port for a Swarm Service or Compose sub-service.
func (e *Executor) ResolveServiceUpstream(ctx context.Context, svc *store.Service, targetService string, targetPort int) (string, error) {
	if targetPort <= 0 {
		targetPort = 80
	}
	if svc.Type == "compose" {
		proj := composeProjectName(svc)
		containers, err := e.client.ListContainers(ctx, false)
		if err != nil {
			return "", err
		}
		for _, c := range containers {
			if c.Labels["com.docker.compose.project"] != proj {
				continue
			}
			if targetService != "" && c.Labels["com.docker.compose.service"] != targetService {
				continue
			}
			ip, err := e.client.ResolveRoutableContainerIP(ctx, c.ID, e.networkName)
			if err == nil && ip != "" {
				return fmt.Sprintf("http://%s:%d", ip, targetPort), nil
			}
		}
		return "", fmt.Errorf("no running compose container found for %s", svc.Name)
	}

	swarmName := ContainerNameForService(svc)
	if tasks, err := e.client.ListSwarmServiceTasks(ctx, swarmName); err == nil {
		for _, t := range tasks {
			if t.DesiredState == "running" && t.State == "running" && t.ContainerID != "" {
				if ip, ipErr := e.client.ResolveRoutableContainerIP(ctx, t.ContainerID, e.networkName); ipErr == nil && ip != "" {
					return fmt.Sprintf("http://%s:%d", ip, targetPort), nil
				}
			}
		}
		// Multi-node Swarm fallback: task container may be scheduled on a different worker node,
		// so InspectContainer on this host returns 404 while task NetworksAttachments has its overlay IP.
		for _, t := range tasks {
			if t.DesiredState != "running" || t.State != "running" || len(t.NetworkIPs) == 0 {
				continue
			}
			for _, preferred := range []string{e.networkName, e.networkName + "-overlay"} {
				if ip := strings.TrimSpace(t.NetworkIPs[preferred]); ip != "" {
					if e.client.EnsureSelfConnectedToNetwork(ctx, preferred) == nil {
						return fmt.Sprintf("http://%s:%d", ip, targetPort), nil
					}
				}
			}
			for netName, ip := range t.NetworkIPs {
				if isNonAttachableDockerNetwork(netName) || strings.TrimSpace(ip) == "" {
					continue
				}
				if e.client.EnsureSelfConnectedToNetwork(ctx, netName) == nil {
					return fmt.Sprintf("http://%s:%d", strings.TrimSpace(ip), targetPort), nil
				}
			}
		}
	}

	// Fallback for legacy container
	if svc.ContainerID != "" {
		if ip, err := e.client.ResolveRoutableContainerIP(ctx, svc.ContainerID, e.networkName); err == nil && ip != "" {
			return fmt.Sprintf("http://%s:%d", ip, targetPort), nil
		}
	}

	// Swarm Worker container fallback: when running inside a container attached to the Swarm overlay
	// network (e.g. a standalone tinypass-agent on a Swarm worker node where GET /tasks returns 503),
	// Swarm's embedded DNS resolves the service name directly to its load-balanced overlay VIP.
	if detectRunningInContainer() {
		e.client.EnsureSelfConnectedToManagedNetworks(ctx, e.networkName)
		lCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		addrs, err := net.DefaultResolver.LookupHost(lCtx, swarmName)
		cancel()
		if err == nil && len(addrs) > 0 {
			return fmt.Sprintf("http://%s:%d", swarmName, targetPort), nil
		}
	}
	return "", fmt.Errorf("no running swarm task found for %s", svc.Name)
}

func runStreamedCommand(ctx context.Context, dir string, extraEnv []string, logFn func(string), name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	var wg sync.WaitGroup
	pipe := func(r io.Reader) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			if logFn != nil {
				logFn(sc.Text())
			}
		}
	}
	wg.Add(2)
	go pipe(stdout)
	go pipe(stderr)
	wg.Wait()
	return cmd.Wait()
}
