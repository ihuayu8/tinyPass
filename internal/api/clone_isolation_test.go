package api

import (
	"github.com/tinypass/tinypass/internal/store"
	"strings"
	"testing"
)

func TestCloneIsolation(t *testing.T) {
	src := store.Service{ID: store.NewID(), Type: "database", DBEngine: "postgres", DBPassword: "original-secret", DBName: "db", DBUser: "user", EnvVars: "POSTGRES_PASSWORD=original-secret", Volumes: []store.VolumeMount{{Type: "volume", Source: "prod-vol", Target: "/var/lib/postgresql/data"}}, Ports: []store.PortMapping{{HostPort: 5432, ContainerPort: 5432}}, AutoDeploy: true, WebhookSecret: "webhook-secret", GitToken: "git-secret"}
	cl, err := isolateServiceClone(src)
	if err != nil {
		t.Fatal(err)
	}
	if src.Volumes[0].Source != "prod-vol" || cl.Volumes[0].Source == "prod-vol" || cl.Ports[0].HostPort != 0 || src.Ports[0].HostPort != 5432 || cl.DBPassword == src.DBPassword || strings.Contains(cl.EnvVars, src.DBPassword) || cl.AutoDeploy || cl.WebhookSecret != "" || cl.GitToken != "" {
		t.Fatal("unsafe clone")
	}
	if got := isolatedEnv("PASSWORD=abc\nDB_HOST=${{db.HOST}}"); got != "PASSWORD="+store.RequiredCloneValue+"\nDB_HOST=${{db.HOST}}" {
		t.Fatal(got)
	}
}
