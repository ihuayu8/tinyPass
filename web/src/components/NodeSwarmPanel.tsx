import React, { useEffect, useState } from 'react'
import { toast } from 'sonner'
import {
  ArrowDownCircle,
  ArrowLeftRight,
  ArrowUpCircle,
  Check,
  Copy,
  Crown,
  Globe,
  KeyRound,
  Loader2,
  LogOut,
  Network,
  PauseCircle,
  PlayCircle,
  Plus,
  RefreshCw,
  ShieldAlert,
  ShieldCheck,
  Tag,
  Trash2,
  TriangleAlert,
} from 'lucide-react'
import {
  api,
  type NodeItem,
  type SwarmClusterInfo,
  type SwarmNodeInfo,
  type SwarmSwitchJob,
  type SwarmSwitchPlan,
} from '@/lib/api'
import { formatBytes } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { NetworkDiagnostics } from '@/components/NetworkDiagnostics'
import { WireGuardMeshDialog } from '@/components/WireGuardMeshDialog'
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
  const [initNetworkMode, setInitNetworkMode] = useState<'public' | 'private'>('public')
  const [initAdvertiseAddr, setInitAdvertiseAddr] = useState('')

  // Switch Swarm public/private network mode dialog
  const [switchOpen, setSwitchOpen] = useState(false)
  const [switchMode, setSwitchMode] = useState<'public' | 'private'>('public')
  const [switchPlan, setSwitchPlan] = useState<SwarmSwitchPlan | null>(null)
  const [loadingPlan, setLoadingPlan] = useState(false)
  const [memberOverrides, setMemberOverrides] = useState<Record<string, string>>({})
  const [switchJob, setSwitchJob] = useState<SwarmSwitchJob | null>(null)
  const [startingSwitch, setStartingSwitch] = useState(false)

  // One-click WireGuard mesh dialog
  const [wgOpen, setWgOpen] = useState(false)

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
    setSwitchJob(null)
    loadSwarm()
  }, [node.id, node.status, node.docker_available])

  // Poll active Swarm public/private network switch job until completion
  useEffect(() => {
    if (!switchJob || switchJob.status !== 'running') return
    const timer = setInterval(async () => {
      try {
        const res = await api.getSwarmSwitchStatus(node.id, switchJob.id)
        if (res.job) {
          setSwitchJob(res.job)
          if (res.job.status !== 'running') {
            if (res.job.swarm) setInfo(res.job.swarm)
            else await loadSwarm()
          }
        }
      } catch {
        // ignore transient polling error
      }
    }, 1500)
    return () => clearInterval(timer)
  }, [node.id, switchJob?.id, switchJob?.status])

  const loadSwitchPlan = async (targetMode: 'public' | 'private') => {
    setLoadingPlan(true)
    try {
      const plan = await api.getSwarmSwitchPlan(node.id, targetMode)
      setSwitchPlan(plan)
      const initial: Record<string, string> = {}
      for (const m of plan.members) {
        initial[m.swarm_node_id] = m.target_addr || ''
      }
      setMemberOverrides(initial)
    } catch (err: any) {
      setSwitchPlan(null)
      toast.error(err?.message || (lang === 'zh' ? '获取集群切换预检失败' : 'Failed to build switch plan'))
    } finally {
      setLoadingPlan(false)
    }
  }

  const openSwitchDialog = async () => {
    const cur = info?.network_mode || ''
    const nextMode: 'public' | 'private' = cur === 'public' ? 'private' : 'public'
    setSwitchMode(nextMode)
    setSwitchJob(null)
    setSwitchOpen(true)
    try {
      const existing = await api.getSwarmSwitchStatus(node.id)
      if (existing.job && existing.job.status === 'running') {
        setSwitchJob(existing.job)
        return
      }
    } catch {
      // ignore
    }
    await loadSwitchPlan(nextMode)
  }

  const handleStartSwitch = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!switchPlan) return
    const selfMember = switchPlan.members.find((m) => m.is_self)
    const mgrAddr = selfMember ? (memberOverrides[selfMember.swarm_node_id] || '').trim() : ''
    if (!mgrAddr) {
      toast.error(lang === 'zh' ? '请填写管理节点的目标通告 IP' : 'Enter target advertise IP for Manager')
      return
    }
    setStartingSwitch(true)
    try {
      const job = await api.switchSwarmNetworkMode(node.id, {
        mode: switchMode,
        manager_advertise_addr: mgrAddr,
        member_advertise_addrs: memberOverrides,
      })
      setSwitchJob(job)
      toast.success(
        lang === 'zh'
          ? `已启动${switchMode === 'public' ? '公网' : '内网'}集群自动切换任务`
          : `Started automated ${switchMode} cluster switch`,
      )
    } catch (err: any) {
      toast.error(err?.message || (lang === 'zh' ? '启动集群切换失败' : 'Failed to start cluster switch'))
    } finally {
      setStartingSwitch(false)
    }
  }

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
      const res = await api.swarmInit(node.id, {
        network_mode: initNetworkMode,
        advertise_addr: initAdvertiseAddr.trim() || undefined,
      })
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
              {isActive && info.network_mode && (
                <Badge
                  variant={
                    info.network_mode === 'loopback'
                      ? 'destructive'
                      : info.network_mode === 'mixed'
                        ? 'warning'
                        : info.network_mode === 'public'
                          ? 'info'
                          : 'secondary'
                  }
                  className="text-[10px]"
                >
                  <Globe className="h-2.5 w-2.5" />
                  {info.network_mode === 'public'
                    ? lang === 'zh'
                      ? '公网集群'
                      : 'Public Swarm'
                    : info.network_mode === 'private'
                      ? lang === 'zh'
                        ? '内网集群'
                        : 'Private Swarm'
                      : info.network_mode === 'loopback'
                        ? lang === 'zh'
                          ? '通告地址异常 (127.0.0.1)'
                          : 'Loopback Addr (127.0.0.1)'
                        : lang === 'zh'
                          ? '公私混合'
                          : 'Mixed Addr'}
                </Badge>
              )}
              {isActive && info.wireguard_mesh?.configured && (
                <Badge
                  variant={
                    info.wireguard_mesh.needs_repair
                      ? 'warning'
                      : info.wireguard_mesh.swarm_using_wg
                        ? 'success'
                        : 'info'
                  }
                  className="text-[10px]"
                >
                  <ShieldCheck className="h-2.5 w-2.5" />
                  {info.wireguard_mesh.needs_repair
                    ? lang === 'zh'
                      ? `WireGuard 待修复 (${info.wireguard_mesh.subnet_cidr})`
                      : `WireGuard Needs Repair (${info.wireguard_mesh.subnet_cidr})`
                    : info.wireguard_mesh.swarm_using_wg
                      ? lang === 'zh'
                        ? `WireGuard 内网 (${info.wireguard_mesh.subnet_cidr})`
                        : `WireGuard (${info.wireguard_mesh.subnet_cidr})`
                      : lang === 'zh'
                        ? 'WireGuard 已配置'
                        : 'WireGuard Ready'}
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
          {isActive && info.control_available && <NetworkDiagnostics node={node} onOpenWireGuard={() => setWgOpen(true)} />}
          <Button size="sm" variant="outline" onClick={loadSwarm} disabled={loading}>
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            {lang === 'zh' ? '刷新' : 'Refresh'}
          </Button>
          {!isActive ? (
            <>
              <Button
                size="sm"
                onClick={() => {
                  const defaultMode: 'public' | 'private' = node.public_ip ? 'public' : 'private'
                  setInitNetworkMode(defaultMode)
                  setInitAdvertiseAddr(defaultMode === 'public' ? node.public_ip || defaultAdv : node.system_info?.private_ip || '')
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
                <Button
                  size="sm"
                  variant={info.nat_vxlan_warning || info.wireguard_mesh?.needs_repair ? 'default' : 'outline'}
                  onClick={() => setWgOpen(true)}
                >
                  <ShieldCheck className="h-3.5 w-3.5" />
                  {info.wireguard_mesh?.needs_repair
                    ? lang === 'zh'
                      ? '一键修复 WireGuard'
                      : 'Repair WireGuard'
                    : info.wireguard_mesh?.configured
                      ? lang === 'zh'
                        ? 'WireGuard 内网'
                        : 'WireGuard Mesh'
                      : lang === 'zh'
                        ? '一键 WireGuard 组网'
                        : 'WireGuard Mesh'}
                </Button>
              )}
              {info.control_available && (
                <Button
                  size="sm"
                  variant={info.network_mode === 'loopback' || info.network_mode === 'mixed' ? 'default' : 'outline'}
                  onClick={openSwitchDialog}
                >
                  <ArrowLeftRight className="h-3.5 w-3.5" />
                  {info.network_mode === 'loopback'
                    ? lang === 'zh'
                      ? '一键修复 / 切换公网内网'
                      : 'Fix / Switch Network'
                    : lang === 'zh'
                      ? '切换公网 / 内网'
                      : 'Switch Public / Private'}
                </Button>
              )}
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

      {/* WireGuard / Swarm Desync Repair Banner */}
      {isActive && info.control_available && info.wireguard_mesh?.needs_repair && (
        <div className="flex flex-col gap-3 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3.5 py-3 text-xs sm:flex-row sm:items-center sm:justify-between">
          <div className="flex items-start gap-2.5">
            <TriangleAlert className="mt-0.5 h-4 w-4 shrink-0 text-amber-500" />
            <div className="space-y-1">
              <div className="font-semibold text-amber-700 dark:text-amber-300">
                {lang === 'zh'
                  ? '检测到 WireGuard 虚拟内网或 Swarm 节点通信异常'
                  : 'WireGuard Mesh / Swarm Node Desync Detected'}
              </div>
              <div className="leading-relaxed text-muted-foreground">
                {info.wireguard_mesh.repair_reason ||
                  (lang === 'zh'
                    ? '部分成员节点 Agent 在线但 Swarm 状态离线，或 Manager 地址回退为 127.0.0.1（常见于宿主机重启导致 Docker 早于 WireGuard 网卡启动）。点击右侧按钮可自动修复隧道、安装开机持久化并重连全部离线节点。'
                    : 'Some Swarm nodes are down while their Agents are online, or Manager fell back to 127.0.0.1 (commonly after reboot if Docker started before WireGuard). Click to repair tunnels, install pre-Docker boot persistence, and rejoin nodes.')}
              </div>
            </div>
          </div>
          <Button size="sm" className="shrink-0" onClick={() => setWgOpen(true)}>
            <ShieldCheck className="h-3.5 w-3.5" />
            {info.loopback_advertise_warning
              ? (lang === 'zh' ? '检查并修复 Manager 地址' : 'Check & Repair Manager Address')
              : (lang === 'zh' ? '一键修复 WireGuard 与离线节点' : 'Repair WireGuard & Rejoin')}
          </Button>
        </div>
      )}

      {/* Proactive 1:1 NAT VXLAN Warning Banner */}
      {isActive && info.control_available && info.nat_vxlan_warning && (
        <div className="flex flex-col gap-3 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3.5 py-3 text-xs sm:flex-row sm:items-center sm:justify-between">
          <div className="flex items-start gap-2.5">
            <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0 text-amber-500" />
            <div className="space-y-1">
              <div className="font-semibold text-amber-700 dark:text-amber-300">
                {lang === 'zh'
                  ? '检测到公网 1:1 NAT 集群 VXLAN 风险'
                  : '1:1 NAT Public Swarm VXLAN Risk Detected'}
              </div>
              <div className="leading-relaxed text-muted-foreground">
                {info.nat_vxlan_reason ||
                  (lang === 'zh'
                    ? '云主机公网 IP 不在本机网卡上，Docker Swarm VXLAN 跨节点 Overlay 容器互访与端口网格可能失效。建议使用一键 WireGuard 组网自动打通加密虚拟内网。'
                    : 'Cloud public IPs are behind 1:1 NAT and not bound to local NICs, breaking Swarm VXLAN overlay and ingress mesh. Use One-Click WireGuard Mesh to build a private virtual network.')}
              </div>
            </div>
          </div>
          <Button size="sm" className="shrink-0" onClick={() => setWgOpen(true)}>
            <ShieldCheck className="h-3.5 w-3.5" />
            {lang === 'zh' ? '一键 WireGuard 组网' : 'One-Click WireGuard Mesh'}
          </Button>
        </div>
      )}

      {/* Copyable Join Tokens panel (Manager only) */}
      {isActive && info.control_available && showTokens && (
        <div className="space-y-3">
          {info.loopback_advertise_warning && (
            <div className="flex items-start gap-2 rounded-lg border border-amber-500/30 bg-amber-500/5 px-3 py-2 text-[11px] text-amber-600 dark:text-amber-400">
              <TriangleAlert className="mt-0.5 h-3.5 w-3.5 shrink-0" />
              <span>
                {lang === 'zh'
                  ? `加入命令已使用 ${effectiveJoinAddr}，但 Docker 仍通告回环地址。请先检查 Manager 地址，避免让唯一的 Manager 退出集群。`
                  : `Join commands use ${effectiveJoinAddr}, but Docker still advertises loopback. Check the manager address and keep the sole manager in the swarm.`}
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
                        {(() => {
                          const mgrHost = sn.manager_addr ? sn.manager_addr.replace(/:\d+$/, '') : ''
                          const isRawLoopback = sn.addr === '127.0.0.1' || sn.addr === '0.0.0.0'
                          const isBrokenLoopback =
                            isRawLoopback &&
                            (info.network_mode === 'loopback' ||
                              !!info.wireguard_mesh?.needs_repair ||
                              !mgrHost ||
                              mgrHost === '127.0.0.1' ||
                              mgrHost === '0.0.0.0')
                          const displayAddr = !isBrokenLoopback && isRawLoopback && mgrHost ? mgrHost : sn.addr || mgrHost || '—'
                          return (
                            <>
                              <div className={isBrokenLoopback ? 'font-semibold text-rose-400' : undefined}>
                                {displayAddr}
                              </div>
                              {sn.manager_addr && mgrHost !== displayAddr && (
                                <div className="text-[10px] text-amber-500">Mgr: {sn.manager_addr}</div>
                              )}
                            </>
                          )
                        })()}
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
                ? `将在节点 ${node.name} 上初始化 Swarm Manager。请选择集群通信模式（公网或内网），系统会自动填充对应通告 IP。`
                : `Initialize a new Swarm Manager on ${node.name}. Choose Public or Private cluster networking.`}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleInit} className="space-y-3.5">
            <div className="space-y-1.5">
              <Label>{lang === 'zh' ? '集群网络模式' : 'Cluster Network Mode'}</Label>
              <div className="grid grid-cols-2 gap-2">
                <button
                  type="button"
                  onClick={() => {
                    setInitNetworkMode('public')
                    setInitAdvertiseAddr(node.public_ip || '')
                  }}
                  className={`cursor-pointer rounded-lg border px-3 py-2 text-left text-xs transition-colors ${
                    initNetworkMode === 'public'
                      ? 'border-foreground bg-foreground text-background'
                      : 'border-border bg-secondary/40 text-muted-foreground hover:text-foreground'
                  }`}
                >
                  <div className="font-medium">{lang === 'zh' ? '公网集群' : 'Public Cluster'}</div>
                  <div className="mt-0.5 font-mono text-[10px] opacity-80">{node.public_ip || '—'}</div>
                </button>
                <button
                  type="button"
                  onClick={() => {
                    setInitNetworkMode('private')
                    setInitAdvertiseAddr(node.system_info?.private_ip || '')
                  }}
                  className={`cursor-pointer rounded-lg border px-3 py-2 text-left text-xs transition-colors ${
                    initNetworkMode === 'private'
                      ? 'border-foreground bg-foreground text-background'
                      : 'border-border bg-secondary/40 text-muted-foreground hover:text-foreground'
                  }`}
                >
                  <div className="font-medium">{lang === 'zh' ? '内网集群' : 'Private Cluster'}</div>
                  <div className="mt-0.5 font-mono text-[10px] opacity-80">{node.system_info?.private_ip || '—'}</div>
                </button>
              </div>
            </div>
            <div className="space-y-1.5">
              <Label>{lang === 'zh' ? '广播地址 AdvertiseAddr' : 'Advertise Address'}</Label>
              <Input
                className="font-mono"
                placeholder={initNetworkMode === 'public' ? '3.106.114.51' : '172.26.5.22'}
                value={initAdvertiseAddr}
                onChange={(e) => setInitAdvertiseAddr(e.target.value)}
              />
              <p className="text-[11px] text-muted-foreground">
                {initNetworkMode === 'public'
                  ? lang === 'zh'
                    ? '节点间通过公网 IP 组网，请确保安全组双向放行 TCP 2377、TCP/UDP 7946、UDP 4789。'
                    : 'Peers connect via public IP; open TCP 2377, TCP/UDP 7946, UDP 4789 between nodes.'
                  : lang === 'zh'
                    ? '节点间通过同 VPC/局域网私网 IP 组网，适合内网互通的服务器。'
                    : 'Peers connect via private VPC/LAN IP.'}
              </p>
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

      {/* Automated Public / Private Swarm Network Mode Switch Dialog */}
      <Dialog open={switchOpen} onOpenChange={(o) => !(startingSwitch || switchJob?.status === 'running') && setSwitchOpen(o)}>
        <DialogContent className="max-w-2xl">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <ArrowLeftRight className="h-4 w-4 text-sky-400" />
              {lang === 'zh' ? `一键切换公网 / 内网集群 · ${node.name}` : `Switch Swarm Network Mode · ${node.name}`}
            </DialogTitle>
            <DialogDescription>
              {lang === 'zh'
                ? '通过各节点 Agent 自动完成：Manager 原地重建 (--force-new-cluster) → 成员节点自动退出并重连 → 清理旧 Down 节点 → 同步边缘转发与反代路由。'
                : 'Automates Manager --force-new-cluster rebuild, member agent rejoin, stale node cleanup, and edge proxy sync.'}
            </DialogDescription>
          </DialogHeader>

          {!switchJob ? (
            <form onSubmit={handleStartSwitch} className="space-y-4">
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '目标集群网络模式' : 'Target Cluster Network Mode'}</Label>
                <div className="grid grid-cols-2 gap-2.5">
                  <button
                    type="button"
                    disabled={loadingPlan || startingSwitch}
                    onClick={() => {
                      setSwitchMode('public')
                      void loadSwitchPlan('public')
                    }}
                    className={`cursor-pointer rounded-lg border p-3 text-left text-xs transition-colors ${
                      switchMode === 'public'
                        ? 'border-sky-500 bg-sky-500/10 text-foreground'
                        : 'border-border bg-secondary/30 text-muted-foreground hover:text-foreground'
                    }`}
                  >
                    <div className="font-semibold">{lang === 'zh' ? '切换为公网集群' : 'Switch to Public Cluster'}</div>
                    <div className="mt-1 text-[11px] opacity-80">
                      {lang === 'zh'
                        ? '所有节点以公网 IPv4 通告，适合内网隔离或跨机房服务器（需放行 2377 / 7946 / UDP 4789）'
                        : 'All nodes advertise public IPv4 (for isolated VPCs / multi-cloud hosts)'}
                    </div>
                  </button>
                  <button
                    type="button"
                    disabled={loadingPlan || startingSwitch}
                    onClick={() => {
                      setSwitchMode('private')
                      void loadSwitchPlan('private')
                    }}
                    className={`cursor-pointer rounded-lg border p-3 text-left text-xs transition-colors ${
                      switchMode === 'private'
                        ? 'border-violet-500 bg-violet-500/10 text-foreground'
                        : 'border-border bg-secondary/30 text-muted-foreground hover:text-foreground'
                    }`}
                  >
                    <div className="font-semibold">{lang === 'zh' ? '切换为内网集群' : 'Switch to Private Cluster'}</div>
                    <div className="mt-1 text-[11px] opacity-80">
                      {lang === 'zh'
                        ? '所有节点以宿主机内网 IP 通告，适合同 VPC/局域网互通机器（低延迟、免公网流量）'
                        : 'All nodes advertise host private VPC/LAN IP'}
                    </div>
                  </button>
                </div>
              </div>

              {loadingPlan ? (
                <div className="flex items-center justify-center gap-2 py-8 text-xs text-muted-foreground">
                  <Loader2 className="h-4 w-4 animate-spin" />
                  {lang === 'zh' ? '正在检测各节点公私网 IP 与 Agent 状态...' : 'Probing cluster node IPs and Agent capabilities...'}
                </div>
              ) : switchPlan ? (
                <>
                  <div className="rounded-lg border border-border/70">
                    <Table>
                      <TableHeader>
                        <TableRow>
                          <TableHead>{lang === 'zh' ? '节点' : 'Node'}</TableHead>
                          <TableHead>{lang === 'zh' ? '当前 Swarm 地址' : 'Current Addr'}</TableHead>
                          <TableHead>{lang === 'zh' ? '目标通告 IP（可微调）' : 'Target Advertise IP'}</TableHead>
                          <TableHead>{lang === 'zh' ? '自动执行状态' : 'Automation'}</TableHead>
                        </TableRow>
                      </TableHeader>
                      <TableBody>
                        {switchPlan.members.map((m) => (
                          <TableRow key={m.swarm_node_id}>
                            <TableCell className="text-xs">
                              <div className="flex flex-wrap items-center gap-1.5 font-medium">
                                <span>{m.hostname || m.swarm_node_id.slice(0, 12)}</span>
                                <Badge variant={m.is_self ? 'info' : 'secondary'} className="text-[9px] px-1.5 py-0">
                                  {m.is_self ? 'Manager' : m.role}
                                </Badge>
                                {m.state && m.state !== 'ready' && (
                                  <Badge variant="warning" className="text-[9px] px-1.5 py-0">
                                    {m.state}
                                  </Badge>
                                )}
                              </div>
                            </TableCell>
                            <TableCell className="font-mono text-[11px]">
                              <span className={m.current_addr === '127.0.0.1' || !m.current_addr ? 'text-rose-400' : 'text-muted-foreground'}>
                                {m.current_addr || '—'}
                              </span>
                            </TableCell>
                            <TableCell>
                              <Input
                                className="h-7 font-mono text-[11px]"
                                placeholder={switchMode === 'public' ? '公网 IPv4' : '内网 IP'}
                                value={memberOverrides[m.swarm_node_id] ?? ''}
                                onChange={(e) =>
                                  setMemberOverrides((prev) => ({ ...prev, [m.swarm_node_id]: e.target.value }))
                                }
                              />
                            </TableCell>
                            <TableCell className="text-[11px]">
                              {m.can_auto_rejoin ? (
                                <Badge variant="success" className="text-[10px]">
                                  {m.is_self
                                    ? lang === 'zh'
                                      ? '自动原地重建'
                                      : 'Auto Rebuild'
                                    : lang === 'zh'
                                      ? 'Agent 自动重连'
                                      : 'Auto Rejoin'}
                                </Badge>
                              ) : (
                                <div className="space-y-0.5">
                                  <Badge variant="warning" className="text-[10px]">
                                    {lang === 'zh' ? '需更新或手动执行' : 'Manual / Update'}
                                  </Badge>
                                  {m.unavailable_msg && (
                                    <div className="max-w-[180px] text-[10px] leading-tight text-muted-foreground">
                                      {m.unavailable_msg}
                                    </div>
                                  )}
                                </div>
                              )}
                            </TableCell>
                          </TableRow>
                        ))}
                      </TableBody>
                    </Table>
                  </div>

                  <div className="space-y-1.5 rounded-lg border border-amber-500/30 bg-amber-500/5 p-3 text-[11px] text-amber-600 dark:text-amber-400">
                    <div className="flex items-center gap-1.5 font-medium">
                      <TriangleAlert className="h-3.5 w-3.5 shrink-0" />
                      {lang === 'zh' ? '切换须知（不会删除服务配置与数据卷）' : 'Before switching (services & volumes are preserved)'}
                    </div>
                    <ul className="list-disc space-y-0.5 pl-4 text-[11px] opacity-90">
                      <li>
                        {lang === 'zh'
                          ? '切换期间约有 1～2 分钟短暂服务抖动；若成员 Agent 尚未更新，建议先在「服务器集群」执行一次「一键更新版本」。'
                          : 'Expect ~1–2 min brief interruption; update member agents first for full automation.'}
                      </li>
                      <li>
                        {lang === 'zh'
                          ? '请确认各节点安全组/防火墙已双向放行 TCP 2377、TCP+UDP 7946 以及 UDP 4789（Overlay/Ingress 网格）。'
                          : 'Ensure TCP 2377, TCP+UDP 7946, and UDP 4789 are allowed between all cluster nodes.'}
                      </li>
                      {switchPlan.stateful_services && switchPlan.stateful_services.length > 0 && (
                        <li>
                          {lang === 'zh'
                            ? `检测到有状态/数据库服务（${switchPlan.stateful_services.join('、')}），建议操作前先备份数据。`
                            : `Stateful services detected (${switchPlan.stateful_services.join(', ')}); back up data first.`}
                        </li>
                      )}
                    </ul>
                  </div>
                </>
              ) : null}

              <DialogFooter>
                <Button type="button" variant="outline" onClick={() => setSwitchOpen(false)} disabled={startingSwitch}>
                  {lang === 'zh' ? '取消' : 'Cancel'}
                </Button>
                <Button type="submit" disabled={startingSwitch || loadingPlan || !switchPlan}>
                  {startingSwitch && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                  {lang === 'zh'
                    ? `通过 Agent 自动切换为${switchMode === 'public' ? '公网' : '内网'}集群`
                    : `Auto-Switch to ${switchMode === 'public' ? 'Public' : 'Private'} Cluster`}
                </Button>
              </DialogFooter>
            </form>
          ) : (
            <div className="space-y-4">
              <div className="space-y-2 rounded-lg border border-border/70 bg-secondary/30 p-3.5">
                <div className="flex items-center justify-between text-xs">
                  <span className="flex items-center gap-2 font-medium">
                    {switchJob.status === 'running' && <Loader2 className="h-3.5 w-3.5 animate-spin text-sky-400" />}
                    {switchJob.message}
                  </span>
                  <Badge
                    variant={
                      switchJob.status === 'completed'
                        ? 'success'
                        : switchJob.status === 'failed'
                          ? 'destructive'
                          : switchJob.status === 'partial'
                            ? 'warning'
                            : 'info'
                    }
                    className="text-[10px]"
                  >
                    {switchJob.progress_pct}% · {switchJob.status}
                  </Badge>
                </div>
                <div className="h-1.5 w-full overflow-hidden rounded-full bg-secondary">
                  <div
                    className={`h-full transition-all duration-300 ${
                      switchJob.status === 'failed'
                        ? 'bg-rose-500'
                        : switchJob.status === 'partial'
                          ? 'bg-amber-500'
                          : 'bg-sky-500'
                    }`}
                    style={{ width: `${switchJob.progress_pct}%` }}
                  />
                </div>
                {switchJob.error && <div className="text-[11px] text-rose-400">{switchJob.error}</div>}
              </div>

              <div className="space-y-2">
                {switchJob.members.map((m) => (
                  <div key={m.swarm_node_id} className="space-y-1.5 rounded-lg border border-border/60 p-2.5 text-xs">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex items-center gap-2">
                        <span className="font-medium">{m.hostname}</span>
                        <span className="font-mono text-[10px] text-muted-foreground">
                          {m.previous_addr || '—'} → {m.actual_addr || m.target_addr || '—'}
                        </span>
                      </div>
                      <Badge
                        variant={
                          m.status === 'succeeded'
                            ? 'success'
                            : m.status === 'failed'
                              ? 'destructive'
                              : m.status === 'manual_required'
                                ? 'warning'
                                : 'info'
                        }
                        className="text-[10px]"
                      >
                        {m.status === 'succeeded'
                          ? lang === 'zh'
                            ? '已完成'
                            : 'Done'
                          : m.status === 'manual_required'
                            ? lang === 'zh'
                              ? '需手动执行'
                              : 'Manual'
                            : m.status === 'failed'
                              ? lang === 'zh'
                                ? '失败'
                                : 'Failed'
                              : lang === 'zh'
                                ? '执行中'
                                : m.status}
                      </Badge>
                    </div>
                    <div className="text-[11px] text-muted-foreground">{m.message}</div>
                    {m.error && <div className="text-[11px] text-rose-400">{m.error}</div>}
                    {m.manual_command && m.status !== 'succeeded' && (
                      <div className="relative rounded border border-border bg-black/50 p-2 font-mono text-[10px] text-zinc-300">
                        <pre className="whitespace-pre-wrap break-all pr-16">{m.manual_command}</pre>
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          className="absolute right-1.5 top-1.5 h-6 px-2 text-[10px]"
                          onClick={() => copyText(`rejoin-${m.swarm_node_id}`, m.manual_command!)}
                        >
                          {copiedKey === `rejoin-${m.swarm_node_id}` ? (
                            <Check className="h-3 w-3 text-emerald-400" />
                          ) : (
                            <Copy className="h-3 w-3" />
                          )}
                          {lang === 'zh' ? '复制' : 'Copy'}
                        </Button>
                      </div>
                    )}
                  </div>
                ))}
              </div>

              {switchJob.logs && switchJob.logs.length > 0 && (
                <pre className="max-h-32 overflow-y-auto rounded-lg border border-border bg-black/60 p-2.5 font-mono text-[10px] leading-relaxed text-zinc-300 whitespace-pre-wrap">
                  {switchJob.logs.join('\n')}
                </pre>
              )}

              <DialogFooter>
                {switchJob.status !== 'running' && (
                  <Button
                    type="button"
                    variant="outline"
                    onClick={() => {
                      setSwitchJob(null)
                      void loadSwitchPlan(switchMode)
                    }}
                  >
                    {lang === 'zh' ? '重新规划' : 'Plan Again'}
                  </Button>
                )}
                <Button
                  type="button"
                  disabled={switchJob.status === 'running'}
                  onClick={() => {
                    setSwitchOpen(false)
                    void loadSwarm()
                  }}
                >
                  {lang === 'zh' ? '完成并刷新' : 'Done & Refresh'}
                </Button>
              </DialogFooter>
            </div>
          )}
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

      {/* One-Click WireGuard Mesh Dialog */}
      <WireGuardMeshDialog
        nodeId={node.id}
        nodeName={node.name}
        open={wgOpen}
        onOpenChange={setWgOpen}
        onCompleted={(sw) => {
          if (sw) setInfo(sw)
          else loadSwarm()
        }}
      />
    </div>
  )
}
