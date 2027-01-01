package ai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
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
	res, err := svc.StartSessionMessage(reqCtx, u, sess.ID, "hello", nil, PageContext{Path: "/nodes", Lang: "zh"})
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

	if _, err := svc.StartSessionMessage(ctx, u, sess.ID, "long task", nil, PageContext{}); err != nil {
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
	if _, err := svc.StartSessionMessage(ctx, u, sess.ID, "stream", nil, PageContext{}); err != nil {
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

func TestSessionInterleavedBlocksPreserveChronologicalOrder(t *testing.T) {
	var round int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		n := atomic.AddInt32(&round, 1)
		if n == 1 {
			// Round 1: reasoning -> interim explanation -> tool call
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"Checking projects first.\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"我先帮你查看当前项目列表。\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_proj_1\",\"type\":\"function\",\"function\":{\"name\":\"list_projects\",\"arguments\":\"{}\"}}]}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"finish_reason\":\"tool_calls\",\"delta\":{}}]}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		} else {
			// Round 2: final summary after tool execution
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"查询完成，目前暂无项目。\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"finish_reason\":\"stop\",\"delta\":{}}]}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		}
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	svc, st, u := newTestService(t)
	ctx := context.Background()
	if err := svc.SaveConfig(ctx, Config{Provider: "custom", BaseURL: srv.URL, APIKey: "test", Model: "mock"}); err != nil {
		t.Fatalf("save config: %v", err)
	}
	sess, err := svc.CreateSession(ctx, u, PageContext{Path: "/projects", Lang: "zh"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if _, err := svc.StartSessionMessage(ctx, u, sess.ID, "帮我看看有哪些项目", nil, PageContext{Path: "/projects", Lang: "zh"}); err != nil {
		t.Fatalf("start message: %v", err)
	}

	detail := waitNotRunning(t, svc, u, sess.ID)
	if len(detail.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(detail.Messages))
	}
	verifyBlocks := func(label string, msg store.AIMessage) {
		t.Helper()
		if len(msg.Blocks) != 4 {
			t.Fatalf("%s: expected 4 ordered blocks (thinking, text, tool, text), got %d: %+v", label, len(msg.Blocks), msg.Blocks)
		}
		if msg.Blocks[0].Type != "thinking" || msg.Blocks[0].Content != "Checking projects first." {
			t.Fatalf("%s: block[0] mismatch: %+v", label, msg.Blocks[0])
		}
		if msg.Blocks[1].Type != "text" || msg.Blocks[1].Content != "我先帮你查看当前项目列表。" {
			t.Fatalf("%s: block[1] mismatch: %+v", label, msg.Blocks[1])
		}
		if msg.Blocks[2].Type != "tool" || msg.Blocks[2].Tool == nil {
			t.Fatalf("%s: block[2] expected tool block, got %+v", label, msg.Blocks[2])
		}
		if msg.Blocks[2].Tool.ID != "call_proj_1" || msg.Blocks[2].Tool.Name != "list_projects" || msg.Blocks[2].Tool.Status != "success" {
			t.Fatalf("%s: block[2].Tool mismatch: %+v", label, msg.Blocks[2].Tool)
		}
		if msg.Blocks[3].Type != "text" || msg.Blocks[3].Content != "查询完成，目前暂无项目。" {
			t.Fatalf("%s: block[3] mismatch: %+v", label, msg.Blocks[3])
		}
	}

	// Verify both live snapshot and direct DB reload preserve exact chronological order.
	verifyBlocks("live", detail.Messages[1])
	persisted, err := st.ListAIMessages(ctx, sess.ID)
	if err != nil || len(persisted) != 2 {
		t.Fatalf("list persisted messages: err=%v len=%d", err, len(persisted))
	}
	verifyBlocks("persisted", persisted[1])
}

func TestValidateAttachmentsAndMultimodalFormatting(t *testing.T) {
	tinyPNG := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})

	// Valid image + text attachment
	clean, err := ValidateAttachments([]store.AIAttachment{
		{Name: "dir/screenshot.png", MimeType: "image/png", Kind: "image", DataURL: tinyPNG},
		{Name: "docker-compose.yml", MimeType: "text/yaml", Kind: "text", Text: "services:\n  web:\n    image: nginx:alpine\n"},
	})
	if err != nil {
		t.Fatalf("validate valid attachments: %v", err)
	}
	if len(clean) != 2 {
		t.Fatalf("expected 2 attachments, got %d", len(clean))
	}
	if clean[0].Name != "screenshot.png" || clean[0].Kind != "image" || clean[0].Size != 8 {
		t.Fatalf("unexpected sanitized image attachment: %+v", clean[0])
	}
	if clean[1].Kind != "text" || clean[1].Truncated {
		t.Fatalf("unexpected sanitized text attachment: %+v", clean[1])
	}

	// Text-only attachment must produce plain string for OpenAI compatibility (DeepSeek/Ollama/etc.)
	textOnlyContent := buildOpenAIUserContent("请检查配置", []store.AIAttachment{clean[1]}, true)
	strContent, ok := textOnlyContent.(string)
	if !ok {
		t.Fatalf("expected plain string for text-only OpenAI content, got %T", textOnlyContent)
	}
	if !strings.Contains(strContent, "[Attached file: docker-compose.yml") || !strings.Contains(strContent, "```yaml") {
		t.Fatalf("expected fenced yaml attachment in content, got %q", strContent)
	}

	// Multimodal OpenAI content with image + text
	multiOpenAI := buildOpenAIUserContent("分析报错截图", clean, true)
	parts, ok := multiOpenAI.([]map[string]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("expected 2 OpenAI multipart parts, got %T %+v", multiOpenAI, multiOpenAI)
	}
	if parts[0]["type"] != "text" || parts[1]["type"] != "image_url" {
		t.Fatalf("unexpected OpenAI part types: %+v", parts)
	}

	// Multimodal Anthropic content with base64 image block + text block
	multiAnthropic := buildAnthropicUserContent("分析报错截图", clean, true)
	aBlocks, ok := multiAnthropic.([]map[string]any)
	if !ok || len(aBlocks) != 2 {
		t.Fatalf("expected 2 Anthropic content blocks, got %T %+v", multiAnthropic, multiAnthropic)
	}
	if aBlocks[0]["type"] != "image" || aBlocks[1]["type"] != "text" {
		t.Fatalf("unexpected Anthropic block types: %+v", aBlocks)
	}

	// Older turns with includeImages=false degrade to placeholder text
	degraded := buildOpenAIUserContent("历史消息", []store.AIAttachment{clean[0]}, false)
	degradedStr, ok := degraded.(string)
	if !ok || !strings.Contains(degradedStr, "[Image attachment previously sent: screenshot.png (image/png)]") {
		t.Fatalf("expected degraded image placeholder, got %T %q", degraded, degradedStr)
	}

	// Oversized text gets truncated rather than rejected
	bigText := strings.Repeat("a", MaxTextAttachmentRunes+100)
	truncRes, err := ValidateAttachments([]store.AIAttachment{{Name: "app.log", Kind: "text", Text: bigText}})
	if err != nil {
		t.Fatalf("unexpected error on oversized text: %v", err)
	}
	if !truncRes[0].Truncated || len([]rune(truncRes[0].Text)) != MaxTextAttachmentRunes {
		t.Fatalf("expected truncated text of %d runes, got truncated=%v len=%d", MaxTextAttachmentRunes, truncRes[0].Truncated, len([]rune(truncRes[0].Text)))
	}

	// Reject >5 attachments
	tooMany := make([]store.AIAttachment, MaxAttachmentsPerMessage+1)
	for i := range tooMany {
		tooMany[i] = store.AIAttachment{Name: fmt.Sprintf("f%d.txt", i), Kind: "text", Text: "ok"}
	}
	if _, err := ValidateAttachments(tooMany); err == nil {
		t.Fatalf("expected error for >%d attachments", MaxAttachmentsPerMessage)
	}

	// Reject unsupported image MIME
	svg := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte("<svg/>"))
	if _, err := ValidateAttachments([]store.AIAttachment{{Name: "a.svg", Kind: "image", DataURL: svg}}); err == nil {
		t.Fatalf("expected error for unsupported image/svg+xml")
	}

	// Reject binary NUL bytes in text attachment
	if _, err := ValidateAttachments([]store.AIAttachment{{Name: "bin.dat", Kind: "text", Text: "abc\x00def"}}); err == nil {
		t.Fatalf("expected error for binary NUL bytes in text attachment")
	}
}

func TestSessionAttachmentOnlyMessagePersistsAndSendsMultimodalPayload(t *testing.T) {
	tinyPNG := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})

	var mu sync.Mutex
	var capturedBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		capturedBody = body
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"已收到截图和日志。\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	svc, st, u := newTestService(t)
	ctx := context.Background()
	if err := svc.SaveConfig(ctx, Config{Provider: "custom", BaseURL: srv.URL, APIKey: "test", Model: "gpt-4o-mini"}); err != nil {
		t.Fatalf("save config: %v", err)
	}
	sess, err := svc.CreateSession(ctx, u, PageContext{Path: "/", Lang: "zh"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	atts := []store.AIAttachment{
		{Name: "error.png", MimeType: "image/png", Kind: "image", DataURL: tinyPNG},
		{Name: "nginx.log", MimeType: "text/plain", Kind: "text", Text: "502 Bad Gateway"},
	}
	res, err := svc.StartSessionMessage(ctx, u, sess.ID, "", atts, PageContext{Path: "/", Lang: "zh"})
	if err != nil {
		t.Fatalf("start attachment-only message: %v", err)
	}
	if res.Session.Title != "[附件] error.png" {
		t.Fatalf("expected fallback attachment title, got %q", res.Session.Title)
	}

	detail := waitNotRunning(t, svc, u, sess.ID)
	if len(detail.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(detail.Messages))
	}
	if len(detail.Messages[0].Attachments) != 2 {
		t.Fatalf("expected 2 persisted user attachments, got %d", len(detail.Messages[0].Attachments))
	}

	// Verify DB reload preserves attachments
	persisted, err := st.ListAIMessages(ctx, sess.ID)
	if err != nil || len(persisted[0].Attachments) != 2 {
		t.Fatalf("expected 2 DB-persisted attachments, err=%v got=%d", err, len(persisted[0].Attachments))
	}

	// Verify OpenAI request payload received multipart array with text + image_url
	mu.Lock()
	body := capturedBody
	mu.Unlock()
	rawMsgs, ok := body["messages"].([]any)
	if !ok || len(rawMsgs) < 2 {
		t.Fatalf("expected messages in captured OpenAI payload, got %+v", body["messages"])
	}
	userPayload, _ := rawMsgs[len(rawMsgs)-1].(map[string]any)
	parts, ok := userPayload["content"].([]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("expected multipart content array of 2 parts, got %T %+v", userPayload["content"], userPayload["content"])
	}
	part0, _ := parts[0].(map[string]any)
	part1, _ := parts[1].(map[string]any)
	if part0["type"] != "text" || !strings.Contains(fmt.Sprint(part0["text"]), "502 Bad Gateway") {
		t.Fatalf("expected text part with log attachment, got %+v", part0)
	}
	if part1["type"] != "image_url" {
		t.Fatalf("expected image_url part, got %+v", part1)
	}
}

