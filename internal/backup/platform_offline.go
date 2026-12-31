package backup

import (
	"archive/tar"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// RunOfflinePlatformRestore is deliberately separate from the live control plane.
// The operator must provide a trusted archive and a NEW data directory. For PostgreSQL,
// TINYPASS_RESTORE_DB_DSN must point to a CREATED EMPTY database, never the running DB.
func RunOfflinePlatformRestore(ctx context.Context, args []string) error {
	if len(args) < 1 {
		return errors.New("usage: inspect-platform ARCHIVE | restore-platform ARCHIVE NEW_DATA_DIR")
	}
	m, err := InspectPlatformArchive(args[0])
	if err != nil {
		return err
	}
	if len(args) == 1 {
		return json.NewEncoder(os.Stdout).Encode(m)
	}
	if len(args) != 2 {
		return errors.New("restore-platform requires archive and new data directory")
	}
	if m.Mode != "full" {
		return errors.New("file-only snapshot cannot restore a control plane")
	}
	target, err := filepath.Abs(args[1])
	if err != nil {
		return err
	}
	if _, err = os.Lstat(target); !os.IsNotExist(err) {
		return errors.New("target data directory must not exist")
	}
	if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(target), ".tp-platform-restore-")
	if err != nil {
		return err
	}
	// Leave no partially restored final data directory.
	defer os.RemoveAll(stage)
	err = inspectPlatformTar(args[0], func(name string, h *tar.Header, r io.Reader) error {
		if name == "manifest.json" {
			return nil
		}
		return writeReaderToFile(filepath.Join(stage, filepath.FromSlash(name)), r, 0600)
	})
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(stage, ".secret_key"))
	if err != nil {
		return err
	}
	key := strings.TrimSpace(string(raw))
	if len(key) < 32 {
		return errors.New("recovered master key shorter than file-based configuration minimum; use an explicit matching key during manual restore")
	}
	if configured := os.Getenv("TINYPASS_SECRET_KEY"); configured != "" && configured != key {
		return errors.New("TINYPASS_SECRET_KEY does not match the archive key")
	}
	if m.DBDialect == "postgres" {
		dsn := strings.TrimSpace(os.Getenv("TINYPASS_RESTORE_DB_DSN"))
		if !strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://") {
			return errors.New("set TINYPASS_RESTORE_DB_DSN to an empty PostgreSQL database")
		}
		if current := strings.TrimSpace(os.Getenv("TINYPASS_DB_DSN")); current != "" && current == dsn {
			return errors.New("restore target must differ from configured control-plane database")
		}
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			return errors.New("cannot open restore database")
		}
		defer db.Close()
		// Reject any existing application objects, including objects in non-public schemas.
		var occupied bool
		err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname NOT IN ('pg_catalog','information_schema') AND n.nspname NOT LIKE 'pg_%') OR EXISTS (SELECT 1 FROM pg_namespace WHERE nspname NOT IN ('pg_catalog','information_schema','public') AND nspname NOT LIKE 'pg_%') OR EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname NOT IN ('pg_catalog','information_schema') AND n.nspname NOT LIKE 'pg_%')`).Scan(&occupied)
		if err != nil {
			return errors.New("cannot verify empty PostgreSQL restore target")
		}
		if occupied {
			return errors.New("PostgreSQL target is not empty; create a separate empty database")
		}
		bin, err := exec.LookPath("psql")
		if err != nil {
			return errors.New("PostgreSQL restore requires psql")
		}
		dump := filepath.Join(stage, "tinypass-pg.sql")
		// Only use trusted tinyPass-generated archives. psql scripts are executable.
		if err = exec.CommandContext(ctx, bin, "--no-psqlrc", "--no-password", "--single-transaction", "--set=ON_ERROR_STOP=1", "--file", dump, dsn).Run(); err != nil {
			return fmt.Errorf("PostgreSQL restore failed: %w", err)
		}
		for _, table := range []string{"users", "projects", "services"} {
			var exists bool
			if err = db.QueryRowContext(ctx, "SELECT to_regclass($1) IS NOT NULL", table).Scan(&exists); err != nil || !exists {
				return fmt.Errorf("restored PostgreSQL missing required table %s; do not use this target", table)
			}
		}
		if err = os.Remove(dump); err != nil {
			return err
		}
	} else {
		if err = validateRestoredSQLite(ctx, filepath.Join(stage, "tinypass.db")); err != nil {
			return err
		}

	}
	if _, err = os.Lstat(target); !os.IsNotExist(err) {
		return errors.New("target directory appeared during restore")
	}
	if err = os.Rename(stage, target); err != nil {
		return fmt.Errorf("restored database may be prepared, but data-directory cutover failed: %w", err)
	}
	fmt.Println("Restore prepared in new target; verify login, project data, secrets and routing in isolation before cutover.")
	return nil
}

func validateRestoredSQLite(ctx context.Context, filename string) error {
	db, err := sql.Open("sqlite", filename)
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	err = db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result)
	if err != nil || result != "ok" {
		return errors.New("restored SQLite integrity check failed")
	}
	for _, table := range []string{"users", "projects", "services"} {
		var count int
		if err = db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&count); err != nil || count != 1 {
			return fmt.Errorf("restored SQLite missing required table %s", table)
		}
	}
	return nil
}
