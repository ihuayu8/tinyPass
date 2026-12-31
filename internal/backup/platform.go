package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/store"
)

// PlatformManifest describes the contents of a tinyPass control-plane backup snapshot.
type PlatformManifest struct {
	Version        string `json:"version"`
	DBDialect      string `json:"db_dialect"`
	CreatedAt      int64  `json:"created_at"`
	IncludesCerts  bool   `json:"includes_certs"`
	IncludesStacks bool   `json:"includes_stacks"`
	HasDatabase    bool   `json:"has_database"`
	HasSecretKey   bool   `json:"has_secret_key"`
}

// PlatformRestoreResult summarizes what was staged/restored from a control-plane backup archive.
type PlatformRestoreResult struct {
	PreBackupID       string `json:"pre_backup_id,omitempty"`
	PreBackupFilename string `json:"pre_backup_filename,omitempty"`
	RestoredDB        bool   `json:"restored_db"`
	RestoredSecretKey bool   `json:"restored_secret_key"`
	RestoredStacks    int    `json:"restored_stacks"`
	RestoredCerts     int    `json:"restored_certs"`
	RequiresRestart   bool   `json:"requires_restart"`
	Message           string `json:"message"`
}

func addFileToTar(tw *tar.Writer, srcPath, tarName string) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	hdr := &tar.Header{
		Name:    filepath.ToSlash(tarName),
		Size:    st.Size(),
		Mode:    0o600,
		ModTime: st.ModTime(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}

func addBytesToTar(tw *tar.Writer, data []byte, tarName string) error {
	hdr := &tar.Header{
		Name:    filepath.ToSlash(tarName),
		Size:    int64(len(data)),
		Mode:    0o644,
		ModTime: time.Now().UTC(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

// CreatePlatformArchive writes a complete control-plane snapshot (.tar.gz) to dstPath:
// SQLite hot snapshot (VACUUM INTO) or pg_dump, master .secret_key, Compose stacks/, and optional ACME certs/.
func (s *Service) CreatePlatformArchive(ctx context.Context, dstPath, version, dbDSN string, includeCerts bool) (*PlatformManifest, error) {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return nil, err
	}
	tmpDir, err := os.MkdirTemp("", "tinypass-platform-snap-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	outFile, err := os.Create(dstPath)
	if err != nil {
		return nil, err
	}
	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			_ = os.Remove(dstPath)
		}
	}()

	gz := gzip.NewWriter(outFile)
	tw := tar.NewWriter(gz)

	manifest := &PlatformManifest{
		Version:       version,
		DBDialect:     string(s.store.Dialect()),
		CreatedAt:     time.Now().Unix(),
		IncludesCerts: includeCerts,
	}

	// 1. Consistent database snapshot
	if s.store.Dialect() == store.DialectSQLite {
		snapDB := filepath.Join(tmpDir, "tinypass.db")
		if err := s.store.SnapshotSQLite(ctx, snapDB); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			_ = outFile.Close()
			return nil, fmt.Errorf("sqlite hot snapshot failed: %w", err)
		}
		if err := addFileToTar(tw, snapDB, "tinypass.db"); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			_ = outFile.Close()
			return nil, err
		}
		manifest.HasDatabase = true
	} else if s.store.Dialect() == store.DialectPostgres && strings.TrimSpace(dbDSN) != "" {
		if pgDumpBin, lookErr := exec.LookPath("pg_dump"); lookErr == nil && pgDumpBin != "" {
			dumpPath := filepath.Join(tmpDir, "tinypass-pg.sql")
			cmd := exec.CommandContext(ctx, pgDumpBin, "--no-owner", "--no-acl", "-f", dumpPath, dbDSN)
			if runErr := cmd.Run(); runErr == nil {
				if err := addFileToTar(tw, dumpPath, "tinypass-pg.sql"); err == nil {
					manifest.HasDatabase = true
				}
			}
		}
	}

	// 2. AES-256-GCM master secret key
	secretPath := filepath.Join(s.dataDir, ".secret_key")
	if st, err := os.Stat(secretPath); err == nil && !st.IsDir() {
		if err := addFileToTar(tw, secretPath, ".secret_key"); err == nil {
			manifest.HasSecretKey = true
		}
	}

	// 3. Compose stacks directory
	stacksDir := filepath.Join(s.dataDir, "stacks")
	_ = filepath.Walk(stacksDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info == nil || info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(s.dataDir, path)
		if err != nil {
			return nil
		}
		if err := addFileToTar(tw, path, filepath.ToSlash(rel)); err == nil {
			manifest.IncludesStacks = true
		}
		return nil
	})

	// 4. Optional ACME TLS certificates (certs/)
	if includeCerts {
		certsDir := filepath.Join(s.dataDir, "certs")
		_ = filepath.Walk(certsDir, func(path string, info os.FileInfo, walkErr error) error {
			if walkErr != nil || info == nil || info.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(s.dataDir, path)
			if err != nil {
				return nil
			}
			return addFileToTar(tw, path, filepath.ToSlash(rel))
		})
	}

	// 5. Write manifest.json
	if rawManifest, err := json.MarshalIndent(manifest, "", "  "); err == nil {
		_ = addBytesToTar(tw, rawManifest, "manifest.json")
	}

	if err := tw.Close(); err != nil {
		_ = gz.Close()
		_ = outFile.Close()
		return nil, err
	}
	if err := gz.Close(); err != nil {
		_ = outFile.Close()
		return nil, err
	}
	if err := outFile.Close(); err != nil {
		return nil, err
	}

	cleanupOnErr = false
	return manifest, nil
}

