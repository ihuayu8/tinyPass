export interface User {
  id: string
  email: string
  name: string
  global_role: 'owner' | 'admin' | 'member'
  disabled: boolean
  totp_enabled: boolean
  created_at: number
}

export interface APIToken {
  id: string
  user_id: string
  name: string
  prefix: string
  scope: string
  expires_at: number
  last_used_at: number
  created_at: number
}

export interface AuditLog {
  id: string
  user_id: string
  user_email: string
  user_name: string
  action: string
  resource_type: string
  resource_id: string
  resource_name: string
  status: 'success' | 'failed' | 'denied' | string
  source: 'web' | 'api_token' | 'mcp' | 'ai_assistant' | 'webhook' | 'system' | string
  detail_json: string
  error_msg: string
  ip: string
  user_agent: string
  created_at: number
}

export interface AuditLogFilter {
  q?: string
  action?: string
  category?: string
  resource_type?: string
  resource_id?: string
  user_id?: string
  user_email?: string
  status?: string
  source?: string
  from?: number
  to?: number
  page?: number
  page_size?: number
}

export interface AuditLogPage {
  items: AuditLog[]
  total: number
  page: number
  page_size: number
  total_pages: number
}

export interface AuditBucketCount {
  key: string
  count: number
}

export interface AuditActorSummary {
  user_id: string
  user_email: string
  user_name: string
  count: number
}

export interface AuditStats {
  total: number
  last_24h: number
  failed_24h: number
  active_actors_24h: number
  retention_days: number
  by_status: AuditBucketCount[]
  by_source: AuditBucketCount[]
  by_resource_type: AuditBucketCount[]
  top_actions: AuditBucketCount[]
  top_actors: AuditActorSummary[]
  distinct_actions: string[]
}

export interface NodeSystemInfo {
  public_ip?: string
  private_ip?: string
  hostname?: string
  swarm_node_id?: string
  swarm_cluster_id?: string
  swarm_role?: string
  os: string
  platform: string
  kernel: string
  arch: string
  cpu_cores: number
  mem_total_bytes: number
  docker_version: string
  uptime_sec: number
}

export interface NetInterfaceMetric {
  name: string
  rx_bps: number
  tx_bps: number
  rx_bytes: number
  tx_bytes: number
  rx_packets?: number
  tx_packets?: number
  err_count?: number
  drop_count?: number
}

export interface HostMetric {
  node_id: string
  ts_sec: number
  granularity: string
  cpu_pct: number
  cpu_user: number
  cpu_sys: number
  cpu_iowait: number
  load1: number
  load5: number
  load15: number
  mem_used_bytes: number
  mem_total_bytes: number
  mem_pct: number
  swap_pct: number
  disk_used_bytes: number
  disk_total_bytes: number
  disk_pct: number
  net_rx_bps: number
  net_tx_bps: number
  net_rx_bytes?: number
  net_tx_bytes?: number
  net_rx_pps?: number
  net_tx_pps?: number
  net_interfaces?: NetInterfaceMetric[]
  latency_ct_ms?: number
  latency_cu_ms?: number
  latency_cm_ms?: number
  latency_bgp_ms?: number
  latency_ct_loss?: number
  latency_cu_loss?: number
  latency_cm_loss?: number
  latency_bgp_loss?: number
  disk_read_bps: number
  disk_write_bps: number
}

export interface LatencyTargetMeta {
  key: 'ct' | 'cu' | 'cm' | 'bgp' | string
  label_zh: string
  label_en: string
  host: string
  color: string
}

export interface LatencyLineStat {
  key: 'ct' | 'cu' | 'cm' | 'bgp' | string
  label_zh: string
  label_en: string
  host: string
  color: string
  current_ms: number
  avg_ms: number
  min_ms: number
  max_ms: number
  jitter_ms: number
  loss_pct: number
  samples: number
  fail_count: number
}

export interface HostTrafficBucket {
  node_id: string
  hour_ts: number
  rx_bytes: number
  tx_bytes: number
  peak_rx_bps: number
  peak_tx_bps: number
}

export interface HostTrafficDailyBucket {
  day_ts: number
  rx_bytes: number
  tx_bytes: number
  peak_rx_bps: number
  peak_tx_bps: number
}

export interface HostTrafficConfig {
  node_id: string
  quota_bytes: number
  reset_day: number
  direction: 'both' | 'tx' | 'rx' | 'max' | string
  updated_at?: number
}

export interface ServerTrafficSummary {
  today_rx_bytes: number
  today_tx_bytes: number
  cycle_rx_bytes: number
  cycle_tx_bytes: number
  cycle_used_bytes: number
  quota_bytes: number
  used_pct: number
  reset_day: number
  direction: 'both' | 'tx' | 'rx' | 'max' | string
  days_remaining: number
}

export interface HostTrafficOverview {
  rx_bps: number
  tx_bps: number
  rx_pps: number
  tx_pps: number
  boot_rx_bytes: number
  boot_tx_bytes: number
  window_rx_bytes: number
  window_tx_bytes: number
  window_peak_rx_bps: number
  window_peak_tx_bps: number
  window_avg_rx_bps: number
  window_avg_tx_bps: number
  today_rx_bytes: number
  today_tx_bytes: number
  hours24_rx_bytes: number
  hours24_tx_bytes: number
  days7_rx_bytes: number
  days7_tx_bytes: number
  cycle_rx_bytes: number
  cycle_tx_bytes: number
  cycle_used_bytes: number
  cycle_start_ts: number
  cycle_end_ts: number
  days_remaining: number
  used_pct: number
  config: HostTrafficConfig
  hourly: HostTrafficBucket[]
  daily: HostTrafficDailyBucket[]
  interfaces: NetInterfaceMetric[]
}

export interface ContainerMetric {
  node_id: string
  service_id: string
  container_id: string
  container_name: string
  image?: string
  swarm_service?: string
  compose_project?: string
  ts_sec: number
  granularity: string
  cpu_pct: number
  mem_bytes: number
  mem_limit_bytes: number
  mem_pct: number
  net_rx_bps: number
  net_tx_bps: number
  block_read_bps: number
  block_write_bps: number
  pids: number
  status: string
  health?: string
  restart_count: number
}

export interface AppMetric {
  service_id: string
  domain_id: string
  node_id: string
  host: string
  ts_sec: number
  granularity: string
  req_count: number
  rps: number
  status_2xx: number
  status_3xx: number
  status_4xx: number
  status_5xx: number
  latency_avg_ms: number
  latency_p50_ms: number
  latency_p95_ms: number
  latency_p99_ms: number
  bytes_in: number
  bytes_out: number
  active_conns: number
}

export interface RequestSample {
  service_id: string
  domain_id: string
  host: string
  method: string
  path: string
  status: number
  latency_ms: number
  bytes_out: number
  ts_sec: number
}

export interface UptimeCheck {
  service_id: string
  domain_id: string
  host?: string
  ts_sec: number
  ok: boolean
  status_code: number
  latency_ms: number
  error_msg: string
}

export interface ControlPlaneInfo {
  version: string
  go_version: string
  os: string
  arch: string
  num_cpu: number
  pid: number
  started_at: number
  uptime_sec: number
  db_dialect: string
  db_size_bytes: number
  proxy_enabled: boolean
  data_dir: string
}

export interface ControlPlaneMetric {
  ts_sec: number
  process_cpu_pct: number
  process_rss_bytes: number
  process_rss_mb: number
  heap_alloc_mb: number
  heap_inuse_mb: number
  heap_sys_mb: number
  sys_mem_mb: number
  stack_inuse_mb: number
  goroutines: number
  gc_num: number
  gc_pause_ms: number
  gc_cpu_pct: number
  open_fds: number
  uptime_sec: number
  api_req_count: number
  api_rps: number
  api_2xx: number
  api_4xx: number
  api_5xx: number
  api_err_rate_pct: number
  api_latency_avg_ms: number
  api_latency_p50_ms: number
  api_latency_p95_ms: number
  api_latency_p99_ms: number
  api_inflight: number
  db_open_conns: number
  db_in_use: number
  db_idle: number
  db_wait_count: number
  db_ping_ms: number
  db_size_bytes: number
  cluster_agents_online: number
  swarm_members_online: number
  ws_agents_total: number
  sse_subscribers: number
}

export interface ControlPlaneSample {
  method: string
  path: string
  status: number
  latency_ms: number
  ts_sec: number
}

export interface ControlPlaneMonitoringResponse {
  info: ControlPlaneInfo
  current?: ControlPlaneMetric
  series: ControlPlaneMetric[]
  api_samples: ControlPlaneSample[]
  proxy: {
    series: AppMetric[]
    uptime: UptimeCheck[]
    samples: RequestSample[]
    domains: Domain[]
  }
}

export interface ServerMonitorItem {
  id: string
  display_name: string
  cluster_id: string
  cluster_name: string
  node_name: string
  mode: 'local' | 'remote' | 'swarm_member' | string
  is_swarm_cluster: boolean
  swarm_node_id?: string
  swarm_role?: string
  swarm_leader?: boolean
  swarm_availability?: string
  swarm_state?: string
  status: 'online' | 'offline' | 'degraded' | string
  agent_status: 'online' | 'deploying' | 'offline' | string
  agent_error?: string
  agent_version?: string
  needs_update?: boolean
  host_ip?: string
  public_ip?: string
  private_ip?: string
  system_info: NodeSystemInfo
  docker_available: boolean
  last_seen_at: number
  live_metrics?: HostMetric
  traffic_summary?: ServerTrafficSummary
  container_count: number
  running_containers: number
}

export interface ServerMonitorSummary {
  total: number
  online: number
  total_cores: number
  total_mem_bytes: number
  used_mem_bytes: number
  total_disk_bytes: number
  used_disk_bytes: number
  avg_cpu_pct: number
  avg_mem_pct: number
  avg_disk_pct: number
  total_net_rx_bps: number
  total_net_tx_bps: number
  today_rx_bytes?: number
  today_tx_bytes?: number
  cycle_rx_bytes?: number
  cycle_tx_bytes?: number
  containers_total: number
  containers_running: number
}

export interface ServiceContainerItem extends ContainerMetric {
  server_id: string
  server_name: string
}

export interface ServiceMonitorGroup {
  key: string
  service_id?: string
  service_name: string
  project_id?: string
  project_name?: string
  node_id?: string
  node_name?: string
  managed: boolean
  service_type: string
  image?: string
  status: string
  desired_replicas: number
  running_containers: number
  total_containers: number
  cpu_pct: number
  mem_bytes: number
  mem_limit_bytes: number
  mem_pct: number
  net_rx_bps: number
  net_tx_bps: number
  block_read_bps: number
  block_write_bps: number
  pids: number
  restart_count: number
  containers: ServiceContainerItem[]
}

