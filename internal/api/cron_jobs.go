package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/notify"
	"github.com/tinypass/tinypass/internal/store"
)

type cronSchedulerState struct {
	mu      sync.Mutex
	running map[string]bool
}

func newCronSchedulerState() *cronSchedulerState {
	return &cronSchedulerState{running: make(map[string]bool)}
}

func (c *cronSchedulerState) tryStart(jobID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running[jobID] {
		return false
	}
	c.running[jobID] = true
	return true
}

func (c *cronSchedulerState) finish(jobID string) {
	c.mu.Lock()
	delete(c.running, jobID)
	c.mu.Unlock()
}

func (s *Server) handleListCronJobs(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	serviceID := strings.TrimSpace(r.URL.Query().Get("service_id"))

	if serviceID != "" {
		svc, err := s.store.GetServiceByID(r.Context(), serviceID)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "service not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !s.auth.CanReadProject(r.Context(), u, svc.ProjectID) {
			writeErr(w, http.StatusForbidden, "access denied")
			return
		}
	} else if projectID != "" && !s.auth.CanReadProject(r.Context(), u, projectID) {
		writeErr(w, http.StatusForbidden, "access denied")
		return
	}

	jobs, err := s.store.ListCronJobs(r.Context(), projectID, serviceID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	filtered := make([]store.CronJob, 0, len(jobs))
	for _, j := range jobs {
		if j.ProjectID == "" || s.auth.CanReadProject(r.Context(), u, j.ProjectID) {
			filtered = append(filtered, j)
		}
	}
	writeJSON(w, http.StatusOK, filtered)
}

