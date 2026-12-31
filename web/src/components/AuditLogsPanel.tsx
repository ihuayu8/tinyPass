import React, { useCallback, useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { toast } from 'sonner'
import {
  Bot,
  CheckCircle2,
  ChevronLeft,
  ChevronRight,
  Copy,
  Download,
  ExternalLink,
  Eye,
  GitBranch,
  Globe,
  Key,
  RefreshCw,
  RotateCcw,
  Search,
  ShieldAlert,
  Terminal,
  X,
  XCircle,
} from 'lucide-react'
import { api, type AuditLog, type AuditLogFilter, type AuditLogPage } from '@/lib/api'
import { formatDateTime, formatRelativeTime } from '@/lib/utils'
import { useI18n, type Lang, type TranslationKey } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, Input } from '@/components/ui/primitives'
import {
  Dialog,
  DialogContent,
  DialogDescription,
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
} from '@/components/ui/overlays'

interface ActionMeta {
  zh: string
  en: string
  tone: 'success' | 'warning' | 'destructive' | 'info' | 'secondary'
}

const ACTION_CATALOG: Record<string, ActionMeta> = {
  'auth.setup': { zh: '初始化控制平面', en: 'Initial Setup', tone: 'info' },
  'auth.login': { zh: '用户登录', en: 'User Login', tone: 'info' },
  'auth.logout': { zh: '退出登录', en: 'User Logout', tone: 'secondary' },
  'auth.2fa.enable': { zh: '开启 2FA', en: 'Enable 2FA', tone: 'success' },
  'auth.2fa.disable': { zh: '关闭 2FA', en: 'Disable 2FA', tone: 'warning' },
  'user.create': { zh: '创建用户', en: 'Create User', tone: 'success' },
  'user.update': { zh: '更新用户权限', en: 'Update User', tone: 'warning' },
  'user.delete': { zh: '删除用户', en: 'Delete User', tone: 'destructive' },
  'token.create': { zh: '签发 API 令牌', en: 'Create API Token', tone: 'success' },
  'token.delete': { zh: '吊销 API 令牌', en: 'Revoke API Token', tone: 'destructive' },
  'node.create': { zh: '添加服务器', en: 'Add Server', tone: 'success' },
  'node.update': { zh: '编辑服务器', en: 'Update Server', tone: 'warning' },
  'node.delete': { zh: '移除服务器', en: 'Delete Server', tone: 'destructive' },
  'node.token_rotate': { zh: '轮换节点令牌', en: 'Rotate Node Token', tone: 'warning' },
  'node.sync_routes': { zh: '同步节点路由', en: 'Sync Node Routes', tone: 'info' },
  'node.agent_update': { zh: '更新节点 Agent', en: 'Update Agent', tone: 'info' },
  'node.batch_agent_update': { zh: '批量更新 Agent', en: 'Batch Update Agents', tone: 'info' },
  'cluster.auto_prune.update': { zh: '更新集群自动清理策略', en: 'Update Auto-Prune Policy', tone: 'info' },
  'cluster.auto_prune.run': { zh: '执行集群容器与镜像清理', en: 'Run Cluster Auto-Prune', tone: 'info' },
  'node.prune': { zh: '清理 Docker 缓存', en: 'Prune Node Cache', tone: 'warning' },
  'node.docker_resource.delete': { zh: '删除节点 Docker 资源', en: 'Delete Docker Resource', tone: 'destructive' },
  'node.ssh_bootstrap': { zh: 'SSH 引导安装节点', en: 'SSH Bootstrap Node', tone: 'success' },
  'swarm.init': { zh: '初始化 Swarm', en: 'Init Swarm', tone: 'success' },
  'swarm.join': { zh: '加入 Swarm 集群', en: 'Join Swarm', tone: 'success' },
  'swarm.leave': { zh: '离开 Swarm 集群', en: 'Leave Swarm', tone: 'destructive' },
  'swarm.node_update': { zh: '更新 Swarm 节点', en: 'Update Swarm Node', tone: 'warning' },
  'swarm.node_remove': { zh: '移除 Swarm 节点', en: 'Remove Swarm Node', tone: 'destructive' },
  'project.create': { zh: '创建项目', en: 'Create Project', tone: 'success' },
  'project.update': { zh: '更新项目', en: 'Update Project', tone: 'warning' },
  'project.delete': { zh: '删除项目', en: 'Delete Project', tone: 'destructive' },
  'project.member.upsert': { zh: '配置项目成员', en: 'Upsert Project Member', tone: 'info' },
  'project.member.remove': { zh: '移除项目成员', en: 'Remove Project Member', tone: 'destructive' },
  'environment.create': { zh: '创建/克隆环境', en: 'Create Environment', tone: 'success' },
  'environment.update': { zh: '更新环境配置', en: 'Update Environment', tone: 'warning' },
  'environment.delete': { zh: '删除环境', en: 'Delete Environment', tone: 'destructive' },
  'app.migrate': { zh: '迁移宿主机应用', en: 'Migrate Host Apps', tone: 'info' },
  'service.create': { zh: '创建服务', en: 'Create Service', tone: 'success' },
  'service.update': { zh: '更新服务配置', en: 'Update Service', tone: 'warning' },
  'service.delete': { zh: '删除服务', en: 'Delete Service', tone: 'destructive' },
  'service.deploy': { zh: '部署服务', en: 'Deploy Service', tone: 'success' },
  'service.start': { zh: '启动服务', en: 'Start Service', tone: 'success' },
  'service.stop': { zh: '停止服务', en: 'Stop Service', tone: 'warning' },
  'service.restart': { zh: '重启服务', en: 'Restart Service', tone: 'warning' },
  'service.scale': { zh: '扩缩容副本', en: 'Scale Replicas', tone: 'warning' },
  'service.rollback': { zh: '回滚版本', en: 'Rollback Service', tone: 'warning' },
  'service.webhook.rotate': { zh: '重置 Webhook 密钥', en: 'Rotate Webhook Token', tone: 'warning' },
  'service.webhook.deploy': { zh: 'Webhook 自动部署', en: 'Webhook Deploy', tone: 'info' },
  'service.terminal.open': { zh: '打开容器终端', en: 'Open Web Terminal', tone: 'warning' },
  'service.file.write': { zh: '编辑/上传容器文件', en: 'Write Service File', tone: 'warning' },
  'service.file.mkdir': { zh: '创建容器目录', en: 'Create Service Dir', tone: 'info' },
  'service.file.delete': { zh: '删除容器文件', en: 'Delete Service File', tone: 'destructive' },
  'service.configmaps.update': { zh: '更新服务配置中心绑定', en: 'Update Service ConfigMaps', tone: 'warning' },
  'configmap.create': { zh: '创建配置项 (ConfigMap)', en: 'Create ConfigMap', tone: 'success' },
  'configmap.update': { zh: '更新配置项 (ConfigMap)', en: 'Update ConfigMap', tone: 'warning' },
  'configmap.delete': { zh: '删除配置项 (ConfigMap)', en: 'Delete ConfigMap', tone: 'destructive' },
  'configmap.rollback': { zh: '回滚配置版本', en: 'Rollback ConfigMap', tone: 'warning' },
  'configmap.rollout': { zh: '批量滚动更新配置', en: 'Rollout ConfigMap', tone: 'info' },
  'deployment.cancel': { zh: '取消部署任务', en: 'Cancel Deployment', tone: 'warning' },
  'cron_job.create': { zh: '创建定时任务', en: 'Create Cron Job', tone: 'success' },
  'cron_job.update': { zh: '更新定时任务', en: 'Update Cron Job', tone: 'warning' },
  'cron_job.delete': { zh: '删除定时任务', en: 'Delete Cron Job', tone: 'destructive' },
  'cron_job.run': { zh: '手动执行定时任务', en: 'Run Cron Job', tone: 'info' },
  'database.create': { zh: '创建托管数据库', en: 'Create Database', tone: 'success' },
  'template.deploy': { zh: '模板一键部署', en: 'Deploy Template', tone: 'success' },
  'domain.create': { zh: '绑定域名', en: 'Bind Domain', tone: 'success' },
  'domain.update': { zh: '更新域名安全/证书', en: 'Update Domain Security/TLS', tone: 'warning' },
  'domain.delete': { zh: '解绑域名', en: 'Delete Domain', tone: 'destructive' },
  'registry.create': { zh: '添加镜像仓库', en: 'Add Registry', tone: 'success' },
  'registry.delete': { zh: '删除镜像仓库', en: 'Delete Registry', tone: 'destructive' },
  'backup_storage.create': { zh: '添加 S3 备份存储', en: 'Add Backup Storage', tone: 'success' },
  'backup_storage.delete': { zh: '删除 S3 备份存储', en: 'Delete Backup Storage', tone: 'destructive' },
  'backup_policy.create': { zh: '创建备份策略', en: 'Create Backup Policy', tone: 'success' },
  'backup_policy.toggle': { zh: '切换备份策略', en: 'Toggle Backup Policy', tone: 'warning' },
  'backup_policy.delete': { zh: '删除备份策略', en: 'Delete Backup Policy', tone: 'destructive' },
  'backup.run': { zh: '执行数据库备份', en: 'Run Backup', tone: 'info' },
  'backup.restore': { zh: '恢复数据库备份', en: 'Restore Backup', tone: 'warning' },
  'backup.download': { zh: '下载备份文件', en: 'Download Backup', tone: 'warning' },
  'backup.delete': { zh: '删除备份快照', en: 'Delete Backup Record', tone: 'destructive' },
  'alert_rule.create': { zh: '创建告警规则', en: 'Create Alert Rule', tone: 'success' },
  'alert_rule.update': { zh: '更新告警规则', en: 'Update Alert Rule', tone: 'warning' },
  'alert_rule.toggle': { zh: '切换告警规则', en: 'Toggle Alert Rule', tone: 'warning' },
  'alert_rule.delete': { zh: '删除告警规则', en: 'Delete Alert Rule', tone: 'destructive' },
  'notification_channel.create': { zh: '添加通知渠道', en: 'Create Notification Channel', tone: 'success' },
  'notification_channel.update': { zh: '更新通知渠道', en: 'Update Notification Channel', tone: 'warning' },
  'notification_channel.delete': { zh: '删除通知渠道', en: 'Delete Notification Channel', tone: 'destructive' },
  'mcp.settings.update': { zh: '更新 MCP 设置', en: 'Update MCP Settings', tone: 'warning' },
  'ai.config.update': { zh: '更新 AI 助手配置', en: 'Update AI Config', tone: 'warning' },
  'system.settings.update': { zh: '修改系统设置', en: 'Update System Settings', tone: 'warning' },
  'system.snapshot.download': { zh: '导出控制面快照', en: 'Download Snapshot', tone: 'warning' },
  'platform_backup.policy.update': { zh: '更新控制面备份策略', en: 'Update Platform Backup Policy', tone: 'info' },
  'platform_backup.run': { zh: '执行控制面数据备份', en: 'Run Platform Backup', tone: 'success' },
  'platform_backup.download': { zh: '下载控制面备份', en: 'Download Platform Backup', tone: 'warning' },
  'platform_backup.delete': { zh: '删除控制面备份', en: 'Delete Platform Backup', tone: 'destructive' },
  'platform_backup.restore': { zh: '恢复控制面数据', en: 'Restore Platform Backup', tone: 'warning' },
  'audit.export': { zh: '导出审计日志', en: 'Export Audit Logs', tone: 'info' },
  'audit.prune': { zh: '清理历史审计日志', en: 'Prune Audit Logs', tone: 'destructive' },
}