export interface ServiceMonitorSummary {
  services_total: number
  services_running: number
  containers_total: number
  containers_running: number
  total_cpu_pct: number
  total_mem_bytes: number
  total_net_rx_bps: number
  total_net_tx_bps: number
}

export interface ScannedNodeSummary {
  id: string
  cluster_id: string
  display_name: string
  status: 'ok' | 'offline' | 'error' | string
  app_count: number
  error?: string
}

export interface LiveSnapshot {
  ts_sec: number
  hosts: Record<string, HostMetric>
  containers: ContainerMetric[]
  apps: AppMetric[]
  samples: RequestSample[]
  control_plane?: ControlPlaneMetric
}

export interface NodeItem {
  id: string
  name: string
  mode: 'local' | 'remote'
  host_ip: string
  public_ip?: string
  labels: string[]
  status: 'online' | 'offline' | 'degraded'
  agent_version: string
  target_version?: string
  needs_update?: boolean
  system_info: NodeSystemInfo
  docker_available: boolean
  last_seen_at: number
  created_at: number
  live_metrics?: HostMetric
  cluster_metrics?: HostMetric
  cluster_node_count?: number
  cluster_online_nodes?: number
  cluster_sampled_nodes?: number
  cluster_cpu_cores?: number
  cluster_mem_total_bytes?: number
  swarm_active?: boolean
  swarm_role?: string
  swarm_cluster_id?: string
  cluster_members?: ServerMonitorItem[]
  container_count: number
  running_containers: number
  service_count?: number
  running_services?: number
}

export interface NetworkCheck {
  source: string
  target: string
  kind: 'gossip' | 'manager' | 'task' | 'published' | 'public'
  ip: string
  port: number
  network?: string
  status: string
  latency_ms: number
}

export interface NATVXLANAssessment {
  status: 'ok' | 'warning' | 'detected' | string
  detected: boolean
  confirmed_by_host_nat?: boolean
  confirmed_by_traffic?: boolean
  affected_nodes?: string[]
  evidence?: string[]
  wireguard_active?: boolean
  wireguard_recommended?: boolean
  summary_zh?: string
  summary_en?: string
}

export interface NetworkReport {
  checked_at: number
  cached: boolean
  nodes: {
    id: string
    name: string
    role: string
    state: string
    ip: string
    public_ip: string
    private_ip?: string
    swarm_addr_local?: boolean
    wireguard_ip?: string
    wireguard_ready?: boolean
    agent: string
    running: number
    unhealthy: number
  }[]
  service?: {
    name: string
    mapping: PortMapping
    actual?: PortMapping
    status: 'matched' | 'missing' | 'changed' | 'unknown'
    running: number
  }
  checks: NetworkCheck[]
  nat_vxlan?: NATVXLANAssessment
}

export interface SwarmNodeInfo {
  id: string
  version: number
  hostname: string
  role: 'manager' | 'worker' | string
  availability: 'active' | 'pause' | 'drain' | string
  labels: Record<string, string>
  state: 'ready' | 'down' | 'unknown' | 'disconnected' | string
  addr: string
  leader: boolean
  reachability?: string
  manager_addr?: string
  engine_version?: string
  os?: string
  arch?: string
  cpu_cores: number
  mem_bytes: number
  is_self: boolean
}

export interface WireGuardClusterSummary {
  configured: boolean
  active: boolean
  interface_name?: string
  subnet_cidr?: string
  listen_port?: number
  mtu?: number
  peer_count?: number
  swarm_using_wg?: boolean
  needs_repair?: boolean
  repair_reason?: string
  down_online_agents?: number
}

export interface SwarmClusterInfo {
  local_node_state: 'active' | 'inactive' | 'pending' | 'error' | 'locked' | string
  control_available: boolean
  node_id?: string
  node_addr?: string
  cluster_id?: string
  error?: string
  managers: number
  nodes_count: number
  remote_managers?: string[]
  advertise_addr?: string
  public_advertise_addr?: string
  private_advertise_addr?: string
  network_mode?: 'public' | 'private' | 'loopback' | 'mixed' | string
  loopback_advertise_warning?: boolean
  nat_vxlan_warning?: boolean
  nat_vxlan_reason?: string
  ingress_subnets?: string[]
  ingress_mtu?: number
  default_addr_pool?: string[]
  default_subnet_size?: number
  overlay_subnets?: string[]
  wireguard_mesh?: WireGuardClusterSummary
  worker_token?: string
  manager_token?: string
  join_worker_cmd?: string
  join_manager_cmd?: string
  swarm_nodes: SwarmNodeInfo[]
}

export interface WireGuardPeerStatus {
  public_key: string
  endpoint?: string
  allowed_ips?: string
  peer_ip?: string
  latest_handshake: number
  rx_bytes: number
  tx_bytes: number
  handshake_recent: boolean
  ping_ok: boolean
  ping_latency_ms?: number
  mtu_probe_supported?: boolean
  mtu_probe_size?: number
  mtu_probe_ok?: boolean
  effective_mtu?: number
}

export interface WireGuardNodeStatus {
  active: boolean
  container_running: boolean
  boot_persistent?: boolean
  interface_name: string
  address_cidr?: string
  ip?: string
  public_key?: string
  listen_port?: number
  mtu?: number
  peers?: WireGuardPeerStatus[]
  error?: string
}

export interface WireGuardMeshMemberPlan {
  swarm_node_id: string
  hostname: string
  role: string
  is_self: boolean
  state: string
  current_swarm_addr: string
  public_ip?: string
  private_ip?: string
  endpoint_ip: string
  mesh_ip: string
  public_key?: string
  agent_rpc_id?: string
  agent_online: boolean
  can_auto_setup: boolean
  can_auto_rejoin: boolean
  agent_version?: string
  unavailable_msg?: string
  live_status?: WireGuardNodeStatus
}

export interface WireGuardSubnetWarning {
  kind: 'ingress_overlap' | 'overlay_overlap' | 'pool_overlap' | 'wg_overlap' | string
  severity: 'error' | 'warning' | string
  summary: string
  detail: string
  suggestion?: string
}

export interface WireGuardMeshPlan {
  cluster_node_id: string
  cluster_name: string
  configured: boolean
  swarm_using_wg: boolean
  needs_repair?: boolean
  repair_reason?: string
  manager_repair?: {
    cluster_id: string
    node_id: string
    from: string
    target_ip: string
    blocked_reason?: string
  }
  current_swarm_mode: string
  interface_name: string
  subnet_cidr: string
  listen_port: number
  mtu: number
  recommended_mtu?: number
  mtu_warning?: string
  ingress_subnets?: string[]
  ingress_mtu?: number
  default_addr_pool?: string[]
  overlay_subnets?: string[]
  subnet_warnings?: WireGuardSubnetWarning[]
  nat_vxlan_warning: boolean
  nat_vxlan_reason?: string
  stateful_services?: string[]
  members: WireGuardMeshMemberPlan[]
}

export interface WireGuardPeerCheckResult {
  peer_hostname: string
  peer_mesh_ip: string
  handshake_recent: boolean
  ping_ok: boolean
  ping_latency_ms?: number
  mtu_probe_supported?: boolean
  mtu_probe_size?: number
  mtu_probe_ok?: boolean
  effective_mtu?: number
  rx_bytes?: number
  tx_bytes?: number
}

export interface WireGuardMeshMemberStatus {
  swarm_node_id: string
  hostname: string
  role: string
  is_self: boolean
  endpoint_ip: string
  mesh_ip: string
  public_key?: string
  status: 'pending' | 'deploying' | 'verifying' | 'ready' | 'switched' | 'manual_required' | 'failed' | string
  message: string
  error?: string
  manual_command?: string
  peer_checks?: WireGuardPeerCheckResult[]
}

export interface WireGuardMeshJob {
  id: string
  cluster_node_id: string
  cluster_name: string
  interface_name: string
  subnet_cidr: string
  listen_port: number
  mtu: number
  auto_switch_swarm: boolean
  status: 'running' | 'completed' | 'partial' | 'failed' | string
  phase: 'preparing' | 'deploying' | 'verifying' | 'switching_swarm' | 'done' | string
  progress_pct: number
  message: string
  error?: string
  tunnel_verified: boolean
  swarm_switched: boolean
  logs: string[]
  members: WireGuardMeshMemberStatus[]
  swarm_switch_job?: SwarmSwitchJob
  swarm?: SwarmClusterInfo
  started_at: number
  finished_at?: number
}

export interface WireGuardVerifyResult {
  ok: boolean
  interface_name: string
  subnet_cidr: string
  listen_port: number
  mtu?: number
  effective_mtu?: number
  recommended_mtu?: number
  mtu_warning?: string
  swarm_using_wg: boolean
  members: WireGuardMeshMemberStatus[]
}

export interface SwarmSwitchMemberPlan {
  swarm_node_id: string
  hostname: string
  role: string
  is_self: boolean
  state: string
  current_addr: string
  public_ip?: string
  private_ip?: string
  target_addr: string
  agent_rpc_id?: string
  agent_online: boolean
  can_auto_rejoin: boolean
  agent_version?: string
  unavailable_msg?: string
}

export interface SwarmSwitchPlan {
  cluster_node_id: string
  cluster_name: string
  current_mode: string
  target_mode: 'public' | 'private' | string
  stateful_services?: string[]
  members: SwarmSwitchMemberPlan[]
}

export interface SwarmSwitchMemberStatus {
  swarm_node_id: string
  new_node_id?: string
  hostname: string
  role: string
  is_self: boolean
  previous_addr: string
  target_addr: string
  actual_addr?: string
  status: 'pending' | 'reinitializing' | 'rejoining' | 'verifying' | 'succeeded' | 'manual_required' | 'failed' | string
  message: string
  error?: string
  manual_command?: string
}

export interface SwarmSwitchJob {
  id: string
  cluster_node_id: string
  cluster_name: string
  target_mode: 'public' | 'private' | string
  manager_addr: string
  status: 'running' | 'completed' | 'partial' | 'failed' | string
  progress_pct: number
  message: string
  error?: string
  cleaned_old_ids?: string[]
  logs: string[]
  members: SwarmSwitchMemberStatus[]
  started_at: number
  finished_at?: number
  swarm?: SwarmClusterInfo
}

export interface AgentNodeUpdateState {
  node_id: string
  node_name: string
  status: 'queued' | 'checking' | 'pulling' | 'restarting' | 'verifying' | 'up_to_date' | 'succeeded' | 'skipped' | 'failed'
  progress_pct: number
  current_version: string
  new_version?: string
  target_version: string
  message: string
  error?: string
  logs?: string[]
  started_at?: number
  finished_at?: number
}

