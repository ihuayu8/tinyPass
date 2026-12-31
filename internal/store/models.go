package store

import (
	"crypto/rand"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/tinypass/tinypass/internal/netutil"
)

// NewID generates a lexicographically sortable ULID.
func NewID() string {
	return ulid.MustNew(ulid.Timestamp(time.Now().UTC()), rand.Reader).String()
}

type User struct {
	ID           string `json:"id"`
	Email        string `json:"email"`
	Name         string `json:"name"`
	PasswordHash string `json:"-"`
	GlobalRole   string `json:"global_role"` // owner | admin | member
	Disabled     bool   `json:"disabled"`
	TOTPSecret   string `json:"-"`
	TOTPEnabled  bool   `json:"totp_enabled"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

type APIToken struct {
	ID         string `json:"id"`
	UserID     string `json:"user_id"`
	Name       string `json:"name"`
	TokenHash  string `json:"-"`
	Prefix     string `json:"prefix"`
	Scope      string `json:"scope"`
	ExpiresAt  int64  `json:"expires_at"`
	LastUsedAt int64  `json:"last_used_at"`
	CreatedAt  int64  `json:"created_at"`
}

type AuditLog struct {
	ID           string `json:"id"`
	UserID       string `json:"user_id"`
	UserEmail    string `json:"user_email"`
	UserName     string `json:"user_name"`
	Action       string `json:"action"`
	ResourceType string `json:"resource_type"`
	ResourceID   string `json:"resource_id"`
	ResourceName string `json:"resource_name"`
	Status       string `json:"status"` // success | failed | denied
	Source       string `json:"source"` // web | api_token | mcp | ai_assistant | webhook | system
	DetailJSON   string `json:"detail_json"`
	ErrorMsg     string `json:"error_msg"`
	IP           string `json:"ip"`
	UserAgent    string `json:"user_agent"`
	CreatedAt    int64  `json:"created_at"`
}

type AuditLogFilter struct {
	Query        string
	Action       string
	Category     string
	ResourceType string
	ResourceID   string
	UserID       string
	UserEmail    string
	Status       string
	Source       string
	From         int64
	To           int64
	Page         int
	PageSize     int
}

type AuditLogPage struct {
	Items      []AuditLog `json:"items"`
	Total      int64      `json:"total"`
	Page       int        `json:"page"`
	PageSize   int        `json:"page_size"`
	TotalPages int        `json:"total_pages"`
}

type AuditBucketCount struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

type AuditActorSummary struct {
	UserID    string `json:"user_id"`
	UserEmail string `json:"user_email"`
	UserName  string `json:"user_name"`
	Count     int64  `json:"count"`
}

type AuditStats struct {
	Total           int64               `json:"total"`
	Last24h         int64               `json:"last_24h"`
	Failed24h       int64               `json:"failed_24h"`
	ActiveActors24h int64               `json:"active_actors_24h"`
	RetentionDays   int                 `json:"retention_days"`
	ByStatus        []AuditBucketCount  `json:"by_status"`
	BySource        []AuditBucketCount  `json:"by_source"`
	ByResourceType  []AuditBucketCount  `json:"by_resource_type"`
	TopActions      []AuditBucketCount  `json:"top_actions"`
	TopActors       []AuditActorSummary `json:"top_actors"`
	DistinctActions []string            `json:"distinct_actions"`
}

type NodeSystemInfo struct {
	PublicIP       string `json:"public_ip,omitempty"`
	PrivateIP      string `json:"private_ip,omitempty"`
	Hostname       string `json:"hostname,omitempty"`
	SwarmNodeID    string `json:"swarm_node_id,omitempty"`
	SwarmClusterID string `json:"swarm_cluster_id,omitempty"`
	SwarmRole      string `json:"swarm_role,omitempty"`
	OS             string `json:"os"`
	Platform       string `json:"platform"`
	Kernel         string `json:"kernel"`
	Arch           string `json:"arch"`
	CPUCores       int    `json:"cpu_cores"`
	MemTotalBytes  uint64 `json:"mem_total_bytes"`
	DockerVersion  string `json:"docker_version"`
	UptimeSec      uint64 `json:"uptime_sec"`
}

type Node struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Mode            string         `json:"mode"` // local | remote
	HostIP          string         `json:"host_ip"`
	TokenHash       string         `json:"-"`
	Labels          []string       `json:"labels"`
	Status          string         `json:"status"` // online | offline | degraded
	AgentVersion    string         `json:"agent_version"`
	SystemInfo      NodeSystemInfo `json:"system_info"`
	DockerAvailable bool           `json:"docker_available"`
	LastSeenAt      int64          `json:"last_seen_at"`
	CreatedAt       int64          `json:"created_at"`
	UpdatedAt       int64          `json:"updated_at"`
}

// PublicIP prefers the address supplied at registration over automated detection.
func (n Node) PublicIP() string {
	if ip := netutil.PublicIP(n.HostIP); ip != "" {
		return ip
	}
	return netutil.PublicIP(n.SystemInfo.PublicIP)
}

// IsHiddenControlPlane reports whether this node is the local control plane running
// without a usable Docker Engine (control-plane-only mode), so it cannot host workloads
// and should be automatically hidden from cluster listings.
func (n Node) IsHiddenControlPlane() bool {
	return n.Mode == "local" && !n.DockerAvailable
}

// FilterVisibleNodes removes an unavailable local control-plane-only node from a node list.
func FilterVisibleNodes(nodes []Node) []Node {
	out := make([]Node, 0, len(nodes))
	for _, n := range nodes {
		if n.IsHiddenControlPlane() {
			continue
		}
		out = append(out, n)
	}
	return out
}

type Project struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Slug         string `json:"slug"`
	Description  string `json:"description"`
	CreatedBy    string `json:"created_by"`
	ServiceCount int    `json:"service_count,omitempty"`
	RunningCount int    `json:"running_count,omitempty"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

type ProjectMember struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	UserID    string `json:"user_id"`
	UserEmail string `json:"user_email,omitempty"`
	UserName  string `json:"user_name,omitempty"`
	Role      string `json:"role"` // developer | viewer
	CreatedAt int64  `json:"created_at"`
}