func (s *Service) notifyPlatformBackupFailure(triggerType, errMsg string) {
	if s.notifyHook == nil {
		return
	}
	go s.notifyHook(
		context.Background(),
		"backup_failed",
		"tinyPass 控制面数据备份失败",
		fmt.Sprintf("触发方式: %s\n原因: %s", triggerType, errMsg),
		"critical",
	)
}

// RunPlatformBackup creates a control-plane snapshot, saves it locally under <dataDir>/backups/platform/,
// optionally uploads it to S3, records it in platform_backups, and prunes old snapshots per retention.
func (s *Service) RunPlatformBackup(ctx context.Context, version, dbDSN, triggerType, storageID, note string, includeCerts bool, retention int) (*store.PlatformBackupRecord, error) {
	dir := filepath.Join(s.dataDir, "backups", "platform")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}

	if triggerType == "" {
		triggerType = "manual"
	}
	ts := time.Now().UTC().Format("20060102-150405")
	filename := fmt.Sprintf("tinypass-controlplane-%s.tar.gz", ts)
	if triggerType == "pre_restore" {
		filename = fmt.Sprintf("tinypass-pre-restore-%s.tar.gz", ts)
	}
	localPath := filepath.Join(dir, filename)

	var storageName string
	var stCfg *store.BackupStorage
	if strings.TrimSpace(storageID) != "" {
		cfg, err := s.store.GetBackupStorageByID(ctx, strings.TrimSpace(storageID))
		if err != nil {
			s.notifyPlatformBackupFailure(triggerType, "未找到指定的 S3 存储配置")
			return nil, fmt.Errorf("backup storage not found: %w", err)
		}
		stCfg = cfg
		storageName = cfg.Name
	}

	rec := &store.PlatformBackupRecord{
		TriggerType:   triggerType,
		StorageID:     strings.TrimSpace(storageID),
		StorageName:   storageName,
		Filename:      filename,
		LocalPath:     localPath,
		DBDialect:     string(s.store.Dialect()),
		IncludesCerts: includeCerts,
		Note:          strings.TrimSpace(note),
		Status:        "running",
		CreatedAt:     time.Now().Unix(),
	}
	if err := s.store.CreatePlatformBackup(ctx, rec); err != nil {
		return nil, err
	}

	if _, err := s.CreatePlatformArchive(ctx, localPath, version, dbDSN, includeCerts); err != nil {
		_ = s.store.UpdatePlatformBackup(ctx, rec.ID, "failed", "", 0, err.Error(), time.Now().Unix())
		s.notifyPlatformBackupFailure(triggerType, err.Error())
		return nil, err
	}

	var size int64
	if st, err := os.Stat(localPath); err == nil {
		size = st.Size()
	}

	remoteKey := ""
	if stCfg != nil && stCfg.Type == "s3" {
		prefix := strings.Trim(stCfg.Prefix, "/")
		if prefix != "" {
			remoteKey = prefix + "/platform/" + filename
		} else {
			remoteKey = "platform/" + filename
		}
		if err := NewS3Client(*stCfg).UploadFile(ctx, localPath, remoteKey); err != nil {
			errMsg := "s3 upload: " + err.Error()
			_ = s.store.UpdatePlatformBackup(ctx, rec.ID, "failed", "", size, errMsg, time.Now().Unix())
			s.notifyPlatformBackupFailure(triggerType, errMsg)
			return nil, fmt.Errorf("%s", errMsg)
		}
	}

	finishedAt := time.Now().Unix()
	_ = s.store.UpdatePlatformBackup(ctx, rec.ID, "success", remoteKey, size, "", finishedAt)
	rec.Status = "success"
	rec.RemoteKey = remoteKey
	rec.SizeBytes = size
	rec.FinishedAt = finishedAt

	if retention > 0 {
		s.enforcePlatformRetention(ctx, retention)
	}
	return rec, nil
}

