package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/backup"
	"github.com/tinypass/tinypass/internal/store"
)

const platformBackupPolicySettingKey = "platform_backup_policy"

type platformBackupState struct {
	mu      sync.Mutex
	running bool
}

func (p *platformBackupState) tryStart() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.running {
		return false
	}
	p.running = true
	return true
}

func (p *platformBackupState) finish() {
	p.mu.Lock()
	p.running = false
	p.mu.Unlock()
}

func (p *platformBackupState) isRunning() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running
}

func defaultPlatformBackupPolicy() store.PlatformBackupPolicy {
	return store.PlatformBackupPolicy{
		Enabled:        false,
		StorageID:      "",
		IntervalHours:  24,
		RetentionCount: 7,
		IncludeCerts:   true,
	}
}

func (s *Server) loadPlatformBackupPolicy(ctx context.Context) store.PlatformBackupPolicy {
	pol := defaultPlatformBackupPolicy()
	raw := strings.TrimSpace(s.store.GetSetting(ctx, platformBackupPolicySettingKey))
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &pol)
	}
	if pol.IntervalHours < 1 {
		pol.IntervalHours = 24
	}
	if pol.RetentionCount < 1 {
		pol.RetentionCount = 7
	}
	return pol
}

func (s *Server) savePlatformBackupPolicy(ctx context.Context, pol store.PlatformBackupPolicy) error {
	if pol.IntervalHours < 1 {
		pol.IntervalHours = 1
	}
	if pol.IntervalHours > 24*30 {
		pol.IntervalHours = 24 * 30
	}
	if pol.RetentionCount < 1 {
		pol.RetentionCount = 1
	}
	if pol.RetentionCount > 100 {
		pol.RetentionCount = 100
	}
	raw, _ := json.Marshal(pol)
	return s.store.SetSetting(ctx, platformBackupPolicySettingKey, string(raw))
}

func (s *Server) handleGetPlatformBackups(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	pol := s.loadPlatformBackupPolicy(r.Context())
	records, err := s.store.ListPlatformBackups(r.Context(), 50)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	var nextRunAt int64
	if pol.Enabled {
		intervalSec := int64(pol.IntervalHours) * 3600
		if pol.LastRunAt > 0 {
			nextRunAt = pol.LastRunAt + intervalSec
		} else {
			nextRunAt = time.Now().Unix() + intervalSec
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"policy":        pol,
		"records":       records,
		"running":       s.platformBackup.isRunning(),
		"next_run_at":   nextRunAt,
		"db_dialect":    s.store.Dialect(),
		"db_size_bytes": s.store.DBFileSizeBytes(),
	})
}

