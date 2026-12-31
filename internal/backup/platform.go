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
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/store"
)

// PlatformManifest describes the contents of a tinyPass control-plane backup snapshot.
type PlatformManifest struct {
	Mode           string           `json:"mode"`
	Files          map[string]int64 `json:"files,omitempty"`
	Version        string           `json:"version"`
	DBDialect      string           `json:"db_dialect"`
	CreatedAt      int64            `json:"created_at"`
	IncludesCerts  bool             `json:"includes_certs"`
	IncludesStacks bool             `json:"includes_stacks"`
	HasDatabase    bool             `json:"has_database"`
	HasSecretKey   bool             `json:"has_secret_key"`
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
	return s.createPlatformArchive(ctx, dstPath, version, dbDSN, includeCerts, false)
}

// CreatePlatformFilesArchive explicitly exports only the filesystem assets; not a database backup.
func (s *Service) CreatePlatformFilesArchive(ctx context.Context, dstPath, version string, includeCerts bool) (*PlatformManifest, error) {
	return s.createPlatformArchive(ctx, dstPath, version, "", includeCerts, true)
}

func (s *Service) createPlatformArchive(ctx context.Context, dstPath, version, dbDSN string, includeCerts, filesOnly bool) (*PlatformManifest, error) {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return nil, err
	}
	tmpDir, err := os.MkdirTemp("", "tinypass-platform-snap-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	outFile, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			_ = outFile.Close()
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

	manifest.Mode = "full"
	manifest.Files = make(map[string]int64)
	if filesOnly {
		manifest.Mode = "files_only"
	}
	add := func(src, name string) error {
		st, err := os.Lstat(src)
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return fmt.Errorf("unsupported backup file %q", name)
		}
		if err = addFileToTar(tw, src, name); err != nil {
			return err
		}
		manifest.Files[name] = st.Size()
		return nil
	}
	if !filesOnly {
		switch s.store.Dialect() {
		case store.DialectSQLite:
			snap := filepath.Join(tmpDir, "tinypass.db")
			if err := s.store.SnapshotSQLite(ctx, snap); err != nil {
				return nil, fmt.Errorf("sqlite hot snapshot failed: %w", err)
			}
			if err := add(snap, "tinypass.db"); err != nil {
				return nil, err
			}
		case store.DialectPostgres:
			if strings.TrimSpace(dbDSN) == "" {
				return nil, errors.New("PostgreSQL backup requires database DSN")
			}
			bin, err := exec.LookPath("pg_dump")
			if err != nil {
				return nil, errors.New("PostgreSQL full backup requires pg_dump")
			}
			dump := filepath.Join(tmpDir, "tinypass-pg.sql")
			cmd := exec.CommandContext(ctx, bin, "--no-owner", "--no-acl", "--no-password", "-f", dump, dbDSN)
			if err = cmd.Run(); err != nil {
				return nil, fmt.Errorf("pg_dump failed: %w", err)
			}
			st, err := os.Stat(dump)
			if err != nil || st.Size() == 0 {
				return nil, errors.New("pg_dump produced no database dump")
			}
			if err = add(dump, "tinypass-pg.sql"); err != nil {
				return nil, err
			}
		default:
			return nil, errors.New("unsupported control-plane database")
		}
		manifest.HasDatabase = true
		key := s.platformSecretKey
		if key == "" {
			raw, err := os.ReadFile(filepath.Join(s.dataDir, ".secret_key"))
			if err != nil {
				return nil, errors.New("full backup requires active master key")
			}
			key = strings.TrimSpace(string(raw))
		}
		if len(key) < 16 {
			return nil, errors.New("full backup requires valid master key")
		}
		raw := []byte(key + "\n")
		if err := addBytesToTar(tw, raw, ".secret_key"); err != nil {
			return nil, err
		}
		manifest.Files[".secret_key"] = int64(len(raw))
		manifest.HasSecretKey = true
	}
	for _, dir := range []string{"stacks", "certs"} {
		if dir == "certs" && !includeCerts {
			continue
		}
		root := filepath.Join(s.dataDir, dir)
		if _, err := os.Stat(root); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return nil, err
		}
		if err := filepath.Walk(root, func(p string, info os.FileInfo, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if info.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(s.dataDir, p)
			if err != nil {
				return err
			}
			if err := add(p, filepath.ToSlash(rel)); err != nil {
				return err
			}
			if dir == "stacks" {
				manifest.IncludesStacks = true
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	if err = addBytesToTar(tw, raw, "manifest.json"); err != nil {
		return nil, err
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
	ts := time.Now().UTC().Format("20060102-150405.000000000")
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
	if err := s.store.UpdatePlatformBackup(ctx, rec.ID, "success", remoteKey, size, "", finishedAt); err != nil {
		return nil, fmt.Errorf("backup archive saved but recording success failed: %w", err)
	}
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

// InspectPlatformBackup verifies the stored archive without applying it.
func (s *Service) InspectPlatformBackup(ctx context.Context, recordID string) (*PlatformManifest, error) {
	f, err := os.CreateTemp("", "tp-inspect-*.tar.gz")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = s.DownloadPlatformBackup(ctx, recordID, f)
	closeErr := f.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return InspectPlatformArchive(f.Name())
}

// RestorePlatformBackup restores from a saved platform_backups record (local or S3).
func (s *Service) RestorePlatformBackup(ctx context.Context, version, dbDSN, recordID string) (*PlatformRestoreResult, error) {
	rec, err := s.store.GetPlatformBackupByID(ctx, recordID)
	if err != nil {
		return nil, err
	}
	if rec.Status != "success" {
		return nil, errors.New("restore requires a successful backup record")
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
	manifest, err := InspectPlatformArchive(archivePath)
	if err != nil {
		return nil, err
	}
	if manifest.Mode != "full" {
		return nil, errors.New("file-only snapshot is not a control-plane restore")
	}
	if manifest.DBDialect != string(s.store.Dialect()) {
		return nil, errors.New("backup database dialect differs from target")
	}
	if s.store.Dialect() == store.DialectPostgres {
		return nil, errors.New("PostgreSQL restore requires an empty target database and data directory; use offline restore-platform command")
	}
	if os.Getenv("TINYPASS_SECRET_KEY") != "" {
		return nil, errors.New("restore with an externally configured master key requires offline recovery; refusing to replace key")
	}
	// Refuse to overwrite an earlier pending restore.
	sqlitePath := s.store.SQLitePath()
	if sqlitePath == "" {
		sqlitePath = filepath.Join(s.dataDir, "tinypass.db")
	}
	for _, p := range []string{sqlitePath + ".pending_restore", filepath.Join(s.dataDir, ".secret_key.pending_restore")} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			return nil, fmt.Errorf("pending restore already exists or cannot be checked: %s", p)
		}
	}
	// Stage and verify the entire archive in a new directory before touching live paths.
	stage, err := os.MkdirTemp("", "tp-verify-restore-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	err = inspectPlatformTar(archivePath, func(name string, h *tar.Header, r io.Reader) error {
		if name == "manifest.json" {
			return nil
		}
		return writeReaderToFile(filepath.Join(stage, filepath.FromSlash(name)), r, 0600)
	})
	if err != nil {
		return nil, err
	}
	if err = validateRestoredSQLite(ctx, filepath.Join(stage, "tinypass.db")); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(stage, ".secret_key"))
	if err != nil || len(strings.TrimSpace(string(raw))) < 32 {
		return nil, errors.New("restored key does not support file-based configuration")
	}
	for name := range manifest.Files {
		if strings.HasPrefix(name, "stacks/") || strings.HasPrefix(name, "certs/") {
			if err = checkNoSymlink(s.dataDir, filepath.FromSlash(name)); err != nil {
				return nil, err
			}
		}
	}
	res := &PlatformRestoreResult{}
	preRec, err := s.RunPlatformBackup(ctx, version, dbDSN, "pre_restore", "", "automatic pre-restore safety snapshot", true, 0)
	if err != nil {
		return nil, fmt.Errorf("pre-restore snapshot failed: %w", err)
	}
	res.PreBackupID = preRec.ID
	res.PreBackupFilename = preRec.Filename

	// Apply only validated staged bytes. Never leave a single pending key or database
	// on an ordinary error; the safety archive protects preexisting stack/cert files.
	copyFile := func(src, dst string, perm os.FileMode) error {
		f, err := os.Open(src)
		if err != nil {
			return err
		}
		defer f.Close()
		return writeReaderToFile(dst, f, perm)
	}
	for name := range manifest.Files {
		if !strings.HasPrefix(name, "stacks/") && !strings.HasPrefix(name, "certs/") {
			continue
		}
		if err = copyFile(filepath.Join(stage, filepath.FromSlash(name)), filepath.Join(s.dataDir, filepath.FromSlash(name)), 0600); err != nil {
			return nil, err
		}
		if strings.HasPrefix(name, "stacks/") {
			res.RestoredStacks++
		} else {
			res.RestoredCerts++
		}
	}
	pendingDB := sqlitePath + ".pending_restore"
	pendingKey := filepath.Join(s.dataDir, ".secret_key.pending_restore")
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(pendingDB)
			_ = os.Remove(pendingKey)
		}
	}()
	if err = copyFile(filepath.Join(stage, "tinypass.db"), pendingDB, 0600); err != nil {
		return nil, err
	}
	if err = copyFile(filepath.Join(stage, ".secret_key"), pendingKey, 0600); err != nil {
		return nil, err
	}
	res.RestoredDB = true
	res.RestoredSecretKey = true
	res.RequiresRestart = true
	ok = true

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
	seen := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		clean := path.Clean(hdr.Name)
		if clean != hdr.Name || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") || strings.ContainsAny(clean, "\\\\:") {
			return fmt.Errorf("illegal archive path %q", hdr.Name)
		}
		if seen[clean] {
			return fmt.Errorf("duplicate archive path %q", clean)
		}
		seen[clean] = true
		if hdr.Typeflag != tar.TypeReg {
			return fmt.Errorf("unsupported archive entry %q", clean)
		}
		if clean != "manifest.json" && clean != "tinypass.db" && clean != "tinypass-pg.sql" && clean != ".secret_key" && !strings.HasPrefix(clean, "stacks/") && !strings.HasPrefix(clean, "certs/") {
			return fmt.Errorf("unknown archive entry %q", clean)
		}
		if err = fn(clean, hdr, tr); err != nil {
			return err
		}
	}
	_, err = io.Copy(io.Discard, gz)
	return err
}

