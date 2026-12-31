package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/backup"
	"github.com/tinypass/tinypass/internal/proxy"
	"github.com/tinypass/tinypass/internal/store"
	"github.com/tinypass/tinypass/internal/templates"
)

// ---- Managed Databases (One-Click Provisioning) ----

func (s *Server) handleCreateDatabase(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	projectID := chi.URLParam(r, "id")
	if !s.auth.CanWriteProject(r.Context(), u, projectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	var req struct {
		Name          string `json:"name"`
		EnvironmentID string `json:"environment_id"`
		NodeID        string `json:"node_id"`
		DBEngine      string `json:"db_engine"` // postgres | mysql | mariadb | redis | mongo
		Image         string `json:"image"`
		DBName        string `json:"db_name"`
		DBUser        string `json:"db_user"`
		DBPassword    string `json:"db_password"`
		ExposePort    int    `json:"expose_port"`
		MemLimitMB    int64  `json:"mem_limit_mb"`
		AutoDeploy    bool   `json:"auto_deploy"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || req.DBEngine == "" {
		writeErr(w, http.StatusBadRequest, "name and db_engine are required")
		return
	}
	env, err := s.resolveProjectEnvironment(r.Context(), projectID, req.EnvironmentID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "project environment not found")
		return
	}
	nodeID := req.NodeID
	if nodeID == "" {
		nid, err := s.resolveDefaultNodeID(r.Context())
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		nodeID = nid
	}

	svc := &store.Service{
		ID:            store.NewID(),
		ProjectID:     projectID,
		EnvironmentID: env.ID,
		NodeID:        nodeID,
		Name:          req.Name,
		DBEngine:      req.DBEngine,
		Image:         strings.TrimSpace(req.Image),
		DBName:        strings.TrimSpace(req.DBName),
		DBUser:        strings.TrimSpace(req.DBUser),
		DBPassword:    strings.TrimSpace(req.DBPassword),
		MemLimitMB:    req.MemLimitMB,
	}
	if err := backup.ApplyDatabasePreset(svc, req.ExposePort); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.CreateService(r.Context(), svc); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "database.create", "service", svc.ID, map[string]any{"name": svc.Name, "engine": svc.DBEngine})

	var dep *store.Deployment
	if req.AutoDeploy {
		dep, _ = s.queue.Enqueue(r.Context(), svc, "manual", u.Email)
	}
	writeJSON(w, http.StatusCreated, map[string]any{"service": svc, "deployment": dep})
}

// ---- Backup Storages, Policies, Run & Restore ----

func (s *Server) handleListBackupStorages(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListBackupStorages(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateBackupStorage(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req store.BackupStorage
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || req.Endpoint == "" || req.Bucket == "" {
		writeErr(w, http.StatusBadRequest, "name, endpoint, and bucket are required")
		return
	}
	req.Type = "s3"
	if err := s.store.CreateBackupStorage(r.Context(), &req); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	req.SecretKey = ""
	s.audit(r, "backup_storage.create", "backup_storage", req.ID, map[string]any{"name": req.Name, "bucket": req.Bucket})
	writeJSON(w, http.StatusCreated, req)
}

func (s *Server) handleDeleteBackupStorage(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	id := chi.URLParam(r, "id")
	if err := s.store.DeleteBackupStorage(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "backup_storage.delete", "backup_storage", id, nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleTestBackupStorage(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req struct {
		StorageID string `json:"storage_id"`
		Endpoint  string `json:"endpoint"`
		Region    string `json:"region"`
		Bucket    string `json:"bucket"`
		AccessKey string `json:"access_key"`
		SecretKey string `json:"secret_key"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	var cfg store.BackupStorage
	if strings.TrimSpace(req.StorageID) != "" {
		saved, err := s.store.GetBackupStorageByID(r.Context(), strings.TrimSpace(req.StorageID))
		if err != nil {
			writeErr(w, http.StatusNotFound, "backup storage not found")
			return
		}
		cfg = *saved
	} else {
		cfg = store.BackupStorage{
			Type:      "s3",
			Endpoint:  strings.TrimSpace(req.Endpoint),
			Region:    strings.TrimSpace(req.Region),
			Bucket:    strings.TrimSpace(req.Bucket),
			AccessKey: strings.TrimSpace(req.AccessKey),
			SecretKey: strings.TrimSpace(req.SecretKey),
		}
	}
	if err := backup.NewS3Client(cfg).TestConnection(r.Context()); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "bucket": cfg.Bucket})
}

