import React, { useEffect, useState } from 'react'
import { toast } from 'sonner'
import { Check, Copy, Cpu, Loader2, Plus, RefreshCw, Server, Terminal, Trash2, Wrench } from 'lucide-react'
import { api, type HostMetric, type NodeItem } from '@/lib/api'
import { formatBytes, formatRate, formatRelativeTime, formatUptime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Input, Label, MetricBar, StatusDot, Textarea } from '@/components/ui/primitives'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
} from '@/components/ui/overlays'
import { TelemetryAreaChart } from '@/components/Charts'

export function NodesPage() {
  const { lang, t, statusLabel } = useI18n()
  const [nodes, setNodes] = useState<NodeItem[]>([])
  const [loaded, setLoaded] = useState(false)
  const [selectedId, setSelectedId] = useState<string>('')
  const [hostSeries, setHostSeries] = useState<HostMetric[]>([])
  const [createOpen, setCreateOpen] = useState(false)

  // Manual command form
  const [name, setName] = useState('')
  const [hostIP, setHostIP] = useState('')
  const [labelsText, setLabelsText] = useState('edge,production')
  const [installCmd, setInstallCmd] = useState('')
  const [copied, setCopied] = useState(false)
  const [loading, setLoading] = useState(false)
  const [updatingNodeId, setUpdatingNodeId] = useState('')

  // SSH one-click install form
  const [sshName, setSshName] = useState('')
  const [sshHost, setSshHost] = useState('')
  const [sshPort, setSshPort] = useState('22')
  const [sshUser, setSshUser] = useState('root')
  const [sshPassword, setSshPassword] = useState('')
  const [sshKey, setSshKey] = useState('')
  const [sshOutput, setSshOutput] = useState('')
  const [sshRunning, setSshRunning] = useState(false)

  const loadNodes = async () => {
    try {
      const list = await api.listNodes()
      setNodes(list)
      setSelectedId((prev) => (prev && list.some((n) => n.id === prev) ? prev : list[0]?.id ?? ''))
    } catch (err: any) {
      toast.error(err?.message || 'Failed to load servers')
    } finally {
      setLoaded(true)
    }
  }

  useEffect(() => {
    loadNodes()
    const timer = setInterval(loadNodes, 8000)
    return () => clearInterval(timer)
  }, [])

  useEffect(() => {
    if (!selectedId) return
    api.hostMetrics(selectedId, '1h').then((r) => setHostSeries(r.points)).catch(() => {})
  }, [selectedId])

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault()
    setLoading(true)
    try {
      const labels = labelsText.split(',').map((s) => s.trim()).filter(Boolean)
      const res = await api.createNode({ name, host_ip: hostIP, labels })
      setInstallCmd(res.install_command)
      toast.success(t('nodes.toastRegistered'))
      await loadNodes()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    } finally {
      setLoading(false)
    }
  }

  const handleSSHBootstrap = async (e: React.FormEvent) => {
    e.preventDefault()
    setSshRunning(true)
    setSshOutput('')
    try {
      const res = await api.sshBootstrapNode({
        name: sshName,
        host: sshHost,
        port: Number(sshPort) || 22,
        username: sshUser || 'root',
        password: sshPassword,
        private_key: sshKey,
        labels: ['ssh-managed'],
      })
      setSshOutput(res.output || 'Agent started successfully.')
      toast.success(lang === 'zh' ? 'SSH 一键部署 Agent 成功，节点正在上线！' : 'Remote Agent started via SSH!')
      await loadNodes()
    } catch (err: any) {
      toast.error(err?.message || 'SSH bootstrap failed')
      setSshOutput(err?.message || 'SSH bootstrap failed')
    } finally {
      setSshRunning(false)
    }
  }

  const handleCopy = () => {
    navigator.clipboard.writeText(installCmd)
    setCopied(true)
    toast.success(t('nodes.toastCopied'))
    setTimeout(() => setCopied(false), 2000)
  }

  const handleUpdateAgent = async (node: NodeItem) => {
    if (!confirm(`${t('nodes.confirmUpdateAgent')} (${node.name})`)) return
    setUpdatingNodeId(node.id)
    try {
      await api.updateNodeAgent(node.id)
      toast.success(t('nodes.agentUpdateSent'))
      // Agent restarts its own container; refresh soon and rely on polling to pick up the new version.
      setTimeout(() => { loadNodes() }, 4000)
      setTimeout(() => { loadNodes() }, 10000)
    } catch (err: any) {
      toast.error(`${t('nodes.agentUpdateFailed')}: ${err?.message || ''}`)
    } finally {
      setUpdatingNodeId('')
    }
  }

  const handlePrune = async (node: NodeItem) => {
    try {
      const res = await api.pruneNode(node.id)
      toast.success(`${t('nodes.toastPruned')} ${formatBytes(res.space_reclaimed)}`)
    } catch (err: any) {
      toast.error(err?.message || 'Prune failed')
    }
  }

  const handleDelete = async (node: NodeItem) => {
    if (!confirm(`${t('nodes.confirmDelete')} (${node.name})`)) return
    try {
      await api.deleteNode(node.id)
      toast.success(t('nodes.toastDeleted'))
      if (selectedId === node.id) setSelectedId('')
      await loadNodes()
    } catch (err: any) {
      toast.error(err?.message || 'Delete failed')
    }
  }

  const selectedNode = nodes.find((n) => n.id === selectedId) ?? nodes[0]

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">{t('nodes.title')}</h1>
          <p className="text-xs text-muted-foreground mt-1">{t('nodes.subtitle')}</p>
        </div>

        <Dialog
          open={createOpen}
          onOpenChange={(open) => {
            setCreateOpen(open)
            if (!open) {
              setInstallCmd('')
              setName('')
              setHostIP('')
              setSshOutput('')
              setSshPassword('')
              setSshKey('')
            }
          }}
        >
          <DialogTrigger asChild>
            <Button size="sm">
              <Plus className="h-3.5 w-3.5" /> {t('nodes.addRemote')}
            </Button>
          </DialogTrigger>
          <DialogContent className="max-w-xl">
            <DialogHeader>
              <DialogTitle>{t('nodes.dialogTitle')}</DialogTitle>
              <DialogDescription>{t('nodes.dialogDesc')}</DialogDescription>
            </DialogHeader>

            <Tabs defaultValue="manual">
              <TabsList className="w-full grid grid-cols-2">
                <TabsTrigger value="manual">
                  <Terminal className="h-3.5 w-3.5" /> {lang === 'zh' ? '命令行一键接入' : 'Docker Command'}
                </TabsTrigger>
                <TabsTrigger value="ssh">
                  <Server className="h-3.5 w-3.5" /> {lang === 'zh' ? 'SSH 自动安装' : 'SSH One-Click'}
                </TabsTrigger>
              </TabsList>

              <TabsContent value="manual">
                {!installCmd ? (
                  <form onSubmit={handleCreate} className="space-y-4">
                    <div className="space-y-1.5">
                      <Label>{t('nodes.serverName')}</Label>
                      <Input placeholder="hk-edge-01" value={name} onChange={(e) => setName(e.target.value)} required />
                    </div>
                    <div className="space-y-1.5">
                      <Label>{t('nodes.hostIP')}</Label>
                      <Input placeholder="203.0.113.42" value={hostIP} onChange={(e) => setHostIP(e.target.value)} />
                    </div>
                    <div className="space-y-1.5">
                      <Label>{t('nodes.labels')}</Label>
                      <Input value={labelsText} onChange={(e) => setLabelsText(e.target.value)} />
                    </div>
                    <DialogFooter>
                      <Button type="submit" disabled={loading}>
                        {loading ? t('nodes.generating') : t('nodes.generateCmd')}
                      </Button>
                    </DialogFooter>
                  </form>
                ) : (
                  <div className="space-y-4">
                    <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/5 p-3 text-xs text-emerald-400">
                      {t('nodes.registeredHint')}
                    </div>
                    <div className="relative rounded-lg border border-border bg-black/60 p-3.5 font-mono text-[11px] leading-relaxed text-zinc-200 overflow-x-auto">
                      <pre className="whitespace-pre-wrap break-all pr-24">{installCmd}</pre>
                      <Button size="sm" variant="secondary" className="absolute right-2.5 top-2.5 h-7 px-2" onClick={handleCopy}>
                        {copied ? <Check className="h-3.5 w-3.5 text-emerald-400" /> : <Copy className="h-3.5 w-3.5" />}
                        {copied ? t('common.copied') : t('common.copy')}
                      </Button>
                    </div>
                    <DialogFooter>
                      <Button variant="outline" onClick={() => setCreateOpen(false)}>
                        {t('common.done')}
                      </Button>
                    </DialogFooter>
                  </div>
                )}
              </TabsContent>

              <TabsContent value="ssh">
                <form onSubmit={handleSSHBootstrap} className="space-y-3.5">
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1.5">
                      <Label>{t('nodes.serverName')}</Label>
                      <Input placeholder="sg-worker-02" value={sshName} onChange={(e) => setSshName(e.target.value)} required />
                    </div>
                    <div className="space-y-1.5">
                      <Label>{lang === 'zh' ? 'SSH 主机 IP / 域名' : 'SSH Host'}</Label>
                      <Input className="font-mono" placeholder="203.0.113.88" value={sshHost} onChange={(e) => setSshHost(e.target.value)} required />
                    </div>
                  </div>
                  <div className="grid grid-cols-2 gap-3 sm:grid-cols-3">
                    <div className="space-y-1.5">
                      <Label>{lang === 'zh' ? '用户名' : 'Username'}</Label>
                      <Input className="font-mono" value={sshUser} onChange={(e) => setSshUser(e.target.value)} />
                    </div>
                    <div className="space-y-1.5">
                      <Label>{lang === 'zh' ? '端口' : 'Port'}</Label>
                      <Input type="number" className="font-mono" value={sshPort} onChange={(e) => setSshPort(e.target.value)} />
                    </div>
                    <div className="col-span-2 space-y-1.5 sm:col-span-1">
                      <Label>{lang === 'zh' ? '密码（可选）' : 'Password (opt)'}</Label>
                      <Input type="password" value={sshPassword} onChange={(e) => setSshPassword(e.target.value)} />
                    </div>
                  </div>
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? 'SSH 私钥（推荐，仅本次引导使用，绝不落盘存储）' : 'SSH Private Key (ephemeral, never persisted)'}</Label>
                    <Textarea
                      className="font-mono text-[11px] min-h-[84px]"
                      placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
                      value={sshKey}
                      onChange={(e) => setSshKey(e.target.value)}
                    />
                  </div>
                  {sshOutput && (
                    <pre className="max-h-36 overflow-y-auto rounded-lg border border-border bg-black/60 p-3 font-mono text-[11px] text-zinc-300 whitespace-pre-wrap">
                      {sshOutput}
                    </pre>
                  )}
                  <DialogFooter>
                    <Button type="submit" disabled={sshRunning}>
                      {sshRunning
                        ? lang === 'zh' ? '正在通过 SSH 安装 Agent...' : 'Installing via SSH...'
                        : lang === 'zh' ? '立即通过 SSH 一键纳管' : 'Bootstrap via SSH'}
                    </Button>
                  </DialogFooter>
                </form>
              </TabsContent>
            </Tabs>
          </DialogContent>
        </Dialog>
      </div>

      {loaded && nodes.length === 0 ? (
        <Card className="border-dashed">
          <CardContent className="flex flex-col items-center justify-center py-14 text-center sm:py-16">
            <div className="mb-4 flex h-12 w-12 items-center justify-center rounded-2xl border border-border bg-secondary">
              <Server className="h-5 w-5 text-muted-foreground" />
            </div>
            <h3 className="text-sm font-semibold">{t('nodes.emptyControlPlaneTitle')}</h3>
            <p className="mt-1.5 max-w-md text-xs leading-relaxed text-muted-foreground">
              {t('nodes.emptyControlPlaneDesc')}
            </p>
            <Button className="mt-5" size="sm" onClick={() => setCreateOpen(true)}>
              <Plus className="h-3.5 w-3.5" /> {t('nodes.addRemote')}
            </Button>
          </CardContent>
        </Card>
      ) : (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
          {nodes.map((node) => {
          const m = node.live_metrics
          const isSelected = selectedNode?.id === node.id
          return (
            <Card
              key={node.id}
              onClick={() => setSelectedId(node.id)}
              className={`cursor-pointer transition-all ${
                isSelected ? 'ring-1 ring-foreground/40 border-foreground/30' : 'hover:border-foreground/20'
              }`}
            >
              <CardHeader className="pb-3">
                <div className="flex items-start justify-between gap-2">
                  <div className="flex min-w-0 flex-1 items-center gap-2.5">
                    <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-secondary border border-border">
                      <Server className="h-4 w-4 text-sky-400" />
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-2">
                        <span className="font-semibold text-sm truncate">{node.name}</span>
                        <Badge variant={node.mode === 'local' ? 'info' : 'secondary'} className="shrink-0 whitespace-nowrap text-[10px]">
                          {statusLabel(node.mode)}
                        </Badge>
                      </div>
                      <div className="mt-0.5 truncate text-[11px] font-mono text-muted-foreground">
                        {node.host_ip || '—'} · {node.system_info.arch || 'linux'}
                      </div>
                      <div className="mt-0.5 truncate font-mono text-[10px] text-muted-foreground/80">
                        Agent v{node.agent_version || '—'}
                      </div>
                    </div>
                  </div>
                  <Badge variant={node.status === 'online' ? 'success' : 'destructive'} className="shrink-0 whitespace-nowrap">
                    <StatusDot status={node.status} />
                    {statusLabel(node.status)}
                  </Badge>
                </div>
              </CardHeader>
              <CardContent className="space-y-3">
                <div className="space-y-2 text-xs font-mono tabular-nums">
                  <div className="space-y-1">
                    <div className="flex justify-between text-[11px]">
                      <span className="text-muted-foreground">{t('nodes.cpu')} ({node.system_info.cpu_cores || '—'}c)</span>
                      <span>{(m?.cpu_pct ?? 0).toFixed(1)}%</span>
                    </div>
                    <MetricBar value={m?.cpu_pct ?? 0} color="sky" />
                  </div>
                  <div className="space-y-1">
                    <div className="flex justify-between text-[11px]">
                      <span className="text-muted-foreground">{t('nodes.mem')}</span>
                      <span>{m ? `${formatBytes(m.mem_used_bytes)} / ${formatBytes(m.mem_total_bytes)}` : '—'}</span>
                    </div>
                    <MetricBar value={m?.mem_pct ?? 0} color="violet" />
                  </div>
                  <div className="space-y-1">
                    <div className="flex justify-between text-[11px]">
                      <span className="text-muted-foreground">{t('nodes.disk')}</span>
                      <span>{(m?.disk_pct ?? 0).toFixed(1)}%</span>
                    </div>
                    <MetricBar value={m?.disk_pct ?? 0} color="amber" />
                  </div>
                </div>

                <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1 border-t border-border/60 pt-2 text-[11px] text-muted-foreground font-mono">
                  <span>
                    Docker: {node.docker_available ? node.system_info.docker_version || t('nodes.dockerReady') : t('nodes.dockerDisconnected')}
                  </span>
                  <span>{node.running_containers}/{node.container_count} {t('nodes.containers')}</span>
                </div>

                <div className="flex flex-wrap items-center justify-between gap-2 pt-1" onClick={(e) => e.stopPropagation()}>
                  <span className="text-[10px] font-mono text-muted-foreground">
                    {t('nodes.uptime')} {formatUptime(node.system_info.uptime_sec, lang)} · {t('nodes.seen')} {formatRelativeTime(node.last_seen_at, lang)}
                  </span>
                  <div className="flex items-center gap-1">
                    {node.mode !== 'local' && (
                      <Button
                        variant="ghost"
                        size="sm"
                        className="h-7 px-2 text-[11px]"
                        disabled={updatingNodeId === node.id || node.status !== 'online'}
                        title={node.status !== 'online' ? (lang === 'zh' ? '节点离线，无法更新' : 'Node is offline') : undefined}
                        onClick={() => handleUpdateAgent(node)}
                      >
                        {updatingNodeId === node.id ? (
                          <Loader2 className="h-3 w-3 animate-spin" />
                        ) : (
                          <RefreshCw className="h-3 w-3" />
                        )}
                        {updatingNodeId === node.id ? t('nodes.updatingAgent') : t('nodes.updateAgent')}
                      </Button>
                    )}
                    <Button variant="ghost" size="sm" className="h-7 px-2 text-[11px]" onClick={() => handlePrune(node)}>
                      <Wrench className="h-3 w-3" /> {t('nodes.prune')}
                    </Button>
                    {node.mode !== 'local' && (
                      <Button variant="ghost" size="icon" className="h-7 w-7 text-rose-400 hover:text-rose-300" onClick={() => handleDelete(node)}>
                        <Trash2 className="h-3.5 w-3.5" />
                      </Button>
                    )}
                  </div>
                </div>
              </CardContent>
            </Card>
          )
        })}
        </div>
      )}

      {selectedNode && (
        <Card>
          <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
            <div>
              <CardTitle className="flex items-center gap-2">
                <Cpu className="h-4 w-4 text-sky-400" />
                {selectedNode.name} — {t('nodes.hostMetricsTitle')}
              </CardTitle>
              <CardDescription className="font-mono mt-1">
                {selectedNode.system_info.platform || selectedNode.system_info.os} · Kernel {selectedNode.system_info.kernel || '—'} · Agent v{selectedNode.agent_version || '—'}
              </CardDescription>
            </div>
            {selectedNode.live_metrics && (
              <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs font-mono tabular-nums text-muted-foreground">
                <span>↓ {formatRate(selectedNode.live_metrics.net_rx_bps)} ↑ {formatRate(selectedNode.live_metrics.net_tx_bps)}</span>
                <span>I/O {formatRate(selectedNode.live_metrics.disk_read_bps + selectedNode.live_metrics.disk_write_bps)}</span>
              </div>
            )}
          </CardHeader>
          <CardContent className="grid grid-cols-1 gap-6 lg:grid-cols-2">
            <div>
              <div className="mb-2 text-xs font-medium text-muted-foreground">{t('nodes.cpuMemChart')}</div>
              <TelemetryAreaChart
                data={hostSeries}
                yDomain={[0, 100]}
                yUnit="%"
                series={[
                  { key: 'cpu_pct', label: lang === 'zh' ? 'CPU 总计' : 'CPU Total', color: '#38bdf8', unit: '%' },
                  { key: 'mem_pct', label: lang === 'zh' ? '内存' : 'Memory', color: '#a78bfa', unit: '%' },
                ]}
              />
            </div>
            <div>
              <div className="mb-2 text-xs font-medium text-muted-foreground">{t('nodes.netChart')}</div>
              <TelemetryAreaChart
                data={hostSeries}
                valueFormatter={(v) => formatRate(v)}
                series={[
                  { key: 'net_rx_bps', label: lang === 'zh' ? '入站 Rx' : 'Inbound Rx', color: '#10b981' },
                  { key: 'net_tx_bps', label: lang === 'zh' ? '出站 Tx' : 'Outbound Tx', color: '#f59e0b' },
                ]}
              />
            </div>
          </CardContent>
        </Card>
      )}
    </div>
  )
}