// InspectPlatformArchive checks the actual tar members against the manifest before restore.
func InspectPlatformArchive(archivePath string) (*PlatformManifest, error) {
	var m *PlatformManifest
	files := map[string]int64{}
	err := inspectPlatformTar(archivePath, func(name string, h *tar.Header, r io.Reader) error {
		if name == "manifest.json" {
			if h.Size > 1<<20 {
				return errors.New("manifest too large")
			}
			m = &PlatformManifest{}
			return json.NewDecoder(r).Decode(m)
		}
		files[name] = h.Size
		if name == ".secret_key" {
			if h.Size > 4096 {
				return errors.New("invalid master key size")
			}
			raw, err := io.ReadAll(r)
			if err != nil {
				return err
			}
			if len(strings.TrimSpace(string(raw))) < 16 {
				return errors.New("invalid master key")
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("backup manifest missing")
	}
	if m.Mode == "" {
		if m.HasDatabase {
			m.Mode = "full"
		} else {
			m.Mode = "files_only"
		}
	}
	if m.Mode != "full" && m.Mode != "files_only" {
		return nil, errors.New("invalid backup mode")
	}
	dbName := "tinypass.db"
	if m.DBDialect == string(store.DialectPostgres) {
		dbName = "tinypass-pg.sql"
	} else if m.DBDialect != string(store.DialectSQLite) {
		return nil, errors.New("unknown backup dialect")
	}
	if m.Mode == "full" {
		if !m.HasDatabase || !m.HasSecretKey || files[dbName] <= 0 || files[".secret_key"] <= 0 {
			return nil, errors.New("full snapshot missing database or master key")
		}
		if dbName == "tinypass.db" && files["tinypass-pg.sql"] > 0 || dbName == "tinypass-pg.sql" && files["tinypass.db"] > 0 {
			return nil, errors.New("ambiguous database files")
		}
	} else if m.HasDatabase || files["tinypass.db"] > 0 || files["tinypass-pg.sql"] > 0 {
		return nil, errors.New("file-only snapshot contains database")
	}
	if m.Files != nil {
		if len(m.Files) != len(files) {
			return nil, errors.New("manifest member count mismatch")
		}
		names := make([]string, 0, len(files))
		for name := range files {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			size, ok := m.Files[name]
			if !ok || size != files[name] {
				return nil, fmt.Errorf("manifest member mismatch: %s", name)
			}
		}
	}
	m.Files = files
	return m, nil
}

// Refuse archive writes through symlinks below the configured data directory.
func checkNoSymlink(root, relative string) error {
	current := root
	for _, component := range strings.Split(filepath.ToSlash(relative), "/") {
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("restore path contains a symlink: %s", relative)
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
