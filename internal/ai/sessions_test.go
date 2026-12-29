package ai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tinypass/tinypass/internal/config"
	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/mcp"
	"github.com/tinypass/tinypass/internal/store"
)

func newTestService(t *testing.T) (*Service, *store.Store, *store.User) {
	t.Helper()
	cipher, err := crypto.NewCipher("test-master-secret-key-32-chars-ok")
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	st, err := store.Open("", t.TempDir(), cipher)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	u := &store.User{Email: "ai@test.dev", Name: "AI Tester", PasswordHash: "x", GlobalRole: "owner"}
	if err := st.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("create user: %v", err)
	}
	eng := mcp.NewEngine(&config.Config{}, "test", st, nil, nil, nil, nil)
	svc := NewService(st, eng)
	return svc, st, u
}

func sseHandler(chunks []string, delay time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		for _, c := range chunks {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(delay):
			}
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", c)
			if flusher != nil {
				flusher.Flush()
			}
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}
}

func waitNotRunning(t *testing.T, svc *Service, u *store.User, id string) *SessionDetail {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		d, err := svc.GetSession(context.Background(), u, id)
		if err != nil {
			t.Fatalf("get session: %v", err)
		}
		if !d.Running {
			return d
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("session %s still running after timeout", id)
	return nil
}

func TestSessionContinuesAfterRequestCancel(t *testing.T) {
	srv := httptest.NewServer(sseHandler([]string{"Hello", " ", "world"}, 60*time.Millisecond))
	defer srv.Close()

	svc, _, u := newTestService(t)
	ctx := context.Background()
	if err := svc.SaveConfig(ctx, Config{Provider: "custom", BaseURL: srv.URL, APIKey: "test", Model: "mock"}); err != nil {
		t.Fatalf("save config: %v", err)
	}
	sess, err := svc.CreateSession(ctx, u, PageContext{Path: "/nodes", Lang: "zh"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	// Simulate the page closing right after sending: the initiating request context is canceled.
	reqCtx, cancel := context.WithCancel(context.Background())
	res, err := svc.StartSessionMessage(reqCtx, u, sess.ID, "hello", PageContext{Path: "/nodes", Lang: "zh"})
	if err != nil {
		t.Fatalf("start message: %v", err)
	}
	cancel()

	detail := waitNotRunning(t, svc, u, sess.ID)
	if len(detail.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(detail.Messages))
	}
	last := detail.Messages[1]
	if last.ID != res.AssistantMessage.ID || last.Role != "assistant" {
		t.Fatalf("unexpected assistant message: %+v", last)
	}
	if last.Content != "Hello world" || last.Status != "done" {
		t.Fatalf("expected completed content, got content=%q status=%q", last.Content, last.Status)
	}

	list, err := svc.ListSessions(ctx, u)
	if err != nil || len(list) != 1 {
		t.Fatalf("expected 1 session, got %d (err=%v)", len(list), err)
	}
	if list[0].Title != "hello" || list[0].Running {
		t.Fatalf("unexpected session metadata: %+v", list[0])
	}
}

func TestSessionStopPreservesPartialOutput(t *testing.T) {
	chunks := make([]string, 40)
	for i := range chunks {
		chunks[i] = "x"
	}
	srv := httptest.NewServer(sseHandler(chunks, 60*time.Millisecond))
	defer srv.Close()

	svc, _, u := newTestService(t)
	ctx := context.Background()
	_ = svc.SaveConfig(ctx, Config{Provider: "custom", BaseURL: srv.URL, APIKey: "test", Model: "mock"})
	sess, _ := svc.CreateSession(ctx, u, PageContext{})

	if _, err := svc.StartSessionMessage(ctx, u, sess.ID, "long task", PageContext{}); err != nil {
		t.Fatalf("start: %v", err)
	}
	// Wait until at least one chunk has been persisted/streamed.
	time.Sleep(220 * time.Millisecond)
	if err := svc.StopSession(ctx, u, sess.ID); err != nil {
		t.Fatalf("stop: %v", err)
	}
	detail, err := svc.GetSession(ctx, u, sess.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if detail.Running {
		t.Fatalf("expected session to stop")
	}
	last := detail.Messages[len(detail.Messages)-1]
	if last.Status != "stopped" {
		t.Fatalf("expected stopped status, got %q", last.Status)
	}
	if last.Content == "" || len(last.Content) >= len(chunks) {
		t.Fatalf("expected partial content, got %d chars", len(last.Content))
	}
}

func TestSessionReconnectReplaysEventsAfterCursor(t *testing.T) {
	srv := httptest.NewServer(sseHandler([]string{"a", "b", "c", "d", "e"}, 80*time.Millisecond))
	defer srv.Close()

	svc, _, u := newTestService(t)
	ctx := context.Background()
	_ = svc.SaveConfig(ctx, Config{Provider: "custom", BaseURL: srv.URL, APIKey: "test", Model: "mock"})
	sess, _ := svc.CreateSession(ctx, u, PageContext{})
	if _, err := svc.StartSessionMessage(ctx, u, sess.ID, "stream", PageContext{}); err != nil {
		t.Fatalf("start: %v", err)
	}
	time.Sleep(190 * time.Millisecond)

	// Snapshot the session mid-stream and reconnect from the returned cursor.
	detail, err := svc.GetSession(ctx, u, sess.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !detail.Running || detail.Cursor == 0 {
		t.Fatalf("expected running session with cursor, got running=%v cursor=%d", detail.Running, detail.Cursor)
	}
	var got strings.Builder
	doneSeen := false
	if err := svc.SubscribeSession(ctx, u, sess.ID, detail.Cursor, func(evt StreamEvent) {
		if evt.Seq <= detail.Cursor {
			t.Errorf("received event seq %d <= cursor %d", evt.Seq, detail.Cursor)
		}
		if evt.Type == "delta" {
			got.WriteString(evt.Content)
		}
		if evt.Type == "done" {
			doneSeen = true
		}
	}, nil); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if !doneSeen {
		t.Fatalf("expected done event")
	}
	final := waitNotRunning(t, svc, u, sess.ID)
	last := final.Messages[len(final.Messages)-1]
	if last.Content != "abcde" {
		t.Fatalf("expected final content abcde, got %q", last.Content)
	}
	if detail.Cursor >= 2 && got.String() == "" {
		t.Fatalf("expected replayed deltas from cursor %d", detail.Cursor)
	}
}
