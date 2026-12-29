import React, { useEffect, useState } from 'react'
import { toast } from 'sonner'
import { Bell, Plus, Trash2 } from 'lucide-react'
import { api, type AlertEvent, type AlertRule } from '@/lib/api'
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
  DialogTrigger,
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

export function AlertsPage() {
  const { lang, t } = useI18n()
  const [rules, setRules] = useState<AlertRule[]>([])
  const [events, setEvents] = useState<AlertEvent[]>([])
  const [open, setOpen] = useState(false)

  const [name, setName] = useState('')
  const [scope, setScope] = useState<'node' | 'container' | 'app'>('node')
  const [metricType, setMetricType] = useState('cpu_pct')
  const [threshold, setThreshold] = useState('85')
  const [channelType, setChannelType] = useState<'webhook' | 'feishu' | 'dingtalk' | 'discord'>('webhook')
  const [webhookUrl, setWebhookUrl] = useState('')

  const metricsByScope: Record<string, { value: string; label: string }[]> = {
    node: [
      { value: 'cpu_pct', label: lang === 'zh' ? '宿主机 CPU %' : 'Host CPU %' },
      { value: 'mem_pct', label: lang === 'zh' ? '宿主机内存 %' : 'Host Memory %' },
      { value: 'disk_pct', label: lang === 'zh' ? '宿主机磁盘 %' : 'Host Disk %' },
      { value: 'load1', label: lang === 'zh' ? '系统负载 (1m)' : 'Load Average (1m)' },
      { value: 'node_offline', label: lang === 'zh' ? '节点离线失联' : 'Node Offline' },
    ],
    container: [
      { value: 'container_down', label: lang === 'zh' ? '容器异常退出 / OOM（实时）' : 'Container Crash / OOM (Instant)' },
      { value: 'cpu_pct', label: lang === 'zh' ? '容器 CPU %' : 'Container CPU %' },
      { value: 'mem_pct', label: lang === 'zh' ? '容器内存 %' : 'Container Memory %' },
      { value: 'restart_count', label: lang === 'zh' ? '容器重启次数' : 'Container Restarts' },
    ],
    app: [
      { value: 'err_5xx_rate', label: lang === 'zh' ? 'HTTP 5xx 错误率 (%)' : 'HTTP 5xx Error Rate (%)' },
      { value: 'p99_ms', label: lang === 'zh' ? 'P99 响应延迟 (ms)' : 'P99 Latency (ms)' },
      { value: 'rps', label: lang === 'zh' ? '每秒请求数 (RPS)' : 'Requests / sec' },
    ],
  }

  const load = async () => {
    try {
      const [r, e] = await Promise.all([api.listAlertRules(), api.listAlertEvents()])
      setRules(r)
      setEvents(e)
    } catch {}
  }

  useEffect(() => {
    load()
  }, [])

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      await api.createAlertRule({
        name,
        scope,
        target_id: '*',
        metric_type: metricType,
        operator: 'gt',
        threshold: Number(threshold) || 0,
        cooldown_sec: 300,
        channel_type: channelType,
        webhook_url: webhookUrl,
      })
      toast.success(lang === 'zh' ? '告警规则已创建' : 'Alert rule created')
      setOpen(false)
      setName('')
      setWebhookUrl('')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    }
  }

  const handleToggle = async (r: AlertRule) => {
    try {
      await api.toggleAlertRule(r.id, !r.enabled)
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Update failed')
    }
  }

  const handleDelete = async (id: string) => {
    try {
      await api.deleteAlertRule(id)
      toast.success(lang === 'zh' ? '规则已删除' : 'Alert rule removed')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Delete failed')
    }
  }

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">{t('alerts.title')}</h1>
          <p className="text-xs text-muted-foreground mt-1">{t('alerts.subtitle')}</p>
        </div>

        <Dialog open={open} onOpenChange={setOpen}>
          <DialogTrigger asChild>
            <Button size="sm">
              <Plus className="h-3.5 w-3.5" /> {t('alerts.newRule')}
            </Button>
          </DialogTrigger>
          <DialogContent>
            <DialogHeader>
              <DialogTitle>{t('alerts.createTitle')}</DialogTitle>
              <DialogDescription>{t('alerts.createDesc')}</DialogDescription>
            </DialogHeader>
            <form onSubmit={handleCreate} className="space-y-3.5">
              <div className="space-y-1.5">
                <Label>{t('alerts.ruleName')}</Label>
                <Input placeholder={t('alerts.ruleNamePlaceholder')} value={name} onChange={(e) => setName(e.target.value)} required />
              </div>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label>{t('alerts.scope')}</Label>
                  <Select
                    value={scope}
                    onValueChange={(v) => {
                      const s = v as 'node' | 'container' | 'app'
                      setScope(s)
                      setMetricType(metricsByScope[s][0].value)
                    }}
                  >
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>
                      <SelectItem value="node">{t('alerts.scopeNode')}</SelectItem>
                      <SelectItem value="container">{t('alerts.scopeContainer')}</SelectItem>
                      <SelectItem value="app">{t('alerts.scopeApp')}</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
                <div className="space-y-1.5">
                  <Label>{t('alerts.metric')}</Label>
                  <Select value={metricType} onValueChange={setMetricType}>
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>
                      {metricsByScope[scope].map((m) => (
                        <SelectItem key={m.value} value={m.value}>{m.label}</SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
              </div>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label>{t('alerts.threshold')}</Label>
                  <Input type="number" step="0.1" className="font-mono" value={threshold} onChange={(e) => setThreshold(e.target.value)} required />
                </div>
                <div className="space-y-1.5">
                  <Label>{t('alerts.channel')}</Label>
                  <Select value={channelType} onValueChange={(v) => setChannelType(v as any)}>
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>
                      <SelectItem value="webhook">{lang === 'zh' ? '通用 Webhook' : 'Generic Webhook'}</SelectItem>
                      <SelectItem value="feishu">{lang === 'zh' ? '飞书机器人' : 'Feishu / Lark'}</SelectItem>
                      <SelectItem value="dingtalk">{lang === 'zh' ? '钉钉机器人' : 'DingTalk'}</SelectItem>
                      <SelectItem value="discord">Discord</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
              </div>
              <div className="space-y-1.5">
                <Label>{t('alerts.webhookUrl')}</Label>
                <Input className="font-mono" placeholder="https://open.feishu.cn/open-apis/bot/v2/hook/..." value={webhookUrl} onChange={(e) => setWebhookUrl(e.target.value)} />
              </div>
              <DialogFooter>
                <Button type="submit">{t('alerts.createBtn')}</Button>
              </DialogFooter>
            </form>
          </DialogContent>
        </Dialog>
      </div>

      <Card>
        <CardHeader>
          <CardTitle>{t('alerts.activeRules')} ({rules.length})</CardTitle>
          <CardDescription>{t('alerts.activeRulesDesc')}</CardDescription>
        </CardHeader>
        <CardContent>
          {rules.length === 0 ? (
            <div className="py-10 text-center text-xs text-muted-foreground">
              <Bell className="mx-auto h-6 w-6 mb-2 opacity-40" />
              {t('alerts.emptyRules')}
            </div>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t('alerts.colRule')}</TableHead>
                  <TableHead>{t('alerts.colScope')}</TableHead>
                  <TableHead>{t('alerts.colCondition')}</TableHead>
                  <TableHead>{t('alerts.colChannel')}</TableHead>
                  <TableHead>{t('alerts.colEnabled')}</TableHead>
                  <TableHead className="text-right">{t('common.action')}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {rules.map((r) => (
                  <TableRow key={r.id}>
                    <TableCell className="font-medium">{r.name}</TableCell>
                    <TableCell><Badge variant="info">{r.scope}</Badge></TableCell>
                    <TableCell className="font-mono">{r.metric_type} &gt; {r.threshold}</TableCell>
                    <TableCell className="font-mono text-muted-foreground">{r.channel_type}</TableCell>
                    <TableCell>
                      <Switch checked={r.enabled} onCheckedChange={() => handleToggle(r)} />
                    </TableCell>
                    <TableCell className="text-right">
                      <Button variant="ghost" size="icon" className="h-7 w-7 text-rose-400" onClick={() => handleDelete(r.id)}>
                        <Trash2 className="h-3.5 w-3.5" />
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>{t('alerts.eventsTitle')}</CardTitle>
          <CardDescription>{t('alerts.eventsDesc')}</CardDescription>
        </CardHeader>
        <CardContent>
          {events.length === 0 ? (
            <div className="py-8 text-center text-xs font-mono text-muted-foreground">{t('alerts.noEvents')}</div>
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t('common.time')}</TableHead>
                  <TableHead>{t('alerts.colScope')}</TableHead>
                  <TableHead>{t('alerts.colRule')}</TableHead>
                  <TableHead>{t('alerts.colMsg')}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {events.map((ev) => (
                  <TableRow key={ev.id}>
                    <TableCell className="font-mono text-muted-foreground">{formatDateTime(ev.created_at, lang)}</TableCell>
                    <TableCell><Badge variant="destructive">{ev.scope}</Badge></TableCell>
                    <TableCell className="font-medium">{ev.rule_name}</TableCell>
                    <TableCell className="text-muted-foreground">{ev.message}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </CardContent>
      </Card>
    </div>
  )
}
