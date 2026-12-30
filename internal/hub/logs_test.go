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
	// Closing the previous tab before it subscribed must leave the connection
	// usable for the next tab, and must not send a stale follow command.
	closedCtx, closeTab := context.WithCancel(ctx)
	closeTab()
	if err := h.FollowServiceLogs(closedCtx, &store.Service{NodeID: id}, "stale", 200, func(docker.LogEntry) {}); err != context.Canceled {
		t.Fatalf("already cancelled tab: %v", err)
	}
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

func TestLegacyAgentLogPolling(t *testing.T) {
	h, _, id, token, server := setupTestHub(t)
	conn := dialTestAgent(t, server, token, http.Header{HeaderAgentCapabilities: {MsgFetchLogs}})
	waitForOnline(t, h, id)
	if h.SupportsTaskLogs(id) {
		t.Fatal("legacy agent should not offer individual task logs")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	var got []string
	go func() {
		done <- h.FollowServiceLogs(runCtx, &store.Service{NodeID: id}, "", 3, func(row docker.LogEntry) {
			got = append(got, row.Line)
			if row.Line == "next" {
				stop()
			}
		})
	}()
	for _, lines := range [][]string{{"start", "same", "same"}, {"same", "same", "next"}} {
		var env Envelope
		for {
			if err := wsjson.Read(ctx, conn, &env); err != nil {
				t.Fatal(err)
			}
			if env.Type != MsgSyncRoutes {
				break
			}
		}
		if env.Type != MsgFetchLogs {
			t.Fatalf("unexpected command for a legacy agent: %s", env.Type)
		}
		raw, _ := json.Marshal(CommandResultPayload{OK: true, Lines: lines})
		if err := wsjson.Write(ctx, conn, Envelope{Type: MsgCommandResult, RequestID: env.RequestID, Payload: raw}); err != nil {
			t.Fatal(err)
		}
	}
	if err := <-done; err != context.Canceled || !slices.Equal(got, []string{"start", "same", "same", "next"}) {
		t.Fatalf("polled logs %v, err %v", got, err)
	}
}
