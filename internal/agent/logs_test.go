package agent

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/hub"
	"github.com/tinypass/tinypass/internal/store"
)

func TestAgentLogFollow(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "docker.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Skipf("local Docker socket fixture unavailable: %v", err)
	}
	closed := make(chan struct{})
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/logs") {
			_, _ = io.WriteString(w, "{}")
			return
		}
		if r.URL.Query().Get("follow") != "true" {
			t.Error("expected a live Docker log request")
		}
		// An idle TTY can emit a short line and keep the stream open.
		_, _ = io.WriteString(w, "ok\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(closed)
	})}
	go server.Serve(ln)
	defer server.Close()
	r := &Runner{exec: docker.NewExecutor(docker.NewClient(socket), t.TempDir(), "test")}
	payload, _ := json.Marshal(hub.FetchLogsPayload{Service: store.Service{ID: "demo", Name: "web"}, Tail: 100})
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan struct{})
	sent := make(chan hub.Envelope, 1)
	go func() {
		defer close(done)
		r.followLogs(runCtx, hub.Envelope{Type: hub.MsgFollowLogs, RequestID: "follow-1", Payload: payload}, func(env hub.Envelope) error {
			sent <- env
			return nil
		})
	}()
	select {
	case env := <-sent:
		var batch hub.LogBatchPayload
		if env.Type != hub.MsgLogBatch || env.RequestID != "follow-1" || json.Unmarshal(env.Payload, &batch) != nil ||
			batch.Done || batch.Error != "" || len(batch.Entries) != 1 || batch.Entries[0].Line != "ok" {
			t.Fatalf("unexpected agent response %s %s", env.Type, env.Payload)
		}
	case <-ctx.Done():
		t.Fatal("agent did not deliver the first line while Docker was idle")
	}
	stop()
	for _, ch := range []chan struct{}{done, closed} {
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatal("agent or Docker log request still running after unsubscribe")
		}
	}
}
