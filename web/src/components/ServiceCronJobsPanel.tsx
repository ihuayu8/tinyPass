import React, { useEffect, useState } from 'react'
import { toast } from 'sonner'
import { Clock, Edit3, Loader2, Play, Plus, RefreshCw, Terminal, Trash2 } from 'lucide-react'
import { api, type CronJob, type CronRun, type Service } from '@/lib/api'
import { formatDateTime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Input, Label, Switch } from '@/components/ui/primitives'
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
} from '@/components/ui/overlays'

const CRON_PRESETS = [
  { expr: '*/5 * * * *', labelZh: '每 5 分钟', labelEn: 'Every 5m' },
  { expr: '0 * * * *', labelZh: '每小时', labelEn: 'Hourly' },
  { expr: '0 2 * * *', labelZh: '每天 02:00', labelEn: 'Daily 02:00' },
  { expr: '0 3 * * 0', labelZh: '每周日 03:00', labelEn: 'Weekly Sun 03:00' },
]

interface Props {
  projectId: string
  serviceId?: string
  services?: Service[]
}

export function ServiceCronJobsPanel({ projectId, serviceId, services = [] }: Props) {
  const { lang } = useI18n()
  const [jobs, setJobs] = useState<CronJob[]>([])
  const [loading, setLoading] = useState(false)
  const [runningId, setRunningId] = useState<string | null>(null)

  // Editor modal
  const [open, setOpen] = useState(false)
  const [editingId, setEditingId] = useState<string | null>(null)
  const [name, setName] = useState('')
  const [targetSvcId, setTargetSvcId] = useState(serviceId || '')
  const [mode, setMode] = useState<'exec' | 'container'>('exec')
  const [cronExpr, setCronExpr] = useState('0 2 * * *')
  const [command, setCommand] = useState('')
  const [image, setImage] = useState('')
  const [timeoutSec, setTimeoutSec] = useState('300')
  const [notifyOnFail, setNotifyOnFail] = useState(true)

  // Runs modal
  const [runsJob, setRunsJob] = useState<CronJob | null>(null)
  const [runs, setRuns] = useState<CronRun[]>([])
  const [selectedRun, setSelectedRun] = useState<CronRun | null>(null)

  const loadJobs = async () => {
    setLoading(true)
    try {
      const list = await api.listCronJobs(serviceId ? { service_id: serviceId } : { project_id: projectId })
      setJobs(list)
    } catch (err: any) {
      toast.error(err?.message || 'Load cron jobs failed')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    loadJobs()
  }, [projectId, serviceId])

  const loadRuns = async (job: CronJob) => {
    try {
      const list = await api.listCronRuns(job.id)
      setRuns(list)
      setSelectedRun((prev) => {
        if (!prev) return list[0] || null
        return list.find((r) => r.id === prev.id) || list[0] || null
      })
    } catch {}
  }

  useEffect(() => {
    if (!runsJob) return
    loadRuns(runsJob)
    const timer = setInterval(() => {
      loadRuns(runsJob)
    }, 2500)
    return () => clearInterval(timer)
  }, [runsJob?.id])

  const openCreate = () => {
    setEditingId(null)
    setName('')
    setTargetSvcId(serviceId || services[0]?.id || '')
    setMode('exec')
    setCronExpr('0 2 * * *')
    setCommand('')
    setImage('')
    setTimeoutSec('300')
    setNotifyOnFail(true)
    setOpen(true)
  }

  const openEdit = (j: CronJob) => {
    setEditingId(j.id)
    setName(j.name)
    setTargetSvcId(j.service_id || serviceId || '')
    setMode(j.mode || 'exec')
    setCronExpr(j.cron_expr)
    setCommand(j.command)
    setImage(j.image || '')
    setTimeoutSec(String(j.timeout_sec || 300))
    setNotifyOnFail(j.notify_on_fail)
    setOpen(true)
  }

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault()
    const payload: Partial<CronJob> = {
      project_id: projectId,
      service_id: serviceId || targetSvcId,
      name,
      mode,
      cron_expr: cronExpr,
      command,
      image: mode === 'container' ? image : '',
      timeout_sec: Math.max(10, Number(timeoutSec) || 300),
      notify_on_fail: notifyOnFail,
    }
    try {
      if (editingId) {
        await api.updateCronJob(editingId, payload)
        toast.success(lang === 'zh' ? '定时任务已更新' : 'Cron job updated')
      } else {
        await api.createCronJob(payload)
        toast.success(lang === 'zh' ? '定时任务已创建' : 'Cron job created')
      }
      setOpen(false)
      await loadJobs()
    } catch (err: any) {
      toast.error(err?.message || 'Save failed')
    }
  }

  const handleToggle = async (j: CronJob) => {
    try {
      await api.updateCronJob(j.id, { enabled: !j.enabled })
      await loadJobs()
    } catch (err: any) {
      toast.error(err?.message || 'Update failed')
    }
  }

  const handleDelete = async (id: string) => {
    try {
      await api.deleteCronJob(id)
      toast.success(lang === 'zh' ? '定时任务已删除' : 'Cron job deleted')
      await loadJobs()
    } catch (err: any) {
      toast.error(err?.message || 'Delete failed')
    }
  }

  const handleRunNow = async (j: CronJob) => {
    setRunningId(j.id)
    try {
      await api.runCronJobNow(j.id)
      toast.success(lang === 'zh' ? '已触发执行，正在查看日志' : 'Execution started')
      setRunsJob(j)
      await loadJobs()
    } catch (err: any) {
      toast.error(err?.message || 'Trigger failed')
    } finally {
      setRunningId(null)
    }
  }

  const statusBadge = (st: string) => {
    if (st === 'success') return <Badge variant="success">{lang === 'zh' ? '成功' : 'Success'}</Badge>
    if (st === 'failed') return <Badge variant="destructive">{lang === 'zh' ? '失败' : 'Failed'}</Badge>
    if (st === 'running') return <Badge variant="warning">{lang === 'zh' ? '运行中' : 'Running'}</Badge>
    return <Badge variant="secondary">{lang === 'zh' ? '未执行' : 'Idle'}</Badge>
  }

  return (
    <Card>
      <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-2">
        <div>
          <CardTitle className="flex items-center gap-2">
            <Clock className="h-4 w-4 text-sky-400" />
            {lang === 'zh' ? '业务定时任务 (Cron Jobs)' : 'Scheduled Cron Jobs'}
          </CardTitle>
          <CardDescription>
            {lang === 'zh'
              ? '按标准 5 位 Cron 表达式定期在服务容器内执行命令（如 Laravel Schedule、数据同步、缓存清理），或启动一次性临时容器。'
              : 'Schedule commands inside running service containers or ephemeral Docker containers using standard 5-field cron syntax.'}
          </CardDescription>
        </div>
        <div className="flex items-center gap-2">
          <Button variant="outline" size="sm" onClick={loadJobs} disabled={loading}>
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
          </Button>
          <Button size="sm" onClick={openCreate}>
            <Plus className="h-3.5 w-3.5" /> {lang === 'zh' ? '新建定时任务' : 'New Cron Job'}
          </Button>
        </div>
      </CardHeader>
      <CardContent>
        {jobs.length === 0 ? (
          <div className="py-10 text-center text-xs text-muted-foreground">
            <Clock className="mx-auto h-6 w-6 mb-2 opacity-40" />
            {lang === 'zh' ? '暂无定时任务，点击「新建定时任务」创建。' : 'No cron jobs configured yet.'}
          </div>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{lang === 'zh' ? '任务名称' : 'Name'}</TableHead>
                {!serviceId && <TableHead>{lang === 'zh' ? '目标服务' : 'Service'}</TableHead>}
                <TableHead>{lang === 'zh' ? '表达式 / 模式' : 'Schedule / Mode'}</TableHead>
                <TableHead>{lang === 'zh' ? '执行命令' : 'Command'}</TableHead>
                <TableHead>{lang === 'zh' ? '最近状态 / 下次执行' : 'Last / Next Run'}</TableHead>
                <TableHead>{lang === 'zh' ? '启用' : 'Enabled'}</TableHead>
                <TableHead className="text-right">{lang === 'zh' ? '操作' : 'Actions'}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {jobs.map((j) => (
                <TableRow key={j.id}>
                  <TableCell className="font-medium">{j.name}</TableCell>
                  {!serviceId && (
                    <TableCell className="text-xs text-muted-foreground">
                      {j.service_name || j.image || '-'}
                    </TableCell>
                  )}
                  <TableCell>
                    <div className="flex flex-col gap-1">
                      <span className="font-mono text-xs">{j.cron_expr}</span>
                      <Badge variant="outline" className="w-fit text-[10px]">
                        {j.mode === 'container' ? (lang === 'zh' ? '临时容器' : 'Container') : (lang === 'zh' ? '容器内 Exec' : 'Container Exec')}
                      </Badge>
                    </div>
                  </TableCell>
                  <TableCell className="max-w-[220px] truncate font-mono text-xs text-muted-foreground" title={j.command}>
                    {j.command}
                  </TableCell>
                  <TableCell>
                    <div className="flex flex-col gap-1 text-[11px]">
                      <div className="flex items-center gap-1.5">
                        {statusBadge(j.last_status)}
                        {j.last_run_at > 0 && <span className="text-muted-foreground">{formatDateTime(j.last_run_at, lang)}</span>}
                      </div>
                      {j.enabled && j.next_run_at > 0 && (
                        <span className="font-mono text-[10px] text-muted-foreground">
                          {lang === 'zh' ? '下次: ' : 'Next: '}{formatDateTime(j.next_run_at, lang)}
                        </span>
                      )}
                    </div>
                  </TableCell>
                  <TableCell>
                    <Switch checked={j.enabled} onCheckedChange={() => handleToggle(j)} />
                  </TableCell>
                  <TableCell className="text-right space-x-1">
                    <Button
                      variant="outline"
                      size="sm"
                      className="h-7 px-2 text-xs"
                      disabled={runningId === j.id}
                      onClick={() => handleRunNow(j)}
                    >
                      {runningId === j.id ? <Loader2 className="h-3 w-3 animate-spin" /> : <Play className="h-3 w-3" />}
                      {lang === 'zh' ? '立即执行' : 'Run'}
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon"
                      className="h-7 w-7"
                      title={lang === 'zh' ? '执行历史与日志' : 'Run logs'}
                      onClick={() => { setSelectedRun(null); setRunsJob(j) }}
                    >
                      <Terminal className="h-3.5 w-3.5" />
                    </Button>
                    <Button variant="ghost" size="icon" className="h-7 w-7" onClick={() => openEdit(j)}>
                      <Edit3 className="h-3.5 w-3.5" />
                    </Button>
                    <Button variant="ghost" size="icon" className="h-7 w-7 text-rose-400" onClick={() => handleDelete(j.id)}>
                      <Trash2 className="h-3.5 w-3.5" />
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </CardContent>

      {/* Create / Edit Dialog */}
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>{editingId ? (lang === 'zh' ? '编辑定时任务' : 'Edit Cron Job') : (lang === 'zh' ? '新建定时任务' : 'New Cron Job')}</DialogTitle>
            <DialogDescription>
              {lang === 'zh'
                ? '支持标准 5 位 Cron（分 时 日 月 周）或快捷宏（@hourly / @daily / @every 10m）。'
                : 'Supports 5-field cron expressions or macros (@hourly, @daily, @every 10m).'}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleSave} className="space-y-3.5">
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '任务名称' : 'Job Name'}</Label>
                <Input placeholder={lang === 'zh' ? '例如：每日清理过期会话' : 'e.g. Daily Cleanup'} value={name} onChange={(e) => setName(e.target.value)} required />
              </div>
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '执行方式' : 'Execution Mode'}</Label>
                <Select value={mode} onValueChange={(v) => setMode(v as 'exec' | 'container')}>
                  <SelectTrigger><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="exec">{lang === 'zh' ? '在服务容器内执行 (docker exec)' : 'Inside Service Container (exec)'}</SelectItem>
                    <SelectItem value="container">{lang === 'zh' ? '启动一次性临时容器 (docker run --rm)' : 'Ephemeral Container (run --rm)'}</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            </div>

            {!serviceId && services.length > 0 && (
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '绑定服务' : 'Target Service'}</Label>
                <Select value={targetSvcId} onValueChange={setTargetSvcId}>
                  <SelectTrigger><SelectValue placeholder={lang === 'zh' ? '选择服务' : 'Select service'} /></SelectTrigger>
                  <SelectContent>
                    {services.map((s) => (
                      <SelectItem key={s.id} value={s.id}>{s.name} ({s.type})</SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            )}

            {mode === 'container' && (
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '临时容器镜像（留空则沿用服务镜像）' : 'Container Image (optional if service selected)'}</Label>
                <Input className="font-mono" placeholder="alpine:3.21 / curlimages/curl" value={image} onChange={(e) => setImage(e.target.value)} />
              </div>
            )}

            <div className="space-y-1.5">
              <div className="flex items-center justify-between">
                <Label>Cron {lang === 'zh' ? '表达式' : 'Expression'}</Label>
                <div className="flex flex-wrap gap-1">
                  {CRON_PRESETS.map((p) => (
                    <button
                      type="button"
                      key={p.expr}
                      onClick={() => setCronExpr(p.expr)}
                      className="rounded border border-border px-1.5 py-0.5 text-[10px] text-muted-foreground hover:bg-muted"
                    >
                      {lang === 'zh' ? p.labelZh : p.labelEn}
                    </button>
                  ))}
                </div>
              </div>
              <Input className="font-mono" placeholder="0 2 * * *" value={cronExpr} onChange={(e) => setCronExpr(e.target.value)} required />
            </div>

            <div className="space-y-1.5">
              <Label>{lang === 'zh' ? 'Shell 命令 (/bin/sh -c)' : 'Shell Command (/bin/sh -c)'}</Label>
              <Input
                className="font-mono"
                placeholder="php artisan schedule:run"
                value={command}
                onChange={(e) => setCommand(e.target.value)}
                required
              />
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 items-center">
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '超时时间 (秒)' : 'Timeout (sec)'}</Label>
                <Input type="number" min="10" max="3600" className="font-mono" value={timeoutSec} onChange={(e) => setTimeoutSec(e.target.value)} />
              </div>
              <div className="flex items-center justify-between rounded-md border border-border px-3 py-2 mt-4 sm:mt-5">
                <Label className="text-xs cursor-pointer">{lang === 'zh' ? '失败时发送通知' : 'Notify on Failure'}</Label>
                <Switch checked={notifyOnFail} onCheckedChange={setNotifyOnFail} />
              </div>
            </div>

            <DialogFooter>
              <Button type="submit">{lang === 'zh' ? '保存任务' : 'Save Job'}</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Run History & Logs Dialog */}
      <Dialog open={!!runsJob} onOpenChange={(o) => !o && setRunsJob(null)}>
        <DialogContent className="max-w-3xl">
          <DialogHeader>
            <DialogTitle>{runsJob?.name} — {lang === 'zh' ? '执行历史与日志' : 'Execution History'}</DialogTitle>
            <DialogDescription className="font-mono text-xs">{runsJob?.cron_expr} · {runsJob?.command}</DialogDescription>
          </DialogHeader>
          <div className="grid grid-cols-1 gap-3 md:grid-cols-3">
            <div className="max-h-[340px] space-y-1.5 overflow-y-auto pr-1">
              {runs.length === 0 ? (
                <div className="py-8 text-center text-xs text-muted-foreground">{lang === 'zh' ? '暂无执行记录' : 'No runs yet'}</div>
              ) : (
                runs.map((r) => (
                  <div
                    key={r.id}
                    onClick={() => setSelectedRun(r)}
                    className={`cursor-pointer rounded-md border p-2 text-xs transition ${
                      selectedRun?.id === r.id ? 'border-primary bg-primary/10' : 'border-border hover:bg-muted/40'
                    }`}
                  >
                    <div className="flex items-center justify-between">
                      {statusBadge(r.status)}
                      <span className="font-mono text-[10px] text-muted-foreground">{r.duration_ms}ms</span>
                    </div>
                    <div className="mt-1 font-mono text-[10px] text-muted-foreground">
                      {formatDateTime(r.started_at, lang)} · exit {r.exit_code}
                    </div>
                  </div>
                ))
              )}
            </div>
            <div className="md:col-span-2">
              {selectedRun?.error_msg && (
                <div className="mb-2 rounded-md border border-rose-500/30 bg-rose-500/10 px-2.5 py-1.5 text-xs text-rose-300">
                  {selectedRun.error_msg}
                </div>
              )}
              <div className="h-[320px] overflow-auto rounded-lg border border-border bg-[#06070a] p-3 font-mono text-[11px] leading-relaxed text-zinc-200 whitespace-pre-wrap break-all">
                {selectedRun ? (selectedRun.output || (selectedRun.status === 'running' ? '正在执行...' : '(无标准输出)')) : (lang === 'zh' ? '请选择左侧执行记录查看输出' : 'Select a run to inspect output')}
              </div>
            </div>
          </div>
        </DialogContent>
      </Dialog>
    </Card>
  )
}
