package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/tinypass/tinypass/internal/netutil"
)

var ErrNotFound = errors.New("record not found")

// ---- Users ----

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.queryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) CreateUser(ctx context.Context, u *User) error {
	now := time.Now().Unix()
	if u.ID == "" {
		u.ID = NewID()
	}
	u.CreatedAt = now
	u.UpdatedAt = now
	_, err := s.exec(ctx,
		`INSERT INTO users (id, email, name, password_hash, global_role, disabled, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID, u.Email, u.Name, u.PasswordHash, u.GlobalRole, u.Disabled, u.CreatedAt, u.UpdatedAt,
	)
	return err
}

func (s *Store) GetUserByEmail(ctx context.Context, email string) (*User, error) {
	var u User
	var totpEnc string
	err := s.queryRow(ctx,
		`SELECT id, email, name, password_hash, global_role, disabled, totp_secret_enc, totp_enabled, created_at, updated_at FROM users WHERE email = ?`,
		email,
	).Scan(&u.ID, &u.Email, &u.Name, &u.PasswordHash, &u.GlobalRole, &u.Disabled, &totpEnc, &u.TOTPEnabled, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	u.TOTPSecret = s.decrypt(totpEnc)
	return &u, err
}

func (s *Store) GetUserByID(ctx context.Context, id string) (*User, error) {
	var u User
	var totpEnc string
	err := s.queryRow(ctx,
		`SELECT id, email, name, password_hash, global_role, disabled, totp_secret_enc, totp_enabled, created_at, updated_at FROM users WHERE id = ?`,
		id,
	).Scan(&u.ID, &u.Email, &u.Name, &u.PasswordHash, &u.GlobalRole, &u.Disabled, &totpEnc, &u.TOTPEnabled, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	u.TOTPSecret = s.decrypt(totpEnc)
	return &u, err
}

func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.query(ctx,
		`SELECT id, email, name, password_hash, global_role, disabled, totp_enabled, created_at, updated_at FROM users ORDER BY created_at ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]User, 0)
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Email, &u.Name, &u.PasswordHash, &u.GlobalRole, &u.Disabled, &u.TOTPEnabled, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) UpdateUserRoleAndStatus(ctx context.Context, id, role string, disabled bool) error {
	_, err := s.exec(ctx,
		`UPDATE users SET global_role = ?, disabled = ?, updated_at = ? WHERE id = ?`,
		role, disabled, time.Now().Unix(), id,
	)
	return err
}

func (s *Store) DeleteUser(ctx context.Context, id string) error {
	_, err := s.exec(ctx, `DELETE FROM users WHERE id = ?`, id)
	return err
}

// ---- API Tokens ----

