import React, { useEffect, useState } from 'react'
import { toast } from 'sonner'
import {
  ArrowDownCircle,
  ArrowUpCircle,
  Check,
  Copy,
  Crown,
  KeyRound,
  Loader2,
  LogOut,
  Network,
  PauseCircle,
  PlayCircle,
  Plus,
  RefreshCw,
  ShieldAlert,
  Tag,
  Trash2,
  TriangleAlert,
} from 'lucide-react'
import { api, type NodeItem, type SwarmClusterInfo, type SwarmNodeInfo } from '@/lib/api'
import { formatBytes } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { NetworkDiagnostics } from '@/components/NetworkDiagnostics'
import { Badge, Button, Input, Label, StatusDot, Switch } from '@/components/ui/primitives'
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
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
} from '@/components/ui/overlays'

interface NodeSwarmPanelProps {
  node: NodeItem
  allNodes: NodeItem[]
  onTriggerAgentUpdate?: (nodeId: string) => void
}

function availabilityBadge(av: string, lang: 'zh' | 'en') {
  switch (av) {
    case 'active':
      return { variant: 'success' as const, label: lang === 'zh' ? '正常调度 (Active)' : 'Active' }
    case 'pause':
      return { variant: 'warning' as const, label: lang === 'zh' ? '暂停调度 (Pause)' : 'Pause' }
    case 'drain':
      return { variant: 'destructive' as const, label: lang === 'zh' ? '排空维护 (Drain)' : 'Drain' }
    default:
      return { variant: 'secondary' as const, label: av || '—' }
  }
}

