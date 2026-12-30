import React, { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import {
  Activity,
  AlertTriangle,
  ArrowUpRight,
  Box,
  Cpu,
  Globe,
  HardDrive,
  Plus,
  Rocket,
  Server,
} from 'lucide-react'
import { api, type HostMetric, type OverviewResponse } from '@/lib/api'
import { formatBytes, formatRate, formatRelativeTime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, MetricBar, StatusDot } from '@/components/ui/primitives'
import { TelemetryAreaChart } from '@/components/Charts'

export function OverviewPage() {
  const { lang, t, statusLabel } = useI18n()
  const [data, setData] = useState<OverviewResponse | null>(null)
  const [hostSeries, setHostSeries] = useState<HostMetric[]>([])
  const [primaryNodeId, setPrimaryNodeId] = useState<string>('')

  const load = async () => {
    try {
      const ov = await api.overview()
      setData(ov)
      const firstNode = Object.keys(ov.live?.hosts ?? {})[0]
      if (firstNode) {
        setPrimaryNodeId(firstNode)
        const hm = await api.hostMetrics(firstNode, '1h')
        setHostSeries(hm.points)
      } else {
        setPrimaryNodeId('')
        setHostSeries([])
      }
    } catch {
      // ignore
    }
  }

  useEffect(() => {
    load()
    const es = new EventSource('/api/v1/monitoring/stream')
    es.addEventListener('metrics', (e) => {
      try {
        const snap = JSON.parse((e as MessageEvent).data)
        setData((prev) => (prev ? { ...prev, live: snap } : prev))
        setHostSeries((prev) => {
          const nid = Object.keys(snap.hosts ?? {})[0]
          if (!nid || !snap.hosts[nid]) return prev
          const pt = snap.hosts[nid]
          if (prev.length > 0 && prev[prev.length - 1].ts_sec === pt.ts_sec) return prev
          return [...prev.slice(-119), pt]
        })
      } catch {
        // ignore
      }
    })
    const timer = setInterval(load, 20000)
    return () => {
      es.close()
      clearInterval(timer)
    }
  }, [])

  const topContainers = useMemo(() => (data?.live?.containers ?? []).slice(0, 6), [data])
  const liveHost = primaryNodeId ? data?.live?.hosts?.[primaryNodeId] : undefined

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <div className="flex items-center gap-2">
            <h1 className="text-xl font-semibold tracking-tight">{t('overview.title')}</h1>
            <Badge variant="success" className="font-mono text-[10px]">
              <StatusDot status="online" /> {t('common.live')}
            </Badge>
          </div>
          <p className="text-xs text-muted-foreground mt-1">{t('overview.subtitle')}</p>
        </div>
        <div className="flex w-full items-center gap-2 sm:w-auto">
          <Button variant="outline" size="sm" asChild className="flex-1 sm:flex-none">
            <Link to="/nodes">
              <Server className="h-3.5 w-3.5" /> {t('overview.addServer')}
            </Link>
          </Button>
          <Button size="sm" asChild className="flex-1 sm:flex-none">
            <Link to="/projects">
              <Plus className="h-3.5 w-3.5" /> {t('overview.newDeploy')}
            </Link>
          </Button>
        </div>
      </div>

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <Card>
          <CardHeader className="flex flex-row items-center justify-between pb-2 space-y-0">
            <CardTitle className="text-xs font-medium text-muted-foreground">{t('overview.kpiNodes')}</CardTitle>
            <Server className="h-4 w-4 text-sky-400" />
          </CardHeader>
          <CardContent>
            <div className="flex items-baseline gap-2">
              <span className="text-2xl font-semibold font-mono tabular-nums">
                {data?.nodes_online ?? 0}
                <span className="text-sm text-muted-foreground font-normal">/{data?.nodes_total ?? 0}</span>
              </span>
              <Badge variant="success" className="text-[10px]">{t('common.online')}</Badge>
            </div>
            <p className="text-[11px] text-muted-foreground mt-2 font-mono">
              {data?.containers_running ?? 0} / {data?.containers_total ?? 0} {t('overview.kpiContainersActive')}
            </p>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="flex flex-row items-center justify-between pb-2 space-y-0">
            <CardTitle className="text-xs font-medium text-muted-foreground">{t('overview.kpiServices')}</CardTitle>
            <Box className="h-4 w-4 text-emerald-400" />
          </CardHeader>
          <CardContent>
            <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
              <span className="text-2xl font-semibold font-mono tabular-nums">
                {data?.services_running ?? 0}
                <span className="text-sm text-muted-foreground font-normal">/{data?.services_total ?? 0}</span>
              </span>
              <span className="text-xs text-muted-foreground">
                {t('overview.kpiInProjects')}{data?.projects_total ?? 0}
              </span>
            </div>
            <p className="text-[11px] text-muted-foreground mt-2">{t('overview.kpiServicesHint')}</p>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="flex flex-row items-center justify-between pb-2 space-y-0">
            <CardTitle className="text-xs font-medium text-muted-foreground">{t('overview.kpiCompute')}</CardTitle>
            <Cpu className="h-4 w-4 text-violet-400" />
          </CardHeader>
          <CardContent className="space-y-2">
            <div className="flex items-center justify-between text-xs font-mono tabular-nums">
              <span className="text-muted-foreground">{t('nodes.cpu')}</span>
              <span>{(liveHost?.cpu_pct ?? data?.fleet_cpu_pct ?? 0).toFixed(1)}%</span>
            </div>
            <MetricBar value={liveHost?.cpu_pct ?? data?.fleet_cpu_pct ?? 0} color="sky" />
            <div className="flex items-center justify-between text-xs font-mono tabular-nums pt-0.5">
              <span className="text-muted-foreground">{t('nodes.mem')}</span>
              <span>{(liveHost?.mem_pct ?? data?.fleet_mem_pct ?? 0).toFixed(1)}%</span>
            </div>
            <MetricBar value={liveHost?.mem_pct ?? data?.fleet_mem_pct ?? 0} color="violet" />
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="flex flex-row items-center justify-between pb-2 space-y-0">
            <CardTitle className="text-xs font-medium text-muted-foreground">{t('overview.kpiTraffic')}</CardTitle>
            <Globe className="h-4 w-4 text-amber-400" />
          </CardHeader>
          <CardContent>
            <div className="flex items-baseline gap-2">
              <span className="text-2xl font-semibold font-mono tabular-nums">
                {(data?.global_rps ?? 0).toFixed(1)}
              </span>
              <span className="text-xs text-muted-foreground font-mono">req/s</span>
            </div>
            <div className="flex items-center gap-3 mt-2 text-[11px] font-mono tabular-nums text-muted-foreground">
              <span>P95: {(data?.global_p95_ms ?? 0).toFixed(0)}ms</span>
              <span>·</span>
              <span className={(data?.global_err_rate ?? 0) > 1 ? 'text-rose-400' : 'text-emerald-400'}>
                5xx: {(data?.global_err_rate ?? 0).toFixed(1)}%
              </span>
            </div>
          </CardContent>
        </Card>
      </div>

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
        <Card className="lg:col-span-2">
          <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-2">
            <div className="min-w-0">
              <CardTitle>{t('overview.chartTitle')}</CardTitle>
              <CardDescription>{t('overview.chartDesc')}</CardDescription>
            </div>
            <Button variant="ghost" size="sm" asChild>
              <Link to="/monitoring">
                {t('overview.fullObs')} <ArrowUpRight className="h-3.5 w-3.5" />
              </Link>
            </Button>
          </CardHeader>
          <CardContent>
            <TelemetryAreaChart
              data={hostSeries}
              height={240}
              yDomain={[0, 100]}
              yUnit="%"
              series={[
                { key: 'cpu_pct', label: 'CPU %', color: '#38bdf8', unit: '%' },
                { key: 'mem_pct', label: lang === 'zh' ? '内存 %' : 'Memory %', color: '#a78bfa', unit: '%' },
                { key: 'disk_pct', label: lang === 'zh' ? '磁盘 %' : 'Disk %', color: '#f59e0b', unit: '%' },
              ]}
            />
            {liveHost && (
              <div className="mt-4 grid grid-cols-2 sm:grid-cols-4 gap-3 pt-3 border-t border-border/60 text-xs font-mono tabular-nums">
                <div>
                  <div className="text-[10px] uppercase text-muted-foreground">{t('overview.loadAvg')}</div>
                  <div className="mt-0.5">{liveHost.load1.toFixed(2)} / {liveHost.load5.toFixed(2)}</div>
                </div>
                <div>
                  <div className="text-[10px] uppercase text-muted-foreground">{t('overview.memory')}</div>
                  <div className="mt-0.5">{formatBytes(liveHost.mem_used_bytes)} / {formatBytes(liveHost.mem_total_bytes)}</div>
                </div>
                <div>
                  <div className="text-[10px] uppercase text-muted-foreground">{t('overview.networkIO')}</div>
                  <div className="mt-0.5">↓ {formatRate(liveHost.net_rx_bps)} · ↑ {formatRate(liveHost.net_tx_bps)}</div>
                </div>
                <div>
                  <div className="text-[10px] uppercase text-muted-foreground">{t('overview.diskRoot')}</div>
                  <div className="mt-0.5 flex items-center gap-1">
                    <HardDrive className="h-3 w-3 text-muted-foreground" />
                    {formatBytes(liveHost.disk_used_bytes)} ({liveHost.disk_pct.toFixed(0)}%)
                  </div>
                </div>
              </div>
            )}
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="flex flex-row items-center justify-between gap-2">
            <div className="min-w-0">
              <CardTitle>{t('overview.topContainers')}</CardTitle>
              <CardDescription>{t('overview.topContainersDesc')}</CardDescription>
            </div>
            <Activity className="h-4 w-4 text-muted-foreground" />
          </CardHeader>
          <CardContent>
            {topContainers.length === 0 ? (
              <div className="flex flex-col items-center justify-center py-10 text-center text-xs text-muted-foreground">
                <Box className="h-6 w-6 mb-2 opacity-40" />
                {t('overview.noContainers')}
              </div>
            ) : (
              <div className="space-y-3">
                {topContainers.map((c) => (
                  <div key={c.container_id} className="space-y-1.5 rounded-lg border border-border/60 bg-background/40 p-2.5">
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex items-center gap-2 min-w-0">
                        <StatusDot status={c.status} />
                        <span className="truncate text-xs font-medium font-mono">{c.container_name}</span>
                      </div>
                      <span className="text-[11px] font-mono tabular-nums text-sky-400 shrink-0">
                        {c.cpu_pct.toFixed(1)}% CPU
                      </span>
                    </div>
                    <div className="flex items-center justify-between text-[11px] font-mono text-muted-foreground">
                      <span className="truncate max-w-[140px]">{c.image}</span>
                      <span className="tabular-nums">{formatBytes(c.mem_bytes)}</span>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </CardContent>
        </Card>
      </div>

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader className="flex flex-row items-center justify-between gap-2">
            <div className="min-w-0">
              <CardTitle>{t('overview.recentDeploys')}</CardTitle>
              <CardDescription>{t('overview.recentDeploysDesc')}</CardDescription>
            </div>
            <Rocket className="h-4 w-4 text-muted-foreground" />
          </CardHeader>
          <CardContent>
            {!data?.recent_deployments?.length ? (
              <div className="py-8 text-center text-xs text-muted-foreground">{t('overview.noDeploys')}</div>
            ) : (
              <div className="divide-y divide-border/60">
                {data.recent_deployments.map((d) => (
                  <Link
                    key={d.id}
                    to={`/services/${d.service_id}`}
                    className="-mx-2 flex items-center justify-between gap-2 rounded-md px-2 py-2.5 text-xs transition-colors hover:bg-accent/40"
                  >
                    <div className="flex items-center gap-2.5 min-w-0">
                      <StatusDot status={d.status} />
                      <div className="min-w-0">
                        <div className="font-medium truncate">{d.service_name || d.service_id}</div>
                        <div className="text-[11px] text-muted-foreground font-mono truncate">
                          {d.image_tag || d.trigger_type} · {d.triggered_by}
                        </div>
                      </div>
                    </div>
                    <div className="flex items-center gap-2 shrink-0">
                      <Badge variant={d.status === 'success' ? 'success' : d.status === 'failed' ? 'destructive' : 'warning'}>
                        {statusLabel(d.status)}
                      </Badge>
                      <span className="hidden text-[11px] font-mono text-muted-foreground sm:inline">
                        {formatRelativeTime(d.started_at, lang)}
                      </span>
                    </div>
                  </Link>
                ))}
              </div>
            )}
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="flex flex-row items-center justify-between gap-2">
            <div className="min-w-0">
              <CardTitle>{t('overview.alertTimeline')}</CardTitle>
              <CardDescription>{t('overview.alertTimelineDesc')}</CardDescription>
            </div>
            <Button variant="ghost" size="sm" asChild>
              <Link to="/alerts">
                {t('overview.manageRules')} <ArrowUpRight className="h-3.5 w-3.5" />
              </Link>
            </Button>
          </CardHeader>
          <CardContent>
            {!data?.recent_alerts?.length ? (
              <div className="flex flex-col items-center justify-center py-8 text-center text-xs text-muted-foreground">
                <AlertTriangle className="h-5 w-5 mb-2 opacity-40" />
                {t('overview.noAlerts')}
              </div>
            ) : (
              <div className="divide-y divide-border/60">
                {data.recent_alerts.map((evt) => (
                  <div key={evt.id} className="flex items-start justify-between gap-3 py-2.5 text-xs">
                    <div className="space-y-0.5 min-w-0">
                      <div className="flex items-center gap-2">
                        <Badge variant="destructive" className="text-[10px]">{evt.scope}</Badge>
                        <span className="font-medium truncate">{evt.rule_name}</span>
                      </div>
                      <p className="text-[11px] text-muted-foreground">{evt.message}</p>
                    </div>
                    <span className="shrink-0 text-[11px] font-mono text-muted-foreground">
                      {formatRelativeTime(evt.created_at, lang)}
                    </span>
                  </div>
                ))}
              </div>
            )}
          </CardContent>
        </Card>
      </div>
    </div>
  )
}