func (s *Service) enforcePlatformRetention(ctx context.Context, keep int) {
	records, err := s.store.ListPlatformBackups(ctx, 200)
	if err != nil {
		return
	}
	var kept int
	for _, rec := range records {
		if rec.Status != "success" {
			continue
		}
		kept++
		if kept <= keep {
			continue
		}
		_ = s.DeletePlatformBackup(ctx, rec.ID)
	}
}

// DownloadPlatformBackup streams a saved control-plane backup archive from local disk or S3.
func (s *Service) DownloadPlatformBackup(ctx context.Context, recordID string, w io.Writer) (*store.PlatformBackupRecord, error) {
	rec, err := s.store.GetPlatformBackupByID(ctx, recordID)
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
	return rec, errors.New("控制面备份文件在本地磁盘与远端 S3 均不可用")
}

// DeletePlatformBackup deletes a saved control-plane backup from local disk, S3, and database.
func (s *Service) DeletePlatformBackup(ctx context.Context, recordID string) error {
	rec, err := s.store.GetPlatformBackupByID(ctx, recordID)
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
	return s.store.DeletePlatformBackup(ctx, recordID)
}

// RestorePlatformBackup restores from a saved platform_backups record (local or S3).
func (s *Service) RestorePlatformBackup(ctx context.Context, version, dbDSN, recordID string) (*PlatformRestoreResult, error) {
	rec, err := s.store.GetPlatformBackupByID(ctx, recordID)
	if err != nil {
		return nil, err
	}
	srcPath := rec.LocalPath
	if _, serr := os.Stat(srcPath); serr != nil {
		if rec.StorageID == "" || rec.RemoteKey == "" {
			return nil, errors.New("备份归档文件不存在且未绑定远端 S3 存储")
		}
		stCfg, cerr := s.store.GetBackupStorageByID(ctx, rec.StorageID)
		if cerr != nil {
			return nil, cerr
		}
		tmpFile := filepath.Join(os.TempDir(), "tp-platform-restore-"+rec.ID+".tar.gz")
		defer os.Remove(tmpFile)
		if derr := NewS3Client(*stCfg).DownloadFile(ctx, rec.RemoteKey, tmpFile); derr != nil {
			return nil, fmt.Errorf("从 S3 拉取控制面备份失败: %w", derr)
		}
		srcPath = tmpFile
	}
	return s.RestorePlatformArchive(ctx, version, dbDSN, srcPath)
}

