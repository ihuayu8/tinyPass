package store

import (
	"context"
	"fmt"
	"time"
)

// DeploymentJob is durable queue metadata and the exact state before admission.
type DeploymentJob struct {
	DeploymentID, ServiceID, OverrideImage, SnapshotID, SourceSHA string
	PriorStatus, PriorContainer, PriorDeployment                  string
}

// CreateQueuedDeployment atomically records a job and updates the service pointer.
func (s *Store) CreateQueuedDeployment(ctx context.Context, d *Deployment, j DeploymentJob) error {
	if s.dialect == DialectSQLite {
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	exec := func(q string, a ...any) error { _, e := tx.ExecContext(ctx, s.rebind(q), a...); return e }
	if err = exec("INSERT INTO deployments (id,service_id,node_id,status,phase,trigger_type,triggered_by,image_tag,commit_sha,log_path,error_msg,started_at,finished_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)", d.ID, d.ServiceID, d.NodeID, d.Status, "queued", d.TriggerType, d.TriggeredBy, d.ImageTag, d.CommitSHA, d.LogPath, d.ErrorMsg, d.StartedAt, d.FinishedAt); err != nil {
		return err
	}
	if err = exec("INSERT INTO deployment_jobs (deployment_id,service_id,override_image,snapshot_id,source_sha,prior_status,prior_container,prior_deployment) VALUES (?,?,?,?,?,?,?,?)", j.DeploymentID, j.ServiceID, j.OverrideImage, j.SnapshotID, j.SourceSHA, j.PriorStatus, j.PriorContainer, j.PriorDeployment); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, s.rebind("UPDATE services SET status='deploying',current_deployment_id=?,updated_at=? WHERE id=? AND status=? AND current_deployment_id=?"), d.ID, time.Now().Unix(), j.ServiceID, j.PriorStatus, j.PriorDeployment)
	if err != nil {
		return err
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		return fmt.Errorf("service state changed during queue admission")
	}
	return tx.Commit()
}
func (s *Store) GetDeploymentJob(ctx context.Context, id string) (DeploymentJob, error) {
	var j DeploymentJob
	err := s.queryRow(ctx, "SELECT deployment_id,service_id,override_image,snapshot_id,source_sha,prior_status,prior_container,prior_deployment FROM deployment_jobs WHERE deployment_id=?", id).Scan(&j.DeploymentID, &j.ServiceID, &j.OverrideImage, &j.SnapshotID, &j.SourceSHA, &j.PriorStatus, &j.PriorContainer, &j.PriorDeployment)
	return j, err
}

// RejectQueuedDeployment atomically cancels an unstarted admission and restores prior state.
func (s *Store) RejectQueuedDeployment(ctx context.Context, j DeploymentJob, status, reason string) error {
	if s.dialect == DialectSQLite {
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := tx.ExecContext(ctx, s.rebind("UPDATE deployments SET status=?,error_msg=?,finished_at=? WHERE id=? AND status='queued'"), status, reason, time.Now().Unix(), j.DeploymentID)
	if err != nil {
		return err
	}
	if n, e := r.RowsAffected(); e != nil || n != 1 {
		return fmt.Errorf("deployment already started")
	}
	_, err = tx.ExecContext(ctx, s.rebind("UPDATE services SET status=?,container_id=?,current_deployment_id=?,updated_at=? WHERE id=? AND current_deployment_id=?"), j.PriorStatus, j.PriorContainer, j.PriorDeployment, time.Now().Unix(), j.ServiceID, j.DeploymentID)
	if err != nil {
		return err
	}
	return tx.Commit()
}
