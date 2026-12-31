package store

import (
	"context"
	"fmt"
	"time"
)

// RestoreServiceRuntime restores the exact prior deployment pointer including an empty ID.
func (s *Store) RestoreServiceRuntime(ctx context.Context, id, status, containerID, deploymentID string) error {
	_, err := s.exec(ctx, `UPDATE services SET status=?,container_id=?,current_deployment_id=?,updated_at=? WHERE id=?`, status, containerID, deploymentID, time.Now().Unix(), id)
	return err
}

// Snapshot payload contains runtime credentials so plaintext storage is prohibited.
func (s *Store) SaveDeploymentSnapshot(ctx context.Context, id, raw string) error {
	if s.cipher == nil {
		return fmt.Errorf("deployment snapshot encryption unavailable")
	}
	v, err := s.encrypt(raw)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx, `INSERT INTO deployment_snapshots(deployment_id,snapshot_enc) VALUES(?,?) ON CONFLICT(deployment_id) DO UPDATE SET snapshot_enc=excluded.snapshot_enc`, id, v)
	return err
}
func (s *Store) GetDeploymentSnapshot(ctx context.Context, id string) (string, error) {
	var enc string
	if err := s.queryRow(ctx, `SELECT snapshot_enc FROM deployment_snapshots WHERE deployment_id=?`, id).Scan(&enc); err != nil {
		return "", err
	}
	if s.cipher == nil {
		return "", fmt.Errorf("deployment snapshot encryption unavailable")
	}
	return s.cipher.Decrypt(enc)
}

// Store only phases emitted by trusted deployment control flow; stdout is never parsed.
func (s *Store) SetDeploymentPhase(ctx context.Context, id, phase string) error {
	switch phase {
	case "prepare", "build", "deploy", "healthcheck", "route":
	default:
		return fmt.Errorf("unknown deployment phase")
	}
	_, err := s.exec(ctx, `UPDATE deployments SET phase=? WHERE id=? AND status IN ('building','running','interrupted')`, phase, id)
	return err
}
