package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

func (s *Server) handleStreamServiceLogs(w http.ResponseWriter, r *http.Request) {
	svc, err := s.store.GetServiceByID(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "service not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.auth.CanReadProject(r.Context(), auth.UserFromContext(r.Context()), svc.ProjectID) {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	query := r.URL.Query()
	tail, _ := strconv.Atoi(query.Get("tail"))
	if tail <= 0 {
		tail = 200
	}
	tail = min(tail, 2000)
	taskID := strings.TrimSpace(query.Get("task_id"))
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	write := func(event string, data any) error {
		raw, err := json.Marshal(data)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw)
		return err
	}
	if write("ready", map[string]bool{"streaming": s.hub.SupportsTaskLogs(svc.NodeID)}) != nil {
		return
	}
	flusher.Flush()

	// Keep all ResponseWriter access on this goroutine, including idle heartbeats.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	entries := make(chan docker.LogEntry, 64)
	var streamErr error
	go func() {
		defer close(entries)
		streamErr = s.hub.FollowServiceLogs(ctx, svc, taskID, tail, func(entry docker.LogEntry) {
			select {
			case entries <- entry:
			case <-ctx.Done():
			}
		})
	}()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case entry, ok := <-entries:
			if !ok {
				if streamErr != nil {
					_ = write("stream_error", map[string]string{"error": streamErr.Error()})
				} else {
					_ = write("end", struct{}{})
				}
				flusher.Flush()
				return
			}
			if write("log", entry) != nil {
				return
			}
			// Flush a queued burst together, while still delivering lone lines immediately.
			for n := len(entries); n > 0; n-- {
				if write("log", <-entries) != nil {
					return
				}
			}
			flusher.Flush()
		}
	}
}
