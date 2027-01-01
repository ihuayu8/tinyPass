import React, { useMemo, useState } from 'react'
import { toast } from 'sonner'
import {
  AlertTriangle,
  Ban,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Cpu,
  Crown,
  GitBranch,
  Globe2,
  Info,
  Layers,
  Loader2,
  MapPin,
  Network,
  Plus,
  RefreshCw,
  RotateCcw,
  Server,
  ShieldAlert,
  Sliders,
  Sparkles,
  Tag,
  Trash2,
  X,
} from 'lucide-react'
import {
  api,
  type Service,
  type ServiceSwarmContext,
  type ServiceSwarmNodeSummary,
  type SwarmConfig,
} from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { formatBytes } from '@/lib/utils'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Input, Label } from '@/components/ui/primitives'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/overlays'

interface ParsedConstraint {
  field: string
  op: '==' | '!='
  value: string
}

export function parseSwarmConstraint(raw: string): ParsedConstraint | null {
  const s = raw.trim()
  if (!s) return null
  const eqIdx = s.indexOf('==')
  const neIdx = s.indexOf('!=')
  let op: '==' | '!='
  let idx: number
  if (eqIdx >= 0 && (neIdx < 0 || eqIdx < neIdx)) {
    op = '=='
    idx = eqIdx
  } else if (neIdx >= 0) {
    op = '!='
    idx = neIdx
  } else {
    return null
  }
  const field = s.slice(0, idx).trim()
  const value = s.slice(idx + 2).trim()
  if (!field || !value) return null
  return { field, op, value }
}

export function matchSwarmNodeConstraints(node: ServiceSwarmNodeSummary, constraints: string[]): boolean {
  for (const raw of constraints) {
    const parsed = parseSwarmConstraint(raw)
    if (!parsed) return false
    const { field, op, value } = parsed
    let matched = false
    if (field === 'node.id') {
      matched = node.id === value
    } else if (field === 'node.hostname') {
      matched = node.hostname === value
    } else if (field === 'node.role') {
      matched = node.role.toLowerCase() === value.toLowerCase()
    } else if (field === 'node.platform.os') {
      matched = (node.os || '').toLowerCase() === value.toLowerCase()
    } else if (field === 'node.platform.arch') {
      matched = (node.arch || '').toLowerCase() === value.toLowerCase()
    } else if (field.startsWith('node.labels.')) {
      const key = field.slice('node.labels.'.length)
      matched = Object.prototype.hasOwnProperty.call(node.labels || {}, key) && node.labels[key] === value
    } else if (field.startsWith('engine.labels.')) {
      // Engine labels are evaluated directly by the Swarm scheduler.
      continue
    } else {
      return false
    }
    if (op === '==' && !matched) return false
    if (op === '!=' && matched) return false
  }
  return true
}

function canonicalConstraintKey(raw: string): string {
  const p = parseSwarmConstraint(raw)
  if (!p) return raw.replace(/\s+/g, '')
  return `${p.field}${p.op}${p.value}`
}

function dedupConstraints(list: string[]): string[] {
  const seen = new Set<string>()
  const out: string[] = []
  for (const raw of list) {
    const trimmed = raw.trim()
    if (!trimmed) continue
    const p = parseSwarmConstraint(trimmed)
    const canonical = p ? `${p.field} ${p.op} ${p.value}` : trimmed
    const key = canonicalConstraintKey(canonical)
    if (seen.has(key)) continue
    seen.add(key)
    out.push(canonical)
  }
  return out
}

interface SwarmSchedulingPanelProps {
  svc: Service
  sourceType: Service['source_type']
  hasVolumes: boolean
  hasPorts: boolean
  swarmCtx: ServiceSwarmContext | null
  swarmLoading: boolean
  onRefreshSwarm: () => void
  onStoragePinned?: (updatedConstraints?: string[]) => Promise<void> | void
  onJumpGeneral?: () => void

  // Existing top-level Service fields
  replicas: string
  setReplicas: (v: string) => void
  updateOrder: 'start-first' | 'stop-first'
  setUpdateOrder: (v: 'start-first' | 'stop-first') => void
  restartPolicy: string
  setRestartPolicy: (v: string) => void
  cpuLimit: string
  setCpuLimit: (v: string) => void
  cpuRes: string
  setCpuRes: (v: string) => void
  memLimit: string
  setMemLimit: (v: string) => void
  memRes: string
  setMemRes: (v: string) => void

  // Comprehensive SwarmConfig state
  swarmConfig: SwarmConfig
  setSwarmConfig: React.Dispatch<React.SetStateAction<SwarmConfig>>
}

type ConstraintFieldPreset =
  | 'node.labels'
  | 'node.hostname'
  | 'node.id'
  | 'node.role'
  | 'node.platform.arch'
  | 'node.platform.os'
  | 'engine.labels'

