package hub

import (
	"encoding/json"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

// Envelope is the JSON frame exchanged between Control Plane (Hub) and Remote Agents over WebSocket.
type Envelope struct {
	Type      string          `json:"type"`
	RequestID string          `json:"request_id,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

const (
	HeaderAgentVersion      = "X-Tinypass-Agent-Version"
	HeaderAgentCapabilities = "X-Tinypass-Capabilities"
	HeaderAgentRole         = "X-Tinypass-Agent-Role"
	HeaderClusterNodeID     = "X-Tinypass-Cluster-Node-ID"
	HeaderSwarmNodeID       = "X-Tinypass-Swarm-Node-ID"
	HeaderSwarmHostname     = "X-Tinypass-Swarm-Hostname"
)

const (
	MsgHeartbeat                     = "heartbeat"
	MsgMetricsBatch                  = "metrics_batch"
	MsgContainerEvent                = "container_event"
	MsgSyncRoutes                    = "sync_routes"
	MsgRetryTLS                      = "retry_tls"
	MsgPing                          = "ping"
	MsgDeployService                 = "deploy_service"
	MsgDeployServiceWithBuildSecrets = "deploy_service_build_secrets"
	MsgDeployComposeRollback         = "deploy_compose_rollback"
	MsgDeployLog                     = "deploy_log"
	MsgServiceAction                 = "service_action"
	MsgListTasks                     = "list_tasks"
	MsgVerifyDeployment              = "verify_deployment_readiness"
	MsgStorageRequirements           = "storage_requirements"
	MsgStorageStatus                 = "storage_status"
	MsgPinStorageNode                = "pin_storage_node"
	MsgVerifyStorage                 = "verify_storage_owner"
	MsgDeployStorageVerified         = "deploy_storage_verified"
	MsgServiceActionStorageVerified  = "service_action_storage_verified"
	MsgPruneNode                     = "prune_node"
	MsgFetchLogs                     = "fetch_logs"
	MsgFollowLogs                    = "follow_logs"
	MsgLogBatch                      = "log_batch"
	MsgStopLogs                      = "stop_logs"
	MsgUpdateAgent                   = "update_agent"
	MsgDiscoverApps                  = "discover_apps"
	MsgStopAppSource                 = "stop_app_source"
	MsgRemoveAppSource               = "remove_app_source"
	MsgSwarmInspect                  = "swarm_inspect"
	MsgNetworkDiagnostics            = "network_diagnostics"
	MsgSwarmAction                   = "swarm_action"
	CapSwarmRejoin                   = "swarm_rejoin"
	CapRepairManager                 = "repair_manager_addr"
	CapSwarmScheduling               = "swarm_scheduling"
	MsgWireGuardMesh                 = "wireguard_mesh"
	MsgEnsureSwarmAgent              = "ensure_swarm_agent"
	MsgSyncEdgeIngress               = "sync_edge_ingress"
	MsgBackupVolumes                 = "backup_volumes"
	MsgRestoreVolumes                = "restore_volumes"
	MsgBackupDatabase                = "backup_database"
	MsgRestoreDatabase               = "restore_database"
	MsgRestoreDatabaseToEmpty        = "restore_database_to_empty"
	MsgRestoreMongoScoped            = "restore_mongo_scoped"
	MsgBackupMongoScoped             = "backup_mongo_scoped"
	MsgRunCronJob                    = "run_cron_job"
	MsgDockerResources               = "docker_resources"
	MsgDockerRemoveRes               = "docker_remove_resource"
	MsgServiceFiles                  = "service_files"
	MsgCommandResult                 = "command_result"

	// Remote Interactive PTY Terminal tunneling
	MsgTerminalOpen   = "term_open"
	MsgTerminalData   = "term_data"
	MsgTerminalResize = "term_resize"
	MsgTerminalClose  = "term_close"
)

// AgentCapabilities returns the RPC command types supported by this Agent build.
func AgentCapabilities() []string {
	return []string{
		MsgPing,
		MsgDeployService,
		MsgDeployServiceWithBuildSecrets,
		MsgDeployComposeRollback,
		MsgServiceAction,
		MsgListTasks,
		MsgVerifyDeployment,
		MsgStorageRequirements, MsgStorageStatus, MsgPinStorageNode, MsgVerifyStorage, MsgDeployStorageVerified, MsgServiceActionStorageVerified,
		MsgFetchLogs,
		MsgFollowLogs,
		MsgUpdateAgent,
		MsgDiscoverApps,
		MsgStopAppSource,
		MsgRemoveAppSource,
		MsgSwarmInspect,
		MsgNetworkDiagnostics,
		MsgSwarmAction,
		CapSwarmRejoin,
		CapRepairManager,
		CapSwarmScheduling,
		MsgWireGuardMesh,
		MsgEnsureSwarmAgent,
		MsgSyncEdgeIngress,
		MsgRetryTLS,
		MsgPruneNode,
		MsgBackupVolumes,
		MsgRestoreVolumes,
		MsgBackupDatabase,
		MsgRestoreDatabase,
		MsgRestoreDatabaseToEmpty,
		MsgRestoreMongoScoped,
		MsgBackupMongoScoped,
		MsgRunCronJob,
		MsgDockerResources,
		MsgDockerRemoveRes,
		MsgServiceFiles,
		MsgTerminalOpen,
	}
}

type HeartbeatPayload struct {
	AgentVersion    string               `json:"agent_version"`
	HostIP          string               `json:"host_ip"`
	ServerURL       string               `json:"server_url,omitempty"`
	DockerAvailable bool                 `json:"docker_available"`
	SystemInfo      store.NodeSystemInfo `json:"system_info"`
	Capabilities    []string             `json:"capabilities,omitempty"`
}

type EnsureSwarmAgentPayload struct {
	Remove bool                      `json:"remove,omitempty"`
	Spec   docker.SwarmNodeAgentSpec `json:"spec"`
}

type DomainTLSReport struct {
	Host      string `json:"host"`
	Status    string `json:"status"` // pending | active | expiring | error
	ExpiresAt int64  `json:"expires_at,omitempty"`
	Error     string `json:"error,omitempty"`
}

type ACMEConfigPayload struct {
	Email                 string `json:"email,omitempty"`
	DNS01Provider         string `json:"dns01_provider,omitempty"`
	CFAPIToken            string `json:"cf_api_token,omitempty"`
	AliyunAccessKeyID     string `json:"aliyun_access_key_id,omitempty"`
	AliyunAccessKeySecret string `json:"aliyun_access_key_secret,omitempty"`
	TencentSecretID       string `json:"tencent_secret_id,omitempty"`
	TencentSecretKey      string `json:"tencent_secret_key,omitempty"`
}

type MetricsBatchPayload struct {
	Host       *store.HostMetric       `json:"host,omitempty"`
	Containers []store.ContainerMetric `json:"containers,omitempty"`
	Apps       []store.AppMetric       `json:"apps,omitempty"`
	Samples    []store.RequestSample   `json:"samples,omitempty"`
	DomainTLS  []DomainTLSReport       `json:"domain_tls,omitempty"`
}

type EdgeIngressPayload struct {
	Upstreams []string `json:"upstreams"`
	HTTPPort  int      `json:"http_port,omitempty"`
	HTTPSPort int      `json:"https_port,omitempty"`
}

type ProxyRouteSpec struct {
	DomainID      string            `json:"domain_id"`
	ServiceID     string            `json:"service_id"`
	Host          string            `json:"host"`
	PathPrefix    string            `json:"path_prefix"`
	UpstreamURL   string            `json:"upstream_url"`
	PeerNodeURL   string            `json:"peer_node_url,omitempty"`
	TargetService string            `json:"target_service"`
	TargetPort    int               `json:"target_port"`
	HTTPSEnabled  bool              `json:"https_enabled"`
	ForceHTTPS    bool              `json:"force_https"`
	CustomHeaders map[string]string `json:"custom_headers,omitempty"`
	CustomCertPEM string            `json:"custom_cert_pem,omitempty"`
	CustomKeyPEM  string            `json:"custom_key_pem,omitempty"`
	BasicAuthUser string            `json:"basic_auth_user,omitempty"`
	BasicAuthPass string            `json:"basic_auth_pass,omitempty"`
	IPAllowlist   string            `json:"ip_allowlist,omitempty"`
	IPDenylist    string            `json:"ip_denylist,omitempty"`
	RateLimitRPS  int               `json:"rate_limit_rps,omitempty"`
	RedirectURL   string            `json:"redirect_url,omitempty"`
	RedirectCode  int               `json:"redirect_code,omitempty"`
	Service       *store.Service    `json:"service,omitempty"`
}

type SyncRoutesPayload struct {
	Routes       []ProxyRouteSpec   `json:"routes"`
	ACME         *ACMEConfigPayload `json:"acme,omitempty"`
	RetryHosts   []string           `json:"retry_hosts,omitempty"`
	RetryPending bool               `json:"retry_pending,omitempty"`
}

type RetryTLSResult struct {
	ProxyEnabled     bool              `json:"proxy_enabled"`
	HTTPListenError  string            `json:"http_listen_error,omitempty"`
	HTTPSListenError string            `json:"https_listen_error,omitempty"`
	LegacyAgent      bool              `json:"legacy_agent,omitempty"`
	AgentVersion     string            `json:"agent_version,omitempty"`
	Statuses         []DomainTLSReport `json:"statuses,omitempty"`
}

type DeployServicePayload struct {
	DeploymentID      string                       `json:"deployment_id"`
	Service           store.Service                `json:"service"`
	RegistryAuth      *docker.RegistryAuth         `json:"registry_auth,omitempty"`
	ComposeRegistries []docker.RegistryAuth        `json:"compose_registries,omitempty"`
	OverrideImageTag  string                       `json:"override_image_tag,omitempty"`
	ComposeRollbackID string                       `json:"compose_rollback_id,omitempty"`
	ConfigMounts      []docker.ResolvedConfigMount `json:"config_mounts,omitempty"`
	StorageProof      *docker.StorageProof         `json:"storage_proof,omitempty"`
}

type DeployLogPayload struct {
	DeploymentID string `json:"deployment_id"`
	Line         string `json:"line"`
	Phase        string `json:"phase,omitempty"`
}

type ServiceActionPayload struct {
	Service      store.Service        `json:"service"`
	Action       string               `json:"action"`
	RegistryAuth *docker.RegistryAuth `json:"registry_auth,omitempty"`
	StorageProof *docker.StorageProof `json:"storage_proof,omitempty"`
}

type PinStorageNodePayload struct {
	Service            store.Service `json:"service"`
	StorageNodeID      string        `json:"storage_node_id"`
	AllowRunningSwitch bool          `json:"allow_running_switch,omitempty"`
}

type PinStorageNodeResult struct {
	StorageNodeID         string                       `json:"storage_node_id"`
	PreviousStorageNodeID string                       `json:"previous_storage_node_id,omitempty"`
	OwnerNode             *docker.SwarmNodeInfo        `json:"owner_node,omitempty"`
	Verified              bool                         `json:"verified"`
	ServiceMissing        bool                         `json:"service_missing,omitempty"`
	StorageStatus         *docker.ServiceStorageStatus `json:"storage_status,omitempty"`
}

type FetchLogsPayload struct {
	Service store.Service `json:"service"`
	Tail    int           `json:"tail"`
	TaskID  string        `json:"task_id,omitempty"`
}

type LogBatchPayload struct {
	Entries []docker.LogEntry `json:"entries,omitempty"`
	Done    bool              `json:"done,omitempty"`
	Error   string            `json:"error,omitempty"`
}

type TerminalOpenPayload struct {
	SessionID  string        `json:"session_id"`
	Service    store.Service `json:"service"`
	SubService string        `json:"sub_service,omitempty"`
	Shell      string        `json:"shell"`
}

type TerminalDataPayload struct {
	SessionID string `json:"session_id"`
	DataB64   string `json:"data_b64"`
}

type TerminalResizePayload struct {
	SessionID string `json:"session_id"`
	Rows      int    `json:"rows"`
	Cols      int    `json:"cols"`
}

type TerminalClosePayload struct {
	SessionID string `json:"session_id"`
	Reason    string `json:"reason,omitempty"`
}

type UpdateAgentPayload struct {
	Image string `json:"image"`
	JobID string `json:"job_id,omitempty"`
}

type AppSourcePayload struct {
	Kind           string   `json:"kind"`
	ContainerIDs   []string `json:"container_ids,omitempty"`
	SwarmServiceID string   `json:"swarm_service_id,omitempty"`
	SwarmName      string   `json:"swarm_name,omitempty"`
}

type CommandResultPayload struct {
	OK          bool            `json:"ok"`
	Error       string          `json:"error,omitempty"`
	ContainerID string          `json:"container_id,omitempty"`
	ImageTag    string          `json:"image_tag,omitempty"`
	CommitSHA   string          `json:"commit_sha,omitempty"`
	Lines       []string        `json:"lines,omitempty"`
	Data        json.RawMessage `json:"data,omitempty"`
}

type BackupVolumesPayload struct {
	Service     store.Service `json:"service"`
	HelperImage string        `json:"helper_image,omitempty"`
}

type BackupVolumesResult struct {
	ArchiveBase64 string                       `json:"archive_base64"`
	SizeBytes     int64                        `json:"size_bytes"`
	Manifest      *docker.VolumeBackupManifest `json:"manifest,omitempty"`
}

type RestoreVolumesPayload struct {
	Service       store.Service `json:"service"`
	HelperImage   string        `json:"helper_image,omitempty"`
	ArchiveBase64 string        `json:"archive_base64"`
}

type BackupDatabasePayload struct {
	Service store.Service `json:"service"`
}

type BackupDatabaseResult struct {
	ArchiveBase64 string `json:"archive_base64"`
	SizeBytes     int64  `json:"size_bytes"`
}

type RestoreDatabasePayload struct {
	Service        store.Service `json:"service"`
	SourceDatabase string        `json:"source_database,omitempty"`
	ArchiveBase64  string        `json:"archive_base64"`
}

type RunCronJobPayload struct {
	Request docker.CronExecRequest `json:"request"`
}

type DockerRemoveResourcePayload struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Force bool   `json:"force,omitempty"`
}

type ServiceFilesPayload struct {
	Service store.Service             `json:"service"`
	Request docker.ServiceFileRequest `json:"request"`
}

type VerifyDeploymentPayload struct {
	Service      store.Service `json:"service"`
	DeploymentID string        `json:"deployment_id"`
}
