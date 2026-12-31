import React, { useEffect, useMemo, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { toast } from 'sonner'
import {
  Activity,
  ArrowDown,
  ArrowLeft,
  ArrowUp,
  ArrowUpDown,
  Box,
  Cpu,
  Crown,
  Gauge,
  Globe,
  HardDrive,
  Loader2,
  Network,
  Radio,
  RefreshCw,
  Server,
  SlidersHorizontal,
  TriangleAlert,
} from 'lucide-react'
import {
  api,
  type ContainerMetric,
  type HostMetric,
  type HostTrafficOverview,
  type LatencyLineStat,
  type LatencyTargetMeta,
  type ServerMonitorItem,
} from '@/lib/api'
import {
  cn,
  formatBitsRate,
  formatBytes,
  formatLatency,
  formatPPS,
  formatRate,
  formatRelativeTime,
  formatUptime,
} from '@/lib/utils'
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
  Label,
  MetricBar,
  StatusDot,
} from '@/components/ui/primitives'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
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
} from '@/components/ui/overlays'
import { TelemetryAreaChart, TrafficVolumeChart } from '@/components/Charts'

const RANGES = ['15m', '1h', '6h', '24h', '7d', '30d'] as const

const FALLBACK_LATENCY_TARGETS: LatencyTargetMeta[] = [
  { key: 'ct', label_zh: '电信', label_en: 'Telecom (CT)', host: 'gd-ct-dualstack.ip.zstaticcdn.com', color: '#38bdf8' },
  { key: 'cu', label_zh: '联通', label_en: 'Unicom (CU)', host: 'gd-cu-dualstack.ip.zstaticcdn.com', color: '#f59e0b' },
  { key: 'cm', label_zh: '移动', label_en: 'Mobile (CM)', host: 'gd-cm-dualstack.ip.zstaticcdn.com', color: '#10b981' },
  { key: 'bgp', label_zh: 'BGP', label_en: 'BGP', host: 'lf3-ips.zstaticcdn.com', color: '#a78bfa' },
]

function latencyBadgeTone(ms: number | undefined): { variant: 'success' | 'warning' | 'destructive' | 'secondary'; textClass: string } {
  if (!ms || ms === 0) return { variant: 'secondary', textClass: 'text-muted-foreground' }
  if (ms < 0) return { variant: 'destructive', textClass: 'text-rose-400' }
  if (ms < 80) return { variant: 'success', textClass: 'text-emerald-400' }
  if (ms < 180) return { variant: 'warning', textClass: 'text-amber-400' }
  return { variant: 'destructive', textClass: 'text-rose-400' }
}

function getLineValue(pt: HostMetric | undefined, key: string): number {
  if (!pt) return 0
  switch (key) {
    case 'ct':
      return pt.latency_ct_ms ?? 0
    case 'cu':
      return pt.latency_cu_ms ?? 0
    case 'cm':
      return pt.latency_cm_ms ?? 0
    case 'bgp':
      return pt.latency_bgp_ms ?? 0
    default:
      return 0
  }
}

function getLineLoss(pt: HostMetric | undefined, key: string): number {
  if (!pt) return 0
  switch (key) {
    case 'ct':
      return pt.latency_ct_loss ?? 0
    case 'cu':
      return pt.latency_cu_loss ?? 0
    case 'cm':
      return pt.latency_cm_loss ?? 0
    case 'bgp':
      return pt.latency_bgp_loss ?? 0
    default:
      return 0
  }
}

interface ServerMonitoringDetailPageProps {
  isAdmin?: boolean
}

