package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tinypass/tinypass/internal/auth"
	"github.com/tinypass/tinypass/internal/store"
)

func parseUnixOrRFC3339(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if sec, err := strconv.ParseInt(raw, 10, 64); err == nil && sec > 0 {
		return sec
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.Unix()
		}
	}
	return 0
}

func parseAuditFilter(r *http.Request) store.AuditLogFilter {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	pageSize, _ := strconv.Atoi(q.Get("page_size"))
	if pageSize <= 0 {
		pageSize, _ = strconv.Atoi(q.Get("limit"))
	}
	return store.AuditLogFilter{
		Query:        strings.TrimSpace(q.Get("q")),
		Action:       strings.TrimSpace(q.Get("action")),
		Category:     strings.TrimSpace(q.Get("category")),
		ResourceType: strings.TrimSpace(q.Get("resource_type")),
		ResourceID:   strings.TrimSpace(q.Get("resource_id")),
		UserID:       strings.TrimSpace(q.Get("user_id")),
		UserEmail:    strings.TrimSpace(q.Get("user_email")),
		Status:       strings.TrimSpace(q.Get("status")),
		Source:       strings.TrimSpace(q.Get("source")),
		From:         parseUnixOrRFC3339(q.Get("from")),
		To:           parseUnixOrRFC3339(q.Get("to")),
		Page:         page,
		PageSize:     pageSize,
	}
}

func (s *Server) canQueryAuditFilter(ctx context.Context, u *store.User, f store.AuditLogFilter) bool {
	if auth.IsAdmin(u) {
		return true
	}
	if u == nil || f.ResourceID == "" {
		return false
	}
	switch f.ResourceType {
	case "project":
		return s.auth.CanReadProject(ctx, u, f.ResourceID)
	case "service":
		sv, err := s.store.GetServiceByID(ctx, f.ResourceID)
		if err != nil {
			return false
		}
		return s.auth.CanReadProject(ctx, u, sv.ProjectID)
	default:
		return false
	}
}

func (s *Server) handleListAuditLogs(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	f := parseAuditFilter(r)
	if !s.canQueryAuditFilter(r.Context(), u, f) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	page, err := s.store.QueryAuditLogs(r.Context(), f)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) handleGetAuditStats(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	stats, err := s.store.GetAuditStats(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

// sanitizeCSVCell guards against spreadsheet formula injection (=, +, -, @, tab, CR).
func sanitizeCSVCell(v string) string {
	if v == "" {
		return v
	}
	switch v[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + v
	default:
		return v
	}
}

func (s *Server) handleExportAuditLogs(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAdmin(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "admin permission required")
		return
	}
	f := parseAuditFilter(r)
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "json" {
		writeErr(w, http.StatusBadRequest, "format must be csv or json")
		return
	}

	items, err := s.store.ExportAuditLogs(r.Context(), f, 10000)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	ts := time.Now().UTC().Format("20060102-150405")
	filename := fmt.Sprintf("tinypass-audit-%s.%s", ts, format)

	s.audit(r, "audit.export", "audit", "global", map[string]any{
		"format":        format,
		"filename":      filename,
		"exported_rows": len(items),
		"category":      f.Category,
		"status":        f.Status,
		"source":        f.Source,
	})

	if format == "json" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"exported_at": time.Now().UTC().Format(time.RFC3339),
			"count":       len(items),
			"items":       items,
		})
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	// UTF-8 BOM for seamless Excel compatibility with CJK characters.
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})

	cw := csv.NewWriter(w)
	_ = cw.Write([]string{
		"ID", "Time (UTC)", "Status", "Source",
		"User ID", "User Email", "User Name",
		"Action", "Resource Type", "Resource ID", "Resource Name",
		"IP", "User Agent", "Error", "Detail JSON",
	})
	for _, a := range items {
		_ = cw.Write([]string{
			sanitizeCSVCell(a.ID),
			time.Unix(a.CreatedAt, 0).UTC().Format(time.RFC3339),
			sanitizeCSVCell(a.Status),
			sanitizeCSVCell(a.Source),
			sanitizeCSVCell(a.UserID),
			sanitizeCSVCell(a.UserEmail),
			sanitizeCSVCell(a.UserName),
			sanitizeCSVCell(a.Action),
			sanitizeCSVCell(a.ResourceType),
			sanitizeCSVCell(a.ResourceID),
			sanitizeCSVCell(a.ResourceName),
			sanitizeCSVCell(a.IP),
			sanitizeCSVCell(a.UserAgent),
			sanitizeCSVCell(a.ErrorMsg),
			sanitizeCSVCell(a.DetailJSON),
		})
	}
	cw.Flush()
}

func (s *Server) handlePruneAuditLogs(w http.ResponseWriter, r *http.Request) {
	if !auth.IsOwner(auth.UserFromContext(r.Context())) {
		writeErr(w, http.StatusForbidden, "owner permission required")
		return
	}
	days := s.store.GetAuditRetentionDays(r.Context())
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 7 || v > 3650 {
			writeErr(w, http.StatusBadRequest, "days must be between 7 and 3650")
			return
		}
		days = v
	}
	if days < 7 {
		writeErr(w, http.StatusBadRequest, "retention period must be at least 7 days for manual pruning")
		return
	}

	deleted, err := s.store.PruneOldAuditLogs(r.Context(), days)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, "audit.prune", "audit", "global", map[string]any{
		"retention_days": days,
		"deleted_count":  deleted,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted":        deleted,
		"retention_days": days,
	})
}
