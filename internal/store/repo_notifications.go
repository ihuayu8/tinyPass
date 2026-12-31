package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

func (s *Store) CreateNotificationChannel(ctx context.Context, ch *NotificationChannel) error {
	now := time.Now().Unix()
	if ch.ID == "" {
		ch.ID = NewID()
	}
	if ch.Config == nil {
		ch.Config = map[string]string{}
	}
	if ch.Events == nil {
		ch.Events = []string{}
	}
	ch.CreatedAt = now
	ch.UpdatedAt = now
	cfgRaw, _ := json.Marshal(ch.Config)
	cfgEnc, err := s.encrypt(string(cfgRaw))
	if err != nil {
		return err
	}
	eventsRaw, _ := json.Marshal(ch.Events)
	_, err = s.exec(ctx,
		`INSERT INTO notification_channels (id, name, type, config_enc, events_json, enabled, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		ch.ID, ch.Name, ch.Type, cfgEnc, string(eventsRaw), ch.Enabled, ch.CreatedAt, ch.UpdatedAt,
	)
	return err
}

func (s *Store) ListNotificationChannels(ctx context.Context) ([]NotificationChannel, error) {
	rows, err := s.query(ctx,
		`SELECT id, name, type, config_enc, events_json, enabled, created_at, updated_at
		   FROM notification_channels ORDER BY created_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]NotificationChannel, 0)
	for rows.Next() {
		var ch NotificationChannel
		var cfgEnc, eventsJSON string
		if err := rows.Scan(&ch.ID, &ch.Name, &ch.Type, &cfgEnc, &eventsJSON, &ch.Enabled, &ch.CreatedAt, &ch.UpdatedAt); err != nil {
			return nil, err
		}
		if raw := s.decrypt(cfgEnc); raw != "" {
			_ = json.Unmarshal([]byte(raw), &ch.Config)
		}
		if ch.Config == nil {
			ch.Config = map[string]string{}
		}
		_ = json.Unmarshal([]byte(eventsJSON), &ch.Events)
		if ch.Events == nil {
			ch.Events = []string{}
		}
		out = append(out, ch)
	}
	return out, rows.Err()
}

func (s *Store) GetNotificationChannelByID(ctx context.Context, id string) (*NotificationChannel, error) {
	var ch NotificationChannel
	var cfgEnc, eventsJSON string
	err := s.queryRow(ctx,
		`SELECT id, name, type, config_enc, events_json, enabled, created_at, updated_at
		   FROM notification_channels WHERE id = ?`, id,
	).Scan(&ch.ID, &ch.Name, &ch.Type, &cfgEnc, &eventsJSON, &ch.Enabled, &ch.CreatedAt, &ch.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if raw := s.decrypt(cfgEnc); raw != "" {
		_ = json.Unmarshal([]byte(raw), &ch.Config)
	}
	if ch.Config == nil {
		ch.Config = map[string]string{}
	}
	_ = json.Unmarshal([]byte(eventsJSON), &ch.Events)
	if ch.Events == nil {
		ch.Events = []string{}
	}
	return &ch, nil
}

func (s *Store) UpdateNotificationChannel(ctx context.Context, ch *NotificationChannel) error {
	ch.UpdatedAt = time.Now().Unix()
	if ch.Config == nil {
		ch.Config = map[string]string{}
	}
	if ch.Events == nil {
		ch.Events = []string{}
	}
	cfgRaw, _ := json.Marshal(ch.Config)
	cfgEnc, err := s.encrypt(string(cfgRaw))
	if err != nil {
		return err
	}
	eventsRaw, _ := json.Marshal(ch.Events)
	_, err = s.exec(ctx,
		`UPDATE notification_channels SET name = ?, type = ?, config_enc = ?, events_json = ?, enabled = ?, updated_at = ? WHERE id = ?`,
		ch.Name, ch.Type, cfgEnc, string(eventsRaw), ch.Enabled, ch.UpdatedAt, ch.ID,
	)
	return err
}

func (s *Store) DeleteNotificationChannel(ctx context.Context, id string) error {
	_, _ = s.exec(ctx, `UPDATE alert_rules SET channel_id = '' WHERE channel_id = ?`, id)
	_, err := s.exec(ctx, `DELETE FROM notification_channels WHERE id = ?`, id)
	return err
}
