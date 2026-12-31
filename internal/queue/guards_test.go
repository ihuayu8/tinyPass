package queue

import (
	"context"
	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/store"
	"log/slog"
	"strings"
	"testing"
)

func guardFixture(t *testing.T) (*store.Store, *store.Project, *store.Environment, *store.Node) {
	t.Helper()
	ctx := context.Background()
	c, e := crypto.NewCipher("0123456789abcdef0123456789abcdef")
	if e != nil {
		t.Fatal(e)
	}
	st, e := store.Open("", t.TempDir(), c)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { st.Close() })
	n, e := st.EnsureLocalNode(ctx, "node", "test", store.NodeSystemInfo{}, true)
	if e != nil {
		t.Fatal(e)
	}
	p := &store.Project{ID: store.NewID(), Name: "test", Slug: "test"}
	en, e := st.CreateProject(ctx, p)
	if e != nil {
		t.Fatal(e)
	}
	return st, p, en, n
}
func guardSvc(t *testing.T, st *store.Store, p *store.Project, en *store.Environment, n *store.Node, name string) *store.Service {
	t.Helper()
	sv := &store.Service{ID: store.NewID(), ProjectID: p.ID, EnvironmentID: en.ID, NodeID: n.ID, Name: name, Type: "app", SourceType: "image", Image: "nginx:alpine", Status: "idle"}
	if e := st.CreateService(context.Background(), sv); e != nil {
		t.Fatal(e)
	}
	return sv
}
func TestSameServiceQueueDedupAndFull(t *testing.T) {
	st, p, en, n := guardFixture(t)
	ctx := context.Background()
	m := NewManager(st, nil, t.TempDir(), 1, slog.Default())
	m.ch = make(chan job, 1)
	sv := guardSvc(t, st, p, en, n, "one")
	another := guardSvc(t, st, p, en, n, "two")
	first, e := m.Enqueue(ctx, sv, "webhook", "test")
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 64; i++ {
		same, e := m.Enqueue(ctx, sv, "webhook", "test")
		if e != nil || same.ID != first.ID {
			t.Fatal("automatic events did not coalesce")
		}
	}
	if len(m.ch) != 1 {
		t.Fatal("duplicate queue")
	}
	if _, e = m.Enqueue(ctx, sv, "manual", "test"); e == nil {
		t.Fatal("manual duplicate accepted")
	}
	if _, e = m.Enqueue(ctx, another, "manual", "test"); e == nil {
		t.Fatal("full queue accepted")
	}
	fresh, _ := st.GetServiceByID(ctx, another.ID)
	if fresh.Status != "idle" || fresh.CurrentDeploymentID != "" {
		t.Fatal("rejected admission changed state")
	}
}
func TestIsolationBlocksCrossEnvAndCleanupRetainsRecord(t *testing.T) {
	st, p, en, n := guardFixture(t)
	ctx := context.Background()
	prod := guardSvc(t, st, p, en, n, "db")
	other := &store.Environment{ProjectID: p.ID, Name: "test"}
	if e := st.CreateEnvironment(ctx, other); e != nil {
		t.Fatal(e)
	}
	app := guardSvc(t, st, p, other, n, "app")
	app.EnvVars = "HOST=${{db.HOST}}"
	m := NewManager(st, nil, t.TempDir(), 1, slog.Default())
	if _, _, _, e := m.prepareServiceForDeploy(ctx, app, nil); e == nil || !strings.Contains(e.Error(), "HOST") {
		t.Fatalf("expected missing env reference; got %v", e)
	}
	if e := m.CleanupService(ctx, prod, false); e == nil {
		t.Fatal("offline deletion accepted")
	}
	fresh, e := st.GetServiceByID(ctx, prod.ID)
	if e != nil || fresh.Status != "pending_cleanup" {
		t.Fatalf("pending cleanup not retained: %v", e)
	}
}
func TestEncryptedReleaseSnapshot(t *testing.T) {
	st, p, en, n := guardFixture(t)
	ctx := context.Background()
	sv := guardSvc(t, st, p, en, n, "one")
	sv.EnvVars = "SECRET=example"
	dep := &store.Deployment{ID: store.NewID(), ServiceID: sv.ID, NodeID: sv.NodeID}
	if e := st.CreateDeployment(ctx, dep); e != nil {
		t.Fatal(e)
	}
	m := NewManager(st, nil, t.TempDir(), 1, slog.Default())
	if e := m.saveReleaseSnapshot(ctx, dep.ID, sv, nil, map[string]int{"a": 3}, "repo@sha256:deadbeef", "commit"); e != nil {
		t.Fatal(e)
	}
	v, e := m.loadReleaseSnapshot(ctx, dep.ID, sv)
	if e != nil || v.Service.EnvVars != sv.EnvVars || v.RefVersions["a"] != 3 {
		t.Fatalf("snapshot roundtrip: %v", e)
	}
	preview, e := m.PreviewRollback(ctx, sv, dep.ID)
	if e != nil || !preview["immutable_digest"].(bool) {
		t.Fatalf("preview: %v", e)
	}
}