type Environment struct {
	ID               string   `json:"id"`
	ProjectID        string   `json:"project_id"`
	Name             string   `json:"name"`
	SharedEnv        string   `json:"shared_env"` // decrypted .env text when returned to authorized callers
	CreatedAt        int64    `json:"created_at"`
	SharedServiceIDs []string `json:"shared_service_ids"`
}

type VolumeMount struct {
	Type     string `json:"type"` // volume | bind
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only"`
}

type PortMapping struct {
	HostPort      int    `json:"host_port"`
	ContainerPort int    `json:"container_port"`
	Protocol      string `json:"protocol"`     // tcp | udp
	PublishMode   string `json:"publish_mode"` // ingress | host
}

type FileMount struct {
	MountPath string `json:"mount_path"`
	Content   string `json:"content"`
}

// SwarmPlacementPreference defines a Docker Swarm placement spread preference
// (e.g. Spread: "node.labels.zone").
type SwarmPlacementPreference struct {
	Spread string `json:"spread"`
}

// SwarmConfig stores comprehensive Docker Swarm scheduling, placement, rollout,
// rollback, restart, and service discovery settings for a Swarm-backed service.
type SwarmConfig struct {
	// Mode selects "replicated" (default) or "global".
	Mode string `json:"mode,omitempty"`

	// Placement controls which Swarm nodes may run tasks and how replicas spread.
	Constraints        []string                   `json:"constraints,omitempty"`
	Preferences        []SwarmPlacementPreference `json:"preferences,omitempty"`
	MaxReplicasPerNode int                        `json:"max_replicas_per_node,omitempty"`

	// UpdateConfig overrides (nil/zero keeps tinyPass defaults).
	UpdateParallelism     *int    `json:"update_parallelism,omitempty"`
	UpdateDelaySec        *int    `json:"update_delay_sec,omitempty"`
	UpdateFailureAction   string  `json:"update_failure_action,omitempty"`    // rollback | pause | continue
	UpdateMonitorSec      int     `json:"update_monitor_sec,omitempty"`       // seconds
	UpdateMaxFailureRatio float64 `json:"update_max_failure_ratio,omitempty"` // 0..1

	// RollbackConfig overrides.
	RollbackParallelism     *int    `json:"rollback_parallelism,omitempty"`
	RollbackDelaySec        *int    `json:"rollback_delay_sec,omitempty"`
	RollbackFailureAction   string  `json:"rollback_failure_action,omitempty"`    // pause | continue
	RollbackMonitorSec      int     `json:"rollback_monitor_sec,omitempty"`       // seconds
	RollbackMaxFailureRatio float64 `json:"rollback_max_failure_ratio,omitempty"` // 0..1
	RollbackOrder           string  `json:"rollback_order,omitempty"`             // stop-first | start-first

	// RestartPolicy detail fields (Condition remains on Service.RestartPolicy).
	RestartDelaySec    int `json:"restart_delay_sec,omitempty"`
	RestartMaxAttempts int `json:"restart_max_attempts,omitempty"`
	RestartWindowSec   int `json:"restart_window_sec,omitempty"`

	// Task runtime & cluster discovery.
	StopGracePeriodSec int    `json:"stop_grace_period_sec,omitempty"`
	EndpointMode       string `json:"endpoint_mode,omitempty"` // vip | dnsrr
	Hostname           string `json:"hostname,omitempty"`
}

