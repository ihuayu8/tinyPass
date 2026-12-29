package queue

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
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

// Manager runs an in-process bounded worker pool for service deployments & rollbacks
// with live SSE log fan-out, zero-downtime route cutover, and persistent log files.
type Manager struct {
	store   *store.Store
	hub     *hub.Hub
	dataDir string
	workers int
	logger  *slog.Logger

	ch chan job

	logMu   sync.RWMutex
	logSubs map[string]map[chan string]struct{}
}

func NewManager(st *store.Store, h *hub.Hub, dataDir string, workers int, logger *slog.Logger) *Manager {
	if workers < 1 {
		workers = 1
	}
	return &Manager{
		store:   st,
		hub:     h,
		dataDir: dataDir,
		workers: workers,
		logger:  logger,
		ch:      make(chan job, 64),
		logSubs: make(map[string]map[chan string]struct{}),
	}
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

func (m *Manager) runJob(ctx context.Context, j job) {
	depCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()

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

	// Resolve private registry credentials if configured
	var regAuth *docker.RegistryAuth
	if svc.RegistryID != "" {
		if reg, err := m.store.GetRegistryByID(depCtx, svc.RegistryID); err == nil {
			regAuth = &docker.RegistryAuth{
				Username:      reg.Username,
				Password:      reg.Password,
				ServerAddress: reg.ServerURL,
			}
		}
	}

	opts := docker.DeployOptions{
		RegistryAuth:     regAuth,
		OverrideImageTag: j.overrideImageTag,
		OnContainerReady: func(newCID string) error {
			// Persist new container ID and atomically flip Go reverse proxy routes BEFORE stopping old container
			_ = m.store.UpdateServiceRuntime(depCtx, svc.ID, "running", newCID, j.deploymentID)
			return m.hub.SyncNodeRoutes(depCtx, svc.NodeID)
		},
	}

	cid, imageTag, commitSHA, err := m.hub.DeployService(depCtx, svc, j.deploymentID, opts, logFn)
	if err != nil {
		logFn("ERROR: " + err.Error())
		_ = m.store.UpdateDeployment(depCtx, j.deploymentID, "failed", imageTag, commitSHA, err.Error(), time.Now().Unix())
		// Preserve running status if zero-downtime kept previous container alive
		nextStatus := "error"
		if svc.ContainerID != "" && svc.ZeroDowntime {
			nextStatus = "running"
		}
		_ = m.store.UpdateServiceRuntime(depCtx, svc.ID, nextStatus, svc.ContainerID, j.deploymentID)
		m.logger.Error("deployment failed", "deployment", j.deploymentID, "service", svc.Name, "err", err)
		return
	}

	_ = m.store.UpdateServiceRuntime(depCtx, svc.ID, "running", cid, j.deploymentID)
	logFn("==> Syncing reverse proxy routes & automatic HTTPS ...")
	if syncErr := m.hub.SyncNodeRoutes(depCtx, svc.NodeID); syncErr != nil {
		logFn("[warn] route sync: " + syncErr.Error())
	}

	_ = m.store.UpdateDeployment(depCtx, j.deploymentID, "success", imageTag, commitSHA, "", time.Now().Unix())
	logFn("==> Deployment succeeded!")
	m.logger.Info("deployment succeeded", "deployment", j.deploymentID, "service", svc.Name)
}
