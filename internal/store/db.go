package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"

	"github.com/tinypass/tinypass/internal/crypto"
)

// Dialect identifies the active relational database backend.
type Dialect string

const (
	DialectSQLite   Dialect = "sqlite"
	DialectPostgres Dialect = "postgres"
)

// Store wraps SQLite (default WAL) or PostgreSQL with encrypted secret helpers.
type Store struct {
	db         *sql.DB
	dialect    Dialect
	sqlitePath string
	cipher     *crypto.Cipher
	writeMu    sync.Mutex // serializes SQLite writes to eliminate SQLITE_BUSY under burst traffic
}

// Open connects to either SQLite (empty/sqlite:// DSN) or PostgreSQL (postgres:// DSN)
// and applies the schema idempotently.
func Open(dsn, dataDir string, cipher *crypto.Cipher) (*Store, error) {
	var (
		driverName string
		connStr    string
		dialect    Dialect
		sqlitePath string
	)

	dsn = strings.TrimSpace(dsn)
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		driverName = "pgx"
		connStr = dsn
		dialect = DialectPostgres
	} else {
		driverName = "sqlite"
		dialect = DialectSQLite
		path := filepath.Join(dataDir, "tinypass.db")
		if dsn != "" {
			path = strings.TrimPrefix(dsn, "sqlite://")
		}
		if idx := strings.Index(path, "?"); idx >= 0 {
			sqlitePath = strings.TrimPrefix(path[:idx], "file:")
			connStr = path
		} else {
			sqlitePath = strings.TrimPrefix(path, "file:")
			connStr = fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", path)
		}
		// Apply pending control-plane SQLite restore cleanly before opening database handles.
		pendingDB := sqlitePath + ".pending_restore"
		if st, serr := os.Stat(pendingDB); serr == nil && !st.IsDir() && st.Size() > 0 {
			_ = os.Remove(sqlitePath + "-wal")
			_ = os.Remove(sqlitePath + "-shm")
			if rerr := os.Rename(pendingDB, sqlitePath); rerr != nil {
				if data, rdErr := os.ReadFile(pendingDB); rdErr == nil {
					if wErr := os.WriteFile(sqlitePath, data, 0o600); wErr == nil {
						_ = os.Remove(pendingDB)
					}
				}
			}
		}
	}

	db, err := sql.Open(driverName, connStr)
	if err != nil {
		return nil, fmt.Errorf("open %s database: %w", dialect, err)
	}

	if dialect == DialectSQLite {
		db.SetMaxOpenConns(4)
		db.SetMaxIdleConns(4)
	} else {
		db.SetMaxOpenConns(20)
		db.SetMaxIdleConns(5)
	}

	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping %s database: %w", dialect, err)
	}

	s := &Store{
		db:         db,
		dialect:    dialect,
		sqlitePath: sqlitePath,
		cipher:     cipher,
	}

	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate %s database: %w", dialect, err)
	}

	return s, nil
}

// Dialect returns "sqlite" or "postgres".
func (s *Store) Dialect() Dialect {
	return s.dialect
}

// Close closes the underlying database pool.
func (s *Store) Close() error {
	return s.db.Close()
}

// DBStats exposes database connection pool statistics for control-plane monitoring.
func (s *Store) DBStats() sql.DBStats {
	return s.db.Stats()
}

// PingLatencyMs measures a round-trip database ping in milliseconds.
func (s *Store) PingLatencyMs(ctx context.Context) float64 {
	start := time.Now()
	if err := s.db.PingContext(ctx); err != nil {
		return -1
	}
	return float64(time.Since(start).Microseconds()) / 1000.0
}

// DBFileSizeBytes returns the on-disk SQLite database + WAL file size (0 for PostgreSQL / in-memory).
func (s *Store) DBFileSizeBytes() int64 {
	if s.dialect != DialectSQLite || s.sqlitePath == "" || s.sqlitePath == ":memory:" {
		return 0
	}
	var total int64
	for _, p := range []string{s.sqlitePath, s.sqlitePath + "-wal", s.sqlitePath + "-shm"} {
		if fi, err := os.Stat(p); err == nil {
			total += fi.Size()
		}
	}
	return total
}