export interface AgentUpdateJob {
  id: string
  status: 'running' | 'completed' | 'failed'
  target_version: string
  image: string
  progress_pct: number
  total: number
  up_to_date: number
  updating: number
  succeeded: number
  failed: number
  skipped: number
  started_at: number
  finished_at?: number
  nodes: AgentNodeUpdateState[]
}

export interface ClusterAutoPruneConfig {
  enabled: boolean
  interval_hours: number
  prune_containers: boolean
  prune_images: boolean
  include_unused_images: boolean
  prune_build_cache: boolean
  until_hours: number
  include_swarm_members: boolean
  scope: 'all' | 'selected'
  node_ids?: string[]
}

export interface ClusterAutoPruneNodeResult {
  node_id: string
  node_name: string
  containers_deleted: number
  images_deleted: number
  build_cache_reclaimed?: number
  space_reclaimed: number
  error?: string
}

export interface ClusterAutoPruneRunResult {
  trigger: 'scheduled' | 'manual' | string
  started_at: number
  finished_at: number
  nodes_total: number
  nodes_succeeded: number
  nodes_failed: number
  containers_deleted: number
  images_deleted: number
  build_cache_reclaimed?: number
  space_reclaimed: number
  nodes: ClusterAutoPruneNodeResult[]
}

export interface ClusterAutoPruneStatus {
  config: ClusterAutoPruneConfig
  running: boolean
  last_run?: ClusterAutoPruneRunResult
  next_run_at?: number
}

export interface ProjectServicePreview {
  id: string
  name: string
  type: 'app' | 'compose' | 'database' | string
  db_engine?: string
  status: string
}

export interface ProjectDomainPreview {
  host: string
  https_enabled: boolean
}

export interface ProjectDeploymentPreview {
  id: string
  service_id: string
  service_name: string
  status: string
  trigger_type: string
  started_at: number
}

export interface Project {
  id: string
  name: string
  slug: string
  description: string
  created_by: string
  service_count: number
  running_count: number
  stopped_count?: number
  error_count?: number
  deploying_count?: number
  app_count?: number
  database_count?: number
  compose_count?: number
  member_count?: number
  domain_count?: number
  environment_names?: string[]
  nodes?: string[]
  primary_domains?: ProjectDomainPreview[]
  services_preview?: ProjectServicePreview[]
  latest_deployment?: ProjectDeploymentPreview
  created_at: number
  updated_at: number
}

export interface ProjectMember {
  id: string
  project_id: string
  user_id: string
  user_email: string
  user_name: string
  role: 'developer' | 'viewer'
  created_at: number
}

export interface Domain {
  id: string
  service_id: string
  node_id: string
  target_service: string
  target_port: number
  host: string
  path_prefix: string
  https_enabled: boolean
  force_https: boolean
  tls_status: string
  tls_expires_at: number
  tls_error?: string
  custom_headers: Record<string, string>
  custom_cert_pem?: string
  has_custom_cert?: boolean
  basic_auth_user?: string
  has_basic_auth?: boolean
  ip_allowlist?: string
  ip_denylist?: string
  rate_limit_rps?: number
  redirect_url?: string
  redirect_code?: number
  created_at: number
}

export interface VolumeMount {
  type: 'volume' | 'bind'
  source: string
  target: string
  read_only: boolean
}

export interface PortMapping {
  host_port: number
  container_port: number
  protocol: string
  publish_mode?: 'ingress' | 'host'
}

export interface FileMount {
  mount_path: string
  content: string
}

export interface SwarmPlacementPreference {
  spread: string
}

export interface SwarmConfig {
  mode?: 'replicated' | 'global' | ''
  constraints?: string[]
  preferences?: SwarmPlacementPreference[]
  max_replicas_per_node?: number
  update_parallelism?: number
  update_delay_sec?: number
  update_failure_action?: 'rollback' | 'pause' | 'continue' | ''
  update_monitor_sec?: number
  update_max_failure_ratio?: number
  rollback_parallelism?: number
  rollback_delay_sec?: number
  rollback_failure_action?: 'pause' | 'continue' | ''
  rollback_monitor_sec?: number
  rollback_max_failure_ratio?: number
  rollback_order?: 'stop-first' | 'start-first' | ''
  restart_delay_sec?: number
  restart_max_attempts?: number
  restart_window_sec?: number
  stop_grace_period_sec?: number
  endpoint_mode?: 'vip' | 'dnsrr' | ''
  hostname?: string
}

export interface ServiceSwarmNodeSummary {
  id: string
  hostname: string
  role: 'manager' | 'worker' | string
  availability: 'active' | 'pause' | 'drain' | string
  state: 'ready' | 'down' | 'disconnected' | 'unknown' | string
  addr: string
  labels: Record<string, string>
  os?: string
  arch?: string
  cpu_cores: number
  mem_bytes: number
  is_self: boolean
  leader: boolean
  running_tasks: number
}

export interface ServiceStorageStatus {
  service_exists: boolean
  service_id?: string
  version?: number
  manager_node?: string
  cluster_id?: string
  stateful: boolean
  storage_node_id?: string
  label_recorded: boolean
  constraint_pinned: boolean
  observed_node_ids?: string[]
  running_node_ids?: string[]
  running_container_id?: string
  volumes?: string[]
  binds?: string[]
  replicas: number
  status: 'stateless' | 'not_deployed' | 'pinned' | 'inferred' | 'ambiguous' | 'owner_unavailable' | 'missing_service'
  reason?: string
}

export interface ServiceSwarmContext {
  swarm_active: boolean
  control_available: boolean
  cluster_id?: string
  manager_node_id?: string
  node_id: string
  node_name: string
  is_stateful: boolean
  deployed: boolean
  storage_node_id?: string
  storage_status?: ServiceStorageStatus
  nodes: ServiceSwarmNodeSummary[]
  label_keys: string[]
  label_values: Record<string, string[]>
  error?: string
}

export interface SwarmTask {
  deployment_id?: string
  sub_service?: string
  health?: string
  id: string
  slot: number
  node_id: string
  node_name?: string
  started_at?: string
  container_id: string
  image: string
  desired_state: string
  state: string
  message: string
  err?: string
  updated_at: string
}

export interface Registry {
  id: string
  name: string
  server_url: string
  username: string
  password?: string
  created_by: string
  created_at: number
}

export interface Environment {
  id: string
  project_id: string
  name: string
  shared_env: string
  created_at: number
  shared_service_ids?: string[]
}

export interface Service {
  id: string
  environment_id: string
  project_id: string
  node_id: string
  node_name?: string
  registry_id: string
  name: string
  type: 'app' | 'compose' | 'database'
  source_type: 'image' | 'git' | 'raw_compose' | 'git_compose'
  image: string
  git_url: string
  git_branch: string
  git_token?: string
  git_ssh_key?: string
  git_ssh_key_set?: boolean
  build_pack?: 'auto' | 'dockerfile' | 'nixpacks' | string
  build_args?: string
  dockerfile_path: string
  build_context: string
  compose_yaml: string
  compose_path?: string
  env_vars: string
  volumes: VolumeMount[]
  file_mounts: FileMount[]
  ports: PortMapping[]
  command: string
  workdir: string
  replicas: number
  update_order: 'start-first' | 'stop-first'
  swarm_config?: SwarmConfig
  cpu_limit: number
  cpu_reservation: number
  mem_limit_mb: number
  mem_reservation_mb: number
  restart_policy: string
  healthcheck_path: string
  healthcheck_port: number
  healthcheck_interval: number
  custom_labels: Record<string, string>
  webhook_token: string
  webhook_secret?: string
  auto_deploy: boolean
  zero_downtime: boolean
  db_engine?: string
  db_name?: string
  db_user?: string
  db_password?: string
  status: 'idle' | 'deploying' | 'running' | 'stopped' | 'error' | 'pending_cleanup' | 'reconciling' | 'route_error'
  container_id: string
  current_deployment_id: string
  domains?: Domain[]
  created_at: number
  updated_at: number
}

export interface Deployment {
  id: string
  service_id: string
  service_name?: string
  node_id: string
  status: 'queued' | 'building' | 'running' | 'success' | 'failed' | 'cancelled' | 'interrupted'
  phase?: 'queued' | 'prepare' | 'build' | 'deploy' | 'healthcheck' | 'route' | 'completed'
  trigger_type: string
  triggered_by: string
  image_tag: string
  commit_sha: string
  error_msg: string
  started_at: number
  finished_at: number
}

export interface AlertRule {
  id: string
  name: string
  scope: 'node' | 'container' | 'app'
  target_id: string
  metric_type: string
  operator: 'gt' | 'gte' | 'lt' | 'lte' | 'eq'
  threshold: number
  duration_sec: number
  cooldown_sec: number
  channel_id?: string
  channel_type: 'webhook' | 'feishu' | 'dingtalk' | 'wecom' | 'slack' | 'discord' | 'telegram' | 'email'
  webhook_url: string
  enabled: boolean
  last_fired_at: number
  created_at: number
}

export interface NotificationChannel {
  id: string
  name: string
  type: 'webhook' | 'feishu' | 'dingtalk' | 'wecom' | 'telegram' | 'slack' | 'discord' | 'email'
  config: Record<string, string>
  events: string[]
  enabled: boolean
  created_at: number
  updated_at: number
}

export interface CronJob {
  id: string
  project_id: string
  service_id: string
  service_name?: string
  node_id: string
  name: string
  mode: 'exec' | 'container'
  cron_expr: string
  command: string
  image: string
  enabled: boolean
  timeout_sec: number
  notify_on_fail: boolean
  last_run_at: number
  last_status: string
  next_run_at: number
  created_at: number
  updated_at: number
}

export interface CronRun {
  id: string
  job_id: string
  status: 'running' | 'success' | 'failed' | string
  exit_code: number
  output: string
  error_msg: string
  started_at: number
  finished_at: number
  duration_ms: number
}

export interface DockerImageItem {
  id: string
  repo_tags: string[]
  size: number
  created: number
  in_use: boolean
}

export interface DockerVolumeItem {
  name: string
  driver: string
  mountpoint: string
  created_at: string
  in_use: boolean
}

export interface DockerNetworkItem {
  id: string
  name: string
  driver: string
  scope: string
  internal: boolean
  containers: number
  protected: boolean
}

export interface DockerResourcesSnapshot {
  images: DockerImageItem[]
  volumes: DockerVolumeItem[]
  networks: DockerNetworkItem[]
}

export interface ServiceFileEntry {
  name: string
  path: string
  is_dir: boolean
  is_link?: boolean
  size: number
  mode: string
  mod_time: string
}

