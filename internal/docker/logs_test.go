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

func TestSortLogEntriesChronological(t *testing.T) {
	entries := []LogEntry{
		// Task 1 newer burst (including nanosecond ordering and "|" in message body)
		{Line: "2026-12-31T09:34:03.356116544Z exit", Stream: "stderr"},
		{Line: "2026-12-31T09:34:03.356063314Z panic: boom | 2026-12-31T09:00:00Z inner", Stream: "stderr"},
		{Line: "    goroutine 1 [running]:", Stream: "stderr"},
		{Line: "    main.main()", Stream: "stderr"},
		// Task 2 older burst arriving later
		{Line: "2026-12-31T09:22:33.015162110Z GET /index.php 404", Stream: "stdout"},
		{Line: "2026-12-31T09:22:33.015161869Z open() failed", Stream: "stderr"},
		// Compose prefix + timezone offset (+08:00 == 09:30:00Z)
		{Line: "web-1  | 2026-12-31T17:30:00.5+08:00 compose line", Stream: "stdout"},
	}

	SortLogEntries(entries)

	want := []string{
		"2026-12-31T09:22:33.015161869Z open() failed",
		"2026-12-31T09:22:33.015162110Z GET /index.php 404",
		"web-1  | 2026-12-31T17:30:00.5+08:00 compose line",
		"2026-12-31T09:34:03.356063314Z panic: boom | 2026-12-31T09:00:00Z inner",
		"    goroutine 1 [running]:",
		"    main.main()",
		"2026-12-31T09:34:03.356116544Z exit",
	}
	got := make([]string, len(entries))
	for i, e := range entries {
		got[i] = e.Line
	}
	if !slices.Equal(got, want) {
		t.Fatalf("sorted order mismatch:\ngot:  %#v\nwant: %#v", got, want)
	}

	// Lines without any timestamps must preserve exact arrival order.
	untimestamped := []string{"first", "second", "third"}
	SortLogLines(untimestamped)
	if !slices.Equal(untimestamped, []string{"first", "second", "third"}) {
		t.Fatalf("untimestamped order altered: %#v", untimestamped)
	}
}

func TestStreamRuntimeLogsSnapshotSorted(t *testing.T) {
	svc := &store.Service{ID: "svc123", Name: "web", Type: "app"}
	swarmName := ContainerNameForService(svc)
	c := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + apiVersion + "/services/" + swarmName:
			_, _ = w.Write([]byte(`{"ID":"s1"}`))
		case "/" + apiVersion + "/services/" + swarmName + "/logs":
			payload := append(
				logFrame(1, "2026-12-31T09:38:00.000000000Z replica-1 newest\n"),
				logFrame(1, "2026-12-31T09:31:00.000000000Z replica-2 older\n")...,
			)
			payload = append(payload, logFrame(2, "2026-12-31T09:35:00.000000000Z replica-2 mid\n")...)
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	})
	exec := NewExecutor(c, t.TempDir(), "net")
	var got []string
	if err := exec.StreamRuntimeLogs(t.Context(), svc, "", 200, false, func(entry LogEntry) {
		got = append(got, entry.Line)
	}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"2026-12-31T09:31:00.000000000Z replica-2 older",
		"2026-12-31T09:35:00.000000000Z replica-2 mid",
		"2026-12-31T09:38:00.000000000Z replica-1 newest",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("snapshot logs not sorted:\ngot:  %#v\nwant: %#v", got, want)
	}
}
