package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket/wsjson"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

func TestLegacyLogOverlap(t *testing.T) {
	for _, c := range []struct{ previous, current, want []string }{
		{nil, []string{"a", "b"}, []string{"a", "b"}},
		{[]string{"a", "b"}, []string{"a", "b"}, nil},
		{[]string{"a", "b", "b"}, []string{"b", "b", "c"}, []string{"c"}},
		{[]string{"a", "b"}, []string{"a", "b", "b"}, []string{"b"}},
		{[]string{"a", "b"}, []string{"c", "d"}, []string{"c", "d"}},
	} {
		if got := newLogLines(c.previous, c.current); !slices.Equal(got, c.want) {
			t.Fatalf("newLogLines(%v,%v)=%v, want %v", c.previous, c.current, got, c.want)
		}
	}
}

func TestRemoteLogStreamAndCancellation(t *testing.T) {
	h, _, id, token, server := setupTestHub(t)
	conn := dialTestAgent(t, server, token, http.Header{HeaderAgentCapabilities: {MsgFollowLogs}})
	waitForOnline(t, h, id)
	if !h.SupportsTaskLogs(id) {
		t.Fatal("log stream capability missing")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	got := make(chan docker.LogEntry, 4)
	done := make(chan error, 1)
	go func() {
		done <- h.FollowServiceLogs(runCtx, &store.Service{ID: "demo", NodeID: id}, "task-1", 500, func(row docker.LogEntry) { got <- row })
	}()
	read := func() Envelope {
		t.Helper()
		for {
			var env Envelope
			if err := wsjson.Read(ctx, conn, &env); err != nil {
				t.Fatal(err)
			}
			if env.Type != MsgSyncRoutes {
				return env
			}
		}
	}
	open := read()
	var p FetchLogsPayload
	if open.Type != MsgFollowLogs || open.RequestID == "" || json.Unmarshal(open.Payload, &p) != nil || p.TaskID != "task-1" || p.Tail != 500 || p.Service.ID != "demo" {
		t.Fatalf("bad follow request %+v %+v", open, p)
	}
	for _, line := range []string{"first", "next"} {
		payload, _ := json.Marshal(LogBatchPayload{Entries: []docker.LogEntry{{Line: line, Stream: "stdout"}}})
		if err := wsjson.Write(ctx, conn, Envelope{RequestID: open.RequestID, Type: MsgLogBatch, Payload: payload}); err != nil {
			t.Fatal(err)
		}
		select {
		case row := <-got:
			if row.Line != line || row.Stream != "stdout" {
				t.Fatalf("unexpected row %+v", row)
			}
		case <-ctx.Done():
			t.Fatal("timed out receiving a live log")
		}
	}
	stop()
	closeMsg := read()
	if closeMsg.Type != MsgStopLogs || closeMsg.RequestID != open.RequestID {
		t.Fatalf("unexpected close %+v", closeMsg)
	}
	if err := <-done; err != context.Canceled {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
