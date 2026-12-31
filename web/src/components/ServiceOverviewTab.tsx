import React, { useEffect, useState } from 'react'
import { toast } from 'sonner'
import {
  Box,
  Copy,
  Cpu,
  ExternalLink,
  Globe,
  HardDrive,
  Layers,
  Lock,
  Minus,
  Network,
  Plus,
  RefreshCw,
  Rocket,
  ScrollText,
  Server,
} from 'lucide-react'
import { api, type ContainerMetric, type Deployment, type NodeItem, type Service, type SwarmTask } from '@/lib/api'
import type { ServiceTasksPayload } from '@/lib/useServiceLiveWS'
import { formatBytes, formatRate, formatRelativeTime, taskNodeInfo } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { domainAddress, DomainLink, PublishedPortLink } from '@/components/ServiceLinks'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, MetricBar, StatusDot, Switch } from '@/components/ui/primitives'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/overlays'

// Docker Swarm task lifecycle states from initial creation up to running
// (plus Docker Compose active container states created / restarting / running).
const ACTIVE_TASK_STATES = new Set([
  'new',
  'allocated',
  'pending',
  'assigned',
  'accepted',
  'preparing',
  'ready',
  'starting',
  'running',
  'created',
  'restarting',
])

function isActiveTaskState(state?: string) {
  return ACTIVE_TASK_STATES.has((state ?? '').toLowerCase())
}

function TaskNode({ task, node, compose }: { task: SwarmTask; node?: NodeItem; compose: boolean }) {
  const { lang } = useI18n()
  const { name, ip } = taskNodeInfo(task, node, compose)
  const id = task.node_id?.slice(0, 12)
  return (
    <div className="max-w-40" title={[name, task.node_id, ip].filter(Boolean).join(' · ')}>
      <div className="truncate">{name || id || (lang === 'zh' ? '未分配' : 'Unassigned')}</div>
      <div className="truncate text-[10px] text-muted-foreground">{ip || (name && id)}</div>
    </div>
  )
}

function TaskStart({ value }: { value?: string }) {
  const { lang } = useI18n()
  const date = new Date(value ?? '')
  if (!(date.getTime() > 0)) return <span className="text-muted-foreground">—</span>
  return (
    <time dateTime={value} title={date.toLocaleString()}>
      {date.toLocaleString(lang === 'zh' ? 'zh-CN' : 'en-GB', { hour12: false })}
      <span className="block text-[10px] text-muted-foreground">{formatRelativeTime(Math.floor(date.getTime() / 1000), lang)}</span>
    </time>
  )
}

interface ServiceOverviewTabProps {
  svc: Service
  node?: NodeItem
  portHost: string
  deployments: Deployment[]
  latestContainer?: ContainerMetric
  tasksData?: ServiceTasksPayload | null
  wsConnected?: boolean
  onRefresh: () => void
  onRequestRefresh?: () => void
  onSwitchTab: (tab: string) => void
  onTaskLogs: (task: SwarmTask) => void
  onDeploy: () => void
}

