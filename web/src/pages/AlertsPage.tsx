import React, { useEffect, useMemo, useState } from 'react'
import { toast } from 'sonner'
import { Bell, CheckCircle2, Edit3, Loader2, Mail, Plus, Send, Trash2 } from 'lucide-react'
import { api, type AlertEvent, type AlertRule, type NodeItem, type NotificationChannel, type Service } from '@/lib/api'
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
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
} from '@/components/ui/overlays'

const CHANNEL_TYPES: { value: NotificationChannel['type']; labelZh: string; labelEn: string }[] = [
  { value: 'wecom', labelZh: '企业微信机器人', labelEn: 'WeCom Bot' },
  { value: 'feishu', labelZh: '飞书机器人', labelEn: 'Feishu / Lark' },
  { value: 'dingtalk', labelZh: '钉钉机器人', labelEn: 'DingTalk' },
  { value: 'telegram', labelZh: 'Telegram 机器人', labelEn: 'Telegram Bot' },
  { value: 'slack', labelZh: 'Slack Incoming Webhook', labelEn: 'Slack Webhook' },
  { value: 'discord', labelZh: 'Discord Webhook', labelEn: 'Discord Webhook' },
  { value: 'email', labelZh: 'SMTP 邮件', labelEn: 'SMTP Email' },
  { value: 'webhook', labelZh: '通用 JSON Webhook', labelEn: 'Generic Webhook' },
]

const EVENT_OPTIONS: { key: string; labelZh: string; labelEn: string }[] = [
  { key: 'deploy_failed', labelZh: '部署失败', labelEn: 'Deploy Failed' },
  { key: 'deploy_success', labelZh: '部署成功', labelEn: 'Deploy Success' },
  { key: 'backup_failed', labelZh: '备份失败', labelEn: 'Backup Failed' },
  { key: 'cert_expiring', labelZh: 'HTTPS 证书即将过期', labelEn: 'Cert Expiring' },
  { key: 'cron_failed', labelZh: '定时任务失败', labelEn: 'Cron Job Failed' },
  { key: 'alert_fired', labelZh: '监控告警触发', labelEn: 'Alert Fired' },
]

const OPERATORS: { value: AlertRule['operator']; symbol: string }[] = [
  { value: 'gt', symbol: '>' },
  { value: 'gte', symbol: '≥' },
  { value: 'lt', symbol: '<' },
  { value: 'lte', symbol: '≤' },
  { value: 'eq', symbol: '=' },
]

