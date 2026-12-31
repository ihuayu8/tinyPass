package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

// ---- Node Docker Resources Browser (Images / Volumes / Networks) ----

func (s *Server) handleListNodeDockerResources(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	nodeID := chi.URLParam(r, "id")
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	snap, err := s.hub.ListDockerResources(ctx, nodeID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleRemoveNodeDockerResource(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	nodeID := chi.URLParam(r, "id")
	kind := chi.URLParam(r, "kind")
	resourceID := strings.TrimSpace(r.URL.Query().Get("id"))
	if resourceID == "" {
		resourceID = strings.TrimSpace(chi.URLParam(r, "resourceId"))
	}
	if resourceID == "" {
		writeErr(w, http.StatusBadRequest, "resource id is required")
		return
	}
	force := strings.EqualFold(r.URL.Query().Get("force"), "true") || r.URL.Query().Get("force") == "1"

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.hub.RemoveDockerResource(ctx, nodeID, kind, resourceID, force); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	s.audit(r, "node.docker_resource.delete", "node", nodeID, map[string]any{
		"kind":        kind,
		"resource_id": resourceID,
		"force":       force,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// ---- Service Online File Manager ----

func (s *Server) handleListServiceFiles(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	sv, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.auth.CanReadProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	reqPath := r.URL.Query().Get("path")
	if strings.TrimSpace(reqPath) == "" {
		reqPath = strings.TrimSpace(sv.Workdir)
		if reqPath == "" {
			reqPath = "/"
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, err := s.hub.ManageServiceFiles(ctx, sv, docker.ServiceFileRequest{
		Action: "list",
		Path:   reqPath,
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleReadServiceFile(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	sv, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.auth.CanReadProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	reqPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if reqPath == "" {
		writeErr(w, http.StatusBadRequest, "path is required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, err := s.hub.ManageServiceFiles(ctx, sv, docker.ServiceFileRequest{
		Action: "read",
		Path:   reqPath,
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}

	if r.URL.Query().Get("download") == "1" || strings.EqualFold(r.URL.Query().Get("download"), "true") {
		raw, err := base64.StdEncoding.DecodeString(res.ContentBase64)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "decode file content failed")
			return
		}
		filename := path.Base(res.Path)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
		return
	}

	var textContent string
	if !res.IsBinary {
		if raw, err := base64.StdEncoding.DecodeString(res.ContentBase64); err == nil {
			textContent = string(raw)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":           res.Path,
		"size":           res.Size,
		"is_binary":      res.IsBinary,
		"content":        textContent,
		"content_base64": res.ContentBase64,
	})
}

func (s *Server) handleWriteServiceFile(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	sv, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	var req struct {
		Path          string `json:"path"`
		Content       string `json:"content"`
		ContentBase64 string `json:"content_base64"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeErr(w, http.StatusBadRequest, "path is required")
		return
	}
	b64 := req.ContentBase64
	if b64 == "" {
		b64 = base64.StdEncoding.EncodeToString([]byte(req.Content))
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	res, err := s.hub.ManageServiceFiles(ctx, sv, docker.ServiceFileRequest{
		Action:        "write",
		Path:          req.Path,
		ContentBase64: b64,
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	s.audit(r, "service.file.write", "service", sv.ID, map[string]any{"name": sv.Name, "path": res.Path, "size": res.Size})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleMkdirServiceFile(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	sv, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	res, err := s.hub.ManageServiceFiles(ctx, sv, docker.ServiceFileRequest{
		Action: "mkdir",
		Path:   req.Path,
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	s.audit(r, "service.file.mkdir", "service", sv.ID, map[string]any{"name": sv.Name, "path": res.Path})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDeleteServiceFile(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	sv, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.auth.CanWriteProject(r.Context(), u, sv.ProjectID) {
		writeErr(w, http.StatusForbidden, "write permission required")
		return
	}
	reqPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if reqPath == "" {
		writeErr(w, http.StatusBadRequest, "path is required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	res, err := s.hub.ManageServiceFiles(ctx, sv, docker.ServiceFileRequest{
		Action: "delete",
		Path:   reqPath,
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	s.audit(r, "service.file.delete", "service", sv.ID, map[string]any{"name": sv.Name, "path": res.Path})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted", "path": res.Path})
}