// EffectiveMode returns "global" when configured as global, otherwise "replicated".
func (c SwarmConfig) EffectiveMode() string {
	if c.Mode == "global" {
		return "global"
	}
	return "replicated"
}

// IsEmpty reports whether no non-default Swarm scheduling options are configured.
func (c SwarmConfig) IsEmpty() bool {
	return (c.Mode == "" || c.Mode == "replicated") &&
		len(c.Constraints) == 0 &&
		len(c.Preferences) == 0 &&
		c.MaxReplicasPerNode == 0 &&
		c.UpdateParallelism == nil &&
		c.UpdateDelaySec == nil &&
		c.UpdateFailureAction == "" &&
		c.UpdateMonitorSec == 0 &&
		c.UpdateMaxFailureRatio == 0 &&
		c.RollbackParallelism == nil &&
		c.RollbackDelaySec == nil &&
		c.RollbackFailureAction == "" &&
		c.RollbackMonitorSec == 0 &&
		c.RollbackMaxFailureRatio == 0 &&
		c.RollbackOrder == "" &&
		c.RestartDelaySec == 0 &&
		c.RestartMaxAttempts == 0 &&
		c.RestartWindowSec == 0 &&
		c.StopGracePeriodSec == 0 &&
		(c.EndpointMode == "" || c.EndpointMode == "vip") &&
		c.Hostname == ""
}