export function NodeSwarmPanel({ node, allNodes, onTriggerAgentUpdate }: NodeSwarmPanelProps) {
  const { lang, t } = useI18n()
  const [info, setInfo] = useState<SwarmClusterInfo | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<{ message: string; code?: string; canSelfUpdate?: boolean } | null>(null)
  const [busyKey, setBusyKey] = useState('')
  const [showTokens, setShowTokens] = useState(false)
  const [joinIPMode, setJoinIPMode] = useState<'auto' | 'public' | 'private'>('auto')
  const [copiedKey, setCopiedKey] = useState('')
  const [syncingAgents, setSyncingAgents] = useState(false)

  // Init Swarm dialog
  const [initOpen, setInitOpen] = useState(false)
  const [initAdvertiseAddr, setInitAdvertiseAddr] = useState('')

  // Join Swarm dialog
  const [joinOpen, setJoinOpen] = useState(false)
  const [joinMode, setJoinMode] = useState<'cluster' | 'manual'>('cluster')
  const [joinManagerId, setJoinManagerId] = useState('')
  const [joinRole, setJoinRole] = useState<'worker' | 'manager'>('worker')
  const [joinAddr, setJoinAddr] = useState('')
  const [joinToken, setJoinToken] = useState('')
  const [joinAdvertiseAddr, setJoinAdvertiseAddr] = useState('')

  // Leave Swarm dialog
  const [leaveOpen, setLeaveOpen] = useState(false)
  const [leaveForce, setLeaveForce] = useState(false)

  // Edit Swarm member labels dialog
  const [labelTarget, setLabelTarget] = useState<SwarmNodeInfo | null>(null)
  const [labelRows, setLabelRows] = useState<{ key: string; value: string }[]>([])

  // Remove Swarm member dialog
  const [removeTarget, setRemoveTarget] = useState<SwarmNodeInfo | null>(null)
  const [removeForce, setRemoveForce] = useState(false)

  const otherOnlineNodes = allNodes.filter((n) => n.id !== node.id && n.status === 'online' && n.docker_available)

  const loadSwarm = async () => {
    if (node.status !== 'online' || !node.docker_available) {
      setInfo(null)
      setError({
        message:
          node.status !== 'online'
            ? lang === 'zh'
              ? '该节点当前离线，无法获取 Docker Swarm 状态。'
              : 'Node is offline; cannot inspect Docker Swarm.'
            : lang === 'zh'
              ? '该节点 Docker 未就绪，无法管理 Swarm。'
              : 'Docker Engine is unavailable on this node.',
      })
      return
    }
    setLoading(true)
    setError(null)
    try {
      const res = await api.inspectNodeSwarm(node.id)
      setInfo(res)
    } catch (err: any) {
      setInfo(null)
      setError({
        message: err?.message || (lang === 'zh' ? '获取 Swarm 状态失败' : 'Failed to inspect Swarm'),
        code: err?.code,
        canSelfUpdate: err?.canSelfUpdate,
      })
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    setShowTokens(false)
    loadSwarm()
  }, [node.id, node.status, node.docker_available])

  const handleSyncAgents = async () => {
    setSyncingAgents(true)
    try {
      await api.syncSwarmAgents(node.id)
      toast.success(
        lang === 'zh'
          ? '已下发 Swarm 全局节点 Agent 同步，成员节点将自动上线汇报监控'
          : 'Swarm global node agent reconciled across cluster members',
      )
      await loadSwarm()
    } catch (err: any) {
      toast.error(err?.message || 'Sync Swarm agents failed')
    } finally {
      setSyncingAgents(false)
    }
  }

  const copyText = (key: string, text: string) => {
    navigator.clipboard.writeText(text)
    setCopiedKey(key)
    toast.success(lang === 'zh' ? '已复制到剪贴板' : 'Copied to clipboard')
    setTimeout(() => setCopiedKey(''), 2000)
  }

  const handleInit = async (e: React.FormEvent) => {
    e.preventDefault()
    setBusyKey('init')
    try {
      const res = await api.swarmInit(node.id, { advertise_addr: initAdvertiseAddr.trim() || undefined })
      if (res.swarm) setInfo(res.swarm)
      else await loadSwarm()
      setInitOpen(false)
      toast.success(lang === 'zh' ? 'Docker Swarm 集群初始化成功' : 'Docker Swarm initialized')
    } catch (err: any) {
      toast.error(err?.message || 'Swarm init failed')
    } finally {
      setBusyKey('')
    }
  }

  const handleJoin = async (e: React.FormEvent) => {
    e.preventDefault()
    setBusyKey('join')
    try {
      const payload =
        joinMode === 'cluster'
          ? {
              manager_node_id: joinManagerId,
              role: joinRole,
              advertise_addr: joinAdvertiseAddr.trim() || undefined,
            }
          : {
              remote_addr: joinAddr.trim(),
              join_token: joinToken.trim(),
              advertise_addr: joinAdvertiseAddr.trim() || undefined,
            }
      const res = await api.swarmJoin(node.id, payload)
      if (res.swarm) setInfo(res.swarm)
      else await loadSwarm()
      setJoinOpen(false)
      toast.success(lang === 'zh' ? '已成功加入 Docker Swarm 集群' : 'Joined Docker Swarm cluster')
    } catch (err: any) {
      toast.error(err?.message || 'Swarm join failed')
    } finally {
      setBusyKey('')
    }
  }

  const handleLeave = async () => {
    setBusyKey('leave')
    try {
      await api.swarmLeave(node.id, leaveForce)
      setLeaveOpen(false)
      toast.success(lang === 'zh' ? '节点已退出 Docker Swarm 集群' : 'Node left Docker Swarm')
      await loadSwarm()
    } catch (err: any) {
      toast.error(err?.message || 'Swarm leave failed')
    } finally {
      setBusyKey('')
    }
  }

  const handleUpdateMember = async (sn: SwarmNodeInfo, patch: { role?: string; availability?: string }) => {
    setBusyKey(sn.id)
    try {
      const res = await api.swarmUpdateNode(node.id, sn.id, patch)
      if (res.swarm) setInfo(res.swarm)
      else await loadSwarm()
      toast.success(lang === 'zh' ? `Swarm 节点 ${sn.hostname} 已更新` : `Swarm node ${sn.hostname} updated`)
    } catch (err: any) {
      toast.error(err?.message || 'Update swarm node failed')
    } finally {
      setBusyKey('')
    }
  }

  const openEditLabels = (sn: SwarmNodeInfo) => {
    setLabelTarget(sn)
    const entries = Object.entries(sn.labels ?? {}).map(([k, v]) => ({ key: k, value: v }))
    setLabelRows(entries.length > 0 ? entries : [{ key: '', value: '' }])
  }

  const handleSaveLabels = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!labelTarget) return
    setBusyKey('labels')
    try {
      const labels: Record<string, string> = {}
      for (const row of labelRows) {
        if (row.key.trim()) labels[row.key.trim()] = row.value.trim()
      }
      const res = await api.swarmUpdateNode(node.id, labelTarget.id, { labels, update_labels: true })
      if (res.swarm) setInfo(res.swarm)
      else await loadSwarm()
      setLabelTarget(null)
      toast.success(lang === 'zh' ? 'Swarm 节点标签已保存' : 'Swarm node labels saved')
    } catch (err: any) {
      toast.error(err?.message || 'Failed to update labels')
    } finally {
      setBusyKey('')
    }
  }

  const handleRemoveMember = async () => {
    if (!removeTarget) return
    setBusyKey('remove')
    try {
      const res = await api.swarmRemoveNode(node.id, removeTarget.id, removeForce)
      if (res.swarm) setInfo(res.swarm)
      else await loadSwarm()
      setRemoveTarget(null)
      toast.success(lang === 'zh' ? `已从 Swarm 移除节点 ${removeTarget.hostname}` : `Removed ${removeTarget.hostname} from Swarm`)
    } catch (err: any) {
      toast.error(err?.message || 'Failed to remove swarm node')
    } finally {
      setBusyKey('')
    }
  }

  if (loading && !info) {
    return (
      <div className="flex items-center justify-center gap-2 py-12 text-xs text-muted-foreground">
        <Loader2 className="h-4 w-4 animate-spin" />
        {lang === 'zh' ? '正在查询 Docker Swarm 状态...' : 'Inspecting Docker Swarm...'}
      </div>
    )
  }

  if (error) {
    return (
      <div className="flex flex-col gap-3 rounded-lg border border-amber-500/30 bg-amber-500/5 p-4 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex items-start gap-2.5 text-xs">
          <TriangleAlert className="mt-0.5 h-4 w-4 shrink-0 text-amber-500" />
          <div className="space-y-1">
            <div className="font-medium">{lang === 'zh' ? '无法读取 Docker Swarm 信息' : 'Unable to inspect Docker Swarm'}</div>
            <div className="text-muted-foreground">{error.message}</div>
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          {error.code === 'agent_outdated' && error.canSelfUpdate && onTriggerAgentUpdate && (
            <Button size="sm" onClick={() => onTriggerAgentUpdate(node.id)}>
              <RefreshCw className="h-3.5 w-3.5" /> {lang === 'zh' ? '立即更新 Agent' : 'Update Agent'}
            </Button>
          )}
          <Button size="sm" variant="outline" onClick={loadSwarm}>
            <RefreshCw className="h-3.5 w-3.5" /> {lang === 'zh' ? '重试' : 'Retry'}
          </Button>
        </div>
      </div>
    )
  }

  if (!info) return null

  const isActive = info.local_node_state === 'active'
  const defaultAdv = node.public_ip || node.system_info?.private_ip || (node.host_ip && node.host_ip !== '127.0.0.1' ? node.host_ip : '')
  const publicAdv = info.public_advertise_addr || ''
  const privateAdv = info.private_advertise_addr || ''
  const hasBothAddrs = !!publicAdv && !!privateAdv && publicAdv !== privateAdv
  const effectiveJoinAddr =
    joinIPMode === 'public' && publicAdv
      ? publicAdv
      : joinIPMode === 'private' && privateAdv
        ? privateAdv
        : info.advertise_addr || publicAdv || privateAdv || '<MANAGER-IP>:2377'
  const displayJoinWorkerCmd = info.worker_token
    ? `docker swarm join --token ${info.worker_token} ${effectiveJoinAddr}`
    : info.join_worker_cmd || ''
  const displayJoinManagerCmd = info.manager_token
    ? `docker swarm join --token ${info.manager_token} ${effectiveJoinAddr}`
    : info.join_manager_cmd || ''

  return (
    <div className="space-y-4">
      {/* Swarm Overview Strip */}
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border/70 bg-secondary/30 p-3.5">
        <div className="flex flex-wrap items-center gap-2.5 text-xs">
          <div className="flex h-8 w-8 items-center justify-center rounded-lg border border-border bg-background">
            <Network className="h-4 w-4 text-violet-400" />
          </div>
          <div className="space-y-0.5">
            <div className="flex flex-wrap items-center gap-2">
              <span className="font-semibold">Docker Swarm</span>
              <Badge variant={isActive ? 'success' : 'secondary'} className="text-[10px]">
                <StatusDot status={isActive ? 'online' : 'stopped'} pulse={isActive} />
                {isActive ? (lang === 'zh' ? '已激活' : 'Active') : info.local_node_state}
              </Badge>
              {isActive && (
                <Badge variant={info.control_available ? 'info' : 'outline'} className="text-[10px]">
                  {info.control_available ? (
                    <>
                      <Crown className="h-2.5 w-2.5" /> Manager
                    </>
                  ) : (
                    'Worker'
                  )}
                </Badge>
              )}
            </div>
            <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 font-mono text-[11px] text-muted-foreground">
              {isActive ? (
                <>
                  <span>
                    {lang === 'zh' ? '成员节点' : 'Nodes'}: {info.nodes_count || info.swarm_nodes.length} (
                    {info.managers} Manager)
                  </span>
                  {info.advertise_addr && <span>Addr: {info.advertise_addr}</span>}
                  {info.cluster_id && <span>Cluster: {info.cluster_id.slice(0, 12)}</span>}
                </>
              ) : (
                <span>
                  {lang === 'zh'
                    ? '当前节点尚未加入或初始化任何 Docker Swarm 集群。'
                    : 'This server is not part of a Docker Swarm cluster yet.'}
                </span>
              )}
            </div>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {isActive && info.control_available && <NetworkDiagnostics node={node} />}
          <Button size="sm" variant="outline" onClick={loadSwarm} disabled={loading}>
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            {lang === 'zh' ? '刷新' : 'Refresh'}
          </Button>
          {!isActive ? (
            <>
              <Button
                size="sm"
                onClick={() => {
                  setInitAdvertiseAddr(defaultAdv)
                  setInitOpen(true)
                }}
              >
                <Crown className="h-3.5 w-3.5" /> {lang === 'zh' ? '初始化 Swarm' : 'Init Swarm'}
              </Button>
              <Button
                size="sm"
                variant="secondary"
                onClick={() => {
                  setJoinMode(otherOnlineNodes.length > 0 ? 'cluster' : 'manual')
                  setJoinManagerId(otherOnlineNodes[0]?.id ?? '')
                  setJoinAdvertiseAddr(defaultAdv)
                  setJoinOpen(true)
                }}
              >
                <Plus className="h-3.5 w-3.5" /> {lang === 'zh' ? '加入 Swarm' : 'Join Swarm'}
              </Button>
            </>
          ) : (
            <>
              {info.control_available && info.swarm_nodes.length > 1 && (
                <Button size="sm" variant="outline" onClick={handleSyncAgents} disabled={syncingAgents}>
                  {syncingAgents ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Network className="h-3.5 w-3.5" />}
                  {lang === 'zh' ? '同步节点 Agent' : 'Sync Member Agents'}
                </Button>
              )}
              {info.control_available && (displayJoinWorkerCmd || displayJoinManagerCmd) && (
                <Button size="sm" variant="outline" onClick={() => setShowTokens((v) => !v)}>
                  <KeyRound className="h-3.5 w-3.5" />
                  {showTokens
                    ? lang === 'zh'
                      ? '隐藏加入令牌'
                      : 'Hide Join Tokens'
                    : lang === 'zh'
                      ? '加入集群命令'
                      : 'Join Tokens'}
                </Button>
              )}
              <Button
                size="sm"
                variant="outline"
                className="text-rose-500 hover:text-rose-400"
                onClick={() => {
                  setLeaveForce(info.control_available && info.managers <= 1)
                  setLeaveOpen(true)
                }}
              >
                <LogOut className="h-3.5 w-3.5" /> {lang === 'zh' ? '退出 Swarm' : 'Leave Swarm'}
              </Button>
            </>
          )}
        </div>
      </div>

      {/* Copyable Join Tokens panel (Manager only) */}
      {isActive && info.control_available && showTokens && (
        <div className="space-y-3">
          {info.loopback_advertise_warning && (
            <div className="flex items-start gap-2 rounded-lg border border-amber-500/30 bg-amber-500/5 px-3 py-2 text-[11px] text-amber-600 dark:text-amber-400">
              <TriangleAlert className="mt-0.5 h-3.5 w-3.5 shrink-0" />
              <span>
                {lang === 'zh'
                  ? `检测到该 Swarm 初始广播地址为回环地址 (127.0.0.1)，已自动将加入命令替换为可访问地址 ${effectiveJoinAddr}。若其他主机加入仍提示连接 127.0.0.1 失败，建议退出后指定公网或内网 IP 重新初始化 Swarm。`
                  : `Swarm was originally initialized on loopback (127.0.0.1); join commands below have been rewritten to ${effectiveJoinAddr}. If remote nodes still fail to reach Raft, re-init Swarm with an explicit AdvertiseAddr.`}
              </span>
            </div>
          )}

          <div className="flex flex-wrap items-center justify-between gap-2 text-[11px]">
            <div className="font-mono text-muted-foreground">
              {lang === 'zh' ? '控制节点接入地址：' : 'Manager endpoint: '}
              <span className="font-semibold text-foreground">{effectiveJoinAddr}</span>
            </div>
            {hasBothAddrs && (
              <div className="inline-flex rounded-lg border border-border bg-secondary/50 p-0.5 text-[11px]">
                <button
                  type="button"
                  onClick={() => setJoinIPMode('public')}
                  className={`cursor-pointer rounded-md px-2.5 py-0.5 transition-colors ${
                    (joinIPMode === 'public' || (joinIPMode === 'auto' && effectiveJoinAddr === publicAdv))
                      ? 'bg-background font-medium text-foreground shadow-xs'
                      : 'text-muted-foreground hover:text-foreground'
                  }`}
                >
                  {lang === 'zh' ? `公网 IP (${publicAdv.replace(':2377', '')})` : `Public (${publicAdv.replace(':2377', '')})`}
                </button>
                <button
                  type="button"
                  onClick={() => setJoinIPMode('private')}
                  className={`cursor-pointer rounded-md px-2.5 py-0.5 transition-colors ${
                    (joinIPMode === 'private' || (joinIPMode === 'auto' && effectiveJoinAddr === privateAdv && effectiveJoinAddr !== publicAdv))
                      ? 'bg-background font-medium text-foreground shadow-xs'
                      : 'text-muted-foreground hover:text-foreground'
                  }`}
                >
                  {lang === 'zh' ? `内网 IP (${privateAdv.replace(':2377', '')})` : `Private (${privateAdv.replace(':2377', '')})`}
                </button>
              </div>
            )}
          </div>

          <div className="grid grid-cols-1 gap-3 lg:grid-cols-2">
            {displayJoinWorkerCmd && (
              <div className="space-y-1.5 rounded-lg border border-border bg-black/40 p-3">
                <div className="flex items-center justify-between text-[11px]">
                  <span className="font-medium text-emerald-400">
                    {lang === 'zh' ? '作为 Worker 节点加入' : 'Join as Worker'}
                  </span>
                  <Button
                    size="sm"
                    variant="ghost"
                    className="h-6 px-2 text-[10px]"
                    onClick={() => copyText('worker', displayJoinWorkerCmd)}
                  >
                    {copiedKey === 'worker' ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                    {lang === 'zh' ? '复制' : 'Copy'}
                  </Button>
                </div>
                <pre className="overflow-x-auto whitespace-pre-wrap break-all font-mono text-[10px] text-zinc-300">
                  {displayJoinWorkerCmd}
                </pre>
              </div>
            )}
            {displayJoinManagerCmd && (
              <div className="space-y-1.5 rounded-lg border border-border bg-black/40 p-3">
                <div className="flex items-center justify-between text-[11px]">
                  <span className="font-medium text-amber-400">
                    {lang === 'zh' ? '作为 Manager 管理节点加入' : 'Join as Manager'}
                  </span>
                  <Button
                    size="sm"
                    variant="ghost"
                    className="h-6 px-2 text-[10px]"
                    onClick={() => copyText('manager', displayJoinManagerCmd)}
                  >
                    {copiedKey === 'manager' ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                    {lang === 'zh' ? '复制' : 'Copy'}
                  </Button>
                </div>
                <pre className="overflow-x-auto whitespace-pre-wrap break-all font-mono text-[10px] text-zinc-300">
                  {displayJoinManagerCmd}
                </pre>
              </div>
            )}
          </div>
        </div>
      )}

      {/* Swarm Member Nodes Table (Manager) */}
      {isActive && info.control_available && (
        <div className="rounded-lg border border-border/70">
          {info.swarm_nodes.length === 0 ? (
            <div className="py-8 text-center text-xs text-muted-foreground">
              {lang === 'zh' ? '暂无 Swarm 成员节点记录。' : 'No Swarm member nodes found.'}
            </div>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{lang === 'zh' ? '节点主机名' : 'Hostname'}</TableHead>
                  <TableHead>{lang === 'zh' ? '角色' : 'Role'}</TableHead>
                  <TableHead>{lang === 'zh' ? '状态 / 调度' : 'State / Availability'}</TableHead>
                  <TableHead>{lang === 'zh' ? 'IP / 规格' : 'Address / Resources'}</TableHead>
                  <TableHead>{lang === 'zh' ? 'Swarm 标签' : 'Labels'}</TableHead>
                  <TableHead className="text-right">{lang === 'zh' ? '节点管理' : 'Actions'}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {info.swarm_nodes.map((sn) => {
                  const avMeta = availabilityBadge(sn.availability, lang)
                  const isBusy = busyKey === sn.id
                  const labelEntries = Object.entries(sn.labels ?? {})
                  return (
                    <TableRow key={sn.id}>
                      <TableCell>
                        <div className="flex items-center gap-1.5 font-medium">
                          <span>{sn.hostname || sn.id.slice(0, 12)}</span>
                          {sn.is_self && (
                            <Badge variant="outline" className="text-[9px] px-1.5 py-0">
                              {lang === 'zh' ? '当前' : 'self'}
                            </Badge>
                          )}
                          {sn.leader && (
                            <Badge variant="warning" className="text-[9px] px-1.5 py-0">
                              <Crown className="h-2.5 w-2.5" /> Leader
                            </Badge>
                          )}
                        </div>
                        <div className="font-mono text-[10px] text-muted-foreground">
                          {sn.id.slice(0, 12)} · Docker {sn.engine_version || '—'}
                        </div>
                      </TableCell>
                      <TableCell>
                        <Badge variant={sn.role === 'manager' ? 'info' : 'secondary'} className="text-[10px] capitalize">
                          {sn.role}
                        </Badge>
                        {sn.reachability && (
                          <div className="mt-0.5 font-mono text-[10px] text-muted-foreground">{sn.reachability}</div>
                        )}
                      </TableCell>
                      <TableCell>
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Badge variant={sn.state === 'ready' ? 'success' : 'destructive'} className="text-[10px]">
                            <StatusDot status={sn.state === 'ready' ? 'online' : 'offline'} pulse={sn.state === 'ready'} />
                            {sn.state}
                          </Badge>
                          <Badge variant={avMeta.variant} className="text-[10px]">
                            {avMeta.label}
                          </Badge>
                        </div>
                      </TableCell>
                      <TableCell className="font-mono text-[11px]">
                        <div>{sn.addr || '—'}</div>
                        <div className="text-[10px] text-muted-foreground">
                          {sn.cpu_cores ? `${sn.cpu_cores}c` : '—'} · {formatBytes(sn.mem_bytes)} · {sn.arch || 'linux'}
                        </div>
                      </TableCell>
                      <TableCell>
                        {labelEntries.length === 0 ? (
                          <span className="text-[11px] text-muted-foreground">—</span>
                        ) : (
                          <div className="flex flex-wrap gap-1">
                            {labelEntries.map(([k, v]) => (
                              <Badge key={k} variant="outline" className="font-mono text-[10px]">
                                {k}={v}
                              </Badge>
                            ))}
                          </div>
                        )}
                      </TableCell>
                      <TableCell className="text-right">
                        <div className="flex flex-wrap items-center justify-end gap-1">
                          {sn.availability !== 'active' && (
                            <Button
                              size="sm"
                              variant="ghost"
                              className="h-7 px-2 text-[11px] text-emerald-500"
                              disabled={isBusy}
                              title={lang === 'zh' ? '恢复正常调度 (Active)' : 'Set Active'}
                              onClick={() => handleUpdateMember(sn, { availability: 'active' })}
                            >
                              <PlayCircle className="h-3 w-3" /> Active
                            </Button>
                          )}
                          {sn.availability !== 'pause' && (
                            <Button
                              size="sm"
                              variant="ghost"
                              className="h-7 px-2 text-[11px] text-amber-500"
                              disabled={isBusy}
                              title={lang === 'zh' ? '暂停分配新任务 (Pause)' : 'Set Pause'}
                              onClick={() => handleUpdateMember(sn, { availability: 'pause' })}
                            >
                              <PauseCircle className="h-3 w-3" /> Pause
                            </Button>
                          )}
                          {sn.availability !== 'drain' && (
                            <Button
                              size="sm"
                              variant="ghost"
                              className="h-7 px-2 text-[11px] text-rose-500"
                              disabled={isBusy}
                              title={lang === 'zh' ? '排空维护：安全迁移走该节点全部任务 (Drain)' : 'Drain node'}
                              onClick={() => handleUpdateMember(sn, { availability: 'drain' })}
                            >
                              <ShieldAlert className="h-3 w-3" /> Drain
                            </Button>
                          )}
                          {sn.role === 'worker' ? (
                            <Button
                              size="sm"
                              variant="ghost"
                              className="h-7 px-2 text-[11px]"
                              disabled={isBusy}
                              title={lang === 'zh' ? '提升为 Manager' : 'Promote to Manager'}
                              onClick={() => handleUpdateMember(sn, { role: 'manager' })}
                            >
                              <ArrowUpCircle className="h-3 w-3 text-sky-400" />
                              {lang === 'zh' ? '升 Manager' : 'Promote'}
                            </Button>
                          ) : (
                            !sn.leader && (
                              <Button
                                size="sm"
                                variant="ghost"
                                className="h-7 px-2 text-[11px]"
                                disabled={isBusy}
                                title={lang === 'zh' ? '降级为 Worker' : 'Demote to Worker'}
                                onClick={() => handleUpdateMember(sn, { role: 'worker' })}
                              >
                                <ArrowDownCircle className="h-3 w-3 text-amber-400" />
                                {lang === 'zh' ? '降 Worker' : 'Demote'}
                              </Button>
                            )
                          )}
                          <Button
                            size="icon"
                            variant="ghost"
                            className="h-7 w-7"
                            disabled={isBusy}
                            title={lang === 'zh' ? '编辑 Swarm 节点标签' : 'Edit Swarm labels'}
                            onClick={() => openEditLabels(sn)}
                          >
                            <Tag className="h-3.5 w-3.5" />
                          </Button>
                          {!sn.is_self && (
                            <Button
                              size="icon"
                              variant="ghost"
                              className="h-7 w-7 text-rose-400 hover:text-rose-300"
                              disabled={isBusy}
                              title={lang === 'zh' ? '从 Swarm 移除该节点' : 'Remove from Swarm'}
                              onClick={() => {
                                setRemoveTarget(sn)
                                setRemoveForce(sn.state !== 'down')
                              }}
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </Button>
                          )}
                        </div>
                      </TableCell>
                    </TableRow>
                  )
                })}
              </TableBody>
            </Table>
          )}
        </div>
      )}

      {/* Worker info notice */}
      {isActive && !info.control_available && (
        <div className="rounded-lg border border-border/70 bg-background/40 p-3.5 text-xs text-muted-foreground space-y-1">
          <div className="font-medium text-foreground">
            {lang === 'zh' ? '当前服务器以 Swarm Worker 角色运行' : 'Running as a Swarm Worker node'}
          </div>
          <p>
            {lang === 'zh'
              ? '请在对应的 Swarm Manager 节点上管理成员角色、排空调度（Drain）与节点标签。'
              : 'Select a Swarm Manager server to manage cluster members, availability (Drain/Pause), and labels.'}
          </p>
          {info.remote_managers && info.remote_managers.length > 0 && (
            <div className="pt-1 font-mono text-[11px]">
              Managers: {info.remote_managers.join(', ')}
            </div>
          )}
        </div>
      )}

      {/* Init Swarm Dialog */}
      <Dialog open={initOpen} onOpenChange={(o) => !busyKey && setInitOpen(o)}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>{lang === 'zh' ? '初始化 Docker Swarm 集群' : 'Initialize Docker Swarm'}</DialogTitle>
            <DialogDescription>
              {lang === 'zh'
                ? `将在节点 ${node.name} 上初始化 Swarm Manager。多网卡主机建议指定可供其他节点访问的广播 IP。`
                : `Initialize a new Swarm Manager on ${node.name}. Specify an Advertise IP reachable by other nodes on multi-NIC hosts.`}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleInit} className="space-y-3.5">
            <div className="space-y-1.5">
              <Label>{lang === 'zh' ? '广播地址 AdvertiseAddr（可选）' : 'Advertise Address (optional)'}</Label>
              <Input
                className="font-mono"
                placeholder="203.0.113.10 或留空自动探测"
                value={initAdvertiseAddr}
                onChange={(e) => setInitAdvertiseAddr(e.target.value)}
              />
            </div>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setInitOpen(false)} disabled={busyKey === 'init'}>
                {lang === 'zh' ? '取消' : 'Cancel'}
              </Button>
              <Button type="submit" disabled={busyKey === 'init'}>
                {busyKey === 'init' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {lang === 'zh' ? '立即初始化' : 'Initialize'}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Join Swarm Dialog */}
      <Dialog open={joinOpen} onOpenChange={(o) => !busyKey && setJoinOpen(o)}>
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>{lang === 'zh' ? `将 ${node.name} 加入 Docker Swarm` : `Join ${node.name} to Docker Swarm`}</DialogTitle>
            <DialogDescription>
              {lang === 'zh'
                ? '可直接选择集群中已有的 Swarm Manager 节点自动拉取令牌加入，或手动填写外部 Swarm 集群地址与 Token。'
                : 'Pick an existing managed Swarm Manager for one-click join, or enter a remote manager address and join token manually.'}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleJoin} className="space-y-4">
            <Tabs value={joinMode} onValueChange={(v) => setJoinMode(v as 'cluster' | 'manual')}>
              <TabsList className="grid w-full grid-cols-2">
                <TabsTrigger value="cluster" disabled={otherOnlineNodes.length === 0}>
                  {lang === 'zh' ? '一键加入集群 Manager' : 'Pick Managed Manager'}
                </TabsTrigger>
                <TabsTrigger value="manual">{lang === 'zh' ? '手动输入 Token' : 'Manual Token'}</TabsTrigger>
              </TabsList>

              <TabsContent value="cluster" className="space-y-3">
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? '目标 Swarm Manager 节点' : 'Target Swarm Manager'}</Label>
                  <Select value={joinManagerId} onValueChange={setJoinManagerId}>
                    <SelectTrigger>
                      <SelectValue placeholder={lang === 'zh' ? '选择集群内 Manager 节点' : 'Select Manager node'} />
                    </SelectTrigger>
                    <SelectContent>
                      {otherOnlineNodes.map((n) => (
                        <SelectItem key={n.id} value={n.id}>
                          {n.name} ({n.public_ip || t('nodes.noPublicIP')})
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? '加入角色' : 'Join Role'}</Label>
                  <Select value={joinRole} onValueChange={(v) => setJoinRole(v as 'worker' | 'manager')}>
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>
                      <SelectItem value="worker">Worker ({lang === 'zh' ? '工作节点' : 'Recommended'})</SelectItem>
                      <SelectItem value="manager">Manager ({lang === 'zh' ? '管理节点' : 'Manager'})</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
              </TabsContent>

              <TabsContent value="manual" className="space-y-3">
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? 'Manager 地址 (IP:2377)' : 'Manager Address (IP:2377)'}</Label>
                  <Input
                    className="font-mono"
                    placeholder="203.0.113.10:2377"
                    value={joinAddr}
                    onChange={(e) => setJoinAddr(e.target.value)}
                    required={joinMode === 'manual'}
                  />
                </div>
                <div className="space-y-1.5">
                  <Label>Swarm Join Token</Label>
                  <Input
                    className="font-mono text-xs"
                    placeholder="SWMTKN-1-..."
                    value={joinToken}
                    onChange={(e) => setJoinToken(e.target.value)}
                    required={joinMode === 'manual'}
                  />
                </div>
              </TabsContent>
            </Tabs>

            <div className="space-y-1.5">
              <Label>{lang === 'zh' ? '本节点广播地址 AdvertiseAddr（可选）' : 'Local Advertise Address (optional)'}</Label>
              <Input
                className="font-mono"
                placeholder="203.0.113.20"
                value={joinAdvertiseAddr}
                onChange={(e) => setJoinAdvertiseAddr(e.target.value)}
              />
            </div>

            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setJoinOpen(false)} disabled={busyKey === 'join'}>
                {lang === 'zh' ? '取消' : 'Cancel'}
              </Button>
              <Button type="submit" disabled={busyKey === 'join' || (joinMode === 'cluster' && !joinManagerId)}>
                {busyKey === 'join' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {lang === 'zh' ? '确认加入集群' : 'Join Cluster'}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Leave Swarm Dialog */}
      <Dialog open={leaveOpen} onOpenChange={(o) => !busyKey && setLeaveOpen(o)}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2 text-rose-500">
              <ShieldAlert className="h-4 w-4" />
              {lang === 'zh' ? `确认让 ${node.name} 退出 Swarm？` : `Leave Swarm on ${node.name}?`}
            </DialogTitle>
            <DialogDescription>
              {lang === 'zh'
                ? '退出 Swarm 后，该节点上以 Swarm 模式运行的托管服务将会停止。若这是唯一的 Manager 节点，需要开启强制退出。'
                : 'Swarm workloads on this node will stop after leaving. Enable force if this is the last manager.'}
            </DialogDescription>
          </DialogHeader>
          <div className="flex items-center justify-between rounded-lg border border-border/70 bg-secondary/40 px-3 py-2.5">
            <div className="space-y-0.5">
              <div className="text-xs font-medium">{lang === 'zh' ? '强制退出 (--force)' : 'Force leave (--force)'}</div>
              <div className="text-[11px] text-muted-foreground">
                {lang === 'zh' ? 'Manager 节点退出通常需要开启此项' : 'Required when leaving as a Swarm Manager'}
              </div>
            </div>
            <Switch checked={leaveForce} onCheckedChange={setLeaveForce} />
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setLeaveOpen(false)} disabled={busyKey === 'leave'}>
              {lang === 'zh' ? '取消' : 'Cancel'}
            </Button>
            <Button variant="destructive" onClick={handleLeave} disabled={busyKey === 'leave'}>
              {busyKey === 'leave' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {lang === 'zh' ? '确认退出' : 'Leave Swarm'}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Edit Swarm Member Labels Dialog */}
      <Dialog open={!!labelTarget} onOpenChange={(o) => !busyKey && !o && setLabelTarget(null)}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle>
              {lang === 'zh' ? `编辑 Swarm 节点标签 · ${labelTarget?.hostname}` : `Edit Swarm Labels · ${labelTarget?.hostname}`}
            </DialogTitle>
            <DialogDescription>
              {lang === 'zh'
                ? 'Swarm 节点标签可用于服务调度约束（placement constraints），如 region=hk、tier=db。'
                : 'Swarm node labels can be used for service placement constraints.'}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleSaveLabels} className="space-y-3">
            <div className="max-h-60 space-y-2 overflow-y-auto">
              {labelRows.map((row, idx) => (
                <div key={idx} className="flex items-center gap-2">
                  <Input
                    className="h-8 font-mono text-xs"
                    placeholder="key"
                    value={row.key}
                    onChange={(e) => {
                      const next = [...labelRows]
                      next[idx] = { ...next[idx], key: e.target.value }
                      setLabelRows(next)
                    }}
                  />
                  <Input
                    className="h-8 font-mono text-xs"
                    placeholder="value"
                    value={row.value}
                    onChange={(e) => {
                      const next = [...labelRows]
                      next[idx] = { ...next[idx], value: e.target.value }
                      setLabelRows(next)
                    }}
                  />
                  <Button
                    type="button"
                    size="icon"
                    variant="ghost"
                    className="h-8 w-8 shrink-0 text-rose-400"
                    onClick={() => setLabelRows((prev) => prev.filter((_, i) => i !== idx))}
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </Button>
                </div>
              ))}
            </div>
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => setLabelRows((prev) => [...prev, { key: '', value: '' }])}
            >
              <Plus className="h-3 w-3" /> {lang === 'zh' ? '添加标签' : 'Add Label'}
            </Button>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setLabelTarget(null)} disabled={busyKey === 'labels'}>
                {lang === 'zh' ? '取消' : 'Cancel'}
              </Button>
              <Button type="submit" disabled={busyKey === 'labels'}>
                {busyKey === 'labels' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {lang === 'zh' ? '保存标签' : 'Save Labels'}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Remove Swarm Member Dialog */}
      <Dialog open={!!removeTarget} onOpenChange={(o) => !busyKey && !o && setRemoveTarget(null)}>
        <DialogContent className="max-w-md">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2 text-rose-500">
              <Trash2 className="h-4 w-4" />
              {lang === 'zh' ? `从 Swarm 移除 ${removeTarget?.hostname}？` : `Remove ${removeTarget?.hostname} from Swarm?`}
            </DialogTitle>
            <DialogDescription>
              {lang === 'zh'
                ? '将从 Swarm 集群注册表中删除该成员记录（通常用于清理已下线节点）。'
                : 'Deletes this node entry from the Docker Swarm registry (typically used to clean up down nodes).'}
            </DialogDescription>
          </DialogHeader>
          <div className="flex items-center justify-between rounded-lg border border-border/70 bg-secondary/40 px-3 py-2.5">
            <div className="text-xs font-medium">{lang === 'zh' ? '强制移除 (--force)' : 'Force remove (--force)'}</div>
            <Switch checked={removeForce} onCheckedChange={setRemoveForce} />
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setRemoveTarget(null)} disabled={busyKey === 'remove'}>
              {lang === 'zh' ? '取消' : 'Cancel'}
            </Button>
            <Button variant="destructive" onClick={handleRemoveMember} disabled={busyKey === 'remove'}>
              {busyKey === 'remove' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {lang === 'zh' ? '确认移除' : 'Remove'}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  )
}