func (s *Server) handleCreateCronJob(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	var req struct {
		ProjectID    string `json:"project_id"`
		ServiceID    string `json:"service_id"`
		NodeID       string `json:"node_id"`
		Name         string `json:"name"`
		Mode         string `json:"mode"`
		CronExpr     string `json:"cron_expr"`
		Command      string `json:"command"`
		Image        string `json:"image"`
		Enabled      *bool  `json:"enabled"`
		TimeoutSec   int    `json:"timeout_sec"`
		NotifyOnFail *bool  `json:"notify_on_fail"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.CronExpr = strings.TrimSpace(req.CronExpr)
	req.Command = strings.TrimSpace(req.Command)
	req.Mode = strings.ToLower(strings.TrimSpace(req.Mode))
	if req.Mode == "" {
		req.Mode = "exec"
	}
	if req.Name == "" || req.CronExpr == "" || req.Command == "" {
		writeErr(w, http.StatusBadRequest, "name, cron_expr and command are required")
		return
	}
	if req.Mode != "exec" && req.Mode != "container" {
		writeErr(w, http.StatusBadRequest, "mode must be exec or container")
		return
	}
	nextRun, err := NextCronRun(req.CronExpr, time.Now())
	if err != nil {
		writeErr(w, http.StatusBadRequest, "无效的 Cron 表达式: "+err.Error())
		return
	}

	if req.ServiceID != "" {
		svc, err := s.store.GetServiceByID(r.Context(), req.ServiceID)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "service not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		req.ProjectID = svc.ProjectID
		if req.NodeID == "" {
			req.NodeID = svc.NodeID
		}
		if req.Mode == "container" && strings.TrimSpace(req.Image) == "" {
			req.Image = svc.Image
		}
	}
	if req.Mode == "exec" && req.ServiceID == "" {
		writeErr(w, http.StatusBadRequest, "exec 模式必须绑定目标服务")
		return
	}
	if req.Mode == "container" && strings.TrimSpace(req.Image) == "" {
		writeErr(w, http.StatusBadRequest, "container 模式必须指定执行镜像或绑定服务")
		return
	}
	if req.ProjectID == "" {
		writeErr(w, http.StatusBadRequest, "project_id is required")
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, req.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	if req.NodeID == "" {
		nodes, _ := s.store.ListNodes(r.Context())
		for _, n := range store.FilterVisibleNodes(nodes) {
			if n.Status == "online" {
				req.NodeID = n.ID
				break
			}
		}
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	notifyOnFail := true
	if req.NotifyOnFail != nil {
		notifyOnFail = *req.NotifyOnFail
	}
	job := &store.CronJob{
		ProjectID:    req.ProjectID,
		ServiceID:    req.ServiceID,
		NodeID:       req.NodeID,
		Name:         req.Name,
		Mode:         req.Mode,
		CronExpr:     req.CronExpr,
		Command:      req.Command,
		Image:        strings.TrimSpace(req.Image),
		Enabled:      enabled,
		TimeoutSec:   req.TimeoutSec,
		NotifyOnFail: notifyOnFail,
		NextRunAt:    nextRun.Unix(),
	}
	if err := s.store.CreateCronJob(r.Context(), job); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "cron_job.create", "cron_job", job.ID, map[string]any{"name": job.Name, "cron_expr": job.CronExpr, "mode": job.Mode})
	writeJSON(w, http.StatusCreated, job)
}

func (s *Server) handleUpdateCronJob(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	job, err := s.store.GetCronJobByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "cron job not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, job.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}

	var req struct {
		ServiceID    *string `json:"service_id"`
		NodeID       *string `json:"node_id"`
		Name         *string `json:"name"`
		Mode         *string `json:"mode"`
		CronExpr     *string `json:"cron_expr"`
		Command      *string `json:"command"`
		Image        *string `json:"image"`
		Enabled      *bool   `json:"enabled"`
		TimeoutSec   *int    `json:"timeout_sec"`
		NotifyOnFail *bool   `json:"notify_on_fail"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		job.Name = strings.TrimSpace(*req.Name)
	}
	if req.Mode != nil {
		m := strings.ToLower(strings.TrimSpace(*req.Mode))
		if m != "exec" && m != "container" {
			writeErr(w, http.StatusBadRequest, "mode must be exec or container")
			return
		}
		job.Mode = m
	}
	if req.ServiceID != nil {
		job.ServiceID = strings.TrimSpace(*req.ServiceID)
		if job.ServiceID != "" {
			if svc, serr := s.store.GetServiceByID(r.Context(), job.ServiceID); serr == nil && svc != nil {
				job.NodeID = svc.NodeID
			}
		}
	}
	if req.NodeID != nil && strings.TrimSpace(*req.NodeID) != "" {
		job.NodeID = strings.TrimSpace(*req.NodeID)
	}
	if req.Command != nil && strings.TrimSpace(*req.Command) != "" {
		job.Command = strings.TrimSpace(*req.Command)
	}
	if req.Image != nil {
		job.Image = strings.TrimSpace(*req.Image)
	}
	if req.TimeoutSec != nil {
		job.TimeoutSec = *req.TimeoutSec
	}
	if req.NotifyOnFail != nil {
		job.NotifyOnFail = *req.NotifyOnFail
	}
	if req.Enabled != nil {
		job.Enabled = *req.Enabled
	}
	if req.CronExpr != nil {
		expr := strings.TrimSpace(*req.CronExpr)
		nextRun, err := NextCronRun(expr, time.Now())
		if err != nil {
			writeErr(w, http.StatusBadRequest, "无效的 Cron 表达式: "+err.Error())
			return
		}
		job.CronExpr = expr
		job.NextRunAt = nextRun.Unix()
	} else if job.Enabled && job.NextRunAt == 0 {
		if nextRun, err := NextCronRun(job.CronExpr, time.Now()); err == nil {
			job.NextRunAt = nextRun.Unix()
		}
	}

	if err := s.store.UpdateCronJob(r.Context(), job); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "cron_job.update", "cron_job", job.ID, map[string]any{"name": job.Name, "enabled": job.Enabled})
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleDeleteCronJob(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	job, err := s.store.GetCronJobByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "cron job not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, job.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	if err := s.store.DeleteCronJob(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "cron_job.delete", "cron_job", id, map[string]any{"name": job.Name})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) triggerCronJobNow(ctx context.Context, job *store.CronJob) (*store.CronRun, error) {
	if !s.cronSched.tryStart(job.ID) {
		return nil, errors.New("该定时任务正在执行中，请稍后再试")
	}
	run := &store.CronRun{
		JobID:     job.ID,
		Status:    "running",
		StartedAt: time.Now().Unix(),
	}
	if err := s.store.CreateCronRun(ctx, run); err != nil {
		s.cronSched.finish(job.ID)
		return nil, err
	}
	go s.executeCronRun(*job, *run, false)
	return run, nil
}