export interface AlertEvent {
  id: string
  rule_id: string
  rule_name: string
  scope: string
  target_id: string
  severity: string
  state: string
  message: string
  value: number
  created_at: number
  resolved_at: number
}

export interface BackupStorage {
  id: string
  name: string
  type: string
  endpoint: string
  region: string
  bucket: string
  prefix: string
  access_key: string
  secret_key?: string
  created_at: number
}

export interface BackupPolicy {
  id: string
  service_id: string
  service_name?: string
  storage_id: string
  storage_name?: string
  interval_hours: number
  retention_count: number
  enabled: boolean
  last_run_at: number
  created_at: number
}

export interface BackupRecord {
  id: string
  policy_id: string
  service_id: string
  storage_id: string
  filename: string
  local_path: string
  remote_key: string
  size_bytes: number
  status: string
  error_msg: string
  created_at: number
  finished_at: number
}

export interface PlatformBackupPolicy {
  enabled: boolean
  storage_id: string
  interval_hours: number
  retention_count: number
  include_certs: boolean
  last_run_at: number
  last_status: string
  last_error?: string
}

export interface PlatformBackupRecord {
  id: string
  trigger_type: 'manual' | 'scheduled' | 'pre_restore' | string
  storage_id: string
  storage_name?: string
  filename: string
  local_path: string
  remote_key: string
  size_bytes: number
  db_dialect: string
  includes_certs: boolean
  note?: string
  status: string
  error_msg?: string
  created_at: number
  finished_at: number
}

export interface PlatformBackupOverview {
  policy: PlatformBackupPolicy
  records: PlatformBackupRecord[]
  running: boolean
  next_run_at: number
  db_dialect: string
  db_size_bytes: number
}

export interface PlatformManifest {
  mode: 'full' | 'files_only'
  db_dialect: string
  created_at: number
  has_database: boolean
  has_secret_key: boolean
  includes_certs: boolean
  includes_stacks: boolean
  files: Record<string, number>
}

export interface PlatformRestoreResult {
  pre_backup_id?: string
  pre_backup_filename?: string
  restored_db: boolean
  restored_secret_key: boolean
  restored_stacks: number
  restored_certs: number
  requires_restart: boolean
  message: string
}

export interface AppTemplate {
  id: string
  name: string
  category: string
  tag: string
  description: string
  description_zh: string
  service_type: 'app' | 'compose'
  image?: string
  compose_yaml?: string
  default_port: number
  target_service?: string
  volumes?: string[]
  env_fields?: { key: string; label: string; label_zh: string; default: string; secret?: boolean }[]
}

export interface SystemSettings {
  version: string
  db_dialect: string
  data_dir: string
  proxy_enabled: boolean
  http_addr: string
  https_addr: string
  go_version: string
  goroutines: number
  heap_alloc_mb: number
  sys_mem_mb: number
  acme_email: string
  dns01_provider: string
  cf_token_set: boolean
  aliyun_ak_set?: boolean
  tencent_ak_set?: boolean
  template_feed: string
  metrics_retention_days: number
  audit_retention_days: number
}

export interface OverviewResponse {
  nodes_total: number
  nodes_online: number
  projects_total: number
  services_total: number
  services_running: number
  containers_total: number
  containers_running: number
  fleet_cpu_pct: number
  fleet_mem_pct: number
  fleet_disk_pct: number
  global_rps: number
  global_err_rate: number
  global_p95_ms: number
  recent_deployments: Deployment[]
  recent_alerts: AlertEvent[]
  live: LiveSnapshot
}

export interface MCPToolSummary {
  name: string
  description: string
  mutating: boolean
}

export interface MCPResourceDef {
  uri: string
  name: string
  description: string
  mimeType: string
}

export interface MCPInfo {
  enabled: boolean
  protocol_version: string
  streamable_http_url: string
  sse_url: string
  tools: MCPToolSummary[]
  resources: MCPResourceDef[]
}

export interface AIConfig {
  provider: string
  base_url: string
  api_key_set: boolean
  configured: boolean
  model: string
  system_prompt: string
}

export interface AIStreamEvent {
  type: 'delta' | 'thinking' | 'tool_start' | 'tool_result' | 'done' | 'error'
  content?: string
  tool_id?: string
  tool_name?: string
  arguments?: Record<string, any>
  result?: string
  is_error?: boolean
  duration_ms?: number
  seq?: number
  message_id?: string
}

export interface AIToolTrace {
  id: string
  name: string
  arguments?: Record<string, any>
  result?: string
  status: 'running' | 'success' | 'error'
  duration_ms?: number
}

export interface AIMessageBlock {
  type: 'thinking' | 'text' | 'tool'
  content?: string
  tool?: AIToolTrace
}

export interface AIAttachment {
  id: string
  name: string
  mime_type: string
  kind: 'image' | 'text'
  size: number
  text?: string
  data_url?: string
  truncated?: boolean
}

export interface AIMessage {
  id: string
  session_id?: string
  seq: number
  role: 'user' | 'assistant'
  content: string
  thinking?: string
  tools?: AIToolTrace[]
  blocks?: AIMessageBlock[]
  attachments?: AIAttachment[]
  error?: string
  status: 'running' | 'done' | 'error' | 'stopped'
  created_at: number
  updated_at: number
}

export interface AISession {
  id: string
  title: string
  running?: boolean
  message_count?: number
  created_at: number
  updated_at: number
}

export interface AISessionDetail {
  session: AISession
  messages: AIMessage[]
  running: boolean
  cursor: number
}

export type MigratedAppKind = 'compose' | 'container' | 'swarm'

export interface DiscoveredContainer {
  id: string
  name: string
  image: string
  state: string
  service?: string
}

export interface DiscoveredApp {
  key: string
  kind: MigratedAppKind
  name: string
  status: 'running' | 'stopped' | 'partial' | string
  image?: string
  service_count: number
  containers?: DiscoveredContainer[]
  compose_yaml?: string
  env_vars?: string
  volumes?: VolumeMount[]
  ports?: PortMapping[]
  command?: string
  workdir?: string
  replicas?: number
  cpu_limit?: number
  mem_limit_mb?: number
  restart_policy?: string
  custom_labels?: Record<string, string>
  warnings?: string[]
  source_node_id?: string
  source_node_name?: string
  source_member_id?: string
  source_member_name?: string
}

export interface MigrateImportResult {
  key: string
  ok: boolean
  error?: string
  service?: Service
  deployment?: Deployment
  services?: Service[]
  deployments?: Deployment[]
}

export interface ConfigMapItem {
  id: string
  scope: 'global' | 'project' | 'environment'
  project_id: string
  project_name?: string
  environment_id: string
  environment_name?: string
  name: string
  kind: 'config' | 'secret'
  description: string
  data: Record<string, string>
  keys?: string[]
  current_version: number
  immutable: boolean
  labels: Record<string, string>
  ref_count?: number
  outdated_count?: number
  created_by: string
  created_at: number
  updated_at: number
}

export interface ConfigMapRevision {
  id: string
  config_map_id: string
  version: number
  data: Record<string, string>
  change_note: string
  created_by: string
  created_at: number
}

export interface ServiceConfigRef {
  id?: string
  service_id?: string
  service_name?: string
  service_status?: string
  service_type?: string
  project_id?: string
  config_map_id: string
  config_map_name?: string
  config_map_kind?: 'config' | 'secret'
  config_map_scope?: 'global' | 'project' | 'environment'
  current_version?: number
  mount_type: 'file' | 'env_from' | 'build_secret'
  sub_key: string
  mount_path: string
  file_mode: string
  env_prefix: string
  target_sub_service: string
  pinned_version: number
  applied_version?: number
  auto_reload: boolean
  needs_rollout?: boolean
  created_at?: number
}

export interface DomainDNSCheck {
  host: string
  expected_ip: string
  expected_ips?: string[]
  matched_ip?: string
  addresses: string[]
  status: 'unresolved' | 'mismatch' | 'lookup_failed' | 'no_public_ip'
}

interface ApiErrorMeta {
  code?: string
  agentVersion?: string
  canSelfUpdate?: boolean
  dnsCheck?: DomainDNSCheck
}

export class ApiError extends Error {
  status: number
  code?: string
  agentVersion?: string
  canSelfUpdate?: boolean
  dnsCheck?: DomainDNSCheck
  constructor(status: number, message: string, meta?: ApiErrorMeta) {
    super(message)
    this.status = status
    this.code = meta?.code
    this.agentVersion = meta?.agentVersion
    this.canSelfUpdate = meta?.canSelfUpdate
    this.dnsCheck = meta?.dnsCheck
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    credentials: 'include',
    headers: {
      'Content-Type': 'application/json',
      ...(init?.headers ?? {}),
    },
    ...init,
  })
  if (!res.ok) {
    let msg = ''
    let meta: ApiErrorMeta | undefined
    let rawText = ''
    try {
      rawText = await res.text()
      if (rawText) {
        const data = JSON.parse(rawText)
        if (typeof data?.error === 'string' && data.error.trim()) {
          msg = data.error.trim()
        } else if (typeof data?.message === 'string' && data.message.trim()) {
          msg = data.message.trim()
        }
        if (data && (data.code || data.agent_version || typeof data.can_self_update === 'boolean' || data.dns_check)) {
          meta = {
            code: data.code,
            agentVersion: data.agent_version,
            canSelfUpdate: data.can_self_update,
            dnsCheck: data.dns_check,
          }
        }
      }
    } catch {
      // non-JSON response (e.g. HTTP/2 500/502/405 plain text or HTML)
    }
    if (!msg) {
      const cleaned = rawText.replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ').trim()
      if (cleaned) {
        msg = `HTTP ${res.status}: ${cleaned.slice(0, 180)}`
      } else if (res.statusText) {
        msg = `HTTP ${res.status} ${res.statusText}`
      } else {
        msg = `HTTP ${res.status}`
      }
    }
    throw new ApiError(res.status, msg, meta)
  }
  return res.json() as Promise<T>
}