func TestDurableQueueRestartAndCancel(t *testing.T) {
	st, p, en, n := guardFixture(t)
	ctx := context.Background()
	sv := guardSvc(t, st, p, en, n, "queued")
	if e := st.RestoreServiceRuntime(ctx, sv.ID, "running", "old-container", "old-deployment"); e != nil {
		t.Fatal(e)
	}
	m := NewManager(st, nil, t.TempDir(), 1, slog.Default())
	dep, e := m.Enqueue(ctx, sv, "manual", "test")
	if e != nil {
		t.Fatal(e)
	}
	d, e := st.GetDeploymentJob(ctx, dep.ID)
	if e != nil || d.PriorStatus != "running" || d.PriorContainer != "old-container" || d.PriorDeployment != "old-deployment" {
		t.Fatalf("durable metadata: %+v %v", d, e)
	}
	if e = st.RecoverInterruptedDeployments(ctx); e != nil {
		t.Fatal(e)
	}
	actual, e := st.GetDeploymentByID(ctx, dep.ID)
	if e != nil || actual.Status != "queued" {
		t.Fatalf("unstarted job lost: %+v %v", actual, e)
	}
	fresh, e := st.GetServiceByID(ctx, sv.ID)
	if e != nil || fresh.Status != "reconciling" {
		t.Fatalf("service not reconciling: %+v %v", fresh, e)
	}
	next := NewManager(st, nil, t.TempDir(), 1, slog.Default())
	if e = next.Cancel(ctx, dep.ID); e != nil {
		t.Fatal(e)
	}
	fresh, e = st.GetServiceByID(ctx, sv.ID)
	if e != nil || fresh.Status != "running" || fresh.ContainerID != "old-container" || fresh.CurrentDeploymentID != "old-deployment" {
		t.Fatalf("prior runtime lost: %+v %v", fresh, e)
	}
}
func TestExplicitCrossEnvironmentAllowlist(t *testing.T) {
	st, p, en, n := guardFixture(t)
	ctx := context.Background()
	src := guardSvc(t, st, p, en, n, "db")
	env := &store.Environment{ProjectID: p.ID, Name: "stage"}
	if e := st.CreateEnvironment(ctx, env); e != nil {
		t.Fatal(e)
	}
	sv := guardSvc(t, st, p, env, n, "app")
	sv.EnvVars = "HOST=${{cross." + src.ID + ".HOST}}"
	m := NewManager(st, nil, t.TempDir(), 1, slog.Default())
	if _, _, _, e := m.prepareServiceForDeploy(ctx, sv, nil); e == nil {
		t.Fatal("implicit cross environment lookup accepted")
	}
	if e := st.ReplaceEnvironmentServiceShares(ctx, env, []string{src.ID}); e != nil {
		t.Fatal(e)
	}
	resolved, _, _, e := m.prepareServiceForDeploy(ctx, sv, nil)
	if e != nil || strings.Contains(resolved.EnvVars, "${{") {
		t.Fatalf("explicit shared host not resolved: %v", e)
	}
	sv.EnvVars = "HOST=${{db.HOST}}"
	if _, _, _, e = m.prepareServiceForDeploy(ctx, sv, nil); e == nil {
		t.Fatal("short name selected cross environment")
	}
	if e = st.ReplaceEnvironmentServiceShares(ctx, env, nil); e != nil {
		t.Fatal(e)
	}
	sv.EnvVars = "HOST=${{cross." + src.ID + ".HOST}}"
	if _, _, _, e = m.prepareServiceForDeploy(ctx, sv, nil); e == nil {
		t.Fatal("revoked share remained available")
	}
}

func TestStructuredDeploymentPhasePersistence(t *testing.T) {
	st, p, en, n := guardFixture(t)
	ctx := context.Background()
	sv := guardSvc(t, st, p, en, n, "phase")
	m := NewManager(st, nil, t.TempDir(), 1, slog.Default())
	dep, e := m.Enqueue(ctx, sv, "manual", "test")
	if e != nil {
		t.Fatal(e)
	}
	if e = st.UpdateDeployment(ctx, dep.ID, "building", "", "", "", 0); e != nil {
		t.Fatal(e)
	}
	for _, phase := range []string{"prepare", "build", "deploy", "healthcheck", "route"} {
		if e = st.SetDeploymentPhase(ctx, dep.ID, phase); e != nil {
			t.Fatal(e)
		}
		got, e := st.GetDeploymentByID(ctx, dep.ID)
		if e != nil || got.Phase != phase {
			t.Fatalf("phase %s lost: %+v %v", phase, got, e)
		}
	}
	if e = st.SetDeploymentPhase(ctx, dep.ID, "forged stdout"); e == nil {
		t.Fatal("unrecognized phase accepted")
	}
	if e = st.UpdateDeployment(ctx, dep.ID, "success", "", "", "", 1); e != nil {
		t.Fatal(e)
	}
	_ = st.SetDeploymentPhase(ctx, dep.ID, "build")
	got, e := st.GetDeploymentByID(ctx, dep.ID)
	if e != nil || got.Phase != "completed" {
		t.Fatalf("terminal phase overwritten: %+v %v", got, e)
	}
}
