package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/tinypass/tinypass/internal/store"
)

var (
	// ErrSessionNotFound is returned when a session does not exist or belongs to another user.
	ErrSessionNotFound = errors.New("ai session not found")
	// ErrSessionBusy is returned when a session already has a running task.
	ErrSessionBusy = errors.New("上一条指令仍在执行中，请稍候或先停止当前任务")
	// ErrAIConfigMissing is returned when the AI model is not configured.
	ErrAIConfigMissing = errors.New("AI 助手尚未配置模型与 API Key，请先完成配置")
)

// SessionDetail is the full snapshot returned when opening a session.
type SessionDetail struct {
	Session  store.AISession   `json:"session"`
	Messages []store.AIMessage `json:"messages"`
	Running  bool              `json:"running"`
	Cursor   int64             `json:"cursor"`
}

// SessionSendResult is returned immediately after a message is accepted; the
// assistant task keeps running in the background regardless of the connection.
type SessionSendResult struct {
	Session          store.AISession `json:"session"`
	UserMessage      store.AIMessage `json:"user_message"`
	AssistantMessage store.AIMessage `json:"assistant_message"`
	Running          bool            `json:"running"`
	Cursor           int64           `json:"cursor"`
}

type activeRun struct {
	sessionID string
	messageID string
	ctx       context.Context
	cancel    context.CancelFunc
	doneCh    chan struct{}
	doneOnce  sync.Once

	mu       sync.Mutex
	notifyCh chan struct{} // closed & recreated on every publish/finish so all concurrent subscribers wake up
	events   []StreamEvent
	nextSeq  int64
	done     bool
	message  store.AIMessage
}

func (r *activeRun) broadcastLocked() {
	if r.notifyCh != nil {
		close(r.notifyCh)
	}
	r.notifyCh = make(chan struct{})
}

func (r *activeRun) isDone() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.done
}

func (r *activeRun) finish() {
	r.mu.Lock()
	r.done = true
	r.broadcastLocked()
	r.mu.Unlock()
	r.doneOnce.Do(func() { close(r.doneCh) })
}

func cloneAIMessage(m store.AIMessage) store.AIMessage {
	cp := m
	if len(m.Tools) > 0 {
		cp.Tools = append([]store.AIToolTrace(nil), m.Tools...)
	}
	if len(m.Blocks) > 0 {
		cp.Blocks = make([]store.AIMessageBlock, len(m.Blocks))
		for i, blk := range m.Blocks {
			bc := blk
			if blk.Tool != nil {
				tc := *blk.Tool
				bc.Tool = &tc
			}
			cp.Blocks[i] = bc
		}
	}
	if len(m.Attachments) > 0 {
		cp.Attachments = append([]store.AIAttachment(nil), m.Attachments...)
	}
	return cp
}

func (r *activeRun) snapshotMessage() store.AIMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	return cloneAIMessage(r.message)
}

func (r *activeRun) publish(evt StreamEvent) {
	r.mu.Lock()
	r.nextSeq++
	evt.Seq = r.nextSeq
	evt.MessageID = r.messageID
	applyStreamEvent(&r.message, evt)
	r.events = append(r.events, evt)
	r.broadcastLocked()
	r.mu.Unlock()
}