export function ServiceOverviewTab({
  svc,
  node,
  portHost,
  deployments,
  latestContainer,
  tasksData,
  wsConnected,
  onRefresh,
  onRequestRefresh,
  onSwitchTab,
  onTaskLogs,
  onDeploy,
}: ServiceOverviewTabProps) {
  const { lang, statusLabel } = useI18n()
  const [fallbackTasksData, setFallbackTasksData] = useState<ServiceTasksPayload | null>(null)
  const [showAllTasks, setShowAllTasks] = useState(false)
  const [replicas, setReplicas] = useState(svc.replicas || 1)
  const [scaling, setScaling] = useState(false)
  const [loadingTasks, setLoadingTasks] = useState(false)

  const effectiveTasksData = tasksData ?? fallbackTasksData
  const swarmName = effectiveTasksData?.swarm_service_name ?? ''
  const dnsAliases = effectiveTasksData?.internal_dns_aliases ?? []
  const tasks = effectiveTasksData?.tasks ?? []
  const taskLogsSupported = !!effectiveTasksData?.task_logs_supported

  const loadTasks = async () => {
    if (wsConnected && onRequestRefresh) {
      setLoadingTasks(true)
      onRequestRefresh()
      window.setTimeout(() => setLoadingTasks(false), 400)
      return
    }
    setLoadingTasks(true)
    try {
      const res = await api.listServiceTasks(svc.id)
      setFallbackTasksData({
        swarm_service_name: res.swarm_service_name,
        internal_dns_aliases: res.internal_dns_aliases ?? [],
        replicas: res.replicas || svc.replicas || 1,
        tasks: res.tasks ?? [],
        task_logs_supported: !!res.task_logs_supported,
      })
      setReplicas(res.replicas || svc.replicas || 1)
    } catch {
      setFallbackTasksData(null)
    } finally {
      setLoadingTasks(false)
    }
  }

  useEffect(() => {
    const nextRep = effectiveTasksData?.replicas || svc.replicas || 1
    setReplicas(nextRep)
  }, [effectiveTasksData?.replicas, svc.replicas])

  // Initial fallback load only when WebSocket hasn't delivered a snapshot yet.
  useEffect(() => {
    if (!tasksData) {
      void loadTasks()
    }
  }, [svc.id])

  const handleScale = async (next: number) => {
    if (next < 0 || next > 50 || scaling) return
    setScaling(true)
    try {
      await api.scaleService(svc.id, next)
      setReplicas(next)
      toast.success(lang === 'zh' ? `Swarm 副本数已调整为 ${next}` : `Scaled Swarm replicas to ${next}`)
      await loadTasks()
      onRefresh()
    } catch (err: any) {
      toast.error(err?.message || 'Scale failed')
    } finally {
      setScaling(false)
    }
  }

  const runningTasks = tasks.filter((t) => t.state === 'running').length
  const activeTasks = tasks.filter((t) => isActiveTaskState(t.state))
  const hiddenTasksCount = tasks.length - activeTasks.length
  const visibleTasks = showAllTasks ? tasks : activeTasks
  const latestDep = deployments[0]
  const totalMounts = (svc.volumes?.length ?? 0) + (svc.file_mounts?.length ?? 0)
  const isGlobalMode = svc.type !== 'compose' && svc.swarm_config?.mode === 'global'
  const constraintCount = svc.swarm_config?.constraints?.length ?? 0
  const spreadCount = svc.swarm_config?.preferences?.length ?? 0

  return (
    <div className="space-y-4">
      {/* Top 4-Card Bento Summary */}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
        <Card>
          <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
            <CardTitle className="text-xs text-muted-foreground">
              {svc.type === 'compose' ? 'Compose Stack' : lang === 'zh' ? 'Docker Swarm 副本' : 'Swarm Replicas'}
            </CardTitle>
            <Layers className="h-4 w-4 text-sky-400" />
          </CardHeader>
          <CardContent className="space-y-2.5">
            <div className="flex items-center justify-between">
              <div className="flex items-baseline gap-1.5 font-mono">
                <span className="text-2xl font-semibold tabular-nums">{runningTasks}</span>
                <span className="text-sm text-muted-foreground">
                  / {svc.type === 'compose' || isGlobalMode ? Math.max(activeTasks.length, runningTasks) : replicas}
                </span>
              </div>
              {svc.type !== 'compose' && (
                isGlobalMode ? (
                  <Badge variant="info" className="font-mono text-[10px]">
                    {lang === 'zh' ? 'Global 全局' : 'Global'}
                  </Badge>
                ) : (
                  <div className="inline-flex items-center rounded-md border border-border bg-secondary/50">
                    <Button
                      size="icon"
                      variant="ghost"
                      className="h-7 w-7"
                      disabled={scaling || replicas <= 0}
                      onClick={() => handleScale(replicas - 1)}
                    >
                      <Minus className="h-3 w-3" />
                    </Button>
                    <span className="px-2 font-mono text-xs tabular-nums">{replicas}</span>
                    <Button
                      size="icon"
                      variant="ghost"
                      className="h-7 w-7"
                      disabled={scaling || replicas >= 50}
                      onClick={() => handleScale(replicas + 1)}
                    >
                      <Plus className="h-3 w-3" />
                    </Button>
                  </div>
                )
              )}
            </div>
            <div className="flex items-center justify-between text-[11px] font-mono text-muted-foreground">
              <span>{lang === 'zh' ? '更新策略：' : 'Order: '}{svc.update_order || 'start-first'}</span>
              <Badge variant={svc.status === 'running' ? 'success' : 'secondary'} className="text-[10px]">
                {statusLabel(svc.status)}
              </Badge>
            </div>
          </CardContent>
        </Card>

        <Card className="cursor-pointer hover:border-foreground/25" onClick={() => onSwitchTab('monitoring')}>
          <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
            <CardTitle className="text-xs text-muted-foreground">{lang === 'zh' ? '实时算力占用' : 'Live Compute'}</CardTitle>
            <Cpu className="h-4 w-4 text-violet-400" />
          </CardHeader>
          <CardContent className="space-y-2 text-xs font-mono tabular-nums">
            <div className="flex justify-between">
              <span className="text-muted-foreground">CPU</span>
              <span className="text-sky-400">{(latestContainer?.cpu_pct ?? 0).toFixed(1)}%</span>
            </div>
            <MetricBar value={latestContainer?.cpu_pct ?? 0} color="sky" />
            <div className="flex justify-between pt-0.5">
              <span className="text-muted-foreground">{lang === 'zh' ? '内存' : 'RAM'}</span>
              <span>
                {formatBytes(latestContainer?.mem_bytes)}
                {svc.mem_limit_mb > 0 ? ` / ${svc.mem_limit_mb} MB` : ''}
              </span>
            </div>
            <MetricBar value={latestContainer?.mem_pct ?? 0} color="violet" />
          </CardContent>
        </Card>

        <Card className="cursor-pointer hover:border-foreground/25" onClick={() => onSwitchTab('monitoring')}>
          <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
            <CardTitle className="text-xs text-muted-foreground">{lang === 'zh' ? '网络与磁盘 I/O' : 'Network & Disk I/O'}</CardTitle>
            <Network className="h-4 w-4 text-emerald-400" />
          </CardHeader>
          <CardContent className="space-y-2 text-xs font-mono tabular-nums">
            <div className="flex justify-between">
              <span className="text-muted-foreground">{lang === 'zh' ? '网络 Rx / Tx' : 'Net Rx / Tx'}</span>
              <span>↓ {formatRate(latestContainer?.net_rx_bps)}</span>
            </div>
            <div className="flex justify-between text-muted-foreground">
              <span>{lang === 'zh' ? '出站发送' : 'Outbound'}</span>
              <span className="text-foreground">↑ {formatRate(latestContainer?.net_tx_bps)}</span>
            </div>
            <div className="flex justify-between pt-1 border-t border-border/60">
              <span className="text-muted-foreground">{lang === 'zh' ? '磁盘读 / 写' : 'Disk R / W'}</span>
              <span>{formatRate((latestContainer?.block_read_bps ?? 0) + (latestContainer?.block_write_bps ?? 0))}</span>
            </div>
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="pb-2 flex flex-row items-center justify-between space-y-0">
            <CardTitle className="text-xs text-muted-foreground">{lang === 'zh' ? '最近部署版本' : 'Latest Deployment'}</CardTitle>
            <Rocket className="h-4 w-4 text-amber-400" />
          </CardHeader>
          <CardContent className="space-y-2">
            {latestDep ? (
              <>
                <div className="flex items-center justify-between">
                  <Badge variant={latestDep.status === 'success' ? 'success' : latestDep.status === 'failed' ? 'destructive' : 'warning'}>
                    <StatusDot status={latestDep.status} /> {statusLabel(latestDep.status)}
                  </Badge>
                  <span className="text-[11px] font-mono text-muted-foreground">
                    {formatRelativeTime(latestDep.started_at, lang)}
                  </span>
                </div>
                <div className="truncate font-mono text-[11px] text-muted-foreground" title={latestDep.image_tag}>
                  {latestDep.commit_sha || latestDep.image_tag || latestDep.trigger_type}
                </div>
                <Button size="sm" variant="outline" className="h-7 w-full text-[11px]" onClick={() => onSwitchTab('deployments')}>
                  {lang === 'zh' ? '查看构建日志' : 'View Build Logs'}
                </Button>
              </>
            ) : (
              <div className="space-y-2">
                <div className="text-xs text-muted-foreground">{lang === 'zh' ? '尚未部署过该服务' : 'Not deployed yet'}</div>
                <Button size="sm" className="h-7 w-full text-[11px]" onClick={onDeploy}>
                  <Rocket className="h-3 w-3" /> {lang === 'zh' ? '立即首次部署' : 'Deploy Now'}
                </Button>
              </div>
            )}
          </CardContent>
        </Card>
      </div>

      {/* Swarm Replicas / Tasks Table */}
      <Card>
        <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
          <div>
            <CardTitle className="flex items-center gap-2">
              <Box className="h-4 w-4 text-sky-400" />
              {lang === 'zh' ? 'Docker Swarm 副本任务状态 (Tasks)' : 'Docker Swarm Replica Tasks'}
            </CardTitle>
            <CardDescription className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 font-mono">
              <span className="break-all">Service: {swarmName || '—'}</span>
              {swarmName && (
                <button
                  onClick={() => {
                    navigator.clipboard.writeText(swarmName)
                    toast.success(lang === 'zh' ? 'Swarm 服务名已复制' : 'Swarm service name copied')
                  }}
                  className="inline-flex items-center text-muted-foreground hover:text-foreground cursor-pointer"
                >
                  <Copy className="h-3 w-3" />
                </button>
              )}
              <span>·</span>
              <span>
                {lang === 'zh' ? '内网 DNS 别名：' : 'Internal DNS: '}
                {dnsAliases[0] || svc.name.toLowerCase().replace(/[^a-z0-9._-]+/g, '-').replace(/^[-.]+|[-.]+$/g, '') || 'svc'}
              </span>
            </CardDescription>
          </div>
          <div className="flex flex-wrap items-center gap-3">
            <label className="flex cursor-pointer select-none items-center gap-2 text-xs text-muted-foreground">
              <Switch checked={showAllTasks} onCheckedChange={setShowAllTasks} />
              <span>
                {lang === 'zh' ? '展示全部' : 'Show all'}
                {hiddenTasksCount > 0 && !showAllTasks ? ` (+${hiddenTasksCount})` : ''}
              </span>
            </label>
            <Button size="sm" variant="outline" onClick={loadTasks} disabled={loadingTasks}>
              <RefreshCw className={`h-3.5 w-3.5 ${loadingTasks ? 'animate-spin' : ''}`} />
              {lang === 'zh' ? '刷新状态' : 'Refresh'}
            </Button>
          </div>
        </CardHeader>
        <CardContent>
          {visibleTasks.length === 0 ? (
            <div className="py-10 text-center text-xs font-mono text-muted-foreground">
              {hiddenTasksCount > 0
                ? lang === 'zh'
                  ? `当前没有启动中或运行中的任务（已隐藏 ${hiddenTasksCount} 条其他状态任务），开启「展示全部」可查看。`
                  : `No starting or running tasks (${hiddenTasksCount} other task(s) hidden). Enable “Show all” to view them.`
                : lang === 'zh'
                  ? '暂无 Swarm 任务实例，点击右上角「部署」创建 Docker Swarm 服务。'
                  : 'No Swarm tasks scheduled yet. Click Deploy to start.'}
            </div>
          ) : (
            <><div className="text-xs text-muted-foreground mb-2">
              {svc.type !== 'compose' && (
                isGlobalMode
                  ? `${lang === 'zh' ? '本次发布运行节点数 (Global)' : 'Current release running nodes (Global)'}: ${new Set(visibleTasks.filter((t) => t.deployment_id === svc.current_deployment_id && t.state === 'running' && t.desired_state === 'running').map((t) => t.node_id || t.id)).size} · ${lang === 'zh' ? '运行不代表 HTTP 就绪' : 'Running does not imply HTTP readiness'}`
                  : `${lang === 'zh' ? '本次发布运行副本' : 'Current release running slots'}: ${new Set(visibleTasks.filter((t) => t.deployment_id === svc.current_deployment_id && t.state === 'running' && t.desired_state === 'running').map((t) => t.slot)).size}/${svc.replicas} · ${lang === 'zh' ? '运行不代表 HTTP 就绪' : 'Running does not imply HTTP readiness'}`
              )}
            </div><Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{lang === 'zh' ? '槽位' : 'Slot'}</TableHead>
                  <TableHead>Task / Container ID</TableHead>
                  <TableHead>{lang === 'zh' ? '所在节点' : 'Node'}</TableHead>
                  <TableHead>{lang === 'zh' ? '启动时间' : 'Started'}</TableHead>
                  <TableHead>{lang === 'zh' ? '镜像' : 'Image'}</TableHead>
                  <TableHead>{lang === 'zh' ? '当前状态' : 'State'}</TableHead>
                  <TableHead>{lang === 'zh' ? '期望状态' : 'Desired'}</TableHead>
                  <TableHead>{lang === 'zh' ? '调度信息 / 错误' : 'Message'}</TableHead>
                  {taskLogsSupported && <TableHead className="text-right">{lang === 'zh' ? '日志' : 'Logs'}</TableHead>}
                </TableRow>
              </TableHeader>
              <TableBody>
                {visibleTasks.map((t) => (
                  <TableRow key={t.id} className="font-mono">
                    <TableCell>#{t.slot || 1}{t.sub_service && <div>{t.sub_service}</div>}{t.health && <div className="text-xs text-muted-foreground">{t.health}</div>}</TableCell>
                    <TableCell>
                      <div className="text-foreground">{t.id.slice(0, 12)}</div>
                      {t.container_id && (
                        <div className="text-[10px] text-muted-foreground">ctn:{t.container_id.slice(0, 12)}</div>
                      )}
                    </TableCell>
                    <TableCell><TaskNode task={t} node={node} compose={svc.type === 'compose'} /></TableCell>
                    <TableCell className="whitespace-nowrap"><TaskStart value={t.started_at} /></TableCell>
                    <TableCell title={t.image} className="max-w-[152px] truncate text-muted-foreground">{t.image}</TableCell>
                    <TableCell>
                      <Badge
                        variant={
                          t.state === 'running'
                            ? 'success'
                            : t.state === 'failed' || t.state === 'rejected'
                              ? 'destructive'
                              : isActiveTaskState(t.state)
                                ? 'info'
                                : 'secondary'
                        }
                      >
                        <StatusDot status={t.state} pulse={t.state === 'running'} /> {t.state}
                      </Badge>
                    </TableCell>
                    <TableCell className="text-muted-foreground">{t.desired_state}</TableCell>
                    <TableCell className="max-w-[180px] truncate" title={t.err || t.message}>
                      {t.err ? <span className="text-rose-400">{t.err}</span> : <span className="text-muted-foreground">{t.message || '—'}</span>}
                    </TableCell>
                    {taskLogsSupported && (
                      <TableCell className="text-right">
                        <Button variant="ghost" size="icon" className="h-7 w-7" onClick={() => onTaskLogs(t)}
                          title={lang === 'zh' ? '查看该任务的实时日志' : 'View task logs'}
                          aria-label={lang === 'zh' ? `查看任务 ${t.id.slice(0, 12)} 的日志` : `Logs for task ${t.id.slice(0, 12)}`}>
                          <ScrollText />
                        </Button>
                      </TableCell>
                    )}
                  </TableRow>
                ))}
              </TableBody>
            </Table></>
          )}
        </CardContent>
      </Card>

      {/* Bottom: Networking & Configuration Spec Overview */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-2">
            <div className="min-w-0">
              <CardTitle className="flex items-center gap-2">
                <Globe className="h-4 w-4 text-sky-400" />
                {lang === 'zh' ? '访问入口（域名与端口）' : 'Access Endpoints (Domains & Ports)'}
              </CardTitle>
              <CardDescription>{lang === 'zh' ? '已绑定的反代域名与 Swarm 端口映射' : 'Bound reverse-proxy domains and published ports'}</CardDescription>
            </div>
            <Button size="sm" variant="ghost" onClick={() => onSwitchTab('network')}>
              {lang === 'zh' ? '管理' : 'Manage'}
            </Button>
          </CardHeader>
          <CardContent className="space-y-3 text-xs font-mono">
            {svc.domains && svc.domains.length > 0 ? (
              <div className="space-y-1.5">
                {svc.domains.map((d) => (
                  <DomainLink
                    key={d.id}
                    domain={d}
                    publicIP={portHost}
                    ports={svc.ports}
                    className="flex items-center justify-between gap-2 rounded-md border border-border/60 bg-secondary/40 px-3 py-2 transition-colors hover:border-sky-400/50"
                  >
                    <span className="flex min-w-0 items-center gap-2 text-sky-400">
                      {d.https_enabled ? <Lock className="h-3 w-3 shrink-0 text-emerald-400" /> : <Globe className="h-3 w-3 shrink-0" />}
                      <span className="truncate">{domainAddress(d)}</span>
                    </span>
                    <span className="flex shrink-0 items-center gap-1.5 text-muted-foreground">
                      :{d.target_port} <ExternalLink className="h-3 w-3" />
                    </span>
                  </DomainLink>
                ))}
              </div>
            ) : (
              <div className="text-muted-foreground">{lang === 'zh' ? '未配置域名路由' : 'No domains configured'}</div>
            )}

            {svc.ports && svc.ports.length > 0 && (
              <div className="flex flex-wrap gap-1.5 pt-2 border-t border-border/60">
                {svc.ports.map((p, i) => (
                  <Badge key={i} variant="secondary" className="font-mono text-[11px]">
                    <PublishedPortLink host={portHost} port={p}>
                      {p.host_port || 'auto'} → {p.container_port}/{p.protocol || 'tcp'} ({p.publish_mode || 'ingress'})
                    </PublishedPortLink>
                  </Badge>
                ))}
              </div>
            )}
          </CardContent>
        </Card>

        <Card>
          <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-2">
            <div className="min-w-0">
              <CardTitle className="flex items-center gap-2">
                <HardDrive className="h-4 w-4 text-amber-400" />
                {lang === 'zh' ? '规格与持久化挂载摘要' : 'Spec & Storage Summary'}
              </CardTitle>
              <CardDescription>{lang === 'zh' ? '节点调度、镜像来源、资源配额与数据卷' : 'Placement, source, limits, and volumes'}</CardDescription>
            </div>
            <Button size="sm" variant="ghost" onClick={() => onSwitchTab('config')}>
              {lang === 'zh' ? '编辑配置' : 'Edit Config'}
            </Button>
          </CardHeader>
          <CardContent className="grid grid-cols-2 gap-3 text-xs font-mono">
            <div className="min-w-0 rounded-md bg-secondary/40 p-2.5">
              <div className="text-[10px] text-muted-foreground uppercase">{lang === 'zh' ? '部署节点' : 'Node'}</div>
              <div className="mt-1 flex items-center gap-1.5 truncate"><Server className="h-3 w-3" /> {svc.node_name || svc.node_id}</div>
            </div>
            <div className="min-w-0 rounded-md bg-secondary/40 p-2.5">
              <div className="text-[10px] text-muted-foreground uppercase">{lang === 'zh' ? '源码 / 镜像' : 'Source'}</div>
              <div className="mt-1 truncate" title={svc.image || svc.git_url}>{svc.image || svc.git_url || 'Compose YAML'}</div>
            </div>
            <div className="min-w-0 rounded-md bg-secondary/40 p-2.5">
              <div className="text-[10px] text-muted-foreground uppercase">{lang === 'zh' ? '资源上限' : 'Limits'}</div>
              <div className="mt-1">
                CPU: {svc.cpu_limit > 0 ? `${svc.cpu_limit}c` : '∞'} · RAM: {svc.mem_limit_mb > 0 ? `${svc.mem_limit_mb}MB` : '∞'}
              </div>
            </div>
            <div className="min-w-0 rounded-md bg-secondary/40 p-2.5">
              <div className="text-[10px] text-muted-foreground uppercase">{lang === 'zh' ? '挂载卷 / 配置文件' : 'Mounts'}</div>
              <div className="mt-1">
                {totalMounts} {lang === 'zh' ? '项持久化挂载' : 'mounts'} ({svc.volumes?.length ?? 0} vol / {svc.file_mounts?.length ?? 0} file)
              </div>
            </div>
            {svc.type !== 'compose' && (
              <div
                className="col-span-2 flex flex-wrap items-center justify-between gap-2 rounded-md bg-secondary/40 p-2.5 cursor-pointer hover:bg-secondary/60 transition-colors"
                onClick={() => onSwitchTab('config:swarm')}
              >
                <div className="min-w-0">
                  <div className="text-[10px] text-muted-foreground uppercase">
                    {lang === 'zh' ? 'Swarm 调度策略' : 'Swarm Scheduling'}
                  </div>
                  <div className="mt-1 truncate text-[11px]">
                    {isGlobalMode ? 'Global' : 'Replicated'}
                    {' · '}
                    {constraintCount > 0
                      ? lang === 'zh'
                        ? `${constraintCount} 条节点约束`
                        : `${constraintCount} constraint(s)`
                      : lang === 'zh'
                        ? '集群自动调度'
                        : 'Auto placement'}
                    {spreadCount > 0 ? ` · ${spreadCount} spread` : ''}
                    {(svc.swarm_config?.max_replicas_per_node ?? 0) > 0
                      ? lang === 'zh'
                        ? ` · 每节点 ≤ ${svc.swarm_config?.max_replicas_per_node}`
                        : ` · max ${svc.swarm_config?.max_replicas_per_node}/node`
                      : ''}
                  </div>
                </div>
                <span className="text-[11px] text-sky-400 shrink-0">
                  {lang === 'zh' ? '调整调度 →' : 'Configure →'}
                </span>
              </div>
            )}
          </CardContent>
        </Card>
      </div>
    </div>
  )
}
