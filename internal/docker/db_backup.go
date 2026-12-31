package docker

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/tinypass/tinypass/internal/store"
)

// ValidMongoDatabaseName restricts namespace patterns to application database names.
func ValidMongoDatabaseName(name string) bool {
	if len(name) == 0 || len(name) > 63 || strings.HasPrefix(name, "-") {
		return false
	}
	switch strings.ToLower(name) {
	case "admin", "local", "config":
		return false
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
			return false
		}
	}
	return true
}
func buildMongoRestoreArgs(containerRef string, svc *store.Service, sourceDB string, drop bool) ([]string, error) {
	if !ValidMongoDatabaseName(sourceDB) || !ValidMongoDatabaseName(svc.DBName) {
		return nil, fmt.Errorf("invalid MongoDB application database name for namespace-restricted restore")
	}
	args := []string{"exec", "-i", containerRef, "mongorestore", "--username", svc.DBUser, "--password", svc.DBPassword, "--authenticationDatabase", "admin", "--archive", "--stopOnError", "--nsInclude=" + sourceDB + ".*", "--nsExclude=" + sourceDB + ".system.users", "--nsExclude=" + sourceDB + ".system.roles"}
	if sourceDB != svc.DBName {
		args = append(args, "--nsFrom="+sourceDB+".*", "--nsTo="+svc.DBName+".*")
	}
	if drop {
		args = append(args, "--drop")
	}
	return args, nil
}
func mongoCountArgs(cid string, svc *store.Service) ([]string, error) {
	if !ValidMongoDatabaseName(svc.DBName) {
		return nil, fmt.Errorf("invalid MongoDB target application database")
	}
	return []string{"exec", cid, "mongosh", "--quiet", "--norc", "--username", svc.DBUser, "--password", svc.DBPassword, "--authenticationDatabase", "admin", "--eval", fmt.Sprintf("print(db.getSiblingDB(%q).getCollectionNames().length)", svc.DBName)}, nil
}

func buildDatabaseDumpArgs(containerRef string, svc *store.Service) ([]string, error) {
	switch svc.DBEngine {
	case "postgres":
		return []string{"exec", "-e", "PGPASSWORD=" + svc.DBPassword, containerRef, "pg_dump", "--no-owner", "--no-acl", "-U", svc.DBUser, "-d", svc.DBName}, nil
	case "mysql":
		return []string{"exec", "-e", "MYSQL_PWD=" + svc.DBPassword, containerRef, "mysqldump", "-u", "root", svc.DBName}, nil
	case "mariadb":
		return []string{"exec", "-e", "MYSQL_PWD=" + svc.DBPassword, containerRef, "mariadb-dump", "-u", "root", svc.DBName}, nil
	case "mongo":
		if !ValidMongoDatabaseName(svc.DBName) {
			return nil, fmt.Errorf("invalid MongoDB application database name")
		}
		return []string{"exec", containerRef, "mongodump", "--username", svc.DBUser, "--password", svc.DBPassword, "--authenticationDatabase", "admin", "--db", svc.DBName, "--archive"}, nil
	case "redis":
		return []string{"exec", containerRef, "sh", "-c", "redis-cli SAVE >/dev/null && cat /data/dump.rdb"}, nil
	default:
		return nil, fmt.Errorf("dump not supported for engine %q", svc.DBEngine)
	}
}

