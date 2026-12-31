package queue

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/store"
)

type job struct {
	deploymentID     string
	serviceID        string
	overrideImageTag string
	snapshotID       string
	sourceCommitSHA  string
}

// NotifyHook dispatches system notifications (deploy_success / deploy_failed).
type NotifyHook func(ctx context.Context, eventType, title, body, severity string)

// Manager runs an in-process bounded worker pool for service deployments & rollbacks
// with live SSE log fan-out, zero-downtime route cutover, and persistent log files.
type Manager struct {
	store      *store.Store
	hub        *hub.Hub
	dataDir    string
	workers    int
	logger     *slog.Logger
	notifyHook NotifyHook

	ch             chan job
	enqueueMu      sync.Mutex
	activeServices map[string]string

	runMu          sync.Mutex
	runningCancels map[string]context.CancelFunc
	cancelled      map[string]bool

	logMu   sync.RWMutex
	logSubs map[string]map[chan string]struct{}
}

func NewManager(st *store.Store, h *hub.Hub, dataDir string, workers int, logger *slog.Logger) *Manager {
	if workers < 1 {
		workers = 1
	}
	return &Manager{
		store:          st,
		hub:            h,
		dataDir:        dataDir,
		workers:        workers,
		logger:         logger,
		ch:             make(chan job, 64),
		activeServices: make(map[string]string),
		runningCancels: make(map[string]context.CancelFunc),
		cancelled:      make(map[string]bool),
		logSubs:        make(map[string]map[chan string]struct{}),
	}
}

func (m *Manager) SetNotifyHook(fn NotifyHook) {
	m.notifyHook = fn
}

func (m *Manager) notifyDeploy(eventType, title, body, severity string) {
	if m.notifyHook == nil {
		return
	}
	go m.notifyHook(context.Background(), eventType, title, body, severity)
}

func (m *Manager) Start(ctx context.Context) {
	go m.reconcileLoop(ctx)
	for i := 0; i < m.workers; i++ {
		go m.worker(ctx)
	}
}

// Enqueue creates a Deployment record and schedules it for execution.
func (m *Manager) Enqueue(ctx context.Context, svc *store.Service, triggerType, triggeredBy string) (*store.Deployment, error) {
	return m.enqueueInternal(ctx, svc, triggerType, triggeredBy, "", "")
}

// EnqueueRollback re-deploys a historical successful image tag via the same zero-downtime pipeline.
func (m *Manager) EnqueueRollback(ctx context.Context, svc *store.Service, targetImageTag, triggeredBy string) (*store.Deployment, error) {
	return m.enqueueInternal(ctx, svc, "rollback", triggeredBy, targetImageTag, "")
}

func automaticTrigger(t string) bool {
	return t == "webhook" || t == "cron" || t == "auto" || t == "autodeploy"
}
func fromDurable(j store.DeploymentJob) job {
	return job{deploymentID: j.DeploymentID, serviceID: j.ServiceID, overrideImageTag: j.OverrideImage, snapshotID: j.SnapshotID, sourceCommitSHA: j.SourceSHA}
}
func (m *Manager) enqueueInternal(ctx context.Context, svc *store.Service, triggerType, triggeredBy, overrideImageTag, snapshotID string, sourceSHA ...string) (*store.Deployment, error) {
	m.enqueueMu.Lock()
	defer m.enqueueMu.Unlock()
	if m.activeServices == nil {
		m.activeServices = map[string]string{}
	}
	if active := m.activeServices[svc.ID]; active != "" {
		dep, err := m.store.GetDeploymentByID(ctx, active)
		if automaticTrigger(triggerType) && err == nil && dep.Status == "queued" && automaticTrigger(dep.TriggerType) {
			return dep, nil
		}
		return nil, fmt.Errorf("service already has a queued or active deployment")
	}
	if fresh, err := m.store.GetServiceByID(ctx, svc.ID); err != nil {
		return nil, err
	} else {
		svc = fresh
	}
	if svc.Status == "pending_cleanup" || svc.Status == "reconciling" {
		return nil, fmt.Errorf("service is pending cleanup")
	}
	if len(m.ch) >= cap(m.ch) {
		return nil, fmt.Errorf("deployment queue full")
	}
	depID := store.NewID()
	logPath := filepath.Join(m.dataDir, "logs", "deployments", depID+".log")
	dep := &store.Deployment{
		ID:          depID,
		ServiceID:   svc.ID,
		ServiceName: svc.Name,
		NodeID:      svc.NodeID,
		Status:      "queued",
		Phase:       "queued",
		TriggerType: triggerType,
		TriggeredBy: triggeredBy,
		ImageTag:    overrideImageTag,
		LogPath:     logPath,
		StartedAt:   time.Now().Unix(),
	}
	var promotionSHA string
	if len(sourceSHA) > 0 {
		promotionSHA = sourceSHA[0]
	}
	durable := store.DeploymentJob{DeploymentID: depID, ServiceID: svc.ID, OverrideImage: overrideImageTag, SnapshotID: snapshotID, SourceSHA: promotionSHA, PriorStatus: svc.Status, PriorContainer: svc.ContainerID, PriorDeployment: svc.CurrentDeploymentID}
	if err := m.store.CreateQueuedDeployment(ctx, dep, durable); err != nil {
		return nil, err
	}
	m.activeServices[svc.ID] = depID
	select {
	case m.ch <- fromDurable(durable):
		return dep, nil
	default:
		delete(m.activeServices, svc.ID)
		if err := m.store.RejectQueuedDeployment(ctx, durable, "failed", "deployment queue full"); err != nil {
			return nil, fmt.Errorf("deployment queue full; state restoration failed: %w", err)
		}
		return nil, fmt.Errorf("deployment queue full")
	}
}