function getActionMeta(action: string, lang: Lang): { label: string; tone: ActionMeta['tone'] } {
  if (ACTION_CATALOG[action]) {
    const m = ACTION_CATALOG[action]
    return { label: lang === 'zh' ? m.zh : m.en, tone: m.tone }
  }
  if (action.startsWith('mcp.tool.')) {
    const tool = action.slice('mcp.tool.'.length)
    return {
      label: lang === 'zh' ? `工具调用: ${tool}` : `Tool: ${tool}`,
      tone: 'info',
    }
  }
  if (action.includes('delete') || action.includes('remove') || action.includes('prune')) {
    return { label: action, tone: 'destructive' }
  }
  if (action.includes('create') || action.includes('deploy')) {
    return { label: action, tone: 'success' }
  }
  if (action.includes('update') || action.includes('rotate') || action.includes('rollback')) {
    return { label: action, tone: 'warning' }
  }
  return { label: action, tone: 'secondary' }
}

function resourceLink(log: AuditLog): string | null {
  if (!log.resource_id || log.resource_id === 'global' || log.resource_id === 'anonymous') return null
  if (log.action.endsWith('.delete')) return null
  switch (log.resource_type) {
    case 'project':
      return `/projects/${log.resource_id}`
    case 'service':
      return `/services/${log.resource_id}`
    case 'node':
      return '/nodes'
    case 'configmap':
      return '/configmaps'
    default:
      return null
  }
}

