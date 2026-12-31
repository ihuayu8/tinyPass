package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// ---- AI Assistant persistent sessions & messages ----

// CreateAISession inserts a new chat session owned by a user.
func (s *Store) CreateAISession(ctx context.Context, sess *AISession) error {
	now := time.Now().Unix()
	if sess.ID == "" {
		sess.ID = NewID()
	}
	if sess.ContextJSON == "" {
		sess.ContextJSON = "{}"
	}
	sess.CreatedAt = now
	sess.UpdatedAt = now
	_, err := s.exec(ctx,
		`INSERT INTO ai_sessions (id, user_id, title, context_json, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		sess.ID, sess.UserID, sess.Title, sess.ContextJSON, sess.CreatedAt, sess.UpdatedAt,
	)
	return err
}

// GetAISession returns a session by id (ownership is checked by callers).
func (s *Store) GetAISession(ctx context.Context, id string) (*AISession, error) {
	var sess AISession
	err := s.queryRow(ctx,
		`SELECT id, user_id, title, context_json, created_at, updated_at FROM ai_sessions WHERE id = ?`,
		id,
	).Scan(&sess.ID, &sess.UserID, &sess.Title, &sess.ContextJSON, &sess.CreatedAt, &sess.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &sess, nil
}

// ListAISessions returns a user's sessions ordered by most recently updated.
func (s *Store) ListAISessions(ctx context.Context, userID string) ([]AISession, error) {
	rows, err := s.query(ctx,
		`SELECT s.id, s.user_id, s.title, s.context_json, s.created_at, s.updated_at,
		        (SELECT COUNT(*) FROM ai_messages m WHERE m.session_id = s.id) AS message_count
		 FROM ai_sessions s
		 WHERE s.user_id = ?
		 ORDER BY s.updated_at DESC, s.created_at DESC
		 LIMIT 100`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AISession, 0)
	for rows.Next() {
		var sess AISession
		if err := rows.Scan(&sess.ID, &sess.UserID, &sess.Title, &sess.ContextJSON, &sess.CreatedAt, &sess.UpdatedAt, &sess.MessageCount); err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

// UpdateAISessionMeta updates title/context and bumps updated_at.
func (s *Store) UpdateAISessionMeta(ctx context.Context, id, title, contextJSON string) error {
	now := time.Now().Unix()
	_, err := s.exec(ctx,
		`UPDATE ai_sessions SET title = CASE WHEN title = '' THEN ? ELSE title END,
		        context_json = CASE WHEN ? = '' THEN context_json ELSE ? END,
		        updated_at = ?
		 WHERE id = ?`,
		title, contextJSON, contextJSON, now, id,
	)
	return err
}

// TouchAISession bumps updated_at for ordering.
func (s *Store) TouchAISession(ctx context.Context, id string) error {
	_, err := s.exec(ctx, `UPDATE ai_sessions SET updated_at = ? WHERE id = ?`, time.Now().Unix(), id)
	return err
}

// DeleteAISession removes a session owned by userID (messages cascade).
func (s *Store) DeleteAISession(ctx context.Context, id, userID string) error {
	_, err := s.exec(ctx, `DELETE FROM ai_sessions WHERE id = ? AND user_id = ?`, id, userID)
	return err
}

// CreateAIMessage appends a message assigning the next per-session sequence number.
func (s *Store) CreateAIMessage(ctx context.Context, m *AIMessage) error {
	now := time.Now().Unix()
	if m.ID == "" {
		m.ID = NewID()
	}
	if m.Status == "" {
		m.Status = "done"
	}
	var maxSeq int64
	if err := s.queryRow(ctx, `SELECT COALESCE(MAX(seq), 0) FROM ai_messages WHERE session_id = ?`, m.SessionID).Scan(&maxSeq); err != nil {
		return err
	}
	m.Seq = maxSeq + 1
	m.CreatedAt = now
	m.UpdatedAt = now
	toolsJSON := "[]"
	if len(m.Tools) > 0 {
		if raw, err := json.Marshal(m.Tools); err == nil {
			toolsJSON = string(raw)
		}
	}
	blocksJSON := "[]"
	if len(m.Blocks) > 0 {
		if raw, err := json.Marshal(m.Blocks); err == nil {
			blocksJSON = string(raw)
		}
	}
	attachmentsJSON := "[]"
	if len(m.Attachments) > 0 {
		if raw, err := json.Marshal(m.Attachments); err == nil {
			attachmentsJSON = string(raw)
		}
	}
	_, err := s.exec(ctx,
		`INSERT INTO ai_messages (id, session_id, seq, role, content, thinking, tools_json, blocks_json, attachments_json, error, status, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.SessionID, m.Seq, m.Role, m.Content, m.Thinking, toolsJSON, blocksJSON, attachmentsJSON, m.Error, m.Status, m.CreatedAt, m.UpdatedAt,
	)
	return err
}

// UpdateAIMessage persists streaming progress or final output for an assistant message.
func (s *Store) UpdateAIMessage(ctx context.Context, m *AIMessage) error {
	toolsJSON := "[]"
	if len(m.Tools) > 0 {
		if raw, err := json.Marshal(m.Tools); err == nil {
			toolsJSON = string(raw)
		}
	}
	blocksJSON := "[]"
	if len(m.Blocks) > 0 {
		if raw, err := json.Marshal(m.Blocks); err == nil {
			blocksJSON = string(raw)
		}
	}
	_, err := s.exec(ctx,
		`UPDATE ai_messages SET content = ?, thinking = ?, tools_json = ?, blocks_json = ?, error = ?, status = ?, updated_at = ?
		 WHERE id = ?`,
		m.Content, m.Thinking, toolsJSON, blocksJSON, m.Error, m.Status, time.Now().Unix(), m.ID,
	)
	return err
}

// ListAIMessages returns all messages of a session ordered by seq.
func (s *Store) ListAIMessages(ctx context.Context, sessionID string) ([]AIMessage, error) {
	rows, err := s.query(ctx,
		`SELECT id, session_id, seq, role, content, thinking, tools_json, blocks_json, attachments_json, error, status, created_at, updated_at
		 FROM ai_messages WHERE session_id = ? ORDER BY seq ASC`,
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AIMessage, 0)
	for rows.Next() {
		var m AIMessage
		var toolsJSON, blocksJSON, attachmentsJSON string
		if err := rows.Scan(&m.ID, &m.SessionID, &m.Seq, &m.Role, &m.Content, &m.Thinking, &toolsJSON, &blocksJSON, &attachmentsJSON, &m.Error, &m.Status, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		if toolsJSON != "" && toolsJSON != "[]" {
			_ = json.Unmarshal([]byte(toolsJSON), &m.Tools)
		}
		if blocksJSON != "" && blocksJSON != "[]" {
			_ = json.Unmarshal([]byte(blocksJSON), &m.Blocks)
		}
		if attachmentsJSON != "" && attachmentsJSON != "[]" {
			_ = json.Unmarshal([]byte(attachmentsJSON), &m.Attachments)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