// SubscribeLogs streams historical log lines (from file) followed by live lines for an active deployment.
func (m *Manager) SubscribeLogs(deploymentID string) ([]string, chan string, func()) {
	logPath := filepath.Join(m.dataDir, "logs", "deployments", deploymentID+".log")
	var history []string
	if f, err := os.Open(logPath); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			history = append(history, sc.Text())
		}
		_ = f.Close()
	}

	ch := make(chan string, 128)
	m.logMu.Lock()
	if m.logSubs[deploymentID] == nil {
		m.logSubs[deploymentID] = make(map[chan string]struct{})
	}
	m.logSubs[deploymentID][ch] = struct{}{}
	m.logMu.Unlock()

	cancel := func() {
		m.logMu.Lock()
		if subs, ok := m.logSubs[deploymentID]; ok {
			delete(subs, ch)
			if len(subs) == 0 {
				delete(m.logSubs, deploymentID)
			}
		}
		m.logMu.Unlock()
	}
	return history, ch, cancel
}

func (m *Manager) emitLog(deploymentID string, f *os.File, line string) {
	tsLine := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), line)
	if f != nil {
		_, _ = f.WriteString(tsLine + "\n")
	}
	m.logMu.RLock()
	subs := m.logSubs[deploymentID]
	for ch := range subs {
		select {
		case ch <- tsLine:
		default:
		}
	}
	m.logMu.RUnlock()
}

func (m *Manager) worker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-m.ch:
			// Serialize the queued-to-building transition with admission/dedup.
			m.enqueueMu.Lock()
			dep, err := m.store.GetDeploymentByID(ctx, j.deploymentID)
			started := err == nil && dep.Status == "queued"
			if started {
				started = m.store.UpdateDeployment(ctx, j.deploymentID, "building", "", "", "", 0) == nil
			}
			m.enqueueMu.Unlock()
			if started {
				m.runJob(ctx, j)
			}
			m.enqueueMu.Lock()
			if m.activeServices[j.serviceID] == j.deploymentID {
				delete(m.activeServices, j.serviceID)
			}
			m.enqueueMu.Unlock()
		}
	}
}