// rebind converts '?' placeholders into '$1, $2, ...' for PostgreSQL.
func (s *Store) rebind(query string) string {
	if s.dialect != DialectPostgres {
		return query
	}
	var b strings.Builder
	b.Grow(len(query) + 16)
	idx := 1
	for i := 0; i < len(query); i++ {
		if query[i] == '?' {
			b.WriteString(fmt.Sprintf("$%d", idx))
			idx++
		} else {
			b.WriteByte(query[i])
		}
	}
	return b.String()
}

func (s *Store) exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if s.dialect == DialectSQLite {
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
	}
	return s.db.ExecContext(ctx, s.rebind(query), args...)
}

func (s *Store) query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return s.db.QueryContext(ctx, s.rebind(query), args...)
}

func (s *Store) queryRow(ctx context.Context, query string, args ...any) *sql.Row {
	return s.db.QueryRowContext(ctx, s.rebind(query), args...)
}

func (s *Store) encrypt(v string) (string, error) {
	if s.cipher == nil || v == "" {
		return v, nil
	}
	return s.cipher.Encrypt(v)
}

func (s *Store) decrypt(v string) string {
	if s.cipher == nil || v == "" {
		return v
	}
	out, err := s.cipher.Decrypt(v)
	if err != nil {
		return ""
	}
	return out
}

