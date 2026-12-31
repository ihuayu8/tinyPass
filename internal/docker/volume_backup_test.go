package docker

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/store"
)

func TestResolveServiceBackupVolumes(t *testing.T) {
	exec := NewExecutor(nil, t.TempDir(), "tinypass-net")
	svc := &store.Service{
		ID:   "svc-1",
		Name: "myapp",
		Type: "app",
		Volumes: []store.VolumeMount{
			{Type: "volume", Source: "app_uploads", Target: "/app/uploads"},
			{Type: "bind", Source: "/var/run/docker.sock", Target: "/var/run/docker.sock"},
			{Type: "volume", Source: "app_uploads", Target: "/app/uploads"}, // duplicate
			{Type: "bind", Source: "/etc/localtime", Target: "/etc/localtime", ReadOnly: true},
			{Type: "volume", Source: "app_cache", Target: "/app/cache", ReadOnly: true},
		},
	}
	entries, err := exec.ResolveServiceBackupVolumes(context.Background(), svc)
	if err != nil {
		t.Fatalf("ResolveServiceBackupVolumes failed: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 backupable volumes after skipping system mounts & dupes, got %+v", entries)
	}
	if entries[0].Dir != "vol_0" || entries[0].Source != "app_uploads" || entries[0].Target != "/app/uploads" {
		t.Fatalf("unexpected entry[0]: %+v", entries[0])
	}
	if entries[1].Dir != "vol_1" || entries[1].Source != "app_cache" || !entries[1].ReadOnly {
		t.Fatalf("unexpected entry[1]: %+v", entries[1])
	}
}

func TestReadVolumeBackupManifest(t *testing.T) {
	archivePath := filepath.Join(t.TempDir(), "sample-volumes.tar.gz")
	f, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)

	want := VolumeBackupManifest{
		Version:     1,
		ServiceID:   "svc-123",
		ServiceName: "web-app",
		ServiceType: "app",
		CreatedAt:   1735600000,
		Volumes: []VolumeBackupEntry{
			{Index: 0, Dir: "vol_0", Type: "volume", Source: "web_data", Target: "/data"},
		},
	}
	raw, _ := json.Marshal(want)
	if err := tw.WriteHeader(&tar.Header{
		Name: "./" + VolumeBackupManifestFilename,
		Size: int64(len(raw)),
		Mode: 0o644,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(raw); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gz.Close()
	_ = f.Close()

	got, err := ReadVolumeBackupManifest(archivePath)
	if err != nil {
		t.Fatalf("ReadVolumeBackupManifest failed: %v", err)
	}
	if got.ServiceID != want.ServiceID || len(got.Volumes) != 1 || got.Volumes[0].Source != "web_data" {
		t.Fatalf("unexpected manifest: %+v", got)
	}
}

func TestSystemPruneWithOptions(t *testing.T) {
	var seen []string
	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		switch r.URL.Path {
		case "/" + apiVersion + "/containers/prune":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ContainersDeleted": []string{"c1", "c2"},
				"SpaceReclaimed":    uint64(1024),
			})
		case "/" + apiVersion + "/images/prune":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ImagesDeleted":  []any{map[string]any{"Deleted": "sha256:aaa"}},
				"SpaceReclaimed": uint64(4096),
			})
		case "/" + apiVersion + "/build/prune":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"SpaceReclaimed": uint64(8192),
			})
		default:
			http.NotFound(w, r)
		}
	})

	res, err := c.SystemPruneWithOptions(context.Background(), PruneOptions{
		PruneContainers:     true,
		PruneImages:         true,
		IncludeUnusedImages: true,
		PruneBuildCache:     true,
		UntilHours:          48,
	})
	if err != nil {
		t.Fatalf("SystemPruneWithOptions failed: %v", err)
	}
	if res.ContainersDeleted != 2 || res.ImagesDeleted != 1 || res.BuildCacheReclaim != 8192 || res.SpaceReclaimed != 13312 {
		t.Fatalf("unexpected prune result: %+v", res)
	}
	joined := strings.Join(seen, "\n")
	if !strings.Contains(joined, "/containers/prune?filters=") ||
		!strings.Contains(joined, "/images/prune?filters=") ||
		!strings.Contains(joined, "/build/prune?filters=") {
		t.Fatalf("expected filtered prune calls, got:\n%s", joined)
	}
	if !strings.Contains(joined, "48h") || !strings.Contains(joined, "false") {
		t.Fatalf("expected until=48h and dangling=false in filters, got:\n%s", joined)
	}
}
