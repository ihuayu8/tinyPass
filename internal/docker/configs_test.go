package docker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/store"
)

func TestParseFileModeAndObjectName(t *testing.T) {
	if got := ParseFileMode("0644", 0o600); got != 0o644 {
		t.Fatalf("expected 0644, got %o", got)
	}
	if got := ParseFileMode("600", 0o644); got != 0o600 {
		t.Fatalf("expected 0600, got %o", got)
	}
	if got := ParseFileMode("invalid", 0o644); got != 0o644 {
		t.Fatalf("expected fallback 0644, got %o", got)
	}
	if got := ParseFileMode("", 0o600); got != 0o600 {
		t.Fatalf("expected fallback 0600, got %o", got)
	}

	n1 := swarmConfigObjectName("cm", "svc_1234567890abcdef", "very_long_config_key_name_exceeding_24_chars.yaml", "v1")
	n2 := swarmConfigObjectName("cm", "svc_1234567890abcdef", "very_long_config_key_name_exceeding_24_chars.yaml", "v2")
	if len(n1) > 63 || len(n2) > 63 {
		t.Fatalf("expected <=63 chars, got %q (%d) and %q (%d)", n1, len(n1), n2, len(n2))
	}
	if n1 == n2 {
		t.Fatalf("expected different content hashes for different contents, both got %q", n1)
	}
}

func TestSwarmConfigSecretLifecycleAndPrune(t *testing.T) {
	configs := map[string]swarmNamedObject{}
	secrets := map[string]swarmNamedObject{}
	var deletedPaths []string

	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/"+apiVersion+"/configs/create":
			var body struct {
				Name   string            `json:"Name"`
				Labels map[string]string `json:"Labels"`
				Data   string            `json:"Data"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if _, exists := configs[body.Name]; exists {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]string{"message": "config already exists"})
				return
			}
			if _, err := base64.StdEncoding.DecodeString(body.Data); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			id := "cfg-" + body.Name
			obj := swarmNamedObject{ID: id}
			obj.Spec.Name = body.Name
			obj.Spec.Labels = body.Labels
			configs[body.Name] = obj
			_ = json.NewEncoder(w).Encode(map[string]string{"ID": id})

		case r.Method == http.MethodGet && r.URL.Path == "/"+apiVersion+"/configs":
			list := make([]swarmNamedObject, 0, len(configs))
			for _, obj := range configs {
				list = append(list, obj)
			}
			_ = json.NewEncoder(w).Encode(list)

		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/"+apiVersion+"/configs/"):
			deletedPaths = append(deletedPaths, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodPost && r.URL.Path == "/"+apiVersion+"/secrets/create":
			var body struct {
				Name   string            `json:"Name"`
				Labels map[string]string `json:"Labels"`
				Data   string            `json:"Data"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if _, exists := secrets[body.Name]; exists {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]string{"message": "secret already exists"})
				return
			}
			id := "sec-" + body.Name
			obj := swarmNamedObject{ID: id}
			obj.Spec.Name = body.Name
			obj.Spec.Labels = body.Labels
			secrets[body.Name] = obj
			_ = json.NewEncoder(w).Encode(map[string]string{"ID": id})

		case r.Method == http.MethodGet && r.URL.Path == "/"+apiVersion+"/secrets":
			list := make([]swarmNamedObject, 0, len(secrets))
			for _, obj := range secrets {
				list = append(list, obj)
			}
			_ = json.NewEncoder(w).Encode(list)

		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/"+apiVersion+"/secrets/"):
			deletedPaths = append(deletedPaths, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)

		default:
			http.NotFound(w, r)
		}
	})

	ctx := context.Background()
	labels := map[string]string{"tinypass.managed": "true", "tinypass.service_id": "svc-1"}

	// Enforce 500 KB Swarm hard limit
	oversized := strings.Repeat("A", MaxSwarmConfigBytes+1)
	if _, err := c.EnsureSwarmConfig(ctx, "too-big", oversized, labels); err == nil {
		t.Fatal("expected error when config exceeds 500KB limit")
	}

	// Create + idempotent reuse on 409 conflict
	id1, err := c.EnsureSwarmConfig(ctx, "tp-cm-svc1-old", "old-content", labels)
	if err != nil || id1 == "" {
		t.Fatalf("EnsureSwarmConfig create failed: id=%q err=%v", id1, err)
	}
	id1Again, err := c.EnsureSwarmConfig(ctx, "tp-cm-svc1-old", "old-content", labels)
	if err != nil || id1Again != id1 {
		t.Fatalf("EnsureSwarmConfig idempotent reuse failed: got %q want %q err=%v", id1Again, id1, err)
	}
	id2, err := c.EnsureSwarmConfig(ctx, "tp-cm-svc1-new", "new-content", labels)
	if err != nil || id2 == "" {
		t.Fatalf("EnsureSwarmConfig second create failed: err=%v", err)
	}

	secOld, err := c.EnsureSwarmSecret(ctx, "tp-sec-svc1-old", "secret-v1", labels)
	if err != nil || secOld == "" {
		t.Fatalf("EnsureSwarmSecret create failed: err=%v", err)
	}
	secNew, err := c.EnsureSwarmSecret(ctx, "tp-sec-svc1-new", "secret-v2", labels)
	if err != nil || secNew == "" {
		t.Fatalf("EnsureSwarmSecret second create failed: err=%v", err)
	}

	// Prune unused objects while retaining id2 and secNew
	c.PruneUnusedServiceSwarmConfigs(ctx, "svc-1", map[string]bool{id2: true}, map[string]bool{secNew: true})
	if len(deletedPaths) != 2 {
		t.Fatalf("expected 2 pruned objects (1 old config + 1 old secret), got %d (deleted=%v)", len(deletedPaths), deletedPaths)
	}
	joined := strings.Join(deletedPaths, "\n")
	if !strings.Contains(joined, "/configs/"+id1) || !strings.Contains(joined, "/secrets/"+secOld) {
		t.Fatalf("expected old config and secret deleted, got: %s", joined)
	}
	if strings.Contains(joined, id2) || strings.Contains(joined, secNew) {
		t.Fatalf("must not delete active config/secret, got: %s", joined)
	}
}

