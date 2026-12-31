package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

func (s *Store) CreateCronJob(ctx context.Context, j *CronJob) error {
	now := time.Now().Unix()
	if j.ID == "" {
		j.ID = NewID()
	}
	if j.Mode == "" {
		j.Mode = "exec"
	}
	if j.TimeoutSec <= 0 {
		j.TimeoutSec = 300
	}
	if j.LastStatus == "" {
		j.LastStatus = "idle"
	}
	j.CreatedAt = now
	j.UpdatedAt = now
	_, err := s.exec(ctx,
		`INSERT INTO cron_jobs (
			id, project_id, service_id, node_id, name, mode, cron_expr, command, image,
			enabled, timeout_sec, notify_on_fail, last_run_at, last_status, next_run_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		j.ID, j.ProjectID, j.ServiceID, j.NodeID, j.Name, j.Mode, j.CronExpr, j.Command, j.Image,
		j.Enabled, j.TimeoutSec, j.NotifyOnFail, j.LastRunAt, j.LastStatus, j.NextRunAt, j.CreatedAt, j.UpdatedAt,
	)
	return err
}

const cronJobSelectSQL = `
	SELECT c.id, c.project_id, c.service_id, COALESCE(sv.name, ''), c.node_id, c.name, c.mode,
	       c.cron_expr, c.command, c.image, c.enabled, c.timeout_sec, c.notify_on_fail,
	       c.last_run_at, c.last_status, c.next_run_at, c.created_at, c.updated_at
	  FROM cron_jobs c
	  LEFT JOIN services sv ON sv.id = c.service_id
`

func scanCronJob(scanner interface{ Scan(...any) error }) (*CronJob, error) {
	var j CronJob
	if err := scanner.Scan(
		&j.ID, &j.ProjectID, &j.ServiceID, &j.ServiceName, &j.NodeID, &j.Name, &j.Mode,
		&j.CronExpr, &j.Command, &j.Image, &j.Enabled, &j.TimeoutSec, &j.NotifyOnFail,
		&j.LastRunAt, &j.LastStatus, &j.NextRunAt, &j.CreatedAt, &j.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return &j, nil
}

func (s *Store) GetCronJobByID(ctx context.Context, id string) (*CronJob, error) {
	j, err := scanCronJob(s.queryRow(ctx, cronJobSelectSQL+` WHERE c.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return j, err
}

func (s *Store) ListCronJobs(ctx context.Context, projectID, serviceID string) ([]CronJob, error) {
	var (
		rows *sql.Rows
		err  error
	)
	switch {
	case serviceID != "":
		rows, err = s.query(ctx, cronJobSelectSQL+` WHERE c.service_id = ? ORDER BY c.created_at DESC`, serviceID)
	case projectID != "":
		rows, err = s.query(ctx, cronJobSelectSQL+` WHERE c.project_id = ? ORDER BY c.created_at DESC`, projectID)
	default:
		rows, err = s.query(ctx, cronJobSelectSQL+` ORDER BY c.created_at DESC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CronJob, 0)
	for rows.Next() {
		j, err := scanCronJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *j)
	}
	return out, rows.Err()
}

func (s *Store) UpdateCronJob(ctx context.Context, j *CronJob) error {
	j.UpdatedAt = time.Now().Unix()
	if j.TimeoutSec <= 0 {
		j.TimeoutSec = 300
	}
	_, err := s.exec(ctx,
		`UPDATE cron_jobs SET service_id = ?, node_id = ?, name = ?, mode = ?, cron_expr = ?, command = ?, image = ?, enabled = ?, timeout_sec = ?, notify_on_fail = ?, next_run_at = ?, updated_at = ? WHERE id = ?`,
		j.ServiceID, j.NodeID, j.Name, j.Mode, j.CronExpr, j.Command, j.Image, j.Enabled, j.TimeoutSec, j.NotifyOnFail, j.NextRunAt, j.UpdatedAt, j.ID,
	)
	return err
}

func (s *Store) UpdateCronJobRunState(ctx context.Context, id string, lastRunAt int64, lastStatus string, nextRunAt int64) error {
	_, err := s.exec(ctx,
		`UPDATE cron_jobs SET last_run_at = ?, last_status = ?, next_run_at = ?, updated_at = ? WHERE id = ?`,
		lastRunAt, lastStatus, nextRunAt, time.Now().Unix(), id,
	)
	return err
}

func (s *Store) DeleteCronJob(ctx context.Context, id string) error {
	_, err := s.exec(ctx, `DELETE FROM cron_jobs WHERE id = ?`, id)
	return err
}

func (s *Store) CreateCronRun(ctx context.Context, r *CronRun) error {
	if r.ID == "" {
		r.ID = NewID()
	}
	if r.StartedAt == 0 {
		r.StartedAt = time.Now().Unix()
	}
	_, err := s.exec(ctx,
		`INSERT INTO cron_runs (id, job_id, status, exit_code, output, error_msg, started_at, finished_at, duration_ms)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.JobID, r.Status, r.ExitCode, r.Output, r.ErrorMsg, r.StartedAt, r.FinishedAt, r.DurationMs,
	)
	return err
}

func (s *Store) FinishCronRun(ctx context.Context, id, status string, exitCode int, output, errMsg string, finishedAt, durationMs int64) error {
	if len(output) > 32*1024 {
		output = output[len(output)-32*1024:]
	}
	_, err := s.exec(ctx,
		`UPDATE cron_runs SET status = ?, exit_code = ?, output = ?, error_msg = ?, finished_at = ?, duration_ms = ? WHERE id = ?`,
		status, exitCode, output, errMsg, finishedAt, durationMs, id,
	)
	return err
}

func (s *Store) ListCronRuns(ctx context.Context, jobID string, limit int) ([]CronRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := s.query(ctx,
		`SELECT id, job_id, status, exit_code, output, error_msg, started_at, finished_at, duration_ms
		   FROM cron_runs WHERE job_id = ? ORDER BY started_at DESC LIMIT ?`, jobID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CronRun, 0)
	for rows.Next() {
		var r CronRun
		if err := rows.Scan(&r.ID, &r.JobID, &r.Status, &r.ExitCode, &r.Output, &r.ErrorMsg, &r.StartedAt, &r.FinishedAt, &r.DurationMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) PruneOldCronRuns(ctx context.Context, jobID string, keep int) {
	if keep <= 0 {
		keep = 50
	}
	runs, err := s.ListCronRuns(ctx, jobID, 200)
	if err != nil || len(runs) <= keep {
		return
	}
	for _, old := range runs[keep:] {
		_, _ = s.exec(ctx, `DELETE FROM cron_runs WHERE id = ?`, old.ID)
	}
}
