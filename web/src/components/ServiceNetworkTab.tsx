import React, { useEffect, useState } from 'react'
import { toast } from 'sonner'
import { Globe, Lock, Network, Plus, RefreshCw, Rocket, Save, Trash2 } from 'lucide-react'
import { api, ApiError, type DomainDNSCheck, type NodeItem, type PortMapping, type Service } from '@/lib/api'
import { NetworkDiagnostics } from '@/components/NetworkDiagnostics'
import { formatDateTime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { DomainDNSHelp } from '@/components/DomainDNSHelp'
import { DomainLink, portAddress, PublishedPortLink } from '@/components/ServiceLinks'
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

interface ServiceNetworkTabProps {
  svc: Service
  diagnosticNode?: NodeItem
  portHost: string
  onReload: () => Promise<void>
  onDeploy: () => Promise<void>
}

export function ServiceNetworkTab({ svc, diagnosticNode, portHost, onReload, onDeploy }: ServiceNetworkTabProps) {
  const { lang, t } = useI18n()

  // Domain state
  const [host, setHost] = useState('')
  const [pathPrefix, setPathPrefix] = useState('/')
  const [targetPort, setTargetPort] = useState('80')
  const [targetService, setTargetService] = useState('')
  const [httpsEnabled, setHttpsEnabled] = useState(true)
  const [forceHttps, setForceHttps] = useState(true)
  const [binding, setBinding] = useState(false)
  const [checkingId, setCheckingId] = useState('')
  const [retryingTlsId, setRetryingTlsId] = useState('')
  const [dnsHelp, setDNSHelp] = useState<{ check: DomainDNSCheck; domainId?: string } | null>(null)

  // Port mapping state
  const [ports, setPorts] = useState<PortMapping[]>(svc.ports ?? [])
  const [newHostPort, setNewHostPort] = useState('')
  const [newContainerPort, setNewContainerPort] = useState('80')
  const [newProto, setNewProto] = useState<'tcp' | 'udp'>('tcp')
  const [newPublishMode, setNewPublishMode] = useState<'ingress' | 'host'>('ingress')
  const [savingPorts, setSavingPorts] = useState(false)

  useEffect(() => {
    setPorts(svc.ports ?? [])
  }, [svc.id, JSON.stringify(svc.ports)])

  // While certificates are still being issued (or failed and retrying in the
  // background), poll the service so the badge flips to active automatically.
  const tlsWatchKey = (svc.domains ?? [])
    .filter((d) => d.https_enabled && (d.tls_status === 'pending' || d.tls_status === 'error'))
    .map((d) => `${d.id}:${d.tls_status}`)
    .join(',')
  useEffect(() => {
    if (!tlsWatchKey) return
    const timer = setInterval(() => {
      void onReload()
    }, 5000)
    return () => clearInterval(timer)
  }, [tlsWatchKey])

  const tlsStatusLabel = (st: string) => {
    if (lang === 'zh') {
      if (st === 'active') return '已启用'
      if (st === 'expiring') return '即将过期'
      if (st === 'error') return '签发失败'
      if (st === 'pending') return '签发中'
      return st
    }
    return st === 'pending' ? 'issuing' : st
  }

  const handleAddDomain = async (skipDNSCheck = false) => {
    if (binding || checkingId) return
    setBinding(true)
    try {
      await api.createDomain(svc.id, {
        host: host.trim(),
        skip_dns_check: skipDNSCheck,
        path_prefix: pathPrefix || '/',
        target_port: Number(targetPort) || 80,
        target_service: targetService,
        https_enabled: httpsEnabled,
        force_https: forceHttps,
      })
      setDNSHelp(null)
      toast.success(lang === 'zh' ? `已绑定域名 ${host} 并热更新至内置反代` : `Bound ${host} to Go reverse proxy`)
      setHost('')
      setPathPrefix('/')
      await onReload()
    } catch (err: any) {
      if (err instanceof ApiError && err.dnsCheck) {
        setDNSHelp({ check: err.dnsCheck })
        return
      }
      setDNSHelp(null)
      toast.error(err?.message || 'Failed')
    } finally {
      setBinding(false)
    }
  }

  const handleCheckDomain = async (domainId: string) => {
    if (checkingId || binding) return
    setCheckingId(domainId)
    try {
      const { host, matched_ip } = await api.checkDomainDNS(domainId)
      setDNSHelp(null)
      toast.success(
        lang === 'zh'
          ? `${host} 已解析到集群节点公网 IP${matched_ip ? ` (${matched_ip})` : ''}`
          : `${host} resolves to cluster node public IP${matched_ip ? ` (${matched_ip})` : ''}`,
      )
    } catch (err: any) {
      if (err instanceof ApiError && err.dnsCheck) {
        setDNSHelp({ check: err.dnsCheck, domainId })
        return
      }
      setDNSHelp(null)
      toast.error(err?.message || 'Failed')
    } finally {
      setCheckingId('')
    }
  }

  const handleRetryTLS = async (domainId: string, domainHost: string) => {
    if (retryingTlsId || binding) return
    setRetryingTlsId(domainId)
    try {
      const res = await api.retryDomainTLS(domainId)
      if (res.warning) {
        toast.warning(res.warning, { duration: 8000 })
      } else {
        toast.success(
          lang === 'zh'
            ? `已触发 ${domainHost} 立即重新签发 HTTPS 证书`
            : `Triggered immediate HTTPS certificate retry for ${domainHost}`,
        )
      }
      await onReload()
    } catch (err: any) {
      toast.error(err?.message || (lang === 'zh' ? '重试签发失败' : 'Retry failed'), { duration: 7000 })
      await onReload()
    } finally {
      setRetryingTlsId('')
    }
  }

  const handleDeleteDomain = async (domainId: string) => {
    try {
      await api.deleteDomain(domainId)
      toast.success(lang === 'zh' ? '域名已解绑' : 'Domain removed')
      await onReload()
    } catch (err: any) {
      toast.error(err?.message || 'Failed')
    }
  }

  const handleAddPortRow = (e: React.FormEvent) => {
    e.preventDefault()
    const cPort = Number(newContainerPort)
    const hPort = Number(newHostPort) || 0
    if (!cPort || cPort < 1 || cPort > 65535) {
      toast.error(lang === 'zh' ? '请输入有效的容器端口 (1-65535)' : 'Enter a valid container port')
      return
    }
    setPorts((prev) => [
      ...prev,
      {
        host_port: hPort,
        container_port: cPort,
        protocol: newProto,
        publish_mode: newPublishMode,
      },
    ])
    setNewHostPort('')
  }

  const handleRemovePortRow = (index: number) => {
    setPorts((prev) => prev.filter((_, i) => i !== index))
  }

  const handleSavePorts = async (andDeploy: boolean) => {
    setSavingPorts(true)
    try {
      await api.updateService(svc.id, { ports })
      toast.success(lang === 'zh' ? '端口映射已保存' : 'Port mappings saved')
      await onReload()
      if (andDeploy) {
        await onDeploy()
      }
    } catch (err: any) {
      toast.error(err?.message || 'Failed to save ports')
    } finally {
      setSavingPorts(false)
    }
  }

  return (
    <div className="space-y-6">
      {/* Section 1: Reverse Proxy Domains & Auto HTTPS */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
        <Card className="lg:col-span-2">
          <CardHeader>
            <CardTitle className="flex flex-wrap items-center gap-2">
              <Globe className="h-4 w-4 text-sky-400" />
              {t('svc.boundDomains')}
            </CardTitle>
            <CardDescription>{t('svc.boundDomainsDesc')}</CardDescription>
          </CardHeader>
          <CardContent>
            {!svc.domains?.length ? (
              <div className="py-10 text-center text-xs text-muted-foreground">{t('svc.noDomains')}</div>
            ) : (
              <Table className="[&_td]:px-2 [&_th]:px-2">
                <TableHeader>
                  <TableRow>
                    <TableHead>{t('svc.colHost')}</TableHead>
                    <TableHead>{t('svc.colTarget')}</TableHead>
                    <TableHead>{t('svc.colHttps')}</TableHead>
                    <TableHead className="text-right">{t('common.action')}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {svc.domains.map((d) => (
                    <TableRow key={d.id}>
                      <TableCell className="font-mono font-medium">
                        <div className="flex flex-col items-start gap-1">
                          <DomainLink domain={d} publicIP={portHost} ports={svc.ports}
                            className="inline-flex items-center gap-1 text-sky-400 underline-offset-4 hover:underline" />
                        </div>
                      </TableCell>
                      <TableCell className="font-mono text-muted-foreground">
                        {d.target_service ? `${d.target_service}:` : ':'}
                        {d.target_port}
                      </TableCell>
                      <TableCell>
                        {d.https_enabled ? (
                          <div className="space-y-1">
                            <Badge
                              variant={
                                d.tls_status === 'active'
                                  ? 'success'
                                  : d.tls_status === 'expiring'
                                    ? 'warning'
                                    : d.tls_status === 'error'
                                      ? 'destructive'
                                      : 'secondary'
                              }
                            >
                              <Lock className="h-3 w-3" /> {t('svc.autoHttps')} ({tlsStatusLabel(d.tls_status)})
                            </Badge>
                            {d.tls_expires_at > 0 && (
                              <div className="text-[10px] font-mono text-muted-foreground">
                                {lang === 'zh' ? '到期：' : 'Exp: '}
                                {formatDateTime(d.tls_expires_at, lang)}
                              </div>
                            )}
                            {d.tls_error && d.tls_status !== 'active' && (
                              <div
                                className="max-w-[340px] whitespace-normal break-words text-[11px] leading-snug text-rose-400"
                                title={d.tls_error}
                              >
                                {d.tls_error}
                              </div>
                            )}
                          </div>
                        ) : (
                          <Badge variant="outline">{t('svc.httpOnly')}</Badge>
                        )}
                      </TableCell>
                      <TableCell className="whitespace-nowrap text-right">
                        {d.https_enabled && (d.tls_status === 'pending' || d.tls_status === 'error') && (
                          <Button
                            variant="ghost"
                            size="sm"
                            className="h-7 gap-1 px-2 text-sky-400 hover:text-sky-300"
                            disabled={!!retryingTlsId || binding}
                            onClick={() => handleRetryTLS(d.id, d.host)}
                          >
                            <Lock className={retryingTlsId === d.id ? 'h-3 w-3 animate-pulse' : 'h-3 w-3'} />
                            {lang === 'zh' ? '重试签发' : 'Retry TLS'}
                          </Button>
                        )}
                        <Button variant="ghost" size="sm" className="h-7 gap-1 px-2" disabled={!!checkingId || binding} onClick={() => handleCheckDomain(d.id)}>
                          <RefreshCw className={checkingId === d.id ? 'animate-spin' : ''} />
                          {lang === 'zh' ? '检测解析' : 'Check DNS'}
                        </Button>
                        <Button variant="ghost" size="icon" disabled={checkingId === d.id || retryingTlsId === d.id} className="h-7 w-7 text-rose-400" onClick={() => handleDeleteDomain(d.id)}>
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
            <CardTitle>{t('svc.bindDomain')}</CardTitle>
            <CardDescription>{t('svc.bindDomainDesc')}</CardDescription>
            <div className="break-all font-mono text-xs text-muted-foreground">
              {portHost ? `${t('nodes.publicIP')} · ${portHost}` : t('nodes.noPublicIP')}
            </div>
          </CardHeader>
          <CardContent>
            <form onSubmit={(e) => { e.preventDefault(); void handleAddDomain() }}>
              <fieldset className="space-y-3" disabled={binding}>
                <div className="space-y-1.5">
                  <Label>{t('svc.domainHost')}</Label>
                  <Input className="font-mono" placeholder="app.example.com" value={host} onChange={(e) => setHost(e.target.value)} required />
                </div>
                <div className="grid grid-cols-2 gap-2.5">
                  <div className="space-y-1.5">
                    <Label>{t('svc.containerPort')}</Label>
                    <Input type="number" className="font-mono" value={targetPort} onChange={(e) => setTargetPort(e.target.value)} required />
                  </div>
                  <div className="space-y-1.5">
                    <Label>{lang === 'zh' ? '路径前缀' : 'Path Prefix'}</Label>
                    <Input className="font-mono" placeholder="/" value={pathPrefix} onChange={(e) => setPathPrefix(e.target.value)} />
                  </div>
                </div>
                {svc.type === 'compose' && (
                  <div className="space-y-1.5">
                    <Label>{t('svc.composeSubSvc')}</Label>
                    <Input className="font-mono" placeholder="web" value={targetService} onChange={(e) => setTargetService(e.target.value)} />
                  </div>
                )}
                <div className="flex items-center justify-between pt-1">
                  <Label>{t('svc.enableHttps')}</Label>
                  <Switch checked={httpsEnabled} onCheckedChange={setHttpsEnabled} />
                </div>
                <div className="flex items-center justify-between">
                  <Label>{t('svc.forceHttps')}</Label>
                  <Switch checked={forceHttps} onCheckedChange={setForceHttps} />
                </div>
                <Button type="submit" size="sm" className="w-full" disabled={!!checkingId}>
                  <Plus className="h-3.5 w-3.5" /> {binding ? (lang === 'zh' ? '正在绑定…' : 'Binding…') : t('svc.bindBtn')}
                </Button>
              </fieldset>
            </form>
          </CardContent>
        </Card>
      </div>

      <DomainDNSHelp
        check={dnsHelp?.check ?? null}
        busy={binding || !!checkingId}
        onClose={() => setDNSHelp(null)}
        onRetry={() => dnsHelp?.domainId ? handleCheckDomain(dnsHelp.domainId) : handleAddDomain()}
        onSkip={dnsHelp?.domainId ? undefined : () => handleAddDomain(true)}
      />

      {/* Section 2: Direct Port Mapping (Docker Swarm EndpointSpec Ports) */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
        <Card className="lg:col-span-2">
          <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
            <div>
              <CardTitle className="flex flex-wrap items-center gap-2">
                <Network className="h-4 w-4 text-emerald-400" />
                {lang === 'zh' ? '端口映射配置（Swarm 端口发布）' : 'Port Mappings (Swarm Published Ports)'}
              </CardTitle>
              <CardDescription>
                {lang === 'zh'
                  ? '直接将容器端口发布到宿主机（适用于 TCP/UDP、数据库外连或无域名测试访问）。'
                  : 'Expose container TCP/UDP ports directly via Docker Swarm Ingress Routing Mesh or Host mode.'}
              </CardDescription>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Button size="sm" variant="outline" disabled={savingPorts} onClick={() => handleSavePorts(false)}>
                <Save className="h-3.5 w-3.5" /> {lang === 'zh' ? '保存端口' : 'Save'}
              </Button>
              <Button size="sm" disabled={savingPorts} onClick={() => handleSavePorts(true)}>
                <Rocket className="h-3.5 w-3.5" /> {lang === 'zh' ? '保存并更新 Swarm' : 'Save & Rollout'}
              </Button>
            </div>
          </CardHeader>
          <CardContent>
            {ports.length === 0 ? (
              <div className="py-10 text-center text-xs text-muted-foreground">
                {lang === 'zh'
                  ? '未配置宿主机端口映射（推荐仅通过上方域名反代访问，或按需在右侧添加端口映射）。'
                  : 'No direct host ports published. Add a mapping on the right if needed.'}
              </div>
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{lang === 'zh' ? '宿主机发布端口' : 'Published Port'}</TableHead>
                    <TableHead>{lang === 'zh' ? '容器目标端口' : 'Target Port'}</TableHead>
                    <TableHead>{lang === 'zh' ? '协议' : 'Protocol'}</TableHead>
                    <TableHead>{lang === 'zh' ? 'Swarm 模式' : 'Publish Mode'}</TableHead>
                    <TableHead className="text-right">{t('common.action')}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {ports.map((p, idx) => (
                    <TableRow key={idx} className="font-mono">
                      <TableCell className="text-emerald-400 font-medium">
                        <PublishedPortLink host={portHost} port={p}>
                          {p.host_port > 0 ? portAddress(portHost, p) : lang === 'zh' ? '自动分配' : 'Auto'}
                        </PublishedPortLink>
                      </TableCell>
                      <TableCell>:{p.container_port}</TableCell>
                      <TableCell>
                        <Badge variant="outline" className="uppercase text-[10px]">{p.protocol || 'tcp'}</Badge>
                      </TableCell>
                      <TableCell>
                        <Badge variant="secondary" className="text-[10px]">{p.publish_mode || 'ingress'}</Badge>
                      </TableCell>
                      <TableCell className="text-right whitespace-nowrap">
                        {diagnosticNode && svc.type !== 'compose' && p.host_port > 0 && (p.protocol || 'tcp').toLowerCase() === 'tcp' &&
                          svc.ports?.some((saved) => saved.host_port === p.host_port && saved.container_port === p.container_port &&
                            (saved.protocol || 'tcp').toLowerCase() === 'tcp' && (saved.publish_mode || 'ingress') === (p.publish_mode || 'ingress')) && (
                            <NetworkDiagnostics node={diagnosticNode} service={svc} port={p} />
                          )}
                        <Button variant="ghost" size="icon" className="h-7 w-7 text-rose-400" onClick={() => handleRemovePortRow(idx)}>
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
            <CardTitle>{lang === 'zh' ? '添加端口映射' : 'Add Port Mapping'}</CardTitle>
            <CardDescription>
              {lang === 'zh' ? '添加后点击左侧「保存并更新 Swarm」立即生效。' : 'Click "Save & Rollout" to apply to Swarm.'}
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form onSubmit={handleAddPortRow} className="space-y-3">
              <div className="grid grid-cols-2 gap-2.5">
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? '宿主机端口' : 'Host Port'}</Label>
                  <Input
                    type="number"
                    className="font-mono"
                    placeholder="8088"
                    value={newHostPort}
                    onChange={(e) => setNewHostPort(e.target.value)}
                  />
                </div>
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? '容器端口' : 'Container Port'}</Label>
                  <Input
                    type="number"
                    className="font-mono"
                    placeholder="80"
                    value={newContainerPort}
                    onChange={(e) => setNewContainerPort(e.target.value)}
                    required
                  />
                </div>
              </div>
              <div className="grid grid-cols-2 gap-2.5">
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? '传输协议' : 'Protocol'}</Label>
                  <Select value={newProto} onValueChange={(v) => setNewProto(v as 'tcp' | 'udp')}>
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>
                      <SelectItem value="tcp">TCP</SelectItem>
                      <SelectItem value="udp">UDP</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? '发布模式' : 'Mode'}</Label>
                  <Select value={newPublishMode} onValueChange={(v) => setNewPublishMode(v as 'ingress' | 'host')}>
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>
                      <SelectItem value="ingress">Ingress (Swarm Mesh)</SelectItem>
                      <SelectItem value="host">Host (Direct)</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
              </div>
              <Button type="submit" size="sm" variant="secondary" className="w-full">
                <Plus className="h-3.5 w-3.5" /> {lang === 'zh' ? '添加到映射列表' : 'Add Port Row'}
              </Button>
            </form>
          </CardContent>
        </Card>
      </div>
    </div>
  )
}
