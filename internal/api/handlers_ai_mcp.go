package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/tinypass/tinypass/internal/ai"
	"github.com/tinypass/tinypass/internal/auth"
)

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
		"enabled":              s.mcpHTTP.IsEnabled(r.Context()),
		"protocol_version":     "2025-03-26",
		"streamable_http_url":  base + "/mcp",
		"sse_url":              base + "/mcp/sse",
		"tools":                toolSummaries,
		"resources":            s.mcpEngine.Resources(),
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
	if err := decodeJSON(r, &req); err != nil {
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
