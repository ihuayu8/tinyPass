import React, { useEffect, useState } from 'react'
import { toast } from 'sonner'
import {
  Activity,
  Check,
  CheckCircle2,
  Copy,
  Crown,
  Loader2,
  RefreshCw,
  ShieldCheck,
  Trash2,
  TriangleAlert,
  Wifi,
} from 'lucide-react'
import {
  api,
  type SwarmClusterInfo,
  type WireGuardMeshJob,
  type WireGuardMeshPlan,
  type WireGuardVerifyResult,
} from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Input, Label, Switch } from '@/components/ui/primitives'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/overlays'

interface WireGuardMeshDialogProps {
  nodeId: string
  nodeName: string
  open: boolean
  onOpenChange: (open: boolean) => void
  onCompleted?: (swarm?: SwarmClusterInfo) => void
}

function memberStatusBadge(status: string, zh: boolean) {
  switch (status) {
    case 'switched':
      return { variant: 'success' as const, label: zh ? '已组网并切入 Swarm' : 'Mesh & Swarm ready' }
    case 'ready':
      return { variant: 'success' as const, label: zh ? '隧道已打通' : 'Tunnel verified' }
    case 'deploying':
      return { variant: 'info' as const, label: zh ? '部署网卡中' : 'Deploying' }
    case 'verifying':
      return { variant: 'info' as const, label: zh ? '校验握手中' : 'Verifying' }
    case 'manual_required':
      return { variant: 'warning' as const, label: zh ? '需手动组网' : 'Manual required' }
    case 'failed':
      return { variant: 'destructive' as const, label: zh ? '失败' : 'Failed' }
    default:
      return { variant: 'secondary' as const, label: zh ? '等待中' : 'Pending' }
  }
}

