package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/tinypass/tinypass/internal/crypto"
)

// ---- Services ----

func (s *Store) CreateService(ctx context.Context, sv *Service) error {
	now := time.Now().Unix()
	if sv.ID == "" {
		sv.ID = NewID()
	}
	if sv.Type == "" {
		sv.Type = "app"
	}
	if sv.SourceType == "" {
		sv.SourceType = "image"
	}
	if sv.GitBranch == "" {
		sv.GitBranch = "main"
	}
	if sv.DockerfilePath == "" {
		sv.DockerfilePath = "Dockerfile"
	}
	if sv.BuildContext == "" {
		sv.BuildContext = "."
	}
	if sv.RestartPolicy == "" {
		sv.RestartPolicy = "any"
	}
	if sv.Replicas <= 0 {
		sv.Replicas = 1
	}
	if sv.UpdateOrder == "" {
		sv.UpdateOrder = "start-first"
	}
	if sv.HealthcheckInterval <= 0 {
		sv.HealthcheckInterval = 30
	}
	if sv.Status == "" {
		sv.Status = "idle"
	}
	if sv.WebhookToken == "" {
		if tok, err := crypto.RandomToken(20); err == nil {
			sv.WebhookToken = tok
		}
	}
	if sv.Volumes == nil {
		sv.Volumes = []VolumeMount{}
	}
	if sv.FileMounts == nil {
		sv.FileMounts = []FileMount{}
	}
	if sv.Ports == nil {
		sv.Ports = []PortMapping{}
	}
	if sv.CustomLabels == nil {
		sv.CustomLabels = map[string]string{}
	}
	sv.CreatedAt = now
	sv.UpdatedAt = now

	gitTokenEnc, err := s.encrypt(sv.GitToken)
	if err != nil {
		return err
	}
	gitSSHKeyEnc, err := s.encrypt(sv.GitSSHKey)
	if err != nil {
		return err
	}
	buildArgsEnc, err := s.encrypt(sv.BuildArgs)
	if err != nil {
		return err
	}
	webhookSecretEnc, err := s.encrypt(sv.WebhookSecret)
	if err != nil {
		return err
	}
	envEnc, err := s.encrypt(sv.EnvVars)
	if err != nil {
		return err
	}
	dbPassEnc, err := s.encrypt(sv.DBPassword)
	if err != nil {
		return err
	}
	volJSON, _ := json.Marshal(sv.Volumes)
	portJSON, _ := json.Marshal(sv.Ports)
	labelsJSON, _ := json.Marshal(sv.CustomLabels)
	swarmCfgJSON, _ := json.Marshal(sv.SwarmConfig)
	fileMountsRaw, _ := json.Marshal(sv.FileMounts)
	fileMountsEnc, err := s.encrypt(string(fileMountsRaw))
	if err != nil {
		return err
	}

	_, err = s.exec(ctx,
		`INSERT INTO services (
			id, environment_id, project_id, node_id, registry_id, name, type, source_type, image,
			git_url, git_branch, git_token_enc, git_ssh_key_enc, build_pack, build_args_enc,
			dockerfile_path, build_context, compose_path, compose_yaml,
			env_enc, volumes_json, file_mounts_enc, ports_json, command, workdir, replicas, update_order, swarm_config_json,
			cpu_limit, cpu_reservation, mem_limit_mb, mem_reservation_mb, restart_policy,
			healthcheck_path, healthcheck_port, healthcheck_interval, custom_labels_json,
			webhook_token, webhook_secret_enc, auto_deploy, zero_downtime,
			db_engine, db_name, db_user, db_password_enc,
			status, container_id, current_deployment_id, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sv.ID, sv.EnvironmentID, sv.ProjectID, sv.NodeID, sv.RegistryID, sv.Name, sv.Type, sv.SourceType, sv.Image,
		sv.GitURL, sv.GitBranch, gitTokenEnc, gitSSHKeyEnc, sv.BuildPack, buildArgsEnc,
		sv.DockerfilePath, sv.BuildContext, sv.ComposePath, sv.ComposeYAML,
		envEnc, string(volJSON), fileMountsEnc, string(portJSON), sv.Command, sv.Workdir, sv.Replicas, sv.UpdateOrder, string(swarmCfgJSON),
		sv.CPULimit, sv.CPUReservation, sv.MemLimitMB, sv.MemReservationMB, sv.RestartPolicy,
		sv.HealthcheckPath, sv.HealthcheckPort, sv.HealthcheckInterval, string(labelsJSON),
		sv.WebhookToken, webhookSecretEnc, sv.AutoDeploy, sv.ZeroDowntime,
		sv.DBEngine, sv.DBName, sv.DBUser, dbPassEnc,
		sv.Status, sv.ContainerID, sv.CurrentDeploymentID, sv.CreatedAt, sv.UpdatedAt,
	)
	return err
}

func (s *Store) scanService(scanner interface{ Scan(...any) error }) (*Service, error) {
	var sv Service
	var gitTokenEnc, gitSSHKeyEnc, buildArgsEnc, webhookSecretEnc, envEnc, dbPassEnc, volJSON, fileMountsEnc, portJSON, swarmCfgJSON, labelsJSON string
	err := scanner.Scan(
		&sv.ID, &sv.EnvironmentID, &sv.ProjectID, &sv.NodeID, &sv.NodeName, &sv.RegistryID,
		&sv.Name, &sv.Type, &sv.SourceType, &sv.Image,
		&sv.GitURL, &sv.GitBranch, &gitTokenEnc, &gitSSHKeyEnc, &sv.BuildPack, &buildArgsEnc,
		&sv.DockerfilePath, &sv.BuildContext, &sv.ComposePath, &sv.ComposeYAML,
		&envEnc, &volJSON, &fileMountsEnc, &portJSON, &sv.Command, &sv.Workdir, &sv.Replicas, &sv.UpdateOrder, &swarmCfgJSON,
		&sv.CPULimit, &sv.CPUReservation, &sv.MemLimitMB, &sv.MemReservationMB, &sv.RestartPolicy,
		&sv.HealthcheckPath, &sv.HealthcheckPort, &sv.HealthcheckInterval, &labelsJSON,
		&sv.WebhookToken, &webhookSecretEnc, &sv.AutoDeploy, &sv.ZeroDowntime,
		&sv.DBEngine, &sv.DBName, &sv.DBUser, &dbPassEnc,
		&sv.Status, &sv.ContainerID, &sv.CurrentDeploymentID,
		&sv.CreatedAt, &sv.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	sv.GitToken = s.decrypt(gitTokenEnc)
	sv.GitSSHKey = s.decrypt(gitSSHKeyEnc)
	sv.GitSSHKeySet = sv.GitSSHKey != ""
	sv.BuildArgs = s.decrypt(buildArgsEnc)
	sv.WebhookSecret = s.decrypt(webhookSecretEnc)
	sv.EnvVars = s.decrypt(envEnc)
	sv.DBPassword = s.decrypt(dbPassEnc)
	_ = json.Unmarshal([]byte(volJSON), &sv.Volumes)
	if fmStr := s.decrypt(fileMountsEnc); fmStr != "" {
		_ = json.Unmarshal([]byte(fmStr), &sv.FileMounts)
	}
	_ = json.Unmarshal([]byte(portJSON), &sv.Ports)
	_ = json.Unmarshal([]byte(labelsJSON), &sv.CustomLabels)
	if swarmCfgJSON != "" {
		_ = json.Unmarshal([]byte(swarmCfgJSON), &sv.SwarmConfig)
	}
	if sv.Volumes == nil {
		sv.Volumes = []VolumeMount{}
	}
	if sv.FileMounts == nil {
		sv.FileMounts = []FileMount{}
	}
	if sv.Ports == nil {
		sv.Ports = []PortMapping{}
	}
	if sv.CustomLabels == nil {
		sv.CustomLabels = map[string]string{}
	}
	if sv.Replicas <= 0 {
		sv.Replicas = 1
	}
	if sv.UpdateOrder == "" {
		sv.UpdateOrder = "start-first"
	}
	return &sv, nil
}

const serviceSelectSQL = `
	SELECT sv.id, sv.environment_id, sv.project_id, sv.node_id, COALESCE(n.name, ''), sv.registry_id,
	       sv.name, sv.type, sv.source_type, sv.image,
	       sv.git_url, sv.git_branch, sv.git_token_enc, sv.git_ssh_key_enc, sv.build_pack, sv.build_args_enc,
	       sv.dockerfile_path, sv.build_context, sv.compose_path, sv.compose_yaml,
	       sv.env_enc, sv.volumes_json, sv.file_mounts_enc, sv.ports_json, sv.command, sv.workdir, sv.replicas, sv.update_order, sv.swarm_config_json,
	       sv.cpu_limit, sv.cpu_reservation, sv.mem_limit_mb, sv.mem_reservation_mb, sv.restart_policy,
	       sv.healthcheck_path, sv.healthcheck_port, sv.healthcheck_interval, sv.custom_labels_json,
	       sv.webhook_token, sv.webhook_secret_enc, sv.auto_deploy, sv.zero_downtime,
	       sv.db_engine, sv.db_name, sv.db_user, sv.db_password_enc,
	       sv.status, sv.container_id, sv.current_deployment_id,
	       sv.created_at, sv.updated_at
	  FROM services sv
	  LEFT JOIN nodes n ON n.id = sv.node_id
`

func (s *Store) GetServiceByID(ctx context.Context, id string) (*Service, error) {
	row := s.queryRow(ctx, serviceSelectSQL+` WHERE sv.id = ?`, id)
	sv, err := s.scanService(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	domains, err := s.ListDomainsByService(ctx, sv.ID)
	if err == nil {
		sv.Domains = domains
	}
	return sv, nil
}

func (s *Store) ListServicesByProject(ctx context.Context, projectID string) ([]Service, error) {
	rows, err := s.query(ctx, serviceSelectSQL+` WHERE sv.project_id = ? ORDER BY sv.created_at DESC`, projectID)
	if err != nil {
		return nil, err
	}
	out := make([]Service, 0)
	for rows.Next() {
		sv, err := s.scanService(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, *sv)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	for i := range out {
		if domains, derr := s.ListDomainsByService(ctx, out[i].ID); derr == nil {
			out[i].Domains = domains
		}
	}
	return out, nil
}

func (s *Store) ListAllServices(ctx context.Context, nodeID string) ([]Service, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if nodeID != "" {
		rows, err = s.query(ctx, serviceSelectSQL+` WHERE sv.node_id = ? ORDER BY sv.updated_at DESC`, nodeID)
	} else {
		rows, err = s.query(ctx, serviceSelectSQL+` ORDER BY sv.updated_at DESC`)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Service, 0)
	for rows.Next() {
		sv, err := s.scanService(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, *sv)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	for i := range out {
		if domains, derr := s.ListDomainsByService(ctx, out[i].ID); derr == nil {
			out[i].Domains = domains
		}
	}
	return out, nil
}

func (s *Store) UpdateService(ctx context.Context, sv *Service) error {
	sv.UpdatedAt = time.Now().Unix()
	if sv.Replicas < 0 {
		sv.Replicas = 1
	}
	if sv.UpdateOrder == "" {
		sv.UpdateOrder = "start-first"
	}
	if sv.HealthcheckInterval <= 0 {
		sv.HealthcheckInterval = 30
	}
	if sv.Volumes == nil {
		sv.Volumes = []VolumeMount{}
	}
	if sv.FileMounts == nil {
		sv.FileMounts = []FileMount{}
	}
	if sv.Ports == nil {
		sv.Ports = []PortMapping{}
	}
	if sv.CustomLabels == nil {
		sv.CustomLabels = map[string]string{}
	}
	gitTokenEnc, err := s.encrypt(sv.GitToken)
	if err != nil {
		return err
	}
	gitSSHKeyEnc, err := s.encrypt(sv.GitSSHKey)
	if err != nil {
		return err
	}
	buildArgsEnc, err := s.encrypt(sv.BuildArgs)
	if err != nil {
		return err
	}
	webhookSecretEnc, err := s.encrypt(sv.WebhookSecret)
	if err != nil {
		return err
	}
	envEnc, err := s.encrypt(sv.EnvVars)
	if err != nil {
		return err
	}
	volJSON, _ := json.Marshal(sv.Volumes)
	portJSON, _ := json.Marshal(sv.Ports)
	labelsJSON, _ := json.Marshal(sv.CustomLabels)
	swarmCfgJSON, _ := json.Marshal(sv.SwarmConfig)
	fileMountsRaw, _ := json.Marshal(sv.FileMounts)
	fileMountsEnc, err := s.encrypt(string(fileMountsRaw))
	if err != nil {
		return err
	}
	_, err = s.exec(ctx,
		`UPDATE services SET
			environment_id = ?, node_id = ?, registry_id = ?, name = ?, source_type = ?, image = ?, git_url = ?, git_branch = ?,
			git_token_enc = ?, git_ssh_key_enc = ?, build_pack = ?, build_args_enc = ?,
			dockerfile_path = ?, build_context = ?, compose_path = ?, compose_yaml = ?,
			env_enc = ?, volumes_json = ?, file_mounts_enc = ?, ports_json = ?, command = ?, workdir = ?,
			replicas = ?, update_order = ?, swarm_config_json = ?, cpu_limit = ?, cpu_reservation = ?, mem_limit_mb = ?, mem_reservation_mb = ?,
			restart_policy = ?, healthcheck_path = ?, healthcheck_port = ?, healthcheck_interval = ?, custom_labels_json = ?,
			webhook_secret_enc = ?, auto_deploy = ?, zero_downtime = ?, updated_at = ?
		 WHERE id = ?`,
		sv.EnvironmentID, sv.NodeID, sv.RegistryID, sv.Name, sv.SourceType, sv.Image, sv.GitURL, sv.GitBranch,
		gitTokenEnc, gitSSHKeyEnc, sv.BuildPack, buildArgsEnc,
		sv.DockerfilePath, sv.BuildContext, sv.ComposePath, sv.ComposeYAML,
		envEnc, string(volJSON), fileMountsEnc, string(portJSON), sv.Command, sv.Workdir,
		sv.Replicas, sv.UpdateOrder, string(swarmCfgJSON), sv.CPULimit, sv.CPUReservation, sv.MemLimitMB, sv.MemReservationMB,
		sv.RestartPolicy, sv.HealthcheckPath, sv.HealthcheckPort, sv.HealthcheckInterval, string(labelsJSON),
		webhookSecretEnc, sv.AutoDeploy, sv.ZeroDowntime, sv.UpdatedAt, sv.ID,
	)
	return err
}

func (s *Store) GetServiceByWebhookToken(ctx context.Context, token string) (*Service, error) {
	if token == "" {
		return nil, ErrNotFound
	}
	row := s.queryRow(ctx, serviceSelectSQL+` WHERE sv.webhook_token = ?`, token)
	sv, err := s.scanService(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if domains, derr := s.ListDomainsByService(ctx, sv.ID); derr == nil {
		sv.Domains = domains
	}
	return sv, nil
}

func (s *Store) EnsureWebhookToken(ctx context.Context, serviceID string) (string, error) {
	tok, err := crypto.RandomToken(20)
	if err != nil {
		return "", err
	}
	_, err = s.exec(ctx, `UPDATE services SET webhook_token = ?, updated_at = ? WHERE id = ?`, tok, time.Now().Unix(), serviceID)
	return tok, err
}

func (s *Store) FindPreviousSuccessfulDeployment(ctx context.Context, serviceID, excludeDeploymentID string) (*Deployment, error) {
	var d Deployment
	err := s.queryRow(ctx,
		`SELECT d.id, d.service_id, COALESCE(sv.name, ''), d.node_id, d.status, d.phase, d.trigger_type, d.triggered_by,
		        d.image_tag, d.commit_sha, d.log_path, d.error_msg, d.started_at, d.finished_at
		   FROM deployments d LEFT JOIN services sv ON sv.id = d.service_id
		  WHERE d.service_id = ? AND d.status = 'success' AND d.image_tag != '' AND d.id != ?
		  ORDER BY d.started_at DESC LIMIT 1`,
		serviceID, excludeDeploymentID,
	).Scan(&d.ID, &d.ServiceID, &d.ServiceName, &d.NodeID, &d.Status, &d.Phase, &d.TriggerType, &d.TriggeredBy,
		&d.ImageTag, &d.CommitSHA, &d.LogPath, &d.ErrorMsg, &d.StartedAt, &d.FinishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &d, err
}

func (s *Store) UpdateServiceRuntime(ctx context.Context, id, status, containerID, deploymentID string) error {
	_, err := s.exec(ctx,
		`UPDATE services SET status = ?, container_id = ?, current_deployment_id = CASE WHEN ? != '' THEN ? ELSE current_deployment_id END, updated_at = ? WHERE id = ?`,
		status, containerID, deploymentID, deploymentID, time.Now().Unix(), id,
	)
	return err
}

func (s *Store) DeleteService(ctx context.Context, id string) error {
	_, err := s.exec(ctx, `DELETE FROM services WHERE id = ?`, id)
	return err
}

// ---- Deployments ----

func (s *Store) CreateDeployment(ctx context.Context, d *Deployment) error {
	if d.ID == "" {
		d.ID = NewID()
	}
	if d.StartedAt == 0 {
		d.StartedAt = time.Now().Unix()
	}
	_, err := s.exec(ctx,
		`INSERT INTO deployments (id, service_id, node_id, status, trigger_type, triggered_by, image_tag, commit_sha, log_path, error_msg, started_at, finished_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.ServiceID, d.NodeID, d.Status, d.TriggerType, d.TriggeredBy, d.ImageTag, d.CommitSHA, d.LogPath, d.ErrorMsg, d.StartedAt, d.FinishedAt,
	)
	return err
}

func (s *Store) UpdateDeployment(ctx context.Context, id, status, imageTag, commitSHA, errorMsg string, finishedAt int64) error {
	_, err := s.exec(ctx,
		`UPDATE deployments SET status = ?, phase=CASE WHEN ?='success' THEN 'completed' WHEN ?='building' AND phase IN ('','queued') THEN 'prepare' ELSE phase END, image_tag = CASE WHEN ? != '' THEN ? ELSE image_tag END,
		        commit_sha = CASE WHEN ? != '' THEN ? ELSE commit_sha END,
		        error_msg = ?, finished_at = ?
		  WHERE id = ?`,
		status, status, status, imageTag, imageTag, commitSHA, commitSHA, errorMsg, finishedAt, id,
	)
	return err
}

func (s *Store) GetDeploymentByID(ctx context.Context, id string) (*Deployment, error) {
	var d Deployment
	err := s.queryRow(ctx,
		`SELECT d.id, d.service_id, COALESCE(sv.name, ''), d.node_id, d.status, d.phase, d.trigger_type, d.triggered_by,
		        d.image_tag, d.commit_sha, d.log_path, d.error_msg, d.started_at, d.finished_at
		   FROM deployments d LEFT JOIN services sv ON sv.id = d.service_id
		  WHERE d.id = ?`, id,
	).Scan(&d.ID, &d.ServiceID, &d.ServiceName, &d.NodeID, &d.Status, &d.Phase, &d.TriggerType, &d.TriggeredBy,
		&d.ImageTag, &d.CommitSHA, &d.LogPath, &d.ErrorMsg, &d.StartedAt, &d.FinishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &d, err
}

func (s *Store) ListDeployments(ctx context.Context, serviceID string, limit int) ([]Deployment, error) {
	if limit <= 0 || limit > 200 {
		limit = 30
	}
	var (
		rows *sql.Rows
		err  error
	)
	if serviceID != "" {
		rows, err = s.query(ctx,
			`SELECT d.id, d.service_id, COALESCE(sv.name, ''), d.node_id, d.status, d.phase, d.trigger_type, d.triggered_by,
			        d.image_tag, d.commit_sha, d.log_path, d.error_msg, d.started_at, d.finished_at
			   FROM deployments d LEFT JOIN services sv ON sv.id = d.service_id
			  WHERE d.service_id = ? ORDER BY d.started_at DESC LIMIT ?`, serviceID, limit,
		)
	} else {
		rows, err = s.query(ctx,
			`SELECT d.id, d.service_id, COALESCE(sv.name, ''), d.node_id, d.status, d.phase, d.trigger_type, d.triggered_by,
			        d.image_tag, d.commit_sha, d.log_path, d.error_msg, d.started_at, d.finished_at
			   FROM deployments d LEFT JOIN services sv ON sv.id = d.service_id
			  ORDER BY d.started_at DESC LIMIT ?`, limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Deployment, 0)
	for rows.Next() {
		var d Deployment
		if err := rows.Scan(&d.ID, &d.ServiceID, &d.ServiceName, &d.NodeID, &d.Status, &d.Phase, &d.TriggerType, &d.TriggeredBy,
			&d.ImageTag, &d.CommitSHA, &d.LogPath, &d.ErrorMsg, &d.StartedAt, &d.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// RecoverInterruptedDeployments marks zombie queued/building deployments after a restart.
func (s *Store) RecoverInterruptedDeployments(ctx context.Context) error {
	now := time.Now().Unix()
	_, err := s.exec(ctx,
		`UPDATE deployments SET status = 'interrupted', error_msg = 'awaiting remote reconciliation after server restart', finished_at = ?
		  WHERE status IN ('building', 'running') OR (status = 'queued' AND id NOT IN (SELECT deployment_id FROM deployment_jobs))`, now,
	)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx, `UPDATE services SET status = 'reconciling', updated_at = ? WHERE status = 'deploying' OR current_deployment_id IN (SELECT id FROM deployments WHERE status IN ('interrupted','queued'))`, now)
	return err
}

// ---- Domains ----

func (s *Store) CreateDomain(ctx context.Context, d *Domain) error {
	now := time.Now().Unix()
	if d.ID == "" {
		d.ID = NewID()
	}
	if d.PathPrefix == "" {
		d.PathPrefix = "/"
	}
	if d.TargetPort <= 0 {
		d.TargetPort = 80
	}
	if d.TLSStatus == "" {
		if d.HTTPSEnabled {
			d.TLSStatus = "pending"
		} else {
			d.TLSStatus = "none"
		}
	}
	if d.CustomHeaders == nil {
		d.CustomHeaders = map[string]string{}
	}
	d.CreatedAt = now
	d.UpdatedAt = now
	headersJSON, _ := json.Marshal(d.CustomHeaders)
	certEnc, err := s.encrypt(d.CustomCertPEM)
	if err != nil {
		return err
	}
	keyEnc, err := s.encrypt(d.CustomKeyPEM)
	if err != nil {
		return err
	}
	passEnc, err := s.encrypt(d.BasicAuthPass)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx,
		`INSERT INTO domains (
			id, service_id, node_id, target_service, target_port, host, path_prefix,
			https_enabled, force_https, tls_status, tls_expires_at, tls_error, custom_headers_json,
			custom_cert_pem_enc, custom_key_pem_enc, basic_auth_user, basic_auth_pass_enc,
			ip_allowlist, ip_denylist, rate_limit_rps, redirect_url, redirect_code,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.ServiceID, d.NodeID, d.TargetService, d.TargetPort, d.Host, d.PathPrefix,
		d.HTTPSEnabled, d.ForceHTTPS, d.TLSStatus, d.TLSExpiresAt, d.TLSLastError, string(headersJSON),
		certEnc, keyEnc, d.BasicAuthUser, passEnc,
		d.IPAllowlist, d.IPDenylist, d.RateLimitRPS, d.RedirectURL, d.RedirectCode,
		d.CreatedAt, d.UpdatedAt,
	)
	return err
}

const domainSelectCols = `id, service_id, node_id, target_service, target_port, host, path_prefix,
	https_enabled, force_https, tls_status, tls_expires_at, tls_error, custom_headers_json,
	custom_cert_pem_enc, custom_key_pem_enc, basic_auth_user, basic_auth_pass_enc,
	ip_allowlist, ip_denylist, rate_limit_rps, redirect_url, redirect_code,
	created_at, updated_at`

func (s *Store) scanDomains(rows *sql.Rows) ([]Domain, error) {
	out := make([]Domain, 0)
	for rows.Next() {
		var d Domain
		var hdrJSON, certEnc, keyEnc, passEnc string
		if err := rows.Scan(
			&d.ID, &d.ServiceID, &d.NodeID, &d.TargetService, &d.TargetPort, &d.Host, &d.PathPrefix,
			&d.HTTPSEnabled, &d.ForceHTTPS, &d.TLSStatus, &d.TLSExpiresAt, &d.TLSLastError, &hdrJSON,
			&certEnc, &keyEnc, &d.BasicAuthUser, &passEnc,
			&d.IPAllowlist, &d.IPDenylist, &d.RateLimitRPS, &d.RedirectURL, &d.RedirectCode,
			&d.CreatedAt, &d.UpdatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(hdrJSON), &d.CustomHeaders)
		if d.CustomHeaders == nil {
			d.CustomHeaders = map[string]string{}
		}
		d.CustomCertPEM = s.decrypt(certEnc)
		d.CustomKeyPEM = s.decrypt(keyEnc)
		d.HasCustomCert = d.CustomCertPEM != "" && d.CustomKeyPEM != ""
		d.BasicAuthPass = s.decrypt(passEnc)
		d.HasBasicAuth = d.BasicAuthUser != "" && d.BasicAuthPass != ""
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) ListDomainsByService(ctx context.Context, serviceID string) ([]Domain, error) {
	rows, err := s.query(ctx, `SELECT `+domainSelectCols+` FROM domains WHERE service_id = ? ORDER BY created_at ASC`, serviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return s.scanDomains(rows)
}

func (s *Store) ListDomainsByNode(ctx context.Context, nodeID string) ([]Domain, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if nodeID != "" {
		rows, err = s.query(ctx, `SELECT `+domainSelectCols+` FROM domains WHERE node_id = ? ORDER BY created_at ASC`, nodeID)
	} else {
		rows, err = s.query(ctx, `SELECT `+domainSelectCols+` FROM domains ORDER BY created_at ASC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return s.scanDomains(rows)
}

func (s *Store) GetDomainByID(ctx context.Context, id string) (*Domain, error) {
	rows, err := s.query(ctx, `SELECT `+domainSelectCols+` FROM domains WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list, err := s.scanDomains(rows)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return &list[0], nil
}

func (s *Store) UpdateDomain(ctx context.Context, d *Domain) error {
	d.UpdatedAt = time.Now().Unix()
	if d.CustomHeaders == nil {
		d.CustomHeaders = map[string]string{}
	}
	headersJSON, _ := json.Marshal(d.CustomHeaders)
	certEnc, err := s.encrypt(d.CustomCertPEM)
	if err != nil {
		return err
	}
	keyEnc, err := s.encrypt(d.CustomKeyPEM)
	if err != nil {
		return err
	}
	passEnc, err := s.encrypt(d.BasicAuthPass)
	if err != nil {
		return err
	}
	_, err = s.exec(ctx,
		`UPDATE domains SET
			target_service = ?, target_port = ?, path_prefix = ?, https_enabled = ?, force_https = ?,
			custom_headers_json = ?, custom_cert_pem_enc = ?, custom_key_pem_enc = ?,
			basic_auth_user = ?, basic_auth_pass_enc = ?, ip_allowlist = ?, ip_denylist = ?,
			rate_limit_rps = ?, redirect_url = ?, redirect_code = ?, updated_at = ?
		 WHERE id = ?`,
		d.TargetService, d.TargetPort, d.PathPrefix, d.HTTPSEnabled, d.ForceHTTPS,
		string(headersJSON), certEnc, keyEnc,
		d.BasicAuthUser, passEnc, d.IPAllowlist, d.IPDenylist,
		d.RateLimitRPS, d.RedirectURL, d.RedirectCode, d.UpdatedAt, d.ID,
	)
	return err
}

func (s *Store) UpdateDomainTLS(ctx context.Context, id, tlsStatus string, expiresAt int64) error {
	return s.UpdateDomainTLSWithError(ctx, id, tlsStatus, expiresAt, "")
}

func (s *Store) UpdateDomainTLSWithError(ctx context.Context, id, tlsStatus string, expiresAt int64, tlsError string) error {
	_, err := s.exec(ctx, `UPDATE domains SET tls_status = ?, tls_expires_at = ?, tls_error = ?, updated_at = ? WHERE id = ?`,
		tlsStatus, expiresAt, tlsError, time.Now().Unix(), id)
	return err
}

func (s *Store) UpdateDomainNode(ctx context.Context, id, nodeID string) error {
	_, err := s.exec(ctx, `UPDATE domains SET node_id = ?, updated_at = ? WHERE id = ?`, nodeID, time.Now().Unix(), id)
	return err
}

func (s *Store) UpdateDomainsNodeByService(ctx context.Context, serviceID, nodeID string) error {
	_, err := s.exec(ctx, `UPDATE domains SET node_id = ?, updated_at = ? WHERE service_id = ?`, nodeID, time.Now().Unix(), serviceID)
	return err
}

func (s *Store) DeleteDomain(ctx context.Context, id string) error {
	_, err := s.exec(ctx, `DELETE FROM domains WHERE id = ?`, id)
	return err
}
