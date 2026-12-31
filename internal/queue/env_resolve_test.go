package queue

import (
	"context"
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/crypto"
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

func TestResolveEnvVarsWithConfigMapsAndScopePrecedence(t *testing.T) {
	// Ordered global -> project -> environment so environment wins for same name
	cms := []store.ConfigMap{
		{
			Name:  "app-cfg",
			Kind:  "config",
			Scope: "global",
			Data: map[string]string{
				"LOG_LEVEL":  "global-info",
				"nginx.conf": "worker_processes 2;",
			},
		},
		{
			Name:  "app-cfg",
			Kind:  "config",
			Scope: "environment",
			Data: map[string]string{
				"LOG_LEVEL":  "env-debug",
				"nginx.conf": "worker_processes 4;",
			},
		},
		{
			Name:  "prod-secrets",
			Kind:  "secret",
			Scope: "project",
			Data: map[string]string{
				"JWT_KEY": "super-secret-jwt",
			},
		},
	}

	sharedEnv := "A=shared\nB=shared\nC=shared"
	envFromEnv := "B=from_cm\nC=from_cm\nCM_ONLY=hello"
	serviceEnv := strings.Join([]string{
		"C=from_service",
		"EFF_LOG=${{cm.app-cfg.LOG_LEVEL}}",
		"NGINX_LINE=${{cm.app-cfg.nginx.conf}}",
		"JWT=${{secret.prod-secrets.JWT_KEY}}",
	}, "\n")

	merged, refs := ResolveEnvVarsWithConfigMaps(sharedEnv, envFromEnv, serviceEnv, nil, cms)
	got := parseEnvMap(merged)

	if got["A"] != "shared" || got["B"] != "from_cm" || got["C"] != "from_service" || got["CM_ONLY"] != "hello" {
		t.Fatalf("precedence serviceEnv > envFrom > sharedEnv failed: %#v", got)
	}
	if got["EFF_LOG"] != "env-debug" {
		t.Fatalf("expected environment scope to override global, got %q", got["EFF_LOG"])
	}
	if got["NGINX_LINE"] != "worker_processes 4;" {
		t.Fatalf("expected dotted key nginx.conf to resolve, got %q", got["NGINX_LINE"])
	}
	if got["JWT"] != "super-secret-jwt" {
		t.Fatalf("expected secret expression to resolve, got %q", got["JWT"])
	}
	if len(refs) != 3 {
		t.Fatalf("expected 3 resolved refs, got %#v", refs)
	}
}

func TestPrepareServiceForDeployWithConfigMaps(t *testing.T) {
	ctx := context.Background()
	cipher, err := crypto.NewCipher("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	st, err := store.Open("", t.TempDir(), cipher)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	localNode, err := st.EnsureLocalNode(ctx, "local", "0.5.0", store.NodeSystemInfo{}, true)
	if err != nil {
		t.Fatal(err)
	}
	proj := &store.Project{ID: "proj-1", Name: "Demo", Slug: "demo"}
	env, err := st.CreateProject(ctx, proj)
	if err != nil {
		t.Fatal(err)
	}
	svc := &store.Service{
		ID:            "svc-1",
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		NodeID:        localNode.ID,
		Name:          "api",
		Type:          "app",
		SourceType:    "image",
		Image:         "nginx:alpine",
		EnvVars:       "DIRECT_SECRET=${{secret.api-secret.TOKEN}}\nOVERRIDE=svc_wins",
	}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatal(err)
	}

	// ConfigMap with v1 then updated to v2
	cmFile := &store.ConfigMap{
		Scope:     "project",
		ProjectID: proj.ID,
		Name:      "nginx-bundle",
		Kind:      "config",
		Data:      map[string]string{"nginx.conf": "v1-nginx", "mime.types": "v1-mime"},
		CreatedBy: "admin@test",
	}
	if err := st.CreateConfigMap(ctx, cmFile, "v1"); err != nil {
		t.Fatal(err)
	}
	cmFile.Data = map[string]string{"nginx.conf": "v2-nginx", "mime.types": "v2-mime"}
	if err := st.UpdateConfigMap(ctx, cmFile, true, "v2", "admin@test"); err != nil {
		t.Fatal(err)
	}

	// Secret bound via envFrom + referenced by expression
	cmSecret := &store.ConfigMap{
		Scope:         "environment",
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		Name:          "api-secret",
		Kind:          "secret",
		Data:          map[string]string{"TOKEN": "tok-999", "OVERRIDE": "cm_loses"},
		CreatedBy:     "admin@test",
	}
	if err := st.CreateConfigMap(ctx, cmSecret, "init"); err != nil {
		t.Fatal(err)
	}

	if err := st.ReplaceServiceConfigRefs(ctx, svc.ID, []store.ServiceConfigRef{
		{
			ConfigMapID:   cmFile.ID,
			MountType:     "file",
			SubKey:        "nginx.conf",
			MountPath:     "/etc/nginx/nginx.conf",
			FileMode:      "0644",
			PinnedVersion: 1, // pinned to v1!
		},
		{
			ConfigMapID: cmFile.ID,
			MountType:   "file",
			MountPath:   "/etc/nginx/all", // whole directory at latest v2
			FileMode:    "0644",
		},
		{
			ConfigMapID: cmSecret.ID,
			MountType:   "env_from",
			EnvPrefix:   "SEC_",
		},
	}); err != nil {
		t.Fatal(err)
	}

	mgr := &Manager{store: st}
	deploySvc, mounts, applied, err := mgr.prepareServiceForDeploy(ctx, svc, nil)
	if err != nil {
		t.Fatalf("prepareServiceForDeploy failed: %v", err)
	}
	if len(mounts) != 3 {
		t.Fatalf("expected 3 resolved file mounts (1 pinned sub_key + 2 dir keys), got %+v", mounts)
	}
	if mounts[0].TargetPath != "/etc/nginx/nginx.conf" || mounts[0].Content != "v1-nginx" || mounts[0].Version != 1 {
		t.Fatalf("expected pinned v1 sub_key mount, got %+v", mounts[0])
	}
	if mounts[1].TargetPath != "/etc/nginx/all/mime.types" || mounts[1].Content != "v2-mime" || mounts[1].Version != 2 {
		t.Fatalf("expected v2 directory mount mime.types, got %+v", mounts[1])
	}
	if mounts[2].TargetPath != "/etc/nginx/all/nginx.conf" || mounts[2].Content != "v2-nginx" {
		t.Fatalf("expected v2 directory mount nginx.conf, got %+v", mounts[2])
	}

	envMap := parseEnvMap(deploySvc.EnvVars)
	if envMap["SEC_TOKEN"] != "tok-999" || envMap["DIRECT_SECRET"] != "tok-999" || envMap["OVERRIDE"] != "svc_wins" {
		t.Fatalf("unexpected resolved env vars: %#v", envMap)
	}
	if len(applied) != 3 {
		t.Fatalf("expected 3 applied version entries, got %#v", applied)
	}
}
