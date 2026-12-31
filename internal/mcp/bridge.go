package mcp

import (
	"context"

	"github.com/tinypass/tinypass/internal/docker"
	"github.com/tinypass/tinypass/internal/store"
)

// ServerInventoryItem represents a single physical/virtual server or Swarm member node.
type ServerInventoryItem struct {
	ID                string               `json:"id"` // nodeID or "swarm__<clusterID>__<swarmNodeID>"
	DisplayName       string               `json:"display_name"`
	ClusterID         string               `json:"cluster_id"`
	ClusterName       string               `json:"cluster_name"`
	NodeName          string               `json:"node_name"`
	Mode              string               `json:"mode"` // local | remote | swarm_member
	IsSwarmCluster    bool                 `json:"is_swarm_cluster"`
	SwarmNodeID       string               `json:"swarm_node_id,omitempty"`
	SwarmRole         string               `json:"swarm_role,omitempty"`
	SwarmLeader       bool                 `json:"swarm_leader,omitempty"`
	SwarmAvailability string               `json:"swarm_availability,omitempty"`
	SwarmState        string               `json:"swarm_state,omitempty"`
	Status            string               `json:"status"`
	AgentStatus       string               `json:"agent_status"`
	AgentError        string               `json:"agent_error,omitempty"`
	AgentVersion      string               `json:"agent_version,omitempty"`
	NeedsUpdate       bool                 `json:"needs_update,omitempty"`
	HostIP            string               `json:"host_ip,omitempty"`
	PublicIP          string               `json:"public_ip,omitempty"`
	PrivateIP         string               `json:"private_ip,omitempty"`
	SystemInfo        store.NodeSystemInfo `json:"system_info"`
	DockerAvailable   bool                 `json:"docker_available"`
	LastSeenAt        int64                `json:"last_seen_at"`
	LiveMetrics       *store.HostMetric    `json:"live_metrics,omitempty"`
	ContainerCount    int                  `json:"container_count"`
	RunningContainers int                  `json:"running_containers"`
}

// ClusterNodeSummary describes a registered cluster/node enriched with Swarm topology and member servers.
type ClusterNodeSummary struct {
	ID                   string                `json:"id"`
	Name                 string                `json:"name"`
	Mode                 string                `json:"mode"`
	HostIP               string                `json:"host_ip"`
	PublicIP             string                `json:"public_ip,omitempty"`
	PrivateIP            string                `json:"private_ip,omitempty"`
	Status               string                `json:"status"`
	DockerAvailable      bool                  `json:"docker_available"`
	AgentVersion         string                `json:"agent_version"`
	TargetVersion        string                `json:"target_version,omitempty"`
	NeedsUpdate          bool                  `json:"needs_update,omitempty"`
	Labels               []string              `json:"labels"`
	SystemInfo           store.NodeSystemInfo  `json:"system_info"`
	LastSeenAt           int64                 `json:"last_seen_at"`
	SwarmActive          bool                  `json:"swarm_active"`
	SwarmRole            string                `json:"swarm_role"`
	SwarmClusterID       string                `json:"swarm_cluster_id,omitempty"`
	ClusterNodeCount     int                   `json:"cluster_node_count"`
	ClusterOnlineNodes   int                   `json:"cluster_online_nodes"`
	ClusterSampledNodes  int                   `json:"cluster_sampled_nodes"`
	ClusterCPUCores      int                   `json:"cluster_cpu_cores"`
	ClusterMemTotalBytes uint64                `json:"cluster_mem_total_bytes"`
	ServiceCount         int                   `json:"service_count"`
	RunningServices      int                   `json:"running_services"`
	ContainerCount       int                   `json:"container_count"`
	RunningContainers    int                   `json:"running_containers"`
	LiveMetrics          *store.HostMetric     `json:"live_metrics,omitempty"`
	ClusterMembers       []ServerInventoryItem `json:"cluster_members,omitempty"`
}

