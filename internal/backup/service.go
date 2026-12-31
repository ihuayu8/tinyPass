package backup

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

// VolumeBackupRunner abstracts local or remote volume & database backup/restore execution (implemented by hub.Hub).
type VolumeBackupRunner interface {
	BackupServiceVolumes(ctx context.Context, svc *store.Service, helperImage string, dst io.Writer) error
	RestoreServiceVolumes(ctx context.Context, svc *store.Service, helperImage, archivePath string) error
}

// DatabaseBackupRunner optionally extends VolumeBackupRunner with local/remote database dump & restore.
type DatabaseBackupRunner interface {
	BackupDatabase(ctx context.Context, svc *store.Service, dst io.Writer) error
	RestoreDatabase(ctx context.Context, svc *store.Service, archivePath string) error
}

// NotifyHook dispatches system notifications (e.g. backup_failed) to configured notification channels.
type NotifyHook func(ctx context.Context, eventType, title, body, severity string)

// Service orchestrates database & service-volume backups, optional S3 uploads, one-click restores, and scheduled retention cleanup.
type Service struct {
	store             *store.Store
	exec              *docker.Executor
	volRunner         VolumeBackupRunner
	notifyHook        NotifyHook
	helperImage       string
	platformSecretKey string
	dataDir           string
	logger            *slog.Logger
}

func NewService(st *store.Store, exec *docker.Executor, dataDir string, logger *slog.Logger) *Service {
	_ = os.MkdirAll(filepath.Join(dataDir, "backups"), 0o755)
	return &Service{
		store:   st,
		exec:    exec,
		dataDir: dataDir,
		logger:  logger,
	}
}

// SetPlatformSecretKey captures the actual configured key (including environment overrides).
func (s *Service) SetPlatformSecretKey(key string) { s.platformSecretKey = key }

// SetVolumeRunner configures the cluster-aware volume & database backup/restore runner and helper image.
func (s *Service) SetVolumeRunner(runner VolumeBackupRunner, helperImage string) {
	s.volRunner = runner
	s.helperImage = strings.TrimSpace(helperImage)
}

// SetNotifyHook registers an optional notification hook fired when backups fail.
func (s *Service) SetNotifyHook(fn NotifyHook) {
	s.notifyHook = fn
}

func (s *Service) notifyFailure(ctx context.Context, svc *store.Service, errMsg string) {
	if s.notifyHook == nil || svc == nil {
		return
	}
	go s.notifyHook(
		context.Background(),
		"backup_failed",
		fmt.Sprintf("服务「%s」备份失败", svc.Name),
		fmt.Sprintf("服务: %s (%s)\n原因: %s", svc.Name, svc.Type, errMsg),
		"critical",
	)
}

// Start runs an in-process scheduler evaluating enabled backup policies every 60 seconds.
func (s *Service) Start(ctx context.Context) {
	ticker := time.NewTicker(60 * time.Second)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.runDuePolicies(ctx)
			}
		}
	}()
}

func (s *Service) runDuePolicies(ctx context.Context) {
	policies, err := s.store.ListBackupPolicies(ctx, "")
	if err != nil {
		return
	}
	now := time.Now().Unix()
	for _, p := range policies {
		if !p.Enabled {
			continue
		}
		intervalSec := int64(p.IntervalHours) * 3600
		if intervalSec < 3600 {
			intervalSec = 3600
		}
		if p.LastRunAt > 0 && now-p.LastRunAt < intervalSec {
			continue
		}
		svc, err := s.store.GetServiceByID(ctx, p.ServiceID)
		if err != nil {
			continue
		}
		_ = s.store.MarkBackupPolicyRun(ctx, p.ID, now)
		go func(sv *store.Service, pol store.BackupPolicy) {
			bCtx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			defer cancel()
			if _, err := s.RunBackup(bCtx, sv, pol.StorageID, pol.ID, pol.RetentionCount); err != nil {
				s.logger.Error("scheduled backup failed", "service", sv.Name, "err", err)
			}
		}(svc, p)
	}
}

