import React, { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { toast } from 'sonner'
import {
  Activity,
  ArrowRightLeft,
  ArrowUpRight,
  Box,
  Check,
  Copy,
  Cpu,
  DownloadCloud,
  KeyRound,
  Layers,
  Loader2,
  Network,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Rocket,
  RotateCw,
  Route,
  Search,
  Server,
  ShieldAlert,
  Sparkles,
  Square,
  Tag,
  Terminal,
  Trash2,
  Wifi,
  Wrench,
} from 'lucide-react'
import {
  api,
  type AgentUpdateJob,
  type ClusterAutoPruneStatus,
  type ContainerMetric,
  type HostMetric,
  type NodeItem,
  type Service,
} from '@/lib/api'
import { cn, formatBytes, formatRate, formatRelativeTime, formatUptime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { getNodeLoadMeta } from '@/components/NodeSelect'
import { AgentUpdateProgressCard } from '@/components/AgentUpdateProgressCard'
import { ClusterAutoPruneDialog } from '@/components/ClusterAutoPruneDialog'
import { NodeSwarmPanel } from '@/components/NodeSwarmPanel'
import { NodeDockerResourcesTab } from '@/components/NodeDockerResourcesTab'
import { NetworkDiagnostics } from '@/components/NetworkDiagnostics'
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
  Textarea,
} from '@/components/ui/primitives'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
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
import { TelemetryAreaChart } from '@/components/Charts'

const METRIC_RANGES = ['15m', '1h', '6h', '24h', '7d'] as const

export function NodesPage({ canDiagnose }: { canDiagnose: boolean }) {
  const { lang, t, statusLabel } = useI18n()
  const [nodes, setNodes] = useState<NodeItem[]>([])
  const [loaded, setLoaded] = useState(false)
  const [refreshing, setRefreshing] = useState(false)
  const [detailNodeId, setDetailNodeId] = useState<string>('')
  const [detailTab, setDetailTab] = useState('metrics')
  const [metricRange, setMetricRange] = useState<string>('1h')
  const [hostSeries, setHostSeries] = useState<HostMetric[]>([])
  const [nodeServices, setNodeServices] = useState<Service[]>([])
  const [nodeContainers, setNodeContainers] = useState<ContainerMetric[]>([])
  const [containerServerNames, setContainerServerNames] = useState<Record<string, string>>({})
  const [loadingDetail, setLoadingDetail] = useState(false)

  // Search & filter
  const [search, setSearch] = useState('')
  const [statusFilter, setStatusFilter] = useState<'all' | 'online' | 'offline'>('all')
  const [labelFilter, setLabelFilter] = useState<string>('')

  // Add remote node dialog
  const [createOpen, setCreateOpen] = useState(false)
  const [name, setName] = useState('')
  const [hostIP, setHostIP] = useState('')
  const [labelsText, setLabelsText] = useState('edge,production')
  const [swarmMode, setSwarmMode] = useState<'none' | 'public' | 'private'>('public')
  const [installCmd, setInstallCmd] = useState('')
  const [copied, setCopied] = useState(false)
  const [loading, setLoading] = useState(false)

  // SSH one-click install form
  const [sshName, setSshName] = useState('')
  const [sshHost, setSshHost] = useState('')
  const [sshPort, setSshPort] = useState('22')
  const [sshUser, setSshUser] = useState('root')
  const [sshPassword, setSshPassword] = useState('')
  const [sshKey, setSshKey] = useState('')
  const [sshSwarmMode, setSshSwarmMode] = useState<'none' | 'public' | 'private'>('public')
  const [sshOutput, setSshOutput] = useState('')
  const [sshRunning, setSshRunning] = useState(false)

  // Edit node dialog
  const [editNode, setEditNode] = useState<NodeItem | null>(null)
  const [editName, setEditName] = useState('')
  const [editHostIP, setEditHostIP] = useState('')
  const [editLabels, setEditLabels] = useState('')
  const [savingEdit, setSavingEdit] = useState(false)

  // Rotate token dialog
  const [rotateNode, setRotateNode] = useState<NodeItem | null>(null)
  const [rotatingToken, setRotatingToken] = useState(false)
  const [rotatedCmd, setRotatedCmd] = useState('')
  const [copiedRotated, setCopiedRotated] = useState(false)

  // Delete node dialog
  const [deleteNodeTarget, setDeleteNodeTarget] = useState<NodeItem | null>(null)
  const [deletingNode, setDeletingNode] = useState(false)

  // Per-node action states
  const [pingingNodeId, setPingingNodeId] = useState('')
  const [nodeLatencies, setNodeLatencies] = useState<Record<string, number>>({})
  const [syncingNodeId, setSyncingNodeId] = useState('')
  const [pruningNodeId, setPruningNodeId] = useState('')
  const [svcActionId, setSvcActionId] = useState('')

  // Batch & tracked Agent updates
  const [updateJob, setUpdateJob] = useState<AgentUpdateJob | null>(null)
  const [updateJobDismissedId, setUpdateJobDismissedId] = useState('')
  const [startingBatchUpdate, setStartingBatchUpdate] = useState(false)

  // Cluster auto-prune policy dialog
  const [autoPruneOpen, setAutoPruneOpen] = useState(false)
  const [autoPruneStatus, setAutoPruneStatus] = useState<ClusterAutoPruneStatus | null>(null)

  const loadNodes = async (showSpinner = false) => {
    if (showSpinner) setRefreshing(true)
    try {
      const list = await api.listNodes()
      setNodes(list)
      setDetailNodeId((prev) => (prev && list.some((n) => n.id === prev) ? prev : ''))
    } catch (err: any) {
      toast.error(err?.message || 'Failed to load servers')
    } finally {
      setLoaded(true)
      if (showSpinner) setRefreshing(false)
    }
  }

  const loadNodeDetail = async (nodeId: string, range: string) => {
    if (!nodeId) return
    setLoadingDetail(true)
    try {
      const [hm, svcs, cm] = await Promise.all([
        api.hostMetrics(nodeId, range, 'cluster').catch(() => ({ node_id: nodeId, points: [] as HostMetric[] })),
        api.listServices({ node_id: nodeId }).catch(() => [] as Service[]),
        api
          .containerMetrics({ node_id: nodeId, range, scope: 'cluster' })
          .catch(() => ({ containers: [] as ContainerMetric[], series: [], server_names: {} as Record<string, string> })),
      ])
      setHostSeries(hm.points ?? [])
      setNodeServices(svcs ?? [])
      setNodeContainers(cm.containers ?? [])
      setContainerServerNames(cm.server_names ?? {})
    } finally {
      setLoadingDetail(false)
    }
  }

  // Initial load + periodic refresh
  useEffect(() => {
    loadNodes()
    api
      .getAgentUpdateStatus()
      .then((res) => {
        if (res.job && res.job.status === 'running') {
          setUpdateJob(res.job)
        }
      })
      .catch(() => {})
    api
      .getClusterAutoPrune()
      .then(setAutoPruneStatus)
      .catch(() => {})
    const timer = setInterval(() => loadNodes(false), 8000)
    return () => clearInterval(timer)
  }, [])

  // Poll active batch Agent update job every 2s until finished
  useEffect(() => {
    if (!updateJob || updateJob.status !== 'running') return
    const timer = setInterval(async () => {
      try {
        const res = await api.getAgentUpdateStatus(updateJob.id)
        if (res.job) {
          setUpdateJob(res.job)
          if (res.job.status !== 'running') {
            loadNodes(false)
          }
        }
      } catch {
        // ignore transient polling error
      }
    }, 2000)
    return () => clearInterval(timer)
  }, [updateJob?.id, updateJob?.status])

  useEffect(() => {
    if (!detailNodeId) {
      setHostSeries([])
      setNodeServices([])
      setNodeContainers([])
      setContainerServerNames({})
      return
    }
    loadNodeDetail(detailNodeId, metricRange)
  }, [detailNodeId, metricRange])

  // Aggregate cluster-wide metrics across all registered clusters (using each cluster's whole-cluster capacity)
  const clusterStats = useMemo(() => {
    let onlineClusters = 0
    let totalMachines = 0
    let onlineMachines = 0
    let totalCores = 0
    let totalMem = 0
    let cpuWeighted = 0
    let cpuWeights = 0
    let memUsed = 0
    let memTotal = 0
    let totalServices = 0
    let runningServices = 0
    let totalContainers = 0
    let runningContainers = 0
    let outdated = 0
    const loadCounts = { low: 0, medium: 0, high: 0, offline: 0 }
    const seenSwarm = new Set<string>()
    const seenOutdatedMembers = new Set<string>()

    for (const n of nodes) {
      if (n.status === 'online') onlineClusters++
      totalServices += n.service_count ?? 0
      runningServices += n.running_services ?? 0
      if (n.mode !== 'local' && n.status === 'online' && n.needs_update) outdated++
      if (n.status === 'online') {
        for (const m of n.cluster_members ?? []) {
          if (
            m.mode === 'swarm_member' &&
            (m.status === 'online' || m.agent_status === 'online') &&
            m.needs_update &&
            !seenOutdatedMembers.has(m.id)
          ) {
            seenOutdatedMembers.add(m.id)
            outdated++
          }
        }
      }

      const meta = getNodeLoadMeta(n, lang)
      if (meta.level === 'low' || meta.level === 'unknown') loadCounts.low++
      else if (meta.level === 'medium') loadCounts.medium++
      else if (meta.level === 'high') loadCounts.high++
      else loadCounts.offline++

      // Avoid double-counting hardware capacity if multiple managed entries share a Swarm cluster ID
      const swKey = n.swarm_cluster_id && (n.cluster_node_count ?? 1) > 1 ? n.swarm_cluster_id : ''
      if (swKey && seenSwarm.has(swKey)) continue
      if (swKey) seenSwarm.add(swKey)

      const nodeCores = n.cluster_cpu_cores || n.system_info?.cpu_cores || 0
      const nodeMem = n.cluster_mem_total_bytes || n.system_info?.mem_total_bytes || 0
      totalMachines += n.cluster_node_count || 1
      onlineMachines += n.cluster_online_nodes ?? (n.status === 'online' ? 1 : 0)
      totalCores += nodeCores
      totalMem += nodeMem
      totalContainers += n.container_count ?? 0
      runningContainers += n.running_containers ?? 0

      const cm = n.cluster_metrics ?? n.live_metrics
      if (cm) {
        const w = nodeCores > 0 ? nodeCores : 1
        cpuWeighted += (cm.cpu_pct || 0) * w
        cpuWeights += w
        memUsed += cm.mem_used_bytes || 0
        memTotal += cm.mem_total_bytes || nodeMem
      }
    }
    return {
      total: nodes.length,
      online: onlineClusters,
      totalMachines,
      onlineMachines,
      totalCores,
      totalMem,
      avgCPU: cpuWeights > 0 ? cpuWeighted / cpuWeights : 0,
      avgMem: memTotal > 0 ? (memUsed / memTotal) * 100 : 0,
      totalServices,
      runningServices,
      totalContainers,
      runningContainers,
      outdated,
      loadCounts,
    }
  }, [nodes, lang])

  const allLabels = useMemo(() => {
    const set = new Set<string>()
    for (const n of nodes) {
      for (const l of n.labels ?? []) {
        if (l) set.add(l)
      }
    }
    return Array.from(set).sort()
  }, [nodes])

  const filteredNodes = useMemo(() => {
    const q = search.trim().toLowerCase()
    return nodes.filter((n) => {
      if (statusFilter === 'online' && n.status !== 'online') return false
      if (statusFilter === 'offline' && n.status === 'online') return false
      if (labelFilter && !(n.labels ?? []).includes(labelFilter)) return false
      if (!q) return true
      return (
        n.name.toLowerCase().includes(q) ||
        (n.host_ip || '').toLowerCase().includes(q) ||
        (n.public_ip || '').toLowerCase().includes(q) ||
        (n.agent_version || '').toLowerCase().includes(q) ||
        (n.labels ?? []).some((l) => l.toLowerCase().includes(q))
      )
    })
  }, [nodes, search, statusFilter, labelFilter])

  const detailNode = nodes.find((n) => n.id === detailNodeId) ?? null
  const hasRemoteNodes = nodes.some(
    (n) => n.mode !== 'local' || (n.cluster_members ?? []).some((m) => m.mode === 'swarm_member'),
  )
  const isUpdatingCluster = updateJob?.status === 'running'
  const showUpdateCard = !!updateJob && updateJob.id !== updateJobDismissedId

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault()
    setLoading(true)
    try {
      const labels = labelsText.split(',').map((s) => s.trim()).filter(Boolean)
      const res = await api.createNode({ name, host_ip: hostIP, labels, swarm_mode: swarmMode })
      setInstallCmd(res.install_command)
      toast.success(t('nodes.toastRegistered'))
      await loadNodes()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    } finally {
      setLoading(false)
    }
  }

  const handleSSHBootstrap = async (e: React.FormEvent) => {
    e.preventDefault()
    setSshRunning(true)
    setSshOutput('')
    try {
      const res = await api.sshBootstrapNode({
        name: sshName,
        host: sshHost,
        port: Number(sshPort) || 22,
        username: sshUser || 'root',
        password: sshPassword,
        private_key: sshKey,
        labels: ['ssh-managed'],
        swarm_mode: sshSwarmMode,
      })
      setSshOutput(res.output || 'Agent started successfully.')
      toast.success(lang === 'zh' ? 'SSH 一键部署 Agent 成功，节点正在上线！' : 'Remote Agent started via SSH!')
      await loadNodes()
    } catch (err: any) {
      toast.error(err?.message || 'SSH bootstrap failed')
      setSshOutput(err?.message || 'SSH bootstrap failed')
    } finally {
      setSshRunning(false)
    }
  }

  const handleCopy = () => {
    navigator.clipboard.writeText(installCmd)
    setCopied(true)
    toast.success(t('nodes.toastCopied'))
    setTimeout(() => setCopied(false), 2000)
  }

  const handleStartBatchUpdate = async (nodeIds?: string[], force = false) => {
    setStartingBatchUpdate(true)
    try {
      const job = await api.startBatchAgentUpdate({ node_ids: nodeIds, force })
      setUpdateJob(job)
      setUpdateJobDismissedId('')
      if (job.updating > 0) {
        toast.success(
          lang === 'zh'
            ? `已启动版本更新任务，共 ${job.updating} 个节点正在升级`
            : `Started Agent update for ${job.updating} node(s)`,
        )
      } else if (job.up_to_date > 0 && job.skipped === 0) {
        toast.success(lang === 'zh' ? '校验完成：所有在线节点均已是最新版本' : 'All online agents are already up to date')
      } else if (job.total === 0) {
        toast.info(lang === 'zh' ? '暂无在线的可更新远端 Agent 节点' : 'No online remote agent nodes to update')
      }
    } catch (err: any) {
      toast.error(`${t('nodes.agentUpdateFailed')}: ${err?.message || ''}`)
    } finally {
      setStartingBatchUpdate(false)
    }
  }

  const openEditNode = (node: NodeItem) => {
    setEditNode(node)
    setEditName(node.name)
    setEditHostIP(node.host_ip === node.public_ip ? node.host_ip : '')
    setEditLabels((node.labels ?? []).join(', '))
  }

  const handleSaveEdit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!editNode) return
    setSavingEdit(true)
    try {
      const labels = editLabels.split(',').map((s) => s.trim()).filter(Boolean)
      // Keep a legacy SSH host separate from the public address shown in the form.
      const previousHost = editNode.host_ip === editNode.public_ip ? '' : editNode.host_ip
      await api.updateNode(editNode.id, { name: editName.trim(), host_ip: editHostIP.trim() || previousHost, labels })
      toast.success(lang === 'zh' ? '节点配置已更新' : 'Server settings updated')
      setEditNode(null)
      await loadNodes()
    } catch (err: any) {
      toast.error(err?.message || 'Update failed')
    } finally {
      setSavingEdit(false)
    }
  }

  const handleRotateToken = async () => {
    if (!rotateNode) return
    setRotatingToken(true)
    try {
      const res = await api.rotateNodeToken(rotateNode.id)
      setRotatedCmd(res.reinstall_command)
      toast.success(lang === 'zh' ? '令牌已重置，旧连接已断开，请使用下方命令重新接入' : 'Token rotated; run the command to reconnect')
      await loadNodes()
    } catch (err: any) {
      toast.error(err?.message || 'Rotate token failed')
    } finally {
      setRotatingToken(false)
    }
  }

  const handlePing = async (node: NodeItem) => {
    setPingingNodeId(node.id)
    try {
      const res = await api.pingNode(node.id)
      setNodeLatencies((prev) => ({ ...prev, [node.id]: res.latency_ms }))
      toast.success(lang === 'zh' ? `${node.name} 连通正常，延迟 ${res.latency_ms} ms` : `${node.name} reachable (${res.latency_ms} ms)`)
    } catch (err: any) {
      toast.error(`${node.name}: ${err?.message || 'Ping failed'}`)
    } finally {
      setPingingNodeId('')
    }
  }

  const handleSyncRoutes = async (node: NodeItem) => {
    setSyncingNodeId(node.id)
    try {
      await api.syncNodeRoutes(node.id)
      toast.success(lang === 'zh' ? `已向 ${node.name} 重新同步反代路由` : `Routes synced to ${node.name}`)
    } catch (err: any) {
      toast.error(err?.message || 'Sync routes failed')
    } finally {
      setSyncingNodeId('')
    }
  }

  const handlePrune = async (node: NodeItem) => {
    setPruningNodeId(node.id)
    try {
      const res = await api.pruneNode(node.id)
      toast.success(
        lang === 'zh'
          ? `已清理 ${node.name}：移除 ${res.containers_deleted} 容器、${res.images_deleted} 镜像，释放 ${formatBytes(res.space_reclaimed)}`
          : `Pruned ${node.name}: ${res.containers_deleted} containers, ${res.images_deleted} images, reclaimed ${formatBytes(res.space_reclaimed)}`,
      )
    } catch (err: any) {
      toast.error(err?.message || 'Prune failed')
    } finally {
      setPruningNodeId('')
    }
  }

  const handleConfirmDelete = async () => {
    if (!deleteNodeTarget) return
    setDeletingNode(true)
    try {
      await api.deleteNode(deleteNodeTarget.id)
      toast.success(t('nodes.toastDeleted'))
      if (detailNodeId === deleteNodeTarget.id) setDetailNodeId('')
      setDeleteNodeTarget(null)
      await loadNodes()
    } catch (err: any) {
      toast.error(err?.message || 'Delete failed')
    } finally {
      setDeletingNode(false)
    }
  }

  const handleQuickServiceAction = async (svc: Service, action: 'start' | 'stop' | 'restart' | 'deploy') => {
    setSvcActionId(`${svc.id}:${action}`)
    try {
      if (action === 'deploy') {
        await api.deployService(svc.id)
        toast.success(lang === 'zh' ? `已提交「${svc.name}」部署任务` : `Deployment queued for ${svc.name}`)
      } else {
        await api.serviceAction(svc.id, action)
        toast.success(lang === 'zh' ? `已对「${svc.name}」执行 ${action}` : `Executed ${action} on ${svc.name}`)
      }
      if (detailNode) await loadNodeDetail(detailNode.id, metricRange)
      await loadNodes(false)
    } catch (err: any) {
      toast.error(err?.message || 'Service action failed')
    } finally {
      setSvcActionId('')
    }
  }

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">{t('nodes.title')}</h1>
          <p className="text-xs text-muted-foreground mt-1">{t('nodes.subtitle')}</p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {hasRemoteNodes && (
            <Button
              size="sm"
              variant={clusterStats.outdated > 0 || isUpdatingCluster ? 'default' : 'outline'}
              disabled={startingBatchUpdate || isUpdatingCluster}
              onClick={() => handleStartBatchUpdate(undefined, false)}
            >
              {startingBatchUpdate || isUpdatingCluster ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin" />
              ) : (
                <DownloadCloud className="h-3.5 w-3.5" />
              )}
              {isUpdatingCluster
                ? lang === 'zh'
                  ? `更新中 ${updateJob?.progress_pct ?? 0}%`
                  : `Updating ${updateJob?.progress_pct ?? 0}%`
                : lang === 'zh'
                  ? '一键更新版本'
                  : 'Update All Agents'}
              {!isUpdatingCluster && clusterStats.outdated > 0 && (
                <span className="ml-0.5 rounded-full bg-background/20 px-1.5 py-0.5 font-mono text-[10px] leading-none">
                  {clusterStats.outdated}
                </span>
              )}
            </Button>
          )}

          <Button size="sm" variant="outline" onClick={() => setAutoPruneOpen(true)}>
            <Sparkles className={`h-3.5 w-3.5 ${autoPruneStatus?.config.enabled ? 'text-emerald-400' : ''}`} />
            {lang === 'zh' ? '自动清理' : 'Auto Prune'}
            {autoPruneStatus?.config.enabled && (
              <span className="ml-0.5 h-1.5 w-1.5 rounded-full bg-emerald-400" />
            )}
          </Button>

          <Button size="sm" variant="outline" disabled={refreshing} onClick={() => loadNodes(true)}>
            <RefreshCw className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin' : ''}`} />
            {lang === 'zh' ? '刷新' : 'Refresh'}
          </Button>

          <Dialog
            open={createOpen}
            onOpenChange={(open) => {
              setCreateOpen(open)
              if (!open) {
                setInstallCmd('')
                setName('')
                setHostIP('')
                setSwarmMode('public')
                setSshSwarmMode('public')
                setSshOutput('')
                setSshPassword('')
                setSshKey('')
              }
            }}
          >
            <DialogTrigger asChild>
              <Button size="sm">
                <Plus className="h-3.5 w-3.5" /> {t('nodes.addRemote')}
              </Button>
            </DialogTrigger>
            <DialogContent className="max-w-xl">
              <DialogHeader>
                <DialogTitle>{t('nodes.dialogTitle')}</DialogTitle>
                <DialogDescription>{t('nodes.dialogDesc')}</DialogDescription>
              </DialogHeader>

              <Tabs defaultValue="manual">
                <TabsList className="w-full grid grid-cols-2">
                  <TabsTrigger value="manual">
                    <Terminal className="h-3.5 w-3.5" /> {lang === 'zh' ? '命令行一键接入' : 'Docker Command'}
                  </TabsTrigger>
                  <TabsTrigger value="ssh">
                    <Server className="h-3.5 w-3.5" /> {lang === 'zh' ? 'SSH 自动安装' : 'SSH One-Click'}
                  </TabsTrigger>
                </TabsList>

                <TabsContent value="manual">
                  {!installCmd ? (
                    <form onSubmit={handleCreate} className="space-y-4">
                      <div className="space-y-1.5">
                        <Label>{t('nodes.serverName')}</Label>
                        <Input placeholder="hk-edge-01" value={name} onChange={(e) => setName(e.target.value)} required />
                      </div>
                      <div className="space-y-1.5">
                        <Label>{t('nodes.hostIP')}</Label>
                        <Input placeholder="203.0.113.42" value={hostIP} onChange={(e) => setHostIP(e.target.value)} />
                      </div>
                      <div className="space-y-1.5">
                        <Label>{t('nodes.labels')}</Label>
                        <Input value={labelsText} onChange={(e) => setLabelsText(e.target.value)} />
                      </div>
                      <div className="space-y-1.5">
                        <Label>{lang === 'zh' ? 'Swarm 集群初始化模式' : 'Swarm Cluster Network Mode'}</Label>
                        <div className="grid grid-cols-3 gap-2">
                          {(
                            [
                              { id: 'public', zh: '公网集群', en: 'Public IP' },
                              { id: 'private', zh: '内网集群', en: 'Private LAN' },
                              { id: 'none', zh: '暂不初始化', en: 'Skip Init' },
                            ] as const
                          ).map((opt) => (
                            <button
                              key={opt.id}
                              type="button"
                              onClick={() => setSwarmMode(opt.id)}
                              className={cn(
                                'cursor-pointer rounded-lg border px-2.5 py-2 text-center text-xs font-medium transition-colors',
                                swarmMode === opt.id
                                  ? 'border-foreground bg-foreground text-background'
                                  : 'border-border bg-secondary/40 text-muted-foreground hover:text-foreground',
                              )}
                            >
                              {lang === 'zh' ? opt.zh : opt.en}
                            </button>
                          ))}
                        </div>
                        <p className="text-[11px] leading-relaxed text-muted-foreground">
                          {swarmMode === 'public'
                            ? lang === 'zh'
                              ? 'Agent 接入后自动使用公网 IPv4 初始化 Swarm，适合内网隔离或跨机房服务器（节点间需放行 TCP 2377、TCP/UDP 7946、UDP 4789）。'
                              : 'Auto-initialize Swarm using public IPv4 on startup (for cross-region or isolated cloud hosts; open TCP 2377, TCP/UDP 7946, UDP 4789).'
                            : swarmMode === 'private'
                              ? lang === 'zh'
                                ? 'Agent 接入后自动探测宿主机私网 IP 初始化 Swarm，适合同 VPC/局域网互通机器（低延迟、免公网流量）。'
                                : 'Auto-initialize Swarm using host private VPC/LAN IPv4 on startup.'
                              : lang === 'zh'
                                ? '仅安装并连接 Agent，不自动初始化 Swarm（适合稍后加入其他已有集群的节点）。'
                                : 'Install Agent only without initializing Swarm (ideal when joining an existing cluster later).'}
                        </p>
                      </div>
                      <DialogFooter>
                        <Button type="submit" disabled={loading}>
                          {loading ? t('nodes.generating') : t('nodes.generateCmd')}
                        </Button>
                      </DialogFooter>
                    </form>
                  ) : (
                    <div className="space-y-4">
                      <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/5 p-3 text-xs text-emerald-400">
                        {t('nodes.registeredHint')}
                      </div>
                      <div className="relative rounded-lg border border-border bg-black/60 p-3.5 font-mono text-[11px] leading-relaxed text-zinc-200 overflow-x-auto">
                        <pre className="whitespace-pre-wrap break-all pr-24">{installCmd}</pre>
                        <Button size="sm" variant="secondary" className="absolute right-2.5 top-2.5 h-7 px-2" onClick={handleCopy}>
                          {copied ? <Check className="h-3.5 w-3.5 text-emerald-400" /> : <Copy className="h-3.5 w-3.5" />}
                          {copied ? t('common.copied') : t('common.copy')}
                        </Button>
                      </div>
                      <DialogFooter>
                        <Button variant="outline" onClick={() => setCreateOpen(false)}>
                          {t('common.done')}
                        </Button>
                      </DialogFooter>
                    </div>
                  )}
                </TabsContent>

                <TabsContent value="ssh">
                  <form onSubmit={handleSSHBootstrap} className="space-y-3.5">
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                      <div className="space-y-1.5">
                        <Label>{t('nodes.serverName')}</Label>
                        <Input placeholder="sg-worker-02" value={sshName} onChange={(e) => setSshName(e.target.value)} required />
                      </div>
                      <div className="space-y-1.5">
                        <Label>{lang === 'zh' ? 'SSH 主机 IP / 域名' : 'SSH Host'}</Label>
                        <Input className="font-mono" placeholder="203.0.113.88" value={sshHost} onChange={(e) => setSshHost(e.target.value)} required />
                      </div>
                    </div>
                    <div className="grid grid-cols-2 gap-3 sm:grid-cols-3">
                      <div className="space-y-1.5">
                        <Label>{lang === 'zh' ? '用户名' : 'Username'}</Label>
                        <Input className="font-mono" value={sshUser} onChange={(e) => setSshUser(e.target.value)} />
                      </div>
                      <div className="space-y-1.5">
                        <Label>{lang === 'zh' ? '端口' : 'Port'}</Label>
                        <Input type="number" className="font-mono" value={sshPort} onChange={(e) => setSshPort(e.target.value)} />
                      </div>
                      <div className="col-span-2 space-y-1.5 sm:col-span-1">
                        <Label>{lang === 'zh' ? '密码（可选）' : 'Password (opt)'}</Label>
                        <Input type="password" value={sshPassword} onChange={(e) => setSshPassword(e.target.value)} />
                      </div>
                    </div>
                    <div className="space-y-1.5">
                      <Label>{lang === 'zh' ? 'SSH 私钥（推荐，仅本次引导使用，绝不落盘存储）' : 'SSH Private Key (ephemeral, never persisted)'}</Label>
                      <Textarea
                        className="font-mono text-[11px] min-h-[84px]"
                        placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
                        value={sshKey}
                        onChange={(e) => setSshKey(e.target.value)}
                      />
                    </div>
                    <div className="space-y-1.5">
                      <Label>{lang === 'zh' ? 'Swarm 集群初始化模式' : 'Swarm Cluster Network Mode'}</Label>
                      <div className="grid grid-cols-3 gap-2">
                        {(
                          [
                            { id: 'public', zh: '公网集群', en: 'Public IP' },
                            { id: 'private', zh: '内网集群', en: 'Private LAN' },
                            { id: 'none', zh: '暂不初始化', en: 'Skip Init' },
                          ] as const
                        ).map((opt) => (
                          <button
                            key={opt.id}
                            type="button"
                            onClick={() => setSshSwarmMode(opt.id)}
                            className={cn(
                              'cursor-pointer rounded-lg border px-2.5 py-2 text-center text-xs font-medium transition-colors',
                              sshSwarmMode === opt.id
                                ? 'border-foreground bg-foreground text-background'
                                : 'border-border bg-secondary/40 text-muted-foreground hover:text-foreground',
                            )}
                          >
                            {lang === 'zh' ? opt.zh : opt.en}
                          </button>
                        ))}
                      </div>
                      <p className="text-[11px] leading-relaxed text-muted-foreground">
                        {sshSwarmMode === 'public'
                          ? lang === 'zh'
                            ? '安装后自动以公网 IPv4 初始化 Swarm（适合内网不互通的多台云服务器）。'
                            : 'Auto-init Swarm with public IPv4 after bootstrap.'
                          : sshSwarmMode === 'private'
                            ? lang === 'zh'
                              ? '安装后自动以宿主机内网 IP 初始化 Swarm（适合同 VPC/局域网互通机器）。'
                              : 'Auto-init Swarm with host private IP after bootstrap.'
                            : lang === 'zh'
                              ? '仅安装 Agent，不自动初始化 Swarm。'
                              : 'Install Agent only without initializing Swarm.'}
                      </p>
                    </div>
                    {sshOutput && (
                      <pre className="max-h-36 overflow-y-auto rounded-lg border border-border bg-black/60 p-3 font-mono text-[11px] text-zinc-300 whitespace-pre-wrap">
                        {sshOutput}
                      </pre>
                    )}
                    <DialogFooter>
                      <Button type="submit" disabled={sshRunning}>
                        {sshRunning
                          ? lang === 'zh' ? '正在通过 SSH 安装 Agent...' : 'Installing via SSH...'
                          : lang === 'zh' ? '立即通过 SSH 一键纳管' : 'Bootstrap via SSH'}
                      </Button>
                    </DialogFooter>
                  </form>
                </TabsContent>
              </Tabs>
            </DialogContent>
          </Dialog>
        </div>
      </div>

      {/* Cluster Summary KPIs */}
      {nodes.length > 0 && (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
          <Card>
            <CardContent className="p-4">
              <div className="flex items-center justify-between text-[11px] text-muted-foreground">
                <span>{lang === 'zh' ? '集群与主机在线' : 'Clusters & Hosts'}</span>
                <Server className="h-3.5 w-3.5 text-sky-400" />
              </div>
              <div className="mt-2 flex items-baseline gap-2 font-mono">
                <span className="text-xl font-semibold tabular-nums">{clusterStats.onlineMachines}</span>
                <span className="text-xs text-muted-foreground">/ {clusterStats.totalMachines} {lang === 'zh' ? '台主机在线' : 'hosts online'}</span>
                {clusterStats.outdated > 0 && (
                  <Badge variant="warning" className="ml-auto text-[10px]">
                    {clusterStats.outdated} {lang === 'zh' ? '待更新' : 'outdated'}
                  </Badge>
                )}
              </div>
              <div className="mt-1 font-mono text-[10px] text-muted-foreground">
                {clusterStats.online}/{clusterStats.total} {lang === 'zh' ? '个接入集群' : 'clusters'}
              </div>
            </CardContent>
          </Card>

          <Card>
            <CardContent className="p-4">
              <div className="flex items-center justify-between text-[11px] text-muted-foreground">
                <span>{lang === 'zh' ? '集群总算力' : 'Fleet Capacity'}</span>
                <Cpu className="h-3.5 w-3.5 text-violet-400" />
              </div>
              <div className="mt-2 flex items-baseline justify-between gap-2 font-mono">
                <span className="text-xl font-semibold tabular-nums">{clusterStats.totalCores}c</span>
                <span className="text-xs text-muted-foreground">{formatBytes(clusterStats.totalMem)}</span>
              </div>
              <div className="mt-1 font-mono text-[10px] text-muted-foreground">
                Avg CPU {clusterStats.avgCPU.toFixed(1)}% · RAM {clusterStats.avgMem.toFixed(1)}%
              </div>
            </CardContent>
          </Card>

          <Card>
            <CardContent className="p-4">
              <div className="flex items-center justify-between text-[11px] text-muted-foreground">
                <span>{lang === 'zh' ? '工作负载分布' : 'Workloads'}</span>
                <Layers className="h-3.5 w-3.5 text-emerald-400" />
              </div>
              <div className="mt-2 flex items-baseline justify-between gap-2 font-mono">
                <span className="text-xl font-semibold tabular-nums">
                  {clusterStats.runningServices}
                  <span className="text-xs font-normal text-muted-foreground">/{clusterStats.totalServices}</span>
                </span>
                <span className="text-[11px] text-muted-foreground">
                  {clusterStats.runningContainers}/{clusterStats.totalContainers} {t('nodes.containers')}
                </span>
              </div>
            </CardContent>
          </Card>

          <Card>
            <CardContent className="p-4">
              <div className="flex items-center justify-between text-[11px] text-muted-foreground">
                <span>{lang === 'zh' ? '节点负载健康' : 'Load Health'}</span>
                <Activity className="h-3.5 w-3.5 text-amber-400" />
              </div>
              <div className="mt-2.5 flex flex-wrap items-center gap-1.5 font-mono text-[10px]">
                <Badge variant="success" className="text-[10px]">
                  {lang === 'zh' ? '低负载' : 'Low'} {clusterStats.loadCounts.low}
                </Badge>
                <Badge variant="warning" className="text-[10px]">
                  {lang === 'zh' ? '中等' : 'Med'} {clusterStats.loadCounts.medium}
                </Badge>
                <Badge variant="destructive" className="text-[10px]">
                  {lang === 'zh' ? '高负载' : 'High'} {clusterStats.loadCounts.high}
                </Badge>
                {clusterStats.loadCounts.offline > 0 && (
                  <Badge variant="secondary" className="text-[10px]">
                    {lang === 'zh' ? '离线' : 'Off'} {clusterStats.loadCounts.offline}
                  </Badge>
                )}
              </div>
            </CardContent>
          </Card>
        </div>
      )}

      {/* Real-Time Batch / Single Agent Update Progress Card */}
      {showUpdateCard && updateJob && (
        <AgentUpdateProgressCard
          job={updateJob}
          onDismiss={() => setUpdateJobDismissedId(updateJob.id)}
          onRetryNode={(nid) => handleStartBatchUpdate([nid], true)}
        />
      )}

      {/* Search & Filter Toolbar */}
      {nodes.length > 0 && (
        <div className="flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
          <div className="relative w-full sm:max-w-xs">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
            <Input
              className="h-8 pl-8 text-xs"
              placeholder={lang === 'zh' ? '搜索节点名称、IP、标签或版本...' : 'Filter by name, IP, label or version...'}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <div className="inline-flex rounded-lg border border-border bg-secondary/50 p-0.5 text-[11px]">
              {(['all', 'online', 'offline'] as const).map((st) => (
                <button
                  key={st}
                  type="button"
                  onClick={() => setStatusFilter(st)}
                  className={cn(
                    'cursor-pointer rounded-md px-2.5 py-1 transition-colors',
                    statusFilter === st ? 'bg-background font-medium text-foreground shadow-xs' : 'text-muted-foreground hover:text-foreground',
                  )}
                >
                  {st === 'all' ? (lang === 'zh' ? '全部' : 'All') : st === 'online' ? t('common.online') : t('common.offline')}
                </button>
              ))}
            </div>
            {allLabels.length > 0 && (
              <div className="flex flex-wrap items-center gap-1">
                {allLabels.slice(0, 8).map((lb) => (
                  <button
                    key={lb}
                    type="button"
                    onClick={() => setLabelFilter((prev) => (prev === lb ? '' : lb))}
                    className={cn(
                      'inline-flex cursor-pointer items-center gap-1 rounded-full border px-2 py-0.5 font-mono text-[10px] transition-colors',
                      labelFilter === lb
                        ? 'border-foreground bg-foreground text-background'
                        : 'border-border bg-secondary/40 text-muted-foreground hover:text-foreground',
                    )}
                  >
                    <Tag className="h-2.5 w-2.5" />
                    {lb}
                  </button>
                ))}
              </div>
            )}
          </div>
        </div>
      )}

      {/* Node Cards Grid */}
      {loaded && nodes.length === 0 ? (
        <Card className="border-dashed">
          <CardContent className="flex flex-col items-center justify-center py-14 text-center sm:py-16">
            <div className="mb-4 flex h-12 w-12 items-center justify-center rounded-2xl border border-border bg-secondary">
              <Server className="h-5 w-5 text-muted-foreground" />
            </div>
            <h3 className="text-sm font-semibold">{t('nodes.emptyControlPlaneTitle')}</h3>
            <p className="mt-1.5 max-w-md text-xs leading-relaxed text-muted-foreground">
              {t('nodes.emptyControlPlaneDesc')}
            </p>
            <Button className="mt-5" size="sm" onClick={() => setCreateOpen(true)}>
              <Plus className="h-3.5 w-3.5" /> {t('nodes.addRemote')}
            </Button>
          </CardContent>
        </Card>
      ) : filteredNodes.length === 0 ? (
        <Card className="border-dashed">
          <CardContent className="py-10 text-center text-xs text-muted-foreground">
            {lang === 'zh' ? '没有匹配当前筛选条件的服务器节点。' : 'No servers match the current filter.'}
          </CardContent>
        </Card>
      ) : (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
          {filteredNodes.map((node) => {
            const m = node.cluster_metrics ?? node.live_metrics
            const isMultiNode = (node.cluster_node_count ?? 1) > 1
            const totalCores = node.cluster_cpu_cores || node.system_info.cpu_cores || 0
            const totalMemBytes = m?.mem_total_bytes || node.cluster_mem_total_bytes || node.system_info.mem_total_bytes || 0
            const loadMeta = getNodeLoadMeta(node, lang)
            const displayIP = node.public_ip
            const latency = nodeLatencies[node.id]
            return (
              <Card
                key={node.id}
                onClick={() => {
                  setDetailTab('metrics')
                  setDetailNodeId(node.id)
                }}
                className="cursor-pointer transition-all hover:border-foreground/30 hover:shadow-md"
              >
                <CardHeader className="pb-3">
                  <div className="flex items-start justify-between gap-2">
                    <div className="flex min-w-0 flex-1 items-center gap-2.5">
                      <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-secondary border border-border">
                        {isMultiNode ? (
                          <Network className="h-4 w-4 text-violet-400" />
                        ) : (
                          <Server className="h-4 w-4 text-sky-400" />
                        )}
                      </div>
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="font-semibold text-sm truncate">{node.name}</span>
                          <Badge variant={node.mode === 'local' ? 'info' : 'secondary'} className="shrink-0 whitespace-nowrap text-[10px]">
                            {statusLabel(node.mode)}
                          </Badge>
                          {isMultiNode && (
                            <Badge variant="outline" className="shrink-0 whitespace-nowrap border-violet-500/30 bg-violet-500/10 text-[10px] text-violet-500 dark:text-violet-300">
                              Swarm · {node.cluster_online_nodes ?? 1}/{node.cluster_node_count} {lang === 'zh' ? '节点' : 'nodes'}
                            </Badge>
                          )}
                          {node.needs_update && (
                            <Badge variant="warning" className="shrink-0 whitespace-nowrap text-[10px]">
                              {lang === 'zh' ? '可更新' : 'Update'}
                            </Badge>
                          )}
                        </div>
                        <div className="mt-0.5 flex items-center gap-1.5 truncate text-[11px] font-mono text-muted-foreground">
                          <span className="truncate" title={displayIP}>{displayIP ? `${t('nodes.publicIP')} ${displayIP}` : t('nodes.noPublicIP')}</span>
                          {displayIP && (
                            <button
                              type="button"
                              title={lang === 'zh' ? '复制 IP' : 'Copy IP'}
                              onClick={(e) => {
                                e.stopPropagation()
                                navigator.clipboard.writeText(displayIP)
                                toast.success(lang === 'zh' ? `已复制 ${displayIP}` : `Copied ${displayIP}`)
                              }}
                              className="inline-flex shrink-0 cursor-pointer text-muted-foreground/70 hover:text-foreground"
                            >
                              <Copy className="h-2.5 w-2.5" />
                            </button>
                          )}
                          <span>· {node.system_info.arch || 'linux'}</span>
                        </div>
                        <div className="mt-0.5 flex items-center gap-2 truncate font-mono text-[10px] text-muted-foreground/80">
                          <span>Agent v{node.agent_version || '—'}</span>
                          {isMultiNode && (
                            <span className="text-violet-400">
                              {lang === 'zh'
                                ? `已聚合 ${node.cluster_sampled_nodes ?? 1}/${node.cluster_node_count} 节点监控`
                                : `${node.cluster_sampled_nodes ?? 1}/${node.cluster_node_count} nodes reporting`}
                            </span>
                          )}
                          {typeof latency === 'number' && (
                            <span className="text-emerald-500">{latency}ms</span>
                          )}
                        </div>
                      </div>
                    </div>
                    <div className="flex shrink-0 flex-col items-end gap-1">
                      <Badge variant={node.status === 'online' ? 'success' : 'destructive'} className="whitespace-nowrap">
                        <StatusDot status={node.status} />
                        {statusLabel(node.status)}
                      </Badge>
                      <span
                        className={cn(
                          'inline-flex items-center gap-1 rounded-full border px-1.5 py-0.5 font-mono text-[9px] leading-none font-medium',
                          loadMeta.badgeClass,
                        )}
                      >
                        <span className={cn('h-1.5 w-1.5 rounded-full', loadMeta.dotClass)} />
                        {loadMeta.shortLabel}
                      </span>
                    </div>
                  </div>

                  {node.labels && node.labels.length > 0 && (
                    <div className="mt-2 flex flex-wrap gap-1">
                      {node.labels.map((lb) => (
                        <Badge key={lb} variant="outline" className="font-mono text-[10px] px-1.5 py-0">
                          {lb}
                        </Badge>
                      ))}
                    </div>
                  )}
                </CardHeader>

                <CardContent className="space-y-3">
                  <div className="space-y-2 text-xs font-mono tabular-nums">
                    <div className="space-y-1">
                      <div className="flex justify-between text-[11px]">
                        <span className="text-muted-foreground">
                          {isMultiNode ? (lang === 'zh' ? '集群 CPU' : 'Cluster CPU') : t('nodes.cpu')} ({totalCores || '—'}c)
                        </span>
                        <span>{(m?.cpu_pct ?? 0).toFixed(1)}%</span>
                      </div>
                      <MetricBar value={m?.cpu_pct ?? 0} color="sky" />
                    </div>
                    <div className="space-y-1">
                      <div className="flex justify-between text-[11px]">
                        <span className="text-muted-foreground">
                          {isMultiNode ? (lang === 'zh' ? '集群内存' : 'Cluster RAM') : t('nodes.mem')}
                        </span>
                        <span>{m ? `${formatBytes(m.mem_used_bytes)} / ${formatBytes(totalMemBytes)}` : '—'}</span>
                      </div>
                      <MetricBar value={m?.mem_pct ?? 0} color="violet" />
                    </div>
                    <div className="space-y-1">
                      <div className="flex justify-between text-[11px]">
                        <span className="text-muted-foreground">
                          {isMultiNode ? (lang === 'zh' ? '集群磁盘' : 'Cluster Disk') : t('nodes.disk')}
                        </span>
                        <span>
                          {m && m.disk_total_bytes > 0
                            ? `${formatBytes(m.disk_used_bytes)} / ${formatBytes(m.disk_total_bytes)} (${m.disk_pct.toFixed(0)}%)`
                            : `${(m?.disk_pct ?? 0).toFixed(1)}%`}
                        </span>
                      </div>
                      <MetricBar value={m?.disk_pct ?? 0} color="amber" />
                    </div>
                  </div>

                  <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1 border-t border-border/60 pt-2 text-[11px] text-muted-foreground font-mono">
                    <span>
                      {m ? `↓ ${formatRate(m.net_rx_bps)} · ↑ ${formatRate(m.net_tx_bps)}` : `Docker: ${node.docker_available ? node.system_info.docker_version || t('nodes.dockerReady') : t('nodes.dockerDisconnected')}`}
                    </span>
                    <span>
                      {node.running_services ?? 0}/{node.service_count ?? 0} {lang === 'zh' ? '服务' : 'svc'} · {node.running_containers}/{node.container_count} {t('nodes.containers')}
                    </span>
                  </div>

                  <div className="flex flex-wrap items-center justify-between gap-2 pt-1" onClick={(e) => e.stopPropagation()}>
                    <span className="text-[10px] font-mono text-muted-foreground">
                      {t('nodes.uptime')} {formatUptime(node.system_info.uptime_sec, lang)} · {t('nodes.seen')} {formatRelativeTime(node.last_seen_at, lang)}
                    </span>
                    <div className="flex flex-wrap items-center gap-0.5">
                      {canDiagnose && (isMultiNode || node.swarm_role === 'manager') && <NetworkDiagnostics node={node} />}
                      <Button
                        variant="ghost"
                        size="icon"
                        className="h-7 w-7"
                        title={lang === 'zh' ? '编辑节点配置' : 'Edit node'}
                        onClick={() => openEditNode(node)}
                      >
                        <Pencil className="h-3.5 w-3.5" />
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon"
                        className="h-7 w-7"
                        disabled={pingingNodeId === node.id || node.status !== 'online'}
                        title={lang === 'zh' ? '测试节点延迟 (Ping)' : 'Ping latency'}
                        onClick={() => handlePing(node)}
                      >
                        {pingingNodeId === node.id ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Wifi className="h-3.5 w-3.5" />}
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon"
                        className="h-7 w-7"
                        disabled={syncingNodeId === node.id || node.status !== 'online'}
                        title={lang === 'zh' ? '同步反向代理路由' : 'Sync proxy routes'}
                        onClick={() => handleSyncRoutes(node)}
                      >
                        {syncingNodeId === node.id ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Route className="h-3.5 w-3.5" />}
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon"
                        className="h-7 w-7"
                        disabled={pruningNodeId === node.id || node.status !== 'online'}
                        title={lang === 'zh' ? '清理无用容器与镜像 (Prune)' : 'Prune Docker cache'}
                        onClick={() => handlePrune(node)}
                      >
                        {pruningNodeId === node.id ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Wrench className="h-3.5 w-3.5" />}
                      </Button>
                      {node.mode !== 'local' && (
                        <>
                          <Button
                            variant="ghost"
                            size="icon"
                            className={cn('h-7 w-7', node.needs_update && 'text-amber-500 hover:text-amber-400')}
                            disabled={startingBatchUpdate || isUpdatingCluster || node.status !== 'online'}
                            title={lang === 'zh' ? '更新该节点 Agent' : 'Update node Agent'}
                            onClick={() => handleStartBatchUpdate([node.id], true)}
                          >
                            <DownloadCloud className="h-3.5 w-3.5" />
                          </Button>
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-7 w-7"
                            title={lang === 'zh' ? '重置令牌 / 获取重连命令' : 'Rotate token / Reconnect command'}
                            onClick={() => {
                              setRotateNode(node)
                              setRotatedCmd('')
                              setCopiedRotated(false)
                            }}
                          >
                            <KeyRound className="h-3.5 w-3.5" />
                          </Button>
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-7 w-7 text-rose-400 hover:text-rose-300"
                            title={lang === 'zh' ? '移除节点' : 'Delete node'}
                            onClick={() => setDeleteNodeTarget(node)}
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </Button>
                        </>
                      )}
                    </div>
                  </div>
                </CardContent>
              </Card>
            )
          })}
        </div>
      )}

      {/* Cluster Detail Modal Dialog (opens on clicking a cluster card) */}
      <Dialog open={!!detailNode} onOpenChange={(o) => !o && setDetailNodeId('')}>
        <DialogContent className="max-w-5xl w-[95vw] max-h-[90dvh] overflow-y-auto p-5 sm:p-6">
          {detailNode && (
            <>
              <DialogHeader className="pr-8">
                <div className="flex flex-wrap items-start justify-between gap-3">
                  <div className="min-w-0">
                    <DialogTitle className="flex flex-wrap items-center gap-2 text-base">
                      {(detailNode.cluster_node_count ?? 1) > 1 ? (
                        <Network className="h-4 w-4 text-violet-400" />
                      ) : (
                        <Server className="h-4 w-4 text-sky-400" />
                      )}
                      <span>{detailNode.name}</span>
                      <Badge variant={detailNode.status === 'online' ? 'success' : 'destructive'} className="text-[10px]">
                        <StatusDot status={detailNode.status} />
                        {statusLabel(detailNode.status)}
                      </Badge>
                      {(detailNode.cluster_node_count ?? 1) > 1 && (
                        <Badge variant="outline" className="border-violet-500/30 bg-violet-500/10 text-[10px] text-violet-500 dark:text-violet-300">
                          Swarm · {detailNode.cluster_online_nodes ?? 1}/{detailNode.cluster_node_count} {lang === 'zh' ? '节点在线' : 'nodes'}
                        </Badge>
                      )}
                      {detailNode.needs_update && (
                        <Badge variant="warning" className="text-[10px]">
                          v{detailNode.agent_version || '—'} → v{detailNode.target_version}
                        </Badge>
                      )}
                    </DialogTitle>
                    <DialogDescription className="font-mono mt-1.5">
                      {detailNode.public_ip ? `${t('nodes.publicIP')} ${detailNode.public_ip}` : t('nodes.noPublicIP')}
                      {' · '}
                      {detailNode.cluster_cpu_cores || detailNode.system_info.cpu_cores || '—'}c /{' '}
                      {formatBytes(detailNode.cluster_mem_total_bytes || detailNode.system_info.mem_total_bytes)}
                      {' · '}
                      {detailNode.system_info.platform || detailNode.system_info.os}
                      {' · '}Agent v{detailNode.agent_version || '—'}
                    </DialogDescription>
                  </div>

                  <div className="flex flex-wrap items-center gap-1.5">
                    <Button size="sm" variant="outline" asChild>
                      <Link to="/migrate" onClick={() => setDetailNodeId('')}>
                        <ArrowRightLeft className="h-3.5 w-3.5" /> {lang === 'zh' ? '应用迁移' : 'Migrate'}
                      </Link>
                    </Button>
                    <Button size="sm" variant="outline" asChild>
                      <Link to="/monitoring" onClick={() => setDetailNodeId('')}>
                        <Activity className="h-3.5 w-3.5" /> {lang === 'zh' ? '监控中心' : 'Monitoring'}
                      </Link>
                    </Button>
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => {
                        openEditNode(detailNode)
                      }}
                    >
                      <Pencil className="h-3.5 w-3.5" /> {lang === 'zh' ? '编辑' : 'Edit'}
                    </Button>
                  </div>
                </div>
              </DialogHeader>

              <div className="space-y-4">
                <Tabs value={detailTab} onValueChange={setDetailTab}>
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <TabsList>
                      <TabsTrigger value="metrics">
                        <Cpu className="h-3.5 w-3.5" />{' '}
                        {(detailNode.cluster_node_count ?? 1) > 1
                          ? lang === 'zh'
                            ? '集群监控'
                            : 'Cluster Metrics'
                          : lang === 'zh'
                            ? '实时监控'
                            : 'Metrics'}
                      </TabsTrigger>
                      <TabsTrigger value="swarm">
                        <Network className="h-3.5 w-3.5" /> Docker Swarm
                      </TabsTrigger>
                      <TabsTrigger value="services">
                        <Layers className="h-3.5 w-3.5" /> {lang === 'zh' ? '托管服务' : 'Services'} ({nodeServices.length})
                      </TabsTrigger>
                      <TabsTrigger value="containers">
                        <Box className="h-3.5 w-3.5" /> {lang === 'zh' ? '集群容器' : 'Containers'} ({nodeContainers.length})
                      </TabsTrigger>
                      <TabsTrigger value="resources">
                        <Layers className="h-3.5 w-3.5" /> {lang === 'zh' ? '镜像 / 卷 / 网络' : 'Images / Volumes / Nets'}
                      </TabsTrigger>
                    </TabsList>

                    {detailTab === 'metrics' && (
                      <div className="inline-flex rounded-lg border border-border bg-secondary/50 p-0.5 font-mono text-[11px]">
                        {METRIC_RANGES.map((r) => (
                          <button
                            key={r}
                            type="button"
                            onClick={() => setMetricRange(r)}
                            className={cn(
                              'cursor-pointer rounded-md px-2 py-0.5 transition-colors',
                              metricRange === r ? 'bg-background font-medium text-foreground shadow-xs' : 'text-muted-foreground hover:text-foreground',
                            )}
                          >
                            {r}
                          </button>
                        ))}
                      </div>
                    )}
                  </div>

                  {/* TAB 1: CLUSTER-WIDE METRICS */}
                  <TabsContent value="metrics" className="space-y-4">
                    {(detailNode.cluster_metrics ?? detailNode.live_metrics) && (() => {
                      const cm = detailNode.cluster_metrics ?? detailNode.live_metrics!
                      return (
                        <div className="flex flex-wrap items-center gap-x-5 gap-y-1 rounded-lg border border-border/60 bg-secondary/30 px-3.5 py-2 font-mono text-xs tabular-nums text-muted-foreground">
                          <span>CPU {cm.cpu_pct.toFixed(1)}%</span>
                          <span>
                            RAM {formatBytes(cm.mem_used_bytes)} / {formatBytes(cm.mem_total_bytes)} ({cm.mem_pct.toFixed(1)}%)
                          </span>
                          <span>
                            Disk {formatBytes(cm.disk_used_bytes)} / {formatBytes(cm.disk_total_bytes)} ({cm.disk_pct.toFixed(1)}%)
                          </span>
                          <span>↓ {formatRate(cm.net_rx_bps)} ↑ {formatRate(cm.net_tx_bps)}</span>
                          <span>Disk I/O {formatRate(cm.disk_read_bps + cm.disk_write_bps)}</span>
                          <span>Load {cm.load1?.toFixed(2) ?? '0.00'}</span>
                        </div>
                      )
                    })()}

                    <div className="grid grid-cols-1 gap-5 lg:grid-cols-2">
                      <div>
                        <div className="mb-2 text-xs font-medium text-muted-foreground">
                          {(detailNode.cluster_node_count ?? 1) > 1
                            ? lang === 'zh'
                              ? '整个集群 CPU 与内存使用率 (%)'
                              : 'Cluster-Wide CPU & Memory (%)'
                            : t('nodes.cpuMemChart')}
                        </div>
                        <TelemetryAreaChart
                          data={hostSeries}
                          yDomain={[0, 100]}
                          yUnit="%"
                          series={[
                            { key: 'cpu_pct', label: lang === 'zh' ? 'CPU 总计' : 'CPU Total', color: '#38bdf8', unit: '%' },
                            { key: 'mem_pct', label: lang === 'zh' ? '内存' : 'Memory', color: '#a78bfa', unit: '%' },
                          ]}
                        />
                      </div>
                      <div>
                        <div className="mb-2 text-xs font-medium text-muted-foreground">
                          {(detailNode.cluster_node_count ?? 1) > 1
                            ? lang === 'zh'
                              ? '整个集群网络总带宽 (Bytes/s)'
                              : 'Cluster-Wide Network Throughput'
                            : t('nodes.netChart')}
                        </div>
                        <TelemetryAreaChart
                          data={hostSeries}
                          valueFormatter={(v) => formatRate(v)}
                          series={[
                            { key: 'net_rx_bps', label: lang === 'zh' ? '入站 Rx' : 'Inbound Rx', color: '#10b981' },
                            { key: 'net_tx_bps', label: lang === 'zh' ? '出站 Tx' : 'Outbound Tx', color: '#f59e0b' },
                          ]}
                        />
                      </div>
                    </div>

                    {/* Multi-node member breakdown with direct drill-down to server monitoring detail */}
                    {detailNode.cluster_members && detailNode.cluster_members.length > 1 && (
                      <div className="space-y-2">
                        <div className="flex items-center justify-between text-xs font-medium text-muted-foreground">
                          <span>{lang === 'zh' ? '集群各成员服务器实时状态（点击查看单机监控详情）' : 'Cluster Member Servers'}</span>
                          <span className="font-mono text-[11px]">
                            {detailNode.cluster_members.length} {lang === 'zh' ? '台主机' : 'servers'}
                          </span>
                        </div>
                        <div className="rounded-lg border border-border/70">
                          <Table>
                            <TableHeader>
                              <TableRow>
                                <TableHead>{lang === 'zh' ? '服务器名称' : 'Server'}</TableHead>
                                <TableHead>{lang === 'zh' ? '角色 / Agent' : 'Role / Agent'}</TableHead>
                                <TableHead className="text-right">CPU</TableHead>
                                <TableHead className="text-right">{lang === 'zh' ? '内存' : 'Memory'}</TableHead>
                                <TableHead className="text-right">{lang === 'zh' ? '磁盘' : 'Disk'}</TableHead>
                                <TableHead className="text-right">{lang === 'zh' ? '容器' : 'Containers'}</TableHead>
                              </TableRow>
                            </TableHeader>
                            <TableBody>
                              {detailNode.cluster_members.map((ms) => (
                                <TableRow key={ms.id} className="font-mono text-xs">
                                  <TableCell>
                                    <Link
                                      to={`/monitoring/servers/${encodeURIComponent(ms.id)}`}
                                      onClick={() => setDetailNodeId('')}
                                      className="inline-flex items-center gap-1 font-medium text-sky-400 hover:underline"
                                    >
                                      {ms.display_name}
                                      <ArrowUpRight className="h-3 w-3" />
                                    </Link>
                                    <div className="text-[10px] text-muted-foreground">
                                      {ms.host_ip || '—'} · {ms.system_info.cpu_cores || '—'}c / {formatBytes(ms.system_info.mem_total_bytes)}
                                    </div>
                                  </TableCell>
                                  <TableCell>
                                    <div className="flex flex-wrap items-center gap-1">
                                      <Badge variant={ms.swarm_role === 'manager' ? 'info' : 'secondary'} className="text-[10px] capitalize">
                                        {ms.swarm_leader ? 'Leader' : ms.swarm_role || ms.mode}
                                      </Badge>
                                      <Badge
                                        variant={ms.agent_status === 'online' ? 'success' : ms.agent_status === 'deploying' ? 'warning' : 'secondary'}
                                        className="text-[10px]"
                                      >
                                        {ms.agent_status === 'online'
                                          ? lang === 'zh'
                                            ? 'Agent 在线'
                                            : 'Agent online'
                                          : ms.agent_status === 'deploying'
                                            ? lang === 'zh'
                                              ? '自动部署中'
                                              : 'Deploying'
                                            : lang === 'zh'
                                              ? '离线'
                                              : 'Offline'}
                                      </Badge>
                                    </div>
                                  </TableCell>
                                  <TableCell className="text-right tabular-nums text-sky-400">
                                    {ms.live_metrics ? `${ms.live_metrics.cpu_pct.toFixed(1)}%` : '—'}
                                  </TableCell>
                                  <TableCell className="text-right tabular-nums">
                                    {ms.live_metrics ? `${ms.live_metrics.mem_pct.toFixed(1)}%` : '—'}
                                  </TableCell>
                                  <TableCell className="text-right tabular-nums">
                                    {ms.live_metrics ? `${ms.live_metrics.disk_pct.toFixed(1)}%` : '—'}
                                  </TableCell>
                                  <TableCell className="text-right tabular-nums text-muted-foreground">
                                    {ms.running_containers}/{ms.container_count}
                                  </TableCell>
                                </TableRow>
                              ))}
                            </TableBody>
                          </Table>
                        </div>
                      </div>
                    )}
                  </TabsContent>

                  {/* TAB 2: DOCKER SWARM MANAGEMENT */}
                  <TabsContent value="swarm">
                    <NodeSwarmPanel
                      node={detailNode}
                      allNodes={nodes}
                      onTriggerAgentUpdate={(nid) => handleStartBatchUpdate([nid], true)}
                    />
                  </TabsContent>

                  {/* TAB: DOCKER IMAGES / VOLUMES / NETWORKS */}
                  <TabsContent value="resources">
                    <NodeDockerResourcesTab nodeId={detailNode.id} online={detailNode.status === 'online'} />
                  </TabsContent>

                  {/* TAB 3: MANAGED SERVICES ON CLUSTER */}
                  <TabsContent value="services">
                    {loadingDetail && nodeServices.length === 0 ? (
                      <div className="py-10 text-center text-xs text-muted-foreground">{t('common.loading')}</div>
                    ) : nodeServices.length === 0 ? (
                      <div className="rounded-lg border border-dashed border-border py-10 text-center text-xs text-muted-foreground">
                        {lang === 'zh' ? '当前集群上尚未调度任何托管服务。' : 'No managed services scheduled on this cluster.'}
                      </div>
                    ) : (
                      <Table>
                        <TableHeader>
                          <TableRow>
                            <TableHead>{lang === 'zh' ? '服务名称' : 'Service'}</TableHead>
                            <TableHead>{lang === 'zh' ? '类型 / 来源' : 'Type / Source'}</TableHead>
                            <TableHead>{lang === 'zh' ? '状态' : 'Status'}</TableHead>
                            <TableHead>{lang === 'zh' ? '副本 / 规格' : 'Replicas / Limits'}</TableHead>
                            <TableHead className="text-right">{t('common.action')}</TableHead>
                          </TableRow>
                        </TableHeader>
                        <TableBody>
                          {nodeServices.map((sv) => (
                            <TableRow key={sv.id}>
                              <TableCell>
                                <Link
                                  to={`/services/${sv.id}`}
                                  onClick={() => setDetailNodeId('')}
                                  className="inline-flex items-center gap-1 font-medium text-sky-400 hover:underline"
                                >
                                  {sv.name} <ArrowUpRight className="h-3 w-3" />
                                </Link>
                              </TableCell>
                              <TableCell className="font-mono text-[11px] text-muted-foreground">
                                <Badge variant="outline" className="mr-1.5 text-[10px]">{sv.type}</Badge>
                                <span className="truncate">{sv.image || sv.git_url || 'Compose'}</span>
                              </TableCell>
                              <TableCell>
                                <Badge variant={sv.status === 'running' ? 'success' : sv.status === 'error' ? 'destructive' : 'secondary'}>
                                  <StatusDot status={sv.status} /> {statusLabel(sv.status)}
                                </Badge>
                              </TableCell>
                              <TableCell className="font-mono text-[11px] text-muted-foreground">
                                {sv.replicas || 1}x · {sv.mem_limit_mb > 0 ? `${sv.mem_limit_mb}MB` : '∞'}
                              </TableCell>
                              <TableCell className="text-right">
                                <div className="flex items-center justify-end gap-1">
                                  <Button
                                    size="icon"
                                    variant="ghost"
                                    className="h-7 w-7 text-emerald-500"
                                    disabled={!!svcActionId}
                                    title={t('svc.start')}
                                    onClick={() => handleQuickServiceAction(sv, 'start')}
                                  >
                                    <Play className="h-3.5 w-3.5" />
                                  </Button>
                                  <Button
                                    size="icon"
                                    variant="ghost"
                                    className="h-7 w-7"
                                    disabled={!!svcActionId}
                                    title={t('svc.restart')}
                                    onClick={() => handleQuickServiceAction(sv, 'restart')}
                                  >
                                    <RotateCw className="h-3.5 w-3.5" />
                                  </Button>
                                  <Button
                                    size="icon"
                                    variant="ghost"
                                    className="h-7 w-7 text-amber-500"
                                    disabled={!!svcActionId}
                                    title={t('svc.stop')}
                                    onClick={() => handleQuickServiceAction(sv, 'stop')}
                                  >
                                    <Square className="h-3.5 w-3.5" />
                                  </Button>
                                  <Button
                                    size="icon"
                                    variant="ghost"
                                    className="h-7 w-7 text-sky-400"
                                    disabled={!!svcActionId}
                                    title={t('project.deploy')}
                                    onClick={() => handleQuickServiceAction(sv, 'deploy')}
                                  >
                                    <Rocket className="h-3.5 w-3.5" />
                                  </Button>
                                </div>
                              </TableCell>
                            </TableRow>
                          ))}
                        </TableBody>
                      </Table>
                    )}
                  </TabsContent>

                  {/* TAB 4: LIVE CONTAINERS ACROSS ENTIRE CLUSTER */}
                  <TabsContent value="containers">
                    {nodeContainers.length === 0 ? (
                      <div className="rounded-lg border border-dashed border-border py-10 text-center text-xs text-muted-foreground">
                        {t('mon.noContainers')}
                      </div>
                    ) : (
                      <Table>
                        <TableHeader>
                          <TableRow>
                            <TableHead>{t('mon.colContainer')}</TableHead>
                            <TableHead>{lang === 'zh' ? '所在服务器' : 'Server'}</TableHead>
                            <TableHead>{t('common.status')}</TableHead>
                            <TableHead>{t('mon.colCpu')}</TableHead>
                            <TableHead>{t('mon.colMem')}</TableHead>
                            <TableHead>{t('mon.colNet')}</TableHead>
                            <TableHead>{t('mon.colPids')}</TableHead>
                            <TableHead>{t('mon.colRestarts')}</TableHead>
                          </TableRow>
                        </TableHeader>
                        <TableBody>
                          {nodeContainers.map((c) => (
                            <TableRow key={c.container_id} className="font-mono">
                              <TableCell>
                                <div className="font-medium text-foreground">{c.container_name || c.container_id.slice(0, 12)}</div>
                                {c.image && <div className="max-w-[220px] truncate text-[10px] text-muted-foreground">{c.image}</div>}
                              </TableCell>
                              <TableCell className="text-[11px] text-muted-foreground">
                                {containerServerNames[c.node_id] || detailNode.name}
                              </TableCell>
                              <TableCell>
                                <Badge variant={c.status === 'running' ? 'success' : 'secondary'} className="text-[10px]">
                                  <StatusDot status={c.status} /> {c.status}
                                </Badge>
                              </TableCell>
                              <TableCell>{c.cpu_pct.toFixed(1)}%</TableCell>
                              <TableCell>
                                {formatBytes(c.mem_bytes)}
                                {c.mem_limit_bytes > 0 && <span className="text-muted-foreground"> ({c.mem_pct.toFixed(0)}%)</span>}
                              </TableCell>
                              <TableCell className="text-muted-foreground">
                                ↓ {formatRate(c.net_rx_bps)} / ↑ {formatRate(c.net_tx_bps)}
                              </TableCell>
                              <TableCell>{c.pids}</TableCell>
                              <TableCell>{c.restart_count}</TableCell>
                            </TableRow>
                          ))}
                        </TableBody>
                      </Table>
                    )}
                  </TabsContent>
                </Tabs>
              </div>
            </>
          )}
        </DialogContent>
      </Dialog>

      {/* Edit Node Dialog */}
      <Dialog open={!!editNode} onOpenChange={(o) => !savingEdit && !o && setEditNode(null)}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>{lang === 'zh' ? '编辑节点配置' : 'Edit Server Settings'}</DialogTitle>
            <DialogDescription>
              {lang === 'zh'
                ? '修改节点显示名称、对外公网 IP（用于端口直连跳转）与分类标签。'
                : 'Update the node name, public IP for direct links, and tags.'}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleSaveEdit} className="space-y-3.5">
            <div className="space-y-1.5">
              <Label>{t('nodes.serverName')}</Label>
              <Input value={editName} onChange={(e) => setEditName(e.target.value)} required />
            </div>
            <div className="space-y-1.5">
              <Label>{t('nodes.hostIP')}</Label>
              <Input className="font-mono" placeholder={editNode?.public_ip || '203.0.113.42'} value={editHostIP} onChange={(e) => setEditHostIP(e.target.value)} />
            </div>
            <div className="space-y-1.5">
              <Label>{t('nodes.labels')}</Label>
              <Input placeholder="edge,production,hk" value={editLabels} onChange={(e) => setEditLabels(e.target.value)} />
            </div>
            <DialogFooter>
              <Button type="button" variant="outline" disabled={savingEdit} onClick={() => setEditNode(null)}>
                {t('common.cancel')}
              </Button>
              <Button type="submit" disabled={savingEdit}>
                {savingEdit && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {t('common.save')}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Rotate Token / Reconnect Command Dialog */}
      <Dialog open={!!rotateNode} onOpenChange={(o) => !rotatingToken && !o && setRotateNode(null)}>
        <DialogContent className="max-w-xl">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <KeyRound className="h-4 w-4 text-amber-400" />
              {lang === 'zh' ? `重置节点令牌 · ${rotateNode?.name}` : `Rotate Agent Token · ${rotateNode?.name}`}
            </DialogTitle>
            <DialogDescription>
              {lang === 'zh'
                ? '重置后旧令牌将立即失效并断开当前 Agent 连接，请在目标服务器上执行新命令重新接入（已有服务数据不受影响）。'
                : 'Rotating invalidates the old token and disconnects the current Agent immediately. Run the new command on the target host to reconnect.'}
            </DialogDescription>
          </DialogHeader>
          {!rotatedCmd ? (
            <DialogFooter>
              <Button variant="outline" disabled={rotatingToken} onClick={() => setRotateNode(null)}>
                {t('common.cancel')}
              </Button>
              <Button variant="destructive" disabled={rotatingToken} onClick={handleRotateToken}>
                {rotatingToken && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {lang === 'zh' ? '确认重置并生成重连命令' : 'Rotate Token'}
              </Button>
            </DialogFooter>
          ) : (
            <div className="space-y-3">
              <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/5 p-3 text-xs text-emerald-400">
                {lang === 'zh'
                  ? '新令牌已生效！在目标服务器执行以下命令即可替换旧 Agent 容器并重新上线：'
                  : 'New token generated! Run the command below on the server to replace and reconnect the Agent:'}
              </div>
              <div className="relative rounded-lg border border-border bg-black/60 p-3.5 font-mono text-[11px] leading-relaxed text-zinc-200 overflow-x-auto">
                <pre className="whitespace-pre-wrap break-all pr-20">{rotatedCmd}</pre>
                <Button
                  size="sm"
                  variant="secondary"
                  className="absolute right-2.5 top-2.5 h-7 px-2"
                  onClick={() => {
                    navigator.clipboard.writeText(rotatedCmd)
                    setCopiedRotated(true)
                    toast.success(t('nodes.toastCopied'))
                    setTimeout(() => setCopiedRotated(false), 2000)
                  }}
                >
                  {copiedRotated ? <Check className="h-3.5 w-3.5 text-emerald-400" /> : <Copy className="h-3.5 w-3.5" />}
                  {copiedRotated ? t('common.copied') : t('common.copy')}
                </Button>
              </div>
              <DialogFooter>
                <Button variant="outline" onClick={() => setRotateNode(null)}>
                  {t('common.done')}
                </Button>
              </DialogFooter>
            </div>
          )}
        </DialogContent>
      </Dialog>

      {/* Delete Node Confirmation Dialog */}
      <Dialog open={!!deleteNodeTarget} onOpenChange={(o) => !deletingNode && !o && setDeleteNodeTarget(null)}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2 text-rose-500">
              <ShieldAlert className="h-4 w-4" />
              {lang === 'zh' ? `移除远端节点 · ${deleteNodeTarget?.name}` : `Remove Server · ${deleteNodeTarget?.name}`}
            </DialogTitle>
            <DialogDescription>{t('nodes.confirmDelete')}</DialogDescription>
          </DialogHeader>
          {(deleteNodeTarget?.service_count ?? 0) > 0 && (
            <div className="rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-600 dark:text-amber-400">
              {lang === 'zh'
                ? `该节点上仍有 ${deleteNodeTarget?.service_count} 个托管服务，请先将其迁移到其他节点或删除后再移除此服务器。`
                : `This server still has ${deleteNodeTarget?.service_count} managed service(s). Migrate or remove them before deleting this server.`}
            </div>
          )}
          <DialogFooter>
            <Button variant="outline" disabled={deletingNode} onClick={() => setDeleteNodeTarget(null)}>
              {t('common.cancel')}
            </Button>
            <Button
              variant="destructive"
              disabled={deletingNode || (deleteNodeTarget?.service_count ?? 0) > 0}
              onClick={handleConfirmDelete}
            >
              {deletingNode && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {t('common.delete')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <ClusterAutoPruneDialog
        open={autoPruneOpen}
        onOpenChange={setAutoPruneOpen}
        nodes={nodes}
        onStatusChanged={setAutoPruneStatus}
      />
    </div>
  )
}
