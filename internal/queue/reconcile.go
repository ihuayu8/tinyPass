package queue

import (
	"context"
	"fmt"
	"github.com/tinypass/tinypass/internal/store"
	"time"
)

func (m *Manager) reserveService(id, token string) bool {
	m.enqueueMu.Lock()
	defer m.enqueueMu.Unlock()
	if m.activeServices[id] != "" {
		return false
	}
	m.activeServices[id] = token
	return true
}
func (m *Manager) releaseService(id, token string) {
	m.enqueueMu.Lock()
	defer m.enqueueMu.Unlock()
	if m.activeServices[id] == token {
		delete(m.activeServices, id)
	}
}

func (m *Manager) CleanupService(ctx context.Context, svc *store.Service, detach bool) error {
	if !m.reserveService(svc.ID, "cleanup") {
		return fmt.Errorf("deployment active; cancel or wait before deleting")
	}
	defer m.releaseService(svc.ID, "cleanup")
	fresh, err := m.store.GetServiceByID(ctx, svc.ID)
	if err != nil {
		return err
	}
	svc = fresh
	if !detach {
		if err = m.store.UpdateServiceRuntime(ctx, svc.ID, "pending_cleanup", svc.ContainerID, svc.CurrentDeploymentID); err != nil {
			return err
		}
		if m.hub == nil {
			return fmt.Errorf("cleanup pending: docker connection unavailable")
		}
		if err = m.hub.ServiceAction(ctx, svc, "remove"); err != nil {
			return fmt.Errorf("cleanup pending; remote removal not confirmed: %w", err)
		}
	}
	if err = m.store.DeleteService(ctx, svc.ID); err != nil {
		return err
	}
	if m.hub != nil {
		_ = m.hub.SyncNodeRoutes(ctx, svc.NodeID)
	}
	return nil
}
func (m *Manager) reconcileLoop(ctx context.Context) {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		m.reconcileOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func (m *Manager) reconcileOnce(ctx context.Context) {
	if m.hub == nil {
		return
	}
	svcs, err := m.store.ListAllServices(ctx, "")
	if err != nil {
		return
	}
	for i := range svcs {
		sv := &svcs[i]
		if (sv.Status != "pending_cleanup" && sv.Status != "reconciling" && sv.Status != "route_error") || !m.hub.IsNodeOnline(sv.NodeID) {
			continue
		}
		c, cancel := context.WithTimeout(ctx, 45*time.Second)
		if sv.Status == "pending_cleanup" {
			_ = m.CleanupService(c, sv, false)
		} else if sv.Status == "route_error" {
			m.retryRoute(c, sv)
		} else {
			m.reconcileDeployment(c, sv)
		}
		cancel()
	}
}

// resumeQueued restores jobs that were durably accepted but never started.
// The database transition to building always precedes any remote request.
func (m *Manager) resumeQueued(ctx context.Context, sv *store.Service, dep *store.Deployment) error {
	d, err := m.store.GetDeploymentJob(ctx, dep.ID)
	if err != nil {
		return err
	}
	// Confirm that no revision matching this queued record has already appeared.
	tasks, err := m.hub.ListServiceTasks(ctx, sv)
	if err != nil && d.PriorContainer != "" {
		return err
	}
	for _, t := range tasks {
		if t.DeploymentID == dep.ID {
			return fmt.Errorf("unexpected remote revision for an unstarted job")
		}
	}
	m.enqueueMu.Lock()
	defer m.enqueueMu.Unlock()
	if m.activeServices[sv.ID] != "reconcile" {
		return fmt.Errorf("service readiness reservation changed")
	}
	if len(m.ch) >= cap(m.ch) {
		return fmt.Errorf("waiting for queue capacity")
	}
	if err = m.store.UpdateServiceRuntime(ctx, sv.ID, "deploying", sv.ContainerID, dep.ID); err != nil {
		return err
	}
	m.activeServices[sv.ID] = dep.ID
	m.ch <- fromDurable(d)
	return nil
}
func (m *Manager) reconcileDeployment(ctx context.Context, sv *store.Service) {
	if !m.reserveService(sv.ID, "reconcile") {
		return
	}
	defer m.releaseService(sv.ID, "reconcile")
	fresh, err := m.store.GetServiceByID(ctx, sv.ID)
	if err != nil || fresh.Status != "reconciling" || fresh.CurrentDeploymentID == "" {
		return
	}
	sv = fresh
	dep, err := m.store.GetDeploymentByID(ctx, sv.CurrentDeploymentID)
	if err != nil {
		return
	}
	if dep.Status == "queued" {
		_ = m.resumeQueued(ctx, sv, dep)
		return
	}
	if dep.Status != "interrupted" {
		return
	}
	// Never send a second deploy while an earlier remote request may still be executing.
	// An interrupted revision is only completed after the agent verifies all readiness
	// checks and the owner acknowledges route synchronization.
	v, e := m.loadReleaseSnapshot(ctx, dep.ID, sv)
	expected := sv
	if e == nil {
		cp := v.Service
		cp.Domains = sv.Domains
		expected = &cp
	}
	if err = m.hub.VerifyDeploymentReadiness(ctx, expected, dep.ID); err == nil {
		// A Git build that died before recording the exact source/image identity
		// cannot be called a reproducible successful release.
		if e == nil && v.Finalized && v.ImageRef != "" && (v.Service.SourceType != "git" || v.CommitSHA != "") {
			if err = m.hub.ConfirmServiceRoutes(ctx, sv); err != nil {
				_ = m.store.UpdateServiceRuntime(ctx, sv.ID, "route_error", sv.ContainerID, dep.ID)
				_ = m.store.UpdateDeployment(ctx, dep.ID, "failed", v.ImageRef, v.CommitSHA, "workload reconciled; route sync failed: "+err.Error(), time.Now().Unix())
				return
			}
			_ = m.store.MarkServiceConfigRefsApplied(ctx, sv.ID, v.RefVersions)
			_ = m.store.UpdateDeployment(ctx, dep.ID, "success", v.ImageRef, v.CommitSHA, "", time.Now().Unix())
			_ = m.store.UpdateServiceRuntime(ctx, sv.ID, "running", sv.ContainerID, dep.ID)
			return
		}
		_ = m.store.UpdateDeployment(ctx, dep.ID, "failed", "", "", "remote revision ready, but historical release identity unavailable; explicit redeploy required", time.Now().Unix())
		_ = m.store.UpdateServiceRuntime(ctx, sv.ID, "error", sv.ContainerID, dep.ID)
		return
	}
	// Agent may still be finishing an interrupted operation. Continue polling
	// during the original 20-minute job timeout plus a small grace period.
	if time.Now().Unix()-dep.StartedAt < int64((21 * time.Minute).Seconds()) {
		return
	}
	tasks, e := m.hub.ListServiceTasks(ctx, sv)
	if e != nil {
		return
	} // offline/unknown is not evidence of failure
	ready := 0
	for _, t := range tasks {
		if t.DeploymentID == dep.ID && t.DesiredState == "running" && t.State == "running" {
			ready++
		}
	}
	msg := fmt.Sprintf("interrupted deployment could not be verified; remote reports %d current running tasks; explicit redeploy required", ready)
	_ = m.store.UpdateDeployment(ctx, dep.ID, "failed", "", "", msg, time.Now().Unix())
	_ = m.store.UpdateServiceRuntime(ctx, sv.ID, "error", sv.ContainerID, dep.ID)
}

func (m *Manager) retryRoute(ctx context.Context, sv *store.Service) {
	if !m.reserveService(sv.ID, "route") {
		return
	}
	defer m.releaseService(sv.ID, "route")
	fresh, err := m.store.GetServiceByID(ctx, sv.ID)
	if err != nil || fresh.Status != "route_error" {
		return
	}
	if err = m.hub.ConfirmServiceRoutes(ctx, fresh); err != nil {
		return
	}
	_ = m.store.UpdateServiceRuntime(ctx, fresh.ID, "running", fresh.ContainerID, fresh.CurrentDeploymentID) // do not rewrite historical failed deployment as successful; the retry only confirms routing.
}
