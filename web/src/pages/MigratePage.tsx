import React, { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { toast } from 'sonner'
import {
  ArrowRight,
  ArrowRightLeft,
  Box,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  FolderPlus,
  Info,
  Layers,
  Loader2,
  Network,
  Plus,
  RefreshCw,
  Rocket,
  Server,
  ShieldAlert,
  TriangleAlert,
  XCircle,
} from 'lucide-react'
import {
  api,
  type DiscoveredApp,
  type MigrateImportResult,
  type NodeItem,
  type Project,
  type ScannedNodeSummary,
} from '@/lib/api'
import { cn } from '@/lib/utils'
import { useI18n, type TranslationKey } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, Input, StatusDot } from '@/components/ui/primitives'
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
} from '@/components/ui/overlays'

const KIND_META: Record<string, { icon: React.ComponentType<{ className?: string }>; tone: string }> = {
  compose: { icon: Layers, tone: 'border-emerald-500/25 bg-emerald-500/10 text-emerald-500 dark:text-emerald-400' },
  container: { icon: Box, tone: 'border-sky-500/25 bg-sky-500/10 text-sky-500 dark:text-sky-400' },
  swarm: { icon: Network, tone: 'border-violet-500/25 bg-violet-500/10 text-violet-500 dark:text-violet-400' },
}

function InfoField({ label, value, mono }: { label: string; value: string; mono?: boolean }) {
  return (
    <div className="min-w-0 space-y-1">
      <div className="text-[10px] font-medium uppercase tracking-wider text-muted-foreground">{label}</div>
      <div className={cn('break-all text-xs leading-relaxed', mono && 'font-mono')}>{value || '—'}</div>
    </div>
  )
}

function appStatusMeta(status: string): { variant: 'success' | 'warning' | 'secondary'; labelKey: TranslationKey } {
  if (status === 'running') return { variant: 'success', labelKey: 'common.running' }
  if (status === 'partial') return { variant: 'warning', labelKey: 'migrate.statusPartial' }
  return { variant: 'secondary', labelKey: 'common.stopped' }
}