export function AlertsPage() {
  const { lang, t } = useI18n()
  const [rules, setRules] = useState<AlertRule[]>([])
  const [events, setEvents] = useState<AlertEvent[]>([])
  const [channels, setChannels] = useState<NotificationChannel[]>([])
  const [nodes, setNodes] = useState<NodeItem[]>([])
  const [services, setServices] = useState<Service[]>([])

  // Rule modal state (create & edit)
  const [ruleOpen, setRuleOpen] = useState(false)
  const [editingRuleId, setEditingRuleId] = useState<string | null>(null)
  const [name, setName] = useState('')
  const [scope, setScope] = useState<'node' | 'container' | 'app'>('node')
  const [targetId, setTargetId] = useState('*')
  const [metricType, setMetricType] = useState('cpu_pct')
  const [operator, setOperator] = useState<AlertRule['operator']>('gt')
  const [threshold, setThreshold] = useState('85')
  const [cooldownSec, setCooldownSec] = useState('300')
  const [channelId, setChannelId] = useState('__custom__')
  const [channelType, setChannelType] = useState<AlertRule['channel_type']>('webhook')
  const [webhookUrl, setWebhookUrl] = useState('')

  // Channel modal state (create & edit)
  const [chOpen, setChOpen] = useState(false)
  const [editingChId, setEditingChId] = useState<string | null>(null)
  const [chName, setChName] = useState('')
  const [chType, setChType] = useState<NotificationChannel['type']>('wecom')
  const [chConfig, setChConfig] = useState<Record<string, string>>({})
  const [chEvents, setChEvents] = useState<string[]>(['deploy_failed', 'backup_failed', 'cert_expiring', 'cron_failed', 'alert_fired'])
  const [testingChId, setTestingChId] = useState<string | null>(null)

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
      const [r, e, c, n, s] = await Promise.all([
        api.listAlertRules(),
        api.listAlertEvents(),
        api.listNotificationChannels(),
        api.listNodes().catch(() => [] as NodeItem[]),
        api.listServices().catch(() => [] as Service[]),
      ])
      setRules(r)
      setEvents(e)
      setChannels(c)
      setNodes(n)
      setServices(s)
    } catch {}
  }

  useEffect(() => {
    load()
  }, [])

  const channelMap = useMemo(() => {
    const m = new Map<string, NotificationChannel>()
    channels.forEach((c) => m.set(c.id, c))
    return m
  }, [channels])

  const targetName = (r: AlertRule) => {
    if (!r.target_id || r.target_id === '*') return lang === 'zh' ? '全部目标' : 'All'
    if (r.scope === 'node') {
      return nodes.find((n) => n.id === r.target_id)?.name || r.target_id.slice(0, 8)
    }
    return services.find((s) => s.id === r.target_id)?.name || r.target_id.slice(0, 8)
  }

  const opSymbol = (op: string) => OPERATORS.find((o) => o.value === op)?.symbol || '>'

  const openCreateRule = () => {
    setEditingRuleId(null)
    setName('')
    setScope('node')
    setTargetId('*')
    setMetricType('cpu_pct')
    setOperator('gt')
    setThreshold('85')
    setCooldownSec('300')
    setChannelId(channels.length > 0 ? channels[0].id : '__custom__')
    setChannelType('webhook')
    setWebhookUrl('')
    setRuleOpen(true)
  }

  const openEditRule = (r: AlertRule) => {
    setEditingRuleId(r.id)
    setName(r.name)
    setScope(r.scope)
    setTargetId(r.target_id || '*')
    setMetricType(r.metric_type)
    setOperator(r.operator || 'gt')
    setThreshold(String(r.threshold))
    setCooldownSec(String(r.cooldown_sec || 300))
    setChannelId(r.channel_id ? r.channel_id : '__custom__')
    setChannelType(r.channel_type || 'webhook')
    setWebhookUrl(r.webhook_url || '')
    setRuleOpen(true)
  }

  const handleSaveRule = async (e: React.FormEvent) => {
    e.preventDefault()
    const payload: Partial<AlertRule> = {
      name,
      scope,
      target_id: targetId || '*',
      metric_type: metricType,
      operator,
      threshold: Number(threshold) || 0,
      cooldown_sec: Math.max(30, Number(cooldownSec) || 300),
      channel_id: channelId === '__custom__' ? '' : channelId,
      channel_type: channelId === '__custom__' ? channelType : (channelMap.get(channelId)?.type || 'webhook'),
      webhook_url: channelId === '__custom__' ? webhookUrl : '',
    }
    try {
      if (editingRuleId) {
        await api.updateAlertRule(editingRuleId, payload)
        toast.success(lang === 'zh' ? '告警规则已更新' : 'Alert rule updated')
      } else {
        await api.createAlertRule(payload)
        toast.success(lang === 'zh' ? '告警规则已创建' : 'Alert rule created')
      }
      setRuleOpen(false)
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    }
  }

  const handleToggleRule = async (r: AlertRule) => {
    try {
      await api.toggleAlertRule(r.id, !r.enabled)
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Update failed')
    }
  }

  const handleDeleteRule = async (id: string) => {
    try {
      await api.deleteAlertRule(id)
      toast.success(lang === 'zh' ? '规则已删除' : 'Alert rule removed')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Delete failed')
    }
  }

  // ---- Notification Channels ----
  const openCreateChannel = () => {
    setEditingChId(null)
    setChName('')
    setChType('wecom')
    setChConfig({})
    setChEvents(['deploy_failed', 'backup_failed', 'cert_expiring', 'cron_failed', 'alert_fired'])
    setChOpen(true)
  }

  const openEditChannel = (ch: NotificationChannel) => {
    setEditingChId(ch.id)
    setChName(ch.name)
    setChType(ch.type)
    setChConfig({ ...(ch.config || {}) })
    setChEvents([...(ch.events || [])])
    setChOpen(true)
  }

  const toggleEventSub = (evKey: string) => {
    setChEvents((prev) => (prev.includes(evKey) ? prev.filter((k) => k !== evKey) : [...prev, evKey]))
  }

  const handleSaveChannel = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      if (editingChId) {
        await api.updateNotificationChannel(editingChId, {
          name: chName,
          type: chType,
          config: chConfig,
          events: chEvents,
        })
        toast.success(lang === 'zh' ? '通知渠道已更新' : 'Channel updated')
      } else {
        await api.createNotificationChannel({
          name: chName,
          type: chType,
          config: chConfig,
          events: chEvents,
          enabled: true,
        })
        toast.success(lang === 'zh' ? '通知渠道已添加' : 'Channel created')
      }
      setChOpen(false)
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    }
  }

  const handleToggleChannel = async (ch: NotificationChannel) => {
    try {
      await api.updateNotificationChannel(ch.id, { enabled: !ch.enabled })
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    }
  }

  const handleDeleteChannel = async (id: string) => {
    try {
      await api.deleteNotificationChannel(id)
      toast.success(lang === 'zh' ? '渠道已删除' : 'Channel deleted')
      await load()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    }
  }

  const handleTestChannel = async (payload: { id?: string; name?: string; type?: string; config?: Record<string, string> }, key: string) => {
    setTestingChId(key)
    try {
      const res = await api.testNotificationChannel(payload)
      if (res.ok) {
        toast.success(res.message || (lang === 'zh' ? '测试消息发送成功' : 'Test message sent'))
      } else {
        toast.error(res.error || (lang === 'zh' ? '测试发送失败' : 'Test failed'))
      }
    } catch (err: any) {
      toast.error(err?.message || 'Test failed')
    } finally {
      setTestingChId(null)
    }
  }

  const chTypeLabel = (typ: string) => {
    const item = CHANNEL_TYPES.find((c) => c.value === typ)
    if (!item) return typ
    return lang === 'zh' ? item.labelZh : item.labelEn
  }

  const eventLabel = (key: string) => {
    const item = EVENT_OPTIONS.find((e) => e.key === key)
    if (!item) return key
    return lang === 'zh' ? item.labelZh : item.labelEn
  }

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">{t('alerts.title')}</h1>
          <p className="text-xs text-muted-foreground mt-1">
            {lang === 'zh'
              ? '统一配置多渠道通知（企微 / 飞书 / 钉钉 / Telegram / Slack / Discord / 邮件 / Webhook）以及节点与服务级监控告警规则。'
              : 'Configure global notification channels and granular node/service alert rules.'}
          </p>
        </div>

        <div className="flex items-center gap-2">
          <Button size="sm" variant="outline" onClick={openCreateChannel}>
            <Mail className="h-3.5 w-3.5" /> {lang === 'zh' ? '添加通知渠道' : 'Add Channel'}
          </Button>
          <Button size="sm" onClick={openCreateRule}>
            <Plus className="h-3.5 w-3.5" /> {t('alerts.newRule')}
          </Button>
        </div>
      </div>

      <Tabs defaultValue="rules" className="space-y-4">
        <TabsList>
          <TabsTrigger value="rules">
            {lang === 'zh' ? `告警规则与事件 (${rules.length})` : `Alert Rules & Events (${rules.length})`}
          </TabsTrigger>
          <TabsTrigger value="channels">
            {lang === 'zh' ? `通知渠道管理 (${channels.length})` : `Notification Channels (${channels.length})`}
          </TabsTrigger>
        </TabsList>

        <TabsContent value="rules" className="space-y-5">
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
                      <TableHead>{lang === 'zh' ? '监控范围 / 目标' : 'Scope / Target'}</TableHead>
                      <TableHead>{t('alerts.colCondition')}</TableHead>
                      <TableHead>{t('alerts.colChannel')}</TableHead>
                      <TableHead>{t('alerts.colEnabled')}</TableHead>
                      <TableHead className="text-right">{t('common.action')}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {rules.map((r) => {
                      const boundCh = r.channel_id ? channelMap.get(r.channel_id) : undefined
                      return (
                        <TableRow key={r.id}>
                          <TableCell className="font-medium">{r.name}</TableCell>
                          <TableCell>
                            <div className="flex items-center gap-1.5">
                              <Badge variant="info">{r.scope}</Badge>
                              <span className="text-xs text-muted-foreground">{targetName(r)}</span>
                            </div>
                          </TableCell>
                          <TableCell className="font-mono text-xs">
                            {r.metric_type} {opSymbol(r.operator)} {r.threshold}
                            <span className="ml-2 text-muted-foreground">({r.cooldown_sec || 300}s)</span>
                          </TableCell>
                          <TableCell>
                            {boundCh ? (
                              <Badge variant="secondary">{boundCh.name} ({boundCh.type})</Badge>
                            ) : (
                              <span className="font-mono text-xs text-muted-foreground">{r.channel_type || 'global'}</span>
                            )}
                          </TableCell>
                          <TableCell>
                            <Switch checked={r.enabled} onCheckedChange={() => handleToggleRule(r)} />
                          </TableCell>
                          <TableCell className="text-right space-x-1">
                            <Button variant="ghost" size="icon" className="h-7 w-7" onClick={() => openEditRule(r)}>
                              <Edit3 className="h-3.5 w-3.5" />
                            </Button>
                            <Button variant="ghost" size="icon" className="h-7 w-7 text-rose-400" onClick={() => handleDeleteRule(r.id)}>
                              <Trash2 className="h-3.5 w-3.5" />
                            </Button>
                          </TableCell>
                        </TableRow>
                      )
                    })}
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
        </TabsContent>

        <TabsContent value="channels">
          <Card>
            <CardHeader className="flex flex-row items-center justify-between gap-2">
              <div>
                <CardTitle>{lang === 'zh' ? '全局通知渠道' : 'Global Notification Channels'}</CardTitle>
                <CardDescription>
                  {lang === 'zh'
                    ? '订阅部署结果、备份失败、证书过期、定时任务失败及告警触发事件，一键推送至常用 IM 或邮件。'
                    : 'Subscribe to deployment, backup, certificate, cron, and alert events.'}
                </CardDescription>
              </div>
              <Button size="sm" onClick={openCreateChannel}>
                <Plus className="h-3.5 w-3.5" /> {lang === 'zh' ? '新建渠道' : 'New Channel'}
              </Button>
            </CardHeader>
            <CardContent>
              {channels.length === 0 ? (
                <div className="py-10 text-center text-xs text-muted-foreground">
                  <Mail className="mx-auto h-6 w-6 mb-2 opacity-40" />
                  {lang === 'zh' ? '尚未配置通知渠道，点击右上角「新建渠道」开始配置。' : 'No notification channels configured yet.'}
                </div>
              ) : (
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{lang === 'zh' ? '渠道名称' : 'Name'}</TableHead>
                      <TableHead>{lang === 'zh' ? '类型' : 'Type'}</TableHead>
                      <TableHead>{lang === 'zh' ? '订阅事件' : 'Subscribed Events'}</TableHead>
                      <TableHead>{lang === 'zh' ? '启用' : 'Enabled'}</TableHead>
                      <TableHead className="text-right">{t('common.action')}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {channels.map((ch) => (
                      <TableRow key={ch.id}>
                        <TableCell className="font-medium">{ch.name}</TableCell>
                        <TableCell><Badge variant="info">{chTypeLabel(ch.type)}</Badge></TableCell>
                        <TableCell>
                          <div className="flex flex-wrap gap-1">
                            {(ch.events || []).length === 0 ? (
                              <span className="text-xs text-muted-foreground">{lang === 'zh' ? '仅规则绑定' : 'Rule-bound only'}</span>
                            ) : (
                              ch.events.map((ev) => (
                                <Badge key={ev} variant="secondary" className="text-[10px]">
                                  {eventLabel(ev)}
                                </Badge>
                              ))
                            )}
                          </div>
                        </TableCell>
                        <TableCell>
                          <Switch checked={ch.enabled} onCheckedChange={() => handleToggleChannel(ch)} />
                        </TableCell>
                        <TableCell className="text-right space-x-1">
                          <Button
                            variant="outline"
                            size="sm"
                            className="h-7 px-2 text-xs"
                            disabled={testingChId === ch.id}
                            onClick={() => handleTestChannel({ id: ch.id }, ch.id)}
                          >
                            {testingChId === ch.id ? <Loader2 className="h-3 w-3 animate-spin" /> : <Send className="h-3 w-3" />}
                            {lang === 'zh' ? '测试' : 'Test'}
                          </Button>
                          <Button variant="ghost" size="icon" className="h-7 w-7" onClick={() => openEditChannel(ch)}>
                            <Edit3 className="h-3.5 w-3.5" />
                          </Button>
                          <Button variant="ghost" size="icon" className="h-7 w-7 text-rose-400" onClick={() => handleDeleteChannel(ch.id)}>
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
        </TabsContent>
      </Tabs>

      {/* Alert Rule Create / Edit Dialog */}
      <Dialog open={ruleOpen} onOpenChange={setRuleOpen}>
        <DialogContent className="max-w-lg">
          <DialogHeader>
            <DialogTitle>{editingRuleId ? (lang === 'zh' ? '编辑告警规则' : 'Edit Alert Rule') : t('alerts.createTitle')}</DialogTitle>
            <DialogDescription>{t('alerts.createDesc')}</DialogDescription>
          </DialogHeader>
          <form onSubmit={handleSaveRule} className="space-y-3.5">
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
                    setTargetId('*')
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
                <Label>{lang === 'zh' ? '指定目标' : 'Target'}</Label>
                <Select value={targetId} onValueChange={setTargetId}>
                  <SelectTrigger><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem value="*">{lang === 'zh' ? '全部目标 (*)' : 'All (*)'}</SelectItem>
                    {scope === 'node'
                      ? nodes.map((n) => (
                          <SelectItem key={n.id} value={n.id}>{n.name} ({n.host_ip || n.mode})</SelectItem>
                        ))
                      : services.map((s) => (
                          <SelectItem key={s.id} value={s.id}>{s.name} ({s.type})</SelectItem>
                        ))}
                  </SelectContent>
                </Select>
              </div>
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <div className="space-y-1.5 sm:col-span-2">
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
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '比较条件' : 'Operator'}</Label>
                <Select value={operator} onValueChange={(v) => setOperator(v as AlertRule['operator'])}>
                  <SelectTrigger><SelectValue /></SelectTrigger>
                  <SelectContent>
                    {OPERATORS.map((o) => (
                      <SelectItem key={o.value} value={o.value}>{o.symbol} ({o.value})</SelectItem>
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
                <Label>{lang === 'zh' ? '静默冷却 (秒)' : 'Cooldown (sec)'}</Label>
                <Input type="number" min="30" className="font-mono" value={cooldownSec} onChange={(e) => setCooldownSec(e.target.value)} />
              </div>
            </div>

            <div className="space-y-1.5">
              <Label>{lang === 'zh' ? '通知渠道' : 'Notification Channel'}</Label>
              <Select value={channelId} onValueChange={setChannelId}>
                <SelectTrigger><SelectValue /></SelectTrigger>
                <SelectContent>
                  {channels.map((ch) => (
                    <SelectItem key={ch.id} value={ch.id}>
                      {ch.name} ({chTypeLabel(ch.type)})
                    </SelectItem>
                  ))}
                  <SelectItem value="__custom__">{lang === 'zh' ? '自定义独立 Webhook' : 'Custom Webhook URL'}</SelectItem>
                </SelectContent>
              </Select>
            </div>

            {channelId === '__custom__' && (
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div className="space-y-1.5">
                  <Label>{t('alerts.channel')}</Label>
                  <Select value={channelType} onValueChange={(v) => setChannelType(v as AlertRule['channel_type'])}>
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>
                      <SelectItem value="webhook">{lang === 'zh' ? '通用 Webhook' : 'Generic Webhook'}</SelectItem>
                      <SelectItem value="wecom">{lang === 'zh' ? '企业微信' : 'WeCom'}</SelectItem>
                      <SelectItem value="feishu">{lang === 'zh' ? '飞书' : 'Feishu'}</SelectItem>
                      <SelectItem value="dingtalk">{lang === 'zh' ? '钉钉' : 'DingTalk'}</SelectItem>
                      <SelectItem value="slack">Slack</SelectItem>
                      <SelectItem value="discord">Discord</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
                <div className="space-y-1.5 sm:col-span-2">
                  <Label>{t('alerts.webhookUrl')}</Label>
                  <Input
                    className="font-mono"
                    placeholder="https://..."
                    value={webhookUrl}
                    onChange={(e) => setWebhookUrl(e.target.value)}
                  />
                </div>
              </div>
            )}

            <DialogFooter>
              <Button type="submit">{editingRuleId ? (lang === 'zh' ? '保存修改' : 'Save') : t('alerts.createBtn')}</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Notification Channel Create / Edit Dialog */}
      <Dialog open={chOpen} onOpenChange={setChOpen}>
        <DialogContent className="max-w-lg max-h-[88vh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle>{editingChId ? (lang === 'zh' ? '编辑通知渠道' : 'Edit Channel') : (lang === 'zh' ? '新建通知渠道' : 'New Notification Channel')}</DialogTitle>
            <DialogDescription>
              {lang === 'zh'
                ? '配置机器人 Webhook、Telegram 或 SMTP 邮件，并勾选需要自动接收的平台事件。'
                : 'Configure webhook, Telegram, or SMTP settings and select subscribed platform events.'}
            </DialogDescription>
          </DialogHeader>
          <form onSubmit={handleSaveChannel} className="space-y-3.5">
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '渠道名称' : 'Channel Name'}</Label>
                <Input placeholder={lang === 'zh' ? '例如：运维告警群' : 'e.g. Ops Alerts'} value={chName} onChange={(e) => setChName(e.target.value)} required />
              </div>
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '渠道类型' : 'Channel Type'}</Label>
                <Select value={chType} onValueChange={(v) => setChType(v as NotificationChannel['type'])}>
                  <SelectTrigger><SelectValue /></SelectTrigger>
                  <SelectContent>
                    {CHANNEL_TYPES.map((ct) => (
                      <SelectItem key={ct.value} value={ct.value}>{lang === 'zh' ? ct.labelZh : ct.labelEn}</SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            </div>

            {chType === 'telegram' ? (
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label>Bot Token</Label>
                  <Input
                    type="password"
                    className="font-mono"
                    placeholder="123456:ABC-DEF..."
                    value={chConfig.bot_token || ''}
                    onChange={(e) => setChConfig((c) => ({ ...c, bot_token: e.target.value }))}
                    required={!editingChId}
                  />
                </div>
                <div className="space-y-1.5">
                  <Label>Chat ID</Label>
                  <Input
                    className="font-mono"
                    placeholder="-1001234567890"
                    value={chConfig.chat_id || ''}
                    onChange={(e) => setChConfig((c) => ({ ...c, chat_id: e.target.value }))}
                    required
                  />
                </div>
              </div>
            ) : chType === 'email' ? (
              <div className="space-y-3">
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <div className="space-y-1.5 sm:col-span-2">
                    <Label>SMTP Host</Label>
                    <Input
                      className="font-mono"
                      placeholder="smtp.qq.com"
                      value={chConfig.smtp_host || ''}
                      onChange={(e) => setChConfig((c) => ({ ...c, smtp_host: e.target.value }))}
                      required
                    />
                  </div>
                  <div className="space-y-1.5">
                    <Label>SMTP Port</Label>
                    <Input
                      className="font-mono"
                      placeholder="465 / 587"
                      value={chConfig.smtp_port || '587'}
                      onChange={(e) => setChConfig((c) => ({ ...c, smtp_port: e.target.value }))}
                    />
                  </div>
                </div>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? 'SMTP 账号' : 'Username'}</Label>
                    <Input
                      className="font-mono"
                      value={chConfig.smtp_user || ''}
                      onChange={(e) => setChConfig((c) => ({ ...c, smtp_user: e.target.value }))}
                    />
                  </div>
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '密码 / 授权码' : 'Password / App Key'}</Label>
                    <Input
                      type="password"
                      className="font-mono"
                      value={chConfig.smtp_pass || ''}
                      onChange={(e) => setChConfig((c) => ({ ...c, smtp_pass: e.target.value }))}
                    />
                  </div>
                </div>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '发件人 (From)' : 'From'}</Label>
                    <Input
                      className="font-mono"
                      placeholder="noreply@example.com"
                      value={chConfig.from || ''}
                      onChange={(e) => setChConfig((c) => ({ ...c, from: e.target.value }))}
                    />
                  </div>
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '收件人 (逗号分隔)' : 'Recipients (comma-separated)'}</Label>
                    <Input
                      className="font-mono"
                      placeholder="ops@example.com"
                      value={chConfig.to || ''}
                      onChange={(e) => setChConfig((c) => ({ ...c, to: e.target.value }))}
                      required
                    />
                  </div>
                </div>
              </div>
            ) : (
              <div className="space-y-1.5">
                <Label>Webhook URL</Label>
                <Input
                  className="font-mono"
                  placeholder={
                    chType === 'wecom'
                      ? 'https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=...'
                      : chType === 'feishu'
                        ? 'https://open.feishu.cn/open-apis/bot/v2/hook/...'
                        : chType === 'dingtalk'
                          ? 'https://oapi.dingtalk.com/robot/send?access_token=...'
                          : 'https://...'
                  }
                  value={chConfig.webhook_url || ''}
                  onChange={(e) => setChConfig((c) => ({ ...c, webhook_url: e.target.value }))}
                  required
                />
              </div>
            )}

            <div className="space-y-2">
              <Label>{lang === 'zh' ? '订阅系统事件' : 'Subscribed Events'}</Label>
              <div className="grid grid-cols-2 gap-2">
                {EVENT_OPTIONS.map((ev) => {
                  const active = chEvents.includes(ev.key)
                  return (
                    <button
                      type="button"
                      key={ev.key}
                      onClick={() => toggleEventSub(ev.key)}
                      className={`flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-left text-xs transition ${
                        active ? 'border-primary bg-primary/10 text-foreground' : 'border-border text-muted-foreground hover:bg-muted/40'
                      }`}
                    >
                      <CheckCircle2 className={`h-3.5 w-3.5 shrink-0 ${active ? 'text-primary' : 'opacity-30'}`} />
                      <span>{lang === 'zh' ? ev.labelZh : ev.labelEn}</span>
                    </button>
                  )
                })}
              </div>
            </div>

            <DialogFooter className="gap-2">
              <Button
                type="button"
                variant="outline"
                disabled={testingChId === '__draft__'}
                onClick={() =>
                  handleTestChannel(
                    { id: editingChId || undefined, name: chName || chType, type: chType, config: chConfig },
                    '__draft__',
                  )
                }
              >
                {testingChId === '__draft__' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Send className="h-3.5 w-3.5" />}
                {lang === 'zh' ? '测试发送' : 'Test Send'}
              </Button>
              <Button type="submit">{lang === 'zh' ? '保存渠道' : 'Save Channel'}</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  )
}