// RunBackup streams either a logical database dump (for database services) or a tar.gz archive of
// persistent volumes (for regular App/Compose services), saves it locally, and optionally uploads to S3.
func (s *Service) RunBackup(ctx context.Context, svc *store.Service, storageID, policyID string, retention int) (*store.BackupRecord, error) {
	dir := filepath.Join(s.dataDir, "backups", svc.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}

	ts := time.Now().UTC().Format("20060102-150405")
	isDatabase := svc.Type == "database"
	safeSvcName := sanitizeBackupFilePrefix(svc.Name, svc.ID)

	var filename string
	if isDatabase {
		ext := "sql.gz"
		if svc.DBEngine == "mongo" {
			ext = "archive.gz"
		} else if svc.DBEngine == "redis" {
			ext = "rdb.gz"
		}
		filename = fmt.Sprintf("%s-%s-%s.%s", safeSvcName, svc.DBEngine, ts, ext)
	} else {
		filename = fmt.Sprintf("%s-volumes-%s.tar.gz", safeSvcName, ts)
	}
	localPath := filepath.Join(dir, filename)

	rec := &store.BackupRecord{
		PolicyID:  policyID,
		ServiceID: svc.ID,
		StorageID: storageID,
		Filename:  filename,
		LocalPath: localPath,
		Status:    "running",
		CreatedAt: time.Now().Unix(),
	}
	if err := s.store.CreateBackupRecord(ctx, rec); err != nil {
		return nil, err
	}

	if isDatabase {
		outFile, err := os.Create(localPath)
		if err != nil {
			_ = s.store.UpdateBackupRecord(ctx, rec.ID, "failed", "", 0, err.Error(), time.Now().Unix())
			s.notifyFailure(ctx, svc, err.Error())
			return nil, err
		}
		var dumpErr error
		if dbRunner, ok := s.volRunner.(DatabaseBackupRunner); ok && dbRunner != nil {
			dumpErr = dbRunner.BackupDatabase(ctx, svc, outFile)
		} else if s.exec != nil {
			dumpErr = s.exec.BackupDatabase(ctx, svc, outFile)
		} else {
			containerRef := svc.ContainerID
			if containerRef == "" {
				containerRef = docker.ContainerNameForService(svc)
			}
			dumpArgs, berr := buildDumpCommand(containerRef, svc)
			if berr != nil {
				dumpErr = berr
			} else {
				gz := gzip.NewWriter(outFile)
				cmd := exec.CommandContext(ctx, "docker", dumpArgs...)
				cmd.Stdout = gz
				var stderr strings.Builder
				cmd.Stderr = &stderr
				runErr := cmd.Run()
				_ = gz.Close()
				if runErr != nil {
					errMsg := strings.TrimSpace(stderr.String())
					if errMsg == "" {
						errMsg = runErr.Error()
					}
					dumpErr = fmt.Errorf("backup dump failed: %s", errMsg)
				}
			}
		}
		_ = outFile.Close()
		if dumpErr != nil {
			_ = os.Remove(localPath)
			_ = s.store.UpdateBackupRecord(ctx, rec.ID, "failed", "", 0, dumpErr.Error(), time.Now().Unix())
			s.notifyFailure(ctx, svc, dumpErr.Error())
			return nil, dumpErr
		}
	} else {
		outFile, err := os.Create(localPath)
		if err != nil {
			_ = s.store.UpdateBackupRecord(ctx, rec.ID, "failed", "", 0, err.Error(), time.Now().Unix())
			s.notifyFailure(ctx, svc, err.Error())
			return nil, err
		}
		var bkpErr error
		if s.volRunner != nil {
			bkpErr = s.volRunner.BackupServiceVolumes(ctx, svc, s.helperImage, outFile)
		} else if s.exec != nil {
			_, bkpErr = s.exec.BackupServiceVolumes(ctx, svc, s.helperImage, outFile)
		} else {
			bkpErr = fmt.Errorf("docker executor unavailable for volume backup")
		}
		_ = outFile.Close()
		if bkpErr != nil {
			_ = os.Remove(localPath)
			_ = s.store.UpdateBackupRecord(ctx, rec.ID, "failed", "", 0, bkpErr.Error(), time.Now().Unix())
			s.notifyFailure(ctx, svc, bkpErr.Error())
			return nil, bkpErr
		}
	}

	stat, _ := os.Stat(localPath)
	var size int64
	if stat != nil {
		size = stat.Size()
	}

	remoteKey := ""
	if storageID != "" {
		stCfg, err := s.store.GetBackupStorageByID(ctx, storageID)
		if err != nil {
			_ = s.store.UpdateBackupRecord(ctx, rec.ID, "failed", "", size, "backup storage not found", time.Now().Unix())
			s.notifyFailure(ctx, svc, "backup storage not found")
			return nil, err
		}
		if stCfg.Type == "s3" {
			prefix := strings.Trim(stCfg.Prefix, "/")
			remoteKey = filepath.ToSlash(filepath.Join(prefix, svc.ID, filename))
			if err := NewS3Client(*stCfg).UploadFile(ctx, localPath, remoteKey); err != nil {
				_ = s.store.UpdateBackupRecord(ctx, rec.ID, "failed", "", size, "s3 upload: "+err.Error(), time.Now().Unix())
				s.notifyFailure(ctx, svc, "s3 upload: "+err.Error())
				return nil, err
			}
		}
	}

	_ = s.store.UpdateBackupRecord(ctx, rec.ID, "success", remoteKey, size, "", time.Now().Unix())

	if retention > 0 {
		s.enforceRetention(ctx, svc.ID, retention)
	}

	rec.Status = "success"
	rec.RemoteKey = remoteKey
	rec.SizeBytes = size
	rec.FinishedAt = time.Now().Unix()
	return rec, nil
}

