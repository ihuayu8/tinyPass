package docker

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/tinypass/tinypass/internal/store"
)

func buildDatabaseDumpArgs(containerRef string, svc *store.Service) ([]string, error) {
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

func buildDatabaseRestoreArgs(containerRef string, svc *store.Service) ([]string, error) {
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

func (e *Executor) resolveDatabaseContainerRef(ctx context.Context, svc *store.Service) string {
	if e != nil {
		if cid, err := e.ResolvePrimaryContainer(ctx, svc, ""); err == nil && cid != "" {
			return cid
		}
	}
	if svc.ContainerID != "" {
		return svc.ContainerID
	}
	return ContainerNameForService(svc)
}

// BackupDatabase streams a gzip-compressed logical dump of a managed database service to dst.
func (e *Executor) BackupDatabase(ctx context.Context, svc *store.Service, dst io.Writer) error {
	if svc == nil || svc.Type != "database" {
		return fmt.Errorf("database backup requires a managed database service")
	}
	containerRef := e.resolveDatabaseContainerRef(ctx, svc)
	dumpArgs, err := buildDatabaseDumpArgs(containerRef, svc)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(dst)
	cmd := exec.CommandContext(ctx, "docker", dumpArgs...)
	cmd.Stdout = gz
	var stderr strings.Builder
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	closeErr := gz.Close()
	if runErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = runErr.Error()
		}
		return fmt.Errorf("backup dump failed: %s", msg)
	}
	return closeErr
}

// RestoreDatabase decompresses a gzip logical dump file and streams it into the managed database container.
func (e *Executor) RestoreDatabase(ctx context.Context, svc *store.Service, archivePath string) error {
	if svc == nil || svc.Type != "database" {
		return fmt.Errorf("database restore requires a managed database service")
	}
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("backup file missing: %w", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	containerRef := e.resolveDatabaseContainerRef(ctx, svc)
	restoreArgs, err := buildDatabaseRestoreArgs(containerRef, svc)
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