func applyStreamEvent(m *store.AIMessage, evt StreamEvent) {
	switch evt.Type {
	case "delta":
		if evt.Content == "" {
			return
		}
		if len(m.Blocks) > 0 && m.Blocks[len(m.Blocks)-1].Type == "text" {
			m.Blocks[len(m.Blocks)-1].Content += evt.Content
			m.Content += evt.Content
		} else {
			if m.Content != "" && !strings.HasSuffix(m.Content, "\n") {
				m.Content += "\n\n"
			}
			m.Content += evt.Content
			m.Blocks = append(m.Blocks, store.AIMessageBlock{
				Type:    "text",
				Content: evt.Content,
			})
		}
	case "thinking":
		if evt.Content == "" {
			return
		}
		m.Thinking += evt.Content
		if len(m.Blocks) > 0 && m.Blocks[len(m.Blocks)-1].Type == "thinking" {
			m.Blocks[len(m.Blocks)-1].Content += evt.Content
		} else {
			m.Blocks = append(m.Blocks, store.AIMessageBlock{
				Type:    "thinking",
				Content: evt.Content,
			})
		}
	case "tool_start":
		id := evt.ToolID
		if id == "" {
			id = fmt.Sprintf("tool-%d", len(m.Tools)+1)
		}
		args := map[string]any(nil)
		if len(evt.Arguments) > 0 {
			args = make(map[string]any, len(evt.Arguments))
			for k, v := range evt.Arguments {
				args[k] = v
			}
		}
		trace := store.AIToolTrace{
			ID:        id,
			Name:      evt.ToolName,
			Arguments: args,
			Status:    "running",
		}
		m.Tools = append(m.Tools, trace)
		traceCopy := trace
		m.Blocks = append(m.Blocks, store.AIMessageBlock{
			Type: "tool",
			Tool: &traceCopy,
		})
	case "tool_result":
		status := "success"
		if evt.IsError {
			status = "error"
		}
		matched := false
		for i := range m.Tools {
			if evt.ToolID != "" && m.Tools[i].ID == evt.ToolID {
				m.Tools[i].Result = evt.Result
				m.Tools[i].Status = status
				m.Tools[i].DurationMs = evt.DurationMs
				matched = true
				break
			}
		}
		if !matched {
			for i := len(m.Tools) - 1; i >= 0; i-- {
				if m.Tools[i].Status == "running" {
					m.Tools[i].Result = evt.Result
					m.Tools[i].Status = status
					m.Tools[i].DurationMs = evt.DurationMs
					break
				}
			}
		}
		blockMatched := false
		for i := range m.Blocks {
			if m.Blocks[i].Type == "tool" && m.Blocks[i].Tool != nil && evt.ToolID != "" && m.Blocks[i].Tool.ID == evt.ToolID {
				m.Blocks[i].Tool.Result = evt.Result
				m.Blocks[i].Tool.Status = status
				m.Blocks[i].Tool.DurationMs = evt.DurationMs
				blockMatched = true
				break
			}
		}
		if !blockMatched {
			for i := len(m.Blocks) - 1; i >= 0; i-- {
				if m.Blocks[i].Type == "tool" && m.Blocks[i].Tool != nil && m.Blocks[i].Tool.Status == "running" {
					m.Blocks[i].Tool.Result = evt.Result
					m.Blocks[i].Tool.Status = status
					m.Blocks[i].Tool.DurationMs = evt.DurationMs
					break
				}
			}
		}
	case "error":
		m.Error = evt.Content
	}
}

func (s *Service) getRun(sessionID string) *activeRun {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runs[sessionID]
}

func (s *Service) persistMessage(m *store.AIMessage) {
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 100 * time.Millisecond)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := s.store.UpdateAIMessage(ctx, m)
		cancel()
		if err == nil {
			return
		}
	}
}

func (s *Service) persistRunMessage(run *activeRun) {
	msg := run.snapshotMessage()
	s.persistMessage(&msg)
}

func truncateTitle(s string, limit int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if s == "" {
		return "新对话"
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit]) + "…"
}

// CreateSession creates an empty chat session owned by the user.
func (s *Service) CreateSession(ctx context.Context, u *store.User, page PageContext) (*store.AISession, error) {
	raw, _ := json.Marshal(page)
	sess := &store.AISession{
		UserID:      u.ID,
		Title:       "",
		ContextJSON: string(raw),
	}
	if err := s.store.CreateAISession(ctx, sess); err != nil {
		return nil, err
	}
	return sess, nil
}

// ListSessions lists the user's sessions with live running state.
func (s *Service) ListSessions(ctx context.Context, u *store.User) ([]store.AISession, error) {
	list, err := s.store.ListAISessions(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if run := s.getRun(list[i].ID); run != nil && !run.isDone() {
			list[i].Running = true
		}
	}
	return list, nil
}

// GetSession returns a session with its messages. Active background tasks are
// merged in-memory so reconnecting clients see the latest partial output.
func (s *Service) GetSession(ctx context.Context, u *store.User, id string) (*SessionDetail, error) {
	sess, err := s.store.GetAISession(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrSessionNotFound
		}
		return nil, err
	}
	if sess.UserID != u.ID {
		return nil, ErrSessionNotFound
	}
	msgs, err := s.store.ListAIMessages(ctx, id)
	if err != nil {
		return nil, err
	}
	detail := &SessionDetail{Session: *sess, Messages: msgs}
	if run := s.getRun(id); run != nil {
		run.mu.Lock()
		live := cloneAIMessage(run.message)
		cursor := run.nextSeq
		running := !run.done
		run.mu.Unlock()
		for i := range detail.Messages {
			if detail.Messages[i].ID == run.messageID {
				detail.Messages[i] = live
				break
			}
		}
		detail.Running = running
		detail.Cursor = cursor
	}
	if !detail.Running {
		// Reconcile messages left in "running" state by a previous process crash/restart.
		for i := range detail.Messages {
			m := &detail.Messages[i]
			if m.Role == "assistant" && m.Status == "running" {
				m.Status = "error"
				if m.Error == "" {
					m.Error = "任务因服务重启或中断而停止"
				}
				s.persistMessage(m)
			}
		}
	}
	return detail, nil
}

