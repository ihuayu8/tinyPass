import React, { useEffect, useMemo, useState } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import { toast } from 'sonner'
import {
  Activity,
  ArrowRight,
  ArrowUpRight,
  Box,
  ChevronDown,
  ChevronRight,
  Cpu,
  Crown,
  Database,
  Gauge,
  Globe,
  HardDrive,
  Layers,
  Loader2,
  Network,
  RefreshCw,
  Search,
  Server,
  X,
} from 'lucide-react'
import {
  api,
  type AppMetric,
  type ContainerMetric,
  type ControlPlaneMetric,
  type ControlPlaneMonitoringResponse,
  type HostMetric,
  type NodeItem,
  type RequestSample,
  type ServerMonitorItem,
  type ServerMonitorSummary,
  type ServiceMonitorGroup,
  type ServiceMonitorSummary,
} from '@/lib/api'
import { cn, formatBytes, formatLatency, formatRate, formatRelativeTime, formatUptime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import {
  Badge,
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  Input,
  MetricBar,
  StatusDot,
} from '@/components/ui/primitives'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
} from '@/components/ui/overlays'
import { StatusStackedChart, TelemetryAreaChart } from '@/components/Charts'

const RANGES = ['15m', '1h', '6h', '24h', '7d', '30d'] as const

type DrillTarget =
  | { kind: 'service'; serviceId: string; title: string; subtitle: string }
  | { kind: 'container'; containerId: string; title: string; subtitle: string }

