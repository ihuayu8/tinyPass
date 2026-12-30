package store

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultAuditRetentionDays = 90
	maxAuditDetailLen         = 16 * 1024
	maxAuditUserAgentLen      = 512
	maxAuditErrorLen          = 1024
)

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	// Trim back to a valid UTF-8 rune boundary.
	out := s[:maxBytes]
	for len(out) > 0 && (out[len(out)-1]&0xC0) == 0x80 {
		out = out[:len(out)-1]
	}
	if len(out) > 0 && out[len(out)-1] >= 0xC0 {
		out = out[:len(out)-1]
	}
	return out
}

// RecordAudit writes an immutable audit trail entry to the database.
func (s *Store) RecordAudit(ctx context.Context, a AuditLog) {
	if a.ID == "" {
		a.ID = NewID()
	}
	if a.CreatedAt == 0 {
		a.CreatedAt = time.Now().Unix()
	}
	if a.Status == "" {
		a.Status = "success"
	}
	if a.Source == "" {
		a.Source = "web"
	}
	if a.DetailJSON == "" || a.DetailJSON == "null" {
		a.DetailJSON = "{}"
	}
	a.DetailJSON = truncateUTF8(a.DetailJSON, maxAuditDetailLen)
	a.ErrorMsg = truncateUTF8(strings.TrimSpace(a.ErrorMsg), maxAuditErrorLen)
	a.UserAgent = truncateUTF8(strings.TrimSpace(a.UserAgent), maxAuditUserAgentLen)
	a.ResourceName = truncateUTF8(strings.TrimSpace(a.ResourceName), 256)
	a.UserName = truncateUTF8(strings.TrimSpace(a.UserName), 128)

	_, _ = s.exec(ctx,
		`INSERT INTO audit_logs (
			id, user_id, user_email, user_name, action,
			resource_type, resource_id, resource_name,
			status, source, detail_json, error_msg,
			ip, user_agent, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.UserID, a.UserEmail, a.UserName, a.Action,
		a.ResourceType, a.ResourceID, a.ResourceName,
		a.Status, a.Source, a.DetailJSON, a.ErrorMsg,
		a.IP, a.UserAgent, a.CreatedAt,
	)
}

// ListAuditLogs returns the latest N audit logs (backward-compatible helper).
func (s *Store) ListAuditLogs(ctx context.Context, limit int) ([]AuditLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	page, err := s.QueryAuditLogs(ctx, AuditLogFilter{Page: 1, PageSize: limit})
	if err != nil {
		return nil, err
	}
	return page.Items, nil
}

func buildAuditWhere(f AuditLogFilter) (string, []any) {
	clauses := make([]string, 0, 10)
	args := make([]any, 0, 14)

	if q := strings.ToLower(strings.TrimSpace(f.Query)); q != "" {
		like := "%" + q + "%"
		clauses = append(clauses, `(
			LOWER(user_email) LIKE ? OR
			LOWER(user_name) LIKE ? OR
			LOWER(action) LIKE ? OR
			LOWER(resource_type) LIKE ? OR
			LOWER(resource_id) LIKE ? OR
			LOWER(resource_name) LIKE ? OR
			LOWER(ip) LIKE ? OR
			LOWER(detail_json) LIKE ? OR
			LOWER(error_msg) LIKE ?
		)`)
		for i := 0; i < 9; i++ {
			args = append(args, like)
		}
	}

	if action := strings.TrimSpace(f.Action); action != "" {
		if strings.HasSuffix(action, ".") || strings.HasSuffix(action, "*") {
			prefix := strings.TrimSuffix(action, "*")
			clauses = append(clauses, `LOWER(action) LIKE ?`)
			args = append(args, strings.ToLower(prefix)+"%")
		} else {
			clauses = append(clauses, `action = ?`)
			args = append(args, action)
		}
	}

	if cat := strings.ToLower(strings.TrimSpace(f.Category)); cat != "" && cat != "all" {
		switch cat {
		case "auth":
			clauses = append(clauses, `action LIKE 'auth.%'`)
		case "user":
			clauses = append(clauses, `(resource_type IN ('user', 'api_token') AND action NOT LIKE 'auth.%')`)
		case "node":
			clauses = append(clauses, `(resource_type IN ('node', 'cluster') OR action LIKE 'node.%' OR action LIKE 'swarm.%')`)
		case "project":
			clauses = append(clauses, `(resource_type = 'project' OR action LIKE 'project.%' OR action = 'app.migrate')`)
		case "service":
			clauses = append(clauses, `(resource_type = 'service' AND action NOT LIKE 'backup%')`)
		case "domain":
			clauses = append(clauses, `(resource_type = 'domain' OR action LIKE 'domain.%')`)
		case "backup":
			clauses = append(clauses, `(resource_type IN ('backup_storage', 'backup_policy', 'backup_record') OR action LIKE 'backup%')`)
		case "alert":
			clauses = append(clauses, `(resource_type = 'alert_rule' OR action LIKE 'alert_rule.%')`)
		case "registry":
			clauses = append(clauses, `(resource_type = 'registry' OR action LIKE 'registry.%')`)
		case "mcp":
			clauses = append(clauses, `(resource_type IN ('mcp', 'ai') OR action LIKE 'mcp.%' OR action LIKE 'ai.%')`)
		case "system":
			clauses = append(clauses, `(resource_type IN ('system', 'audit') OR action LIKE 'system.%' OR action LIKE 'audit.%')`)
		}
	}

	if rt := strings.TrimSpace(f.ResourceType); rt != "" && rt != "all" {
		clauses = append(clauses, `resource_type = ?`)
		args = append(args, rt)
	}
	if rid := strings.TrimSpace(f.ResourceID); rid != "" {
		clauses = append(clauses, `resource_id = ?`)
		args = append(args, rid)
	}
	if uid := strings.TrimSpace(f.UserID); uid != "" {
		clauses = append(clauses, `user_id = ?`)
		args = append(args, uid)
	}
	if email := strings.ToLower(strings.TrimSpace(f.UserEmail)); email != "" {
		clauses = append(clauses, `LOWER(user_email) = ?`)
		args = append(args, email)
	}
	if status := strings.ToLower(strings.TrimSpace(f.Status)); status != "" && status != "all" {
		if status == "issues" {
			clauses = append(clauses, `status IN ('failed', 'denied')`)
		} else {
			clauses = append(clauses, `status = ?`)
			args = append(args, status)
		}
	}
	if src := strings.ToLower(strings.TrimSpace(f.Source)); src != "" && src != "all" {
		clauses = append(clauses, `source = ?`)
		args = append(args, src)
	}
	if f.From > 0 {
		clauses = append(clauses, `created_at >= ?`)
		args = append(args, f.From)
	}
	if f.To > 0 {
		clauses = append(clauses, `created_at <= ?`)
		args = append(args, f.To)
	}

	if len(clauses) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

// QueryAuditLogs queries audit logs with multi-dimensional filters and pagination.
func (s *Store) QueryAuditLogs(ctx context.Context, f AuditLogFilter) (*AuditLogPage, error) {
	page := f.Page
	if page < 1 {
		page = 1
	}
	pageSize := f.PageSize
	if pageSize <= 0 {
		pageSize = 50
	}
	if pageSize > 200 {
		pageSize = 200
	}

	whereSQL, args := buildAuditWhere(f)

	var total int64
	if err := s.queryRow(ctx, `SELECT COUNT(*) FROM audit_logs`+whereSQL, args...).Scan(&total); err != nil {
		return nil, err
	}

	offset := (page - 1) * pageSize
	queryArgs := append(append([]any{}, args...), pageSize, offset)
	rows, err := s.query(ctx,
		`SELECT id, user_id, user_email, user_name, action,
		        resource_type, resource_id, resource_name,
		        status, source, detail_json, error_msg,
		        ip, user_agent, created_at
		   FROM audit_logs`+whereSQL+`
		  ORDER BY created_at DESC, id DESC
		  LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]AuditLog, 0)
	for rows.Next() {
		var a AuditLog
		if err := rows.Scan(
			&a.ID, &a.UserID, &a.UserEmail, &a.UserName, &a.Action,
			&a.ResourceType, &a.ResourceID, &a.ResourceName,
			&a.Status, &a.Source, &a.DetailJSON, &a.ErrorMsg,
			&a.IP, &a.UserAgent, &a.CreatedAt,
		); err != nil {
			return nil, err
		}
		items = append(items, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	totalPages := int(math.Ceil(float64(total) / float64(pageSize)))
	if totalPages < 1 {
		totalPages = 1
	}
	return &AuditLogPage{
		Items:      items,
		Total:      total,
		Page:       page,
		PageSize:   pageSize,
		TotalPages: totalPages,
	}, nil
}

// ExportAuditLogs returns up to maxRows matching audit logs for CSV/JSON export.
func (s *Store) ExportAuditLogs(ctx context.Context, f AuditLogFilter, maxRows int) ([]AuditLog, error) {
	if maxRows <= 0 || maxRows > 10000 {
		maxRows = 5000
	}
	whereSQL, args := buildAuditWhere(f)
	queryArgs := append(append([]any{}, args...), maxRows)
	rows, err := s.query(ctx,
		`SELECT id, user_id, user_email, user_name, action,
		        resource_type, resource_id, resource_name,
		        status, source, detail_json, error_msg,
		        ip, user_agent, created_at
		   FROM audit_logs`+whereSQL+`
		  ORDER BY created_at DESC, id DESC
		  LIMIT ?`,
		queryArgs...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]AuditLog, 0)
	for rows.Next() {
		var a AuditLog
		if err := rows.Scan(
			&a.ID, &a.UserID, &a.UserEmail, &a.UserName, &a.Action,
			&a.ResourceType, &a.ResourceID, &a.ResourceName,
			&a.Status, &a.Source, &a.DetailJSON, &a.ErrorMsg,
			&a.IP, &a.UserAgent, &a.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetAuditRetentionDays returns the configured retention days (0 means keep forever).
func (s *Store) GetAuditRetentionDays(ctx context.Context) int {
	raw := strings.TrimSpace(s.GetSetting(ctx, "audit_retention_days"))
	if raw == "" {
		return DefaultAuditRetentionDays
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 || v > 3650 {
		return DefaultAuditRetentionDays
	}
	return v
}

// GetAuditStats computes summary metrics and filter facets for the audit dashboard.
func (s *Store) GetAuditStats(ctx context.Context) (*AuditStats, error) {
	now := time.Now().Unix()
	since24h := now - 24*3600

	stats := &AuditStats{
		RetentionDays:   s.GetAuditRetentionDays(ctx),
		ByStatus:        []AuditBucketCount{},
		BySource:        []AuditBucketCount{},
		ByResourceType:  []AuditBucketCount{},
		TopActions:      []AuditBucketCount{},
		TopActors:       []AuditActorSummary{},
		DistinctActions: []string{},
	}

	_ = s.queryRow(ctx, `SELECT COUNT(*) FROM audit_logs`).Scan(&stats.Total)
	_ = s.queryRow(ctx, `SELECT COUNT(*) FROM audit_logs WHERE created_at >= ?`, since24h).Scan(&stats.Last24h)
	_ = s.queryRow(ctx, `SELECT COUNT(*) FROM audit_logs WHERE created_at >= ? AND status != 'success'`, since24h).Scan(&stats.Failed24h)
	_ = s.queryRow(ctx, `SELECT COUNT(DISTINCT user_email) FROM audit_logs WHERE created_at >= ? AND user_email != ''`, since24h).Scan(&stats.ActiveActors24h)

	queryBuckets := func(sqlStr string, args ...any) []AuditBucketCount {
		rows, err := s.query(ctx, sqlStr, args...)
		if err != nil {
			return []AuditBucketCount{}
		}
		defer rows.Close()
		out := make([]AuditBucketCount, 0)
		for rows.Next() {
			var b AuditBucketCount
			if err := rows.Scan(&b.Key, &b.Count); err == nil {
				out = append(out, b)
			}
		}
		return out
	}

	stats.ByStatus = queryBuckets(`SELECT status, COUNT(*) FROM audit_logs GROUP BY status ORDER BY COUNT(*) DESC`)
	stats.BySource = queryBuckets(`SELECT source, COUNT(*) FROM audit_logs GROUP BY source ORDER BY COUNT(*) DESC`)
	stats.ByResourceType = queryBuckets(`SELECT resource_type, COUNT(*) FROM audit_logs GROUP BY resource_type ORDER BY COUNT(*) DESC`)
	stats.TopActions = queryBuckets(`SELECT action, COUNT(*) FROM audit_logs GROUP BY action ORDER BY COUNT(*) DESC LIMIT 12`)

	if rows, err := s.query(ctx,
		`SELECT user_id, user_email, MAX(user_name), COUNT(*)
		   FROM audit_logs
		  WHERE user_email != ''
		  GROUP BY user_id, user_email
		  ORDER BY COUNT(*) DESC
		  LIMIT 20`,
	); err == nil {
		defer rows.Close()
		for rows.Next() {
			var actor AuditActorSummary
			if err := rows.Scan(&actor.UserID, &actor.UserEmail, &actor.UserName, &actor.Count); err == nil {
				stats.TopActors = append(stats.TopActors, actor)
			}
		}
	}

	if rows, err := s.query(ctx, `SELECT DISTINCT action FROM audit_logs ORDER BY action ASC LIMIT 200`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var act string
			if err := rows.Scan(&act); err == nil && act != "" {
				stats.DistinctActions = append(stats.DistinctActions, act)
			}
		}
	}

	return stats, nil
}

// PruneOldAuditLogs removes audit logs older than retentionDays.
// When retentionDays <= 0, no records are deleted.
func (s *Store) PruneOldAuditLogs(ctx context.Context, retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		return 0, nil
	}
	cutoff := time.Now().Unix() - int64(retentionDays)*24*3600
	res, err := s.exec(ctx, `DELETE FROM audit_logs WHERE created_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}
