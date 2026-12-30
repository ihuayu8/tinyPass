package docker

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/store"
)

func logFrame(stream byte, message string) []byte {
	header := []byte{stream, 0, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(header[4:], uint32(len(message)))
	return append(header, message...)
}

func TestDockerLogStreams(t *testing.T) {
	input := append(logFrame(1, "first\r\nagain\nagain\n"), logFrame(2, "oops\n")...)
	var result []LogEntry
	emit := func(entry LogEntry) { result = append(result, entry) }
	if err := readDockerLogs(bytes.NewReader(input), emit); err != nil {
		t.Fatal(err)
	}
	want := []LogEntry{{"first", "stdout"}, {"again", "stdout"}, {"again", "stdout"}, {"oops", "stderr"}}
	if !slices.Equal(result, want) {
		t.Fatalf("got %#v, want %#v", result, want)
	}
	result = nil
	if err := readDockerLogs(strings.NewReader("ok\n"), emit); err != nil || len(result) != 1 || result[0].Line != "ok" {
		t.Fatalf("short TTY log: %v %v", result, err)
	}
	for _, invalid := range [][]byte{
		logFrame(1, "cut")[:9], {1, 0, 0, 0, 255, 255, 255, 255}, logFrame(3, "logging driver error"),
	} {
		if err := readDockerLogs(bytes.NewReader(invalid), emit); err == nil {
			t.Errorf("bad log frame accepted %v", invalid)
		}
	}
}

func TestServiceTaskAndLogSelection(t *testing.T) {
	const started = "2026-11-01T13:42:07.123456789Z"
	const updated = "2026-11-02T13:43:07Z"
	svc := &store.Service{ID: "test-id", Name: "app", Type: "app"}
	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + apiVersion + "/tasks":
			if !strings.Contains(r.URL.Query().Get("filters"), ContainerNameForService(svc)) {
				t.Error("missing service filter")
			}
			fmt.Fprintf(w, `[{"ID":"task1","NodeID":"worker","Slot":2,"Status":{"Timestamp":%q,"State":"running"},"UpdatedAt":%q},
			{"ID":"task2","Status":{"Timestamp":%q,"State":"shutdown"}}]`, started, updated, updated)
		case "/" + apiVersion + "/tasks/task1/logs":
			q := r.URL.Query()
			if q.Get("tail") != "500" || q.Get("follow") != "true" || q.Get("timestamps") != "true" {
				t.Errorf("wrong log query %v", q)
			}
			_, _ = w.Write(logFrame(2, "failed\n"))
		default:
			t.Errorf("unexpected Docker request %s", r.URL)
			http.NotFound(w, r)
		}
	})
	exec := NewExecutor(c, t.TempDir(), "net")
	tasks, err := exec.ListServiceTasks(t.Context(), svc)
	if err != nil || len(tasks) != 2 || tasks[0].NodeID != "worker" || tasks[0].StartedAt != started || tasks[0].UpdatedAt != updated || tasks[1].StartedAt != "" {
		t.Fatalf("task metadata %+v, %v", tasks, err)
	}
	var got []LogEntry
	emit := func(entry LogEntry) { got = append(got, entry) }
	if err := exec.StreamRuntimeLogs(t.Context(), svc, "task1", 500, true, emit); err != nil || !slices.Equal(got, []LogEntry{{"failed", "stderr"}}) {
		t.Fatalf("task logs %v, %v", got, err)
	}
	if err := exec.StreamRuntimeLogs(t.Context(), svc, "another-service-task", 500, true, emit); err == nil {
		t.Fatal("accepted a task outside this service")
	}
}
