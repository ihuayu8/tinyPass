package docker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tinypass/tinypass/internal/store"
)

func TestNormalizeRegistryServerAddress(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"docker.cnb.cool", "docker.cnb.cool"},
		{"https://docker.cnb.cool", "docker.cnb.cool"},
		{"https://docker.cnb.cool/", "docker.cnb.cool"},
		{"https://docker.cnb.cool/my-org/my-repo", "docker.cnb.cool"},
		{"https://cnb.cool/my-org", "docker.cnb.cool"},
		{"cnb.cool", "docker.cnb.cool"},
		{"docker.io", dockerHubIndexServer},
		{"https://index.docker.io/v1/", dockerHubIndexServer},
		{"registry-1.docker.io", dockerHubIndexServer},
		{"localhost:5000/team", "localhost:5000"},
		{"  GHCR.IO/Owner  ", "ghcr.io"},
	}
	for _, tc := range cases {
		if got := NormalizeRegistryServerAddress(tc.in); got != tc.want {
			t.Errorf("NormalizeRegistryServerAddress(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestMatchRegistryForImage(t *testing.T) {
	regs := []store.Registry{
		{ID: "cnb-global", Name: "CNB Global", ServerURL: "https://docker.cnb.cool/", Username: "cnb", Password: "tok-global"},
		{ID: "cnb-org", Name: "CNB Org A", ServerURL: "docker.cnb.cool/org-a", Username: "cnb", Password: "tok-org-a"},
		{ID: "hub", Name: "Docker Hub", ServerURL: "https://index.docker.io/v1/", Username: "alice", Password: "tok-hub"},
	}

	if got := MatchRegistryForImage("docker.cnb.cool/other-org/app:v1", regs); got == nil || got.ID != "cnb-global" {
		t.Fatalf("expected cnb-global, got %+v", got)
	}
	if got := MatchRegistryForImage("docker.cnb.cool/org-a/web:latest", regs); got == nil || got.ID != "cnb-org" {
		t.Fatalf("expected cnb-org for specific prefix, got %+v", got)
	}
	// Prefix match must respect path boundaries ("org-a-extra" must NOT match "org-a").
	if got := MatchRegistryForImage("docker.cnb.cool/org-a-extra/web:latest", regs); got == nil || got.ID != "cnb-global" {
		t.Fatalf("expected fallback to cnb-global for org-a-extra, got %+v", got)
	}
	if got := MatchRegistryForImage("docker.cnb.cool/org-a/web@sha256:1234567890", regs); got == nil || got.ID != "cnb-org" {
		t.Fatalf("expected cnb-org for digest ref, got %+v", got)
	}
	if got := MatchRegistryForImage("myuser/private-api:1.2.3", regs); got == nil || got.ID != "hub" {
		t.Fatalf("expected Docker Hub match for short image, got %+v", got)
	}
	if got := MatchRegistryForImage("ghcr.io/org/app:latest", regs); got != nil {
		t.Fatalf("expected nil for unconfigured ghcr.io, got %+v", got)
	}

	// Alias cnb.cool should also match docker.cnb.cool images.
	aliasRegs := []store.Registry{
		{ID: "cnb-alias", Name: "CNB", ServerURL: "https://cnb.cool", Username: "cnb", Password: "tok"},
	}
	if got := MatchRegistryForImage("docker.cnb.cool/team/landing:prod", aliasRegs); got == nil || got.ID != "cnb-alias" {
		t.Fatalf("expected cnb.cool alias to match docker.cnb.cool image, got %+v", got)
	}
}

func TestBuildDockerConfigJSON(t *testing.T) {
	raw, err := BuildDockerConfigJSON([]RegistryAuth{
		{Username: "cnb", Password: "secret-token\n", ServerAddress: "https://docker.cnb.cool/org"},
		{Username: "alice", Password: "pw", ServerAddress: "docker.io"},
	})
	if err != nil {
		t.Fatalf("BuildDockerConfigJSON error: %v", err)
	}
	var parsed struct {
		Auths map[string]struct {
			Auth string `json:"auth"`
		} `json:"auths"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal config.json: %v", err)
	}
	cnbDecoded, err := base64.StdEncoding.DecodeString(parsed.Auths["docker.cnb.cool"].Auth)
	if err != nil || string(cnbDecoded) != "cnb:secret-token" {
		t.Fatalf("unexpected docker.cnb.cool auth entry: %q err=%v", string(cnbDecoded), err)
	}
	if parsed.Auths[dockerHubIndexServer].Auth == "" || parsed.Auths["docker.io"].Auth == "" {
		t.Fatalf("expected Docker Hub auth entries, got %+v", parsed.Auths)
	}
}

func TestSwarmServiceAuthPreservationAndNormalization(t *testing.T) {
	type capturedReq struct {
		method     string
		path       string
		rawQuery   string
		authHeader string
	}
	var captured []capturedReq
	existingSpec := map[string]any{
		"Name": "tp-cnb-app-12345678",
		"TaskTemplate": map[string]any{
			"ContainerSpec": map[string]any{
				"Image": "docker.cnb.cool/my-org/web:latest",
			},
			"ForceUpdate": float64(1),
		},
		"Mode": map[string]any{
			"Replicated": map[string]any{"Replicas": float64(1)},
		},
	}
	serviceCreated := false

	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/"+apiVersion+"/services/tp-cnb-app-12345678":
			if !serviceCreated {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ID":      "svc-cnb-001",
				"Version": map[string]any{"Index": 7},
				"Spec":    existingSpec,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/"+apiVersion+"/services/create":
			captured = append(captured, capturedReq{
				method:     r.Method,
				path:       r.URL.Path,
				rawQuery:   r.URL.RawQuery,
				authHeader: r.Header.Get("X-Registry-Auth"),
			})
			serviceCreated = true
			_ = json.NewEncoder(w).Encode(map[string]any{"ID": "svc-cnb-001"})
		case r.Method == http.MethodPost && r.URL.Path == "/"+apiVersion+"/services/svc-cnb-001/update":
			captured = append(captured, capturedReq{
				method:     r.Method,
				path:       r.URL.Path,
				rawQuery:   r.URL.RawQuery,
				authHeader: r.Header.Get("X-Registry-Auth"),
			})
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	decodeHeader := func(h string) RegistryAuth {
		t.Helper()
		raw, err := base64.URLEncoding.DecodeString(h)
		if err != nil {
			t.Fatalf("decode X-Registry-Auth %q: %v", h, err)
		}
		var out RegistryAuth
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal X-Registry-Auth: %v", err)
		}
		return out
	}

	// 1. Initial create sends normalized X-Registry-Auth header (stripping https:// and /my-org path).
	_, updated, err := c.CreateOrUpdateSwarmService(context.Background(), SwarmDeploySpec{
		Name:     "tp-cnb-app-12345678",
		Image:    "docker.cnb.cool/my-org/web:latest",
		Replicas: 1,
	}, &RegistryAuth{
		Username:      " cnb ",
		Password:      "cnb-token\r\n",
		ServerAddress: "https://docker.cnb.cool/my-org/",
	})
	if err != nil || updated {
		t.Fatalf("expected initial create success, updated=%v err=%v", updated, err)
	}
	auth0 := decodeHeader(captured[0].authHeader)
	if auth0.ServerAddress != "docker.cnb.cool" || auth0.Username != "cnb" || auth0.Password != "cnb-token" {
		t.Fatalf("unexpected normalized auth header: %+v", auth0)
	}

	// 2. Scale without explicit auth must preserve previous Swarm registry credentials via registryAuthFrom=previous-spec.
	if err := c.ScaleSwarmService(context.Background(), "tp-cnb-app-12345678", 2); err != nil {
		t.Fatalf("ScaleSwarmService failed: %v", err)
	}
	if !strings.Contains(captured[1].rawQuery, "registryAuthFrom=previous-spec") || captured[1].authHeader != "" {
		t.Fatalf("expected registryAuthFrom=previous-spec on scale without auth, got query=%q header=%q", captured[1].rawQuery, captured[1].authHeader)
	}

	// 3. ForceRestart without explicit auth must also preserve previous Swarm registry credentials.
	if err := c.ForceRestartSwarmService(context.Background(), "tp-cnb-app-12345678"); err != nil {
		t.Fatalf("ForceRestartSwarmService failed: %v", err)
	}
	if !strings.Contains(captured[2].rawQuery, "registryAuthFrom=previous-spec") {
		t.Fatalf("expected registryAuthFrom=previous-spec on restart without auth, got query=%q", captured[2].rawQuery)
	}

	// 4. ScaleWithAuth refreshes X-Registry-Auth on Swarm Manager & workers.
	if err := c.ScaleSwarmServiceWithAuth(context.Background(), "tp-cnb-app-12345678", 3, &RegistryAuth{
		Username:      "cnb",
		Password:      "rotated-token",
		ServerAddress: "docker.cnb.cool",
	}); err != nil {
		t.Fatalf("ScaleSwarmServiceWithAuth failed: %v", err)
	}
	if strings.Contains(captured[3].rawQuery, "registryAuthFrom") {
		t.Fatalf("did not expect registryAuthFrom when fresh X-Registry-Auth is supplied: %q", captured[3].rawQuery)
	}
	auth3 := decodeHeader(captured[3].authHeader)
	if auth3.Password != "rotated-token" || auth3.ServerAddress != "docker.cnb.cool" {
		t.Fatalf("unexpected refreshed auth header: %+v", auth3)
	}
}

func TestWaitForSwarmTaskReady_MultiNodeOverlayFallback(t *testing.T) {
	origInContainer := detectRunningInContainer
	origTimeout := swarmTaskReadyTimeout
	origPoll := swarmTaskPollInterval
	t.Cleanup(func() {
		detectRunningInContainer = origInContainer
		swarmTaskReadyTimeout = origTimeout
		swarmTaskPollInterval = origPoll
	})
	detectRunningInContainer = func() bool { return false }
	swarmTaskReadyTimeout = 3 * time.Second
	swarmTaskPollInterval = 20 * time.Millisecond

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/"+apiVersion+"/tasks":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"ID":           "task-worker-1",
					"Slot":         1,
					"NodeID":       "worker-node-2",
					"DesiredState": "running",
					"Spec": map[string]any{
						"ContainerSpec": map[string]any{
							"Image":  "docker.cnb.cool/org/landing:latest",
							"Labels": map[string]string{"tinypass.deployment_id": "dep-1"},
						},
					},
					"Status": map[string]any{
						"State":           "running",
						"Message":         "started",
						"ContainerStatus": map[string]any{"ContainerID": "worker-container-abcdef123456"},
					},
					"NetworksAttachments": []map[string]any{
						{
							"Network":   map[string]any{"ID": "net-1", "Spec": map[string]any{"Name": "tinypass-net"}},
							"Addresses": []string{"127.0.0.1/24"},
						},
					},
				},
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/"+apiVersion+"/containers/"):
			// Simulate remote Swarm worker container not existing on the Manager host.
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	exec := NewExecutor(c, t.TempDir(), "tinypass-net")
	svc := &store.Service{
		ID:      "svc-1",
		Name:    "scode-landing",
		Type:    "app",
		Domains: []store.Domain{{Host: "supercoding.me", TargetPort: port}},
	}
	var logs []string
	cid, err := exec.waitForSwarmTaskReady(context.Background(), svc, "tp-scode-landing-svc1", "tinypass-net", "dep-1", func(line string) {
		logs = append(logs, line)
	})
	if err != nil {
		t.Fatalf("expected multi-node task ready via overlay NetworkIPs fallback, got err=%v logs=%v", err, logs)
	}
	if cid != "worker-container-abcdef123456" {
		t.Fatalf("unexpected container id: %q", cid)
	}
}

func TestWaitForSwarmTaskReady_RunningTaskGraceAndAuthFailFast(t *testing.T) {
	origInContainer := detectRunningInContainer
	origTimeout := swarmTaskReadyTimeout
	origGrace := swarmTaskRunningProbeGrace
	origPoll := swarmTaskPollInterval
	t.Cleanup(func() {
		detectRunningInContainer = origInContainer
		swarmTaskReadyTimeout = origTimeout
		swarmTaskRunningProbeGrace = origGrace
		swarmTaskPollInterval = origPoll
	})
	detectRunningInContainer = func() bool { return false }
	swarmTaskReadyTimeout = 2 * time.Second
	swarmTaskRunningProbeGrace = 60 * time.Millisecond
	swarmTaskPollInterval = 20 * time.Millisecond

	// Subtest 1: Running container whose implicit domain TCP port is unreachable still converges cleanly after grace period.
	t.Run("running_task_grace", func(t *testing.T) {
		c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/"+apiVersion+"/tasks" {
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{
						"ID":           "task-run-1",
						"Slot":         1,
						"DesiredState": "running",
						"Spec": map[string]any{
							"ContainerSpec": map[string]any{
								"Labels": map[string]string{"tinypass.deployment_id": "dep-2"},
							},
						},
						"Status": map[string]any{
							"State":           "running",
							"ContainerStatus": map[string]any{"ContainerID": "running-cid-999999999999"},
						},
					},
				})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		})
		exec := NewExecutor(c, t.TempDir(), "tinypass-net")
		svc := &store.Service{
			ID:      "svc-2",
			Name:    "scode-landing",
			Type:    "app",
			Domains: []store.Domain{{Host: "supercoding.me", TargetPort: 39999}},
		}
		cid, err := exec.waitForSwarmTaskReady(context.Background(), svc, "tp-scode-landing-svc2", "tinypass-net", "dep-2", func(string) {})
		if err != nil {
			t.Fatalf("expected running container to pass after probe grace, got err=%v", err)
		}
		if cid != "running-cid-999999999999" {
			t.Fatalf("unexpected container id %q", cid)
		}
	})

	// Subtest 2: Repeated unauthorized image pull rejections fail fast with actionable error.
	t.Run("auth_fail_fast", func(t *testing.T) {
		c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/"+apiVersion+"/tasks" {
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{
						"ID":           "task-rej-1",
						"Slot":         1,
						"DesiredState": "shutdown",
						"Spec":         map[string]any{"ContainerSpec": map[string]any{"Labels": map[string]string{"tinypass.deployment_id": "dep-3"}}},
						"Status":       map[string]any{"State": "rejected", "Err": "No such image: docker.cnb.cool/org/app:latest"},
					},
					{
						"ID":           "task-rej-2",
						"Slot":         1,
						"DesiredState": "shutdown",
						"Spec":         map[string]any{"ContainerSpec": map[string]any{"Labels": map[string]string{"tinypass.deployment_id": "dep-3"}}},
						"Status":       map[string]any{"State": "rejected", "Err": "No such image: docker.cnb.cool/org/app:latest"},
					},
				})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		})
		exec := NewExecutor(c, t.TempDir(), "tinypass-net")
		svc := &store.Service{ID: "svc-3", Name: "cnb-app", Type: "app"}
		_, err := exec.waitForSwarmTaskReady(context.Background(), svc, "tp-cnb-app-svc3", "tinypass-net", "dep-3", func(string) {})
		if err == nil || !strings.Contains(err.Error(), "No such image") {
			t.Fatalf("expected fast image pull error, got %v", err)
		}
	})
}
