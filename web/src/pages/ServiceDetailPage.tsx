import React, { useEffect, useRef, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { toast } from 'sonner'
import {
  Activity,
  ArrowLeft,
  Clock,
  Database,
  ExternalLink,
  FolderOpen,
  Globe,
  HardDrive,
  History,
  LayoutDashboard,
  Lock,
  Play,
  RefreshCw,
  Rocket,
  RotateCcw,
  ScrollText,
  Server,
  Settings,
  Square,
  Terminal as TerminalIcon,
  Trash2,
  Wifi,
} from 'lucide-react'
import {
  api,
  type AppMetric,
  type ContainerMetric,
  type Deployment,
  type NodeItem,
  type Registry,
  type Service,
  type SwarmTask,
} from '@/lib/api'
import { useServiceLiveWS, type ServiceTasksPayload } from '@/lib/useServiceLiveWS'
import { formatRelativeTime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, StatusDot } from '@/components/ui/primitives'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/overlays'
import { ContainerTerminal } from '@/components/ContainerTerminal'
import { DatabaseBackupsPanel } from '@/components/DatabaseBackupsPanel'
import { DomainLink } from '@/components/ServiceLinks'
import { ServiceOverviewTab } from '@/components/ServiceOverviewTab'
import { ServiceLogsTab } from '@/components/ServiceLogsTab'
import { ServiceMonitoringTab } from '@/components/ServiceMonitoringTab'
import { ServiceNetworkTab } from '@/components/ServiceNetworkTab'
import { ServiceConfigTab } from '@/components/ServiceConfigTab'
import { ServiceCronJobsPanel } from '@/components/ServiceCronJobsPanel'
import { ServiceFilesTab } from '@/components/ServiceFilesTab'
import { AuditLogsPanel } from '@/components/AuditLogsPanel'

export function ServiceDetailPage({ canDiagnose }: { canDiagnose: boolean }) {
  const { id = '' } = useParams()
  const navigate = useNavigate()
  const { lang, t, statusLabel } = useI18n()

  const [tab, setTab] = useState('overview')
  const [svc, setSvc] = useState<Service | null>(null)
  const [nodes, setNodes] = useState<NodeItem[]>([])
  const [registries, setRegistries] = useState<Registry[]>([])
  const [deployments, setDeployments] = useState<Deployment[]>([])
  const [activeDepId, setActiveDepId] = useState('')
  const [buildLogs, setBuildLogs] = useState<string[]>([])
  const [logTarget, setLogTarget] = useState<{ serviceID: string; task: SwarmTask } | null>(null)
  const [latestContainer, setLatestContainer] = useState<ContainerMetric | undefined>()
  const [liveAppMetric, setLiveAppMetric] = useState<AppMetric | undefined>()
  const [tasksData, setTasksData] = useState<ServiceTasksPayload | null>(null)

  const buildLogEndRef = useRef<HTMLDivElement>(null)

  const { status: wsStatus, requestRefresh } = useServiceLiveWS(id, {
    onSnapshot: (snap) => {
      if (snap.service) setSvc(snap.service)
      if (snap.deployments) {
        setDeployments(snap.deployments)
        setActiveDepId((prev) => (prev || snap.deployments?.[0]?.id || ''))
      }
      if (snap.tasks_data) setTasksData(snap.tasks_data)
      if (snap.container_metric) setLatestContainer(snap.container_metric)
      if (snap.app_metric) setLiveAppMetric(snap.app_metric)
    },
    onService: (nextSvc) => setSvc(nextSvc),
    onDeployments: (deps) => {
      setDeployments(deps)
      setActiveDepId((prev) => (prev || deps[0]?.id || ''))
    },
    onTasks: (td) => setTasksData(td),
    onMetrics: (cm, am) => {
      if (cm) setLatestContainer(cm)
      if (am) setLiveAppMetric(am)
    },
  })

  const loadMetadata = async () => {
    try {
      const [nodeList, regs] = await Promise.all([
        api.listNodes().catch(() => [] as NodeItem[]),
        api.listRegistries().catch(() => [] as Registry[]),
      ])
      setNodes(nodeList)
      setRegistries(regs)
    } catch {}
  }

  const loadAll = async () => {
    // Trigger immediate WS push if connected, while keeping REST refresh reliable for metadata & fallback
    requestRefresh()
    try {
      const [s, deps, nodeList, regs, cm] = await Promise.all([
        api.getService(id),
        api.listServiceDeployments(id),
        api.listNodes().catch(() => [] as NodeItem[]),
        api.listRegistries().catch(() => [] as Registry[]),
        api.containerMetrics({ service_id: id, range: '15m' }).catch(() => ({ containers: [], series: [] })),
      ])
      setSvc(s)
      setDeployments(deps)
      setNodes(nodeList)
      setRegistries(regs)
      const latest = cm.containers?.[0] ?? cm.series?.[cm.series.length - 1]
      if (latest) setLatestContainer(latest)
      if (!activeDepId && deps.length > 0) setActiveDepId(deps[0].id)
    } catch (err: any) {
      toast.error(err?.message || 'Load failed')
    }
  }

  useEffect(() => {
    setTasksData(null)
    setLatestContainer(undefined)
    setLiveAppMetric(undefined)
    loadAll()
    loadMetadata()
  }, [id])

  // Stream build logs for active deployment
  useEffect(() => {
    if (!activeDepId) return
    setBuildLogs([])
    const es = new EventSource(`/api/v1/deployments/${activeDepId}/logs/stream`)
    es.addEventListener('log', (e) => {
      try {
        const d = JSON.parse((e as MessageEvent).data)
        if (d.line) setBuildLogs((prev) => [...prev.slice(-1000), d.line])
      } catch {}
    })
    es.addEventListener('done', () => {
      es.close()
      loadAll()
    })
    return () => es.close()
  }, [activeDepId])

  useEffect(() => {
    buildLogEndRef.current?.scrollIntoView({ behavior: 'smooth' })
  }, [buildLogs])

  const handleDeploy = async () => {
    try {
      const dep = await api.deployService(id)
      toast.success(lang === 'zh' ? '已启动 Docker Swarm 部署流程' : 'Swarm deployment started')
      setActiveDepId(dep.id)
      setTab('deployments')
      await loadAll()
    } catch (err: any) {
      toast.error(err?.message || 'Deploy failed')
    }
  }

  const handleRollback = async (deploymentId?: string) => {
    if (!confirm(lang === 'zh' ? '确定回滚到该历史镜像版本？' : 'Roll back to this historical image?')) return
    try {
      const dep = await api.rollbackService(id, deploymentId)
      toast.success(lang === 'zh' ? '已触发 Swarm 零停机回滚' : 'Swarm rollback triggered')
      setActiveDepId(dep.id)
      setTab('deployments')
      await loadAll()
    } catch (err: any) {
      toast.error(err?.message || 'Rollback failed')
    }
  }

  const handleAction = async (action: 'start' | 'stop' | 'restart') => {
    try {
      await api.serviceAction(id, action)
      toast.success(lang === 'zh' ? '操作执行成功' : `Service ${action} succeeded`)
      await loadAll()
    } catch (err: any) {
      toast.error(err?.message || 'Action failed')
    }
  }

  const handleDeleteService = async () => {
    if (!svc || !confirm(`${t('svc.confirmDelete')} (${svc.name})`)) return
    try {
      await api.deleteService(svc.id)
      toast.success(lang === 'zh' ? '服务已删除' : 'Service deleted')
      navigate(`/projects/${svc.project_id}`)
    } catch (err: any) {
      toast.error(err?.message || 'Delete failed')
    }
  }

  if (!svc) {
    return <div className="py-12 text-center text-xs font-mono text-muted-foreground">{t('common.loading')}</div>
  }

  const node = nodes.find((n) => n.id === svc.node_id)
  const portHost = node?.public_ip ?? ''

  const handleCancelDeploy = async (depId: string) => {
    try {
      await api.cancelDeployment(depId)
      toast.success(lang === 'zh' ? '部署任务已取消' : 'Deployment cancelled')
      await loadAll()
    } catch (err: any) {
      toast.error(err?.message || 'Cancel failed')
    }
  }

  return (
    <div className="space-y-6">
      {/* Top Service Header */}
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-1.5">
          <Link to={`/projects/${svc.project_id}`} className="inline-flex items-center gap-1.5 text-xs text-muted-foreground hover:text-foreground">
            <ArrowLeft className="h-3.5 w-3.5" /> {t('svc.backToProject')}
          </Link>
          <div className="flex flex-wrap items-center gap-2.5">
            <StatusDot status={svc.status} />
            <h1 className="text-xl font-semibold tracking-tight">{svc.name}</h1>
            <Badge variant="outline" className="font-mono text-[10px]">
              {svc.type === 'compose' ? 'compose' : 'docker-swarm'}
            </Badge>
            <Badge variant="secondary" className="font-mono text-[10px]">
              <Server className="h-3 w-3" /> {svc.node_name || svc.node_id}
              {portHost && <span className="font-mono">{portHost}</span>}
            </Badge>
            <Badge variant={svc.status === 'running' ? 'success' : svc.status === 'error' ? 'destructive' : 'secondary'}>
              {statusLabel(svc.status)}
            </Badge>
            {svc.type !== 'compose' && (
              <Badge variant="info" className="font-mono text-[10px]">
                {svc.replicas || 1} {lang === 'zh' ? '副本' : 'replicas'}
              </Badge>
            )}
            <Badge
              variant={wsStatus === 'connected' ? 'success' : 'warning'}
              className="font-mono text-[10px]"
              title={
                wsStatus === 'connected'
                  ? lang === 'zh'
                    ? 'WebSocket 实时同步已连接'
                    : 'WebSocket live sync connected'
                  : lang === 'zh'
                    ? '正在连接/重连 WebSocket 实时通道'
                    : 'Connecting to WebSocket live channel'
              }
            >
              <Wifi className="h-2.5 w-2.5" />
              {wsStatus === 'connected'
                ? lang === 'zh'
                  ? 'WS 实时'
                  : 'WS Live'
                : lang === 'zh'
                  ? '连接中...'
                  : 'Syncing...'}
            </Badge>
          </div>
          {svc.domains && svc.domains.length > 0 && (
            <div className="flex flex-wrap items-center gap-2 pt-1">
              {svc.domains.map((d) => (
                <DomainLink
                  key={d.id}
                  domain={d}
                  publicIP={portHost}
                  ports={svc.ports}
                  className="inline-flex items-center gap-1.5 rounded-md border border-border bg-secondary/60 px-2 py-0.5 text-[11px] font-mono text-sky-400 hover:border-sky-400/50 transition-colors"
                >
                  {d.https_enabled ? <Lock className="h-3 w-3 text-emerald-400" /> : <Globe className="h-3 w-3" />}
                  {d.host}
                  <ExternalLink className="h-2.5 w-2.5 opacity-70" />
                </DomainLink>
              ))}
            </div>
          )}
        </div>

        <div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          <Button size="sm" onClick={handleDeploy}>
            <Rocket className="h-3.5 w-3.5" /> {t('project.deploy')}
          </Button>
          {svc.type === 'app' && (
            <Button size="sm" variant="outline" onClick={() => handleRollback()}>
              <RotateCcw className="h-3.5 w-3.5" /> {lang === 'zh' ? '回滚' : 'Rollback'}
            </Button>
          )}
          <Button size="sm" variant="outline" onClick={() => handleAction('start')}>
            <Play className="h-3.5 w-3.5" /> {t('svc.start')}
          </Button>
          <Button size="sm" variant="outline" onClick={() => handleAction('restart')}>
            <RefreshCw className="h-3.5 w-3.5" /> {t('svc.restart')}
          </Button>
          <Button size="sm" variant="outline" onClick={() => handleAction('stop')}>
            <Square className="h-3.5 w-3.5" /> {t('svc.stop')}
          </Button>
          <Button size="icon" variant="ghost" className="text-rose-400" onClick={handleDeleteService}>
            <Trash2 className="h-4 w-4" />
          </Button>
        </div>
      </div>

      {/* Main Workbench Tabs */}
      <Tabs value={tab} onValueChange={(next) => { setLogTarget(null); setTab(next) }}>
        <TabsList className="h-9 flex-nowrap sm:h-auto sm:flex-wrap">
          <TabsTrigger value="overview">
            <LayoutDashboard className="h-3.5 w-3.5" /> {lang === 'zh' ? '概览' : 'Overview'}
          </TabsTrigger>
          <TabsTrigger value="monitoring">
            <Activity className="h-3.5 w-3.5" /> {t('svc.tabMonitoring')}
          </TabsTrigger>
          <TabsTrigger value="deployments">
            <History className="h-3.5 w-3.5" /> {t('svc.tabDeployments')} ({deployments.length})
          </TabsTrigger>
          <TabsTrigger value="logs">
            <TerminalIcon className="h-3.5 w-3.5" /> {t('svc.tabLogs')}
          </TabsTrigger>
          <TabsTrigger value="terminal">
            <TerminalIcon className="h-3.5 w-3.5 text-emerald-400" /> {lang === 'zh' ? '交互终端' : 'Terminal'}
          </TabsTrigger>
          <TabsTrigger value="files">
            <FolderOpen className="h-3.5 w-3.5 text-amber-400" /> {lang === 'zh' ? '文件管理' : 'Files'}
          </TabsTrigger>
          <TabsTrigger value="backups">
            {svc.type === 'database' ? (
              <Database className="h-3.5 w-3.5 text-sky-400" />
            ) : (
              <HardDrive className="h-3.5 w-3.5 text-sky-400" />
            )}
            {svc.type === 'database'
              ? lang === 'zh'
                ? '连接与备份'
                : 'DB & Backups'
              : lang === 'zh'
                ? '数据卷备份'
                : 'Volume Backups'}
          </TabsTrigger>
          <TabsTrigger value="network">
            <Globe className="h-3.5 w-3.5" /> {lang === 'zh' ? '域名与端口' : 'Domains & Ports'} ({(svc.domains?.length ?? 0) + (svc.ports?.length ?? 0)})
          </TabsTrigger>
          <TabsTrigger value="config">
            <Settings className="h-3.5 w-3.5" /> {t('svc.tabConfig')}
          </TabsTrigger>
          <TabsTrigger value="cron">
            <Clock className="h-3.5 w-3.5 text-amber-400" /> {lang === 'zh' ? '定时任务' : 'Cron Jobs'}
          </TabsTrigger>
          <TabsTrigger value="audit">
            <ScrollText className="h-3.5 w-3.5" /> {lang === 'zh' ? '审计记录' : 'Audit'}
          </TabsTrigger>
        </TabsList>

        <TabsContent value="overview">
          <ServiceOverviewTab
            svc={svc}
            node={node}
            portHost={portHost}
            deployments={deployments}
            latestContainer={latestContainer}
            tasksData={tasksData}
            wsConnected={wsStatus === 'connected'}
            onRefresh={loadAll}
            onRequestRefresh={() => {
              if (!requestRefresh()) loadAll()
            }}
            onSwitchTab={setTab}
            onTaskLogs={(task) => {
              setLogTarget({ serviceID: svc.id, task })
              setTab('logs')
            }}
            onDeploy={handleDeploy}
          />
        </TabsContent>

        <TabsContent value="monitoring">
          <ServiceMonitoringTab
            serviceId={svc.id}
            memLimitMB={svc.mem_limit_mb}
            liveContainer={latestContainer}
            liveApp={liveAppMetric}
            wsConnected={wsStatus === 'connected'}
            onLatestContainer={setLatestContainer}
          />
        </TabsContent>

        <TabsContent value="deployments">
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
            <Card>
              <CardHeader>
                <CardTitle>{t('svc.deployHistory')}</CardTitle>
                <CardDescription>{t('svc.deployHistoryDesc')}</CardDescription>
              </CardHeader>
              <CardContent className="space-y-2">
                {deployments.length === 0 ? (
                  <div className="py-8 text-center text-xs text-muted-foreground">{t('svc.noDeployments')}</div>
                ) : (
                  deployments.map((d) => (
                    <div
                      key={d.id}
                      onClick={() => setActiveDepId(d.id)}
                      className={`w-full rounded-lg border p-3 text-left text-xs transition-colors cursor-pointer ${
                        activeDepId === d.id ? 'border-foreground/40 bg-accent' : 'border-border/60 hover:bg-accent/40'
                      }`}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="flex items-center gap-2 font-mono font-medium">
                          <StatusDot status={d.status} />
                          {d.id.slice(-8)}
                          {d.trigger_type === 'rollback' && (
                            <Badge variant="outline" className="text-[9px] px-1">rollback</Badge>
                          )}
                        </span>
                        <div className="flex items-center gap-1.5">
                          {(d.status === 'queued' || d.status === 'building') && (
                            <Button
                              size="sm"
                              variant="ghost"
                              className="h-6 px-1.5 text-[10px] text-rose-400 hover:text-rose-300"
                              onClick={(e) => {
                                e.stopPropagation()
                                handleCancelDeploy(d.id)
                              }}
                            >
                              <Square className="h-2.5 w-2.5" /> {lang === 'zh' ? '取消' : 'Cancel'}
                            </Button>
                          )}
                          {svc.type === 'app' && d.status === 'success' && d.image_tag && d.id !== svc.current_deployment_id && (
                            <Button
                              size="sm"
                              variant="ghost"
                              className="h-6 px-1.5 text-[10px]"
                              onClick={(e) => {
                                e.stopPropagation()
                                handleRollback(d.id)
                              }}
                            >
                              <RotateCcw className="h-3 w-3" /> {lang === 'zh' ? '回滚' : 'Rollback'}
                            </Button>
                          )}
                          <Badge variant={d.status === 'success' ? 'success' : d.status === 'failed' ? 'destructive' : 'warning'}>
                            {statusLabel(d.status)}
                          </Badge>
                        </div>
                      </div>
                      <div className="mt-1.5 flex items-center justify-between text-[11px] font-mono text-muted-foreground">
                        <span className="truncate">{d.commit_sha || d.image_tag || d.trigger_type}</span>
                        <span>{formatRelativeTime(d.started_at, lang)}</span>
                      </div>
                    </div>
                  ))
                )}
              </CardContent>
            </Card>

            <Card className="lg:col-span-2">
              <CardHeader>
                <CardTitle>{t('svc.buildConsole')}</CardTitle>
                <CardDescription className="font-mono">
                  {activeDepId ? `Deployment ${activeDepId}` : t('svc.selectDeployment')}
                </CardDescription>
              </CardHeader>
              <CardContent>
                <div className="h-[300px] overflow-y-auto rounded-lg border border-border bg-[#06070a] p-3 font-mono text-[11px] leading-relaxed text-zinc-200 sm:h-[420px] sm:p-4">
                  {buildLogs.length === 0 ? (
                    <span className="text-zinc-500">{t('svc.noBuildLogs')}</span>
                  ) : (
                    buildLogs.map((line, i) => (
                      <div
                        key={i}
                        className={`whitespace-pre-wrap break-all ${
                          line.includes('ERROR') ? 'text-rose-400' : line.includes('==>') ? 'text-sky-400 font-medium' : ''
                        }`}
                      >
                        {line}
                      </div>
                    ))
                  )}
                  <div ref={buildLogEndRef} />
                </div>
              </CardContent>
            </Card>
          </div>
        </TabsContent>

        <TabsContent value="logs">
          <ServiceLogsTab key={svc.id} svc={svc} node={node} initialTask={logTarget?.serviceID === svc.id ? logTarget.task : undefined} />
        </TabsContent>

        <TabsContent value="terminal">
          <Card>
            <CardHeader>
              <CardTitle>{lang === 'zh' ? 'Web Terminal 容器交互终端' : 'Interactive Container Web Terminal'}</CardTitle>
              <CardDescription>
                {lang === 'zh'
                  ? '基于 WebSocket + Docker PTY Exec 自动连接当前运行的 Swarm 副本容器，支持本地与远端 Agent。'
                  : 'Real-time PTY shell automatically attaching to the active Swarm task container.'}
              </CardDescription>
            </CardHeader>
            <CardContent>
              <ContainerTerminal serviceId={svc.id} isCompose={svc.type === 'compose'} />
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="files">
          <ServiceFilesTab svc={svc} />
        </TabsContent>

        <TabsContent value="backups">
          <DatabaseBackupsPanel svc={svc} onOpenConfig={() => setTab('config')} />
        </TabsContent>

        <TabsContent value="network">
          <ServiceNetworkTab svc={svc} diagnosticNode={canDiagnose ? node : undefined} portHost={portHost} onReload={loadAll} onDeploy={handleDeploy} />
        </TabsContent>

        <TabsContent value="config">
          <ServiceConfigTab
            svc={svc}
            registries={registries}
            nodes={nodes}
            onReload={loadAll}
            onDeploy={handleDeploy}
          />
        </TabsContent>

        <TabsContent value="cron">
          <ServiceCronJobsPanel projectId={svc.project_id} serviceId={svc.id} />
        </TabsContent>

        <TabsContent value="audit">
          <AuditLogsPanel lockedResourceType="service" lockedResourceId={svc.id} compact />
        </TabsContent>
      </Tabs>
    </div>
  )
}