// RestoreBackup decompresses a local or S3 backup archive and restores it either into a managed database
// container (logical dump) or into a regular service's persistent volumes (.tar.gz archive).
func (s *Service) RestoreBackup(ctx context.Context, recordID string) error {
	return s.RestoreBackupTo(ctx, recordID, "")
}

type emptyDatabaseRestoreRunner interface {
	RestoreDatabaseToEmpty(context.Context, *store.Service, string, string) error
}

// RestoreBackupTo never switches service connections. An explicitly selected new target must
// be a different managed database in the same project with no shared data volumes.
func (s *Service) RestoreBackupTo(ctx context.Context, recordID, targetID string) error {
	rec, err := s.store.GetBackupRecordByID(ctx, recordID)
	if err != nil {
		return err
	}
	svc, err := s.store.GetServiceByID(ctx, rec.ServiceID)
	if err != nil {
		return err
	}
	if rec.Status != "success" {
		return fmt.Errorf("restore requires a successful backup")
	}
	sourceDB := svc.DBName
	newTarget := targetID != ""
	if newTarget {
		target, err := s.store.GetServiceByID(ctx, targetID)
		if err != nil {
			return err
		}
		if target.ID == svc.ID || target.ProjectID != svc.ProjectID || target.Type != "database" || svc.Type != "database" || target.DBEngine != svc.DBEngine || !SupportsEmptyDatabaseRestore(target.DBEngine) {
			return fmt.Errorf("select a different supported database of the same engine in the same project")
		}
		if target.Status != "running" || target.Replicas != 1 {
			return fmt.Errorf("target database must be running with one replica")
		}
		for _, src := range svc.Volumes {
			for _, dst := range target.Volumes {
				if src.Source != "" && src.Source == dst.Source {
					return fmt.Errorf("source and target share a persistent volume or path")
				}
			}
		}
		if svc.DBEngine == "mongo" && (!docker.ValidMongoDatabaseName(sourceDB) || !docker.ValidMongoDatabaseName(target.DBName)) {
			return fmt.Errorf("source and target MongoDB must use valid application database names")
		}
		svc = target
	}
	if svc.Type == "database" && !SupportsDatabaseRestore(svc.DBEngine) {
		return fmt.Errorf("online restore not supported for engine %q; download for offline recovery", svc.DBEngine)
	}

	srcPath := rec.LocalPath
	if _, err := os.Stat(srcPath); err != nil && rec.StorageID != "" && rec.RemoteKey != "" {
		stCfg, serr := s.store.GetBackupStorageByID(ctx, rec.StorageID)
		if serr != nil {
			return serr
		}
		tmpFile := filepath.Join(os.TempDir(), "tp-restore-"+rec.ID+".gz")
		defer os.Remove(tmpFile)
		if derr := NewS3Client(*stCfg).DownloadFile(ctx, rec.RemoteKey, tmpFile); derr != nil {
			return fmt.Errorf("download backup from s3: %w", derr)
		}
		srcPath = tmpFile
	}

	if svc.Type != "database" {
		if s.volRunner != nil {
			return s.volRunner.RestoreServiceVolumes(ctx, svc, s.helperImage, srcPath)
		}
		if s.exec != nil {
			return s.exec.RestoreServiceVolumes(ctx, svc, s.helperImage, srcPath)
		}
		return fmt.Errorf("docker executor unavailable for volume restore")
	}

	if newTarget {
		if r, ok := s.volRunner.(emptyDatabaseRestoreRunner); ok {
			return r.RestoreDatabaseToEmpty(ctx, svc, srcPath, sourceDB)
		}
		if s.exec != nil {
			return s.exec.RestoreDatabaseToEmpty(ctx, svc, srcPath, sourceDB)
		}
		return fmt.Errorf("empty-instance restore runner unavailable")
	}
	if dbRunner, ok := s.volRunner.(DatabaseBackupRunner); ok && dbRunner != nil {
		return dbRunner.RestoreDatabase(ctx, svc, srcPath)
	}
	if s.exec != nil {
		return s.exec.RestoreDatabase(ctx, svc, srcPath)
	}
	return fmt.Errorf("docker executor unavailable for database restore")
}

