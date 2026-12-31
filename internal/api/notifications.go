package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/notify"
	"github.com/tinypass/tinypass/internal/store"
)

func (s *Server) notifyService() *notify.Service {
	if s.notify != nil {
		return s.notify
	}
	return notify.NewService(s.store, s.logger)
}

func (s *Server) handleListNotificationChannels(w http.ResponseWriter, r *http.Request) {
	channels, err := s.store.ListNotificationChannels(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]store.NotificationChannel, 0, len(channels))
	for _, ch := range channels {
		out = append(out, notify.MaskChannel(ch))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateNotificationChannel(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req struct {
		Name    string            `json:"name"`
		Type    string            `json:"type"`
		Config  map[string]string `json:"config"`
		Events  []string          `json:"events"`
		Enabled *bool             `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Type = strings.ToLower(strings.TrimSpace(req.Type))
	if req.Name == "" || req.Type == "" {
		writeErr(w, http.StatusBadRequest, "name and type are required")
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	ch := &store.NotificationChannel{
		Name:    req.Name,
		Type:    req.Type,
		Config:  req.Config,
		Events:  req.Events,
		Enabled: enabled,
	}
	if err := s.store.CreateNotificationChannel(r.Context(), ch); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "notification_channel.create", "notification_channel", ch.ID, map[string]any{"name": ch.Name, "type": ch.Type})
	writeJSON(w, http.StatusCreated, notify.MaskChannel(*ch))
}

func (s *Server) handleUpdateNotificationChannel(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	id := chi.URLParam(r, "id")
	existing, err := s.store.GetNotificationChannelByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "notification channel not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	var req struct {
		Name    *string           `json:"name"`
		Type    *string           `json:"type"`
		Config  map[string]string `json:"config"`
		Events  []string          `json:"events"`
		Enabled *bool             `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		existing.Name = strings.TrimSpace(*req.Name)
	}
	if req.Type != nil && strings.TrimSpace(*req.Type) != "" {
		existing.Type = strings.ToLower(strings.TrimSpace(*req.Type))
	}
	if req.Config != nil {
		existing.Config = notify.MergeMaskedConfig(existing.Config, req.Config)
	}
	if req.Events != nil {
		existing.Events = req.Events
	}
	if req.Enabled != nil {
		existing.Enabled = *req.Enabled
	}
	if err := s.store.UpdateNotificationChannel(r.Context(), existing); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "notification_channel.update", "notification_channel", existing.ID, map[string]any{"name": existing.Name, "type": existing.Type})
	writeJSON(w, http.StatusOK, notify.MaskChannel(*existing))
}

func (s *Server) handleDeleteNotificationChannel(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	id := chi.URLParam(r, "id")
	if err := s.store.DeleteNotificationChannel(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "notification_channel.delete", "notification_channel", id, nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleTestNotificationChannel(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req struct {
		ID     string            `json:"id"`
		Name   string            `json:"name"`
		Type   string            `json:"type"`
		Config map[string]string `json:"config"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	var target store.NotificationChannel
	if strings.TrimSpace(req.ID) != "" {
		saved, err := s.store.GetNotificationChannelByID(r.Context(), req.ID)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "notification channel not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		target = *saved
		if len(req.Config) > 0 {
			target.Config = notify.MergeMaskedConfig(saved.Config, req.Config)
		}
		if strings.TrimSpace(req.Type) != "" {
			target.Type = strings.ToLower(strings.TrimSpace(req.Type))
		}
		if strings.TrimSpace(req.Name) != "" {
			target.Name = strings.TrimSpace(req.Name)
		}
	} else {
		target = store.NotificationChannel{
			Name:   strings.TrimSpace(req.Name),
			Type:   strings.ToLower(strings.TrimSpace(req.Type)),
			Config: req.Config,
		}
		if target.Name == "" {
			target.Name = target.Type
		}
	}
	tCtx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	if err := s.notifyService().TestChannel(tCtx, target); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "测试消息发送成功"})
}