type Registry struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ServerURL string `json:"server_url"` // e.g. docker.io, ghcr.io, registry.cn-hangzhou.aliyuncs.com
	Username  string `json:"username"`
	Password  string `json:"password,omitempty"`
	CreatedBy string `json:"created_by"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

type Service struct {
	ID                  string            `json:"id"`
	EnvironmentID       string            `json:"environment_id"`
	ProjectID           string            `json:"project_id"`
	NodeID              string            `json:"node_id"`
	NodeName            string            `json:"node_name,omitempty"`
	RegistryID          string            `json:"registry_id"`
	Name                string            `json:"name"`
	Type                string            `json:"type"`        // app | compose
	SourceType          string            `json:"source_type"` // image | git | raw_compose
	Image               string            `json:"image"`
	GitURL              string            `json:"git_url"`
	GitBranch           string            `json:"git_branch"`
	GitToken            string            `json:"git_token,omitempty"`
	GitSSHKey           string            `json:"git_ssh_key,omitempty"`
	GitSSHKeySet        bool              `json:"git_ssh_key_set,omitempty"`
	BuildPack           string            `json:"build_pack,omitempty"` // dockerfile | auto | nixpacks
	BuildArgs           string            `json:"build_args,omitempty"`
	DockerfilePath      string            `json:"dockerfile_path"`
	BuildContext        string            `json:"build_context"`
	ComposePath         string            `json:"compose_path,omitempty"`
	ComposeYAML         string            `json:"compose_yaml"`
	EnvVars             string            `json:"env_vars"` // KEY=VALUE lines
	Volumes             []VolumeMount     `json:"volumes"`
	FileMounts          []FileMount       `json:"file_mounts"`
	Ports               []PortMapping     `json:"ports"`
	Command             string            `json:"command"`
	Workdir             string            `json:"workdir"`
	Replicas            int               `json:"replicas"`
	UpdateOrder         string            `json:"update_order"` // start-first | stop-first
	SwarmConfig         SwarmConfig       `json:"swarm_config"`
	CPULimit            float64           `json:"cpu_limit"`
	CPUReservation      float64           `json:"cpu_reservation"`
	MemLimitMB          int64             `json:"mem_limit_mb"`
	MemReservationMB    int64             `json:"mem_reservation_mb"`
	RestartPolicy       string            `json:"restart_policy"`
	HealthcheckPath     string            `json:"healthcheck_path"`
	HealthcheckPort     int               `json:"healthcheck_port"`
	HealthcheckInterval int               `json:"healthcheck_interval"`
	CustomLabels        map[string]string `json:"custom_labels"`
	WebhookToken        string            `json:"webhook_token"`
	WebhookSecret       string            `json:"webhook_secret,omitempty"`
	AutoDeploy          bool              `json:"auto_deploy"`
	ZeroDowntime        bool              `json:"zero_downtime"`
	DBEngine            string            `json:"db_engine,omitempty"` // postgres | mysql | mariadb | redis | mongo
	DBName              string            `json:"db_name,omitempty"`
	DBUser              string            `json:"db_user,omitempty"`
	DBPassword          string            `json:"db_password,omitempty"`
	Status              string            `json:"status"` // idle | deploying | running | stopped | error
	ContainerID         string            `json:"container_id"`
	CurrentDeploymentID string            `json:"current_deployment_id"`
	Domains             []Domain          `json:"domains,omitempty"`
	CreatedAt           int64             `json:"created_at"`
	UpdatedAt           int64             `json:"updated_at"`
}

type Deployment struct {
	ID          string `json:"id"`
	ServiceID   string `json:"service_id"`
	ServiceName string `json:"service_name,omitempty"`
	NodeID      string `json:"node_id"`
	Status      string `json:"status"` // queued | building | running | success | failed | cancelled
	Phase       string `json:"phase,omitempty"`
	TriggerType string `json:"trigger_type"`
	TriggeredBy string `json:"triggered_by"`
	ImageTag    string `json:"image_tag"`
	CommitSHA   string `json:"commit_sha"`
	LogPath     string `json:"log_path"`
	ErrorMsg    string `json:"error_msg"`
	StartedAt   int64  `json:"started_at"`
	FinishedAt  int64  `json:"finished_at"`
}

type Domain struct {
	ID            string            `json:"id"`
	ServiceID     string            `json:"service_id"`
	NodeID        string            `json:"node_id"`
	TargetService string            `json:"target_service"` // compose sub-service or empty for app
	TargetPort    int               `json:"target_port"`
	Host          string            `json:"host"`
	PathPrefix    string            `json:"path_prefix"`
	HTTPSEnabled  bool              `json:"https_enabled"`
	ForceHTTPS    bool              `json:"force_https"`
	TLSStatus     string            `json:"tls_status"` // none | pending | active | expiring | error
	TLSExpiresAt  int64             `json:"tls_expires_at"`
	TLSLastError  string            `json:"tls_error,omitempty"`
	CustomHeaders map[string]string `json:"custom_headers"`
	CustomCertPEM string            `json:"custom_cert_pem,omitempty"`
	CustomKeyPEM  string            `json:"-"`
	HasCustomCert bool              `json:"has_custom_cert,omitempty"`
	BasicAuthUser string            `json:"basic_auth_user,omitempty"`
	BasicAuthPass string            `json:"-"`
	HasBasicAuth  bool              `json:"has_basic_auth,omitempty"`
	IPAllowlist   string            `json:"ip_allowlist,omitempty"`
	IPDenylist    string            `json:"ip_denylist,omitempty"`
	RateLimitRPS  int               `json:"rate_limit_rps,omitempty"`
	RedirectURL   string            `json:"redirect_url,omitempty"`
	RedirectCode  int               `json:"redirect_code,omitempty"`
	CreatedAt     int64             `json:"created_at"`
	UpdatedAt     int64             `json:"updated_at"`
}

type NetInterfaceMetric struct {
	Name      string  `json:"name"`
	RxBps     float64 `json:"rx_bps"`
	TxBps     float64 `json:"tx_bps"`
	RxBytes   uint64  `json:"rx_bytes"`
	TxBytes   uint64  `json:"tx_bytes"`
	RxPackets uint64  `json:"rx_packets,omitempty"`
	TxPackets uint64  `json:"tx_packets,omitempty"`
	ErrCount  uint64  `json:"err_count,omitempty"`
	DropCount uint64  `json:"drop_count,omitempty"`
}

type HostMetric struct {
	NodeID         string               `json:"node_id"`
	Timestamp      int64                `json:"ts_sec"`
	Granularity    string               `json:"granularity"` // 5s | 1m | 5m | 1h
	CPUPct         float64              `json:"cpu_pct"`
	CPUUser        float64              `json:"cpu_user"`
	CPUSys         float64              `json:"cpu_sys"`
	CPUIOWait      float64              `json:"cpu_iowait"`
	Load1          float64              `json:"load1"`
	Load5          float64              `json:"load5"`
	Load15         float64              `json:"load15"`
	MemUsedBytes   uint64               `json:"mem_used_bytes"`
	MemTotalBytes  uint64               `json:"mem_total_bytes"`
	MemPct         float64              `json:"mem_pct"`
	SwapPct        float64              `json:"swap_pct"`
	DiskUsedBytes  uint64               `json:"disk_used_bytes"`
	DiskTotalBytes uint64               `json:"disk_total_bytes"`
	DiskPct        float64              `json:"disk_pct"`
	NetRxBps       float64              `json:"net_rx_bps"`
	NetTxBps       float64              `json:"net_tx_bps"`
	NetRxBytes     uint64               `json:"net_rx_bytes"`
	NetTxBytes     uint64               `json:"net_tx_bytes"`
	NetRxPPS       float64              `json:"net_rx_pps"`
	NetTxPPS       float64              `json:"net_tx_pps"`
	NetInterfaces  []NetInterfaceMetric `json:"net_interfaces,omitempty"`
	LatencyCTMs    float64              `json:"latency_ct_ms"`
	LatencyCUMs    float64              `json:"latency_cu_ms"`
	LatencyCMMs    float64              `json:"latency_cm_ms"`
	LatencyBGPMs   float64              `json:"latency_bgp_ms"`
	LatencyCTLoss  float64              `json:"latency_ct_loss"`
	LatencyCULoss  float64              `json:"latency_cu_loss"`
	LatencyCMLoss  float64              `json:"latency_cm_loss"`
	LatencyBGPLoss float64              `json:"latency_bgp_loss"`
	DiskReadBps    float64              `json:"disk_read_bps"`
	DiskWriteBps   float64              `json:"disk_write_bps"`
}

// HostTrafficBucket records accumulated inbound/outbound traffic and peak rates for one server hour.
type HostTrafficBucket struct {
	NodeID    string  `json:"node_id"`
	HourTS    int64   `json:"hour_ts"`
	RxBytes   uint64  `json:"rx_bytes"`
	TxBytes   uint64  `json:"tx_bytes"`
	PeakRxBps float64 `json:"peak_rx_bps"`
	PeakTxBps float64 `json:"peak_tx_bps"`
}

// HostTrafficConfig stores optional per-server monthly traffic quota and billing reset settings.
type HostTrafficConfig struct {
	NodeID     string `json:"node_id"`
	QuotaBytes uint64 `json:"quota_bytes"` // 0 means unlimited
	ResetDay   int    `json:"reset_day"`   // 1..28
	Direction  string `json:"direction"`   // both | tx | rx | max
	UpdatedAt  int64  `json:"updated_at"`
}

type ContainerMetric struct {
	NodeID         string  `json:"node_id"`
	ServiceID      string  `json:"service_id"`
	ContainerID    string  `json:"container_id"`
	ContainerName  string  `json:"container_name"`
	StartedAt      string  `json:"started_at,omitempty"` // live Docker state, not a rollup metric
	Image          string  `json:"image,omitempty"`
	SwarmService   string  `json:"swarm_service,omitempty"`
	ComposeProject string  `json:"compose_project,omitempty"`
	Timestamp      int64   `json:"ts_sec"`
	Granularity    string  `json:"granularity"`
	CPUPct         float64 `json:"cpu_pct"`
	MemBytes       uint64  `json:"mem_bytes"`
	MemLimitBytes  uint64  `json:"mem_limit_bytes"`
	MemPct         float64 `json:"mem_pct"`
	NetRxBps       float64 `json:"net_rx_bps"`
	NetTxBps       float64 `json:"net_tx_bps"`
	BlockReadBps   float64 `json:"block_read_bps"`
	BlockWriteBps  float64 `json:"block_write_bps"`
	PIDs           uint64  `json:"pids"`
	Status         string  `json:"status"`
	Health         string  `json:"health,omitempty"`
	RestartCount   int     `json:"restart_count"`
}

type AppMetric struct {
	ServiceID    string  `json:"service_id"`
	DomainID     string  `json:"domain_id"`
	NodeID       string  `json:"node_id"`
	Host         string  `json:"host"`
	Timestamp    int64   `json:"ts_sec"`
	Granularity  string  `json:"granularity"`
	ReqCount     int64   `json:"req_count"`
	RPS          float64 `json:"rps"`
	Status2xx    int64   `json:"status_2xx"`
	Status3xx    int64   `json:"status_3xx"`
	Status4xx    int64   `json:"status_4xx"`
	Status5xx    int64   `json:"status_5xx"`
	LatencyAvgMs float64 `json:"latency_avg_ms"`
	LatencyP50Ms float64 `json:"latency_p50_ms"`
	LatencyP95Ms float64 `json:"latency_p95_ms"`
	LatencyP99Ms float64 `json:"latency_p99_ms"`
	BytesIn      int64   `json:"bytes_in"`
	BytesOut     int64   `json:"bytes_out"`
	ActiveConns  int64   `json:"active_conns"`
}

type RequestSample struct {
	ServiceID string  `json:"service_id"`
	DomainID  string  `json:"domain_id"`
	Host      string  `json:"host"`
	Method    string  `json:"method"`
	Path      string  `json:"path"`
	Status    int     `json:"status"`
	LatencyMs float64 `json:"latency_ms"`
	BytesOut  int64   `json:"bytes_out"`
	Timestamp int64   `json:"ts_sec"`
}

type UptimeCheck struct {
	ServiceID  string  `json:"service_id"`
	DomainID   string  `json:"domain_id"`
	Host       string  `json:"host,omitempty"`
	Timestamp  int64   `json:"ts_sec"`
	OK         bool    `json:"ok"`
	StatusCode int     `json:"status_code"`
	LatencyMs  float64 `json:"latency_ms"`
	ErrorMsg   string  `json:"error_msg"`
}

type AlertRule struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Scope       string  `json:"scope"` // node | container | app
	TargetID    string  `json:"target_id"`
	MetricType  string  `json:"metric_type"` // cpu_pct | mem_pct | disk_pct | err_5xx_rate | p99_ms | node_offline | container_down
	Operator    string  `json:"operator"`    // gt | lt | eq
	Threshold   float64 `json:"threshold"`
	DurationSec int     `json:"duration_sec"`
	CooldownSec int     `json:"cooldown_sec"`
	ChannelID   string  `json:"channel_id,omitempty"`
	ChannelType string  `json:"channel_type"` // webhook | telegram | feishu | dingtalk | wecom | slack | discord | email
	WebhookURL  string  `json:"webhook_url"`
	Enabled     bool    `json:"enabled"`
	LastFiredAt int64   `json:"last_fired_at"`
	CreatedAt   int64   `json:"created_at"`
}

type NotificationChannel struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Type      string            `json:"type"` // webhook | feishu | dingtalk | wecom | telegram | slack | discord | email
	Config    map[string]string `json:"config"`
	Events    []string          `json:"events"` // deploy_success | deploy_failed | backup_failed | cert_expiring | cron_failed | alert_fired
	Enabled   bool              `json:"enabled"`
	CreatedAt int64             `json:"created_at"`
	UpdatedAt int64             `json:"updated_at"`
}

type CronJob struct {
	ID           string `json:"id"`
	ProjectID    string `json:"project_id"`
	ServiceID    string `json:"service_id,omitempty"`
	ServiceName  string `json:"service_name,omitempty"`
	NodeID       string `json:"node_id"`
	Name         string `json:"name"`
	Mode         string `json:"mode"` // exec | container
	CronExpr     string `json:"cron_expr"`
	Command      string `json:"command"`
	Image        string `json:"image,omitempty"`
	Enabled      bool   `json:"enabled"`
	TimeoutSec   int    `json:"timeout_sec"`
	NotifyOnFail bool   `json:"notify_on_fail"`
	LastRunAt    int64  `json:"last_run_at"`
	LastStatus   string `json:"last_status"` // idle | running | success | failed
	NextRunAt    int64  `json:"next_run_at"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