func (s *Store) migrate(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY,
			email TEXT NOT NULL UNIQUE,
			name TEXT NOT NULL,
			password_hash TEXT NOT NULL,
			global_role TEXT NOT NULL DEFAULT 'member',
			disabled BOOLEAN NOT NULL DEFAULT FALSE,
			created_at BIGINT NOT NULL,
			updated_at BIGINT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS api_tokens (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			token_hash TEXT NOT NULL UNIQUE,
			prefix TEXT NOT NULL,
			scope TEXT NOT NULL DEFAULT 'full',
			expires_at BIGINT NOT NULL DEFAULT 0,
			last_used_at BIGINT NOT NULL DEFAULT 0,
			created_at BIGINT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS audit_logs (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			user_email TEXT NOT NULL,
			user_name TEXT NOT NULL DEFAULT '',
			action TEXT NOT NULL,
			resource_type TEXT NOT NULL,
			resource_id TEXT NOT NULL,
			resource_name TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'success',
			source TEXT NOT NULL DEFAULT 'web',
			detail_json TEXT NOT NULL DEFAULT '{}',
			error_msg TEXT NOT NULL DEFAULT '',
			ip TEXT NOT NULL DEFAULT '',
			user_agent TEXT NOT NULL DEFAULT '',
			created_at BIGINT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_logs_created ON audit_logs(created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS nodes (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			mode TEXT NOT NULL DEFAULT 'remote',
			host_ip TEXT NOT NULL DEFAULT '',
			token_hash TEXT NOT NULL DEFAULT '',
			labels_json TEXT NOT NULL DEFAULT '[]',
			status TEXT NOT NULL DEFAULT 'offline',
			agent_version TEXT NOT NULL DEFAULT '',
			system_info_json TEXT NOT NULL DEFAULT '{}',
			docker_available BOOLEAN NOT NULL DEFAULT FALSE,
			last_seen_at BIGINT NOT NULL DEFAULT 0,
			created_at BIGINT NOT NULL,
			updated_at BIGINT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS projects (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			slug TEXT NOT NULL UNIQUE,
			description TEXT NOT NULL DEFAULT '',
			created_by TEXT NOT NULL DEFAULT '',
			created_at BIGINT NOT NULL,
			updated_at BIGINT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS project_members (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
			user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			role TEXT NOT NULL DEFAULT 'developer',
			created_at BIGINT NOT NULL,
			UNIQUE(project_id, user_id)
		)`,
		`CREATE TABLE IF NOT EXISTS environments (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			shared_env_enc TEXT NOT NULL DEFAULT '',
			created_at BIGINT NOT NULL,
			UNIQUE(project_id, name)
		)`,
		`CREATE TABLE IF NOT EXISTS services (
			id TEXT PRIMARY KEY,
			environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
			project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
			node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE RESTRICT,
			name TEXT NOT NULL,
			type TEXT NOT NULL DEFAULT 'app',
			source_type TEXT NOT NULL DEFAULT 'image',
			image TEXT NOT NULL DEFAULT '',
			git_url TEXT NOT NULL DEFAULT '',
			git_branch TEXT NOT NULL DEFAULT 'main',
			git_token_enc TEXT NOT NULL DEFAULT '',
			dockerfile_path TEXT NOT NULL DEFAULT 'Dockerfile',
			build_context TEXT NOT NULL DEFAULT '.',
			compose_yaml TEXT NOT NULL DEFAULT '',
			env_enc TEXT NOT NULL DEFAULT '',
			volumes_json TEXT NOT NULL DEFAULT '[]',
			ports_json TEXT NOT NULL DEFAULT '[]',
			cpu_limit DOUBLE PRECISION NOT NULL DEFAULT 0,
			mem_limit_mb BIGINT NOT NULL DEFAULT 0,
			restart_policy TEXT NOT NULL DEFAULT 'unless-stopped',
			healthcheck_path TEXT NOT NULL DEFAULT '',
			healthcheck_port INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'idle',
			container_id TEXT NOT NULL DEFAULT '',
			current_deployment_id TEXT NOT NULL DEFAULT '',
			created_at BIGINT NOT NULL,
			updated_at BIGINT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_services_project ON services(project_id)`,
		`CREATE INDEX IF NOT EXISTS idx_services_node ON services(node_id)`,
		`CREATE TABLE IF NOT EXISTS deployments (
			id TEXT PRIMARY KEY,
			service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
			node_id TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'queued',
			phase TEXT NOT NULL DEFAULT '',
			trigger_type TEXT NOT NULL DEFAULT 'manual',
			triggered_by TEXT NOT NULL DEFAULT '',
			image_tag TEXT NOT NULL DEFAULT '',
			commit_sha TEXT NOT NULL DEFAULT '',
			log_path TEXT NOT NULL DEFAULT '',
			error_msg TEXT NOT NULL DEFAULT '',
			started_at BIGINT NOT NULL,
			finished_at BIGINT NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_deployments_service ON deployments(service_id, started_at DESC)`,
		`CREATE TABLE IF NOT EXISTS deployment_snapshots (deployment_id TEXT PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE, snapshot_enc TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS deployment_jobs (
			deployment_id TEXT PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
			service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
			override_image TEXT NOT NULL DEFAULT '', snapshot_id TEXT NOT NULL DEFAULT '', source_sha TEXT NOT NULL DEFAULT '',
			prior_status TEXT NOT NULL, prior_container TEXT NOT NULL, prior_deployment TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS environment_service_shares (
			environment_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
			service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
			PRIMARY KEY(environment_id,service_id)
		)`,
		`CREATE TABLE IF NOT EXISTS domains (
			id TEXT PRIMARY KEY,
			service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
			node_id TEXT NOT NULL,
			target_service TEXT NOT NULL DEFAULT '',
			target_port INTEGER NOT NULL DEFAULT 80,
			host TEXT NOT NULL UNIQUE,
			path_prefix TEXT NOT NULL DEFAULT '/',
			https_enabled BOOLEAN NOT NULL DEFAULT TRUE,
			force_https BOOLEAN NOT NULL DEFAULT TRUE,
			tls_status TEXT NOT NULL DEFAULT 'none',
			tls_expires_at BIGINT NOT NULL DEFAULT 0,
			tls_error TEXT NOT NULL DEFAULT '',
			custom_headers_json TEXT NOT NULL DEFAULT '{}',
			created_at BIGINT NOT NULL,
			updated_at BIGINT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_domains_service ON domains(service_id)`,
		`CREATE INDEX IF NOT EXISTS idx_domains_node ON domains(node_id)`,
		`CREATE TABLE IF NOT EXISTS host_metrics (
			node_id TEXT NOT NULL,
			ts_sec BIGINT NOT NULL,
			granularity TEXT NOT NULL DEFAULT '1m',
			cpu_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
			cpu_user DOUBLE PRECISION NOT NULL DEFAULT 0,
			cpu_sys DOUBLE PRECISION NOT NULL DEFAULT 0,
			cpu_iowait DOUBLE PRECISION NOT NULL DEFAULT 0,
			load1 DOUBLE PRECISION NOT NULL DEFAULT 0,
			load5 DOUBLE PRECISION NOT NULL DEFAULT 0,
			load15 DOUBLE PRECISION NOT NULL DEFAULT 0,
			mem_used_bytes BIGINT NOT NULL DEFAULT 0,
			mem_total_bytes BIGINT NOT NULL DEFAULT 0,
			mem_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
			swap_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
			disk_used_bytes BIGINT NOT NULL DEFAULT 0,
			disk_total_bytes BIGINT NOT NULL DEFAULT 0,
			disk_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
			net_rx_bps DOUBLE PRECISION NOT NULL DEFAULT 0,
			net_tx_bps DOUBLE PRECISION NOT NULL DEFAULT 0,
			net_rx_bytes BIGINT NOT NULL DEFAULT 0,
			net_tx_bytes BIGINT NOT NULL DEFAULT 0,
			net_rx_pps DOUBLE PRECISION NOT NULL DEFAULT 0,
			net_tx_pps DOUBLE PRECISION NOT NULL DEFAULT 0,
			latency_ct_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
			latency_cu_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
			latency_cm_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
			latency_bgp_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
			latency_ct_loss DOUBLE PRECISION NOT NULL DEFAULT 0,
			latency_cu_loss DOUBLE PRECISION NOT NULL DEFAULT 0,
			latency_cm_loss DOUBLE PRECISION NOT NULL DEFAULT 0,
			latency_bgp_loss DOUBLE PRECISION NOT NULL DEFAULT 0,
			disk_read_bps DOUBLE PRECISION NOT NULL DEFAULT 0,
			disk_write_bps DOUBLE PRECISION NOT NULL DEFAULT 0,
			PRIMARY KEY (node_id, granularity, ts_sec)
		)`,
		`CREATE TABLE IF NOT EXISTS host_traffic_hourly (
			node_id TEXT NOT NULL,
			hour_ts BIGINT NOT NULL,
			rx_bytes BIGINT NOT NULL DEFAULT 0,
			tx_bytes BIGINT NOT NULL DEFAULT 0,
			peak_rx_bps DOUBLE PRECISION NOT NULL DEFAULT 0,
			peak_tx_bps DOUBLE PRECISION NOT NULL DEFAULT 0,
			PRIMARY KEY (node_id, hour_ts)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_host_traffic_hourly_node ON host_traffic_hourly(node_id, hour_ts DESC)`,
		`CREATE TABLE IF NOT EXISTS host_traffic_configs (
			node_id TEXT PRIMARY KEY,
			quota_bytes BIGINT NOT NULL DEFAULT 0,
			reset_day INTEGER NOT NULL DEFAULT 1,
			direction TEXT NOT NULL DEFAULT 'both',
			updated_at BIGINT NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS container_metrics (
			node_id TEXT NOT NULL,
			service_id TEXT NOT NULL DEFAULT '',
			container_id TEXT NOT NULL,
			container_name TEXT NOT NULL,
			ts_sec BIGINT NOT NULL,
			granularity TEXT NOT NULL DEFAULT '1m',
			cpu_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
			mem_bytes BIGINT NOT NULL DEFAULT 0,
			mem_limit_bytes BIGINT NOT NULL DEFAULT 0,
			mem_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
			net_rx_bps DOUBLE PRECISION NOT NULL DEFAULT 0,
			net_tx_bps DOUBLE PRECISION NOT NULL DEFAULT 0,
			block_read_bps DOUBLE PRECISION NOT NULL DEFAULT 0,
			block_write_bps DOUBLE PRECISION NOT NULL DEFAULT 0,
			pids BIGINT NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT '',
			restart_count INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (node_id, container_id, granularity, ts_sec)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_container_metrics_service ON container_metrics(service_id, granularity, ts_sec)`,
		`CREATE TABLE IF NOT EXISTS app_metrics (
			service_id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			node_id TEXT NOT NULL,
			host TEXT NOT NULL DEFAULT '',
			ts_sec BIGINT NOT NULL,
			granularity TEXT NOT NULL DEFAULT '1m',
			req_count BIGINT NOT NULL DEFAULT 0,
			rps DOUBLE PRECISION NOT NULL DEFAULT 0,
			status_2xx BIGINT NOT NULL DEFAULT 0,
			status_3xx BIGINT NOT NULL DEFAULT 0,
			status_4xx BIGINT NOT NULL DEFAULT 0,
			status_5xx BIGINT NOT NULL DEFAULT 0,
			latency_avg_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
			latency_p50_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
			latency_p95_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
			latency_p99_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
			bytes_in BIGINT NOT NULL DEFAULT 0,
			bytes_out BIGINT NOT NULL DEFAULT 0,
			active_conns BIGINT NOT NULL DEFAULT 0,
			PRIMARY KEY (domain_id, granularity, ts_sec)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_app_metrics_service ON app_metrics(service_id, granularity, ts_sec)`,
		`CREATE TABLE IF NOT EXISTS uptime_checks (
			service_id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			ts_sec BIGINT NOT NULL,
			ok BOOLEAN NOT NULL DEFAULT FALSE,
			status_code INTEGER NOT NULL DEFAULT 0,
			latency_ms DOUBLE PRECISION NOT NULL DEFAULT 0,
			error_msg TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (domain_id, ts_sec)
		)`,
		`CREATE TABLE IF NOT EXISTS alert_rules (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			scope TEXT NOT NULL,
			target_id TEXT NOT NULL DEFAULT '*',
			metric_type TEXT NOT NULL,
			operator TEXT NOT NULL DEFAULT 'gt',
			threshold DOUBLE PRECISION NOT NULL DEFAULT 0,
			duration_sec INTEGER NOT NULL DEFAULT 60,
			cooldown_sec INTEGER NOT NULL DEFAULT 300,
			channel_type TEXT NOT NULL DEFAULT 'webhook',
			webhook_url_enc TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			last_fired_at BIGINT NOT NULL DEFAULT 0,
			created_at BIGINT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS alert_events (
			id TEXT PRIMARY KEY,
			rule_id TEXT NOT NULL,
			rule_name TEXT NOT NULL,
			scope TEXT NOT NULL,
			target_id TEXT NOT NULL,
			severity TEXT NOT NULL DEFAULT 'warning',
			state TEXT NOT NULL DEFAULT 'firing',
			message TEXT NOT NULL,
			value DOUBLE PRECISION NOT NULL DEFAULT 0,
			created_at BIGINT NOT NULL,
			resolved_at BIGINT NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_alert_events_created ON alert_events(created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS registries (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			server_url TEXT NOT NULL,
			username TEXT NOT NULL DEFAULT '',
			password_enc TEXT NOT NULL DEFAULT '',
			created_by TEXT NOT NULL DEFAULT '',
			created_at BIGINT NOT NULL,
			updated_at BIGINT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS backup_storages (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			type TEXT NOT NULL DEFAULT 's3',
			endpoint TEXT NOT NULL DEFAULT '',
			region TEXT NOT NULL DEFAULT 'auto',
			bucket TEXT NOT NULL DEFAULT '',
			prefix TEXT NOT NULL DEFAULT 'tinypass/',
			access_key TEXT NOT NULL DEFAULT '',
			secret_key_enc TEXT NOT NULL DEFAULT '',
			created_at BIGINT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS backup_policies (
			id TEXT PRIMARY KEY,
			service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
			storage_id TEXT NOT NULL DEFAULT '',
			interval_hours INTEGER NOT NULL DEFAULT 24,
			retention_count INTEGER NOT NULL DEFAULT 7,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			last_run_at BIGINT NOT NULL DEFAULT 0,
			created_at BIGINT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS backup_records (
			id TEXT PRIMARY KEY,
			policy_id TEXT NOT NULL DEFAULT '',
			service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
			storage_id TEXT NOT NULL DEFAULT '',
			filename TEXT NOT NULL,
			local_path TEXT NOT NULL DEFAULT '',
			remote_key TEXT NOT NULL DEFAULT '',
			size_bytes BIGINT NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'running',
			error_msg TEXT NOT NULL DEFAULT '',
			created_at BIGINT NOT NULL,
			finished_at BIGINT NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_backup_records_service ON backup_records(service_id, created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS system_settings (
			key TEXT PRIMARY KEY,
			value_enc TEXT NOT NULL DEFAULT '',
			updated_at BIGINT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS ai_sessions (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			title TEXT NOT NULL DEFAULT '',
			context_json TEXT NOT NULL DEFAULT '{}',
			created_at BIGINT NOT NULL,
			updated_at BIGINT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ai_sessions_user ON ai_sessions(user_id, updated_at DESC)`,
		`CREATE TABLE IF NOT EXISTS ai_messages (
			id TEXT PRIMARY KEY,
			session_id TEXT NOT NULL REFERENCES ai_sessions(id) ON DELETE CASCADE,
			seq BIGINT NOT NULL,
			role TEXT NOT NULL,
			content TEXT NOT NULL DEFAULT '',
			thinking TEXT NOT NULL DEFAULT '',
			tools_json TEXT NOT NULL DEFAULT '[]',
			blocks_json TEXT NOT NULL DEFAULT '[]',
			attachments_json TEXT NOT NULL DEFAULT '[]',
			error TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'done',
			created_at BIGINT NOT NULL,
			updated_at BIGINT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ai_messages_session ON ai_messages(session_id, seq)`,
		`CREATE TABLE IF NOT EXISTS notification_channels (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			type TEXT NOT NULL,
			config_enc TEXT NOT NULL DEFAULT '',
			events_json TEXT NOT NULL DEFAULT '[]',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at BIGINT NOT NULL,
			updated_at BIGINT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS cron_jobs (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
			service_id TEXT NOT NULL DEFAULT '',
			node_id TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL,
			mode TEXT NOT NULL DEFAULT 'exec',
			cron_expr TEXT NOT NULL,
			command TEXT NOT NULL,
			image TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			timeout_sec INTEGER NOT NULL DEFAULT 300,
			notify_on_fail BOOLEAN NOT NULL DEFAULT TRUE,
			last_run_at BIGINT NOT NULL DEFAULT 0,
			last_status TEXT NOT NULL DEFAULT 'idle',
			next_run_at BIGINT NOT NULL DEFAULT 0,
			created_at BIGINT NOT NULL,
			updated_at BIGINT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_cron_jobs_project ON cron_jobs(project_id)`,
		`CREATE INDEX IF NOT EXISTS idx_cron_jobs_service ON cron_jobs(service_id)`,
		`CREATE TABLE IF NOT EXISTS cron_runs (
			id TEXT PRIMARY KEY,
			job_id TEXT NOT NULL REFERENCES cron_jobs(id) ON DELETE CASCADE,
			status TEXT NOT NULL DEFAULT 'running',
			exit_code INTEGER NOT NULL DEFAULT 0,
			output TEXT NOT NULL DEFAULT '',
			error_msg TEXT NOT NULL DEFAULT '',
			started_at BIGINT NOT NULL,
			finished_at BIGINT NOT NULL DEFAULT 0,
			duration_ms BIGINT NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_cron_runs_job ON cron_runs(job_id, started_at DESC)`,
		`CREATE TABLE IF NOT EXISTS platform_backups (
			id TEXT PRIMARY KEY,
			trigger_type TEXT NOT NULL DEFAULT 'manual',
			storage_id TEXT NOT NULL DEFAULT '',
			storage_name TEXT NOT NULL DEFAULT '',
			filename TEXT NOT NULL,
			local_path TEXT NOT NULL DEFAULT '',
			remote_key TEXT NOT NULL DEFAULT '',
			size_bytes BIGINT NOT NULL DEFAULT 0,
			db_dialect TEXT NOT NULL DEFAULT 'sqlite',
			includes_certs BOOLEAN NOT NULL DEFAULT TRUE,
			note TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'running',
			error_msg TEXT NOT NULL DEFAULT '',
			created_at BIGINT NOT NULL,
			finished_at BIGINT NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_platform_backups_created ON platform_backups(created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS config_maps (
			id TEXT PRIMARY KEY,
			scope TEXT NOT NULL DEFAULT 'project',
			project_id TEXT NOT NULL DEFAULT '',
			environment_id TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL,
			kind TEXT NOT NULL DEFAULT 'config',
			description TEXT NOT NULL DEFAULT '',
			data_enc TEXT NOT NULL DEFAULT '',
			current_version INTEGER NOT NULL DEFAULT 1,
			immutable BOOLEAN NOT NULL DEFAULT FALSE,
			labels_json TEXT NOT NULL DEFAULT '{}',
			created_by TEXT NOT NULL DEFAULT '',
			created_at BIGINT NOT NULL,
			updated_at BIGINT NOT NULL,
			UNIQUE(scope, project_id, environment_id, name)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_config_maps_scope ON config_maps(scope, project_id, environment_id)`,
		`CREATE TABLE IF NOT EXISTS config_map_revisions (
			id TEXT PRIMARY KEY,
			config_map_id TEXT NOT NULL REFERENCES config_maps(id) ON DELETE CASCADE,
			version INTEGER NOT NULL,
			data_enc TEXT NOT NULL DEFAULT '',
			change_note TEXT NOT NULL DEFAULT '',
			created_by TEXT NOT NULL DEFAULT '',
			created_at BIGINT NOT NULL,
			UNIQUE(config_map_id, version)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_config_map_revisions_cm ON config_map_revisions(config_map_id, version DESC)`,
		`CREATE TABLE IF NOT EXISTS service_config_refs (
			id TEXT PRIMARY KEY,
			service_id TEXT NOT NULL REFERENCES services(id) ON DELETE CASCADE,
			config_map_id TEXT NOT NULL REFERENCES config_maps(id) ON DELETE RESTRICT,
			mount_type TEXT NOT NULL DEFAULT 'file',
			sub_key TEXT NOT NULL DEFAULT '',
			mount_path TEXT NOT NULL DEFAULT '',
			file_mode TEXT NOT NULL DEFAULT '0644',
			env_prefix TEXT NOT NULL DEFAULT '',
			target_sub_service TEXT NOT NULL DEFAULT '',
			pinned_version INTEGER NOT NULL DEFAULT 0,
			applied_version INTEGER NOT NULL DEFAULT 0,
			auto_reload BOOLEAN NOT NULL DEFAULT FALSE,
			created_at BIGINT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_service_config_refs_svc ON service_config_refs(service_id)`,
		`CREATE INDEX IF NOT EXISTS idx_service_config_refs_cm ON service_config_refs(config_map_id)`,
	}

	for _, stmt := range stmts {
		if _, err := s.exec(ctx, stmt); err != nil {
			return fmt.Errorf("exec migration: %w\nSQL: %s", err, stmt)
		}
	}

	// Phase 2 & 3 idempotent column upgrades for existing SQLite / PostgreSQL databases
	alters := []struct {
		table string
		col   string
		def   string
	}{
		{"deployments", "phase", "TEXT NOT NULL DEFAULT ''"},
		{"services", "registry_id", "TEXT NOT NULL DEFAULT ''"},
		{"services", "webhook_token", "TEXT NOT NULL DEFAULT ''"},
		{"services", "auto_deploy", "BOOLEAN NOT NULL DEFAULT FALSE"},
		{"services", "zero_downtime", "BOOLEAN NOT NULL DEFAULT TRUE"},
		{"services", "db_engine", "TEXT NOT NULL DEFAULT ''"},
		{"services", "db_name", "TEXT NOT NULL DEFAULT ''"},
		{"services", "db_user", "TEXT NOT NULL DEFAULT ''"},
		{"services", "db_password_enc", "TEXT NOT NULL DEFAULT ''"},
		{"services", "replicas", "INTEGER NOT NULL DEFAULT 1"},
		{"services", "command", "TEXT NOT NULL DEFAULT ''"},
		{"services", "workdir", "TEXT NOT NULL DEFAULT ''"},
		{"services", "cpu_reservation", "DOUBLE PRECISION NOT NULL DEFAULT 0"},
		{"services", "mem_reservation_mb", "BIGINT NOT NULL DEFAULT 0"},
		{"services", "update_order", "TEXT NOT NULL DEFAULT 'start-first'"},
		{"services", "swarm_config_json", "TEXT NOT NULL DEFAULT '{}'"},
		{"services", "healthcheck_interval", "INTEGER NOT NULL DEFAULT 30"},
		{"services", "custom_labels_json", "TEXT NOT NULL DEFAULT '{}'"},
		{"services", "file_mounts_enc", "TEXT NOT NULL DEFAULT ''"},
		{"services", "git_ssh_key_enc", "TEXT NOT NULL DEFAULT ''"},
		{"services", "build_pack", "TEXT NOT NULL DEFAULT ''"},
		{"services", "build_args_enc", "TEXT NOT NULL DEFAULT ''"},
		{"services", "compose_path", "TEXT NOT NULL DEFAULT ''"},
		{"services", "webhook_secret_enc", "TEXT NOT NULL DEFAULT ''"},
		{"domains", "tls_error", "TEXT NOT NULL DEFAULT ''"},
		{"domains", "custom_cert_pem_enc", "TEXT NOT NULL DEFAULT ''"},
		{"domains", "custom_key_pem_enc", "TEXT NOT NULL DEFAULT ''"},
		{"domains", "basic_auth_user", "TEXT NOT NULL DEFAULT ''"},
		{"domains", "basic_auth_pass_enc", "TEXT NOT NULL DEFAULT ''"},
		{"domains", "ip_allowlist", "TEXT NOT NULL DEFAULT ''"},
		{"domains", "ip_denylist", "TEXT NOT NULL DEFAULT ''"},
		{"domains", "rate_limit_rps", "INTEGER NOT NULL DEFAULT 0"},
		{"domains", "redirect_url", "TEXT NOT NULL DEFAULT ''"},
		{"domains", "redirect_code", "INTEGER NOT NULL DEFAULT 0"},
		{"alert_rules", "channel_id", "TEXT NOT NULL DEFAULT ''"},
		{"users", "totp_secret_enc", "TEXT NOT NULL DEFAULT ''"},
		{"users", "totp_enabled", "BOOLEAN NOT NULL DEFAULT FALSE"},
		{"audit_logs", "user_name", "TEXT NOT NULL DEFAULT ''"},
		{"audit_logs", "resource_name", "TEXT NOT NULL DEFAULT ''"},
		{"audit_logs", "status", "TEXT NOT NULL DEFAULT 'success'"},
		{"audit_logs", "source", "TEXT NOT NULL DEFAULT 'web'"},
		{"audit_logs", "error_msg", "TEXT NOT NULL DEFAULT ''"},
		{"audit_logs", "user_agent", "TEXT NOT NULL DEFAULT ''"},
		{"ai_messages", "blocks_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"ai_messages", "attachments_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"host_metrics", "net_rx_bytes", "BIGINT NOT NULL DEFAULT 0"},
		{"host_metrics", "net_tx_bytes", "BIGINT NOT NULL DEFAULT 0"},
		{"host_metrics", "net_rx_pps", "DOUBLE PRECISION NOT NULL DEFAULT 0"},
		{"host_metrics", "net_tx_pps", "DOUBLE PRECISION NOT NULL DEFAULT 0"},
		{"host_metrics", "latency_ct_ms", "DOUBLE PRECISION NOT NULL DEFAULT 0"},
		{"host_metrics", "latency_cu_ms", "DOUBLE PRECISION NOT NULL DEFAULT 0"},
		{"host_metrics", "latency_cm_ms", "DOUBLE PRECISION NOT NULL DEFAULT 0"},
		{"host_metrics", "latency_bgp_ms", "DOUBLE PRECISION NOT NULL DEFAULT 0"},
		{"host_metrics", "latency_ct_loss", "DOUBLE PRECISION NOT NULL DEFAULT 0"},
		{"host_metrics", "latency_cu_loss", "DOUBLE PRECISION NOT NULL DEFAULT 0"},
		{"host_metrics", "latency_cm_loss", "DOUBLE PRECISION NOT NULL DEFAULT 0"},
		{"host_metrics", "latency_bgp_loss", "DOUBLE PRECISION NOT NULL DEFAULT 0"},
	}
	for _, a := range alters {
		s.ensureColumn(ctx, a.table, a.col, a.def)
	}
	_, _ = s.exec(ctx, `CREATE INDEX IF NOT EXISTS idx_services_webhook ON services(webhook_token)`)
	_, _ = s.exec(ctx, `CREATE INDEX IF NOT EXISTS idx_audit_logs_action ON audit_logs(action, created_at DESC)`)
	_, _ = s.exec(ctx, `CREATE INDEX IF NOT EXISTS idx_audit_logs_resource ON audit_logs(resource_type, resource_id, created_at DESC)`)
	_, _ = s.exec(ctx, `CREATE INDEX IF NOT EXISTS idx_audit_logs_user ON audit_logs(user_id, created_at DESC)`)
	_, _ = s.exec(ctx, `CREATE INDEX IF NOT EXISTS idx_audit_logs_status ON audit_logs(status, created_at DESC)`)
	return nil
}

func (s *Store) ensureColumn(ctx context.Context, table, col, def string) {
	if s.dialect == DialectPostgres {
		_, _ = s.exec(ctx, fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS %s %s`, table, col, def))
		return
	}
	// SQLite: ignore duplicate column error safely
	_, _ = s.exec(ctx, fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, col, def))
}
