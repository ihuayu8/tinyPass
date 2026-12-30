import { useEffect, useRef, useState } from 'react'
import { ArrowRight, Cable, CheckCircle2, CircleAlert, CircleMinus, Download, Loader2, Play, RefreshCw, ShieldAlert, ShieldCheck } from 'lucide-react'
import { api, type NetworkCheck, type NetworkReport, type NodeItem, type PortMapping, type Service } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { diagnosticAdvice, skipped } from '@/lib/networkDiagnostics'
import { cn } from '@/lib/utils'
import { Badge, Button } from '@/components/ui/primitives'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from '@/components/ui/overlays'
import { WireGuardMeshDialog } from '@/components/WireGuardMeshDialog'

type Props = { node: NodeItem; service?: Service; port?: PortMapping; onOpenWireGuard?: () => void }

const statusText: Record<string, [string, string]> = {
  ok: ['可达', 'Connected'], refused: ['连接被拒绝', 'Refused'], timeout: ['超时', 'Timeout'],
  unreachable: ['无可用路由', 'Unreachable'], error: ['连接失败', 'Failed'], cancelled: ['已取消', 'Cancelled'],
  invalid: ['地址无效', 'Invalid address'], upgrade: ['需升级 Agent', 'Update Agent'],
  offline: ['Agent 离线', 'Agent offline'], unavailable: ['Agent 未响应', 'No response'],
  no_network: ['未接入此网络', 'Network unavailable'],
}

function Result({ status, zh }: { status: string; zh: boolean }) {
  const pass = status === 'ok'
  const skip = skipped(status)
  const Icon = pass ? CheckCircle2 : skip ? CircleMinus : CircleAlert
  return (
    <span className={cn('inline-flex items-center gap-1 whitespace-nowrap', pass ? 'text-emerald-600 dark:text-emerald-400' : skip ? 'text-amber-600 dark:text-amber-400' : 'text-rose-600 dark:text-rose-400')}>
      <Icon className="size-3.5" />{statusText[status]?.[zh ? 0 : 1] ?? status}
    </span>
  )
}

function endpoint(ip: string, port: number) {
  return (ip.includes(':') ? '[' + ip + ']' : ip || '—') + ':' + port
}

function download(report: NetworkReport) {
  const url = URL.createObjectURL(new Blob([JSON.stringify(report, null, 2)], { type: 'application/json' }))
  const a = document.createElement('a')
  a.download = 'tinypass-network-' + report.checked_at + '.json'
  a.href = url
  a.click()
  window.setTimeout(() => URL.revokeObjectURL(url), 1000)
}