func (s *Server) handleRunCronJobNow(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	job, err := s.store.GetCronJobByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "cron job not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, job.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	run, err := s.triggerCronJobNow(r.Context(), job)
	if err != nil {
		if strings.Contains(err.Error(), "正在执行中") {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "cron_job.run", "cron_job", job.ID, map[string]any{"name": job.Name, "run_id": run.ID})
	writeJSON(w, http.StatusAccepted, run)
}

func (s *Server) handleListCronRuns(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	job, err := s.store.GetCronJobByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "cron job not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.auth.CanReadProject(r.Context(), u, job.ProjectID) {
		writeErr(w, http.StatusForbidden, "access denied")
		return
	}
	runs, err := s.store.ListCronRuns(r.Context(), id, 50)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, runs)
}

// runDueCronJobs checks all enabled cron jobs and executes any whose next_run_at <= now.
func (s *Server) runDueCronJobs(ctx context.Context) {
	jobs, err := s.store.ListCronJobs(ctx, "", "")
	if err != nil || len(jobs) == 0 {
		return
	}
	now := time.Now()
	nowUnix := now.Unix()
	for _, job := range jobs {
		if !job.Enabled {
			continue
		}
		if job.NextRunAt <= 0 {
			if next, err := NextCronRun(job.CronExpr, now); err == nil {
				_ = s.store.UpdateCronJobRunState(ctx, job.ID, job.LastRunAt, job.LastStatus, next.Unix())
			}
			continue
		}
		if job.NextRunAt > nowUnix {
			continue
		}
		if !s.cronSched.tryStart(job.ID) {
			continue
		}
		next, err := NextCronRun(job.CronExpr, now)
		nextUnix := int64(0)
		if err == nil {
			nextUnix = next.Unix()
		}
		_ = s.store.UpdateCronJobRunState(ctx, job.ID, nowUnix, "running", nextUnix)
		run := &store.CronRun{
			JobID:     job.ID,
			Status:    "running",
			StartedAt: nowUnix,
		}
		if err := s.store.CreateCronRun(ctx, run); err != nil {
			s.cronSched.finish(job.ID)
			continue
		}
		go s.executeCronRun(job, *run, true)
	}
}

func (s *Server) executeCronRun(job store.CronJob, run store.CronRun, scheduled bool) {
	defer s.cronSched.finish(job.ID)

	timeout := job.TimeoutSec
	if timeout <= 0 {
		timeout = 300
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout+30)*time.Second)
	defer cancel()

	var svc *store.Service
	nodeID := job.NodeID
	if job.ServiceID != "" {
		if loaded, err := s.store.GetServiceByID(ctx, job.ServiceID); err == nil && loaded != nil {
			svc = loaded
			nodeID = loaded.NodeID
		}
	}

	start := time.Now()
	execRes, err := s.hub.RunCronJob(ctx, nodeID, docker.CronExecRequest{
		Mode:       job.Mode,
		Service:    svc,
		Image:      job.Image,
		Command:    job.Command,
		TimeoutSec: timeout,
	})
	finishedAt := time.Now().Unix()

	status := "success"
	exitCode := 0
	output := ""
	errMsg := ""
	durationMs := time.Since(start).Milliseconds()

	if err != nil {
		status = "failed"
		exitCode = 1
		errMsg = err.Error()
	} else if execRes != nil {
		exitCode = execRes.ExitCode
		output = execRes.Output
		errMsg = execRes.Error
		if execRes.DurationMs > 0 {
			durationMs = execRes.DurationMs
		}
		if execRes.ExitCode != 0 || execRes.Error != "" {
			status = "failed"
		}
	}

	_ = s.store.FinishCronRun(ctx, run.ID, status, exitCode, output, errMsg, finishedAt, durationMs)
	nextUnix := job.NextRunAt
	if scheduled || nextUnix <= finishedAt {
		if next, nerr := NextCronRun(job.CronExpr, time.Now()); nerr == nil {
			nextUnix = next.Unix()
		}
	}
	_ = s.store.UpdateCronJobRunState(ctx, job.ID, finishedAt, status, nextUnix)
	s.store.PruneOldCronRuns(ctx, job.ID, 50)

	if status == "failed" && job.NotifyOnFail {
		tail := strings.TrimSpace(output)
		if len(tail) > 400 {
			tail = "..." + tail[len(tail)-400:]
		}
		body := fmt.Sprintf("任务: %s\n表达式: %s\n退出码: %d\n错误: %s", job.Name, job.CronExpr, exitCode, errMsg)
		if tail != "" {
			body += "\n输出摘要:\n" + tail
		}
		s.notifyService().DispatchEvent(
			ctx,
			notify.EventCronFailed,
			fmt.Sprintf("定时任务「%s」执行失败", job.Name),
			body,
			"critical",
		)
	}
}