export function WireGuardMeshDialog({
  nodeId,
  nodeName,
  open,
  onOpenChange,
  onCompleted,
}: WireGuardMeshDialogProps) {
  const { lang } = useI18n()
  const zh = lang === 'zh'

  const [plan, setPlan] = useState<WireGuardMeshPlan | null>(null)
  const [loadingPlan, setLoadingPlan] = useState(false)
  const [job, setJob] = useState<WireGuardMeshJob | null>(null)
  const [starting, setStarting] = useState(false)
  const [verifying, setVerifying] = useState(false)
  const [verifyRes, setVerifyRes] = useState<WireGuardVerifyResult | null>(null)
  const [tearingDown, setTearingDown] = useState(false)
  const [forceTeardown, setForceTeardown] = useState(false)
  const [copiedKey, setCopiedKey] = useState('')

  // Editable config fields
  const [interfaceName, setInterfaceName] = useState('tpwg0')
  const [subnetCIDR, setSubnetCIDR] = useState('10.200.0.0/24')
  const [listenPort, setListenPort] = useState('51820')
  const [mtu, setMtu] = useState('1360')
  const [autoSwitchSwarm, setAutoSwitchSwarm] = useState(true)
  const repair = autoSwitchSwarm ? plan?.manager_repair : undefined
  const [endpointOverrides, setEndpointOverrides] = useState<Record<string, string>>({})
  const [meshIPOverrides, setMeshIPOverrides] = useState<Record<string, string>>({})

  const loadPlan = async (customSubnet?: string) => {
    setLoadingPlan(true)
    try {
      const res = await api.getWireGuardMeshPlan(nodeId, {
        subnet_cidr: customSubnet,
        live: true,
      })
      setPlan(res)
      setInterfaceName(res.interface_name || 'tpwg0')
      setSubnetCIDR(res.subnet_cidr || '10.200.0.0/24')
      setListenPort(String(res.listen_port || 51820))
      setMtu(String(res.mtu || 1360))
      const eps: Record<string, string> = {}
      const mips: Record<string, string> = {}
      for (const m of res.members) {
        eps[m.swarm_node_id] = m.endpoint_ip || ''
        mips[m.swarm_node_id] = m.mesh_ip || ''
      }
      setEndpointOverrides(eps)
      setMeshIPOverrides(mips)
    } catch (err: any) {
      setPlan(null)
      toast.error(err?.message || (zh ? '加载 WireGuard 组网规划失败' : 'Failed to load WireGuard mesh plan'))
    } finally {
      setLoadingPlan(false)
    }
  }

  useEffect(() => {
    if (!open) return
    setAutoSwitchSwarm(true)
    setVerifyRes(null)
    setForceTeardown(false)
    let cancelled = false
    ;(async () => {
      try {
        const st = await api.getWireGuardMeshStatus(nodeId)
        if (!cancelled && st.job && st.job.status === 'running') {
          setJob(st.job)
          return
        }
      } catch {
        // ignore
      }
      if (!cancelled) {
        setJob(null)
        await loadPlan()
      }
    })()
    return () => {
      cancelled = true
    }
  }, [open, nodeId])

  useEffect(() => {
    if (!open || !job || job.status !== 'running') return
    const timer = setInterval(async () => {
      try {
        const res = await api.getWireGuardMeshStatus(nodeId, job.id)
        if (res.job) {
          setJob(res.job)
          if (res.job.status !== 'running') {
            onCompleted?.(res.job.swarm)
          }
        }
      } catch {
        // ignore transient polling error
      }
    }, 1500)
    return () => clearInterval(timer)
  }, [open, nodeId, job?.id, job?.status])

  const copyText = (key: string, text: string) => {
    navigator.clipboard.writeText(text)
    setCopiedKey(key)
    toast.success(zh ? '已复制到剪贴板' : 'Copied to clipboard')
    setTimeout(() => setCopiedKey(''), 2000)
  }

  const handleApply = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!plan || starting || loadingPlan || repair?.blocked_reason) return
    const portNum = Number(listenPort) || 51820
    const mtuNum = Number(mtu) || 1360
    setStarting(true)
    try {
      const started = await api.applyWireGuardMesh(nodeId, repair ? { manager_repair: repair } : {
        interface_name: interfaceName.trim() || 'tpwg0',
        subnet_cidr: subnetCIDR.trim() || '10.200.0.0/24',
        listen_port: portNum,
        mtu: mtuNum,
        auto_switch_swarm: autoSwitchSwarm,
        endpoint_ips: endpointOverrides,
        mesh_ips: meshIPOverrides,
      })
      setJob(started)
      setVerifyRes(null)
      toast.success(repair
        ? (zh ? '已开始校验并修复 Manager 地址' : 'Started manager address checks and repair')
        : (zh ? '已启动一键 WireGuard 组网任务' : 'Started WireGuard mesh deployment'))
    } catch (err: any) {
      toast.error(err?.message || (zh ? '启动 WireGuard 组网失败' : 'Failed to start WireGuard mesh'))
    } finally {
      setStarting(false)
    }
  }

  const handleVerify = async () => {
    setVerifying(true)
    try {
      const res = await api.verifyWireGuardMesh(nodeId)
      setVerifyRes(res)
      if (res.ok) {
        toast.success(zh ? 'WireGuard 全节点隧道握手与内网连通性正常' : 'All WireGuard tunnels verified')
      } else {
        toast.warning(zh ? '部分节点 WireGuard 隧道未连通，请查看结果' : 'Some WireGuard peers are unreachable')
      }
    } catch (err: any) {
      toast.error(err?.message || (zh ? '连通性校验失败' : 'Verification failed'))
    } finally {
      setVerifying(false)
    }
  }

  const handleTeardown = async () => {
    setTearingDown(true)
    try {
      const res = await api.teardownWireGuardMesh(nodeId, forceTeardown)
      toast.success(zh ? '已移除集群 WireGuard 组网容器与网卡' : 'WireGuard mesh removed')
      setVerifyRes(null)
      setJob(null)
      onCompleted?.(res.swarm)
      await loadPlan()
    } catch (err: any) {
      toast.error(err?.message || (zh ? '移除 WireGuard 失败' : 'Failed to remove WireGuard mesh'))
    } finally {
      setTearingDown(false)
    }
  }

  const outdatedCount = plan ? plan.members.filter((m) => !m.can_auto_setup).length : 0

  return (
    <Dialog open={open} onOpenChange={(next) => { if (!starting) onOpenChange(next) }}>
      <DialogContent className="max-w-3xl max-h-[88vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <ShieldCheck className="h-4 w-4 text-emerald-500" />
            {repair ? (zh ? '修复 Swarm Manager 地址' : 'Repair Swarm Manager Address')
              : (zh ? '一键 WireGuard 加密虚拟内网组网' : 'One-Click WireGuard Mesh Networking')}
          </DialogTitle>
          <DialogDescription>
            {nodeName} ·{' '}
            {repair
              ? (zh ? '校验现有隧道和单 Manager 身份，保留集群和所有 Worker。' : 'Verify existing tunnels and the sole manager identity. Keep the cluster and its workers in place.')
              : (zh ? '先实测 WireGuard 隧道，再按需切换 Docker Swarm。' : 'Verify the WireGuard mesh before optionally switching Docker Swarm.')}
          </DialogDescription>
        </DialogHeader>

        {job ? (
          <div className="space-y-4">
            <div className="space-y-2 rounded-lg border border-border bg-secondary/30 p-3.5 text-xs">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2 font-medium">
                  {job.status === 'running' ? (
                    <Loader2 className="h-4 w-4 animate-spin text-emerald-500" />
                  ) : job.status === 'completed' ? (
                    <CheckCircle2 className="h-4 w-4 text-emerald-500" />
                  ) : (
                    <TriangleAlert className="h-4 w-4 text-amber-500" />
                  )}
                  <span>{job.message}</span>
                </div>
                <Badge
                  variant={
                    job.status === 'completed'
                      ? 'success'
                      : job.status === 'running'
                        ? 'info'
                        : job.status === 'partial'
                          ? 'warning'
                          : 'destructive'
                  }
                  className="text-[10px]"
                >
                  {job.progress_pct}%
                </Badge>
              </div>
              <div className="h-1.5 w-full overflow-hidden rounded-full bg-secondary">
                <div
                  className={`h-full transition-all duration-300 ${
                    job.status === 'failed'
                      ? 'bg-rose-500'
                      : job.status === 'partial'
                        ? 'bg-amber-500'
                        : 'bg-emerald-500'
                  }`}
                  style={{ width: `${Math.min(100, Math.max(5, job.progress_pct))}%` }}
                />
              </div>
              <div className="flex flex-wrap gap-x-4 gap-y-1 font-mono text-[11px] text-muted-foreground">
                <span>
                  {zh ? '网卡' : 'Iface'}: {job.interface_name}
                </span>
                <span>
                  {zh ? '网段' : 'Subnet'}: {job.subnet_cidr}
                </span>
                <span>UDP: {job.listen_port}</span>
                <span>MTU: {job.mtu}</span>
              </div>
            </div>

            {job.error && (
              <div className="rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-600 dark:text-amber-300">
                {job.error}
              </div>
            )}

            <div className="space-y-2">
              {job.members.map((m) => {
                const badge = memberStatusBadge(m.status, zh)
                return (
                  <div key={m.swarm_node_id || m.hostname} className="space-y-2 rounded-lg border border-border/70 p-3 text-xs">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="font-medium">{m.hostname}</span>
                        {m.is_self && (
                          <Badge variant="outline" className="text-[9px] px-1.5 py-0">
                            <Crown className="mr-0.5 h-2.5 w-2.5" /> Manager
                          </Badge>
                        )}
                        <span className="font-mono text-[11px] text-emerald-500">{m.mesh_ip}</span>
                        <span className="font-mono text-[10px] text-muted-foreground">
                          ({m.endpoint_ip}:{job.listen_port})
                        </span>
                      </div>
                      <Badge variant={badge.variant} className="text-[10px]">
                        {badge.label}
                      </Badge>
                    </div>
                    <div className="text-[11px] text-muted-foreground">{m.message}</div>
                    {m.error && <div className="text-[11px] text-rose-500">{m.error}</div>}
                    {m.peer_checks && m.peer_checks.length > 0 && (
                      <div className="flex flex-wrap gap-1.5 pt-0.5">
                        {m.peer_checks.map((pc) => {
                          const mtuBad = pc.mtu_probe_supported && !pc.mtu_probe_ok
                          const ok = (pc.ping_ok || pc.handshake_recent) && !mtuBad
                          return (
                            <span
                              key={pc.peer_mesh_ip}
                              className={`inline-flex items-center gap-1 rounded-md border px-2 py-0.5 font-mono text-[10px] ${
                                ok
                                  ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400'
                                  : mtuBad
                                    ? 'border-amber-500/40 bg-amber-500/10 text-amber-600 dark:text-amber-300'
                                    : 'border-rose-500/30 bg-rose-500/10 text-rose-500'
                              }`}
                            >
                              <Wifi className="h-2.5 w-2.5" />
                              {pc.peer_hostname || pc.peer_mesh_ip}
                              {pc.ping_ok && pc.ping_latency_ms
                                ? ` · ${pc.ping_latency_ms.toFixed(1)}ms`
                                : pc.handshake_recent
                                  ? ' · OK'
                                  : ' · FAIL'}
                              {pc.mtu_probe_supported &&
                                (pc.mtu_probe_ok
                                  ? ` · DF ${pc.mtu_probe_size}✓`
                                  : ` · DF ${pc.mtu_probe_size}✗${pc.effective_mtu ? ` (有效 ${pc.effective_mtu})` : ''}`)}
                            </span>
                          )
                        })}
                      </div>
                    )}
                    {m.manual_command && (
                      <div className="space-y-1 rounded-md border border-border bg-black/40 p-2">
                        <div className="flex items-center justify-between text-[10px] text-amber-400">
                          <span>{zh ? '该节点手动补救命令：' : 'Manual fallback command:'}</span>
                          <Button
                            type="button"
                            size="sm"
                            variant="ghost"
                            className="h-5 px-1.5 text-[10px]"
                            onClick={() => copyText(m.swarm_node_id, m.manual_command || '')}
                          >
                            {copiedKey === m.swarm_node_id ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                            {zh ? '复制' : 'Copy'}
                          </Button>
                        </div>
                        <pre className="overflow-x-auto whitespace-pre-wrap break-all font-mono text-[10px] text-zinc-300">
                          {m.manual_command}
                        </pre>
                      </div>
                    )}
                  </div>
                )
              })}
            </div>

            {job.logs.length > 0 && (
              <details className="rounded-lg border border-border/70 p-2.5 text-[11px]" open={job.status !== 'completed'}>
                <summary className="cursor-pointer font-medium text-muted-foreground">
                  {zh ? `执行日志 (${job.logs.length})` : `Execution Logs (${job.logs.length})`}
                </summary>
                <div className="mt-2 max-h-40 space-y-1 overflow-auto font-mono text-[10px] text-muted-foreground">
                  {job.logs.map((line, i) => (
                    <div key={i} className="break-all">
                      {line}
                    </div>
                  ))}
                </div>
              </details>
            )}

            <DialogFooter>
              {job.status !== 'running' && (
                <Button
                  type="button"
                  variant="outline"
                  onClick={() => {
                    setJob(null)
                    loadPlan()
                  }}
                >
                  <RefreshCw className="h-3.5 w-3.5" />
                  {zh ? '返回配置 / 重新校验' : 'Back to Config / Retry'}
                </Button>
              )}
              <Button type="button" onClick={() => onOpenChange(false)} disabled={job.status === 'running'}>
                {job.status === 'running'
                  ? zh
                    ? '执行中...'
                    : 'Running...'
                  : zh
                    ? '完成'
                    : 'Done'}
              </Button>
            </DialogFooter>
          </div>
        ) : (
          <form onSubmit={handleApply} className="space-y-4">
            {loadingPlan && !plan ? (
              <div className="flex items-center justify-center gap-2 py-10 text-xs text-muted-foreground">
                <Loader2 className="h-4 w-4 animate-spin" />
                {zh ? '正在检测集群拓扑、NAT 状态与现有 WireGuard 网卡...' : 'Inspecting cluster topology and WireGuard status...'}
              </div>
            ) : plan ? (
              <>
                {repair && (
                  <div className="space-y-2 rounded-lg border border-amber-500/40 bg-amber-500/10 p-3 text-xs">
                    <div className="font-medium">ManagerStatus.Addr</div>
                    <div className="flex flex-wrap gap-2 font-mono text-sm">
                      <span className="text-amber-600 dark:text-amber-300">{repair.from}</span>
                      <span>→</span>
                      <span className="font-semibold">{repair.target_ip}:2377</span>
                    </div>
                    <p className="leading-relaxed">
                      {zh
                        ? 'Manager 会在本机只读使用节点证书和私钥，通过 SwarmKit 更新自身的 Raft 地址。密钥留在宿主机。为让新地址在重启后保留，系统会临时将快照间隔设为 1，再恢复原值。请避免同时修改集群配置。'
                        : 'The manager uses its certificate and private key locally to update its Raft address via SwarmKit. Keys stay on the host. The snapshot interval briefly changes to 1 and is then restored to persist the address. Avoid concurrent cluster changes.'}
                    </p>
                    {repair.blocked_reason && <p className="font-medium text-rose-500">{repair.blocked_reason}</p>}
                  </div>
                )}
                {!plan.manager_repair && plan.needs_repair && (
                  <div className="flex items-start gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 p-3 text-xs text-amber-700 dark:text-amber-300">
                    <TriangleAlert className="mt-0.5 h-4 w-4 shrink-0 text-amber-500" />
                    <div className="space-y-1">
                      <div className="font-medium">
                        {zh ? '检测到 WireGuard / Swarm 异常，可直接一键修复' : 'WireGuard / Swarm Desync Detected'}
                      </div>
                      <div className="leading-relaxed opacity-90">
                        {plan.repair_reason ||
                          (zh
                            ? '将同步各节点最新公网 Endpoint、安装开机先于 Docker 启动的 systemd 持久化服务，并自动重建/重连所有离线 Swarm 节点。'
                            : 'Will refresh peer endpoints, install pre-Docker systemd boot persistence, and automatically rejoin offline Swarm members.')}
                      </div>
                    </div>
                  </div>
                )}

                {!repair && plan.nat_vxlan_warning && (
                  <div className="flex items-start gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 p-3 text-xs text-amber-700 dark:text-amber-300">
                    <TriangleAlert className="mt-0.5 h-4 w-4 shrink-0 text-amber-500" />
                    <div className="space-y-1">
                      <div className="font-medium">
                        {zh ? '已检测到公网 1:1 NAT VXLAN 风险' : '1:1 NAT VXLAN Risk Detected'}
                      </div>
                      <div className="leading-relaxed opacity-90">{plan.nat_vxlan_reason}</div>
                    </div>
                  </div>
                )}

                {plan.configured && (
                  <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-emerald-500/30 bg-emerald-500/5 px-3 py-2.5 text-xs">
                    <div className="flex flex-wrap items-center gap-2">
                      <ShieldCheck className="h-4 w-4 text-emerald-500" />
                      <span className="font-medium">
                        {plan.swarm_using_wg
                          ? zh
                            ? `WireGuard 加密内网已生效 (${plan.subnet_cidr})`
                            : `WireGuard mesh active (${plan.subnet_cidr})`
                          : zh
                            ? `已保存 WireGuard 组网配置 (${plan.subnet_cidr})`
                            : `WireGuard mesh configured (${plan.subnet_cidr})`}
                      </span>
                    </div>
                    <div className="flex items-center gap-2">
                      <Button type="button" size="sm" variant="outline" onClick={handleVerify} disabled={verifying}>
                        {verifying ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Activity className="h-3.5 w-3.5" />}
                        {zh ? '实测隧道连通性' : 'Verify Tunnels'}
                      </Button>
                    </div>
                  </div>
                )}

                {verifyRes && (
                  <div className="space-y-2 rounded-lg border border-border bg-secondary/20 p-3 text-xs">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="font-medium">
                        {zh ? 'WireGuard 隧道与 DF 大包实时探测结果' : 'Live WireGuard Tunnel & DF MTU Probe'}
                      </span>
                      <div className="flex items-center gap-2">
                        {verifyRes.mtu && (
                          <span className="font-mono text-[10px] text-muted-foreground">MTU {verifyRes.mtu}</span>
                        )}
                        <Badge variant={verifyRes.ok ? 'success' : 'warning'} className="text-[10px]">
                          {verifyRes.ok ? (zh ? '连通与 MTU 均正常' : 'Tunnels & MTU OK') : zh ? '存在连通或 MTU 风险' : 'Issues found'}
                        </Badge>
                      </div>
                    </div>
                    {verifyRes.mtu_warning && (
                      <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 px-2.5 py-2 text-[11px] text-amber-700 dark:text-amber-300">
                        <span>{verifyRes.mtu_warning}</span>
                        {verifyRes.recommended_mtu && (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            className="h-6 px-2 text-[10px]"
                            onClick={() => setMtu(String(verifyRes.recommended_mtu))}
                          >
                            {zh ? `填入推荐 MTU (${verifyRes.recommended_mtu})` : `Use MTU ${verifyRes.recommended_mtu}`}
                          </Button>
                        )}
                      </div>
                    )}
                    <div className="space-y-1.5">
                      {verifyRes.members.map((m) => (
                        <div key={m.swarm_node_id} className="flex flex-wrap items-center justify-between gap-2 rounded border border-border/60 bg-background/60 px-2.5 py-1.5">
                          <div className="flex items-center gap-2">
                            <span className="font-medium">{m.hostname}</span>
                            <span className="font-mono text-[11px] text-emerald-500">{m.mesh_ip}</span>
                          </div>
                          <div className="flex flex-wrap items-center gap-1.5">
                            {m.peer_checks?.map((pc) => {
                              const mtuBad = pc.mtu_probe_supported && !pc.mtu_probe_ok
                              const ok = (pc.ping_ok || pc.handshake_recent) && !mtuBad
                              return (
                                <span
                                  key={pc.peer_mesh_ip}
                                  className={`rounded border px-1.5 py-0.5 font-mono text-[10px] ${
                                    ok
                                      ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400'
                                      : mtuBad
                                        ? 'border-amber-500/40 bg-amber-500/10 text-amber-600 dark:text-amber-300'
                                        : 'border-rose-500/30 bg-rose-500/10 text-rose-500'
                                  }`}
                                >
                                  → {pc.peer_hostname || pc.peer_mesh_ip}{' '}
                                  {pc.ping_ok && pc.ping_latency_ms ? `${pc.ping_latency_ms.toFixed(1)}ms` : pc.handshake_recent ? 'OK' : 'FAIL'}
                                  {pc.mtu_probe_supported &&
                                    (pc.mtu_probe_ok
                                      ? ` · DF ${pc.mtu_probe_size}✓`
                                      : ` · DF ${pc.mtu_probe_size}✗${pc.effective_mtu ? ` (有效${pc.effective_mtu})` : ''}`)}
                                </span>
                              )
                            })}
                            {(!m.peer_checks || m.peer_checks.length === 0) && (
                              <span className="text-[11px] text-muted-foreground">{m.message}</span>
                            )}
                          </div>
                        </div>
                      ))}
                    </div>
                  </div>
                )}

                {!repair && plan.mtu_warning && (
                  <div className="flex flex-col gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 p-3 text-xs text-amber-700 dark:text-amber-300 sm:flex-row sm:items-start sm:justify-between">
                    <div className="flex items-start gap-2">
                      <TriangleAlert className="mt-0.5 h-4 w-4 shrink-0 text-amber-500" />
                      <div className="space-y-1">
                        <div className="font-medium">
                          {zh ? '建议优化隧道 MTU 并持久化（防止 Swarm Gossip / VXLAN 静默丢包）' : 'WireGuard MTU Optimization Recommended'}
                        </div>
                        <div className="leading-relaxed opacity-90">{plan.mtu_warning}</div>
                      </div>
                    </div>
                    {plan.recommended_mtu && String(plan.recommended_mtu) !== mtu && (
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        className="shrink-0 h-7 text-[11px]"
                        onClick={() => setMtu(String(plan.recommended_mtu))}
                      >
                        {zh ? `一键填入 MTU ${plan.recommended_mtu}` : `Set MTU ${plan.recommended_mtu}`}
                      </Button>
                    )}
                  </div>
                )}

                {!repair && plan.subnet_warnings && plan.subnet_warnings.length > 0 && (
                  <div className="space-y-2 rounded-lg border border-amber-500/40 bg-amber-500/10 p-3 text-xs">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex items-center gap-1.5 font-medium text-amber-700 dark:text-amber-300">
                        <TriangleAlert className="h-4 w-4 shrink-0 text-amber-500" />
                        <span>
                          {zh ? '检测到 Swarm ingress / 地址池与宿主机网段重叠风险' : 'Swarm Ingress / Address Pool Subnet Overlap Warning'}
                        </span>
                      </div>
                      {plan.ingress_subnets && plan.ingress_subnets.length > 0 && (
                        <Badge variant="outline" className="font-mono text-[10px]">
                          ingress: {plan.ingress_subnets.join(', ')}
                        </Badge>
                      )}
                    </div>
                    <div className="space-y-1.5">
                      {plan.subnet_warnings.map((w, idx) => (
                        <div
                          key={idx}
                          className={`rounded-md border px-2.5 py-2 text-[11px] leading-relaxed ${
                            w.severity === 'error'
                              ? 'border-rose-500/40 bg-rose-500/10 text-rose-700 dark:text-rose-300'
                              : 'border-amber-500/30 bg-background/60 text-muted-foreground'
                          }`}
                        >
                          <div className="font-medium text-foreground">{w.summary}</div>
                          <div className="mt-0.5">{w.detail}</div>
                          {w.suggestion && <div className="mt-1 font-mono text-[10px] text-sky-600 dark:text-sky-400">{w.suggestion}</div>}
                        </div>
                      ))}
                    </div>
                  </div>
                )}

                {!repair && <div className="space-y-4">
                <div className="rounded-lg border border-sky-500/30 bg-sky-500/5 px-3 py-2.5 text-[11px] leading-relaxed text-muted-foreground">
                  <strong className="text-foreground">
                    {zh ? '安全提示与前置条件：' : 'Prerequisite & Safety Gate: '}
                  </strong>
                  {zh
                    ? `请确认各节点云防火墙/安全组已双向放行 UDP ${listenPort || '51820'}。组网时系统会先实测所有节点间的 WireGuard 握手与 Ping 连通性；如果端口未放通，将自动暂停且不会改动当前 Docker Swarm。`
                    : `Ensure UDP ${listenPort || '51820'} is open between all nodes. tinyPass verifies full-mesh handshakes and ICMP ping before making any changes to Docker Swarm.`}
                </div>

                {/* WireGuard Network Parameters */}
                <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                  <div className="space-y-1">
                    <Label className="text-[11px]">{zh ? '虚拟内网网段 (CIDR)' : 'Mesh Subnet (CIDR)'}</Label>
                    <Input
                      value={subnetCIDR}
                      onChange={(e) => setSubnetCIDR(e.target.value)}
                      onBlur={() => {
                        if (subnetCIDR.trim() && subnetCIDR.trim() !== plan.subnet_cidr) {
                          loadPlan(subnetCIDR.trim())
                        }
                      }}
                      placeholder="10.200.0.0/24"
                      className="h-8 font-mono text-xs"
                    />
                  </div>
                  <div className="space-y-1">
                    <Label className="text-[11px]">{zh ? 'UDP 监听端口' : 'UDP Listen Port'}</Label>
                    <Input
                      type="number"
                      min={1}
                      max={65535}
                      value={listenPort}
                      onChange={(e) => setListenPort(e.target.value)}
                      className="h-8 font-mono text-xs"
                    />
                  </div>
                  <div className="space-y-1">
                    <Label className="text-[11px]">{zh ? '虚拟网卡名' : 'Interface Name'}</Label>
                    <Input
                      value={interfaceName}
                      onChange={(e) => setInterfaceName(e.target.value)}
                      placeholder="tpwg0"
                      className="h-8 font-mono text-xs"
                    />
                  </div>
                  <div className="space-y-1">
                    <Label className="text-[11px]">
                      MTU <span className="font-normal text-muted-foreground">({zh ? '推荐 1360' : 'rec. 1360'})</span>
                    </Label>
                    <Input
                      type="number"
                      min={1280}
                      max={1500}
                      value={mtu}
                      onChange={(e) => setMtu(e.target.value)}
                      className="h-8 font-mono text-xs"
                    />
                    <div className="flex flex-wrap gap-1 pt-0.5">
                      {[1360, 1320, 1280, 1420].map((v) => (
                        <button
                          key={v}
                          type="button"
                          onClick={() => setMtu(String(v))}
                          className={`cursor-pointer rounded border px-1.5 py-0 font-mono text-[10px] transition-colors ${
                            mtu === String(v)
                              ? 'border-emerald-500/50 bg-emerald-500/15 text-emerald-500'
                              : 'border-border bg-secondary/40 text-muted-foreground hover:text-foreground'
                          }`}
                        >
                          {v}
                        </button>
                      ))}
                    </div>
                  </div>
                </div>

                <div className="text-[11px] leading-relaxed text-muted-foreground">
                  {zh
                    ? 'MTU 会同步持久化至集群配置、tinypass-wg-mesh 守护容器（自动纠正 MTU 漂移）及宿主机开机先于 Docker 启动的 systemd 脚本；校验阶段会自动执行 DF 大包（ping -M do）测试，如路径有效 MTU 低于设定值将自动下调并持久化，避免 Swarm Gossip（1400B）静默丢包。'
                    : 'MTU is persisted across cluster settings, the tinypass-wg-mesh watchdog (with drift protection), and the pre-Docker systemd boot unit. Verification runs DF large-packet (ping -M do) probing and auto-tunes MTU downward if path PMTU is tighter.'}
                </div>

                {/* Member Endpoint & Mesh IP Table */}
                <div className="space-y-1.5">
                  <div className="flex items-center justify-between text-xs">
                    <span className="font-medium">
                      {zh ? `参与组网的集群节点 (${plan.members.length})` : `Cluster Members (${plan.members.length})`}
                    </span>
                    {outdatedCount > 0 && (
                      <span className="text-[11px] text-amber-500">
                        {zh
                          ? `${outdatedCount} 台节点 Agent 需更新（建议先执行「一键更新版本」）`
                          : `${outdatedCount} node(s) require Agent update`}
                      </span>
                    )}
                  </div>
                  <div className="overflow-x-auto rounded-lg border border-border/70">
                    <table className="w-full text-left text-xs">
                      <thead className="bg-secondary/60 text-[11px] text-muted-foreground">
                        <tr>
                          <th className="px-3 py-2 font-medium">{zh ? '节点' : 'Node'}</th>
                          <th className="px-3 py-2 font-medium">{zh ? '当前 Swarm IP' : 'Swarm IP'}</th>
                          <th className="px-3 py-2 font-medium">{zh ? '公网 Endpoint IP' : 'Public Endpoint IP'}</th>
                          <th className="px-3 py-2 font-medium">{zh ? '分配虚拟内网 IP' : 'Mesh IP'}</th>
                          <th className="px-3 py-2 font-medium">{zh ? 'Agent 状态' : 'Agent'}</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-border/60">
                        {plan.members.map((m) => (
                          <tr key={m.swarm_node_id}>
                            <td className="px-3 py-2">
                              <div className="flex flex-wrap items-center gap-1.5 font-medium">
                                <span>{m.hostname}</span>
                                {m.is_self && (
                                  <Badge variant="outline" className="text-[9px] px-1 py-0">
                                    Manager
                                  </Badge>
                                )}
                                {m.state && m.state !== 'ready' && (
                                  <Badge variant="warning" className="text-[9px] px-1 py-0">
                                    Swarm {m.state}
                                  </Badge>
                                )}
                              </div>
                              {m.live_status?.active && (
                                <div className="font-mono text-[10px] text-emerald-500">
                                  {m.live_status.interface_name}: {m.live_status.ip}
                                  {m.live_status.mtu ? (
                                    <span
                                      className={`ml-1 ${
                                        m.live_status.mtu > 1360 || m.live_status.mtu !== plan.mtu
                                          ? 'text-amber-500'
                                          : 'text-muted-foreground'
                                      }`}
                                    >
                                      · MTU {m.live_status.mtu}
                                    </span>
                                  ) : null}
                                  {m.live_status.boot_persistent && (
                                    <span className="ml-1 text-muted-foreground">
                                      · {zh ? '开机先于Docker' : 'pre-Docker boot'}
                                    </span>
                                  )}
                                </div>
                              )}
                            </td>
                            <td className="px-3 py-2 font-mono text-[11px]">
                              <span
                                className={
                                  m.current_swarm_addr === '127.0.0.1' || !m.current_swarm_addr
                                    ? 'font-semibold text-rose-400'
                                    : 'text-muted-foreground'
                                }
                              >
                                {m.current_swarm_addr || '—'}
                              </span>
                            </td>
                            <td className="px-3 py-2">
                              <Input
                                value={endpointOverrides[m.swarm_node_id] ?? ''}
                                onChange={(e) =>
                                  setEndpointOverrides((prev) => ({ ...prev, [m.swarm_node_id]: e.target.value }))
                                }
                                placeholder="e.g. 3.106.114.51"
                                className="h-7 w-36 font-mono text-[11px]"
                              />
                            </td>
                            <td className="px-3 py-2">
                              <Input
                                value={meshIPOverrides[m.swarm_node_id] ?? ''}
                                onChange={(e) =>
                                  setMeshIPOverrides((prev) => ({ ...prev, [m.swarm_node_id]: e.target.value }))
                                }
                                placeholder="10.200.0.1"
                                className="h-7 w-32 font-mono text-[11px]"
                              />
                            </td>
                            <td className="px-3 py-2">
                              {m.can_auto_setup ? (
                                <Badge variant="success" className="text-[10px]">
                                  {zh ? '支持自动组网' : 'Ready'}
                                </Badge>
                              ) : (
                                <div className="space-y-0.5">
                                  <Badge variant="warning" className="text-[10px]">
                                    {zh ? '需升级/手动' : 'Update needed'}
                                  </Badge>
                                  {m.unavailable_msg && (
                                    <div className="max-w-[180px] text-[10px] leading-tight text-muted-foreground">
                                      {m.unavailable_msg}
                                    </div>
                                  )}
                                </div>
                              )}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </div>

                </div>}

                {/* Auto-switch Swarm toggle */}
                <div className="flex items-start justify-between gap-3 rounded-lg border border-border/70 bg-secondary/20 px-3 py-2.5 text-xs">
                  <div className="space-y-0.5">
                    <div className="font-medium">
                      {plan.manager_repair
                        ? (zh ? '只修复 Manager 地址' : 'Repair only the manager address')
                        : (zh ? '验证隧道后，将 Docker Swarm 切换至 WireGuard 内网' : 'Switch Docker Swarm to WireGuard after verification')}
                    </div>
                    <div className="text-[11px] text-muted-foreground">
                      {plan.manager_repair
                        ? (zh ? '关闭后仅同步 WireGuard 网卡和隧道，不修改 Swarm。' : 'Turn off to sync WireGuard only and leave Swarm unchanged.')
                        : (zh ? '切换后请通过服务端口诊断验证跨节点转发。' : 'Verify cross-node forwarding in port diagnostics after switching.')}
                    </div>
                  </div>
                  <Switch checked={autoSwitchSwarm} onCheckedChange={setAutoSwitchSwarm} />
                </div>

                {!repair && autoSwitchSwarm && plan.stateful_services && plan.stateful_services.length > 0 && !plan.swarm_using_wg && (
                  <div className="rounded-lg border border-amber-500/30 bg-amber-500/5 px-3 py-2 text-[11px] text-amber-600 dark:text-amber-300">
                    {zh
                      ? `提示：集群包含有状态服务（${plan.stateful_services.join('、')}），切换 Swarm 时 Worker 节点将短暂重连（约 10-20 秒），本地数据卷不会丢失。`
                      : `Note: Cluster has stateful services (${plan.stateful_services.join(', ')}). Workers reconnect briefly (~10-20s) during Swarm switch; local volumes are preserved.`}
                  </div>
                )}

                {!repair && plan.configured && (
                  <details className="rounded-lg border border-rose-500/20 bg-rose-500/5 p-2.5 text-xs">
                    <summary className="cursor-pointer font-medium text-rose-500">
                      {zh ? '危险操作：移除 WireGuard 组网' : 'Danger zone: Remove WireGuard mesh'}
                    </summary>
                    <div className="mt-2.5 flex flex-wrap items-center justify-between gap-2 text-[11px]">
                      <label className="flex items-center gap-2 text-muted-foreground">
                        <input
                          type="checkbox"
                          checked={forceTeardown}
                          onChange={(e) => setForceTeardown(e.target.checked)}
                        />
                        {zh
                          ? '即使 Swarm 正在使用 WireGuard 内网也强制移除（谨慎）'
                          : 'Force remove even if Swarm currently advertises WireGuard IPs'}
                      </label>
                      <Button
                        type="button"
                        size="sm"
                        variant="destructive"
                        onClick={handleTeardown}
                        disabled={tearingDown}
                      >
                        {tearingDown ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Trash2 className="h-3.5 w-3.5" />}
                        {zh ? '移除 WireGuard' : 'Remove WireGuard'}
                      </Button>
                    </div>
                  </details>
                )}
              </>
            ) : null}

            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
                {zh ? '取消' : 'Cancel'}
              </Button>
              <Button type="submit" disabled={starting || loadingPlan || !plan || plan.members.length < 2 || !!repair?.blocked_reason || tearingDown}>
                {starting ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <ShieldCheck className="h-3.5 w-3.5" />}
                {repair
                  ? (zh ? '一键修复 Manager 地址' : 'Repair Manager Address')
                  : !autoSwitchSwarm
                  ? (zh ? '仅同步 WireGuard' : 'Sync WireGuard Only')
                  : plan?.needs_repair || plan?.current_swarm_mode === 'loopback' || plan?.members.some((m) => m.state !== 'ready')
                  ? zh
                    ? '一键修复 WireGuard 并重连 Swarm'
                    : 'Repair WireGuard & Rejoin Swarm'
                  : plan?.configured
                    ? zh
                      ? '同步 WireGuard 节点并校验'
                      : 'Sync WireGuard Mesh'
                    : zh
                      ? '一键启动 WireGuard 组网'
                      : 'Start WireGuard Mesh'}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  )
}