func (s *Store) CreateAPIToken(ctx context.Context, t *APIToken) error {
	if t.ID == "" {
		t.ID = NewID()
	}
	t.CreatedAt = time.Now().Unix()
	_, err := s.exec(ctx,
		`INSERT INTO api_tokens (id, user_id, name, token_hash, prefix, scope, expires_at, last_used_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.UserID, t.Name, t.TokenHash, t.Prefix, t.Scope, t.ExpiresAt, t.LastUsedAt, t.CreatedAt,
	)
	return err
}

func (s *Store) LookupAPIToken(ctx context.Context, tokenHash string) (*APIToken, *User, error) {
	var t APIToken
	var u User
	err := s.queryRow(ctx,
		`SELECT t.id, t.user_id, t.name, t.token_hash, t.prefix, t.scope, t.expires_at, t.last_used_at, t.created_at,
		        u.id, u.email, u.name, u.global_role, u.disabled
		   FROM api_tokens t JOIN users u ON u.id = t.user_id
		  WHERE t.token_hash = ?`,
		tokenHash,
	).Scan(&t.ID, &t.UserID, &t.Name, &t.TokenHash, &t.Prefix, &t.Scope, &t.ExpiresAt, &t.LastUsedAt, &t.CreatedAt,
		&u.ID, &u.Email, &u.Name, &u.GlobalRole, &u.Disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	_, _ = s.exec(ctx, `UPDATE api_tokens SET last_used_at = ? WHERE id = ?`, time.Now().Unix(), t.ID)
	return &t, &u, nil
}

func (s *Store) ListAPITokens(ctx context.Context, userID string) ([]APIToken, error) {
	rows, err := s.query(ctx,
		`SELECT id, user_id, name, prefix, scope, expires_at, last_used_at, created_at FROM api_tokens WHERE user_id = ? ORDER BY created_at DESC`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]APIToken, 0)
	for rows.Next() {
		var t APIToken
		if err := rows.Scan(&t.ID, &t.UserID, &t.Name, &t.Prefix, &t.Scope, &t.ExpiresAt, &t.LastUsedAt, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) DeleteAPIToken(ctx context.Context, id, userID string) error {
	_, err := s.exec(ctx, `DELETE FROM api_tokens WHERE id = ? AND user_id = ?`, id, userID)
	return err
}

// ---- Nodes (Multi-Server) ----

func (s *Store) EnsureLocalNode(ctx context.Context, name, version string, info NodeSystemInfo, dockerAvail bool) (*Node, error) {
	existing, err := s.GetLocalNode(ctx)
	now := time.Now().Unix()
	infoBytes, _ := json.Marshal(info)
	if err == nil && existing != nil {
		_, err = s.exec(ctx,
			`UPDATE nodes SET status = 'online', agent_version = ?, system_info_json = ?, docker_available = ?, last_seen_at = ?, updated_at = ? WHERE id = ?`,
			version, string(infoBytes), dockerAvail, now, now, existing.ID,
		)
		if err != nil {
			return nil, err
		}
		return s.GetNodeByID(ctx, existing.ID)
	}
	n := &Node{
		ID:              NewID(),
		Name:            name,
		Mode:            "local",
		HostIP:          "127.0.0.1",
		Labels:          []string{"control-plane", "local"},
		Status:          "online",
		AgentVersion:    version,
		SystemInfo:      info,
		DockerAvailable: dockerAvail,
		LastSeenAt:      now,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.CreateNode(ctx, n); err != nil {
		return nil, err
	}
	return n, nil
}

func (s *Store) GetLocalNode(ctx context.Context) (*Node, error) {
	var n Node
	var labelsJSON, infoJSON string
	err := s.queryRow(ctx,
		`SELECT id, name, mode, host_ip, token_hash, labels_json, status, agent_version, system_info_json, docker_available, last_seen_at, created_at, updated_at
		   FROM nodes WHERE mode = 'local' LIMIT 1`,
	).Scan(&n.ID, &n.Name, &n.Mode, &n.HostIP, &n.TokenHash, &labelsJSON, &n.Status, &n.AgentVersion, &infoJSON, &n.DockerAvailable, &n.LastSeenAt, &n.CreatedAt, &n.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(labelsJSON), &n.Labels)
	_ = json.Unmarshal([]byte(infoJSON), &n.SystemInfo)
	if n.Labels == nil {
		n.Labels = []string{}
	}
	return &n, nil
}

func (s *Store) CreateNode(ctx context.Context, n *Node) error {
	now := time.Now().Unix()
	if n.ID == "" {
		n.ID = NewID()
	}
	if n.CreatedAt == 0 {
		n.CreatedAt = now
	}
	n.UpdatedAt = now
	if n.Labels == nil {
		n.Labels = []string{}
	}
	labelsBytes, _ := json.Marshal(n.Labels)
	infoBytes, _ := json.Marshal(n.SystemInfo)
	_, err := s.exec(ctx,
		`INSERT INTO nodes (id, name, mode, host_ip, token_hash, labels_json, status, agent_version, system_info_json, docker_available, last_seen_at, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		n.ID, n.Name, n.Mode, n.HostIP, n.TokenHash, string(labelsBytes), n.Status, n.AgentVersion, string(infoBytes), n.DockerAvailable, n.LastSeenAt, n.CreatedAt, n.UpdatedAt,
	)
	return err
}

func (s *Store) GetNodeByID(ctx context.Context, id string) (*Node, error) {
	var n Node
	var labelsJSON, infoJSON string
	err := s.queryRow(ctx,
		`SELECT id, name, mode, host_ip, token_hash, labels_json, status, agent_version, system_info_json, docker_available, last_seen_at, created_at, updated_at
		   FROM nodes WHERE id = ?`, id,
	).Scan(&n.ID, &n.Name, &n.Mode, &n.HostIP, &n.TokenHash, &labelsJSON, &n.Status, &n.AgentVersion, &infoJSON, &n.DockerAvailable, &n.LastSeenAt, &n.CreatedAt, &n.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(labelsJSON), &n.Labels)
	_ = json.Unmarshal([]byte(infoJSON), &n.SystemInfo)
	if n.Labels == nil {
		n.Labels = []string{}
	}
	return &n, nil
}

func (s *Store) GetNodeByTokenHash(ctx context.Context, tokenHash string) (*Node, error) {
	var n Node
	var labelsJSON, infoJSON string
	err := s.queryRow(ctx,
		`SELECT id, name, mode, host_ip, token_hash, labels_json, status, agent_version, system_info_json, docker_available, last_seen_at, created_at, updated_at
		   FROM nodes WHERE token_hash = ? AND token_hash != ''`, tokenHash,
	).Scan(&n.ID, &n.Name, &n.Mode, &n.HostIP, &n.TokenHash, &labelsJSON, &n.Status, &n.AgentVersion, &infoJSON, &n.DockerAvailable, &n.LastSeenAt, &n.CreatedAt, &n.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(labelsJSON), &n.Labels)
	_ = json.Unmarshal([]byte(infoJSON), &n.SystemInfo)
	if n.Labels == nil {
		n.Labels = []string{}
	}
	return &n, nil
}

func (s *Store) ListNodes(ctx context.Context) ([]Node, error) {
	rows, err := s.query(ctx,
		`SELECT id, name, mode, host_ip, token_hash, labels_json, status, agent_version, system_info_json, docker_available, last_seen_at, created_at, updated_at
		   FROM nodes ORDER BY CASE WHEN mode = 'local' THEN 0 ELSE 1 END, created_at ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Node, 0)
	for rows.Next() {
		var n Node
		var labelsJSON, infoJSON string
		if err := rows.Scan(&n.ID, &n.Name, &n.Mode, &n.HostIP, &n.TokenHash, &labelsJSON, &n.Status, &n.AgentVersion, &infoJSON, &n.DockerAvailable, &n.LastSeenAt, &n.CreatedAt, &n.UpdatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(labelsJSON), &n.Labels)
		_ = json.Unmarshal([]byte(infoJSON), &n.SystemInfo)
		if n.Labels == nil {
			n.Labels = []string{}
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) UpdateNodeHeartbeat(ctx context.Context, id, status, hostIP, version string, info NodeSystemInfo, dockerAvail bool) error {
	now := time.Now().Unix()
	// Keep the configured host_ip independent of the address observed at runtime.
	if info.PublicIP = netutil.PublicIP(info.PublicIP); info.PublicIP == "" {
		info.PublicIP = netutil.PublicIP(hostIP)
	}
	infoBytes, _ := json.Marshal(info)
	_, err := s.exec(ctx,
		`UPDATE nodes SET status = ?, agent_version = ?, system_info_json = ?, docker_available = ?, last_seen_at = ?, updated_at = ? WHERE id = ?`,
		status, version, string(infoBytes), dockerAvail, now, now, id,
	)
	return err
}

func (s *Store) UpdateNodeStatus(ctx context.Context, id, status string) error {
	_, err := s.exec(ctx, `UPDATE nodes SET status = ?, updated_at = ? WHERE id = ?`, status, time.Now().Unix(), id)
	return err
}

func (s *Store) UpdateNode(ctx context.Context, id, name, hostIP string, labels []string) error {
	if labels == nil {
		labels = []string{}
	}
	labelsBytes, _ := json.Marshal(labels)
	_, err := s.exec(ctx,
		`UPDATE nodes SET name = ?, host_ip = ?, labels_json = ?, updated_at = ? WHERE id = ?`,
		name, hostIP, string(labelsBytes), time.Now().Unix(), id,
	)
	return err
}

func (s *Store) UpdateNodeTokenHash(ctx context.Context, id, tokenHash string) error {
	_, err := s.exec(ctx,
		`UPDATE nodes SET token_hash = ?, updated_at = ? WHERE id = ? AND mode != 'local'`,
		tokenHash, time.Now().Unix(), id,
	)
	return err
}

func (s *Store) DeleteNode(ctx context.Context, id string) error {
	_, err := s.exec(ctx, `DELETE FROM nodes WHERE id = ? AND mode != 'local'`, id)
	return err
}

// ---- Projects, Members & Environments ----

func (s *Store) CreateProject(ctx context.Context, p *Project) (*Environment, error) {
	now := time.Now().Unix()
	if p.ID == "" {
		p.ID = NewID()
	}
	p.CreatedAt = now
	p.UpdatedAt = now
	_, err := s.exec(ctx,
		`INSERT INTO projects (id, name, slug, description, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Name, p.Slug, p.Description, p.CreatedBy, p.CreatedAt, p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	env := &Environment{
		ID:        NewID(),
		ProjectID: p.ID,
		Name:      "production",
		CreatedAt: now,
	}
	_, err = s.exec(ctx,
		`INSERT INTO environments (id, project_id, name, shared_env_enc, created_at) VALUES (?, ?, ?, '', ?)`,
		env.ID, env.ProjectID, env.Name, env.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	return env, nil
}

func (s *Store) GetProjectByID(ctx context.Context, id string) (*Project, error) {
	var p Project
	err := s.queryRow(ctx,
		`SELECT p.id, p.name, p.slug, p.description, p.created_by, p.created_at, p.updated_at,
		        (SELECT COUNT(*) FROM services sv WHERE sv.project_id = p.id),
		        (SELECT COUNT(*) FROM services sv WHERE sv.project_id = p.id AND sv.status = 'running')
		   FROM projects p WHERE p.id = ?`, id,
	).Scan(&p.ID, &p.Name, &p.Slug, &p.Description, &p.CreatedBy, &p.CreatedAt, &p.UpdatedAt, &p.ServiceCount, &p.RunningCount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &p, err
}

func (s *Store) ListProjectsForUser(ctx context.Context, userID, globalRole string) ([]Project, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if globalRole == "owner" || globalRole == "admin" {
		rows, err = s.query(ctx,
			`SELECT p.id, p.name, p.slug, p.description, p.created_by, p.created_at, p.updated_at,
			        (SELECT COUNT(*) FROM services sv WHERE sv.project_id = p.id),
			        (SELECT COUNT(*) FROM services sv WHERE sv.project_id = p.id AND sv.status = 'running')
			   FROM projects p ORDER BY p.updated_at DESC`,
		)
	} else {
		rows, err = s.query(ctx,
			`SELECT p.id, p.name, p.slug, p.description, p.created_by, p.created_at, p.updated_at,
			        (SELECT COUNT(*) FROM services sv WHERE sv.project_id = p.id),
			        (SELECT COUNT(*) FROM services sv WHERE sv.project_id = p.id AND sv.status = 'running')
			   FROM projects p
			   JOIN project_members pm ON pm.project_id = p.id
			  WHERE pm.user_id = ? ORDER BY p.updated_at DESC`,
			userID,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Project, 0)
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ID, &p.Name, &p.Slug, &p.Description, &p.CreatedBy, &p.CreatedAt, &p.UpdatedAt, &p.ServiceCount, &p.RunningCount); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) UpdateProject(ctx context.Context, id, name, description string) error {
	_, err := s.exec(ctx, `UPDATE projects SET name = ?, description = ?, updated_at = ? WHERE id = ?`,
		name, description, time.Now().Unix(), id)
	return err
}

func (s *Store) DeleteProject(ctx context.Context, id string) error {
	_, err := s.exec(ctx, `DELETE FROM projects WHERE id = ?`, id)
	return err
}

func (s *Store) GetUserProjectRole(ctx context.Context, projectID, userID string) (string, error) {
	var role string
	err := s.queryRow(ctx, `SELECT role FROM project_members WHERE project_id = ? AND user_id = ?`, projectID, userID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return role, err
}

func (s *Store) UpsertProjectMember(ctx context.Context, projectID, userID, role string) error {
	_, err := s.exec(ctx,
		`INSERT INTO project_members (id, project_id, user_id, role, created_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(project_id, user_id) DO UPDATE SET role = excluded.role`,
		NewID(), projectID, userID, role, time.Now().Unix(),
	)
	return err
}

func (s *Store) RemoveProjectMember(ctx context.Context, projectID, userID string) error {
	_, err := s.exec(ctx, `DELETE FROM project_members WHERE project_id = ? AND user_id = ?`, projectID, userID)
	return err
}

func (s *Store) ListProjectMembers(ctx context.Context, projectID string) ([]ProjectMember, error) {
	rows, err := s.query(ctx,
		`SELECT pm.id, pm.project_id, pm.user_id, u.email, u.name, pm.role, pm.created_at
		   FROM project_members pm JOIN users u ON u.id = pm.user_id
		  WHERE pm.project_id = ? ORDER BY pm.created_at ASC`, projectID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ProjectMember, 0)
	for rows.Next() {
		var m ProjectMember
		if err := rows.Scan(&m.ID, &m.ProjectID, &m.UserID, &m.UserEmail, &m.UserName, &m.Role, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) ListEnvironments(ctx context.Context, projectID string) ([]Environment, error) {
	rows, err := s.query(ctx,
		`SELECT id, project_id, name, shared_env_enc, created_at FROM environments WHERE project_id = ? ORDER BY created_at ASC`,
		projectID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Environment, 0)
	for rows.Next() {
		var e Environment
		var enc string
		if err := rows.Scan(&e.ID, &e.ProjectID, &e.Name, &enc, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.SharedEnv = s.decrypt(enc)
		out = append(out, e)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		out[i].SharedServiceIDs, err = s.ListEnvironmentServiceShares(ctx, out[i].ID)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) GetDefaultEnvironment(ctx context.Context, projectID string) (*Environment, error) {
	envs, err := s.ListEnvironments(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if len(envs) == 0 {
		return nil, ErrNotFound
	}
	return &envs[0], nil
}

func (s *Store) CreateEnvironment(ctx context.Context, e *Environment) error {
	if e.ID == "" {
		e.ID = NewID()
	}
	if e.CreatedAt == 0 {
		e.CreatedAt = time.Now().Unix()
	}
	enc, err := s.encrypt(e.SharedEnv)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx,
		`INSERT INTO environments (id, project_id, name, shared_env_enc, created_at) VALUES (?, ?, ?, ?, ?)`,
		e.ID, e.ProjectID, e.Name, enc, e.CreatedAt,
	)
	return err
}

func (s *Store) GetEnvironmentByID(ctx context.Context, id string) (*Environment, error) {
	var e Environment
	var enc string
	err := s.queryRow(ctx,
		`SELECT id, project_id, name, shared_env_enc, created_at FROM environments WHERE id = ?`, id,
	).Scan(&e.ID, &e.ProjectID, &e.Name, &enc, &e.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	e.SharedEnv = s.decrypt(enc)
	e.SharedServiceIDs, err = s.ListEnvironmentServiceShares(ctx, e.ID)
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *Store) UpdateEnvironment(ctx context.Context, id, name, sharedEnv string) error {
	enc, err := s.encrypt(sharedEnv)
	if err != nil {
		return err
	}
	if name != "" {
		_, err = s.exec(ctx, `UPDATE environments SET name = ?, shared_env_enc = ? WHERE id = ?`, name, enc, id)
		return err
	}
	_, err = s.exec(ctx, `UPDATE environments SET shared_env_enc = ? WHERE id = ?`, enc, id)
	return err
}

func (s *Store) DeleteEnvironment(ctx context.Context, id string) error {
	_, err := s.exec(ctx, `DELETE FROM environments WHERE id = ?`, id)
	return err
}