// NetworkDiagnosticsInput requests Swarm bidirectional connectivity and optional service port checks.
type NetworkDiagnosticsInput struct {
	NodeID        string   `json:"node_id"`
	Members       []string `json:"members,omitempty"`
	ServiceID     string   `json:"service_id,omitempty"`
	PublishedPort int      `json:"published_port,omitempty"`
}

// NetworkDiagnosticNode describes one Swarm member node evaluated in network diagnostics.
type NetworkDiagnosticNode struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	State     string `json:"state"`
	IP        string `json:"ip"`
	PublicIP  string `json:"public_ip"`
	Agent     string `json:"agent"`
	Running   int    `json:"running"`
	Unhealthy int    `json:"unhealthy"`
}

// NetworkDiagnosticService describes the inspected Swarm service port mapping state.
type NetworkDiagnosticService struct {
	Name    string             `json:"name"`
	Mapping store.PortMapping  `json:"mapping"`
	Actual  *store.PortMapping `json:"actual,omitempty"`
	Status  string             `json:"status"`
	Running int                `json:"running"`
}

// NetworkDiagnosticCheck describes one directional TCP probe result.
type NetworkDiagnosticCheck struct {
	Source    string  `json:"source"`
	Target    string  `json:"target"`
	Kind      string  `json:"kind"`
	IP        string  `json:"ip"`
	Port      int     `json:"port"`
	Network   string  `json:"network,omitempty"`
	Status    string  `json:"status"`
	LatencyMS float64 `json:"latency_ms"`
}

// NetworkDiagnosticReport holds the raw network and port diagnostics output.
type NetworkDiagnosticReport struct {
	CheckedAt int64                     `json:"checked_at"`
	Cached    bool                      `json:"cached"`
	Nodes     []NetworkDiagnosticNode   `json:"nodes"`
	Service   *NetworkDiagnosticService `json:"service,omitempty"`
	Checks    []NetworkDiagnosticCheck  `json:"checks"`
}

// DomainDNSResult captures live DNS resolution status against expected cluster public IPs.
type DomainDNSResult struct {
	Host        string   `json:"host"`
	ExpectedIP  string   `json:"expected_ip"`
	ExpectedIPs []string `json:"expected_ips,omitempty"`
	MatchedIP   string   `json:"matched_ip,omitempty"`
	Addresses   []string `json:"addresses"`
	Status      string   `json:"status"`
}

// DomainTLSRetryResult captures synchronous HTTPS certificate retry diagnostics.
type DomainTLSRetryResult struct {
	Host             string `json:"host"`
	Status           string `json:"status"`
	Warning          string `json:"warning,omitempty"`
	HTTPListenError  string `json:"http_listen_error,omitempty"`
	HTTPSListenError string `json:"https_listen_error,omitempty"`
	LegacyAgent      bool   `json:"legacy_agent,omitempty"`
	AgentVersion     string `json:"agent_version,omitempty"`
}

// CreateEnvironmentInput requests creating or cloning a project environment.
type CreateEnvironmentInput struct {
	Name                string `json:"name"`
	SharedEnv           string `json:"shared_env,omitempty"`
	CloneFromEnvID      string `json:"clone_from_env_id,omitempty"`
	CloneServices       bool   `json:"clone_services,omitempty"`
	ConfirmHostBinds    bool   `json:"confirm_host_binds,omitempty"`
	ConfirmSharedConfig bool   `json:"confirm_shared_config,omitempty"`
}

// ClusterAutoPruneInput configures or overrides cluster-wide Docker auto-prune.
type ClusterAutoPruneInput struct {
	Enabled             *bool    `json:"enabled,omitempty"`
	IntervalHours       *int     `json:"interval_hours,omitempty"`
	PruneContainers     *bool    `json:"prune_containers,omitempty"`
	PruneImages         *bool    `json:"prune_images,omitempty"`
	IncludeUnusedImages *bool    `json:"include_unused_images,omitempty"`
	PruneBuildCache     *bool    `json:"prune_build_cache,omitempty"`
	UntilHours          *int     `json:"until_hours,omitempty"`
	IncludeSwarmMembers *bool    `json:"include_swarm_members,omitempty"`
	Scope               *string  `json:"scope,omitempty"`
	NodeIDs             []string `json:"node_ids,omitempty"`
	HasNodeIDs          bool     `json:"-"`
}