// DeleteSession stops any active task and removes the session.
func (s *Service) DeleteSession(ctx context.Context, u *store.User, id string) error {
	sess, err := s.store.GetAISession(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrSessionNotFound
		}
		return err
	}
	if sess.UserID != u.ID {
		return ErrSessionNotFound
	}
	if run := s.getRun(id); run != nil {
		run.cancel()
	}
	return s.store.DeleteAISession(ctx, id, u.ID)
}

// StartSessionMessage persists the user message (with optional attachments), creates the assistant message
// and starts a background task that is independent of the HTTP request/connection.
func (s *Service) StartSessionMessage(ctx context.Context, u *store.User, sessionID, content string, attachments []store.AIAttachment, page PageContext) (*SessionSendResult, error) {
	cfg := s.LoadConfig(ctx)
	if cfg.BaseURL == "" || cfg.Model == "" || (cfg.APIKey == "" && cfg.Provider != "ollama") {
		return nil, ErrAIConfigMissing
	}
	cleanAtts, err := ValidateAttachments(attachments)
	if err != nil {
		return nil, err
	}
	content = strings.TrimSpace(content)
	if content == "" && len(cleanAtts) == 0 {
		return nil, errors.New("消息内容或附件不能同时为空")
	}

	sess, err := s.store.GetAISession(ctx, sessionID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrSessionNotFound
		}
		return nil, err
	}
	if sess.UserID != u.ID {
		return nil, ErrSessionNotFound
	}
	if run := s.getRun(sessionID); run != nil && !run.isDone() {
		return nil, ErrSessionBusy
	}

	title := sess.Title
	if strings.TrimSpace(title) == "" {
		if content != "" {
			title = truncateTitle(content, 48)
		} else if len(cleanAtts) > 0 {
			title = truncateTitle("[附件] "+cleanAtts[0].Name, 48)
		}
	}
	rawCtx, _ := json.Marshal(page)
	if err := s.store.UpdateAISessionMeta(ctx, sessionID, title, string(rawCtx)); err != nil {
		return nil, err
	}
	sess.Title = title
	sess.ContextJSON = string(rawCtx)

	userMsg := &store.AIMessage{
		SessionID:   sessionID,
		Role:        "user",
		Content:     content,
		Attachments: cleanAtts,
		Status:      "done",
	}
	if err := s.store.CreateAIMessage(ctx, userMsg); err != nil {
		return nil, err
	}

	// Build conversation history from persisted messages (including the new prompt & attachments).
	history, err := s.store.ListAIMessages(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	chatHistory := make([]ChatMessage, 0, len(history))
	for _, m := range history {
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		if strings.TrimSpace(m.Content) == "" && len(m.Attachments) == 0 {
			continue
		}
		chatHistory = append(chatHistory, ChatMessage{
			Role:        m.Role,
			Content:     m.Content,
			Attachments: m.Attachments,
		})
	}
	if len(chatHistory) > 20 {
		chatHistory = chatHistory[len(chatHistory)-20:]
	}

	asstMsg := &store.AIMessage{
		ID:        store.NewID(),
		SessionID: sessionID,
		Role:      "assistant",
		Content:   "",
		Status:    "running",
	}

	runCtx, cancel := context.WithCancel(context.Background())
	run := &activeRun{
		sessionID: sessionID,
		messageID: asstMsg.ID,
		ctx:       runCtx,
		cancel:    cancel,
		notifyCh:  make(chan struct{}),
		doneCh:    make(chan struct{}),
		message:   *asstMsg,
	}

	// Register the active run before inserting the running assistant row so a
	// concurrent GetSession never mistakes the brand-new row for a crashed task.
	s.mu.Lock()
	if existing, ok := s.runs[sessionID]; ok && !existing.isDone() {
		s.mu.Unlock()
		cancel()
		return nil, ErrSessionBusy
	}
	s.runs[sessionID] = run
	s.mu.Unlock()

	if err := s.store.CreateAIMessage(ctx, asstMsg); err != nil {
		s.mu.Lock()
		if s.runs[sessionID] == run {
			delete(s.runs, sessionID)
		}
		s.mu.Unlock()
		cancel()
		return nil, err
	}
	run.mu.Lock()
	run.message = *asstMsg
	run.mu.Unlock()

	go s.executeRun(run, u, cfg, page, chatHistory)

	return &SessionSendResult{
		Session:          *sess,
		UserMessage:      *userMsg,
		AssistantMessage: *asstMsg,
		Running:          true,
		Cursor:           0,
	}, nil
}