function SourceBadge({ source, lang, t }: { source: string; lang: Lang; t: (k: TranslationKey) => string }) {
  const s = source || 'web'
  const Icon =
    s === 'api_token'
      ? Key
      : s === 'mcp'
        ? Terminal
        : s === 'ai_assistant'
          ? Bot
          : s === 'webhook'
            ? GitBranch
            : Globe

  const labelKey = `audit.source.${s}` as TranslationKey
  const translated = t(labelKey)
  const label = translated === labelKey ? s : translated
  const cls =
    s === 'api_token'
      ? 'border-amber-500/25 bg-amber-500/10 text-amber-500 dark:text-amber-400'
      : s === 'mcp' || s === 'ai_assistant'
        ? 'border-sky-500/25 bg-sky-500/10 text-sky-500 dark:text-sky-400'
        : s === 'webhook'
          ? 'border-violet-500/25 bg-violet-500/10 text-violet-500 dark:text-violet-400'
          : 'border-border bg-secondary/60 text-muted-foreground'

  return (
    <span
      className={`inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[10px] font-medium leading-none ${cls}`}
      title={lang === 'zh' ? `来源: ${label}` : `Source: ${label}`}
    >
      <Icon className="h-2.5 w-2.5" />
      {label}
    </span>
  )
}