// Cancel aborts a queued or currently executing deployment cleanly.
func (m *Manager) Cancel(ctx context.Context, deploymentID string) error {
	m.enqueueMu.Lock()
	defer m.enqueueMu.Unlock()
	dep, err := m.store.GetDeploymentByID(ctx, deploymentID)
	if err != nil {
		return err
	}
	if dep.Status == "success" || dep.Status == "failed" || dep.Status == "cancelled" {
		return fmt.Errorf("deployment already finished (%s)", dep.Status)
	}

	if dep.Status == "queued" {
		d, err := m.store.GetDeploymentJob(ctx, deploymentID)
		if err != nil {
			// Pre-upgrade queued record: no exact predecessor is available. Cancel
			// it without claiming a prior version is ready or overwriting another job.
			if err = m.store.UpdateDeployment(ctx, dep.ID, "cancelled", dep.ImageTag, dep.CommitSHA, "legacy queued deployment cancelled", time.Now().Unix()); err != nil {
				return err
			}
			if svc, e := m.store.GetServiceByID(ctx, dep.ServiceID); e == nil && svc.CurrentDeploymentID == dep.ID && svc.Status == "deploying" {
				return m.store.RestoreServiceRuntime(ctx, svc.ID, "error", svc.ContainerID, dep.ID)
			}
			return nil
		}
		if err = m.store.RejectQueuedDeployment(ctx, d, "cancelled", "cancelled by user"); err != nil {
			return err
		}
		// Worker will ignore the cancelled durable record even if already buffered.
		if m.activeServices[dep.ServiceID] == deploymentID {
			delete(m.activeServices, dep.ServiceID)
		}
		return nil
	}
	m.runMu.Lock()
	m.cancelled[deploymentID] = true
	cancelFn := m.runningCancels[deploymentID]
	m.runMu.Unlock()

	logPath := filepath.Join(m.dataDir, "logs", "deployments", deploymentID+".log")
	_ = os.MkdirAll(filepath.Dir(logPath), 0o755)
	if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		m.emitLog(deploymentID, f, "==> Deployment cancelled by user")
		_ = f.Close()
	} else {
		m.emitLog(deploymentID, nil, "==> Deployment cancelled by user")
	}

	if cancelFn != nil {
		cancelFn()
	}
	_ = m.store.UpdateDeployment(ctx, deploymentID, "cancelled", dep.ImageTag, dep.CommitSHA, "cancelled by user", time.Now().Unix())
	if svc, serr := m.store.GetServiceByID(ctx, dep.ServiceID); serr == nil && svc != nil && svc.Status == "deploying" {
		nextSt := "idle"
		if svc.ContainerID != "" {
			nextSt = "error"
		}
		_ = m.store.UpdateServiceRuntime(ctx, svc.ID, nextSt, svc.ContainerID, "")
	}
	return nil
}

func (m *Manager) isCancelled(deploymentID string) bool {
	m.runMu.Lock()
	defer m.runMu.Unlock()
	return m.cancelled[deploymentID]
}