export function MigratePage() {
  const { lang, t } = useI18n()
  const [nodes, setNodes] = useState<NodeItem[]>([])
  const [nodesLoaded, setNodesLoaded] = useState(false)
  const [projects, setProjects] = useState<Project[]>([])
  const [nodeId, setNodeId] = useState('__all__')
  const [projectId, setProjectId] = useState('')

  const [apps, setApps] = useState<DiscoveredApp[]>([])
  const [scannedNodes, setScannedNodes] = useState<ScannedNodeSummary[]>([])
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [expanded, setExpanded] = useState<string | null>(null)
  const [scanned, setScanned] = useState(false)
  const [scanning, setScanning] = useState(false)
  const [importing, setImporting] = useState(false)

  const [confirmOpen, setConfirmOpen] = useState(false)
  const [removeOriginal, setRemoveOriginal] = useState(false)
  const [results, setResults] = useState<MigrateImportResult[] | null>(null)
  const [resultNames, setResultNames] = useState<Record<string, string>>({})
  const [resultProjectId, setResultProjectId] = useState('')
  const [scanError, setScanError] = useState<{
    message: string
    code?: string
    agentVersion?: string
    canSelfUpdate?: boolean
  } | null>(null)
  const [updatingAgent, setUpdatingAgent] = useState(false)

  const [projectDialogOpen, setProjectDialogOpen] = useState(false)
  const [newProjectName, setNewProjectName] = useState('')
  const [creatingProject, setCreatingProject] = useState(false)

  useEffect(() => {
    Promise.all([api.listNodes(), api.listProjects()])
      .then(([nodeList, projectList]) => {
        setNodes(nodeList)
        setProjects(projectList)
        setNodeId(nodeList.length > 0 ? '__all__' : '')
        if (projectList[0]) setProjectId(projectList[0].id)
      })
      .catch((err: any) => toast.error(err?.message || 'Failed to load nodes / projects'))
      .finally(() => setNodesLoaded(true))
  }, [])

  const selectedApps = useMemo(() => apps.filter((a) => selected.has(a.key)), [apps, selected])
  const allSelected = apps.length > 0 && selected.size === apps.length

  const resetResultsOnNodeChange = () => {
    setApps([])
    setScannedNodes([])
    setSelected(new Set())
    setExpanded(null)
    setScanned(false)
    setResults(null)
    setScanError(null)
  }

  const toggleSelect = (key: string) => {
    setSelected((prev) => {
      const next = new Set(prev)
      if (next.has(key)) next.delete(key)
      else next.add(key)
      return next
    })
  }

  const toggleSelectAll = () => {
    if (allSelected) {
      setSelected(new Set())
      return
    }
    setSelected(new Set(apps.map((a) => a.key)))
  }

  const handleScan = async (targetNodeId = nodeId) => {
    if (!targetNodeId) return
    setScanning(true)
    setResults(null)
    setScanError(null)
    try {
      const res = await api.scanAllMigrateApps(targetNodeId)
      const list = res.apps ?? []
      setApps(list)
      setScannedNodes(res.scanned_nodes ?? [])
      setSelected(new Set())
      setExpanded(null)
      setScanned(true)
    } catch (err: any) {
      const message = err?.message || t('migrate.toastScanFailed')
      setScanError({
        message,
        code: err?.code,
        agentVersion: err?.agentVersion,
        canSelfUpdate: err?.canSelfUpdate,
      })
      toast.error(message)
    } finally {
      setScanning(false)
    }
  }

  const handleUpdateAgent = async () => {
    if (!nodeId || nodeId === '__all__') return
    setUpdatingAgent(true)
    try {
      await api.updateNodeAgent(nodeId)
      toast.success(t('nodes.agentUpdateSent'))
      setTimeout(() => {
        api.listNodes().then(setNodes).catch(() => {})
      }, 6000)
    } catch (err: any) {
      toast.error(`${t('nodes.agentUpdateFailed')}: ${err?.message || ''}`)
    } finally {
      setUpdatingAgent(false)
    }
  }

  const openConfirm = () => {
    if (!projectId) {
      toast.error(t('migrate.toastNoProject'))
      return
    }
    if (selected.size === 0) {
      toast.error(t('migrate.toastNoSelection'))
      return
    }
    setRemoveOriginal(false)
    setConfirmOpen(true)
  }

  const handleImport = async () => {
    if (!projectId || !nodeId || selectedApps.length === 0) return
    setImporting(true)
    setScanError(null)
    const names: Record<string, string> = {}
    selectedApps.forEach((a) => {
      names[a.key] = a.name
    })
    try {
      const res =
        nodeId === '__all__'
          ? await api.importAllMigrateApps({
              project_id: projectId,
              remove_original: removeOriginal,
              items: selectedApps.map((a) => ({
                key: a.key,
                name: a.name,
                source_node_id: a.source_node_id,
                source_member_id: a.source_member_id,
              })),
            })
          : await api.importMigrateApps(nodeId, {
              project_id: projectId,
              remove_original: removeOriginal,
              items: selectedApps.map((a) => ({ key: a.key, name: a.name })),
            })
      const rows = res.results ?? []
      rows.forEach((r) => {
        if (r.service?.name) names[r.key] = r.service.name
      })
      setConfirmOpen(false)
      setResults(rows)
      setResultNames(names)
      setResultProjectId(projectId)
      setSelected(new Set())

      const okCount = rows.filter((r) => r.ok).length
      const failCount = rows.length - okCount
      if (okCount > 0) toast.success(`${t('migrate.toastImported')} (${okCount})`)
      if (failCount > 0) toast.error(`${t('migrate.resultFailed')} (${failCount})`)

      try {
        const scan = await api.scanAllMigrateApps(nodeId)
        setApps(scan.apps ?? [])
        setScannedNodes(scan.scanned_nodes ?? [])
        setScanned(true)
      } catch {
        // keep previous list if rescan fails
      }
    } catch (err: any) {
      if (err?.code === 'agent_outdated') {
        setConfirmOpen(false)
        setScanError(err)
      }
      toast.error(err?.message || t('migrate.toastImportFailed'))
    } finally {
      setImporting(false)
    }
  }

  const handleCreateProject = async (e: React.FormEvent) => {
    e.preventDefault()
    const name = newProjectName.trim()
    if (!name) return
    setCreatingProject(true)
    try {
      const created = await api.createProject({ name, description: '' })
      const list = await api.listProjects()
      setProjects(list)
      const createdId = created.project?.id ?? list.find((p) => p.name === name)?.id
      if (createdId) setProjectId(createdId)
      setNewProjectName('')
      setProjectDialogOpen(false)
      toast.success(t('migrate.projectCreated'))
    } catch (err: any) {
      toast.error(err?.message || 'Failed to create project')
    } finally {
      setCreatingProject(false)
    }
  }

  const displayKind = (kind: string) => t(`migrate.kind.${kind}` as TranslationKey)

  const renderResultRow = (r: MigrateImportResult) => {
    const createdServices = r.services && r.services.length > 0 ? r.services : r.service ? [r.service] : []
    return (
      <div
        key={r.key}
        className="flex flex-col gap-2 rounded-lg border border-border/70 bg-background/40 px-3 py-2 sm:flex-row sm:items-center sm:justify-between"
      >
        <div className="flex min-w-0 items-start gap-2">
          {r.ok ? (
            <CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0 text-emerald-500" />
          ) : (
            <XCircle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-rose-500" />
          )}
          <div className="min-w-0">
            <div className="truncate text-xs font-medium">{resultNames[r.key] || r.key}</div>
            <div className={cn('text-[11px]', r.ok ? 'text-emerald-600 dark:text-emerald-400' : 'text-rose-600 dark:text-rose-400')}>
              {r.ok
                ? createdServices.length > 1
                  ? lang === 'zh'
                    ? `已转换为 ${createdServices.length} 个 Docker Service 并提交部署`
                    : `Converted into ${createdServices.length} Docker Services & queued`
                  : t('migrate.resultQueued')
                : r.error || t('migrate.resultFailed')}
            </div>
          </div>
        </div>
        {r.ok && createdServices.length > 0 && (
          <div className="flex flex-wrap items-center gap-1.5">
            {createdServices.map((sv) => (
              <Button key={sv.id} asChild variant="outline" size="sm" className="w-full sm:w-auto">
                <Link to={`/services/${sv.id}`}>
                  {createdServices.length > 1 ? sv.name : t('migrate.viewService')}
                  <ArrowRight className="h-3 w-3" />
                </Link>
              </Button>
            ))}
          </div>
        )}
      </div>
    )
  }

  const okResultCount = (results ?? []).filter((r) => r.ok).length
  const failedResultCount = (results ?? []).length - okResultCount

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-1">
          <h1 className="text-xl font-semibold tracking-tight">{t('migrate.title')}</h1>
          <p className="max-w-2xl text-xs leading-relaxed text-muted-foreground">{t('migrate.subtitle')}</p>
        </div>
        {scanned && (
          <Button
            variant="outline"
            size="sm"
            className="w-full sm:w-auto"
            disabled={scanning || !nodeId}
            onClick={() => handleScan()}
          >
            <RefreshCw className={cn('h-3.5 w-3.5', scanning && 'animate-spin')} />
            {scanning ? t('migrate.scanning') : t('migrate.rescan')}
          </Button>
        )}
      </div>

      {/* Source node + target project */}
      <Card>
        <CardContent className="space-y-4 p-4 sm:p-5">
          <div className="grid grid-cols-1 gap-3 lg:grid-cols-12 lg:items-end">
            <div className="space-y-1.5 lg:col-span-4">
              <div className="flex items-center gap-1.5 text-xs font-medium text-foreground/90">
                <Server className="h-3.5 w-3.5 text-muted-foreground" />
                {t('migrate.node')}
              </div>
              <Select
                value={nodeId}
                disabled={nodes.length === 0}
                onValueChange={(v) => {
                  setNodeId(v)
                  resetResultsOnNodeChange()
                }}
              >
                <SelectTrigger>
                  <SelectValue placeholder={t('migrate.noNodes')} />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="__all__">
                    {lang === 'zh' ? '全部集群与 Swarm 节点（全量扫描）' : 'All Clusters & Swarm Nodes (Full Scan)'}
                  </SelectItem>
                  {nodes.map((n) => (
                    <SelectItem key={n.id} value={n.id}>
                      {n.name}
                      {(n.cluster_node_count ?? 1) > 1 ? ` · ${n.cluster_node_count} ${lang === 'zh' ? '节点' : 'nodes'}` : ''} ·{' '}
                      {n.mode === 'local' ? t('common.local') : t('common.remote')}
                      {n.status !== 'online' ? ` (${t('common.offline')})` : !n.docker_available ? ` (${t('nodes.dockerDisconnected')})` : ''}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            <div className="space-y-1.5 lg:col-span-5">
              <div className="flex items-center gap-1.5 text-xs font-medium text-foreground/90">
                <Layers className="h-3.5 w-3.5 text-muted-foreground" />
                {t('migrate.project')}
              </div>
              <div className="flex items-center gap-2">
                <Select value={projectId} onValueChange={setProjectId} disabled={projects.length === 0}>
                  <SelectTrigger className="min-w-0 flex-1">
                    <SelectValue placeholder={t('migrate.noProjects')} />
                  </SelectTrigger>
                  <SelectContent>
                    {projects.map((p) => (
                      <SelectItem key={p.id} value={p.id}>
                        {p.name}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                <Button
                  type="button"
                  variant="outline"
                  size="icon"
                  className="shrink-0"
                  title={t('migrate.newProject')}
                  onClick={() => setProjectDialogOpen(true)}
                >
                  <FolderPlus className="h-4 w-4" />
                </Button>
              </div>
            </div>

            <div className="lg:col-span-3">
              <Button className="w-full" disabled={scanning || !nodeId} onClick={() => handleScan()}>
                {scanning ? <Loader2 className="h-4 w-4 animate-spin" /> : <RefreshCw className="h-4 w-4" />}
                {scanning
                  ? t('migrate.scanning')
                  : nodeId === '__all__'
                    ? lang === 'zh'
                      ? '扫描整个集群'
                      : 'Scan Entire Cluster'
                    : t('migrate.scan')}
              </Button>
            </div>
          </div>
          {nodesLoaded && nodes.length === 0 && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-amber-500/25 bg-amber-500/5 px-3 py-2 text-[11px] text-amber-600 dark:text-amber-400">
              <span>{t('migrate.noNodes')}</span>
              <Button asChild type="button" size="sm" variant="outline">
                <Link to="/nodes">
                  <Server className="h-3 w-3" /> {t('migrate.openServers')}
                </Link>
              </Button>
            </div>
          )}
          {projects.length === 0 && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-amber-500/25 bg-amber-500/5 px-3 py-2 text-[11px] text-amber-600 dark:text-amber-400">
              <span>{t('migrate.noProjects')}</span>
              <Button type="button" size="sm" variant="outline" onClick={() => setProjectDialogOpen(true)}>
                <Plus className="h-3 w-3" /> {t('migrate.newProject')}
              </Button>
            </div>
          )}
        </CardContent>
      </Card>

      {/* Migration semantics */}
      <div className="flex flex-col gap-3 rounded-xl border border-border/70 bg-card/60 p-4 sm:flex-row sm:items-start sm:gap-4">
        <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-sky-500/25 bg-sky-500/10 text-sky-500 dark:text-sky-400">
          <Info className="h-4 w-4" />
        </div>
        <div className="min-w-0 space-y-2">
          <div className="text-xs font-semibold">{t('migrate.infoTitle')}</div>
          <p className="text-[11px] leading-relaxed text-muted-foreground">{t('migrate.infoDesc')}</p>
          <div className="grid grid-cols-1 gap-1.5 text-[11px] text-muted-foreground sm:grid-cols-3 sm:gap-3">
            <div className="flex items-start gap-1.5">
              <span className="mt-1.5 h-1 w-1 shrink-0 rounded-full bg-emerald-500" />
              <span>{t('migrate.infoPoint1')}</span>
            </div>
            <div className="flex items-start gap-1.5">
              <span className="mt-1.5 h-1 w-1 shrink-0 rounded-full bg-sky-500" />
              <span>{t('migrate.infoPoint2')}</span>
            </div>
            <div className="flex items-start gap-1.5">
              <span className="mt-1.5 h-1 w-1 shrink-0 rounded-full bg-amber-500" />
              <span>{t('migrate.infoPoint3')}</span>
            </div>
          </div>
        </div>
      </div>

      {/* Scan error */}
      {!scanning && scanError && (
        <Card className={scanError.code === 'agent_outdated' ? 'border-amber-500/35 bg-amber-500/5' : 'border-rose-500/35 bg-rose-500/5'}>
          <CardContent className="flex flex-col gap-3 p-4 sm:flex-row sm:items-start sm:justify-between">
            <div className="flex min-w-0 items-start gap-3">
              {scanError.code === 'agent_outdated' ? (
                <TriangleAlert className="mt-0.5 h-4 w-4 shrink-0 text-amber-500" />
              ) : (
                <XCircle className="mt-0.5 h-4 w-4 shrink-0 text-rose-500" />
              )}
              <div className="min-w-0 space-y-1">
                <div className="text-xs font-semibold">
                  {scanError.code === 'agent_outdated' ? t('migrate.agentOutdatedTitle') : t('migrate.scanErrorTitle')}
                </div>
                <p className="break-words text-xs leading-relaxed text-muted-foreground">{scanError.message}</p>
                {scanError.code === 'agent_outdated' && !scanError.canSelfUpdate && (
                  <p className="text-[11px] leading-relaxed text-muted-foreground">{t('migrate.agentOutdatedManualHint')}</p>
                )}
              </div>
            </div>
            <div className="flex shrink-0 flex-wrap items-center gap-2">
              {scanError.code === 'agent_outdated' && scanError.canSelfUpdate && (
                <Button size="sm" disabled={updatingAgent} onClick={handleUpdateAgent}>
                  {updatingAgent ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
                  {updatingAgent ? t('migrate.updatingNodeAgent') : t('migrate.updateNodeAgent')}
                </Button>
              )}
              {scanError.code === 'agent_outdated' ? (
                <Button asChild size="sm" variant="outline">
                  <Link to="/nodes">
                    {t('migrate.openServers')}
                    <ArrowRight className="h-3 w-3" />
                  </Link>
                </Button>
              ) : (
                <Button size="sm" variant="outline" disabled={!nodeId} onClick={() => handleScan()}>
                  <RefreshCw className="h-3.5 w-3.5" />
                  {t('migrate.retryScan')}
                </Button>
              )}
            </div>
          </CardContent>
        </Card>
      )}

      {/* Migration results */}
      {results && results.length > 0 && (
        <Card className={okResultCount > 0 && failedResultCount === 0 ? 'border-emerald-500/30' : 'border-amber-500/30'}>
          <CardContent className="space-y-3 p-4 sm:p-5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                {failedResultCount === 0 ? (
                  <CheckCircle2 className="h-4 w-4 text-emerald-500" />
                ) : (
                  <TriangleAlert className="h-4 w-4 text-amber-500" />
                )}
                <span className="text-sm font-semibold">{t('migrate.successTitle')}</span>
                <Badge variant={failedResultCount === 0 ? 'success' : 'warning'}>
                  {okResultCount} OK · {failedResultCount} {lang === 'zh' ? '失败' : 'failed'}
                </Badge>
              </div>
              {resultProjectId && (
                <Button asChild size="sm" variant="outline" className="w-full sm:w-auto">
                  <Link to={`/projects/${resultProjectId}`}>
                    {t('migrate.viewProject')}
                    <ArrowRight className="h-3 w-3" />
                  </Link>
                </Button>
              )}
            </div>
            <div className="space-y-1.5">{results.map(renderResultRow)}</div>
          </CardContent>
        </Card>
      )}

      {/* Scanning skeleton */}
      {scanning && (
        <div className="space-y-3">
          {[0, 1, 2].map((i) => (
            <Card key={i}>
              <CardContent className="space-y-3 p-4">
                <div className="flex items-start gap-3">
                  <div className="h-4 w-4 animate-pulse rounded bg-secondary" />
                  <div className="h-9 w-9 animate-pulse rounded-lg bg-secondary" />
                  <div className="flex-1 space-y-2">
                    <div className="h-3.5 w-1/3 animate-pulse rounded bg-secondary" />
                    <div className="h-2.5 w-2/3 animate-pulse rounded bg-secondary" />
                  </div>
                </div>
              </CardContent>
            </Card>
          ))}
        </div>
      )}

      {/* Initial state */}
      {!scanning && !scanned && (
        <Card className="border-dashed">
          <CardContent className="flex flex-col items-center justify-center py-14 text-center sm:py-16">
            <div className="mb-4 flex h-12 w-12 items-center justify-center rounded-2xl border border-border bg-secondary">
              <ArrowRightLeft className="h-5 w-5 text-muted-foreground" />
            </div>
            <h3 className="text-sm font-semibold">{t('migrate.initialTitle')}</h3>
            <p className="mt-1.5 max-w-md text-xs leading-relaxed text-muted-foreground">{t('migrate.initialDesc')}</p>
            <Button className="mt-5" disabled={!nodeId || scanning} onClick={() => handleScan()}>
              <RefreshCw className="h-4 w-4" /> {t('migrate.scan')}
            </Button>
          </CardContent>
        </Card>
      )}

      {/* Scanned cluster nodes summary strip */}
      {!scanning && scanned && scannedNodes.length > 0 && (
        <div className="flex flex-wrap items-center gap-2 rounded-xl border border-border/70 bg-card/60 px-3.5 py-2.5 text-xs">
          <span className="font-medium text-muted-foreground">
            {lang === 'zh' ? `已扫描集群节点 (${scannedNodes.length})：` : `Scanned nodes (${scannedNodes.length}):`}
          </span>
          {scannedNodes.map((sn) => (
            <Badge
              key={sn.id}
              variant={sn.status === 'ok' ? 'secondary' : sn.status === 'offline' ? 'warning' : 'destructive'}
              className="font-mono text-[10px]"
              title={sn.error || undefined}
            >
              <StatusDot status={sn.status === 'ok' ? 'online' : 'offline'} />
              {sn.display_name}
              {sn.status === 'ok'
                ? ` (${sn.app_count})`
                : sn.status === 'offline'
                  ? lang === 'zh'
                    ? ' 离线'
                    : ' offline'
                  : lang === 'zh'
                    ? ' 异常'
                    : ' error'}
            </Badge>
          ))}
        </div>
      )}

      {/* Scanned empty state */}
      {!scanning && scanned && apps.length === 0 && (
        <Card className="border-dashed">
          <CardContent className="flex flex-col items-center justify-center py-14 text-center sm:py-16">
            <div className="mb-4 flex h-12 w-12 items-center justify-center rounded-2xl border border-emerald-500/20 bg-emerald-500/10">
              <CheckCircle2 className="h-5 w-5 text-emerald-500" />
            </div>
            <h3 className="text-sm font-semibold">{t('migrate.emptyTitle')}</h3>
            <p className="mt-1.5 max-w-md text-xs leading-relaxed text-muted-foreground">{t('migrate.emptyDesc')}</p>
            <Button variant="outline" className="mt-5" disabled={!nodeId || scanning} onClick={() => handleScan()}>
              <RefreshCw className="h-4 w-4" /> {t('migrate.rescan')}
            </Button>
          </CardContent>
        </Card>
      )}

      {/* Discovered apps */}
      {!scanning && scanned && apps.length > 0 && (
        <div className="space-y-3">
          {/* Selection toolbar */}
          <div className="flex flex-col gap-3 rounded-xl border border-border bg-card p-3 sm:flex-row sm:items-center sm:justify-between sm:p-4">
            <div className="flex flex-wrap items-center gap-2">
              <Button variant="outline" size="sm" onClick={toggleSelectAll}>
                {allSelected ? t('migrate.clearSelection') : t('migrate.selectAll')}
              </Button>
              <span className="text-xs text-muted-foreground">
                {t('migrate.selected')}{' '}
                <span className="font-mono font-semibold text-foreground">{selected.size}</span> / {apps.length}
              </span>
              <Badge variant="outline" className="font-mono text-[10px]">
                {apps.length} {lang === 'zh' ? '个应用' : 'apps'}
              </Badge>
            </div>
            <Button
              className="w-full sm:w-auto"
              disabled={selected.size === 0 || importing}
              onClick={openConfirm}
            >
              <ArrowRightLeft className="h-4 w-4" />
              {t('migrate.importBtn')}
              {selected.size > 0 && <span className="font-mono">({selected.size})</span>}
            </Button>
          </div>

          {/* App cards */}
          <div className="grid grid-cols-1 gap-3">
            {apps.map((app) => {
              const meta = KIND_META[app.kind] ?? { icon: Box, tone: 'border-border bg-secondary text-muted-foreground' }
              const Icon = meta.icon
              const selectedNow = selected.has(app.key)
              const isExpanded = expanded === app.key
              const statusMeta = appStatusMeta(app.status)
              const containerCount = app.containers?.length ?? 0
              const replicas = app.replicas ?? (app.status === 'stopped' ? 0 : 1)
              const ports = app.ports ?? []
              const volumes = app.volumes ?? []
              const warnings = app.warnings ?? []
              const envCount = (app.env_vars || '').split('\n').filter((line) => line.trim() !== '').length
              return (
                <Card
                  key={app.key}
                  className={cn(
                    'overflow-hidden transition-all',
                    selectedNow ? 'border-foreground/35 ring-1 ring-foreground/10' : 'hover:border-foreground/20',
                  )}
                >
                  <CardContent className="p-4">
                    <div className="flex items-start gap-3">
                      <button
                        type="button"
                        role="checkbox"
                        aria-checked={selectedNow}
                        aria-label={app.name}
                        onClick={() => toggleSelect(app.key)}
                        className={cn(
                          'mt-0.5 flex h-4 w-4 shrink-0 cursor-pointer items-center justify-center rounded border transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring',
                          selectedNow
                            ? 'border-emerald-500 bg-emerald-500 text-white'
                            : 'border-input bg-background/60 hover:border-foreground/40',
                        )}
                      >
                        {selectedNow && <Check className="h-3 w-3" strokeWidth={3} />}
                      </button>
                      <div className={cn('flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border', meta.tone)}>
                        <Icon className="h-4 w-4" />
                      </div>

                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <label
                            onClick={() => toggleSelect(app.key)}
                            className="cursor-pointer truncate text-sm font-semibold tracking-tight"
                          >
                            {app.name}
                          </label>
                          <Badge variant="outline" className="font-mono text-[10px]">
                            {displayKind(app.kind)}
                          </Badge>
                          <Badge variant={statusMeta.variant}>
                            <StatusDot status={app.status === 'partial' ? 'warning' : app.status} pulse={app.status === 'running'} />
                            {t(statusMeta.labelKey)}
                          </Badge>
                          {(app.source_member_name || app.source_node_name) && (
                            <Badge variant="secondary" className="font-mono text-[10px]">
                              <Server className="h-2.5 w-2.5" />
                              {app.source_member_name || app.source_node_name}
                            </Badge>
                          )}
                        </div>

                        {app.kind !== 'compose' && app.image && (
                          <div className="mt-1 truncate font-mono text-[11px] text-muted-foreground">{app.image}</div>
                        )}
                        {app.kind === 'compose' && app.containers && app.containers.length > 0 && (
                          <div className="mt-1 truncate font-mono text-[11px] text-muted-foreground">
                            {app.containers.map((c) => c.service || c.name).join(' · ')}
                          </div>
                        )}

                        <div className="mt-2 flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
                          {app.kind === 'compose' ? (
                            <>
                              <Badge variant="secondary" className="font-mono text-[10px]">
                                {app.service_count} {t('migrate.services')}
                              </Badge>
                              <Badge variant="secondary" className="font-mono text-[10px]">
                                {containerCount} {t('migrate.containers')}
                              </Badge>
                            </>
                          ) : app.kind === 'swarm' ? (
                            <Badge variant="secondary" className="font-mono text-[10px]">
                              {t('migrate.replicas')} × {replicas}
                            </Badge>
                          ) : null}
                          <Badge variant="secondary" className="font-mono text-[10px]">
                            {ports.length} {t('migrate.ports')}
                          </Badge>
                          <Badge variant="secondary" className="font-mono text-[10px]">
                            {volumes.length} {t('migrate.volumes')}
                          </Badge>
                          {app.kind !== 'compose' && (
                            <Badge variant="secondary" className="font-mono text-[10px]">
                              {envCount} {t('migrate.envVars')}
                            </Badge>
                          )}
                        </div>
                      </div>

                      <Button
                        variant="ghost"
                        size="sm"
                        className="shrink-0 px-2 text-[11px] text-muted-foreground"
                        onClick={() => setExpanded(isExpanded ? null : app.key)}
                      >
                        {isExpanded ? <ChevronUp className="h-3.5 w-3.5" /> : <ChevronDown className="h-3.5 w-3.5" />}
                        <span className="hidden sm:inline">{isExpanded ? t('migrate.hideDetails') : t('migrate.details')}</span>
                      </Button>
                    </div>

                    {warnings.length > 0 && (
                      <div className="mt-3 space-y-1 rounded-lg border border-amber-500/25 bg-amber-500/5 px-3 py-2">
                        <div className="flex items-center gap-1.5 text-[11px] font-medium text-amber-600 dark:text-amber-400">
                          <TriangleAlert className="h-3.5 w-3.5" /> {t('migrate.warnings')}
                        </div>
                        {warnings.map((w, i) => (
                          <div key={i} className="text-[11px] leading-relaxed text-amber-700/90 dark:text-amber-300/90">
                            • {w}
                          </div>
                        ))}
                      </div>
                    )}

                    {isExpanded && (
                      <div className="mt-3 space-y-4 border-t border-border/60 pt-3">
                        {app.kind === 'compose' && app.compose_yaml ? (
                          <div className="space-y-1.5">
                            <div className="font-mono text-[10px] font-medium text-muted-foreground">
                              docker-compose.yml
                            </div>
                            <pre className="max-h-72 overflow-auto rounded-lg border border-border/70 bg-secondary/50 p-3 font-mono text-[11px] leading-relaxed text-foreground/90">
                              {app.compose_yaml}
                            </pre>
                          </div>
                        ) : (
                          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                            <InfoField label={t('migrate.image')} value={app.image || '—'} mono />
                            <InfoField label={t('migrate.workdir')} value={app.workdir || '—'} mono />
                            <InfoField label={t('migrate.command')} value={app.command || '—'} mono />
                            <InfoField
                              label={t('migrate.replicas')}
                              value={`${replicas}${app.mem_limit_mb ? ` · ${app.mem_limit_mb} MB` : ''}${app.cpu_limit ? ` · ${app.cpu_limit} CPU` : ''}`}
                            />
                          </div>
                        )}

                        {app.kind === 'compose' && app.containers && app.containers.length > 0 && (
                          <div className="space-y-1.5">
                            <div className="text-[10px] font-medium uppercase tracking-wider text-muted-foreground">
                              {t('migrate.containers')}
                            </div>
                            <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
                              {app.containers.map((c) => (
                                <div
                                  key={c.id}
                                  className="flex min-w-0 items-center justify-between gap-2 rounded-md border border-border/70 bg-background/40 px-2.5 py-1.5 text-[11px]"
                                >
                                  <span className="truncate font-mono">{c.name}</span>
                                  <span className="shrink-0 text-muted-foreground">{c.service || c.state}</span>
                                </div>
                              ))}
                            </div>
                          </div>
                        )}

                        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                          <div className="space-y-1.5">
                            <div className="text-[10px] font-medium uppercase tracking-wider text-muted-foreground">
                              {t('migrate.ports')}
                            </div>
                            {ports.length === 0 ? (
                              <div className="text-[11px] text-muted-foreground">{t('migrate.noPorts')}</div>
                            ) : (
                              <div className="flex flex-wrap gap-1.5">
                                {ports.map((p, i) => (
                                  <Badge key={i} variant="outline" className="font-mono text-[10px]">
                                    {p.host_port || 'auto'} <ArrowRight className="h-2.5 w-2.5" /> {p.container_port}/{p.protocol}
                                  </Badge>
                                ))}
                              </div>
                            )}
                          </div>
                          <div className="space-y-1.5">
                            <div className="text-[10px] font-medium uppercase tracking-wider text-muted-foreground">
                              {t('migrate.volumes')}
                            </div>
                            {volumes.length === 0 ? (
                              <div className="text-[11px] text-muted-foreground">{t('migrate.noVolumes')}</div>
                            ) : (
                              <div className="space-y-1">
                                {volumes.map((v, i) => (
                                  <div key={i} className="break-all rounded-md border border-border/60 bg-background/40 px-2 py-1 font-mono text-[10px]">
                                    <span className="text-muted-foreground">{v.type === 'bind' ? 'bind' : 'volume'}</span> {v.source}
                                    <ArrowRight className="mx-1 inline h-2.5 w-2.5" />
                                    {v.target}
                                    {v.read_only && <span className="ml-1 text-amber-500">ro</span>}
                                  </div>
                                ))}
                              </div>
                            )}
                          </div>
                        </div>

                        {app.kind !== 'compose' && app.env_vars && (
                          <div className="space-y-1.5">
                            <div className="flex flex-wrap items-center gap-2">
                              <div className="text-[10px] font-medium uppercase tracking-wider text-muted-foreground">
                                {t('migrate.envVars')}
                              </div>
                              <span className="text-[10px] text-muted-foreground/80">{t('migrate.envSecretsNote')}</span>
                            </div>
                            <pre className="max-h-48 overflow-auto rounded-lg border border-border/70 bg-secondary/50 p-3 font-mono text-[11px] leading-relaxed text-foreground/90">
                              {app.env_vars}
                            </pre>
                          </div>
                        )}
                      </div>
                    )}
                  </CardContent>
                </Card>
              )
            })}
          </div>
        </div>
      )}

      {/* Confirm migration dialog */}
      <Dialog open={confirmOpen} onOpenChange={(o) => !importing && setConfirmOpen(o)}>
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <ShieldAlert className="h-4 w-4 text-amber-500" />
              {t('migrate.confirmTitle')}
            </DialogTitle>
            <DialogDescription>{t(removeOriginal ? 'migrate.confirmRemoveDesc' : 'migrate.confirmDesc')}</DialogDescription>
          </DialogHeader>

          <div className="space-y-3">
            <div className="rounded-lg border border-amber-500/25 bg-amber-500/5 p-3">
              <div className="mb-2 flex items-center gap-1.5 text-[11px] font-medium text-amber-600 dark:text-amber-400">
                <ShieldAlert className="h-3.5 w-3.5" /> {t('migrate.confirmSource')}
              </div>
              <div className="max-h-52 space-y-1.5 overflow-y-auto">
                {selectedApps.map((app) => {
                  const meta = KIND_META[app.kind] ?? { icon: Box, tone: '' }
                  const Icon = meta.icon
                  return (
                    <div
                      key={app.key}
                      className="flex items-center justify-between gap-2 rounded-md border border-border/70 bg-background/50 px-2.5 py-1.5"
                    >
                      <div className="flex min-w-0 items-center gap-2">
                        <Icon className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                        <span className="truncate text-xs font-medium">{app.name}</span>
                      </div>
                      <Badge variant="outline" className="shrink-0 font-mono text-[10px]">
                        {displayKind(app.kind)}
                      </Badge>
                    </div>
                  )
                })}
              </div>
            </div>
            <label className="flex cursor-pointer items-center gap-2 text-xs font-medium">
              <input
                type="checkbox"
                className="h-4 w-4 cursor-pointer accent-rose-500"
                checked={removeOriginal}
                disabled={importing}
                onChange={(e) => setRemoveOriginal(e.target.checked)}
              />
              {t('migrate.removeOriginal')}
            </label>
            {removeOriginal ? (
              <p className="text-xs leading-relaxed text-rose-600 dark:text-rose-400">{t('migrate.removeWarning')}</p>
            ) : selectedApps.some((app) => app.kind === 'swarm') && (
              <p className="text-xs leading-relaxed text-muted-foreground">{t('migrate.swarmStopNote')}</p>
            )}
            <p className="text-[11px] leading-relaxed text-muted-foreground">{t('migrate.confirmNote')}</p>
          </div>

          <DialogFooter>
            <Button variant="outline" className="w-full sm:w-auto" disabled={importing} onClick={() => setConfirmOpen(false)}>
              {t('common.cancel')}
            </Button>
            <Button variant={removeOriginal ? 'destructive' : 'default'} className="w-full sm:w-auto" disabled={importing} onClick={handleImport}>
              {importing ? <Loader2 className="h-4 w-4 animate-spin" /> : <Rocket className="h-4 w-4" />}
              {importing ? t('migrate.importing') : t(removeOriginal ? 'migrate.confirmRemoveBtn' : 'migrate.confirmBtn')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Create project dialog */}
      <Dialog open={projectDialogOpen} onOpenChange={(o) => !creatingProject && setProjectDialogOpen(o)}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>{t('migrate.createProjectTitle')}</DialogTitle>
            <DialogDescription>{t('migrate.createProjectDesc')}</DialogDescription>
          </DialogHeader>
          <form onSubmit={handleCreateProject} className="space-y-3.5">
            <div className="space-y-1.5">
              <label className="text-xs font-medium" htmlFor="migrate-new-project">
                {t('projects.name')}
              </label>
              <Input
                id="migrate-new-project"
                placeholder={t('migrate.projectNamePlaceholder')}
                value={newProjectName}
                onChange={(e) => setNewProjectName(e.target.value)}
                required
                autoFocus
              />
            </div>
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                className="w-full sm:w-auto"
                disabled={creatingProject}
                onClick={() => setProjectDialogOpen(false)}
              >
                {t('common.cancel')}
              </Button>
              <Button type="submit" className="w-full sm:w-auto" disabled={creatingProject}>
                {creatingProject ? <Loader2 className="h-4 w-4 animate-spin" /> : <Plus className="h-4 w-4" />}
                {creatingProject ? t('migrate.creatingProject') : t('migrate.createProjectBtn')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  )
}
