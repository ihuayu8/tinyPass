import React, { useEffect, useState } from 'react'
import { toast } from 'sonner'
import {
  CheckCircle2,
  Clock,
  HardDrive,
  Loader2,
  Play,
  Server,
  Sparkles,
  TriangleAlert,
  XCircle,
} from 'lucide-react'
import {
  api,
  type ClusterAutoPruneConfig,
  type ClusterAutoPruneStatus,
  type NodeItem,
} from '@/lib/api'
import { formatBytes, formatDateTime, formatRelativeTime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Label, Switch } from '@/components/ui/primitives'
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

interface ClusterAutoPruneDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  nodes: NodeItem[]
  onStatusChanged?: (status: ClusterAutoPruneStatus) => void
}

const DEFAULT_CONFIG: ClusterAutoPruneConfig = {
  enabled: false,
  interval_hours: 24,
  prune_containers: true,
  prune_images: true,
  include_unused_images: false,
  prune_build_cache: false,
  until_hours: 24,
  include_swarm_members: true,
  scope: 'all',
  node_ids: [],
}

export function ClusterAutoPruneDialog({
  open,
  onOpenChange,
  nodes,
  onStatusChanged,
}: ClusterAutoPruneDialogProps) {
  const { lang } = useI18n()
  const zh = lang === 'zh'

  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [runningNow, setRunningNow] = useState(false)
  const [status, setStatus] = useState<ClusterAutoPruneStatus | null>(null)
  const [cfg, setCfg] = useState<ClusterAutoPruneConfig>(DEFAULT_CONFIG)

  const load = async () => {
    setLoading(true)
    try {
      const res = await api.getClusterAutoPrune()
      setStatus(res)
      setCfg({
        ...DEFAULT_CONFIG,
        ...res.config,
        node_ids: res.config.node_ids ?? [],
      })
      onStatusChanged?.(res)
    } catch (err: any) {
      toast.error(err?.message || (zh ? '加载自动清理配置失败' : 'Failed to load auto-prune settings'))
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    if (open) {
      void load()
    }
  }, [open])

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!cfg.prune_containers && !cfg.prune_images && !cfg.prune_build_cache) {
      toast.error(zh ? '请至少选择一项要清理的资源类型' : 'Select at least one cleanup target')
      return
    }
    if (cfg.scope === 'selected' && (cfg.node_ids?.length ?? 0) === 0) {
      toast.error(zh ? '指定节点模式下请至少勾选一个集群节点' : 'Select at least one node')
      return
    }
    setSaving(true)
    try {
      const next = await api.updateClusterAutoPrune(cfg)
      setStatus(next)
      setCfg({ ...DEFAULT_CONFIG, ...next.config, node_ids: next.config.node_ids ?? [] })
      onStatusChanged?.(next)
      toast.success(zh ? '集群自动清理策略已保存' : 'Cluster auto-prune policy saved')
      onOpenChange(false)
    } catch (err: any) {
      toast.error(err?.message || (zh ? '保存失败' : 'Save failed'))
    } finally {
      setSaving(false)
    }
  }

  const handleRunNow = async () => {
    if (!cfg.prune_containers && !cfg.prune_images && !cfg.prune_build_cache) {
      toast.error(zh ? '请至少选择一项要清理的资源类型' : 'Select at least one cleanup target')
      return
    }
    setRunningNow(true)
    try {
      const res = await api.runClusterAutoPrune(cfg)
      setStatus(res.status)
      onStatusChanged?.(res.status)
      const r = res.result
      toast.success(
        zh
          ? `集群清理完成（${r.nodes_succeeded}/${r.nodes_total} 节点成功）：移除 ${r.containers_deleted} 容器、${r.images_deleted} 镜像，释放 ${formatBytes(r.space_reclaimed)}`
          : `Pruned ${r.nodes_succeeded}/${r.nodes_total} nodes: ${r.containers_deleted} containers, ${r.images_deleted} images, reclaimed ${formatBytes(r.space_reclaimed)}`,
      )
    } catch (err: any) {
      toast.error(err?.message || (zh ? '执行集群清理失败' : 'Cluster prune failed'))
    } finally {
      setRunningNow(false)
    }
  }

  const toggleNodeId = (id: string) => {
    setCfg((prev) => {
      const cur = new Set(prev.node_ids ?? [])
      if (cur.has(id)) cur.delete(id)
      else cur.add(id)
      return { ...prev, node_ids: Array.from(cur) }
    })
  }

  const lastRun = status?.last_run

  return (
    <Dialog open={open} onOpenChange={(next) => !(saving || runningNow) && onOpenChange(next)}>
      <DialogContent className="max-w-2xl max-h-[88vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <Sparkles className="h-4 w-4 text-sky-400" />
            {zh ? '集群自动清理无用容器与镜像配置' : 'Cluster Auto-Prune Policy'}
          </DialogTitle>
          <DialogDescription>
            {zh
              ? '定时自动清理各集群节点上的已停止无用容器、悬空/未使用镜像及构建缓存，防止长期运行导致宿主机磁盘耗尽。'
              : 'Automatically reclaim disk space across online cluster nodes by pruning stopped containers, unused images, and build cache.'}
          </DialogDescription>
        </DialogHeader>

        {loading && !status ? (
          <div className="flex items-center justify-center gap-2 py-10 text-xs text-muted-foreground">
            <Loader2 className="h-4 w-4 animate-spin" />
            {zh ? '正在加载清理策略...' : 'Loading policy...'}
          </div>
        ) : (
          <form onSubmit={handleSave} className="space-y-4">
            {/* Master Enable Card */}
            <div className="flex items-center justify-between gap-3 rounded-lg border border-border bg-secondary/35 px-3.5 py-3">
              <div className="space-y-0.5">
                <div className="flex flex-wrap items-center gap-2 text-xs font-semibold">
                  <span>{zh ? '启用集群定时自动清理' : 'Enable Scheduled Cluster Auto-Prune'}</span>
                  <Badge variant={cfg.enabled ? 'success' : 'secondary'} className="text-[10px]">
                    {cfg.enabled ? (zh ? '已启用' : 'Enabled') : zh ? '未启用' : 'Disabled'}
                  </Badge>
                </div>
                <p className="text-[11px] text-muted-foreground">
                  {cfg.enabled && status?.next_run_at
                    ? zh
                      ? `预计下次自动执行：${formatDateTime(status.next_run_at, lang)}`
                      : `Next scheduled run: ${formatDateTime(status.next_run_at, lang)}`
                    : zh
                      ? '开启后将按设定周期自动并发清理在线集群节点上的 Docker 冗余资源。'
                      : 'Runs periodically in the background across eligible online nodes.'}
                </p>
              </div>
              <Switch checked={cfg.enabled} onCheckedChange={(v) => setCfg((p) => ({ ...p, enabled: v }))} />
            </div>

            {/* Schedule & Retention Protection */}
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label className="text-xs">{zh ? '自动执行周期' : 'Schedule Interval'}</Label>
                <Select
                  value={String(cfg.interval_hours)}
                  onValueChange={(v) => setCfg((p) => ({ ...p, interval_hours: Number(v) || 24 }))}
                >
                  <SelectTrigger className="h-8 text-xs">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="6">{zh ? '每 6 小时' : 'Every 6 hours'}</SelectItem>
                    <SelectItem value="12">{zh ? '每 12 小时' : 'Every 12 hours'}</SelectItem>
                    <SelectItem value="24">{zh ? '每天一次 (24h)' : 'Daily (24h)'}</SelectItem>
                    <SelectItem value="72">{zh ? '每 3 天一次 (72h)' : 'Every 3 days (72h)'}</SelectItem>
                    <SelectItem value="168">{zh ? '每周一次 (7 天)' : 'Weekly (7d)'}</SelectItem>
                  </SelectContent>
                </Select>
              </div>

              <div className="space-y-1.5">
                <Label className="text-xs">{zh ? '保护时间窗口 (仅清理超过此时长的资源)' : 'Safety Age Window (until)'}</Label>
                <Select
                  value={String(cfg.until_hours)}
                  onValueChange={(v) => setCfg((p) => ({ ...p, until_hours: Number(v) }))}
                >
                  <SelectTrigger className="h-8 text-xs">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="0">{zh ? '不限制（立即清理所有符合项）' : 'No delay (prune immediately)'}</SelectItem>
                    <SelectItem value="6">{zh ? '超过 6 小时未使用' : 'Older than 6 hours'}</SelectItem>
                    <SelectItem value="24">{zh ? '超过 24 小时未使用（推荐）' : 'Older than 24 hours (Recommended)'}</SelectItem>
                    <SelectItem value="72">{zh ? '超过 3 天未使用' : 'Older than 3 days'}</SelectItem>
                    <SelectItem value="168">{zh ? '超过 7 天未使用' : 'Older than 7 days'}</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>

            {/* Cleanup Targets */}
            <div className="space-y-2 rounded-lg border border-border/70 p-3">
              <div className="text-xs font-medium">{zh ? '清理项目配置' : 'Cleanup Targets'}</div>
              <div className="divide-y divide-border/50">
                <div className="flex items-center justify-between gap-3 py-2">
                  <div>
                    <div className="text-xs font-medium">{zh ? '已停止的无用容器' : 'Stopped containers'}</div>
                    <div className="text-[11px] text-muted-foreground">
                      {zh ? '清理所有已退出/停止的残留容器，不影响运行中服务。' : 'Removes exited containers without touching running workloads.'}
                    </div>
                  </div>
                  <Switch
                    checked={cfg.prune_containers}
                    onCheckedChange={(v) => setCfg((p) => ({ ...p, prune_containers: v }))}
                  />
                </div>

                <div className="flex items-center justify-between gap-3 py-2">
                  <div>
                    <div className="text-xs font-medium">{zh ? '无用镜像（悬空镜像 Dangling）' : 'Unused images (Dangling)'}</div>
                    <div className="text-[11px] text-muted-foreground">
                      {zh ? '清理构建或更新后遗留的无标签悬空镜像层。' : 'Removes untagged dangling image layers left behind after builds.'}
                    </div>
                  </div>
                  <Switch
                    checked={cfg.prune_images}
                    onCheckedChange={(v) =>
                      setCfg((p) => ({ ...p, prune_images: v, include_unused_images: v ? p.include_unused_images : false }))
                    }
                  />
                </div>

                {cfg.prune_images && (
                  <div className="flex items-center justify-between gap-3 py-2 pl-3">
                    <div>
                      <div className="flex items-center gap-1.5 text-xs font-medium">
                        <span>{zh ? '深度清理：包含所有未被容器引用的镜像 (prune -a)' : 'Aggressive: include all unreferenced images (prune -a)'}</span>
                        <Badge variant="warning" className="text-[9px]">{zh ? '强力释放' : 'Aggressive'}</Badge>
                      </div>
                      <div className="text-[11px] text-muted-foreground">
                        {zh
                          ? '可最大化释放磁盘空间；若后续回滚旧版本镜像需重新从镜像仓库拉取。'
                          : 'Maximizes disk reclamation; rolling back to older image tags will require pulling them again.'}
                      </div>
                    </div>
                    <Switch
                      checked={cfg.include_unused_images}
                      onCheckedChange={(v) => setCfg((p) => ({ ...p, include_unused_images: v }))}
                    />
                  </div>
                )}

                <div className="flex items-center justify-between gap-3 py-2">
                  <div>
                    <div className="text-xs font-medium">{zh ? 'Docker 构建缓存 (Build Cache)' : 'Docker Build Cache'}</div>
                    <div className="text-[11px] text-muted-foreground">
                      {zh ? '清理 Git 构建产生的历史 BuildKit 缓存层。' : 'Reclaims disk space used by historical BuildKit cache layers.'}
                    </div>
                  </div>
                  <Switch
                    checked={cfg.prune_build_cache}
                    onCheckedChange={(v) => setCfg((p) => ({ ...p, prune_build_cache: v }))}
                  />
                </div>

                <div className="flex items-center justify-between gap-3 pt-2">
                  <div>
                    <div className="text-xs font-medium">{zh ? '同步清理 Swarm 集群成员节点' : 'Include Swarm worker member agents'}</div>
                    <div className="text-[11px] text-muted-foreground">
                      {zh ? '同时清理已接入集群下所有在线的 Swarm Worker 工作节点。' : 'Also prunes online Swarm member worker nodes in targeted clusters.'}
                    </div>
                  </div>
                  <Switch
                    checked={cfg.include_swarm_members}
                    onCheckedChange={(v) => setCfg((p) => ({ ...p, include_swarm_members: v }))}
                  />
                </div>
              </div>
            </div>

            {/* Scope */}
            <div className="space-y-2 rounded-lg border border-border/70 p-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-xs font-medium">{zh ? '生效节点范围' : 'Target Node Scope'}</span>
                <div className="inline-flex rounded-lg border border-border bg-secondary/50 p-0.5 text-[11px]">
                  <button
                    type="button"
                    onClick={() => setCfg((p) => ({ ...p, scope: 'all' }))}
                    className={`cursor-pointer rounded-md px-2.5 py-0.5 transition-colors ${
                      cfg.scope === 'all' ? 'bg-background font-medium text-foreground shadow-xs' : 'text-muted-foreground'
                    }`}
                  >
                    {zh ? '全部在线集群节点' : 'All Online Nodes'}
                  </button>
                  <button
                    type="button"
                    onClick={() => setCfg((p) => ({ ...p, scope: 'selected' }))}
                    className={`cursor-pointer rounded-md px-2.5 py-0.5 transition-colors ${
                      cfg.scope === 'selected' ? 'bg-background font-medium text-foreground shadow-xs' : 'text-muted-foreground'
                    }`}
                  >
                    {zh ? '指定节点' : 'Selected Nodes'}
                  </button>
                </div>
              </div>

              {cfg.scope === 'selected' && (
                <div className="grid grid-cols-1 gap-1.5 pt-1 sm:grid-cols-2">
                  {nodes.map((n) => {
                    const checked = (cfg.node_ids ?? []).includes(n.id)
                    return (
                      <label
                        key={n.id}
                        className={`flex cursor-pointer items-center justify-between gap-2 rounded-md border px-2.5 py-1.5 text-xs transition-colors ${
                          checked ? 'border-sky-500/50 bg-sky-500/10' : 'border-border/60 bg-secondary/20 hover:bg-secondary/40'
                        }`}
                      >
                        <div className="flex min-w-0 items-center gap-2">
                          <input
                            type="checkbox"
                            checked={checked}
                            onChange={() => toggleNodeId(n.id)}
                          />
                          <Server className="h-3 w-3 shrink-0 text-muted-foreground" />
                          <span className="truncate font-medium">{n.name}</span>
                        </div>
                        <Badge variant={n.status === 'online' ? 'success' : 'secondary'} className="text-[9px]">
                          {n.status === 'online' ? (zh ? '在线' : 'Online') : zh ? '离线' : 'Offline'}
                        </Badge>
                      </label>
                    )
                  })}
                </div>
              )}
            </div>

            {/* Last Execution Summary */}
            {lastRun && (
              <div className="space-y-2 rounded-lg border border-border/70 bg-secondary/20 p-3 text-xs">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-1.5 font-medium">
                    <Clock className="h-3.5 w-3.5 text-sky-400" />
                    <span>{zh ? '最近一次清理结果' : 'Last Cleanup Run'}</span>
                    <Badge variant="outline" className="text-[9px]">
                      {lastRun.trigger === 'scheduled' ? (zh ? '定时触发' : 'Scheduled') : zh ? '手动触发' : 'Manual'}
                    </Badge>
                  </div>
                  <span className="font-mono text-[11px] text-muted-foreground" title={formatDateTime(lastRun.finished_at, lang)}>
                    {formatRelativeTime(lastRun.finished_at || lastRun.started_at, lang)}
                  </span>
                </div>
                <div className="flex flex-wrap items-center gap-3 font-mono text-[11px]">
                  <span className="inline-flex items-center gap-1 text-emerald-500">
                    <CheckCircle2 className="h-3 w-3" /> {lastRun.nodes_succeeded}/{lastRun.nodes_total} {zh ? '节点成功' : 'nodes ok'}
                  </span>
                  <span>{zh ? '移除容器' : 'Containers'}: {lastRun.containers_deleted}</span>
                  <span>{zh ? '移除镜像' : 'Images'}: {lastRun.images_deleted}</span>
                  <span className="inline-flex items-center gap-1 font-semibold text-sky-400">
                    <HardDrive className="h-3 w-3" /> {zh ? '释放空间' : 'Reclaimed'}: {formatBytes(lastRun.space_reclaimed)}
                  </span>
                </div>
                {lastRun.nodes && lastRun.nodes.length > 0 && (
                  <details className="pt-1">
                    <summary className="cursor-pointer text-[11px] text-muted-foreground hover:text-foreground">
                      {zh ? `查看各节点清理明细 (${lastRun.nodes.length})` : `Node breakdown (${lastRun.nodes.length})`}
                    </summary>
                    <div className="mt-2 space-y-1">
                      {lastRun.nodes.map((nr) => (
                        <div
                          key={nr.node_id}
                          className="flex flex-wrap items-center justify-between gap-2 rounded border border-border/60 bg-background/60 px-2.5 py-1 font-mono text-[10px]"
                        >
                          <span className="font-medium">{nr.node_name}</span>
                          {nr.error ? (
                            <span className="inline-flex items-center gap-1 text-rose-400">
                              <XCircle className="h-3 w-3" /> {nr.error}
                            </span>
                          ) : (
                            <span className="text-muted-foreground">
                              {nr.containers_deleted} ctn · {nr.images_deleted} img · {formatBytes(nr.space_reclaimed)}
                            </span>
                          )}
                        </div>
                      ))}
                    </div>
                  </details>
                )}
              </div>
            )}

            {cfg.include_unused_images && (
              <div className="flex items-start gap-2 rounded-lg border border-amber-500/30 bg-amber-500/5 px-3 py-2 text-[11px] text-amber-600 dark:text-amber-300">
                <TriangleAlert className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                <span>
                  {zh
                    ? '已开启深度清理所有未使用镜像：建议配合 24 小时及以上保护时间窗口使用，避免刚部署或待回滚的镜像被立刻删除。'
                    : 'Aggressive image pruning is enabled. Keep a 24h+ safety window to protect recently built or rollback images.'}
                </span>
              </div>
            )}

            <DialogFooter className="gap-2 sm:justify-between">
              <Button
                type="button"
                variant="outline"
                disabled={runningNow || saving}
                onClick={handleRunNow}
              >
                {runningNow ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />}
                {runningNow ? (zh ? '清理执行中...' : 'Pruning...') : zh ? '按当前策略立即清理' : 'Run Cleanup Now'}
              </Button>
              <div className="flex items-center gap-2">
                <Button type="button" variant="outline" onClick={() => onOpenChange(false)} disabled={saving || runningNow}>
                  {zh ? '取消' : 'Cancel'}
                </Button>
                <Button type="submit" disabled={saving || runningNow}>
                  {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                  {zh ? '保存策略' : 'Save Policy'}
                </Button>
              </div>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  )
}