export function SwarmSchedulingPanel({
  svc,
  sourceType,
  hasVolumes,
  hasPorts,
  swarmCtx,
  swarmLoading,
  onRefreshSwarm,
  onStoragePinned,
  onJumpGeneral,
  replicas,
  setReplicas,
  updateOrder,
  setUpdateOrder,
  restartPolicy,
  setRestartPolicy,
  cpuLimit,
  setCpuLimit,
  cpuRes,
  setCpuRes,
  memLimit,
  setMemLimit,
  memRes,
  setMemRes,
  swarmConfig,
  setSwarmConfig,
}: SwarmSchedulingPanelProps) {
  const { lang } = useI18n()

  // Constraint rule builder state
  const [fieldPreset, setFieldPreset] = useState<ConstraintFieldPreset>('node.labels')
  const [labelKey, setLabelKey] = useState('')
  const [operator, setOperator] = useState<'==' | '!='>('==')
  const [constraintValue, setConstraintValue] = useState('')

  // Spread preference builder state
  const [newSpread, setNewSpread] = useState('')

  // Collapsible rollback / advanced sections (auto-open if already customized)
  const [showRollback, setShowRollback] = useState(() =>
    Boolean(
      swarmConfig.rollback_parallelism !== undefined ||
        swarmConfig.rollback_delay_sec !== undefined ||
        swarmConfig.rollback_failure_action ||
        swarmConfig.rollback_monitor_sec ||
        swarmConfig.rollback_max_failure_ratio ||
        (swarmConfig.rollback_order && swarmConfig.rollback_order !== 'stop-first'),
    ),
  )
  const [showAdvanced, setShowAdvanced] = useState(() =>
    Boolean(
      swarmConfig.stop_grace_period_sec ||
        (swarmConfig.endpoint_mode && swarmConfig.endpoint_mode !== 'vip') ||
        swarmConfig.hostname,
    ),
  )

  const isStateful = svc.type === 'database' || hasVolumes || Boolean(swarmCtx?.is_stateful)
  const isGlobal = swarmConfig.mode === 'global'
  const constraints = swarmConfig.constraints ?? []
  const preferences = swarmConfig.preferences ?? []
  const swarmNodes = swarmCtx?.nodes ?? []
  const clusterLabelKeys = swarmCtx?.label_keys ?? []
  const clusterLabelValues = swarmCtx?.label_values ?? {}

  const parsedConstraints = useMemo(
    () => constraints.map((raw) => ({ raw, parsed: parseSwarmConstraint(raw) })),
    [constraints],
  )

  // Detect currently pinned node (via node.id == X or node.hostname == X) and excluded nodes
  const pinnedNodeIds = useMemo(() => {
    const ids = new Set<string>()
    for (const { parsed } of parsedConstraints) {
      if (!parsed || parsed.op !== '==') continue
      if (parsed.field === 'node.id') ids.add(parsed.value)
      if (parsed.field === 'node.hostname') {
        const match = swarmNodes.find((n) => n.hostname === parsed.value)
        if (match) ids.add(match.id)
      }
    }
    return ids
  }, [parsedConstraints, swarmNodes])

  const excludedNodeIds = useMemo(() => {
    const ids = new Set<string>()
    for (const { parsed } of parsedConstraints) {
      if (!parsed || parsed.op !== '!=') continue
      if (parsed.field === 'node.id') ids.add(parsed.value)
      if (parsed.field === 'node.hostname') {
        const match = swarmNodes.find((n) => n.hostname === parsed.value)
        if (match) ids.add(match.id)
      }
    }
    return ids
  }, [parsedConstraints, swarmNodes])

  const activeRoleFilter = useMemo(() => {
    const found = parsedConstraints.find((c) => c.parsed?.field === 'node.role' && c.parsed.op === '==')
    return found?.parsed?.value.toLowerCase() ?? 'any'
  }, [parsedConstraints])

  const clusterArches = useMemo(() => {
    const set = new Set<string>()
    for (const n of swarmNodes) {
      if (n.arch) set.add(n.arch)
    }
    return Array.from(set).sort()
  }, [swarmNodes])

  const activeArchFilter = useMemo(() => {
    const found = parsedConstraints.find((c) => c.parsed?.field === 'node.platform.arch' && c.parsed.op === '==')
    return found?.parsed?.value.toLowerCase() ?? 'any'
  }, [parsedConstraints])

  // Real-time node match simulation
  const activeReadyNodes = useMemo(
    () => swarmNodes.filter((n) => n.state === 'ready' && n.availability === 'active'),
    [swarmNodes],
  )
  const matchingActiveNodes = useMemo(
    () => activeReadyNodes.filter((n) => matchSwarmNodeConstraints(n, constraints)),
    [activeReadyNodes, constraints],
  )

  const hasNonManagerTarget = useMemo(
    () => matchingActiveNodes.some((n) => !n.is_self),
    [matchingActiveNodes],
  )

  const storageStatus = swarmCtx?.storage_status
  const needsStorageRecovery = Boolean(
    storageStatus && ['ambiguous', 'owner_unavailable', 'missing_service'].includes(storageStatus.status),
  )
  const canManageStoragePin = Boolean(
    isStateful &&
      swarmCtx?.control_available &&
      storageStatus &&
      storageStatus.status !== 'stateless' &&
      storageStatus.status !== 'not_deployed',
  )

  const [showRepinPanel, setShowRepinPanel] = useState(false)
  const [selectedStorageNodeId, setSelectedStorageNodeId] = useState('')
  const [allowUnverifiedStorage, setAllowUnverifiedStorage] = useState(false)
  const [confirmStorageMigration, setConfirmStorageMigration] = useState(false)
  const [pinningStorage, setPinningStorage] = useState(false)
  const [pinStorageError, setPinStorageError] = useState('')

  const storageOwnerNode = useMemo(
    () => (swarmCtx?.storage_node_id ? swarmNodes.find((n) => n.id === swarmCtx.storage_node_id) : undefined),
    [swarmCtx?.storage_node_id, swarmNodes],
  )

  const effectiveStorageTargetId = useMemo(() => {
    if (selectedStorageNodeId && activeReadyNodes.some((n) => n.id === selectedStorageNodeId)) {
      return selectedStorageNodeId
    }
    if (storageStatus?.storage_node_id && activeReadyNodes.some((n) => n.id === storageStatus.storage_node_id)) {
      return storageStatus.storage_node_id
    }
    for (const obs of storageStatus?.observed_node_ids ?? []) {
      if (activeReadyNodes.some((n) => n.id === obs)) return obs
    }
    return activeReadyNodes[0]?.id ?? ''
  }, [selectedStorageNodeId, storageStatus, activeReadyNodes])

  const requiresMigrationConfirm = Boolean(
    storageStatus?.status === 'missing_service' ||
      (storageStatus?.label_recorded &&
        storageStatus.storage_node_id &&
        effectiveStorageTargetId &&
        storageStatus.storage_node_id !== effectiveStorageTargetId),
  )

  const handleConfirmPinStorageNode = async () => {
    if (!effectiveStorageTargetId) {
      toast.error(lang === 'zh' ? '请先选择一个可用（Ready / Active）的 Swarm 节点' : 'Select an active/ready Swarm node first')
      return
    }
    if (requiresMigrationConfirm && !confirmStorageMigration) {
      toast.error(
        lang === 'zh'
          ? '切换已绑定节点或重置缺失服务前，请先勾选迁移/恢复确认项'
          : 'Please confirm data migration/restore before switching or resetting the storage node',
      )
      return
    }
    setPinningStorage(true)
    setPinStorageError('')
    try {
      const res = await api.pinServiceStorageNode(svc.id, {
        storage_node_id: effectiveStorageTargetId,
        allow_unverified: allowUnverifiedStorage,
        confirm_migration: confirmStorageMigration,
      })
      const targetNode = swarmNodes.find((n) => n.id === res.storage_node_id)
      const label = targetNode?.hostname || res.storage_node_id
      toast.success(
        res.service_missing
          ? lang === 'zh'
            ? `已重置服务存储归属到 ${label}，现在可以重新部署`
            : `Reset stateful placement to ${label}. You can redeploy now.`
          : res.verified
            ? lang === 'zh'
              ? `已校验存储并将数据卷绑定到节点 ${label}，现在可以重新部署`
              : `Verified storage and pinned volume ownership to ${label}. You can redeploy now.`
            : lang === 'zh'
              ? `已将数据卷绑定到节点 ${label}（跳过存在性校验），现在可以重新部署`
              : `Pinned volume ownership to ${label} (existence check skipped). You can redeploy now.`,
      )
      setShowRepinPanel(false)
      setAllowUnverifiedStorage(false)
      setConfirmStorageMigration(false)
      if (onStoragePinned) {
        await onStoragePinned(res.updated_constraints)
      } else {
        onRefreshSwarm()
      }
    } catch (err: any) {
      const msg = err?.message || (lang === 'zh' ? '绑定存储节点失败' : 'Failed to pin storage node')
      setPinStorageError(msg)
      toast.error(msg)
    } finally {
      setPinningStorage(false)
    }
  }

  const storageConflict = useMemo(() => {
    if (!isStateful || !swarmCtx?.deployed || !storageOwnerNode || constraints.length === 0) return false
    return !matchSwarmNodeConstraints(storageOwnerNode, constraints)
  }, [isStateful, swarmCtx?.deployed, storageOwnerNode, constraints])

  const updateConstraints = (updater: (prev: string[]) => string[]) => {
    setSwarmConfig((prev) => ({
      ...prev,
      constraints: dedupConstraints(updater(prev.constraints ?? [])),
    }))
  }

  const handlePinNode = (node: ServiceSwarmNodeSummary) => {
    const alreadyPinned = pinnedNodeIds.has(node.id)
    updateConstraints((prev) => {
      // Remove existing node.id == / node.hostname == pins, and remove any exclusion of this node
      const filtered = prev.filter((raw) => {
        const p = parseSwarmConstraint(raw)
        if (!p) return true
        if (p.op === '==' && (p.field === 'node.id' || p.field === 'node.hostname')) return false
        if (p.op === '!=' && p.field === 'node.id' && p.value === node.id) return false
        if (p.op === '!=' && p.field === 'node.hostname' && p.value === node.hostname) return false
        // Also clear conflicting node.role == filter if user explicitly pins a node of the other role
        if (!alreadyPinned && p.op === '==' && p.field === 'node.role' && p.value.toLowerCase() !== node.role.toLowerCase()) {
          return false
        }
        return true
      })
      if (alreadyPinned) return filtered
      return [`node.id == ${node.id}`, ...filtered]
    })
  }

  const handleToggleExcludeNode = (node: ServiceSwarmNodeSummary) => {
    const alreadyExcluded = excludedNodeIds.has(node.id)
    updateConstraints((prev) => {
      const filtered = prev.filter((raw) => {
        const p = parseSwarmConstraint(raw)
        if (!p) return true
        if (p.field === 'node.id' && p.value === node.id) return false
        if (p.field === 'node.hostname' && p.value === node.hostname) return false
        return true
      })
      if (alreadyExcluded) return filtered
      return [...filtered, `node.id != ${node.id}`]
    })
  }

  const handleClearNodePins = () => {
    updateConstraints((prev) =>
      prev.filter((raw) => {
        const p = parseSwarmConstraint(raw)
        if (!p) return true
        return !(p.op === '==' && (p.field === 'node.id' || p.field === 'node.hostname'))
      }),
    )
  }

  const handleRoleFilter = (role: 'any' | 'worker' | 'manager') => {
    updateConstraints((prev) => {
      const filtered = prev.filter((raw) => {
        const p = parseSwarmConstraint(raw)
        return !(p && p.field === 'node.role' && p.op === '==')
      })
      if (role === 'any') return filtered
      return [...filtered, `node.role == ${role}`]
    })
  }

  const handleArchFilter = (arch: string) => {
    updateConstraints((prev) => {
      const filtered = prev.filter((raw) => {
        const p = parseSwarmConstraint(raw)
        return !(p && p.field === 'node.platform.arch' && p.op === '==')
      })
      if (arch === 'any') return filtered
      return [...filtered, `node.platform.arch == ${arch}`]
    })
  }

  const handleQuickAddNodeLabel = (k: string, v: string) => {
    const expr = `node.labels.${k} == ${v}`
    updateConstraints((prev) => [...prev, expr])
    toast.success(lang === 'zh' ? `已添加标签约束：${expr}` : `Added constraint: ${expr}`)
  }

  const handleAddConstraint = (e: React.FormEvent) => {
    e.preventDefault()
    let field: string = fieldPreset
    if (fieldPreset === 'node.labels' || fieldPreset === 'engine.labels') {
      const k = labelKey.trim()
      if (!k || /\s/.test(k)) {
        toast.error(lang === 'zh' ? '请填写有效的标签键名（不含空格）' : 'Enter a valid label key without spaces')
        return
      }
      field = `${fieldPreset}.${k}`
    }
    const val = constraintValue.trim()
    if (!val) {
      toast.error(lang === 'zh' ? '请填写约束匹配值' : 'Enter a constraint value')
      return
    }
    if (field === 'node.role' && !['manager', 'worker'].includes(val.toLowerCase())) {
      toast.error(lang === 'zh' ? 'node.role 仅支持 manager 或 worker' : 'node.role must be manager or worker')
      return
    }
    const expr = `${field} ${operator} ${field === 'node.role' ? val.toLowerCase() : val}`
    updateConstraints((prev) => [...prev, expr])
    setConstraintValue('')
  }

  const handleAddSpread = (rawVal?: string) => {
    const raw = (rawVal ?? newSpread).trim()
    if (!raw) return
    const descriptor =
      raw.startsWith('node.labels.') || raw.startsWith('engine.labels.') ? raw : `node.labels.${raw}`
    if (/\s/.test(descriptor) || descriptor.endsWith('.')) {
      toast.error(lang === 'zh' ? '请输入合法的打散标签（如 node.labels.zone）' : 'Enter a valid spread descriptor (e.g. node.labels.zone)')
      return
    }
    setSwarmConfig((prev) => {
      const cur = prev.preferences ?? []
      if (cur.some((p) => p.spread === descriptor)) return prev
      return { ...prev, preferences: [...cur, { spread: descriptor }] }
    })
    if (!rawVal) setNewSpread('')
  }

  const handleMoveSpread = (idx: number, dir: -1 | 1) => {
    const nextIdx = idx + dir
    if (nextIdx < 0 || nextIdx >= preferences.length) return
    setSwarmConfig((prev) => {
      const list = [...(prev.preferences ?? [])]
      const [item] = list.splice(idx, 1)
      list.splice(nextIdx, 0, item)
      return { ...prev, preferences: list }
    })
  }

  const valueSuggestions = useMemo(() => {
    if (fieldPreset === 'node.role') return ['worker', 'manager']
    if (fieldPreset === 'node.platform.arch') return clusterArches.length > 0 ? clusterArches : ['amd64', 'arm64']
    if (fieldPreset === 'node.platform.os') return ['linux']
    if (fieldPreset === 'node.hostname') return swarmNodes.map((n) => n.hostname).filter(Boolean)
    if (fieldPreset === 'node.id') return swarmNodes.map((n) => n.id).filter(Boolean)
    if (fieldPreset === 'node.labels' && labelKey.trim()) {
      return clusterLabelValues[labelKey.trim()] ?? []
    }
    return []
  }, [fieldPreset, labelKey, clusterArches, swarmNodes, clusterLabelValues])

  const parsedReplicas = Math.max(0, Number(replicas) || 1)
  const maxPerNode = swarmConfig.max_replicas_per_node ?? 0
  const maxCapacityWarning =
    !isGlobal &&
    swarmNodes.length > 0 &&
    matchingActiveNodes.length > 0 &&
    maxPerNode > 0 &&
    matchingActiveNodes.length * maxPerNode < parsedReplicas

  if (svc.type === 'compose') {
    return (
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Server className="h-4 w-4 text-sky-400" />
            {lang === 'zh' ? 'Docker Compose 部署节点说明' : 'Docker Compose Placement Info'}
          </CardTitle>
          <CardDescription>
            {lang === 'zh'
              ? 'Compose Stack 通过单机 docker compose 在目标宿主机直接运行，不使用 Docker Swarm Service 调度器。'
              : 'Compose stacks run via docker compose on a single host rather than the Docker Swarm scheduler.'}
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-3 text-xs text-muted-foreground">
          <div className="rounded-lg border border-border/70 bg-secondary/25 p-3.5 leading-relaxed">
            {lang === 'zh'
              ? '如需将该 Compose 服务切换到另一台受管服务器，请在「基础与源码构建 → 目标服务器节点」中选择目标主机；若需要多节点 Swarm 副本调度、节点标签亲和或 Global 守护部署，请使用 Docker Swarm 应用服务类型。'
              : 'To move this Compose stack to another managed server, change the Target Node under General & Source. For multi-node Swarm scheduling, constraints, and Global mode, use a Docker Swarm application service.'}
          </div>
          {onJumpGeneral && (
            <Button type="button" size="sm" variant="outline" onClick={onJumpGeneral}>
              {lang === 'zh' ? '前往「基础与源码构建」切换服务器节点' : 'Go to General & Source'}
            </Button>
          )}
        </CardContent>
      </Card>
    )
  }

  return (
    <div className="space-y-4">
      {/* CARD 1: NODE PLACEMENT & AFFINITY */}
      <Card>
        <CardHeader className="flex flex-row flex-wrap items-start justify-between gap-2">
          <div>
            <CardTitle className="flex items-center gap-2">
              <MapPin className="h-4 w-4 text-sky-400" />
              {lang === 'zh' ? 'Swarm 节点调度与亲和性 (Placement)' : 'Swarm Node Placement & Affinity'}
            </CardTitle>
            <CardDescription>
              {lang === 'zh'
                ? '直接在集群节点列表中一键固定或排除目标节点，或通过节点角色、节点标签（node.labels.*）和副本打散策略精细控制调度。'
                : 'Pin or exclude specific Swarm cluster nodes in one click, or define role, label constraints, anti-affinity, and spread preferences.'}
            </CardDescription>
          </div>
          <div className="flex items-center gap-2">
            {swarmNodes.length > 0 && (
              <Badge variant="outline" className="font-mono text-[10px]">
                {lang === 'zh'
                  ? `集群 ${swarmNodes.length} 节点 · ${activeReadyNodes.length} 可用`
                  : `${swarmNodes.length} nodes · ${activeReadyNodes.length} active`}
              </Badge>
            )}
            <Button type="button" size="sm" variant="outline" className="h-7 text-xs" onClick={onRefreshSwarm} disabled={swarmLoading}>
              <RefreshCw className={`h-3 w-3 ${swarmLoading ? 'animate-spin' : ''}`} />
              {lang === 'zh' ? '刷新集群节点' : 'Refresh Nodes'}
            </Button>
          </div>
        </CardHeader>

        <CardContent className="space-y-4">
          {/* Stateful Pinning Safety Banner */}
          {isStateful && (
            <div
              className={`rounded-lg border p-3 text-xs space-y-2.5 ${
                storageConflict || needsStorageRecovery
                  ? 'border-rose-500/40 bg-rose-500/10 text-rose-200'
                  : 'border-amber-500/35 bg-amber-500/10 text-amber-200'
              }`}
            >
              <div className="flex items-start justify-between gap-2.5">
                <div className="flex items-start gap-2.5 min-w-0">
                  <ShieldAlert className="h-4 w-4 shrink-0 mt-0.5" />
                  <div className="space-y-1 min-w-0">
                    <div className="font-medium">
                      {needsStorageRecovery
                        ? storageStatus?.status === 'missing_service'
                          ? lang === 'zh'
                            ? '原有状态 Swarm 服务已不存在，需要确认存储归属后恢复'
                            : 'Previously Deployed Stateful Service Missing in Swarm'
                          : storageStatus?.status === 'owner_unavailable'
                            ? lang === 'zh'
                              ? '本地数据卷归属节点当前不可用'
                              : 'Local Volume Owner Node Unavailable'
                            : lang === 'zh'
                              ? '无法自动确定原始本地卷节点（部署将被拦截）'
                              : 'Cannot Automatically Determine Original Local Volume Node'
                        : swarmCtx?.deployed
                          ? lang === 'zh'
                            ? '有状态持久化服务节点锁定保护'
                            : 'Stateful Volume Pinning Protection'
                          : lang === 'zh'
                            ? '首次部署前可自由指定持久化卷落盘节点'
                            : 'Choose Initial Storage Node Before First Deploy'}
                    </div>
                    <div className="text-[11px] opacity-90 leading-relaxed">
                      {needsStorageRecovery ? (
                        storageStatus?.status === 'missing_service' ? (
                          lang === 'zh'
                            ? '控制面记录该有状态服务曾部署过，但当前 Swarm 中未找到对应服务。请先确认数据已备份或恢复到目标节点，然后在下方确认并绑定目标存储节点后重新部署。'
                            : 'This stateful service was previously deployed but is now missing from Swarm. Verify backups/restore and confirm the target storage node below before redeploying.'
                        ) : storageStatus?.status === 'owner_unavailable' ? (
                          lang === 'zh'
                            ? `当前绑定的存储节点（${storageOwnerNode?.hostname || storageStatus?.storage_node_id}）处于离线或不可调度状态。请先恢复该节点，或在完成数据迁移/恢复后在下方重新绑定到新的健康节点。`
                            : `Pinned storage owner (${storageOwnerNode?.hostname || storageStatus?.storage_node_id}) is not ready/active. Restore that node or migrate/restore backups and re-pin below.`
                        ) : (
                          lang === 'zh'
                            ? '该存量 Swarm 服务缺少 tinypass.storage_node 标签，且当前历史任务无法唯一指向单个节点（0 副本或曾在多个节点运行）。为防止数据丢失，直接部署会被拒绝；请核对数据实际所在节点并在下方手动确认绑定。'
                            : 'This legacy Swarm service lacks the tinypass.storage_node label and task history cannot uniquely identify a single owner node (0 tasks or multi-node history). Verify where the data lives and pin the storage node below before redeploying.'
                        )
                      ) : swarmCtx?.deployed ? (
                        storageConflict ? (
                          lang === 'zh'
                            ? `该服务的本地数据卷已绑定在节点 ${storageOwnerNode?.hostname || swarmCtx.storage_node_id}，当前调度约束与该节点冲突，直接部署将被拒绝以防止数据丢失。如需迁移节点，请先使用「备份与恢复」迁移数据。`
                            : `Local storage is pinned to ${storageOwnerNode?.hostname || swarmCtx.storage_node_id}, which conflicts with current constraints. Migrate/restore data first.`
                        ) : lang === 'zh' ? (
                          `该服务已挂载持久化卷${storageOwnerNode ? `（当前绑定节点：${storageOwnerNode.hostname}）` : swarmCtx.storage_node_id ? `（当前绑定节点：${swarmCtx.storage_node_id.slice(0, 12)}）` : ''}。为防止跨节点丢失本地卷数据，Swarm 会保持数据卷与原节点绑定；如需迁移至新节点请先备份/迁移数据再重新绑定。`
                        ) : (
                          `This service uses persistent local volumes${storageOwnerNode ? ` (pinned to ${storageOwnerNode.hostname})` : ''}. Migrate/restore backups before moving to another node.`
                        )
                      ) : lang === 'zh' ? (
                        '该服务尚未首次部署，您现在可以点击下方任意活跃 Swarm 节点作为首次落盘目标节点，首次部署成功后数据卷将自动绑定到该节点。'
                      ) : (
                        'Not deployed yet: pick any active Swarm node below to place the initial volume on that node.'
                      )}
                    </div>

                    {storageStatus && ((storageStatus.volumes?.length ?? 0) > 0 || (storageStatus.binds?.length ?? 0) > 0 || (storageStatus.observed_node_ids?.length ?? 0) > 0) && (
                      <div className="flex flex-wrap items-center gap-1.5 pt-1 text-[10px] font-mono">
                        {(storageStatus.volumes ?? []).map((vol) => (
                          <Badge key={`vol-${vol}`} variant="outline" className="text-[10px] font-mono border-current/30 text-current">
                            volume: {vol}
                          </Badge>
                        ))}
                        {(storageStatus.binds ?? []).map((bind) => (
                          <Badge key={`bind-${bind}`} variant="outline" className="text-[10px] font-mono border-current/30 text-current">
                            bind: {bind}
                          </Badge>
                        ))}
                        {(storageStatus.observed_node_ids ?? []).length > 0 && (
                          <span className="opacity-80">
                            {lang === 'zh' ? '历史节点: ' : 'Observed nodes: '}
                            {(storageStatus.observed_node_ids ?? [])
                              .map((nid) => swarmNodes.find((n) => n.id === nid)?.hostname || nid.slice(0, 12))
                              .join(', ')}
                          </span>
                        )}
                      </div>
                    )}
                  </div>
                </div>

                {canManageStoragePin && !needsStorageRecovery && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    className="h-7 shrink-0 text-[11px] border-current/30 bg-background/40"
                    onClick={() => {
                      setShowRepinPanel((v) => !v)
                      setPinStorageError('')
                    }}
                  >
                    <MapPin className="h-3 w-3" />
                    {showRepinPanel
                      ? lang === 'zh'
                        ? '收起'
                        : 'Close'
                      : lang === 'zh'
                        ? '迁移后重新绑定'
                        : 'Re-pin Storage'}
                  </Button>
                )}
              </div>

              {canManageStoragePin && (needsStorageRecovery || showRepinPanel) && (
                <div className="rounded-md border border-current/25 bg-background/60 p-3 space-y-2.5 text-foreground">
                  <div className="flex flex-wrap items-center gap-2">
                    <div className="flex-1 min-w-[200px]">
                      <Label className="text-[11px] text-muted-foreground mb-1 block">
                        {lang === 'zh' ? '选择数据卷归属的 Swarm 节点' : 'Target Swarm Storage Node'}
                      </Label>
                      <Select
                        value={effectiveStorageTargetId}
                        onValueChange={(v) => {
                          setSelectedStorageNodeId(v)
                          setPinStorageError('')
                        }}
                        disabled={pinningStorage || activeReadyNodes.length === 0}
                      >
                        <SelectTrigger className="h-8 text-xs font-mono">
                          <SelectValue placeholder={lang === 'zh' ? '选择活跃节点...' : 'Select active node...'} />
                        </SelectTrigger>
                        <SelectContent>
                          {activeReadyNodes.map((n) => (
                            <SelectItem key={n.id} value={n.id} className="text-xs font-mono">
                              {n.hostname || n.id.slice(0, 12)} ({n.role} · {n.id.slice(0, 12)})
                              {n.id === storageStatus?.storage_node_id
                                ? lang === 'zh'
                                  ? ' [当前绑定]'
                                  : ' [Current]'
                                : ''}
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    </div>
                    <div className="pt-5">
                      <Button
                        type="button"
                        size="sm"
                        className="h-8 text-xs"
                        disabled={
                          pinningStorage ||
                          !effectiveStorageTargetId ||
                          (requiresMigrationConfirm && !confirmStorageMigration)
                        }
                        onClick={handleConfirmPinStorageNode}
                      >
                        {pinningStorage ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <MapPin className="h-3.5 w-3.5" />}
                        {lang === 'zh' ? '确认并绑定存储节点' : 'Confirm & Pin Storage Node'}
                      </Button>
                    </div>
                  </div>

                  {storageStatus && storageStatus.replicas > 0 && storageStatus.storage_node_id !== effectiveStorageTargetId && (
                    <div className="text-[11px] text-amber-300">
                      {lang === 'zh'
                        ? '提示：服务当前处于运行状态，切换到其他节点前请先停止服务（副本数为 0）。'
                        : 'Note: Stop the service (0 replicas) before switching storage ownership to a different node.'}
                    </div>
                  )}

                  <div className="space-y-1.5 text-[11px] text-muted-foreground">
                    {requiresMigrationConfirm && (
                      <label className="flex items-start gap-2 cursor-pointer select-none text-foreground">
                        <input
                          type="checkbox"
                          className="mt-0.5 accent-sky-500"
                          checked={confirmStorageMigration}
                          onChange={(e) => setConfirmStorageMigration(e.target.checked)}
                        />
                        <span>
                          {storageStatus?.status === 'missing_service'
                            ? lang === 'zh'
                              ? '我已确认旧服务数据已备份或恢复到目标节点，允许重置存储绑定并在该节点重建服务'
                              : 'I confirm previous data is backed up/restored on the target node and allow recreating the service there'
                            : lang === 'zh'
                              ? '我已确认数据已迁移或恢复到所选新节点，允许修改 tinypass.storage_node 归属'
                              : 'I confirm data has been migrated/restored to the selected node and allow changing storage ownership'}
                        </span>
                      </label>
                    )}

                    {storageStatus?.service_exists && ((storageStatus.volumes?.length ?? 0) > 0 || (storageStatus.binds?.length ?? 0) > 0) && (
                      <label className="flex items-start gap-2 cursor-pointer select-none">
                        <input
                          type="checkbox"
                          className="mt-0.5 accent-sky-500"
                          checked={allowUnverifiedStorage}
                          onChange={(e) => setAllowUnverifiedStorage(e.target.checked)}
                        />
                        <span>
                          {lang === 'zh'
                            ? '跳过目标节点存储存在性校验（默认会先在目标节点核验原卷/目录是否存在；若打算全新初始化或在容器化 Agent 下绑定停机宿主机目录，可勾选此项）'
                            : 'Skip storage existence verification on target node (by default the target Agent verifies prior volumes/binds exist; check this only if initializing fresh or using stopped host binds under a containerized Agent)'}
                        </span>
                      </label>
                    )}
                  </div>

                  {pinStorageError && (
                    <div className="rounded border border-rose-500/40 bg-rose-500/10 px-2.5 py-1.5 text-[11px] text-rose-300 font-mono break-all">
                      {pinStorageError}
                    </div>
                  )}
                </div>
              )}
            </div>
          )}

          {/* Git Local Build Warning when scheduling to Worker */}
          {sourceType === 'git' && hasNonManagerTarget && (
            <div className="rounded-lg border border-sky-500/30 bg-sky-500/10 p-3 text-xs text-sky-200 flex items-start gap-2.5">
              <Info className="h-4 w-4 shrink-0 mt-0.5 text-sky-400" />
              <div className="text-[11px] leading-relaxed">
                {lang === 'zh'
                  ? '提示：当前部署来源为 Git 本地构建（镜像构建在 Swarm Manager 本地，不自动推送仓库）。如果调度到非 Manager 的 Worker 节点，请确保目标节点可拉取镜像或改用私有/公有镜像仓库部署。'
                  : 'Note: Git builds produce local images on the Manager node. Scheduling to remote Worker nodes requires pushing images to a shared registry.'}
              </div>
            </div>
          )}

          {/* Quick Role & Arch Filter Toolbar */}
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border/70 bg-secondary/20 px-3 py-2.5">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-[11px] font-medium text-muted-foreground mr-1">
                {lang === 'zh' ? '快捷角色筛选：' : 'Role filter:'}
              </span>
              {(
                [
                  { id: 'any', label: lang === 'zh' ? '不限角色' : 'Any role' },
                  { id: 'worker', label: lang === 'zh' ? '仅 Worker' : 'Workers only' },
                  { id: 'manager', label: lang === 'zh' ? '仅 Manager' : 'Managers only' },
                ] as const
              ).map((item) => (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => handleRoleFilter(item.id)}
                  className={`rounded-md border px-2 py-1 text-[11px] font-medium transition-colors cursor-pointer ${
                    activeRoleFilter === item.id
                      ? 'border-sky-500/50 bg-sky-500/15 text-sky-400'
                      : 'border-border bg-background/50 text-muted-foreground hover:text-foreground'
                  }`}
                >
                  {item.label}
                </button>
              ))}

              {clusterArches.length > 1 && (
                <>
                  <span className="mx-1 h-3.5 w-px bg-border" />
                  <span className="text-[11px] font-medium text-muted-foreground">
                    {lang === 'zh' ? '架构：' : 'Arch:'}
                  </span>
                  {(['any', ...clusterArches] as string[]).map((arch) => (
                    <button
                      key={arch}
                      type="button"
                      onClick={() => handleArchFilter(arch)}
                      className={`rounded-md border px-2 py-1 text-[11px] font-mono transition-colors cursor-pointer ${
                        activeArchFilter === arch
                          ? 'border-sky-500/50 bg-sky-500/15 text-sky-400'
                          : 'border-border bg-background/50 text-muted-foreground hover:text-foreground'
                      }`}
                    >
                      {arch === 'any' ? (lang === 'zh' ? '全部' : 'All') : arch}
                    </button>
                  ))}
                </>
              )}
            </div>

            {pinnedNodeIds.size > 0 && (
              <Button type="button" size="sm" variant="ghost" className="h-7 px-2 text-[11px] text-sky-400" onClick={handleClearNodePins}>
                <Sparkles className="h-3 w-3" />
                {lang === 'zh' ? '恢复集群自动调度' : 'Reset to Auto'}
              </Button>
            )}
          </div>

          {/* Interactive Swarm Member Node Grid */}
          {swarmLoading && swarmNodes.length === 0 ? (
            <div className="flex items-center justify-center gap-2 rounded-lg border border-dashed border-border py-8 text-xs text-muted-foreground">
              <Loader2 className="h-4 w-4 animate-spin" />
              {lang === 'zh' ? '正在获取 Docker Swarm 集群节点列表...' : 'Loading Swarm cluster nodes...'}
            </div>
          ) : swarmNodes.length === 0 ? (
            <div className="rounded-lg border border-dashed border-border p-4 text-xs text-muted-foreground space-y-1.5">
              <div className="font-medium text-foreground">
                {swarmCtx?.error
                  ? lang === 'zh'
                    ? `暂无法获取集群节点列表：${swarmCtx.error}`
                    : `Unable to load Swarm nodes: ${swarmCtx.error}`
                  : lang === 'zh'
                    ? '当前节点尚未加入多节点 Docker Swarm 集群，或暂未检测到成员节点。'
                    : 'No Swarm member nodes discovered on this target node.'}
              </div>
              <div className="text-[11px]">
                {lang === 'zh'
                  ? '您仍可在下方手动添加 Swarm 调度约束（例如 node.hostname == worker-02 或 node.labels.region == hk），或前往「服务器节点 → Swarm 集群」加入更多节点。'
                  : 'You can still add Swarm placement constraints manually below, or join more nodes under Nodes → Swarm Cluster.'}
              </div>
            </div>
          ) : (
            <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
              {swarmNodes.map((n) => {
                const isSchedulable = n.state === 'ready' && n.availability === 'active'
                const matches = matchSwarmNodeConstraints(n, constraints)
                const isPinned = pinnedNodeIds.has(n.id)
                const isExcluded = excludedNodeIds.has(n.id)
                const isStorageOwner = swarmCtx?.storage_node_id === n.id
                const labelEntries = Object.entries(n.labels ?? {})

                return (
                  <div
                    key={n.id}
                    className={`rounded-lg border p-3 transition-all space-y-2.5 ${
                      isPinned
                        ? 'border-sky-500/60 bg-sky-500/8 shadow-xs'
                        : isExcluded
                          ? 'border-rose-500/35 bg-rose-500/5 opacity-75'
                          : isSchedulable && matches
                            ? 'border-emerald-500/35 bg-emerald-500/5'
                            : 'border-border/70 bg-secondary/15 opacity-75'
                    }`}
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0 space-y-0.5">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="font-mono text-xs font-semibold truncate">{n.hostname || n.id.slice(0, 12)}</span>
                          {n.leader ? (
                            <Badge variant="warning" className="text-[9px] px-1.5 py-0 h-4">
                              <Crown className="h-2.5 w-2.5" /> Leader
                            </Badge>
                          ) : (
                            <Badge variant={n.role === 'manager' ? 'info' : 'secondary'} className="text-[9px] px-1.5 py-0 h-4 font-mono">
                              {n.role}
                            </Badge>
                          )}
                          {n.is_self && (
                            <Badge variant="outline" className="text-[9px] px-1.5 py-0 h-4">
                              {lang === 'zh' ? '当前管理点' : 'Manager'}
                            </Badge>
                          )}
                          {isStorageOwner && (
                            <Badge variant="warning" className="text-[9px] px-1.5 py-0 h-4">
                              {lang === 'zh' ? '数据卷所在' : 'Volume Owner'}
                            </Badge>
                          )}
                        </div>
                        <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 font-mono text-[10px] text-muted-foreground">
                          <span title={n.id}>ID: {n.id.slice(0, 12)}</span>
                          {n.addr && <span>· {n.addr}</span>}
                          {(n.os || n.arch) && <span>· {[n.os, n.arch].filter(Boolean).join('/')}</span>}
                          {(n.cpu_cores > 0 || n.mem_bytes > 0) && (
                            <span>
                              · {n.cpu_cores > 0 ? `${Math.round(n.cpu_cores)}C` : ''}
                              {n.cpu_cores > 0 && n.mem_bytes > 0 ? ' / ' : ''}
                              {n.mem_bytes > 0 ? formatBytes(n.mem_bytes) : ''}
                            </span>
                          )}
                        </div>
                      </div>

                      <div className="flex flex-col items-end gap-1 shrink-0">
                        {!isSchedulable ? (
                          <Badge variant="destructive" className="text-[10px]">
                            {n.state !== 'ready' ? n.state : n.availability}
                          </Badge>
                        ) : isPinned ? (
                          <Badge variant="info" className="text-[10px]">
                            <MapPin className="h-2.5 w-2.5" /> {lang === 'zh' ? '已指定' : 'Pinned'}
                          </Badge>
                        ) : isExcluded ? (
                          <Badge variant="destructive" className="text-[10px]">
                            <Ban className="h-2.5 w-2.5" /> {lang === 'zh' ? '已排除' : 'Excluded'}
                          </Badge>
                        ) : matches ? (
                          <Badge variant="success" className="text-[10px]">
                            <CheckCircle2 className="h-2.5 w-2.5" /> {lang === 'zh' ? '可调度' : 'Eligible'}
                          </Badge>
                        ) : (
                          <Badge variant="outline" className="text-[10px]">
                            {lang === 'zh' ? '不匹配' : 'Filtered'}
                          </Badge>
                        )}

                        {n.running_tasks > 0 && (
                          <span className="font-mono text-[10px] text-emerald-400">
                            {lang === 'zh' ? `当前运行 ${n.running_tasks} 副本` : `${n.running_tasks} running`}
                          </span>
                        )}
                      </div>
                    </div>

                    {/* Node Labels (click to quick-add constraint) */}
                    {labelEntries.length > 0 && (
                      <div className="flex flex-wrap items-center gap-1">
                        {labelEntries.map(([k, v]) => (
                          <button
                            key={k}
                            type="button"
                            onClick={() => handleQuickAddNodeLabel(k, v)}
                            title={lang === 'zh' ? `点击添加约束 node.labels.${k} == ${v}` : `Click to add node.labels.${k} == ${v}`}
                            className="inline-flex items-center gap-1 rounded border border-border/80 bg-background/60 px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground hover:border-sky-500/50 hover:text-sky-400 transition-colors cursor-pointer"
                          >
                            <Tag className="h-2.5 w-2.5" />
                            {k}={v}
                          </button>
                        ))}
                      </div>
                    )}

                    {/* Direct Node Pin / Exclude Actions */}
                    <div className="flex items-center gap-1.5 pt-1 border-t border-border/40">
                      <Button
                        type="button"
                        size="sm"
                        variant={isPinned ? 'default' : 'outline'}
                        className="h-7 flex-1 text-[11px]"
                        disabled={!isSchedulable && !isPinned}
                        onClick={() => handlePinNode(n)}
                      >
                        <MapPin className="h-3 w-3" />
                        {isPinned
                          ? lang === 'zh'
                            ? '取消固定此节点'
                            : 'Unpin Node'
                          : lang === 'zh'
                            ? '调度到此节点'
                            : 'Schedule Here'}
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        variant={isExcluded ? 'destructive' : 'ghost'}
                        className="h-7 px-2 text-[11px]"
                        onClick={() => handleToggleExcludeNode(n)}
                        title={lang === 'zh' ? '禁止调度到此节点 (node.id != ...)' : 'Exclude this node'}
                      >
                        <Ban className="h-3 w-3" />
                        {isExcluded ? (lang === 'zh' ? '已排除' : 'Excluded') : lang === 'zh' ? '排除' : 'Exclude'}
                      </Button>
                    </div>
                  </div>
                )
              })}
            </div>
          )}

          {/* Real-time Scheduling Match Simulator Banner */}
          {swarmNodes.length > 0 && (
            <div
              className={`rounded-lg border px-3 py-2.5 text-xs flex items-center justify-between gap-2 flex-wrap ${
                matchingActiveNodes.length === 0
                  ? 'border-rose-500/40 bg-rose-500/10 text-rose-300'
                  : maxCapacityWarning
                    ? 'border-amber-500/40 bg-amber-500/10 text-amber-300'
                    : 'border-emerald-500/30 bg-emerald-500/10 text-emerald-300'
              }`}
            >
              <div className="flex items-center gap-2 min-w-0">
                {matchingActiveNodes.length === 0 ? (
                  <AlertTriangle className="h-4 w-4 shrink-0" />
                ) : maxCapacityWarning ? (
                  <AlertTriangle className="h-4 w-4 shrink-0" />
                ) : (
                  <CheckCircle2 className="h-4 w-4 shrink-0" />
                )}
                <span className="truncate">
                  {matchingActiveNodes.length === 0
                    ? lang === 'zh'
                      ? '警告：当前约束未匹配到任何可用（Ready + Active）节点，部署将一直处于 Pending 状态！'
                      : 'Warning: 0 ready/active nodes match current constraints; tasks will stay Pending!'
                    : maxCapacityWarning
                      ? lang === 'zh'
                        ? `容量不足：匹配 ${matchingActiveNodes.length} 个可用节点 × 单节点上限 ${maxPerNode} = 最多运行 ${matchingActiveNodes.length * maxPerNode} 个副本（低于期望 ${parsedReplicas} 副本）。`
                        : `Capacity mismatch: ${matchingActiveNodes.length} node(s) × max ${maxPerNode}/node < ${parsedReplicas} desired replicas.`
                      : lang === 'zh'
                        ? `预计可调度至 ${matchingActiveNodes.length} / ${activeReadyNodes.length} 个可用节点：${matchingActiveNodes.map((n) => n.hostname || n.id.slice(0, 8)).join('、')}`
                        : `Eligible active nodes (${matchingActiveNodes.length}/${activeReadyNodes.length}): ${matchingActiveNodes.map((n) => n.hostname || n.id.slice(0, 8)).join(', ')}`}
                </span>
              </div>
              {isGlobal && matchingActiveNodes.length > 0 && (
                <Badge variant="info" className="font-mono text-[10px]">
                  {lang === 'zh' ? `Global 模式将运行 ${matchingActiveNodes.length} 个实例` : `Global: ${matchingActiveNodes.length} task(s)`}
                </Badge>
              )}
            </div>
          )}

          {/* Active Constraints Pills + Rule Builder */}
          <div className="space-y-3 pt-2 border-t border-border/60">
            <div className="flex items-center justify-between gap-2">
              <Label className="text-xs font-medium">
                {lang === 'zh' ? '调度约束规则 (Placement Constraints)' : 'Placement Constraints'}
              </Label>
              {constraints.length > 0 && (
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  className="h-6 px-2 text-[11px] text-rose-400"
                  onClick={() => updateConstraints(() => [])}
                >
                  <Trash2 className="h-3 w-3" /> {lang === 'zh' ? '清空约束' : 'Clear All'}
                </Button>
              )}
            </div>

            {constraints.length === 0 ? (
              <div className="rounded-lg border border-dashed border-border py-3 px-3 text-[11px] text-muted-foreground">
                {lang === 'zh'
                  ? '当前无硬性约束（Swarm 集群自动在所有活跃节点间调度）。可点击上方节点卡片或使用下方规则构建器添加约束。'
                  : 'No placement constraints configured (Swarm schedules across all active nodes automatically).'}
              </div>
            ) : (
              <div className="flex flex-wrap gap-1.5">
                {constraints.map((expr, idx) => {
                  const p = parseSwarmConstraint(expr)
                  const matchedNode =
                    p?.field === 'node.id' ? swarmNodes.find((n) => n.id === p.value) : undefined
                  return (
                    <span
                      key={`${expr}-${idx}`}
                      className="inline-flex items-center gap-1.5 rounded-md border border-border bg-secondary/50 px-2 py-1 font-mono text-[11px]"
                    >
                      <span className="text-foreground">{expr}</span>
                      {matchedNode && (
                        <span className="text-[10px] text-sky-400">({matchedNode.hostname})</span>
                      )}
                      <button
                        type="button"
                        onClick={() => updateConstraints((prev) => prev.filter((_, i) => i !== idx))}
                        className="text-muted-foreground hover:text-rose-400 cursor-pointer"
                        aria-label="Remove constraint"
                      >
                        <X className="h-3 w-3" />
                      </button>
                    </span>
                  )
                })}
              </div>
            )}

            {/* Add Constraint Form */}
            <form onSubmit={handleAddConstraint} className="rounded-lg border border-border/70 bg-background/40 p-3 space-y-2.5">
              <div className="text-[11px] font-medium text-muted-foreground">
                {lang === 'zh' ? '自定义添加调度约束（支持节点标签、主机名、角色、架构、引擎标签）' : 'Add Custom Placement Constraint'}
              </div>
              <div className="grid grid-cols-1 gap-2 sm:grid-cols-12 items-end">
                <div className="sm:col-span-3 space-y-1">
                  <Label className="text-[11px]">{lang === 'zh' ? '匹配字段' : 'Field'}</Label>
                  <Select
                    value={fieldPreset}
                    onValueChange={(v) => {
                      setFieldPreset(v as ConstraintFieldPreset)
                      setConstraintValue('')
                    }}
                  >
                    <SelectTrigger className="h-8 text-xs font-mono">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="node.labels">node.labels.&lt;key&gt;</SelectItem>
                      <SelectItem value="node.hostname">node.hostname</SelectItem>
                      <SelectItem value="node.id">node.id</SelectItem>
                      <SelectItem value="node.role">node.role</SelectItem>
                      <SelectItem value="node.platform.arch">node.platform.arch</SelectItem>
                      <SelectItem value="node.platform.os">node.platform.os</SelectItem>
                      <SelectItem value="engine.labels">engine.labels.&lt;key&gt;</SelectItem>
                    </SelectContent>
                  </Select>
                </div>

                {(fieldPreset === 'node.labels' || fieldPreset === 'engine.labels') && (
                  <div className="sm:col-span-3 space-y-1">
                    <Label className="text-[11px]">{lang === 'zh' ? '标签键 (Key)' : 'Label Key'}</Label>
                    <Input
                      className="h-8 font-mono text-xs"
                      placeholder="region / gpu / env"
                      value={labelKey}
                      onChange={(e) => setLabelKey(e.target.value)}
                      list="swarm-node-label-keys"
                    />
                    <datalist id="swarm-node-label-keys">
                      {clusterLabelKeys.map((k) => (
                        <option key={k} value={k} />
                      ))}
                    </datalist>
                  </div>
                )}

                <div className="sm:col-span-2 space-y-1">
                  <Label className="text-[11px]">{lang === 'zh' ? '操作符' : 'Op'}</Label>
                  <Select value={operator} onValueChange={(v) => setOperator(v as '==' | '!=')}>
                    <SelectTrigger className="h-8 text-xs font-mono">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="==">== ({lang === 'zh' ? '等于' : 'equals'})</SelectItem>
                      <SelectItem value="!=">!= ({lang === 'zh' ? '排除' : 'not eq'})</SelectItem>
                    </SelectContent>
                  </Select>
                </div>

                <div
                  className={`${
                    fieldPreset === 'node.labels' || fieldPreset === 'engine.labels'
                      ? 'sm:col-span-3'
                      : 'sm:col-span-6'
                  } space-y-1`}
                >
                  <Label className="text-[11px]">{lang === 'zh' ? '匹配值 (Value)' : 'Value'}</Label>
                  <Input
                    className="h-8 font-mono text-xs"
                    placeholder={
                      fieldPreset === 'node.role'
                        ? 'worker'
                        : fieldPreset === 'node.hostname'
                          ? 'worker-02'
                          : fieldPreset === 'node.platform.arch'
                            ? 'amd64'
                            : 'prod'
                    }
                    value={constraintValue}
                    onChange={(e) => setConstraintValue(e.target.value)}
                    list="swarm-constraint-value-suggestions"
                  />
                  <datalist id="swarm-constraint-value-suggestions">
                    {valueSuggestions.map((v) => (
                      <option key={v} value={v} />
                    ))}
                  </datalist>
                </div>

                <div className="sm:col-span-1 flex justify-end">
                  <Button type="submit" size="sm" variant="secondary" className="h-8 w-full sm:w-auto px-2.5">
                    <Plus className="h-3.5 w-3.5" />
                  </Button>
                </div>
              </div>

              {fieldPreset === 'node.labels' && clusterLabelKeys.length > 0 && (
                <div className="flex flex-wrap items-center gap-1 pt-0.5 text-[10px] text-muted-foreground">
                  <span>{lang === 'zh' ? '集群已有标签键：' : 'Cluster label keys:'}</span>
                  {clusterLabelKeys.map((k) => (
                    <button
                      key={k}
                      type="button"
                      onClick={() => {
                        setLabelKey(k)
                        const vals = clusterLabelValues[k] ?? []
                        if (vals.length === 1) setConstraintValue(vals[0])
                      }}
                      className="rounded bg-secondary px-1.5 py-0.5 font-mono text-sky-400 hover:bg-secondary/80 cursor-pointer"
                    >
                      {k}
                    </button>
                  ))}
                </div>
              )}
            </form>
          </div>

          {/* Anti-Affinity (Max Replicas Per Node) & Spread Preferences */}
          <div className="grid grid-cols-1 gap-4 pt-3 border-t border-border/60 sm:grid-cols-2">
            <div className="space-y-2.5 rounded-lg border border-border/60 bg-secondary/15 p-3.5">
              <div className="flex items-center justify-between gap-2">
                <Label className="text-xs font-medium">
                  {lang === 'zh' ? '单节点最大副本数 (Max Replicas / Node)' : 'Max Replicas Per Node'}
                </Label>
                {maxPerNode === 1 && !isGlobal && (
                  <Badge variant="info" className="text-[10px]">
                    {lang === 'zh' ? '反亲和已启用' : 'Anti-Affinity'}
                  </Badge>
                )}
              </div>
              <Input
                type="number"
                min={0}
                max={50}
                disabled={isGlobal}
                className="h-8 font-mono text-xs"
                value={String(maxPerNode)}
                onChange={(e) => {
                  const v = Math.max(0, Number(e.target.value) || 0)
                  setSwarmConfig((prev) => ({ ...prev, max_replicas_per_node: v }))
                }}
              />
              <div className="flex flex-wrap gap-1.5">
                {[
                  { val: 0, label: lang === 'zh' ? '不限 (0)' : 'Unlimited (0)' },
                  { val: 1, label: lang === 'zh' ? '每节点最多 1 个（高可用打散）' : 'Max 1/node (HA)' },
                  { val: 2, label: lang === 'zh' ? '每节点最多 2 个' : 'Max 2/node' },
                ].map((preset) => (
                  <button
                    key={preset.val}
                    type="button"
                    disabled={isGlobal}
                    onClick={() => setSwarmConfig((prev) => ({ ...prev, max_replicas_per_node: preset.val }))}
                    className={`rounded border px-2 py-0.5 text-[10px] transition-colors cursor-pointer disabled:opacity-40 ${
                      maxPerNode === preset.val
                        ? 'border-sky-500/50 bg-sky-500/15 text-sky-400'
                        : 'border-border bg-background/50 text-muted-foreground hover:text-foreground'
                    }`}
                  >
                    {preset.label}
                  </button>
                ))}
              </div>
              <p className="text-[11px] text-muted-foreground">
                {lang === 'zh'
                  ? '限制单个 Swarm 节点上最多运行的副本数量，设为 1 可强制多副本分散到不同主机（仅 Replicated 模式生效）。'
                  : 'Caps replicas per node. Set to 1 for strict host anti-affinity across nodes (Replicated mode).'}
              </p>
            </div>

            <div className="space-y-2.5 rounded-lg border border-border/60 bg-secondary/15 p-3.5">
              <Label className="text-xs font-medium">
                {lang === 'zh' ? '副本打散偏好 (Spread Preferences)' : 'Placement Spread Preferences'}
              </Label>

              {preferences.length > 0 && (
                <div className="space-y-1.5">
                  {preferences.map((pref, idx) => (
                    <div
                      key={`${pref.spread}-${idx}`}
                      className="flex items-center justify-between gap-2 rounded border border-border/70 bg-background/60 px-2.5 py-1 text-[11px] font-mono"
                    >
                      <span className="truncate">
                        <span className="text-muted-foreground mr-1.5">#{idx + 1}</span>
                        spread: <span className="text-sky-400">{pref.spread}</span>
                      </span>
                      <div className="flex items-center gap-0.5 shrink-0">
                        <Button
                          type="button"
                          size="icon"
                          variant="ghost"
                          className="h-6 w-6"
                          disabled={idx === 0}
                          onClick={() => handleMoveSpread(idx, -1)}
                        >
                          <ChevronUp className="h-3 w-3" />
                        </Button>
                        <Button
                          type="button"
                          size="icon"
                          variant="ghost"
                          className="h-6 w-6"
                          disabled={idx === preferences.length - 1}
                          onClick={() => handleMoveSpread(idx, 1)}
                        >
                          <ChevronDown className="h-3 w-3" />
                        </Button>
                        <Button
                          type="button"
                          size="icon"
                          variant="ghost"
                          className="h-6 w-6 text-rose-400"
                          onClick={() =>
                            setSwarmConfig((prev) => ({
                              ...prev,
                              preferences: (prev.preferences ?? []).filter((_, i) => i !== idx),
                            }))
                          }
                        >
                          <X className="h-3 w-3" />
                        </Button>
                      </div>
                    </div>
                  ))}
                </div>
              )}

              <div className="flex items-center gap-1.5">
                <Input
                  className="h-8 font-mono text-xs"
                  placeholder="node.labels.zone"
                  value={newSpread}
                  onChange={(e) => setNewSpread(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') {
                      e.preventDefault()
                      handleAddSpread()
                    }
                  }}
                />
                <Button type="button" size="sm" variant="secondary" className="h-8 px-2.5 shrink-0" onClick={() => handleAddSpread()}>
                  <Plus className="h-3.5 w-3.5" />
                </Button>
              </div>

              {clusterLabelKeys.length > 0 && (
                <div className="flex flex-wrap items-center gap-1 text-[10px] text-muted-foreground">
                  <span>{lang === 'zh' ? '按集群标签打散：' : 'Spread by cluster label:'}</span>
                  {clusterLabelKeys.map((k) => (
                    <button
                      key={k}
                      type="button"
                      onClick={() => handleAddSpread(`node.labels.${k}`)}
                      className="rounded bg-secondary px-1.5 py-0.5 font-mono text-sky-400 hover:bg-secondary/80 cursor-pointer"
                    >
                      + {k}
                    </button>
                  ))}
                </div>
              )}

              <p className="text-[11px] text-muted-foreground">
                {lang === 'zh'
                  ? '软策略：按优先级将副本尽量均匀分散到不同标签值（如不同可用区 zone / 机房 region）的节点上。'
                  : 'Soft scheduling preference distributing replicas evenly across distinct values of the specified label.'}
              </p>
            </div>
          </div>
        </CardContent>
      </Card>

      {/* CARD 2: SCHEDULING MODE & REPLICAS */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Layers className="h-4 w-4 text-violet-400" />
            {lang === 'zh' ? '调度模式与副本规模' : 'Scheduling Mode & Scale'}
          </CardTitle>
          <CardDescription>
            {lang === 'zh'
              ? '选择固定副本数模式（Replicated）或在每个匹配节点自动运行 1 个实例的全局守护模式（Global）。'
              : 'Choose Replicated mode for an explicit replica count, or Global mode to run one task on every matching node.'}
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <button
              type="button"
              onClick={() => setSwarmConfig((prev) => ({ ...prev, mode: 'replicated' }))}
              className={`rounded-lg border p-3.5 text-left transition-all cursor-pointer ${
                !isGlobal
                  ? 'border-sky-500/60 bg-sky-500/10'
                  : 'border-border bg-secondary/15 hover:bg-secondary/30'
              }`}
            >
              <div className="flex items-center justify-between">
                <span className="text-xs font-semibold">Replicated（{lang === 'zh' ? '副本模式' : 'Replicated'}）</span>
                {!isGlobal && <Badge variant="info" className="text-[10px]">{lang === 'zh' ? '当前' : 'Active'}</Badge>}
              </div>
              <p className="mt-1 text-[11px] text-muted-foreground">
                {lang === 'zh'
                  ? '指定确切的副本数量（0~50），由 Swarm 调度器结合约束与资源预留自动分布到节点。'
                  : 'Maintain an exact number of replicas (0–50) across matching Swarm nodes.'}
              </p>
            </button>

            <button
              type="button"
              disabled={isStateful}
              onClick={() => setSwarmConfig((prev) => ({ ...prev, mode: 'global', max_replicas_per_node: 0 }))}
              className={`rounded-lg border p-3.5 text-left transition-all cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed ${
                isGlobal
                  ? 'border-violet-500/60 bg-violet-500/10'
                  : 'border-border bg-secondary/15 hover:bg-secondary/30'
              }`}
            >
              <div className="flex items-center justify-between">
                <span className="text-xs font-semibold flex items-center gap-1.5">
                  <Globe2 className="h-3.5 w-3.5 text-violet-400" />
                  Global（{lang === 'zh' ? '全局模式' : 'Global'}）
                </span>
                {isGlobal && <Badge variant="info" className="text-[10px]">{lang === 'zh' ? '当前' : 'Active'}</Badge>}
              </div>
              <p className="mt-1 text-[11px] text-muted-foreground">
                {isStateful
                  ? lang === 'zh'
                    ? '有状态服务（含本地数据卷或数据库）仅支持单写 Replicated 模式。'
                    : 'Stateful services with local volumes or databases require Replicated mode.'
                  : lang === 'zh'
                    ? '在每个满足约束的活跃节点上自动运行 1 个实例，新节点加入集群时自动部署（适合网关/代理/采集器）。'
                    : 'Run exactly one task on every eligible active Swarm node automatically (ideal for proxies/agents).'}
              </p>
            </button>
          </div>

          {!isGlobal ? (
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-3.5 pt-1">
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '期望副本数量 (Replicas)' : 'Desired Replicas'}</Label>
                <Input
                  type="number"
                  min={0}
                  max={isStateful ? 1 : 50}
                  className="font-mono"
                  value={replicas}
                  onChange={(e) => setReplicas(e.target.value)}
                />
                {isStateful && (
                  <p className="text-[10px] text-muted-foreground">
                    {lang === 'zh' ? '有状态本地卷服务最多支持 1 个写副本' : 'Stateful volume services allow at most 1 writer replica'}
                  </p>
                )}
              </div>
            </div>
          ) : (
            <div className="rounded-lg border border-violet-500/30 bg-violet-500/10 px-3 py-2 text-[11px] text-violet-200">
              {lang === 'zh'
                ? '注意：在 Replicated 与 Global 模式之间切换时，Docker Swarm 不支持原地修改模式，部署时会自动无缝重建同名 Swarm Service。'
                : 'Note: Switching between Replicated and Global modes recreates the Swarm service automatically on deploy (Docker Swarm does not support in-place mode switches).'}
            </div>
          )}
        </CardContent>
      </Card>

      {/* CARD 3: RESOURCE QUOTAS & RESERVATIONS */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Cpu className="h-4 w-4 text-sky-400" />
            {lang === 'zh' ? '资源配额与调度预留 (Limits & Reservations)' : 'Resource Limits & Scheduling Reservations'}
          </CardTitle>
          <CardDescription>
            {lang === 'zh'
              ? 'Limit 控制容器运行时的硬性资源上限；Reservation 供 Swarm 调度器筛选剩余资源充足的节点。'
              : 'Limits cap runtime usage; Reservations guide the Swarm scheduler to nodes with sufficient free capacity.'}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div className="space-y-3 rounded-lg border border-border/60 bg-secondary/20 p-3.5">
              <div className="text-xs font-medium text-sky-400">CPU {lang === 'zh' ? '配额 (Cores)' : 'Quota (Cores)'}</div>
              <div className="grid grid-cols-2 gap-3">
                <div className="space-y-1">
                  <Label>{lang === 'zh' ? '上限 Limit (0=不限)' : 'CPU Limit'}</Label>
                  <Input type="number" min={0} step="0.1" className="font-mono" value={cpuLimit} onChange={(e) => setCpuLimit(e.target.value)} />
                </div>
                <div className="space-y-1">
                  <Label>{lang === 'zh' ? '预留 Reservation' : 'CPU Reservation'}</Label>
                  <Input type="number" min={0} step="0.1" className="font-mono" value={cpuRes} onChange={(e) => setCpuRes(e.target.value)} />
                </div>
              </div>
            </div>

            <div className="space-y-3 rounded-lg border border-border/60 bg-secondary/20 p-3.5">
              <div className="text-xs font-medium text-violet-400">{lang === 'zh' ? '内存配额 (MB)' : 'Memory Quota (MB)'}</div>
              <div className="grid grid-cols-2 gap-3">
                <div className="space-y-1">
                  <Label>{lang === 'zh' ? '上限 Limit (0=不限)' : 'Memory Limit'}</Label>
                  <Input type="number" min={0} className="font-mono" value={memLimit} onChange={(e) => setMemLimit(e.target.value)} />
                </div>
                <div className="space-y-1">
                  <Label>{lang === 'zh' ? '预留 Reservation' : 'Memory Reservation'}</Label>
                  <Input type="number" min={0} className="font-mono" value={memRes} onChange={(e) => setMemRes(e.target.value)} />
                </div>
              </div>
            </div>
          </div>
        </CardContent>
      </Card>

      {/* CARD 4: ROLLING UPDATE, ROLLBACK & RESTART POLICY */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <GitBranch className="h-4 w-4 text-emerald-400" />
            {lang === 'zh' ? '滚动更新、自动回滚与重启策略' : 'Rolling Update, Rollback & Restart Policy'}
          </CardTitle>
          <CardDescription>
            {lang === 'zh'
              ? '精细配置 Swarm 发布时的并发批次、间隔延迟、失败处理动作以及异常重启重试策略。'
              : 'Control Swarm rollout batching, delays, failure actions, rollback settings, and task restart limits.'}
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-5">
          {/* UpdateConfig */}
          <div className="space-y-3">
            <div className="text-xs font-medium text-emerald-400">
              {lang === 'zh' ? '滚动更新配置 (UpdateConfig)' : 'Rolling Update Config'}
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '更新顺序 (Order)' : 'Update Order'}</Label>
                <Select value={updateOrder} onValueChange={(v) => setUpdateOrder(v as 'start-first' | 'stop-first')}>
                  <SelectTrigger><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="start-first">start-first（{lang === 'zh' ? '先启新副本，零停机' : 'Start new first'}）</SelectItem>
                    <SelectItem value="stop-first">stop-first（{lang === 'zh' ? '先停旧副本，省资源' : 'Stop old first'}）</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '单批并发数 (Parallelism，0=全部)' : 'Parallelism (0=all)'}</Label>
                <Input
                  type="number"
                  min={0}
                  className="font-mono"
                  placeholder="1"
                  value={swarmConfig.update_parallelism ?? ''}
                  onChange={(e) => {
                    const raw = e.target.value.trim()
                    setSwarmConfig((prev) => ({
                      ...prev,
                      update_parallelism: raw === '' ? undefined : Math.max(0, Number(raw) || 0),
                    }))
                  }}
                />
              </div>
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '批次间隔 Delay (秒)' : 'Batch Delay (sec)'}</Label>
                <Input
                  type="number"
                  min={0}
                  className="font-mono"
                  placeholder="2"
                  value={swarmConfig.update_delay_sec ?? ''}
                  onChange={(e) => {
                    const raw = e.target.value.trim()
                    setSwarmConfig((prev) => ({
                      ...prev,
                      update_delay_sec: raw === '' ? undefined : Math.max(0, Number(raw) || 0),
                    }))
                  }}
                />
              </div>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '更新失败动作 (Failure Action)' : 'Failure Action'}</Label>
                <Select
                  value={swarmConfig.update_failure_action || 'rollback'}
                  onValueChange={(v) =>
                    setSwarmConfig((prev) => ({
                      ...prev,
                      update_failure_action: v === 'rollback' ? '' : (v as 'pause' | 'continue'),
                    }))
                  }
                >
                  <SelectTrigger><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="rollback">rollback（{lang === 'zh' ? '自动回滚，推荐' : 'Auto rollback'}）</SelectItem>
                    <SelectItem value="pause">pause（{lang === 'zh' ? '暂停更新等待排查' : 'Pause rollout'}）</SelectItem>
                    <SelectItem value="continue">continue（{lang === 'zh' ? '忽略继续更新' : 'Continue'}）</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '健康观察期 Monitor (秒，0=默认)' : 'Monitor Duration (sec)'}</Label>
                <Input
                  type="number"
                  min={0}
                  className="font-mono"
                  value={String(swarmConfig.update_monitor_sec ?? 0)}
                  onChange={(e) =>
                    setSwarmConfig((prev) => ({
                      ...prev,
                      update_monitor_sec: Math.max(0, Number(e.target.value) || 0),
                    }))
                  }
                />
              </div>
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '最大失败率 (0~1)' : 'Max Failure Ratio (0–1)'}</Label>
                <Input
                  type="number"
                  min={0}
                  max={1}
                  step="0.05"
                  className="font-mono"
                  value={String(swarmConfig.update_max_failure_ratio ?? 0)}
                  onChange={(e) => {
                    const v = Math.min(1, Math.max(0, Number(e.target.value) || 0))
                    setSwarmConfig((prev) => ({ ...prev, update_max_failure_ratio: v }))
                  }}
                />
              </div>
            </div>
          </div>

          {/* RollbackConfig (Collapsible) */}
          <div className="rounded-lg border border-border/60 bg-secondary/15">
            <button
              type="button"
              onClick={() => setShowRollback((v) => !v)}
              className="flex w-full items-center justify-between px-3.5 py-2.5 text-xs font-medium cursor-pointer"
            >
              <span className="flex items-center gap-2">
                <RotateCcw className="h-3.5 w-3.5 text-amber-400" />
                {lang === 'zh' ? '自动回滚策略配置 (RollbackConfig)' : 'Rollback Configuration'}
              </span>
              {showRollback ? <ChevronUp className="h-3.5 w-3.5 text-muted-foreground" /> : <ChevronDown className="h-3.5 w-3.5 text-muted-foreground" />}
            </button>
            {showRollback && (
              <div className="px-3.5 pb-3.5 pt-1 space-y-3 border-t border-border/50">
                <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '回滚顺序' : 'Rollback Order'}</Label>
                    <Select
                      value={swarmConfig.rollback_order || 'stop-first'}
                      onValueChange={(v) =>
                        setSwarmConfig((prev) => ({
                          ...prev,
                          rollback_order: v === 'stop-first' ? '' : (v as 'start-first'),
                        }))
                      }
                    >
                      <SelectTrigger><SelectValue /></SelectTrigger>
                      <SelectContent>
                        <SelectItem value="stop-first">stop-first（{lang === 'zh' ? '先停后启，默认' : 'Stop first'}）</SelectItem>
                        <SelectItem value="start-first">start-first（{lang === 'zh' ? '先启旧版，零停机' : 'Start first'}）</SelectItem>
                      </SelectContent>
                    </Select>
                  </div>
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '回滚并发数 (0=全部)' : 'Rollback Parallelism'}</Label>
                    <Input
                      type="number"
                      min={0}
                      className="font-mono"
                      placeholder="1"
                      value={swarmConfig.rollback_parallelism ?? ''}
                      onChange={(e) => {
                        const raw = e.target.value.trim()
                        setSwarmConfig((prev) => ({
                          ...prev,
                          rollback_parallelism: raw === '' ? undefined : Math.max(0, Number(raw) || 0),
                        }))
                      }}
                    />
                  </div>
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '回滚间隔 Delay (秒)' : 'Rollback Delay (sec)'}</Label>
                    <Input
                      type="number"
                      min={0}
                      className="font-mono"
                      placeholder="0"
                      value={swarmConfig.rollback_delay_sec ?? ''}
                      onChange={(e) => {
                        const raw = e.target.value.trim()
                        setSwarmConfig((prev) => ({
                          ...prev,
                          rollback_delay_sec: raw === '' ? undefined : Math.max(0, Number(raw) || 0),
                        }))
                      }}
                    />
                  </div>
                </div>
                <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '回滚失败动作' : 'Failure Action'}</Label>
                    <Select
                      value={swarmConfig.rollback_failure_action || 'pause'}
                      onValueChange={(v) =>
                        setSwarmConfig((prev) => ({
                          ...prev,
                          rollback_failure_action: v === 'pause' ? '' : (v as 'continue'),
                        }))
                      }
                    >
                      <SelectTrigger><SelectValue /></SelectTrigger>
                      <SelectContent>
                        <SelectItem value="pause">pause（{lang === 'zh' ? '暂停，默认' : 'Pause'}）</SelectItem>
                        <SelectItem value="continue">continue（{lang === 'zh' ? '继续' : 'Continue'}）</SelectItem>
                      </SelectContent>
                    </Select>
                  </div>
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '回滚观察期 (秒)' : 'Monitor (sec)'}</Label>
                    <Input
                      type="number"
                      min={0}
                      className="font-mono"
                      value={String(swarmConfig.rollback_monitor_sec ?? 0)}
                      onChange={(e) =>
                        setSwarmConfig((prev) => ({
                          ...prev,
                          rollback_monitor_sec: Math.max(0, Number(e.target.value) || 0),
                        }))
                      }
                    />
                  </div>
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '回滚最大失败率 (0~1)' : 'Max Failure Ratio'}</Label>
                    <Input
                      type="number"
                      min={0}
                      max={1}
                      step="0.05"
                      className="font-mono"
                      value={String(swarmConfig.rollback_max_failure_ratio ?? 0)}
                      onChange={(e) => {
                        const v = Math.min(1, Math.max(0, Number(e.target.value) || 0))
                        setSwarmConfig((prev) => ({ ...prev, rollback_max_failure_ratio: v }))
                      }}
                    />
                  </div>
                </div>
              </div>
            )}
          </div>

          {/* RestartPolicy */}
          <div className="space-y-3 pt-2 border-t border-border/60">
            <div className="text-xs font-medium text-sky-400">
              {lang === 'zh' ? 'Swarm 任务重启策略 (RestartPolicy)' : 'Task Restart Policy'}
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-4 gap-3">
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '重启条件' : 'Condition'}</Label>
                <Select value={restartPolicy} onValueChange={setRestartPolicy}>
                  <SelectTrigger><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="any">any（{lang === 'zh' ? '始终拉起' : 'Always'}）</SelectItem>
                    <SelectItem value="on-failure">on-failure（{lang === 'zh' ? '异常退出' : 'On failure'}）</SelectItem>
                    <SelectItem value="none">none（{lang === 'zh' ? '不重启' : 'None'}）</SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '重启延迟 (秒，0=默认)' : 'Delay (sec)'}</Label>
                <Input
                  type="number"
                  min={0}
                  className="font-mono"
                  value={String(swarmConfig.restart_delay_sec ?? 0)}
                  onChange={(e) =>
                    setSwarmConfig((prev) => ({
                      ...prev,
                      restart_delay_sec: Math.max(0, Number(e.target.value) || 0),
                    }))
                  }
                />
              </div>
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '最大重试次数 (0=不限)' : 'Max Attempts'}</Label>
                <Input
                  type="number"
                  min={0}
                  className="font-mono"
                  value={String(swarmConfig.restart_max_attempts ?? 0)}
                  onChange={(e) =>
                    setSwarmConfig((prev) => ({
                      ...prev,
                      restart_max_attempts: Math.max(0, Number(e.target.value) || 0),
                    }))
                  }
                />
              </div>
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '评估窗口 Window (秒)' : 'Window (sec)'}</Label>
                <Input
                  type="number"
                  min={0}
                  className="font-mono"
                  value={String(swarmConfig.restart_window_sec ?? 0)}
                  onChange={(e) =>
                    setSwarmConfig((prev) => ({
                      ...prev,
                      restart_window_sec: Math.max(0, Number(e.target.value) || 0),
                    }))
                  }
                />
              </div>
            </div>
          </div>
        </CardContent>
      </Card>

      {/* CARD 5: ADVANCED TASK RUNTIME & ENDPOINT DISCOVERY */}
      <Card>
        <button
          type="button"
          onClick={() => setShowAdvanced((v) => !v)}
          className="flex w-full items-center justify-between p-4 sm:p-5 text-left cursor-pointer"
        >
          <div className="space-y-0.5">
            <div className="flex items-center gap-2 text-sm font-semibold tracking-tight">
              <Sliders className="h-4 w-4 text-muted-foreground" />
              {lang === 'zh' ? '高级任务运行时与服务发现选项' : 'Advanced Task Runtime & Endpoint Discovery'}
            </div>
            <p className="text-xs text-muted-foreground">
              {lang === 'zh'
                ? '配置节点迁移/停机时的优雅停机宽限期、Swarm 服务发现模式（VIP / DNSRR）及容器主机名模板。'
                : 'Configure graceful stop timeout during rescheduling, VIP vs DNSRR discovery, and container hostname template.'}
            </p>
          </div>
          {showAdvanced ? <ChevronUp className="h-4 w-4 text-muted-foreground shrink-0" /> : <ChevronDown className="h-4 w-4 text-muted-foreground shrink-0" />}
        </button>

        {showAdvanced && (
          <CardContent className="pt-0 space-y-3.5 border-t border-border/50">
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-3.5 pt-3.5">
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '优雅停机宽限期 (秒，0=默认10s)' : 'Stop Grace Period (sec)'}</Label>
                <Input
                  type="number"
                  min={0}
                  className="font-mono"
                  value={String(swarmConfig.stop_grace_period_sec ?? 0)}
                  onChange={(e) =>
                    setSwarmConfig((prev) => ({
                      ...prev,
                      stop_grace_period_sec: Math.max(0, Number(e.target.value) || 0),
                    }))
                  }
                />
                <p className="text-[10px] text-muted-foreground">
                  {lang === 'zh' ? '重新调度或排空节点前等待容器响应 SIGTERM 的最长时间。' : 'Time Swarm waits after SIGTERM before SIGKILL.'}
                </p>
              </div>

              <div className="space-y-1.5">
                <Label className="flex items-center gap-1.5">
                  <Network className="h-3.5 w-3.5 text-sky-400" />
                  {lang === 'zh' ? '端点发现模式 (Endpoint Mode)' : 'Endpoint Mode'}
                </Label>
                <Select
                  value={swarmConfig.endpoint_mode || 'vip'}
                  onValueChange={(v) =>
                    setSwarmConfig((prev) => ({
                      ...prev,
                      endpoint_mode: v === 'vip' ? '' : (v as 'dnsrr'),
                    }))
                  }
                >
                  <SelectTrigger><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="vip">vip（{lang === 'zh' ? '虚拟 IP 负载均衡，默认' : 'Virtual IP, default'}）</SelectItem>
                    <SelectItem value="dnsrr" disabled={hasPorts}>
                      dnsrr（{lang === 'zh' ? 'DNS 轮询，仅无发布端口时可用' : 'DNS Round-Robin, no published ports'}）
                    </SelectItem>
                  </SelectContent>
                </Select>
                {hasPorts && (
                  <p className="text-[10px] text-amber-400">
                    {lang === 'zh' ? '已配置发布端口，Swarm 要求使用 vip 模式。' : 'Published ports require vip endpoint mode.'}
                  </p>
                )}
              </div>

              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '容器主机名模板 (Hostname，可选)' : 'Hostname Template (optional)'}</Label>
                <Input
                  className="font-mono text-xs"
                  placeholder="{{.Service.Name}}-{{.Task.Slot}}"
                  value={swarmConfig.hostname ?? ''}
                  onChange={(e) => setSwarmConfig((prev) => ({ ...prev, hostname: e.target.value }))}
                />
                <p className="text-[10px] text-muted-foreground">
                  {lang === 'zh' ? '支持 Docker Swarm 模板变量，如 {{.Node.Hostname}}、{{.Task.Slot}}。' : 'Supports Swarm Go templates like {{.Node.Hostname}}.'}
                </p>
              </div>
            </div>
          </CardContent>
        )}
      </Card>
    </div>
  )
}