func (s *Server) handleUpdatePlatformBackupPolicy(w http.ResponseWriter, r *http.Request) {
	if !auth.IsOwner(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "owner permission required")
		return
	}
	cur := s.loadPlatformBackupPolicy(r.Context())
	var req struct {
		Enabled        *bool   `json:"enabled"`
		StorageID      *string `json:"storage_id"`
		IntervalHours  *int    `json:"interval_hours"`
		RetentionCount *int    `json:"retention_count"`
		IncludeCerts   *bool   `json:"include_certs"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Enabled != nil {
		cur.Enabled = *req.Enabled
	}
	if req.StorageID != nil {
		cur.StorageID = strings.TrimSpace(*req.StorageID)
	}
	if req.IntervalHours != nil {
		cur.IntervalHours = *req.IntervalHours
	}
	if req.RetentionCount != nil {
		cur.RetentionCount = *req.RetentionCount
	}
	if req.IncludeCerts != nil {
		cur.IncludeCerts = *req.IncludeCerts
	}
	if err := s.savePlatformBackupPolicy(r.Context(), cur); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "platform_backup.policy.update", "system", "global", map[string]any{
		"enabled":         cur.Enabled,
		"storage_id":      cur.StorageID,
		"interval_hours":  cur.IntervalHours,
		"retention_count": cur.RetentionCount,
		"include_certs":   cur.IncludeCerts,
	})
	writeJSON(w, http.StatusOK, cur)
}

func (s *Server) handleRunPlatformBackupNow(w http.ResponseWriter, r *http.Request) {
	if !auth.IsOwner(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "owner permission required")
		return
	}
	if !s.platformBackup.tryStart() {
		writeErr(w, http.StatusConflict, "控制面备份任务正在执行中，请稍候")
		return
	}
	defer s.platformBackup.finish()

	pol := s.loadPlatformBackupPolicy(r.Context())
	var req struct {
		StorageID    *string `json:"storage_id"`
		IncludeCerts *bool   `json:"include_certs"`
		Note         string  `json:"note"`
	}
	_ = decodeJSON(r, &req)

	storageID := pol.StorageID
	if req.StorageID != nil {
		storageID = strings.TrimSpace(*req.StorageID)
	}
	includeCerts := pol.IncludeCerts
	if req.IncludeCerts != nil {
		includeCerts = *req.IncludeCerts
	}

	bCtx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()
	rec, err := s.backup.RunPlatformBackup(bCtx, s.version, s.cfg.DBDSN, "manual", storageID, req.Note, includeCerts, pol.RetentionCount)
	now := time.Now().Unix()
	pol.LastRunAt = now
	if err != nil {
		pol.LastStatus = "failed"
		pol.LastError = err.Error()
		_ = s.savePlatformBackupPolicy(context.Background(), pol)
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	pol.LastStatus = "success"
	pol.LastError = ""
	_ = s.savePlatformBackupPolicy(r.Context(), pol)
	s.audit(r, "platform_backup.run", "system", rec.ID, map[string]any{
		"filename":   rec.Filename,
		"size_bytes": rec.SizeBytes,
		"storage_id": rec.StorageID,
	})
	writeJSON(w, http.StatusCreated, rec)
}

func (s *Server) handleDownloadPlatformBackupRecord(w http.ResponseWriter, r *http.Request) {
	if !auth.IsOwner(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "owner permission required")
		return
	}
	id := chi.URLParam(r, "id")
	rec, err := s.store.GetPlatformBackupByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "platform backup not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", rec.Filename))
	if _, err := s.backup.DownloadPlatformBackup(r.Context(), id, w); err != nil {
		if s.logger != nil {
			s.logger.Warn("platform backup download stream failed", "id", id, "err", err)
		}
		return
	}
	s.audit(r, "platform_backup.download", "system", rec.ID, map[string]any{"filename": rec.Filename})
}

func (s *Server) handleDeletePlatformBackupRecord(w http.ResponseWriter, r *http.Request) {
	if !auth.IsOwner(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "owner permission required")
		return
	}
	id := chi.URLParam(r, "id")
	rec, err := s.store.GetPlatformBackupByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "platform backup not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.backup.DeletePlatformBackup(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "platform_backup.delete", "system", id, map[string]any{"filename": rec.Filename})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleRestorePlatformBackupRecord(w http.ResponseWriter, r *http.Request) {
	if !auth.IsOwner(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "owner permission required")
		return
	}
	if !s.platformBackup.tryStart() {
		writeErr(w, http.StatusConflict, "控制面备份或恢复任务正在执行中，请稍候")
		return
	}
	defer s.platformBackup.finish()

	id := chi.URLParam(r, "id")
	if r.URL.Query().Get("inspect") == "1" {
		m, err := s.backup.InspectPlatformBackup(r.Context(), id)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, m)
		return
	}
	res, err := s.backup.RestorePlatformBackup(r.Context(), s.version, s.cfg.DBDSN, id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "platform backup not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	s.audit(r, "platform_backup.restore", "system", id, map[string]any{
		"pre_backup_id":    res.PreBackupID,
		"restored_db":      res.RestoredDB,
		"requires_restart": res.RequiresRestart,
	})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRestorePlatformBackupUpload(w http.ResponseWriter, r *http.Request) {
	if !auth.IsOwner(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "owner permission required")
		return
	}
	if !s.platformBackup.tryStart() {
		writeErr(w, http.StatusConflict, "控制面备份或恢复任务正在执行中，请稍候")
		return
	}
	defer s.platformBackup.finish()

	r.Body = http.MaxBytesReader(w, r.Body, 128<<20) // 128 MB max snapshot upload
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, http.StatusBadRequest, "解析上传文件失败（最大支持 128 MB）: "+err.Error())
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "请上传 .tar.gz 控制面备份文件")
		return
	}
	defer file.Close()

	tmpFile, err := os.CreateTemp("", "tinypass-upload-restore-*.tar.gz")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)
	if _, err := io.Copy(tmpFile, file); err != nil {
		_ = tmpFile.Close()
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = tmpFile.Close()

	if r.URL.Query().Get("inspect") == "1" {
		m, err := backup.InspectPlatformArchive(tmpPath)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, m)
		return
	}
	res, err := s.backup.RestorePlatformArchive(r.Context(), s.version, s.cfg.DBDSN, tmpPath)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.audit(r, "platform_backup.restore", "system", "upload", map[string]any{
		"filename":         header.Filename,
		"pre_backup_id":    res.PreBackupID,
		"restored_db":      res.RestoredDB,
		"requires_restart": res.RequiresRestart,
	})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) maybeRunScheduledPlatformBackup(ctx context.Context) {
	if s.backup == nil || s.store == nil {
		return
	}
	pol := s.loadPlatformBackupPolicy(ctx)
	if !pol.Enabled {
		return
	}
	intervalSec := int64(pol.IntervalHours) * 3600
	if intervalSec < 3600 {
		intervalSec = 3600
	}
	now := time.Now().Unix()
	if pol.LastRunAt > 0 && now-pol.LastRunAt < intervalSec {
		return
	}
	if !s.platformBackup.tryStart() {
		return
	}
	go func(policy store.PlatformBackupPolicy) {
		defer s.platformBackup.finish()
		bCtx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		_, err := s.backup.RunPlatformBackup(bCtx, s.version, s.cfg.DBDSN, "scheduled", policy.StorageID, "定时自动备份", policy.IncludeCerts, policy.RetentionCount)
		policy.LastRunAt = time.Now().Unix()
		if err != nil {
			policy.LastStatus = "failed"
			policy.LastError = err.Error()
			if s.logger != nil {
				s.logger.Error("scheduled platform backup failed", "err", err)
			}
		} else {
			policy.LastStatus = "success"
			policy.LastError = ""
		}
		_ = s.savePlatformBackupPolicy(context.Background(), policy)
	}(pol)
}
