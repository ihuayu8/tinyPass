import React, { useEffect, useState } from 'react'
import { toast } from 'sonner'
import { Cloud, Copy, Database, Download, Eye, EyeOff, Play, Plus, RotateCcw, Trash2 } from 'lucide-react'
import { api, type BackupPolicy, type BackupRecord, type BackupStorage, type Service } from '@/lib/api'
import { formatBytes, formatDateTime, formatRelativeTime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Input, Label, Switch } from '@/components/ui/primitives'
import {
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

function sanitizeDNSAlias(name: string): string {
  const out = name.trim().toLowerCase().replace(/[^a-z0-9._-]+/g, '-').replace(/^[-.]+|[-.]+$/g, '')
  return out || 'svc'
}

function buildConnectionURI(svc: Service, masked: boolean): string {
  const host = sanitizeDNSAlias(svc.name)
  const pw = masked ? '••••••••' : svc.db_password || ''
  switch (svc.db_engine) {
    case 'postgres':
      return `postgresql://${svc.db_user}:${pw}@${host}:5432/${svc.db_name}`
    case 'mysql':
    case 'mariadb':
      return `mysql://${svc.db_user}:${pw}@${host}:3306/${svc.db_name}`
    case 'redis':
      return `redis://:${pw}@${host}:6379/0`
    case 'mongo':
      return `mongodb://${svc.db_user}:${pw}@${host}:27017/${svc.db_name}?authSource=admin`
    default:
      return `${host}`
  }
}

export function DatabaseBackupsPanel({ svc }: { svc: Service }) {
  const { lang } = useI18n()
  const [showPass, setShowPass] = useState(false)
  const [storages, setStorages] = useState<BackupStorage[]>([])
  const [policies, setPolicies] = useState<BackupPolicy[]>([])
  const [records, setRecords] = useState<BackupRecord[]>([])

  const [selectedStorage, setSelectedStorage] = useState('local')
  const [intervalHours, setIntervalHours] = useState('24')
  const [retention, setRetention] = useState('7')
  const [running, setRunning] = useState(false)
  const [restoringId, setRestoringId] = useState('')

  const load = async () => {
    try {
      const [st, pol, rec] = await Promise.all([
        api.listBackupStorages(),
        api.listBackupPolicies(svc.id),
        api.listBackupRecords(svc.id),
      ])
      setStorages(st)
      setPolicies(pol)
      setRecords(rec)
    } catch {}
  }

  useEffect(() => {
    load()
  }, [svc.id])

  const handleRunBackup = async () => {
    setRunning(true)
    try {
      const rec = await api.runBackupNow(svc.id, selectedStorage === 'local' ? '' : selectedStorage)
      toast.success(
        lang === 'zh'
          ? `备份成功：${rec.filename} (${formatBytes(rec.size_bytes)})`
          : `Backup succeeded: ${rec.filename} (${formatBytes(rec.size_bytes)})`,
      )
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Backup failed')
    } finally {
      setRunning(false)
    }
  }

  const handleCreatePolicy = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      await api.createBackupPolicy({
        service_id: svc.id,
        storage_id: selectedStorage === 'local' ? '' : selectedStorage,
        interval_hours: Number(intervalHours) || 24,
        retention_count: Number(retention) || 7,
      })
      toast.success(lang === 'zh' ? '定时备份策略已创建' : 'Scheduled backup policy created')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    }
  }

  const handleRestore = async (r: BackupRecord) => {
    if (!confirm(lang === 'zh' ? `确定从备份「${r.filename}」恢复数据库？当前数据将被覆盖！` : `Restore database from ${r.filename}? Existing data may be overwritten.`)) {
      return
    }
    setRestoringId(r.id)
    try {
      await api.restoreBackup(r.id)
      toast.success(lang === 'zh' ? '数据库恢复成功！' : 'Database restored successfully!')
    } catch (err: any) {
      toast.error(err?.message || 'Restore failed')
    } finally {
      setRestoringId('')
    }
  }

  const uri = buildConnectionURI(svc, !showPass)
  const rawUri = buildConnectionURI(svc, false)

  return (
    <div className="space-y-4">
      {/* Connection Info Card */}
      <Card>
        <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
          <div>
            <CardTitle className="flex items-center gap-2">
              <Database className="h-4 w-4 text-emerald-400" />
              {lang === 'zh' ? '托管数据库连接信息' : 'Managed Database Connection'}
              <Badge variant="info" className="font-mono uppercase text-[10px]">{svc.db_engine}</Badge>
            </CardTitle>
            <CardDescription>
              {lang === 'zh'
                ? '同节点 tinypass-net 内网应用可直接使用内网连接串安全互通，无需暴露公网端口。'
                : 'Apps on tinypass-net connect directly over the internal Docker bridge network.'}
            </CardDescription>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" variant="outline" onClick={() => setShowPass((v) => !v)}>
              {showPass ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
              {showPass ? (lang === 'zh' ? '隐藏密码' : 'Hide') : lang === 'zh' ? '显示密码' : 'Reveal'}
            </Button>
            <Button
              size="sm"
              variant="secondary"
              onClick={() => {
                navigator.clipboard.writeText(rawUri)
                toast.success(lang === 'zh' ? '内网连接串已复制' : 'Connection URI copied')
              }}
            >
              <Copy className="h-3.5 w-3.5" /> {lang === 'zh' ? '复制连接串' : 'Copy URI'}
            </Button>
          </div>
        </CardHeader>
        <CardContent className="space-y-3">
          <div className="rounded-lg border border-border bg-black/50 p-3 font-mono text-xs text-emerald-400 break-all">
            {uri}
          </div>
          <div className="grid grid-cols-2 sm:grid-cols-4 gap-3 text-xs font-mono">
            <div>
              <div className="text-[10px] text-muted-foreground uppercase">Engine</div>
              <div>{svc.image}</div>
            </div>
            <div>
              <div className="text-[10px] text-muted-foreground uppercase">Database</div>
              <div>{svc.db_name || '—'}</div>
            </div>
            <div>
              <div className="text-[10px] text-muted-foreground uppercase">User</div>
              <div>{svc.db_user || '—'}</div>
            </div>
            <div>
              <div className="text-[10px] text-muted-foreground uppercase">External Port</div>
              <div>{svc.ports?.[0]?.host_port ? `:${svc.ports[0].host_port}` : lang === 'zh' ? '仅内网' : 'Internal Only'}</div>
            </div>
          </div>
        </CardContent>
      </Card>

      {/* Manual & Scheduled Backups */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
        <Card>
          <CardHeader>
            <CardTitle>{lang === 'zh' ? '立即备份与定时策略' : 'Backup Now & Schedule'}</CardTitle>
            <CardDescription>
              {lang === 'zh' ? '流式导出 gzip 压缩归档，支持同步上传 S3/R2/MinIO。' : 'Streams compressed dumps to local disk or S3-compatible storage.'}
            </CardDescription>
          </CardHeader>
          <CardContent className="space-y-4">
            <div className="space-y-1.5">
              <Label>{lang === 'zh' ? '目标存储位置' : 'Backup Destination'}</Label>
              <Select value={selectedStorage} onValueChange={setSelectedStorage}>
                <SelectTrigger><SelectValue /></SelectTrigger>
                <SelectContent>
                  <SelectItem value="local">{lang === 'zh' ? '本地磁盘 (/var/lib/tinypass/backups)' : 'Local Disk'}</SelectItem>
                  {storages.map((st) => (
                    <SelectItem key={st.id} value={st.id}>
                      <span className="inline-flex items-center gap-1"><Cloud className="h-3 w-3" /> S3: {st.name} ({st.bucket})</span>
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            <Button size="sm" className="w-full" onClick={handleRunBackup} disabled={running}>
              <Play className="h-3.5 w-3.5" />
              {running ? (lang === 'zh' ? '正在执行逻辑导出...' : 'Dumping database...') : lang === 'zh' ? '立即执行一次备份' : 'Run Backup Now'}
            </Button>

            <form onSubmit={handleCreatePolicy} className="space-y-3 pt-3 border-t border-border/60">
              <div className="text-xs font-medium">{lang === 'zh' ? '新增定时自动备份' : 'Add Automated Schedule'}</div>
              <div className="grid grid-cols-2 gap-2">
                <div className="space-y-1">
                  <Label>{lang === 'zh' ? '备份周期' : 'Interval'}</Label>
                  <Select value={intervalHours} onValueChange={setIntervalHours}>
                    <SelectTrigger className="h-8 text-xs"><SelectValue /></SelectTrigger>
                    <SelectContent>
                      <SelectItem value="6">{lang === 'zh' ? '每 6 小时' : 'Every 6h'}</SelectItem>
                      <SelectItem value="12">{lang === 'zh' ? '每 12 小时' : 'Every 12h'}</SelectItem>
                      <SelectItem value="24">{lang === 'zh' ? '每天 (24h)' : 'Daily (24h)'}</SelectItem>
                      <SelectItem value="168">{lang === 'zh' ? '每周 (7d)' : 'Weekly (7d)'}</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
                <div className="space-y-1">
                  <Label>{lang === 'zh' ? '保留份数' : 'Keep Copies'}</Label>
                  <Input type="number" min={1} max={90} className="h-8 font-mono text-xs" value={retention} onChange={(e) => setRetention(e.target.value)} />
                </div>
              </div>
              <Button type="submit" size="sm" variant="outline" className="w-full">
                <Plus className="h-3.5 w-3.5" /> {lang === 'zh' ? '添加定时策略' : 'Save Schedule'}
              </Button>
            </form>

            {policies.length > 0 && (
              <div className="space-y-2 pt-2 border-t border-border/60">
                {policies.map((p) => (
                  <div key={p.id} className="flex items-center justify-between rounded-md border border-border/60 px-2.5 py-2 text-[11px] font-mono">
                    <div>
                      <div>{lang === 'zh' ? `每 ${p.interval_hours}h` : `Every ${p.interval_hours}h`} · {p.storage_name}</div>
                      <div className="text-[10px] text-muted-foreground">{lang === 'zh' ? `保留 ${p.retention_count} 份` : `Keep ${p.retention_count}`}</div>
                    </div>
                    <div className="flex items-center gap-1.5">
                      <Switch
                        checked={p.enabled}
                        onCheckedChange={async () => {
                          await api.toggleBackupPolicy(p.id, !p.enabled)
                          await load()
                        }}
                      />
                      <Button
                        variant="ghost"
                        size="icon"
                        className="h-6 w-6 text-rose-400"
                        onClick={async () => {
                          await api.deleteBackupPolicy(p.id)
                          await load()
                        }}
                      >
                        <Trash2 className="h-3 w-3" />
                      </Button>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </CardContent>
        </Card>

        <Card className="lg:col-span-2">
          <CardHeader>
            <CardTitle>{lang === 'zh' ? `备份快照列表 (${records.length})` : `Backup Snapshots (${records.length})`}</CardTitle>
            <CardDescription>
              {lang === 'zh' ? '支持本地下载或直接一键恢复到当前数据库容器。' : 'Download archives locally or trigger one-click restore.'}
            </CardDescription>
          </CardHeader>
          <CardContent>
            {records.length === 0 ? (
              <div className="py-12 text-center text-xs font-mono text-muted-foreground">
                {lang === 'zh' ? '暂无备份记录，点击左侧「立即执行一次备份」创建首个快照。' : 'No backups yet. Click "Run Backup Now" to create one.'}
              </div>
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{lang === 'zh' ? '快照文件' : 'Archive'}</TableHead>
                    <TableHead>{lang === 'zh' ? '状态' : 'Status'}</TableHead>
                    <TableHead className="text-right">{lang === 'zh' ? '大小' : 'Size'}</TableHead>
                    <TableHead>{lang === 'zh' ? '时间' : 'Created'}</TableHead>
                    <TableHead className="text-right">{lang === 'zh' ? '操作' : 'Actions'}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {records.map((r) => (
                    <TableRow key={r.id} className="font-mono">
                      <TableCell>
                        <div className="truncate max-w-[200px]" title={r.filename}>{r.filename}</div>
                        {r.remote_key && <Badge variant="info" className="text-[9px] mt-0.5">S3 Synced</Badge>}
                      </TableCell>
                      <TableCell>
                        <Badge variant={r.status === 'success' ? 'success' : r.status === 'failed' ? 'destructive' : 'warning'}>
                          {r.status}
                        </Badge>
                      </TableCell>
                      <TableCell className="text-right tabular-nums">{formatBytes(r.size_bytes)}</TableCell>
                      <TableCell className="text-muted-foreground" title={formatDateTime(r.created_at, lang)}>
                        {formatRelativeTime(r.created_at, lang)}
                      </TableCell>
                      <TableCell className="text-right">
                        <div className="inline-flex items-center gap-1">
                          {r.status === 'success' && (
                            <>
                              <Button size="sm" variant="outline" className="h-7 px-2 text-[11px]" onClick={() => handleRestore(r)} disabled={restoringId === r.id}>
                                <RotateCcw className="h-3 w-3" /> {restoringId === r.id ? '...' : lang === 'zh' ? '恢复' : 'Restore'}
                              </Button>
                              <Button size="icon" variant="ghost" className="h-7 w-7" asChild>
                                <a href={`/api/v1/backups/records/${r.id}/download`} download>
                                  <Download className="h-3.5 w-3.5" />
                                </a>
                              </Button>
                            </>
                          )}
                        </div>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            )}
          </CardContent>
        </Card>
      </div>
    </div>
  )
}
