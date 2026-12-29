package backup

import (
	"fmt"
	"strings"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/store"
)

// ApplyDatabasePreset populates official lightweight images, secure passwords,
// environment variables, persistent volumes, and optional external port mapping for a managed DB service.
func ApplyDatabasePreset(svc *store.Service, exposePort int) error {
	engine := strings.ToLower(strings.TrimSpace(svc.DBEngine))
	if engine == "" {
		return fmt.Errorf("db_engine is required (postgres, mysql, mariadb, redis, mongo)")
	}
	if svc.ID == "" {
		svc.ID = store.NewID()
	}
	if svc.DBPassword == "" {
		pw, err := crypto.RandomToken(12)
		if err != nil {
			return err
		}
		svc.DBPassword = pw
	}
	if svc.DBName == "" {
		svc.DBName = "appdb"
	}
	if svc.DBUser == "" {
		svc.DBUser = "tinypass"
	}

	svc.Type = "database"
	svc.SourceType = "image"
	svc.ZeroDowntime = false // stateful databases must not mount the same volume from two containers simultaneously

	volName := "tinypass-db-" + strings.ToLower(svc.ID[len(svc.ID)-8:])
	var defaultPort int

	switch engine {
	case "postgres":
		if svc.Image == "" {
			svc.Image = "postgres:16-alpine"
		}
		defaultPort = 5432
		svc.EnvVars = fmt.Sprintf("POSTGRES_USER=%s\nPOSTGRES_PASSWORD=%s\nPOSTGRES_DB=%s", svc.DBUser, svc.DBPassword, svc.DBName)
		svc.Volumes = []store.VolumeMount{{Type: "volume", Source: volName, Target: "/var/lib/postgresql/data"}}
	case "mysql":
		if svc.Image == "" {
			svc.Image = "mysql:8.4"
		}
		defaultPort = 3306
		svc.EnvVars = fmt.Sprintf("MYSQL_ROOT_PASSWORD=%s\nMYSQL_DATABASE=%s\nMYSQL_USER=%s\nMYSQL_PASSWORD=%s", svc.DBPassword, svc.DBName, svc.DBUser, svc.DBPassword)
		svc.Volumes = []store.VolumeMount{{Type: "volume", Source: volName, Target: "/var/lib/mysql"}}
	case "mariadb":
		if svc.Image == "" {
			svc.Image = "mariadb:11"
		}
		defaultPort = 3306
		svc.EnvVars = fmt.Sprintf("MARIADB_ROOT_PASSWORD=%s\nMARIADB_DATABASE=%s\nMARIADB_USER=%s\nMARIADB_PASSWORD=%s", svc.DBPassword, svc.DBName, svc.DBUser, svc.DBPassword)
		svc.Volumes = []store.VolumeMount{{Type: "volume", Source: volName, Target: "/var/lib/mysql"}}
	case "redis":
		if svc.Image == "" {
			svc.Image = "redis:7-alpine"
		}
		defaultPort = 6379
		svc.DBUser = "default"
		svc.EnvVars = fmt.Sprintf("REDIS_PASSWORD=%s", svc.DBPassword)
		svc.Volumes = []store.VolumeMount{{Type: "volume", Source: volName, Target: "/data"}}
	case "mongo":
		if svc.Image == "" {
			svc.Image = "mongo:7"
		}
		defaultPort = 27017
		svc.EnvVars = fmt.Sprintf("MONGO_INITDB_ROOT_USERNAME=%s\nMONGO_INITDB_ROOT_PASSWORD=%s", svc.DBUser, svc.DBPassword)
		svc.Volumes = []store.VolumeMount{{Type: "volume", Source: volName, Target: "/data/db"}}
	default:
		return fmt.Errorf("unsupported database engine %q", engine)
	}

	if exposePort > 0 {
		svc.Ports = []store.PortMapping{{HostPort: exposePort, ContainerPort: defaultPort, Protocol: "tcp"}}
	}
	return nil
}