type CronRun struct {
	ID         string `json:"id"`
	JobID      string `json:"job_id"`
	Status     string `json:"status"` // running | success | failed
	ExitCode   int    `json:"exit_code"`
	Output     string `json:"output"`
	ErrorMsg   string `json:"error_msg,omitempty"`
	StartedAt  int64  `json:"started_at"`
	FinishedAt int64  `json:"finished_at"`
	DurationMs int64  `json:"duration_ms"`
}

type AlertEvent struct {
	ID         string  `json:"id"`
	RuleID     string  `json:"rule_id"`
	RuleName   string  `json:"rule_name"`
	Scope      string  `json:"scope"`
	TargetID   string  `json:"target_id"`
	Severity   string  `json:"severity"` // warning | critical
	State      string  `json:"state"`    // firing | resolved
	Message    string  `json:"message"`
	Value      float64 `json:"value"`
	CreatedAt  int64   `json:"created_at"`
	ResolvedAt int64   `json:"resolved_at"`
}

type BackupStorage struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"` // local | s3
	Endpoint  string `json:"endpoint"`
	Region    string `json:"region"`
	Bucket    string `json:"bucket"`
	Prefix    string `json:"prefix"`
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key,omitempty"`
	CreatedAt int64  `json:"created_at"`
}