func (s *Service) executeRun(run *activeRun, u *store.User, cfg Config, page PageContext, history []ChatMessage) {
	defer run.cancel()

	sysPrompt := s.buildSystemPrompt(u, cfg, page)
	lastPersist := time.Now()
	emit := func(evt StreamEvent) {
		run.publish(evt)
		needPersist := evt.Type == "tool_start" || evt.Type == "tool_result" || evt.Type == "error"
		if !needPersist && time.Since(lastPersist) > 700*time.Millisecond {
			needPersist = true
		}
		if needPersist {
			lastPersist = time.Now()
			s.persistRunMessage(run)
		}
	}

	var err error
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				err = fmt.Errorf("AI assistant internal panic recovered: %v", rec)
			}
		}()
		err = s.runChatLoop(run.ctx, u, cfg, sysPrompt, history, emit)
	}()

	status := "done"
	if err != nil {
		if errors.Is(err, context.Canceled) {
			status = "stopped"
		} else {
			status = "error"
			emit(StreamEvent{Type: "error", Content: err.Error()})
		}
	}

	// Persist the final message before emitting "done" so a client refreshing the
	// snapshot immediately after "done" sees consistent state.
	run.mu.Lock()
	run.message.Status = status
	if run.message.Error != "" && status != "stopped" {
		status = "error"
		run.message.Status = status
	}
	finalMsg := cloneAIMessage(run.message)
	run.mu.Unlock()
	s.persistMessage(&finalMsg)
	_ = s.store.TouchAISession(context.Background(), run.sessionID)

	run.publish(StreamEvent{Type: "done"})
	run.finish()

	// Keep the finished run around briefly so late subscribers can replay its tail.
	s.mu.Lock()
	time.AfterFunc(2*time.Minute, func() {
		s.mu.Lock()
		if s.runs[run.sessionID] == run {
			delete(s.runs, run.sessionID)
		}
		s.mu.Unlock()
	})
	s.mu.Unlock()
}

// StopSession cancels the background task for a session.
func (s *Service) StopSession(ctx context.Context, u *store.User, id string) error {
	sess, err := s.store.GetAISession(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrSessionNotFound
		}
		return err
	}
	if sess.UserID != u.ID {
		return ErrSessionNotFound
	}
	run := s.getRun(id)
	if run == nil || run.isDone() {
		return nil
	}
	run.cancel()
	select {
	case <-run.doneCh:
	case <-time.After(3 * time.Second):
	case <-ctx.Done():
	}
	return nil
}

// SubscribeSession streams a run's events after the given cursor. It returns
// when the run finishes, the client disconnects, or a heartbeat tick fires.
func (s *Service) SubscribeSession(
	ctx context.Context,
	u *store.User,
	id string,
	after int64,
	onEvent func(StreamEvent),
	onHeartbeat func(),
) error {
	sess, err := s.store.GetAISession(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrSessionNotFound
		}
		return err
	}
	if sess.UserID != u.ID {
		return ErrSessionNotFound
	}
	if after < 0 {
		after = 0
	}
	run := s.getRun(id)
	if run == nil {
		onEvent(StreamEvent{Type: "done"})
		return nil
	}

	const heartbeatInterval = 10 * time.Second
	cursor := after
	timer := time.NewTimer(heartbeatInterval)
	defer timer.Stop()
	for {
		run.mu.Lock()
		var batch []StreamEvent
		for _, evt := range run.events {
			if evt.Seq > cursor {
				batch = append(batch, evt)
			}
		}
		done := run.done
		waitCh := run.notifyCh
		run.mu.Unlock()

		for _, evt := range batch {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			onEvent(evt)
			cursor = evt.Seq
		}
		if done {
			return nil
		}

		select {
		case <-waitCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(heartbeatInterval)
		case <-run.doneCh:
			// Loop around to drain any remaining tail events before returning.
		case <-timer.C:
			if onHeartbeat != nil {
				onHeartbeat()
			}
			timer.Reset(heartbeatInterval)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
