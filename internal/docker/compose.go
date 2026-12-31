package docker

import (
	"bufio"
	"context"
	"encoding/json"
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
	"strconv"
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
	BuildSecrets      []ResolvedConfigMount
	ComposeRollbackID string
	StorageProof      *StorageProof
	OnContainerReady  func(newContainerID string) error
	OnPhase           func(string)
}

func (o DeployOptions) emitPhase(phase string) {
	if o.OnPhase != nil {
		o.OnPhase(phase)
	}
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
	if svc.CustomLabels["tinypass.isolated_clone"] == "true" {
		return []string{ContainerNameForService(svc)}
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
	opts.emitPhase("prepare")
	ctx = WithStorageProof(ctx, opts.StorageProof)
	if err := e.client.Ping(ctx); err != nil {
		return "", "", "", fmt.Errorf("docker engine unreachable: %w", err)
	}
	var buildSecrets []ResolvedConfigMount
	var runtimeMounts []ResolvedConfigMount
	for _, mount := range opts.ConfigMounts {
		if mount.Kind == "build_secret" {
			buildSecrets = append(buildSecrets, mount)
		} else {
			runtimeMounts = append(runtimeMounts, mount)
		}
	}
	opts.ConfigMounts = runtimeMounts
	opts.BuildSecrets = buildSecrets
	if len(buildSecrets) > 0 && (svc.SourceType != "git" || svc.Type == "compose") {
		return "", "", "", fmt.Errorf("BuildKit secret binding requires an app Git/Dockerfile build")
	}
	if svc.Type == "compose" {
		if opts.ComposeRollbackID != "" {
			return e.rollbackCompose(ctx, svc, deploymentID, opts, logFn)
		}
		return e.deployCompose(ctx, svc, deploymentID, opts, logFn)
	}
	return e.deploySwarmService(ctx, svc, deploymentID, opts, logFn)
}

func (e *Executor) deploySwarmService(ctx context.Context, svc *store.Service, deploymentID string, opts DeployOptions, logFn func(string)) (string, string, string, error) {
	if _, err := healthcheckStatusMatcher(svc.CustomLabels["tinypass.healthcheck_statuses"]); err != nil {
		return "", "", "", err
	}
	if strings.TrimSpace(svc.HealthcheckPath) != "" && svc.HealthcheckPort <= 0 && (len(svc.Domains) == 0 || svc.Domains[0].TargetPort <= 0) {
		return "", "", "", fmt.Errorf("explicit HTTP healthcheck requires healthcheck port")
	}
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
		logFn(fmt.Sprintf("==> Re-deploying release image %s ...", imageTag))
		if strings.Contains(imageTag, "@sha256:") {
			if err := e.client.PullImageWithAuth(ctx, imageTag, regAuth, logFn); err != nil && !e.client.ImageExists(ctx, imageTag) {
				return "", "", "", fmt.Errorf("release digest is unavailable: %w", err)
			}
		} else if !e.client.ImageExists(ctx, imageTag) {
			return "", "", "", fmt.Errorf("historical local image is missing: %s", imageTag)
		}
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
			opts.emitPhase("build")
			sha, err := e.buildFromGit(ctx, svc, imageTag, opts.BuildSecrets, logFn)
			if err != nil {
				return "", "", "", err
			}
			commitSHA = sha
		default:
			if imageTag == "" {
				return "", "", "", fmt.Errorf("image is required for image deployments")
			}
			opts.emitPhase("build")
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

	// Pin registry-backed images when a unique, matching repository digest is
	// available. Locally-built tags cannot be made pullable merely by using an ID.
	if digest := e.client.repositoryDigest(ctx, imageTag); digest != "" {
		imageTag = digest
		logFn("==> Immutable registry image: " + imageTag)
	} else if !strings.Contains(imageTag, "@sha256:") {
		logFn("[warn] No unambiguous registry digest; rollback depends on retained image tag/local cache")
	}
	swarmSvcName := ContainerNameForService(svc)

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
	delete(labels, "tinypass.storage_node")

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

	swarmCfg := svc.SwarmConfig
	isStateful := len(mounts) > 0 || svc.Type == "database"
	previousStateful := false
	if prev, err := e.client.InspectSwarmService(ctx, swarmSvcName); err == nil && prev != nil {
		previousStateful = statefulSwarmSpec(prev.Spec)
	} else if err != nil && !dockerNotFound(err) {
		return "", imageTag, commitSHA, err
	}
	isStateful = isStateful || previousStateful

	if err := swarmCfg.NormalizeAndValidate(isStateful, len(ports) > 0); err != nil {
		return "", imageTag, commitSHA, err
	}
	schedMode := swarmCfg.EffectiveMode()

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

	var ownerNode string
	if isStateful {
		if replicas > 1 {
			return "", imageTag, commitSHA, fmt.Errorf("stateful service requires at most one writer; migrate storage before increasing replicas")
		}
		order = "stop-first"
		ownerNode, err = e.client.resolveStatefulNodeWithConstraints(ctx, swarmSvcName, svc.ContainerID != "", swarmCfg.Constraints)
		if err != nil {
			return "", imageTag, commitSHA, err
		}
		if err = e.client.verifyExistingVolumeSources(ctx, swarmSvcName, ownerNode); err != nil {
			return "", imageTag, commitSHA, err
		}

		labels["tinypass.storage_node"] = ownerNode
		logFn("==> Local storage pinned to Swarm node " + ownerNode)
	}
	cmdSlice := parseSwarmCommand(svc.Command)

	var prefs []string
	for _, p := range swarmCfg.Preferences {
		if strings.TrimSpace(p.Spread) != "" {
			prefs = append(prefs, strings.TrimSpace(p.Spread))
		}
	}
	var updParallel, rbParallel *uint64
	if swarmCfg.UpdateParallelism != nil {
		v := uint64(*swarmCfg.UpdateParallelism)
		updParallel = &v
	}
	if swarmCfg.RollbackParallelism != nil {
		v := uint64(*swarmCfg.RollbackParallelism)
		rbParallel = &v
	}

	spec := SwarmDeploySpec{
		Name:                    swarmSvcName,
		Image:                   imageTag,
		Env:                     ParseEnvLines(svc.EnvVars),
		Command:                 cmdSlice,
		Workdir:                 strings.TrimSpace(svc.Workdir),
		Labels:                  labels,
		Mounts:                  mounts,
		Mode:                    schedMode,
		PlacementNode:           ownerNode,
		PlacementConstraints:    swarmCfg.Constraints,
		PlacementPreferences:    prefs,
		MaxReplicasPerNode:      uint64(swarmCfg.MaxReplicasPerNode),
		Configs:                 swarmConfigs,
		Secrets:                 swarmSecrets,
		Ports:                   ports,
		Network:                 primaryNetTarget,
		NetworkAliases:          primaryAliases,
		ExtraNetworks:           extraNetworks,
		Replicas:                replicas,
		UpdateOrder:             order,
		UpdateParallelism:       updParallel,
		UpdateDelaySet:          swarmCfg.UpdateDelaySec != nil,
		UpdateFailureAction:     swarmCfg.UpdateFailureAction,
		UpdateMonitor:           time.Duration(swarmCfg.UpdateMonitorSec) * time.Second,
		UpdateMaxFailureRatio:   float32(swarmCfg.UpdateMaxFailureRatio),
		RollbackParallelism:     rbParallel,
		RollbackDelaySet:        swarmCfg.RollbackDelaySec != nil,
		RollbackFailureAction:   swarmCfg.RollbackFailureAction,
		RollbackMonitor:         time.Duration(swarmCfg.RollbackMonitorSec) * time.Second,
		RollbackMaxFailureRatio: float32(swarmCfg.RollbackMaxFailureRatio),
		RollbackOrder:           swarmCfg.RollbackOrder,
		CPULimit:                svc.CPULimit,
		CPUReservation:          svc.CPUReservation,
		MemLimitBytes:           svc.MemLimitMB * 1024 * 1024,
		MemReservationBytes:     svc.MemReservationMB * 1024 * 1024,
		RestartCondition:        svc.RestartPolicy,
		RestartDelay:            time.Duration(swarmCfg.RestartDelaySec) * time.Second,
		RestartMaxAttempts:      uint64(swarmCfg.RestartMaxAttempts),
		RestartWindow:           time.Duration(swarmCfg.RestartWindowSec) * time.Second,
		StopGracePeriod:         time.Duration(swarmCfg.StopGracePeriodSec) * time.Second,
		EndpointMode:            swarmCfg.EndpointMode,
		Hostname:                swarmCfg.Hostname,
	}
	if swarmCfg.UpdateDelaySec != nil {
		spec.UpdateDelay = time.Duration(*swarmCfg.UpdateDelaySec) * time.Second
	}
	if swarmCfg.RollbackDelaySec != nil {
		spec.RollbackDelay = time.Duration(*swarmCfg.RollbackDelaySec) * time.Second
	}

	opts.emitPhase("deploy")
	// Clean up any legacy standalone non-Swarm container with the same name so Swarm owns it cleanly
	if oldC, err := e.client.InspectContainer(ctx, swarmSvcName); err == nil && oldC != nil {
		if oldC.Config.Labels["com.docker.swarm.service.id"] == "" {
			logFn(fmt.Sprintf("==> Migrating legacy standalone container %s to Docker Swarm ...", swarmSvcName))
			_ = e.client.StopContainer(ctx, oldC.ID, 5)
			_ = e.client.RemoveContainer(ctx, oldC.ID, true)
		}
	}

	authNote := ""
	if regAuth != nil {
		authNote = fmt.Sprintf(", registry_auth: %s", regAuth.ServerAddress)
	}
	schedNote := fmt.Sprintf("mode: %s", schedMode)
	if schedMode == "replicated" {
		schedNote += fmt.Sprintf(", replicas: %d", replicas)
	}
	if len(swarmCfg.Constraints) > 0 {
		schedNote += fmt.Sprintf(", constraints: [%s]", strings.Join(swarmCfg.Constraints, "; "))
	}
	if len(prefs) > 0 {
		schedNote += fmt.Sprintf(", spread: [%s]", strings.Join(prefs, ", "))
	}
	if swarmCfg.MaxReplicasPerNode > 0 && schedMode == "replicated" {
		schedNote += fmt.Sprintf(", max_per_node: %d", swarmCfg.MaxReplicasPerNode)
	}
	logFn(fmt.Sprintf("==> Deploying Docker Swarm Service %s (%s, order: %s, network: %s, dns: %s%s) ...",
		swarmSvcName, schedNote, order, strings.Join(attachedNetNames, "+"), strings.Join(primaryAliases, ","), authNote))
	if len(swarmCfg.Constraints) > 0 {
		if eligible, eErr := e.client.CountEligibleSwarmNodes(ctx, swarmCfg.Constraints); eErr == nil && eligible == 0 {
			logFn("[warn] No currently ready/active Swarm node matches placement constraints; tasks may remain pending until a matching node is available")
		}
	}
	swarmID, updated, err := e.client.CreateOrUpdateSwarmService(ctx, spec, regAuth)
	if err != nil {
		return "", imageTag, commitSHA, err
	}
	if updated {
		logFn(fmt.Sprintf("==> Swarm rolling update initiated (service id: %.12s)", swarmID))
	} else {
		logFn(fmt.Sprintf("==> Swarm service created (service id: %.12s)", swarmID))
	}

	// Wait for all target replicas from this deployment, then sync the entry routes.
	opts.emitPhase("healthcheck")
	runningCID, err := e.waitForSwarmTaskReady(ctx, svc, swarmSvcName, overlayNet, deploymentID, logFn)
	if err != nil {
		return swarmID, imageTag, commitSHA, err
	}
	if opts.OnContainerReady != nil {
		if err := opts.OnContainerReady(swarmID); err != nil {
			logFn("[error] All replicas ready; entry route synchronization failed: " + err.Error())
			return swarmID, imageTag, commitSHA, fmt.Errorf("entry route synchronization failed: %w", err)
		}
		logFn("==> Entry route synchronized (external reachability not yet verified)")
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
	return e.waitForSwarmTaskReadyWithPolicy(ctx, svc, swarmSvcName, overlayNet, deploymentID, logFn, false)
}

func (e *Executor) waitForSwarmTaskReadyWithPolicy(ctx context.Context, svc *store.Service, swarmSvcName, overlayNet, deploymentID string, logFn func(string), requireImplicitProbe bool) (string, error) {
	timeout := swarmTaskReadyTimeout
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	httpClient := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	isGlobal := svc.SwarmConfig.EffectiveMode() == "global"
	target := svc.Replicas
	if isGlobal {
		if eligible, err := e.client.CountEligibleSwarmNodes(ctx, svc.SwarmConfig.Constraints); err == nil {
			if eligible <= 0 {
				return "", fmt.Errorf("no active/ready Swarm nodes match placement constraints for global service")
			}
			target = eligible
		} else {
			target = 1
		}
	} else if target <= 0 {
		target = 1
	}
	probePort := svc.HealthcheckPort
	if probePort <= 0 && len(svc.Domains) > 0 {
		probePort = svc.Domains[0].TargetPort
	}
	probePath := strings.TrimSpace(svc.HealthcheckPath)
	statusOK, statusErr := healthcheckStatusMatcher(svc.CustomLabels["tinypass.healthcheck_statuses"])
	if statusErr != nil {
		return "", statusErr
	}
	if probePath != "" && probePort <= 0 {
		return "", fmt.Errorf("explicit HTTP healthcheck requires a healthcheck port")
	}
	if probePath != "" && !strings.HasPrefix(probePath, "/") {
		probePath = "/" + probePath
	}
	runningSince := map[string]time.Time{}
	rejection := map[string]bool{}
	var firstPullErrAt time.Time
	var lastPullErr, lastObserved string
	lastRunning, lastReady := -1, -1
	firstReady := false
	lastUpdateState := ""
	if isGlobal {
		logFn(fmt.Sprintf("==> Waiting for global Swarm service tasks on %d eligible node(s) to become ready", target))
	} else {
		logFn(fmt.Sprintf("==> Waiting for all %d new Swarm replica(s) to become ready", target))
	}
	for ctx.Err() == nil {
		// Inspect update state: a rollback or paused update must not be reported as successful.
		// Docker older engines may omit UpdateStatus, so also require the exact new task label.
		if service, err := e.client.InspectSwarmService(ctx, swarmSvcName); err == nil && service != nil {
			state := strings.ToLower(service.UpdateStatus.State)
			if state != lastUpdateState {
				logFn("==> Swarm update state: " + state + " (" + service.UpdateStatus.Message + ")")
				lastUpdateState = state
			}
			if strings.HasPrefix(state, "rollback") || state == "paused" {
				return "", fmt.Errorf("swarm update %s: %s", state, service.UpdateStatus.Message)
			}
		} else if err != nil {
			lastObserved = err.Error()
		}
		tasks, err := e.client.ListSwarmServiceTasks(ctx, swarmSvcName)
		if err == nil {
			running, ready := map[string]string{}, map[string]string{}
			desiredGlobal := map[string]bool{}
			for _, t := range tasks {
				if deploymentID != "" && t.DeploymentID != deploymentID {
					continue
				}
				if t.Err != "" {
					lastObserved = t.State + ": " + t.Err
				} else if t.State == "pending" && t.Message != "" {
					lastObserved = "pending: " + t.Message
				}
				if (t.State == "rejected" || t.State == "failed") && isFatalImagePullError(t.Err) {
					rejection[t.ID] = true
					lastPullErr = t.Err
					if firstPullErrAt.IsZero() {
						firstPullErrAt = time.Now()
					}
				}
				var key string
				if isGlobal {
					if t.DesiredState == "running" {
						k := t.NodeID
						if k == "" {
							k = t.ID
						}
						desiredGlobal[k] = true
					}
					if t.DesiredState != "running" || t.State != "running" || t.ContainerID == "" {
						continue
					}
					key = t.NodeID
					if key == "" {
						key = t.ID
					}
				} else {
					if t.DesiredState != "running" || t.State != "running" || t.ContainerID == "" || t.Slot < 1 || t.Slot > target {
						continue
					}
					key = fmt.Sprintf("slot:%d", t.Slot)
				}
				running[key] = t.ContainerID
				if runningSince[t.ID].IsZero() {
					runningSince[t.ID] = time.Now()
				}
				passed := probePath == "" && !(probePort > 0 && svc.Type == "app")
				// A service-wide published port may hit an older task/other replica. Use
				// the individual task's overlay address for replica-specific checks.
				if probePort > 0 && !passed {
					ip := e.resolveSwarmTaskIP(ctx, t, overlayNet)
					if ip != "" {
						addr := net.JoinHostPort(ip, fmt.Sprint(probePort))
						if probePath != "" {
							req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+probePath, nil)
							if rerr == nil {
								if resp, rerr := httpClient.Do(req); rerr == nil {
									resp.Body.Close()
									passed = statusOK(resp.StatusCode)
									if !passed {
										lastObserved = fmt.Sprintf("task %s HTTP healthcheck returned %d", key, resp.StatusCode)
									}
								}
							}
						} else {
							// Implicit TCP is advisory, not an explicit health assertion.
							dialer := net.Dialer{Timeout: 2 * time.Second}
							if conn, derr := dialer.DialContext(ctx, "tcp", addr); derr == nil {
								conn.Close()
								passed = true
							}
						}
					}
					if !requireImplicitProbe && probePath == "" && swarmTaskRunningProbeGrace > 0 && time.Since(runningSince[t.ID]) >= swarmTaskRunningProbeGrace {
						if !passed {
							logFn(fmt.Sprintf("[warn] task %s running; implicit TCP probe inconclusive", key))
						}
						passed = true
					}
				}
				if passed {
					ready[key] = t.ContainerID
				}
			}
			effectiveTarget := target
			if isGlobal && len(desiredGlobal) > effectiveTarget {
				effectiveTarget = len(desiredGlobal)
			}
			if len(running) != lastRunning || len(ready) != lastReady {
				lastRunning, lastReady = len(running), len(ready)
				logFn(fmt.Sprintf("==> New replicas running=%d/%d ready=%d/%d", len(running), effectiveTarget, len(ready), effectiveTarget))
			}
			if len(ready) > 0 && !firstReady {
				firstReady = true
				logFn("==> First new replica available")
			}
			if len(ready) >= effectiveTarget && effectiveTarget > 0 {
				// Recheck update state to avoid reporting a known rollback.
				if service, err := e.client.InspectSwarmService(ctx, swarmSvcName); err == nil && service != nil {
					state := strings.ToLower(service.UpdateStatus.State)
					if strings.HasPrefix(state, "rollback") || state == "paused" {
						return "", fmt.Errorf("swarm update %s: %s", state, service.UpdateStatus.Message)
					}
					if state == "updating" {
						goto waitNext
					}
				}
				logFn(fmt.Sprintf("==> All new replicas ready (%d/%d)", len(ready), effectiveTarget))
				if cid := ready["slot:1"]; cid != "" {
					return cid, nil
				}
				keys := make([]string, 0, len(ready))
				for k := range ready {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				return ready[keys[0]], nil
			}
			if len(running) < effectiveTarget && len(rejection) > 0 && (len(rejection) >= 2 || time.Since(firstPullErrAt) >= swarmTaskAuthFailMinWait) {
				return "", fmt.Errorf("swarm task image pull failed: %s", lastPullErr)
			}
		} else {
			lastObserved = err.Error()
		}
	waitNext:
		select {
		case <-ctx.Done():
		case <-time.After(swarmTaskPollInterval):
		}
	}
	return "", fmt.Errorf("swarm readiness incomplete (%d/%d ready), last observation: %s: %w", max(lastReady, 0), target, lastObserved, ctx.Err())
}

// healthcheckStatusMatcher defaults to 2xx. A user may explicitly choose status
// codes or inclusive ranges via the existing custom label configuration.
func healthcheckStatusMatcher(raw string) (func(int) bool, error) {
	if strings.TrimSpace(raw) == "" {
		return func(code int) bool { return code >= 200 && code <= 299 }, nil
	}
	allowed := map[int]bool{}
	for _, part := range strings.Split(raw, ",") {
		a, b, rangeSet := strings.Cut(strings.TrimSpace(part), "-")
		lo, err := strconv.Atoi(a)
		if err != nil || lo < 100 || lo > 599 {
			return nil, fmt.Errorf("invalid healthcheck status configuration")
		}
		hi := lo
		if rangeSet {
			hi, err = strconv.Atoi(strings.TrimSpace(b))
			if err != nil || hi < lo || hi > 599 {
				return nil, fmt.Errorf("invalid healthcheck status range")
			}
		}
		for i := lo; i <= hi; i++ {
			allowed[i] = true
		}
	}
	return func(code int) bool { return allowed[code] }, nil
}

func publicBuildArgs(raw string) ([]string, error) {
	args := ParseEnvLines(raw)
	for _, arg := range args {
		name, value, _ := strings.Cut(arg, "=")
		upper := strings.ToUpper(name)
		if strings.Contains(value, "${{") || strings.Contains(value, "${") || strings.Contains(upper, "SECRET") || strings.Contains(upper, "PASSWORD") || strings.Contains(upper, "TOKEN") || strings.Contains(upper, "PRIVATE_KEY") || strings.Contains(upper, "API_KEY") {
			return nil, fmt.Errorf("build argument %q looks like a secret/reference; use BuildKit secret mounts (not runtime variables or build args)", name)
		}
	}
	return args, nil
}

func (c *Client) repositoryDigest(ctx context.Context, ref string) string {
	if strings.Contains(ref, "@sha256:") {
		return ref
	}
	var image struct{ RepoDigests []string }
	if err := c.doJSON(ctx, http.MethodGet, "/images/"+url.PathEscape(ref)+"/json", nil, &image); err != nil {
		return ""
	}
	host, repo := ParseImageRegistry(ref)
	if host == "docker.io" && !strings.Contains(repo, "/") {
		repo = "library/" + repo
	}
	matches := map[string]bool{}
	for _, d := range image.RepoDigests {
		if !strings.Contains(d, "@sha256:") {
			continue
		}
		h, r := ParseImageRegistry(d)
		if h == "docker.io" && !strings.Contains(r, "/") {
			r = "library/" + r
		}
		if host == h && repo == r {
			matches[d] = true
		}
	}
	if len(matches) == 1 {
		for match := range matches {
			return match
		}
	}
	return ""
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
			health := "unknown"
			if ins, err := e.client.InspectContainer(ctx, c.ID); err == nil {
				if ins.State.Health != nil {
					health = ins.State.Health.Status
				} else {
					health = "no-healthcheck"
				}
			}
			out = append(out, SwarmTask{
				SubService: c.Labels["com.docker.compose.service"], Health: health,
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

	shaOut, err := exec.CommandContext(ctx, "git", "-C", workDir, "rev-parse", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("resolve Git commit: %w", err)
	}
	commitSHA := strings.TrimSpace(string(shaOut))
	if commitSHA != "" {
		logFn("==> Checked out commit " + commitSHA)
	}
	return commitSHA, nil
}

func (e *Executor) buildFromGit(ctx context.Context, svc *store.Service, imageTag string, buildSecrets []ResolvedConfigMount, logFn func(string)) (string, error) {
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

	// Build arguments are public inputs. Never inherit runtime environment or resolved secrets.
	buildArgs, err := publicBuildArgs(svc.BuildArgs)
	if err != nil {
		return commitSHA, err
	}
	if len(buildArgs) > 0 {
		names := make([]string, 0, len(buildArgs))
		for _, arg := range buildArgs {
			name, _, _ := strings.Cut(arg, "=")
			names = append(names, name)
		}
		logFn("==> Explicit build argument names: " + strings.Join(names, ", "))
	}

	pack := strings.ToLower(strings.TrimSpace(svc.BuildPack))
	_, dfStatErr := os.Stat(dockerfile)
	needAutoBuild := pack == "nixpacks" || (dfStatErr != nil && (pack == "" || pack == "auto"))

	if needAutoBuild {
		if len(buildSecrets) > 0 {
			return commitSHA, fmt.Errorf("BuildKit secret bindings require explicit Dockerfile build (not Nixpacks or auto detection)")
		}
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
	secretArgs, cleanup, secretErr := buildSecretArgs(buildSecrets)
	if secretErr != nil {
		return commitSHA, secretErr
	}
	defer cleanup()
	args = append(args, secretArgs...)
	if len(buildSecrets) > 0 {
		originalLog := logFn
		logFn = func(line string) {
			for _, mount := range buildSecrets {
				for _, secretLine := range strings.Split(strings.ReplaceAll(mount.Content, "\r\n", "\n"), "\n") {
					if secretLine != "" {
						line = strings.ReplaceAll(line, secretLine, "[REDACTED]")
					}
				}
			}
			originalLog(line)
		}
	}

	for _, kv := range buildArgs {
		args = append(args, "--build-arg", kv)
	}
	args = append(args, buildCtx)
	if err := runStreamedCommand(ctx, workDir, []string{"DOCKER_BUILDKIT=1"}, logFn, "docker", args...); err != nil {
		return commitSHA, fmt.Errorf("docker build failed: %w", err)
	}
	return commitSHA, nil
}

func (e *Executor) deployCompose(ctx context.Context, svc *store.Service, deploymentID string, opts DeployOptions, logFn func(string)) (string, string, string, error) {
	stackRoot := filepath.Join(e.dataDir, "stacks", svc.ID)
	// Each deployment has its own checkout so a failed clone/build cannot erase
	// the applied files, generated config binds, or user data in previous checkouts.
	stackDir := filepath.Join(stackRoot, "revisions", sanitizeName(deploymentID))
	if _, err := os.Stat(stackDir); err == nil {
		return "", "", "", fmt.Errorf("compose deployment revision already exists; use a new deployment ID")
	} else if !os.IsNotExist(err) {
		return "", "", "", err
	}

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
		composeFile, err = composePathWithinStack(stackDir, relPath)
		if err != nil {
			return "", "", commitSHA, err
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
	var appliedOverride string
	if overrideYAML, ok := buildComposeOverrideYAMLWithMounts(&svcForOverride, sharedNets, composeConfigMounts); ok {
		appliedOverride = filepath.Join(composeWorkDir, "docker-compose.tinypass.yml")
		if err := os.WriteFile(appliedOverride, overrideYAML, 0o644); err != nil {
			return "", "", commitSHA, err
		}
		args = append(args, "-f", appliedOverride)
	}
	// Resolve Compose model and reject any implicit move of writable host binds.
	candidateConfig, err := composeResolvedConfig(ctx, composeWorkDir, extraEnv, args)
	if err != nil {
		return "", "", commitSHA, err
	}
	existingContainers, err := e.client.ListContainers(ctx, true)
	if err != nil {
		return "", "", commitSHA, fmt.Errorf("cannot inspect previous Compose state: %w", err)
	}
	needsPrevious := svc.ContainerID != ""
	for _, c := range existingContainers {
		if c.Labels["com.docker.compose.project"] == proj {
			needsPrevious = true
		}
	}
	if needsPrevious {
		previous, previousOverlay, err := deployedComposeFiles(stackRoot, svc)
		if err != nil {
			return "", "", commitSHA, fmt.Errorf("cannot verify previous Compose paths before redeploy: %w", err)
		}
		prevArgs := []string{"compose", "-p", proj, "-f", previous}
		if previousOverlay != "" {
			prevArgs = append(prevArgs, "-f", previousOverlay)
		}
		previousConfig, err := composeResolvedConfig(ctx, filepath.Dir(previous), nil, prevArgs)
		if err != nil {
			return "", "", commitSHA, fmt.Errorf("cannot verify prior Compose bind mounts: %w", err)
		}
		if err = verifyComposeWritableBinds(previousConfig, candidateConfig); err != nil {
			return "", "", commitSHA, err
		}
	}
	rel, err := filepath.Rel(stackRoot, composeFile)
	if err != nil {
		return "", "", commitSHA, err
	}
	manifest := composeDeploymentManifest{Path: rel, CommitSHA: commitSHA, Override: appliedOverride != ""}
	manifest.ModelHash, err = composeModelHash(ctx, composeWorkDir, extraEnv, args)
	if err != nil {
		return "", "", commitSHA, err
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		return "", "", commitSHA, err
	}
	attemptPath := filepath.Join(stackRoot, ".tinypass-attempted.json")
	if err = os.WriteFile(attemptPath, encoded, 0o600); err != nil {
		return "", "", commitSHA, err
	}
	opts.emitPhase("build")
	buildArgs := append(append([]string{}, args...), "build")
	if err := runStreamedCommand(ctx, composeWorkDir, extraEnv, logFn, "docker", buildArgs...); err != nil {
		return "", "", commitSHA, fmt.Errorf("docker compose build failed: %w", err)
	}
	opts.emitPhase("deploy")
	upArgs := append(append([]string{}, args...), "up", "-d", "--remove-orphans", "--no-build")
	logFn(fmt.Sprintf("==> Deploying Compose stack %s (shared network: %s) ...", proj, strings.Join(sharedNets, "+")))
	if err := runStreamedCommand(ctx, composeWorkDir, extraEnv, logFn, "docker", upArgs...); err != nil {
		return proj, "compose:" + proj, commitSHA, fmt.Errorf("docker compose up failed: %w", err)
	}
	opts.emitPhase("healthcheck")
	waitArgs := append(append([]string{}, args...), "up", "-d", "--no-recreate", "--no-build", "--wait", "--wait-timeout", "120")
	if err := runStreamedCommand(ctx, composeWorkDir, extraEnv, logFn, "docker", waitArgs...); err != nil {
		return proj, "compose:" + proj, commitSHA, fmt.Errorf("docker compose readiness failed: %w", err)
	}
	manifest.Images, err = e.composeImageIDs(ctx, proj)
	if err != nil {
		return proj, "compose:" + proj, commitSHA, err
	}
	encoded, err = json.Marshal(manifest)
	if err != nil {
		return proj, "compose:" + proj, commitSHA, err
	}
	// Preserve the exact applied Compose/override bytes in a separate private history
	// directory. This is evidence for a rollback preview, not an automatic image rollback.
	snapshotDir := filepath.Join(e.dataDir, "compose-history", svc.ID, sanitizeName(deploymentID))
	if err := os.MkdirAll(snapshotDir, 0o700); err != nil {
		return "", "", commitSHA, fmt.Errorf("save Compose revision: %w", err)
	}
	if err := os.WriteFile(filepath.Join(snapshotDir, "compose.yml"), []byte(composeContent), 0o600); err != nil {
		return "", "", commitSHA, err
	}
	if appliedOverride != "" {
		raw, err := os.ReadFile(appliedOverride)
		if err != nil {
			return "", "", commitSHA, err
		}
		if err = os.WriteFile(filepath.Join(snapshotDir, "override.yml"), raw, 0o600); err != nil {
			return "", "", commitSHA, err
		}
	}
	metadata, err := json.Marshal(manifest)
	if err != nil {
		return "", "", commitSHA, err
	}
	if err = os.WriteFile(filepath.Join(snapshotDir, "manifest.json"), metadata, 0o600); err != nil {
		return "", "", commitSHA, err
	}
	if err := os.WriteFile(filepath.Join(stackRoot, ".tinypass-deployed.json"), encoded, 0o600); err != nil {
		return proj, "compose:" + proj, commitSHA, fmt.Errorf("record applied compose files: %w", err)
	}
	_ = os.Remove(attemptPath)
	logFn("==> Compose stack running/healthy (configured healthchecks)")
	if tasks, err := e.ListServiceTasks(ctx, svc); err == nil {
		for _, t := range tasks {
			logFn(fmt.Sprintf("==> Compose sub-service %s state=%s health=%s", t.SubService, t.State, t.Health))
		}
	}

	if opts.OnContainerReady != nil {
		if err := opts.OnContainerReady(proj); err != nil {
			return proj, "compose:" + proj, commitSHA, fmt.Errorf("entry route synchronization failed: %w", err)
		}
	}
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
		manifestName := ".tinypass-deployed.json"
		if action == "remove" {
			if _, err := os.Stat(filepath.Join(stackDir, ".tinypass-attempted.json")); err == nil {
				manifestName = ".tinypass-attempted.json"
			}
		}
		composeFile, overlay, err := composeFilesForManifest(stackDir, svc, manifestName)
		if err != nil {
			return err
		}
		args := []string{"compose", "-p", composeProjectName(svc), "-f", composeFile}
		if overlay != "" {
			args = append(args, "-f", overlay)
		}
		switch action {
		case "start", "stop", "restart":
			args = append(args, action)
		case "remove":
			args = append(args, "down", "--remove-orphans")
		default:
			return fmt.Errorf("unsupported action %q", action)
		}
		if err := runStreamedCommand(ctx, filepath.Dir(composeFile), nil, func(string) {}, "docker", args...); err != nil {
			return err
		}
		if action == "remove" {
			containers, err := e.client.ListContainers(ctx, true)
			if err != nil {
				return err
			}
			for _, c := range containers {
				if c.Labels["com.docker.compose.project"] == composeProjectName(svc) {
					return fmt.Errorf("compose stack still has containers; cleanup pending")
				}
			}
			// Preserve checkout and data: relative bind mounts may contain user state.
			return nil
		}
		if action == "start" || action == "restart" {
			waitArgs := []string{"compose", "-p", composeProjectName(svc), "-f", composeFile}
			if overlay != "" {
				waitArgs = append(waitArgs, "-f", overlay)
			}
			waitArgs = append(waitArgs, "up", "-d", "--no-recreate", "--no-build", "--wait", "--wait-timeout", "120")
			return runStreamedCommand(ctx, filepath.Dir(composeFile), nil, func(string) {}, "docker", waitArgs...)
		}
		return nil
	}

	swarmName := ContainerNameForService(svc)
	isGlobal := svc.SwarmConfig.EffectiveMode() == "global"
	switch action {
	case "start":
		if isGlobal {
			return e.client.ForceRestartSwarmServiceWithAuth(ctx, swarmName, auth)
		}
		reps := svc.Replicas
		if reps <= 0 {
			reps = 1
		}
		return e.client.ScaleSwarmServiceWithAuth(ctx, swarmName, reps, auth)
	case "stop":
		if isGlobal {
			return fmt.Errorf("global-mode Swarm services cannot be stopped via scale-to-0; switch to replicated mode or remove the service")
		}
		return e.client.ScaleSwarmService(ctx, swarmName, 0)
	case "restart":
		return e.client.ForceRestartSwarmServiceWithAuth(ctx, swarmName, auth)
	case "scale":
		if isGlobal {
			return fmt.Errorf("cannot manually scale a global-mode Swarm service")
		}
		return e.client.ScaleSwarmServiceWithAuth(ctx, swarmName, svc.Replicas, auth)
	case "remove":
		if err := e.client.RemoveSwarmService(ctx, swarmName); err != nil && !dockerNotFound(err) {
			return err
		}
		if err := e.client.RemoveContainer(ctx, swarmName, true); err != nil && !dockerNotFound(err) {
			return err
		}
		// Wait for remote confirmation before deleting local generated bind files.
		if _, err := e.client.InspectSwarmService(ctx, swarmName); err == nil {
			return fmt.Errorf("swarm service deletion not yet confirmed")
		} else if !dockerNotFound(err) {
			return err
		}
		if _, err := e.client.InspectContainer(ctx, swarmName); err == nil {
			return fmt.Errorf("container deletion not yet confirmed")
		} else if !dockerNotFound(err) {
			return err
		}
		// Generated files and local data remain available for recovery.
		return nil

	default:
		return fmt.Errorf("unsupported action %q", action)
	}
}

func dockerNotFound(err error) bool { return err != nil && strings.Contains(err.Error(), "(404):") }

type composeResolved struct {
	Services map[string]struct {
		Volumes []struct {
			Type, Source, Target string
			ReadOnly             bool `json:"read_only"`
		}
	} `json:"services"`
}

func composeResolvedConfig(ctx context.Context, dir string, extraEnv, baseArgs []string) (composeResolved, error) {
	var config composeResolved
	args := append(append([]string{}, baseArgs...), "config", "--format", "json")
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), extraEnv...)
	// Output may contain runtime secrets; parse in memory, never log the contents.
	raw, err := cmd.Output()
	if err != nil {
		return config, fmt.Errorf("cannot resolve Compose config: %w", err)
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		return config, fmt.Errorf("cannot parse Compose config")
	}
	return config, nil
}
func verifyComposeWritableBinds(old, next composeResolved) error {
	previous := map[string]string{}
	for name, svc := range old.Services {
		for _, v := range svc.Volumes {
			if (v.Type == "bind" || v.Type == "volume") && !v.ReadOnly {
				previous[name+"\x00"+v.Target] = v.Source
			}
		}
	}
	for name, svc := range next.Services {
		for _, v := range svc.Volumes {
			if (v.Type != "bind" && v.Type != "volume") || v.ReadOnly {
				continue
			}
			if source, ok := previous[name+"\x00"+v.Target]; ok && filepath.Clean(source) != filepath.Clean(v.Source) {
				return fmt.Errorf("Compose service %q writable bind target %q would move to another host path; migrate/restore explicitly before redeploy", name, v.Target)
			}
		}
	}
	return nil
}

type composeDeploymentManifest struct {
	Path         string
	CommitSHA    string
	Override     bool
	OverridePath string
	ModelHash    string
	Images       map[string]string
}

func composePathWithinStack(stackDir, rel string) (string, error) {
	if filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" {
		return "", fmt.Errorf("invalid compose path %q", rel)
	}
	full := filepath.Join(stackDir, rel)
	relative, err := filepath.Rel(stackDir, full)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("compose path outside stack")
	}
	real, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(stackDir)
	if err != nil {
		return "", err
	}
	relative, err = filepath.Rel(root, real)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("compose symlink outside stack")
	}
	return full, nil
}
func deployedComposeFiles(stackDir string, svc *store.Service) (string, string, error) {
	return composeFilesForManifest(stackDir, svc, ".tinypass-deployed.json")
}
func composeFilesForManifest(stackDir string, svc *store.Service, manifestName string) (string, string, error) {
	manifest := composeDeploymentManifest{Path: "docker-compose.yml"}
	raw, err := os.ReadFile(filepath.Join(stackDir, manifestName))
	if err == nil {
		if err = json.Unmarshal(raw, &manifest); err != nil {
			return "", "", err
		}
	} else if os.IsNotExist(err) {
		if svc.SourceType == "git_compose" || (svc.GitURL != "" && svc.ComposeYAML == "") {
			if strings.TrimSpace(svc.ComposePath) != "" {
				manifest.Path = strings.TrimSpace(svc.ComposePath)
			}
		}
		manifest.Override = true // legacy deployed stacks may have an override
	} else {
		return "", "", err
	}
	f, err := composePathWithinStack(stackDir, manifest.Path)
	if err != nil {
		return "", "", err
	}
	var overlay string
	if manifest.Override {
		candidate := filepath.Join(filepath.Dir(f), "docker-compose.tinypass.yml")
		if manifest.OverridePath != "" {
			candidate = filepath.Join(stackDir, manifest.OverridePath)
		}
		if _, err = os.Stat(candidate); err == nil {
			rel, _ := filepath.Rel(stackDir, candidate)
			overlay, err = composePathWithinStack(stackDir, rel)
			if err != nil {
				return "", "", err
			}
		} else if !os.IsNotExist(err) || raw != nil {
			return "", "", err
		}
	}
	return f, overlay, nil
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