function StatusBadge({ status, t }: { status: string; t: (k: TranslationKey) => string }) {
  const s = status || 'success'
  if (s === 'failed') {
    return (
      <Badge variant="destructive" className="gap-1">
        <XCircle className="h-3 w-3" />
        {t('audit.status.failed')}
      </Badge>
    )
  }
  if (s === 'denied') {
    return (
      <Badge variant="warning" className="gap-1">
        <ShieldAlert className="h-3 w-3" />
        {t('audit.status.denied')}
      </Badge>
    )
  }
  return (
    <Badge variant="success" className="gap-1">
      <CheckCircle2 className="h-3 w-3" />
      {t('audit.status.success')}
    </Badge>
  )
}

function prettyJSON(raw: string): string {
  if (!raw || raw.trim() === '' || raw.trim() === 'null') return '{}'
  try {
    return JSON.stringify(JSON.parse(raw), null, 2)
  } catch {
    return raw
  }
}

export interface AuditLogsPanelProps {
  /** Lock query to a specific resource (optional) */
  lockedResourceType?: string
  lockedResourceId?: string
  /** Compact mode for embedding inside tabs (e.g. UsersPage) */
  compact?: boolean
  /** External filter trigger from parent KPI cards */
  externalPreset?: { status?: string; range?: string; nonce: number } | null
  /** External reload trigger */
  refreshKey?: number
  /** Show export buttons inline in the filter bar */
  showExportInline?: boolean
  /** Callback invoked after logs are exported or reloaded */
  onDataChange?: () => void
  /** Callback exposing the current filter state to parent (e.g. for top-level export buttons) */
  onFilterChange?: (filter: AuditLogFilter) => void
}

const CATEGORIES = [
  'all',
  'auth',
  'user',
  'node',
  'project',
  'service',
  'domain',
  'backup',
  'alert',
  'registry',
  'mcp',
  'system',
] as const

const RANGES = ['all', '1h', '24h', '7d', '30d'] as const

