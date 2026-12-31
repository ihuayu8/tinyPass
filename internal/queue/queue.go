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

	ch chan job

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
	for i := 0; i < m.workers; i++ {
		go m.worker(ctx)
	}
}

// Enqueue creates a Deployment record and schedules it for execution.
func (m *Manager) Enqueue(ctx context.Context, svc *store.Service, triggerType, triggeredBy string) (*store.Deployment, error) {
	return m.enqueueInternal(ctx, svc, triggerType, triggeredBy, "")
}

// EnqueueRollback re-deploys a historical successful image tag via the same zero-downtime pipeline.
func (m *Manager) EnqueueRollback(ctx context.Context, svc *store.Service, targetImageTag, triggeredBy string) (*store.Deployment, error) {
	return m.enqueueInternal(ctx, svc, "rollback", triggeredBy, targetImageTag)
}

func (m *Manager) enqueueInternal(ctx context.Context, svc *store.Service, triggerType, triggeredBy, overrideImageTag string) (*store.Deployment, error) {
	depID := store.NewID()
	logPath := filepath.Join(m.dataDir, "logs", "deployments", depID+".log")
	dep := &store.Deployment{
		ID:          depID,
		ServiceID:   svc.ID,
		ServiceName: svc.Name,
		NodeID:      svc.NodeID,
		Status:      "queued",
		TriggerType: triggerType,
		TriggeredBy: triggeredBy,
		ImageTag:    overrideImageTag,
		LogPath:     logPath,
		StartedAt:   time.Now().Unix(),
	}
	if err := m.store.CreateDeployment(ctx, dep); err != nil {
		return nil, err
	}
	_ = m.store.UpdateServiceRuntime(ctx, svc.ID, "deploying", svc.ContainerID, depID)

	select {
	case m.ch <- job{deploymentID: depID, serviceID: svc.ID, overrideImageTag: overrideImageTag}:
		return dep, nil
	default:
		_ = m.store.UpdateDeployment(ctx, depID, "failed", "", "", "deployment queue full", time.Now().Unix())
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
			m.runJob(ctx, j)
		}
	}
}

// Cancel aborts a queued or currently executing deployment cleanly.
func (m *Manager) Cancel(ctx context.Context, deploymentID string) error {
	dep, err := m.store.GetDeploymentByID(ctx, deploymentID)
	if err != nil {
		return err
	}
	if dep.Status == "success" || dep.Status == "failed" || dep.Status == "cancelled" {
		return fmt.Errorf("deployment already finished (%s)", dep.Status)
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
			nextSt = "running"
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
	if m.isCancelled(j.deploymentID) {
		return
	}
	depCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	m.runMu.Lock()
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

	_ = m.store.UpdateDeployment(depCtx, j.deploymentID, "building", "", "", "", 0)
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
		RegistryAuth:      regAuth,
		ComposeRegistries: composeRegs,
		OverrideImageTag:  j.overrideImageTag,
		OnContainerReady: func(newCID string) error {
			// Persist new container ID and atomically flip Go reverse proxy routes BEFORE stopping old container
			_ = m.store.UpdateServiceRuntime(depCtx, svc.ID, "running", newCID, j.deploymentID)
			return m.hub.SyncNodeRoutes(depCtx, svc.NodeID)
		},
	}

	deploySvc, configMounts, appliedByRefID, prepErr := m.prepareServiceForDeploy(depCtx, svc, logFn)
	if prepErr != nil {
		logFn("ERROR: " + prepErr.Error())
		_ = m.store.UpdateDeployment(depCtx, j.deploymentID, "failed", "", "", prepErr.Error(), time.Now().Unix())
		nextStatus := "error"
		if svc.ContainerID != "" && svc.ZeroDowntime {
			nextStatus = "running"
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
	cid, imageTag, commitSHA, err := m.hub.DeployService(depCtx, deploySvc, j.deploymentID, opts, logFn)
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
		// Double-check live Swarm tasks: a replica may already be running even if readiness probing timed out.
		if svc.Type != "compose" && effectiveCID != "" {
			chkCtx, chkCancel := context.WithTimeout(context.Background(), 6*time.Second)
			if tasks, terr := m.hub.ListServiceTasks(chkCtx, svc); terr == nil {
				for _, t := range tasks {
					if t.DesiredState == "running" && t.State == "running" && t.ContainerID != "" {
						nextStatus = "running"
						logFn(fmt.Sprintf("==> Detected running Swarm replica task (%.12s); keeping service status as running", t.ContainerID))
						break
					}
				}
			}
			chkCancel()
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

	_ = m.store.UpdateServiceRuntime(depCtx, svc.ID, "running", cid, j.deploymentID)
	logFn("==> Syncing reverse proxy routes & automatic HTTPS ...")
	if syncErr := m.hub.SyncNodeRoutes(depCtx, svc.NodeID); syncErr != nil {
		logFn("[warn] route sync: " + syncErr.Error())
	}

	if len(appliedByRefID) > 0 {
		if err := m.store.MarkServiceConfigRefsApplied(depCtx, svc.ID, appliedByRefID); err != nil {
			logFn("[warn] mark configmap applied versions: " + err.Error())
		}
	}
	_ = m.store.UpdateDeployment(depCtx, j.deploymentID, "success", imageTag, commitSHA, "", time.Now().Unix())
	logFn("==> Deployment succeeded!")
	m.logger.Info("deployment succeeded", "deployment", j.deploymentID, "service", svc.Name)
	m.notifyDeploy(
		"deploy_success",
		fmt.Sprintf("服务「%s」部署成功", svc.Name),
		fmt.Sprintf("部署 ID: %s\n镜像: %s\n节点: %s", j.deploymentID, imageTag, svc.NodeID),
		"info",
	)
}
