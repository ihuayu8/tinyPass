package backup

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/store"
)

type fakeVolumeRunner struct {
	backupCalled  bool
	restoreCalled bool
	restoredPath  string
	payload       []byte
}

func (f *fakeVolumeRunner) BackupServiceVolumes(_ context.Context, _ *store.Service, _ string, dst io.Writer) error {
	f.backupCalled = true
	_, err := dst.Write(f.payload)
	return err
}

func (f *fakeVolumeRunner) RestoreServiceVolumes(_ context.Context, _ *store.Service, _, archivePath string) error {
	f.restoreCalled = true
	f.restoredPath = archivePath
	return nil
}

func TestRunAndRestoreVolumeBackupForRegularAppService(t *testing.T) {
	dataDir := t.TempDir()
	cipher, err := crypto.NewCipher("test-volume-backup-secret")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open("", dataDir, cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	localNode, err := st.EnsureLocalNode(ctx, "local", "0.5.0", store.NodeSystemInfo{}, true)
	if err != nil {
		t.Fatal(err)
	}
	proj := &store.Project{Name: "app-proj", Slug: "app-proj"}
	env, err := st.CreateProject(ctx, proj)
	if err != nil {
		t.Fatal(err)
	}
	svc := &store.Service{
		ProjectID:     proj.ID,
		EnvironmentID: env.ID,
		NodeID:        localNode.ID,
		Name:          "file-server",
		Type:          "app",
		SourceType:    "image",
		Image:         "nginx:alpine",
		Volumes:       []store.VolumeMount{{Type: "volume", Source: "files_data", Target: "/data"}},
	}
	if err := st.CreateService(ctx, svc); err != nil {
		t.Fatal(err)
	}

	runner := &fakeVolumeRunner{payload: []byte("fake-tar-gz-archive-bytes")}
	bkpSvc := NewService(st, nil, dataDir, slog.New(slog.NewTextHandler(io.Discard, nil)))
	bkpSvc.SetVolumeRunner(runner, "huayu8/tinypass:latest")

	rec, err := bkpSvc.RunBackup(ctx, svc, "", "", 5)
	if err != nil {
		t.Fatalf("RunBackup for app service failed: %v", err)
	}
	if !runner.backupCalled {
		t.Fatal("expected volume backup runner to be invoked")
	}
	if !strings.HasSuffix(rec.Filename, ".tar.gz") || !strings.Contains(rec.Filename, "volumes") {
		t.Fatalf("unexpected volume backup filename: %q", rec.Filename)
	}
	if rec.Status != "success" || rec.SizeBytes != int64(len(runner.payload)) {
		t.Fatalf("unexpected backup record: %+v", rec)
	}
	if _, err := os.Stat(rec.LocalPath); err != nil {
		t.Fatalf("expected backup archive on disk at %s: %v", rec.LocalPath, err)
	}

	if err := bkpSvc.RestoreBackup(ctx, rec.ID); err != nil {
		t.Fatalf("RestoreBackup for app service failed: %v", err)
	}
	if !runner.restoreCalled || filepath.Clean(runner.restoredPath) != filepath.Clean(rec.LocalPath) {
		t.Fatalf("expected RestoreServiceVolumes called with %q, got called=%v path=%q", rec.LocalPath, runner.restoreCalled, runner.restoredPath)
	}
}