func TestSessionRetriesTransientUpstreamFailureBeforeOutput(t *testing.T) {
	var attempts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&attempts, 1)
		if n == 1 {
			http.Error(w, "upstream gateway timeout", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"重试后成功恢复\"},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	svc, _, u := newTestService(t)
	ctx := context.Background()
	if err := svc.SaveConfig(ctx, Config{Provider: "custom", BaseURL: srv.URL, APIKey: "test", Model: "mock"}); err != nil {
		t.Fatalf("save config: %v", err)
	}
	sess, err := svc.CreateSession(ctx, u, PageContext{Lang: "zh"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if _, err := svc.StartSessionMessage(ctx, u, sess.ID, "测试瞬断重试", nil, PageContext{Lang: "zh"}); err != nil {
		t.Fatalf("start: %v", err)
	}

	detail := waitNotRunning(t, svc, u, sess.ID)
	last := detail.Messages[len(detail.Messages)-1]
	if last.Status != "done" || last.Content != "重试后成功恢复" {
		t.Fatalf("expected retry success, got status=%q content=%q error=%q", last.Status, last.Content, last.Error)
	}
	if got := atomic.LoadInt32(&attempts); got != 2 {
		t.Fatalf("expected 2 attempts, got %d", got)
	}
}

func TestSessionAutoContinuesOnLengthLimitAndSurfacesInlineSSEError(t *testing.T) {
	t.Run("auto-continues on finish_reason=length", func(t *testing.T) {
		var calls int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := atomic.AddInt32(&calls, 1)
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			if n == 1 {
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"第一段内容，\"},\"finish_reason\":\"length\"}]}\n\n")
				fmt.Fprint(w, "data: [DONE]\n\n")
			} else {
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"第二段续写完成。\"},\"finish_reason\":\"stop\"}]}\n\n")
				fmt.Fprint(w, "data: [DONE]\n\n")
			}
			if flusher != nil {
				flusher.Flush()
			}
		}))
		defer srv.Close()

		svc, _, u := newTestService(t)
		ctx := context.Background()
		_ = svc.SaveConfig(ctx, Config{Provider: "custom", BaseURL: srv.URL, APIKey: "test", Model: "mock"})
		sess, _ := svc.CreateSession(ctx, u, PageContext{Lang: "zh"})
		if _, err := svc.StartSessionMessage(ctx, u, sess.ID, "生成长报告", nil, PageContext{Lang: "zh"}); err != nil {
			t.Fatalf("start: %v", err)
		}
		detail := waitNotRunning(t, svc, u, sess.ID)
		last := detail.Messages[len(detail.Messages)-1]
		if last.Status != "done" || last.Content != "第一段内容，第二段续写完成。" {
			t.Fatalf("expected stitched continuation, got status=%q content=%q error=%q", last.Status, last.Content, last.Error)
		}
		if atomic.LoadInt32(&calls) != 2 {
			t.Fatalf("expected 2 LLM calls, got %d", atomic.LoadInt32(&calls))
		}
	})

	t.Run("surfaces inline SSE error instead of silent stop", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			fmt.Fprint(w, "data: {\"error\":{\"type\":\"server_error\",\"message\":\"upstream quota exceeded\"}}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		}))
		defer srv.Close()

		svc, _, u := newTestService(t)
		ctx := context.Background()
		_ = svc.SaveConfig(ctx, Config{Provider: "custom", BaseURL: srv.URL, APIKey: "test", Model: "mock"})
		sess, _ := svc.CreateSession(ctx, u, PageContext{Lang: "zh"})
		if _, err := svc.StartSessionMessage(ctx, u, sess.ID, "test inline error", nil, PageContext{Lang: "zh"}); err != nil {
			t.Fatalf("start: %v", err)
		}
		detail := waitNotRunning(t, svc, u, sess.ID)
		last := detail.Messages[len(detail.Messages)-1]
		if last.Status != "error" || !strings.Contains(last.Error, "upstream quota exceeded") {
			t.Fatalf("expected inline error surfaced, got status=%q error=%q", last.Status, last.Error)
		}
	})
}