type BackupPolicy struct {
	ID             string `json:"id"`
	ServiceID      string `json:"service_id"`
	ServiceName    string `json:"service_name,omitempty"`
	StorageID      string `json:"storage_id"`
	StorageName    string `json:"storage_name,omitempty"`
	IntervalHours  int    `json:"interval_hours"` // e.g. 6, 12, 24, 168
	RetentionCount int    `json:"retention_count"`
	Enabled        bool   `json:"enabled"`
	LastRunAt      int64  `json:"last_run_at"`
	CreatedAt      int64  `json:"created_at"`
}

type BackupRecord struct {
	ID         string `json:"id"`
	PolicyID   string `json:"policy_id"`
	ServiceID  string `json:"service_id"`
	StorageID  string `json:"storage_id"`
	Filename   string `json:"filename"`
	LocalPath  string `json:"local_path"`
	RemoteKey  string `json:"remote_key"`
	SizeBytes  int64  `json:"size_bytes"`
	Status     string `json:"status"` // running | success | failed
	ErrorMsg   string `json:"error_msg"`
	CreatedAt  int64  `json:"created_at"`
	FinishedAt int64  `json:"finished_at"`
}

type PlatformBackupPolicy struct {
	Enabled        bool   `json:"enabled"`
	StorageID      string `json:"storage_id"`
	IntervalHours  int    `json:"interval_hours"`
	RetentionCount int    `json:"retention_count"`
	IncludeCerts   bool   `json:"include_certs"`
	LastRunAt      int64  `json:"last_run_at"`
	LastStatus     string `json:"last_status"`
	LastError      string `json:"last_error,omitempty"`
}

