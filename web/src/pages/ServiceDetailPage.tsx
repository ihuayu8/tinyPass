import React, { useEffect, useRef, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { toast } from 'sonner'
import {
  Activity,
  ArrowLeft,
  Database,
  ExternalLink,
  Globe,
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
} from 'lucide-react'
import {
  api,
  type ContainerMetric,
  type Deployment,
  type NodeItem,
  type Registry,
  type Service,
} from '@/lib/api'
import { formatRelativeTime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Input, StatusDot } from '@/components/ui/primitives'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/overlays'
import { ContainerTerminal } from '@/components/ContainerTerminal'
import { DatabaseBackupsPanel } from '@/components/DatabaseBackupsPanel'
import { DomainLink } from '@/components/ServiceLinks'
import { ServiceOverviewTab } from '@/components/ServiceOverviewTab'
import { ServiceMonitoringTab } from '@/components/ServiceMonitoringTab'
import { ServiceNetworkTab } from '@/components/ServiceNetworkTab'
import { ServiceConfigTab } from '@/components/ServiceConfigTab'
import { AuditLogsPanel } from '@/components/AuditLogsPanel'

export function ServiceDetailPage() {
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
  const [runtimeLogs, setRuntimeLogs] = useState<string[]>([])
  const [logSearch, setLogSearch] = useState('')
  const [latestContainer, setLatestContainer] = useState<ContainerMetric | undefined>()

  const buildLogEndRef = useRef<HTMLDivElement>(null)
  const runtimeLogEndRef = useRef<HTMLDivElement>(null)

  const loadAll = async () => {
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
      setLatestContainer(cm.containers?.[0] ?? cm.series?.[cm.series.length - 1])
      if (!activeDepId && deps.length > 0) setActiveDepId(deps[0].id)
    } catch (err: any) {
      toast.error(err?.message || 'Load failed')
    }
  }

  useEffect(() => {
    loadAll()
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

  // Stream Swarm service runtime logs when Logs tab is open
  useEffect(() => {
    if (tab !== 'logs' || !id) return
    setRuntimeLogs([])
    const es = new EventSource(`/api/v1/services/${id}/logs/stream?tail=200`)
    es.addEventListener('log', (e) => {
      try {
        const d = JSON.parse((e as MessageEvent).data)
        if (d.line) setRuntimeLogs((prev) => [...prev.slice(-1500), d.line])
      } catch {}
    })
    es.addEventListener('error', (e) => {
      try {
        const d = JSON.parse((e as MessageEvent).data)
        if (d.error) setRuntimeLogs((prev) => [...prev, `[stream error] ${d.error}`])
      } catch {}
    })
    return () => es.close()
  }, [tab, id])

  useEffect(() => {
    runtimeLogEndRef.current?.scrollIntoView({ behavior: 'smooth' })
  }, [runtimeLogs])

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
  const filteredLogs = logSearch
    ? runtimeLogs.filter((l) => l.toLowerCase().includes(logSearch.toLowerCase()))
    : runtimeLogs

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
      <Tabs value={tab} onValueChange={setTab}>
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
          {svc.type === 'database' && (
            <TabsTrigger value="backups">
              <Database className="h-3.5 w-3.5 text-sky-400" /> {lang === 'zh' ? '连接与备份' : 'DB & Backups'}
            </TabsTrigger>
          )}
          <TabsTrigger value="network">
            <Globe className="h-3.5 w-3.5" /> {lang === 'zh' ? '域名与端口' : 'Domains & Ports'} ({(svc.domains?.length ?? 0) + (svc.ports?.length ?? 0)})
          </TabsTrigger>
          <TabsTrigger value="config">
            <Settings className="h-3.5 w-3.5" /> {t('svc.tabConfig')}
          </TabsTrigger>
          <TabsTrigger value="audit">
            <ScrollText className="h-3.5 w-3.5" /> {lang === 'zh' ? '审计记录' : 'Audit'}
          </TabsTrigger>
        </TabsList>

        <TabsContent value="overview">
          <ServiceOverviewTab
            svc={svc}
            portHost={portHost}
            deployments={deployments}
            latestContainer={latestContainer}
            onRefresh={loadAll}
            onSwitchTab={setTab}
            onDeploy={handleDeploy}
          />
        </TabsContent>

        <TabsContent value="monitoring">
          <ServiceMonitoringTab
            serviceId={svc.id}
            memLimitMB={svc.mem_limit_mb}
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
          <Card>
            <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-3">
              <div>
                <CardTitle className="flex items-center gap-2">
                  <StatusDot status={tab === 'logs' ? 'online' : 'stopped'} />
                  {t('svc.liveLogs')}
                </CardTitle>
                <CardDescription>{lang === 'zh' ? '实时聚合拉取 Docker Swarm 全部副本的 stdout / stderr 日志流' : t('svc.liveLogsDesc')}</CardDescription>
              </div>
              <div className="flex w-full items-center gap-2 sm:w-auto">
                <Input
                  placeholder={t('svc.filterLogs')}
                  className="h-9 min-w-0 flex-1 font-mono text-xs sm:h-8 sm:w-52 sm:flex-none"
                  value={logSearch}
                  onChange={(e) => setLogSearch(e.target.value)}
                />
                <Button size="sm" variant="outline" onClick={() => setRuntimeLogs([])}>
                  {t('common.clear')}
                </Button>
              </div>
            </CardHeader>
            <CardContent>
              <div className="h-[340px] overflow-y-auto rounded-lg border border-border bg-[#06070a] p-3 font-mono text-[11px] leading-relaxed text-zinc-200 sm:h-[460px] sm:p-4">
                {filteredLogs.length === 0 ? (
                  <span className="text-zinc-500">{t('svc.waitingLogs')}</span>
                ) : (
                  filteredLogs.map((line, idx) => (
                    <div key={idx} className="whitespace-pre-wrap break-all hover:bg-white/5 px-1 rounded">
                      {line}
                    </div>
                  ))
                )}
                <div ref={runtimeLogEndRef} />
              </div>
            </CardContent>
          </Card>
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

        {svc.type === 'database' && (
          <TabsContent value="backups">
            <DatabaseBackupsPanel svc={svc} />
          </TabsContent>
        )}

        <TabsContent value="network">
          <ServiceNetworkTab svc={svc} portHost={portHost} onReload={loadAll} onDeploy={handleDeploy} />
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

        <TabsContent value="audit">
          <AuditLogsPanel lockedResourceType="service" lockedResourceId={svc.id} compact />
        </TabsContent>
      </Tabs>
    </div>
  )
}
