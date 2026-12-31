import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { toast } from 'sonner'
import {
  AlertTriangle,
  CheckCircle2,
  Copy,
  Edit3,
  Eye,
  EyeOff,
  FileCode2,
  FileKey2,
  GitCompare,
  Globe,
  History,
  KeyRound,
  Layers,
  Link2,
  Lock,
  Plus,
  RefreshCw,
  Rocket,
  RotateCcw,
  Search,
  Trash2,
  Unlock,
  Upload,
} from 'lucide-react'
import {
  api,
  type ConfigMapItem,
  type ConfigMapRevision,
  type Environment,
  type Project,
  type ServiceConfigRef,
} from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { formatDateTime } from '@/lib/utils'
import {
  Badge,
  Button,
  Card,
  CardContent,
  Input,
  Label,
  Switch,
  Textarea,
} from '@/components/ui/primitives'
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

const MAX_KEY_BYTES = 500 * 1024

interface DiffLine {
  type: 'same' | 'add' | 'del'
  text: string
}

function computeLineDiff(beforeText: string, afterText: string): DiffLine[] {
  const a = beforeText === '' ? [] : beforeText.split('\n')
  const b = afterText === '' ? [] : afterText.split('\n')
  const m = a.length
  const n = b.length

  // Guard against extremely large diffs; fallback to simple replace view
  if (m * n > 250000) {
    return [
      ...a.map((text): DiffLine => ({ type: 'del', text })),
      ...b.map((text): DiffLine => ({ type: 'add', text })),
    ]
  }

  const dp: number[][] = Array.from({ length: m + 1 }, () => new Array<number>(n + 1).fill(0))
  for (let i = m - 1; i >= 0; i--) {
    for (let j = n - 1; j >= 0; j--) {
      if (a[i] === b[j]) {
        dp[i][j] = dp[i + 1][j + 1] + 1
      } else {
        dp[i][j] = dp[i + 1][j] >= dp[i][j + 1] ? dp[i + 1][j] : dp[i][j + 1]
      }
    }
  }

  const out: DiffLine[] = []
  let i = 0
  let j = 0
  while (i < m && j < n) {
    if (a[i] === b[j]) {
      out.push({ type: 'same', text: a[i] })
      i++
      j++
    } else if (dp[i + 1][j] >= dp[i][j + 1]) {
      out.push({ type: 'del', text: a[i] })
      i++
    } else {
      out.push({ type: 'add', text: b[j] })
      j++
    }
  }
  while (i < m) {
    out.push({ type: 'del', text: a[i++] })
  }
  while (j < n) {
    out.push({ type: 'add', text: b[j++] })
  }
  return out
}

interface KeyValueRow {
  key: string
  value: string
}

interface ConfigMapsPanelProps {
  /** When set, scopes the panel to a specific project (used inside ProjectDetailPage). */
  projectId?: string
  projectName?: string
  environments?: Environment[]
  activeEnvId?: string
  /** Whether the current user is admin/owner (enables creating global ConfigMaps). */
  canManageGlobal?: boolean
}

