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

// Service orchestrates database backups, optional S3 uploads, one-click restores, and scheduled retention cleanup.
type Service struct {
	store   *store.Store
	exec    *docker.Executor
	dataDir string
	logger  *slog.Logger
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

// RunBackup streams a logical database dump via docker exec, gzips it locally, and optionally uploads to S3.
func (s *Service) RunBackup(ctx context.Context, svc *store.Service, storageID, policyID string, retention int) (*store.BackupRecord, error) {
	if svc.Type != "database" {
		return nil, fmt.Errorf("backups currently support managed database services")
	}
	containerRef := ""
	if s.exec != nil {
		if cid, err := s.exec.ResolvePrimaryContainer(ctx, svc, ""); err == nil && cid != "" {
			containerRef = cid
		}
	}
	if containerRef == "" {
		containerRef = svc.ContainerID
		if containerRef == "" {
			containerRef = docker.ContainerNameForService(svc)
		}
	}

	dir := filepath.Join(s.dataDir, "backups", svc.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}

	ts := time.Now().UTC().Format("20060102-150405")
	ext := "sql.gz"
	if svc.DBEngine == "mongo" {
		ext = "archive.gz"
	} else if svc.DBEngine == "redis" {
		ext = "rdb.gz"
	}
	filename := fmt.Sprintf("%s-%s-%s.%s", svc.Name, svc.DBEngine, ts, ext)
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

	dumpArgs, err := buildDumpCommand(containerRef, svc)
	if err != nil {
		_ = s.store.UpdateBackupRecord(ctx, rec.ID, "failed", "", 0, err.Error(), time.Now().Unix())
		return nil, err
	}

	outFile, err := os.Create(localPath)
	if err != nil {
		_ = s.store.UpdateBackupRecord(ctx, rec.ID, "failed", "", 0, err.Error(), time.Now().Unix())
		return nil, err
	}
	gz := gzip.NewWriter(outFile)

	cmd := exec.CommandContext(ctx, "docker", dumpArgs...)
	cmd.Stdout = gz
	var stderr strings.Builder
	cmd.Stderr = &stderr

	runErr := cmd.Run()
	_ = gz.Close()
	_ = outFile.Close()

	if runErr != nil {
		_ = os.Remove(localPath)
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg == "" {
			errMsg = runErr.Error()
		}
		_ = s.store.UpdateBackupRecord(ctx, rec.ID, "failed", "", 0, errMsg, time.Now().Unix())
		return nil, fmt.Errorf("backup dump failed: %s", errMsg)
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
			return nil, err
		}
		if stCfg.Type == "s3" {
			prefix := strings.Trim(stCfg.Prefix, "/")
			remoteKey = filepath.ToSlash(filepath.Join(prefix, svc.ID, filename))
			if err := NewS3Client(*stCfg).UploadFile(ctx, localPath, remoteKey); err != nil {
				_ = s.store.UpdateBackupRecord(ctx, rec.ID, "failed", "", size, "s3 upload: "+err.Error(), time.Now().Unix())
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

// RestoreBackup decompresses a local or S3 backup archive and streams it back into the managed database container.
func (s *Service) RestoreBackup(ctx context.Context, recordID string) error {
	rec, err := s.store.GetBackupRecordByID(ctx, recordID)
	if err != nil {
		return err
	}
	svc, err := s.store.GetServiceByID(ctx, rec.ServiceID)
	if err != nil {
		return err
	}
	containerRef := ""
	if s.exec != nil {
		if cid, err := s.exec.ResolvePrimaryContainer(ctx, svc, ""); err == nil && cid != "" {
			containerRef = cid
		}
	}
	if containerRef == "" {
		containerRef = svc.ContainerID
		if containerRef == "" {
			containerRef = docker.ContainerNameForService(svc)
		}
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

	f, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("backup file missing: %w", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	restoreArgs, err := buildRestoreCommand(containerRef, svc)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "docker", restoreArgs...)
	cmd.Stdin = gz
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("restore failed: %s (%v)", strings.TrimSpace(out.String()), err)
	}
	return nil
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
		return []string{"exec", "-e", "PGPASSWORD=" + svc.DBPassword, containerRef, "pg_dump", "-U", svc.DBUser, "-d", svc.DBName}, nil
	case "mysql":
		return []string{"exec", "-e", "MYSQL_PWD=" + svc.DBPassword, containerRef, "mysqldump", "-u", "root", svc.DBName}, nil
	case "mariadb":
		return []string{"exec", "-e", "MYSQL_PWD=" + svc.DBPassword, containerRef, "mariadb-dump", "-u", "root", svc.DBName}, nil
	case "mongo":
		return []string{"exec", containerRef, "mongodump", "--username", svc.DBUser, "--password", svc.DBPassword, "--authenticationDatabase", "admin", "--archive"}, nil
	case "redis":
		return []string{"exec", containerRef, "sh", "-c", "redis-cli SAVE >/dev/null && cat /data/dump.rdb"}, nil
	default:
		return nil, fmt.Errorf("dump not supported for engine %q", svc.DBEngine)
	}
}

func buildRestoreCommand(containerRef string, svc *store.Service) ([]string, error) {
	switch svc.DBEngine {
	case "postgres":
		return []string{"exec", "-i", "-e", "PGPASSWORD=" + svc.DBPassword, containerRef, "psql", "-U", svc.DBUser, "-d", svc.DBName}, nil
	case "mysql":
		return []string{"exec", "-i", "-e", "MYSQL_PWD=" + svc.DBPassword, containerRef, "mysql", "-u", "root", svc.DBName}, nil
	case "mariadb":
		return []string{"exec", "-i", "-e", "MYSQL_PWD=" + svc.DBPassword, containerRef, "mariadb", "-u", "root", svc.DBName}, nil
	case "mongo":
		return []string{"exec", "-i", containerRef, "mongorestore", "--username", svc.DBUser, "--password", svc.DBPassword, "--authenticationDatabase", "admin", "--archive", "--drop"}, nil
	default:
		return nil, fmt.Errorf("online restore not supported for engine %q", svc.DBEngine)
	}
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