// RestorePlatformArchive validates a .tar.gz control-plane snapshot, creates a safety pre-restore backup,
// restores stacks/ and certs/, and stages tinypass.db + .secret_key for atomic swap on restart.
func (s *Service) RestorePlatformArchive(ctx context.Context, version, dbDSN, archivePath string) (*PlatformRestoreResult, error) {
	// 1. Validate archive contents first (no path traversal, must contain valid control-plane files).
	var hasValidFile bool
	if err := inspectPlatformTar(archivePath, func(cleanName string, hdr *tar.Header, r io.Reader) error {
		if cleanName == "tinypass.db" || cleanName == ".secret_key" ||
			strings.HasPrefix(cleanName, "stacks/") || strings.HasPrefix(cleanName, "certs/") {
			hasValidFile = true
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("无效的控制面备份归档: %w", err)
	}
	if !hasValidFile {
		return nil, errors.New("压缩包中未检测到有效的控制面数据（tinypass.db / .secret_key / stacks / certs）")
	}

	// 2. Always create a local safety snapshot before applying changes.
	res := &PlatformRestoreResult{}
	if preRec, err := s.RunPlatformBackup(ctx, version, dbDSN, "pre_restore", "", "恢复前自动应急快照", true, 0); err == nil && preRec != nil {
		res.PreBackupID = preRec.ID
		res.PreBackupFilename = preRec.Filename
	}

	// 3. Extract validated files cleanly.
	sqliteTarget := s.store.SQLitePath()
	if sqliteTarget == "" {
		sqliteTarget = filepath.Join(s.dataDir, "tinypass.db")
	}

	err := inspectPlatformTar(archivePath, func(cleanName string, hdr *tar.Header, r io.Reader) error {
		if hdr.Typeflag != tar.TypeReg {
			return nil
		}
		switch {
		case cleanName == "tinypass.db":
			if s.store.Dialect() != store.DialectSQLite {
				return nil
			}
			pendingDB := sqliteTarget + ".pending_restore"
			if err := writeReaderToFile(pendingDB, r, 0o600); err != nil {
				return err
			}
			res.RestoredDB = true
			res.RequiresRestart = true

		case cleanName == ".secret_key":
			pendingKey := filepath.Join(s.dataDir, ".secret_key.pending_restore")
			if err := writeReaderToFile(pendingKey, r, 0o600); err != nil {
				return err
			}
			res.RestoredSecretKey = true
			res.RequiresRestart = true

		case strings.HasPrefix(cleanName, "stacks/"):
			dst := filepath.Join(s.dataDir, filepath.FromSlash(cleanName))
			if err := writeReaderToFile(dst, r, 0o644); err != nil {
				return err
			}
			res.RestoredStacks++

		case strings.HasPrefix(cleanName, "certs/"):
			dst := filepath.Join(s.dataDir, filepath.FromSlash(cleanName))
			if err := writeReaderToFile(dst, r, 0o600); err != nil {
				return err
			}
			res.RestoredCerts++
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("恢复控制面数据失败: %w", err)
	}

	if res.RequiresRestart {
		res.Message = "恢复文件已安全就绪（含恢复前应急快照），重启 tinyPass 控制面容器后将自动原子生效。"
	} else {
		res.Message = "控制面静态配置与证书已恢复生效。"
	}
	return res, nil
}

func inspectPlatformTar(archivePath string, fn func(cleanName string, hdr *tar.Header, r io.Reader) error) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		clean := filepath.ToSlash(filepath.Clean(strings.TrimLeft(hdr.Name, "/")))
		if clean == "." || clean == "" || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
			return fmt.Errorf("illegal archive path %q", hdr.Name)
		}
		if err := fn(clean, hdr, tr); err != nil {
			return err
		}
	}
	return nil
}

func writeReaderToFile(dst string, r io.Reader, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, r)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}