export function ConfigMapsPanel({
  projectId,
  projectName,
  environments = [],
  activeEnvId,
  canManageGlobal = false,
}: ConfigMapsPanelProps) {
  const { lang } = useI18n()
  const isProjectMode = Boolean(projectId)

  const [items, setItems] = useState<ConfigMapItem[]>([])
  const [projects, setProjects] = useState<Project[]>([])
  const [projectEnvsMap, setProjectEnvsMap] = useState<Record<string, Environment[]>>({})
  const [loading, setLoading] = useState(true)

  // Filters
  const [search, setSearch] = useState('')
  const [scopeFilter, setScopeFilter] = useState<'all' | 'global' | 'project' | 'environment'>('all')
  const [kindFilter, setKindFilter] = useState<'all' | 'config' | 'secret'>('all')
  const [projectFilter, setProjectFilter] = useState<string>('all')

  // Create / Edit Dialog
  const [editorOpen, setEditorOpen] = useState(false)
  const [editingItem, setEditingItem] = useState<ConfigMapItem | null>(null)
  const [formName, setFormName] = useState('')
  const [formKind, setFormKind] = useState<'config' | 'secret'>('config')
  const [formScope, setFormScope] = useState<'global' | 'project' | 'environment'>('project')
  const [formProjectId, setFormProjectId] = useState('')
  const [formEnvId, setFormEnvId] = useState('')
  const [formDesc, setFormDesc] = useState('')
  const [formImmutable, setFormImmutable] = useState(false)
  const [formChangeNote, setFormChangeNote] = useState('')
  const [formRows, setFormRows] = useState<KeyValueRow[]>([{ key: '', value: '' }])
  const [editorRevealed, setEditorRevealed] = useState(false)
  const [editorLoadingReveal, setEditorLoadingReveal] = useState(false)
  const [saving, setSaving] = useState(false)
  const fileInputRef = useRef<HTMLInputElement | null>(null)

  // Revisions & Diff Dialog
  const [revOpen, setRevOpen] = useState(false)
  const [revTarget, setRevTarget] = useState<ConfigMapItem | null>(null)
  const [revisions, setRevisions] = useState<ConfigMapRevision[]>([])
  const [revLoading, setRevLoading] = useState(false)
  const [revReveal, setRevReveal] = useState(false)
  const [diffBaseVer, setDiffBaseVer] = useState<number>(0)
  const [diffHeadVer, setDiffHeadVer] = useState<number>(0)
  const [rollingBackVer, setRollingBackVer] = useState<number | null>(null)

  // References & Rollout Dialog
  const [refOpen, setRefOpen] = useState(false)
  const [refTarget, setRefTarget] = useState<ConfigMapItem | null>(null)
  const [refs, setRefs] = useState<ServiceConfigRef[]>([])
  const [refLoading, setRefLoading] = useState(false)
  const [selectedSvcIds, setSelectedSvcIds] = useState<Record<string, boolean>>({})
  const [rollingOut, setRollingOut] = useState(false)

  const loadData = useCallback(async () => {
    setLoading(true)
    try {
      if (isProjectMode && projectId) {
        const [projCMs, globalCMs] = await Promise.all([
          api.listConfigMaps({ project_id: projectId }),
          api.listConfigMaps({ scope: 'global' }),
        ])
        const merged = [...projCMs, ...globalCMs]
        setItems(merged)
      } else {
        const [allCMs, projList] = await Promise.all([
          api.listConfigMaps(),
          api.listProjects().catch(() => [] as Project[]),
        ])
        setItems(allCMs)
        setProjects(projList)
      }
    } catch (err: any) {
      toast.error(err?.message || (lang === 'zh' ? '加载配置中心失败' : 'Failed to load ConfigMaps'))
    } finally {
      setLoading(false)
    }
  }, [isProjectMode, projectId, lang])

  useEffect(() => {
    loadData()
  }, [loadData])

  const loadEnvsForProject = useCallback(async (pid: string) => {
    if (!pid) return
    if (projectId && pid === projectId && environments.length > 0) {
      setProjectEnvsMap((prev) => ({ ...prev, [pid]: environments }))
      return
    }
    try {
      const envs = await api.listEnvironments(pid)
      setProjectEnvsMap((prev) => ({ ...prev, [pid]: envs }))
    } catch {
      setProjectEnvsMap((prev) => ({ ...prev, [pid]: [] }))
    }
  }, [projectId, environments])

  useEffect(() => {
    if (formScope === 'environment' && formProjectId) {
      loadEnvsForProject(formProjectId)
    }
  }, [formScope, formProjectId, loadEnvsForProject])

  const availableFormEnvs = useMemo(() => {
    if (isProjectMode && projectId && formProjectId === projectId) {
      return environments
    }
    return projectEnvsMap[formProjectId] ?? []
  }, [isProjectMode, projectId, formProjectId, environments, projectEnvsMap])

  const filteredItems = useMemo(() => {
    const q = search.trim().toLowerCase()
    return items.filter((cm) => {
      if (isProjectMode && activeEnvId && activeEnvId !== '__all__') {
        if (cm.scope === 'environment' && cm.environment_id !== activeEnvId) {
          return false
        }
      }
      if (scopeFilter !== 'all' && cm.scope !== scopeFilter) return false
      if (kindFilter !== 'all' && cm.kind !== kindFilter) return false
      if (!isProjectMode && projectFilter !== 'all') {
        if (projectFilter === '__global__' && cm.scope !== 'global') return false
        if (projectFilter !== '__global__' && cm.project_id !== projectFilter) return false
      }
      if (!q) return true
      const hay = [
        cm.name,
        cm.description,
        cm.project_name || '',
        cm.environment_name || '',
        ...(cm.keys || []),
      ]
        .join(' ')
        .toLowerCase()
      return hay.includes(q)
    })
  }, [items, isProjectMode, activeEnvId, scopeFilter, kindFilter, projectFilter, search])

  const stats = useMemo(() => {
    let secretCount = 0
    let refTotal = 0
    let outdatedTotal = 0
    for (const cm of filteredItems) {
      if (cm.kind === 'secret') secretCount++
      refTotal += cm.ref_count || 0
      outdatedTotal += cm.outdated_count || 0
    }
    return { total: filteredItems.length, secretCount, refTotal, outdatedTotal }
  }, [filteredItems])

  const openCreate = () => {
    setEditingItem(null)
    setFormName('')
    setFormKind('config')
    if (isProjectMode && projectId) {
      const hasActiveEnv = activeEnvId && activeEnvId !== '__all__' && environments.some((e) => e.id === activeEnvId)
      setFormScope(hasActiveEnv ? 'environment' : 'project')
      setFormProjectId(projectId)
      setFormEnvId(hasActiveEnv ? activeEnvId! : environments[0]?.id || '')
    } else {
      setFormScope(canManageGlobal ? 'global' : 'project')
      setFormProjectId(projects[0]?.id || '')
      setFormEnvId('')
    }
    setFormDesc('')
    setFormImmutable(false)
    setFormChangeNote('')
    setFormRows([{ key: '', value: '' }])
    setEditorRevealed(true)
    setEditorOpen(true)
  }

  const openEdit = async (cm: ConfigMapItem) => {
    setEditingItem(cm)
    setFormName(cm.name)
    setFormKind(cm.kind)
    setFormScope(cm.scope)
    setFormProjectId(cm.project_id)
    setFormEnvId(cm.environment_id)
    setFormDesc(cm.description || '')
    setFormImmutable(cm.immutable)
    setFormChangeNote('')
    setEditorRevealed(cm.kind !== 'secret')
    const entries = Object.entries(cm.data || {})
    setFormRows(entries.length > 0 ? entries.map(([key, value]) => ({ key, value })) : [{ key: '', value: '' }])
    setEditorOpen(true)
  }

  const handleToggleEditorReveal = async () => {
    if (!editingItem || editingItem.kind !== 'secret') return
    if (editorRevealed) {
      setEditorRevealed(false)
      return
    }
    setEditorLoadingReveal(true)
    try {
      const full = await api.getConfigMap(editingItem.id, true)
      const entries = Object.entries(full.data || {})
      setFormRows(entries.length > 0 ? entries.map(([key, value]) => ({ key, value })) : [{ key: '', value: '' }])
      setEditorRevealed(true)
    } catch (err: any) {
      toast.error(err?.message || (lang === 'zh' ? '无法解密查看明文（需要编辑权限）' : 'Reveal requires write permission'))
    } finally {
      setEditorLoadingReveal(false)
    }
  }

  const handleUploadFileToKey = (e: React.ChangeEvent<HTMLInputElement>) => {
    const files = e.target.files
    if (!files || files.length === 0) return
    const list = Array.from(files)
    Promise.all(
      list.map(
        (file) =>
          new Promise<KeyValueRow | null>((resolve) => {
            if (file.size > MAX_KEY_BYTES) {
              toast.error(
                lang === 'zh'
                  ? `文件 ${file.name} 超过 Docker Swarm 500KB 单文件上限`
                  : `File ${file.name} exceeds 500KB Swarm Config limit`,
              )
              resolve(null)
              return
            }
            const reader = new FileReader()
            reader.onload = () => {
              resolve({ key: file.name, value: String(reader.result ?? '') })
            }
            reader.onerror = () => resolve(null)
            reader.readAsText(file)
          }),
      ),
    ).then((loaded) => {
      const valid = loaded.filter((x): x is KeyValueRow => x !== null)
      if (valid.length === 0) return
      setFormRows((prev) => {
        const cleaned = prev.filter((r) => r.key.trim() !== '' || r.value !== '')
        const map = new Map(cleaned.map((r) => [r.key, r.value]))
        for (const item of valid) {
          map.set(item.key, item.value)
        }
        return Array.from(map.entries()).map(([key, value]) => ({ key, value }))
      })
      toast.success(
        lang === 'zh' ? `已导入 ${valid.length} 个配置文件` : `Imported ${valid.length} file(s)`,
      )
    })
    e.target.value = ''
  }

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault()
    const data: Record<string, string> = {}
    for (const row of formRows) {
      const k = row.key.trim()
      if (!k) continue
      if (new Blob([row.value]).size > MAX_KEY_BYTES) {
        toast.error(
          lang === 'zh'
            ? `配置项 ${k} 超过 500KB 单文件上限`
            : `Key ${k} exceeds 500KB Swarm Config limit`,
        )
        return
      }
      data[k] = row.value
    }

    setSaving(true)
    try {
      if (editingItem) {
        const res = await api.updateConfigMap(editingItem.id, {
          name: formName.trim(),
          description: formDesc.trim(),
          data,
          immutable: formImmutable,
          change_note: formChangeNote.trim(),
        })
        const reloaded = res.auto_reloaded_services ?? []
        if (reloaded.length > 0) {
          toast.success(
            lang === 'zh'
              ? `已更新至 v${res.configmap.current_version}，并自动触发 ${reloaded.length} 个服务滚动更新：${reloaded.join(', ')}`
              : `Updated to v${res.configmap.current_version}; auto-reloaded: ${reloaded.join(', ')}`,
          )
        } else if (res.data_changed) {
          toast.success(
            lang === 'zh'
              ? `已保存为新版本 v${res.configmap.current_version}`
              : `Saved new revision v${res.configmap.current_version}`,
          )
        } else {
          toast.success(lang === 'zh' ? '元数据已更新' : 'Metadata updated')
        }
      } else {
        await api.createConfigMap({
          scope: formScope,
          project_id: formScope === 'global' ? '' : formProjectId,
          environment_id: formScope === 'environment' ? formEnvId : '',
          name: formName.trim(),
          kind: formKind,
          description: formDesc.trim(),
          data,
          immutable: formImmutable,
          change_note: formChangeNote.trim() || undefined,
        })
        toast.success(lang === 'zh' ? '配置项创建成功' : 'ConfigMap created')
      }
      setEditorOpen(false)
      await loadData()
    } catch (err: any) {
      toast.error(err?.message || (lang === 'zh' ? '保存失败' : 'Save failed'))
    } finally {
      setSaving(false)
    }
  }

  const handleDelete = async (cm: ConfigMapItem) => {
    if (
      !window.confirm(
        lang === 'zh'
          ? `确认删除配置项「${cm.name}」及其所有历史版本？`
          : `Delete "${cm.name}" and all its revision history?`,
      )
    ) {
      return
    }
    try {
      await api.deleteConfigMap(cm.id)
      toast.success(lang === 'zh' ? '已删除配置项' : 'ConfigMap deleted')
      await loadData()
    } catch (err: any) {
      toast.error(err?.message || (lang === 'zh' ? '删除失败' : 'Delete failed'))
    }
  }

  // ---- Revisions & Diff ----
  const loadRevisions = async (cm: ConfigMapItem, reveal: boolean) => {
    setRevLoading(true)
    try {
      const list = await api.listConfigMapRevisions(cm.id, reveal)
      setRevisions(list)
      if (list.length >= 2) {
        setDiffHeadVer(list[0].version)
        setDiffBaseVer(list[1].version)
      } else if (list.length === 1) {
        setDiffHeadVer(list[0].version)
        setDiffBaseVer(list[0].version)
      }
    } catch (err: any) {
      toast.error(err?.message || 'Load revisions failed')
    } finally {
      setRevLoading(false)
    }
  }

  const openRevisions = (cm: ConfigMapItem) => {
    setRevTarget(cm)
    setRevReveal(false)
    setRevisions([])
    setRevOpen(true)
    loadRevisions(cm, false)
  }

  const handleRollback = async (version: number) => {
    if (!revTarget) return
    if (
      !window.confirm(
        lang === 'zh'
          ? `确定将「${revTarget.name}」回滚至 v${version}？系统将生成新的递增版本并保留完整历史。`
          : `Rollback "${revTarget.name}" to v${version}? A new revision will be appended.`,
      )
    ) {
      return
    }
    setRollingBackVer(version)
    try {
      const res = await api.rollbackConfigMap(revTarget.id, version)
      const reloaded = res.auto_reloaded_services ?? []
      toast.success(
        reloaded.length > 0
          ? lang === 'zh'
            ? `已回滚至 v${version}（生成 v${res.configmap.current_version}），自动更新了 ${reloaded.length} 个服务`
            : `Rolled back to v${version} (now v${res.configmap.current_version}), auto-reloaded ${reloaded.length} service(s)`
          : lang === 'zh'
            ? `已回滚至 v${version}（当前最新为 v${res.configmap.current_version}）`
            : `Rolled back to v${version} (now v${res.configmap.current_version})`,
      )
      setRevTarget(res.configmap)
      await Promise.all([loadRevisions(res.configmap, revReveal), loadData()])
    } catch (err: any) {
      toast.error(err?.message || 'Rollback failed')
    } finally {
      setRollingBackVer(null)
    }
  }

  const diffKeys = useMemo(() => {
    const baseRev = revisions.find((r) => r.version === diffBaseVer)
    const headRev = revisions.find((r) => r.version === diffHeadVer)
    if (!baseRev || !headRev) return []
    const allKeys = Array.from(
      new Set([...Object.keys(baseRev.data || {}), ...Object.keys(headRev.data || {})]),
    ).sort()
    return allKeys.map((k) => {
      const hasBase = Object.prototype.hasOwnProperty.call(baseRev.data || {}, k)
      const hasHead = Object.prototype.hasOwnProperty.call(headRev.data || {}, k)
      const before = hasBase ? baseRev.data[k] : ''
      const after = hasHead ? headRev.data[k] : ''
      let status: 'added' | 'removed' | 'modified' | 'unchanged' = 'unchanged'
      if (!hasBase && hasHead) status = 'added'
      else if (hasBase && !hasHead) status = 'removed'
      else if (before !== after) status = 'modified'
      return {
        key: k,
        status,
        lines: status === 'unchanged' ? [] : computeLineDiff(before, after),
      }
    })
  }, [revisions, diffBaseVer, diffHeadVer])

  // ---- References & Batch Rollout ----
  const openReferences = async (cm: ConfigMapItem) => {
    setRefTarget(cm)
    setRefs([])
    setSelectedSvcIds({})
    setRefOpen(true)
    setRefLoading(true)
    try {
      const list = await api.listConfigMapReferences(cm.id)
      setRefs(list)
      const initialSel: Record<string, boolean> = {}
      for (const r of list) {
        if (r.service_id && r.needs_rollout) {
          initialSel[r.service_id] = true
        }
      }
      setSelectedSvcIds(initialSel)
    } catch (err: any) {
      toast.error(err?.message || 'Failed to load references')
    } finally {
      setRefLoading(false)
    }
  }

  const handleBatchRollout = async () => {
    if (!refTarget) return
    const ids = Object.entries(selectedSvcIds)
      .filter(([, checked]) => checked)
      .map(([sid]) => sid)
    if (ids.length === 0) {
      toast.error(lang === 'zh' ? '请至少勾选一个需要滚动更新的服务' : 'Select at least one service')
      return
    }
    setRollingOut(true)
    try {
      const res = await api.rolloutConfigMap(refTarget.id, { service_ids: ids })
      const okCount = res.triggered.filter((t) => !t.error).length
      const failCount = res.triggered.filter((t) => t.error).length
      if (failCount === 0) {
        toast.success(
          lang === 'zh'
            ? `已触发 ${okCount} 个服务的滚动更新部署`
            : `Triggered rolling rollout for ${okCount} service(s)`,
        )
      } else {
        toast.warning(
          lang === 'zh'
            ? `成功触发 ${okCount} 个，失败 ${failCount} 个`
            : `Triggered ${okCount}, failed ${failCount}`,
        )
      }
      setRefOpen(false)
      await loadData()
    } catch (err: any) {
      toast.error(err?.message || 'Rollout failed')
    } finally {
      setRollingOut(false)
    }
  }

  const copyExpr = (cm: ConfigMapItem, key: string) => {
    const prefix = cm.kind === 'secret' ? 'secret' : 'cm'
    const expr = `\${{${prefix}.${cm.name}.${key}}}`
    navigator.clipboard.writeText(expr)
    toast.success(lang === 'zh' ? `已复制引用表达式 ${expr}` : `Copied ${expr}`)
  }

  const scopeBadge = (cm: ConfigMapItem) => {
    if (cm.scope === 'global') {
      return (
        <Badge variant="info" className="text-[10px] gap-1">
          <Globe className="h-2.5 w-2.5" /> {lang === 'zh' ? '全局' : 'Global'}
        </Badge>
      )
    }
    if (cm.scope === 'environment') {
      return (
        <Badge variant="outline" className="text-[10px] border-emerald-500/40 text-emerald-400">
          {lang === 'zh' ? '环境' : 'Env'}:{' '}
          {isProjectMode
            ? cm.environment_name || cm.environment_id.slice(0, 6)
            : `${cm.project_name || ''} / ${cm.environment_name || ''}`}
        </Badge>
      )
    }
    return (
      <Badge variant="secondary" className="text-[10px]">
        {lang === 'zh' ? '项目' : 'Project'}
        {!isProjectMode && cm.project_name ? `: ${cm.project_name}` : ''}
      </Badge>
    )
  }

  return (
    <div className="space-y-4">
      {/* KPI strip */}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        <Card>
          <CardContent className="p-3.5">
            <div className="text-[11px] text-muted-foreground">{lang === 'zh' ? '配置项总数' : 'Total Bundles'}</div>
            <div className="mt-1 text-xl font-semibold font-mono">{stats.total}</div>
          </CardContent>
        </Card>
        <Card>
          <CardContent className="p-3.5">
            <div className="text-[11px] text-muted-foreground">{lang === 'zh' ? 'Secret 加密配置' : 'Encrypted Secrets'}</div>
            <div className="mt-1 text-xl font-semibold font-mono text-amber-400">{stats.secretCount}</div>
          </CardContent>
        </Card>
        <Card>
          <CardContent className="p-3.5">
            <div className="text-[11px] text-muted-foreground">{lang === 'zh' ? '活跃服务绑定' : 'Service Bindings'}</div>
            <div className="mt-1 text-xl font-semibold font-mono text-sky-400">{stats.refTotal}</div>
          </CardContent>
        </Card>
        <Card>
          <CardContent className="p-3.5">
            <div className="text-[11px] text-muted-foreground">{lang === 'zh' ? '待滚动更新服务' : 'Pending Rollouts'}</div>
            <div className={`mt-1 text-xl font-semibold font-mono ${stats.outdatedTotal > 0 ? 'text-amber-400' : 'text-emerald-400'}`}>
              {stats.outdatedTotal}
            </div>
          </CardContent>
        </Card>
      </div>

      {/* Filter & Actions toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-2.5">
        <div className="flex flex-wrap items-center gap-2 flex-1 min-w-[240px]">
          <div className="relative flex-1 min-w-[180px] max-w-xs">
            <Search className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-muted-foreground" />
            <Input
              className="h-8 pl-8 text-xs"
              placeholder={lang === 'zh' ? '搜索名称、Key 或描述...' : 'Search name, key, or description...'}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
          </div>

          <div className="flex items-center rounded-lg border border-border bg-secondary/40 p-0.5 text-[11px]">
            {(['all', 'global', 'project', 'environment'] as const).map((sc) => (
              <button
                key={sc}
                type="button"
                onClick={() => setScopeFilter(sc)}
                className={`rounded-md px-2.5 py-1 transition-colors cursor-pointer ${
                  scopeFilter === sc ? 'bg-background text-foreground font-medium shadow-xs' : 'text-muted-foreground hover:text-foreground'
                }`}
              >
                {sc === 'all'
                  ? lang === 'zh' ? '全部作用域' : 'All'
                  : sc === 'global'
                    ? lang === 'zh' ? '全局' : 'Global'
                    : sc === 'project'
                      ? lang === 'zh' ? '项目' : 'Project'
                      : lang === 'zh' ? '环境' : 'Env'}
              </button>
            ))}
          </div>

          <Select value={kindFilter} onValueChange={(v) => setKindFilter(v as any)}>
            <SelectTrigger className="h-8 w-[124px] text-xs"><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem value="all">{lang === 'zh' ? '全部类型' : 'All Kinds'}</SelectItem>
              <SelectItem value="config">ConfigMap</SelectItem>
              <SelectItem value="secret">Secret</SelectItem>
            </SelectContent>
          </Select>

          {!isProjectMode && projects.length > 0 && (
            <Select value={projectFilter} onValueChange={setProjectFilter}>
              <SelectTrigger className="h-8 w-[150px] text-xs"><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem value="all">{lang === 'zh' ? '全部项目' : 'All Projects'}</SelectItem>
                <SelectItem value="__global__">{lang === 'zh' ? '仅全局配置' : 'Global Only'}</SelectItem>
                {projects.map((p) => (
                  <SelectItem key={p.id} value={p.id}>{p.name}</SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}
        </div>

        <div className="flex items-center gap-2">
          <Button size="sm" variant="outline" className="h-8" onClick={loadData}>
            <RefreshCw className="h-3.5 w-3.5" />
          </Button>
          <Button size="sm" className="h-8" onClick={openCreate}>
            <Plus className="h-3.5 w-3.5" /> {lang === 'zh' ? '新建配置 / Secret' : 'New ConfigMap'}
          </Button>
        </div>
      </div>

      {/* ConfigMap List */}
      {loading ? (
        <div className="py-12 text-center text-xs font-mono text-muted-foreground">
          {lang === 'zh' ? '正在加载配置中心...' : 'Loading ConfigMaps...'}
        </div>
      ) : filteredItems.length === 0 ? (
        <Card className="border-dashed">
          <CardContent className="flex flex-col items-center justify-center py-14 text-center">
            <FileKey2 className="h-8 w-8 text-muted-foreground/45 mb-2.5" />
            <div className="text-sm font-medium">
              {lang === 'zh' ? '暂无配置项' : 'No ConfigMaps yet'}
            </div>
            <p className="mt-1 max-w-md text-xs text-muted-foreground">
              {lang === 'zh'
                ? '创建类似 Kubernetes ConfigMap / Secret 的集中配置包，通过 Docker Swarm 原生 Config/Secret 安全分发到集群任意节点，支持版本 Diff、一键回滚与批量滚动更新。'
                : 'Create reusable versioned ConfigMaps & Secrets distributed via native Docker Swarm Configs/Secrets.'}
            </p>
            <Button size="sm" className="mt-4" onClick={openCreate}>
              <Plus className="h-3.5 w-3.5" /> {lang === 'zh' ? '创建首个配置项' : 'Create ConfigMap'}
            </Button>
          </CardContent>
        </Card>
      ) : (
        <div className="space-y-2.5">
          {filteredItems.map((cm) => {
            const keys = cm.keys ?? Object.keys(cm.data || {})
            const canEditThis = cm.scope !== 'global' || canManageGlobal
            return (
              <Card key={cm.id} className="transition-colors hover:border-foreground/20">
                <CardContent className="p-4">
                  <div className="flex flex-wrap items-start justify-between gap-3">
                    <div className="min-w-0 flex-1 space-y-2">
                      <div className="flex flex-wrap items-center gap-2">
                        {cm.kind === 'secret' ? (
                          <KeyRound className="h-4 w-4 text-amber-400 shrink-0" />
                        ) : (
                          <FileCode2 className="h-4 w-4 text-sky-400 shrink-0" />
                        )}
                        <span className="font-mono text-sm font-semibold truncate">{cm.name}</span>
                        <Badge
                          variant={cm.kind === 'secret' ? 'warning' : 'info'}
                          className="text-[10px] font-mono uppercase"
                        >
                          {cm.kind === 'secret' ? 'Secret' : 'ConfigMap'}
                        </Badge>
                        {scopeBadge(cm)}
                        <Badge variant="outline" className="font-mono text-[10px]">
                          v{cm.current_version}
                        </Badge>
                        {cm.immutable && (
                          <Badge variant="secondary" className="text-[10px] gap-1">
                            <Lock className="h-2.5 w-2.5" /> {lang === 'zh' ? '不可变' : 'Immutable'}
                          </Badge>
                        )}
                        {(cm.outdated_count || 0) > 0 && (
                          <button
                            type="button"
                            onClick={() => openReferences(cm)}
                            className="inline-flex items-center gap-1 rounded-full bg-amber-500/15 border border-amber-500/40 px-2 py-0.5 text-[10px] font-medium text-amber-400 hover:bg-amber-500/25 cursor-pointer"
                          >
                            <AlertTriangle className="h-2.5 w-2.5" />
                            {lang === 'zh'
                              ? `${cm.outdated_count} 个服务待更新`
                              : `${cm.outdated_count} outdated`}
                          </button>
                        )}
                      </div>

                      {cm.description && (
                        <p className="text-xs text-muted-foreground">{cm.description}</p>
                      )}

                      <div className="flex flex-wrap items-center gap-1.5">
                        {keys.slice(0, 6).map((k) => (
                          <button
                            key={k}
                            type="button"
                            onClick={() => copyExpr(cm, k)}
                            title={
                              lang === 'zh'
                                ? `点击复制引用表达式 \${{${cm.kind === 'secret' ? 'secret' : 'cm'}.${cm.name}.${k}}}`
                                : `Click to copy expression`
                            }
                            className="inline-flex items-center gap-1 rounded-md border border-border/80 bg-secondary/40 px-2 py-0.5 font-mono text-[11px] text-foreground/85 hover:border-foreground/40 hover:bg-secondary cursor-pointer transition-colors"
                          >
                            <span>{k}</span>
                            <Copy className="h-2.5 w-2.5 opacity-55" />
                          </button>
                        ))}
                        {keys.length > 6 && (
                          <span className="text-[11px] font-mono text-muted-foreground">
                            +{keys.length - 6} keys
                          </span>
                        )}
                        {keys.length === 0 && (
                          <span className="text-[11px] text-muted-foreground/70">
                            {lang === 'zh' ? '（暂无配置键）' : '(no keys)'}
                          </span>
                        )}
                      </div>

                      <div className="flex flex-wrap items-center gap-3 text-[11px] text-muted-foreground">
                        <span className="inline-flex items-center gap-1">
                          <Link2 className="h-3 w-3" />
                          {lang === 'zh'
                            ? `${cm.ref_count || 0} 个服务引用`
                            : `${cm.ref_count || 0} service(s)`}
                        </span>
                        <span>•</span>
                        <span>
                          {lang === 'zh' ? '更新于' : 'Updated'} {formatDateTime(cm.updated_at)}
                        </span>
                        {cm.created_by && (
                          <>
                            <span>•</span>
                            <span className="font-mono">{cm.created_by}</span>
                          </>
                        )}
                      </div>
                    </div>

                    <div className="flex flex-wrap items-center gap-1.5">
                      <Button size="sm" variant="outline" className="h-7 px-2.5 text-xs" onClick={() => openRevisions(cm)}>
                        <History className="h-3.5 w-3.5" /> {lang === 'zh' ? '版本/Diff' : 'History'}
                      </Button>
                      <Button size="sm" variant="outline" className="h-7 px-2.5 text-xs" onClick={() => openReferences(cm)}>
                        <Rocket className="h-3.5 w-3.5" /> {lang === 'zh' ? '引用与更新' : 'Rollout'}
                      </Button>
                      {canEditThis && (
                        <>
                          <Button size="sm" variant="secondary" className="h-7 px-2.5 text-xs" onClick={() => openEdit(cm)}>
                            <Edit3 className="h-3.5 w-3.5" /> {lang === 'zh' ? '编辑' : 'Edit'}
                          </Button>
                          <Button
                            size="sm"
                            variant="ghost"
                            className="h-7 w-7 p-0 text-rose-400 hover:text-rose-300"
                            onClick={() => handleDelete(cm)}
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

      {/* Create / Edit Dialog */}
      <Dialog open={editorOpen} onOpenChange={setEditorOpen}>
        <DialogContent className="max-w-3xl max-h-[90vh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              {formKind === 'secret' ? (
                <KeyRound className="h-4 w-4 text-amber-400" />
              ) : (
                <FileCode2 className="h-4 w-4 text-sky-400" />
              )}
              {editingItem
                ? lang === 'zh'
                  ? `编辑配置项：${editingItem.name} (当前 v${editingItem.current_version})`
                  : `Edit ${editingItem.name} (v${editingItem.current_version})`
                : lang === 'zh'
                  ? '新建配置项 (ConfigMap / Secret)'
                  : 'Create ConfigMap / Secret'}
            </DialogTitle>
            <DialogDescription>
              {lang === 'zh'
                ? '所有内容均通过 AES-256-GCM 加密落盘。ConfigMap 映射为 Docker Swarm 原生 Config，Secret 映射为 Docker Swarm 原生 Secret（节点内存挂载，单 Key 上限 500KB）。'
                : 'Encrypted at rest with AES-256-GCM and distributed via native Docker Swarm Configs/Secrets (500KB per key).'}
            </DialogDescription>
          </DialogHeader>

          <form onSubmit={handleSave} className="space-y-4">
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '配置名称' : 'Name'}</Label>
                <Input
                  className="font-mono text-xs"
                  placeholder="app-nginx-conf 或 prod-api-secrets"
                  value={formName}
                  onChange={(e) => setFormName(e.target.value)}
                  required
                />
              </div>

              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '配置类型' : 'Kind'}</Label>
                <div className="grid grid-cols-2 gap-2">
                  {(['config', 'secret'] as const).map((k) => (
                    <button
                      key={k}
                      type="button"
                      disabled={Boolean(editingItem)}
                      onClick={() => setFormKind(k)}
                      className={`flex items-center justify-center gap-1.5 rounded-lg border py-1.5 text-xs font-medium transition-colors ${
                        formKind === k
                          ? k === 'secret'
                            ? 'border-amber-400 bg-amber-500/15 text-amber-400'
                            : 'border-sky-400 bg-sky-500/15 text-sky-400'
                          : 'border-border text-muted-foreground'
                      } ${editingItem ? 'opacity-60 cursor-not-allowed' : 'cursor-pointer'}`}
                    >
                      {k === 'secret' ? <KeyRound className="h-3.5 w-3.5" /> : <FileCode2 className="h-3.5 w-3.5" />}
                      {k === 'secret' ? 'Secret (加密)' : 'ConfigMap'}
                    </button>
                  ))}
                </div>
              </div>
            </div>

            {!editingItem && (
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? '作用域 (Scope)' : 'Scope'}</Label>
                  <Select
                    value={formScope}
                    onValueChange={(v) => {
                      const next = v as 'global' | 'project' | 'environment'
                      setFormScope(next)
                      if (next === 'environment' && formProjectId) {
                        loadEnvsForProject(formProjectId)
                      }
                    }}
                  >
                    <SelectTrigger className="h-8 text-xs"><SelectValue /></SelectTrigger>
                    <SelectContent>
                      {canManageGlobal && (
                        <SelectItem value="global">{lang === 'zh' ? '全局 (所有项目可见)' : 'Global'}</SelectItem>
                      )}
                      <SelectItem value="project">{lang === 'zh' ? '项目级 (项目内共享)' : 'Project'}</SelectItem>
                      <SelectItem value="environment">{lang === 'zh' ? '环境级 (仅该环境生效)' : 'Environment'}</SelectItem>
                    </SelectContent>
                  </Select>
                </div>

                {formScope !== 'global' && (
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '所属项目' : 'Project'}</Label>
                    {isProjectMode && projectId ? (
                      <Input className="h-8 text-xs" value={projectName || projectId} disabled />
                    ) : (
                      <Select
                        value={formProjectId}
                        onValueChange={(pid) => {
                          setFormProjectId(pid)
                          setFormEnvId('')
                          if (formScope === 'environment') loadEnvsForProject(pid)
                        }}
                      >
                        <SelectTrigger className="h-8 text-xs"><SelectValue placeholder={lang === 'zh' ? '选择项目' : 'Select project'} /></SelectTrigger>
                        <SelectContent>
                          {projects.map((p) => (
                            <SelectItem key={p.id} value={p.id}>{p.name}</SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    )}
                  </div>
                )}

                {formScope === 'environment' && (
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '所属环境' : 'Environment'}</Label>
                    <Select value={formEnvId} onValueChange={setFormEnvId}>
                      <SelectTrigger className="h-8 text-xs"><SelectValue placeholder={lang === 'zh' ? '选择环境' : 'Select env'} /></SelectTrigger>
                      <SelectContent>
                        {availableFormEnvs.map((env) => (
                          <SelectItem key={env.id} value={env.id}>{env.name}</SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                )}
              </div>
            )}

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '说明备注（可选）' : 'Description'}</Label>
                <Input
                  className="text-xs"
                  placeholder={lang === 'zh' ? '例如：网关 Nginx 路由与上游配置' : 'Optional description'}
                  value={formDesc}
                  onChange={(e) => setFormDesc(e.target.value)}
                />
              </div>
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '本次变更日志 (Change Note)' : 'Revision Change Note'}</Label>
                <Input
                  className="text-xs"
                  placeholder={lang === 'zh' ? '例如：调整 worker_connections 至 4096' : 'What changed in this revision?'}
                  value={formChangeNote}
                  onChange={(e) => setFormChangeNote(e.target.value)}
                />
              </div>
            </div>

            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border/70 bg-secondary/20 px-3 py-2">
              <div className="flex items-center gap-2">
                <Switch checked={formImmutable} onCheckedChange={setFormImmutable} />
                <div>
                  <div className="flex items-center gap-1.5 text-xs font-medium">
                    {formImmutable ? <Lock className="h-3 w-3 text-amber-400" /> : <Unlock className="h-3 w-3 text-muted-foreground" />}
                    {lang === 'zh' ? '不可变锁定 (Immutable)' : 'Immutable Lock'}
                  </div>
                  <div className="text-[11px] text-muted-foreground">
                    {lang === 'zh'
                      ? '开启后禁止直接修改配置内容或回滚，防止生产核心配置被误改。'
                      : 'Prevents accidental data edits or rollbacks until unlocked.'}
                  </div>
                </div>
              </div>

              <div className="flex items-center gap-2">
                {editingItem?.kind === 'secret' && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    className="h-7 text-xs"
                    disabled={editorLoadingReveal}
                    onClick={handleToggleEditorReveal}
                  >
                    {editorRevealed ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                    {editorRevealed
                      ? lang === 'zh' ? '隐藏明文' : 'Mask'
                      : lang === 'zh' ? '解密查看明文' : 'Reveal'}
                  </Button>
                )}
                <input
                  ref={fileInputRef}
                  type="file"
                  multiple
                  className="hidden"
                  onChange={handleUploadFileToKey}
                />
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="h-7 text-xs"
                  onClick={() => fileInputRef.current?.click()}
                >
                  <Upload className="h-3.5 w-3.5" /> {lang === 'zh' ? '导入本地文件' : 'Import File'}
                </Button>
              </div>
            </div>

            {/* Key-Value Entries Editor */}
            <div className="space-y-3">
              <div className="flex items-center justify-between">
                <Label className="text-xs font-semibold">
                  {lang === 'zh' ? `配置数据项 (${formRows.filter((r) => r.key.trim()).length} 项)` : 'Data Entries'}
                </Label>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="h-7 text-xs"
                  onClick={() => setFormRows((prev) => [...prev, { key: '', value: '' }])}
                >
                  <Plus className="h-3.5 w-3.5" /> {lang === 'zh' ? '添加配置项' : 'Add Entry'}
                </Button>
              </div>

              {editingItem?.kind === 'secret' && !editorRevealed && (
                <div className="rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-[11px] text-amber-300">
                  {lang === 'zh'
                    ? '当前 Secret 内容处于脱敏状态（••••••••）。未改动的脱敏项保存时会自动保留原密文；如需修改现有项或对照，可点击右上角「解密查看明文」。'
                    : 'Secret values are masked (••••••••). Unchanged masked values are preserved on save.'}
                </div>
              )}

              <div className="space-y-3">
                {formRows.map((row, idx) => (
                  <div key={idx} className="rounded-lg border border-border/80 bg-background/50 p-3 space-y-2">
                    <div className="flex items-center gap-2">
                      <Input
                        className="h-8 font-mono text-xs flex-1"
                        placeholder={lang === 'zh' ? 'Key / 文件名，如 nginx.conf、app.yaml 或 REDIS_HOST' : 'Key or filename (e.g. nginx.conf)'}
                        value={row.key}
                        onChange={(e) => {
                          const next = [...formRows]
                          next[idx] = { ...next[idx], key: e.target.value }
                          setFormRows(next)
                        }}
                      />
                      <span className="text-[10px] font-mono text-muted-foreground shrink-0">
                        {(new Blob([row.value]).size / 1024).toFixed(1)} KB
                      </span>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        className="h-8 w-8 text-rose-400"
                        onClick={() =>
                          setFormRows((prev) => (prev.length > 1 ? prev.filter((_, i) => i !== idx) : [{ key: '', value: '' }]))
                        }
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </Button>
                    </div>
                    <Textarea
                      className="font-mono text-xs min-h-[88px]"
                      placeholder={lang === 'zh' ? '配置值或多行配置文件内容...' : 'Value or multi-line file content...'}
                      value={row.value}
                      onChange={(e) => {
                        const next = [...formRows]
                        next[idx] = { ...next[idx], value: e.target.value }
                        setFormRows(next)
                      }}
                    />
                  </div>
                ))}
              </div>
            </div>

            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => setEditorOpen(false)}>
                {lang === 'zh' ? '取消' : 'Cancel'}
              </Button>
              <Button type="submit" disabled={saving}>
                {saving
                  ? lang === 'zh' ? '保存中...' : 'Saving...'
                  : editingItem
                    ? lang === 'zh' ? '保存变更' : 'Save Changes'
                    : lang === 'zh' ? '立即创建' : 'Create'}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Version History, Diff & Rollback Dialog */}
      <Dialog open={revOpen} onOpenChange={setRevOpen}>
        <DialogContent className="max-w-4xl max-h-[90vh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <GitCompare className="h-4 w-4 text-sky-400" />
              {lang === 'zh' ? `版本历史与变更对比 — ${revTarget?.name}` : `Revisions & Diff — ${revTarget?.name}`}
            </DialogTitle>
            <DialogDescription>
              {lang === 'zh'
                ? '每次修改配置内容均自动留存不可变版本快照，支持任意版本逐行 Diff 对比与一键回滚。'
                : 'Every data change creates an immutable revision snapshot with line-by-line Diff and rollback.'}
            </DialogDescription>
          </DialogHeader>

          {revLoading ? (
            <div className="py-10 text-center text-xs font-mono text-muted-foreground">
              {lang === 'zh' ? '正在加载历史版本...' : 'Loading revisions...'}
            </div>
          ) : (
            <div className="space-y-4">
              {/* Diff controls */}
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border bg-secondary/30 p-3">
                <div className="flex flex-wrap items-center gap-2 text-xs">
                  <span className="text-muted-foreground">{lang === 'zh' ? '基准版本' : 'Base'}:</span>
                  <Select value={String(diffBaseVer)} onValueChange={(v) => setDiffBaseVer(Number(v))}>
                    <SelectTrigger className="h-7 w-[110px] font-mono text-xs"><SelectValue /></SelectTrigger>
                    <SelectContent>
                      {revisions.map((r) => (
                        <SelectItem key={r.id} value={String(r.version)}>v{r.version}</SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                  <span className="text-muted-foreground">→</span>
                  <span className="text-muted-foreground">{lang === 'zh' ? '对比版本' : 'Compare'}:</span>
                  <Select value={String(diffHeadVer)} onValueChange={(v) => setDiffHeadVer(Number(v))}>
                    <SelectTrigger className="h-7 w-[110px] font-mono text-xs"><SelectValue /></SelectTrigger>
                    <SelectContent>
                      {revisions.map((r) => (
                        <SelectItem key={r.id} value={String(r.version)}>v{r.version}</SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>

                {revTarget?.kind === 'secret' && (
                  <Button
                    size="sm"
                    variant="outline"
                    className="h-7 text-xs"
                    onClick={() => {
                      const next = !revReveal
                      setRevReveal(next)
                      loadRevisions(revTarget, next)
                    }}
                  >
                    {revReveal ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                    {revReveal ? (lang === 'zh' ? '隐藏明文' : 'Mask') : lang === 'zh' ? '解密对比明文' : 'Reveal Diff'}
                  </Button>
                )}
              </div>

              {/* Diff Viewer */}
              <div className="space-y-2.5">
                {diffKeys.map((dk) => (
                  <div key={dk.key} className="rounded-lg border border-border overflow-hidden">
                    <div className="flex items-center justify-between bg-secondary/40 px-3 py-1.5 text-xs font-mono">
                      <span className="font-medium">{dk.key}</span>
                      <Badge
                        variant={
                          dk.status === 'added'
                            ? 'success'
                            : dk.status === 'removed'
                              ? 'destructive'
                              : dk.status === 'modified'
                                ? 'warning'
                                : 'secondary'
                        }
                        className="text-[10px]"
                      >
                        {dk.status === 'added'
                          ? lang === 'zh' ? '+ 新增' : 'Added'
                          : dk.status === 'removed'
                            ? lang === 'zh' ? '- 删除' : 'Removed'
                            : dk.status === 'modified'
                              ? lang === 'zh' ? '~ 已变更' : 'Modified'
                              : lang === 'zh' ? '无变化' : 'Unchanged'}
                      </Badge>
                    </div>
                    {dk.status !== 'unchanged' && (
                      <div className="max-h-[260px] overflow-auto bg-zinc-950/90 p-2 font-mono text-[11px] leading-5">
                        {dk.lines.map((line, i) => (
                          <div
                            key={i}
                            className={`whitespace-pre-wrap break-all px-2 ${
                              line.type === 'add'
                                ? 'bg-emerald-500/15 text-emerald-300'
                                : line.type === 'del'
                                  ? 'bg-rose-500/15 text-rose-300'
                                  : 'text-zinc-400'
                            }`}
                          >
                            <span className="inline-block w-4 select-none opacity-65">
                              {line.type === 'add' ? '+' : line.type === 'del' ? '-' : ' '}
                            </span>
                            {line.text}
                          </div>
                        ))}
                      </div>
                    )}
                  </div>
                ))}
              </div>

              {/* Revision Timeline */}
              <div className="space-y-2">
                <div className="text-xs font-semibold">{lang === 'zh' ? '版本记录时间线' : 'Revision Timeline'}</div>
                <div className="space-y-1.5">
                  {revisions.map((rev) => {
                    const isCurrent = rev.version === revTarget?.current_version
                    return (
                      <div
                        key={rev.id}
                        className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border/70 bg-secondary/20 px-3 py-2 text-xs"
                      >
                        <div className="flex flex-wrap items-center gap-2">
                          <Badge variant={isCurrent ? 'success' : 'outline'} className="font-mono text-[10px]">
                            v{rev.version}
                          </Badge>
                          {isCurrent && (
                            <span className="text-[10px] font-medium text-emerald-400">
                              {lang === 'zh' ? '当前版本' : 'Current'}
                            </span>
                          )}
                          <span className="text-foreground">{rev.change_note || '-'}</span>
                          <span className="text-[11px] text-muted-foreground font-mono">
                            ({Object.keys(rev.data || {}).length} keys)
                          </span>
                        </div>
                        <div className="flex items-center gap-2.5 text-[11px] text-muted-foreground">
                          <span className="font-mono">{rev.created_by}</span>
                          <span>{formatDateTime(rev.created_at)}</span>
                          {!isCurrent && (revTarget?.scope !== 'global' || canManageGlobal) && (
                            <Button
                              size="sm"
                              variant="outline"
                              className="h-6 px-2 text-[11px]"
                              disabled={rollingBackVer !== null || revTarget?.immutable}
                              onClick={() => handleRollback(rev.version)}
                            >
                              <RotateCcw className="h-3 w-3" />
                              {rollingBackVer === rev.version
                                ? lang === 'zh' ? '回滚中...' : 'Rolling back...'
                                : lang === 'zh' ? '回滚到此版本' : 'Rollback'}
                            </Button>
                          )}
                        </div>
                      </div>
                    )
                  })}
                </div>
              </div>
            </div>
          )}
        </DialogContent>
      </Dialog>

      {/* References & Batch Rollout Dialog */}
      <Dialog open={refOpen} onOpenChange={setRefOpen}>
        <DialogContent className="max-w-2xl max-h-[85vh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <Layers className="h-4 w-4 text-emerald-400" />
              {lang === 'zh'
                ? `引用服务与批量滚动更新 — ${refTarget?.name} (v${refTarget?.current_version})`
                : `References & Rollout — ${refTarget?.name} (v${refTarget?.current_version})`}
            </DialogTitle>
            <DialogDescription>
              {lang === 'zh'
                ? '查看所有绑定该配置项的服务及当前生效版本，可勾选漂移服务一键触发零停机滚动更新。'
                : 'Inspect services referencing this ConfigMap and trigger rolling updates for outdated services.'}
            </DialogDescription>
          </DialogHeader>

          {refLoading ? (
            <div className="py-10 text-center text-xs font-mono text-muted-foreground">
              {lang === 'zh' ? '正在查询引用服务...' : 'Loading references...'}
            </div>
          ) : refs.length === 0 ? (
            <div className="rounded-lg border border-dashed py-10 text-center text-xs text-muted-foreground">
              {lang === 'zh'
                ? '暂无服务引用此配置项。可在任意服务的「服务配置 → 配置中心」中挂载或注入。'
                : 'No services currently bind this ConfigMap.'}
            </div>
          ) : (
            <div className="space-y-3">
              <div className="space-y-2">
                {refs.map((r) => {
                  const sid = r.service_id || ''
                  const checked = Boolean(selectedSvcIds[sid])
                  return (
                    <div
                      key={r.id || `${sid}-${r.mount_path}`}
                      className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border/80 bg-secondary/20 px-3 py-2.5 text-xs"
                    >
                      <div className="flex items-start gap-2.5 min-w-0">
                        <input
                          type="checkbox"
                          className="mt-1 h-3.5 w-3.5 accent-emerald-500 cursor-pointer"
                          checked={checked}
                          onChange={(e) =>
                            setSelectedSvcIds((prev) => ({ ...prev, [sid]: e.target.checked }))
                          }
                        />
                        <div className="min-w-0 space-y-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <Link
                              to={`/services/${sid}`}
                              className="font-medium text-foreground hover:underline"
                              onClick={() => setRefOpen(false)}
                            >
                              {r.service_name || sid}
                            </Link>
                            <Badge variant="outline" className="text-[10px] font-mono">
                              {r.mount_type === 'env_from'
                                ? `envFrom${r.env_prefix ? ` (${r.env_prefix}*)` : ''}`
                                : r.sub_key
                                  ? `${r.sub_key} → ${r.mount_path}`
                                  : `dir → ${r.mount_path}`}
                            </Badge>
                            {r.auto_reload && (
                              <Badge variant="info" className="text-[10px]">
                                {lang === 'zh' ? '自动重载' : 'Auto-Reload'}
                              </Badge>
                            )}
                          </div>
                          <div className="text-[11px] font-mono text-muted-foreground">
                            {r.pinned_version > 0
                              ? lang === 'zh'
                                ? `锁定版本 v${r.pinned_version}（已生效 v${r.applied_version || 0}）`
                                : `Pinned v${r.pinned_version} (applied v${r.applied_version || 0})`
                              : lang === 'zh'
                                ? `已生效 v${r.applied_version || 0} / 最新 v${r.current_version || refTarget?.current_version}`
                                : `Applied v${r.applied_version || 0} / Latest v${r.current_version || refTarget?.current_version}`}
                          </div>
                        </div>
                      </div>

                      <div>
                        {r.needs_rollout ? (
                          <Badge variant="warning" className="text-[10px] gap-1">
                            <AlertTriangle className="h-2.5 w-2.5" />
                            {lang === 'zh' ? '待滚动更新' : 'Needs Rollout'}
                          </Badge>
                        ) : (
                          <Badge variant="success" className="text-[10px] gap-1">
                            <CheckCircle2 className="h-2.5 w-2.5" />
                            {lang === 'zh' ? '已同步最新' : 'Up to Date'}
                          </Badge>
                        )}
                      </div>
                    </div>
                  )
                })}
              </div>

              <DialogFooter>
                <Button variant="outline" onClick={() => setRefOpen(false)}>
                  {lang === 'zh' ? '关闭' : 'Close'}
                </Button>
                <Button disabled={rollingOut} onClick={handleBatchRollout}>
                  <Rocket className="h-3.5 w-3.5" />
                  {rollingOut
                    ? lang === 'zh' ? '正在下发滚动更新...' : 'Triggering...'
                    : lang === 'zh' ? '一键滚动更新所选服务' : 'Rollout Selected Services'}
                </Button>
              </DialogFooter>
            </div>
          )}
        </DialogContent>
      </Dialog>
    </div>
  )
}