// DeleteBackupRecord removes a backup snapshot from local disk, S3 (best-effort), and the database.
func (s *Service) DeleteBackupRecord(ctx context.Context, recordID string) error {
	rec, err := s.store.GetBackupRecordByID(ctx, recordID)
	if err != nil {
		return err
	}
	if rec.LocalPath != "" {
		_ = os.Remove(rec.LocalPath)
	}
	if rec.StorageID != "" && rec.RemoteKey != "" {
		if stCfg, serr := s.store.GetBackupStorageByID(ctx, rec.StorageID); serr == nil && stCfg.Type == "s3" {
			_ = NewS3Client(*stCfg).DeleteObject(ctx, rec.RemoteKey)
		}
	}
	return s.store.DeleteBackupRecord(ctx, recordID)
}

// DownloadBackup streams a backup archive from local disk, falling back to S3 when the local copy is absent.
func (s *Service) DownloadBackup(ctx context.Context, recordID string, w io.Writer) (*store.BackupRecord, error) {
	rec, err := s.store.GetBackupRecordByID(ctx, recordID)
	if err != nil {
		return nil, err
	}
	if rec.LocalPath != "" {
		if _, serr := os.Stat(rec.LocalPath); serr == nil {
			return rec, CopyToWriter(rec.LocalPath, w)
		}
	}
	if rec.StorageID != "" && rec.RemoteKey != "" {
		stCfg, serr := s.store.GetBackupStorageByID(ctx, rec.StorageID)
		if serr != nil {
			return rec, serr
		}
		return rec, NewS3Client(*stCfg).DownloadToWriter(ctx, rec.RemoteKey, w)
	}
	return rec, fmt.Errorf("backup archive unavailable on local disk or remote storage")
}

func (s *Service) enforceRetention(ctx context.Context, serviceID string, keep int) {
	records, err := s.store.ListBackupRecords(ctx, serviceID, 200)
	if err != nil || len(records) <= keep {
		return
	}
	for _, old := range records[keep:] {
		if old.LocalPath != "" {
			_ = os.Remove(old.LocalPath)
		}
		_ = s.store.DeleteBackupRecord(ctx, old.ID)
	}
}

