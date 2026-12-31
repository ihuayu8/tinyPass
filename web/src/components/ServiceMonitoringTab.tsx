import React, { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { Activity, Cpu, HardDrive, Network, Settings2 } from 'lucide-react'
import { api, type AppMetric, type ContainerMetric, type RequestSample } from '@/lib/api'
import { formatBytes, formatRate } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { Badge, Card, CardContent, CardDescription, CardHeader, CardTitle, StatusDot } from '@/components/ui/primitives'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/overlays'
import { StatusStackedChart, TelemetryAreaChart } from '@/components/Charts'

const ranges = ['15m', '1h', '6h', '24h', '7d', '30d'] as const

function aggregateServiceContainers(list: ContainerMetric[]): ContainerMetric | undefined {
  if (!list || list.length === 0) return undefined
  const running = list.filter((c) => c.status === 'running')
  const chosen = running.length > 0 ? running : list
  if (chosen.length === 1) return chosen[0]
  const base = { ...chosen[0] }
  let cpu = 0
  let mem = 0
  let memLimit = 0
  let netRx = 0
  let netTx = 0
  let blkR = 0
  let blkW = 0
  let pids = 0
  let restarts = 0
  for (const c of chosen) {
    cpu += c.cpu_pct || 0
    mem += c.mem_bytes || 0
    memLimit += c.mem_limit_bytes || 0
    netRx += c.net_rx_bps || 0
    netTx += c.net_tx_bps || 0
    blkR += c.block_read_bps || 0
    blkW += c.block_write_bps || 0
    pids += c.pids || 0
    restarts += c.restart_count || 0
  }
  base.cpu_pct = Number(cpu.toFixed(2))
  base.mem_bytes = mem
  base.mem_limit_bytes = memLimit
  base.mem_pct = memLimit > 0 ? Number(((mem / memLimit) * 100).toFixed(2)) : base.mem_pct
  base.net_rx_bps = Number(netRx.toFixed(2))
  base.net_tx_bps = Number(netTx.toFixed(2))
  base.block_read_bps = Number(blkR.toFixed(2))
  base.block_write_bps = Number(blkW.toFixed(2))
  base.pids = pids
  base.restart_count = restarts
  return base
}

interface ServiceMonitoringTabProps {
  serviceId: string
  memLimitMB: number
  liveContainer?: ContainerMetric
  liveApp?: AppMetric
  wsConnected?: boolean
  onLatestContainer?: (m?: ContainerMetric) => void
}

export function ServiceMonitoringTab({
  serviceId,
  memLimitMB,
  liveContainer,
  liveApp,
  wsConnected,
  onLatestContainer,
}: ServiceMonitoringTabProps) {
  const { lang, t } = useI18n()
  const [range, setRange] = useState<string>('1h')
  const [retentionDays, setRetentionDays] = useState<number>(7)
  const [containerSeries, setContainerSeries] = useState<ContainerMetric[]>([])
  const [appSeries, setAppSeries] = useState<AppMetric[]>([])
  const [samples, setSamples] = useState<RequestSample[]>([])

  const load = async (r: string) => {
    try {
      const [cm, am] = await Promise.all([
        api.containerMetrics({ service_id: serviceId, range: r }),
        api.appMetrics({ service_id: serviceId, range: r }),
      ])
      const liveAgg = aggregateServiceContainers(cm.containers ?? [])
      let series = cm.series ?? []
      if (series.length === 0 && liveAgg) {
        series = [liveAgg]
      }
      setContainerSeries(series)
      setAppSeries(am.series ?? [])
      setSamples(am.samples ?? [])
      if (onLatestContainer) {
        onLatestContainer(liveAgg ?? series[series.length - 1])
      }
    } catch {}
  }

  useEffect(() => {
    api.getSystemSettings().then((s) => setRetentionDays(s.metrics_retention_days || 7)).catch(() => {})
  }, [])

  useEffect(() => {
    load(range)
  }, [serviceId, range])

  // Append live container & app metrics pushed over Service WebSocket when viewing 15m/1h
  useEffect(() => {
    if ((range !== '15m' && range !== '1h') || !liveContainer) return
    setContainerSeries((prev) => {
      if (prev.length > 0 && prev[prev.length - 1].ts_sec === liveContainer.ts_sec) {
        return [...prev.slice(0, -1), liveContainer]
      }
      return [...prev.slice(-179), liveContainer]
    })
  }, [liveContainer, range])

  useEffect(() => {
    if ((range !== '15m' && range !== '1h') || !liveApp) return
    setAppSeries((prev) => {
      if (prev.length > 0 && prev[prev.length - 1].ts_sec === liveApp.ts_sec) {
        return [...prev.slice(0, -1), liveApp]
      }
      return [...prev.slice(-179), liveApp]
    })
  }, [liveApp, range])

  // Refresh slow/5xx samples periodically when viewing live window (lightweight fallback when WS is reconnecting)
  useEffect(() => {
    if (range !== '15m' && range !== '1h') return
    if (wsConnected) return
    const poll = setInterval(() => {
      load(range)
    }, 10000)
    return () => clearInterval(poll)
  }, [serviceId, range, wsConnected])

  // Enrich series with memory MB for crystal-clear Y axis
  const chartData = useMemo(
    () =>
      containerSeries.map((pt) => ({
        ...pt,
        mem_mb: Number((pt.mem_bytes / 1024 / 1024).toFixed(2)),
      })),
    [containerSeries],
  )

  const latest = containerSeries[containerSeries.length - 1]
  const peakCPU = useMemo(() => containerSeries.reduce((m, p) => Math.max(m, p.cpu_pct), 0), [containerSeries])
  const peakMemBytes = useMemo(() => containerSeries.reduce((m, p) => Math.max(m, p.mem_bytes), 0), [containerSeries])

  return (
    <div className="space-y-4">
      {/* Time Range Filter + Retention Notice */}
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-border bg-card/70 px-3 py-2.5 sm:px-4">
        <div className="flex items-center gap-2.5 text-xs">
          <Badge variant={wsConnected ? 'success' : 'warning'} className="font-mono text-[10px]">
            <StatusDot status={wsConnected ? 'online' : 'warning'} />{' '}
            {range === '15m' || range === '1h'
              ? lang === 'zh'
                ? 'WebSocket 实时推送'
                : 'WS LIVE'
              : range}
          </Badge>
          <span className="text-muted-foreground">
            {lang === 'zh' ? `历史监控数据保留 ${retentionDays} 天` : `Retention: ${retentionDays} days`}
          </span>
          <Link to="/settings" className="inline-flex items-center gap-1 text-sky-400 hover:underline">
            <Settings2 className="h-3 w-3" /> {lang === 'zh' ? '修改保留天数' : 'Configure'}
          </Link>
        </div>

        <div className="no-scrollbar inline-flex max-w-full overflow-x-auto rounded-lg border border-border bg-secondary/60 p-0.5">
          {ranges.map((r) => (
            <button
              key={r}
              onClick={() => setRange(r)}
              className={`rounded-md px-2.5 py-1 text-[11px] font-mono transition-colors cursor-pointer ${
                range === r ? 'bg-background text-foreground shadow-xs' : 'text-muted-foreground hover:text-foreground'
              }`}
            >
              {r}
            </button>
          ))}
        </div>
      </div>

      {/* 4 Dedicated Container Charts: CPU / Memory / Network / Disk I/O */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        {/* 1. CPU Monitoring */}
        <Card>
          <CardHeader className="flex flex-row items-start justify-between space-y-0 pb-3">
            <div>
              <CardTitle className="flex items-center gap-2">
                <Cpu className="h-4 w-4 text-sky-400" />
                {lang === 'zh' ? 'CPU 使用率监控' : 'CPU Utilization'}
              </CardTitle>
              <CardDescription>{lang === 'zh' ? 'Swarm 容器处理器实时占用百分比' : 'Container CPU usage percentage'}</CardDescription>
            </div>
            <div className="text-right font-mono tabular-nums">
              <div className="text-sm font-semibold text-sky-400">{(latest?.cpu_pct ?? 0).toFixed(1)}%</div>
              <div className="text-[10px] text-muted-foreground">{lang === 'zh' ? '峰值' : 'Peak'} {peakCPU.toFixed(1)}%</div>
            </div>
          </CardHeader>
          <CardContent>
            <TelemetryAreaChart
              data={chartData}
              yUnit="%"
              series={[{ key: 'cpu_pct', label: 'CPU %', color: '#38bdf8', unit: '%' }]}
            />
          </CardContent>
        </Card>

        {/* 2. Memory Monitoring */}
        <Card>
          <CardHeader className="flex flex-row items-start justify-between space-y-0 pb-3">
            <div>
              <CardTitle className="flex items-center gap-2">
                <Activity className="h-4 w-4 text-violet-400" />
                {lang === 'zh' ? '内存使用监控' : 'Memory Usage'}
              </CardTitle>
              <CardDescription>
                {lang === 'zh' ? '实际工作集内存 (Working Set MB)' : 'Container working set memory (MB)'}
                {memLimitMB > 0 ? ` · ${lang === 'zh' ? '上限' : 'Limit'} ${memLimitMB} MB` : ''}
              </CardDescription>
            </div>
            <div className="text-right font-mono tabular-nums">
              <div className="text-sm font-semibold text-violet-400">{formatBytes(latest?.mem_bytes)}</div>
              <div className="text-[10px] text-muted-foreground">{lang === 'zh' ? '峰值' : 'Peak'} {formatBytes(peakMemBytes)}</div>
            </div>
          </CardHeader>
          <CardContent>
            <TelemetryAreaChart
              data={chartData}
              yUnit=" MB"
              series={[{ key: 'mem_mb', label: lang === 'zh' ? '内存 (MB)' : 'Memory (MB)', color: '#a78bfa', unit: ' MB' }]}
            />
          </CardContent>
        </Card>

        {/* 3. Network I/O Monitoring */}
        <Card>
          <CardHeader className="flex flex-row items-start justify-between space-y-0 pb-3">
            <div>
              <CardTitle className="flex items-center gap-2">
                <Network className="h-4 w-4 text-emerald-400" />
                {lang === 'zh' ? '网络吞吐监控 (Rx / Tx)' : 'Network Throughput'}
              </CardTitle>
              <CardDescription>{lang === 'zh' ? '容器网卡实时入站与出站速率' : 'Container inbound and outbound rate'}</CardDescription>
            </div>
            <div className="text-right font-mono tabular-nums text-[11px]">
              <div className="text-emerald-400">↓ {formatRate(latest?.net_rx_bps)}</div>
              <div className="text-sky-400">↑ {formatRate(latest?.net_tx_bps)}</div>
            </div>
          </CardHeader>
          <CardContent>
            <TelemetryAreaChart
              data={chartData}
              valueFormatter={(v) => formatRate(v)}
              series={[
                { key: 'net_rx_bps', label: lang === 'zh' ? '入站 Rx' : 'Inbound Rx', color: '#10b981' },
                { key: 'net_tx_bps', label: lang === 'zh' ? '出站 Tx' : 'Outbound Tx', color: '#38bdf8' },
              ]}
            />
          </CardContent>
        </Card>

        {/* 4. Disk Block I/O Monitoring */}
        <Card>
          <CardHeader className="flex flex-row items-start justify-between space-y-0 pb-3">
            <div>
              <CardTitle className="flex items-center gap-2">
                <HardDrive className="h-4 w-4 text-amber-400" />
                {lang === 'zh' ? '磁盘 I/O 监控 (Read / Write)' : 'Disk Block I/O'}
              </CardTitle>
              <CardDescription>{lang === 'zh' ? '容器块设备实时读写吞吐速率' : 'Container block device read/write rate'}</CardDescription>
            </div>
            <div className="text-right font-mono tabular-nums text-[11px]">
              <div className="text-amber-400">R {formatRate(latest?.block_read_bps)}</div>
              <div className="text-pink-400">W {formatRate(latest?.block_write_bps)}</div>
            </div>
          </CardHeader>
          <CardContent>
            <TelemetryAreaChart
              data={chartData}
              valueFormatter={(v) => formatRate(v)}
              series={[
                { key: 'block_read_bps', label: lang === 'zh' ? '磁盘读' : 'Disk Read', color: '#f59e0b' },
                { key: 'block_write_bps', label: lang === 'zh' ? '磁盘写' : 'Disk Write', color: '#ec4899' },
              ]}
            />
          </CardContent>
        </Card>
      </div>

      {/* Application L7 Telemetry Section */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle>{t('svc.appLatency')}</CardTitle>
            <CardDescription>{t('svc.appLatencyDesc')}</CardDescription>
          </CardHeader>
          <CardContent>
            <TelemetryAreaChart
              data={appSeries}
              yUnit="ms"
              series={[
                { key: 'latency_p50_ms', label: 'P50', color: '#10b981', unit: 'ms' },
                { key: 'latency_p95_ms', label: 'P95', color: '#f59e0b', unit: 'ms' },
                { key: 'latency_p99_ms', label: 'P99', color: '#f43f5e', unit: 'ms' },
              ]}
            />
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>{t('svc.httpStatus')}</CardTitle>
            <CardDescription>{t('svc.httpStatusDesc')}</CardDescription>
          </CardHeader>
          <CardContent>
            <StatusStackedChart data={appSeries} />
          </CardContent>
        </Card>
      </div>

      <Card>
        <CardHeader>
          <CardTitle>{t('svc.slowSamples')}</CardTitle>
          <CardDescription>{t('svc.slowSamplesDesc')}</CardDescription>
        </CardHeader>
        <CardContent>
          {samples.length === 0 ? (
            <div className="py-8 text-center text-xs font-mono text-muted-foreground">{t('svc.noSamples')}</div>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t('mon.colReq')}</TableHead>
                  <TableHead>{t('common.status')}</TableHead>
                  <TableHead className="text-right">{t('mon.colLatency')}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {samples.slice(0, 10).map((s, idx) => (
                  <TableRow key={idx} className="font-mono">
                    <TableCell className="max-w-[260px] truncate">
                      <span className="text-muted-foreground mr-1.5">{s.method}</span>
                      {s.path}
                    </TableCell>
                    <TableCell>
                      <Badge variant={s.status >= 500 ? 'destructive' : 'warning'}>{s.status}</Badge>
                    </TableCell>
                    <TableCell className="text-right tabular-nums">{s.latency_ms.toFixed(0)}ms</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>
    </div>
  )
}
