package queue

import (
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

func TestResolveEnvVarsSharedAndCrossServiceRefs(t *testing.T) {
	pg := store.Service{
		ID:         "svc_pg_12345678",
		Name:       "main-postgres",
		Type:       "database",
		DBEngine:   "postgres",
		DBName:     "appdb",
		DBUser:     "admin",
		DBPassword: "p@ss",
	}
	redis := store.Service{
		ID:         "svc_rd_87654321",
		Name:       "cache",
		Type:       "database",
		DBEngine:   "redis",
		DBPassword: "rdpw",
	}
	apiSvc := store.Service{
		ID:      "svc_api_11223344",
		Name:    "backend",
		Type:    "app",
		Ports:   []store.PortMapping{{ContainerPort: 8080}},
		EnvVars: "INTERNAL_SECRET=xyz999",
	}

	sharedEnv := strings.Join([]string{
		"APP_ENV=staging",
		"LOG_LEVEL=debug",
		"REDIS_URL=${{cache.DATABASE_URL}}",
	}, "\n")

	serviceEnv := strings.Join([]string{
		"LOG_LEVEL=warn",
		"DATABASE_URL=${{main-postgres.DATABASE_URL}}",
		"DB_HOST=${{main-postgres.HOST}}",
		"API_PORT=${{backend.PORT}}",
		"API_KEY=${{backend.INTERNAL_SECRET}}",
		"FROM_SHARED=${{shared.APP_ENV}}",
		"UNKNOWN=${{nope.FOO}}",
	}, "\n")

	merged, refs := ResolveEnvVars(sharedEnv, serviceEnv, []store.Service{pg, redis, apiSvc})
	got := parseEnvMap(merged)

	if got["APP_ENV"] != "staging" {
		t.Fatalf("expected shared APP_ENV=staging, got %q", got["APP_ENV"])
	}
	if got["LOG_LEVEL"] != "warn" {
		t.Fatalf("expected service override LOG_LEVEL=warn, got %q", got["LOG_LEVEL"])
	}
	pgHost := docker.ContainerNameForService(&pg)
	if got["DB_HOST"] != pgHost {
		t.Fatalf("expected DB_HOST=%q, got %q", pgHost, got["DB_HOST"])
	}
	if !strings.HasPrefix(got["DATABASE_URL"], "postgres://admin:p%40ss@"+pgHost+":5432/appdb") {
		t.Fatalf("unexpected DATABASE_URL: %q", got["DATABASE_URL"])
	}
	rdHost := docker.ContainerNameForService(&redis)
	if got["REDIS_URL"] != "redis://:rdpw@"+rdHost+":6379/0" {
		t.Fatalf("unexpected REDIS_URL: %q", got["REDIS_URL"])
	}
	if got["API_PORT"] != "8080" || got["API_KEY"] != "xyz999" || got["FROM_SHARED"] != "staging" {
		t.Fatalf("unexpected cross-service values: %#v", got)
	}
	if got["UNKNOWN"] != "${{nope.FOO}}" {
		t.Fatalf("unknown ref should pass through unchanged, got %q", got["UNKNOWN"])
	}
	if len(refs) < 5 {
		t.Fatalf("expected resolved refs recorded, got %#v", refs)
	}
}