func buildDumpCommand(containerRef string, svc *store.Service) ([]string, error) {
	switch svc.DBEngine {
	case "postgres":
		return []string{"exec", "-e", "PGPASSWORD=" + svc.DBPassword, containerRef, "pg_dump", "--no-owner", "--no-acl", "-U", svc.DBUser, "-d", svc.DBName}, nil
	case "mysql":
		return []string{"exec", "-e", "MYSQL_PWD=" + svc.DBPassword, containerRef, "mysqldump", "-u", "root", svc.DBName}, nil
	case "mariadb":
		return []string{"exec", "-e", "MYSQL_PWD=" + svc.DBPassword, containerRef, "mariadb-dump", "-u", "root", svc.DBName}, nil
	case "mongo":
		if !docker.ValidMongoDatabaseName(svc.DBName) {
			return nil, fmt.Errorf("invalid MongoDB application database name")
		}
		return []string{"exec", containerRef, "mongodump", "--username", svc.DBUser, "--password", svc.DBPassword, "--authenticationDatabase", "admin", "--db", svc.DBName, "--archive"}, nil
	case "redis":
		return []string{"exec", containerRef, "sh", "-c", "redis-cli SAVE >/dev/null && cat /data/dump.rdb"}, nil
	default:
		return nil, fmt.Errorf("dump not supported for engine %q", svc.DBEngine)
	}
}

// SupportsDatabaseRestore identifies managed engines with implemented logical restore.
func SupportsEmptyDatabaseRestore(engine string) bool {
	return engine == "postgres" || engine == "mysql" || engine == "mariadb" || engine == "mongo"
}

func SupportsDatabaseRestore(engine string) bool {
	switch engine {
	case "postgres", "mysql", "mariadb", "mongo":
		return true
	}
	return false
}

func buildRestoreCommand(containerRef string, svc *store.Service) ([]string, error) {
	switch svc.DBEngine {
	case "postgres":
		return []string{"exec", "-i", "-e", "PGPASSWORD=" + svc.DBPassword, containerRef, "psql", "-v", "ON_ERROR_STOP=1", "--single-transaction", "-U", svc.DBUser, "-d", svc.DBName}, nil
	case "mysql":
		return []string{"exec", "-i", "-e", "MYSQL_PWD=" + svc.DBPassword, containerRef, "mysql", "-u", "root", svc.DBName}, nil
	case "mariadb":
		return []string{"exec", "-i", "-e", "MYSQL_PWD=" + svc.DBPassword, containerRef, "mariadb", "-u", "root", svc.DBName}, nil
	case "mongo":
		if !docker.ValidMongoDatabaseName(svc.DBName) {
			return nil, fmt.Errorf("invalid MongoDB application database name")
		}
		return []string{"exec", "-i", containerRef, "mongorestore", "--username", svc.DBUser, "--password", svc.DBPassword, "--authenticationDatabase", "admin", "--archive", "--stopOnError", "--nsInclude=" + svc.DBName + ".*", "--nsExclude=" + svc.DBName + ".system.users", "--nsExclude=" + svc.DBName + ".system.roles", "--drop"}, nil
	default:
		return nil, fmt.Errorf("online restore not supported for engine %q", svc.DBEngine)
	}
}

// sanitizeBackupFilePrefix produces an ASCII/filesystem/S3-safe filename prefix from a service name.
func sanitizeBackupFilePrefix(name, fallbackID string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		case r == ' ' || r == '/' || r == '\\':
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-._")
	if out == "" {
		short := strings.TrimSpace(fallbackID)
		if len(short) > 8 {
			short = short[len(short)-8:]
		}
		if short == "" {
			return "service"
		}
		return "svc-" + strings.ToLower(short)
	}
	return out
}

// CopyToWriter copies a backup archive file directly to an HTTP response writer.
func CopyToWriter(path string, w io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(w, f)
	return err
}
