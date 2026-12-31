package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

func sortedMapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func normalizeConfigMapDefaults(cm *ConfigMap) {
	cm.Name = strings.TrimSpace(cm.Name)
	cm.Scope = strings.ToLower(strings.TrimSpace(cm.Scope))
	if cm.Scope != "global" && cm.Scope != "environment" {
		cm.Scope = "project"
	}
	if cm.Scope == "global" {
		cm.ProjectID = ""
		cm.EnvironmentID = ""
	} else if cm.Scope == "project" {
		cm.EnvironmentID = ""
	}
	cm.Kind = strings.ToLower(strings.TrimSpace(cm.Kind))
	if cm.Kind != "secret" {
		cm.Kind = "config"
	}
	if cm.Data == nil {
		cm.Data = map[string]string{}
	}
	if cm.Labels == nil {
		cm.Labels = map[string]string{}
	}
	cm.Keys = sortedMapKeys(cm.Data)
}

func (s *Store) CreateConfigMap(ctx context.Context, cm *ConfigMap, changeNote string) error {
	now := time.Now().Unix()
	if cm.ID == "" {
		cm.ID = NewID()
	}
	normalizeConfigMapDefaults(cm)
	cm.CurrentVersion = 1
	cm.CreatedAt = now
	cm.UpdatedAt = now

	dataRaw, _ := json.Marshal(cm.Data)
	dataEnc, err := s.encrypt(string(dataRaw))
	if err != nil {
		return err
	}
	labelsRaw, _ := json.Marshal(cm.Labels)

	_, err = s.exec(ctx,
		`INSERT INTO config_maps (
			id, scope, project_id, environment_id, name, kind, description,
			data_enc, current_version, immutable, labels_json, created_by, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		cm.ID, cm.Scope, cm.ProjectID, cm.EnvironmentID, cm.Name, cm.Kind, cm.Description,
		dataEnc, cm.CurrentVersion, cm.Immutable, string(labelsRaw), cm.CreatedBy, cm.CreatedAt, cm.UpdatedAt,
	)
	if err != nil {
		return err
	}

	if strings.TrimSpace(changeNote) == "" {
		changeNote = "Initial version"
	}
	_, err = s.exec(ctx,
		`INSERT INTO config_map_revisions (id, config_map_id, version, data_enc, change_note, created_by, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		NewID(), cm.ID, 1, dataEnc, changeNote, cm.CreatedBy, now,
	)
	return err
}

const configMapSelectSQL = `
	SELECT c.id, c.scope, c.project_id, COALESCE(p.name, ''), c.environment_id, COALESCE(e.name, ''),
	       c.name, c.kind, c.description, c.data_enc, c.current_version, c.immutable, c.labels_json,
	       c.created_by, c.created_at, c.updated_at,
	       (SELECT COUNT(DISTINCT r.service_id) FROM service_config_refs r WHERE r.config_map_id = c.id),
	       (SELECT COUNT(DISTINCT r.service_id) FROM service_config_refs r
	          WHERE r.config_map_id = c.id AND r.pinned_version = 0 AND r.applied_version > 0 AND r.applied_version < c.current_version)
	  FROM config_maps c
	  LEFT JOIN projects p ON p.id = c.project_id
	  LEFT JOIN environments e ON e.id = c.environment_id
`

func (s *Store) scanConfigMap(scanner interface{ Scan(...any) error }) (*ConfigMap, error) {
	var cm ConfigMap
	var dataEnc, labelsJSON string
	if err := scanner.Scan(
		&cm.ID, &cm.Scope, &cm.ProjectID, &cm.ProjectName, &cm.EnvironmentID, &cm.EnvironmentName,
		&cm.Name, &cm.Kind, &cm.Description, &dataEnc, &cm.CurrentVersion, &cm.Immutable, &labelsJSON,
		&cm.CreatedBy, &cm.CreatedAt, &cm.UpdatedAt, &cm.RefCount, &cm.OutdatedCount,
	); err != nil {
		return nil, err
	}
	cm.Data = map[string]string{}
	if raw := s.decrypt(dataEnc); raw != "" {
		_ = json.Unmarshal([]byte(raw), &cm.Data)
	}
	cm.Labels = map[string]string{}
	if labelsJSON != "" {
		_ = json.Unmarshal([]byte(labelsJSON), &cm.Labels)
	}
	cm.Keys = sortedMapKeys(cm.Data)
	return &cm, nil
}

func (s *Store) GetConfigMapByID(ctx context.Context, id string) (*ConfigMap, error) {
	cm, err := s.scanConfigMap(s.queryRow(ctx, configMapSelectSQL+` WHERE c.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return cm, err
}

// ListConfigMaps lists ConfigMaps filtered by optional scope, projectID, environmentID, and kind.
func (s *Store) ListConfigMaps(ctx context.Context, scope, projectID, environmentID, kind string) ([]ConfigMap, error) {
	var clauses []string
	var args []any
	if scope != "" {
		clauses = append(clauses, "c.scope = ?")
		args = append(args, scope)
	}
	if projectID != "" {
		clauses = append(clauses, "c.project_id = ?")
		args = append(args, projectID)
	}
	if environmentID != "" {
		clauses = append(clauses, "c.environment_id = ?")
		args = append(args, environmentID)
	}
	if kind != "" {
		clauses = append(clauses, "c.kind = ?")
		args = append(args, kind)
	}
	q := configMapSelectSQL
	if len(clauses) > 0 {
		q += " WHERE " + strings.Join(clauses, " AND ")
	}
	q += " ORDER BY c.updated_at DESC, c.name ASC"

	rows, err := s.query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ConfigMap, 0)
	for rows.Next() {
		cm, err := s.scanConfigMap(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *cm)
	}
	return out, rows.Err()
}

// ListAvailableConfigMapsForService returns all ConfigMaps visible to a service:
// global ConfigMaps, project-level ConfigMaps for its project, and environment-level ConfigMaps for its env.
// Ordered from lowest to highest precedence (global -> project -> environment) so name lookup resolves environment first.
func (s *Store) ListAvailableConfigMapsForService(ctx context.Context, projectID, environmentID string) ([]ConfigMap, error) {
	rows, err := s.query(ctx,
		configMapSelectSQL+`
		WHERE c.scope = 'global'
		   OR (c.scope = 'project' AND c.project_id = ?)
		   OR (c.scope = 'environment' AND c.project_id = ? AND c.environment_id = ?)
		ORDER BY CASE c.scope WHEN 'global' THEN 1 WHEN 'project' THEN 2 ELSE 3 END ASC, c.name ASC`,
		projectID, projectID, environmentID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ConfigMap, 0)
	for rows.Next() {
		cm, err := s.scanConfigMap(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *cm)
	}
	return out, rows.Err()
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

// UpdateConfigMap updates metadata and/or data. When data changes, it automatically increments
// current_version and appends an immutable revision snapshot. Returns (dataChanged, error).
func (s *Store) UpdateConfigMap(ctx context.Context, cm *ConfigMap, dataChanged bool, changeNote, actor string) error {
	now := time.Now().Unix()
	normalizeConfigMapDefaults(cm)
	cm.UpdatedAt = now

	if dataChanged {
		cm.CurrentVersion++
	}
	dataRaw, _ := json.Marshal(cm.Data)
	dataEnc, err := s.encrypt(string(dataRaw))
	if err != nil {
		return err
	}
	labelsRaw, _ := json.Marshal(cm.Labels)

	_, err = s.exec(ctx,
		`UPDATE config_maps
		    SET name = ?, description = ?, data_enc = ?, current_version = ?, immutable = ?, labels_json = ?, updated_at = ?
		  WHERE id = ?`,
		cm.Name, cm.Description, dataEnc, cm.CurrentVersion, cm.Immutable, string(labelsRaw), cm.UpdatedAt, cm.ID,
	)
	if err != nil {
		return err
	}
	if dataChanged {
		if strings.TrimSpace(changeNote) == "" {
			changeNote = fmt.Sprintf("Updated to v%d", cm.CurrentVersion)
		}
		_, err = s.exec(ctx,
			`INSERT INTO config_map_revisions (id, config_map_id, version, data_enc, change_note, created_by, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			NewID(), cm.ID, cm.CurrentVersion, dataEnc, changeNote, actor, now,
		)
	}
	return err
}

// ConfigMapDataEqual compares two data maps cleanly.
func ConfigMapDataEqual(a, b map[string]string) bool {
	return mapsEqual(a, b)
}

func (s *Store) DeleteConfigMap(ctx context.Context, id string) error {
	_, err := s.exec(ctx, `DELETE FROM config_maps WHERE id = ?`, id)
	return err
}

func (s *Store) ListConfigMapRevisions(ctx context.Context, configMapID string, limit int) ([]ConfigMapRevision, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := s.query(ctx,
		`SELECT id, config_map_id, version, data_enc, change_note, created_by, created_at
		   FROM config_map_revisions WHERE config_map_id = ? ORDER BY version DESC LIMIT ?`,
		configMapID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ConfigMapRevision, 0)
	for rows.Next() {
		var rev ConfigMapRevision
		var dataEnc string
		if err := rows.Scan(&rev.ID, &rev.ConfigMapID, &rev.Version, &dataEnc, &rev.ChangeNote, &rev.CreatedBy, &rev.CreatedAt); err != nil {
			return nil, err
		}
		rev.Data = map[string]string{}
		if raw := s.decrypt(dataEnc); raw != "" {
			_ = json.Unmarshal([]byte(raw), &rev.Data)
		}
		out = append(out, rev)
	}
	return out, rows.Err()
}

func (s *Store) GetConfigMapRevision(ctx context.Context, configMapID string, version int) (*ConfigMapRevision, error) {
	var rev ConfigMapRevision
	var dataEnc string
	err := s.queryRow(ctx,
		`SELECT id, config_map_id, version, data_enc, change_note, created_by, created_at
		   FROM config_map_revisions WHERE config_map_id = ? AND version = ?`,
		configMapID, version,
	).Scan(&rev.ID, &rev.ConfigMapID, &rev.Version, &dataEnc, &rev.ChangeNote, &rev.CreatedBy, &rev.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rev.Data = map[string]string{}
	if raw := s.decrypt(dataEnc); raw != "" {
		_ = json.Unmarshal([]byte(raw), &rev.Data)
	}
	return &rev, nil
}

// ---- Service <-> ConfigMap References ----

const serviceConfigRefSelectSQL = `
	SELECT r.id, r.service_id, COALESCE(sv.name, ''), COALESCE(sv.status, ''), COALESCE(sv.type, ''), COALESCE(sv.project_id, ''),
	       r.config_map_id, COALESCE(c.name, ''), COALESCE(c.kind, 'config'), COALESCE(c.scope, 'project'), COALESCE(c.current_version, 1),
	       r.mount_type, r.sub_key, r.mount_path, r.file_mode, r.env_prefix, r.target_sub_service,
	       r.pinned_version, r.applied_version, r.auto_reload, r.created_at
	  FROM service_config_refs r
	  LEFT JOIN services sv ON sv.id = r.service_id
	  LEFT JOIN config_maps c ON c.id = r.config_map_id
`

func scanServiceConfigRef(scanner interface{ Scan(...any) error }) (*ServiceConfigRef, error) {
	var r ServiceConfigRef
	if err := scanner.Scan(
		&r.ID, &r.ServiceID, &r.ServiceName, &r.ServiceStatus, &r.ServiceType, &r.ProjectID,
		&r.ConfigMapID, &r.ConfigMapName, &r.ConfigMapKind, &r.ConfigMapScope, &r.CurrentVersion,
		&r.MountType, &r.SubKey, &r.MountPath, &r.FileMode, &r.EnvPrefix, &r.TargetSubService,
		&r.PinnedVersion, &r.AppliedVersion, &r.AutoReload, &r.CreatedAt,
	); err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Store) ListServiceConfigRefs(ctx context.Context, serviceID string) ([]ServiceConfigRef, error) {
	rows, err := s.query(ctx, serviceConfigRefSelectSQL+` WHERE r.service_id = ? ORDER BY r.created_at ASC`, serviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ServiceConfigRef, 0)
	for rows.Next() {
		r, err := scanServiceConfigRef(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

func (s *Store) ListConfigMapReferences(ctx context.Context, configMapID string) ([]ServiceConfigRef, error) {
	rows, err := s.query(ctx, serviceConfigRefSelectSQL+` WHERE r.config_map_id = ? ORDER BY sv.name ASC, r.created_at ASC`, configMapID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ServiceConfigRef, 0)
	for rows.Next() {
		r, err := scanServiceConfigRef(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// ReplaceServiceConfigRefs replaces all ConfigMap bindings for a service while preserving applied_version
// for unchanged bindings so drift indicators stay accurate.
func (s *Store) ReplaceServiceConfigRefs(ctx context.Context, serviceID string, refs []ServiceConfigRef) error {
	existing, _ := s.ListServiceConfigRefs(ctx, serviceID)
	prevApplied := make(map[string]int, len(existing))
	refKey := func(r ServiceConfigRef) string {
		return fmt.Sprintf("%s|%s|%s|%s|%s", r.ConfigMapID, r.MountType, r.SubKey, r.MountPath, r.EnvPrefix)
	}
	for _, e := range existing {
		prevApplied[refKey(e)] = e.AppliedVersion
	}

	if _, err := s.exec(ctx, `DELETE FROM service_config_refs WHERE service_id = ?`, serviceID); err != nil {
		return err
	}
	now := time.Now().Unix()
	for _, r := range refs {
		if strings.TrimSpace(r.ConfigMapID) == "" {
			continue
		}
		if r.ID == "" {
			r.ID = NewID()
		}
		mt := strings.ToLower(strings.TrimSpace(r.MountType))
		if mt != "env_from" && mt != "build_secret" {
			mt = "file"
		}
		mode := strings.TrimSpace(r.FileMode)
		if mode == "" {
			mode = "0644"
		}
		applied := r.AppliedVersion
		if applied == 0 {
			applied = prevApplied[refKey(r)]
		}
		_, err := s.exec(ctx,
			`INSERT INTO service_config_refs (
				id, service_id, config_map_id, mount_type, sub_key, mount_path, file_mode,
				env_prefix, target_sub_service, pinned_version, applied_version, auto_reload, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, serviceID, strings.TrimSpace(r.ConfigMapID), mt, strings.TrimSpace(r.SubKey),
			strings.TrimSpace(r.MountPath), mode, strings.TrimSpace(r.EnvPrefix),
			strings.TrimSpace(r.TargetSubService), r.PinnedVersion, applied, r.AutoReload, now,
		)
		if err != nil {
			return err
		}
	}
	return nil
}

// MarkServiceConfigRefsApplied records the exact ConfigMap version applied during a successful deployment.
func (s *Store) MarkServiceConfigRefsApplied(ctx context.Context, serviceID string, appliedByRefID map[string]int) error {
	for refID, ver := range appliedByRefID {
		if refID == "" || ver <= 0 {
			continue
		}
		if _, err := s.exec(ctx,
			`UPDATE service_config_refs SET applied_version = ? WHERE id = ? AND service_id = ?`,
			ver, refID, serviceID,
		); err != nil {
			return err
		}
	}
	return nil
}