func TestBuildSwarmPayloadWithConfigsAndSecrets(t *testing.T) {
	spec := SwarmDeploySpec{
		Name:  "tp-app-1",
		Image: "nginx:alpine",
		Configs: []SwarmConfigMount{
			{
				ConfigID:   "cfg-1",
				ConfigName: "tp-cm-app1-nginx",
				File:       SwarmConfigFileTarget{Name: "/etc/nginx/nginx.conf", UID: "0", GID: "0", Mode: 0o644},
			},
		},
		Secrets: []SwarmSecretMount{
			{
				SecretID:   "sec-1",
				SecretName: "tp-sec-app1-tls",
				File:       SwarmConfigFileTarget{Name: "/run/secrets/tls.key", UID: "0", GID: "0", Mode: 0o600},
			},
		},
	}
	payload := buildSwarmServicePayload(spec)
	cs := payload["TaskTemplate"].(map[string]any)["ContainerSpec"].(map[string]any)
	cfgs, ok := cs["Configs"].([]SwarmConfigMount)
	if !ok || len(cfgs) != 1 || cfgs[0].File.Name != "/etc/nginx/nginx.conf" {
		t.Fatalf("unexpected ContainerSpec.Configs: %#v", cs["Configs"])
	}
	secs, ok := cs["Secrets"].([]SwarmSecretMount)
	if !ok || len(secs) != 1 || secs[0].File.Mode != 0o600 {
		t.Fatalf("unexpected ContainerSpec.Secrets: %#v", cs["Secrets"])
	}
}

func TestBuildComposeOverrideWithConfigMounts(t *testing.T) {
	svc := &store.Service{
		ID:        "svc-compose-1",
		ProjectID: "proj-1",
		Name:      "my-stack",
		Type:      "compose",
		ComposeYAML: `services:
  web:
    image: nginx:alpine
  worker:
    image: alpine:latest
`,
	}
	raw, ok := buildComposeOverrideYAMLWithMounts(svc, []string{"tinypass-net"}, []composeFileBindMount{
		{HostPath: "/data/stacks/svc-compose-1/.configmaps/0_nginx.conf", TargetPath: "/etc/nginx/nginx.conf", TargetSubService: "web"},
		{HostPath: "/data/stacks/svc-compose-1/.configmaps/1_shared.ini", TargetPath: "/etc/app/shared.ini", TargetSubService: ""},
	})
	if !ok {
		t.Fatal("expected compose override generated")
	}
	text := string(raw)
	if !strings.Contains(text, "/etc/nginx/nginx.conf:ro") || !strings.Contains(text, "/etc/app/shared.ini:ro") {
		t.Fatalf("expected read-only config mounts in override YAML, got:\n%s", text)
	}
	// nginx.conf should only be mounted on web, not worker (1 occurrence), whereas shared.ini appears on both (2 occurrences)
	if strings.Count(text, "/etc/nginx/nginx.conf:ro") != 1 {
		t.Fatalf("expected web-scoped mount to appear once, got:\n%s", text)
	}
	if strings.Count(text, "/etc/app/shared.ini:ro") != 2 {
		t.Fatalf("expected unscoped mount to appear on both sub-services, got:\n%s", text)
	}
}
