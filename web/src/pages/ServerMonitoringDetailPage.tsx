import React, { useEffect, useMemo, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { toast } from 'sonner'
import {
  Activity,
  ArrowLeft,
  Box,
  Cpu,
  Crown,
  HardDrive,
  Loader2,
  Network,
  RefreshCw,
  Server,
  TriangleAlert,
} from 'lucide-react'
import {
  api,
  type ContainerMetric,
  type HostMetric,
  type ServerMonitorItem,
} from '@/lib/api'
import { formatBytes, formatRate, formatRelativeTime, formatUptime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import {
  Badge,
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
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
} from '@/components/ui/overlays'
import { TelemetryAreaChart } from '@/components/Charts'

const RANGES = ['15m', '1h', '6h', '24h', '7d', '30d'] as const

export function ServerMonitoringDetailPage() {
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
  const [selectedContainerId, setSelectedContainerId] = useState<string>('')
  const [containerSeries, setContainerSeries] = useState<ContainerMetric[]>([])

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

  const latestHost = hostSeries[hostSeries.length - 1] ?? server?.live_metrics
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
            <div className="text-[10px] text-muted-foreground pt-1">
              {containers.filter((c) => c.status === 'running').length}/{containers.length} {t('nodes.containers')} · Kernel {server?.system_info.kernel || '—'}
            </div>
          </CardContent>
        </Card>
      </div>

      {/* 4 Host Telemetry Area Charts */}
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
            <CardTitle>{t('mon.netTrend')}</CardTitle>
            <CardDescription>{t('mon.netTrendDesc')}</CardDescription>
          </CardHeader>
          <CardContent>
            <TelemetryAreaChart
              data={hostSeries}
              valueFormatter={(v) => formatRate(v)}
              series={[
                { key: 'net_rx_bps', label: lang === 'zh' ? '入站 Rx' : 'Inbound Rx', color: '#10b981' },
                { key: 'net_tx_bps', label: lang === 'zh' ? '出站 Tx' : 'Outbound Tx', color: '#38bdf8' },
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
    </div>
  )
}