export function MonitoringPage() {
  const { lang, t, statusLabel } = useI18n()
  const navigate = useNavigate()
  const [searchParams, setSearchParams] = useSearchParams()

  const initialTab = (() => {
    const raw = searchParams.get('tab')
    if (raw === 'service' || raw === 'control-plane' || raw === 'server') return raw
    return 'server'
  })()
  const [activeTab, setActiveTab] = useState<'server' | 'service' | 'control-plane'>(initialTab)
  const [range, setRange] = useState<string>('1h')
  const [refreshing, setRefreshing] = useState(false)

  // Shared clusters list for filtering
  const [clusters, setClusters] = useState<NodeItem[]>([])

  // Tab 1: Server List state
  const [servers, setServers] = useState<ServerMonitorItem[]>([])
  const [serverSummary, setServerSummary] = useState<ServerMonitorSummary | null>(null)
  const [serverSearch, setServerSearch] = useState('')
  const [serverClusterFilter, setServerClusterFilter] = useState('__all__')
  const [serverStatusFilter, setServerStatusFilter] = useState<'all' | 'online' | 'offline'>('all')
  const [syncingSwarmAgents, setSyncingSwarmAgents] = useState(false)

  // Tab 2: Service Monitoring state
  const [services, setServices] = useState<ServiceMonitorGroup[]>([])
  const [serviceSummary, setServiceSummary] = useState<ServiceMonitorSummary | null>(null)
  const [serviceSearch, setServiceSearch] = useState('')
  const [serviceClusterFilter, setServiceClusterFilter] = useState('__all__')
  const [serviceFilterMode, setServiceFilterMode] = useState<'all' | 'managed' | 'running'>('all')
  const [expandedServices, setExpandedServices] = useState<Record<string, boolean>>({})
  const [drillTarget, setDrillTarget] = useState<DrillTarget | null>(null)
  const [drillSeries, setDrillSeries] = useState<ContainerMetric[]>([])

  // Tab 3: Control Plane Monitoring state
  const [cpData, setCpData] = useState<ControlPlaneMonitoringResponse | null>(null)

  const handleTabChange = (v: string) => {
    const next = (v === 'service' || v === 'control-plane' ? v : 'server') as 'server' | 'service' | 'control-plane'
    setActiveTab(next)
    setSearchParams(next === 'server' ? {} : { tab: next }, { replace: true })
  }

  const loadAll = async (showSpinner = false) => {
    if (showSpinner) setRefreshing(true)
    try {
      const [nodeList, srvRes, svcRes, cpRes] = await Promise.all([
        api.listNodes().catch(() => [] as NodeItem[]),
        api.listMonitorServers().catch(() => null),
        api.serviceMonitoring({ node_id: serviceClusterFilter }).catch(() => null),
        api.controlPlaneMonitoring(range).catch(() => null),
      ])
      setClusters(nodeList)
      if (srvRes) {
        setServers(srvRes.servers ?? [])
        setServerSummary(srvRes.summary ?? null)
      }
      if (svcRes) {
        setServices(svcRes.services ?? [])
        setServiceSummary(svcRes.summary ?? null)
      }
      if (cpRes) {
        setCpData(cpRes)
      }
    } finally {
      if (showSpinner) setRefreshing(false)
    }
  }

  useEffect(() => {
    loadAll(false)
    const timer = setInterval(() => {
      api.listMonitorServers().then((res) => {
        setServers(res.servers ?? [])
        setServerSummary(res.summary ?? null)
      }).catch(() => {})
      api.serviceMonitoring({ node_id: serviceClusterFilter }).then((res) => {
        setServices(res.services ?? [])
        setServiceSummary(res.summary ?? null)
      }).catch(() => {})
    }, 10000)
    return () => clearInterval(timer)
  }, [serviceClusterFilter])

  useEffect(() => {
    api.controlPlaneMonitoring(range).then(setCpData).catch(() => {})
  }, [range])

  // Load drill-down series for selected service or container
  useEffect(() => {
    if (!drillTarget) {
      setDrillSeries([])
      return
    }
    const params =
      drillTarget.kind === 'service'
        ? { service_id: drillTarget.serviceId, range }
        : { container_id: drillTarget.containerId, range }
    api
      .containerMetrics(params)
      .then((res) => setDrillSeries(res.series ?? []))
      .catch(() => {})
  }, [drillTarget, range])

  // Live 5s SSE stream for servers, services/containers, and control-plane self-metrics
  useEffect(() => {
    const es = new EventSource('/api/v1/monitoring/stream')
    es.addEventListener('metrics', (e) => {
      try {
        const snap = JSON.parse((e as MessageEvent).data)

        // 1. Live-update server rows from snap.hosts & snap.containers
        if (snap.hosts) {
          const hosts: Record<string, HostMetric> = snap.hosts
          const ctns: ContainerMetric[] = Array.isArray(snap.containers) ? snap.containers : []
          setServers((prev) =>
            prev.map((srv) => {
              const hm = hosts[srv.id]
              const matched = ctns.filter((c) => c.node_id === srv.id)
              return {
                ...srv,
                live_metrics: hm ?? srv.live_metrics,
                status: hm ? 'online' : srv.status,
                agent_status: hm ? 'online' : srv.agent_status,
                container_count: ctns.length > 0 ? matched.length : srv.container_count,
                running_containers:
                  ctns.length > 0 ? matched.filter((c) => c.status === 'running').length : srv.running_containers,
              }
            }),
          )
        }

        // 2. Live-update drill-down container chart if active
        if (drillTarget && Array.isArray(snap.containers)) {
          const ctns: ContainerMetric[] = snap.containers
          if (drillTarget.kind === 'container') {
            const match = ctns.find((c) => c.container_id === drillTarget.containerId)
            if (match) {
              setDrillSeries((prev) => {
                if (prev.length > 0 && prev[prev.length - 1].ts_sec === match.ts_sec) return prev
                return [...prev.slice(-179), match]
              })
            }
          }
        }

        // 3. Live-update Control Plane self-metrics & proxy samples
        if (snap.control_plane) {
          const cpPt: ControlPlaneMetric = snap.control_plane
          setCpData((prev) => {
            if (!prev) return prev
            const nextSeries =
              prev.series.length > 0 && prev.series[prev.series.length - 1].ts_sec === cpPt.ts_sec
                ? [...prev.series.slice(0, -1), cpPt]
                : [...prev.series.slice(-179), cpPt]
            return {
              ...prev,
              current: cpPt,
              series: nextSeries,
              proxy: {
                ...prev.proxy,
                samples: Array.isArray(snap.samples) ? (snap.samples as RequestSample[]) : prev.proxy.samples,
              },
            }
          })
        }
      } catch {}
    })
    return () => es.close()
  }, [drillTarget])

  // Sync Swarm agents across all multi-node Swarm clusters
  const swarmClusterIds = useMemo(() => {
    const ids = new Set<string>()
    for (const s of servers) {
      if (s.is_swarm_cluster && s.cluster_id) ids.add(s.cluster_id)
    }
    return Array.from(ids)
  }, [servers])

  const handleSyncAllSwarmAgents = async () => {
    if (swarmClusterIds.length === 0) return
    setSyncingSwarmAgents(true)
    try {
      await Promise.all(swarmClusterIds.map((cid) => api.syncSwarmAgents(cid)))
      toast.success(
        lang === 'zh'
          ? '已同步 Swarm 集群节点 Agent，各节点监控数据将在数秒内自动上报'
          : 'Reconciled Swarm node agents across clusters',
      )
      setTimeout(() => loadAll(false), 3500)
    } catch (err: any) {
      toast.error(err?.message || 'Failed to sync Swarm agents')
    } finally {
      setSyncingSwarmAgents(false)
    }
  }

  // Filtered servers
  const filteredServers = useMemo(() => {
    const q = serverSearch.trim().toLowerCase()
    return servers.filter((s) => {
      if (serverClusterFilter !== '__all__' && s.cluster_id !== serverClusterFilter) return false
      if (serverStatusFilter === 'online' && s.status !== 'online') return false
      if (serverStatusFilter === 'offline' && s.status === 'online') return false
      if (!q) return true
      return (
        s.display_name.toLowerCase().includes(q) ||
        s.cluster_name.toLowerCase().includes(q) ||
        s.node_name.toLowerCase().includes(q) ||
        (s.host_ip || '').toLowerCase().includes(q) ||
        (s.private_ip || '').toLowerCase().includes(q)
      )
    })
  }, [servers, serverSearch, serverClusterFilter, serverStatusFilter])

  // Filtered services
  const filteredServices = useMemo(() => {
    const q = serviceSearch.trim().toLowerCase()
    return services.filter((svc) => {
      if (serviceFilterMode === 'managed' && !svc.managed) return false
      if (serviceFilterMode === 'running' && svc.running_containers === 0 && svc.status !== 'running') return false
      if (!q) return true
      if (
        svc.service_name.toLowerCase().includes(q) ||
        (svc.project_name || '').toLowerCase().includes(q) ||
        (svc.node_name || '').toLowerCase().includes(q) ||
        (svc.image || '').toLowerCase().includes(q)
      ) {
        return true
      }
      return svc.containers.some(
        (c) =>
          c.container_name.toLowerCase().includes(q) ||
          c.server_name.toLowerCase().includes(q) ||
          (c.image || '').toLowerCase().includes(q),
      )
    })
  }, [services, serviceSearch, serviceFilterMode])

  const drillChartData = useMemo(
    () =>
      drillSeries.map((pt) => ({
        ...pt,
        mem_mb: Number((pt.mem_bytes / 1024 / 1024).toFixed(2)),
      })),
    [drillSeries],
  )

  // Control-plane L7 proxy aggregates
  const proxySeries: AppMetric[] = cpData?.proxy?.series ?? []
  const uptimeChecks = cpData?.proxy?.uptime ?? []
  const proxySamples = cpData?.proxy?.samples ?? []
  const cpCurrent = cpData?.current
  const cpSeries = cpData?.series ?? []
  const cpApiSamples = cpData?.api_samples ?? []

  const appTotals = useMemo(() => {
    let req = 0
    let s5xx = 0
    let rps = 0
    let p95 = 0
    for (const a of proxySeries) {
      req += a.req_count
      s5xx += a.status_5xx
      rps = a.rps
      p95 = a.latency_p95_ms
    }
    const errRate = req > 0 ? (s5xx / req) * 100 : 0
    return { req, s5xx, rps, p95, errRate }
  }, [proxySeries])

  const uptimePct = useMemo(() => {
    if (uptimeChecks.length === 0) return null
    const okCount = uptimeChecks.filter((u) => u.ok).length
    return (okCount / uptimeChecks.length) * 100
  }, [uptimeChecks])

  const toggleExpandService = (key: string) => {
    setExpandedServices((prev) => ({ ...prev, [key]: !prev[key] }))
  }

  return (
    <div className="space-y-6">
      {/* Page Header */}
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <div className="flex items-center gap-2">
            <h1 className="text-xl font-semibold tracking-tight">{t('mon.title')}</h1>
            <Badge variant="success" className="font-mono text-[10px]">
              <StatusDot status="online" /> {t('mon.badge')}
            </Badge>
          </div>
          <p className="mt-1 text-xs text-muted-foreground">{t('mon.subtitle')}</p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {activeTab !== 'server' && (
            <div className="no-scrollbar inline-flex max-w-full overflow-x-auto rounded-lg border border-border bg-secondary/60 p-0.5">
              {RANGES.map((r) => (
                <button
                  key={r}
                  type="button"
                  onClick={() => setRange(r)}
                  className={`cursor-pointer rounded-md px-2.5 py-1 text-[11px] font-mono transition-colors ${
                    range === r ? 'bg-background text-foreground shadow-xs' : 'text-muted-foreground hover:text-foreground'
                  }`}
                >
                  {r}
                </button>
              ))}
            </div>
          )}

          <Button size="sm" variant="outline" onClick={() => loadAll(true)} disabled={refreshing}>
            <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin' : ''}`} />
            {lang === 'zh' ? '刷新' : 'Refresh'}
          </Button>
        </div>
      </div>

      {/* Main 3-Tier Tabs: Server Monitoring | Service Monitoring | Control Plane Monitoring */}
      <Tabs value={activeTab} onValueChange={handleTabChange}>
        <TabsList>
          <TabsTrigger value="server">
            <Server className="h-3.5 w-3.5" /> {t('mon.tabServer')} ({servers.length})
          </TabsTrigger>
          <TabsTrigger value="service">
            <Layers className="h-3.5 w-3.5" /> {t('mon.tabContainer')} ({services.length})
          </TabsTrigger>
          <TabsTrigger value="control-plane">
            <Gauge className="h-3.5 w-3.5" /> {t('mon.tabApp')}
          </TabsTrigger>
        </TabsList>

        {/* ===================== TAB 1: SERVER MONITORING LIST ===================== */}
        <TabsContent value="server" className="space-y-4">
          {/* Fleet Overview KPIs */}
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
            <Card>
              <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
                <CardTitle className="text-xs text-muted-foreground">
                  {lang === 'zh' ? '纳管服务器总数' : 'Monitored Servers'}
                </CardTitle>
                <Server className="h-4 w-4 text-sky-400" />
              </CardHeader>
              <CardContent>
                <div className="flex items-baseline gap-2 font-mono">
                  <span className="text-2xl font-semibold tabular-nums">{serverSummary?.online ?? 0}</span>
                  <span className="text-xs text-muted-foreground">/ {serverSummary?.total ?? servers.length} {t('common.online')}</span>
                </div>
                <div className="mt-1.5 font-mono text-[11px] text-muted-foreground">
                  {serverSummary?.containers_running ?? 0}/{serverSummary?.containers_total ?? 0} {t('nodes.containers')}
                </div>
              </CardContent>
            </Card>

            <Card>
              <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
                <CardTitle className="text-xs text-muted-foreground">
                  {lang === 'zh' ? '全局 CPU 水位' : 'Fleet CPU Usage'}
                </CardTitle>
                <Cpu className="h-4 w-4 text-sky-400" />
              </CardHeader>
              <CardContent className="space-y-2">
                <div className="flex items-baseline justify-between font-mono">
                  <span className="text-2xl font-semibold tabular-nums">{(serverSummary?.avg_cpu_pct ?? 0).toFixed(1)}%</span>
                  <span className="text-xs text-muted-foreground">{serverSummary?.total_cores ?? 0} {lang === 'zh' ? '核' : 'cores'}</span>
                </div>
                <MetricBar value={serverSummary?.avg_cpu_pct ?? 0} color="sky" />
              </CardContent>
            </Card>

            <Card>
              <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
                <CardTitle className="text-xs text-muted-foreground">
                  {lang === 'zh' ? '全局内存占用' : 'Fleet Memory'}
                </CardTitle>
                <Activity className="h-4 w-4 text-violet-400" />
              </CardHeader>
              <CardContent className="space-y-2">
                <div className="flex items-baseline justify-between font-mono">
                  <span className="text-2xl font-semibold tabular-nums">{(serverSummary?.avg_mem_pct ?? 0).toFixed(1)}%</span>
                  <span className="text-[11px] text-muted-foreground">
                    {formatBytes(serverSummary?.used_mem_bytes)} / {formatBytes(serverSummary?.total_mem_bytes)}
                  </span>
                </div>
                <MetricBar value={serverSummary?.avg_mem_pct ?? 0} color="violet" />
              </CardContent>
            </Card>

            <Card>
              <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
                <CardTitle className="text-xs text-muted-foreground">
                  {lang === 'zh' ? '磁盘与全局流量' : 'Disk & Fleet Traffic'}
                </CardTitle>
                <HardDrive className="h-4 w-4 text-amber-400" />
              </CardHeader>
              <CardContent className="space-y-1.5 font-mono text-xs tabular-nums">
                <div className="flex justify-between">
                  <span className="text-muted-foreground">{t('nodes.disk')}</span>
                  <span>{(serverSummary?.avg_disk_pct ?? 0).toFixed(1)}%</span>
                </div>
                <MetricBar value={serverSummary?.avg_disk_pct ?? 0} color="amber" />
                <div className="flex justify-between text-[11px] text-muted-foreground pt-0.5">
                  <span>↓ {formatRate(serverSummary?.total_net_rx_bps)}</span>
                  <span>↑ {formatRate(serverSummary?.total_net_tx_bps)}</span>
                </div>
                <div className="flex justify-between text-[10px] text-muted-foreground">
                  <span>
                    {lang === 'zh' ? '今日' : 'Today'}{' '}
                    {formatBytes((serverSummary?.today_rx_bytes ?? 0) + (serverSummary?.today_tx_bytes ?? 0))}
                  </span>
                  <span>
                    {lang === 'zh' ? '本周期' : 'Cycle'}{' '}
                    {formatBytes((serverSummary?.cycle_rx_bytes ?? 0) + (serverSummary?.cycle_tx_bytes ?? 0))}
                  </span>
                </div>
              </CardContent>
            </Card>
          </div>

          {/* Filter Toolbar */}
          <div className="flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
            <div className="flex flex-wrap items-center gap-2">
              <div className="relative w-full sm:w-64">
                <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
                <Input
                  className="h-8 pl-8 text-xs"
                  placeholder={lang === 'zh' ? '搜索集群-节点名或 IP...' : 'Search server or IP...'}
                  value={serverSearch}
                  onChange={(e) => setServerSearch(e.target.value)}
                />
              </div>

              {clusters.length > 1 && (
                <div className="w-44">
                  <Select value={serverClusterFilter} onValueChange={setServerClusterFilter}>
                    <SelectTrigger className="h-8 text-xs">
                      <SelectValue placeholder={lang === 'zh' ? '全部集群' : 'All clusters'} />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="__all__">{lang === 'zh' ? '全部集群' : 'All clusters'}</SelectItem>
                      {clusters.map((c) => (
                        <SelectItem key={c.id} value={c.id}>
                          {c.name}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
              )}

              <div className="inline-flex rounded-lg border border-border bg-secondary/50 p-0.5 text-[11px]">
                {(['all', 'online', 'offline'] as const).map((st) => (
                  <button
                    key={st}
                    type="button"
                    onClick={() => setServerStatusFilter(st)}
                    className={cn(
                      'cursor-pointer rounded-md px-2.5 py-1 transition-colors',
                      serverStatusFilter === st ? 'bg-background font-medium text-foreground shadow-xs' : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    {st === 'all' ? (lang === 'zh' ? '全部' : 'All') : st === 'online' ? t('common.online') : t('common.offline')}
                  </button>
                ))}
              </div>
            </div>

            {swarmClusterIds.length > 0 && (
              <Button size="sm" variant="outline" onClick={handleSyncAllSwarmAgents} disabled={syncingSwarmAgents}>
                {syncingSwarmAgents ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Network className="h-3.5 w-3.5" />}
                {lang === 'zh' ? '同步 Swarm 节点 Agent' : 'Sync Swarm Node Agents'}
              </Button>
            )}
          </div>

          {/* Server List Table */}
          <Card>
            <CardHeader className="pb-3">
              <CardTitle>{lang === 'zh' ? '服务器监控列表' : 'Server Fleet Overview'}</CardTitle>
              <CardDescription>
                {lang === 'zh'
                  ? '展示全部单机与 Swarm 集群各节点（按「集群名-节点名」标识）的实时资源概览，点击任意服务器进入完整监控详情页。'
                  : 'All standalone hosts and multi-node Swarm members (displayed as cluster-node). Click any server to open its full monitoring view.'}
              </CardDescription>
            </CardHeader>
            <CardContent>
              {filteredServers.length === 0 ? (
                <div className="py-12 text-center text-xs font-mono text-muted-foreground">
                  {lang === 'zh' ? '暂无匹配的服务器节点。' : 'No servers match the current filter.'}
                </div>
              ) : (
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{lang === 'zh' ? '服务器（集群名-节点名）' : 'Server'}</TableHead>
                      <TableHead>{lang === 'zh' ? '状态 / Agent' : 'Status / Agent'}</TableHead>
                      <TableHead className="w-32">CPU</TableHead>
                      <TableHead className="w-40">{lang === 'zh' ? '内存' : 'Memory'}</TableHead>
                      <TableHead className="w-32">{lang === 'zh' ? '磁盘' : 'Disk'}</TableHead>
                      <TableHead>{lang === 'zh' ? '网络延迟 (电/联/移/BGP)' : 'Latency (CT/CU/CM/BGP)'}</TableHead>
                      <TableHead className="text-right">{lang === 'zh' ? '带宽 / 流量' : 'Bandwidth / Traffic'}</TableHead>
                      <TableHead className="text-right">{lang === 'zh' ? '容器' : 'Containers'}</TableHead>
                      <TableHead className="text-right">{t('common.action')}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {filteredServers.map((srv) => {
                      const m = srv.live_metrics
                      const cores = srv.system_info?.cpu_cores || 0
                      const memTotal = m?.mem_total_bytes || srv.system_info?.mem_total_bytes || 0
                      return (
                        <TableRow
                          key={srv.id}
                          onClick={() => navigate(`/monitoring/servers/${encodeURIComponent(srv.id)}`)}
                          className="cursor-pointer transition-colors hover:bg-accent/50"
                        >
                          <TableCell>
                            <div className="flex items-center gap-2">
                              <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-md border border-border bg-secondary">
                                {srv.is_swarm_cluster ? (
                                  <Network className="h-3.5 w-3.5 text-violet-400" />
                                ) : (
                                  <Server className="h-3.5 w-3.5 text-sky-400" />
                                )}
                              </div>
                              <div className="min-w-0">
                                <div className="flex flex-wrap items-center gap-1.5">
                                  <span className="font-medium text-foreground">{srv.display_name}</span>
                                  {srv.is_swarm_cluster && (
                                    <Badge
                                      variant={srv.swarm_role === 'manager' ? 'info' : 'secondary'}
                                      className="text-[10px] px-1.5 py-0 capitalize"
                                    >
                                      {srv.swarm_leader && <Crown className="h-2.5 w-2.5" />}
                                      {srv.swarm_leader ? 'Leader' : srv.swarm_role || 'worker'}
                                    </Badge>
                                  )}
                                </div>
                                <div className="mt-0.5 font-mono text-[10px] text-muted-foreground">
                                  {srv.host_ip || '—'} · {cores ? `${cores}c` : '—'} / {formatBytes(memTotal)} · {srv.system_info?.arch || 'linux'}
                                </div>
                              </div>
                            </div>
                          </TableCell>

                          <TableCell>
                            <div className="flex flex-col items-start gap-1">
                              <Badge variant={srv.status === 'online' ? 'success' : 'destructive'} className="text-[10px]">
                                <StatusDot status={srv.status} /> {statusLabel(srv.status)}
                              </Badge>
                              <span
                                className={cn(
                                  'font-mono text-[10px]',
                                  srv.agent_status === 'online'
                                    ? 'text-emerald-500'
                                    : srv.agent_status === 'deploying'
                                      ? 'text-amber-500'
                                      : 'text-muted-foreground',
                                )}
                              >
                                {srv.agent_status === 'online'
                                  ? `Agent ${srv.agent_version ? 'v' + srv.agent_version : lang === 'zh' ? '在线' : 'online'}`
                                  : srv.agent_status === 'deploying'
                                    ? lang === 'zh'
                                      ? 'Agent 自动启动中...'
                                      : 'Agent starting...'
                                    : lang === 'zh'
                                      ? 'Agent 未在线'
                                      : 'Agent offline'}
                              </span>
                            </div>
                          </TableCell>

                          <TableCell className="font-mono tabular-nums">
                            {m ? (
                              <div className="space-y-1">
                                <div className="flex justify-between text-[11px]">
                                  <span className="text-sky-400">{m.cpu_pct.toFixed(1)}%</span>
                                  <span className="text-[10px] text-muted-foreground">L {m.load1.toFixed(2)}</span>
                                </div>
                                <MetricBar value={m.cpu_pct} color="sky" />
                              </div>
                            ) : (
                              <span className="text-[11px] text-muted-foreground">—</span>
                            )}
                          </TableCell>

                          <TableCell className="font-mono tabular-nums">
                            {m ? (
                              <div className="space-y-1">
                                <div className="flex justify-between text-[10px]">
                                  <span>{formatBytes(m.mem_used_bytes)}</span>
                                  <span className="text-violet-400">{m.mem_pct.toFixed(1)}%</span>
                                </div>
                                <MetricBar value={m.mem_pct} color="violet" />
                              </div>
                            ) : (
                              <span className="text-[11px] text-muted-foreground">—</span>
                            )}
                          </TableCell>

                          <TableCell className="font-mono tabular-nums">
                            {m ? (
                              <div className="space-y-1">
                                <div className="flex justify-between text-[10px]">
                                  <span>{formatBytes(m.disk_used_bytes)}</span>
                                  <span className="text-amber-400">{m.disk_pct.toFixed(1)}%</span>
                                </div>
                                <MetricBar value={m.disk_pct} color="amber" />
                              </div>
                            ) : (
                              <span className="text-[11px] text-muted-foreground">—</span>
                            )}
                          </TableCell>

                          <TableCell className="font-mono text-[10px] tabular-nums">
                            {m &&
                            ((m.latency_ct_ms ?? 0) !== 0 ||
                              (m.latency_cu_ms ?? 0) !== 0 ||
                              (m.latency_cm_ms ?? 0) !== 0 ||
                              (m.latency_bgp_ms ?? 0) !== 0) ? (
                              <div className="grid grid-cols-2 gap-x-2.5 gap-y-0.5 whitespace-nowrap">
                                {[
                                  {
                                    tag: lang === 'zh' ? '电' : 'CT',
                                    val: m.latency_ct_ms ?? 0,
                                    host: 'gd-ct-dualstack.ip.zstaticcdn.com',
                                  },
                                  {
                                    tag: lang === 'zh' ? '联' : 'CU',
                                    val: m.latency_cu_ms ?? 0,
                                    host: 'gd-cu-dualstack.ip.zstaticcdn.com',
                                  },
                                  {
                                    tag: lang === 'zh' ? '移' : 'CM',
                                    val: m.latency_cm_ms ?? 0,
                                    host: 'gd-cm-dualstack.ip.zstaticcdn.com',
                                  },
                                  {
                                    tag: 'BGP',
                                    val: m.latency_bgp_ms ?? 0,
                                    host: 'lf3-ips.zstaticcdn.com',
                                  },
                                ].map((item) => (
                                  <div key={item.tag} title={`${item.tag}: ${item.host}`} className="flex items-center gap-1">
                                    <span className="text-muted-foreground">{item.tag}</span>
                                    <span
                                      className={
                                        item.val < 0
                                          ? 'text-rose-400'
                                          : item.val === 0
                                            ? 'text-muted-foreground'
                                            : item.val < 80
                                              ? 'text-emerald-400'
                                              : item.val < 180
                                                ? 'text-amber-400'
                                                : 'text-rose-400'
                                      }
                                    >
                                      {item.val < 0
                                        ? lang === 'zh'
                                          ? '超时'
                                          : 'err'
                                        : item.val === 0
                                          ? '—'
                                          : `${item.val < 10 ? item.val.toFixed(1) : item.val.toFixed(0)}ms`}
                                    </span>
                                  </div>
                                ))}
                              </div>
                            ) : (
                              <span className="text-muted-foreground" title={formatLatency(0, lang)}>—</span>
                            )}
                          </TableCell>

                          <TableCell className="text-right font-mono text-[11px] tabular-nums text-muted-foreground">
                            {m ? (
                              <div className="space-y-0.5">
                                <div>
                                  <span className="text-emerald-400">↓ {formatRate(m.net_rx_bps)}</span>
                                </div>
                                <div>
                                  <span className="text-sky-400">↑ {formatRate(m.net_tx_bps)}</span>
                                </div>
                                {srv.traffic_summary && (
                                  <div className="text-[10px] text-muted-foreground/90">
                                    {srv.traffic_summary.quota_bytes > 0
                                      ? `${formatBytes(srv.traffic_summary.cycle_used_bytes, 1)} / ${formatBytes(srv.traffic_summary.quota_bytes, 0)} (${srv.traffic_summary.used_pct.toFixed(0)}%)`
                                      : `${lang === 'zh' ? '今' : 'Day'} ${formatBytes(srv.traffic_summary.today_rx_bytes + srv.traffic_summary.today_tx_bytes, 1)}`}
                                  </div>
                                )}
                              </div>
                            ) : (
                              '—'
                            )}
                          </TableCell>

                          <TableCell className="text-right font-mono text-xs tabular-nums">
                            <span className="text-foreground">{srv.running_containers}</span>
                            <span className="text-muted-foreground">/{srv.container_count}</span>
                          </TableCell>

                          <TableCell className="text-right">
                            <Button
                              size="sm"
                              variant="ghost"
                              className="h-7 px-2 text-xs text-sky-400"
                              onClick={(e) => {
                                e.stopPropagation()
                                navigate(`/monitoring/servers/${encodeURIComponent(srv.id)}`)
                              }}
                            >
                              {lang === 'zh' ? '监控详情' : 'Details'}
                              <ArrowRight className="h-3 w-3" />
                            </Button>
                          </TableCell>
                        </TableRow>
                      )
                    })}
                  </TableBody>
                </Table>
              )}
            </CardContent>
          </Card>
        </TabsContent>

        {/* ===================== TAB 2: SERVICE MONITORING (EXPANDABLE CONTAINERS) ===================== */}
        <TabsContent value="service" className="space-y-4">
          {/* Service Summary KPIs */}
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
            <Card>
              <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
                <CardTitle className="text-xs text-muted-foreground">{lang === 'zh' ? '监控服务数' : 'Monitored Services'}</CardTitle>
                <Layers className="h-4 w-4 text-emerald-400" />
              </CardHeader>
              <CardContent>
                <div className="flex items-baseline gap-2 font-mono">
                  <span className="text-2xl font-semibold tabular-nums">{serviceSummary?.services_running ?? 0}</span>
                  <span className="text-xs text-muted-foreground">/ {serviceSummary?.services_total ?? services.length} {t('common.running')}</span>
                </div>
              </CardContent>
            </Card>

            <Card>
              <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
                <CardTitle className="text-xs text-muted-foreground">{lang === 'zh' ? '容器实例数' : 'Container Instances'}</CardTitle>
                <Box className="h-4 w-4 text-sky-400" />
              </CardHeader>
              <CardContent>
                <div className="flex items-baseline gap-2 font-mono">
                  <span className="text-2xl font-semibold tabular-nums">{serviceSummary?.containers_running ?? 0}</span>
                  <span className="text-xs text-muted-foreground">/ {serviceSummary?.containers_total ?? 0} {t('common.running')}</span>
                </div>
              </CardContent>
            </Card>

            <Card>
              <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
                <CardTitle className="text-xs text-muted-foreground">{lang === 'zh' ? '服务总 CPU 占用' : 'Total Service CPU'}</CardTitle>
                <Cpu className="h-4 w-4 text-sky-400" />
              </CardHeader>
              <CardContent>
                <div className="text-2xl font-semibold font-mono tabular-nums text-sky-400">
                  {(serviceSummary?.total_cpu_pct ?? 0).toFixed(1)}%
                </div>
              </CardContent>
            </Card>

            <Card>
              <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
                <CardTitle className="text-xs text-muted-foreground">{lang === 'zh' ? '服务总内存与网络' : 'Memory & Network'}</CardTitle>
                <Activity className="h-4 w-4 text-violet-400" />
              </CardHeader>
              <CardContent>
                <div className="text-2xl font-semibold font-mono tabular-nums text-violet-400">
                  {formatBytes(serviceSummary?.total_mem_bytes)}
                </div>
                <div className="mt-0.5 font-mono text-[10px] text-muted-foreground">
                  ↓ {formatRate(serviceSummary?.total_net_rx_bps)} · ↑ {formatRate(serviceSummary?.total_net_tx_bps)}
                </div>
              </CardContent>
            </Card>
          </div>

          {/* Service Filter Bar */}
          <div className="flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
            <div className="flex flex-wrap items-center gap-2">
              <div className="relative w-full sm:w-64">
                <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
                <Input
                  className="h-8 pl-8 text-xs"
                  placeholder={lang === 'zh' ? '搜索服务名、项目、容器名或镜像...' : 'Search service, project, or container...'}
                  value={serviceSearch}
                  onChange={(e) => setServiceSearch(e.target.value)}
                />
              </div>

              {clusters.length > 1 && (
                <div className="w-44">
                  <Select value={serviceClusterFilter} onValueChange={setServiceClusterFilter}>
                    <SelectTrigger className="h-8 text-xs">
                      <SelectValue placeholder={lang === 'zh' ? '全部集群' : 'All clusters'} />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="__all__">{lang === 'zh' ? '全部集群' : 'All clusters'}</SelectItem>
                      {clusters.map((c) => (
                        <SelectItem key={c.id} value={c.id}>
                          {c.name}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
              )}

              <div className="inline-flex rounded-lg border border-border bg-secondary/50 p-0.5 text-[11px]">
                {(
                  [
                    ['all', lang === 'zh' ? '全部' : 'All'],
                    ['managed', lang === 'zh' ? '仅托管服务' : 'Managed'],
                    ['running', lang === 'zh' ? '仅运行中' : 'Running'],
                  ] as const
                ).map(([key, label]) => (
                  <button
                    key={key}
                    type="button"
                    onClick={() => setServiceFilterMode(key)}
                    className={cn(
                      'cursor-pointer rounded-md px-2.5 py-1 transition-colors',
                      serviceFilterMode === key ? 'bg-background font-medium text-foreground shadow-xs' : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    {label}
                  </button>
                ))}
              </div>
            </div>
          </div>

          {/* Expandable Services Table */}
          <Card>
            <CardHeader className="pb-3">
              <CardTitle>{lang === 'zh' ? '服务实时监控列表' : 'Services & Expandable Containers'}</CardTitle>
              <CardDescription>
                {lang === 'zh'
                  ? '按服务汇总 CPU、内存、网络与磁盘 I/O；点击服务行可展开查看其下每个容器副本的实时监控，并可下钻历史趋势图。'
                  : 'Aggregated per-service telemetry. Click any service row to expand its container instances and inspect individual or aggregated trends.'}
              </CardDescription>
            </CardHeader>
            <CardContent>
              {filteredServices.length === 0 ? (
                <div className="py-12 text-center text-xs font-mono text-muted-foreground">
                  {lang === 'zh' ? '暂无匹配的服务监控数据。' : 'No services found.'}
                </div>
              ) : (
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead className="w-8" />
                      <TableHead>{lang === 'zh' ? '服务 / 项目' : 'Service / Project'}</TableHead>
                      <TableHead>{lang === 'zh' ? '状态 / 实例' : 'Status / Instances'}</TableHead>
                      <TableHead className="text-right">{t('mon.colCpu')}</TableHead>
                      <TableHead className="w-44">{t('mon.colMem')}</TableHead>
                      <TableHead className="text-right">{t('mon.colNet')}</TableHead>
                      <TableHead className="text-right">{lang === 'zh' ? '磁盘 R/W' : 'Disk R/W'}</TableHead>
                      <TableHead className="text-right">{t('mon.colRestarts')}</TableHead>
                      <TableHead className="text-right">{t('common.action')}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {filteredServices.map((svc) => {
                      const isExpanded = !!expandedServices[svc.key]
                      const hasContainers = svc.containers && svc.containers.length > 0
                      const isSvcSelected = drillTarget?.kind === 'service' && drillTarget.serviceId === svc.service_id
                      return (
                        <React.Fragment key={svc.key}>
                          <TableRow
                            onClick={() => hasContainers && toggleExpandService(svc.key)}
                            className={cn(
                              hasContainers && 'cursor-pointer',
                              isExpanded && 'bg-accent/30',
                              isSvcSelected && 'bg-accent/55',
                            )}
                          >
                            <TableCell className="pr-0">
                              {hasContainers ? (
                                <button
                                  type="button"
                                  aria-label="Toggle containers"
                                  className="inline-flex h-6 w-6 items-center justify-center rounded hover:bg-accent"
                                >
                                  {isExpanded ? (
                                    <ChevronDown className="h-3.5 w-3.5 text-foreground" />
                                  ) : (
                                    <ChevronRight className="h-3.5 w-3.5 text-muted-foreground" />
                                  )}
                                </button>
                              ) : (
                                <span className="inline-block w-6" />
                              )}
                            </TableCell>
                            <TableCell>
                              <div className="flex flex-wrap items-center gap-1.5">
                                <span className="font-semibold text-foreground">{svc.service_name}</span>
                                <Badge variant={svc.managed ? 'info' : 'outline'} className="text-[10px] px-1.5 py-0">
                                  {svc.managed
                                    ? svc.service_type === 'database'
                                      ? 'DB'
                                      : svc.service_type
                                    : svc.service_type === 'system'
                                      ? lang === 'zh'
                                        ? '系统'
                                        : 'system'
                                      : lang === 'zh'
                                        ? '宿主机'
                                        : svc.service_type}
                                </Badge>
                                {svc.managed && svc.service_id && (
                                  <Link
                                    to={`/services/${svc.service_id}`}
                                    onClick={(e) => e.stopPropagation()}
                                    title={lang === 'zh' ? '进入服务详情' : 'Open service'}
                                    className="inline-flex items-center text-sky-400 hover:underline"
                                  >
                                    <ArrowUpRight className="h-3.5 w-3.5" />
                                  </Link>
                                )}
                              </div>
                              <div className="mt-0.5 font-mono text-[10px] text-muted-foreground truncate max-w-[260px]">
                                {svc.project_name ? `${svc.project_name} · ` : ''}
                                {svc.node_name || '—'}
                                {svc.image ? ` · ${svc.image}` : ''}
                              </div>
                            </TableCell>
                            <TableCell>
                              <div className="flex flex-wrap items-center gap-1.5">
                                <Badge
                                  variant={
                                    svc.status === 'running'
                                      ? 'success'
                                      : svc.status === 'partial'
                                        ? 'warning'
                                        : svc.status === 'error'
                                          ? 'destructive'
                                          : 'secondary'
                                  }
                                  className="text-[10px]"
                                >
                                  <StatusDot status={svc.status === 'partial' ? 'warning' : svc.status} />
                                  {statusLabel(svc.status)}
                                </Badge>
                                <span className="font-mono text-[11px] text-muted-foreground">
                                  {svc.running_containers}/{svc.total_containers} {t('nodes.containers')}
                                </span>
                              </div>
                            </TableCell>
                            <TableCell className="text-right font-mono tabular-nums text-sky-400">
                              {svc.cpu_pct.toFixed(1)}%
                            </TableCell>
                            <TableCell className="font-mono tabular-nums">
                              <div className="space-y-1">
                                <div className="flex justify-between text-[10px]">
                                  <span>{formatBytes(svc.mem_bytes)}</span>
                                  <span className="text-muted-foreground">
                                    {svc.mem_limit_bytes > 0 ? `${svc.mem_pct.toFixed(1)}%` : '—'}
                                  </span>
                                </div>
                                <MetricBar value={svc.mem_pct} color="violet" />
                              </div>
                            </TableCell>
                            <TableCell className="text-right font-mono text-[11px] tabular-nums text-muted-foreground">
                              ↓ {formatRate(svc.net_rx_bps)} / ↑ {formatRate(svc.net_tx_bps)}
                            </TableCell>
                            <TableCell className="text-right font-mono text-[11px] tabular-nums text-muted-foreground">
                              {formatRate(svc.block_read_bps)} / {formatRate(svc.block_write_bps)}
                            </TableCell>
                            <TableCell className="text-right font-mono tabular-nums">
                              <span className={svc.restart_count > 0 ? 'text-amber-400' : 'text-muted-foreground'}>
                                {svc.restart_count}
                              </span>
                            </TableCell>
                            <TableCell className="text-right" onClick={(e) => e.stopPropagation()}>
                              <div className="flex items-center justify-end gap-1">
                                {svc.service_id ? (
                                  <Button
                                    size="sm"
                                    variant={isSvcSelected ? 'secondary' : 'ghost'}
                                    className="h-7 px-2 text-[11px]"
                                    onClick={() =>
                                      setDrillTarget({
                                        kind: 'service',
                                        serviceId: svc.service_id!,
                                        title: svc.service_name,
                                        subtitle: lang === 'zh' ? '服务所有运行副本聚合趋势' : 'Aggregated service replicas trend',
                                      })
                                    }
                                  >
                                    <Activity className="h-3 w-3 text-sky-400" />
                                    {lang === 'zh' ? '趋势' : 'Trend'}
                                  </Button>
                                ) : hasContainers ? (
                                  <Button
                                    size="sm"
                                    variant="ghost"
                                    className="h-7 px-2 text-[11px]"
                                    onClick={() =>
                                      setDrillTarget({
                                        kind: 'container',
                                        containerId: svc.containers[0].container_id,
                                        title: svc.containers[0].container_name || svc.service_name,
                                        subtitle: svc.containers[0].container_id.slice(0, 12),
                                      })
                                    }
                                  >
                                    <Activity className="h-3 w-3 text-sky-400" />
                                    {lang === 'zh' ? '趋势' : 'Trend'}
                                  </Button>
                                ) : null}
                              </div>
                            </TableCell>
                          </TableRow>

                          {/* Expanded Container Rows for this Service */}
                          {isExpanded &&
                            svc.containers.map((c) => {
                              const isCtnSelected =
                                drillTarget?.kind === 'container' && drillTarget.containerId === c.container_id
                              return (
                                <TableRow
                                  key={c.container_id}
                                  onClick={() =>
                                    setDrillTarget({
                                      kind: 'container',
                                      containerId: c.container_id,
                                      title: c.container_name || c.container_id.slice(0, 12),
                                      subtitle: `${svc.service_name} · ${c.server_name} · ${c.container_id.slice(0, 12)}`,
                                    })
                                  }
                                  className={cn(
                                    'cursor-pointer bg-secondary/25 font-mono text-[11px] hover:bg-accent/50',
                                    isCtnSelected && 'bg-accent/70',
                                  )}
                                >
                                  <TableCell className="pr-0 text-right text-muted-foreground">└</TableCell>
                                  <TableCell>
                                    <div className="flex items-center gap-1.5">
                                      <Box className="h-3 w-3 shrink-0 text-muted-foreground" />
                                      <span className="font-medium text-foreground truncate max-w-[240px]">
                                        {c.container_name || c.container_id.slice(0, 12)}
                                      </span>
                                    </div>
                                    <div className="mt-0.5 flex flex-wrap items-center gap-2 text-[10px] text-muted-foreground">
                                      <span>{c.container_id.slice(0, 12)}</span>
                                      <Link
                                        to={`/monitoring/servers/${encodeURIComponent(c.server_id)}`}
                                        onClick={(e) => e.stopPropagation()}
                                        className="inline-flex items-center gap-0.5 text-sky-400 hover:underline"
                                      >
                                        <Server className="h-2.5 w-2.5" />
                                        {c.server_name}
                                      </Link>
                                      {c.image && <span className="truncate max-w-[180px]">{c.image}</span>}
                                    </div>
                                  </TableCell>
                                  <TableCell>
                                    <Badge variant={c.status === 'running' ? 'success' : 'secondary'} className="text-[10px]">
                                      <StatusDot status={c.status} /> {statusLabel(c.status)}
                                    </Badge>
                                    {c.health && (
                                      <span className="ml-1.5 text-[10px] text-muted-foreground">({c.health})</span>
                                    )}
                                  </TableCell>
                                  <TableCell className="text-right tabular-nums text-sky-400">{c.cpu_pct.toFixed(1)}%</TableCell>
                                  <TableCell className="tabular-nums">
                                    <div className="space-y-1">
                                      <div className="flex justify-between text-[10px]">
                                        <span>{formatBytes(c.mem_bytes)}</span>
                                        <span className="text-muted-foreground">{c.mem_pct.toFixed(1)}%</span>
                                      </div>
                                      <MetricBar value={c.mem_pct} color="violet" />
                                    </div>
                                  </TableCell>
                                  <TableCell className="text-right tabular-nums text-muted-foreground">
                                    ↓ {formatRate(c.net_rx_bps)} / ↑ {formatRate(c.net_tx_bps)}
                                  </TableCell>
                                  <TableCell className="text-right tabular-nums text-muted-foreground">
                                    {formatRate(c.block_read_bps)} / {formatRate(c.block_write_bps)}
                                  </TableCell>
                                  <TableCell className="text-right tabular-nums">
                                    <span className={c.restart_count > 0 ? 'text-amber-400' : 'text-muted-foreground'}>
                                      {c.restart_count}
                                    </span>
                                  </TableCell>
                                  <TableCell className="text-right text-[10px] text-muted-foreground">
                                    PIDs {c.pids}
                                  </TableCell>
                                </TableRow>
                              )
                            })}
                        </React.Fragment>
                      )
                    })}
                  </TableBody>
                </Table>
              )}
            </CardContent>
          </Card>

          {/* Selected Service or Container Resource Timeline */}
          {drillTarget && (
            <Card>
              <CardHeader className="flex flex-row items-start justify-between gap-2">
                <div>
                  <CardTitle className="flex items-center gap-2">
                    <Activity className="h-4 w-4 text-sky-400" />
                    {drillTarget.kind === 'service'
                      ? lang === 'zh'
                        ? `服务监控趋势：${drillTarget.title}`
                        : `Service Trend: ${drillTarget.title}`
                      : lang === 'zh'
                        ? `容器监控趋势：${drillTarget.title}`
                        : `Container Trend: ${drillTarget.title}`}
                  </CardTitle>
                  <CardDescription className="font-mono mt-0.5">{drillTarget.subtitle}</CardDescription>
                </div>
                <Button size="icon" variant="ghost" className="h-7 w-7" onClick={() => setDrillTarget(null)}>
                  <X className="h-4 w-4" />
                </Button>
              </CardHeader>
              <CardContent className="grid grid-cols-1 gap-4 lg:grid-cols-2">
                <div>
                  <div className="mb-1.5 text-xs font-medium text-muted-foreground">CPU %</div>
                  <TelemetryAreaChart
                    data={drillChartData}
                    yUnit="%"
                    series={[{ key: 'cpu_pct', label: 'CPU %', color: '#38bdf8', unit: '%' }]}
                  />
                </div>
                <div>
                  <div className="mb-1.5 text-xs font-medium text-muted-foreground">
                    {lang === 'zh' ? '内存使用 (MB)' : 'Memory Usage (MB)'}
                  </div>
                  <TelemetryAreaChart
                    data={drillChartData}
                    yUnit=" MB"
                    series={[{ key: 'mem_mb', label: lang === 'zh' ? '内存 (MB)' : 'Memory (MB)', color: '#a78bfa', unit: ' MB' }]}
                  />
                </div>
                <div>
                  <div className="mb-1.5 text-xs font-medium text-muted-foreground">
                    {lang === 'zh' ? '网络吞吐 (Rx / Tx)' : 'Network (Rx / Tx)'}
                  </div>
                  <TelemetryAreaChart
                    data={drillChartData}
                    valueFormatter={(v) => formatRate(v)}
                    series={[
                      { key: 'net_rx_bps', label: lang === 'zh' ? '入站 Rx' : 'Inbound Rx', color: '#10b981' },
                      { key: 'net_tx_bps', label: lang === 'zh' ? '出站 Tx' : 'Outbound Tx', color: '#38bdf8' },
                    ]}
                  />
                </div>
                <div>
                  <div className="mb-1.5 text-xs font-medium text-muted-foreground">
                    {lang === 'zh' ? '磁盘块 I/O (Read / Write)' : 'Disk Block I/O'}
                  </div>
                  <TelemetryAreaChart
                    data={drillChartData}
                    valueFormatter={(v) => formatRate(v)}
                    series={[
                      { key: 'block_read_bps', label: lang === 'zh' ? '磁盘读' : 'Read', color: '#f59e0b' },
                      { key: 'block_write_bps', label: lang === 'zh' ? '磁盘写' : 'Write', color: '#ec4899' },
                    ]}
                  />
                </div>
              </CardContent>
            </Card>
          )}
        </TabsContent>

        {/* ===================== TAB 3: CONTROL PLANE MONITORING ===================== */}
        <TabsContent value="control-plane" className="space-y-6">
          {/* Part A: tinyPass Self-Performance Monitoring */}
          <div className="space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-border/70 bg-card/60 px-4 py-3">
              <div className="flex flex-wrap items-center gap-2 text-xs">
                <Gauge className="h-4 w-4 text-sky-400" />
                <span className="font-semibold">
                  {lang === 'zh' ? 'tinyPass 控制面运行时性能' : 'tinyPass Control Plane Runtime'}
                </span>
                {cpData?.info && (
                  <>
                    <Badge variant="outline" className="font-mono text-[10px]">
                      v{cpData.info.version}
                    </Badge>
                    <Badge variant="outline" className="font-mono text-[10px]">
                      {cpData.info.go_version}
                    </Badge>
                    <Badge variant="outline" className="font-mono text-[10px]">
                      <Database className="h-2.5 w-2.5" /> {cpData.info.db_dialect}
                      {cpData.info.db_size_bytes > 0 ? ` · ${formatBytes(cpData.info.db_size_bytes)}` : ''}
                    </Badge>
                  </>
                )}
              </div>
              <div className="flex flex-wrap items-center gap-x-4 gap-y-1 font-mono text-[11px] text-muted-foreground">
                {cpData?.info && (
                  <>
                    <span>PID {cpData.info.pid}</span>
                    <span>
                      {t('nodes.uptime')} {formatUptime(cpCurrent?.uptime_sec ?? cpData.info.uptime_sec, lang)}
                    </span>
                  </>
                )}
                <span>
                  {lang === 'zh' ? '已连 Agent' : 'Agents'}: {cpCurrent?.cluster_agents_online ?? 0}
                  {(cpCurrent?.swarm_members_online ?? 0) > 0 && ` + ${cpCurrent?.swarm_members_online} Swarm`}
                </span>
                <span>SSE: {cpCurrent?.sse_subscribers ?? 0}</span>
              </div>
            </div>

            {/* 4 Control Plane KPIs */}
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
              <Card>
                <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
                  <CardTitle className="text-xs text-muted-foreground">
                    {lang === 'zh' ? '控制面 CPU 与协程' : 'Process CPU & Goroutines'}
                  </CardTitle>
                  <Cpu className="h-4 w-4 text-sky-400" />
                </CardHeader>
                <CardContent className="space-y-1.5 font-mono tabular-nums">
                  <div className="flex items-baseline justify-between">
                    <span className="text-2xl font-semibold text-sky-400">
                      {(cpCurrent?.process_cpu_pct ?? 0).toFixed(2)}%
                    </span>
                    <span className="text-xs text-muted-foreground">
                      {cpCurrent?.goroutines ?? 0} {lang === 'zh' ? '协程' : 'goroutines'}
                    </span>
                  </div>
                  <div className="flex justify-between text-[10px] text-muted-foreground">
                    <span>GC CPU {(cpCurrent?.gc_cpu_pct ?? 0).toFixed(2)}%</span>
                    <span>
                      {cpCurrent?.open_fds ? `FD ${cpCurrent.open_fds}` : `${cpData?.info?.num_cpu ?? '—'} CPU`}
                    </span>
                  </div>
                </CardContent>
              </Card>

              <Card>
                <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
                  <CardTitle className="text-xs text-muted-foreground">
                    {lang === 'zh' ? '控制面内存与 GC' : 'Process Memory & GC'}
                  </CardTitle>
                  <Activity className="h-4 w-4 text-violet-400" />
                </CardHeader>
                <CardContent className="space-y-1.5 font-mono tabular-nums">
                  <div className="flex items-baseline justify-between">
                    <span className="text-2xl font-semibold text-violet-400">
                      {(cpCurrent?.process_rss_mb || cpCurrent?.sys_mem_mb || 0).toFixed(1)}
                      <span className="ml-1 text-xs font-normal text-muted-foreground">MB</span>
                    </span>
                    <span className="text-xs text-muted-foreground">
                      Heap {(cpCurrent?.heap_alloc_mb ?? 0).toFixed(1)} MB
                    </span>
                  </div>
                  <div className="flex justify-between text-[10px] text-muted-foreground">
                    <span>GC #{cpCurrent?.gc_num ?? 0}</span>
                    <span>
                      {lang === 'zh' ? '最近停顿' : 'Pause'} {(cpCurrent?.gc_pause_ms ?? 0).toFixed(2)} ms
                    </span>
                  </div>
                </CardContent>
              </Card>

              <Card>
                <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
                  <CardTitle className="text-xs text-muted-foreground">
                    {lang === 'zh' ? '控制面 API 吞吐与延迟' : 'Control Plane API'}
                  </CardTitle>
                  <Gauge className="h-4 w-4 text-emerald-400" />
                </CardHeader>
                <CardContent className="space-y-1.5 font-mono tabular-nums">
                  <div className="flex items-baseline justify-between">
                    <span className="text-2xl font-semibold">
                      {(cpCurrent?.api_rps ?? 0).toFixed(1)}
                      <span className="ml-1 text-xs font-normal text-muted-foreground">req/s</span>
                    </span>
                    <span className="text-xs text-emerald-400">
                      P95 {(cpCurrent?.api_latency_p95_ms ?? 0).toFixed(1)} ms
                    </span>
                  </div>
                  <div className="flex justify-between text-[10px] text-muted-foreground">
                    <span>
                      {lang === 'zh' ? '处理中' : 'Inflight'} {cpCurrent?.api_inflight ?? 0}
                    </span>
                    <span className={(cpCurrent?.api_err_rate_pct ?? 0) > 1 ? 'text-rose-400' : ''}>
                      5xx {(cpCurrent?.api_err_rate_pct ?? 0).toFixed(1)}%
                    </span>
                  </div>
                </CardContent>
              </Card>

              <Card>
                <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
                  <CardTitle className="text-xs text-muted-foreground">
                    {lang === 'zh' ? '数据库延迟与连接池' : 'Database Health & Pool'}
                  </CardTitle>
                  <Database className="h-4 w-4 text-amber-400" />
                </CardHeader>
                <CardContent className="space-y-1.5 font-mono tabular-nums">
                  <div className="flex items-baseline justify-between">
                    <span className="text-2xl font-semibold text-amber-400">
                      {cpCurrent && cpCurrent.db_ping_ms >= 0 ? `${cpCurrent.db_ping_ms.toFixed(2)}` : '—'}
                      <span className="ml-1 text-xs font-normal text-muted-foreground">ms</span>
                    </span>
                    <span className="text-xs text-muted-foreground">
                      {cpCurrent?.db_in_use ?? 0}/{cpCurrent?.db_open_conns ?? 0} {lang === 'zh' ? '连接' : 'conns'}
                    </span>
                  </div>
                  <div className="flex justify-between text-[10px] text-muted-foreground">
                    <span>Idle {cpCurrent?.db_idle ?? 0} · Wait {cpCurrent?.db_wait_count ?? 0}</span>
                    <span>
                      {cpCurrent?.db_size_bytes ? formatBytes(cpCurrent.db_size_bytes) : cpData?.info?.db_dialect || '—'}
                    </span>
                  </div>
                </CardContent>
              </Card>
            </div>

            {/* 4 Control Plane Performance Charts */}
            <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
              <Card>
                <CardHeader>
                  <CardTitle>{lang === 'zh' ? 'tinyPass 控制面内存趋势 (MB)' : 'Control Plane Memory (MB)'}</CardTitle>
                  <CardDescription>
                    {lang === 'zh' ? '进程常驻内存 RSS 与 Go Heap 分配/占用趋势' : 'Process RSS and Go Heap allocation/in-use memory'}
                  </CardDescription>
                </CardHeader>
                <CardContent>
                  <TelemetryAreaChart
                    data={cpSeries}
                    yUnit=" MB"
                    series={[
                      { key: 'process_rss_mb', label: 'Process RSS', color: '#38bdf8', unit: ' MB' },
                      { key: 'heap_alloc_mb', label: 'Heap Alloc', color: '#a78bfa', unit: ' MB' },
                      { key: 'heap_inuse_mb', label: 'Heap Inuse', color: '#10b981', unit: ' MB' },
                      { key: 'sys_mem_mb', label: 'Go Sys', color: '#f59e0b', unit: ' MB' },
                    ]}
                  />
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle>{lang === 'zh' ? 'tinyPass 进程 CPU 与 GC 耗时' : 'Process CPU & GC Overhead'}</CardTitle>
                  <CardDescription>
                    {lang === 'zh' ? '控制面自身进程 CPU 占用率与 Go 垃圾回收 CPU 占比' : 'Control-plane process CPU utilization and GC fraction'}
                  </CardDescription>
                </CardHeader>
                <CardContent>
                  <TelemetryAreaChart
                    data={cpSeries}
                    yUnit="%"
                    series={[
                      { key: 'process_cpu_pct', label: lang === 'zh' ? '进程 CPU %' : 'Process CPU %', color: '#38bdf8', unit: '%' },
                      { key: 'gc_cpu_pct', label: 'GC CPU %', color: '#f43f5e', unit: '%' },
                    ]}
                  />
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle>{lang === 'zh' ? '控制面 API 响应延迟 (P50 / P95 / P99)' : 'Control Plane API Latency'}</CardTitle>
                  <CardDescription>
                    {lang === 'zh' ? 'tinyPass 自身 REST API 与 MCP 接口响应耗时（毫秒）' : 'tinyPass REST API & MCP response latency (ms)'}
                  </CardDescription>
                </CardHeader>
                <CardContent>
                  <TelemetryAreaChart
                    data={cpSeries}
                    yUnit="ms"
                    series={[
                      { key: 'api_latency_p50_ms', label: 'P50', color: '#10b981', unit: 'ms' },
                      { key: 'api_latency_p95_ms', label: 'P95', color: '#f59e0b', unit: 'ms' },
                      { key: 'api_latency_p99_ms', label: 'P99', color: '#f43f5e', unit: 'ms' },
                      { key: 'db_ping_ms', label: 'DB Ping', color: '#38bdf8', unit: 'ms' },
                    ]}
                  />
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle>{lang === 'zh' ? 'Go 协程、Agent 连接与数据库池' : 'Goroutines, Agents & DB Pool'}</CardTitle>
                  <CardDescription>
                    {lang === 'zh' ? '控制面并发协程数、在线 WSS Agent 数、SSE 推送连接与数据库连接数' : 'Runtime goroutines, connected WSS agents, SSE subscribers & DB connections'}
                  </CardDescription>
                </CardHeader>
                <CardContent>
                  <TelemetryAreaChart
                    data={cpSeries}
                    series={[
                      { key: 'goroutines', label: lang === 'zh' ? 'Go 协程' : 'Goroutines', color: '#a78bfa' },
                      { key: 'ws_agents_total', label: lang === 'zh' ? '在线 Agent' : 'WSS Agents', color: '#10b981' },
                      { key: 'db_open_conns', label: lang === 'zh' ? 'DB 连接' : 'DB Conns', color: '#f59e0b' },
                      { key: 'sse_subscribers', label: lang === 'zh' ? 'SSE 订阅' : 'SSE Streams', color: '#38bdf8' },
                    ]}
                  />
                </CardContent>
              </Card>
            </div>

            {/* Control Plane Slow & Error API Samples */}
            <Card>
              <CardHeader>
                <CardTitle>{lang === 'zh' ? '控制面慢 API 与 5xx 异常采样' : 'Control Plane Slow & 5xx API Requests'}</CardTitle>
                <CardDescription>
                  {lang === 'zh'
                    ? '自动捕获 tinyPass 面板自身耗时 >= 300ms 或返回 5xx 的接口请求，便于排查性能瓶颈。'
                    : 'Automatically captures tinyPass control-plane API calls taking >= 300ms or returning HTTP 5xx.'}
                </CardDescription>
              </CardHeader>
              <CardContent>
                {cpApiSamples.length === 0 ? (
                  <div className="py-8 text-center text-xs font-mono text-muted-foreground">
                    {lang === 'zh' ? '控制面 API 响应迅速，暂未捕获慢请求或 5xx 异常。' : 'All control-plane API requests are healthy and fast.'}
                  </div>
                ) : (
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>{t('common.time')}</TableHead>
                        <TableHead>{t('mon.colReq')}</TableHead>
                        <TableHead>{t('common.status')}</TableHead>
                        <TableHead className="text-right">{t('mon.colLatency')}</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {cpApiSamples.slice(0, 15).map((s, idx) => (
                        <TableRow key={idx} className="font-mono">
                          <TableCell className="text-muted-foreground">{formatRelativeTime(s.ts_sec, lang)}</TableCell>
                          <TableCell>
                            <span className="mr-1.5 text-sky-400">{s.method}</span>
                            {s.path}
                          </TableCell>
                          <TableCell>
                            <Badge variant={s.status >= 500 ? 'destructive' : 'warning'}>{s.status}</Badge>
                          </TableCell>
                          <TableCell className="text-right tabular-nums">{s.latency_ms.toFixed(1)} ms</TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                )}
              </CardContent>
            </Card>
          </div>

          {/* Part B: Built-in Go Reverse Proxy L7 Gateway Telemetry */}
          <div className="space-y-4 border-t border-border/70 pt-6">
            <div className="flex items-center gap-2 text-sm font-semibold">
              <Globe className="h-4 w-4 text-emerald-400" />
              <span>{lang === 'zh' ? '内置反向代理网关监控 (L7 & SLA)' : 'Built-in Go Reverse Proxy (L7 & SLA)'}</span>
              <Badge variant="outline" className="font-mono text-[10px]">
                {(cpData?.proxy?.domains ?? []).length} {lang === 'zh' ? '个域名' : 'domains'}
              </Badge>
            </div>

            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
              <Card>
                <CardHeader className="pb-2">
                  <CardTitle className="text-xs text-muted-foreground">{t('mon.appThroughput')}</CardTitle>
                </CardHeader>
                <CardContent>
                  <div className="text-2xl font-semibold font-mono tabular-nums">
                    {appTotals.rps.toFixed(1)} <span className="text-xs text-muted-foreground">req/s</span>
                  </div>
                  <div className="mt-1 font-mono text-[11px] text-muted-foreground">
                    {t('mon.appTotalReqs')}
                    {appTotals.req}
                  </div>
                </CardContent>
              </Card>

              <Card>
                <CardHeader className="pb-2">
                  <CardTitle className="text-xs text-muted-foreground">{t('mon.appP95')}</CardTitle>
                </CardHeader>
                <CardContent>
                  <div className="text-2xl font-semibold font-mono tabular-nums">
                    {appTotals.p95.toFixed(1)} <span className="text-xs text-muted-foreground">ms</span>
                  </div>
                  <div className="mt-1 font-mono text-[11px] text-muted-foreground">{t('mon.appP95Hint')}</div>
                </CardContent>
              </Card>

              <Card>
                <CardHeader className="pb-2">
                  <CardTitle className="text-xs text-muted-foreground">{t('mon.app5xx')}</CardTitle>
                </CardHeader>
                <CardContent>
                  <div
                    className={`text-2xl font-semibold font-mono tabular-nums ${
                      appTotals.errRate > 1 ? 'text-rose-400' : 'text-emerald-400'
                    }`}
                  >
                    {appTotals.errRate.toFixed(2)}%
                  </div>
                  <div className="mt-1 font-mono text-[11px] text-muted-foreground">
                    {appTotals.s5xx} {t('mon.app5xxCount')}
                  </div>
                </CardContent>
              </Card>

              <Card>
                <CardHeader className="pb-2">
                  <CardTitle className="text-xs text-muted-foreground">{t('mon.appUptime')}</CardTitle>
                </CardHeader>
                <CardContent>
                  <div className="text-2xl font-semibold font-mono tabular-nums text-emerald-400">
                    {uptimePct !== null ? `${uptimePct.toFixed(2)}%` : '—'}
                  </div>
                  <div className="mt-2 flex h-3 items-center gap-0.5">
                    {uptimeChecks
                      .slice(0, 32)
                      .reverse()
                      .map((u, i) => (
                        <div
                          key={i}
                          title={`${u.host || ''} · ${u.ok ? 'UP' : 'DOWN'} (${u.latency_ms}ms)`}
                          className={`h-full flex-1 rounded-[2px] ${u.ok ? 'bg-emerald-500/80' : 'bg-rose-500'}`}
                        />
                      ))}
                    {uptimeChecks.length === 0 && (
                      <span className="text-[11px] text-muted-foreground">{t('mon.appNoUptime')}</span>
                    )}
                  </div>
                </CardContent>
              </Card>
            </div>

            <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
              <Card>
                <CardHeader>
                  <CardTitle>{t('mon.appStatusChart')}</CardTitle>
                  <CardDescription>{t('mon.appStatusDesc')}</CardDescription>
                </CardHeader>
                <CardContent>
                  <StatusStackedChart data={proxySeries} height={220} />
                </CardContent>
              </Card>

              <Card>
                <CardHeader>
                  <CardTitle>{t('mon.appLatencyChart')}</CardTitle>
                  <CardDescription>{t('mon.appLatencyDesc')}</CardDescription>
                </CardHeader>
                <CardContent>
                  <TelemetryAreaChart
                    data={proxySeries}
                    height={220}
                    yUnit="ms"
                    series={[
                      { key: 'latency_p50_ms', label: 'P50', color: '#10b981', unit: 'ms' },
                      { key: 'latency_p95_ms', label: 'P95', color: '#f59e0b', unit: 'ms' },
                      { key: 'latency_p99_ms', label: 'P99', color: '#f43f5e', unit: 'ms' },
                    ]}
                  />
                </CardContent>
              </Card>
            </div>

            <Card>
              <CardHeader>
                <CardTitle>{t('mon.appInspector')}</CardTitle>
                <CardDescription>{t('mon.appInspectorDesc')}</CardDescription>
              </CardHeader>
              <CardContent>
                {proxySamples.length === 0 ? (
                  <div className="py-10 text-center text-xs font-mono text-muted-foreground">{t('svc.noSamples')}</div>
                ) : (
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>{t('common.time')}</TableHead>
                        <TableHead>{t('mon.colHost')}</TableHead>
                        <TableHead>{t('mon.colReq')}</TableHead>
                        <TableHead>{t('common.status')}</TableHead>
                        <TableHead className="text-right">{t('mon.colLatency')}</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {proxySamples.slice(0, 20).map((s, idx) => (
                        <TableRow key={idx} className="font-mono">
                          <TableCell className="text-muted-foreground">{formatRelativeTime(s.ts_sec, lang)}</TableCell>
                          <TableCell>{s.host}</TableCell>
                          <TableCell>
                            <span className="mr-1.5 text-sky-400">{s.method}</span>
                            {s.path}
                          </TableCell>
                          <TableCell>
                            <Badge variant={s.status >= 500 ? 'destructive' : 'warning'}>{s.status}</Badge>
                          </TableCell>
                          <TableCell className="text-right tabular-nums">{s.latency_ms.toFixed(1)} ms</TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                )}
              </CardContent>
            </Card>
          </div>
        </TabsContent>
      </Tabs>
    </div>
  )
}
