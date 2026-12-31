package docker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDetectAndGenerateDockerfile(t *testing.T) {
	cases := []struct {
		name     string
		files    map[string]string
		wantFW   string
		contains string
	}{
		{
			name: "nextjs-pnpm",
			files: map[string]string{
				"package.json":   `{"dependencies":{"next":"15.0.0"},"scripts":{"build":"next build","start":"next start"}}`,
				"pnpm-lock.yaml": "lockfileVersion: 9",
			},
			wantFW:   "Next.js",
			contains: "pnpm install --frozen-lockfile",
		},
		{
			name: "vite-spa",
			files: map[string]string{
				"package.json": `{"devDependencies":{"vite":"6.0.0"},"scripts":{"build":"vite build"}}`,
			},
			wantFW:   "Vite / Static SPA",
			contains: "FROM nginx:alpine",
		},
		{
			name: "golang",
			files: map[string]string{
				"go.mod": "module example.com/app\n\ngo 1.24\n",
			},
			wantFW:   "Go",
			contains: "CGO_ENABLED=0 go build",
		},
		{
			name: "python-fastapi",
			files: map[string]string{
				"requirements.txt": "fastapi\nuvicorn\n",
				"main.py":          "app = None\n",
			},
			wantFW:   "Python",
			contains: `"uvicorn", "main:app"`,
		},
		{
			name: "static-html",
			files: map[string]string{
				"index.html": "<h1>Hello</h1>",
			},
			wantFW:   "Static HTML",
			contains: "FROM nginx:alpine",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for rel, content := range tc.files {
				full := filepath.Join(dir, rel)
				_ = os.MkdirAll(filepath.Dir(full), 0o755)
				if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			fw, df, err := DetectAndGenerateDockerfile(dir)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if fw != tc.wantFW {
				t.Fatalf("framework = %q, want %q", fw, tc.wantFW)
			}
			if !strings.Contains(df, tc.contains) {
				t.Fatalf("generated Dockerfile missing %q:\n%s", tc.contains, df)
			}
		})
	}

	if _, _, err := DetectAndGenerateDockerfile(t.TempDir()); err == nil {
		t.Fatal("expected error for empty directory")
	}
}

func TestListAndRemoveDockerResources(t *testing.T) {
	var deletedPaths []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/containers/json"):
			_, _ = w.Write([]byte(`[{"ImageID":"sha256:img1","Mounts":[{"Type":"volume","Name":"vol_used"}]}]`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/images/json"):
			_, _ = w.Write([]byte(`[
				{"Id":"sha256:img1","RepoTags":["nginx:alpine"],"Size":40000000,"Created":1700000000},
				{"Id":"sha256:img2","RepoTags":[],"Size":120000000,"Created":1700000100}
			]`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/volumes"):
			_, _ = w.Write([]byte(`{"Volumes":[
				{"Name":"vol_used","Driver":"local","Mountpoint":"/var/lib/docker/volumes/vol_used/_data"},
				{"Name":"vol_idle","Driver":"local","Mountpoint":"/var/lib/docker/volumes/vol_idle/_data"}
			]}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/networks"):
			_, _ = w.Write([]byte(`[
				{"Id":"net1","Name":"bridge","Driver":"bridge","Scope":"local","Containers":{}},
				{"Id":"net2","Name":"tinypass-net","Driver":"overlay","Scope":"swarm","Containers":{"c1":{}}}
			]`))
		case r.Method == http.MethodDelete:
			deletedPaths = append(deletedPaths, r.URL.RequestURI())
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	client := NewHTTPClientForTest(ts.URL)
	ctx := context.Background()
	snap, err := client.ListDockerResources(ctx)
	if err != nil {
		t.Fatalf("ListDockerResources failed: %v", err)
	}
	if len(snap.Images) != 2 || snap.Images[0].ID != "sha256:img2" || !snap.Images[1].InUse {
		t.Fatalf("unexpected images result: %#v", snap.Images)
	}
	if len(snap.Volumes) != 2 || snap.Volumes[0].Name != "vol_idle" || !snap.Volumes[1].InUse {
		t.Fatalf("unexpected volumes result: %#v", snap.Volumes)
	}
	if len(snap.Networks) != 2 || snap.Networks[0].Name != "tinypass-net" || !snap.Networks[1].Protected {
		t.Fatalf("unexpected networks result: %#v", snap.Networks)
	}

	if err := client.RemoveDockerResource(ctx, "network", "bridge", false); err == nil {
		t.Fatal("expected deleting protected network bridge to fail")
	}
	if err := client.RemoveDockerResource(ctx, "image", "sha256:img2", true); err != nil {
		t.Fatalf("remove image failed: %v", err)
	}
	if len(deletedPaths) != 1 || !strings.Contains(deletedPaths[0], "force=1") {
		t.Fatalf("unexpected delete call: %#v", deletedPaths)
	}
}

func TestParseLsLongOutputAndCleanPath(t *testing.T) {
	p, err := cleanContainerPath("/app/../etc/./nginx/nginx.conf")
	if err != nil || p != "/etc/nginx/nginx.conf" {
		t.Fatalf("cleanContainerPath = %q, err=%v", p, err)
	}
	if _, err := cleanContainerPath("/bad\x00path"); err == nil {
		t.Fatal("expected null byte path to be rejected")
	}

	raw := strings.Join([]string{
		"total 16",
		"drwxr-xr-x 2 0 0 4096 Dec 31 08:00 conf.d",
		"-rw-r--r-- 1 0 0 1024 2026-01-01 12:30 my config.yaml",
		"lrwxrwxrwx 1 0 0 11 Dec 31 08:00 current -> /app/v2",
	}, "\n")
	entries := ParseLsLongOutput("/etc/nginx", raw)
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d: %#v", len(entries), entries)
	}
	if !entries[0].IsDir || entries[0].Name != "conf.d" || entries[0].Path != "/etc/nginx/conf.d" {
		t.Fatalf("expected directory first: %#v", entries[0])
	}
	if !entries[1].IsLink || entries[1].Name != "current" {
		t.Fatalf("expected symlink parsed cleanly: %#v", entries[1])
	}
	if entries[2].Name != "my config.yaml" || entries[2].Size != 1024 {
		t.Fatalf("expected spaced filename parsed cleanly: %#v", entries[2])
	}
}