// PlatformBridge connects the MCP Engine to live cluster topology, diagnostics, DNS/TLS,
// backups, cron, agent updates, and Swarm orchestration owned by the API server without creating import cycles.
type PlatformBridge interface {
	ListClusterNodes(ctx context.Context) ([]ClusterNodeSummary, error)
	ListServerInventory(ctx context.Context) ([]ServerInventoryItem, error)
	InspectSwarmCluster(ctx context.Context, nodeID string, refresh bool) (*docker.SwarmClusterInfo, string, error)
	SyncSwarmAgents(ctx context.Context, nodeID string, force bool) (*docker.SwarmClusterInfo, error)
	CheckStatefulNodeImpact(ctx context.Context, managerNodeID, swarmNodeID string) ([]string, error)
	RunNetworkDiagnostics(ctx context.Context, input NetworkDiagnosticsInput) (*NetworkDiagnosticReport, error)
	NormalizeDomainHost(raw string) string
	CheckDomainDNS(ctx context.Context, nodeID, host string) (DomainDNSResult, error)
	RetryDomainTLS(ctx context.Context, domainID string) (*DomainTLSRetryResult, error)
	ClusterHostSeries(ctx context.Context, nodeID, rangeStr string) ([]store.HostMetric, error)
	PopulateServiceTaskDetails(ctx context.Context, svc *store.Service, tasks []docker.SwarmTask)

	// Environments
	CreateProjectEnvironment(ctx context.Context, u *store.User, projectID string, req CreateEnvironmentInput) (map[string]any, error)

	// Cron Jobs
	NextCronRunUnix(expr string) (int64, error)
	TriggerCronJobNow(ctx context.Context, job *store.CronJob) (*store.CronRun, error)

	// Backups (service & platform)
	RunServiceBackup(ctx context.Context, svc *store.Service, storageID string) (*store.BackupRecord, error)
	RestoreServiceBackup(ctx context.Context, recordID, targetServiceID string) error
	DeleteBackupRecord(ctx context.Context, recordID string) error
	TestBackupStorage(ctx context.Context, storageID string) (string, error)
	GetPlatformBackups(ctx context.Context) (map[string]any, error)
	RunPlatformBackupNow(ctx context.Context, storageID *string, includeCerts *bool, note string) (*store.PlatformBackupRecord, error)

	// Notifications
	TestNotificationChannel(ctx context.Context, channelID string) error

	// Agent updates & Cluster Auto-Prune
	StartBatchAgentUpdate(ctx context.Context, nodeIDs []string, force bool) (any, error)
	GetAgentUpdateStatus(ctx context.Context, jobID string) (map[string]any, error)
	GetClusterAutoPrune(ctx context.Context) (any, error)
	UpdateClusterAutoPrune(ctx context.Context, input ClusterAutoPruneInput) (any, error)
	RunClusterAutoPruneNow(ctx context.Context, override *ClusterAutoPruneInput) (map[string]any, error)

	// Advanced read-only diagnostics, monitoring & migration discovery
	GetSystemSettingsSummary(ctx context.Context) map[string]any
	GetServiceMonitoringSummary(ctx context.Context, u *store.User, nodeID string) map[string]any
	GetWireGuardMeshPlan(ctx context.Context, nodeID, subnetCIDR string, inspectLive bool) (any, error)
	GetWireGuardMeshStatus(ctx context.Context, nodeID, jobID string) (map[string]any, error)
	VerifyWireGuardMesh(ctx context.Context, nodeID string) (map[string]any, error)
	GetSwarmSwitchPlan(ctx context.Context, nodeID, targetMode string) (any, error)
	GetSwarmSwitchStatus(ctx context.Context, nodeID, jobID string) (map[string]any, error)
	ScanMigrateApps(ctx context.Context, nodeID string) (map[string]any, error)
}
