package backup

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/store"
)

type recoverySpy struct {
	targetID string
	sourceDB string
}

func (*recoverySpy) BackupServiceVolumes(context.Context, *store.Service, string, io.Writer) error {
	return nil
}
func (*recoverySpy) RestoreServiceVolumes(context.Context, *store.Service, string, string) error {
	return nil
}
func (r *recoverySpy) RestoreDatabaseToEmpty(_ context.Context, target *store.Service, _ string, sourceDB string) error {
	r.targetID = target.ID
	r.sourceDB = sourceDB
	return nil
}

func TestRestoreSeparateDatabaseGuards(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cipher, err := crypto.NewCipher("fixture-test-key-32-characters++")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open("", dir, cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	owner := &store.User{Email: "backup@example.invalid", Name: "fixture", PasswordHash: "fixture", GlobalRole: "owner"}
	if err = st.CreateUser(ctx, owner); err != nil {
		t.Fatal(err)
	}
	project := &store.Project{Name: "fixture", Slug: "fixture", CreatedBy: owner.ID}
	env, err := st.CreateProject(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.EnsureLocalNode(ctx, "fixture-node", "fixture", store.NodeSystemInfo{}, true)
	if err != nil {
		t.Fatal(err)
	}
	makeDB := func(name, engine, volume string) *store.Service {
		t.Helper()
		svc := &store.Service{ID: store.NewID(), Name: name, ProjectID: project.ID, EnvironmentID: env.ID, NodeID: node.ID, Type: "database", SourceType: "image", DBEngine: engine, DBName: name, Image: engine + ":latest", Replicas: 1, Status: "running", Volumes: []store.VolumeMount{{Type: "volume", Source: volume, Target: "/data"}}}
		if err := st.CreateService(ctx, svc); err != nil {
			t.Fatal(err)
		}
		// Creation normalizes state in some versions; simulate a running task record.
		if err := st.UpdateServiceRuntime(ctx, svc.ID, "running", "fixture-container", ""); err != nil {
			t.Fatal(err)
		}
		return svc
	}
	source := makeDB("source", "postgres", "source-volume")
	shared := makeDB("same-volume", "postgres", "source-volume")
	mismatch := makeDB("wrong-engine", "mysql", "other-volume")
	target := makeDB("target", "postgres", "target-volume")
	filename := filepath.Join(dir, "fixture.gz")
	if err = os.WriteFile(filename, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	rec := &store.BackupRecord{ServiceID: source.ID, Filename: "fixture.gz", LocalPath: filename, Status: "success"}
	if err = st.CreateBackupRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}
	svc := NewService(st, nil, dir, slog.New(slog.NewTextHandler(io.Discard, nil)))
	runner := &recoverySpy{}
	svc.SetVolumeRunner(runner, "")
	for _, id := range []string{source.ID, shared.ID, mismatch.ID} {
		if err = svc.RestoreBackupTo(ctx, rec.ID, id); err == nil {
			t.Fatal("unsafe restore target accepted", id)
		}
		if runner.targetID != "" {
			t.Fatal("runner called for invalid target")
		}
	}
	if err = svc.RestoreBackupTo(ctx, rec.ID, target.ID); err != nil {
		t.Fatal(err)
	}
	if runner.targetID != target.ID {
		t.Fatal("wrong restore target", runner.targetID)
	}
	mongoSource := makeDB("mongo-source", "mongo", "mongo-source-volume")
	mongoTarget := makeDB("mongo-target", "mongo", "mongo-target-volume")
	badMongoTarget := makeDB("admin", "mongo", "mongo-bad-volume")
	mongoRecord := &store.BackupRecord{ServiceID: mongoSource.ID, Filename: "fixture.gz", LocalPath: filename, Status: "success"}
	if err = st.CreateBackupRecord(ctx, mongoRecord); err != nil {
		t.Fatal(err)
	}
	runner.targetID = ""
	if err = svc.RestoreBackupTo(ctx, mongoRecord.ID, badMongoTarget.ID); err == nil || runner.targetID != "" {
		t.Fatal("system namespace accepted")
	}
	if err = svc.RestoreBackupTo(ctx, mongoRecord.ID, mongoTarget.ID); err != nil {
		t.Fatal(err)
	}
	if runner.targetID != mongoTarget.ID || runner.sourceDB != mongoSource.DBName {
		t.Fatal("source namespace not forwarded to distinct target")
	}

}