type PlatformBackupRecord struct {
	ID            string `json:"id"`
	TriggerType   string `json:"trigger_type"` // manual | scheduled | pre_restore
	StorageID     string `json:"storage_id"`
	StorageName   string `json:"storage_name,omitempty"`
	Filename      string `json:"filename"`
	LocalPath     string `json:"local_path"`
	RemoteKey     string `json:"remote_key"`
	SizeBytes     int64  `json:"size_bytes"`
	DBDialect     string `json:"db_dialect"`
	IncludesCerts bool   `json:"includes_certs"`
	Note          string `json:"note,omitempty"`
	Status        string `json:"status"` // running | success | failed
	ErrorMsg      string `json:"error_msg,omitempty"`
	CreatedAt     int64  `json:"created_at"`
	FinishedAt    int64  `json:"finished_at"`
}

// ConfigMap represents a reusable, versioned configuration or encrypted secret bundle
// scoped to global, project, or environment level (Kubernetes ConfigMap / Secret equivalent).
type ConfigMap struct {
	ID              string            `json:"id"`
	Scope           string            `json:"scope"` // global | project | environment
	ProjectID       string            `json:"project_id"`
	ProjectName     string            `json:"project_name,omitempty"`
	EnvironmentID   string            `json:"environment_id"`
	EnvironmentName string            `json:"environment_name,omitempty"`
	Name            string            `json:"name"`
	Kind            string            `json:"kind"` // config | secret
	Description     string            `json:"description"`
	Data            map[string]string `json:"data"`
	Keys            []string          `json:"keys,omitempty"`
	CurrentVersion  int               `json:"current_version"`
	Immutable       bool              `json:"immutable"`
	Labels          map[string]string `json:"labels"`
	RefCount        int               `json:"ref_count,omitempty"`
	OutdatedCount   int               `json:"outdated_count,omitempty"`
	CreatedBy       string            `json:"created_by"`
	CreatedAt       int64             `json:"created_at"`
	UpdatedAt       int64             `json:"updated_at"`
}

