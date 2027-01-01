package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/ai"
	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/store"
)

func decodeAIJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	// Allow up to 24 MB JSON payloads to support base64 image & log attachments.
	return json.NewDecoder(io.LimitReader(r.Body, 24*1024*1024)).Decode(dst)
}

func (s *Server) resolveBaseURL(r *http.Request) string {
	if s.cfg.PublicURL != "" {
		return strings.TrimRight(s.cfg.PublicURL, "/")
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s", scheme, r.Host)
}

func (s *Server) handleGetMCPInfo(w http.ResponseWriter, r *http.Request) {
	base := s.resolveBaseURL(r)
	tools := s.mcpEngine.Tools()
	toolSummaries := make([]map[string]any, 0, len(tools))
	for _, td := range tools {
		toolSummaries = append(toolSummaries, map[string]any{
			"name":        td.Name,
			"description": td.Description,
			"mutating":    td.Mutating,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":             s.mcpHTTP.IsEnabled(r.Context()),
		"protocol_version":    "2025-03-26",
		"streamable_http_url": base + "/mcp",
		"sse_url":             base + "/mcp/sse",
		"tools":               toolSummaries,
		"resources":           s.mcpEngine.Resources(),
	})
}

func (s *Server) handleUpdateMCPSettings(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	val := "true"
	if !req.Enabled {
		val = "false"
	}
	if err := s.store.SetSetting(r.Context(), "mcp_enabled", val); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "mcp.settings.update", "mcp", "global", map[string]any{"enabled": req.Enabled})
	writeJSON(w, http.StatusOK, map[string]any{"enabled": req.Enabled})
}

func (s *Server) handleGetAIConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.aiSvc.GetPublicConfig(r.Context()))
}

func (s *Server) handleUpdateAIConfig(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req ai.Config
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := s.aiSvc.SaveConfig(r.Context(), req); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "ai.config.update", "ai", "global", map[string]any{
		"provider": req.Provider,
		"model":    req.Model,
		"base_url": req.BaseURL,
	})
	writeJSON(w, http.StatusOK, s.aiSvc.GetPublicConfig(r.Context()))
}

func (s *Server) handleTestAIConfig(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	var req ai.Config
	_ = decodeJSON(r, &req)
	msg, err := s.aiSvc.TestConnection(r.Context(), &req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": msg})
}

func (s *Server) handleAIChat(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	var req ai.ChatRequest
	if err := decodeAIJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	s.aiSvc.StreamChat(r.Context(), u, req, func(evt ai.StreamEvent) {
		raw, err := json.Marshal(evt)
		if err != nil {
			return
		}
		fmt.Fprintf(w, "data: %s\n\n", raw)
		flusher.Flush()
	})
}

// ---- Persistent AI Assistant Sessions (server-side background tasks) ----

func (s *Server) handleListAISessions(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	list, err := s.aiSvc.ListSessions(r.Context(), u)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateAISession(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	var req struct {
		Context ai.PageContext `json:"context"`
	}
	_ = decodeJSON(r, &req)
	sess, err := s.aiSvc.CreateSession(r.Context(), u, req.Context)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, sess)
}

func (s *Server) handleGetAISession(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	detail, err := s.aiSvc.GetSession(r.Context(), u, chi.URLParam(r, "id"))
	if err != nil {
		if errors.Is(err, ai.ErrSessionNotFound) {
			writeErr(w, http.StatusNotFound, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleDeleteAISession(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	if err := s.aiSvc.DeleteSession(r.Context(), u, chi.URLParam(r, "id")); err != nil {
		if errors.Is(err, ai.ErrSessionNotFound) {
			writeErr(w, http.StatusNotFound, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleSendAISessionMessage(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	var req struct {
		Content     string               `json:"content"`
		Attachments []store.AIAttachment `json:"attachments,omitempty"`
		Context     ai.PageContext       `json:"context"`
	}
	if err := decodeAIJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	// Start the task with a detached context so a client disconnect during the
	// POST does not prevent the background task from being accepted.
	startCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := s.aiSvc.StartSessionMessage(startCtx, u, chi.URLParam(r, "id"), req.Content, req.Attachments, req.Context)
	if err != nil {
		switch {
		case errors.Is(err, ai.ErrSessionNotFound):
			writeErr(w, http.StatusNotFound, err.Error())
		case errors.Is(err, ai.ErrSessionBusy):
			writeErr(w, http.StatusConflict, err.Error())
		case errors.Is(err, ai.ErrAIConfigMissing):
			writeErr(w, http.StatusBadRequest, err.Error())
		default:
			writeErr(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (s *Server) handleStopAISession(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	if err := s.aiSvc.StopSession(r.Context(), u, chi.URLParam(r, "id")); err != nil {
		if errors.Is(err, ai.ErrSessionNotFound) {
			writeErr(w, http.StatusNotFound, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "stopped"})
}

func (s *Server) handleStreamAISession(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	// Validate ownership before switching to SSE so 404s stay HTTP errors.
	if _, err := s.aiSvc.GetSession(r.Context(), u, id); err != nil {
		if errors.Is(err, ai.ErrSessionNotFound) {
			writeErr(w, http.StatusNotFound, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		return
	}
	flusher.Flush()

	subCtx, subCancel := context.WithCancel(r.Context())
	defer subCancel()

	_ = s.aiSvc.SubscribeSession(subCtx, u, id, after, func(evt ai.StreamEvent) {
		raw, err := json.Marshal(evt)
		if err != nil {
			return
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", raw); err != nil {
			subCancel()
			return
		}
		flusher.Flush()
	}, func() {
		if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
			subCancel()
			return
		}
		flusher.Flush()
	})
}