export const api = {
  // Auth
  setupStatus: () => request<{ needs_setup: boolean; db_dialect: string; version: string }>('/api/v1/auth/setup-status'),
  setup: (body: { email: string; name: string; password: string }) =>
    request<{ user: User; token: string }>('/api/v1/auth/setup', { method: 'POST', body: JSON.stringify(body) }),
  login: (body: { email: string; password: string; totp_code?: string }) =>
    request<{ user?: User; token?: string; requires_2fa?: boolean }>('/api/v1/auth/login', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  logout: () => request<{ status: string }>('/api/v1/auth/logout', { method: 'POST' }),
  me: () => request<{ user: User; db_dialect: string; version: string }>('/api/v1/auth/me'),
  setup2FA: () => request<{ secret: string; uri: string }>('/api/v1/auth/2fa/setup', { method: 'POST' }),
  enable2FA: (code: string) => request<{ totp_enabled: boolean }>('/api/v1/auth/2fa/enable', { method: 'POST', body: JSON.stringify({ code }) }),
  disable2FA: (code: string) => request<{ totp_enabled: boolean }>('/api/v1/auth/2fa/disable', { method: 'POST', body: JSON.stringify({ code }) }),

  // System Settings & Templates
  getSystemSettings: () => request<SystemSettings>('/api/v1/system/settings'),
  updateSystemSettings: (body: {
    acme_email?: string
    dns01_provider?: string
    cf_api_token?: string
    aliyun_access_key_id?: string
    aliyun_access_key_secret?: string
    tencent_secret_id?: string
    tencent_secret_key?: string
    metrics_retention_days?: number
    audit_retention_days?: number
  }) =>
    request<{ status: string }>('/api/v1/system/settings', { method: 'PATCH', body: JSON.stringify(body) }),
  listTemplates: (feedUrl?: string) =>
    request<AppTemplate[]>(feedUrl ? `/api/v1/templates?feed_url=${encodeURIComponent(feedUrl)}` : '/api/v1/templates'),
  deployTemplate: (body: Record<string, any>) =>
    request<{ service: Service; deployment: Deployment }>('/api/v1/templates/deploy', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  // Managed Databases & Backups
  createDatabase: (projectId: string, body: Record<string, any>) =>
    request<{ service: Service; deployment?: Deployment }>(`/api/v1/projects/${projectId}/databases`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  listBackupStorages: () => request<BackupStorage[]>('/api/v1/backups/storages'),
  createBackupStorage: (body: Partial<BackupStorage>) =>
    request<BackupStorage>('/api/v1/backups/storages', { method: 'POST', body: JSON.stringify(body) }),
  testBackupStorage: (body: { storage_id?: string; endpoint?: string; region?: string; bucket?: string; access_key?: string; secret_key?: string }) =>
    request<{ ok: boolean; bucket: string }>('/api/v1/backups/storages/test', { method: 'POST', body: JSON.stringify(body) }),
  deleteBackupStorage: (id: string) => request<{ status: string }>(`/api/v1/backups/storages/${id}`, { method: 'DELETE' }),
  listBackupPolicies: (serviceId?: string) =>
    request<BackupPolicy[]>(serviceId ? `/api/v1/backups/policies?service_id=${serviceId}` : '/api/v1/backups/policies'),
  createBackupPolicy: (body: Partial<BackupPolicy>) =>
    request<BackupPolicy>('/api/v1/backups/policies', { method: 'POST', body: JSON.stringify(body) }),
  toggleBackupPolicy: (id: string, enabled: boolean) =>
    request<{ enabled: boolean }>(`/api/v1/backups/policies/${id}`, { method: 'PATCH', body: JSON.stringify({ enabled }) }),
  deleteBackupPolicy: (id: string) => request<{ status: string }>(`/api/v1/backups/policies/${id}`, { method: 'DELETE' }),
  listBackupRecords: (serviceId?: string) =>
    request<BackupRecord[]>(serviceId ? `/api/v1/backups/records?service_id=${serviceId}` : '/api/v1/backups/records'),
  deleteBackupRecord: (id: string) => request<{ status: string }>(`/api/v1/backups/records/${id}`, { method: 'DELETE' }),
  runBackupNow: (serviceId: string, storageId = '') =>
    request<BackupRecord>(`/api/v1/services/${serviceId}/backups/run`, {
      method: 'POST',
      body: JSON.stringify({ storage_id: storageId }),
    }),
  restoreBackup: (recordId: string, targetServiceId?: string, allowInPlace = false) =>
    request<{ status: string }>(`/api/v1/backups/records/${recordId}/restore`, { method: 'POST', body: JSON.stringify({target_service_id: targetServiceId, allow_in_place: allowInPlace}) }),

  // Control Plane Data Backups
  getPlatformBackups: () => request<PlatformBackupOverview>('/api/v1/system/backups'),
  updatePlatformBackupPolicy: (body: Partial<PlatformBackupPolicy>) =>
    request<PlatformBackupPolicy>('/api/v1/system/backups/policy', {
      method: 'PUT',
      body: JSON.stringify(body),
    }),
  runPlatformBackupNow: (body?: { storage_id?: string; include_certs?: boolean; note?: string }) =>
    request<PlatformBackupRecord>('/api/v1/system/backups/run', {
      method: 'POST',
      body: JSON.stringify(body ?? {}),
    }),
  deletePlatformBackup: (id: string) =>
    request<{ status: string }>(`/api/v1/system/backups/${id}`, { method: 'DELETE' }),
  inspectPlatformBackup: (id: string) =>
    request<PlatformManifest>('/api/v1/system/backups/' + id + '/restore?inspect=1', { method: 'POST' }),
  inspectPlatformBackupUpload: async (file: File): Promise<PlatformManifest> => {
    const form = new FormData()
    form.append('file', file)
    const res = await fetch('/api/v1/system/backups/restore-upload?inspect=1', {method: 'POST', credentials:'include', body: form})
    const data = await res.json()
    if (!res.ok) throw new Error(data.error || 'Backup inspection failed')
    return data as PlatformManifest
  },
  restorePlatformBackup: (id: string) =>
    request<PlatformRestoreResult>(`/api/v1/system/backups/${id}/restore`, { method: 'POST' }),
  restorePlatformBackupUpload: async (file: File): Promise<PlatformRestoreResult> => {
    const form = new FormData()
    form.append('file', file)
    const res = await fetch('/api/v1/system/backups/restore-upload', {
      method: 'POST',
      credentials: 'include',
      body: form,
    })
    if (!res.ok) {
      let msg = res.statusText
      try {
        const data = await res.json()
        if (data?.error) msg = data.error
      } catch {}
      throw new Error(msg || 'Upload restore failed')
    }
    return (await res.json()) as PlatformRestoreResult
  },

  // Overview
  overview: () => request<OverviewResponse>('/api/v1/overview'),

  // Nodes
  listNodes: () => request<NodeItem[]>('/api/v1/nodes'),
  getNode: (id: string) => request<NodeItem>(`/api/v1/nodes/${id}`),
  createNode: (body: { name: string; host_ip: string; labels: string[]; swarm_mode?: 'public' | 'private' | 'none' }) =>
    request<{ node: NodeItem; agent_token: string; swarm_mode?: string; install_command: string }>('/api/v1/nodes', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  sshBootstrapNode: (body: {
    name: string
    host: string
    port: number
    username: string
    password?: string
    private_key?: string
    image?: string
    labels: string[]
    swarm_mode?: 'public' | 'private' | 'none'
  }) =>
    request<{ node: NodeItem; output: string }>('/api/v1/nodes/ssh-bootstrap', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  deleteNode: (id: string) => request<{ status: string }>(`/api/v1/nodes/${id}`, { method: 'DELETE' }),
  updateNode: (id: string, body: { name: string; host_ip: string; labels: string[] }) =>
    request<NodeItem>(`/api/v1/nodes/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  rotateNodeToken: (id: string) =>
    request<{ node_id: string; agent_token: string; install_command: string; reinstall_command: string }>(
      `/api/v1/nodes/${id}/token/rotate`,
      { method: 'POST' },
    ),
  pingNode: (id: string) =>
    request<{ node_id: string; online: boolean; latency_ms: number }>(`/api/v1/nodes/${id}/ping`, { method: 'POST' }),
  syncNodeRoutes: (id: string) =>
    request<{ status: string; node_id: string }>(`/api/v1/nodes/${id}/sync-routes`, { method: 'POST' }),
  pruneNode: (id: string) =>
    request<{ containers_deleted: number; images_deleted: number; space_reclaimed: number }>(`/api/v1/nodes/${id}/prune`, {
      method: 'POST',
    }),
  updateNodeAgent: (id: string) =>
    request<{ status: string; image: string; lines: string[] }>(`/api/v1/nodes/${id}/update-agent`, {
      method: 'POST',
    }),
  startBatchAgentUpdate: (body?: { node_ids?: string[]; force?: boolean }) =>
    request<AgentUpdateJob>('/api/v1/nodes/update-agents', {
      method: 'POST',
      body: JSON.stringify(body ?? {}),
    }),
  getAgentUpdateStatus: (jobId?: string) =>
    request<{ target_version: string; agent_image: string; job: AgentUpdateJob | null }>(
      jobId ? `/api/v1/nodes/update-agents/${jobId}` : '/api/v1/nodes/update-agents/status',
    ),
  getClusterAutoPrune: () => request<ClusterAutoPruneStatus>('/api/v1/nodes/auto-prune'),
  updateClusterAutoPrune: (body: ClusterAutoPruneConfig) =>
    request<ClusterAutoPruneStatus>('/api/v1/nodes/auto-prune', {
      method: 'PUT',
      body: JSON.stringify(body),
    }),
  runClusterAutoPrune: (override?: ClusterAutoPruneConfig) =>
    request<{ result: ClusterAutoPruneRunResult; status: ClusterAutoPruneStatus }>('/api/v1/nodes/auto-prune/run', {
      method: 'POST',
      body: override ? JSON.stringify(override) : undefined,
    }),
  inspectNodeSwarm: (nodeId: string) => request<SwarmClusterInfo>(`/api/v1/nodes/${nodeId}/swarm`),
  networkDiagnostics: (nodeId: string, body: { members?: string[]; service_id?: string; published_port?: number }, signal: AbortSignal) =>
    request<NetworkReport>(`/api/v1/nodes/${nodeId}/swarm/diagnostics`, {
      method: 'POST', body: JSON.stringify(body), signal,
    }),
  swarmInit: (
    nodeId: string,
    body?: { advertise_addr?: string; listen_addr?: string; network_mode?: 'public' | 'private'; force_new_cluster?: boolean },
  ) =>
    request<{ status: string; network_mode?: string; swarm?: SwarmClusterInfo }>(`/api/v1/nodes/${nodeId}/swarm/init`, {
      method: 'POST',
      body: JSON.stringify(body ?? {}),
    }),
  getSwarmSwitchPlan: (nodeId: string, mode: 'public' | 'private') =>
    request<SwarmSwitchPlan>(`/api/v1/nodes/${nodeId}/swarm/switch-mode/plan?mode=${mode}`),
  switchSwarmNetworkMode: (
    nodeId: string,
    body: {
      mode: 'public' | 'private'
      manager_advertise_addr?: string
      member_advertise_addrs?: Record<string, string>
    },
  ) =>
    request<SwarmSwitchJob>(`/api/v1/nodes/${nodeId}/swarm/switch-mode`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  getSwarmSwitchStatus: (nodeId: string, jobId?: string) =>
    request<{ job: SwarmSwitchJob | null }>(
      `/api/v1/nodes/${nodeId}/swarm/switch-mode/status${jobId ? `?job_id=${encodeURIComponent(jobId)}` : ''}`,
    ),
  getWireGuardMeshPlan: (nodeId: string, opts?: { subnet_cidr?: string; live?: boolean }) => {
    const params = new URLSearchParams()
    if (opts?.subnet_cidr) params.set('subnet_cidr', opts.subnet_cidr)
    if (opts?.live) params.set('live', 'true')
    const qs = params.toString()
    return request<WireGuardMeshPlan>(`/api/v1/nodes/${nodeId}/swarm/wireguard/plan${qs ? `?${qs}` : ''}`)
  },
  applyWireGuardMesh: (
    nodeId: string,
    body: {
      interface_name?: string
      subnet_cidr?: string
      listen_port?: number
      mtu?: number
      auto_switch_swarm?: boolean
      manager_repair?: WireGuardMeshPlan['manager_repair']
      endpoint_ips?: Record<string, string>
      mesh_ips?: Record<string, string>
    },
  ) =>
    request<WireGuardMeshJob>(`/api/v1/nodes/${nodeId}/swarm/wireguard/apply`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  getWireGuardMeshStatus: (nodeId: string, jobId?: string) =>
    request<{ job: WireGuardMeshJob | null; summary: WireGuardClusterSummary | null }>(
      `/api/v1/nodes/${nodeId}/swarm/wireguard/status${jobId ? `?job_id=${encodeURIComponent(jobId)}` : ''}`,
    ),
  verifyWireGuardMesh: (nodeId: string) =>
    request<WireGuardVerifyResult>(`/api/v1/nodes/${nodeId}/swarm/wireguard/verify`, {
      method: 'POST',
      body: JSON.stringify({}),
    }),
  teardownWireGuardMesh: (nodeId: string, force = false) =>
    request<{ status: string; errors?: string[]; swarm?: SwarmClusterInfo }>(`/api/v1/nodes/${nodeId}/swarm/wireguard/teardown`, {
      method: 'POST',
      body: JSON.stringify({ force }),
    }),
  swarmJoin: (
    nodeId: string,
    body: {
      manager_node_id?: string
      role?: 'worker' | 'manager'
      remote_addr?: string
      join_token?: string
      advertise_addr?: string
    },
  ) =>
    request<{ status: string; swarm?: SwarmClusterInfo }>(`/api/v1/nodes/${nodeId}/swarm/join`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  swarmLeave: (nodeId: string, force = false) =>
    request<{ status: string }>(`/api/v1/nodes/${nodeId}/swarm/leave`, {
      method: 'POST',
      body: JSON.stringify({ force }),
    }),
  swarmUpdateNode: (
    nodeId: string,
    swarmNodeId: string,
    body: { role?: string; availability?: string; labels?: Record<string, string>; update_labels?: boolean },
  ) =>
    request<{ status: string; swarm?: SwarmClusterInfo }>(`/api/v1/nodes/${nodeId}/swarm/nodes/${swarmNodeId}`, {
      method: 'PATCH',
      body: JSON.stringify(body),
    }),
  swarmRemoveNode: (nodeId: string, swarmNodeId: string, force = false) =>
    request<{ status: string; swarm?: SwarmClusterInfo }>(
      `/api/v1/nodes/${nodeId}/swarm/nodes/${swarmNodeId}${force ? '?force=true' : ''}`,
      { method: 'DELETE' },
    ),
  syncSwarmAgents: (nodeId: string) =>
    request<{ status: string; swarm?: SwarmClusterInfo; member_agents?: any[] }>(
      `/api/v1/nodes/${nodeId}/swarm/sync-agents`,
      { method: 'POST' },
    ),
  scanMigrateApps: (nodeId: string) =>
    request<{ node_id: string; apps: DiscoveredApp[]; scanned_nodes?: ScannedNodeSummary[] }>(`/api/v1/nodes/${nodeId}/migrate/scan`),
  scanAllMigrateApps: (nodeId?: string) => {
    const qs = nodeId && nodeId !== '__all__' && nodeId !== 'all' ? `?node_id=${encodeURIComponent(nodeId)}` : ''
    return request<{ scope: string; node_id?: string; apps: DiscoveredApp[]; scanned_nodes?: ScannedNodeSummary[] }>(
      `/api/v1/migrate/scan${qs}`,
    )
  },
  importMigrateApps: (nodeId: string, body: { project_id: string; remove_original?: boolean; items: { key: string; name?: string }[] }) =>
    request<{ project_id: string; node_id: string; results: MigrateImportResult[] }>(`/api/v1/nodes/${nodeId}/migrate/import`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  importAllMigrateApps: (body: {
    project_id: string
    target_node_id?: string
    remove_original?: boolean
    items: { key: string; name?: string; source_node_id?: string; source_member_id?: string }[]
  }) =>
    request<{ project_id: string; node_id: string; results: MigrateImportResult[] }>('/api/v1/migrate/import', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  // Registries
  listRegistries: () => request<Registry[]>('/api/v1/registries'),
  createRegistry: (body: { name: string; server_url: string; username: string; password: string }) =>
    request<Registry>('/api/v1/registries', { method: 'POST', body: JSON.stringify(body) }),
  deleteRegistry: (id: string) => request<{ status: string }>(`/api/v1/registries/${id}`, { method: 'DELETE' }),

  // Projects
  listProjects: () => request<Project[]>('/api/v1/projects'),
  createProject: (body: { name: string; description: string }) =>
    request<{ project: Project }>('/api/v1/projects', { method: 'POST', body: JSON.stringify(body) }),
  updateProject: (id: string, body: { name: string; description: string }) =>
    request<{ status: string }>(`/api/v1/projects/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  getProject: (id: string) =>
    request<{ project: Project; environments?: Environment[]; services: Service[]; members: ProjectMember[] }>(`/api/v1/projects/${id}`),
  listEnvironments: (projectId: string) => request<Environment[]>(`/api/v1/projects/${projectId}/environments`),
  createEnvironment: (
    projectId: string,
    body: { name: string; shared_env?: string; clone_from_env_id?: string; clone_services?: boolean; confirm_host_binds?: boolean; confirm_shared_config?: boolean },
  ) =>
    request<{ environment: Environment; cloned_services: number }>(`/api/v1/projects/${projectId}/environments`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  updateEnvironment: (projectId: string, envId: string, body: { name?: string; shared_env?: string; shared_service_ids?: string[]; confirm_service_sharing?: boolean }) =>
    request<Environment>(`/api/v1/projects/${projectId}/environments/${envId}`, {
      method: 'PATCH',
      body: JSON.stringify(body),
    }),
  deleteEnvironment: (projectId: string, envId: string) =>
    request<{ status: string }>(`/api/v1/projects/${projectId}/environments/${envId}`, { method: 'DELETE' }),
  deleteProject: (id: string) => request<{ status: string }>(`/api/v1/projects/${id}`, { method: 'DELETE' }),
  upsertProjectMember: (projectId: string, body: { user_id: string; role: string }) =>
    request<{ status: string }>(`/api/v1/projects/${projectId}/members`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  removeProjectMember: (projectId: string, userId: string) =>
    request<{ status: string }>(`/api/v1/projects/${projectId}/members/${userId}`, { method: 'DELETE' }),

  // Services
  listServices: (params?: { project_id?: string; node_id?: string }) => {
    const qs = new URLSearchParams()
    if (params?.project_id) qs.set('project_id', params.project_id)
    if (params?.node_id) qs.set('node_id', params.node_id)
    const suffix = qs.toString() ? `?${qs.toString()}` : ''
    return request<Service[]>(`/api/v1/services${suffix}`)
  },
  createService: (projectId: string, body: Partial<Service>) =>
    request<Service>(`/api/v1/projects/${projectId}/services`, { method: 'POST', body: JSON.stringify(body) }),
  getService: (id: string) => request<Service>(`/api/v1/services/${id}`),
  updateService: (id: string, body: Partial<Service>) =>
    request<Service>(`/api/v1/services/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  deleteService: (id: string, detach = false) => request<{ status: string }>(`/api/v1/services/${id}${detach ? '?mode=detach' : ''}`, { method: 'DELETE' }),
  promoteService: (id: string, deploymentId: string) => request<Deployment>(`/api/v1/services/${id}/deploy?promote_deployment_id=${encodeURIComponent(deploymentId)}`,{method:"POST"}),
  deployService: (id: string) => request<Deployment>(`/api/v1/services/${id}/deploy`, { method: 'POST' }),
  previewRollback: (id: string, deploymentId?: string) => request<{deployment_id: string;image_ref: string;commit_sha: string;changed_fields: string[];immutable_digest: boolean;data_not_rolled_back: boolean}>(`/api/v1/services/${id}/rollback`, {method:'POST',body:JSON.stringify({deployment_id:deploymentId??'',preview:true})}),
  rollbackService: (id: string, deploymentId?: string) =>
    request<Deployment>(`/api/v1/services/${id}/rollback`, {
      method: 'POST',
      body: JSON.stringify({ deployment_id: deploymentId ?? '' }),
    }),
  listServiceTasks: (id: string) =>
    request<{ swarm_service_name: string; internal_dns_aliases?: string[]; replicas: number; tasks: SwarmTask[]; task_logs_supported?: boolean }>(`/api/v1/services/${id}/tasks`),
  getServiceSwarmNodes: (id: string, nodeId?: string) => {
    const qs = nodeId ? `?node_id=${encodeURIComponent(nodeId)}` : ''
    return request<ServiceSwarmContext>(`/api/v1/services/${id}/swarm-nodes${qs}`)
  },
  pinServiceStorageNode: (
    id: string,
    body: { storage_node_id: string; allow_unverified?: boolean; confirm_migration?: boolean },
  ) =>
    request<{
      status: string
      storage_node_id: string
      previous_storage_node_id?: string
      verified: boolean
      service_missing?: boolean
      storage_status?: ServiceStorageStatus
      updated_constraints?: string[]
    }>(`/api/v1/services/${id}/storage-node`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  scaleService: (id: string, replicas: number) =>
    request<{ replicas: number; status: string }>(`/api/v1/services/${id}/scale`, {
      method: 'POST',
      body: JSON.stringify({ replicas }),
    }),
  regenerateWebhook: (id: string) =>
    request<{ webhook_token: string }>(`/api/v1/services/${id}/webhook/regenerate`, { method: 'POST' }),
  serviceAction: (id: string, action: 'start' | 'stop' | 'restart') =>
    request<{ status: string }>(`/api/v1/services/${id}/actions/${action}`, { method: 'POST' }),
  listServiceDeployments: (id: string) => request<Deployment[]>(`/api/v1/services/${id}/deployments`),
  cancelDeployment: (deploymentId: string) =>
    request<{ status: string }>(`/api/v1/deployments/${deploymentId}/cancel`, { method: 'POST' }),
  createDomain: (serviceId: string, body: Partial<Domain> & { skip_dns_check?: boolean }) =>
    request<Domain>(`/api/v1/services/${serviceId}/domains`, { method: 'POST', body: JSON.stringify(body) }),
  updateDomain: (
    id: string,
    body: Partial<Domain> & {
      custom_key_pem?: string
      clear_custom_cert?: boolean
      basic_auth_pass?: string
      clear_basic_auth?: boolean
    },
  ) => request<Domain>(`/api/v1/domains/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  checkDomainDNS: (id: string) =>
    request<{ status: 'matched'; host: string; matched_ip?: string; expected_ips?: string[] }>(`/api/v1/domains/${id}/dns`),
  retryDomainTLS: (id: string) =>
    request<{ status: string; host: string; warning?: string; legacy_agent?: boolean; agent_version?: string }>(
      `/api/v1/domains/${id}/tls/retry`,
      { method: 'POST' },
    ),
  deleteDomain: (id: string) => request<{ status: string }>(`/api/v1/domains/${id}`, { method: 'DELETE' }),

  // Monitoring
  monitoringLive: () => request<LiveSnapshot>('/api/v1/monitoring/live'),
  listMonitorServers: () =>
    request<{
      servers: ServerMonitorItem[]
      summary: ServerMonitorSummary
      latency_targets?: LatencyTargetMeta[]
    }>('/api/v1/monitoring/servers'),
  getMonitorServer: (serverId: string, range = '1h') =>
    request<{
      server: ServerMonitorItem
      points: HostMetric[]
      containers: ContainerMetric[]
      latency_targets?: LatencyTargetMeta[]
      latency_stats?: LatencyLineStat[]
      traffic?: HostTrafficOverview
    }>(`/api/v1/monitoring/servers/${encodeURIComponent(serverId)}?range=${encodeURIComponent(range)}`),
  updateServerTrafficConfig: (
    serverId: string,
    body: { quota_bytes: number; reset_day: number; direction: string },
  ) =>
    request<{ config: HostTrafficConfig; traffic: HostTrafficOverview }>(
      `/api/v1/monitoring/servers/${encodeURIComponent(serverId)}/traffic-config`,
      { method: 'PUT', body: JSON.stringify(body) },
    ),
  serviceMonitoring: (params?: { node_id?: string }) => {
    const qs = new URLSearchParams()
    if (params?.node_id && params.node_id !== '__all__') qs.set('node_id', params.node_id)
    const suffix = qs.toString() ? `?${qs.toString()}` : ''
    return request<{ services: ServiceMonitorGroup[]; summary: ServiceMonitorSummary }>(
      `/api/v1/monitoring/services${suffix}`,
    )
  },
  controlPlaneMonitoring: (range = '1h') =>
    request<ControlPlaneMonitoringResponse>(`/api/v1/monitoring/control-plane?range=${encodeURIComponent(range)}`),
  hostMetrics: (nodeId: string, range = '1h', scope?: 'node' | 'cluster') => {
    const qs = new URLSearchParams({ range })
    if (scope) qs.set('scope', scope)
    return request<{ node_id: string; scope?: string; points: HostMetric[] }>(
      `/api/v1/monitoring/hosts/${encodeURIComponent(nodeId)}?${qs.toString()}`,
    )
  },
  containerMetrics: (params?: { node_id?: string; service_id?: string; container_id?: string; range?: string; scope?: 'node' | 'cluster' }) => {
    const qs = new URLSearchParams()
    if (params?.node_id) qs.set('node_id', params.node_id)
    if (params?.service_id) qs.set('service_id', params.service_id)
    if (params?.container_id) qs.set('container_id', params.container_id)
    if (params?.range) qs.set('range', params.range)
    if (params?.scope) qs.set('scope', params.scope)
    return request<{ containers: ContainerMetric[]; series: ContainerMetric[]; server_names?: Record<string, string> }>(
      `/api/v1/monitoring/containers?${qs.toString()}`,
    )
  },
  appMetrics: (params?: { service_id?: string; range?: string }) => {
    const qs = new URLSearchParams()
    if (params?.service_id) qs.set('service_id', params.service_id)
    if (params?.range) qs.set('range', params.range)
    return request<{
      series: AppMetric[]
      uptime: UptimeCheck[]
      samples: RequestSample[]
      domains: Domain[]
    }>(`/api/v1/monitoring/apps?${qs.toString()}`)
  },

  // Alerts & Notification Channels
  listAlertRules: () => request<AlertRule[]>('/api/v1/alerts/rules'),
  createAlertRule: (body: Partial<AlertRule>) =>
    request<AlertRule>('/api/v1/alerts/rules', { method: 'POST', body: JSON.stringify(body) }),
  updateAlertRule: (id: string, body: Partial<AlertRule>) =>
    request<AlertRule>(`/api/v1/alerts/rules/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  toggleAlertRule: (id: string, enabled: boolean) =>
    request<{ enabled: boolean }>(`/api/v1/alerts/rules/${id}`, { method: 'PATCH', body: JSON.stringify({ enabled }) }),
  deleteAlertRule: (id: string) => request<{ status: string }>(`/api/v1/alerts/rules/${id}`, { method: 'DELETE' }),
  listAlertEvents: () => request<AlertEvent[]>('/api/v1/alerts/events'),

  listNotificationChannels: () => request<NotificationChannel[]>('/api/v1/notifications/channels'),
  createNotificationChannel: (body: Partial<NotificationChannel>) =>
    request<NotificationChannel>('/api/v1/notifications/channels', { method: 'POST', body: JSON.stringify(body) }),
  updateNotificationChannel: (id: string, body: Partial<NotificationChannel>) =>
    request<NotificationChannel>(`/api/v1/notifications/channels/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  deleteNotificationChannel: (id: string) =>
    request<{ status: string }>(`/api/v1/notifications/channels/${id}`, { method: 'DELETE' }),
  testNotificationChannel: (body: { id?: string; name?: string; type?: string; config?: Record<string, string> }) =>
    request<{ ok: boolean; message?: string; error?: string }>('/api/v1/notifications/channels/test', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  // Business Cron Jobs
  listCronJobs: (params?: { project_id?: string; service_id?: string }) => {
    const qs = new URLSearchParams()
    if (params?.project_id) qs.set('project_id', params.project_id)
    if (params?.service_id) qs.set('service_id', params.service_id)
    const suffix = qs.toString() ? `?${qs.toString()}` : ''
    return request<CronJob[]>(`/api/v1/cron-jobs${suffix}`)
  },
  createCronJob: (body: Partial<CronJob>) =>
    request<CronJob>('/api/v1/cron-jobs', { method: 'POST', body: JSON.stringify(body) }),
  updateCronJob: (id: string, body: Partial<CronJob>) =>
    request<CronJob>(`/api/v1/cron-jobs/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  deleteCronJob: (id: string) => request<{ status: string }>(`/api/v1/cron-jobs/${id}`, { method: 'DELETE' }),
  runCronJobNow: (id: string) => request<CronRun>(`/api/v1/cron-jobs/${id}/run`, { method: 'POST' }),
  listCronRuns: (id: string) => request<CronRun[]>(`/api/v1/cron-jobs/${id}/runs`),

  // Node Docker Resources Browser
  listNodeDockerResources: (nodeId: string) =>
    request<DockerResourcesSnapshot>(`/api/v1/nodes/${nodeId}/docker/resources`),
  removeNodeDockerResource: (nodeId: string, kind: 'image' | 'volume' | 'network', resourceId: string, force = false) =>
    request<{ status: string }>(
      `/api/v1/nodes/${nodeId}/docker/${kind}?id=${encodeURIComponent(resourceId)}${force ? '&force=true' : ''}`,
      { method: 'DELETE' },
    ),

  // Service Online File Manager
  listServiceFiles: (serviceId: string, dirPath = '/') =>
    request<{ path: string; entries: ServiceFileEntry[] }>(
      `/api/v1/services/${serviceId}/files?path=${encodeURIComponent(dirPath)}`,
    ),
  readServiceFile: (serviceId: string, filePath: string) =>
    request<{ path: string; size: number; is_binary: boolean; content: string; content_base64: string }>(
      `/api/v1/services/${serviceId}/files/content?path=${encodeURIComponent(filePath)}`,
    ),
  getServiceFileDownloadUrl: (serviceId: string, filePath: string) =>
    `/api/v1/services/${serviceId}/files/content?path=${encodeURIComponent(filePath)}&download=1`,
  writeServiceFile: (serviceId: string, body: { path: string; content?: string; content_base64?: string }) =>
    request<{ path: string; size: number }>(`/api/v1/services/${serviceId}/files/content`, {
      method: 'PUT',
      body: JSON.stringify(body),
    }),
  mkdirServiceFile: (serviceId: string, dirPath: string) =>
    request<{ path: string }>(`/api/v1/services/${serviceId}/files/mkdir`, {
      method: 'POST',
      body: JSON.stringify({ path: dirPath }),
    }),
  deleteServiceFile: (serviceId: string, targetPath: string) =>
    request<{ status: string; path: string }>(
      `/api/v1/services/${serviceId}/files?path=${encodeURIComponent(targetPath)}`,
      { method: 'DELETE' },
    ),

  // Users, Tokens & Audit
  listUsers: () => request<User[]>('/api/v1/users'),
  createUser: (body: { email: string; name: string; password: string; global_role: string }) =>
    request<User>('/api/v1/users', { method: 'POST', body: JSON.stringify(body) }),
  updateUser: (id: string, body: { global_role: string; disabled: boolean }) =>
    request<{ status: string }>(`/api/v1/users/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  deleteUser: (id: string) => request<{ status: string }>(`/api/v1/users/${id}`, { method: 'DELETE' }),
  listTokens: () => request<APIToken[]>('/api/v1/tokens'),
  createToken: (body: { name: string; expires_in_days?: number; scope?: "scoped" | "full"; service_id?: string; permissions?: string[]; require_confirmation?: boolean }) =>
    request<{ token: APIToken; plaintext: string }>('/api/v1/tokens', { method: 'POST', body: JSON.stringify(body) }),
  deleteToken: (id: string) => request<{ status: string }>(`/api/v1/tokens/${id}`, { method: 'DELETE' }),
  listAuditLogs: (params?: AuditLogFilter) => {
    const qs = new URLSearchParams()
    if (params?.q) qs.set('q', params.q)
    if (params?.action) qs.set('action', params.action)
    if (params?.category && params.category !== 'all') qs.set('category', params.category)
    if (params?.resource_type && params.resource_type !== 'all') qs.set('resource_type', params.resource_type)
    if (params?.resource_id) qs.set('resource_id', params.resource_id)
    if (params?.user_id) qs.set('user_id', params.user_id)
    if (params?.user_email) qs.set('user_email', params.user_email)
    if (params?.status && params.status !== 'all') qs.set('status', params.status)
    if (params?.source && params.source !== 'all') qs.set('source', params.source)
    if (params?.from && params.from > 0) qs.set('from', String(params.from))
    if (params?.to && params.to > 0) qs.set('to', String(params.to))
    if (params?.page && params.page > 0) qs.set('page', String(params.page))
    if (params?.page_size && params.page_size > 0) qs.set('page_size', String(params.page_size))
    const queryStr = qs.toString()
    return request<AuditLogPage>(queryStr ? `/api/v1/audit?${queryStr}` : '/api/v1/audit')
  },
  getAuditStats: () => request<AuditStats>('/api/v1/audit/stats'),
  getAuditExportUrl: (params?: AuditLogFilter & { format?: 'csv' | 'json' }) => {
    const qs = new URLSearchParams()
    qs.set('format', params?.format || 'csv')
    if (params?.q) qs.set('q', params.q)
    if (params?.action) qs.set('action', params.action)
    if (params?.category && params.category !== 'all') qs.set('category', params.category)
    if (params?.resource_type && params.resource_type !== 'all') qs.set('resource_type', params.resource_type)
    if (params?.resource_id) qs.set('resource_id', params.resource_id)
    if (params?.user_id) qs.set('user_id', params.user_id)
    if (params?.user_email) qs.set('user_email', params.user_email)
    if (params?.status && params.status !== 'all') qs.set('status', params.status)
    if (params?.source && params.source !== 'all') qs.set('source', params.source)
    if (params?.from && params.from > 0) qs.set('from', String(params.from))
    if (params?.to && params.to > 0) qs.set('to', String(params.to))
    return `/api/v1/audit/export?${qs.toString()}`
  },
  pruneAuditLogs: (days?: number) =>
    request<{ deleted: number; retention_days: number }>(
      days ? `/api/v1/audit/prune?days=${days}` : '/api/v1/audit/prune',
      { method: 'DELETE' },
    ),

  // External MCP & In-page AI Assistant
  getMCPInfo: () => request<MCPInfo>('/api/v1/mcp/info'),
  updateMCPSettings: (enabled: boolean) =>
    request<{ enabled: boolean }>('/api/v1/mcp/settings', { method: 'PATCH', body: JSON.stringify({ enabled }) }),
  getAIConfig: () => request<AIConfig>('/api/v1/ai/config'),
  updateAIConfig: (body: {
    provider?: string
    base_url?: string
    api_key?: string
    model?: string
    system_prompt?: string
  }) => request<AIConfig>('/api/v1/ai/config', { method: 'PATCH', body: JSON.stringify(body) }),
  testAIConfig: (body: { provider?: string; base_url?: string; api_key?: string; model?: string }) =>
    request<{ ok: boolean; message?: string; error?: string }>('/api/v1/ai/test', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  // Persistent AI sessions (server-side background tasks)
  listAISessions: () => request<AISession[]>('/api/v1/ai/sessions'),
  createAISession: (body: { context?: Record<string, any> }) =>
    request<AISession>('/api/v1/ai/sessions', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  getAISession: (id: string) => request<AISessionDetail>(`/api/v1/ai/sessions/${id}`),
  deleteAISession: (id: string) =>
    request<{ status: string }>(`/api/v1/ai/sessions/${id}`, { method: 'DELETE' }),
  sendAISessionMessage: (
    id: string,
    body: { content: string; attachments?: AIAttachment[]; context?: Record<string, any> },
  ) =>
    request<{
      session: AISession
      user_message: AIMessage
      assistant_message: AIMessage
      running: boolean
      cursor: number
    }>(`/api/v1/ai/sessions/${id}/messages`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  stopAISession: (id: string) =>
    request<{ status: string }>(`/api/v1/ai/sessions/${id}/stop`, { method: 'POST' }),

  // ConfigMaps & Secrets (Configuration Center)
  listConfigMaps: (params?: {
    scope?: string
    project_id?: string
    environment_id?: string
    kind?: string
    service_id?: string
  }) => {
    const qs = new URLSearchParams()
    if (params?.scope) qs.set('scope', params.scope)
    if (params?.project_id) qs.set('project_id', params.project_id)
    if (params?.environment_id) qs.set('environment_id', params.environment_id)
    if (params?.kind) qs.set('kind', params.kind)
    if (params?.service_id) qs.set('service_id', params.service_id)
    const suffix = qs.toString() ? `?${qs.toString()}` : ''
    return request<ConfigMapItem[]>(`/api/v1/configmaps${suffix}`)
  },
  getConfigMap: (id: string, reveal = false) =>
    request<ConfigMapItem>(`/api/v1/configmaps/${id}${reveal ? '?reveal=1' : ''}`),
  createConfigMap: (body: {
    scope: 'global' | 'project' | 'environment'
    project_id?: string
    environment_id?: string
    name: string
    kind: 'config' | 'secret'
    description?: string
    data: Record<string, string>
    immutable?: boolean
    labels?: Record<string, string>
    change_note?: string
  }) =>
    request<ConfigMapItem>('/api/v1/configmaps', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  updateConfigMap: (
    id: string,
    body: {
      name?: string
      description?: string
      data?: Record<string, string>
      immutable?: boolean
      labels?: Record<string, string>
      change_note?: string
    },
  ) =>
    request<{ configmap: ConfigMapItem; data_changed: boolean; auto_reloaded_services?: string[] }>(
      `/api/v1/configmaps/${id}`,
      {
        method: 'PATCH',
        body: JSON.stringify(body),
      },
    ),
  deleteConfigMap: (id: string) =>
    request<{ status: string }>(`/api/v1/configmaps/${id}`, { method: 'DELETE' }),
  listConfigMapRevisions: (id: string, reveal = false) =>
    request<ConfigMapRevision[]>(`/api/v1/configmaps/${id}/revisions${reveal ? '?reveal=1' : ''}`),
  rollbackConfigMap: (id: string, version: number, changeNote?: string) =>
    request<{ configmap: ConfigMapItem; auto_reloaded_services?: string[] }>(
      `/api/v1/configmaps/${id}/rollback`,
      {
        method: 'POST',
        body: JSON.stringify({ version, change_note: changeNote || '' }),
      },
    ),
  listConfigMapReferences: (id: string) =>
    request<ServiceConfigRef[]>(`/api/v1/configmaps/${id}/references`),
  rolloutConfigMap: (id: string, body?: { service_ids?: string[]; all?: boolean }) =>
    request<{
      configmap_id: string
      version: number
      triggered: { service_id: string; service_name: string; deployment_id?: string; error?: string }[]
    }>(`/api/v1/configmaps/${id}/rollout`, {
      method: 'POST',
      body: JSON.stringify(body ?? {}),
    }),
  listServiceConfigRefs: (serviceId: string) =>
    request<ServiceConfigRef[]>(`/api/v1/services/${serviceId}/configmaps`),
  updateServiceConfigRefs: (serviceId: string, refs: ServiceConfigRef[]) =>
    request<ServiceConfigRef[]>(`/api/v1/services/${serviceId}/configmaps`, {
      method: 'PUT',
      body: JSON.stringify({ refs }),
    }),
}

async function consumeSSE(
  res: Response,
  onEvent: (evt: AIStreamEvent) => void,
  onActivity?: () => void,
): Promise<void> {
  if (!res.ok || !res.body) {
    let msg = res.statusText
    try {
      const data = await res.json()
      if (data?.error) msg = data.error
    } catch {}
    throw new Error(msg || 'AI chat request failed')
  }
  const reader = res.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''

  const flushParts = (parts: string[]) => {
    for (const part of parts) {
      for (const line of part.split('\n')) {
        const trimmed = line.trim()
        if (!trimmed.startsWith('data:')) continue
        const raw = trimmed.slice(5).trim()
        if (!raw) continue
        try {
          onEvent(JSON.parse(raw) as AIStreamEvent)
        } catch {}
      }
    }
  }

  while (true) {
    const { done, value } = await reader.read()
    if (done) break
    onActivity?.()
    buffer = (buffer + decoder.decode(value, { stream: true })).replace(/\r\n/g, '\n')
    const parts = buffer.split('\n\n')
    buffer = parts.pop() || ''
    flushParts(parts)
  }

  buffer = (buffer + decoder.decode()).replace(/\r\n/g, '\n')
  if (buffer.trim()) {
    flushParts(buffer.split('\n\n'))
  }
}

export async function streamAISession(
  id: string,
  after: number,
  onEvent: (evt: AIStreamEvent) => void,
  signal?: AbortSignal,
  onActivity?: () => void,
): Promise<void> {
  const res = await fetch(`/api/v1/ai/sessions/${id}/stream?after=${after}`, {
    method: 'GET',
    credentials: 'include',
    headers: { Accept: 'text/event-stream' },
    signal,
  })
  await consumeSSE(res, onEvent, onActivity)
}

export async function streamAIChat(
  body: {
    messages: { role: 'user' | 'assistant'; content: string; attachments?: AIAttachment[] }[]
    context: { path?: string; service_id?: string; project_id?: string; node_id?: string; lang?: string }
  },
  onEvent: (evt: AIStreamEvent) => void,
  signal?: AbortSignal,
): Promise<void> {
  const res = await fetch('/api/v1/ai/chat', {
    method: 'POST',
    credentials: 'include',
    headers: { 'Content-Type': 'application/json', Accept: 'text/event-stream' },
    body: JSON.stringify(body),
    signal,
  })
  if (!res.ok || !res.body) {
    let msg = res.statusText
    try {
      const data = await res.json()
      if (data?.error) msg = data.error
    } catch {}
    throw new Error(msg || 'AI chat request failed')
  }
  const reader = res.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  while (true) {
    const { done, value } = await reader.read()
    if (done) break
    buffer += decoder.decode(value, { stream: true })
    const parts = buffer.split('\n\n')
    buffer = parts.pop() || ''
    for (const part of parts) {
      for (const line of part.split('\n')) {
        const trimmed = line.trim()
        if (!trimmed.startsWith('data:')) continue
        const raw = trimmed.slice(5).trim()
        if (!raw) continue
        try {
          onEvent(JSON.parse(raw) as AIStreamEvent)
        } catch {}
      }
    }
  }
}
