package docker

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

type migrationTransport func(*http.Request) (int, string)

func (f migrationTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	status, body := f(req)
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func migrationExecutor(f migrationTransport) *Executor {
	return &Executor{client: &Client{httpClient: &http.Client{Transport: f}}}
}

func TestMigrationContainerSource(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source string
		remove bool
		want   []string
	}{
		{"standalone key", `{"kind":"container","key":"container:abc"}`, false,
			[]string{"POST /containers/abc/stop?t=10"}},
		{"standalone container id", `{"kind":"container","key":"container:","containers":[{"id":"abc"}]}`, true,
			[]string{"POST /containers/abc/stop?t=10", "DELETE /containers/abc?force=true"}},
		{"compose stop", `{"kind":"compose","key":"compose:shop","containers":[{"id":"web"},{"id":"db"}]}`, false,
			[]string{"POST /containers/web/stop?t=10", "POST /containers/db/stop?t=10"}},
		{"compose remove", `{"kind":"compose","key":"compose:shop","containers":[{"id":"web"},{"id":"db"}]}`, true,
			[]string{"POST /containers/web/stop?t=10", "POST /containers/db/stop?t=10", "DELETE /containers/web?force=true", "DELETE /containers/db?force=true"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var app DiscoveredApp
			if err := json.Unmarshal([]byte(tc.source), &app); err != nil {
				t.Fatal(err)
			}
			var calls []string
			exec := migrationExecutor(func(req *http.Request) (int, string) {
				calls = append(calls, req.Method+" "+strings.TrimPrefix(req.URL.RequestURI(), "/"+apiVersion))
				if strings.Contains(req.URL.Path, "/db/stop") {
					return http.StatusNotModified, "" // already stopped
				}
				return http.StatusNoContent, ""
			})
			if err := exec.StopDiscoveredApp(t.Context(), &app, tc.remove); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(calls, tc.want) {
				t.Fatalf("Docker calls %v, want %v", calls, tc.want)
			}
		})
	}
}

func TestMigrationValidatesBeforeStopping(t *testing.T) {
	exec := migrationExecutor(func(req *http.Request) (int, string) {
		t.Fatalf("unexpected Docker request: %s %s", req.Method, req.URL)
		return 500, ""
	})
	var info ContainerFullInspect
	info.ID, info.Name, info.HostConfig.AutoRemove = "auto", "/disposable", true
	for _, app := range []*DiscoveredApp{
		{Kind: "container"},
		{Kind: "compose", Containers: []DiscoveredContainer{{ID: "web"}, {ID: ""}}},
		{Kind: "compose", Containers: []DiscoveredContainer{{ID: "web"}, {ID: "db", AutoRemove: true}}},
		buildContainerApp(ContainerSummary{ID: info.ID}, &info),
	} {
		if err := exec.StopDiscoveredApp(t.Context(), app, false); err == nil {
			t.Fatalf("should have rejected %+v", app)
		}
	}
}

func TestMigrationStopFailureNeverRemovesContainers(t *testing.T) {
	for _, remove := range []bool{false, true} {
		exec := migrationExecutor(func(req *http.Request) (int, string) {
			if req.Method == http.MethodDelete {
				t.Fatal("removed a container after a failed stop")
			}
			if strings.Contains(req.URL.Path, "/db/stop") {
				return 500, "stop failed"
			}
			return 204, ""
		})
		app := &DiscoveredApp{Kind: "compose", ContainerIDs: []string{"web", "db"}}
		if err := exec.StopDiscoveredApp(t.Context(), app, remove); err == nil || !strings.Contains(err.Error(), "stop failed") {
			t.Fatalf("remove=%v, expected stop error, got %v", remove, err)
		}
	}
}

func TestMigrationSwarmSource(t *testing.T) {
	for _, remove := range []bool{false, true} {
		var calls []string
		exec := migrationExecutor(func(req *http.Request) (int, string) {
			call := req.Method + " " + strings.TrimPrefix(req.URL.Path, "/"+apiVersion)
			calls = append(calls, call)
			switch call {
			case "GET /services/s1":
				return 200, `{"ID":"s1","Version":{"Index":23},"Spec":{"Name":"shop","Mode":{"Replicated":{"Replicas":2}},"EndpointSpec":{"Mode":"vip","Ports":[{"PublishedPort":8080},{"PublishMode":"host","PublishedPort":8081}]}}}`
			case "POST /services/s1/update":
				var spec map[string]any
				if err := json.NewDecoder(req.Body).Decode(&spec); err != nil {
					t.Fatal(err)
				}
				mode := asMap(asMap(spec["Mode"])["Replicated"])
				ports := asMap(spec["EndpointSpec"])["Ports"].([]any)
				if req.URL.Query().Get("version") != "23" || spec["Name"] != "shop" || mode["Replicas"] != float64(0) ||
					len(ports) != 1 || asMap(ports[0])["PublishedPort"] != float64(8081) {
					t.Fatalf("unexpected update %s %+v", req.URL, spec)
				}
				return 200, "{}"
			case "DELETE /services/s1":
				return 204, ""
			case "GET /tasks":
				return 200, `[{"Status":{"State":"shutdown"}},{"Status":{"State":"failed"}}]`
			}
			return 500, "unexpected request"
		})
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		err := exec.StopDiscoveredApp(ctx, &DiscoveredApp{Kind: "swarm", Key: "swarm:s1"}, remove)
		cancel()
		want := []string{"GET /services/s1", "POST /services/s1/update", "GET /tasks"}
		if remove {
			want = []string{"DELETE /services/s1", "GET /tasks"}
		}
		if err != nil || !slices.Equal(calls, want) {
			t.Fatalf("remove=%v, calls=%v, error=%v", remove, calls, err)
		}
	}
}

func TestMigrationNeverConvertsGlobalServiceToReplicated(t *testing.T) {
	exec := migrationExecutor(func(req *http.Request) (int, string) {
		if req.Method != http.MethodGet {
			t.Fatalf("unexpected %s %s", req.Method, req.URL)
		}
		return 200, `{"ID":"s1","Spec":{"Mode":{"Global":{}}}}`
	})
	if err := exec.StopDiscoveredApp(t.Context(), &DiscoveredApp{Kind: "swarm", Key: "swarm:s1"}, false); err == nil {
		t.Fatal("expected an unsupported mode error")
	}
}
