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
	"strings"
	"sync"
	"time"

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

// DeployOptions customizes a deployment (private registry auth, rollback image override, ready callback).
type DeployOptions struct {
	RegistryAuth     *RegistryAuth
	OverrideImageTag string
	OnContainerReady func(newContainerID string) error
}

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

// ContainerNameForService returns the deterministic Docker Swarm Service name for an App/Database service.
func ContainerNameForService(svc *store.Service) string {
	shortID := svc.ID
	if len(shortID) > 8 {
		shortID = strings.ToLower(shortID[len(shortID)-8:])
	}
	return fmt.Sprintf("tp-%s-%s", sanitizeName(svc.Name), shortID)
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
		_ = e.client.EnsureNetwork(ctx, e.networkName)
		return e.deployCompose(ctx, svc, logFn)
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

	if opts.OverrideImageTag != "" {
		imageTag = opts.OverrideImageTag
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
			if opts.RegistryAuth != nil && opts.RegistryAuth.Username != "" {
				logFn(fmt.Sprintf("==> Pulling private image %s (registry: %s) ...", imageTag, opts.RegistryAuth.ServerAddress))
			} else {
				logFn(fmt.Sprintf("==> Pulling image %s ...", imageTag))
			}
			if err := e.client.PullImageWithAuth(ctx, imageTag, opts.RegistryAuth, logFn); err != nil {
				// Locally built images (common for migrated docker run / compose workloads) are not
				// available in any registry. Fall back to the local image if the daemon already has it.
				if e.client.ImageExists(ctx, imageTag) {
					logFn(fmt.Sprintf("==> Image pull failed, using local image %s", imageTag))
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
	var mounts []SwarmServiceMount
	for _, v := range svc.Volumes {
		src := strings.TrimSpace(v.Source)
		tgt := strings.TrimSpace(v.Target)
		if src == "" || tgt == "" {
			continue
		}
		mType := v.Type
		if mType != "bind" {
			mType = "volume"
		} else {
			if absSrc, err := filepath.Abs(src); err == nil {
				src = absSrc
			}
			_ = os.MkdirAll(src, 0o755)
		}
		mounts = append(mounts, SwarmServiceMount{
			Type:     mType,
			Source:   src,
			Target:   tgt,
			ReadOnly: v.ReadOnly,
		})
	}

	// Materialize File Mounts on host filesystem and mount into Swarm tasks
	if len(svc.FileMounts) > 0 {
		filesDir := filepath.Join(e.dataDir, "files", svc.ID)
		if absDir, err := filepath.Abs(filesDir); err == nil {
			filesDir = absDir
		}
		_ = os.MkdirAll(filesDir, 0o755)
		for idx, fm := range svc.FileMounts {
			if strings.TrimSpace(fm.MountPath) == "" {
				continue
			}
			base := sanitizeName(filepath.Base(fm.MountPath))
			hostFile := filepath.Join(filesDir, fmt.Sprintf("%d-%s", idx, base))
			if err := os.WriteFile(hostFile, []byte(fm.Content), 0o644); err != nil {
				return "", imageTag, commitSHA, fmt.Errorf("write file mount %s: %w", fm.MountPath, err)
			}
			mounts = append(mounts, SwarmServiceMount{
				Type:     "bind",
				Source:   hostFile,
				Target:   fm.MountPath,
				ReadOnly: true,
			})
		}
	}

	// Build Swarm EndpointSpec Published Ports
	var ports []SwarmPortConfig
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
		ports = append(ports, SwarmPortConfig{
			Protocol:      proto,
			TargetPort:    p.ContainerPort,
			PublishedPort: p.HostPort,
			PublishMode:   pubMode,
		})
	}

	labels := map[string]string{
		"tinypass.managed":       "true",
		"tinypass.service_id":    svc.ID,
		"tinypass.project_id":    svc.ProjectID,
		"tinypass.service":       svc.Name,
		"tinypass.deployment_id": deploymentID,
	}
	for k, v := range svc.CustomLabels {
		if strings.TrimSpace(k) != "" {
			labels[strings.TrimSpace(k)] = v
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

	var cmdSlice []string
	if strings.TrimSpace(svc.Command) != "" {
		cmdSlice = []string{"/bin/sh", "-c", strings.TrimSpace(svc.Command)}
	}

	spec := SwarmDeploySpec{
		Name:                swarmSvcName,
		Image:               imageTag,
		Env:                 ParseEnvLines(svc.EnvVars),
		Command:             cmdSlice,
		Workdir:             strings.TrimSpace(svc.Workdir),
		Labels:              labels,
		Mounts:              mounts,
		Ports:               ports,
		Network:             overlayNet,
		NetworkAliases:      []string{sanitizeName(svc.Name), swarmSvcName},
		Replicas:            replicas,
		UpdateOrder:         order,
		CPULimit:            svc.CPULimit,
		CPUReservation:      svc.CPUReservation,
		MemLimitBytes:       svc.MemLimitMB * 1024 * 1024,
		MemReservationBytes: svc.MemReservationMB * 1024 * 1024,
		RestartCondition:    svc.RestartPolicy,
	}

	logFn(fmt.Sprintf("==> Deploying Docker Swarm Service %s (replicas: %d, order: %s, network: %s) ...", swarmSvcName, replicas, order, overlayNet))
	swarmID, updated, err := e.client.CreateOrUpdateSwarmService(ctx, spec, opts.RegistryAuth)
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
	logFn(fmt.Sprintf("==> Swarm service %s converged (active task container %.12s)", swarmSvcName, runningCID))
	return swarmID, imageTag, commitSHA, nil
}

func (e *Executor) waitForSwarmTaskReady(ctx context.Context, svc *store.Service, swarmSvcName, overlayNet, deploymentID string, logFn func(string)) (string, error) {
	deadline := time.Now().Add(45 * time.Second)
	httpClient := &http.Client{Timeout: 3 * time.Second}
	probePort := svc.HealthcheckPort
	if probePort <= 0 && len(svc.Domains) > 0 {
		probePort = svc.Domains[0].TargetPort
	}
	probePath := strings.TrimSpace(svc.HealthcheckPath)

	logFn("==> Waiting for Docker Swarm replica task to start ...")
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		tasks, err := e.client.ListSwarmServiceTasks(ctx, swarmSvcName)
		if err == nil {
			var latestErr string
			for _, t := range tasks {
				if deploymentID != "" && t.DeploymentID != "" && t.DeploymentID != deploymentID {
					continue
				}
				if t.DesiredState == "running" && t.State == "running" && t.ContainerID != "" {
					// If HTTP healthcheck configured, verify readiness
					if probePath != "" && probePort > 0 {
						ip, ipErr := e.client.ResolveRoutableContainerIP(ctx, t.ContainerID, overlayNet)
						if ipErr == nil && ip != "" {
							p := probePath
							if !strings.HasPrefix(p, "/") {
								p = "/" + p
							}
							req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://%s:%d%s", ip, probePort, p), nil)
							if resp, rerr := httpClient.Do(req); rerr == nil {
								_ = resp.Body.Close()
								if resp.StatusCode < 500 {
									logFn(fmt.Sprintf("==> Swarm task HTTP healthcheck passed (%s -> %d)", p, resp.StatusCode))
									return t.ContainerID, nil
								}
							}
						}
					} else if probePort > 0 && svc.Type == "app" {
						if ip, ipErr := e.client.ResolveRoutableContainerIP(ctx, t.ContainerID, overlayNet); ipErr == nil && ip != "" {
							if conn, derr := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", ip, probePort), 2*time.Second); derr == nil {
								_ = conn.Close()
								return t.ContainerID, nil
							}
						}
					} else {
						return t.ContainerID, nil
					}
				}
				if t.Err != "" {
					latestErr = t.Err
				}
			}
			if latestErr != "" {
				logFn("[swarm task] " + latestErr)
			}
		}
		time.Sleep(1500 * time.Millisecond)
	}
	return "", fmt.Errorf("swarm service task did not become ready within 45s")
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
				ID:           c.ID[:12],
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

func (e *Executor) buildFromGit(ctx context.Context, svc *store.Service, imageTag string, logFn func(string)) (string, error) {
	workDir := filepath.Join(e.dataDir, "builds", svc.ID)
	_ = os.RemoveAll(workDir)
	if err := os.MkdirAll(filepath.Dir(workDir), 0o755); err != nil {
		return "", err
	}

	cloneURL := svc.GitURL
	if svc.GitToken != "" {
		if u, err := url.Parse(svc.GitURL); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
			u.User = url.UserPassword("oauth2", svc.GitToken)
			cloneURL = u.String()
		}
	}

	branch := svc.GitBranch
	if branch == "" {
		branch = "main"
	}

	logFn(fmt.Sprintf("==> Cloning %s (branch: %s) ...", svc.GitURL, branch))
	if err := runStreamedCommand(ctx, "", nil, logFn, "git", "clone", "--depth", "1", "--branch", branch, cloneURL, workDir); err != nil {
		return "", fmt.Errorf("git clone failed: %w", err)
	}

	shaOut, _ := exec.CommandContext(ctx, "git", "-C", workDir, "rev-parse", "--short", "HEAD").Output()
	commitSHA := strings.TrimSpace(string(shaOut))
	if commitSHA != "" {
		logFn("==> Checked out commit " + commitSHA)
	}

	buildCtx := filepath.Join(workDir, filepath.Clean(svc.BuildContext))
	dockerfile := filepath.Join(workDir, filepath.Clean(svc.DockerfilePath))
	if !strings.HasPrefix(buildCtx, workDir) || !strings.HasPrefix(dockerfile, workDir) {
		return commitSHA, fmt.Errorf("invalid build context or dockerfile path")
	}

	logFn(fmt.Sprintf("==> Building Docker image %s ...", imageTag))
	args := []string{"build", "-f", dockerfile, "-t", imageTag}
	for _, kv := range ParseEnvLines(svc.EnvVars) {
		args = append(args, "--build-arg", kv)
	}
	args = append(args, buildCtx)
	if err := runStreamedCommand(ctx, workDir, []string{"DOCKER_BUILDKIT=1"}, logFn, "docker", args...); err != nil {
		return commitSHA, fmt.Errorf("docker build failed: %w", err)
	}
	return commitSHA, nil
}

func (e *Executor) deployCompose(ctx context.Context, svc *store.Service, logFn func(string)) (string, string, string, error) {
	if strings.TrimSpace(svc.ComposeYAML) == "" {
		return "", "", "", fmt.Errorf("compose_yaml is required for compose services")
	}
	stackDir := filepath.Join(e.dataDir, "stacks", svc.ID)
	if err := os.MkdirAll(stackDir, 0o755); err != nil {
		return "", "", "", err
	}
	composeFile := filepath.Join(stackDir, "docker-compose.yml")
	if err := os.WriteFile(composeFile, []byte(svc.ComposeYAML), 0o644); err != nil {
		return "", "", "", err
	}
	envFile := filepath.Join(stackDir, ".env")
	if err := os.WriteFile(envFile, []byte(svc.EnvVars), 0o600); err != nil {
		return "", "", "", err
	}

	proj := composeProjectName(svc)
	logFn(fmt.Sprintf("==> Deploying Compose stack %s ...", proj))
	if err := runStreamedCommand(ctx, stackDir, nil, logFn, "docker", "compose", "-p", proj, "-f", composeFile, "up", "-d", "--remove-orphans", "--build"); err != nil {
		return "", "", "", fmt.Errorf("docker compose up failed: %w", err)
	}
	logFn("==> Compose stack is up")
	return proj, "compose:" + proj, "", nil
}

// ServiceAction executes start / stop / restart / scale / remove on Swarm Services or Compose stacks.
func (e *Executor) ServiceAction(ctx context.Context, svc *store.Service, action string) error {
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
		return e.client.ScaleSwarmService(ctx, swarmName, reps)
	case "stop":
		return e.client.ScaleSwarmService(ctx, swarmName, 0)
	case "restart":
		return e.client.ForceRestartSwarmService(ctx, swarmName)
	case "scale":
		return e.client.ScaleSwarmService(ctx, swarmName, svc.Replicas)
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

// StreamServiceLogs streams aggregated Swarm Service logs or Compose stack logs.
func (e *Executor) StreamServiceLogs(ctx context.Context, svc *store.Service, tail int, follow bool, onLine func(string)) error {
	if svc.Type == "compose" {
		stackDir := filepath.Join(e.dataDir, "stacks", svc.ID)
		composeFile := filepath.Join(stackDir, "docker-compose.yml")
		proj := composeProjectName(svc)
		args := []string{"compose", "-p", proj, "-f", composeFile, "logs", "--timestamps", "--tail", fmt.Sprintf("%d", tail)}
		if follow {
			args = append(args, "-f")
		}
		return runStreamedCommand(ctx, stackDir, nil, onLine, "docker", args...)
	}
	swarmName := ContainerNameForService(svc)
	if _, err := e.client.InspectSwarmService(ctx, swarmName); err == nil {
		return e.client.StreamSwarmServiceLogs(ctx, swarmName, tail, follow, onLine)
	}
	// Fallback to standalone container logs if legacy container exists
	target := svc.ContainerID
	if target == "" {
		target = swarmName
	}
	return e.client.StreamContainerLogs(ctx, target, tail, follow, onLine)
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
	}

	// Fallback for legacy container
	if svc.ContainerID != "" {
		if ip, err := e.client.ResolveRoutableContainerIP(ctx, svc.ContainerID, e.networkName); err == nil && ip != "" {
			return fmt.Sprintf("http://%s:%d", ip, targetPort), nil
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