func TestSessionBroadcastsToMultipleConcurrentSubscribers(t *testing.T) {
	srv := httptest.NewServer(sseHandler([]string{"1", "2", "3", "4", "5"}, 40*time.Millisecond))
	defer srv.Close()

	svc, _, u := newTestService(t)
	ctx := context.Background()
	_ = svc.SaveConfig(ctx, Config{Provider: "custom", BaseURL: srv.URL, APIKey: "test", Model: "mock"})
	sess, _ := svc.CreateSession(ctx, u, PageContext{})
	if _, err := svc.StartSessionMessage(ctx, u, sess.ID, "broadcast", nil, PageContext{}); err != nil {
		t.Fatalf("start: %v", err)
	}

	var wg sync.WaitGroup
	results := make([]string, 2)
	errs := make([]error, 2)
	subCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			var sb strings.Builder
			errs[idx] = svc.SubscribeSession(subCtx, u, sess.ID, 0, func(evt StreamEvent) {
				if evt.Type == "delta" {
					sb.WriteString(evt.Content)
				}
			}, nil)
			results[idx] = sb.String()
		}(i)
	}
	wg.Wait()

	for i := 0; i < 2; i++ {
		if errs[i] != nil {
			t.Fatalf("subscriber %d failed: %v", i, errs[i])
		}
		if results[i] != "12345" {
			t.Fatalf("subscriber %d got %q, want 12345", i, results[i])
		}
	}
}

