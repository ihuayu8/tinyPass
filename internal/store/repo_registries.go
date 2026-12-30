package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

func (s *Store) CreateRegistry(ctx context.Context, reg *Registry) error {
	now := time.Now().Unix()
	if reg.ID == "" {
		reg.ID = NewID()
	}
	reg.CreatedAt = now
	reg.UpdatedAt = now
	passEnc, err := s.encrypt(reg.Password)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx,
		`INSERT INTO registries (id, name, server_url, username, password_enc, created_by, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		reg.ID, reg.Name, reg.ServerURL, reg.Username, passEnc, reg.CreatedBy, reg.CreatedAt, reg.UpdatedAt,
	)
	return err
}

func (s *Store) GetRegistryByID(ctx context.Context, id string) (*Registry, error) {
	var r Registry
	var passEnc string
	err := s.queryRow(ctx,
		`SELECT id, name, server_url, username, password_enc, created_by, created_at, updated_at FROM registries WHERE id = ?`, id,
	).Scan(&r.ID, &r.Name, &r.ServerURL, &r.Username, &passEnc, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.Password = s.decrypt(passEnc)
	return &r, nil
}

func (s *Store) ListRegistries(ctx context.Context) ([]Registry, error) {
	rows, err := s.query(ctx,
		`SELECT id, name, server_url, username, created_by, created_at, updated_at FROM registries ORDER BY created_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Registry, 0)
	for rows.Next() {
		var r Registry
		if err := rows.Scan(&r.ID, &r.Name, &r.ServerURL, &r.Username, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListRegistriesWithSecrets returns all configured registries with decrypted credentials
// for internal deployment and image pull authentication (never exposed to HTTP APIs).
func (s *Store) ListRegistriesWithSecrets(ctx context.Context) ([]Registry, error) {
	rows, err := s.query(ctx,
		`SELECT id, name, server_url, username, password_enc, created_by, created_at, updated_at FROM registries ORDER BY updated_at DESC, created_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Registry, 0)
	for rows.Next() {
		var r Registry
		var passEnc string
		if err := rows.Scan(&r.ID, &r.Name, &r.ServerURL, &r.Username, &passEnc, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.Password = s.decrypt(passEnc)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) DeleteRegistry(ctx context.Context, id string) error {
	_, _ = s.exec(ctx, `UPDATE services SET registry_id = '' WHERE registry_id = ?`, id)
	_, err := s.exec(ctx, `DELETE FROM registries WHERE id = ?`, id)
	return err
}