type ConfigMapRevision struct {
	ID          string            `json:"id"`
	ConfigMapID string            `json:"config_map_id"`
	Version     int               `json:"version"`
	Data        map[string]string `json:"data"`
	ChangeNote  string            `json:"change_note"`
	CreatedBy   string            `json:"created_by"`
	CreatedAt   int64             `json:"created_at"`
}

// ServiceConfigRef binds a ConfigMap/Secret to a service as either a file/dir mount or envFrom injection.
type ServiceConfigRef struct {
	ID               string `json:"id"`
	ServiceID        string `json:"service_id"`
	ServiceName      string `json:"service_name,omitempty"`
	ServiceStatus    string `json:"service_status,omitempty"`
	ServiceType      string `json:"service_type,omitempty"`
	ProjectID        string `json:"project_id,omitempty"`
	ConfigMapID      string `json:"config_map_id"`
	ConfigMapName    string `json:"config_map_name,omitempty"`
	ConfigMapKind    string `json:"config_map_kind,omitempty"`
	ConfigMapScope   string `json:"config_map_scope,omitempty"`
	CurrentVersion   int    `json:"current_version,omitempty"`
	MountType        string `json:"mount_type"` // file | env_from
	SubKey           string `json:"sub_key"`    // empty = mount all keys as files under MountPath; non-empty = single key to MountPath
	MountPath        string `json:"mount_path"` // container path when MountType == "file"
	FileMode         string `json:"file_mode"`  // octal e.g. "0644" or "0600"
	EnvPrefix        string `json:"env_prefix"` // optional prefix when MountType == "env_from"
	TargetSubService string `json:"target_sub_service"`
	PinnedVersion    int    `json:"pinned_version"`  // 0 = follow latest
	AppliedVersion   int    `json:"applied_version"` // version active in last successful deploy
	AutoReload       bool   `json:"auto_reload"`
	CreatedAt        int64  `json:"created_at"`
}

type AISession struct {
	ID           string `json:"id"`
	UserID       string `json:"-"`
	Title        string `json:"title"`
	ContextJSON  string `json:"-"`
	Running      bool   `json:"running,omitempty"`
	MessageCount int    `json:"message_count,omitempty"`
	CreatedAt    int64  `json:"created_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

type AIToolTrace struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Arguments  map[string]any `json:"arguments,omitempty"`
	Result     string         `json:"result,omitempty"`
	Status     string         `json:"status"` // running | success | error
	DurationMs int64          `json:"duration_ms,omitempty"`
}

// AIMessageBlock preserves exact chronological ordering of interleaved thinking, text, and tool executions.
type AIMessageBlock struct {
	Type    string       `json:"type"` // thinking | text | tool
	Content string       `json:"content,omitempty"`
	Tool    *AIToolTrace `json:"tool,omitempty"`
}

// AIAttachment represents an image or text/config/log file attached to a user message.
type AIAttachment struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	MimeType  string `json:"mime_type"`
	Kind      string `json:"kind"` // image | text
	Size      int64  `json:"size"`
	Text      string `json:"text,omitempty"`
	DataURL   string `json:"data_url,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

type AIMessage struct {
	ID          string           `json:"id"`
	SessionID   string           `json:"session_id,omitempty"`
	Seq         int64            `json:"seq"`
	Role        string           `json:"role"` // user | assistant
	Content     string           `json:"content"`
	Thinking    string           `json:"thinking,omitempty"`
	Tools       []AIToolTrace    `json:"tools,omitempty"`
	Blocks      []AIMessageBlock `json:"blocks,omitempty"`
	Attachments []AIAttachment   `json:"attachments,omitempty"`
	Error       string           `json:"error,omitempty"`
	Status      string           `json:"status"` // running | done | error | stopped
	CreatedAt   int64            `json:"created_at"`
	UpdatedAt   int64            `json:"updated_at"`
}
