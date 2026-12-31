package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/store"
)

func TestPlatformArchiveCompletenessAndOfflineSQLite(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	key := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	cipher, err := crypto.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open("", dir, cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hash, err := crypto.HashPassword("fixture-password")
	if err != nil {
		t.Fatal(err)
	}
	user := &store.User{Name: "restore-test", Email: "restore@example.invalid", PasswordHash: hash, GlobalRole: "owner"}
	if err = st.CreateUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	project := &store.Project{Name: "fixture", Slug: "fixture", CreatedBy: user.ID}
	env, err := st.CreateProject(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.EnsureLocalNode(ctx, "fixture-node", "fixture", store.NodeSystemInfo{}, true)
	if err != nil {
		t.Fatal(err)
	}
	service := &store.Service{ID: store.NewID(), ProjectID: project.ID, EnvironmentID: env.ID, NodeID: node.ID, Name: "fixture-service", Type: "app", SourceType: "image", Image: "nginx:alpine", Replicas: 1}
	if err = st.CreateService(ctx, service); err != nil {
		t.Fatal(err)
	}
	domain := &store.Domain{ServiceID: service.ID, NodeID: node.ID, Host: "fixture.example.invalid", TargetPort: 80}
	if err = st.CreateDomain(ctx, domain); err != nil {
		t.Fatal(err)
	}
	secret := &store.ConfigMap{Scope: "environment", ProjectID: project.ID, EnvironmentID: env.ID, Name: "fixture-secret", Kind: "secret", Data: map[string]string{"marker": "restore-secret-marker"}}
	if err = st.CreateConfigMap(ctx, secret, "fixture"); err != nil {
		t.Fatal(err)
	}
	svc := NewService(st, nil, dir, slog.New(slog.NewTextHandler(io.Discard, nil)))
	missing := filepath.Join(dir, "missing.tar.gz")
	if _, err = svc.CreatePlatformArchive(ctx, missing, "test", "", false); err == nil {
		t.Fatal("full backup silently succeeded without active key")
	}
	if _, err = os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal("failed archive remained")
	}
	svc.SetPlatformSecretKey(key)
	archive := filepath.Join(dir, "full.tar.gz")
	if _, err = svc.CreatePlatformArchive(ctx, archive, "test", "", false); err != nil {
		t.Fatal(err)
	}
	m, err := InspectPlatformArchive(archive)
	if err != nil || m.Mode != "full" || m.Files["tinypass.db"] == 0 || m.Files[".secret_key"] == 0 {
		t.Fatalf("manifest: %+v, %v", m, err)
	}
	target := filepath.Join(dir, "new-control-plane")
	if err = RunOfflinePlatformRestore(ctx, []string{archive, target}); err != nil {
		t.Fatal(err)
	}
	recoveredKey, err := os.ReadFile(filepath.Join(target, ".secret_key"))
	if err != nil {
		t.Fatal(err)
	}
	recoveredCipher, err := crypto.NewCipher(strings.TrimSpace(string(recoveredKey)))
	if err != nil {
		t.Fatal(err)
	}
	reopen, err := store.Open("", target, recoveredCipher)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := reopen.GetUserByEmail(ctx, user.Email); err != nil || !crypto.VerifyPassword("fixture-password", got.PasswordHash) {
		t.Fatal("recovered login credential mismatch", err)
	}
	if got, err := reopen.GetProjectByID(ctx, project.ID); err != nil || got.Name != project.Name {
		t.Fatal("recovered project mismatch", err)
	}
	if got, err := reopen.GetConfigMapByID(ctx, secret.ID); err != nil || got.Data["marker"] != "restore-secret-marker" {
		t.Fatal("recovered key decrypt mismatch", err)
	}
	if got, err := reopen.GetServiceByID(ctx, service.ID); err != nil || len(got.Domains) != 1 || got.Domains[0].Host != domain.Host {
		t.Fatal("recovered routing record mismatch", err)
	}
	reopen.Close()
	if err = RunOfflinePlatformRestore(ctx, []string{archive, target}); err == nil {
		t.Fatal("restore overwrote an existing data directory")
	}
	files := filepath.Join(dir, "files.tar.gz")
	if _, err = svc.CreatePlatformFilesArchive(ctx, files, "test", false); err != nil {
		t.Fatal(err)
	}
	m, err = InspectPlatformArchive(files)
	if err != nil || m.Mode != "files_only" || m.HasDatabase || m.HasSecretKey {
		t.Fatalf("manifest: %+v, %v", m, err)
	}
	if err = RunOfflinePlatformRestore(ctx, []string{files, filepath.Join(dir, "invalid-target")}); err == nil {
		t.Fatal("file-only archive accepted as full restore")
	}
}

func TestManifestRejectIncompleteAndTrickyArchive(t *testing.T) {
	for _, name := range []string{"tinypass-pg.sql", "stacks/../tinypass-pg.sql", "/tinypass-pg.sql"} {
		t.Run(name, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "bad.tar.gz")
			f, err := os.Create(dst)
			if err != nil {
				t.Fatal(err)
			}
			gz := gzip.NewWriter(f)
			tw := tar.NewWriter(gz)
			m := PlatformManifest{Mode: "full", DBDialect: "postgres", HasDatabase: true, HasSecretKey: true, Files: map[string]int64{"tinypass-pg.sql": 3, ".secret_key": 64}}
			b, _ := json.Marshal(m)
			if err = addBytesToTar(tw, b, "manifest.json"); err != nil {
				t.Fatal(err)
			}
			if err = addBytesToTar(tw, []byte("sql"), name); err != nil {
				t.Fatal(err)
			}
			if err = tw.Close(); err != nil {
				t.Fatal(err)
			}
			if err = gz.Close(); err != nil {
				t.Fatal(err)
			}
			f.Close()
			if _, err = InspectPlatformArchive(dst); err == nil {
				t.Fatal("invalid archive passed")
			}
		})
	}
}
