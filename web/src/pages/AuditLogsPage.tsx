import React, { useCallback, useEffect, useState } from 'react'
import { toast } from 'sonner'
import { Activity, Download, FileJson, ScrollText, ShieldAlert, Trash2, Users } from 'lucide-react'
import { api, type AuditLogFilter, type AuditStats, type User } from '@/lib/api'
import { useI18n, type TranslationKey } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, Input, Label } from '@/components/ui/primitives'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '@/components/ui/overlays'
import { AuditLogsPanel } from '@/components/AuditLogsPanel'

export function AuditLogsPage({ user }: { user: User }) {
  const { lang, t } = useI18n()
  const [stats, setStats] = useState<AuditStats | null>(null)
  const [currentFilter, setCurrentFilter] = useState<AuditLogFilter>({})
  const [preset, setPreset] = useState<{ status?: string; range?: string; nonce: number } | null>(null)
  const [refreshKey, setRefreshKey] = useState(0)
  const [exporting, setExporting] = useState<'csv' | 'json' | null>(null)

  // Owner-only prune dialog
  const [pruneOpen, setPruneOpen] = useState(false)
  const [pruneDays, setPruneDays] = useState('90')
  const [pruning, setPruning] = useState(false)

  const loadStats = useCallback(async () => {
    try {
      const s = await api.getAuditStats()
      setStats(s)
      if (s.retention_days >= 7) {
        setPruneDays(String(s.retention_days))
      }
    } catch {}
  }, [])

  useEffect(() => {
    if (user.global_role === 'member') return
    loadStats()
  }, [loadStats, refreshKey, user.global_role])

  if (user.global_role === 'member') {
    return (
      <Card className="max-w-lg">
        <CardContent className="pt-6 text-xs text-muted-foreground space-y-2">
          <div className="flex items-center gap-2 text-sm font-semibold text-foreground">
            <ShieldAlert className="h-4 w-4 text-amber-400" />
            {lang === 'zh' ? '需要管理员权限' : 'Admin Permission Required'}
          </div>
          <p>
            {lang === 'zh'
              ? '平台全局操作审计日志仅对超级管理员 (Owner) 和管理员 (Admin) 开放。您仍可在已授权服务的详情页中查看该服务的变更审计记录。'
              : 'Global audit logs are restricted to Owners and Admins. You can still inspect service-level audit records inside services you have access to.'}
          </p>
        </CardContent>
      </Card>
    )
  }

  const handleExport = async (format: 'csv' | 'json') => {
    setExporting(format)
    try {
      const url = api.getAuditExportUrl({ ...currentFilter, format })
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
      toast.success(lang === 'zh' ? `已导出审计日志：${filename}` : `Exported ${filename}`)
      setRefreshKey((k) => k + 1)
    } catch (err: any) {
      toast.error(err?.message || (lang === 'zh' ? '导出失败' : 'Export failed'))
    } finally {
      setExporting(null)
    }
  }

  const handlePrune = async (e: React.FormEvent) => {
    e.preventDefault()
    const days = Number(pruneDays)
    if (!Number.isFinite(days) || days < 7 || days > 3650) {
      toast.error(lang === 'zh' ? '保留天数需在 7 至 3650 天之间' : 'Retention days must be between 7 and 3650')
      return
    }
    setPruning(true)
    try {
      const res = await api.pruneAuditLogs(days)
      toast.success(
        lang === 'zh'
          ? `已清理 ${res.deleted} 条超过 ${res.retention_days} 天的历史审计日志`
          : `Pruned ${res.deleted} audit logs older than ${res.retention_days} days`,
      )
      setPruneOpen(false)
      setRefreshKey((k) => k + 1)
    } catch (err: any) {
      toast.error(err?.message || (lang === 'zh' ? '清理失败' : 'Prune failed'))
    } finally {
      setPruning(false)
    }
  }

  const retentionText =
    stats == null
      ? '—'
      : stats.retention_days === 0
        ? t('audit.kpiRetentionForever')
        : `${stats.retention_days} ${t('audit.kpiRetentionDays')}`

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">{t('audit.title')}</h1>
          <p className="mt-1 text-xs text-muted-foreground">{t('audit.subtitle')}</p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="outline"
            size="sm"
            disabled={exporting !== null}
            onClick={() => handleExport('csv')}
          >
            <Download className="h-3.5 w-3.5" />
            {t('audit.exportCsv')}
          </Button>
          <Button
            variant="outline"
            size="sm"
            disabled={exporting !== null}
            onClick={() => handleExport('json')}
          >
            <FileJson className="h-3.5 w-3.5" />
            {t('audit.exportJson')}
          </Button>
          {user.global_role === 'owner' && (
            <Dialog open={pruneOpen} onOpenChange={setPruneOpen}>
              <DialogTrigger asChild>
                <Button variant="outline" size="sm" className="text-rose-400 hover:text-rose-300">
                  <Trash2 className="h-3.5 w-3.5" />
                  {t('audit.pruneBtn')}
                </Button>
              </DialogTrigger>
              <DialogContent>
                <DialogHeader>
                  <DialogTitle>{t('audit.pruneTitle')}</DialogTitle>
                  <DialogDescription>{t('audit.pruneDesc')}</DialogDescription>
                </DialogHeader>
                <form onSubmit={handlePrune} className="space-y-4">
                  <div className="space-y-1.5">
                    <Label>{t('audit.pruneDaysLabel')}</Label>
                    <div className="flex flex-wrap items-center gap-2">
                      <Input
                        type="number"
                        min={7}
                        max={3650}
                        className="w-28 font-mono"
                        value={pruneDays}
                        onChange={(e) => setPruneDays(e.target.value)}
                        required
                      />
                      {[30, 90, 180, 365].map((d) => (
                        <button
                          key={d}
                          type="button"
                          onClick={() => setPruneDays(String(d))}
                          className={`rounded-md border px-2.5 py-1 font-mono text-xs cursor-pointer transition-colors ${
                            pruneDays === String(d)
                              ? 'border-foreground bg-accent text-foreground'
                              : 'border-border text-muted-foreground hover:text-foreground'
                          }`}
                        >
                          {d}{lang === 'zh' ? '天' : 'd'}
                        </button>
                      ))}
                    </div>
                  </div>
                  <DialogFooter>
                    <Button type="button" variant="outline" onClick={() => setPruneOpen(false)}>
                      {t('common.cancel')}
                    </Button>
                    <Button type="submit" variant="destructive" disabled={pruning}>
                      {pruning ? t('common.pleaseWait') : t('audit.pruneConfirm')}
                    </Button>
                  </DialogFooter>
                </form>
              </DialogContent>
            </Dialog>
          )}
        </div>
      </div>

      {/* KPI Summary Cards */}
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Card>
          <CardContent className="pt-4">
            <div className="flex items-center justify-between text-xs text-muted-foreground">
              <span>{t('audit.kpiTotal')}</span>
              <ScrollText className="h-3.5 w-3.5 opacity-70" />
            </div>
            <div className="mt-2 font-mono text-2xl font-semibold tabular-nums">
              {stats ? stats.total.toLocaleString() : '—'}
            </div>
            <div className="mt-1 text-[11px] text-muted-foreground">
              {t('audit.kpiRetentionPrefix')}
              <span className="font-mono text-foreground/85">{retentionText}</span>
            </div>
          </CardContent>
        </Card>

        <Card>
          <CardContent className="pt-4">
            <div className="flex items-center justify-between text-xs text-muted-foreground">
              <span>{t('audit.kpi24h')}</span>
              <Activity className="h-3.5 w-3.5 text-sky-400 opacity-80" />
            </div>
            <div className="mt-2 font-mono text-2xl font-semibold tabular-nums">
              {stats ? stats.last_24h.toLocaleString() : '—'}
            </div>
            <div className="mt-1.5 flex flex-wrap gap-1">
              {(stats?.by_source || []).slice(0, 3).map((b) => {
                const k = `audit.source.${b.key}` as TranslationKey
                const label = t(k) === k ? b.key : t(k)
                return (
                  <Badge key={b.key} variant="outline" className="px-1.5 py-0 font-mono text-[10px]">
                    {label} {b.count}
                  </Badge>
                )
              })}
            </div>
          </CardContent>
        </Card>

        <Card
          onClick={() => setPreset({ status: 'issues', range: '24h', nonce: Date.now() })}
          className="cursor-pointer hover:border-rose-500/40"
        >
          <CardContent className="pt-4">
            <div className="flex items-center justify-between text-xs text-muted-foreground">
              <span>{t('audit.kpiFailed24h')}</span>
              <ShieldAlert className={`h-3.5 w-3.5 ${(stats?.failed_24h || 0) > 0 ? 'text-rose-400' : 'opacity-70'}`} />
            </div>
            <div
              className={`mt-2 font-mono text-2xl font-semibold tabular-nums ${
                (stats?.failed_24h || 0) > 0 ? 'text-rose-400' : 'text-emerald-400'
              }`}
            >
              {stats ? stats.failed_24h.toLocaleString() : '—'}
            </div>
            <div className="mt-1 text-[11px] text-muted-foreground">{t('audit.kpiFailedHint')}</div>
          </CardContent>
        </Card>

        <Card>
          <CardContent className="pt-4">
            <div className="flex items-center justify-between text-xs text-muted-foreground">
              <span>{t('audit.kpiActors24h')}</span>
              <Users className="h-3.5 w-3.5 text-emerald-400 opacity-80" />
            </div>
            <div className="mt-2 font-mono text-2xl font-semibold tabular-nums">
              {stats ? stats.active_actors_24h.toLocaleString() : '—'}
            </div>
            <div className="mt-1 truncate font-mono text-[11px] text-muted-foreground">
              {stats && stats.top_actors.length > 0
                ? `${lang === 'zh' ? '最活跃：' : 'Top: '}${stats.top_actors[0].user_email}`
                : '—'}
            </div>
          </CardContent>
        </Card>
      </div>

      {/* Interactive Audit Logs Table + Filters */}
      <AuditLogsPanel
        externalPreset={preset}
        refreshKey={refreshKey}
        onFilterChange={setCurrentFilter}
        onDataChange={loadStats}
      />
    </div>
  )
}