func (m *Manager) runJob(ctx context.Context, j job) {
	depCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	m.runMu.Lock()
	if m.cancelled[j.deploymentID] {
		delete(m.cancelled, j.deploymentID)
		m.runMu.Unlock()
		cancel()
		return
	}
	m.runningCancels[j.deploymentID] = cancel
	m.runMu.Unlock()
	defer func() {
		cancel()
		m.runMu.Lock()
		delete(m.runningCancels, j.deploymentID)
		delete(m.cancelled, j.deploymentID)
		m.runMu.Unlock()
	}()

	svc, err := m.store.GetServiceByID(depCtx, j.serviceID)
	if err != nil {
		_ = m.store.UpdateDeployment(depCtx, j.deploymentID, "failed", "", "", "service not found", time.Now().Unix())
		return
	}

	logPath := filepath.Join(m.dataDir, "logs", "deployments", j.deploymentID+".log")
	_ = os.MkdirAll(filepath.Dir(logPath), 0o755)
	logFile, _ := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if logFile != nil {
		defer logFile.Close()
	}

	logFn := func(line string) {
		m.emitLog(j.deploymentID, logFile, line)
	}

	logFn(fmt.Sprintf("Starting deployment %s for service %q on node %s", j.deploymentID, svc.Name, svc.NodeID))

	// Resolve private registry credentials (explicit registry_id first, then automatic match by image host)
	var regAuth *docker.RegistryAuth
	var composeRegs []docker.RegistryAuth
	effectiveImage := strings.TrimSpace(j.overrideImageTag)
	if effectiveImage == "" {
		effectiveImage = strings.TrimSpace(svc.Image)
	}

	if svc.Type == "compose" {
		if regs, rerr := m.store.ListRegistriesWithSecrets(depCtx); rerr == nil && len(regs) > 0 {
			composeRegs = make([]docker.RegistryAuth, 0, len(regs))
			for _, reg := range regs {
				if norm := (&docker.RegistryAuth{
					Username:      reg.Username,
					Password:      reg.Password,
					ServerAddress: reg.ServerURL,
				}).Normalized(""); norm != nil {
					composeRegs = append(composeRegs, *norm)
				}
			}
		}
	} else if svc.SourceType != "git" || j.overrideImageTag != "" {
		if svc.RegistryID != "" {
			if reg, rerr := m.store.GetRegistryByID(depCtx, svc.RegistryID); rerr == nil && reg != nil {
				regAuth = (&docker.RegistryAuth{
					Username:      reg.Username,
					Password:      reg.Password,
					ServerAddress: reg.ServerURL,
				}).Normalized(effectiveImage)
				if regAuth != nil {
					logFn(fmt.Sprintf("==> Using configured registry credential %q (%s, user: %s)", reg.Name, regAuth.ServerAddress, regAuth.Username))
				}
			}
		}
		if regAuth == nil && effectiveImage != "" {
			if regs, rerr := m.store.ListRegistriesWithSecrets(depCtx); rerr == nil && len(regs) > 0 {
				if matched := docker.MatchRegistryForImage(effectiveImage, regs); matched != nil {
					regAuth = (&docker.RegistryAuth{
						Username:      matched.Username,
						Password:      matched.Password,
						ServerAddress: matched.ServerURL,
					}).Normalized(effectiveImage)
					if regAuth != nil {
						logFn(fmt.Sprintf("==> Auto-matched registry credential %q (%s, user: %s) for image %s", matched.Name, regAuth.ServerAddress, regAuth.Username, effectiveImage))
					}
				}
			}
		}
	}

	opts := docker.DeployOptions{
		OnPhase: func(phase string) {
			if err := m.store.SetDeploymentPhase(depCtx, j.deploymentID, phase); err != nil {
				m.logger.Warn("deployment phase", "deployment", j.deploymentID, "err", err)
			}
		},
		RegistryAuth:      regAuth,
		ComposeRegistries: composeRegs,
		OverrideImageTag:  j.overrideImageTag,
		OnContainerReady: func(newCID string) error {
			// Persist new container ID and atomically flip Go reverse proxy routes BEFORE stopping old container
			_ = m.store.UpdateServiceRuntime(depCtx, svc.ID, "deploying", newCID, j.deploymentID)
			return m.hub.SyncNodeRoutes(depCtx, svc.NodeID)
		},
	}

	deploySvc, configMounts, appliedByRefID, prepErr := m.prepareServiceForDeploy(depCtx, svc, logFn)
	originalSHA := j.sourceCommitSHA
	if j.snapshotID != "" {
		v, e := m.loadReleaseSnapshot(depCtx, j.snapshotID, svc)
		prepErr = e
		if e == nil {
			cp := v.Service
			cp.ContainerID = svc.ContainerID
			cp.CurrentDeploymentID = svc.CurrentDeploymentID
			cp.GitToken = svc.GitToken
			cp.GitSSHKey = svc.GitSSHKey
			cp.Domains = svc.Domains
			deploySvc = &cp
			configMounts = v.ConfigMounts
			appliedByRefID = v.RefVersions
			originalSHA = v.CommitSHA
		}
	}
	if prepErr == nil {
		prepErr = m.saveReleaseSnapshot(depCtx, j.deploymentID, deploySvc, configMounts, appliedByRefID, effectiveImage, originalSHA)
	}

	if prepErr != nil {
		logFn("ERROR: " + prepErr.Error())
		_ = m.store.UpdateDeployment(depCtx, j.deploymentID, "failed", "", "", prepErr.Error(), time.Now().Unix())
		nextStatus := "error"
		if svc.ContainerID != "" && svc.ZeroDowntime {
			nextStatus = "error" // remote state may have rolled back; do not infer readiness
		}
		_ = m.store.UpdateServiceRuntime(depCtx, svc.ID, nextStatus, svc.ContainerID, j.deploymentID)
		m.notifyDeploy(
			"deploy_failed",
			fmt.Sprintf("服务「%s」部署失败", svc.Name),
			fmt.Sprintf("部署 ID: %s\n节点: %s\n错误: %s", j.deploymentID, svc.NodeID, prepErr.Error()),
			"critical",
		)
		return
	}
	opts.ConfigMounts = configMounts
	if svc.Type == "compose" && j.snapshotID != "" {
		opts.ComposeRollbackID = j.snapshotID
		opts.OverrideImageTag = ""
	}
	cid, imageTag, commitSHA, err := m.hub.DeployService(depCtx, deploySvc, j.deploymentID, opts, logFn)
	if m.isCancelled(j.deploymentID) && err == nil {
		err = context.Canceled
	}
	if commitSHA == "" {
		commitSHA = originalSHA
	}
	if e := m.saveReleaseSnapshot(context.Background(), j.deploymentID, deploySvc, configMounts, appliedByRefID, imageTag, commitSHA, err == nil); e != nil && err == nil {
		err = fmt.Errorf("deployment snapshot update failed: %w", e)
	}
	if err != nil {
		if m.isCancelled(j.deploymentID) {
			logFn("==> Deployment aborted due to cancellation")
			_ = m.store.UpdateDeployment(context.Background(), j.deploymentID, "cancelled", imageTag, commitSHA, "cancelled by user", time.Now().Unix())
			nextStatus := "idle"
			if svc.ContainerID != "" {
				nextStatus = "running"
			}
			_ = m.store.UpdateServiceRuntime(context.Background(), svc.ID, nextStatus, svc.ContainerID, "")
			return
		}
		logFn("ERROR: " + err.Error())
		_ = m.store.UpdateDeployment(depCtx, j.deploymentID, "failed", imageTag, commitSHA, err.Error(), time.Now().Unix())

		effectiveCID := cid
		if effectiveCID == "" {
			effectiveCID = svc.ContainerID
		}
		nextStatus := "error"
		if svc.ContainerID != "" && svc.ZeroDowntime {
			nextStatus = "running"
		}

		_ = m.store.UpdateServiceRuntime(depCtx, svc.ID, nextStatus, effectiveCID, j.deploymentID)
		if nextStatus == "running" {
			_ = m.hub.SyncNodeRoutes(depCtx, svc.NodeID)
		}
		m.logger.Error("deployment failed", "deployment", j.deploymentID, "service", svc.Name, "effective_status", nextStatus, "err", err)
		m.notifyDeploy(
			"deploy_failed",
			fmt.Sprintf("服务「%s」部署失败", svc.Name),
			fmt.Sprintf("部署 ID: %s\n节点: %s\n错误: %s", j.deploymentID, svc.NodeID, err.Error()),
			"critical",
		)
		return
	}

	_ = m.store.UpdateServiceRuntime(depCtx, svc.ID, "deploying", cid, j.deploymentID)
	_ = m.store.SetDeploymentPhase(depCtx, j.deploymentID, "route")
	logFn("==> Syncing reverse proxy routes & automatic HTTPS ...")
	if syncErr := m.hub.ConfirmServiceRoutes(depCtx, svc); syncErr != nil {
		logFn("ERROR: workload ready, entrance route sync failed: " + syncErr.Error())
		_ = m.store.UpdateServiceRuntime(context.Background(), svc.ID, "route_error", cid, j.deploymentID)
		_ = m.store.UpdateDeployment(context.Background(), j.deploymentID, "failed", imageTag, commitSHA, "workload ready; route sync failed: "+syncErr.Error(), time.Now().Unix())
		return
	}

	if len(appliedByRefID) > 0 {
		if err := m.store.MarkServiceConfigRefsApplied(depCtx, svc.ID, appliedByRefID); err != nil {
			logFn("[warn] mark configmap applied versions: " + err.Error())
		}
	}
	_ = m.store.UpdateDeployment(depCtx, j.deploymentID, "success", imageTag, commitSHA, "", time.Now().Unix())
	_ = m.store.UpdateServiceRuntime(depCtx, svc.ID, "running", cid, j.deploymentID)
	logFn("==> All target workload replicas ready; configured proxy acknowledged. External DNS/TLS/HTTP reachability is monitored separately.")
	logFn("==> Deployment succeeded!")
	m.logger.Info("deployment succeeded", "deployment", j.deploymentID, "service", svc.Name)
	m.notifyDeploy(
		"deploy_success",
		fmt.Sprintf("服务「%s」部署成功", svc.Name),
		fmt.Sprintf("部署 ID: %s\n镜像: %s\n节点: %s", j.deploymentID, imageTag, svc.NodeID),
		"info",
	)
}
