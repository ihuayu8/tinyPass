package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ---- Backup Storages (Local / S3-compatible) ----

func (s *Store) CreateBackupStorage(ctx context.Context, st *BackupStorage) error {
	if st.ID == "" {
		st.ID = NewID()
	}
	if st.Type == "" {
		st.Type = "s3"
	}
	if st.Region == "" {
		st.Region = "auto"
	}
	st.CreatedAt = time.Now().Unix()
	secEnc, err := s.encrypt(st.SecretKey)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx,
		`INSERT INTO backup_storages (id, name, type, endpoint, region, bucket, prefix, access_key, secret_key_enc, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		st.ID, st.Name, st.Type, st.Endpoint, st.Region, st.Bucket, st.Prefix, st.AccessKey, secEnc, st.CreatedAt,
	)
	return err
}

func (s *Store) GetBackupStorageByID(ctx context.Context, id string) (*BackupStorage, error) {
	var st BackupStorage
	var secEnc string
	err := s.queryRow(ctx,
		`SELECT id, name, type, endpoint, region, bucket, prefix, access_key, secret_key_enc, created_at FROM backup_storages WHERE id = ?`, id,
	).Scan(&st.ID, &st.Name, &st.Type, &st.Endpoint, &st.Region, &st.Bucket, &st.Prefix, &st.AccessKey, &secEnc, &st.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	st.SecretKey = s.decrypt(secEnc)
	return &st, nil
}

func (s *Store) ListBackupStorages(ctx context.Context) ([]BackupStorage, error) {
	rows, err := s.query(ctx,
		`SELECT id, name, type, endpoint, region, bucket, prefix, access_key, created_at FROM backup_storages ORDER BY created_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BackupStorage, 0)
	for rows.Next() {
		var st BackupStorage
		if err := rows.Scan(&st.ID, &st.Name, &st.Type, &st.Endpoint, &st.Region, &st.Bucket, &st.Prefix, &st.AccessKey, &st.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

func (s *Store) DeleteBackupStorage(ctx context.Context, id string) error {
	_, _ = s.exec(ctx, `UPDATE backup_policies SET storage_id = '' WHERE storage_id = ?`, id)
	_, err := s.exec(ctx, `DELETE FROM backup_storages WHERE id = ?`, id)
	return err
}

// ---- Backup Policies ----

func (s *Store) CreateBackupPolicy(ctx context.Context, p *BackupPolicy) error {
	if p.ID == "" {
		p.ID = NewID()
	}
	if p.IntervalHours <= 0 {
		p.IntervalHours = 24
	}
	if p.RetentionCount <= 0 {
		p.RetentionCount = 7
	}
	p.CreatedAt = time.Now().Unix()
	_, err := s.exec(ctx,
		`INSERT INTO backup_policies (id, service_id, storage_id, interval_hours, retention_count, enabled, last_run_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.ServiceID, p.StorageID, p.IntervalHours, p.RetentionCount, p.Enabled, p.LastRunAt, p.CreatedAt,
	)
	return err
}

func (s *Store) ListBackupPolicies(ctx context.Context, serviceID string) ([]BackupPolicy, error) {
	var (
		rows *sql.Rows
		err  error
	)
	base := `SELECT p.id, p.service_id, COALESCE(sv.name, ''), p.storage_id, COALESCE(st.name, 'Local'), p.interval_hours, p.retention_count, p.enabled, p.last_run_at, p.created_at
	           FROM backup_policies p
	           LEFT JOIN services sv ON sv.id = p.service_id
	           LEFT JOIN backup_storages st ON st.id = p.storage_id`
	if serviceID != "" {
		rows, err = s.query(ctx, base+` WHERE p.service_id = ? ORDER BY p.created_at DESC`, serviceID)
	} else {
		rows, err = s.query(ctx, base+` ORDER BY p.created_at DESC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BackupPolicy, 0)
	for rows.Next() {
		var p BackupPolicy
		if err := rows.Scan(&p.ID, &p.ServiceID, &p.ServiceName, &p.StorageID, &p.StorageName, &p.IntervalHours, &p.RetentionCount, &p.Enabled, &p.LastRunAt, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) MarkBackupPolicyRun(ctx context.Context, id string, ts int64) error {
	_, err := s.exec(ctx, `UPDATE backup_policies SET last_run_at = ? WHERE id = ?`, ts, id)
	return err
}

func (s *Store) ToggleBackupPolicy(ctx context.Context, id string, enabled bool) error {
	_, err := s.exec(ctx, `UPDATE backup_policies SET enabled = ? WHERE id = ?`, enabled, id)
	return err
}

func (s *Store) DeleteBackupPolicy(ctx context.Context, id string) error {
	_, err := s.exec(ctx, `DELETE FROM backup_policies WHERE id = ?`, id)
	return err
}

// ---- Backup Records ----

func (s *Store) CreateBackupRecord(ctx context.Context, r *BackupRecord) error {
	if r.ID == "" {
		r.ID = NewID()
	}
	if r.CreatedAt == 0 {
		r.CreatedAt = time.Now().Unix()
	}
	_, err := s.exec(ctx,
		`INSERT INTO backup_records (id, policy_id, service_id, storage_id, filename, local_path, remote_key, size_bytes, status, error_msg, created_at, finished_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.PolicyID, r.ServiceID, r.StorageID, r.Filename, r.LocalPath, r.RemoteKey, r.SizeBytes, r.Status, r.ErrorMsg, r.CreatedAt, r.FinishedAt,
	)
	return err
}

func (s *Store) UpdateBackupRecord(ctx context.Context, id, status, remoteKey string, sizeBytes int64, errMsg string, finishedAt int64) error {
	_, err := s.exec(ctx,
		`UPDATE backup_records SET status = ?, remote_key = ?, size_bytes = ?, error_msg = ?, finished_at = ? WHERE id = ?`,
		status, remoteKey, sizeBytes, errMsg, finishedAt, id,
	)
	return err
}

func (s *Store) GetBackupRecordByID(ctx context.Context, id string) (*BackupRecord, error) {
	var r BackupRecord
	err := s.queryRow(ctx,
		`SELECT id, policy_id, service_id, storage_id, filename, local_path, remote_key, size_bytes, status, error_msg, created_at, finished_at
		   FROM backup_records WHERE id = ?`, id,
	).Scan(&r.ID, &r.PolicyID, &r.ServiceID, &r.StorageID, &r.Filename, &r.LocalPath, &r.RemoteKey, &r.SizeBytes, &r.Status, &r.ErrorMsg, &r.CreatedAt, &r.FinishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &r, err
}

func (s *Store) ListBackupRecords(ctx context.Context, serviceID string, limit int) ([]BackupRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var (
		rows *sql.Rows
		err  error
	)
	if serviceID != "" {
		rows, err = s.query(ctx,
			`SELECT id, policy_id, service_id, storage_id, filename, local_path, remote_key, size_bytes, status, error_msg, created_at, finished_at
			   FROM backup_records WHERE service_id = ? ORDER BY created_at DESC LIMIT ?`, serviceID, limit,
		)
	} else {
		rows, err = s.query(ctx,
			`SELECT id, policy_id, service_id, storage_id, filename, local_path, remote_key, size_bytes, status, error_msg, created_at, finished_at
			   FROM backup_records ORDER BY created_at DESC LIMIT ?`, limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BackupRecord, 0)
	for rows.Next() {
		var r BackupRecord
		if err := rows.Scan(&r.ID, &r.PolicyID, &r.ServiceID, &r.StorageID, &r.Filename, &r.LocalPath, &r.RemoteKey, &r.SizeBytes, &r.Status, &r.ErrorMsg, &r.CreatedAt, &r.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) DeleteBackupRecord(ctx context.Context, id string) error {
	_, err := s.exec(ctx, `DELETE FROM backup_records WHERE id = ?`, id)
	return err
}

// ---- System Settings & SQLite Snapshot ----

func (s *Store) SetSetting(ctx context.Context, key, val string) error {
	enc, err := s.encrypt(val)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx,
		`INSERT INTO system_settings (key, value_enc, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value_enc = excluded.value_enc, updated_at = excluded.updated_at`,
		key, enc, time.Now().Unix(),
	)
	return err
}

func (s *Store) GetSetting(ctx context.Context, key string) string {
	var enc string
	if err := s.queryRow(ctx, `SELECT value_enc FROM system_settings WHERE key = ?`, key).Scan(&enc); err != nil {
		return ""
	}
	return s.decrypt(enc)
}

func (s *Store) GetAllSettings(ctx context.Context) map[string]string {
	out := make(map[string]string)
	rows, err := s.query(ctx, `SELECT key, value_enc FROM system_settings`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err == nil {
			out[k] = s.decrypt(v)
		}
	}
	return out
}

// SnapshotSQLite creates a hot consistent online backup of the SQLite database using VACUUM INTO.
func (s *Store) SnapshotSQLite(ctx context.Context, dstPath string) error {
	if s.dialect != DialectSQLite {
		return fmt.Errorf("hot snapshot only applies to SQLite backend")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	escaped := strings.ReplaceAll(dstPath, "'", "''")
	_, err := s.db.ExecContext(ctx, fmt.Sprintf("VACUUM INTO '%s'", escaped))
	return err
}

// SQLitePath returns the underlying SQLite file path (empty when using PostgreSQL).
func (s *Store) SQLitePath() string {
	return s.sqlitePath
}

// ---- Platform (Control Plane) Backups ----

func (s *Store) CreatePlatformBackup(ctx context.Context, rec *PlatformBackupRecord) error {
	if rec.ID == "" {
		rec.ID = NewID()
	}
	if rec.CreatedAt == 0 {
		rec.CreatedAt = time.Now().Unix()
	}
	if rec.TriggerType == "" {
		rec.TriggerType = "manual"
	}
	_, err := s.exec(ctx,
		`INSERT INTO platform_backups (
			id, trigger_type, storage_id, storage_name, filename, local_path, remote_key,
			size_bytes, db_dialect, includes_certs, note, status, error_msg, created_at, finished_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.TriggerType, rec.StorageID, rec.StorageName, rec.Filename, rec.LocalPath, rec.RemoteKey,
		rec.SizeBytes, rec.DBDialect, rec.IncludesCerts, rec.Note, rec.Status, rec.ErrorMsg, rec.CreatedAt, rec.FinishedAt,
	)
	return err
}

func (s *Store) UpdatePlatformBackup(ctx context.Context, id, status, remoteKey string, size int64, errMsg string, finishedAt int64) error {
	_, err := s.exec(ctx,
		`UPDATE platform_backups SET status = ?, remote_key = ?, size_bytes = ?, error_msg = ?, finished_at = ? WHERE id = ?`,
		status, remoteKey, size, errMsg, finishedAt, id,
	)
	return err
}

func (s *Store) GetPlatformBackupByID(ctx context.Context, id string) (*PlatformBackupRecord, error) {
	var r PlatformBackupRecord
	err := s.queryRow(ctx,
		`SELECT id, trigger_type, storage_id, storage_name, filename, local_path, remote_key,
		        size_bytes, db_dialect, includes_certs, note, status, error_msg, created_at, finished_at
		   FROM platform_backups WHERE id = ?`, id,
	).Scan(
		&r.ID, &r.TriggerType, &r.StorageID, &r.StorageName, &r.Filename, &r.LocalPath, &r.RemoteKey,
		&r.SizeBytes, &r.DBDialect, &r.IncludesCerts, &r.Note, &r.Status, &r.ErrorMsg, &r.CreatedAt, &r.FinishedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &r, err
}

func (s *Store) ListPlatformBackups(ctx context.Context, limit int) ([]PlatformBackupRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.query(ctx,
		`SELECT id, trigger_type, storage_id, storage_name, filename, local_path, remote_key,
		        size_bytes, db_dialect, includes_certs, note, status, error_msg, created_at, finished_at
		   FROM platform_backups ORDER BY created_at DESC LIMIT ?`, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PlatformBackupRecord, 0)
	for rows.Next() {
		var r PlatformBackupRecord
		if err := rows.Scan(
			&r.ID, &r.TriggerType, &r.StorageID, &r.StorageName, &r.Filename, &r.LocalPath, &r.RemoteKey,
			&r.SizeBytes, &r.DBDialect, &r.IncludesCerts, &r.Note, &r.Status, &r.ErrorMsg, &r.CreatedAt, &r.FinishedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) DeletePlatformBackup(ctx context.Context, id string) error {
	_, err := s.exec(ctx, `DELETE FROM platform_backups WHERE id = ?`, id)
	return err
}

// ---- User 2FA TOTP Helpers ----

func (s *Store) SaveUserTOTPSecret(ctx context.Context, userID, secret string, enabled bool) error {
	enc, err := s.encrypt(secret)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx,
		`UPDATE users SET totp_secret_enc = ?, totp_enabled = ?, updated_at = ? WHERE id = ?`,
		enc, enabled, time.Now().Unix(), userID,
	)
	return err
}