export function ServerMonitoringDetailPage({ isAdmin = false }: ServerMonitoringDetailPageProps) {
  const { serverId: rawServerId = '' } = useParams()
  const serverId = decodeURIComponent(rawServerId)
  const navigate = useNavigate()
  const { lang, t, statusLabel } = useI18n()

  const [range, setRange] = useState<string>('1h')
  const [loading, setLoading] = useState(true)
  const [syncingAgent, setSyncingAgent] = useState(false)
  const [allServers, setAllServers] = useState<ServerMonitorItem[]>([])
  const [server, setServer] = useState<ServerMonitorItem | null>(null)
  const [hostSeries, setHostSeries] = useState<HostMetric[]>([])
  const [containers, setContainers] = useState<ContainerMetric[]>([])
  const [latencyTargets, setLatencyTargets] = useState<LatencyTargetMeta[]>(FALLBACK_LATENCY_TARGETS)
  const [latencyStats, setLatencyStats] = useState<LatencyLineStat[]>([])
  const [traffic, setTraffic] = useState<HostTrafficOverview | null>(null)
  const [trafficBarMode, setTrafficBarMode] = useState<'hourly' | 'daily'>('hourly')
  const [visibleLines, setVisibleLines] = useState<Record<string, boolean>>({
    ct: true,
    cu: true,
    cm: true,
    bgp: true,
  })
  const [selectedContainerId, setSelectedContainerId] = useState<string>('')
  const [containerSeries, setContainerSeries] = useState<ContainerMetric[]>([])

  // Quota settings dialog state
  const [quotaOpen, setQuotaOpen] = useState(false)
  const [quotaGB, setQuotaGB] = useState<string>('0')
  const [resetDay, setResetDay] = useState<string>('1')
  const [direction, setDirection] = useState<string>('both')
  const [savingQuota, setSavingQuota] = useState(false)

  const loadServer = async (id: string, r: string, showSpinner = false) => {
    if (!id) return
    if (showSpinner) setLoading(true)
    try {
      const [detail, inv] = await Promise.all([
        api.getMonitorServer(id, r),
        api.listMonitorServers().catch(() => null),
      ])
      setServer(detail.server)
      setHostSeries(detail.points ?? [])
      setContainers(detail.containers ?? [])
      if (detail.latency_targets && detail.latency_targets.length > 0) {
        setLatencyTargets(detail.latency_targets)
      }
      setLatencyStats(detail.latency_stats ?? [])
      setTraffic(detail.traffic ?? null)
      if (inv?.servers) setAllServers(inv.servers)
    } catch (err: any) {
      toast.error(err?.message || (lang === 'zh' ? '加载服务器监控详情失败' : 'Failed to load server metrics'))
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    setSelectedContainerId('')
    setContainerSeries([])
    loadServer(serverId, range, true)
  }, [serverId, range])

  // Periodic background refresh for hourly/daily traffic summaries (every 30s)
  useEffect(() => {
    if (!serverId) return
    const timer = setInterval(() => {
      api
        .getMonitorServer(serverId, range)
        .then((detail) => {
          if (detail.traffic) setTraffic(detail.traffic)
          if (detail.latency_stats) setLatencyStats(detail.latency_stats)
        })
        .catch(() => {})
    }, 30000)
    return () => clearInterval(timer)
  }, [serverId, range])

  useEffect(() => {
    if (!selectedContainerId) {
      setContainerSeries([])
      return
    }
    api
      .containerMetrics({ container_id: selectedContainerId, range })
      .then((res) => setContainerSeries(res.series ?? []))
      .catch(() => {})
  }, [selectedContainerId, range])

  // Live 5s SSE stream updates for this server
  useEffect(() => {
    if (!serverId) return
    const es = new EventSource('/api/v1/monitoring/stream')
    es.addEventListener('metrics', (e) => {
      try {
        const snap = JSON.parse((e as MessageEvent).data)
        const pt: HostMetric | undefined = snap.hosts?.[serverId]
        if (pt) {
          setServer((prev) => (prev ? { ...prev, live_metrics: pt, status: 'online', agent_status: 'online' } : prev))
          setTraffic((prev) =>
            prev
              ? {
                  ...prev,
                  rx_bps: pt.net_rx_bps,
                  tx_bps: pt.net_tx_bps,
                  rx_pps: pt.net_rx_pps ?? prev.rx_pps,
                  tx_pps: pt.net_tx_pps ?? prev.tx_pps,
                  boot_rx_bytes: pt.net_rx_bytes ?? prev.boot_rx_bytes,
                  boot_tx_bytes: pt.net_tx_bytes ?? prev.boot_tx_bytes,
                  window_peak_rx_bps: Math.max(prev.window_peak_rx_bps, pt.net_rx_bps || 0),
                  window_peak_tx_bps: Math.max(prev.window_peak_tx_bps, pt.net_tx_bps || 0),
                  interfaces: pt.net_interfaces && pt.net_interfaces.length > 0 ? pt.net_interfaces : prev.interfaces,
                }
              : prev,
          )
          if (range === '15m' || range === '1h') {
            setHostSeries((prev) => {
              if (prev.length > 0 && prev[prev.length - 1].ts_sec === pt.ts_sec) return prev
              return [...prev.slice(-179), pt]
            })
          }
        }
        if (Array.isArray(snap.containers)) {
          const filtered = snap.containers.filter((c: ContainerMetric) => c.node_id === serverId)
          setContainers(filtered)
          if (selectedContainerId) {
            const match = filtered.find((c: ContainerMetric) => c.container_id === selectedContainerId)
            if (match) {
              setContainerSeries((prev) => {
                if (prev.length > 0 && prev[prev.length - 1].ts_sec === match.ts_sec) return prev
                return [...prev.slice(-179), match]
              })
            }
          }
        }
      } catch {}
    })
    return () => es.close()
  }, [serverId, range, selectedContainerId])

  const handleSyncSwarmAgent = async () => {
    if (!server?.cluster_id) return
    setSyncingAgent(true)
    try {
      await api.syncSwarmAgents(server.cluster_id)
      toast.success(
        lang === 'zh'
          ? '已触发 Swarm 全局节点 Agent 同步，请稍候数秒刷新查看实时监控'
          : 'Triggered Swarm node agent sync; live telemetry will connect shortly',
      )
      setTimeout(() => loadServer(serverId, range, false), 4000)
    } catch (err: any) {
      toast.error(err?.message || 'Sync Swarm agent failed')
    } finally {
      setSyncingAgent(false)
    }
  }

  const openQuotaDialog = () => {
    const cfg = traffic?.config
    const gb = cfg?.quota_bytes ? Number((cfg.quota_bytes / (1024 * 1024 * 1024)).toFixed(2)) : 0
    setQuotaGB(String(gb))
    setResetDay(String(cfg?.reset_day || 1))
    setDirection(cfg?.direction || 'both')
    setQuotaOpen(true)
  }

  const handleSaveQuota = async (e: React.FormEvent) => {
    e.preventDefault()
    const parsedGB = Number(quotaGB)
    if (Number.isNaN(parsedGB) || parsedGB < 0) {
      toast.error(lang === 'zh' ? '请输入有效的月流量配额 (GB)' : 'Please enter a valid monthly quota in GB')
      return
    }
    const parsedDay = parseInt(resetDay, 10)
    if (Number.isNaN(parsedDay) || parsedDay < 1 || parsedDay > 28) {
      toast.error(lang === 'zh' ? '重置日须在 1 到 28 日之间' : 'Reset day must be between 1 and 28')
      return
    }
    setSavingQuota(true)
    try {
      const res = await api.updateServerTrafficConfig(serverId, {
        quota_bytes: Math.round(parsedGB * 1024 * 1024 * 1024),
        reset_day: parsedDay,
        direction,
      })
      setTraffic(res.traffic)
      setQuotaOpen(false)
      toast.success(lang === 'zh' ? '流量配额配置已保存' : 'Traffic quota configuration saved')
    } catch (err: any) {
      toast.error(err?.message || (lang === 'zh' ? '保存流量配置失败' : 'Failed to save traffic quota'))
    } finally {
      setSavingQuota(false)
    }
  }

  const latestHost = server?.live_metrics ?? hostSeries[hostSeries.length - 1]
  const selectedContainer = useMemo(
    () => containers.find((c) => c.container_id === selectedContainerId) ?? null,
    [containers, selectedContainerId],
  )
  const containerChartData = useMemo(
    () =>
      containerSeries.map((pt) => ({
        ...pt,
        mem_mb: Number((pt.mem_bytes / 1024 / 1024).toFixed(2)),
      })),
    [containerSeries],
  )

  // Build latency chart data turning unmeasured (0) and timeout (-1) into null so lines never falsely drop to 0ms
  const latencyChartData = useMemo(() => {
    const mapped = hostSeries.map((pt) => ({
      ts_sec: pt.ts_sec,
      ct: pt.latency_ct_ms && pt.latency_ct_ms > 0 ? pt.latency_ct_ms : null,
      cu: pt.latency_cu_ms && pt.latency_cu_ms > 0 ? pt.latency_cu_ms : null,
      cm: pt.latency_cm_ms && pt.latency_cm_ms > 0 ? pt.latency_cm_ms : null,
      bgp: pt.latency_bgp_ms && pt.latency_bgp_ms > 0 ? pt.latency_bgp_ms : null,
    }))
    const hasAnyPoint = mapped.some((d) => d.ct !== null || d.cu !== null || d.cm !== null || d.bgp !== null)
    return hasAnyPoint ? mapped : []
  }, [hostSeries])

  // Merge live SSE latency onto backend window stats so carrier cards always reflect real-time RTT
  const mergedLatencyCards = useMemo(() => {
    const statMap = new Map(latencyStats.map((s) => [s.key, s]))
    return latencyTargets.map((target) => {
      const st = statMap.get(target.key)
      const liveMs = getLineValue(latestHost, target.key)
      const liveLoss = getLineLoss(latestHost, target.key)
      const currentMs = liveMs !== 0 ? liveMs : (st?.current_ms ?? 0)
      const lossPct = liveLoss > 0 || liveMs !== 0 ? Math.max(liveLoss, st?.loss_pct ?? 0) : (st?.loss_pct ?? 0)
      return {
        ...target,
        current_ms: currentMs,
        avg_ms: st?.avg_ms ?? (currentMs > 0 ? currentMs : 0),
        min_ms: st?.min_ms ?? (currentMs > 0 ? currentMs : 0),
        max_ms: st?.max_ms ?? (currentMs > 0 ? currentMs : 0),
        jitter_ms: st?.jitter_ms ?? 0,
        loss_pct: lossPct,
      }
    })
  }, [latencyTargets, latencyStats, latestHost])

  const activeLatencySeries = useMemo(
    () =>
      latencyTargets
        .filter((tItem) => visibleLines[tItem.key] !== false)
        .map((tItem) => ({
          key: tItem.key,
          label: lang === 'zh' ? tItem.label_zh : tItem.label_en,
          color: tItem.color,
          unit: ' ms',
        })),
    [latencyTargets, visibleLines, lang],
  )

  const trafficBarData = useMemo(() => {
    if (!traffic) return []
    if (trafficBarMode === 'hourly') {
      return (traffic.hourly ?? []).map((b) => ({
        ts: b.hour_ts,
        rx_bytes: b.rx_bytes,
        tx_bytes: b.tx_bytes,
      }))
    }
    return (traffic.daily ?? []).map((b) => ({
      ts: b.day_ts,
      rx_bytes: b.rx_bytes,
      tx_bytes: b.tx_bytes,
    }))
  }, [traffic, trafficBarMode])

  const directionLabel = (dir: string) => {
    if (lang === 'zh') {
      switch (dir) {
        case 'tx':
          return '仅出站 (Tx)'
        case 'rx':
          return '仅入站 (Rx)'
        case 'max':
          return '取单向较大值'
        default:
          return '双向合计 (入+出)'
      }
    }
    switch (dir) {
      case 'tx':
        return 'Outbound only (Tx)'
      case 'rx':
        return 'Inbound only (Rx)'
      case 'max':
        return 'Max(Rx, Tx)'
      default:
        return 'Bidirectional (Rx+Tx)'
    }
  }

  const toggleLine = (key: string) => {
    setVisibleLines((prev) => {
      const next = { ...prev, [key]: prev[key] === false }
      // Prevent turning off every single line at once
      if (!Object.values(next).some(Boolean)) return prev
      return next
    })
  }

  const interfaces = traffic?.interfaces ?? latestHost?.net_interfaces ?? []
  const todayTotal = (traffic?.today_rx_bytes ?? 0) + (traffic?.today_tx_bytes ?? 0)
  const h24Total = (traffic?.hours24_rx_bytes ?? 0) + (traffic?.hours24_tx_bytes ?? 0)
  const d7Total = (traffic?.days7_rx_bytes ?? 0) + (traffic?.days7_tx_bytes ?? 0)
  const bootTotal = (traffic?.boot_rx_bytes ?? latestHost?.net_rx_bytes ?? 0) + (traffic?.boot_tx_bytes ?? latestHost?.net_tx_bytes ?? 0)
  const windowTotal = (traffic?.window_rx_bytes ?? 0) + (traffic?.window_tx_bytes ?? 0)
  const cycleQuota = traffic?.config?.quota_bytes ?? 0
  const cycleUsed = traffic?.cycle_used_bytes ?? ((traffic?.cycle_rx_bytes ?? 0) + (traffic?.cycle_tx_bytes ?? 0))

  return (
    <div className="space-y-6">
      {/* Top Breadcrumb + Server Switcher + Range Selector */}
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-1.5">
          <Link
            to="/monitoring?tab=server"
            className="inline-flex items-center gap-1.5 text-xs text-muted-foreground hover:text-foreground transition-colors"
          >
            <ArrowLeft className="h-3.5 w-3.5" />
            {lang === 'zh' ? '返回服务器监控列表' : 'Back to Server Monitoring'}
          </Link>
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-xl font-semibold tracking-tight">{server?.display_name || serverId}</h1>
            {server && (
              <>
                <Badge variant={server.status === 'online' ? 'success' : 'destructive'} className="text-[10px]">
                  <StatusDot status={server.status} />
                  {statusLabel(server.status)}
                </Badge>
                {server.is_swarm_cluster && (
                  <Badge variant={server.swarm_role === 'manager' ? 'info' : 'secondary'} className="text-[10px] capitalize">
                    {server.swarm_leader && <Crown className="h-2.5 w-2.5" />}
                    {server.swarm_leader ? 'Leader' : server.swarm_role || 'worker'}
                  </Badge>
                )}
                <Badge variant="success" className="font-mono text-[10px]">
                  <StatusDot status="online" /> {t('mon.badge')}
                </Badge>
              </>
            )}
          </div>
          {server && (
            <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 font-mono text-[11px] text-muted-foreground">
              <span>{lang === 'zh' ? '所属集群' : 'Cluster'}: {server.cluster_name}</span>
              {server.host_ip && <span>IP: {server.host_ip}</span>}
              {server.private_ip && server.private_ip !== server.host_ip && <span>LAN: {server.private_ip}</span>}
              <span>
                {server.system_info.platform || server.system_info.os || 'Linux'} ({server.system_info.arch || 'amd64'})
              </span>
              {server.system_info.docker_version && <span>Docker {server.system_info.docker_version}</span>}
              {server.agent_version && <span>Agent v{server.agent_version}</span>}
              {server.system_info.uptime_sec > 0 && (
                <span>{t('nodes.uptime')} {formatUptime(server.system_info.uptime_sec, lang)}</span>
              )}
              {server.last_seen_at > 0 && (
                <span>{t('nodes.seen')} {formatRelativeTime(server.last_seen_at, lang)}</span>
              )}
            </div>
          )}
        </div>

        <div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          {allServers.length > 1 && (
            <div className="w-full sm:w-52">
              <Select
                value={serverId}
                onValueChange={(nextId) => navigate(`/monitoring/servers/${encodeURIComponent(nextId)}`)}
              >
                <SelectTrigger className="h-8 text-xs">
                  <SelectValue placeholder={lang === 'zh' ? '切换服务器' : 'Switch server'} />
                </SelectTrigger>
                <SelectContent>
                  {allServers.map((s) => (
                    <SelectItem key={s.id} value={s.id}>
                      {s.display_name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          )}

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

          <Button size="sm" variant="outline" onClick={() => loadServer(serverId, range, true)} disabled={loading}>
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
          </Button>
        </div>
      </div>

      {/* Agent Pending / Offline Banner for Swarm member nodes */}
      {server && server.mode === 'swarm_member' && server.agent_status !== 'online' && (
        <div className="flex flex-col gap-3 rounded-xl border border-amber-500/30 bg-amber-500/5 p-4 sm:flex-row sm:items-center sm:justify-between">
          <div className="flex items-start gap-2.5 text-xs">
            <TriangleAlert className="mt-0.5 h-4 w-4 shrink-0 text-amber-500" />
            <div className="space-y-1">
              <div className="font-medium">
                {server.agent_status === 'deploying'
                  ? lang === 'zh'
                    ? '该 Swarm 节点正在自动启动监控 Agent...'
                    : 'Deploying lightweight telemetry Agent on this Swarm node...'
                  : lang === 'zh'
                    ? '该 Swarm 节点的监控 Agent 当前离线'
                    : 'Telemetry Agent on this Swarm node is offline'}
              </div>
              <div className="text-muted-foreground">
                {server.agent_error ||
                  (lang === 'zh'
                    ? 'tinyPass 会通过 Swarm 全局服务 (tinypass-node-agent) 自动在集群各节点运行轻量 Agent 采集实时监控。'
                    : 'tinyPass deploys a lightweight global Swarm service (tinypass-node-agent) to stream metrics from each Swarm node.')}
              </div>
            </div>
          </div>
          <Button size="sm" variant="outline" onClick={handleSyncSwarmAgent} disabled={syncingAgent}>
            {syncingAgent ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Server className="h-3.5 w-3.5" />}
            {lang === 'zh' ? '立即同步节点 Agent' : 'Sync Node Agent'}
          </Button>
        </div>
      )}

      {/* 4 Live KPI Cards */}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <Card>
          <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
            <CardTitle className="text-xs text-muted-foreground">{t('mon.cpuUsage')}</CardTitle>
            <Cpu className="h-4 w-4 text-sky-400" />
          </CardHeader>
          <CardContent className="space-y-2">
            <div className="text-2xl font-semibold font-mono tabular-nums">{(latestHost?.cpu_pct ?? 0).toFixed(1)}%</div>
            <MetricBar value={latestHost?.cpu_pct ?? 0} color="sky" />
            <div className="flex justify-between text-[10px] font-mono text-muted-foreground">
              <span>
                Load: {(latestHost?.load1 ?? 0).toFixed(2)} / {(latestHost?.load5 ?? 0).toFixed(2)} / {(latestHost?.load15 ?? 0).toFixed(2)}
              </span>
              <span>{server?.system_info.cpu_cores ?? '—'} {lang === 'zh' ? '核' : 'cores'}</span>
            </div>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
            <CardTitle className="text-xs text-muted-foreground">{t('mon.memSwap')}</CardTitle>
            <Activity className="h-4 w-4 text-violet-400" />
          </CardHeader>
          <CardContent className="space-y-2">
            <div className="text-2xl font-semibold font-mono tabular-nums">{(latestHost?.mem_pct ?? 0).toFixed(1)}%</div>
            <MetricBar value={latestHost?.mem_pct ?? 0} color="violet" />
            <div className="flex justify-between text-[10px] font-mono text-muted-foreground">
              <span>
                {formatBytes(latestHost?.mem_used_bytes)} / {formatBytes(latestHost?.mem_total_bytes || server?.system_info.mem_total_bytes)}
              </span>
              <span>Swap {(latestHost?.swap_pct ?? 0).toFixed(0)}%</span>
            </div>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
            <CardTitle className="text-xs text-muted-foreground">{t('mon.diskRoot')}</CardTitle>
            <HardDrive className="h-4 w-4 text-amber-400" />
          </CardHeader>
          <CardContent className="space-y-2">
            <div className="text-2xl font-semibold font-mono tabular-nums">{(latestHost?.disk_pct ?? 0).toFixed(1)}%</div>
            <MetricBar value={latestHost?.disk_pct ?? 0} color="amber" />
            <div className="flex justify-between text-[10px] font-mono text-muted-foreground">
              <span>{formatBytes(latestHost?.disk_used_bytes)}</span>
              <span>{formatBytes(latestHost?.disk_total_bytes)}</span>
            </div>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
            <CardTitle className="text-xs text-muted-foreground">{t('mon.netDiskIO')}</CardTitle>
            <Network className="h-4 w-4 text-emerald-400" />
          </CardHeader>
          <CardContent className="space-y-1.5 font-mono text-xs tabular-nums">
            <div className="flex justify-between">
              <span className="text-muted-foreground">Net</span>
              <span>↓ {formatRate(latestHost?.net_rx_bps)} · ↑ {formatRate(latestHost?.net_tx_bps)}</span>
            </div>
            <div className="flex justify-between">
              <span className="text-muted-foreground">Disk</span>
              <span>R {formatRate(latestHost?.disk_read_bps)} · W {formatRate(latestHost?.disk_write_bps)}</span>
            </div>
            <div className="text-[10px] text-muted-foreground pt-1 flex justify-between">
              <span>{containers.filter((c) => c.status === 'running').length}/{containers.length} {t('nodes.containers')}</span>
              <span>{lang === 'zh' ? '今日流量' : 'Today'} {formatBytes(todayTotal)}</span>
            </div>
          </CardContent>
        </Card>
      </div>

      {/* ===================== NETWORK LATENCY MONITORING (4-LINE CARRIER & BGP) ===================== */}
      <Card>
        <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div>
            <CardTitle className="flex items-center gap-2">
              <Radio className="h-4 w-4 text-sky-400" />
              {lang === 'zh' ? '三网与 BGP 网络延迟监控' : 'Carrier & BGP Network Latency'}
            </CardTitle>
            <CardDescription>
              {lang === 'zh'
                ? '从该服务器每 15 秒并发 TCPing 探测电信、联通、移动与 BGP 线路握手延迟（不含 DNS 耗时）及实时丢包率。'
                : 'Concurrent TCP handshake RTT (excluding DNS lookup) & rolling packet loss from this server every 15s.'}
            </CardDescription>
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            {latencyTargets.map((item) => {
              const active = visibleLines[item.key] !== false
              return (
                <button
                  key={item.key}
                  type="button"
                  onClick={() => toggleLine(item.key)}
                  className={cn(
                    'inline-flex cursor-pointer items-center gap-1.5 rounded-md border px-2 py-1 font-mono text-[11px] transition-all',
                    active
                      ? 'border-border bg-secondary text-foreground shadow-xs'
                      : 'border-border/50 bg-transparent text-muted-foreground opacity-55 hover:opacity-85',
                  )}
                >
                  <span className="h-2 w-2 rounded-full" style={{ backgroundColor: item.color }} />
                  {lang === 'zh' ? item.label_zh : item.label_en}
                </button>
              )
            })}
          </div>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
            {mergedLatencyCards.map((line) => {
              const tone = latencyBadgeTone(line.current_ms)
              return (
                <div
                  key={line.key}
                  className="rounded-xl border border-border/80 bg-secondary/25 p-3.5 space-y-2 transition-colors hover:border-border"
                >
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <div className="flex items-center gap-1.5">
                        <span className="h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: line.color }} />
                        <span className="text-xs font-semibold text-foreground">
                          {lang === 'zh' ? line.label_zh : line.label_en}
                        </span>
                      </div>
                      <div className="mt-0.5 truncate font-mono text-[10px] text-muted-foreground" title={line.host}>
                        {line.host}
                      </div>
                    </div>
                    <Badge variant={tone.variant} className="shrink-0 font-mono text-[10px]">
                      {line.current_ms === 0
                        ? lang === 'zh'
                          ? '待采样'
                          : 'Pending'
                        : line.current_ms < 0
                          ? lang === 'zh'
                            ? '超时'
                            : 'Timeout'
                          : line.current_ms < 80
                            ? lang === 'zh'
                              ? '优良'
                              : 'Good'
                            : line.current_ms < 180
                              ? lang === 'zh'
                                ? '一般'
                                : 'Fair'
                              : lang === 'zh'
                                ? '偏高'
                                : 'High'}
                    </Badge>
                  </div>

                  <div className="flex items-baseline justify-between font-mono tabular-nums">
                    <span className={cn('text-xl font-semibold', tone.textClass)}>
                      {formatLatency(line.current_ms, lang)}
                    </span>
                    <span
                      className={cn(
                        'text-[11px]',
                        line.loss_pct >= 5
                          ? 'text-rose-400'
                          : line.loss_pct > 0
                            ? 'text-amber-400'
                            : 'text-muted-foreground',
                      )}
                    >
                      {lang === 'zh' ? '丢包' : 'Loss'} {line.loss_pct.toFixed(1)}%
                    </span>
                  </div>

                  <div className="grid grid-cols-3 gap-1 border-t border-border/60 pt-2 font-mono text-[10px] tabular-nums text-muted-foreground">
                    <div>
                      <div className="text-[9px] opacity-75">{lang === 'zh' ? '均值' : 'Avg'}</div>
                      <div className="text-foreground/90">{line.avg_ms > 0 ? `${line.avg_ms.toFixed(1)}ms` : '—'}</div>
                    </div>
                    <div>
                      <div className="text-[9px] opacity-75">{lang === 'zh' ? '最小/最大' : 'Min/Max'}</div>
                      <div className="text-foreground/90">
                        {line.min_ms > 0 ? `${line.min_ms.toFixed(0)}/${line.max_ms.toFixed(0)}` : '—'}
                      </div>
                    </div>
                    <div className="text-right">
                      <div className="text-[9px] opacity-75">{lang === 'zh' ? '抖动' : 'Jitter'}</div>
                      <div className="text-foreground/90">{line.jitter_ms > 0 ? `${line.jitter_ms.toFixed(1)}ms` : '—'}</div>
                    </div>
                  </div>
                </div>
              )
            })}
          </div>

          <TelemetryAreaChart
            data={latencyChartData}
            yUnit=" ms"
            height={240}
            connectNulls={false}
            emptyText={
              lang === 'zh'
                ? '正在探测电信 / 联通 / 移动 / BGP 延迟（约 5-15 秒后出现曲线，远程节点需升级至最新版 Agent）...'
                : 'Probing Telecom / Unicom / Mobile / BGP latency (curve appears within 5-15s)...'
            }
            series={activeLatencySeries}
          />
        </CardContent>
      </Card>

      {/* ===================== NETWORK TRAFFIC & BANDWIDTH MONITORING ===================== */}
      <Card>
        <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div>
            <CardTitle className="flex items-center gap-2">
              <ArrowUpDown className="h-4 w-4 text-emerald-400" />
              {lang === 'zh' ? '服务器流量监控与带宽统计' : 'Server Traffic & Bandwidth Monitoring'}
            </CardTitle>
            <CardDescription>
              {lang === 'zh'
                ? '自动过滤回环与 Docker 虚拟网桥，统计物理网卡实时速率、小时/日累计流量、计费周期配额及网卡明细。'
                : 'Physical NIC bandwidth, hourly/daily traffic accounting (reboot-safe), billing cycle quota, and per-interface stats.'}
            </CardDescription>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {isAdmin && (
              <Button size="sm" variant="outline" onClick={openQuotaDialog}>
                <SlidersHorizontal className="h-3.5 w-3.5" />
                {lang === 'zh' ? '流量配额设置' : 'Traffic Quota'}
              </Button>
            )}
          </div>
        </CardHeader>
        <CardContent className="space-y-5">
          {/* 4 Traffic Summary KPI Tiles */}
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
            {/* Tile 1: Real-time Speed + Peak */}
            <div className="rounded-xl border border-border/80 bg-secondary/25 p-3.5 space-y-2 font-mono tabular-nums">
              <div className="flex items-center justify-between">
                <span className="text-[11px] font-sans font-medium text-muted-foreground">
                  {lang === 'zh' ? '实时带宽速率' : 'Live Bandwidth'}
                </span>
                <Gauge className="h-3.5 w-3.5 text-emerald-400" />
              </div>
              <div className="space-y-1 text-xs">
                <div className="flex items-center justify-between">
                  <span className="inline-flex items-center gap-1 text-emerald-400">
                    <ArrowDown className="h-3 w-3" /> {formatRate(traffic?.rx_bps ?? latestHost?.net_rx_bps)}
                  </span>
                  <span className="text-[10px] text-muted-foreground">
                    {formatBitsRate(traffic?.rx_bps ?? latestHost?.net_rx_bps)}
                  </span>
                </div>
                <div className="flex items-center justify-between">
                  <span className="inline-flex items-center gap-1 text-sky-400">
                    <ArrowUp className="h-3 w-3" /> {formatRate(traffic?.tx_bps ?? latestHost?.net_tx_bps)}
                  </span>
                  <span className="text-[10px] text-muted-foreground">
                    {formatBitsRate(traffic?.tx_bps ?? latestHost?.net_tx_bps)}
                  </span>
                </div>
              </div>
              <div className="border-t border-border/60 pt-1.5 text-[10px] text-muted-foreground flex justify-between">
                <span>
                  {lang === 'zh' ? '窗口峰值' : 'Peak'} ↓{formatRate(traffic?.window_peak_rx_bps)} / ↑{formatRate(traffic?.window_peak_tx_bps)}
                </span>
              </div>
              <div className="text-[10px] text-muted-foreground flex justify-between">
                <span>PPS</span>
                <span>↓ {formatPPS(traffic?.rx_pps ?? latestHost?.net_rx_pps)} · ↑ {formatPPS(traffic?.tx_pps ?? latestHost?.net_tx_pps)}</span>
              </div>
            </div>

            {/* Tile 2: Today & 24h Traffic */}
            <div className="rounded-xl border border-border/80 bg-secondary/25 p-3.5 space-y-2 font-mono tabular-nums">
              <div className="flex items-center justify-between">
                <span className="text-[11px] font-sans font-medium text-muted-foreground">
                  {lang === 'zh' ? '今日流量' : 'Today Traffic'}
                </span>
                <Globe className="h-3.5 w-3.5 text-sky-400" />
              </div>
              <div className="text-xl font-semibold text-foreground">{formatBytes(todayTotal, 2)}</div>
              <div className="flex items-center justify-between text-[11px]">
                <span className="text-emerald-400">↓ {formatBytes(traffic?.today_rx_bytes)}</span>
                <span className="text-sky-400">↑ {formatBytes(traffic?.today_tx_bytes)}</span>
              </div>
              <div className="border-t border-border/60 pt-1.5 text-[10px] text-muted-foreground flex justify-between">
                <span>{lang === 'zh' ? '近 24 小时' : 'Last 24h'}</span>
                <span>{formatBytes(h24Total, 2)}</span>
              </div>
            </div>

            {/* Tile 3: Billing Cycle / Monthly Traffic + Quota Progress */}
            <div className="rounded-xl border border-border/80 bg-secondary/25 p-3.5 space-y-2 font-mono tabular-nums">
              <div className="flex items-center justify-between">
                <span className="text-[11px] font-sans font-medium text-muted-foreground">
                  {lang === 'zh' ? '本周期流量' : 'Billing Cycle'}
                </span>
                <span className="text-[10px] text-muted-foreground">
                  {lang === 'zh'
                    ? `每月${traffic?.config?.reset_day || 1}日重置 · 剩${traffic?.days_remaining ?? 0}天`
                    : `Reset d${traffic?.config?.reset_day || 1} · ${traffic?.days_remaining ?? 0}d left`}
                </span>
              </div>
              <div className="flex items-baseline justify-between gap-2">
                <span className="text-xl font-semibold text-foreground">{formatBytes(cycleUsed, 2)}</span>
                {cycleQuota > 0 && (
                  <span className="text-[11px] text-muted-foreground">
                    / {formatBytes(cycleQuota, 1)} ({(traffic?.used_pct ?? 0).toFixed(1)}%)
                  </span>
                )}
              </div>
              {cycleQuota > 0 ? (
                <MetricBar
                  value={Math.min(100, traffic?.used_pct ?? 0)}
                  color={(traffic?.used_pct ?? 0) >= 90 ? 'rose' : (traffic?.used_pct ?? 0) >= 75 ? 'amber' : 'emerald'}
                />
              ) : (
                <div className="flex items-center justify-between text-[11px]">
                  <span className="text-emerald-400">↓ {formatBytes(traffic?.cycle_rx_bytes)}</span>
                  <span className="text-sky-400">↑ {formatBytes(traffic?.cycle_tx_bytes)}</span>
                </div>
              )}
              <div className="border-t border-border/60 pt-1.5 text-[10px] text-muted-foreground flex justify-between">
                <span>{cycleQuota > 0 ? directionLabel(traffic?.config?.direction || 'both') : (lang === 'zh' ? '近 7 天流量' : 'Last 7d')}</span>
                <span>
                  {cycleQuota > 0
                    ? `↓${formatBytes(traffic?.cycle_rx_bytes, 1)} / ↑${formatBytes(traffic?.cycle_tx_bytes, 1)}`
                    : formatBytes(d7Total, 2)}
                </span>
              </div>
            </div>

            {/* Tile 4: Since Boot & Selected Window */}
            <div className="rounded-xl border border-border/80 bg-secondary/25 p-3.5 space-y-2 font-mono tabular-nums">
              <div className="flex items-center justify-between">
                <span className="text-[11px] font-sans font-medium text-muted-foreground">
                  {lang === 'zh' ? '开机累计总流量' : 'Total Since Boot'}
                </span>
                <Network className="h-3.5 w-3.5 text-violet-400" />
              </div>
              <div className="text-xl font-semibold text-foreground">{formatBytes(bootTotal, 2)}</div>
              <div className="flex items-center justify-between text-[11px]">
                <span className="text-emerald-400">↓ {formatBytes(traffic?.boot_rx_bytes ?? latestHost?.net_rx_bytes)}</span>
                <span className="text-sky-400">↑ {formatBytes(traffic?.boot_tx_bytes ?? latestHost?.net_tx_bytes)}</span>
              </div>
              <div className="border-t border-border/60 pt-1.5 text-[10px] text-muted-foreground flex justify-between">
                <span>{lang === 'zh' ? `当前窗口 (${range})` : `Window (${range})`}</span>
                <span>{formatBytes(windowTotal, 2)}</span>
              </div>
            </div>
          </div>

          {/* Real-time Bandwidth Curve + Hourly/Daily Traffic Volume Bar Chart */}
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
            <div className="rounded-xl border border-border/70 bg-card/40 p-4 space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <div className="text-xs font-semibold">{t('mon.netTrend')}</div>
                  <div className="text-[11px] text-muted-foreground">
                    {lang === 'zh'
                      ? `窗口均值 ↓ ${formatRate(traffic?.window_avg_rx_bps)} · ↑ ${formatRate(traffic?.window_avg_tx_bps)}`
                      : `Window avg ↓ ${formatRate(traffic?.window_avg_rx_bps)} · ↑ ${formatRate(traffic?.window_avg_tx_bps)}`}
                  </div>
                </div>
                <div className="flex items-center gap-3 font-mono text-[10px]">
                  <span className="inline-flex items-center gap-1 text-emerald-400">
                    <span className="h-2 w-2 rounded-full bg-emerald-400" /> {lang === 'zh' ? '入站 Rx' : 'Rx'}
                  </span>
                  <span className="inline-flex items-center gap-1 text-sky-400">
                    <span className="h-2 w-2 rounded-full bg-sky-400" /> {lang === 'zh' ? '出站 Tx' : 'Tx'}
                  </span>
                </div>
              </div>
              <TelemetryAreaChart
                data={hostSeries}
                valueFormatter={(v) => formatRate(v)}
                series={[
                  { key: 'net_rx_bps', label: lang === 'zh' ? '入站 Rx' : 'Inbound Rx', color: '#10b981' },
                  { key: 'net_tx_bps', label: lang === 'zh' ? '出站 Tx' : 'Outbound Tx', color: '#38bdf8' },
                ]}
              />
            </div>

            <div className="rounded-xl border border-border/70 bg-card/40 p-4 space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <div className="text-xs font-semibold">
                    {lang === 'zh' ? '累计流量分布' : 'Traffic Volume History'}
                  </div>
                  <div className="text-[11px] text-muted-foreground">
                    {trafficBarMode === 'hourly'
                      ? lang === 'zh'
                        ? '最近 24 小时每小时入站 / 出站流量统计'
                        : 'Inbound & outbound traffic per hour over the last 24h'
                      : lang === 'zh'
                        ? '最近 30 天每日入站 / 出站流量统计'
                        : 'Daily inbound & outbound traffic over the last 30 days'}
                  </div>
                </div>
                <div className="inline-flex rounded-lg border border-border bg-secondary/60 p-0.5 text-[11px]">
                  <button
                    type="button"
                    onClick={() => setTrafficBarMode('hourly')}
                    className={cn(
                      'cursor-pointer rounded-md px-2 py-0.5 transition-colors',
                      trafficBarMode === 'hourly'
                        ? 'bg-background font-medium text-foreground shadow-xs'
                        : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    {lang === 'zh' ? '24小时' : '24h'}
                  </button>
                  <button
                    type="button"
                    onClick={() => setTrafficBarMode('daily')}
                    className={cn(
                      'cursor-pointer rounded-md px-2 py-0.5 transition-colors',
                      trafficBarMode === 'daily'
                        ? 'bg-background font-medium text-foreground shadow-xs'
                        : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    {lang === 'zh' ? '30天' : '30d'}
                  </button>
                </div>
              </div>
              <TrafficVolumeChart data={trafficBarData} mode={trafficBarMode} />
            </div>
          </div>

          {/* Per-NIC Breakdown Table */}
          {interfaces.length > 0 && (
            <div className="space-y-2">
              <div className="flex items-center justify-between">
                <div className="text-xs font-semibold text-foreground/90">
                  {lang === 'zh' ? '宿主机活跃网卡流量明细' : 'Host Network Interfaces'} ({interfaces.length})
                </div>
                <div className="text-[10px] font-mono text-muted-foreground">
                  {lang === 'zh' ? '已自动排除 lo / docker / veth / br-* 虚拟桥接网卡' : 'Excludes loopback & Docker virtual bridges'}
                </div>
              </div>
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{lang === 'zh' ? '网卡名称' : 'Interface'}</TableHead>
                    <TableHead className="text-right">{lang === 'zh' ? '实时入站' : 'Live Rx'}</TableHead>
                    <TableHead className="text-right">{lang === 'zh' ? '实时出站' : 'Live Tx'}</TableHead>
                    <TableHead className="text-right">{lang === 'zh' ? '累计入站' : 'Total Rx'}</TableHead>
                    <TableHead className="text-right">{lang === 'zh' ? '累计出站' : 'Total Tx'}</TableHead>
                    <TableHead className="text-right">{lang === 'zh' ? '数据包 (收/发)' : 'Packets (Rx/Tx)'}</TableHead>
                    <TableHead className="text-right">{lang === 'zh' ? '错包 / 丢包' : 'Err / Drop'}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {interfaces.map((nic) => (
                    <TableRow key={nic.name} className="font-mono text-xs tabular-nums">
                      <TableCell className="font-medium text-foreground">{nic.name}</TableCell>
                      <TableCell className="text-right text-emerald-400">↓ {formatRate(nic.rx_bps)}</TableCell>
                      <TableCell className="text-right text-sky-400">↑ {formatRate(nic.tx_bps)}</TableCell>
                      <TableCell className="text-right">{formatBytes(nic.rx_bytes, 2)}</TableCell>
                      <TableCell className="text-right">{formatBytes(nic.tx_bytes, 2)}</TableCell>
                      <TableCell className="text-right text-[11px] text-muted-foreground">
                        {(nic.rx_packets ?? 0).toLocaleString()} / {(nic.tx_packets ?? 0).toLocaleString()}
                      </TableCell>
                      <TableCell className="text-right text-[11px]">
                        <span className={(nic.err_count || 0) + (nic.drop_count || 0) > 0 ? 'text-amber-400' : 'text-muted-foreground'}>
                          {nic.err_count ?? 0} / {nic.drop_count ?? 0}
                        </span>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </CardContent>
      </Card>

      {/* 4 Host Compute & Storage Telemetry Charts */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle>{t('mon.cpuBreakdown')}</CardTitle>
            <CardDescription>{t('mon.cpuBreakdownDesc')}</CardDescription>
          </CardHeader>
          <CardContent>
            <TelemetryAreaChart
              data={hostSeries}
              yDomain={[0, 100]}
              yUnit="%"
              series={[
                { key: 'cpu_pct', label: lang === 'zh' ? '总 CPU' : 'CPU Total', color: '#38bdf8', unit: '%' },
                { key: 'cpu_user', label: 'User', color: '#10b981', unit: '%' },
                { key: 'cpu_sys', label: 'System', color: '#f59e0b', unit: '%' },
                { key: 'cpu_iowait', label: 'IOWait', color: '#f43f5e', unit: '%' },
              ]}
            />
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>{t('mon.memTrend')}</CardTitle>
            <CardDescription>{t('mon.memTrendDesc')}</CardDescription>
          </CardHeader>
          <CardContent>
            <TelemetryAreaChart
              data={hostSeries}
              yDomain={[0, 100]}
              yUnit="%"
              series={[
                { key: 'mem_pct', label: lang === 'zh' ? '内存 %' : 'Memory %', color: '#a78bfa', unit: '%' },
                { key: 'swap_pct', label: 'Swap %', color: '#fb7185', unit: '%' },
              ]}
            />
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>{lang === 'zh' ? '系统平均负载 (Load Average)' : 'System Load Average'}</CardTitle>
            <CardDescription>
              {lang === 'zh' ? '1 分钟 / 5 分钟 / 15 分钟处理器队列负载趋势' : '1m / 5m / 15m run-queue load trend'}
            </CardDescription>
          </CardHeader>
          <CardContent>
            <TelemetryAreaChart
              data={hostSeries}
              series={[
                { key: 'load1', label: 'Load 1m', color: '#38bdf8' },
                { key: 'load5', label: 'Load 5m', color: '#a78bfa' },
                { key: 'load15', label: 'Load 15m', color: '#10b981' },
              ]}
            />
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>{t('mon.diskIOTrend')}</CardTitle>
            <CardDescription>{t('mon.diskIOTrendDesc')}</CardDescription>
          </CardHeader>
          <CardContent>
            <TelemetryAreaChart
              data={hostSeries}
              valueFormatter={(v) => formatRate(v)}
              series={[
                { key: 'disk_read_bps', label: lang === 'zh' ? '磁盘读' : 'Disk Read', color: '#f59e0b' },
                { key: 'disk_write_bps', label: lang === 'zh' ? '磁盘写' : 'Disk Write', color: '#ec4899' },
              ]}
            />
          </CardContent>
        </Card>
      </div>

      {/* Containers on THIS server */}
      <Card>
        <CardHeader className="flex flex-row items-center justify-between gap-2">
          <div>
            <CardTitle className="flex items-center gap-2">
              <Box className="h-4 w-4 text-sky-400" />
              {lang === 'zh' ? '本机运行容器' : 'Containers on This Server'} ({containers.length})
            </CardTitle>
            <CardDescription>
              {lang === 'zh'
                ? '展示当前服务器上的全部 Docker 容器实时资源占用，点击任意容器可下钻查看趋势曲线。'
                : 'Live Docker container telemetry on this host. Click a row to view its historical trend.'}
            </CardDescription>
          </div>
        </CardHeader>
        <CardContent>
          {containers.length === 0 ? (
            <div className="py-10 text-center text-xs font-mono text-muted-foreground">{t('mon.noContainers')}</div>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t('mon.colContainer')}</TableHead>
                  <TableHead>{t('common.status')}</TableHead>
                  <TableHead className="text-right">{t('mon.colCpu')}</TableHead>
                  <TableHead className="w-44">{t('mon.colMem')}</TableHead>
                  <TableHead className="text-right">{t('mon.colNet')}</TableHead>
                  <TableHead className="text-right">{t('mon.colPids')}</TableHead>
                  <TableHead className="text-right">{t('mon.colRestarts')}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {containers.map((c) => (
                  <TableRow
                    key={c.container_id}
                    onClick={() => setSelectedContainerId((prev) => (prev === c.container_id ? '' : c.container_id))}
                    className={`cursor-pointer font-mono ${selectedContainerId === c.container_id ? 'bg-accent/70' : ''}`}
                  >
                    <TableCell>
                      <div className="font-medium text-foreground">{c.container_name || c.container_id.slice(0, 12)}</div>
                      <div className="max-w-[240px] truncate text-[10px] text-muted-foreground">{c.image}</div>
                    </TableCell>
                    <TableCell>
                      <Badge variant={c.status === 'running' ? 'success' : 'secondary'}>
                        <StatusDot status={c.status} /> {statusLabel(c.status)}
                      </Badge>
                    </TableCell>
                    <TableCell className="text-right tabular-nums text-sky-400">{c.cpu_pct.toFixed(1)}%</TableCell>
                    <TableCell>
                      <div className="space-y-1">
                        <div className="flex justify-between text-[10px] tabular-nums">
                          <span>{formatBytes(c.mem_bytes)}</span>
                          <span className="text-muted-foreground">{c.mem_pct.toFixed(1)}%</span>
                        </div>
                        <MetricBar value={c.mem_pct} color="violet" />
                      </div>
                    </TableCell>
                    <TableCell className="text-right text-[11px] tabular-nums text-muted-foreground">
                      ↓ {formatRate(c.net_rx_bps)} / ↑ {formatRate(c.net_tx_bps)}
                    </TableCell>
                    <TableCell className="text-right tabular-nums">{c.pids}</TableCell>
                    <TableCell className="text-right tabular-nums">
                      <span className={c.restart_count > 0 ? 'text-amber-400' : 'text-muted-foreground'}>
                        {c.restart_count}
                      </span>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      {selectedContainer && (
        <Card>
          <CardHeader>
            <CardTitle>
              {t('mon.selectedContainer')}: {selectedContainer.container_name}
            </CardTitle>
            <CardDescription className="font-mono">{selectedContainer.container_id.slice(0, 12)}</CardDescription>
          </CardHeader>
          <CardContent className="grid grid-cols-1 gap-4 lg:grid-cols-2">
            <TelemetryAreaChart
              data={containerChartData}
              yUnit="%"
              series={[{ key: 'cpu_pct', label: 'CPU %', color: '#38bdf8', unit: '%' }]}
            />
            <TelemetryAreaChart
              data={containerChartData}
              yUnit=" MB"
              series={[{ key: 'mem_mb', label: lang === 'zh' ? '内存 (MB)' : 'Memory (MB)', color: '#a78bfa', unit: ' MB' }]}
            />
          </CardContent>
        </Card>
      )}

      {/* Traffic Quota Config Dialog */}
      <Dialog open={quotaOpen} onOpenChange={setQuotaOpen}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>{lang === 'zh' ? '配置服务器月流量配额' : 'Monthly Traffic Quota Settings'}</DialogTitle>
            <DialogDescription>
              {lang === 'zh'
                ? '设置当前服务器的月度流量上限、账单重置日和计费方向（设为 0 表示不限制，仅统计用量）。'
                : 'Configure monthly traffic allowance, billing cycle reset day, and counting direction (0 = unlimited).'}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleSaveQuota} className="space-y-4">
            <div className="space-y-1.5">
              <Label>{lang === 'zh' ? '月流量配额 (GB)' : 'Monthly Quota (GB)'}</Label>
              <Input
                type="number"
                min="0"
                step="any"
                value={quotaGB}
                onChange={(e) => setQuotaGB(e.target.value)}
                placeholder="1000"
              />
              <div className="flex flex-wrap gap-1.5 pt-0.5">
                {[0, 500, 1000, 2000, 5000].map((v) => (
                  <button
                    key={v}
                    type="button"
                    onClick={() => setQuotaGB(String(v))}
                    className="cursor-pointer rounded-md border border-border bg-secondary/50 px-2 py-0.5 font-mono text-[10px] text-muted-foreground hover:text-foreground"
                  >
                    {v === 0 ? (lang === 'zh' ? '不限制' : 'Unlimited') : v >= 1000 ? `${v / 1000} TB` : `${v} GB`}
                  </button>
                ))}
              </div>
            </div>

            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '账单重置日 (1-28)' : 'Billing Reset Day (1-28)'}</Label>
                <Input
                  type="number"
                  min="1"
                  max="28"
                  value={resetDay}
                  onChange={(e) => setResetDay(e.target.value)}
                />
              </div>

              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '流量计费方式' : 'Counting Mode'}</Label>
                <Select value={direction} onValueChange={setDirection}>
                  <SelectTrigger>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="both">{lang === 'zh' ? '双向合计 (入+出)' : 'Bidirectional (Rx+Tx)'}</SelectItem>
                    <SelectItem value="tx">{lang === 'zh' ? '仅出站 (Tx)' : 'Outbound only (Tx)'}</SelectItem>
                    <SelectItem value="rx">{lang === 'zh' ? '仅入站 (Rx)' : 'Inbound only (Rx)'}</SelectItem>
                    <SelectItem value="max">{lang === 'zh' ? '取单向较大值' : 'Max(Rx, Tx)'}</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>

            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setQuotaOpen(false)}>
                {lang === 'zh' ? '取消' : 'Cancel'}
              </Button>
              <Button type="submit" disabled={savingQuota}>
                {savingQuota && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {lang === 'zh' ? '保存配置' : 'Save'}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  )
}