func TestSessionPreservesReasoningAndDuplicateIndexToolCalls(t *testing.T) {
	var round int32
	var mu sync.Mutex
	var round2Messages []any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := atomic.AddInt32(&round, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		if n == 1 {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"plan step\"}}]}\n\n")
			// Two parallel tool calls both reporting index=0 (as some Gemini-compatible gateways do)
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_a\",\"type\":\"function\",\"function\":{\"name\":\"list_projects\",\"arguments\":\"{}\"}},{\"index\":0,\"id\":\"call_b\",\"type\":\"function\",\"function\":{\"name\":\"list_alerts\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		} else {
			mu.Lock()
			round2Messages, _ = body["messages"].([]any)
			mu.Unlock()
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"全部完成\"},\"finish_reason\":\"stop\"}]}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		}
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	svc, _, u := newTestService(t)
	ctx := context.Background()
	_ = svc.SaveConfig(ctx, Config{Provider: "deepseek", BaseURL: srv.URL, APIKey: "test", Model: "deepseek-reasoner"})
	sess, _ := svc.CreateSession(ctx, u, PageContext{Lang: "zh"})
	if _, err := svc.StartSessionMessage(ctx, u, sess.ID, "检查项目和告警", nil, PageContext{Lang: "zh"}); err != nil {
		t.Fatalf("start: %v", err)
	}

	detail := waitNotRunning(t, svc, u, sess.ID)
	last := detail.Messages[len(detail.Messages)-1]
	if last.Status != "done" || last.Content != "全部完成" {
		t.Fatalf("expected done, got status=%q content=%q error=%q", last.Status, last.Content, last.Error)
	}
	if len(last.Tools) != 2 || last.Tools[0].Name != "list_projects" || last.Tools[1].Name != "list_alerts" {
		t.Fatalf("expected 2 distinct tools, got %+v", last.Tools)
	}

	mu.Lock()
	msgs := round2Messages
	mu.Unlock()
	foundReasoning := false
	for _, raw := range msgs {
		m, _ := raw.(map[string]any)
		if m["role"] == "assistant" && m["reasoning_content"] == "plan step" {
			foundReasoning = true
		}
	}
	if !foundReasoning {
		t.Fatalf("expected reasoning_content echoed on assistant tool_calls message, got %+v", msgs)
	}
}