func (s *Server) handleListBackupPolicies(w http.ResponseWriter, r *http.Request) {
	serviceID := r.URL.Query().Get("service_id")
	list, err := s.store.ListBackupPolicies(r.Context(), serviceID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateBackupPolicy(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	var req store.BackupPolicy
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	sv, err := s.store.GetServiceByID(r.Context(), req.ServiceID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	req.Enabled = true
	if err := s.store.CreateBackupPolicy(r.Context(), &req); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "backup_policy.create", "service", sv.ID, map[string]any{"name": sv.Name, "interval_hours": req.IntervalHours})
	writeJSON(w, http.StatusCreated, req)
}

func (s *Server) handleToggleBackupPolicy(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	id := chi.URLParam(r, "id")
	if err := s.store.ToggleBackupPolicy(r.Context(), id, req.Enabled); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "backup_policy.toggle", "backup_policy", id, map[string]any{"enabled": req.Enabled})
	writeJSON(w, http.StatusOK, map[string]any{"enabled": req.Enabled})
}

func (s *Server) handleDeleteBackupPolicy(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	id := chi.URLParam(r, "id")
	if err := s.store.DeleteBackupPolicy(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "backup_policy.delete", "backup_policy", id, nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleListBackupRecords(w http.ResponseWriter, r *http.Request) {
	serviceID := r.URL.Query().Get("service_id")
	list, err := s.store.ListBackupRecords(r.Context(), serviceID, 50)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleRunBackupNow(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	sv, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	var req struct {
		StorageID string `json:"storage_id"`
	}
	_ = decodeJSON(r, &req)

	rec, err := s.backup.RunBackup(r.Context(), sv, req.StorageID, "", 20)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	s.audit(r, "backup.run", "service", sv.ID, map[string]any{"name": sv.Name, "record_id": rec.ID, "size": rec.SizeBytes})
	writeJSON(w, http.StatusCreated, rec)
}

func (s *Server) handleRestoreBackup(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	rec, err := s.store.GetBackupRecordByID(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "backup record not found")
		return
	}
	sv, err := s.store.GetServiceByID(r.Context(), rec.ServiceID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "source service not found")
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	var req struct {
		TargetServiceID string `json:"target_service_id"`
		AllowInPlace    bool   `json:"allow_in_place"`
	}
	if r.ContentLength != 0 {
		if err = decodeJSON(r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid restore request")
			return
		}
	}
	if sv.Type == "database" {
		if !backup.SupportsDatabaseRestore(sv.DBEngine) {
			writeErr(w, http.StatusBadRequest, "online restore is not supported for this engine; download for offline recovery")
			return
		}
		if req.TargetServiceID == "" && !req.AllowInPlace {
			writeErr(w, http.StatusBadRequest, "select a new empty database or explicitly confirm in-place restore")
			return
		}
	}
	if req.TargetServiceID != "" {
		target, err := s.store.GetServiceByID(r.Context(), req.TargetServiceID)
		if err != nil || target.ProjectID != sv.ProjectID || !s.auth.CanWriteProject(r.Context(), u, target.ProjectID) {
			writeErr(w, http.StatusForbidden, "target service is not available")
			return
		}
	}
	if err = s.backup.RestoreBackupTo(r.Context(), rec.ID, req.TargetServiceID); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	s.audit(r, "backup.restore", "service", rec.ServiceID, map[string]any{"record_id": rec.ID, "filename": rec.Filename, "name": sv.Name, "target_service_id": req.TargetServiceID})
	writeJSON(w, http.StatusOK, map[string]string{"status": "restored"})
}

func (s *Server) handleDownloadBackup(w http.ResponseWriter, r *http.Request) {
	rec, err := s.store.GetBackupRecordByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "backup record not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if sv, serr := s.store.GetServiceByID(r.Context(), rec.ServiceID); serr == nil {
		if !s.auth.CanReadProject(r.Context(), auth.UserFromContext(r.Context()), sv.ProjectID) {
			writeErr(w, http.StatusForbidden, "forbidden")
			return
		}
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", rec.Filename))
	if _, err := s.backup.DownloadBackup(r.Context(), rec.ID, w); err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	s.audit(r, "backup.download", "backup_record", rec.ID, map[string]any{"service_id": rec.ServiceID, "filename": rec.Filename})
}

func (s *Server) handleDeleteBackupRecord(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	rec, err := s.store.GetBackupRecordByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "backup record not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if sv, serr := s.store.GetServiceByID(r.Context(), rec.ServiceID); serr == nil {
		if !s.auth.CanWriteProject(r.Context(), u, sv.ProjectID) {
			writeErr(w, http.StatusForbidden, "write permission required")
			return
		}
	}
	if err := s.backup.DeleteBackupRecord(r.Context(), rec.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "backup.delete", "backup_record", rec.ID, map[string]any{"service_id": rec.ServiceID, "filename": rec.Filename})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// ---- One-Click Template Store ----

func (s *Server) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	list := templates.BuiltinCatalog()
	if feedURL := strings.TrimSpace(r.URL.Query().Get("feed_url")); feedURL != "" {
		if remote, err := templates.FetchRemoteCatalog(r.Context(), feedURL); err == nil {
			list = append(list, remote...)
		} else {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleDeployTemplate(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	var req struct {
		TemplateID     string              `json:"template_id"`
		ProjectID      string              `json:"project_id"`
		EnvironmentID  string              `json:"environment_id"`
		TemplateSource string              `json:"template_source"`
		ConfirmChange  bool                `json:"confirm_change"`
		NodeID         string              `json:"node_id"`
		ServiceName    string              `json:"service_name"`
		DomainHost     string              `json:"domain_host"`
		SkipDNSCheck   bool                `json:"skip_dns_check"`
		HTTPSEnable    bool                `json:"https_enabled"`
		EnvValues      map[string]string   `json:"env_values"`
		CustomTpl      *templates.Template `json:"custom_template,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, req.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}

	var tpl *templates.Template
	if req.CustomTpl != nil {
		tpl = req.CustomTpl
	} else {
		for _, item := range templates.BuiltinCatalog() {
			if item.ID == req.TemplateID {
				cp := item
				tpl = &cp
				break
			}
		}
	}
	if tpl == nil || (req.TemplateID != "" && tpl.ID != req.TemplateID) {
		writeErr(w, http.StatusNotFound, "template not found or ID mismatch")
		return
	}
	req.EnvironmentID = strings.TrimSpace(req.EnvironmentID)
	nodeID := strings.TrimSpace(req.NodeID)
	if req.EnvironmentID == "" || nodeID == "" || !req.ConfirmChange {
		writeErr(w, http.StatusBadRequest, "explicit environment, node and change confirmation required")
		return
	}
	env, err := s.resolveProjectEnvironment(r.Context(), req.ProjectID, req.EnvironmentID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "project environment not found")
		return
	}
	node, err := s.store.GetNodeByID(r.Context(), nodeID)
	if err != nil || !node.DockerAvailable || len(store.FilterVisibleNodes([]store.Node{*node})) == 0 {
		writeErr(w, http.StatusBadRequest, "target node is not available for deployment")
		return
	}

	req.DomainHost = strings.TrimSpace(req.DomainHost)
	if req.DomainHost != "" {
		req.DomainHost = s.validateDomainBinding(w, r, nodeID, req.DomainHost, req.SkipDNSCheck)
		if req.DomainHost == "" {
			return
		}
	}

	svcName := strings.TrimSpace(req.ServiceName)
	if svcName == "" {
		svcName = tpl.ID
	}

	var envLines []string
	for _, f := range tpl.EnvFields {
		val := req.EnvValues[f.Key]
		if val == "" {
			val = f.Default
		}
		envLines = append(envLines, fmt.Sprintf("%s=%s", f.Key, val))
	}
	var vols []store.VolumeMount
	for _, v := range tpl.Volumes {
		parts := strings.SplitN(v, ":", 2)
		if len(parts) == 2 {
			vols = append(vols, store.VolumeMount{Type: "volume", Source: parts[0], Target: parts[1]})
		}
	}

	svcID := store.NewID()
	for i := range vols {
		vols[i].Source = "tp-" + strings.ToLower(svcID) + "-" + vols[i].Source
	}
	svc := &store.Service{
		ID:            svcID,
		ProjectID:     req.ProjectID,
		EnvironmentID: env.ID,
		NodeID:        nodeID,
		Name:          svcName,
		Type:          tpl.ServiceType,
		SourceType:    "image",
		Image:         tpl.Image,
		ComposeYAML:   tpl.ComposeYAML,
		EnvVars:       strings.Join(envLines, "\n"),
		Volumes:       vols,
		ZeroDowntime:  tpl.ServiceType == "app" && len(vols) == 0,
	}
	if tpl.ServiceType == "compose" {
		svc.SourceType = "raw_compose"
	}
	if err := s.store.CreateService(r.Context(), svc); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	if req.DomainHost != "" {
		err := s.store.CreateDomain(r.Context(), &store.Domain{
			ServiceID:     svc.ID,
			NodeID:        nodeID,
			TargetService: tpl.TargetService,
			TargetPort:    tpl.DefaultPort,
			Host:          req.DomainHost,
			PathPrefix:    "/",
			HTTPSEnabled:  req.HTTPSEnable,
			ForceHTTPS:    req.HTTPSEnable,
		})
		if err != nil {
			_ = s.store.DeleteService(r.Context(), svc.ID)
			writeErr(w, http.StatusConflict, "domain already exists or invalid")
			return
		}
	}

	dep, err := s.queue.Enqueue(r.Context(), svc, "template", u.Email)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	s.audit(r, "template.deploy", "service", svc.ID, map[string]any{"template": tpl.ID, "name": svc.Name, "skip_dns_check": req.SkipDNSCheck, "project_id": req.ProjectID, "environment_id": env.ID, "node_id": nodeID, "template_source": templates.SafeSource(req.TemplateSource, *tpl), "template_revision": templates.Revision(*tpl), "confirmed": req.ConfirmChange, "changed_env_keys": templates.ChangedEnvKeys(*tpl, req.EnvValues), "deployment_id": dep.ID})
	writeJSON(w, http.StatusCreated, map[string]any{"service": svc, "deployment": dep})
}

// ---- 2FA (TOTP) Management ----

func (s *Server) handle2FASetup(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Save pending secret (enabled=false until user confirms first 6-digit code)
	if err := s.store.SaveUserTOTPSecret(r.Context(), u.ID, secret, false); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"secret": secret,
		"uri":    auth.BuildOTPAuthURI("tinyPass", u.Email, secret),
	})
}

func (s *Server) handle2FAEnable(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	var req struct {
		Code string `json:"code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	fullUser, err := s.store.GetUserByID(r.Context(), u.ID)
	if err != nil || fullUser.TOTPSecret == "" {
		writeErr(w, http.StatusBadRequest, "please initialize 2FA setup first")
		return
	}
	if !auth.VerifyTOTP(fullUser.TOTPSecret, req.Code) {
		s.auditEvent(r, store.AuditLog{
			Action: "auth.2fa.enable", ResourceType: "user", ResourceID: u.ID, ResourceName: u.Email,
			Status: "failed", ErrorMsg: "invalid 6-digit verification code",
		}, nil)
		writeErr(w, http.StatusBadRequest, "invalid 6-digit verification code")
		return
	}
	if err := s.store.SaveUserTOTPSecret(r.Context(), u.ID, fullUser.TOTPSecret, true); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "auth.2fa.enable", "user", u.ID, map[string]any{"email": u.Email})
	writeJSON(w, http.StatusOK, map[string]bool{"totp_enabled": true})
}

func (s *Server) handle2FADisable(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	var req struct {
		Code string `json:"code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	fullUser, err := s.store.GetUserByID(r.Context(), u.ID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	if fullUser.TOTPEnabled && !auth.VerifyTOTP(fullUser.TOTPSecret, req.Code) {
		s.auditEvent(r, store.AuditLog{
			Action: "auth.2fa.disable", ResourceType: "user", ResourceID: u.ID, ResourceName: u.Email,
			Status: "failed", ErrorMsg: "invalid 6-digit code",
		}, nil)
		writeErr(w, http.StatusBadRequest, "invalid 6-digit code")
		return
	}
	if err := s.store.SaveUserTOTPSecret(r.Context(), u.ID, "", false); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "auth.2fa.disable", "user", u.ID, map[string]any{"email": u.Email})
	writeJSON(w, http.StatusOK, map[string]bool{"totp_enabled": false})
}

// ---- System Settings (ACME / DNS-01) & Platform Self-Backup ----

func (s *Server) buildSystemSettingsSummary(ctx context.Context) map[string]any {
	all := s.store.GetAllSettings(ctx)
	var memStats runtime.MemStats
	runtime.ReadMemStats(&memStats)

	acmeEmail := all["acme_email"]
	if acmeEmail == "" && s.cfg != nil {
		acmeEmail = s.cfg.ACMEEmail
	}
	dnsProvider := all["dns01_provider"]
	if dnsProvider == "" {
		dnsProvider = "none"
	}
	retDays := 7
	if raw := all["metrics_retention_days"]; raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 1 && v <= 90 {
			retDays = v
		}
	}
	auditRetDays := s.store.GetAuditRetentionDays(ctx)

	dataDir, httpAddr, httpsAddr := "", "", ""
	proxyEnabled := false
	if s.cfg != nil {
		dataDir = s.cfg.DataDir
		proxyEnabled = s.cfg.EnableProxy
		httpAddr = s.cfg.HTTPAddr
		httpsAddr = s.cfg.HTTPSAddr
	}

	return map[string]any{
		"version":                s.version,
		"db_dialect":             s.store.Dialect(),
		"data_dir":               dataDir,
		"proxy_enabled":          proxyEnabled,
		"http_addr":              httpAddr,
		"https_addr":             httpsAddr,
		"go_version":             runtime.Version(),
		"goroutines":             runtime.NumGoroutine(),
		"heap_alloc_mb":          round1(float64(memStats.HeapAlloc) / 1024 / 1024),
		"sys_mem_mb":             round1(float64(memStats.Sys) / 1024 / 1024),
		"acme_email":             acmeEmail,
		"dns01_provider":         dnsProvider,
		"cf_token_set":           all["cf_api_token"] != "",
		"aliyun_ak_set":          all["aliyun_access_key_id"] != "" && all["aliyun_access_key_secret"] != "",
		"tencent_ak_set":         all["tencent_secret_id"] != "" && all["tencent_secret_key"] != "",
		"template_feed":          all["template_feed_url"],
		"metrics_retention_days": retDays,
		"audit_retention_days":   auditRetDays,
	}
}

func (s *Server) handleGetSystemSettings(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	writeJSON(w, http.StatusOK, s.buildSystemSettingsSummary(r.Context()))
}

func (s *Server) handleUpdateSystemSettings(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req struct {
		ACMEEmail             string `json:"acme_email"`
		DNS01Provider         string `json:"dns01_provider"`
		CFAPIToken            string `json:"cf_api_token"`
		AliyunAccessKeyID     string `json:"aliyun_access_key_id"`
		AliyunAccessKeySecret string `json:"aliyun_access_key_secret"`
		TencentSecretID       string `json:"tencent_secret_id"`
		TencentSecretKey      string `json:"tencent_secret_key"`
		TemplateFeed          string `json:"template_feed"`
		MetricsRetentionDays  int    `json:"metrics_retention_days"`
		AuditRetentionDays    *int   `json:"audit_retention_days"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.ACMEEmail != "" || req.DNS01Provider != "" {
		_ = s.store.SetSetting(r.Context(), "acme_email", strings.TrimSpace(req.ACMEEmail))
		_ = s.store.SetSetting(r.Context(), "dns01_provider", strings.TrimSpace(req.DNS01Provider))
	}
	if req.TemplateFeed != "" {
		_ = s.store.SetSetting(r.Context(), "template_feed_url", strings.TrimSpace(req.TemplateFeed))
	}
	if strings.TrimSpace(req.CFAPIToken) != "" {
		_ = s.store.SetSetting(r.Context(), "cf_api_token", strings.TrimSpace(req.CFAPIToken))
	}
	if strings.TrimSpace(req.AliyunAccessKeyID) != "" {
		_ = s.store.SetSetting(r.Context(), "aliyun_access_key_id", strings.TrimSpace(req.AliyunAccessKeyID))
	}
	if strings.TrimSpace(req.AliyunAccessKeySecret) != "" {
		_ = s.store.SetSetting(r.Context(), "aliyun_access_key_secret", strings.TrimSpace(req.AliyunAccessKeySecret))
	}
	if strings.TrimSpace(req.TencentSecretID) != "" {
		_ = s.store.SetSetting(r.Context(), "tencent_secret_id", strings.TrimSpace(req.TencentSecretID))
	}
	if strings.TrimSpace(req.TencentSecretKey) != "" {
		_ = s.store.SetSetting(r.Context(), "tencent_secret_key", strings.TrimSpace(req.TencentSecretKey))
	}
	if req.MetricsRetentionDays >= 1 && req.MetricsRetentionDays <= 90 {
		_ = s.store.SetSetting(r.Context(), "metrics_retention_days", strconv.Itoa(req.MetricsRetentionDays))
	}
	if req.AuditRetentionDays != nil {
		d := *req.AuditRetentionDays
		if d == 0 || (d >= 7 && d <= 3650) {
			_ = s.store.SetSetting(r.Context(), "audit_retention_days", strconv.Itoa(d))
		}
	}
	all := s.store.GetAllSettings(r.Context())
	if s.proxyEngine != nil {
		s.proxyEngine.ConfigureACMEWithConfig(proxy.ACMEProviderConfig{
			Email:                 all["acme_email"],
			Provider:              all["dns01_provider"],
			CFToken:               all["cf_api_token"],
			AliyunAccessKeyID:     all["aliyun_access_key_id"],
			AliyunAccessKeySecret: all["aliyun_access_key_secret"],
			TencentSecretID:       all["tencent_secret_id"],
			TencentSecretKey:      all["tencent_secret_key"],
		})
		// Re-attempt issuance for existing HTTPS domains with the new ACME config.
		s.proxyEngine.RetryCertificateManagement()
	}
	if s.hub != nil {
		go func() {
			sCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			s.hub.SyncAllOnlineNodeRoutes(sCtx, true)
		}()
	}
	s.audit(r, "system.settings.update", "system", "global", map[string]any{
		"dns01_provider":         all["dns01_provider"],
		"metrics_retention_days": all["metrics_retention_days"],
		"audit_retention_days":   s.store.GetAuditRetentionDays(r.Context()),
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

func (s *Server) handleDownloadPlatformSnapshot(w http.ResponseWriter, r *http.Request) {
	if !auth.IsOwner(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "owner permission required")
		return
	}

	tmpDir, err := os.MkdirTemp("", "tinypass-snap-*")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer os.RemoveAll(tmpDir)

	filename := fmt.Sprintf("tinypass-platform-backup-%s.tar.gz", time.Now().UTC().Format("20060102-150405"))
	archivePath := filepath.Join(tmpDir, filename)
	filesOnly := r.URL.Query().Get("mode") == "files_only"
	if filesOnly {
		filename = "tinypass-files-" + time.Now().UTC().Format("20060102-150405") + ".tar.gz"
		archivePath = filepath.Join(tmpDir, filename)
	}
	if filesOnly {
		_, err = s.backup.CreatePlatformFilesArchive(r.Context(), archivePath, s.version, true)
	} else {
		_, err = s.backup.CreatePlatformArchive(r.Context(), archivePath, s.version, s.cfg.DBDSN, true)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	_ = backup.CopyToWriter(archivePath, w)
	s.audit(r, "system.snapshot.download", "system", "global", map[string]any{"filename": filename})
}