func buildDatabaseRestoreArgs(containerRef string, svc *store.Service) ([]string, error) {
	switch svc.DBEngine {
	case "postgres":
		return []string{"exec", "-i", "-e", "PGPASSWORD=" + svc.DBPassword, containerRef, "psql", "-v", "ON_ERROR_STOP=1", "--single-transaction", "-U", svc.DBUser, "-d", svc.DBName}, nil
	case "mysql":
		return []string{"exec", "-i", "-e", "MYSQL_PWD=" + svc.DBPassword, containerRef, "mysql", "-u", "root", svc.DBName}, nil
	case "mariadb":
		return []string{"exec", "-i", "-e", "MYSQL_PWD=" + svc.DBPassword, containerRef, "mariadb", "-u", "root", svc.DBName}, nil
	case "mongo":
		return buildMongoRestoreArgs(containerRef, svc, svc.DBName, true)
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
	return e.restoreDatabaseAt(ctx, svc, archivePath, e.resolveDatabaseContainerRef(ctx, svc), svc.DBName, false)
}

// RestoreDatabaseToEmpty is a distinct RPC path so old agents cannot silently omit the preflight.
func (e *Executor) RestoreDatabaseToEmpty(ctx context.Context, svc *store.Service, archivePath, sourceDB string) error {
	if svc == nil || svc.Type != "database" || svc.Replicas != 1 {
		return fmt.Errorf("restore requires a running single-replica managed database")
	}
	if svc.DBEngine == "mongo" && (!ValidMongoDatabaseName(sourceDB) || !ValidMongoDatabaseName(svc.DBName)) {
		return fmt.Errorf("invalid or missing MongoDB source/target namespace")
	}
	tasks, err := e.client.ListSwarmServiceTasks(ctx, ContainerNameForService(svc))
	if err != nil {
		return fmt.Errorf("cannot verify target database task: %w", err)
	}
	var cid string
	for _, task := range tasks {
		if task.DesiredState != "running" || task.State != "running" || task.ContainerID == "" {
			continue
		}
		if cid != "" {
			return fmt.Errorf("restore target has multiple running tasks")
		}
		cid = task.ContainerID
	}
	if cid == "" {
		return fmt.Errorf("no running target database task")
	}
	count := func() (string, error) {
		var args []string
		switch svc.DBEngine {
		case "postgres":
			args = []string{"exec", "-e", "PGPASSWORD=" + svc.DBPassword, cid, "psql", "-X", "-A", "-t", "-v", "ON_ERROR_STOP=1", "-U", svc.DBUser, "-d", svc.DBName, "-c", "SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname NOT IN ('pg_catalog','information_schema') AND n.nspname NOT LIKE 'pg_%'"}
		case "mysql", "mariadb":
			binary := "mysql"
			if svc.DBEngine == "mariadb" {
				binary = "mariadb"
			}
			args = []string{"exec", "-e", "MYSQL_PWD=" + svc.DBPassword, cid, binary, "-N", "-B", "-u", "root", svc.DBName, "-e", "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE()"}
		case "mongo":
			var err error
			args, err = mongoCountArgs(cid, svc)
			if err != nil {
				return "", err
			}
		default:
			return "", fmt.Errorf("empty-instance restore not supported for %q", svc.DBEngine)
		}
		out, err := exec.CommandContext(ctx, "docker", args...).Output()
		if err != nil {
			return "", fmt.Errorf("target database verification failed: %w", err)
		}
		return strings.TrimSpace(string(out)), nil
	}
	before, err := count()
	if err != nil {
		return err
	}
	if before != "0" {
		return fmt.Errorf("target database is not empty")
	}
	if err = e.restoreDatabaseAt(ctx, svc, archivePath, cid, sourceDB, true); err != nil {
		return err
	}
	after, err := count()
	if err != nil {
		return err
	}
	if svc.DBEngine == "mongo" {
		n, err := strconv.Atoi(after)
		if err != nil || n <= 0 {
			return fmt.Errorf("no MongoDB target collections found after scoped restore; check the source archive namespace before cutover")
		}
	}
	return nil
}

func (e *Executor) restoreDatabaseAt(ctx context.Context, svc *store.Service, archivePath, containerRef, sourceDB string, requireEmpty bool) error {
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

	var restoreArgs []string
	if svc.DBEngine == "mongo" {
		restoreArgs, err = buildMongoRestoreArgs(containerRef, svc, sourceDB, !requireEmpty)
	} else {
		restoreArgs, err = buildDatabaseRestoreArgs(containerRef, svc)
	}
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