function CheckTable({ report, zh, onOpenWireGuard }: { report: NetworkReport; zh: boolean; onOpenWireGuard?: () => void }) {
  const [issuesOnly, setIssuesOnly] = useState(false)
  const { nodes, checks, service, nat_vxlan: natVxlan } = report
  const kinds: Record<NetworkCheck['kind'], string> = {
    gossip: zh ? '节点发现' : 'Discovery', manager: zh ? '管理端口' : 'Management',
    task: zh ? '副本直连' : 'Task', published: zh ? '发布端口' : 'Published', public: zh ? '公网入口' : 'Public',
  }
  const name = (id: string) => id === 'panel' ? (zh ? '控制面' : 'Control plane') : nodes.find((n) => n.id === id)?.name || id
  const passed = checks.filter((c) => c.status === 'ok').length
  const untested = checks.filter((c) => skipped(c.status)).length
  const failed = checks.length - passed - untested
  const hints = diagnosticAdvice(report, zh)
  const rows = checks.filter((c) => !issuesOnly || c.status !== 'ok')
  const mapping = service?.actual
  const mappingState = {
    matched: zh ? '映射一致' : 'Matched', changed: zh ? '映射不同' : 'Changed',
    missing: zh ? '未发布' : 'Not published', unknown: zh ? '未能核实' : 'Unverified',
  }

  return (
    <div className="min-w-0 space-y-3 text-xs">
      <div className="flex flex-wrap items-center gap-2 border-t pt-3" role="status">
        <Badge variant="success">{zh ? '通过' : 'Passed'} {passed}</Badge>
        <Badge variant={failed ? 'destructive' : 'secondary'}>{zh ? '失败' : 'Failed'} {failed}</Badge>
        <Badge variant={untested ? 'warning' : 'secondary'}>{zh ? '未测' : 'Skipped'} {untested}</Badge>
        <span className="text-muted-foreground">{new Date(report.checked_at * 1000).toLocaleTimeString()}</span>
        <Button variant="ghost" size="sm" className="ml-auto" onClick={() => download(report)}><Download />{zh ? '导出报告' : 'Export JSON'}</Button>
      </div>

      {service && (
        <div className="flex flex-wrap items-center gap-2">
          <span className="font-medium">{zh ? 'Docker 实际发布' : 'Docker endpoint'}</span>
          <Badge variant={service.status === 'matched' ? 'success' : 'warning'}>{mappingState[service.status]}</Badge>
          {mapping && <code>{mapping.host_port} → {mapping.container_port}/tcp · {mapping.publish_mode}</code>}
          <span className="ml-auto text-muted-foreground">{zh ? '运行副本' : 'Running replicas'} {service.running < 0 ? '—' : service.running}</span>
        </div>
      )}

      {natVxlan?.detected && (
        <section
          className={cn(
            'rounded-lg border px-3 py-2.5 space-y-2',
            natVxlan.status === 'detected'
              ? 'border-rose-500/40 bg-rose-500/10'
              : 'border-amber-500/40 bg-amber-500/10',
          )}
        >
          <div className="flex flex-wrap items-start justify-between gap-2">
            <div className="flex items-start gap-2">
              <ShieldAlert className={cn('mt-0.5 size-4 shrink-0', natVxlan.status === 'detected' ? 'text-rose-500' : 'text-amber-500')} />
              <div className="space-y-1">
                <h4 className={cn('font-semibold', natVxlan.status === 'detected' ? 'text-rose-600 dark:text-rose-300' : 'text-amber-700 dark:text-amber-300')}>
                  {zh ? '检测到公网 1:1 NAT VXLAN 失效风险' : '1:1 NAT VXLAN Failure Detected'}
                </h4>
                <p className="leading-relaxed text-foreground/90">
                  {zh ? natVxlan.summary_zh : natVxlan.summary_en}
                </p>
              </div>
            </div>
            {onOpenWireGuard && (
              <Button type="button" size="sm" onClick={onOpenWireGuard} className="shrink-0">
                <ShieldCheck className="size-3.5" />
                {zh ? '一键 WireGuard 组网' : 'One-Click WireGuard Mesh'}
              </Button>
            )}
          </div>
          {natVxlan.evidence && natVxlan.evidence.length > 0 && (
            <ul className="list-disc space-y-0.5 pl-6 text-[11px] leading-relaxed text-muted-foreground">
              {natVxlan.evidence.map((ev) => (
                <li key={ev}>{ev}</li>
              ))}
            </ul>
          )}
        </section>
      )}

      {natVxlan?.wireguard_active && !natVxlan.detected && (
        <section className="flex items-center gap-2 rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-emerald-700 dark:text-emerald-300">
          <ShieldCheck className="size-4 shrink-0 text-emerald-500" />
          <span>{zh ? natVxlan.summary_zh : natVxlan.summary_en}</span>
        </section>
      )}

      {hints.length > 0 && (
        <section className="rounded-lg border border-amber-500/30 bg-amber-500/5 px-3 py-2.5">
          <h4 className="mb-1.5 font-medium text-amber-700 dark:text-amber-300">{zh ? '排查建议' : 'Troubleshooting'}</h4>
          <ul className="list-disc space-y-1 pl-4 leading-relaxed">{hints.map((hint) => <li key={hint}>{hint}</li>)}</ul>
        </section>
      )}

      <div className="grid gap-2 sm:grid-cols-2">
        {nodes.map((n) => (
          <div key={n.id} className="min-w-0 space-y-1 rounded-lg border bg-muted/20 px-3 py-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="break-all font-medium" title={n.id}>{n.name}</span>
              <span className="flex gap-1.5">{n.agent === 'ok' && 'Agent'}<Result status={n.agent} zh={zh} /></span>
            </div>
            <div className="flex flex-wrap gap-x-2 text-muted-foreground">
              <span>{n.role} · {n.state}</span>
              {service && service.running >= 0 && <span>{n.running} {zh ? '个运行副本' : 'running'}</span>}
              {n.unhealthy > 0 && <span className="text-rose-500">{n.unhealthy} unhealthy</span>}
            </div>
            <div className="flex flex-wrap items-center gap-1.5 font-mono text-[11px]">
              <span className="break-all">Swarm {n.ip || '—'}</span>
              {n.swarm_addr_local === false && (
                <Badge variant="destructive" className="px-1.5 py-0 text-[9px]">1:1 NAT</Badge>
              )}
              {n.wireguard_ready && n.wireguard_ip && (
                <Badge variant="success" className="px-1.5 py-0 text-[9px]">WG {n.wireguard_ip}</Badge>
              )}
            </div>
            <div className="break-all font-mono text-[11px] text-muted-foreground">{zh ? '公网' : 'Public'} {n.public_ip || '—'}</div>
          </div>
        ))}
      </div>

      <div className="flex items-center justify-between gap-2">
        <h4 className="font-medium">{zh ? '连接明细' : 'TCP checks'} · {rows.length}</h4>
        <label className="flex cursor-pointer items-center gap-1.5"><input type="checkbox" checked={issuesOnly} onChange={(e) => setIssuesOnly(e.target.checked)} />{zh ? '只看失败和未测' : 'Failures and skipped only'}</label>
      </div>
      {rows.length ? (
        <div className="max-h-[42vh] overflow-auto rounded-lg border">
          <table className="w-full whitespace-nowrap text-left text-xs">
            <thead className="sticky top-0 bg-secondary text-muted-foreground">
              <tr>{(zh ? ['检测项', '来源 → 目标', '目标地址', '结果', '耗时'] : ['Check', 'From → To', 'Destination', 'Result', 'Time']).map((h) => <th key={h} className="px-3 py-2 font-medium">{h}</th>)}</tr>
            </thead>
            <tbody className="divide-y">
              {rows.map((c) => (
                <tr key={[c.kind, c.source, c.target].join('/')} className={cn(c.status !== 'ok' && !skipped(c.status) && 'bg-rose-500/5')}>
                  <td className="px-3 py-2">{kinds[c.kind]}{c.source === c.target && <span className="ml-1 text-muted-foreground">({zh ? '本机' : 'local'})</span>}</td>
                  <td className="px-3 py-2"><span className="flex items-center gap-1.5">{name(c.source)}<ArrowRight className="size-3 text-muted-foreground" />{name(c.target)}</span></td>
                  <td className="px-3 py-2 font-mono text-[11px]">{endpoint(c.ip, c.port)}{c.network && <div className="text-muted-foreground">{c.network}</div>}</td>
                  <td className="px-3 py-2"><Result status={c.status} zh={zh} /></td>
                  <td className="px-3 py-2 font-mono tabular-nums">{skipped(c.status) ? '—' : c.latency_ms.toFixed(1) + ' ms'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : <p className="rounded-lg border p-3 text-center text-muted-foreground">{zh ? '没有符合条件的检测项' : 'No matching checks'}</p>}
    </div>
  )
}

export function NetworkDiagnostics({ node, service, port, onOpenWireGuard }: Props) {
  const { lang } = useI18n()
  const zh = lang === 'zh'
  const [open, setOpen] = useState(false)
  const [wgOpen, setWgOpen] = useState(false)
  const [selected, setSelected] = useState<string[] | null>(null)
  const [running, setRunning] = useState(false)
  const [error, setError] = useState('')
  const [report, setReport] = useState<NetworkReport>()
  const controller = useRef<AbortController | null>(null)
  const members = (node.cluster_members ?? []).filter((m) => m.swarm_node_id)
  const ids = members.map((m) => m.swarm_node_id!)
  const chosen = selected ?? ids
  const valid = chosen.length <= 16 && (!members.length || chosen.length >= (service ? 1 : 2))
  useEffect(() => () => controller.current?.abort(), [])

  async function run() {
    if (!valid || running) return
    const request = new AbortController()
    controller.current = request
    setRunning(true)
    setError('')
    setReport(undefined)
    try {
      const result = await api.networkDiagnostics(node.id, {
        members: selected ?? undefined, service_id: service?.id, published_port: port?.host_port,
      }, request.signal)
      if (!request.signal.aborted) setReport(result)
    } catch (e) {
      if (!request.signal.aborted) setError(e instanceof Error ? e.message : (zh ? '检测失败' : 'Check failed'))
    } finally {
      if (controller.current === request) setRunning(false)
    }
  }

  const handleLaunchWireGuard = () => {
    if (onOpenWireGuard) {
      setOpen(false)
      onOpenWireGuard()
    } else {
      setOpen(false)
      setWgOpen(true)
    }
  }

  const label = service ? (zh ? '端口诊断' : 'Test port') : (zh ? '节点互测' : 'Test peers')
  return (
    <>
    <Dialog open={open} onOpenChange={(next) => {
      setOpen(next)
      if (!next) {
        controller.current?.abort()
        setRunning(false)
        setReport(undefined)
        setError('')
        setSelected(null)
      }
    }}>
      <DialogTrigger asChild>
        <Button type="button" variant="ghost" size="sm" className="h-7 gap-1 px-2 font-sans" title={label}>
          <Cable />{label}
        </Button>
      </DialogTrigger>
      <DialogContent className="min-w-0 max-w-4xl grid-cols-1">
        <DialogHeader className="gap-1 pr-7">
          <DialogTitle className="flex items-center gap-2"><Cable className="size-5 text-emerald-500" />{zh ? 'Swarm 网络诊断' : 'Swarm network diagnostics'}</DialogTitle>
          <DialogDescription className="break-all">{node.name}{service && port && ' · ' + service.name + ' · ' + port.host_port + ' → ' + port.container_port + '/tcp (' + (port.publish_mode || 'ingress') + ')'}</DialogDescription>
        </DialogHeader>
        <div className="space-y-2 text-xs leading-relaxed text-muted-foreground">
          <p>{zh ? '各节点 Agent 使用 Swarm 地址双向检测 TCP 7946，并连接管理节点的管理端口（默认 TCP 2377）。' : 'Agents test TCP 7946 in both directions using Swarm addresses and connect to manager ports (default TCP 2377).'}</p>
          {service && <p>{zh ? '同时核对 Docker 发布配置，从各节点测试发布端口，从控制面测试公网入口。已接入应用网络的 Agent 会抽测每台节点的一个运行副本。' : 'Compare Docker endpoints, test published ports from nodes and public access from the control plane. Agents on the app network sample one replica per node.'}</p>}
        </div>
        {members.length > 2 && (
          <details className="rounded-lg border p-3 text-xs" open={members.length > 16 || undefined}>
            <summary className="cursor-pointer">{zh ? '选择检测节点' : 'Select nodes'} · {chosen.length} / {members.length}</summary>
            <div className="mt-2 grid max-h-40 gap-2 overflow-auto sm:grid-cols-2">
              {members.map((m) => (
                <label key={m.id} className="flex items-center gap-2">
                  <input type="checkbox" checked={chosen.includes(m.swarm_node_id!)} disabled={running} onChange={(e) => {
                    const id = m.swarm_node_id!
                    setSelected(e.target.checked ? [...chosen, id] : chosen.filter((v) => v !== id))
                    setReport(undefined)
                    setError('')
                  }} />
                  {m.node_name} · {m.swarm_role}
                </label>
              ))}
            </div>
          </details>
        )}
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="text-xs text-muted-foreground" role="status">{!valid
            ? (zh ? '请选择' + (service ? ' 1' : ' 2') + ' 到 16 个节点' : 'Select ' + (service ? '1' : '2') + ' to 16 nodes')
            : running ? (zh ? '正在等待各节点返回检测结果…' : 'Waiting for Agents…') : (zh ? '仅建立 TCP 连接，不修改网络或重启服务。' : 'TCP handshakes only. No network changes or restarts.')}</span>
          <Button size="sm" onClick={run} disabled={running || !valid}>
            {running ? <Loader2 className="animate-spin" /> : report || error ? <RefreshCw /> : <Play />}
            {running ? (zh ? '检测中' : 'Checking') : report || error ? (zh ? '重新检测' : 'Run again') : (zh ? '开始检测' : 'Start checks')}
          </Button>
        </div>
        {error && <p role="alert" className="rounded-md bg-rose-500/10 p-3 text-xs text-rose-500">{error}</p>}
        {report && <CheckTable report={report} zh={zh} onOpenWireGuard={handleLaunchWireGuard} />}
        <p className="text-[11px] leading-relaxed text-muted-foreground">
          {zh ? 'TCP 握手成功不能确认 HTTP 响应。UDP 未直接检测，请在受信任的节点之间核对 UDP 7946 和 VXLAN 端口（默认 UDP 4789）。' : 'A TCP handshake does not verify HTTP responses. UDP is untested. Check UDP 7946 and VXLAN (default UDP 4789) between trusted peers only.'}
        </p>
      </DialogContent>
    </Dialog>
    {!onOpenWireGuard && (
      <WireGuardMeshDialog
        nodeId={node.id}
        nodeName={node.name}
        open={wgOpen}
        onOpenChange={setWgOpen}
      />
    )}
    </>
  )
}
