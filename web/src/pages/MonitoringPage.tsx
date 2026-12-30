import React, { useEffect, useMemo, useState } from 'react'
import { Activity, Box, Cpu, Globe, HardDrive, Network, Server } from 'lucide-react'
import {
  api,
  type AppMetric,
  type ContainerMetric,
  type Domain,
  type HostMetric,
  type NodeItem,
  type RequestSample,
  type UptimeCheck,
} from '@/lib/api'
import { formatBytes, formatRate, formatRelativeTime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { Badge, Card, CardContent, CardDescription, CardHeader, CardTitle, MetricBar, StatusDot } from '@/components/ui/primitives'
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

const ranges = ['15m', '1h', '6h', '24h', '7d', '30d'] as const

export function MonitoringPage() {
  const { lang, t, statusLabel } = useI18n()
  const [nodes, setNodes] = useState<NodeItem[]>([])
  const [selectedNode, setSelectedNode] = useState<string>('')
  const [range, setRange] = useState<string>('1h')

  const [hostSeries, setHostSeries] = useState<HostMetric[]>([])
  const [containers, setContainers] = useState<ContainerMetric[]>([])
  const [selectedContainerId, setSelectedContainerId] = useState<string>('')
  const [containerSeries, setContainerSeries] = useState<ContainerMetric[]>([])
  const [appSeries, setAppSeries] = useState<AppMetric[]>([])
  const [uptimeChecks, setUptimeChecks] = useState<UptimeCheck[]>([])
  const [samples, setSamples] = useState<RequestSample[]>([])
  const [domains, setDomains] = useState<Domain[]>([])

  useEffect(() => {
    api.listNodes().then((list) => {
      setNodes(list)
      if (list.length > 0) setSelectedNode(list[0].id)
    })
  }, [])

  const fetchMetrics = async (nodeId: string, r: string) => {
    if (!nodeId) return
    try {
      const [hm, cm, am] = await Promise.all([
        api.hostMetrics(nodeId, r),
        api.containerMetrics({ node_id: nodeId, container_id: selectedContainerId || undefined, range: r }),
        api.appMetrics({ range: r }),
      ])
      setHostSeries(hm.points ?? [])
      setContainers(cm.containers ?? [])
      if (selectedContainerId) setContainerSeries(cm.series ?? [])
      setAppSeries(am.series ?? [])
      setUptimeChecks(am.uptime ?? [])
      setSamples(am.samples ?? [])
      setDomains(am.domains ?? [])
    } catch {}
  }

  useEffect(() => {
    if (selectedNode) fetchMetrics(selectedNode, range)
  }, [selectedNode, range, selectedContainerId])

  useEffect(() => {
    const es = new EventSource('/api/v1/monitoring/stream')
    es.addEventListener('metrics', (e) => {
      try {
        const snap = JSON.parse((e as MessageEvent).data)
        if (selectedNode && snap.hosts?.[selectedNode]) {
          const pt: HostMetric = snap.hosts[selectedNode]
          setHostSeries((prev) => {
            if (prev.length > 0 && prev[prev.length - 1].ts_sec === pt.ts_sec) return prev
            return [...prev.slice(-179), pt]
          })
        }
        if (snap.containers) {
          const filtered = selectedNode
            ? snap.containers.filter((c: ContainerMetric) => c.node_id === selectedNode)
            : snap.containers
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
        if (snap.samples) setSamples(snap.samples)
      } catch {}
    })
    return () => es.close()
  }, [selectedNode, selectedContainerId])

  const latestHost = hostSeries[hostSeries.length - 1]
  const activeNodeObj = nodes.find((n) => n.id === selectedNode)

  const appTotals = useMemo(() => {
    let req = 0
    let s5xx = 0
    let rps = 0
    let p95 = 0
    for (const a of appSeries) {
      req += a.req_count
      s5xx += a.status_5xx
      rps = a.rps
      p95 = a.latency_p95_ms
    }
    const errRate = req > 0 ? (s5xx / req) * 100 : 0
    return { req, s5xx, rps, p95, errRate }
  }, [appSeries])

  const uptimePct = useMemo(() => {
    if (uptimeChecks.length === 0) return null
    const okCount = uptimeChecks.filter((u) => u.ok).length
    return (okCount / uptimeChecks.length) * 100
  }, [uptimeChecks])

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <div className="flex items-center gap-2">
            <h1 className="text-xl font-semibold tracking-tight">{t('mon.title')}</h1>
            <Badge variant="success" className="font-mono text-[10px]">
              <StatusDot status="online" /> {t('mon.badge')}
            </Badge>
          </div>
          <p className="text-xs text-muted-foreground mt-1">{t('mon.subtitle')}</p>
        </div>

        <div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          <div className="w-full sm:w-48">
            <Select value={selectedNode} onValueChange={setSelectedNode}>
              <SelectTrigger className="h-8 text-xs">
                <SelectValue placeholder={t('project.selectServer')} />
              </SelectTrigger>
              <SelectContent>
                {nodes.map((n) => (
                  <SelectItem key={n.id} value={n.id}>
                    {n.name} ({statusLabel(n.mode)})
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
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
      </div>

      <Tabs defaultValue="server">
        <TabsList>
          <TabsTrigger value="server">
            <Server className="h-3.5 w-3.5" /> {t('mon.tabServer')}
          </TabsTrigger>
          <TabsTrigger value="container">
            <Box className="h-3.5 w-3.5" /> {t('mon.tabContainer')} ({containers.length})
          </TabsTrigger>
          <TabsTrigger value="application">
            <Globe className="h-3.5 w-3.5" /> {t('mon.tabApp')} ({domains.length})
          </TabsTrigger>
        </TabsList>

        <TabsContent value="server" className="space-y-4">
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
                  <span>Load: {(latestHost?.load1 ?? 0).toFixed(2)} / {(latestHost?.load5 ?? 0).toFixed(2)}</span>
                  <span>{activeNodeObj?.system_info.cpu_cores ?? '—'} {lang === 'zh' ? '核' : 'cores'}</span>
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
                  <span>{formatBytes(latestHost?.mem_used_bytes)} / {formatBytes(latestHost?.mem_total_bytes)}</span>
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
                  <span>{formatRate(latestHost?.disk_read_bps)} · {formatRate(latestHost?.disk_write_bps)}</span>
                </div>
                <div className="text-[10px] text-muted-foreground pt-1">
                  {activeNodeObj?.system_info.platform || 'Linux'} · {activeNodeObj?.public_ip || '—'}
                </div>
              </CardContent>
            </Card>
          </div>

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
        </TabsContent>

        <TabsContent value="container" className="space-y-4">
          <Card>
            <CardHeader>
              <CardTitle>{t('mon.containersTitle')}</CardTitle>
              <CardDescription>{t('mon.containersDesc')}</CardDescription>
            </CardHeader>
            <CardContent>
              {containers.length === 0 ? (
                <div className="py-12 text-center text-xs font-mono text-muted-foreground">{t('mon.noContainers')}</div>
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
                        onClick={() => setSelectedContainerId(c.container_id)}
                        className={`cursor-pointer font-mono ${selectedContainerId === c.container_id ? 'bg-accent/70' : ''}`}
                      >
                        <TableCell>
                          <div className="font-medium text-foreground">{c.container_name}</div>
                          <div className="text-[10px] text-muted-foreground truncate max-w-[200px]">{c.image}</div>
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

          {selectedContainerId && (
            <Card>
              <CardHeader>
                <CardTitle>{t('mon.selectedContainer')}</CardTitle>
                <CardDescription className="font-mono">{selectedContainerId.slice(0, 12)}</CardDescription>
              </CardHeader>
              <CardContent>
                <TelemetryAreaChart
                  data={containerSeries}
                  yUnit="%"
                  series={[
                    { key: 'cpu_pct', label: 'CPU %', color: '#38bdf8', unit: '%' },
                    { key: 'mem_pct', label: lang === 'zh' ? '内存 %' : 'Memory %', color: '#a78bfa', unit: '%' },
                  ]}
                />
              </CardContent>
            </Card>
          )}
        </TabsContent>

        <TabsContent value="application" className="space-y-4">
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
            <Card>
              <CardHeader className="pb-2">
                <CardTitle className="text-xs text-muted-foreground">{t('mon.appThroughput')}</CardTitle>
              </CardHeader>
              <CardContent>
                <div className="text-2xl font-semibold font-mono tabular-nums">{appTotals.rps.toFixed(1)} <span className="text-xs text-muted-foreground">req/s</span></div>
                <div className="text-[11px] font-mono text-muted-foreground mt-1">{t('mon.appTotalReqs')}{appTotals.req}</div>
              </CardContent>
            </Card>
            <Card>
              <CardHeader className="pb-2">
                <CardTitle className="text-xs text-muted-foreground">{t('mon.appP95')}</CardTitle>
              </CardHeader>
              <CardContent>
                <div className="text-2xl font-semibold font-mono tabular-nums">{appTotals.p95.toFixed(1)} <span className="text-xs text-muted-foreground">ms</span></div>
                <div className="text-[11px] font-mono text-muted-foreground mt-1">{t('mon.appP95Hint')}</div>
              </CardContent>
            </Card>
            <Card>
              <CardHeader className="pb-2">
                <CardTitle className="text-xs text-muted-foreground">{t('mon.app5xx')}</CardTitle>
              </CardHeader>
              <CardContent>
                <div className={`text-2xl font-semibold font-mono tabular-nums ${appTotals.errRate > 1 ? 'text-rose-400' : 'text-emerald-400'}`}>
                  {appTotals.errRate.toFixed(2)}%
                </div>
                <div className="text-[11px] font-mono text-muted-foreground mt-1">{appTotals.s5xx} {t('mon.app5xxCount')}</div>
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
                <div className="mt-2 flex items-center gap-0.5 h-3">
                  {uptimeChecks.slice(0, 32).reverse().map((u, i) => (
                    <div
                      key={i}
                      title={`${u.host || ''} · ${u.ok ? 'UP' : 'DOWN'} (${u.latency_ms}ms)`}
                      className={`h-full flex-1 rounded-[2px] ${u.ok ? 'bg-emerald-500/80' : 'bg-rose-500'}`}
                    />
                  ))}
                  {uptimeChecks.length === 0 && <span className="text-[11px] text-muted-foreground">{t('mon.appNoUptime')}</span>}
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
                <StatusStackedChart data={appSeries} height={220} />
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <CardTitle>{t('mon.appLatencyChart')}</CardTitle>
                <CardDescription>{t('mon.appLatencyDesc')}</CardDescription>
              </CardHeader>
              <CardContent>
                <TelemetryAreaChart
                  data={appSeries}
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
              {samples.length === 0 ? (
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
                    {samples.slice(0, 20).map((s, idx) => (
                      <TableRow key={idx} className="font-mono">
                        <TableCell className="text-muted-foreground">{formatRelativeTime(s.ts_sec, lang)}</TableCell>
                        <TableCell>{s.host}</TableCell>
                        <TableCell>
                          <span className="text-sky-400 mr-1.5">{s.method}</span>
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
        </TabsContent>
      </Tabs>
    </div>
  )
}
