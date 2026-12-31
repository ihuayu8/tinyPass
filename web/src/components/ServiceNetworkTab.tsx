import React, { useEffect, useState } from 'react'
import { toast } from 'sonner'
import { Globe, Lock, Network, Plus, RefreshCw, Rocket, Save, Shield, Trash2 } from 'lucide-react'
import { api, ApiError, type Domain, type DomainDNSCheck, type NodeItem, type PortMapping, type Service } from '@/lib/api'
import { NetworkDiagnostics } from '@/components/NetworkDiagnostics'
import { formatDateTime } from '@/lib/utils'
import { useI18n } from '@/lib/i18n'
import { DomainDNSHelp } from '@/components/DomainDNSHelp'
import { DomainLink, portAddress, PublishedPortLink } from '@/components/ServiceLinks'
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle, Input, Label, Switch, Textarea } from '@/components/ui/primitives'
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

  // Advanced domain security & custom cert modal state
  const [editingDom, setEditingDom] = useState<Domain | null>(null)
  const [domCustomCert, setDomCustomCert] = useState('')
  const [domCustomKey, setDomCustomKey] = useState('')
  const [domBasicUser, setDomBasicUser] = useState('')
  const [domBasicPass, setDomBasicPass] = useState('')
  const [domIPAllow, setDomIPAllow] = useState('')
  const [domIPDeny, setDomIPDeny] = useState('')
  const [domRateLimit, setDomRateLimit] = useState('0')
  const [domRedirectURL, setDomRedirectURL] = useState('')
  const [domRedirectCode, setDomRedirectCode] = useState('301')
  const [domHeadersText, setDomHeadersText] = useState('')
  const [savingDom, setSavingDom] = useState(false)

  const openAdvancedDomain = (d: Domain) => {
    setEditingDom(d)
    setDomCustomCert(d.custom_cert_pem || '')
    setDomCustomKey('')
    setDomBasicUser(d.basic_auth_user || '')
    setDomBasicPass('')
    setDomIPAllow(d.ip_allowlist || '')
    setDomIPDeny(d.ip_denylist || '')
    setDomRateLimit(String(d.rate_limit_rps || 0))
    setDomRedirectURL(d.redirect_url || '')
    setDomRedirectCode(String(d.redirect_code || 301))
    setDomHeadersText(
      Object.entries(d.custom_headers || {})
        .map(([k, v]) => `${k}: ${v}`)
        .join('\n'),
    )
  }

  const parseHeadersText = (raw: string): Record<string, string> => {
    const out: Record<string, string> = {}
    for (const line of raw.split('\n')) {
      const idx = line.indexOf(':')
      if (idx > 0) {
        const k = line.slice(0, idx).trim()
        const v = line.slice(idx + 1).trim()
        if (k) out[k] = v
      }
    }
    return out
  }

  const handleSaveAdvancedDomain = async (opts?: { clearCert?: boolean; clearAuth?: boolean }) => {
    if (!editingDom) return
    setSavingDom(true)
    try {
      await api.updateDomain(editingDom.id, {
        custom_cert_pem: opts?.clearCert ? '' : (domCustomCert.trim() || undefined),
        custom_key_pem: opts?.clearCert ? '' : (domCustomKey.trim() || undefined),
        clear_custom_cert: opts?.clearCert,
        basic_auth_user: opts?.clearAuth ? '' : domBasicUser.trim(),
        basic_auth_pass: opts?.clearAuth ? '' : (domBasicPass || undefined),
        clear_basic_auth: opts?.clearAuth,
        ip_allowlist: domIPAllow.trim(),
        ip_denylist: domIPDeny.trim(),
        rate_limit_rps: Math.max(0, Number(domRateLimit) || 0),
        redirect_url: domRedirectURL.trim(),
        redirect_code: Number(domRedirectCode) || 301,
        custom_headers: parseHeadersText(domHeadersText),
      })
      toast.success(lang === 'zh' ? '域名安全策略与证书已热更新生效' : 'Domain security & TLS settings applied')
      setEditingDom(null)
      await onReload()
    } catch (err: any) {
      toast.error(err?.message || 'Save failed')
    } finally {
      setSavingDom(false)
    }
  }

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
                          <div className="flex flex-wrap gap-1">
                            {d.has_custom_cert && <Badge variant="info" className="text-[9px] px-1 py-0">{lang === 'zh' ? '自定义证书' : 'Custom SSL'}</Badge>}
                            {d.has_basic_auth && <Badge variant="warning" className="text-[9px] px-1 py-0">BasicAuth</Badge>}
                            {(d.rate_limit_rps ?? 0) > 0 && <Badge variant="secondary" className="text-[9px] px-1 py-0">{d.rate_limit_rps} RPS</Badge>}
                            {(d.ip_allowlist || d.ip_denylist) && <Badge variant="secondary" className="text-[9px] px-1 py-0">IP ACL</Badge>}
                            {d.redirect_url && <Badge variant="outline" className="text-[9px] px-1 py-0">{d.redirect_code || 301} →</Badge>}
                          </div>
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
                        <Button variant="ghost" size="sm" className="h-7 gap-1 px-2" onClick={() => openAdvancedDomain(d)}>
                          <Shield className="h-3 w-3 text-emerald-400" />
                          {lang === 'zh' ? '证书/安全' : 'Security'}
                        </Button>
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

      {/* Domain Security, Custom SSL, Rate Limit & Redirect Dialog */}
      <Dialog open={!!editingDom} onOpenChange={(o) => !o && setEditingDom(null)}>
        <DialogContent className="max-w-xl max-h-[88vh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <Shield className="h-4 w-4 text-emerald-400" />
              {editingDom?.host} — {lang === 'zh' ? '自定义证书与反代安全策略' : 'Custom SSL & Proxy Security'}
            </DialogTitle>
            <DialogDescription>
              {lang === 'zh'
                ? '所有策略修改保存后立即热加载至内置 Go 反向代理（含集群全部节点），零中断生效。'
                : 'Applied live to the built-in Go reverse proxy across cluster nodes without downtime.'}
            </DialogDescription>
          </DialogHeader>

          <Tabs defaultValue="security" className="space-y-3">
            <TabsList className="w-full">
              <TabsTrigger value="security" className="flex-1">{lang === 'zh' ? '访问控制与限流' : 'Auth / IP / Rate'}</TabsTrigger>
              <TabsTrigger value="ssl" className="flex-1">{lang === 'zh' ? '自定义 SSL 证书' : 'Custom SSL'}</TabsTrigger>
              <TabsTrigger value="routing" className="flex-1">{lang === 'zh' ? '重定向与请求头' : 'Redirect & Headers'}</TabsTrigger>
            </TabsList>

            <TabsContent value="security" className="space-y-3.5">
              <div className="rounded-lg border border-border/70 p-3 space-y-2.5">
                <div className="flex items-center justify-between">
                  <Label className="text-xs font-medium">HTTP Basic Auth {editingDom?.has_basic_auth && <Badge variant="success" className="ml-1.5 text-[10px]">{lang === 'zh' ? '已启用' : 'Enabled'}</Badge>}</Label>
                  {editingDom?.has_basic_auth && (
                    <Button type="button" size="sm" variant="ghost" className="h-6 px-2 text-xs text-rose-400" onClick={() => handleSaveAdvancedDomain({ clearAuth: true })}>
                      {lang === 'zh' ? '清除密码保护' : 'Clear Auth'}
                    </Button>
                  )}
                </div>
                <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                  <Input placeholder={lang === 'zh' ? '用户名' : 'Username'} value={domBasicUser} onChange={(e) => setDomBasicUser(e.target.value)} />
                  <Input
                    type="password"
                    placeholder={editingDom?.has_basic_auth ? (lang === 'zh' ? '留空保持原密码不变' : 'Leave blank to keep') : (lang === 'zh' ? '密码' : 'Password')}
                    value={domBasicPass}
                    onChange={(e) => setDomBasicPass(e.target.value)}
                  />
                </div>
              </div>

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? 'IP 白名单（逗号或换行分隔，支持 CIDR）' : 'IP Allowlist (CIDR supported)'}</Label>
                  <Textarea className="font-mono text-xs min-h-[72px]" placeholder={"10.0.0.0/8\n1.2.3.4"} value={domIPAllow} onChange={(e) => setDomIPAllow(e.target.value)} />
                </div>
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? 'IP 黑名单（逗号或换行分隔，支持 CIDR）' : 'IP Denylist (CIDR supported)'}</Label>
                  <Textarea className="font-mono text-xs min-h-[72px]" placeholder={"203.0.113.0/24"} value={domIPDeny} onChange={(e) => setDomIPDeny(e.target.value)} />
                </div>
              </div>

              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '单 IP 速率限制 (RPS，0 = 不限流)' : 'Per-IP Rate Limit (RPS, 0 = disabled)'}</Label>
                <Input type="number" min="0" className="font-mono max-w-[180px]" value={domRateLimit} onChange={(e) => setDomRateLimit(e.target.value)} />
              </div>
            </TabsContent>

            <TabsContent value="ssl" className="space-y-3">
              <div className="flex items-center justify-between">
                <div className="text-xs text-muted-foreground">
                  {lang === 'zh'
                    ? '上传自有商业证书或企业内网证书（PEM 格式），启用后将优先替代自动 Let\'s Encrypt 证书。'
                    : 'Upload PEM certificate & private key to override automatic Let\'s Encrypt TLS.'}
                </div>
                {editingDom?.has_custom_cert && (
                  <Button type="button" size="sm" variant="outline" className="shrink-0 text-rose-400" onClick={() => handleSaveAdvancedDomain({ clearCert: true })}>
                    {lang === 'zh' ? '移除并切回 ACME' : 'Remove Custom Cert'}
                  </Button>
                )}
              </div>
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '证书全文 / Fullchain (PEM)' : 'Certificate / Fullchain PEM'}</Label>
                <Textarea
                  className="font-mono text-[11px] min-h-[100px]"
                  placeholder="-----BEGIN CERTIFICATE-----"
                  value={domCustomCert}
                  onChange={(e) => setDomCustomCert(e.target.value)}
                />
              </div>
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '私钥 (PEM，AES-256-GCM 加密落盘)' : 'Private Key PEM'}</Label>
                <Textarea
                  className="font-mono text-[11px] min-h-[90px]"
                  placeholder={editingDom?.has_custom_cert ? (lang === 'zh' ? '留空保持已保存的私钥不变' : 'Leave blank to keep saved key') : '-----BEGIN PRIVATE KEY-----'}
                  value={domCustomKey}
                  onChange={(e) => setDomCustomKey(e.target.value)}
                />
              </div>
            </TabsContent>

            <TabsContent value="routing" className="space-y-3.5">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div className="space-y-1.5 sm:col-span-2">
                  <Label>{lang === 'zh' ? 'URL 重定向目标（留空表示正常反代）' : 'Redirect Target URL (optional)'}</Label>
                  <Input className="font-mono" placeholder="https://www.example.com" value={domRedirectURL} onChange={(e) => setDomRedirectURL(e.target.value)} />
                </div>
                <div className="space-y-1.5">
                  <Label>{lang === 'zh' ? '状态码' : 'HTTP Code'}</Label>
                  <Select value={domRedirectCode} onValueChange={setDomRedirectCode}>
                    <SelectTrigger><SelectValue /></SelectTrigger>
                    <SelectContent>
                      <SelectItem value="301">301 (永久)</SelectItem>
                      <SelectItem value="302">302 (临时)</SelectItem>
                      <SelectItem value="307">307</SelectItem>
                      <SelectItem value="308">308</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
              </div>
              <div className="space-y-1.5">
                <Label>{lang === 'zh' ? '自定义上游请求头（每行 Key: Value）' : 'Custom Upstream Headers (Key: Value per line)'}</Label>
                <Textarea
                  className="font-mono text-xs min-h-[100px]"
                  placeholder={"X-Frame-Options: SAMEORIGIN\nX-App-Source: tinypass"}
                  value={domHeadersText}
                  onChange={(e) => setDomHeadersText(e.target.value)}
                />
              </div>
            </TabsContent>
          </Tabs>

          <DialogFooter>
            <Button variant="outline" onClick={() => setEditingDom(null)}>{lang === 'zh' ? '取消' : 'Cancel'}</Button>
            <Button disabled={savingDom} onClick={() => handleSaveAdvancedDomain()}>
              <Save className="h-3.5 w-3.5" /> {lang === 'zh' ? '保存并热生效' : 'Save & Apply'}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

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
