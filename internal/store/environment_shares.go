package store

import (
	"context"
	"fmt"
)

func (s *Store) ListEnvironmentServiceShares(ctx context.Context, envID string) ([]string, error) {
	rows, err := s.query(ctx, "SELECT service_id FROM environment_service_shares WHERE environment_id=? ORDER BY service_id", envID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ReplaceEnvironmentServiceShares changes a target's explicit allowlist, not global sibling lookup.
func (s *Store) ReplaceEnvironmentServiceShares(ctx context.Context, env *Environment, ids []string) error {
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		svc, err := s.GetServiceByID(ctx, id)
		if err != nil || svc.ProjectID != env.ProjectID || svc.EnvironmentID == env.ID {
			return fmt.Errorf("service share must refer to another environment in the same project")
		}
	}
	if s.dialect == DialectSQLite {
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, s.rebind("DELETE FROM environment_service_shares WHERE environment_id=?"), env.ID); err != nil {
		return err
	}
	for id := range seen {
		if _, err = tx.ExecContext(ctx, s.rebind("INSERT INTO environment_service_shares(environment_id,service_id) VALUES(?,?)"), env.ID, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