export function AuditLogsPanel({
  lockedResourceType,
  lockedResourceId,
  compact = false,
  externalPreset,
  refreshKey = 0,
  showExportInline = false,
  onDataChange,
  onFilterChange,
}: AuditLogsPanelProps) {
  const { lang, t } = useI18n()

  const [searchInput, setSearchInput] = useState('')
  const [debouncedQuery, setDebouncedQuery] = useState('')
  const [category, setCategory] = useState<string>('all')
  const [status, setStatus] = useState<string>('all')
  const [source, setSource] = useState<string>('all')
  const [range, setRange] = useState<string>('all')
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(compact ? 20 : 50)

  const [loading, setLoading] = useState(true)
  const [exporting, setExporting] = useState<'csv' | 'json' | null>(null)
  const [data, setData] = useState<AuditLogPage>({
    items: [],
    total: 0,
    page: 1,
    page_size: compact ? 20 : 50,
    total_pages: 1,
  })
  const [selected, setSelected] = useState<AuditLog | null>(null)

  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedQuery(searchInput.trim())
      setPage(1)
    }, 280)
    return () => window.clearTimeout(timer)
  }, [searchInput])

  useEffect(() => {
    if (!externalPreset) return
    if (externalPreset.status !== undefined) setStatus(externalPreset.status)
    if (externalPreset.range !== undefined) setRange(externalPreset.range)
    setPage(1)
  }, [externalPreset])

  const activeFilter = useMemo<AuditLogFilter>(() => {
    const nowSec = Math.floor(Date.now() / 1000)
    let from: number | undefined
    if (range === '1h') from = nowSec - 3600
    else if (range === '24h') from = nowSec - 24 * 3600
    else if (range === '7d') from = nowSec - 7 * 24 * 3600
    else if (range === '30d') from = nowSec - 30 * 24 * 3600

    return {
      q: debouncedQuery || undefined,
      category: category !== 'all' ? category : undefined,
      resource_type: lockedResourceType || undefined,
      resource_id: lockedResourceId || undefined,
      status: status !== 'all' ? status : undefined,
      source: source !== 'all' ? source : undefined,
      from,
      page,
      page_size: pageSize,
    }
  }, [debouncedQuery, category, lockedResourceType, lockedResourceId, status, source, range, page, pageSize])

  useEffect(() => {
    onFilterChange?.(activeFilter)
  }, [activeFilter, onFilterChange])

  const fetchLogs = useCallback(async () => {
    setLoading(true)
    try {
      const res = await api.listAuditLogs(activeFilter)
      setData(res)
    } catch (err: any) {
      toast.error(err?.message || (lang === 'zh' ? '加载审计日志失败' : 'Failed to load audit logs'))
    } finally {
      setLoading(false)
    }
  }, [activeFilter, lang])

  useEffect(() => {
    fetchLogs()
  }, [fetchLogs, refreshKey])

  const hasFilters = Boolean(
    searchInput.trim() || category !== 'all' || status !== 'all' || source !== 'all' || range !== 'all',
  )

  const resetFilters = () => {
    setSearchInput('')
    setDebouncedQuery('')
    setCategory('all')
    setStatus('all')
    setSource('all')
    setRange('all')
    setPage(1)
  }

  const handleExport = async (format: 'csv' | 'json') => {
    setExporting(format)
    try {
      const url = api.getAuditExportUrl({ ...activeFilter, format })
      const res = await fetch(url, { credentials: 'include' })
      if (!res.ok) {
        let msg = res.statusText
        try {
          const j = await res.json()
          if (j?.error) msg = j.error
        } catch {}
        throw new Error(msg || 'Export failed')
      }
      const blob = await res.blob()
      const cd = res.headers.get('Content-Disposition') || ''
      const match = cd.match(/filename="?([^"]+)"?/)
      const filename = match?.[1] || `tinypass-audit.${format}`
      const objUrl = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = objUrl
      a.download = filename
      document.body.appendChild(a)
      a.click()
      a.remove()
      URL.revokeObjectURL(objUrl)
      toast.success(lang === 'zh' ? `已导出 ${filename}` : `Exported ${filename}`)
      await fetchLogs()
      onDataChange?.()
    } catch (err: any) {
      toast.error(err?.message || (lang === 'zh' ? '导出失败' : 'Export failed'))
    } finally {
      setExporting(null)
    }
  }

  const pageSummary = t('audit.pageSummary')
    .replace('{total}', String(data.total))
    .replace('{page}', String(data.page))
    .replace('{pages}', String(data.total_pages))

  return (
    <div className="space-y-3">
      {/* Filter Toolbar */}
      <Card>
        <CardContent className="pt-4 space-y-3">
          <div className="flex flex-wrap items-center gap-2">
            <div className="relative flex-1 min-w-[220px]">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
              <Input
                value={searchInput}
                onChange={(e) => setSearchInput(e.target.value)}
                placeholder={t('audit.searchPlaceholder')}
                className="h-8 pl-8 pr-7 text-xs"
              />
              {searchInput && (
                <button
                  type="button"
                  onClick={() => setSearchInput('')}
                  className="absolute right-2 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground cursor-pointer"
                  aria-label="Clear search"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              )}
            </div>

            {!lockedResourceType && (
              <div className="w-[140px]">
                <Select
                  value={category}
                  onValueChange={(v) => {
                    setCategory(v)
                    setPage(1)
                  }}
                >
                  <SelectTrigger className="h-8 text-xs">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {CATEGORIES.map((c) => (
                      <SelectItem key={c} value={c}>
                        {c === 'all' ? t('audit.allCategories') : t(`audit.cat.${c}` as TranslationKey)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            )}

            <div className="w-[128px]">
              <Select
                value={status}
                onValueChange={(v) => {
                  setStatus(v)
                  setPage(1)
                }}
              >
                <SelectTrigger className="h-8 text-xs">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">{t('audit.allStatus')}</SelectItem>
                  <SelectItem value="success">{t('audit.status.success')}</SelectItem>
                  <SelectItem value="issues">{t('audit.status.issues')}</SelectItem>
                  <SelectItem value="failed">{t('audit.status.failed')}</SelectItem>
                  <SelectItem value="denied">{t('audit.status.denied')}</SelectItem>
                </SelectContent>
              </Select>
            </div>

            <div className="w-[132px]">
              <Select
                value={source}
                onValueChange={(v) => {
                  setSource(v)
                  setPage(1)
                }}
              >
                <SelectTrigger className="h-8 text-xs">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">{t('audit.allSources')}</SelectItem>
                  <SelectItem value="web">{t('audit.source.web')}</SelectItem>
                  <SelectItem value="api_token">{t('audit.source.api_token')}</SelectItem>
                  <SelectItem value="mcp">{t('audit.source.mcp')}</SelectItem>
                  <SelectItem value="ai_assistant">{t('audit.source.ai_assistant')}</SelectItem>
                  <SelectItem value="webhook">{t('audit.source.webhook')}</SelectItem>
                  <SelectItem value="system">{t('audit.source.system')}</SelectItem>
                </SelectContent>
              </Select>
            </div>

            <div className="flex items-center rounded-md border border-border bg-secondary/40 p-0.5">
              {RANGES.map((r) => (
                <button
                  key={r}
                  type="button"
                  onClick={() => {
                    setRange(r)
                    setPage(1)
                  }}
                  className={`rounded px-2 py-1 text-[11px] font-medium transition-colors cursor-pointer ${
                    range === r
                      ? 'bg-background text-foreground shadow-xs'
                      : 'text-muted-foreground hover:text-foreground'
                  }`}
                >
                  {t(`audit.range.${r}` as TranslationKey)}
                </button>
              ))}
            </div>

            <div className="ml-auto flex items-center gap-1.5">
              {hasFilters && (
                <Button variant="ghost" size="sm" className="h-8 px-2 text-xs" onClick={resetFilters}>
                  <RotateCcw className="h-3.5 w-3.5" />
                  {t('audit.resetFilters')}
                </Button>
              )}
              {showExportInline && (
                <Button
                  variant="outline"
                  size="sm"
                  className="h-8 text-xs"
                  disabled={exporting !== null}
                  onClick={() => handleExport('csv')}
                >
                  <Download className="h-3.5 w-3.5" />
                  {t('audit.exportCsv')}
                </Button>
              )}
              <Button variant="outline" size="sm" className="h-8 px-2.5 text-xs" onClick={fetchLogs} disabled={loading}>
                <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
                {!compact && t('audit.refresh')}
              </Button>
            </div>
          </div>
        </CardContent>
      </Card>

      {/* Audit Table */}
      <Card>
        <CardContent className="pt-4">
          {loading && data.items.length === 0 ? (
            <div className="py-12 text-center font-mono text-xs text-muted-foreground">{t('common.loading')}</div>
          ) : data.items.length === 0 ? (
            <div className="py-12 text-center text-xs text-muted-foreground">{t('audit.empty')}</div>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t('audit.colTime')}</TableHead>
                  <TableHead>{t('audit.colStatus')}</TableHead>
                  <TableHead>{t('audit.colActor')}</TableHead>
                  <TableHead>{t('audit.colAction')}</TableHead>
                  <TableHead>{t('audit.colResource')}</TableHead>
                  <TableHead>{t('audit.colIp')}</TableHead>
                  <TableHead className="text-right">{t('audit.colDetail')}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {data.items.map((item) => {
                  const meta = getActionMeta(item.action, lang)
                  const href = resourceLink(item)
                  return (
                    <TableRow
                      key={item.id}
                      onClick={() => setSelected(item)}
                      className="cursor-pointer"
                    >
                      <TableCell className="whitespace-nowrap font-mono tabular-nums">
                        <div className="text-foreground/90">{formatDateTime(item.created_at, lang)}</div>
                        <div className="text-[10px] text-muted-foreground">{formatRelativeTime(item.created_at, lang)}</div>
                      </TableCell>
                      <TableCell className="whitespace-nowrap">
                        <StatusBadge status={item.status} t={t} />
                      </TableCell>
                      <TableCell>
                        <div className="flex items-center gap-1.5 flex-wrap">
                          <span className="font-medium text-foreground">
                            {item.user_name || item.user_email || 'system'}
                          </span>
                          <SourceBadge source={item.source} lang={lang} t={t} />
                        </div>
                        {item.user_name && item.user_email && (
                          <div className="font-mono text-[10px] text-muted-foreground">{item.user_email}</div>
                        )}
                      </TableCell>
                      <TableCell>
                        <div className="flex flex-col items-start gap-0.5">
                          <Badge variant={meta.tone}>{meta.label}</Badge>
                          <span className="font-mono text-[10px] text-muted-foreground">{item.action}</span>
                        </div>
                      </TableCell>
                      <TableCell>
                        <div className="flex items-center gap-1.5">
                          <span className="rounded bg-secondary/80 px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground">
                            {item.resource_type}
                          </span>
                          {href ? (
                            <Link
                              to={href}
                              onClick={(e) => e.stopPropagation()}
                              className="inline-flex items-center gap-1 font-medium text-foreground hover:text-sky-400 hover:underline"
                            >
                              <span className="max-w-[180px] truncate">
                                {item.resource_name || item.resource_id.slice(-8)}
                              </span>
                              <ExternalLink className="h-3 w-3 shrink-0 opacity-60" />
                            </Link>
                          ) : (
                            <span className="max-w-[180px] truncate font-medium text-foreground/90">
                              {item.resource_name || (item.resource_id ? item.resource_id.slice(-10) : '—')}
                            </span>
                          )}
                        </div>
                        {item.error_msg && (
                          <div className="mt-0.5 max-w-[240px] truncate text-[10px] text-rose-400" title={item.error_msg}>
                            {item.error_msg}
                          </div>
                        )}
                      </TableCell>
                      <TableCell className="whitespace-nowrap font-mono tabular-nums text-muted-foreground">
                        {item.ip || '—'}
                      </TableCell>
                      <TableCell className="text-right">
                        <Button
                          variant="ghost"
                          size="icon"
                          className="h-7 w-7 text-muted-foreground hover:text-foreground"
                          onClick={(e) => {
                            e.stopPropagation()
                            setSelected(item)
                          }}
                          title={t('audit.detailTitle')}
                        >
                          <Eye className="h-3.5 w-3.5" />
                        </Button>
                      </TableCell>
                    </TableRow>
                  )
                })}
              </TableBody>
            </Table>
          )}

          {/* Pagination Footer */}
          <div className="mt-4 flex flex-wrap items-center justify-between gap-3 border-t border-border/60 pt-3 text-xs text-muted-foreground">
            <div className="font-mono tabular-nums">{pageSummary}</div>
            <div className="flex items-center gap-2">
              {!compact && (
                <div className="w-[88px]">
                  <Select
                    value={String(pageSize)}
                    onValueChange={(v) => {
                      setPageSize(Number(v))
                      setPage(1)
                    }}
                  >
                    <SelectTrigger className="h-7 text-xs font-mono">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="20">20 / p</SelectItem>
                      <SelectItem value="50">50 / p</SelectItem>
                      <SelectItem value="100">100 / p</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
              )}
              <Button
                variant="outline"
                size="sm"
                className="h-7 px-2 text-xs"
                disabled={data.page <= 1 || loading}
                onClick={() => setPage((p) => Math.max(1, p - 1))}
              >
                <ChevronLeft className="h-3.5 w-3.5" />
                {t('audit.prevPage')}
              </Button>
              <Button
                variant="outline"
                size="sm"
                className="h-7 px-2 text-xs"
                disabled={data.page >= data.total_pages || loading}
                onClick={() => setPage((p) => Math.min(data.total_pages, p + 1))}
              >
                {t('audit.nextPage')}
                <ChevronRight className="h-3.5 w-3.5" />
              </Button>
            </div>
          </div>
        </CardContent>
      </Card>

      {/* Event Detail Modal */}
      <Dialog open={selected !== null} onOpenChange={(open) => !open && setSelected(null)}>
        <DialogContent className="max-w-2xl">
          {selected && (() => {
            const meta = getActionMeta(selected.action, lang)
            const href = resourceLink(selected)
            const formattedJson = prettyJSON(selected.detail_json)
            return (
              <>
                <DialogHeader>
                  <DialogTitle className="flex flex-wrap items-center gap-2">
                    <span>{t('audit.detailTitle')}</span>
                    <StatusBadge status={selected.status} t={t} />
                    <Badge variant={meta.tone}>{meta.label}</Badge>
                  </DialogTitle>
                  <DialogDescription className="font-mono text-[11px]">
                    {selected.action} · {formatDateTime(selected.created_at, lang)} ({formatRelativeTime(selected.created_at, lang)})
                  </DialogDescription>
                </DialogHeader>

                <div className="space-y-4 text-xs">
                  {selected.error_msg && (
                    <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 p-3 text-rose-400">
                      <div className="text-[10px] font-semibold uppercase tracking-wider opacity-80">
                        {t('audit.detailError')}
                      </div>
                      <div className="mt-1 font-mono break-all">{selected.error_msg}</div>
                    </div>
                  )}

                  <div className="grid grid-cols-1 gap-3 rounded-lg border border-border/70 bg-secondary/25 p-3.5 sm:grid-cols-2">
                    <div>
                      <div className="text-[10px] uppercase tracking-wider text-muted-foreground">{t('audit.detailEventId')}</div>
                      <div className="mt-1 flex items-center gap-1.5 font-mono text-[11px]">
                        <span className="truncate">{selected.id}</span>
                        <button
                          type="button"
                          onClick={() => {
                            navigator.clipboard.writeText(selected.id)
                            toast.success(t('common.copied'))
                          }}
                          className="text-muted-foreground hover:text-foreground cursor-pointer"
                        >
                          <Copy className="h-3 w-3" />
                        </button>
                      </div>
                    </div>

                    <div>
                      <div className="text-[10px] uppercase tracking-wider text-muted-foreground">{t('audit.detailSource')}</div>
                      <div className="mt-1">
                        <SourceBadge source={selected.source} lang={lang} t={t} />
                      </div>
                    </div>

                    <div>
                      <div className="text-[10px] uppercase tracking-wider text-muted-foreground">{t('audit.detailActor')}</div>
                      <div className="mt-1 font-medium">{selected.user_name || selected.user_email || 'system'}</div>
                      <div className="font-mono text-[11px] text-muted-foreground">
                        {selected.user_email} {selected.user_id && `(${selected.user_id})`}
                      </div>
                    </div>

                    <div>
                      <div className="text-[10px] uppercase tracking-wider text-muted-foreground">{t('audit.detailResource')}</div>
                      <div className="mt-1 flex items-center gap-1.5">
                        <Badge variant="outline" className="font-mono text-[10px]">{selected.resource_type}</Badge>
                        {href ? (
                          <Link
                            to={href}
                            onClick={() => setSelected(null)}
                            className="inline-flex items-center gap-1 font-medium text-sky-400 hover:underline"
                          >
                            {selected.resource_name || selected.resource_id}
                            <ExternalLink className="h-3 w-3" />
                          </Link>
                        ) : (
                          <span className="font-medium">{selected.resource_name || '—'}</span>
                        )}
                      </div>
                      {selected.resource_id && (
                        <div className="mt-0.5 font-mono text-[11px] text-muted-foreground break-all">{selected.resource_id}</div>
                      )}
                    </div>

                    <div>
                      <div className="text-[10px] uppercase tracking-wider text-muted-foreground">{t('audit.detailIp')}</div>
                      <div className="mt-1 font-mono">{selected.ip || '—'}</div>
                    </div>

                    <div>
                      <div className="text-[10px] uppercase tracking-wider text-muted-foreground">{t('audit.detailUserAgent')}</div>
                      <div className="mt-1 break-all font-mono text-[11px] text-muted-foreground">
                        {selected.user_agent || '—'}
                      </div>
                    </div>
                  </div>

                  <div className="space-y-1.5">
                    <div className="flex items-center justify-between">
                      <span className="text-[11px] font-medium text-muted-foreground">{t('audit.detailPayload')}</span>
                      <Button
                        variant="ghost"
                        size="sm"
                        className="h-6 px-2 text-[11px]"
                        onClick={() => {
                          navigator.clipboard.writeText(formattedJson)
                          toast.success(t('common.copied'))
                        }}
                      >
                        <Copy className="h-3 w-3" />
                        {t('common.copy')}
                      </Button>
                    </div>
                    <pre className="max-h-64 overflow-auto rounded-lg border border-border bg-background/80 p-3 font-mono text-[11px] leading-relaxed text-foreground/90">
                      {formattedJson}
                    </pre>
                  </div>
                </div>
              </>
            )
          })()}
        </DialogContent>
      </Dialog>
    </div>
  )
}
